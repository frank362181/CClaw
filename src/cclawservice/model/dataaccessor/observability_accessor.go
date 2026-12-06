/**
* 定义可观测事件的持久化类
**/

package dataaccessor

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	exception2 "my.favorite/cclawservice/exception"
	"my.favorite/cclawservice/model/dataobject"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/database/core"
	"my.favorite/platformutility/exception"
)

const (
	deleteBatchSize = 500
	defaultPageSize = 100
)

type IObservabilityAccessor interface {
	AppendProbes(probes []dataobject.TNegotiationProbe) error
	CountProbes(turnID string, from, to int64) (int64, error)
	ListProbes(turnID string, from, to, afterId int64, limit int) ([]*dataobject.TNegotiationProbe, error)
	DeleteProbes(beforeUnix int64) (int64, error)

	SaveApproval(approval *dataobject.TApproval) error
	CountApprovals(turnID string, from, to int64) (int64, error)
	ListApprovals(turnID string, from, to, afterId int64, limit int) ([]*dataobject.TApproval, error)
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
			{Name: "path_digest"},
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
			//"path_digest":   gorm.Expr("CASE WHEN excluded.path_digest <> '' THEN excluded.path_digest ELSE t_approval.path_digest END"),
			"path_masked":  gorm.Expr("CASE WHEN excluded.path_masked <> '' THEN excluded.path_masked ELSE t_approval.path_masked END"),
			"repeat_count": gorm.Expr("CASE WHEN excluded.kind == ? THEN t_approval.repeat_count + 1 ELSE 1 END", "tool_deny"),
		}),
	}).Create(approval).Error
}

func (db *ObservabilityAccessor) CountProbes(turnID string, from, to int64) (int64, error) {
	var n int64
	err := db.gormDb.Model(&dataobject.TNegotiationProbe{}).
		Where("turn_id = ? AND created_at > ? AND created_at <= ?", turnID, from, to).
		Count(&n).Error

	if err != nil {
		return 0, exception2.DatabaseQueryErrEx2("observability accessor:count probes failed:%s", err.Error())
	}

	return n, nil
}

func (db *ObservabilityAccessor) ListProbes(turnID string, from, to, afterId int64, limit int) ([]*dataobject.TNegotiationProbe, error) {
	if limit <= 0 {
		limit = defaultPageSize //
	}
	var rows []*dataobject.TNegotiationProbe
	err := db.gormDb.Where("turn_id = ? AND created_at > ? AND created_at <= ? AND id > ?", turnID, from, to, afterId).
		Order("id ASC").
		Limit(limit).
		Find(&rows).Error

	return rows, err
}

func (db *ObservabilityAccessor) CountApprovals(turnID string, from, to int64) (int64, error) {
	var n int64
	err := db.gormDb.Model(&dataobject.TApproval{}).
		Where("turn_id = ? AND created_at > ? AND created_at <= ?", turnID, from, to).
		Count(&n).Error

	if err != nil {
		return 0, exception2.DatabaseExecErrEx2("observability accessor:count approvals failed:%s", err.Error())
	}

	return n, nil
}

func (db *ObservabilityAccessor) ListApprovals(turnID string, from, to, afterId int64, limit int) ([]*dataobject.TApproval, error) {
	if limit <= 0 {
		limit = defaultPageSize
	}
	var rows []*dataobject.TApproval
	err := db.gormDb.Where("turn_id = ? AND created_at > ? AND created_at <= ? AND id > ?", turnID, from, to, afterId).
		Order("id ASC").
		Limit(limit).
		Find(&rows).Error

	return rows, err
}

func (db *ObservabilityAccessor) DeleteProbes(beforeUnix int64) (int64, error) {
	return db.batchDelete("t_negotiation_probe", beforeUnix)
}

func (db *ObservabilityAccessor) DeleteApprovals(beforeUnix int64) (int64, error) {
	return db.batchDelete("t_approval", beforeUnix)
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

// 分批删除
func (db *ObservabilityAccessor) batchDelete(table string, beforeUnix int64) (int64, error) {
	tableName := strings.TrimSpace(table)
	if tableName == pCommon.BlankString {
		return 0, exception2.DatabaseExecErrEx2("observability accessor: table name is blank")
	}

	var total int64
	for {
		sqlText := fmt.Sprintf(
			"DELETE FROM %s WHERE id IN (SELECT id FROM %s WHERE created_at < ? LIMIT ?)", tableName, tableName)
		result := db.gormDb.Exec(sqlText, beforeUnix, deleteBatchSize)
		if result.Error != nil {
			return total, exception2.DatabaseExecErrEx2("observability accessor: purge %s before %d, error=%s", tableName, beforeUnix, result.Error.Error())
		}

		total += result.RowsAffected
		if result.RowsAffected < int64(deleteBatchSize) {
			break
		}
	}

	return total, nil
}
