/**
* 计划执行期的业务扩展端口
*
* 设计原则 与 INegotiationSpec同构
*	- 框架(runtime/common、runtime/plan_mode)只认这些接口,不认识任何行业;
*	- 业务(biz/npa等)实现它们,由组装根按 skillId 注入
*	- 所有方法都有Nop实现,未注册时框架仍然能跑(退化为通用行为,不报错)
*
**/

package common

import "strings"

// ================================= 内容策略 ==========================

// SopDigestRequest 材料摘要请求
type SopDigestRequest struct {
	SkillID string
	Role    string
	Section string

	// 依赖产物,key=产物名
	Materials map[string]Artifact

	// 正文上限(rune); <=0 用框架默认值
	Budget int
}

// SopMaterialDigest 材料摘录拆成:公共段 + 专属段
type SopMaterialDigest struct {
	Common     string // 公共段:同波次各任务完全一致(结构化摘要+锚点材料)
	CommonUsed int    // 公共段计入预算的字符

	Section     string // 任务专属段:章节专属产物 + 按章节关键词补选的材料
	SectionUsed int    // 专属段计入预算的字符
}

func (d SopMaterialDigest) Used() int {
	return d.CommonUsed + d.SectionUsed
}

// Text 公共段 + 专属段
func (d SopMaterialDigest) Text() string {
	if strings.TrimSpace(d.Common) == BizBlankString {
		return d.Section
	}

	if strings.TrimSpace(d.Section) == BizBlankString {
		return d.Common
	}

	return d.Common + "\n" + d.Section
}

// SopTaskInstructionRequest 任务指令请求(中立字段,不含 PlanTask类型)
type SopTaskInstructionRequest struct {
	SkillID  string
	TaskID   string
	Role     string
	Section  string
	Action   string
	Produces string
	Needs    []string

	Policy       string // read-only / no_tools
	Cite         string
	ForbidInvent bool
	MaxChars     int // 材料正文上限
}

type ISopContentPolicy interface {
	// DigestMaterials 为llm任务挑选拼劲user prompt的材料摘录
	// 返回text与用量
	DigestMaterials(req SopDigestRequest) (text string, used int)

	DigestMaterialsSplit(req SopDigestRequest) SopMaterialDigest

	// SectionTitle 章节/段名 -> 人读标题;空表示无映射
	SectionTitle(section string) string

	// SectionHeading 章节 -> Markdown 标题行
	SectionHeading(section string) string

	// StripLeadingHeading 删除模型重复输出的段标题
	StripLeadingHeading(text, section string, maxStrip int) string

	// SectionOutputBudgetTokens 该段的默认输出 token预算; <=0 表示用框架默认值
	SectionOutputBudgetTokens(section string) int

	// RolePrompt 角色 -> system prompt(写作契约);空表示通用提示
	RolePrompt(role string) string

	// CommonInstruction 各任务共用的写作要求
	CommonInstruction(req SopTaskInstructionRequest) string

	// TaskInstruction 构造本次任务的User指令
	TaskInstruction(req SopTaskInstructionRequest) string
}

// ================================ 展示策略 =========================

// PlanDisplayField 计划展示的字段
type PlanDisplayField struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value string `json:"value"`
}

type IPlanDisplayPolicy interface {
	// MaterialsRoot 材料根目录;空=不扫描
	MaterialsRoot(spec ISpec) string

	// Headers 计划卡片第一行的业务表示(如档案号等); nil=不展示
	Headers(spec ISpec) []PlanDisplayField

	// TaskHeaders 单任务的附加展示字段(可选) ; nil = 无
	TaskHeaders(spec ISpec) map[string]string
}

// ======================== 结果表述策略=======================

// 生成面向业务人员的问题描述
const (
	SopIssueSectionDegraded = "section_degraded" // 章节/步骤降级(内容是占位)
	SopIssueTaskFailed      = "task_failed"      // 步骤执行失败/超时
	SopIssueTaskBlocked     = "task_blocked"     // 上游失败导致后续步骤未执行
	SopIssueLLMTruncated    = "llm_truncated"    // 输出达到长度的上限,内容可能被截断
	SopIssueReportMissing   = "report_missing"   // 最终报告未生成/未落盘
)

// SopIssueRequest 生成面向业务人员的问题描述时的上下文
type SopIssueRequest struct {
	Code         string // 问题码:上述定义的常量
	Severity     string // error | warning | info
	TaskID       string // 关键步骤
	TaskLabel    string // UI展示的任务名称
	Section      string // 章节标识
	SectionTitle string // 章节中文标题
	Detail       string // 框架收集的原始细节
	Cause        string // 框架归因后的原因
	Count        int    // 聚合类问题的数量
}

// SopIssueAdvice 面向业务人员的问题描述:标记+标题+描述+建议
type SopIssueAdvice struct {
	Mark        string // 标记
	Title       string // 一句话问题标题
	Description string // 问题描述
	Suggestion  string // 处理建议
}

// ISopResultPolicy 执行结果摘要的业务表述端口
type ISopResultPolicy interface {
	// ReportArtifactName 最终交付物的产物名(空=框架按终端产物推断)
	ReportArtifactName(spec ISpec) string

	// DescribeIssue 把一条框架问题翻译成业务语言;ok=false表示不认识该问题,由框架兜底
	DescribeIssue(req SopIssueRequest) (advice SopIssueAdvice, ok bool)
}
