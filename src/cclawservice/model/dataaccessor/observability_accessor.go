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
	"my.favorite/platformutility/database"
	"my.favorite/platformutility/database/core"
	"my.favorite/platformutility/exception"
)

const (
	deleteBatchSize = 500
	defaultPageSize = 100
)

type IObservabilityAccessor interface {
	AppendProbes(probes []dataobject.TNegotiationProbe) error
	CountProbes(comCode, turnID string, from, to int64) (int64, error)
	ListProbes(comCode, turnID string, from, to, afterId int64, limit int) ([]*dataobject.TNegotiationProbe, error)
	DeleteProbes(beforeUnix int64) (int64, error)

	SaveApproval(approval *dataobject.TApproval) error

	// FailStagePending 把超时仍未裁决的pending行收敛为终态,避免影响返回的行数
	FailStagePending(beforeUnix int64, decision string) (int64, error)

	CountApprovals(comCode, turnID string, from, to int64) (int64, error)
	ListApprovals(comCode, turnID string, from, to, afterId int64, limit int) ([]*dataobject.TApproval, error)
	DeleteApprovals(beforeUnix int64) (int64, error)
	CountPendingApprovals(beforeUnix int64) (int64, error)

	// SaveExportTask 下载任务的持久化和管理方法
	SaveExportTask(task *dataobject.TExportTask) error
	ListExportTasks(createdAfter int64, limit int) ([]*dataobject.TExportTask, error)
	DeleteExportTasks(beforeUnix int64) (int64, error)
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

func (db *ObservabilityAccessor) FailStagePending(beforeUnix int64, decision string) (int64, error) {
	if beforeUnix <= 0 {
		return 0, nil
	}

	decision = strings.TrimSpace(decision)
	if decision == pCommon.BlankString {
		decision = "interrupted" // 为中断
	}

	now := pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
	result := db.gormDb.Model(&dataobject.TApproval{}).
		Where("decision = ? AND created_at < ?", "pending", beforeUnix).
		Updates(map[string]any{
			"decision":   decision,
			"decided_at": now,
			"waited_ms":  gorm.Expr("(? - requested_at) * 1000", now),
			"reason":     "abandoned: no waiter(crash/restart)",
		})
	if result.Error != nil {
		return 0, exception2.DatabaseExecErrEx2("observability accessor: converge pending approvals before %d failed:%s", beforeUnix, result.Error.Error())
	}

	return result.RowsAffected, nil
}

func (db *ObservabilityAccessor) CountProbes(comCode, turnID string, from, to int64) (int64, error) {
	var n int64
	query := db.gormDb.Model(&dataobject.TNegotiationProbe{}).
		Where("turn_id = ? AND created_at > ? AND created_at <= ?", turnID, from, to)
	err := database.BuildWhereQuery(query, "com_code", comCode).Count(&n).Error

	if err != nil {
		return 0, exception2.DatabaseQueryErrEx2("observability accessor:count probes failed:%s", err.Error())
	}

	return n, nil
}

func (db *ObservabilityAccessor) ListProbes(comCode, turnID string, from, to, afterId int64, limit int) ([]*dataobject.TNegotiationProbe, error) {
	if limit <= 0 {
		limit = defaultPageSize //
	}
	var rows []*dataobject.TNegotiationProbe
	query := db.gormDb.Where("turn_id = ? AND created_at > ? AND created_at <= ? AND id > ?", turnID, from, to, afterId)
	err := database.BuildWhereQuery(query, "com_code", comCode).
		Order("id ASC").
		Limit(limit).
		Find(&rows).Error

	return rows, err
}

func (db *ObservabilityAccessor) CountApprovals(comCode, turnID string, from, to int64) (int64, error) {
	var n int64
	query := db.gormDb.Model(&dataobject.TApproval{}).
		Where("turn_id = ? AND created_at > ? AND created_at <= ?", turnID, from, to)
	err := database.BuildWhereQuery(query, "com_code", comCode).
		Count(&n).Error

	if err != nil {
		return 0, exception2.DatabaseExecErrEx2("observability accessor:count approvals failed:%s", err.Error())
	}

	return n, nil
}

func (db *ObservabilityAccessor) ListApprovals(comCode, turnID string, from, to, afterId int64, limit int) ([]*dataobject.TApproval, error) {
	if limit <= 0 {
		limit = defaultPageSize
	}
	var rows []*dataobject.TApproval
	query := db.gormDb.Where("turn_id = ? AND created_at > ? AND created_at <= ? AND id > ?", turnID, from, to, afterId)
	err := database.BuildWhereQuery(query, "com_code", comCode).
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

func (db *ObservabilityAccessor) SaveExportTask(task *dataobject.TExportTask) error {
	if task == nil || strings.TrimSpace(task.TaskID) == pCommon.BlankString {
		return nil
	}

	return db.gormDb.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "task_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"com_code":    gorm.Expr("excluded.com_code"),
			"owner":       gorm.Expr("excluded.owner"),
			"turn_id":     gorm.Expr("excluded.turn_id"),
			"kind":        gorm.Expr("excluded.kind"),
			"from_ts":     gorm.Expr("excluded.from_ts"),
			"to_ts":       gorm.Expr("excluded.to_ts"),
			"max_rows":    gorm.Expr("excluded.max_rows"),
			"status":      gorm.Expr("excluded.status"),
			"stage":       gorm.Expr("excluded.stage"),
			"progress":    gorm.Expr("excluded.progress"),
			"total_rows":  gorm.Expr("excluded.total_rows"),
			"written":     gorm.Expr("excluded.written"),
			"bytes":       gorm.Expr("excluded.bytes"),
			"truncated":   gorm.Expr("excluded.truncated"),
			"file_name":   gorm.Expr("excluded.file_name"),
			"error":       gorm.Expr("excluded.error"),
			"updated_at":  gorm.Expr("excluded.updated_at"),
			"finished_at": gorm.Expr("excluded.finished_at"),
		}),
	}).Create(task).Error
}

func (db *ObservabilityAccessor) ListExportTasks(createdAfter int64, limit int) ([]*dataobject.TExportTask, error) {
	if limit <= 0 {
		limit = defaultPageSize
	}

	var rows []*dataobject.TExportTask
	err := db.gormDb.Where("created_at >= ?", createdAfter).
		Order("created_at DESC").
		Limit(limit).
		Find(&rows).Error
	if err != nil {
		return nil, exception2.DatabaseExecErrEx2("observability accessor:listExportTasks failed:%s", err.Error())
	}

	return rows, nil
}

func (db *ObservabilityAccessor) DeleteExportTasks(beforeUnix int64) (int64, error) {
	result := db.gormDb.Where("created_at < ? AND status NOT IN ?", beforeUnix, []string{"queued", "running", "cancelling"}).
		Delete(&dataobject.TExportTask{})
	if result.Error != nil {
		return 0, exception2.DatabaseExecErrEx2("observability accessor:deleteExportTasks failed:%s", result.Error.Error())
	}

	return result.RowsAffected, nil
}

// ====================================== private functions & methods =======================================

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
