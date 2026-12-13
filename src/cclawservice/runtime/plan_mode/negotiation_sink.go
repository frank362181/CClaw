package plan_mode

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	bizCommon "my.favorite/cclawservice/biz/common"
	"my.favorite/cclawservice/common"
	chatCommon "my.favorite/cclawservice/runtime/common"
	pCommon "my.favorite/platformutility/common"
)

type NegotiationEventSink struct {
	sink    common.ISink
	content bizCommon.ISopContentPolicy

	total int
	done  atomic.Int64

	// 步骤开始时间:给前端算"这一步实际跑了多久"(一次事件全给,前端不必配对两次事件)
	startMu   sync.Mutex
	startedAt map[string]time.Time
}

var _ chatCommon.IPlanEventSink = (*NegotiationEventSink)(nil)

func NewNegotiationEventSink(sink common.ISink, total int, content bizCommon.ISopContentPolicy) *NegotiationEventSink {
	if sink == nil {
		sink = common.NopSink{}
	}

	return &NegotiationEventSink{
		sink:      sink,
		content:   bizCommon.GetContentPolicy(content),
		total:     total,
		startedAt: make(map[string]time.Time, total),
	}
}

func (sink *NegotiationEventSink) OnTask(task chatCommon.PlanTask, state chatCommon.PlanTaskState) {
	label := GetTaskLabel(sink.content, task)
	doneCount := int(sink.done.Load())

	// gatePass 三态：只在终态下发。运行中/心跳若发 false，前端会把"还没校验"误读成"校验失败"；
	// 而不发（nil + omitempty）与 false 必须能区分 —— 这正是用 *bool 的原因。
	var gatePass *bool
	if IsTerminal(state.Status) {
		gatePass = new(state.GatePass)
	}

	switch state.Status {
	case chatCommon.StatusRunning:
		text := label + "执行中..."
		if note := strings.TrimSpace(state.Note); note != pCommon.BlankString {
			text = note
		}
		sink.sink.OnStatus(common.ChatStatusPlanTaskRunning, text)
	case chatCommon.StatusSucceeded:
		doneCount = int(sink.done.Add(1))
		sink.sink.OnStatus(common.ChatStatusPlanTaskDone, fmt.Sprintf("%s 完成 (%d / %d)", label, doneCount, sink.total))
	case chatCommon.StatusDegraded:
		// 与succeeded一样推进进度,但文案与状态码区分开
		doneCount = int(sink.done.Add(1))
		sink.sink.OnStatus(common.ChatStatusPlanDegraded, fmt.Sprintf("%s 降级 (%d / %d)", label, doneCount, sink.total))
	case chatCommon.StatusBlocked, chatCommon.StatusSkipped, chatCommon.StatusCanceled:
		sink.sink.OnStatus(common.ChatStatusPlanTaskSkipped, label+"跳过")
	case chatCommon.StatusFailed, chatCommon.StatusTimeout:
		sink.sink.OnNotice(common.ChatNoticeError, fmt.Sprintf("%s 失败:%s", label, state.Err))
	}

	taskSink, ok := sink.sink.(common.IPlanTaskSink)
	if !ok {
		return
	}

	taskSink.OnPlanTask(common.PlanTaskEvent{
		TaskID:    task.ID,
		Kind:      task.Kind.String(),
		Section:   task.Section,
		Action:    task.Action,
		Label:     label,
		Status:    state.Status,
		Tries:     state.Tries,
		Artifact:  state.Artifact,
		GatePass:  gatePass,
		ElapsedMs: sink.getElapsed(task.ID, state.Status),
		Note:      strings.TrimSpace(state.Note),
		Error:     strings.TrimSpace(state.Err),
		Done:      doneCount,
		Total:     sink.total,
	})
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

func (sink *NegotiationEventSink) getElapsed(taskID, status string) int64 {
	sink.startMu.Lock()
	defer sink.startMu.Unlock()

	if status == chatCommon.StatusRunning {
		if _, ok := sink.startedAt[taskID]; !ok {
			sink.startedAt[taskID] = pCommon.GetDatetimeUtilityInstance().GetNow()
		}

		return 0
	}

	begin, ok := sink.startedAt[taskID]
	if !ok {
		return 0
	}

	delete(sink.startedAt, taskID) // 终态回收
	return pCommon.MilliDiff(begin)
}
