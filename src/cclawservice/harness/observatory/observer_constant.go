/**
* 观测事件总线:业务埋点只发结构性事件,由service层注册的exporter决定落库/指标/日志
* 本文件定义observer所需的常量
*
**/

package observatory

type ProbeOutcome string

const (
	ProbeOutcomeOK               ProbeOutcome = "ok"
	ProbeOutcomeDenied           ProbeOutcome = "denied"
	ProbeOutcomeTerminalRejected ProbeOutcome = "terminal_rejected" // 终止轮,拒绝再次探测
	ProbeOutcomeError            ProbeOutcome = "error"
)

type NegotiationDecision string

const (
	NegotiationDecisionProceed        NegotiationDecision = "proceed"
	NegotiationDecisionNeedMoreInfo   NegotiationDecision = "need_more_info"
	NegotiationDecisionNotApplicable  NegotiationDecision = "not_applicable"
	NegotiationDecisionFailed         NegotiationDecision = "failed"
	NegotiationDecisionValidateFailed NegotiationDecision = "validate_failed"
)

type ApprovalDecision string

const (
	ApprovalDecisionApproved    ApprovalDecision = "approved"
	ApprovalDecisionRejected    ApprovalDecision = "rejected"
	ApprovalDecisionTimeout     ApprovalDecision = "timeout"
	ApprovalDecisionClientGone  ApprovalDecision = "client_gone"
	ApprovalDecisionInterrupted ApprovalDecision = "interrupted"
	ApprovalDecisionNoWaiter    ApprovalDecision = "no_waiter" // 超时后用户才点按钮
)

const (
	StageNegotiation = "negotiation"
	StageExecution   = "execution"
)
