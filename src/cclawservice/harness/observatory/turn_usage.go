/**
* 一轮对话的 token 用量汇总
*
* 用途:
*   - 前端「输出」面板展示每次聊天的 token 消耗(agent / model / prompt / completion /
*     cache / miss / 命中率);
*   - 与指标(llm_tokens_total / llm_cost_total)互补:指标是全局聚合,这里是"按轮"明细
*
* 设计:
*   - 写入点只有一处:OnLlmTiming(每次上游调用结束都有 usage,含失败调用)
*   - 按 turnId 归因:turnId 由 chatting_service 写入 ctx(observatory.WithTurnID)
*   - 有界存储:超过 turnUsageMaxEntries 或超过 TTL 自动清理,避免长跑进程内存增长
*   - 读走一次拷贝,SSE 下发时不会与写入竞争
**/

package observatory

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	pCommon "my.favorite/platformutility/common"
)

const (
	// turnUsageTTL 一条按轮用量的保留时长(前端拉取是即时的,留一段时间便于排障)
	turnUsageTTL = 30 * time.Minute
	// turnUsageMaxEntries 最多保留多少轮,超出后按最久未更新淘汰
	turnUsageMaxEntries = 2000
)

// TurnUsage 一轮对话的 token 用量(供 UI 直接渲染)
type TurnUsage struct {
	TurnID     string   `json:"turnId"`
	Agent      string   `json:"agent"`  // agent 名称/标识
	Models     []string `json:"models"` // 本轮涉及的所有模型(通常只有 1 个)
	Model      string   `json:"model"`  // 最近一次调用的模型
	Prompt     int      `json:"prompt"` // 输入 token 累计(含工具结果回填)
	Completion int      `json:"completion"`
	Cached     int      `json:"cached"` // 前缀缓存命中(输入侧)
	Miss       int      `json:"miss"`   // 未命中(输入侧) = Prompt - Cached
	Total      int      `json:"total"`  // Prompt + Completion
	Rate       float64  `json:"rate"`   // 缓存命中率(%),保留 1 位小数
	Calls      int      `json:"calls"`
	UpdatedAt  int64    `json:"at"`
}

// GetTurnUsage 取某一轮的用量快照;ok=false 表示该轮没有 LLM 用量(或已过期)。
func GetTurnUsage(turnID string) (TurnUsage, bool) {
	turnID = strings.TrimSpace(turnID)
	if turnID == pCommon.BlankString {
		return TurnUsage{}, false
	}

	turnUsageRepo.lock.Lock()
	defer turnUsageRepo.lock.Unlock()

	entry := turnUsageRepo.entries[turnID]
	if entry == nil {
		return TurnUsage{}, false
	}
	if time.Since(entry.lastSeen) > turnUsageTTL {
		delete(turnUsageRepo.entries, turnID)
		return TurnUsage{}, false
	}

	out := entry.usage
	if len(entry.models) > 0 {
		out.Models = make([]string, 0, len(entry.models))
		for m := range entry.models {
			out.Models = append(out.Models, m)
		}
		sort.Strings(out.Models)
	}

	out.Miss = out.Prompt - out.Cached
	if out.Miss < 0 {
		out.Miss = 0
	}
	out.Total = out.Prompt + out.Completion
	if out.Prompt > 0 {
		out.Rate = float64(int(float64(out.Cached)/float64(out.Prompt)*1000+0.5)) / 10
	}

	return out, true
}

type turnUsageEntry struct {
	usage    TurnUsage
	models   map[string]struct{}
	lastSeen time.Time
}

var turnUsageRepo = struct {
	lock    sync.Mutex
	entries map[string]*turnUsageEntry
}{entries: make(map[string]*turnUsageEntry)}

// recordTurnUsage 按 turnId 累加一次 LLM 调用的用量。
// turnId 为空(非聊天链路/未归因)时直接忽略,不产生副作用。
func recordTurnUsage(ctx context.Context, model string, prompt, completion, cached int) {
	turnID := strings.TrimSpace(TurnIDFrom(ctx))
	if turnID == pCommon.BlankString {
		return
	}

	if prompt < 0 {
		prompt = 0
	}
	if completion < 0 {
		completion = 0
	}
	if cached < 0 {
		cached = 0
	}
	if cached > prompt {
		cached = prompt
	}

	now := time.Now()

	turnUsageRepo.lock.Lock()
	defer turnUsageRepo.lock.Unlock()

	entry := turnUsageRepo.entries[turnID]
	if entry == nil {
		entry = &turnUsageEntry{models: make(map[string]struct{}, 2)}
		turnUsageRepo.entries[turnID] = entry
	}

	entry.usage.TurnID = turnID
	entry.usage.Agent = AgentFrom(ctx)
	if m := strings.TrimSpace(model); m != pCommon.BlankString {
		entry.usage.Model = m
		entry.models[m] = struct{}{}
	}
	entry.usage.Prompt += prompt
	entry.usage.Completion += completion
	entry.usage.Cached += cached
	entry.usage.Calls++
	entry.usage.UpdatedAt = now.Unix()
	entry.lastSeen = now

	evictTurnUsageLocked(now)
}

// evictTurnUsageLocked 清理过期条目;条目过多时按最久未更新淘汰。调用方须持锁。
func evictTurnUsageLocked(now time.Time) {
	for id, entry := range turnUsageRepo.entries {
		if now.Sub(entry.lastSeen) > turnUsageTTL {
			delete(turnUsageRepo.entries, id)
		}
	}

	if len(turnUsageRepo.entries) <= turnUsageMaxEntries {
		return
	}

	// 超限:按 lastSeen 升序删除超额部分(一次插入只多 1 条,开销可控)
	type pair struct {
		id   string
		seen time.Time
	}
	list := make([]pair, 0, len(turnUsageRepo.entries))
	for id, entry := range turnUsageRepo.entries {
		list = append(list, pair{id: id, seen: entry.lastSeen})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].seen.Before(list[j].seen) })

	remove := len(list) - turnUsageMaxEntries
	for i := 0; i < remove; i++ {
		delete(turnUsageRepo.entries, list[i].id)
	}
}
