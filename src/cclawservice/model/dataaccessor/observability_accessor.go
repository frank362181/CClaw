/**
* 定义可观测事件的持久化类
**/

package dataaccessor

import (
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	exception2 "my.favorite/cclawservice/exception"
	"my.favorite/cclawservice/model/dataobject"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/database/core"
	"my.favorite/platformutility/exception"
)

type IObservabilityAccessor interface {
	AppendProbes(probes []dataobject.TNegotiationProbe) error
	SaveApproval(approval *dataobject.TApproval) error
	ListProbes(turnID string, from, to int64) ([]*dataobject.TNegotiationProbe, error)
	ListApprovals(turnID string, from, to int64) ([]*dataobject.TApproval, error)

	// DeleteProbes 清理diagnostics的函数
	DeleteProbes(beforeUnix int64) (int64, error)
	DeleteApprovals(beforeUnix int64) (int64, error)
	CountPendingApprovals(beforeUnix int64) (int64, error)
}

type ObservabilityAccessor struct {
	BaseAccessor

	gormDb *gorm.DB
}

var observabilityAccessor = pCommon.GetSingleton(func() *ObservabilityAccessor {
	return &ObservabilityAccessor{}
}).Instance()

func GetObservabilityAccessor(db core.IBaseDatabase) (IObservabilityAccessor, error) {
	if db == nil {
		return nil, exception.ParameterEmptyErrorEx("ObservabilityAccessor:database is nil")
	}

	gormDb, ok := db.(*core.GormDatabase)
	if !ok {
		return nil, exception.UnsupportedExceptionErrorEx2("ObservabilityAccessor:unsupported db type[%s]", db.GetAccessorType())
	}

	observabilityAccessor.db = db
	observabilityAccessor.gormDb = gormDb.GetDB()
	return observabilityAccessor, nil
}

func (db *ObservabilityAccessor) AppendProbes(probes []dataobject.TNegotiationProbe) error {
	if len(probes) == 0 {
		return nil
	}

	return db.gormDb.CreateInBatches(probes, 32).Error
}

func (db *ObservabilityAccessor) SaveApproval(approval *dataobject.TApproval) error {
	if approval == nil || strings.TrimSpace(approval.TurnId) == pCommon.BlankString {
		return nil
	}

	return db.gormDb.Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "turn_id"}, {Name: "kind"}, {Name: "attempt"},
			{Name: "tool"}, {Name: "rule"},
		},
		DoUpdates: clause.Assignments(map[string]any{
			"neg_id":        gorm.Expr("excluded.neg_id"),
			"session_id":    gorm.Expr("excluded.session_id"),
			"stage":         gorm.Expr("excluded.stage"),
			"requested_at":  gorm.Expr("excluded.requested_at"),
			"decided_at":    gorm.Expr("excluded.decided_at"),
			"decision":      gorm.Expr("excluded.decision"),
			"waited_ms":     gorm.Expr("excluded.waited_ms"),
			"warning_count": gorm.Expr("excluded.warning_count"),
			"sensitive":     gorm.Expr("excluded.sensitive"),
			"reason":        gorm.Expr("excluded.reason"),
			"repeat_count": gorm.Expr("CASE WHEN excluded.kind == ? THEN t_approval.repeat_count + 1 ELSE 1 END",
				"tool_deny"),
		}),
	}).Create(approval).Error
}

func (db *ObservabilityAccessor) ListProbes(turnID string, from, to int64) ([]*dataobject.TNegotiationProbe, error) {
	var rows []*dataobject.TNegotiationProbe
	err := db.gormDb.Where("turn_id = ? AND created_at > ? AND created_at <= ?", turnID, from, to).Order("id ASC").Find(&rows).Error

	return rows, err
}

func (db *ObservabilityAccessor) ListApprovals(turnID string, from, to int64) ([]*dataobject.TApproval, error) {
	var rows []*dataobject.TApproval
	err := db.gormDb.Where("turn_id = ? AND created_at > ? AND created_at <= ?", turnID, from, to).Order("id ASC").Find(&rows).Error

	return rows, err
}

func (db *ObservabilityAccessor) DeleteProbes(beforeUnix int64) (int64, error) {
	result := db.gormDb.Where("created_at < ?", beforeUnix).
		Delete(&dataobject.TNegotiationProbe{})

	if result.Error != nil {
		return 0, exception2.DatabaseExecErrEx2("observability accessor: delete probes before %d ,error %s", beforeUnix, result.Error.Error())
	}

	return result.RowsAffected, nil
}

func (db *ObservabilityAccessor) DeleteApprovals(beforeUnix int64) (int64, error) {
	result := db.gormDb.Where("created_at < ?", beforeUnix).
		Delete(&dataobject.TApproval{})
	if result.Error != nil {
		return 0, exception2.DatabaseExecErrEx2("observability accessor: delete approvals before %d ,error %s", beforeUnix, result.Error.Error())
	}

	return result.RowsAffected, nil
}

func (db *ObservabilityAccessor) CountPendingApprovals(beforeUnix int64) (int64, error) {
	var n int64
	err := db.gormDb.Model(&dataobject.TApproval{}).
		Where("decision = ? AND created_at < ?", "pending", beforeUnix).
		Count(&n).Error

	if err != nil {
		return 0, exception2.DatabaseExecErrEx2("observability accessor,count pending error=%s", err.Error())
	}

	return n, nil
}
