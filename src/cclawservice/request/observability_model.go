/**
* 客观性相关的请求/响应对象类型定义
**/

package request

import "my.favorite/cclawservice/model/dataobject"

type DiagnosticRequest struct {
	TurnId string `json:"turnId"`
	From   int64  `json:"from"` // 表示查询的开始时间
	To     int64  `json:"to"`   // 表示查询的结束时间
}

type DiagnosticResponse struct {
	TurnId    string                          `json:"turnId"`
	Probes    []*dataobject.TNegotiationProbe `json:"probes"`
	Approvals []*dataobject.TApproval         `json:"approvals"`
}
