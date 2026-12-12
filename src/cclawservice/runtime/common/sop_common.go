/**
* 计划模型:声明式 SOP 展开后的可执行计划; 计划执行器的扩展点定义
*
* 与chat.TurnState的区别是:
* - TurnState 描述"一轮怎么答"(单轮执行单元的状态)
* - Plan 描述"一件事情分几步做"(多轮的编排)
*
* 设计思路:
*  - 1.Needs 用产物名，Depth 由构建期算好：执行器不需要再理解依赖语义
*  - 2.PlanTaskMerge 是第 4 种 kind,章节产物必须做确定性拼接
*   （不能交给 LLM、也不该"最后一节顺带产出"）
*	 显式 merge 任务让计划可读、可测、可断点。它由 builder 生成，YAML 作者不需要写（仍写 produces: draft）
*  - 3.ReportSpec.Fields() 提供 ${spec.*} 的渲染源，避免到处 switch

* - 与 ISOPToolInvoker 同构:执行器负责"编排 / 记账 / 门禁",真正模型、跑校验由service层注入
* - 提示词在**执行器**里拼(掌握 needs / contract / SOP语义),invoker只负责"system + instruction+材料发给模型,把正文拿回来"
* - 校验器只返回 findings,Severity由执行器翻译成Gap
**/

package common

import (
	"context"
	"time"

	bizCommon "my.favorite/cclawservice/biz/common"
	hCommon "my.favorite/cclawservice/harness/common"
	"my.favorite/cclawservice/model/dataobject"
	"my.favorite/cclawservice/runtime/cost"
)

// 校验规则编号
const (
	RuleDupID          = "L1"
	RuleDanglingNeed   = "L2"
	RuleUnknownTool    = "L3"
	RuleMissingField   = "L4"
	RuleNoLLMStep      = "L5"
	RuleNoDeliverable  = "L6"
	RuleContractAbsent = "L7"
	RuleReviewerField  = "L8"
)

// 任务运行状态(与 t_turn_task.status 一致)
const (
	StatusPending   = "pending"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusSkipped   = "skipped"  // M3′ 未实现的步骤(llm/check)
	StatusBlocked   = "blocked"  // 上游产物缺失,本步无法执行
	StatusCanceled  = "canceled" // 用户中断 / scope 取消
	StatusTimeout   = "timeout"
)

// 计划(t_plan.status)级状态。与任务级 Status* 分开:
// 任务 succeeded 不等于计划 succeeded(计划可能只跑了一半)。
const (
	PlanStatusPendingReview = "pending_review" // 计划已展开, 等人工审批, 一步都没跑
	PlanStatusApproved      = "approved"       // 审批通过(试运行模式下到此为止, 未执行)
	PlanStatusRunning       = "running"
	PlanStatusSucceeded     = "succeeded"
	PlanStatusFailed        = "failed"
	PlanStatusCanceled      = "canceled"
)

const (
	DefaultToolArgsMaxBytes = 32 * 1024 // 工具调用的函数入参最大的大小

	defaultMaxTasks        = 32
	defaultChapterTokens   = 2000     // 章节预算(约 6K中文字符)
	defaultToolReplyTokens = 8 * 1024 // 工具回执上限(与工具层一致)

	defaultRoundP95 = 8 * time.Second // 无观测数据时的单轮耗时假设

	MergeTaskIDSuffix = "_merge" // merge task suffix
)

// PlanTask 一个可执行任务(按章节展开,一节一个任务)
type PlanTask struct {
	ID       string                  `json:"id"` // 计划内唯一:compose#basic_info
	ParentID string                  `json:"parentId,omitempty"`
	Section  string                  `json:"section,omitempty"` // 章节名
	Kind     PlanTaskKind            `json:"kind"`
	Action   string                  `json:"action"`          // tool名 / role名 / check集合名 / merge目标
	Needs    []string                `json:"needs,omitempty"` // 依赖的产物名
	Produces string                  `json:"produces,omitempty"`
	Args     map[string]string       `json:"args,omitempty"` // 已渲染 ${spec.*},保留 ${artifact.field}
	Checks   []string                `json:"checks,omitempty"`
	Gate     string                  `json:"gate,omitempty"`
	Policy   string                  `json:"policy,omitempty"`
	Contract hCommon.SOPStepContract `json:"contract,omitzero"`

	When        string `json:"when,omitempty"` // 非空 = 条件模版(不进初始波次)
	Conditional bool   `json:"conditional,omitempty"`

	Tries    int `json:"-"`
	MaxTries int `json:"maxTries,omitempty"`
	Depth    int `json:"depth"`

	// 失败后的处理策略:repair(default) / ABORT
	// 来自SKILL.md 的on_fail；修复回路据此决定"返工"还是"终止"
	OnFail string `json:"onFail,omitempty"`

	// MaxRounds 修复轮次上线(仅 kind = llm/check有意义);0 表示默认值 2
	MaxRounds int `json:"maxRounds,omitempty"`
}

// PlanTaskState 单任务运行状态
type PlanTaskState struct {
	TaskID   string
	Status   string // pending / running / succeeded / failed / canceled / skipped
	Tries    int
	Artifact string
	GatePass bool
	Err      string

	// Note 进度备注（可选）：仅用于"执行中"的阶段性文案
	Note string
}

// PlanTarget 计划里面的执行目标
type PlanTarget struct {
	Name       string `json:"name"`
	ProjectDir string `json:"projectDir,omitempty"`
	Found      bool   `json:"found"`
	Primary    bool   `json:"primary,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// Plan 展开后的完整计划
type Plan struct {
	NegID   string     `json:"neg_id"` // 出自哪一次的协商结果
	SkillID string     `json:"skillId"`
	Tasks   []PlanTask `json:"tasks"`
	Waves   int        `json:"waves"` // 可调度任务的最大深度 + 1

	Targets  []PlanTarget `json:"targets,omitempty"`
	Warnings []string     `json:"warnings,omitempty"`

	Conditional int `json:"conditional"` // 条件模版

	Attempt int `json:"attempts"` // 计划来自第几次协商

	cost.PlanPayload
}

// PlanRequest 表示一次执行任务的请求
type PlanRequest struct {
	AgentId   string
	TurnID    string
	SessionID string
	PlanMem   Plan
	Spec      bizCommon.ISpec
	Sink      IPlanEventSink

	Tool    ISopToolInvoker // 工具执行器
	LLM     ISopLLMInvoker  // llm 任务执行器
	Checker ISOPChecker     // check任务执行器

	ResumedState *PlanState // 断点续跑:非空则复用已有任务/产物
	StartAt      time.Time
}

// PlanResult 一次计划执行的结果,与PlanRequest相对应
type PlanResult struct {
	State *PlanState
	Gaps  []Gap
	Waves int
}

// PlanArguments 计划展开的参数
type PlanArguments struct {
	MaxTasks        int
	ChapterTokens   int
	ToolReplyTokens int
	RoundP95        time.Duration

	// 1 == 串行(默认,结论可引用前文,代价是 7 段变7个波次 + 每段重复带前文全文
	// 0 == 并行(7段同波次;prompt 里不再有前序章节正文,成本/耗时降一半以上)
	SequentialSections bool                // 章节串行(结论引用前文)
	KnownTools         map[string]struct{} // 必填:SKILL.md中outline含tool必须给出工具名称

	ScaleSnapshot cost.MaterialScaleSnapshot // 材料规模由调用方注入;0 值表示未扫描,退化为原来的常量口径
}

// Severity 缺口级别
type Severity int

const (
	SeverityInfo Severity = iota
	SeverityWarning
	SeverityFail
)

func (s Severity) String() string {
	switch s {
	case SeverityFail:
		return "fail"
	case SeverityWarning:
		return "warning"
	default:
		return "info"
	}
}

const (
	CodeTaskGateUnknown       = "gate_unknown"
	CodeTaskGateFailed        = "gate_failed"
	CodeTaskGateToolFailed    = "tool_failed"
	CodeTaskGateArgResolve    = "arg_resolve"
	CodeTaskGateExtractFailed = "artifact_extract"
	CodeTaskGateTimeout       = "task_timeout"
	CodeTaskGateUnImplemented = "not_implemented"

	CodeTaskGateLLMTruncated       = "llm_truncated"
	CodeTaskGateLLMFailed          = "llm_failed"           // 模型调用失败 / 空产出
	CodeTaskGateCheckFailed        = "check_failed"         // 机检不通过(阻断)
	CodeTaskGateCheckNotConfigured = "check_not_configured" // 校验名未实现(提示)
)

// Gap 每步task执行完成后校验发现的缺口,
// 能自动补的带Fix,不能自动补的进报告标注
type Gap struct {
	Code     string
	TaskID   string
	Section  string
	Detail   string
	Severity Severity
	Fix      *PlanTask
}

// PlanState 一轮计划的运行状态
type PlanState struct {
	TurnID    string
	SessionID string
	SkillID   string

	Spec bizCommon.ISpec

	Wave       int
	Round      int
	TaskStates map[string]PlanTaskState
	Artifacts  map[string]bizCommon.Artifact
	Gaps       []Gap

	// 本轮真正派发出去的任务数
	// 用途:区分计划已展开但一步没跑(先看DAG再做决定,不会在plan_state中留痕迹)与跑了几步后中断
	Dispatched int

	// 终止原因,用于汇总与审计
	AbortReason string
}

// ISopToolInvoker 执行一次工具调用,返回原始的JSON文本
type ISopToolInvoker interface {
	// InvokeRaw 直接透传模型给的参数JSON
	InvokeRaw(ctx context.Context, negID, sessionId, toolName, argsJson string) (string, error)

	Invoke(ctx context.Context, negID, sessionId, toolName string, args map[string]string) (string, error)
}

// PlanResumer 从库里读回一轮计划
type PlanResumer struct {
	PlanDigest string            // 落库时的计划指纹,与重新展开时的结果对比
	PlanJson   string            // 落库时的plan_json,指纹不匹配时用于输出差异
	SpecJson   string            // 落库原文
	SpecFields map[string]string // 已归一化的 ${spec.*}
	State      *PlanState        // 任务状态 + 产物 + 缺口
}

// IPlanStorage 计划的存储器,可以为空,方便于测试
type IPlanStorage interface {
	SavePlan(ctx context.Context, negId, turnID, sessionID string, plan Plan, spec bizCommon.ISpec) error
	MarkPlanStatus(ctx context.Context, negID string, status string) error
	SaveTask(ctx context.Context, turnID string, planTask PlanTask, state PlanTaskState, inputDigest string) error
	SaveGaps(ctx context.Context, turnID string, round int, gaps []Gap) error
	SaveArtifact(ctx context.Context, turnID string, artifact bizCommon.Artifact) error
	SaveDecision(ctx context.Context, decision dataobject.TIntentionDecision)
	Load(ctx context.Context, sessionId, turnID string) (*PlanResumer, error)
}

type NopPlanStorage struct{}

func NewNoPlanStorage() *NopPlanStorage {
	return &NopPlanStorage{}
}

func (NopPlanStorage) SavePlan(ctx context.Context, negId, turnID, sessionID string, plan Plan, spec bizCommon.ISpec) error {
	return nil
}

func (NopPlanStorage) MarkPlanStatus(ctx context.Context, negID string, status string) error {
	return nil
}

func (NopPlanStorage) SaveTask(ctx context.Context, turnID string, planTask PlanTask, state PlanTaskState, inputDigest string) error {
	return nil
}

func (NopPlanStorage) SaveGaps(ctx context.Context, turnID string, round int, gaps []Gap) error {
	return nil
}

func (NopPlanStorage) SaveArtifact(ctx context.Context, turnID string, artifact bizCommon.Artifact) error {
	return nil
}

func (NopPlanStorage) SaveDecision(ctx context.Context, decision dataobject.TIntentionDecision) {}

func (NopPlanStorage) Load(ctx context.Context, sessionId, turnID string) (*PlanResumer, error) {
	return nil, nil
}

// IPlanEventSink 执行事件,与chat.ISink适配
type IPlanEventSink interface {
	OnTask(task PlanTask, state PlanTaskState)
	OnGate(task PlanTask, gaps []Gap)
}

type NopPlanEventSink struct{}

func NewNopPlanEventSink() *NopPlanEventSink {
	return &NopPlanEventSink{}
}

func (p *NopPlanEventSink) OnTask(task PlanTask, state PlanTaskState) {}
func (p *NopPlanEventSink) OnGate(task PlanTask, gaps []Gap)          {}

// ArtifactExtractor 把工具的原始输出抽取出来形成产物
type ArtifactExtractor func(planTask PlanTask, rawData string) (bizCommon.Artifact, error)

const (
	DefaultLLMTaskBudget    = 60000 // 单次 LLM 任务带入的材料正文上限(rune)
	DefaultLLMTaskMaxTokens = 16384 // LLM默认最大的token(单次)
)

// LLMTaskRequest 一次LLM任务请求的参数
type LLMTaskRequest struct {
	TurnID    string
	SessionID string
	NegID     string

	TaskID  string
	Role    string // analyst / evaluator (对应SKILL.md的role)
	Section string // compose拆段后的段名;evaluate这类非拆段任务为空

	Policy       string // read_only / no_tools
	Cite         string // contract.cite: required = 出现数字必须带来源
	ForbidInvent bool   // contract.forbid_invent: 缺字段必须写 "未见/待补充"

	System      string                        // 系统提示词(角色+写作契约)
	Instruction string                        // 本段写作要求(不含材料)
	Materials   map[string]bizCommon.Artifact // 依赖产物(由invoker按预算读正文)
	Budget      int                           // 材料正文上限, 0 = 默认值
	MaxTokens   int                           // 输出上限,0 取 provider默认
}

// LLMTaskResponse 一次任务请求后的返回值
type LLMTaskResponse struct {
	Text         string
	FinishReason string
}

// ISopLLMInvoker llm 任务执行器
type ISopLLMInvoker interface {
	InvokeLLMTask(ctx context.Context, llmTaskReq LLMTaskRequest) (LLMTaskResponse, error)
}

type NopLLMInvoker struct{}

func (NopLLMInvoker) InvokeLLMTask(context.Context, LLMTaskRequest) (LLMTaskResponse, error) {
	return LLMTaskResponse{}, nil
}

type CheckTaskRequest struct {
	TurnID    string
	SessionID string
	NegID     string

	TaskID    string
	Checks    []string // SKILL.md 里声明的检查名
	Materials map[string]bizCommon.Artifact
	Spec      map[string]string // 协商确定的 spec(对账用)
}

// CheckTaskResponse 一条检验的结论
type CheckTaskResponse struct {
	Code   string
	Detail string
	Fail   bool // true=阻断(Gap.SeverityFail);false=仅展示
	Passed bool // true=检查通过
}

type ISOPChecker interface {
	RunCheck(ctx context.Context, req CheckTaskRequest) []CheckTaskResponse
}

type NopChecker struct{}

func (NopChecker) RunCheck(context.Context, CheckTaskRequest) []CheckTaskResponse {
	return nil
}
