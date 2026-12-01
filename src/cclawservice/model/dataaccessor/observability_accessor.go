/**
* 定义可观测事件的持久化类
**/

package dataaccessor

import (
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"my.favorite/cclawservice/model/dataobject"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/database/core"
	"my.favorite/platformutility/exception"
)

type IObservabilityAccessor interface {
	AppendProbes(probes []dataobject.TNegotiationProbe) error
	SaveApproval(approval *dataobject.TApproval) error
	AppendDenies(rows []dataobject.TAuditDeny) error
	ListProbes(turnID string) ([]*dataobject.TNegotiationProbe, error)
	ListApprovals(turnID string) ([]*dataobject.TApproval, error)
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
		Columns: []clause.Column{{Name: "turn_id"}, {Name: "kind"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"requested_at", "decided_at", "decision", "waited_ms", "operator_hash",
			"task_count", "wave_count", "warning_count", "reason",
		}),
	}).Create(approval).Error
}

func (db *ObservabilityAccessor) AppendDenies(rows []dataobject.TAuditDeny) error {
	if len(rows) == 0 {
		return nil
	}

	return db.gormDb.CreateInBatches(rows, 32).Error
}

func (db *ObservabilityAccessor) ListProbes(turnID string) ([]*dataobject.TNegotiationProbe, error) {
	var rows []*dataobject.TNegotiationProbe
	err := db.gormDb.Where("turn_id = ?", turnID).Order("id ASC").Find(&rows).Error

	return rows, err
}

func (db *ObservabilityAccessor) ListApprovals(turnID string) ([]*dataobject.TApproval, error) {
	var rows []*dataobject.TApproval
	err := db.gormDb.Where("turn_id = ?", turnID).Order("id ASC").Find(&rows).Error

	return rows, err
}
