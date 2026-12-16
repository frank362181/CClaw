/**
* sop_policy的nop操作,为无业务实际提供接口实现时提供兜底
**/

package common

import (
	"sort"
	"strings"
)

const (
	nopDigestDefaultBudget = 8000 // 通用摘要默认预算(rune)
	nopDigestMaxRunes      = 64 * 1024
)

// NopSopContentPolicy 通用内容策略:不映射标题、不裁剪结构、只做安全兜底
type NopSopContentPolicy struct{}

func (NopSopContentPolicy) DigestMaterials(req SopDigestRequest) (text string, used int) {
	budget := req.Budget
	if budget <= 0 {
		budget = nopDigestDefaultBudget
	}

	names := make([]string, 0, len(req.Materials))
	for name := range req.Materials {
		names = append(names, name)
	}
	sort.Strings(names)

	var sb strings.Builder
	used = 0
	for _, name := range names {
		body := strings.TrimSpace(GetArtifactBody(req.Materials[name]))
		if body == BizBlankString {
			continue
		}

		rest := budget - used
		if rest <= 0 {
			break
		}

		if len([]rune(body)) > rest {
			body = TruncateRunes(body, rest, TruncatedMarker)
		}

		if used > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString("=== " + name + " ===\n" + body)
		used += len([]rune(body))
	}

	return sb.String(), used
}

func (NopSopContentPolicy) DigestMaterialsSplit(req SopDigestRequest) SopMaterialDigest {
	text, used := NopSopContentPolicy{}.DigestMaterials(req)
	return SopMaterialDigest{Section: text, SectionUsed: used}
}

func (NopSopContentPolicy) SectionTitle(string) string { return BizBlankString }

func (NopSopContentPolicy) SectionHeading(string) string { return BizBlankString }

func (NopSopContentPolicy) StripLeadingHeading(text, section string, maxStrip int) string {
	return text
}

func (NopSopContentPolicy) SectionOutputBudgetTokens(string) int { return 0 }

func (NopSopContentPolicy) RolePrompt(role string) string {
	return "你是执行本步骤的助手。严格按任务要求输出；材料中没有的信息不要编造，无法确认的内容如实说明。"
}

func (NopSopContentPolicy) CommonInstruction(req SopTaskInstructionRequest) string {
	var sb strings.Builder
	sb.WriteString("要求：\n")
	sb.WriteString("1. 只输出本任务要求的内容，不要复述任务描述。\n")
	if req.ForbidInvent {
		sb.WriteString("2. 材料中查不到的信息必须明确写「未见」或「待补充」，严禁编造。\n")
	} else {
		sb.WriteString("2. 无法确认的内容如实说明，不要编造。\n")
	}

	sb.WriteString("3. 不要引用于本任务无关的材料片段。\n")
	return sb.String()
}

func (NopSopContentPolicy) TaskInstruction(req SopTaskInstructionRequest) string {
	var sb strings.Builder
	sb.WriteString("本次任务：")
	if req.Section != BizBlankString {
		sb.WriteString("处理「" + req.Section + "」")
	} else if req.Action != BizBlankString {
		sb.WriteString("执行 " + req.Action + " 任务")
	} else {
		sb.WriteString(req.TaskID)
	}
	sb.WriteString("\n")

	if req.Produces != BizBlankString {
		sb.WriteString("产物名：" + req.Produces + "\n")
	}
	if len(req.Needs) > 0 {
		sb.WriteString("依赖产物：" + strings.Join(req.Needs, "、") + "\n")
	}

	return sb.String()
}

var _ ISopContentPolicy = NopSopContentPolicy{}

// 展示策略

type NopPlanDisplayPolicy struct{}

func (NopPlanDisplayPolicy) MaterialsRoot(ISpec) string { return BizBlankString }

func (NopPlanDisplayPolicy) Headers(ISpec) []PlanDisplayField { return nil }

func (NopPlanDisplayPolicy) TaskHeaders(ISpec) map[string]string { return nil }

var _ IPlanDisplayPolicy = NopPlanDisplayPolicy{}

type NopResultPolicy struct{}

var _ ISopResultPolicy = NopResultPolicy{}

func (NopResultPolicy) ReportArtifactName(spec ISpec) string { return BizBlankString }
func (NopResultPolicy) DescribeIssue(req SopIssueRequest) (SopIssueAdvice, bool) {
	return SopIssueAdvice{}, false
}
