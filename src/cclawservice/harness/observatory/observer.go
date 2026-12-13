/*
* 设计目的：
*	可观测性的入口类
 */

package observatory

import (
	"context"
	"strconv"
	"strings"
	"time"

	"my.favorite/cclawservice/common/llmproto"
	"my.favorite/cclawservice/config"
	"my.favorite/cclawservice/harness/observatory/metrics"
	"my.favorite/cclawservice/model/dataobject"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/database/core"
	"my.favorite/platformutility/logging"
)

// Observatory 可观测性的统一结构体
type Observatory struct {
	onToken onTokenEvent // token使用量的observer,nil时为关闭,agent启动时注册

	onLLMTiming  onLLMTimingEvent
	onTurnTiming onTurnTimingEvent

	interactiveObserver IInteractiveObserver
}

// 全局统一的可观测性实例
// 这里的代码在系统启动时自动初始化,不需要显式调用
var observatoryInstance = pCommon.GetSingleton(func() *Observatory {
	observer := &Observatory{
		onToken: onObservePrompt, // 注册token使用量的函数

		onLLMTiming:  observerLlmTiming,
		onTurnTiming: observerTurnTiming,

		interactiveObserver: &NopInteractiveObserver{},
	}

	return observer
}).Instance()

func RegisterObservatory(db core.IBaseDatabase, cfg config.PrivacyConfig) {
	observatoryInstance.interactiveObserver = getInteractiveObserver(db, cfg)
}

// =========================codes block for token usage ====================

// GetTokenSnapShot 返回当前统计数据的快照
func GetTokenSnapShot() PromptCacheSummary {
	return getTokenSnapShot()
}

// OnTokenUsage 登记token的使用情况
func OnTokenUsage(provider dataobject.TLlm, stream bool, u *llmproto.ChatCompletionUsage) {
	reportTokenUsage(provider, stream, u, observatoryInstance.onToken)
}

// ======================== block are for calling timing =================

type agentContextKey struct{}

func WithAgent(ctx context.Context, agentId string) context.Context {
	return context.WithValue(ctx, agentContextKey{}, agentId)
}

func AgentFrom(ctx context.Context) string {
	if ctx == nil {
		return "unknown"
	}

	if v, ok := ctx.Value(agentContextKey{}).(string); ok && v != pCommon.BlankString {
		return v
	}

	return "unknown"
}

type comCodeContextKey struct{}

func WithComCode(ctx context.Context, code string) context.Context {
	return context.WithValue(ctx, comCodeContextKey{}, strings.TrimSpace(code))
}

func ComCodeFrom(ctx context.Context) string {
	if ctx == nil {
		return pCommon.BlankString
	}

	if v, ok := ctx.Value(comCodeContextKey{}).(string); ok {
		return v
	}

	return pCommon.BlankString
}

type modelContextKey struct{}

func WithMode(ctx context.Context, mode string) context.Context {
	return context.WithValue(ctx, modelContextKey{}, mode)
}

func ModeFrom(ctx context.Context) string {
	if ctx == nil {
		return "off"
	}
	if v, ok := ctx.Value(modelContextKey{}).(string); ok && v != pCommon.BlankString {
		return v
	}

	return "off"
}

type negIDContextKey struct{}

func WithNegID(ctx context.Context, negID string) context.Context {
	if negID == pCommon.BlankString {
		return ctx
	}

	return context.WithValue(ctx, negIDContextKey{}, negID)
}

func NegIDFrom(ctx context.Context) string {
	if ctx == nil {
		return pCommon.BlankString
	}

	if negID, ok := ctx.Value(negIDContextKey{}).(string); ok {
		return negID
	}

	return pCommon.BlankString
}

type turnIDContextKey struct{}

// WithTurnID 把本轮的 turnId 放进 ctx。
// 用途:按轮归因 token 用量(前端「输出」面板),与按轮指标/日志使用同一标识。
func WithTurnID(ctx context.Context, turnID string) context.Context {
	turnID = strings.TrimSpace(turnID)
	if turnID == pCommon.BlankString {
		return ctx
	}

	return context.WithValue(ctx, turnIDContextKey{}, turnID)
}

// TurnIDFrom 取本轮的 turnId;未归因返回空串。
func TurnIDFrom(ctx context.Context) string {
	if ctx == nil {
		return pCommon.BlankString
	}

	if turnID, ok := ctx.Value(turnIDContextKey{}).(string); ok {
		return turnID
	}

	return pCommon.BlankString
}

type stageContextKey struct{}

func WithStage(ctx context.Context, stage string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, stageContextKey{}, stage)
}

func StageFrom(ctx context.Context) string {
	if ctx == nil {
		return StageExecution
	}

	if v, ok := ctx.Value(stageContextKey{}).(string); ok && v != pCommon.BlankString {
		return v
	}

	return StageExecution
}

// BeginTurn 把回合归因挂到 ctx(返回新 ctx,不修改入参),供底层埋点回填 TurnScope 与 StartOffsetMs
func BeginTurn(ctx context.Context, scope string, start time.Time) context.Context {
	return withTurn(ctx, scope, start.UnixMilli())
}

type attemptContextKey struct{}

func WithAttempt(ctx context.Context, attempt int) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}

	return context.WithValue(ctx, attemptContextKey{}, attempt)
}

func AttemptFrom(ctx context.Context) int {
	if ctx == nil {
		return 0 //default
	}

	if v, ok := ctx.Value(attemptContextKey{}).(int); ok {
		return v
	}

	return 0 // 非协商场景,default = 0
}

// OnLlmTiming 流式下登记llm 调用时间
func OnLlmTiming(ctx context.Context, llm dataobject.TLlm, stream bool, lastTokenUsage *llmproto.ChatCompletionUsage, callStart time.Time, ttftMs int64, err error) {
	var (
		timing = LlmCallTiming{ProviderId: llm.ProviderId, Model: llm.GetModelName(), Stream: stream}
	)

	if callStart.IsZero() {
		return // 请求没发出去:不产生样本,避免污染
	}

	timing.StartOffsetMs = callStartOffset(ctx, callStart.UnixMilli())
	timing.TtftMs = ttftMs
	timing.TotalMs = time.Since(callStart).Milliseconds()
	if lastTokenUsage != nil {
		timing.PromptTokens = lastTokenUsage.PromptTokens
		timing.CachedTokens = lastTokenUsage.CachedPromptTokens()
		timing.CompletionTokens = lastTokenUsage.CompletionTokens
	}

	// 按轮累加 token 用量:供前端「输出」面板展示(agent/model/prompt/completion/cache/miss/rate)
	recordTurnUsage(ctx, llm.GetModelName(), timing.PromptTokens, timing.CompletionTokens, timing.CachedTokens)

	result := "ok"
	if err != nil {
		timing.Err = err.Error()
		result = "error"
	}

	metricsRepo := metrics.GetMetricsRepo()
	metricsRepo.Counter(metrics.MetricLLMCallTotal, metrics.Labels{
		"provider": llm.ProviderId,
		"model":    llm.GetModelName(),
		"stream":   strconv.FormatBool(stream),
		"result":   result,
		"agent":    AgentFrom(ctx),
		"mode":     ModeFrom(ctx),
	}).Inc()
	metricsRepo.Histogram(metrics.MetricLLMTTFSMs, metrics.Labels{
		"provider": llm.ProviderId,
		"model":    llm.GetModelName(),
	}).Observe(float64(timing.TtftMs))
	metricsRepo.Histogram(metrics.MetricLLMTotalMs, metrics.Labels{
		"provider": llm.ProviderId,
		"model":    llm.GetModelName(),
	}).Observe(float64(timing.TotalMs))

	reportLlmTiming(ctx, timing, observatoryInstance.onLLMTiming)
}

func OnTurnTiming(ctx context.Context, turnTiming TurnTiming, turnStart time.Time, firstVisibleMs int64, reply string, err error) {
	turnTiming.TotalMs = pCommon.MilliDiff(turnStart)
	turnTiming.ReplyRunes = len([]rune(reply))

	// 首字节延迟语义:只有“回合进行中的真的产出过内容”才有意义
	// 计为 0 表示无内容产出过
	switch {
	case firstVisibleMs <= 0:
		turnTiming.FirstVisibleMs = 0
	case firstVisibleMs >= turnTiming.TotalMs:
		turnTiming.FirstVisibleMs = turnTiming.TotalMs
	default:
		turnTiming.FirstVisibleMs = firstVisibleMs
	}

	result := "ok"
	if err != nil {
		turnTiming.Err = err.Error()
		result = "error"
	}

	metricsRepo := metrics.GetMetricsRepo()
	metricsRepo.Counter(metrics.MetricTurnCompletedTotal, metrics.Labels{
		"result": result,
		"agent":  AgentFrom(ctx),
		"mode":   ModeFrom(ctx),
	}).Inc()

	metricsRepo.Histogram(metrics.MetricTurnTotalMs, metrics.Labels{"result": result, "mode": ModeFrom(ctx)}).Observe(float64(turnTiming.TotalMs))

	reportTurnTiming(ctx, turnTiming, observatoryInstance.onTurnTiming)
}

func OnNegotiate(e NegotiationEvent) {
	observatoryInstance.interactiveObserver.onNegotiate(e)
}

func OnProbe(e ProbeEvent) {
	observatoryInstance.interactiveObserver.onProbe(e)
}

func OnDeny(e DenyEvent) {
	observatoryInstance.interactiveObserver.onDeny(e)
}

func OnApprove(e ApprovalEvent) {
	observatoryInstance.interactiveObserver.onApprove(e)
}

func MaskText(input string) string {
	return observatoryInstance.interactiveObserver.maskText(input)
}

func MaskPath(path string) string {
	return observatoryInstance.interactiveObserver.maskPath(path)
}

func MaskLog(log string) string { return observatoryInstance.interactiveObserver.maskLog(log) }

func MaskForDB(log string) string { return observatoryInstance.interactiveObserver.maskForDB(log) }

func OnCounter(name string, labels map[string]any) {
	observatoryInstance.interactiveObserver.counter(name, labels)
}

func OnHistogram(name string, labels map[string]any) {
	observatoryInstance.interactiveObserver.histogram(name, labels)
}

func MetricsText() (text string) {
	defer func() {
		if r := recover(); r != nil {
			logging.LogErrorF("observability: metrics render panic: %v", r)
			text = "# metrics render panic, see server log\n"
		}
	}()
	return metrics.GetMetricsRepo().Render()
}

func MetricsSnapshot() map[string]float64 { return metrics.GetMetricsRepo().Snapshot() }

// StartRetentionCleaner 启动diagnostic 记录的清理器
func StartRetentionCleaner() {
	observatoryInstance.interactiveObserver.startRetentionCleaner()
}
