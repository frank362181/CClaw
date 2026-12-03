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
	"my.favorite/platformutility/concurrency"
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

	startRetentionCleaner()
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
func (*NopInteractiveObserver) startRetentionCleaner()                       {}

// InteractiveObserver 交互界面可观测事件的结构对象
type InteractiveObserver struct {
	accessor dataaccessor.IObservabilityAccessor
	masker   *MaskRedactor

	sink *diagnosticSink
}

var interactiveObserver = pCommon.GetSingleton(func() *InteractiveObserver {
	return &InteractiveObserver{
		accessor: nil,
		masker:   nil,
		sink:     nil,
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

	// 落库切到异步批量:不阻塞主链路
	interactiveObserver.sink = newDiagnosticSink(accessor)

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
		NegID:      e.NegID,
		TurnId:     common.NormalizeCompactId(e.TurnID),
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
		OutHead:    pCommon.TruncateRunes(i.masker.MaskForDB(e.OutHead), outHeadMaxRunes, common.TruncatedMarker),
		Rule:       e.Rule,
		CreatedAt:  pCommon.GetDatetimeUtilityInstance().GetNow().Unix(),
	}

	if i.sink != nil && i.sink.enqueue(row) {
		return
	}

	// 兜底的操作
	if err := i.accessor.AppendProbes([]dataobject.TNegotiationProbe{row}); err != nil {
		logging.LogWarnF("obs sink: save probe failed, turn=%s,tool=%s,error=%s", e.TurnID, e.Tool, err.Error())
	}
}

func (i *InteractiveObserver) onDeny(e DenyEvent) {
	labels := metrics.Labels{"rule": e.Rule, "stage": e.Stage}
	metricsRepo := metrics.GetMetricsRepo()
	metricsRepo.Counter("deny_total", labels).Inc()

	now := pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
	decision := string(e.Decision)
	if decision == pCommon.BlankString {
		decision = string(ApprovalDecisionRejected)
	}

	if e.Sensitive {
		metricsRepo.Counter("deny_sensitive_total", labels).Inc()
		logging.LogWarnF("security audit: sensitive deny,turn=%s,stage=%s,tool=%s,rule=%s",
			e.TurnID, e.Stage, e.Tool, e.Rule)
	}

	row := &dataobject.TApproval{
		NegID:       e.NegID,
		TurnId:      common.NormalizeCompactId(e.TurnID),
		SessionId:   e.SessionID,
		Attempt:     e.Attempt,
		Sender:      e.Sender,
		Stage:       e.Stage,
		Kind:        "tool_deny",
		Decision:    decision,
		RequestedAt: now,
		DecidedAt:   now,
		Tool:        e.Tool,
		Rule:        e.Rule,
		RepeatCount: 1, // 审批次数
		Reason:      pCommon.TruncateRunes(i.masker.MaskForDB(e.Reason), maxReasonRunes, common.TruncatedMarker),
		Sensitive:   e.Sensitive,
		CreatedAt:   pCommon.GetDatetimeUtilityInstance().GetNow().Unix(),
	}

	if err := i.accessor.SaveApproval(row); err != nil {
		metrics.GetMetricsRepo().Counter("obs_sink_write_failed_total", metrics.Labels{"op": "approval", "event": "deny"}).Inc()
		logging.LogWarnF("obs sink: save approval failed,turn=%s,rule=%s,error=%s", e.TurnID, e.Rule, err.Error())
	}
}

func (i *InteractiveObserver) onApprove(e ApprovalEvent) {
	metricsRepo := metrics.GetMetricsRepo()
	if e.Decision != ApprovalDecisionPending {
		// pending是请求非决策,不应该入库,否则会计数污染
		metricsRepo.Counter("approve_total", metrics.Labels{
			"decision": string(e.Decision), "kind": e.Kind,
		}).Inc()
		metricsRepo.Histogram("approve_wait_ms", metrics.Labels{"kind": e.Kind}).Observe(float64(e.WaitedMs))
	}

	now := pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
	requestAt := e.RequestedAt
	if requestAt <= 0 {
		requestAt = now
	}

	row := &dataobject.TApproval{
		NegID:        e.NegID,
		SessionId:    e.SessionID,
		TurnId:       common.NormalizeCompactId(e.TurnID),
		Sender:       e.Sender,
		Kind:         e.Kind,
		Stage:        e.Stage,
		RequestedAt:  requestAt,
		DecidedAt:    e.DecidedAt,
		Decision:     string(e.Decision),
		WaitedMs:     e.WaitedMs,
		WarningCount: e.WarningCount,
		RepeatCount:  1,
		Reason:       i.masker.MaskText(e.Reason),
		CreatedAt:    now,
	}

	if err := i.accessor.SaveApproval(row); err != nil {
		metrics.GetMetricsRepo().Counter("approval_failed_total", metrics.Labels{"op": "approval", "event": "approve"}).Inc()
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

const (
	retentionDaemonName       = "disgnostic_cleaner_daemon"
	probeRetentionInterval    = 30 // days
	approvalRetentionInterval = 90 // days

	retentionSweepInterval = 6 * time.Hour
	pendingAlertThreshold  = 24 * time.Hour // 未决策超过 24H 视为异常
)

func (i *InteractiveObserver) startRetentionCleaner() {
	if i.accessor == nil {
		return
	}

	err := concurrency.GetTaskManager().Daemon(concurrency.RoutineSpec{
		Name:  retentionDaemonName,
		Panic: concurrency.RecoverPanic,
		Fn: func(ctx context.Context) error {
			tick := time.NewTicker(retentionSweepInterval)
			defer tick.Stop()

			i.sweep() // 先扫描一次,避免长期不重启导致堆积

			for {
				select {
				case <-ctx.Done():
					logging.LogInfoF("retention cleaner exit")
					return nil
				case <-tick.C:
					i.sweep()
				}
			}
		},
	})

	if err != nil {
		logging.LogWarnF("diagnostic: retention cleaner start failed: name=%s,error = %s", err.Error())
	}
}

func (i *InteractiveObserver) sweep() {
	now := pCommon.GetDatetimeUtilityInstance().GetNow().Unix()

	probeBefore := now - int64(probeRetentionInterval)*24*60*60
	if n, err := i.accessor.DeleteProbes(probeBefore); err != nil {
		logging.LogWarnF("diagnostic: delete probes failed,error = %s", err.Error())
	} else if n > 0 {
		logging.LogInfoF("diagnostic: purge probes,rows=%d,before=%d", n, probeBefore)
		metrics.GetMetricsRepo().Counter("diagnostic_delete_probes", metrics.Labels{"table": "t_negotiation_probe"})
	}

	// 未决策的审批行:先告警
	if n, err := i.accessor.CountPendingApprovals(now - int64(pendingAlertThreshold.Seconds())); err == nil && n > 0 {
		logging.LogWarnF("diagnostic: pending approvals exceed %s,count=%d",
			pendingAlertThreshold.String(), n)
		metrics.GetMetricsRepo().
			Counter("diagnostic_pending_approvals_total", metrics.Labels{"table": "t_approval"}).
			Add(n)
	}

	approvalBefore := now - int64(approvalRetentionInterval)*24*60*60
	if n, err := i.accessor.DeleteApprovals(approvalBefore); err != nil {
		logging.LogWarnF("diagnostic: purge approval failed,error=%s", err.Error())
	} else if n > 0 {
		logging.LogInfoF("diagnostic: purge approval rows=%d,before=%d", n, approvalBefore)
		metrics.GetMetricsRepo().
			Counter("obs_retention_purged_total", metrics.Labels{"table": "t_approval"}).
			Add(n)
	}
}
