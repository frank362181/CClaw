/**
* NPA 业务对 plan_mode 三个端口的实现
*
* 原散落在框架里的 npa 逻辑(材料摘要、章节标题、写作指令、报告校验)
* 全部收回本文件:框架只依赖接口,本文件依赖框架的契约。
**/

package npa

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	bizCommon "my.favorite/cclawservice/biz/common"
)

const (
	// 校验用正文上限,不做内容裁剪
	defaultSopCheckCorpusCapacity = 4_000_000
)

// ============================ 内容策略 ============================

type NReportContentPolicy struct{}

var _ bizCommon.ISopContentPolicy = NReportContentPolicy{}

func NewReportContentPolicy() bizCommon.ISopContentPolicy { return NReportContentPolicy{} }

func (NReportContentPolicy) DigestMaterials(req bizCommon.SopDigestRequest) (string, int) {
	return BuildSectionMaterialDigest(req.Section, req.Materials, req.Budget)
}

func (NReportContentPolicy) SectionTitle(section string) string { return GetSectionTitle(section) }

func (NReportContentPolicy) SectionHeading(section string) string { return GetHeadingTitle(section) }

func (NReportContentPolicy) StripLeadingHeading(text, section string, maxStrip int) string {
	return StripLeadingString(text, section, maxStrip)
}

func (NReportContentPolicy) SectionOutputBudgetTokens(section string) int {
	return GetSectionOutputBudgetTokens(section)
}

func (NReportContentPolicy) RoleSystemPrompt(role string) string { return GetNPARoleStringPrompt(role) }

// TaskInstruction 尽调报告的写作契约(原 runtime/common.BuildLLMTaskRequest 里的硬编码段落)
func (NReportContentPolicy) TaskInstruction(req bizCommon.SopTaskInstructionRequest) string {
	var sb strings.Builder
	sb.WriteString("本次任务：")
	if req.Section != bizCommon.BizBlankString {
		sb.WriteString("撰写报告章节「" + GetSectionTitle(req.Section) + "」")
	} else {
		sb.WriteString("执行 " + req.Action + " 任务")
	}
	sb.WriteString("\n")
	if req.Produces != bizCommon.BizBlankString {
		sb.WriteString("产物名：" + req.Produces + "\n")
	}
	if len(req.Needs) > 0 {
		sb.WriteString("依赖产物：" + strings.Join(req.Needs, "、") + "\n")
	}
	sb.WriteString("\n要求：\n")
	sb.WriteString("1. **不要输出任何章节标题**（`#`/`##` 开头的一级、二级标题由系统统一添加），直接从「### （一）…」等正文小节开始。\n")
	if strings.EqualFold(req.Cite, "required") {
		sb.WriteString("2. 每个数字/结论后面必须标注来源，格式：[来源:文件名 p页码]；" +
			"材料摘录中的 [pN] 即为页码，引用时必须换成写具体数字（如 p3），不得写「页码待补充」。\n")
	} else {
		sb.WriteString("2. 关键结论尽量标注来源。\n")
	}
	if req.ForbidInvent {
		sb.WriteString("3. 材料中查不到的字段必须写「未见」或「待补充」，严禁编造。\n")
	}
	sb.WriteString("4. 与本章无关的材料片段不要引用。\n")

	// 同一标的在"网络询价/评估价/拍卖起拍价/成交价"中常出现多个数字：
	// 必须写明口径与取值理由，否则不同章节会各取一个价，读者无法判断谁对。
	sb.WriteString("5. 同一标的出现多个价格时，必须注明口径（网络询价/评估价/起拍价/成交价）、对应文书与页码，并说明本章取值理由。\n")
	// 金额统一千分位，便于人工核对（本轮六节写成 1171449，其它节写成 1,171,449）
	sb.WriteString("6. 金额一律使用千分位（如 1,171,449 元），百分比保留一位小数。\n")

	return sb.String()
}

// ============================ 展示策略 ============================

type ReportDisplayPolicy struct{}

var _ bizCommon.IPlanDisplayPolicy = ReportDisplayPolicy{}

func NewReportDisplayPolicy() bizCommon.IPlanDisplayPolicy { return ReportDisplayPolicy{} }

func (ReportDisplayPolicy) MaterialsRoot(spec bizCommon.ISpec) string {
	if spec == nil {
		return bizCommon.BizBlankString
	}
	return strings.TrimSpace(spec.Fields()["project_dir"])
}

func (ReportDisplayPolicy) Headers(spec bizCommon.ISpec) []bizCommon.PlanDisplayField {
	if spec == nil {
		return nil
	}

	fields := spec.Fields()
	archiveNo := strings.TrimSpace(fields["archive_no"])
	if archiveNo == bizCommon.BizBlankString {
		archiveNo = "(未指定)"
	}

	headers := []bizCommon.PlanDisplayField{
		{Key: "archive_no", Label: "档案号", Value: archiveNo},
	}
	if kind := strings.TrimSpace(fields["report_kind"]); kind != bizCommon.BizBlankString {
		headers = append(headers, bizCommon.PlanDisplayField{Key: "report_kind", Label: "类型", Value: kind})
	}

	return headers
}

func (ReportDisplayPolicy) TaskHeaders(spec bizCommon.ISpec) map[string]string { return nil }

// ============================ 检查器 ============================

type ReportChecker struct{}

var _ bizCommon.ISOPChecker = (*ReportChecker)(nil)

func NewReportChecker() bizCommon.ISOPChecker { return &ReportChecker{} }

func (ReportChecker) RunCheck(ctx context.Context, req bizCommon.CheckTaskRequest) []bizCommon.CheckTaskResponse {
	draft := materialRaw(req.Materials["draft"], 0)

	metricsText := materialText(req.Materials["extracted_metrics"], 0)
	parsedText := materialText(req.Materials["parsed_context"], 0)

	metricsRaw := materialRaw(req.Materials["extracted_metrics"], 0)
	parsedRaw := materialRaw(req.Materials["parsed_context"], 0)

	findings := VerifyReport(VerifyRequest{
		Checks:      req.Checks,
		Draft:       draft,
		MetricsText: metricsText,
		ParsedText:  parsedText,
		MetricsJson: metricsRaw,
		ParsedJson:  parsedRaw,
		Spec:        req.Spec,
	})

	out := make([]bizCommon.CheckTaskResponse, 0, len(findings))
	for _, f := range findings {
		out = append(out, bizCommon.CheckTaskResponse{
			Code:   f.Code,
			Detail: f.Detail,
			Fail:   f.Fail,
			Passed: f.Passed,
		})
	}

	return out
}

// ============================ 材料读取(原 plan_mode 私有函数迁入) ============================

func materialText(artifact bizCommon.Artifact, limit int) string {
	raw := strings.TrimSpace(artifact.Context)
	if raw == bizCommon.BizBlankString && artifact.AbsolutePath != bizCommon.BizBlankString {
		data, err := os.ReadFile(artifact.AbsolutePath)
		if err == nil {
			if strings.EqualFold(filepath.Ext(artifact.AbsolutePath), ".json") {
				raw = bizCommon.FlattenJSONEx(data)
			} else {
				raw = string(data)
			}
		}
	}

	if limit <= 0 || limit > defaultSopCheckCorpusCapacity {
		limit = defaultSopCheckCorpusCapacity
	}

	if len([]rune(raw)) > limit {
		raw = bizCommon.TruncateRunes(raw, limit, bizCommon.TruncatedMarker)
	}

	return raw
}

func materialRaw(artifact bizCommon.Artifact, limit int) string {
	raw := strings.TrimSpace(artifact.Context)
	if artifact.AbsolutePath != bizCommon.BizBlankString {
		if data, err := os.ReadFile(artifact.AbsolutePath); err == nil {
			raw = string(data)
		}
	}
	if limit > 0 && len([]rune(raw)) > limit {
		raw = bizCommon.TruncateRunes(raw, limit, bizCommon.TruncatedMarker)
	}

	return raw
}
