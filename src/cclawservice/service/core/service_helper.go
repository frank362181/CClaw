/**
* 定义专门为service模块服务的工具和帮助函数
**/

package core

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"my.favorite/cclawservice/biz"
	bizCommon "my.favorite/cclawservice/biz/common"
	"my.favorite/cclawservice/biz/npa"
	cCommon "my.favorite/cclawservice/common"
	hCommon "my.favorite/cclawservice/harness/common"
	"my.favorite/cclawservice/model/dataaccessor"
	"my.favorite/cclawservice/model/dataobject"
	"my.favorite/cclawservice/request"
	"my.favorite/cclawservice/runtime/common"
	"my.favorite/cclawservice/runtime/cost"
	"my.favorite/cclawservice/runtime/plan_mode"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/logging"
)

const (
	draftArtifactName = "draft"
)

func BuildPlanResultItem(accessor dataaccessor.IOrchestratorAccessor, plan *dataobject.TPlan) request.PlanResultResponse {
	item := request.PlanResultResponse{
		TurnId:    plan.TurnId,
		SessionId: plan.SessionId,
		NegId:     plan.NegID,
		CreatedAt: plan.CreatedAt,
		Status:    normalizePlanResultStatus(plan.Status),
	}

	var spec npa.NReportSpec
	if strings.TrimSpace(plan.SpecJson) != pCommon.BlankString {
		if err := pCommon.UnmarshalJson(plan.SpecJson, &spec); err != nil {
			logging.LogWarnF("plan result: bad spec_json,turn=%s,error=%s", plan.TurnId, err.Error())
		}
	}
	item.ArchiveNo = strings.TrimSpace(spec.ArchiveNo)

	// 1. 单步运行态
	tasks, err := accessor.ListTasks(plan.SessionId, plan.TurnId)
	if err != nil {
		logging.LogWarnF("plan result: list tasks failed,turn=%s,error=%s", plan.TurnId, err.Error())
	} else {
		item.NodeStates = buildPlanNodeStates(tasks)
	}

	// 2. 从计划快照中重建DAG + 债务人
	policy := biz.GetSopPolicy(plan.SkillId)
	specValue := bizCommon.ISpec(spec)
	if planMen, err := plan_mode.UnmarshalPlanFromJson(plan.PlattenJson); err != nil {
		logging.LogWarnF("plan result: bad platter_json,turn=%s,error=%s", plan.TurnId, err.Error())
	} else {
		item.Debtor = debtorNameFromPlan(planMen)
		dag := buildPlanResultDAG(planMen, policy, specValue)
		if payload, marshalErr := pCommon.MarshalJson(dag); marshalErr != nil {
			logging.LogWarnF("plan result: marshal DAG failed,turn=%s,error=%s", plan.TurnId, marshalErr.Error())
		} else {
			item.DAG = json.RawMessage(payload)
		}
	}
	if item.Debtor == pCommon.BlankString {
		item.Debtor = debtorNameFromSpec(spec)
	}
	if item.Debtor == pCommon.BlankString {
		item.Debtor = "-"
	}

	// 3. 计划态兜底:老数据可能没有写入t_plan.status,用任务态推断
	if item.Status == pCommon.BlankString {
		item.Status = derivePlanResultStatus(item.NodeStates)
	}

	// 4.报告文件:t_artifact:name=report_path
	item.ReportPath, item.ReportName = loadPlanReportArtifact(accessor, policy, specValue, plan.TurnId)

	// 5. 金额
	item.LoanAmount, item.DefaultAmount = loadDraftAmounts(accessor, plan.TurnId)

	return item
}

func EmitTurnTiming(sink cCommon.ISink, timing *common.TurnTiming, startAt time.Time, firstVisibleMs int64, err error) {
	timingSink, ok := sink.(cCommon.ITimingAwareSink)
	if !ok {
		return
	}

	view := cCommon.TurnTimingView{
		TotalMs: pCommon.MilliDiff(startAt),
		Failed:  err != nil,
		At:      pCommon.GetDatetimeUtilityInstance().GetCurrentDatetime().Timestamp,
	}

	if timing != nil {
		view.QueueMS = timing.ConcurrencyMs
		view.RouteMS = timing.RouteMs
		view.SkillMs = timing.SkillMs
		view.PromptMs = timing.PromptMs
		view.NegotiationMs = timing.NegotiationMs
		view.ApprovalMs = timing.ApprovalMs
		view.LlmMs = timing.LlmMs
		view.ToolsMs = timing.ToolsMs
		view.Rounds = timing.Rounds
		view.ToolCalls = timing.ToolCalls
	}

	// 首字节延迟:超过总耗时说明早于实际下发,归一到总耗时;< 0 表示没有任何产出
	if firstVisibleMs > 0 {
		if firstVisibleMs > view.TotalMs {
			view.FirstVisibleMs = view.TotalMs
		} else {
			view.FirstVisibleMs = firstVisibleMs
		}
	}

	timingSink.OnTiming(view)
}

func normalizePlanResultStatus(status string) string {
	s := strings.ToLower(strings.TrimSpace(status))
	switch s {
	case pCommon.BlankString:
		return pCommon.BlankString
	case common.PlanStatusPendingReview, common.PlanStatusApproved:
		return common.StatusPending
	default:
		return s
	}
}

func buildPlanNodeStates(tasks []*dataobject.TPlanTask) map[string]request.PlanNodeState {
	if len(tasks) == 0 {
		return nil
	}

	states := make(map[string]request.PlanNodeState, len(tasks))
	for _, task := range tasks {
		if task == nil {
			continue
		}

		taskId := strings.TrimSpace(task.TaskId)
		if taskId == pCommon.BlankString {
			continue
		}

		var elapsedMs int64
		if task.StartedAt > 0 && task.EndedAt >= task.StartedAt {
			elapsedMs = (task.EndedAt - task.StartedAt) * 1000
		}
		status := strings.TrimSpace(task.Status)
		if status == pCommon.BlankString {
			status = common.StatusPending
		}

		states[taskId] = request.PlanNodeState{
			Status:    status,
			Tries:     task.Tries,
			Artifact:  strings.TrimSpace(task.OutputName),
			GatePass:  task.GatePass,
			ElapsedMs: elapsedMs,
			Error:     strings.TrimSpace(task.Err),
			Section:   strings.TrimSpace(task.Section),
			Kind:      strings.TrimSpace(task.Kind),
		}
	}

	if len(states) == 0 {
		return nil
	}

	return states
}

func buildPlanResultDAG(plan common.Plan, policy bizCommon.SopPolicyBundle, spec bizCommon.ISpec) plan_mode.PlanDAG {
	content := bizCommon.GetContentPolicy(policy.Content)
	display := bizCommon.GetPlanDisplayPolicy(policy.PlanDisplay)

	// 用落库时保存的材料规模重建scale,避免每条记录重新扫描项目目录
	scale := materialScaleFromPlan(plan)
	dag := plan_mode.BuildDAG(plan, content, scale)
	dag.Headers = display.Headers(spec)
	if scale.Scanned {
		dag.MaterialTokens = cost.EstimateMaterialsToken(scale, 0, 0)
	}

	return dag
}

func materialScaleFromPlan(plan common.Plan) cost.MaterialScaleSnapshot {
	if plan.MaterialFiles <= 0 {
		return cost.MaterialScaleSnapshot{}
	}

	return cost.MaterialScaleSnapshot{
		Files:   plan.MaterialFiles,
		Bytes:   plan.MaterialBytes,
		Scanned: true,
	}
}

func debtorNameFromPlan(plan common.Plan) string {
	for _, target := range plan.Targets {
		if target.Primary && strings.TrimSpace(target.Name) != pCommon.BlankString {
			return strings.TrimSpace(target.Name)
		}
	}

	for _, target := range plan.Targets {
		if strings.TrimSpace(target.Name) != pCommon.BlankString {
			return strings.TrimSpace(target.Name)
		}
	}

	return pCommon.BlankString
}

var debtorDirPrefixRe = regexp.MustCompile(`^[0-9]+[\s._-]*`)

func debtorNameFromSpec(spec npa.NReportSpec) string {
	dir := strings.TrimSpace(spec.ProjectDir)
	if dir == "" {
		return ""
	}
	base := strings.TrimSpace(filepath.Base(dir))
	base = strings.TrimSpace(debtorDirPrefixRe.ReplaceAllString(base, ""))
	if base == "." || base == string(filepath.Separator) {
		return ""
	}
	return base
}

func derivePlanResultStatus(states map[string]request.PlanNodeState) string {
	if len(states) == 0 {
		return common.StatusPending
	}

	hasFailure := false
	hasRunning := false
	hasDegraded := false
	for _, state := range states {
		switch strings.ToLower(strings.TrimSpace(state.Status)) {
		case common.StatusFailed, common.StatusTimeout, common.StatusBlocked:
			hasFailure = true
		case common.StatusRunning:
			hasRunning = true
		case common.StatusDegraded:
			hasDegraded = true
		}
	}

	switch {
	case hasFailure:
		return common.StatusFailed
	case hasRunning:
		return common.StatusRunning
	case hasDegraded:
		return common.StatusDegraded
	default:
		return common.StatusSucceeded
	}
}

func loadPlanReportArtifact(accessor dataaccessor.IOrchestratorAccessor, policy bizCommon.SopPolicyBundle, spec bizCommon.ISpec, turnID string) (string, string) {
	resultPolicy := bizCommon.GetResultPolicy(policy.Result)
	name := strings.TrimSpace(resultPolicy.ReportArtifactName(spec))
	if name == "" {
		name = npa.ArtifactReportPath
	}

	artifact, err := accessor.GetLatestArtifact(turnID, name)
	if err != nil {
		logging.LogWarnF("plan result: load report artifact failed, turn=%s, name=%s, error=%s", turnID, name, err.Error())
		return "", ""
	}
	if artifact == nil {
		return "", ""
	}

	fields := npa.DecodeArtifactFields(artifact.FieldsJson)
	reportPath := strings.TrimSpace(artifact.Ref)
	if reportPath == pCommon.BlankString {
		reportPath = strings.TrimSpace(fields["path"])
	}
	if reportPath == pCommon.BlankString {
		return pCommon.BlankString, pCommon.BlankString
	}

	reportName := strings.TrimSpace(fields["name"])
	if reportName == pCommon.BlankString {
		reportName = filepath.Base(reportPath)
	}

	// 只下发确定能读的报告文件,避免死链接
	resolved, err := cCommon.ResolveReportFilePath(reportPath, filepath.Join(hCommon.BuildServiceWorkspaceRoot(), "reports"))
	if err != nil {
		return pCommon.BlankString, reportName
	}
	return resolved, reportName
}

func loadDraftAmounts(accessor dataaccessor.IOrchestratorAccessor, turnID string) (*float64, *float64) {
	artifact, err := accessor.GetLatestArtifact(turnID, draftArtifactName)
	if err != nil {
		logging.LogWarnF("plan result: load draft artifact failed, turn=%s, error=%s", turnID, err.Error())
		return nil, nil
	}
	if artifact == nil {
		return nil, nil
	}

	text := npa.ArtifactText(artifact)
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	return npa.ExtractNpaAmounts(text)
}
