package plan_mode

import (
	"encoding/json"
	"strings"
	"testing"

	bizCommon "my.favorite/cclawservice/biz/common"
	"my.favorite/cclawservice/biz/npa"
	chatCommon "my.favorite/cclawservice/runtime/common"
)

func summaryTestPlan() chatCommon.Plan {
	return chatCommon.Plan{
		Tasks: []chatCommon.PlanTask{
			{ID: "ingest", Title: "材料解析", Kind: chatCommon.PlanTaskTool, Action: "npa_ingest", Produces: "parsed_context"},
			{ID: "compose#collateral", Section: "collateral", ParentID: "compose", Kind: chatCommon.PlanTaskLLM, Action: "analyst", Produces: "draft#collateral"},
			{ID: "save", Title: "报告保存", Kind: chatCommon.PlanTaskTool, Action: "npa_save_report", Produces: "report_path"},
			{ID: "evaluate", Title: "质控评审", Kind: chatCommon.PlanTaskLLM, Action: "evaluator", Produces: "qc_report"},
			{ID: "verify", Title: "内容校验", Kind: chatCommon.PlanTaskCheck, Action: "check", Produces: "verify_report", Checks: []string{"section_complete"}},
		},
	}
}

func summaryTestState() *chatCommon.PlanState {
	return chatCommon.NewPlanState("turn1", "sess1", "npa-report",
		npa.NReportSpec{ArchiveNo: "NPA-20261214-AC0HVK", ReportDir: "/w/reports/NPA-20261214-AC0HVK"})
}

func buildTestSummary(state *chatCommon.PlanState, plan chatCommon.Plan) PlanResultSummary {
	return BuildSOPResultSummary(
		chatCommon.PlanResult{State: state, Gaps: state.Gaps, Waves: 4},
		plan, len(plan.Tasks),
		npa.NewReportContentPolicy(), npa.NewReportResultPolicy(),
	)
}

// TestBuildSOPResultSummaryDegradedSection 降级章节 + 不阻断校验告警必须定位到具体章节,
// 并给出 标记/描述/建议;告警(gap.Severity=warning)不得 panic。
func TestBuildSOPResultSummaryDegradedSection(t *testing.T) {
	plan := summaryTestPlan()
	state := summaryTestState()
	state.TaskStates = map[string]chatCommon.PlanTaskState{
		"ingest":             {TaskID: "ingest", Status: chatCommon.StatusSucceeded},
		"compose#collateral": {TaskID: "compose#collateral", Status: chatCommon.StatusDegraded, Err: "degraded:llm task compose#collateral: 超过单任务预算 2m0s (context deadline exceeded)"},
		"save":               {TaskID: "save", Status: chatCommon.StatusSucceeded},
		"evaluate":           {TaskID: "evaluate", Status: chatCommon.StatusSucceeded},
		"verify":             {TaskID: "verify", Status: chatCommon.StatusSucceeded},
	}
	state.Artifacts["report_path"] = bizCommon.Artifact{Name: "report_path", AbsolutePath: "/w/reports/NPA-20261214-AC0HVK/报告.md"}
	state.Gaps = []chatCommon.Gap{
		{Code: chatCommon.CodeTaskGateLLMFailed, TaskID: "compose#collateral", Section: "collateral", Detail: "已降级为占位内容：timeout", Severity: chatCommon.SeverityWarning},
		{Code: "section_complete", TaskID: "verify", Detail: "校验未通过（不阻断）：有 1 段是降级占位符，交付前必须人工补写：三、抵质押物", Severity: chatCommon.SeverityWarning},
	}

	summary := buildTestSummary(state, plan)

	if summary.Status != chatCommon.StatusDegraded {
		t.Fatalf("status want degraded got %s", summary.Status)
	}
	if summary.ReportPath != "/w/reports/NPA-20261214-AC0HVK/报告.md" {
		t.Fatalf("report path 错误: %s", summary.ReportPath)
	}
	if len(summary.Issues) != 2 {
		t.Fatalf("want 2 issues, got %d: %+v", len(summary.Issues), summary.Issues)
	}

	first := summary.Issues[0]
	if first.Code != bizCommon.SopIssueSectionDegraded || first.Mark != "需人工补写" {
		t.Fatalf("第一条问题不对: %+v", first)
	}
	if first.Title != "章节「三、抵质押物」未生成正文" {
		t.Fatalf("章节标题应取业务标题, got %q", first.Title)
	}
	if !strings.Contains(first.Description, "生成超时") {
		t.Fatalf("描述应含归因后的原因(不外泄原始错误): %q", first.Description)
	}
	if first.Suggestion == "" {
		t.Fatal("缺少处理建议")
	}

	second := summary.Issues[1]
	if second.Code != "section_complete" || second.Severity != "warning" {
		t.Fatalf("第二条问题不对: %+v", second)
	}
	if strings.HasPrefix(second.Description, "：") || strings.Contains(second.Description, "不阻断") {
		t.Fatalf("校验描述未清洗: %q", second.Description)
	}

	text := FormatSOPResultSummary(summary)
	for _, want := range []string{"【需人工补写】章节「三、抵质押物」未生成正文", "问题描述：", "处理建议：", "报告文件：/w/reports/NPA-20261214-AC0HVK/报告.md"} {
		if !strings.Contains(text, want) {
			t.Fatalf("正文摘要缺少 %q:\n%s", want, text)
		}
	}
}

// TestBuildSOPResultSummaryNonSectionStep 非章节步骤被降级时不能说成"章节「…」"
func TestBuildSOPResultSummaryNonSectionStep(t *testing.T) {
	plan := summaryTestPlan()
	state := summaryTestState()
	state.TaskStates = map[string]chatCommon.PlanTaskState{
		"ingest":             {TaskID: "ingest", Status: chatCommon.StatusSucceeded},
		"compose#collateral": {TaskID: "compose#collateral", Status: chatCommon.StatusSucceeded},
		"save":               {TaskID: "save", Status: chatCommon.StatusSucceeded},
		"evaluate":           {TaskID: "evaluate", Status: chatCommon.StatusDegraded, Err: "degraded:empty content after normalize"},
		"verify":             {TaskID: "verify", Status: chatCommon.StatusSucceeded},
	}
	state.Artifacts["report_path"] = bizCommon.Artifact{Name: "report_path", AbsolutePath: "/w/reports/NPA/报告.md"}

	summary := buildTestSummary(state, plan)
	if len(summary.Issues) != 1 {
		t.Fatalf("want 1 issue, got %+v", summary.Issues)
	}
	issue := summary.Issues[0]
	if issue.Title != "步骤「质控评审」未生成有效结果" {
		t.Fatalf("非章节步骤不能说成章节/正文, got %q", issue.Title)
	}
	if issue.Mark != "未有效完成" {
		t.Fatalf("非章节步骤的标记不对: %q", issue.Mark)
	}
	if !strings.Contains(issue.Description, "模型未返回有效内容") {
		t.Fatalf("原因归因不符: %q", issue.Description)
	}
}

// TestDescribeTaskCauseQuota 额度不足(402/quota)必须归类,否则业务看不到原因
func TestDescribeTaskCauseQuota(t *testing.T) {
	raw := "degraded:runtime client: http 402 (quota): Insufficient Balance (request_id: x)"
	if got := describeTaskCause(raw); got != "模型服务额度不足" {
		t.Fatalf("want 模型服务额度不足 got %q", got)
	}
}

// TestBuildSOPResultSummarySucceeded 无问题时给出可直接交付的结论
func TestBuildSOPResultSummarySucceeded(t *testing.T) {
	plan := summaryTestPlan()
	state := summaryTestState()
	state.TaskStates = map[string]chatCommon.PlanTaskState{
		"ingest":             {TaskID: "ingest", Status: chatCommon.StatusSucceeded},
		"compose#collateral": {TaskID: "compose#collateral", Status: chatCommon.StatusSucceeded},
		"save":               {TaskID: "save", Status: chatCommon.StatusSucceeded},
		"evaluate":           {TaskID: "evaluate", Status: chatCommon.StatusSucceeded},
		"verify":             {TaskID: "verify", Status: chatCommon.StatusSucceeded},
	}
	state.Artifacts["report_path"] = bizCommon.Artifact{Name: "report_path", AbsolutePath: "/w/reports/NPA/报告.md"}

	summary := buildTestSummary(state, plan)
	if summary.Status != chatCommon.StatusSucceeded {
		t.Fatalf("status want succeeded got %s", summary.Status)
	}
	if len(summary.Issues) != 0 {
		t.Fatalf("不应有问题: %+v", summary.Issues)
	}
	if summary.Headline != "报告已生成，未发现需要处理的问题。" {
		t.Fatalf("headline 不对: %q", summary.Headline)
	}
}

// TestBuildSOPResultSummaryReportMissing 业务声明了报告产物但本次没产出时必须报"报告未生成"
func TestBuildSOPResultSummaryReportMissing(t *testing.T) {
	plan := summaryTestPlan()
	state := summaryTestState()
	state.TaskStates = map[string]chatCommon.PlanTaskState{
		"ingest": {TaskID: "ingest", Status: chatCommon.StatusSucceeded},
	}

	summary := buildTestSummary(state, plan)
	if summary.Status != chatCommon.StatusFailed {
		t.Fatalf("status want failed got %s", summary.Status)
	}
	found := false
	for _, issue := range summary.Issues {
		if issue.Code == bizCommon.SopIssueReportMissing {
			found = true
			if issue.Severity != "error" || issue.Title == "" {
				t.Fatalf("report_missing 问题不对: %+v", issue)
			}
		}
	}
	if !found {
		t.Fatalf("缺少 report_missing: %+v", summary.Issues)
	}
}

// TestPlanResultSummaryJSONContract 锁定前端消费的字段名(plan.result 事件)
func TestPlanResultSummaryJSONContract(t *testing.T) {
	plan := summaryTestPlan()
	state := summaryTestState()
	state.TaskStates = map[string]chatCommon.PlanTaskState{
		"compose#collateral": {TaskID: "compose#collateral", Status: chatCommon.StatusDegraded, Err: "degraded:timeout"},
	}
	state.Artifacts["report_path"] = bizCommon.Artifact{Name: "report_path", AbsolutePath: "/w/reports/NPA/报告.md"}

	payload, err := json.Marshal(buildTestSummary(state, plan))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(payload, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"status", "headline", "reportPath", "issues", "counts"} {
		if _, ok := doc[key]; !ok {
			t.Fatalf("缺少字段 %q: %s", key, payload)
		}
	}
	issues, _ := doc["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues 数量不对: %s", payload)
	}
	issue, _ := issues[0].(map[string]any)
	for _, key := range []string{"code", "severity", "mark", "title", "description", "suggestion"} {
		if value, ok := issue[key]; !ok || value == "" {
			t.Fatalf("issue 缺少字段 %q: %s", key, payload)
		}
	}
}
