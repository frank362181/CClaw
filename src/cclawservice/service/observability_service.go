package service

import (
	"my.favorite/cclawservice/harness/observatory"
	"my.favorite/cclawservice/model/dataaccessor"
	"my.favorite/cclawservice/model/dataobject"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/database/core"
	"my.favorite/platformutility/exception"
	baseService "my.favorite/platformutility/webbase/middleware/service"
)

type ObservabilityService struct {
	baseService.BaseService

	observatoryAccessor dataaccessor.IObservabilityAccessor
}

var observabilityService = pCommon.GetSingleton(func() *ObservabilityService {
	return &ObservabilityService{}
}).Instance()

func GetObservatoryService(db core.IBaseDatabase) (*ObservabilityService, error) {
	if db == nil {
		return nil, exception.ParameterEmptyErrorEx("observability database: invalid parameter")
	}

	observabilityService.observatoryAccessor, _ = dataaccessor.GetObservabilityAccessor(db)
	return observabilityService, nil
}

func (svc *ObservabilityService) CountProbes(comCode, turnId string, from, to int64) (int64, error) {
	return svc.observatoryAccessor.CountProbes(comCode, turnId, from, to)
}

func (svc *ObservabilityService) Probes(comCode, turnID string, from, to, afterId int64, limit int) ([]*dataobject.TNegotiationProbe, error) {
	probes, err := svc.observatoryAccessor.ListProbes(comCode, turnID, from, to, afterId, limit)
	if err != nil {
		return nil, err
	}

	return probes, nil
}

func (svc *ObservabilityService) CountApprovals(comCode, turnId string, from, to int64) (int64, error) {
	return svc.observatoryAccessor.CountApprovals(comCode, turnId, from, to)
}

func (svc *ObservabilityService) Approvals(comCode, turnID string, from, to, afterId int64, limit int) ([]*dataobject.TApproval, error) {
	approvals, err := svc.observatoryAccessor.ListApprovals(comCode, turnID, from, to, afterId, limit)
	if err != nil {
		return nil, err
	}

	return approvals, nil
}

func (svc *ObservabilityService) Metrics() map[string]float64 {
	return observatory.MetricsSnapshot()
}
