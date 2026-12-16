/**
* 面向业务人员看的懂的SOP执行结果摘要
**/

package plan_mode

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	bizCommon "my.favorite/cclawservice/biz/common"
	"my.favorite/cclawservice/common"
	chatCommon "my.favorite/cclawservice/runtime/common"
	pCommon "my.favorite/platformutility/common"
)

// PlanResultIssue 面向业务人员的一条问题:标记 + 标题 + 描述 + 建议
type PlanResultIssue struct {
	Code        string `json:"code"`                  // 机器码(排查用,UI不解析)
	Severity    string `json:"severity"`              // error | warning | error
	Mark        string `json:"mark"`                  // 标记
	Title       string `json:"title"`                 // 一句话标题
	Description string `json:"description,omitempty"` // 问题描述
	Suggestion  string `json:"suggestion,omitempty"`  // 处理建议
	TaskID      string `json:"task_id,omitempty"`     // 关联步骤ID
	Section     string `json:"section,omitempty"`     // 关联章节
}

// PlanResultCounts 执行计数(计数明细:给日志 / 排查看,不直接展示给业务人员)
type PlanResultCounts struct {
	Total     int `json:"total"`
	Succeeded int `json:"succeeded"`
	Degraded  int `json:"degraded"`
	Failed    int `json:"failed"`
	Blocked   int `json:"blocked"`
	Skipped   int `json:"skipped"`
	Canceled  int `json:"canceled"`
}

// PlanResultSummary 一条计划执行的结论(下发 plan.result 事件 + 生成文本答复)
type PlanResultSummary struct {
	Status     string            `json:"status"` // succeeded | degraded | failed | canceled
	Headline   string            `json:"headline"`
	ReportName string            `json:"reportName,omitempty"`
	ReportPath string            `json:"reportPath,omitempty"`
	Issues     []PlanResultIssue `json:"issues,omitempty"`
	Counts     PlanResultCounts  `json:"counts"`
}

// BuildSOPResultSummary 将执行结果收敛成面向业务人员的结论
func BuildSOPResultSummary(result chatCommon.PlanResult, plan chatCommon.Plan, total int,
	content bizCommon.ISopContentPolicy, resultPolicy bizCommon.ISopResultPolicy) PlanResultSummary {
	content = bizCommon.GetContentPolicy(content)
	resultPolicy = bizCommon.GetResultPolicy(resultPolicy)

	summary := PlanResultSummary{
		Status: chatCommon.StatusSucceeded,
		Counts: PlanResultCounts{Total: total},
	}

	if result.State == nil {
		summary.Status = chatCommon.StatusFailed
		summary.Issues = []PlanResultIssue{{
			Code:        bizCommon.SopIssueTaskFailed,
			Severity:    "error",
			Mark:        "未生成",
			Title:       "未获得执行结果",
			Description: "本次执行没有返回任何结果，无法确认报告是否生成。",
			Suggestion:  "请重新发起生成：若反复出现，请联系系统管理员查看服务日志。",
		}}
		summary.Headline = buildResultHeadline(summary)
		return summary
	}

	taskById := make(map[string]chatCommon.PlanTask, len(plan.Tasks))
	for _, task := range plan.Tasks {
		taskById[task.ID] = task
	}

	for _, st := range result.State.TaskStates {
		switch st.Status {
		case chatCommon.StatusSucceeded:
			summary.Counts.Succeeded++
		case chatCommon.StatusDegraded:
			summary.Counts.Degraded++
		case chatCommon.StatusFailed, chatCommon.StatusTimeout:
			summary.Counts.Failed++
		case chatCommon.StatusBlocked:
			summary.Counts.Blocked++
		case chatCommon.StatusSkipped:
			summary.Counts.Skipped++
		case chatCommon.StatusCanceled:
			summary.Counts.Canceled++
		}
	}

	summary.ReportPath, summary.ReportName = findReportArtifact(result.State, plan, resultPolicy)
	emitted := make(map[string]struct{}, 4)
	blockedLabels := make([]string, 0, 4)

	// 1. 任务级问题:按计划顺序遍历,保证输出稳定
	for _, task := range plan.Tasks {
		st, ok := result.State.TaskStates[task.ID]
		if !ok {
			continue
		}

		label := GetTaskLabel(content, task)
		sectionTitle := strings.TrimSpace(content.SectionTitle(task.Section))

		switch st.Status {
		case chatCommon.StatusDegraded:
			addResultIssues(&summary, emitted, buildResultIssue(resultPolicy, bizCommon.SopIssueRequest{
				Code:         bizCommon.SopIssueSectionDegraded,
				Severity:     "warning",
				TaskID:       task.ID,
				TaskLabel:    label,
				Section:      task.Section,
				SectionTitle: sectionTitle,
				Detail:       st.Err,
				Cause:        describeTaskCause(st.Err),
			}))
		case chatCommon.StatusFailed, chatCommon.StatusTimeout:
			// 校验步骤的失败由gap表达,这里就不用重复报步骤"执行失败"
			if task.Kind == chatCommon.PlanTaskCheck && taskHasGap(result.Gaps, task.ID) {
				continue
			}
			addResultIssues(&summary, emitted, buildResultIssue(resultPolicy, bizCommon.SopIssueRequest{
				Code:         bizCommon.SopIssueTaskFailed,
				Severity:     "error",
				TaskID:       task.ID,
				TaskLabel:    label,
				Section:      task.Section,
				SectionTitle: sectionTitle,
				Detail:       st.Err,
				Cause:        describeTaskCause(st.Err),
			}))
		case chatCommon.StatusBlocked:
			blockedLabels = append(blockedLabels, label)
		}
	}

	if len(blockedLabels) > 0 {
		addResultIssues(&summary, emitted, buildResultIssue(resultPolicy, bizCommon.SopIssueRequest{
			Code:     bizCommon.SopIssueTaskBlocked,
			Severity: "warning",
			Count:    len(blockedLabels),
			Detail:   strings.Join(blockedLabels, "、"),
		}))
	}

	// 2. 校验/门禁问题:报告内容问题的主要来源(verify 步骤的 checks、抽取告警、截断等)
	for _, gap := range result.Gaps {
		code := strings.TrimSpace(gap.Code)
		switch code {
		case pCommon.BlankString, chatCommon.CodeTaskGateFailed:
			continue // 上游失败造成的级联阻塞,已聚合为blocked问题
		case chatCommon.CodeTaskGateLLMFailed:
			continue // 由任务级 degraded/failed 问题覆盖
		}

		targetCode := code
		if code == chatCommon.CodeTaskGateLLMTruncated {
			targetCode = bizCommon.SopIssueLLMTruncated
		}

		severity := "warning"
		switch gap.Severity {
		case chatCommon.SeverityFail:
			severity = "error"
		case chatCommon.SeverityInfo:
			severity = "info"
		default:
			severity = "warning"
		}

		task := taskById[gap.TaskID]
		label := pCommon.BlankString
		if task.ID != pCommon.BlankString {
			label = GetTaskLabel(content, task)
		}
		section := gap.Section
		if section == pCommon.BlankString {
			section = task.Section
		}
		addResultIssues(&summary, emitted, buildResultIssue(resultPolicy, bizCommon.SopIssueRequest{
			Code:         targetCode,
			Severity:     severity,
			TaskID:       gap.TaskID,
			TaskLabel:    label,
			Section:      section,
			SectionTitle: strings.TrimSpace(content.SectionTitle(section)),
			Detail:       cleanCheckDetail(gap.Detail),
		}))
	}

	// 3. 业务声明了报告产物但本次没产出:必须明确告知"报告文件未生成"
	if strings.TrimSpace(resultPolicy.ReportArtifactName(result.State.Spec)) != pCommon.BlankString &&
		summary.ReportPath == pCommon.BlankString {
		addResultIssues(&summary, emitted, buildResultIssue(resultPolicy, bizCommon.SopIssueRequest{
			Code:     bizCommon.SopIssueReportMissing,
			Severity: "error",
		}))
	}

	// 4. 结论
	switch {
	case summary.Counts.Canceled > 0 && summary.Counts.Failed == 0 && len(summary.Issues) == 0:
		summary.Status = chatCommon.StatusCanceled
	case summary.Counts.Failed > 0 || hasErrorIssue(summary.Issues):
		summary.Status = chatCommon.StatusFailed
	case len(summary.Issues) > 0 || summary.Counts.Degraded > 0:
		summary.Status = chatCommon.StatusDegraded
	}
	summary.Headline = buildResultHeadline(summary)

	return summary
}

func FormatSOPResultSummary(summary PlanResultSummary) string {
	lines := make([]string, 0, len(summary.Issues)*3+4)
	if headline := strings.TrimSpace(summary.Headline); headline != pCommon.BlankString {
		lines = append(lines, headline)
	}

	for i, issue := range summary.Issues {
		mark := strings.TrimSpace(issue.Mark)
		if mark == pCommon.BlankString {
			mark = "提示"
		}

		title := strings.TrimSpace(issue.Title)
		if title == pCommon.BlankString {
			title = issue.Code
		}

		lines = append(lines, fmt.Sprintf("%d. 【%s】%s", i+1, mark, title))
		if desc := strings.TrimSpace(issue.Description); desc != pCommon.BlankString {
			lines = append(lines, "   问题描述："+desc)
		}

		if suggestion := strings.TrimSpace(issue.Suggestion); suggestion != pCommon.BlankString {
			lines = append(lines, "   处理建议："+suggestion)
		}
	}

	if path := strings.TrimSpace(summary.ReportPath); path != pCommon.BlankString {
		lines = append(lines, pCommon.BlankString, "报告文件："+path)
	}

	return strings.Join(lines, "\n")
}

func buildResultIssue(policy bizCommon.ISopResultPolicy, req bizCommon.SopIssueRequest) PlanResultIssue {
	req.Code = strings.TrimSpace(req.Code)
	req.Detail = strings.TrimSpace(req.Detail)

	advice, ok := policy.DescribeIssue(req)
	if !ok || strings.TrimSpace(advice.Title) == pCommon.BlankString {
		advice = fallbackIssueAdvice(req)
	}

	issue := PlanResultIssue{
		Code:        req.Code,
		Severity:    req.Severity,
		Mark:        strings.TrimSpace(advice.Mark),
		Title:       strings.TrimSpace(advice.Title),
		Description: strings.TrimSpace(advice.Description),
		Suggestion:  strings.TrimSpace(advice.Suggestion),
		TaskID:      strings.TrimSpace(req.TaskID),
		Section:     strings.TrimSpace(req.Section),
	}

	if issue.Severity == pCommon.BlankString {
		issue.Severity = "warning"
	}
	if issue.Mark == pCommon.BlankString {
		issue.Mark = "提示"
	}

	return issue
}

func fallbackIssueAdvice(req bizCommon.SopIssueRequest) bizCommon.SopIssueAdvice {
	title := "报告内容需要人工审核"
	if label := strings.TrimSpace(req.TaskLabel); label != pCommon.BlankString {
		title = "「" + label + "」需要人工核对"
	}

	description := strings.TrimSpace(req.Detail)
	if description == pCommon.BlankString {
		description = "该步骤未能按预期完成，相关内容可能不完整。"
	}

	return bizCommon.SopIssueAdvice{
		Mark:        "待确认",
		Title:       title,
		Description: description,
		Suggestion:  "请人工核对相关内容后决定是否交付。",
	}
}

func buildResultHeadline(summary PlanResultSummary) string {
	hasReport := strings.TrimSpace(summary.ReportPath) != pCommon.BlankString

	switch summary.Status {
	case chatCommon.StatusCanceled:
		return "已取消执行，报告未生成。"
	case chatCommon.StatusFailed:
		if hasReport {
			return fmt.Sprintf("报告已生成，但有 %d 处问题需要处理。", len(summary.Issues))
		}

		return fmt.Sprintf("报告生成未完成，有 %d 处问题需要处理。", len(summary.Issues))
	case chatCommon.StatusDegraded:
		return fmt.Sprintf("报告已生成，但有 %d 处问题需要人工处理。", len(summary.Issues))
	default:
		if hasReport {
			return "报告已生成，未发现需要处理的问题。"
		}
		return "执行完成，未发现需要处理的问题。"
	}
}

func findReportArtifact(state *chatCommon.PlanState, plan chatCommon.Plan, policy bizCommon.ISopResultPolicy) (path, name string) {
	if state == nil {
		return pCommon.BlankString, pCommon.BlankString
	}

	if wanted := strings.TrimSpace(policy.ReportArtifactName(state.Spec)); wanted != pCommon.BlankString {
		artifact, ok := state.Artifacts[wanted]
		if !ok {
			return pCommon.BlankString, pCommon.BlankString
		}

		path = artifactPath(artifact)
		if path == pCommon.BlankString {
			return pCommon.BlankString, strings.TrimSpace(artifact.Name)
		}

		return path, filepath.Base(path)
	}

	// 通用兜底:没有人消费的终端产物里最后一个
	consumed := make(map[string]struct{}, len(plan.Tasks))
	for _, task := range plan.Tasks {
		for _, need := range task.Needs {
			if key := strings.TrimSpace(need); key != pCommon.BlankString {
				consumed[key] = struct{}{}
			}
		}
	}

	names := state.SortedArtifacts()
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, artifactName := range names {
		if _, used := consumed[artifactName]; used {
			continue
		}

		artifact := state.Artifacts[artifactName]
		return artifactPath(artifact), artifact.Name
	}

	return pCommon.BlankString, pCommon.BlankString
}

func artifactPath(artifact bizCommon.Artifact) string {
	if path := strings.TrimSpace(artifact.AbsolutePath); path != pCommon.BlankString {
		return path
	}

	if artifact.Fields != nil {
		if path := strings.TrimSpace(artifact.Fields["path"]); path != pCommon.BlankString {
			return path
		}
	}

	return pCommon.BlankString
}

// 按 code,taskId去重，避免同一问题反复罗列
func addResultIssues(summary *PlanResultSummary, emitted map[string]struct{}, issue PlanResultIssue) {
	key := issue.Code + "|" + issue.TaskID
	if _, exists := emitted[key]; exists {
		return
	}

	emitted[key] = struct{}{}
	summary.Issues = append(summary.Issues, issue)
}

func taskHasGap(gaps []chatCommon.Gap, taskID string) bool {
	for _, gap := range gaps {
		if gap.TaskID == taskID {
			return true
		}
	}

	return false
}

// 把步骤错误归因成业务能看懂的原因:无法归类返回空
func describeTaskCause(raw string) string {
	text := strings.TrimSpace(raw)
	text = strings.TrimPrefix(text, "degraded:")
	text = strings.TrimSpace(text)

	if text == pCommon.BlankString {
		return pCommon.BlankString
	}

	lower := strings.ToLower(text)
	switch {
	case strings.Contains(text, "超过单任务预算"),
		strings.Contains(lower, "deadline exceeded"),
		strings.Contains(lower, "timeout"):
		return "生成超时"
	case strings.Contains(lower, "empty content"):
		return "模型未返回有效内容"
	case strings.Contains(lower, "402"), strings.Contains(lower, "quota"), strings.Contains(lower, "insufficient balance"):
		return "模型服务额度不足"
	case strings.Contains(lower, "429"), strings.Contains(lower, "rate limit"):
		return "模型服务繁忙（限流）"
	case strings.Contains(lower, "context canceled"), strings.Contains(lower, "canceled"):
		return "任务被取消"
	}

	return pCommon.BlankString
}

func cleanCheckDetail(detail string) string {
	text := strings.TrimSpace(detail)
	text = strings.TrimPrefix(text, "校验未通过（不阻断）：")
	text = strings.TrimSpace(text)

	return pCommon.TruncateRunes(text, 180, common.TruncatedMarker)
}

func hasErrorIssue(issues []PlanResultIssue) bool {
	for _, issue := range issues {
		if strings.EqualFold(issue.Severity, "error") {
			return true
		}
	}

	return false
}
