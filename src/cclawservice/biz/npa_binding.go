/**
* 设计目的:
*	把与业务相关的数据和业务接入到SOP的Artifact/Gap上,业务方之需要调用RegisterBizBuilt即可
*
* 设计意图:
* - 只有一个适配点:将来新的行业SKILl,依葫芦画瓢写一个xxx_binding.go;
* - 任务完成后的检查器由门禁task.Gate决定,绑定表"门径名 -> npa纯函数"映射,避免运行反向映射
*
**/

package biz

import (
	"strings"

	"my.favorite/cclawservice/biz/common"
	"my.favorite/cclawservice/biz/npa"
	"my.favorite/cclawservice/config"
	hCommon "my.favorite/cclawservice/harness/common"
	chatCommon "my.favorite/cclawservice/runtime/common"
	"my.favorite/cclawservice/runtime/plan_mode"
)

var (
	npaExtractors = map[string]chatCommon.ArtifactExtractor{
		npa.ToolNameIngest:         getExtractSchema,
		npa.ToolNameExtractMetrics: getExtractSchema,
		npa.ToolNameSaveOK:         getExtractSchema,
	}

	npaBarriers = map[string]plan_mode.Barrie{
		npa.CheckerNameMaterialsManifest: getBarrieSchema(npa.MaterialsManifestChecker),
		npa.CheckerNameMetricsReconciled: getBarrieSchema(npa.MetricsReconciledChecker),
		npa.CheckNameSaveOK:              getBarrieSchema(npa.SaveOKChecker),
	}
)

func GetNpaExtractors() map[string]chatCommon.ArtifactExtractor {
	return npaExtractors
}

func GetNpaBarriers() map[string]plan_mode.Barrie {
	return npaBarriers
}

const (
	TypeNameNPA string = "npa-report"
)

// GetNegotiationSpec 返回协商的检查接口实现类
//   - workRoot:agent 启动目录(解析相对 project_dir 用)
//   - materialsRoot:服务级工作区根(<exeDir>/workspace),报告产出固定落在 <materialsRoot>/reports 下
func GetNegotiationSpec(skillId string, fm hCommon.SkillFrontMatter, chattingConfig config.ChatConfig, workRoot, materialsRoot string) common.INegotiationSpec {
	switch strings.ToLower(strings.TrimSpace(skillId)) {
	case TypeNameNPA:
		return npa.NewNPANegotiationSpec(fm, chattingConfig.Negotiation.ProjectDir, workRoot, materialsRoot)
	default:
		return nil
	}
}

// GetSopPolicy 根据SKILL的名称返回业务扩展点的bundle
func GetSopPolicy(skillID string) common.SopPolicyBundle {
	switch strings.ToLower(strings.TrimSpace(skillID)) {
	case TypeNameNPA:
		return common.SopPolicyBundle{
			Content:     npa.NewReportContentPolicy(),
			PlanDisplay: npa.NewReportDisplayPolicy(),
			Checker:     npa.NewReportChecker(),
			Result:      npa.NewReportResultPolicy(),
		}
	default:
		return common.SopPolicyBundle{
			Content:     common.NopSopContentPolicy{},
			PlanDisplay: common.NopPlanDisplayPolicy{},
			Checker:     common.NopChecker{},
			Result:      common.NopResultPolicy{},
		}
	}
}

// 工具输出 -> Artifact
func getExtractSchema(planTask chatCommon.PlanTask, raw string) (common.Artifact, error) {
	extracted, err := npa.ExtractToolArtifact(planTask.Action, raw)
	if err != nil {
		return common.Artifact{}, err
	}

	name := planTask.Produces
	if name == "" {
		name = extracted.Name
	}

	return common.Artifact{
		Name:         name,
		ArtifactKind: extracted.TAKind,
		AbsolutePath: extracted.Ref,
		Fields:       extracted.Fields,
	}, nil
}

func getBarrieSchema(barrie func(fields map[string]string) []npa.Finding) plan_mode.Barrie {
	return func(in plan_mode.TaskBarrierInput) []chatCommon.Gap {
		findings := barrie(in.Output.Fields)
		if len(findings) == 0 {
			return nil
		}

		gaps := make([]chatCommon.Gap, 0, len(findings))
		for _, finding := range findings {
			severity := chatCommon.SeverityWarning
			if finding.Fatal {
				severity = chatCommon.SeverityFail
			}

			gaps = append(gaps, chatCommon.Gap{
				Code:     strings.TrimSpace(finding.Code),
				TaskID:   in.Task.ID,
				Section:  in.Task.Section,
				Detail:   finding.Detail,
				Severity: severity,
			})
		}

		return gaps
	}
}
