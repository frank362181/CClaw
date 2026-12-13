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

	// SectionTitle 章节/段名 -> 人读标题;空表示无映射
	SectionTitle(section string) string

	// SectionHeading 章节 -> Markdown 标题行
	SectionHeading(section string) string

	// StripLeadingHeading 删除模型重复输出的段标题
	StripLeadingHeading(text, section string, maxStrip int) string

	// SectionOutputBudgetTokens 该段的默认输出 token预算; <=0 表示用框架默认值
	SectionOutputBudgetTokens(section string) int

	// RoleSystemPrompt 角色 -> system prompt(写作契约);空表示通用提示
	RoleSystemPrompt(role string) string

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
