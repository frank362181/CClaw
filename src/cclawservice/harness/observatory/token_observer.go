/*
* 设计目的:
*	专门用于面向上游供应商调用时的Token使用量的观察者
* 	设计 **setupTokenObserver** 函数的目的是为了控制是否支持可观测性
 */

package observatory

import (
	"sort"
	"sync"

	"my.favorite/cclawservice/common/llmproto"
	"my.favorite/cclawservice/harness/observatory/metrics"
	"my.favorite/cclawservice/model/dataobject"
	"my.favorite/platformutility/logging"
)

const (
	DefaultTokenCacheLogInterval = 50 // token的日志登记频次默认值
)

type promptCacheModel struct {
	Calls          int
	Prompt         int
	Cached         int
	PromptReported int
	Completion     int
	NoReport       int
	SavedMoney     float64 //估算节省:cached/le6*(InputCost - CachedReadCost)
}

// 登记token的缓存,启动时初始化
var promptCache = struct {
	mu sync.Mutex

	calls       int
	models      map[string]*promptCacheModel //按模型统计token用量
	logInterval int                          // 统计的日志登记频次
}{
	models:      make(map[string]*promptCacheModel),
	logInterval: DefaultTokenCacheLogInterval,
}

// 登记token使用量的函数类型
type onTokenEvent func(tokenEvent TokenUsageEvent)

// ReportTokenUsage 尽在 **成功** 返回时调用(失败/重试 的尝试不计数,否则会出现重复统计)
func reportTokenUsage(provider dataobject.TLlm, stream bool, u *llmproto.ChatCompletionUsage, fn onTokenEvent) {
	if u == nil || fn == nil {
		return
	}

	metricsRepo := metrics.GetMetricsRepo()
	labels := metrics.Labels{
		"provider": provider.ProviderId,
		"model":    provider.GetModelName(),
		"kind":     "prompt",
	}
	metricsRepo.Counter("llm_tokens_total", labels).Add(int64(u.PromptTokens))
	labels = metrics.Labels{
		"provider": provider.ProviderId,
		"model":    provider.GetModelName(),
		"kind":     "cached",
	}
	metricsRepo.Counter("llm_tokens_total", labels).Add(int64(u.CachedPromptTokens()))
	labels = metrics.Labels{
		"provider": provider.ProviderId,
		"model":    provider.GetModelName(),
		"kind":     "completion",
	}
	metricsRepo.Counter("llm_tokens_total", labels).Add(int64(u.CompletionTokens))

	cost := float64(u.PromptTokens)/1e6*float64(provider.InputCost) +
		float64(u.CompletionTokens)/1e6*float64(provider.OutputCost)
	labels = metrics.Labels{
		"provider": provider.ProviderId,
		"model":    provider.GetModelName(),
		"kind":     "cost",
	}
	metricsRepo.Counter("llm_cost_total", labels).AddFloat(cost)

	// 调用观察者函数
	fn(TokenUsageEvent{
		ProviderId: provider.ProviderId, Model: provider.GetModelName(), Stream: stream,
		Prompt: u.PromptTokens, Cached: u.CachedPromptTokens(),
		HasCacheReport: u.HasCacheReport(),
		InputCost:      provider.InputCost, CachedReadCost: provider.CachedReadCost,
	})
}

// 获取一次token使用量的snapshot
func getTokenSnapShot() PromptCacheSummary {
	promptCache.mu.Lock()
	defer promptCache.mu.Unlock()

	out := PromptCacheSummary{}
	reported := 0
	for _, m := range promptCache.models {
		out.Calls += m.Calls
		out.Prompt += m.Prompt
		out.Cached += m.Cached
		out.SavedMoney += m.SavedMoney
		out.NoReport += m.NoReport

		reported += m.PromptReported
	}

	if reported > 0 {
		out.HitRatePercent = float64(out.Cached) / float64(reported) * 100
	}

	return out
}

// ======================== private functions & methods ============================

// observePromptCache 记录一次采用,并按节拍输出
func onObservePrompt(s TokenUsageEvent) {
	if s.Prompt <= 0 {
		return // 无输入用量(异常响应):不参与统计,避免无人命中率
	}

	promptCache.mu.Lock()

	promptCache.calls++ //节拍计数器

	m := promptCache.models[s.Model]
	if m == nil {
		m = &promptCacheModel{}
		promptCache.models[s.Model] = m
	}
	m.Calls++
	m.Prompt += s.Prompt
	m.Cached += s.Cached

	if !s.HasCacheReport {
		m.NoReport++
	} else {
		m.PromptReported += s.Prompt //只有上报的调用才进分母
		if s.Cached > 0 {
			m.SavedMoney += float64(s.Cached) / 1e6 * float64(s.InputCost-s.CachedReadCost)
		}
	}

	calls := promptCache.calls
	logInterval := promptCache.logInterval

	promptCache.mu.Unlock()

	if logInterval > 0 && calls%logInterval == 0 {
		logPromptCacheSummary()
	}
}

func logPromptCacheSummary() {
	s := getTokenSnapShot()
	logging.LogInfoF("llm prompt cache: calls=%d prompt_tokens=%d cached_tokens=%d hit_rate=%.1f%% saved≈$%.4f no_report=%d",
		s.Calls, s.Prompt, s.Cached, s.HitRatePercent, s.SavedMoney, s.NoReport)

	// for debug the cache report
	promptCache.mu.Lock()
	defer promptCache.mu.Unlock()

	tempModels := make([]string, 0, len(promptCache.models))
	for model := range promptCache.models {
		tempModels = append(tempModels, model)
	}
	sort.Strings(tempModels)

	for _, k := range tempModels {
		m := promptCache.models[k]
		rate := 0.0
		if m.Prompt > 0 {
			rate = float64(m.Cached) / float64(m.Prompt) * 100
		}

		logging.LogDebugF("llm prompt cache: model=%s calls=%d prompt=%d cached=%d hit_rate=%.1f%% saved≈$%.4f no_report=%d",
			k, m.Calls, m.Prompt, m.Cached, rate, m.SavedMoney, m.NoReport)
	}
}
