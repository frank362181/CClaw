/**
* sop 事件调用
**/

package plan_mode

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"

	cCommon "my.favorite/cclawservice/common"
	"my.favorite/cclawservice/common/llmproto"
	"my.favorite/cclawservice/harness/toolexecutor"
	chatCommon "my.favorite/cclawservice/runtime/common"
	pCommon "my.favorite/platformutility/common"
)

const (
	// 错误时返回的最大的错误长度
	planToolInvokerErrorDetailMaxRunes = 512
)

type SopTurnToolInvoker struct {
	root         *chatCommon.TurnState
	sink         cCommon.ISink
	rules        toolexecutor.ToolConfigRules
	toolExecutor toolexecutor.IToolExecutedWrapper
	seq          atomic.Int64
}

var _ chatCommon.ISopToolInvoker = (*SopTurnToolInvoker)(nil)

func NewSOPTurnToolInvoker(root *chatCommon.TurnState, sink cCommon.ISink, rules toolexecutor.ToolConfigRules) *SopTurnToolInvoker {
	if sink == nil {
		sink = cCommon.NopSink{}
	}
	return &SopTurnToolInvoker{
		root:         root,
		sink:         sink,
		rules:        rules,
		toolExecutor: toolexecutor.NewRoundExecutorSerial(toolexecutor.GetSimpleScriptExecutor()),
	}
}

func (v *SopTurnToolInvoker) InvokeTask(ctx context.Context, negID, sessionId, taskId, toolName string, args map[string]string) (string, error) {
	payload, err := pCommon.MarshalJson(args)
	if err != nil {
		return pCommon.BlankString, fmt.Errorf("tool invoker: failed to marshal args: %w", err)
	}

	return v.invokeRaw(ctx, negID, sessionId, taskId, toolName, payload)
}

func (v *SopTurnToolInvoker) InvokeRaw(ctx context.Context, negID, sessionId, toolName, argsJson string) (string, error) {
	return v.invokeRaw(ctx, negID, sessionId, pCommon.BlankString, toolName, argsJson)
}

func (v *SopTurnToolInvoker) Invoke(ctx context.Context, negID, sessionId, toolName string, args map[string]string) (string, error) {
	payload, err := pCommon.MarshalJson(args)
	if err != nil {
		return pCommon.BlankString, fmt.Errorf("tool invoker: failed to marshal args: %w", err)
	}

	return v.InvokeRaw(ctx, negID, sessionId, toolName, payload)
}

func (v *SopTurnToolInvoker) invokeRaw(ctx context.Context, negID, sessionId, taskID, toolName, argsJson string) (string, error) {
	seq := int(v.seq.Add(1))
	taskToolSink := taskToolSink{inner: v.sink, taskID: taskID}
	outcomes := v.toolExecutor.RunAll(ctx, v.root.NewToolEnv(v.rules), sessionId, []toolexecutor.ToolInvocation{{
		Seq: seq,
		Call: llmproto.ToolCall{
			ID:   fmt.Sprintf("plan-%s", negID),
			Type: "function",
			Function: llmproto.ToolCallFunction{
				Name:      toolName,
				Arguments: argsJson,
			},
		},
	}}, taskToolSink, v.root.Ledger)

	if len(outcomes) == 0 {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return pCommon.BlankString, fmt.Errorf("tool invoker:%s not executed: %w", toolName, ctxErr)
		}
		return pCommon.BlankString, fmt.Errorf("tool invoker: no outcomes: %v", outcomes)
	}

	// 补发执行路径:补充只发 running,done/error原本只有普通工具(tool_looper)
	for _, outcome := range outcomes {
		phase := cCommon.ChatToolEventDone
		detail := pCommon.BlankString
		if outcome.Failed() {
			phase = cCommon.ChatToolEventError
			detail = pCommon.TruncateRunes(strings.TrimSpace(outcome.Full), planToolInvokerErrorDetailMaxRunes, cCommon.TruncatedMarker)
		}

		v.sink.OnTool(cCommon.ToolEvent{
			Phase:  phase,
			Seq:    outcome.Seq,
			Name:   outcome.Name,
			Detail: detail,
			TaskID: taskID, // 带上taskID
		})
	}

	if outcomes[0].Failed() {
		err := truncateFailure(outcomes[0])
		if err != nil && strings.Contains(err.Error(), "output exceeds") {
			err = fmt.Errorf("%w（脚本输出了完整 JSON；请在 SKILL.md 该步 args 里加 emit_stdout:false，"+
				"或让脚本只回执落盘路径与概要）", err)
		}
		return pCommon.BlankString, err
	}

	if strings.TrimSpace(outcomes[0].Full) == pCommon.BlankString {
		return pCommon.BlankString, fmt.Errorf("tool invoker: %s produce no outcome", toolName)
	}

	return outcomes[0].Full, nil
}

func truncateFailure(outcome toolexecutor.ToolOutcome) error {
	if outcome.Reason == nil {
		return nil
	}
	detail := strings.TrimSpace(outcome.Full)
	if detail == pCommon.BlankString {
		return outcome.Reason
	}

	return fmt.Errorf("%w | script output: %s", outcome.Reason,
		pCommon.TruncateRunes(detail, planToolInvokerErrorDetailMaxRunes, cCommon.TruncatedMarker))
}
