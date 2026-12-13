/**
* 计划生成之后生成一个DAG图,提供给UI展示
**/

package plan_mode

import (
	"strings"

	bizCommon "my.favorite/cclawservice/biz/common"
	"my.favorite/cclawservice/harness/observatory/metrics"
	chatCommon "my.favorite/cclawservice/runtime/common"
	"my.favorite/cclawservice/runtime/cost"
	"my.favorite/platformutility/logging"
)

const (
	// 非LLM步骤的基准耗时
	estMsPerToolCall = 1500
	estMsPerCheck    = 4500
	estMsPerMerge    = 500

	planOCRFactor        = 6.0  // 有ocr时可能需要很长时间
	estRetryProbability  = 0.25 // P90 悲观预估系数
	estRepairProbability = 0.15

	latencyBasisModel      = "model"
	latencyBasisCalibrated = "calibrated"
)

type PlanDAGNode struct {
	ID          string   `json:"id"`
	ParentID    string   `json:"parentId,omitempty"`
	Section     string   `json:"section,omitempty"`
	Label       string   `json:"label"` // 给人看的步骤名(GetTaskLabel),UI直接展示
	Kind        string   `json:"kind"`
	Action      string   `json:"action"`
	Needs       []string `json:"needs,omitempty"` // 依赖的产物
	Produces    string   `json:"produces,omitempty"`
	Depth       int      `json:"depth"`
	Gate        string   `json:"gate,omitempty"`
	Conditional bool     `json:"conditional,omitempty"`
	When        string   `json:"when,omitempty"`

	EstMs    int64 `json:"estMs,omitempty"`    // 单节点预计耗时
	Critical bool  `json:"critical,omitempty"` // 是否落在关键路径上
}

type PlanDAG struct {
	SkillID string `json:"skillId"`

	// UI卡片上显示的第一行业务标识
	Headers []bizCommon.PlanDisplayField `json:"headers,omitempty"`

	TaskCount        int                     `json:"taskCount"`
	WaveCount        int                     `json:"waveCount"`
	EstTokens        int64                   `json:"estTokens"`
	EstLatencyMs     int64                   `json:"estLatencyMs"` // milli-second
	EstLatencyLowMs  int64                   `json:"estLatencyLowMs,omitempty"`
	EstLatencyHighMs int64                   `json:"estLatencyHighMs,omitempty"`
	EstBasis         string                  `json:"estBasis,omitempty"`
	CriticalPathMs   int64                   `json:"criticalPathMs"`
	MaterialFiles    int                     `json:"materialFiles"`
	MaterialBytes    int64                   `json:"materialBytes"`
	MaterialTokens   int64                   `json:"materialTokens,omitempty"` // 材料正文折算的tokens(UI第二行)
	Targets          []chatCommon.PlanTarget `json:"targets,omitempty"`
	Warnings         []string                `json:"warnings,omitempty"`
	Tasks            []PlanDAGNode           `json:"tasks"`
}

type LatencyEstimate struct {
	P50Ms    int64 // 主口径:各步骤一次成功的估计
	P90Ms    int64 // 悲观估计:包含重试
	Basis    string
	IngestMs int64 // 材料解析的独立估算
}

func BuildDAG(plan chatCommon.Plan, content bizCommon.ISopContentPolicy, scale cost.MaterialScaleSnapshot) PlanDAG {
	content = bizCommon.GetContentPolicy(content)
	latency := estimatePlanLatency(plan, content, scale)
	pf := cost.DefaultLLMTimeProfile()

	nodes := make([]PlanDAGNode, 0, len(plan.Tasks))
	levelMax := make(map[int]int64, 8)
	levelPeak := make(map[int]string, 8)

	for _, task := range plan.Tasks {
		estMs := estimateTaskLatency(task, content, pf, latency.IngestMs)

		if !task.Conditional && estMs > levelMax[task.Depth] {
			levelMax[task.Depth] = estMs
			levelPeak[task.Depth] = task.ID
		}

		nodes = append(nodes, PlanDAGNode{
			ID:          task.ID,
			ParentID:    task.ParentID,
			Section:     task.Section,
			Label:       GetTaskLabel(content, task),
			Kind:        task.Kind.String(),
			Action:      task.Action,
			Needs:       task.Needs,
			Produces:    task.Produces,
			Depth:       task.Depth,
			Gate:        task.Gate,
			Conditional: task.Conditional,
			When:        task.When,

			EstMs: estMs,
		})
	}

	for i := range nodes {
		if levelPeak[nodes[i].Depth] == nodes[i].ID {
			nodes[i].Critical = true
		}
	}

	derivedWaves := 0
	for _, node := range nodes {
		if node.Depth+1 > derivedWaves {
			derivedWaves = node.Depth + 1
		}
	}

	waveCount := plan.Waves // 波次 = 最大深度 + 1,非节点数
	if waveCount <= 0 {
		waveCount = derivedWaves
	} else if derivedWaves > 0 && waveCount != derivedWaves {
		metrics.GetMetricsRepo().
			Counter("plan_dag_wave_mismatch_total", metrics.Labels{"skill": plan.SkillID}).Inc()
		logging.LogWarnF("plan dag: waveCount mismatch skill=%s declared=%d derived=%d, use derived",
			plan.SkillID, waveCount, derivedWaves)
		waveCount = derivedWaves
	}

	taskCount := plan.TaskCount
	if taskCount <= 0 {
		taskCount = len(nodes)
	}

	return PlanDAG{
		SkillID:          plan.SkillID,
		TaskCount:        taskCount,
		WaveCount:        waveCount,
		EstTokens:        plan.EstTokens,
		EstLatencyMs:     latency.P50Ms,
		EstLatencyLowMs:  latency.P50Ms,
		EstLatencyHighMs: latency.P90Ms,
		EstBasis:         latency.Basis,
		CriticalPathMs:   latency.P50Ms,
		MaterialFiles:    plan.MaterialFiles,
		MaterialBytes:    plan.MaterialBytes,
		Targets:          plan.Targets,
		Warnings:         plan.Warnings,
		Tasks:            nodes,
	}
}

func estimatePlanLatency(plan chatCommon.Plan, content bizCommon.ISopContentPolicy, scale cost.MaterialScaleSnapshot) LatencyEstimate {
	pf := cost.DefaultLLMTimeProfile()
	ingestMs := cost.EstimateMaterialLatency(scale, cost.MaterialLatencyConfig{
		OtherFactor: planOCRFactor,
	}).Milliseconds()

	if ingestMs <= 0 {
		ingestMs = estMsPerToolCall
	}
	p50, p90 := estimateWaves(plan.Tasks, content, pf, ingestMs)
	return LatencyEstimate{
		P50Ms:    p50,
		P90Ms:    p90,
		Basis:    latencyBasisModel,
		IngestMs: ingestMs,
	}
}

// 单波次的聚合统计
type waveStat struct {
	maxMs     int64   // 最慢的一条
	sumTokens int64   // 全部 LLM步的token之间
	llmCount  int     // LLM 步个数
	extra     float64 // 该波次最大的期望额外轮次
	hashTask  bool
}

// 按depth汇总波次
func collectWaves(tasks []chatCommon.PlanTask, content bizCommon.ISopContentPolicy, pf cost.LLMTimeProfile, ingestMs int64) map[int]*waveStat {
	waves := make(map[int]*waveStat, 8)
	for _, task := range tasks {
		if task.Conditional {
			continue // 不占初次波次
		}

		ms, tokens := estimateTaskLatencyPair(task, content, pf, ingestMs)
		wave := waves[task.Depth]
		if wave == nil {
			wave = &waveStat{}
			waves[task.Depth] = wave
		}

		wave.hashTask = true
		if ms > wave.maxMs {
			wave.maxMs = ms
		}
		wave.sumTokens += tokens
		if task.Kind == chatCommon.PlanTaskLLM {
			wave.llmCount++
		}
		if extra := expectedExtraRounds(task); extra > wave.extra {
			wave.extra = extra
		}
	}

	return waves
}

func estimateWaves(tasks []chatCommon.PlanTask, content bizCommon.ISopContentPolicy, pf cost.LLMTimeProfile, ingestMs int64) (p50Ms int64, p90Ms int64) {
	var p50, p90 float64

	for _, wave := range collectWaves(tasks, content, pf, ingestMs) {
		if !wave.hashTask {
			continue
		}

		waveMs := float64(wave.maxMs)
		if wave.llmCount > 0 {
			// 同波次多步并发:受provider聚合吞吐约束
			if agg := pf.ParallelMs(wave.sumTokens); float64(agg) > waveMs {
				waveMs = float64(agg)
			}
		}

		p50 += waveMs
		p90 += waveMs * (1 + wave.extra)
	}

	p50Ms = int64(p50)
	p90Ms = int64(p90)
	if p90Ms < p50Ms {
		p90Ms = p50Ms
	}

	return p50Ms, p90Ms
}

func expectedExtraRounds(task chatCommon.PlanTask) float64 {
	extra := 0.0
	if task.MaxTries > 1 {
		extra += float64(task.MaxTries-1) * estRetryProbability
	}

	if task.MaxRounds > 1 {
		extra += float64(task.MaxRounds-1) * estRepairProbability
	}

	return extra
}

func estimateTaskLatency(task chatCommon.PlanTask, content bizCommon.ISopContentPolicy, pf cost.LLMTimeProfile, ingestMs int64) int64 {
	ms, _ := estimateTaskLatencyPair(task, content, pf, ingestMs)
	return ms
}

// 单步耗时 + 该步的 token,也是返回该两个值
func estimateTaskLatencyPair(task chatCommon.PlanTask, content bizCommon.ISopContentPolicy, pf cost.LLMTimeProfile, ingestMs int64) (ms int64, tokens int64) {
	switch task.Kind {
	case chatCommon.PlanTaskLLM:
		tokens = pf.StepTokens(cost.ResolveLLMTaskMaxTokens(task.Contract.MaxTokens, task.Section, content))
		return pf.StepMs(tokens), tokens
	case chatCommon.PlanTaskCheck:
		return estMsPerCheck, 0
	case chatCommon.PlanTaskMerge:
		return estMsPerMerge, 0
	default:
		if task.ID == "ingest" && ingestMs > 0 {
			return ingestMs, 0
		}

		return estMsPerToolCall, 0
	}
}

func ocrEnabled(task chatCommon.PlanTask) bool {
	value, ok := task.Args["ocr"]
	if !ok {
		return false
	}

	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "auto", "1", "yes", "on":
		return true
	}

	return false
}
