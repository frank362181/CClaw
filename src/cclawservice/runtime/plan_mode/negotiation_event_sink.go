package plan_mode

import (
	"fmt"
	"strings"
	"sync/atomic"

	"my.favorite/cclawservice/common"
	chatCommon "my.favorite/cclawservice/runtime/common"
	pCommon "my.favorite/platformutility/common"
)

type NegotiationEventSink struct {
	sink common.ISink

	total int
	done  atomic.Int64
}

var _ chatCommon.IPlanEventSink = (*NegotiationEventSink)(nil)

func NewNegotiationEventSink(sink common.ISink, total int) *NegotiationEventSink {
	if sink == nil {
		sink = common.NopSink{}
	}

	return &NegotiationEventSink{
		sink:  sink,
		total: total,
	}
}

func (sink *NegotiationEventSink) OnTask(task chatCommon.PlanTask, state chatCommon.PlanTaskState) {
	label := GetTaskLabel(task)

	switch state.Status {
	case chatCommon.StatusRunning:
		text := label + "执行中..."
		if note := strings.TrimSpace(state.Note); note != pCommon.BlankString {
			text = note
		}
		sink.sink.OnStatus(common.ChatStatusPlanTaskRunning, text)
	case chatCommon.StatusSucceeded:
		sink.sink.OnStatus(common.ChatStatusPlanTaskDone, fmt.Sprintf("%s 完成 (%d / %d)", label, sink.done.Add(1), sink.total))
	case chatCommon.StatusBlocked, chatCommon.StatusSkipped, chatCommon.StatusCanceled:
		sink.sink.OnStatus(common.ChatStatusPlanTaskSkipped, label+"跳过")
	case chatCommon.StatusFailed, chatCommon.StatusTimeout:
		sink.sink.OnNotice(common.ChatNoticeError, fmt.Sprintf("%s 失败:%s", label, state.Err))
	}
}

func (sink *NegotiationEventSink) OnGate(task chatCommon.PlanTask, gaps []chatCommon.Gap) {
	for _, gap := range gaps {
		code := common.ChatNoticeIncomplete
		if gap.Severity == chatCommon.SeverityFail {
			code = common.ChatNoticeError
		}

		sink.sink.OnNotice(code, fmt.Sprintf("校验 %s:%s", gap.Code, gap.Detail))
	}
}
