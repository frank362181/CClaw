/**
* 工具执行过程中被拒绝的可执行建议类
*
* 背景:
*	只给模型一句"路径不在允许的根内",模型并不知道"允许的根"是什么,
*	只能就地还参数重试,最终把一轮对话烧到loop guard保护的最大次数.
*	通过本类:"拒绝与阿银 -> 下一步怎么做" 固化成结构化建议,随工具结果一起回填给模型
*
* 边界:
*	- 只做确定性文案 + 有界目录探测,不做递归遍历,避免在热路径引入 IO风险
*	- 拒绝属于安全的判定,建议里不包含"绕过"手段,只给“允许的替代路径”
**/

package security

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	pCommon "my.favorite/platformutility/common"
)

// 拒绝规则名(唯一定义处)
const (
	DenialRuleUnknownTool      = "unknown_tool"
	DenialRuleInvalidArgs      = "invalid_args"
	DenialRuleInvalidPath      = "invalid_path"
	DenialRuleDenyPath         = "deny_path"
	DenialRuleReadOutsideRoot  = "read_outside_root"
	DenialRuleWriteOutsideRoot = "write_outside_root"
	DenialRuleNoWriteRoot      = "no_write_root"
	DenialRuleShellDisabled    = "shell_disabled"
)

// DenialRetryNever 拒绝是确定性限制:同一路径/同一调用重试必然失败
const (
	DenialRetryNever = "never_retry_same_path"

	denialRuleMarkerPrefix = "[denial rule="
)

const (
	maxAdviceRoots = 4 // 最大的回填给模型的根个数

	// 目录探测的条目上限(每个根只探测一层)
	maxAdviceDirEntries = 200
)

type Permission struct {
	Allow  bool
	Args   string //策略规范化后的参数,空串表示未改写
	Rule   string
	Reason string

	TargetPath string // 触发拒绝时被审计的绝对路径(允许时为空)
	Sensitive  bool   // 命中denyRoots里的绝对路径

	// 拒绝时的可执行建议
	Advice DenialAdvice

	Cause error // 直接透传原始错误,非nil时优先返回,避免参数和规则的错配
}

var (
	AllowAll = Permission{Allow: true, Rule: "allowed-all"}
)

func (p Permission) Arguments(fallbackArgs string) string {
	if p.Args == pCommon.BlankString {
		return fallbackArgs
	}

	// 保持原样
	return p.Args
}

// 将拒绝结果转换成error,便于回填给模型
func (p Permission) Error(toolName string) error {
	advice := p.Advice
	if advice.Empty() {
		// 兜底:任何拒绝都要带上建议,否则模型只会盲猜重试
		advice = GenerateDenialAdvice(p.Rule, p.Reason)
	}

	return &DeniedError{Tool: toolName, Rule: p.Rule, Reason: p.Reason, Advice: advice, Cause: p.Cause}
}

type DeniedError struct {
	Tool   string
	Rule   string
	Reason string
	Advice DenialAdvice
	Cause  error
}

func (e *DeniedError) Error() string {
	if e.Cause != nil {
		return e.Cause.Error()
	}

	if e.Reason == pCommon.BlankString {
		return fmt.Sprintf("tool %s denied by configured rules(rule=%s)", e.Tool, e.Rule)
	}

	return fmt.Sprintf("tool %s denied by configured rules(rule=%s),reason=%s", e.Tool, e.Rule, e.Reason)
}

func (e *DeniedError) Unwrap() error    { return e.Cause }
func (e *DeniedError) RuleName() string { return e.Rule }

// DenialAdvice 拒绝后的下一步建议结构体
type DenialAdvice struct {
	Rule         string   `json:"rule"`
	TargetPath   string   `json:"targetPath,omitempty"`
	AllowedRoots []string `json:"allowedRoots,omitempty"`
	RootsTotal   int      `json:"rootsTotal,omitempty"`
	SuggestPath  string   `json:"suggestPath,omitempty"`
	Hint         string   `json:"hint"`
	Next         string   `json:"next"`
	RetryPolicy  string   `json:"retryPolicy"`
}

func (da DenialAdvice) Empty() bool {
	return strings.TrimSpace(da.Rule) == pCommon.BlankString
}

func (da DenialAdvice) ForModel() string {
	if da.Empty() {
		return pCommon.BlankString
	}

	payload := da
	if payload.RetryPolicy == pCommon.BlankString {
		payload.RetryPolicy = DenialRetryNever
	}

	if encoded, err := pCommon.MarshalJson(payload); err == nil {
		return encoded
	}

	return da.Hint + "；" + da.Next
}

// ====================== 辅助函数 ========================

func GenerateEmptyDenialAdvice() DenialAdvice {
	return DenialAdvice{}
}

// DenyRule 构造一条拒绝的规则
func DenyRule(rule, format string, args ...any) Permission {
	return Permission{Rule: rule, Reason: fmt.Sprintf(format, args...)}
}

func DenyRuleByIndex(rule string, roots []string, hit string) Permission {
	index := -1
	for i, root := range roots {
		if root == hit {
			index = i
			break
		}
	}

	reason := fmt.Sprintf("路径命中禁止访问的根(规则序号:%d/%d)", index, len(roots))
	return DenyRule(rule, "%s", reason)
}

func DenyCause(rule string, cause error) Permission {
	return Permission{Rule: rule, Reason: cause.Error(), Cause: cause}
}

func GenerateDenialAdvice(rule string, reason string) DenialAdvice {
	return DenialAdvice{
		Rule:        rule,
		Hint:        reason,
		Next:        "这是确定性限制:不要用相同的参数重试;换工具或换参数,或把该限制告知用户",
		RetryPolicy: DenialRetryNever,
	}
}

func InvalidPathAdvice(raw, workRoot string) DenialAdvice {
	next := "传绝对路径;相对路径会按工作区解析"
	if root := strings.TrimSpace(workRoot); root != pCommon.BlankString {
		next = "传绝对路径,或传相对 " + root + " 的相对路径(不要带 ../越界)"
	}

	return DenialAdvice{
		Rule:        DenialRuleInvalidPath,
		TargetPath:  raw,
		Hint:        "路径无法解析(格式非法,或相对路径缺少工作区根)",
		Next:        next,
		RetryPolicy: DenialRetryNever,
	}
}

// DenyPathAdvice 命中绝对禁止路径
func DenyPathAdvice(target, pattern string) DenialAdvice {
	return DenialAdvice{
		Rule:       DenialRuleDenyPath,
		TargetPath: target,
		Hint: "该路径命中绝对禁止访问的规则(" + strings.TrimSpace(pattern) + ")," +
			"任何工具、任何模式都不例外",
		Next:        "不要尝试任何变体(改名/换后缀/软链接/换工具);" + "直接把该文件不可访问这一限制告知用户,并继续其他任务",
		RetryPolicy: DenialRetryNever,
	}
}

func InvalidRootsAdvice(roots []string) DenialAdvice {
	return DenialAdvice{
		Rule:         DenialRuleReadOutsideRoot,
		AllowedRoots: pCommon.NormalizeStrings(roots),
		Hint:         "读根配置非法(必须是绝对路径),当前无法判定任何路径是否可读:" + strings.Join(roots, ","),
		Next:         "不要继续尝试读文件;请向用户说明 toolRule.readRoots 配置有误并结束本轮",
		RetryPolicy:  DenialRetryNever,
	}
}

func ReadOutsideRootAdvice(target string, roots []string) DenialAdvice {
	allowed, total := compactRoots(roots)
	suggest := findSiblingInRoots(target, allowed)

	next := "只允许读取 allowed_roots 之内的路径:先对其一调用目录/glob 工具定位文件," +
		"再用定位结果里的绝对路径读取;不要再用根外路径重试"

	if suggest != pCommon.BlankString {
		next = "同名文件在允许的根内存在,直接读取 suggest_path;不要再用 target_path重试"
	}

	return DenialAdvice{
		Rule:         DenialRuleReadOutsideRoot,
		TargetPath:   target,
		AllowedRoots: allowed,
		RootsTotal:   total,
		SuggestPath:  suggest,
		Hint:         "该路径不在允许读取的根内(确定性限制),重试同一路径不会成功",
		Next:         next,
		RetryPolicy:  DenialRetryNever,
	}
}

func NoWriteRootAdvice(target, workRoot string) DenialAdvice {
	next := "本 Agent 没有可写根:需要落盘时请让用户配置 toolRule.writeRoots,否则把结果直接作为回答返回,不要重试写文件"
	if root := strings.TrimSpace(workRoot); root != pCommon.BlankString {
		next = "本 Agent 没有可写根(工作区 " + root + " 未视为可写):改用工具结果直接作答,或请用户配置 toolRules.writeRoots"
	}

	return DenialAdvice{
		Rule:        DenialRuleNoWriteRoot,
		TargetPath:  target,
		Hint:        "未配置可写根,任何写入都会失败",
		Next:        next,
		RetryPolicy: DenialRetryNever,
	}
}

func WriteOutsideRootAdvice(target string, roots []string) DenialAdvice {
	allowed, total := compactRoots(roots)

	return DenialAdvice{
		Rule:         DenialRuleWriteOutsideRoot,
		TargetPath:   target,
		AllowedRoots: allowed,
		RootsTotal:   total,
		Hint:         "该路径不在允许写入的根内(确定性限制),重试同一路径不会成功",
		Next:         "把产物写到 allowed_roots 之一(用<allowed_root>/<文件名> 的绝对路径);不要写根外路径",
		RetryPolicy:  DenialRetryNever,
	}
}

func ShellDisabledAdvice() DenialAdvice {
	return DenialAdvice{
		Rule:        DenialRuleShellDisabled,
		Hint:        "命令执行类工具已被策略禁用(allowShell=false 且无可用沙箱)",
		Next:        "不要调用命令执行类工具;改用 read/grep/glob 等只读工具完成任务",
		RetryPolicy: DenialRetryNever,
	}
}

// GetDenialAdviceFromError 从错误链里取出拒绝建议
func GetDenialAdviceFromError(err error) (DenialAdvice, bool) {
	if err == nil {
		return DenialAdvice{}, false
	}

	denied, ok := errors.AsType[*DeniedError](err)
	if !ok || denied.Advice.Empty() {
		return DenialAdvice{}, false
	}

	return denied.Advice, true
}

// 从回填文本中解析拒绝规则名
// - 首选 runtime.ForModel 写入的 "[denial rule=X]" 标记
// - 兜底兼容 DeniedError.Error()的"denied by configured rule(rule=X)"旧格式
func parseDenialRule(resultOK bool, result string) string {
	if resultOK || result == pCommon.BlankString {
		return pCommon.BlankString
	}

	if idx := strings.Index(result, denialRuleMarkerPrefix); idx >= 0 {
		rest := result[idx+len(denialRuleMarkerPrefix):]
		if end := strings.IndexByte(rest, ']'); end > 0 {
			return strings.TrimSpace(rest[:end])
		}
	}

	const legacy = "denied by configured rules(rule="
	if idx := strings.Index(result, legacy); idx >= 0 {
		rest := result[idx+len(legacy):]
		if end := strings.IndexAny(rest, "),"); end >= 0 {
			return strings.TrimSpace(rest[:end])
		}
	}

	return pCommon.BlankString
}

func compactRoots(roots []string) ([]string, int) {
	compacted := pCommon.NormalizeStrings(roots)
	total := len(compacted)
	if total > maxAdviceRoots {
		compacted = compacted[:maxAdviceRoots]
	}

	return compacted, total
}

func findSiblingInRoots(target string, roots []string) string {
	base := strings.TrimSpace(filepath.Base(target))
	if base == pCommon.BlankString || base == "." || base == string(filepath.Separator) {
		return pCommon.BlankString
	}

	for _, root := range roots {
		if direct := filepath.Join(root, base); pCommon.FileExists(direct) {
			return direct
		}

		// 再探测一层
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}

		for i, entry := range entries {
			if i > maxAdviceDirEntries {
				break
			}

			if !entry.IsDir() {
				continue
			}

			if candidate := filepath.Join(root, entry.Name(), base); pCommon.FileExists(candidate) {
				return candidate
			}
		}
	}

	return pCommon.BlankString
}
