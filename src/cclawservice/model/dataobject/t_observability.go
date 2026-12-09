/**
* 可观测性相关的三张表(协商 / 审批 / 审计)
* 设计原则:
*	只存指纹与摘要,不存原文(防PII),不在标签里放高基数值
*
**/

package dataobject

type TNegotiationProbe struct {
	Id         int64  `gorm:"column:id;primaryKey" json:"Id"`
	ComCode    string `gorm:"column:com_code" json:"ComCode"`
	NegID      string `gorm:"column:neg_id" json:"NegID"`
	SessionId  string `gorm:"column:session_id" json:"SessionId"`
	TurnId     string `gorm:"column:turn_id" json:"TurnId"`
	Attempt    int    `gorm:"column:attempt" json:"Attempt"`
	Round      int    `gorm:"column:round" json:"Round"`
	MaxRounds  int    `gorm:"column:max_rounds" json:"MaxRounds"`
	Seq        int    `gorm:"column:seq" json:"Seq"`
	Tool       string `gorm:"column:tool" json:"Tool"`
	ArgsDigest string `gorm:"column:args_digest" json:"ArgsDigest"`
	ArgsBytes  int    `gorm:"column:args_bytes" json:"ArgsBytes"`
	Outcome    string `gorm:"column:outcome" json:"Outcome"`
	ElapsedMs  int64  `gorm:"column:elapsed_ms" json:"ElapsedMs"`
	OutBytes   int    `gorm:"column:out_bytes" json:"OutBytes"`
	OutDigest  string `gorm:"column:out_digest" json:"OutDigest"`
	OutHead    string `gorm:"column:out_head" json:"OutHead"`
	Rule       string `gorm:"column:rule" json:"Rule"`
	CreatedAt  int64  `gorm:"column:created_at" json:"CreatedAt"`
}

func (TNegotiationProbe) TableName() string { return "t_negotiation_probe" }

type TApproval struct {
	Id        int64  `gorm:"column:id;primaryKey" json:"Id"`
	ComCode   string `gorm:"column:com_code" json:"ComCode"`
	NegID     string `gorm:"column:neg_id" json:"NegId"`
	SessionId string `gorm:"column:session_id" json:"SessionId"`
	TurnId    string `gorm:"column:turn_id" json:"TurnId"`
	Sender    string `gorm:"column:sender" json:"Sender"`
	Kind      string `gorm:"column:kind" json:"Kind"`
	Attempt   int    `gorm:"column:attempt" json:"Attempt"`
	Stage     string `gorm:"column:stage" json:"Stage"`

	Tool        string `gorm:"column:tool" json:"Tool"`
	RequestedAt int64  `gorm:"column:requested_at" json:"RequestedAt"`
	DecidedAt   int64  `gorm:"column:decided_at" json:"DecidedAt"`
	Decision    string `gorm:"column:decision" json:"Decision"`
	WaitedMs    int64  `gorm:"column:waited_ms" json:"WaitedMs"`

	WarningCount int `gorm:"column:warning_count" json:"WarningCount"`

	//同一(turn,kind,attempt,tool,rule,path)内的重复次数 1 = 首次,> 1表示多次
	RepeatCount int `gorm:"column:repeat_count" json:"RepeatCount"`

	Rule      string `gorm:"column:rule" json:"Rule"`
	Sensitive bool   `gorm:"column:sensitive" json:"Sensitive"`
	Reason    string `gorm:"column:reason" json:"Reason"`

	// 拒绝审计的路径双列
	PathDigest string `gorm:"column:path_digest" json:"PathDigest"`
	PathMasked string `gorm:"column:path_masked" json:"PathMasked"`

	CreatedAt int64 `gorm:"column:created_at" json:"CreatedAt"`
}

func (TApproval) TableName() string { return "t_approval" }

// TExportTask 导出任务持久化视图(与 service.ExportTask 的导出字段一一对应)
type TExportTask struct {
	TaskID    string `gorm:"column:task_id;primaryKey" json:"TaskID"`
	ComCode   string `gorm:"column:com_code;index" json:"ComCode"`
	Owner     string `gorm:"column:owner;index" json:"Owner"`
	TurnID    string `gorm:"column:turn_id" json:"TurnID"`
	Kind      string `gorm:"column:kind" json:"Kind"`
	From      int64  `gorm:"column:from_ts" json:"From"`
	To        int64  `gorm:"column:to_ts" json:"To"`
	MaxRows   int64  `gorm:"column:max_rows" json:"MaxRows"`
	Status    string `gorm:"column:status;index" json:"Status"`
	Stage     string `gorm:"column:stage" json:"Stage"`
	Progress  int    `gorm:"column:progress" json:"Progress"`
	TotalRows int64  `gorm:"column:total_rows" json:"TotalRows"`
	Written   int64  `gorm:"column:written" json:"Written"`
	Bytes     int64  `gorm:"column:bytes" json:"Bytes"`
	Truncated bool   `gorm:"column:truncated" json:"Truncated"`
	FileName  string `gorm:"column:file_name" json:"FileName"`
	Error     string `gorm:"column:error" json:"Error"`

	CreatedAt  int64 `gorm:"column:created_at" json:"CreatedAt"`
	UpdatedAt  int64 `gorm:"column:updated_at" json:"UpdatedAt"`
	FinishedAt int64 `gorm:"column:finished_at" json:"FinishedAt"`
}

func (t *TExportTask) TableName() string { return "t_export_task" }
