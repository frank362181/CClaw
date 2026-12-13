/**
* 事件出口(Port):上行增量与业务结果从这里离开 chat 包
*
* 两个层次,不要混用:
*   - IStreamObserver: **传输级**,只关心模型侧增量(同步路径注入 NopObserver)
*   - ISink          : **业务级**,在增量之上补工具/提示/记账/结束原因(同步路径注入 NopSink)
**/

package common

// IStreamObserver 上游增量的 **传输级** 出口,同步路径注入 NopObserver
type IStreamObserver interface {
	OnDelta(delta string)
	OnReasoning(delta string)
	OnToolIntent(index int, name string)
}

// NopObserver 空对象:让同步路径无需if-nil判断,也让"已输出即不重试"的判定天然为 false
type NopObserver struct{}

func (NopObserver) OnDelta(delta string)                {}
func (NopObserver) OnReasoning(delta string)            {}
func (NopObserver) OnToolIntent(index int, name string) {}

// ======================= 一轮对话的 **业务事件出口** =============================

// ISink 由于同时满足 IStreamObserver,因此可以直接传给 ILlmGateway.Stream
// 这是同步/异步编排的关键:同步路径注入NopSink
type ISink interface {
	IStreamObserver

	IsStreamed() bool //是否流式

	OnStatus(code, text string)
	OnTool(event ToolEvent)
	OnNotice(code, message string)
	OnJournal(err error)
	OnFinishReason(reason string)
}

// NopSink 同步路径空对象
type NopSink struct {
	NopObserver
}

func (NopSink) IsStreamed() bool              { return false }
func (NopSink) OnStatus(code, text string)    {}
func (NopSink) OnTool(event ToolEvent)        {}
func (NopSink) OnNotice(code, message string) {}
func (NopSink) OnJournal(err error)           {}
func (NopSink) OnFinishReason(reason string)  {}

// IStreamedSink 能读出已经下发给用户的内容的Sink
// 单独成接口,而不是直接塞入到ISink:同步路径的 NopSink 没有内容可读
type IStreamedSink interface {
	ISink

	// Streamed 返回截止当前已通过OnDelta下发的正文(不包含思考过程)
	Streamed() string
}

// TurnTimingView 一轮对话的耗时分解 (面向UI的只读视图)
type TurnTimingView struct {
	TotalMs        int64 `json:"totalMs"`                  // 端到端总耗时(发请求 -> 本轮结束)
	QueueMS        int64 `json:"queueMs"`                  // Agent并发闸排队
	RouteMS        int64 `json:"routeMs"`                  // 路由耗时
	SkillMs        int64 `json:"skillMs"`                  // 读技能 + 工具合成
	PromptMs       int64 `json:"promptMs"`                 // 意图门 + system prompt + 首轮计划
	NegotiationMs  int64 `json:"negotiationMs"`            // 协商(含 plan 展开/预算)
	ApprovalMs     int64 `json:"approvalMs"`               // 人工审批等待时间
	LlmMs          int64 `json:"llmMs"`                    // 所有上游累积调用耗时
	ToolsMs        int64 `json:"toolsMs"`                  // 所有工具执行耗时
	Rounds         int   `json:"rounds"`                   // 上游调用的轮次
	ToolCalls      int   `json:"toolCalls"`                // 工具调用次数
	FirstVisibleMs int64 `json:"firstVisibleMs,omitempty"` // 首字节延迟(0=未产出)
	Failed         bool  `json:"failed,omitempty"`         // 本轮是否以错误收尾
	At             int64 `json:"at"`                       // 结束时间,Unix秒)
}

// ITimingAwareSink 将本轮的耗时分解下发
// 由 SSEPresenter实现
type ITimingAwareSink interface {
	OnTiming(timing TurnTimingView)
}

// IApprovalAwareSink 感知正在等待审批的sink
type IApprovalAwareSink interface {
	SetAwaitingApproval(awaiting bool)
}

type PlanTaskEvent struct {
	TaskID    string `json:"taskId"`             // 计划内唯一ID(与planDAG.tasks[].id对齐)
	Kind      string `json:"kind,omitempty"`     // tool/llm/check/merge
	Section   string `json:"section,omitempty"`  // 章节名
	Action    string `json:"action,omitempty"`   // tool名 / role名 /check集合名
	Label     string `json:"label"`              // 给人看的步骤名
	Status    string `json:"status"`             // pending/running/succeeded/failed
	Tries     int    `json:"tries,omitempty"`    // 已尝试过的次数
	Artifact  string `json:"artifact,omitempty"` // 本步产物
	GatePass  *bool  `json:"gatePass,omitempty"` // 契约校验结论
	ElapsedMs int64  `json:"elapsedMs,omitempty"`
	Note      string `json:"note,omitempty"` // 执行中的阶段性文案
	Error     string `json:"error,omitempty"`

	// 进度
	Done  int `json:"done,omitempty"`
	Total int `json:"total,omitempty"`
}

// IPlanTaskSink 下发结构化计划单步事件
type IPlanTaskSink interface {
	OnPlanTask(event PlanTaskEvent)
}

// IPlanApprovalSink 能把审批请求连同协商ID一起下发给客户端的sink
//
// 单独成接口而不是塞进 ISink:同步路径的 NopSink 无需实现;
// negID 是审批落库(t_approval.neg_id)与协商记录(t_negotiation_probe)关联的唯一凭据,
// 客户端点"执行/取消"时必须原样回传。
type IPlanApprovalSink interface {
	OnPlanApproval(negID, text string)
}
