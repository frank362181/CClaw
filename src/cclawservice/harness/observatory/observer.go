/*
* 设计目的：
*	可观测性的入口类
 */

package observatory

import (
	"context"
	"time"

	"my.favorite/cclawservice/common/llmproto"
	"my.favorite/cclawservice/model/dataobject"
	pCommon "my.favorite/platformutility/common"
)

// Observatory 可观测性的统一结构体
type Observatory struct {
	onToken onTokenEvent // token使用量的observer,nil时为关闭,agent启动时注册

	onLLMTiming  onLLMTimingEvent
	onTurnTiming onTurnTimingEvent
}

// 全局统一的可观测性实例
var observatoryInstance = pCommon.GetSingleton(func() *Observatory {
	observer := &Observatory{
		onToken: onObservePrompt, // 注册token使用量的函数

		onLLMTiming:  observerLlmTiming,
		onTurnTiming: observerTurnTiming,
	}

	return observer
}).Instance()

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

// BeginTurn 把回合归因挂到 ctx(返回新 ctx,不修改入参),供底层埋点回填 TurnScope 与 StartOffsetMs
func BeginTurn(ctx context.Context, scope string, start time.Time) context.Context {
	return withTurn(ctx, scope, start.UnixMilli())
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
	}

	if err != nil {
		timing.Err = err.Error()
	}

	reportLlmTiming(ctx, timing, observatoryInstance.onLLMTiming)
}

func OnTurnTiming(ctx context.Context, turnTiming TurnTiming, turnStart time.Time, firstVisibleMs int64, reply string, err error) {
	turnTiming.TotalMs = pCommon.MilliDiff(turnStart)
	turnTiming.FirstVisibleMs = firstVisibleMs
	turnTiming.ReplyRunes = len([]rune(reply))

	if err != nil {
		turnTiming.Err = err.Error()
	}

	reportTurnTiming(ctx, turnTiming, observatoryInstance.onTurnTiming)
}
