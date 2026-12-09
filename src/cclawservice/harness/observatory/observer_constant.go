/**
* 观测事件总线:业务埋点只发结构性事件,由service层注册的exporter决定落库/指标/日志
* 本文件定义observer所需的常量
*
**/

package observatory

import "time"

const (
	retentionDaemonName = "disgnostic_cleaner_daemon"

	sinkTimeout      = 200 * time.Millisecond
	outHeadMaxRunes  = 200
	maxReasonRunes   = 380
	maxPathRunes     = 200
	sensitiveRuleTag = "sensitive"

	maxObservabilityLabels = 8  // 单个指标允许最大的标签数:防误用造成高基数
	maxMetricValueRunes    = 32 // 单个标签值的最大长度
)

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

// 标签白名单:只有这些键允许进入指标
// 目的:杜绝 turn_id / session_id / neg_id / path / user等高基数值把时序库打爆
var labelAllowList = map[string]struct{}{
	"stage":      {},
	"tool":       {},
	"rule":       {},
	"kind":       {},
	"decision":   {},
	"result":     {},
	"provider":   {},
	"model":      {},
	"stream":     {},
	"mode":       {},
	"agent":      {},
	"skill":      {},
	"table":      {},
	"outlet":     {},
	"status":     {},
	"event":      {},
	"op":         {},
	"token_type": {},
}

// 明确拒绝的键:命中时直接计数,便于发现误用
var labelDenyList = map[string]struct{}{
	"turn_id":    {},
	"session_id": {},
	"neg_id":     {},
	"path":       {},
	"user":       {},
	"sender":     {},
	"task_id":    {},
	"trace_id":   {},
	"args":       {},
	"out":        {},
}
