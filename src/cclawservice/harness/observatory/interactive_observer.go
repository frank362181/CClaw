/**
* 协商、根据用户问题探测目录/NER、审批事件等的可观测性业务定义
**/

package observatory

import (
	"context"
	"time"

	"my.favorite/cclawservice/common"
	"my.favorite/cclawservice/harness/observatory/metrics"
	"my.favorite/cclawservice/model/dataaccessor"
	"my.favorite/cclawservice/model/dataobject"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/database/core"
	"my.favorite/platformutility/logging"
)

const (
	sinkTimeout      = 200 * time.Millisecond
	outHeadMaxRunes  = 200
	maxReasonRunes   = 380
	sensitiveRuleTag = "sensitive"
)

type IInteractiveObserver interface {
	onNegotiate(e NegotiationEvent)
	onProbe(e ProbeEvent)
	onDeny(e DenyEvent)
	onApprove(e ApprovalEvent)

	maskText(input string) string
	maskPath(path string) string

	counter(name string, labels map[string]any)
	histogram(name string, labels map[string]any)
}

type NopInteractiveObserver struct{}

func (*NopInteractiveObserver) onNegotiate(e NegotiationEvent)               {}
func (*NopInteractiveObserver) onProbe(e ProbeEvent)                         {}
func (*NopInteractiveObserver) onDeny(e DenyEvent)                           {}
func (*NopInteractiveObserver) onApprove(e ApprovalEvent)                    {}
func (*NopInteractiveObserver) maskText(input string) string                 { return input }
func (*NopInteractiveObserver) maskPath(path string) string                  { return path }
func (*NopInteractiveObserver) counter(name string, labels map[string]any)   {}
func (*NopInteractiveObserver) histogram(name string, labels map[string]any) {}

// InteractiveObserver 交互界面可观测事件的结构对象
type InteractiveObserver struct {
	accessor dataaccessor.IObservabilityAccessor
	masker   *MaskRedactor
}

var interactiveObserver = pCommon.GetSingleton(func() *InteractiveObserver {
	return &InteractiveObserver{
		accessor: nil,
		masker:   nil,
	}
}).Instance()

func getInteractiveObserver(db core.IBaseDatabase, cfg RedactConfig) IInteractiveObserver {
	accessor, err := dataaccessor.GetObservabilityAccessor(db)
	if err != nil {
		logging.LogWarnF("obs: observability accessor unavailable, fallback to NOP (audit disabled), error=%s", err.Error())
		return &NopInteractiveObserver{}
	}

	interactiveObserver.accessor = accessor
	interactiveObserver.masker = NewMaskRedactor(cfg)

	return interactiveObserver
}

func (i *InteractiveObserver) onNegotiate(e NegotiationEvent) {
	metricsRepo := metrics.GetMetricsRepo()

	metricsRepo.Counter("negotiation_total", metrics.Labels{
		"decision": string(e.Decision), "reason": e.ReasonCode,
	}).Inc()

	metricsRepo.Histogram("negotiation_ms", metrics.Labels{
		"skill": e.SkillId,
	}).Observe(float64(e.ElapsedMs))
}

func (i *InteractiveObserver) onProbe(e ProbeEvent) {
	metricsRepo := metrics.GetMetricsRepo()

	metricsRepo.Counter("tool_total", metrics.Labels{
		"stage": "negotiation", "tool": e.Tool, "result": string(e.Outcome),
	}).Inc()

	metricsRepo.Histogram("tool_ms", metrics.Labels{
		"stage": "negotiation", "tool": e.Tool,
	}).Observe(float64(e.ElapsedMs))

	row := dataobject.TNegotiationProbe{
		TurnId:     e.TurnID,
		SessionId:  e.SessionID,
		Attempt:    e.Attempt,
		Round:      e.Round,
		MaxRounds:  e.MaxRounds,
		Seq:        e.Seq,
		Tool:       e.Tool,
		ArgsDigest: e.ArgsDigest,
		ArgsBytes:  e.ArgsBytes,
		Outcome:    string(e.Outcome),
		ElapsedMs:  e.ElapsedMs,
		OutBytes:   e.OutBytes,
		OutDigest:  e.OutDigest,
		OutHead:    pCommon.TruncateRunes(i.masker.MaskReason(e.OutHead), outHeadMaxRunes, common.TruncatedMarker),
		Rule:       e.Rule,
		CreatedAt:  pCommon.GetDatetimeUtilityInstance().GetNow().Unix(),
	}

	ctx, cancel := context.WithTimeout(context.Background(), sinkTimeout)
	defer cancel()

	if err := i.accessor.AppendProbes([]dataobject.TNegotiationProbe{row}); err != nil {
		_ = ctx // 保留ctx以便将来切换异步/带ctx的批量接口
		logging.LogWarnF("obs sink: save probe failed, turn=%s,tool=%s,error=%s", e.TurnID, e.Tool, err.Error())
	}
}

func (i *InteractiveObserver) onDeny(e DenyEvent) {
	labels := metrics.Labels{"rule": e.Rule, "stage": e.Stage}
	metricsRepo := metrics.GetMetricsRepo()
	metricsRepo.Counter("deny_total", labels).Inc()

	if e.Sensitive {
		metricsRepo.Counter("deny_sensitive_total", labels).Inc()
		logging.LogWarnF("security audit: sensitive deny,turn=%s,stage=%s,tool=%s,rule=%s,path=%s",
			e.TurnID, e.Stage, e.Tool, e.Rule, e.PathMasked)
	}

	row := dataobject.TAuditDeny{
		TurnId:       common.NormalizeCompactId(e.TurnID),
		SessionId:    e.SessionID,
		Attempt:      e.Attempt,
		OperatorHash: e.OperatorHash,
		Stage:        e.Stage,
		Tool:         e.Tool,
		Rule:         e.Rule,
		PathDigest:   e.PathDigest,
		PathMasked:   e.PathMasked,
		Reason:       pCommon.TruncateRunes(i.masker.MaskReason(e.Reason), maxReasonRunes, common.TruncatedMarker),
		Sensitive:    e.Sensitive,
		CreatedAt:    pCommon.GetDatetimeUtilityInstance().GetNow().Unix(),
	}

	if err := i.accessor.AppendDenies([]dataobject.TAuditDeny{row}); err != nil {
		logging.LogWarnF("obs sink: save deny failed,turn=%s,rule=%s,error=%s", e.TurnID, e.Rule, err.Error())
	}
}

func (i *InteractiveObserver) onApprove(e ApprovalEvent) {
	metricsRepo := metrics.GetMetricsRepo()
	metricsRepo.Counter("approve_total", metrics.Labels{
		"decision": string(e.Decision), "kind": e.Kind,
	}).Inc()
	metricsRepo.Histogram("approve_wait_ms", metrics.Labels{"kind": e.Kind}).Observe(float64(e.WaitedMs))

	now := pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
	requestAt := e.RequestedAt
	if requestAt <= 0 {
		requestAt = now
	}

	row := &dataobject.TApproval{
		SessionId:    e.SessionId,
		TurnId:       common.NormalizeCompactId(e.TurnID),
		Kind:         e.Kind,
		RequestedAt:  requestAt,
		DecidedAt:    e.DecidedAt,
		Decision:     string(e.Decision),
		WaitedMs:     e.WaitedMs,
		OperatorHash: e.OperatorHash,
		TaskCount:    e.TaskCount,
		WaveCount:    e.WaveCount,
		WarningCount: e.WarningCount,
		Reason:       i.masker.MaskText(e.Reason),
		CreatedAt:    now,
	}

	if err := i.accessor.SaveApproval(row); err != nil {
		logging.LogWarnF("obs sink: save approval failed,turn=%s,decision=%s,error=%s",
			e.TurnID, e.Decision, err.Error())
	}
}

func (i *InteractiveObserver) maskText(input string) string {
	return i.masker.MaskText(input)
}

func (i *InteractiveObserver) maskPath(path string) string {
	return i.masker.MaskPath(path)
}

func (i *InteractiveObserver) counter(name string, labels map[string]any) {
	metricsRepo := metrics.GetMetricsRepo()
	metricsRepo.Counter(name, metrics.Labels{
		"stage":  pCommon.Value2String(labels["stage"]),
		"tool":   pCommon.Value2String(labels["tool"]),
		"result": pCommon.Value2String(labels["result"]),
	}).Inc()
}

func (i *InteractiveObserver) histogram(name string, labels map[string]any) {
	metricsRepo := metrics.GetMetricsRepo()
	metricsRepo.Histogram(name, metrics.Labels{
		"stage": pCommon.Value2String(labels["stage"]),
		"tool":  pCommon.Value2String(labels["tool"]),
	}).Observe(pCommon.String2Float64(pCommon.Value2String(labels["ElapseMs"])))
}
