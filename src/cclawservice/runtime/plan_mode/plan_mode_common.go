/**
* plan mode场景执行计划所需的参数和结构体定义
**/

package plan_mode

import (
	"context"
	"time"

	bizCommon "my.favorite/cclawservice/biz/common"
	cCommon "my.favorite/cclawservice/common"
	"my.favorite/cclawservice/common/llmproto"
	hCommon "my.favorite/cclawservice/harness/common"
	"my.favorite/cclawservice/harness/toolexecutor"
	"my.favorite/cclawservice/model/dataobject"
	chatCommon "my.favorite/cclawservice/runtime/common"
)

// NegotiationInput 协商的3，4道闸门的输入参数(协商 + spec校验 + 计划展开)
type NegotiationInput struct {
	SessionID string
	TurnID    string
	Message   string
	Sender    string          // 谁发送的
	Provider  dataobject.TLlm // LLM provider
	WorkRoot  string

	SkillID  string
	SkillDoc hCommon.SkillDocument

	SystemTools          []llmproto.Tool
	SystemToolExtraFacts map[string]string

	NegSpec bizCommon.INegotiationSpec // 由service层注入

	Sink  cCommon.ISink
	Rules toolexecutor.ToolConfigRules

	SystemToolInvoker chatCommon.ISopToolInvoker
}

// NegotiationOutput 三态语义:
//
//	Ready = true -> 参数可用,Spec 有效,可以继续展开计划
//	End = true -> 本轮已由协商给出结论(追问 / 参数不可用)
//	两者都是false -> 未进入 / 不适用 / 协商失败,调用方落回单轮直聊
type NegotiationOutput struct {
	NegID string // 表示业务意义的唯一协商ID,唯一来源于NegotiationResponse
	Ready bool
	Spec  bizCommon.ISpec

	End    bool   //表示协商是否终结
	Answer string // End = true 时作为本轮正文

	// 多目标明细
	Targets  []NegotiationTarget
	Warnings []string

	Attempt int // 协商的轮次
}

// NegotiationRequest 协商请求
type NegotiationRequest struct {
	TurnID    string
	SessionID string
	Provider  dataobject.TLlm // LLM Provider
	Question  string
	SkillId   string
	SkillName string
	SkillDesc string

	SOPSteps []string // 计划骨架摘要(每行一个步骤),只用于让模型理解"这套流程要做什么"

	Attempt int // negotiation的重试序号(从1开始)
	Round   int
	Seq     int

	WorkRoot string
	Rules    toolexecutor.ToolConfigRules

	// 业务侧实现:参数 schema / 解析 / 判定说明
	NegSpec bizCommon.INegotiationSpec

	// 协商阶段能够使用的工具,包含SKILL.md中定义的工具,以及t_tool
	SystemTools []llmproto.Tool

	// 调用系统工具时需要注入到system prompt时的额外参数
	SystemToolExtraFacts map[string]string

	Feedback  string // 上一次校验失败的说明(重试时回灌给模型)
	MaxRounds int
	Timeout   time.Duration

	// 系统工具执行的入口
	SystemToolInvoker chatCommon.ISopToolInvoker
}

// NegotiationResponse 一次协商的结果
type NegotiationResponse struct {
	NegID    string // 表示协商的结果的业务意义的ID
	Decision NegotiationDecision
	Reason   string
	Missing  []string

	Targets  []NegotiationTarget
	Warnings []string

	// 业务参数,有INegotiationSpec.DecodeParams产出
	Arg any

	Rounds    int
	ToolCalls int
	ElapsedMs int64
}

// Planned 是否应当进入plan mode模式
func (n NegotiationResponse) Planned() bool {
	return n.Decision == DecisionProceed
}

// INegotiator 协商接口
type INegotiator interface {
	Negotiate(ctx context.Context, request NegotiationRequest) (NegotiationResponse, error)
}

type NopNegotiator struct {
}

func (NopNegotiator) Negotiate(ctx context.Context, request NegotiationRequest) (NegotiationResponse, error) {
	return NegotiationResponse{
		Decision: DecisionNotApplicable,
		Reason:   "negotiator disabled",
	}, nil
}

// PlanModeEngineInput 计划执行的输入
// 并发闸、中断登记、超时的前置都在 service完成，这里只是接受参数
type PlanModeEngineInput struct {
	AgentID   string
	TurnID    string
	SessionID string

	Plan chatCommon.Plan
	Spec bizCommon.ISpec

	Sink    cCommon.ISink
	Tool    chatCommon.ISopToolInvoker // 由service层的NewSOPTurnToolInvoker创建注入
	LLM     chatCommon.ISopLLMInvoker
	Checker bizCommon.ISOPChecker
	Content bizCommon.ISopContentPolicy // 内容策略：材料摘要/标题/指令
	Result  bizCommon.ISopResultPolicy  // 结果表述策略:面向业务人员的问题标记/描述/建议

	StartAt time.Time
}

// PlanModeEngineOutput 计划执行的结果;转换成Reply由service层来完成
type PlanModeEngineOutput struct {
	Answer string // 面向用户的最终答复 (GetSOPChatResultSummary的产物）
	State  *chatCommon.PlanState
	Gaps   []chatCommon.Gap
	Waves  int
}
