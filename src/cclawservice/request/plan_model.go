/**
* 定义与工作台相关的请求与相应的数据模型
*
**/

package request

import "encoding/json"

// PlanResultRequest 用于查询结果的请求参数
type PlanResultRequest struct {
	Offset int `json:"offset"` // 开始获取的位置
	Limit  int `json:"limit"`  // 最多返回的条数
}

// PlanNodeState 计划中任务的运行状态
type PlanNodeState struct {
	Status    string `json:"status"`
	Tries     int    `json:"tries,omitempty"`
	Artifact  string `json:"artifact,omitempty"`
	GatePass  bool   `json:"gatePass"`
	ElapsedMs int64  `json:"elapsedMs,omitempty"`
	ToolCalls int64  `json:"toolCalls,omitempty"`
	Error     string `json:"error,omitempty"`
	Section   string `json:"section,omitempty"`
	Kind      string `json:"kind,omitempty"`
}

// PlanResultResponse 一条尽职调查结果
type PlanResultResponse struct {
	TurnId        string                   `json:"turnId"`
	SessionId     string                   `json:"sessionId,omitempty"`
	NegId         string                   `json:"negId,omitempty"`
	ArchiveNo     string                   `json:"archiveNo,omitempty"`
	Debtor        string                   `json:"debtor"`
	LoanAmount    *float64                 `json:"loanAmount"`    //贷款总额
	DefaultAmount *float64                 `json:"defaultAmount"` // 违约金额
	CreatedAt     int64                    `json:"createdAt"`     // Unix 秒
	Status        string                   `json:"status"`
	DAG           json.RawMessage          `json:"dag,omitempty"` // planDAG
	NodeStates    map[string]PlanNodeState `json:"nodeStates,omitempty"`
	ReportPath    string                   `json:"reportPath,omitempty"`
	ReportName    string                   `json:"reportName,omitempty"`
}
