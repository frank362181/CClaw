/**
* 观测事件总线:业务埋点只发结构性事件,由service层注册的exporter决定落库/指标/日志
* 本文件定义observer所需的常量
*
**/

package observatory

type InteractiveApprovalType string

const (
	InteractiveApprovalLocate InteractiveApprovalType = "locate" // 从用户的question中先识别时的确认
	InteractiveApprovalPlan   InteractiveApprovalType = "plan"
)

type ProbeOutcome string

const (
	ProbeOutcomeOK               ProbeOutcome = "ok"
	ProbeOutcomeDenied           ProbeOutcome = "denied"
	ProbeOutcomeTerminalRejected ProbeOutcome = "terminal_rejected" // 终止轮,拒绝再次探测
	ProbeOutcomeError            ProbeOutcome = "error"
)

const (
	StageNegotiation = "negotiation"
	StageExecution   = "execution"
	StageApproval    = "approval"
)

type ApprovalDecision string

const (
	ApprovalDecisionApproved    ApprovalDecision = "approved"
	ApprovalDecisionRejected    ApprovalDecision = "rejected"
	ApprovalDecisionTimeout     ApprovalDecision = "timeout"
	ApprovalDecisionClientGone  ApprovalDecision = "client_gone"
	ApprovalDecisionInterrupted ApprovalDecision = "interrupted"
	ApprovalDecisionPending     ApprovalDecision = "pending"   // 已请求,未决策
	ApprovalDecisionNoWaiter    ApprovalDecision = "no_waiter" // 超时后用户才点按钮
)
