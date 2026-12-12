package common

import (
	"fmt"
	"strings"

	cCommon "my.favorite/cclawservice/common"
	"my.favorite/cclawservice/common/llmproto"
	selfException "my.favorite/cclawservice/exception"
	"my.favorite/cclawservice/harness/toolexecutor"
	pCommon "my.favorite/platformutility/common"
)

// Request 构造本轮的一次上游请求
func (t *TurnState) Request(tools []llmproto.Tool, choice string) llmproto.LlmRequest {
	return llmproto.LlmRequest{
		Messages:   t.messages, // 切片头拷贝,后续append不会影响已传入的请求
		Tools:      tools,
		ToolChoice: choice,
		Streamed:   t.Streamed,
	}
}

// Seed 注入装配好的初始消息序列(system + 历史 + 本轮用户消息)
func (t *TurnState) Seed(messages []llmproto.ChatMessage) {
	t.messages = make([]llmproto.ChatMessage, len(messages))
	copy(t.messages, messages)
}

func (t *TurnState) Messages() []llmproto.ChatMessage {
	return t.messages
}

func (t *TurnState) AppendAssistant(r llmproto.LlmReply) {
	t.messages = append(t.messages, BuildAssistantMessage(r.Content, r.ToolCalls))
}

func (t *TurnState) AppendToolResult(callId string, body string) error {
	if strings.TrimSpace(callId) == pCommon.BlankString {
		return selfException.ToolExecutionMisMatchedKind.Newf("tool result without call id: scope=%s, tools=%d, body=%s",
			t.Scoped(), len(t.VisibleTools), pCommon.TruncateRunes(body, 200, cCommon.TruncatedMarker),
		)
	}
	t.messages = append(t.messages, BuildToolMessage(callId, body))
	return nil
}

// RecordOutcomes 收集本轮工具结果(收尾时交给 Journal落库)
func (t *TurnState) RecordOutcomes(outcomes []toolexecutor.ToolOutcome) {
	t.outcomes = append(t.outcomes, outcomes...)
}

func (t *TurnState) IsStreamed() bool {
	return t.Streamed
}

func (t *TurnState) SetStreamed(isStreamed bool) {
	t.Streamed = isStreamed
}

func (t *TurnState) Scoped() string {
	if t.Scope != "" {
		return t.Scope
	}

	t.Scope = fmt.Sprintf("agent=%s,turn=%s", t.Agent.AgentId, t.Cmd.TurnID)
	return t.Scope
}

func (t *TurnState) NewToolEnv(rules toolexecutor.ToolConfigRules) toolexecutor.ToolEnv {
	env := toolexecutor.NewToolEnv(t.Scripts, t.WorkRoot, t.Scoped(), t.Cmd.SessionId, t.Cmd.TurnID, t.Cmd.Sender, rules)
	return env
}

func (t *TurnState) Outcomes() []toolexecutor.ToolOutcome {
	return t.outcomes
}
