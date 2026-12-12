/**
* runtime通用的工具函数
*
**/

package common

import (
	"fmt"
	"sort"
	"strings"

	bizCommon "my.favorite/cclawservice/biz/common"
	"my.favorite/cclawservice/runtime/cost"
	pCommon "my.favorite/platformutility/common"
)

// PlanSummary 一行摘要,用户 UI 对计划进行审批时展示
func (p Plan) PlanSummary() string {
	if len(p.Targets) == 0 {
		return pCommon.BlankString
	}

	parts := make([]string, 0, len(p.Targets))
	for _, t := range p.Targets {
		switch {
		case !t.Found:
			reason := strings.TrimSpace(t.Reason)
			if reason == "" {
				reason = "未找到材料目录"
			}
			parts = append(parts, "⚠️ "+t.Name+"("+reason+")")
		case t.Primary:
			parts = append(parts, "✅ "+t.Name+"(主)")
		default:
			parts = append(parts, "✅ "+t.Name)
		}
	}

	return fmt.Sprintf("共 %d 个目标:%s", len(p.Targets), strings.Join(parts, " / "))
}

func NewPlanState(turnID, sessionId, skillId string, spec bizCommon.ISpec) *PlanState {
	return &PlanState{
		TurnID:     turnID,
		SessionID:  sessionId,
		SkillID:    skillId,
		Spec:       spec,
		TaskStates: make(map[string]PlanTaskState),
		Artifacts:  make(map[string]bizCommon.Artifact),
	}
}

// SortedArtifacts 稳定排序的产物名
func (p PlanState) SortedArtifacts() []string {
	names := make([]string, 0, len(p.Artifacts))
	for name := range p.Artifacts {
		if strings.TrimSpace(name) == pCommon.BlankString {
			continue // 无produces的不留在列表中
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func ParseSeverity(s string) Severity {
	switch strings.ToLower(s) {
	case "info":
		return SeverityInfo
	case "warning":
		return SeverityWarning
	case "fail":
		return SeverityFail
	default:
		return SeverityInfo
	}
}

// DefaultPlanArguments 默认的计划展开参数
func DefaultPlanArguments() PlanArguments {
	return PlanArguments{
		MaxTasks:           defaultMaxTasks,
		ChapterTokens:      defaultChapterTokens,
		ToolReplyTokens:    defaultToolReplyTokens,
		RoundP95:           defaultRoundP95,
		SequentialSections: false, // 默认=true,串行;false=并行

		ScaleSnapshot: cost.DefaultScaleSnapShot(),
	}
}

func (args PlanArguments) Normalize() PlanArguments {
	if args.MaxTasks <= 0 {
		args.MaxTasks = defaultMaxTasks
	}

	if args.ChapterTokens <= 0 {
		args.ChapterTokens = defaultChapterTokens
	}

	if args.ToolReplyTokens <= 0 {
		args.ToolReplyTokens = defaultToolReplyTokens
	}
	if args.RoundP95 <= 0 {
		args.RoundP95 = defaultRoundP95
	}
	return args
}

// SpecFields 获取与业务关联的字段map
func SpecFields(spec bizCommon.ISpec) map[string]string {
	if spec == nil {
		return map[string]string{}
	}

	return spec.Fields()
}

// BuildToolArgsKeys 根据工具函数的入参数创建key
func BuildToolArgsKeys(args map[string]string) string {
	keys := make([]string, 0, len(args))
	for key := range args {
		keys = append(keys, key)
	}

	sort.Strings(keys)
	return strings.Join(keys, ",")
}

// CalcToolArgsBytes 计算工具函数的入参的大小
func CalcToolArgsBytes(args map[string]string) int {
	total := 0
	for key, value := range args {
		total += len(key) + len(value)
	}

	return total

}
