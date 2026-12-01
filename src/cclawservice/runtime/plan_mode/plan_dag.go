/**
* 计划生成之后生成一个DAG图,提供给UI展示
**/

package plan_mode

import (
	chatCommon "my.favorite/cclawservice/runtime/common"
)

const (
	estMsPerToolCall = 1500
	estMsPerLLmCall  = 9000
	estMsPerCheck    = 4500
	estMsPerMerge    = 500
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
	SkillID        string        `json:"skillId"`
	TaskCount      int           `json:"taskCount"`
	WaveCount      int           `json:"waveCount"`
	EstTokens      int64         `json:"estTokens"`
	EstLatencyMs   int64         `json:"estLatencyMs"` // milli-second
	CriticalPathMs int64         `json:"criticalPathMs"`
	MaterialFiles  int           `json:"materialFiles"`
	MaterialBytes  int64         `json:"materialBytes"`
	Targets        []PlanTarget  `json:"targets,omitempty"`
	Warnings       []string      `json:"warnings,omitempty"`
	Tasks          []PlanDAGNode `json:"tasks"`
}

func BuildDAG(plan Plan) PlanDAG {
	nodes := make([]PlanDAGNode, 0, len(plan.Tasks))

	for _, task := range plan.Tasks {
		estMs := estimateTaskMilliSecond(task)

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

	waveCount := plan.Waves // 波次 = 最大深度 + 1,非节点数
	if waveCount <= 0 {
		for _, node := range nodes {
			if node.Depth+1 > waveCount {
				waveCount = node.Depth + 1
			}
		}
	}

	taskCount := plan.TaskCount
	if taskCount <= 0 {
		taskCount = len(nodes)
	}

	levelMax := map[int]int64{}
	for _, node := range nodes {
		if node.EstMs > levelMax[node.Depth] {
			levelMax[node.Depth] = node.EstMs
		}
	}

	var criticalPathMs int64
	for _, ms := range levelMax {
		criticalPathMs += ms
	}

	return PlanDAG{
		SkillID:        plan.SkillID,
		TaskCount:      taskCount,
		WaveCount:      waveCount,
		EstTokens:      plan.EstTokens,
		EstLatencyMs:   plan.EstLatency.Milliseconds(),
		CriticalPathMs: criticalPathMs,
		MaterialFiles:  plan.MaterialFiles,
		MaterialBytes:  plan.MaterialBytes,
		Targets:        plan.Targets,
		Warnings:       plan.Warnings,
		Tasks:          nodes,
	}
}

func estimateTaskMilliSecond(task PlanTask) int64 {
	switch task.Kind {
	case chatCommon.PlanTaskLLM:
		return estMsPerLLmCall
	case chatCommon.PlanTaskCheck:
		return estMsPerCheck
	case chatCommon.PlanTaskMerge:
		return estMsPerMerge
	default:
		return estMsPerToolCall
	}
}
