/**
* 客观性相关的请求/响应对象类型定义
**/

package request

import "my.favorite/cclawservice/model/dataobject"

type DiagnosticRequest struct {
	TurnId  string `json:"turnId"`
	From    int64  `json:"from"` // 表示查询的开始时间
	To      int64  `json:"to"`   // 表示查询的结束时间
	Kind    string `json:"kind"`
	AfterId int64  `json:"afterId"` // 开始的记录ID 编号,default = 0
	Limit   int    `json:"limit"`   // 每页大小
	MaxRows int64  `json:"maxRows"`
}

type DiagnosticResponse struct {
	TurnId    string                          `json:"turnId"`
	From      int64                           `json:"from"` // 实际生效的开始时间
	To        int64                           `json:"to"`   // 实际生效的结束时间
	Probes    []*dataobject.TNegotiationProbe `json:"probes"`
	Approvals []*dataobject.TApproval         `json:"approvals"`
}

// DiagnosticExportTaskRequest 导出任务的查询/取消/下载 入参数
type DiagnosticExportTaskRequest struct {
	TaskId string `json:"taskId"`
}

type DiagnosticExportTaskResponse struct {
	TaskId   string `json:"taskId"`
	Status   string `json:"status"`
	Progress int    `json:"progress"`
}
