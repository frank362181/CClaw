/**
* 通用功能函数
*
* 约定:文档顶部的 --- 与 --- 之间为 YAML 元数据(如 name/description/summary 等),
* 其余部分为正文。本工具只负责"拆分",具体字段的解析由各强类型结构体完成。
*
* stripFrontMatter / extractFrontmatterBlock:
* 正文必须被完整保留 —— 没有 front matter 的文档,整个原文即正文。
**/

package common

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"my.favorite/cclawservice/common/llmproto"
	"my.favorite/cclawservice/model/dataobject"
	pCommon "my.favorite/platformutility/common"
	pException "my.favorite/platformutility/exception"
)

const (
	// RunDryRun 控制临时运行的环境常量名称
	RunDryRun = "RUN_DRY_RUN"
)

// IsDryRun 调用该函数控制临时调试或测试运行到某一段代码为止,true表示运行调用处为止
// 不要去设置该环境变量
func IsDryRun() bool {
	dryRun := pCommon.GetEnvIntDefault(RunDryRun, 0)
	if dryRun == 0 {
		return true
	}

	return false
}

// ResolveReportFilePath 解析并校验报告文件路径:必须落在rootDir目录内
func ResolveReportFilePath(reportPath string, rootDir string) (string, error) {
	rootDir, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return pCommon.BlankString, pException.FilePathErrorEx2("report root unavailable:%s", err.Error())
	}

	// 先清理路径再解析符号连接:防止软链接把路径指向报告所在的真实路径
	resolvedPath, err := filepath.EvalSymlinks(filepath.Clean(reportPath))
	if err != nil {
		return pCommon.BlankString, pException.FilePathErrorEx2("report file unavailable:%s, error = %s", reportPath, err.Error())
	}

	rel, err := filepath.Rel(rootDir, resolvedPath)
	if err != nil || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return pCommon.BlankString, pException.FilePathErrorEx("report file unavailable: path out of report root")
	}

	return resolvedPath, nil
}

func FallbackText(value, fallback string) string {
	if strings.TrimSpace(value) == pCommon.BlankString {
		return fallback
	}

	return value
}

func NormalizeOwner(ownerId *string) {
	if strings.TrimSpace(*ownerId) == "" {
		*ownerId = OwnerIdPlatform // 平台默认归属,与 DDL 默认值一致
	}
}

func ValidateLLMProvider(p dataobject.TLlm) error {
	if p.ThinkingLocked && !p.Reasoning {
		return pException.ParameterEmptyErrorEx2("provider %s : thinking_locked requires reasoning=true", p.ProviderId)
	}

	if strings.TrimSpace(p.ProviderId) == "" {
		return pException.ParameterEmptyErrorEx("provider id is empty")
	}
	if strings.TrimSpace(p.ProviderName) == "" {
		return pException.ParameterEmptyErrorEx("provider name is empty")
	}
	if strings.TrimSpace(p.BaseUrl) == "" {
		return pException.ParameterEmptyErrorEx("provider base url is empty")
	}

	if ok := pCommon.ValidateUrl(p.BaseUrl, nil); !ok {
		return pException.ParameterEmptyErrorEx("provider base url is invalid")
	}
	return nil
}

func ValidateAgent(a dataobject.TAgent) error {
	if strings.TrimSpace(a.AgentId) == "" {
		return pException.ParameterEmptyErrorEx("agent id is empty")
	}
	if strings.TrimSpace(a.AgentName) == "" {
		return pException.ParameterEmptyErrorEx("agent name is empty")
	}
	if strings.TrimSpace(a.PrimaryModel) == "" {
		return pException.ParameterEmptyErrorEx("agent primary model is empty")
	}
	if strings.TrimSpace(a.AgentDir) == "" {
		return pException.ParameterEmptyErrorEx("agent dir is empty")
	}
	if !pCommon.IsSafeDir(a.AgentDir) {
		return pException.ParameterEmptyErrorEx("agent dir is an illegal path")
	}
	if strings.TrimSpace(a.Workspace) == "" {
		return pException.ParameterEmptyErrorEx("agent workspace is empty")
	}
	return nil
}

func ValidateSkill(sk dataobject.TSkill) error {
	if strings.TrimSpace(sk.SkillId) == "" {
		return pException.ParameterEmptyErrorEx("skill id is empty")
	}
	if strings.TrimSpace(sk.SkillName) == "" {
		return pException.ParameterEmptyErrorEx("skill name is empty")
	}

	if !dataobject.SkillScope(sk.SkillScope).Valid() {
		return pException.ParameterEmptyErrorEx("skill scope is invalid")
	}

	return nil
}

// ===================== session 业务表示部分函数===========================

// CompactIdLen 会话/轮次业务主键长度上限,与 DDL 中 session_id / turn_id 的 VARCHAR(40) 对齐。
// 长度需覆盖两类来源:
//   - 客户端传入:标准 UUID 36 字符去分隔符后为 32 字符;
//   - 服务端生成:NewCompactId(comCode) 为"单位编码(最长 16)+ UUID",上限 16+32=48,规整时截断到本值。
const CompactIdLen = 40

// sessionIdUnsafeChars 业务标识中不允许出现的字符(仅保留字母/数字/下划线,保证可安全用作目录名)。
var sessionIdUnsafeChars = regexp.MustCompile(`[^0-9a-zA-Z_]`)

// NormalizeCompactId 把外部传入的业务标识规整为可安全落库/落盘的紧凑形式:
//  1. 去首尾空白;
//  2. 去掉 '-' 分隔符(标准 UUID 36 → 32 字符);
//  3. 过滤其余非 [0-9a-zA-Z_] 字符(防路径穿越/非法字符);
//  4. 超长截断(兜底,正常路径不会触发)。
func NormalizeCompactId(compactId string) string {
	s := strings.TrimSpace(compactId)
	if s == pCommon.BlankString {
		return pCommon.BlankString
	}

	s = strings.ReplaceAll(s, "-", pCommon.BlankString)
	s = sessionIdUnsafeChars.ReplaceAllString(s, pCommon.BlankString)
	if len(s) > CompactIdLen {
		s = s[:CompactIdLen]
	}
	return s
}

// NewCompactId 生成紧凑唯一 ID(UUID v4 去分隔符后为 32 字符),prefix 为可选可读前缀。
// 前缀会占用 CompactIdLen 的额度(前缀 + 32 字符 UUID 超长时截断),故前缀宜短。
func NewCompactId(prefix string) string {
	return NormalizeCompactId(prefix + pCommon.GenerateUUID())
}

func NormalizeLimit(limit int, low, max int, lowDefault, maxDefault int) int {
	if limit <= low {
		limit = lowDefault
	}

	if limit > max {
		limit = maxDefault
	}

	return limit
}

func NormalizeLocalTime(from, to int64, defaultSeconds int64) (int64, int64, error) {
	if defaultSeconds <= 0 {
		defaultSeconds = 24 * 60 * 60 * 1 // 默认是一天的提前时间
	}

	now := time.Now().Unix()
	if to <= 0 || to > now {
		to = now
	}

	if from <= 0 {
		from = to - defaultSeconds // 默认往前提前一天,最大 48 小时
	}

	if from >= to {
		return 0, 0, fmt.Errorf("invalid date range")
	}

	return from, to, nil
}

// IsInterrupted 用于报告一次失败是否属于“被中断”(用户取消/客户断开/任务超时)
func IsInterrupted(runCtx context.Context, err error) bool {
	if runCtx != nil && (errors.Is(runCtx.Err(), context.Canceled) || errors.Is(runCtx.Err(), context.DeadlineExceeded)) {
		return true
	}

	return err != nil && errors.Is(err, llmproto.ErrRequestCanceled)
}

// ClassifyInterrupt 归类"本轮为什么没正常结束"(落库到 t_turn.interrupt_reason,日志共用同一判定)
//
// 三个上下文分工不同,缺一不可 —— 这是唯一能区分"用户点中断"与"客户端断开"的地方:
//   - reqCtx   :请求上下文。客户端断开 → HTTP 层先取消它;
//   - runCtx   :本轮运行上下文(WithTimeout(streamCtx))。运行超时 → DeadlineExceeded;
//   - streamCtx:注册给中断 API 的上下文。用户点中断 → 它被取消,**而 reqCtx 仍然存活**
//
// 判定顺序即优先级:超时 > 客户端断开 > 用户中断 > 上游取消 > 其它错误
// 同步路径(SendMessage)没有 streamCtx、也没有运行超时,传 nil 即可
func ClassifyInterrupt(reqCtx, runCtx, streamCtx context.Context, err error) dataobject.InterruptReason {
	switch {
	case runCtx != nil && errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return dataobject.InterruptTimeout
	case reqCtx != nil && reqCtx.Err() != nil:
		return dataobject.InterruptByClient
	case streamCtx != nil && errors.Is(streamCtx.Err(), context.Canceled):
		return dataobject.InterruptByUser
	case err != nil && errors.Is(err, llmproto.ErrRequestCanceled):
		return dataobject.InterruptUpstream
	default:
		return dataobject.InterruptOther
	}
}

// FinishReasonNotice 把上游finish_reason映射为独立的收尾提示(code + 文案)
func FinishReasonNotice(finishReason string) (code, msg string) {
	switch strings.TrimSpace(finishReason) {
	case llmproto.FinishReasonLength:
		return ChatNoticeTruncated, ChatNoticeTruncatedMsg
	case llmproto.FinishReasonContentFilter:
		return ChatNoticeContentFilter, ChatNoticeContentFilterMsg
	default:
		return "", ""
	}
}
