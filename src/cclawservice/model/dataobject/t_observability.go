/**
* 可观测性相关的三张表(协商 / 审批 / 审计)
* 设计原则:
*	只存指纹与摘要,不存原文(防PII),不在标签里放高基数值
*
**/

package dataobject

type TNegotiationProbe struct {
	Id         int64  `gorm:"column:id;primaryKey" json:"Id"`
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
	Id           int64  `gorm:"column:id;primaryKey" json:"Id"`
	SessionId    string `gorm:"column:session_id" json:"SessionId"`
	TurnId       string `gorm:"column:turn_id" json:"TurnId"`
	Kind         string `gorm:"column:kind" json:"Kind"`
	RequestedAt  int64  `gorm:"column:requested_at" json:"RequestedAt"`
	DecidedAt    int64  `gorm:"column:decided_at" json:"DecidedAt"`
	Decision     string `gorm:"column:decision" json:"Decision"`
	WaitedMs     int64  `gorm:"column:waited_ms" json:"WaitedMs"`
	OperatorHash string `gorm:"column:operator_hash" json:"OperatorHash"`
	TaskCount    int    `gorm:"column:task_count" json:"TaskCount"`
	WaveCount    int    `gorm:"column:wave_count" json:"WaveCount"`
	WarningCount int    `gorm:"column:warning_count" json:"WarningCount"`
	Reason       string `gorm:"column:reason" json:"Reason"`
	CreatedAt    int64  `gorm:"column:created_at" json:"CreatedAt"`
}

func (TApproval) TableName() string { return "t_approval" }

type TAuditDeny struct {
	Id           int64  `gorm:"column:id;primaryKey" json:"Id"`
	TurnId       string `gorm:"column:turn_id" json:"TurnId"`
	SessionId    string `gorm:"column:session_id" json:"SessionId"`
	Attempt      int    `gorm:"column:attempt" json:"Attempt"` // 0 表示非协商值
	OperatorHash string `gorm:"column:operator_hash" json:"OperatorHash"`
	Stage        string `gorm:"column:stage" json:"Stage"`
	Tool         string `gorm:"column:tool" json:"Tool"`
	Rule         string `gorm:"column:rule" json:"Rule"`
	PathDigest   string `gorm:"column:path_digest" json:"PathDigest"`
	PathMasked   string `gorm:"column:path_masked" json:"PathMasked"`
	Reason       string `gorm:"column:reason" json:"Reason"`
	Sensitive    bool   `gorm:"column:sensitive" json:"Sensitive"`
	CreatedAt    int64  `gorm:"column:created_at" json:"CreatedAt"`
}

func (TAuditDeny) TableName() string { return "t_audit_deny" }
