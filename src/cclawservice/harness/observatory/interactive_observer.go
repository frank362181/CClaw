/**
* 协商、根据用户问题探测目录/NER、审批事件等的可观测性业务定义
**/

package observatory

import (
	"context"
	"strings"
	"time"

	"my.favorite/cclawservice/common"
	"my.favorite/cclawservice/config"
	"my.favorite/cclawservice/harness/observatory/metrics"
	"my.favorite/cclawservice/model/dataaccessor"
	"my.favorite/cclawservice/model/dataobject"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/common/hash"
	"my.favorite/platformutility/concurrency"
	"my.favorite/platformutility/database/core"
	"my.favorite/platformutility/logging"
)

const (
	retentionDaemonName = "disgnostic_cleaner_daemon"

	sinkTimeout      = 200 * time.Millisecond
	outHeadMaxRunes  = 200
	maxReasonRunes   = 380
	maxPathRunes     = 200
	sensitiveRuleTag = "sensitive"

	maxObservabilityLabels = 8 // 单个指标允许最大的标签数:防误用造成高基数
)

type IInteractiveObserver interface {
	onNegotiate(e NegotiationEvent)
	onProbe(e ProbeEvent)
	onDeny(e DenyEvent)
	onApprove(e ApprovalEvent)

	maskText(input string) string
	maskPath(path string) string
	maskLog(input string) string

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
func (*NopInteractiveObserver) maskLog(input string) string                  { return input }
func (*NopInteractiveObserver) counter(name string, labels map[string]any)   {}
func (*NopInteractiveObserver) histogram(name string, labels map[string]any) {}
func (*NopInteractiveObserver) startRetentionCleaner()                       {}

// InteractiveObserver 交互界面可观测事件的结构对象
type InteractiveObserver struct {
	privacyConfig config.PrivacyConfig
	accessor      dataaccessor.IObservabilityAccessor
	masker        *MaskRedactor
	sink          *diagnosticSink
}

var interactiveObserver = pCommon.GetSingleton(func() *InteractiveObserver {
	return &InteractiveObserver{
		accessor: nil,
		masker:   nil,
		sink:     nil,
	}
}).Instance()

func getInteractiveObserver(db core.IBaseDatabase, cfg config.PrivacyConfig) IInteractiveObserver {
	accessor, err := dataaccessor.GetObservabilityAccessor(db)
	if err != nil {
		logging.LogWarnF("obs: observability accessor unavailable, fallback to NOP (audit disabled), error=%s", err.Error())
		return &NopInteractiveObserver{}
	}

	interactiveObserver.privacyConfig = config.NormalizePrivacyConfig(cfg)
	interactiveObserver.accessor = accessor
	interactiveObserver.masker = NewMaskRedactor(interactiveObserver.privacyConfig)

	// 落库切到异步批量:不阻塞主链路
	interactiveObserver.sink = newDiagnosticSink(accessor)

	return interactiveObserver
}

func (i *InteractiveObserver) onNegotiate(e NegotiationEvent) {
	metricsRepo := metrics.GetMetricsRepo()

	metricsRepo.Counter("negotiation_total", metrics.Labels{
		"decision": e.Decision, "reason": e.ReasonCode,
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

	metricsRepo.Histogram(metrics.MetricToolMs, metrics.Labels{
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
		logging.LogErrorF("obs sink: save probe failed, turn=%s,tool=%s,error=%s", e.TurnID, e.Tool, err.Error())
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

	pathDigest, pathMasked := pCommon.BlankString, pCommon.BlankString
	if trimmed := strings.TrimSpace(e.Path); trimmed != pCommon.BlankString {
		pathDigest = hash.Sha256Ex(trimmed)
		pathMasked = i.masker.MaskPath(trimmed)
	}

	if e.Sensitive {
		metricsRepo.Counter("deny_sensitive_total", labels).Inc()
		logging.LogWarnF("security audit: sensitive deny,turn=%s,stage=%s,tool=%s,rule=%s,path=%s",
			e.TurnID, e.Stage, e.Tool, e.Rule, MaskPath(e.Path))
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
		PathDigest:  pathDigest,
		PathMasked:  pCommon.TruncateRunes(pathMasked, maxPathRunes, common.TruncatedMarker),
		Sensitive:   e.Sensitive,
		CreatedAt:   pCommon.GetDatetimeUtilityInstance().GetNow().Unix(),
	}

	if err := i.accessor.SaveApproval(row); err != nil {
		metrics.GetMetricsRepo().Counter("approval_failed_total", metrics.Labels{"op": "approval", "event": "deny"}).Inc()
		logging.LogErrorF("observability sink: save approval failed,turn=%s,rule=%s,error=%s", e.TurnID, e.Rule, err.Error())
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
		Reason:       pCommon.TruncateRunes(i.masker.MaskForDB(e.Reason), maxReasonRunes, common.TruncatedMarker),
		CreatedAt:    now,
	}

	if err := i.accessor.SaveApproval(row); err != nil {
		metrics.GetMetricsRepo().Counter("approval_failed_total", metrics.Labels{"op": "approval", "event": "approve"}).Inc()
		logging.LogErrorF("obs sink: save approval failed,turn=%s,decision=%s,error=%s",
			e.TurnID, e.Decision, err.Error())
	} else if e.Decision != ApprovalDecisionPending {
		metrics.GetMetricsRepo().Counter("approve_persisted_total", metrics.Labels{"decision": string(e.Decision), "kind": e.Kind}).Inc()
	}
}

func (i *InteractiveObserver) maskText(input string) string {
	return i.masker.MaskText(input)
}

func (i *InteractiveObserver) maskPath(path string) string {
	return i.masker.MaskPath(path)
}

func (i *InteractiveObserver) maskLog(input string) string {
	return i.masker.MaskLog(input)
}

func (i *InteractiveObserver) counter(name string, labels map[string]any) {
	metrics.GetMetricsRepo().Counter(name, sanitizeLabels(labels, pCommon.BlankString)).Inc()

	//metrics.GetMetricsRepo().Counter(name, metrics.Labels{
	//	"stage":  pCommon.Value2String(labels["stage"]),
	//	"tool":   pCommon.Value2String(labels["tool"]),
	//	"result": pCommon.Value2String(labels["result"]),
	//}).Inc()
}

func (i *InteractiveObserver) histogram(name string, labels map[string]any) {
	value := pCommon.String2Float64(pCommon.Value2String(labels["ElapseMs"]))
	metrics.GetMetricsRepo().Histogram(name, sanitizeLabels(labels, "ElapseMs")).Observe(value)

	//metrics.GetMetricsRepo().
	//	Histogram(name, metrics.Labels{
	//		"stage": pCommon.Value2String(labels["stage"]),
	//		"tool":  pCommon.Value2String(labels["tool"]),
	//	}).Observe(pCommon.String2Float64(pCommon.Value2String(labels["ElapseMs"])))
}

func (i *InteractiveObserver) startRetentionCleaner() {
	if i.accessor == nil {
		return
	}

	err := concurrency.GetTaskManager().Daemon(concurrency.RoutineSpec{
		Name:  retentionDaemonName,
		Panic: concurrency.RecoverPanic,
		Fn: func(ctx context.Context) error {
			tick := time.NewTicker(time.Duration(i.privacyConfig.RetentionSweepIntervalHours) * time.Hour)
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

	probeBefore := now - int64(i.privacyConfig.ProbeRetentionDays)*24*60*60
	if n, err := i.accessor.DeleteProbes(probeBefore); err != nil {
		logging.LogWarnF("diagnostic: delete probes failed,error = %s", err.Error())
	} else if n > 0 {
		logging.LogInfoF("diagnostic: purge probes,rows=%d,before=%d", n, probeBefore)
		metrics.GetMetricsRepo().Counter("retention_purged_total", metrics.Labels{"table": "t_negotiation_probe"}).Add(n)
	}

	// 未决策的审批行:先告警
	pendingBefore := now - int64(time.Duration(i.privacyConfig.PendingAlertHours)*time.Hour/time.Second)
	if n, err := i.accessor.CountPendingApprovals(pendingBefore); err != nil {
		logging.LogWarnF("diagnostic: pending approvals failed,error=%s", err.Error())
	} else if n > 0 {
		metrics.GetMetricsRepo().
			Counter("pending_approvals_total", metrics.Labels{"table": "t_approval"}).
			Add(n)
		logging.LogWarnF("diagnostic: pending approvals exceed %dh,count=%d", i.privacyConfig.PendingAlertHours, n)
	}

	approvalBefore := now - int64(i.privacyConfig.ApprovalRetentionDays)*24*60*60
	if n, err := i.accessor.DeleteApprovals(approvalBefore); err != nil {
		logging.LogWarnF("diagnostic: purge approval failed,error=%s", err.Error())
	} else if n > 0 {
		logging.LogInfoF("diagnostic: purge approval rows=%d,before=%d", n, approvalBefore)
		metrics.GetMetricsRepo().
			Counter("retention_purged_total", metrics.Labels{"table": "t_approval"}).
			Add(n)
	}
}

func sanitizeLabels(labels map[string]any, excludeKey string) metrics.Labels {
	if len(labels) == 0 {
		return nil
	}

	out := make(metrics.Labels, len(labels))
	for key, value := range labels {
		name := strings.TrimSpace(key)
		if name == pCommon.BlankString || name == excludeKey {
			continue
		}

		if len(out) >= maxObservabilityLabels {
			break
		}

		out[name] = pCommon.Value2String(value)
	}

	if len(out) == 0 {
		return nil
	}

	return out
}
