/**
* 执行结果摘要的业务表述
*
* 把框架/校验发现的问题翻译成业务人员看得懂的 标记/标题/描述/建议
* 避免把 compose#collateral等这类内部任务ID与英文检查项直接甩给业务界面
*
**/

package npa

import (
	"fmt"
	"strings"

	"my.favorite/cclawservice/biz/common"
)

type NReportResultPolicy struct{}

var _ common.ISopResultPolicy = NReportResultPolicy{}

func NewReportResultPolicy() common.ISopResultPolicy {
	return NReportResultPolicy{}
}

func (NReportResultPolicy) ReportArtifactName(spec common.ISpec) string {
	return ArtifactReportPath
}

func (NReportResultPolicy) DescribeIssue(req common.SopIssueRequest) (common.SopIssueAdvice, bool) {
	subject := issueSubject(req)

	switch strings.ToLower(strings.TrimSpace(req.Code)) {
	// ---------- 框架侧问题 ----------
	case common.SopIssueSectionDegraded:
		// 章节:报告正文里是占位内容,需要人工补写
		if strings.TrimSpace(req.SectionTitle) != common.BizBlankString {
			return common.SopIssueAdvice{
				Mark:        "需人工补写",
				Title:       subject + "未生成正文",
				Description: withCause("该部分自动生成未成功，报告中目前只有占位提示，内容不完整。", req.Cause),
				Suggestion:  "请人工补写该部分内容；或重新发起生成（可适当缩小材料范围）。",
			}, true
		}
		// 非章节步骤(如质控评审):产出不是报告正文,说"未生成正文/请人工补写"会误导业务
		return common.SopIssueAdvice{
			Mark:        "未有效完成",
			Title:       subject + "未生成有效结果",
			Description: withCause("该步骤自动生成未成功，当前仅保留占位内容，其结果不可用。", req.Cause),
			Suggestion:  "请重新发起生成；若仍需该步骤的结果，请人工补充或复核。",
		}, true

	case common.SopIssueTaskFailed:
		return common.SopIssueAdvice{
			Mark:        "执行失败",
			Title:       subject + "执行失败",
			Description: withCause("该步骤未能完成，其对应内容缺失，报告可能不完整。", req.Cause),
			Suggestion:  "请重新发起生成；若反复失败，请联系管理员查看服务日志。",
		}, true

	case common.SopIssueTaskBlocked:
		count := req.Count
		if count <= 0 {
			count = countLabels(req.Detail)
		}
		desc := "受上游步骤失败影响，后续有步骤未执行。"
		if detail := strings.TrimSpace(req.Detail); detail != common.BizBlankString {
			desc = "受上游步骤失败影响，以下步骤未执行：" + detail + "。"
		}
		return common.SopIssueAdvice{
			Mark:        "未执行",
			Title:       fmt.Sprintf("有 %d 个后续步骤未执行", count),
			Description: desc,
			Suggestion:  "请先处理上述失败项，再重新发起生成。",
		}, true

	case common.SopIssueLLMTruncated:
		return common.SopIssueAdvice{
			Mark:        "内容可能不完整",
			Title:       subject + "内容达到长度上限",
			Description: "该部分生成内容达到单次输出上限，结尾可能被截断。",
			Suggestion:  "请人工核对并补全该部分内容。",
		}, true

	case common.SopIssueReportMissing:
		return common.SopIssueAdvice{
			Mark:        "报告未生成",
			Title:       "报告文件未生成",
			Description: "本次执行没有产出可交付的报告文件。",
			Suggestion:  "请先处理上述问题后重新发起生成。",
		}, true

	// ---------- 报告内容校验(verify 步骤的 checks,名称来自 SKILL.md) ----------
	case "section_complete":
		return common.SopIssueAdvice{
			Mark:        "校验未通过",
			Title:       "报告章节完整性校验未通过",
			Description: fallbackText(req.Detail, "报告的章节不完整或存在占位内容。"),
			Suggestion:  "请补写缺失或为占位内容的章节后重新校验。",
		}, true

	case "citations_exist", "citation_exist":
		return common.SopIssueAdvice{
			Mark:        "校验未通过",
			Title:       "引用来源校验未通过",
			Description: fallbackText(req.Detail, "报告的引用标注不足或缺少页码。"),
			Suggestion:  "请为关键数字与结论补充来源及页码后再交付。",
		}, true

	case "numbers_traceable":
		return common.SopIssueAdvice{
			Mark:        "校验未通过",
			Title:       "数字可追溯性校验未通过",
			Description: fallbackText(req.Detail, "报告中有数字无法在材料中找到出处。"),
			Suggestion:  "请核对这些数字并补充来源，或按材料改正。",
		}, true

	case "no_invention":
		return common.SopIssueAdvice{
			Mark:        "校验未通过",
			Title:       "报告内容与材料不一致",
			Description: fallbackText(req.Detail, "报告中出现了材料中查不到的信息。"),
			Suggestion:  "请核对并删除或修正材料中未记载的内容。",
		}, true

	case "materials_consistent":
		return common.SopIssueAdvice{
			Mark:        "校验未通过",
			Title:       "报告与材料清单不一致",
			Description: fallbackText(req.Detail, "报告所述材料份数与材料清单不一致。"),
			Suggestion:  "请核对材料份数，统一后再重新生成。",
		}, true

	case "derived_recompute":
		return common.SopIssueAdvice{
			Mark:        "校验未通过",
			Title:       "派生数据复核未通过",
			Description: fallbackText(req.Detail, "报告中的合计/占比等派生数据复核不一致。"),
			Suggestion:  "请复核派生数据的计算口径并修正。",
		}, true

	case "check_not_configured":
		return common.SopIssueAdvice{
			Mark:        "未校验",
			Title:       "有检查项未配置，未能自动校验",
			Description: fallbackText(req.Detail, "该检查项在当前版本未实现。"),
			Suggestion:  "请联系管理员配置该检查项后再交付。",
		}, true

	// ---------- 材料解析/抽取阶段的检查(ingest / extract 的 gate) ----------
	case "materials_mismatch", "materials_check_failed":
		return common.SopIssueAdvice{
			Mark:        "材料未解析完整",
			Title:       "材料清单与实际解析份数不一致",
			Description: fallbackText(req.Detail, "部分材料可能未被正确解析。"),
			Suggestion:  "请检查材料文件是否完整、是否可读，然后重新发起生成。",
		}, true

	case "documents_mismatch":
		return common.SopIssueAdvice{
			Mark:        "材料未解析完整",
			Title:       "提取到的文档数与材料份数不一致",
			Description: fallbackText(req.Detail, "部分材料未产出可用的文档内容。"),
			Suggestion:  "请检查是否存在重复/损坏文件，处理后重新发起生成。",
		}, true

	case "ocr_required":
		return common.SopIssueAdvice{
			Mark:        "含需识别的图片材料",
			Title:       "部分材料需要 OCR 识别",
			Description: fallbackText(req.Detail, "有材料是图片/扫描件，已自动安排文字识别。"),
			Suggestion:  "请核对识别结果是否完整；若缺失请人工补充。",
		}, true

	case "duplicates_collapsed":
		return common.SopIssueAdvice{
			Mark:        "已合并重复材料",
			Title:       "发现重复材料并已自动合并",
			Description: fallbackText(req.Detail, "材料中存在重复文件。"),
			Suggestion:  "请确认重复材料合并是否正确。",
		}, true

	case "extract_warning":
		return common.SopIssueAdvice{
			Mark:        "需要核对",
			Title:       "指标抽取过程存在告警",
			Description: fallbackText(req.Detail, "指标抽取时出现了告警。"),
			Suggestion:  "请人工核对关键指标是否完整准确。",
		}, true

	case "save_failed":
		return common.SopIssueAdvice{
			Mark:        "保存失败",
			Title:       "报告文件保存失败",
			Description: fallbackText(req.Detail, "报告未能写入工作区。"),
			Suggestion:  "请检查工作区目录权限后重新发起生成。",
		}, true
	}

	return common.SopIssueAdvice{}, false
}

// issueSubject 问题主体:优先章节名,其次步骤名,最后"报告"
func issueSubject(req common.SopIssueRequest) string {
	if title := strings.TrimSpace(req.SectionTitle); title != common.BizBlankString {
		return "章节「" + title + "」"
	}

	if label := strings.TrimSpace(req.TaskLabel); label != common.BizBlankString {
		return "步骤「" + label + "」"
	}

	return "报告"
}

func withCause(base, cause string) string {
	cause = strings.TrimSpace(cause)
	if cause == common.BizBlankString {
		return base
	}

	return base + "（原因：" + cause + "）"
}

func fallbackText(value, def string) string {
	if text := strings.TrimSpace(value); text != common.BizBlankString {
		return text
	}

	return def
}

func countLabels(detail string) int {
	text := strings.TrimSpace(detail)
	if text == common.BizBlankString {
		return 0
	}

	return len(strings.Split(text, "、"))
}
