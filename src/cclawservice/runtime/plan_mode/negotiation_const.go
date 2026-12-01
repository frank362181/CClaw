/**
* 对用户输入问题进行意图识别,根据识别结果进行简单一轮问题回复,还会通过Plan Mode进行问答
*
* 职责边界(参见 document/multi-agent协作实现方案.md)
*	- 模型:决定 decision + 填 spec
*	- 校验器(biz):否决不可用的spec
*	- 本文见只是描述"协商的结果长什么样",不含任何决策
**/

package plan_mode

type NegotiationDecision string // 协商结论
const (
	DecisionProceed        NegotiationDecision = "proceed"            // 执行本技能的SOP
	DecisionNeedMoreInfo   NegotiationDecision = "need_more_info"     // 信息不足,需要用户补充
	DecisionNotApplicable  NegotiationDecision = "not_applicable"     // 仅询问本技能/工具的用法,不需要走plan mode
	DecisionValidateFailed NegotiationDecision = "validate_failed"    // 校验多次失败
	DecisionFailed         NegotiationDecision = "negotiation_failed" // 协商本轮失败(超时/未表态/上游错误)
)

const (
	NegotiationResultNoReasonProvide = "no reason provider" // 未提供原因
	NegotiationResultRoundsExhausted = "negotiation rounds exhausted"
)

func (d NegotiationDecision) Valid() bool {
	switch d {
	case DecisionProceed, DecisionNeedMoreInfo, DecisionNotApplicable,
		DecisionValidateFailed, DecisionFailed:
		return true
	default:
		return false
	}
}
