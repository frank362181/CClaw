/**
* 给工具执行时"打上步骤标签和UI端显示"
*
* plan mode下每个工具调用都属于某个plan task,但执行器只是知道被调用了一次,
* 并不知道它服务于哪一步--因此只能将事件发送给sink
*
* 这里将原来的sink包装一层,其他的都不需要改
**/

package plan_mode

import (
	"my.favorite/cclawservice/common"
	pCommon "my.favorite/platformutility/common"
)

type taskToolSink struct {
	inner  common.IToolEventSink
	taskID string
}

var _ common.IToolEventSink = taskToolSink{}

func (s taskToolSink) OnTool(event common.ToolEvent) {
	if s.taskID != pCommon.BlankString {
		event.TaskID = s.taskID
	}

	if s.inner != nil {
		s.inner.OnTool(event)
	}
}
