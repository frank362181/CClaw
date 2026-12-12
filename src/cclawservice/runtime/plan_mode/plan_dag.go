/**
* 计划生成之后生成一个DAG图,提供给UI展示
**/

package plan_mode

import (
	"strings"

	"my.favorite/cclawservice/harness/observatory/metrics"
	chatCommon "my.favorite/cclawservice/runtime/common"
	"my.favorite/cclawservice/runtime/cost"
	"my.favorite/platformutility/logging"
)

const (
	estMsPerToolCall = 1500
	estMsPerLLmCall  = 60000
	estMsPerCheck    = 4500
	estMsPerMerge    = 500

	planOCRFactor = 6.0 // 有ocr时可能需要很长时间
)

type PlanDAGNode struct {
	ID          string   `json:"id"`
	ParentID    string   `json:"parentId,omitempty"`
	Section     string   `json:"section,omitempty"`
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
	SkillID        string                  `json:"skillId"`
	TaskCount      int                     `json:"taskCount"`
	WaveCount      int                     `json:"waveCount"`
	EstTokens      int64                   `json:"estTokens"`
	EstLatencyMs   int64                   `json:"estLatencyMs"` // milli-second
	CriticalPathMs int64                   `json:"criticalPathMs"`
	MaterialFiles  int                     `json:"materialFiles"`
	MaterialBytes  int64                   `json:"materialBytes"`
	Targets        []chatCommon.PlanTarget `json:"targets,omitempty"`
	Warnings       []string                `json:"warnings,omitempty"`
	Tasks          []PlanDAGNode           `json:"tasks"`
}

func BuildDAG(plan chatCommon.Plan, scale cost.MaterialScaleSnapshot) PlanDAG {
	ingestMs := cost.EstimateMaterialLatency(scale, 0).Milliseconds()
	if ingestMs <= 0 {
		ingestMs = estMsPerToolCall
	}
	nodes := make([]PlanDAGNode, 0, len(plan.Tasks))
	levelMax := make(map[int]int64, 8)
	levelPeak := make(map[int]string, 8)

	var estMs int64
	for _, task := range plan.Tasks {
		if task.ID == "ingest" && ingestMs > 0 {
			estMs = ingestMs
		} else {
			estMs = estimateTaskMilliSecond(task)
		}

		if !task.Conditional && estMs > levelMax[task.Depth] {
			levelMax[task.Depth] = estMs
			levelPeak[task.Depth] = task.ID
		}

		nodes = append(nodes, PlanDAGNode{
			ID:          task.ID,
			ParentID:    task.ParentID,
			Section:     task.Section,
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
		SkillID:        plan.SkillID,
		TaskCount:      taskCount,
		WaveCount:      waveCount,
		EstTokens:      plan.EstTokens,
		EstLatencyMs:   plan.EstLatency.Milliseconds(),
		CriticalPathMs: estimateCriticalPathMilliSecond(plan.Tasks, ingestMs),
		MaterialFiles:  plan.MaterialFiles,
		MaterialBytes:  plan.MaterialBytes,
		Targets:        plan.Targets,
		Warnings:       plan.Warnings,
		Tasks:          nodes,
	}
}

func estimateCriticalPathMilliSecond(tasks []chatCommon.PlanTask, ingestMs int64) int64 {
	levelMax := make(map[int]int64, 8)
	for _, task := range tasks {
		if task.Conditional {
			continue
		}

		ms := estimateTaskMilliSecond(task)
		if task.ID == "ingest" && ingestMs > 0 {
			ms = ingestMs
			if ocrEnabled(task) {
				ms = int64(float64(ms) * planOCRFactor)
			}
		}

		if ms > levelMax[task.Depth] {
			levelMax[task.Depth] = ms
		}
	}

	var total int64
	for _, ms := range levelMax {
		total += ms
	}

	return total
}

func estimateTaskMilliSecond(task chatCommon.PlanTask) int64 {
	var ms int64
	switch task.Kind {
	case chatCommon.PlanTaskLLM:
		ms = estMsPerLLmCall
	case chatCommon.PlanTaskCheck:
		ms = estMsPerCheck
	case chatCommon.PlanTaskMerge:
		ms = estMsPerMerge
	default:
		ms = estMsPerToolCall
	}

	if ocrEnabled(task) {
		ms = int64(float64(ms) * planOCRFactor)
	}

	return ms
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
