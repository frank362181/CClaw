/**
* 目的:
*   按Depth分波执行, tool步真跑、merger步拼接、check/llm步跳过;每步必过门禁
*
* 计划执行器,依赖于ToolInvocation接口,原因:
* - 工具调用步骤需要"工具名 + 参数  -> 原始输出",不需要Prepare/路由/预算
* - 调用时在service层 实现 ToolInvoker(内部用 TurnState.NewToolEnv)即可
**/

package plan_mode

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	cCommon "my.favorite/cclawservice/common"
	chatCommon "my.favorite/cclawservice/runtime/common"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/common/hash"
	"my.favorite/platformutility/concurrency"
	"my.favorite/platformutility/logging"
)

// Extractors 按照工具名索引的抽取器
type Extractors struct {
	extractorByTool map[string]ArtifactExtractor
}

func NewExtractors() *Extractors {
	return &Extractors{
		extractorByTool: make(map[string]ArtifactExtractor, 8),
	}
}

func (e *Extractors) RegisterExtractor(toolName string, extractor ArtifactExtractor) {
	toolName = strings.ToLower(toolName)
	if len(toolName) == 0 {
		return
	}

	e.extractorByTool[toolName] = extractor
}

func (e *Extractors) Extract(planTask PlanTask, rawData string) (Artifact, error) {
	extractor, ok := e.extractorByTool[strings.ToLower(planTask.Action)]
	if !ok {
		return Artifact{}, fmt.Errorf("executor:tool %s not found in extractors", planTask.Action)
	}

	return extractor(planTask, rawData)
}

type PlanChatBotParams struct {
	ConGate concurrency.IConcurrencyController
	Sink    cCommon.ISink

	Extractors *Extractors
	Barriers   *BarrierRepository
	PlanStorge IPlanStorage
}

type PlanChatBotRunner struct {
	conGate concurrency.IConcurrencyController
	sink    cCommon.ISink

	extractors  *Extractors
	barriers    *BarrierRepository
	planStorage IPlanStorage

	maxRoutines int           // 单波并发上限
	tasksWait   time.Duration // 单波收敛上限
}

// NewPlanChatBotRunner PlanChatBotRunner 每次都新建,避免并发情况下后一次的调用将前一次的给覆盖掉
func NewPlanChatBotRunner(chatBotParams PlanChatBotParams) *PlanChatBotRunner {
	planExecutor := &PlanChatBotRunner{
		conGate: chatBotParams.ConGate,
		sink:    chatBotParams.Sink,

		extractors:  chatBotParams.Extractors,
		barriers:    chatBotParams.Barriers,
		planStorage: chatBotParams.PlanStorge,

		maxRoutines: 8,
		tasksWait:   time.Duration(180) * time.Second,
	}

	if planExecutor.extractors == nil {
		planExecutor.extractors = NewExtractors()
	}
	if planExecutor.barriers == nil {
		planExecutor.barriers = NewBarrierRepository()
	}
	if planExecutor.planStorage == nil {
		planExecutor.planStorage = NewNoPlanStorage() //Plan存储的兜底
	}

	return planExecutor
}

// Run 按波次执行计划
func (e *PlanChatBotRunner) Run(ctx context.Context, req PlanRequest) (PlanResult, error) {
	state := req.ResumedState
	if state == nil {
		state = NewPlanState(req.TurnID, req.SessionID, req.PlanMem.SkillID, req.Spec)
	} else {
		state.TurnID, state.SessionID, state.Spec = req.TurnID, req.SessionID, req.Spec
	}

	artifactRepo := NewArtifactMgr()
	resumeArtifact(artifactRepo, state)

	if err := e.planStorage.SavePlan(ctx, req.PlanMem.NegID, req.TurnID, req.SessionID, req.PlanMem, req.Spec); err != nil {
		// plan保存失败就返回,即缺失审计
		return PlanResult{}, fmt.Errorf("executor:failed to save:%w", err)
	}

	// 必须在SavePlan之后
	_ = e.planStorage.MarkPlanStatus(ctx, req.PlanMem.NegID, StatusRunning)

	stateMu := &sync.Mutex{}
	aborted := false
	dispatchedTotal := 0

	for wave := 0; wave < req.PlanMem.Waves && !aborted; wave++ {
		if aborted {
			break
		}

		// 取消的唯一可靠点
		if ctErr := ctx.Err(); ctErr != nil {
			aborted = true
			state.AbortReason = getAbortReason(ctErr)
			logging.LogErrorF("plan executor:wave %d skipped,turn=%s,reason=%s", wave, req.TurnID, state.AbortReason)
			break
		}
		waveTasks := getSchedulableAt(req.PlanMem.Tasks, wave, state, stateMu)
		if len(waveTasks) == 0 {
			continue
		}

		scope := concurrency.GetTaskManager().NewScope(fmt.Sprintf("%s:wave-%d", req.TurnID, wave), e.maxRoutines)
		dispatched := make([]PlanTask, 0, len(waveTasks))
		for _, task := range waveTasks {
			current := task

			// 取消后不再派发任务
			if ctx.Err() != nil {
				break
			}

			// 上游产物缺失 -> 本步 blocked,且不在派发(否则依赖约束形同虚设)
			if missing := missingNeeds(current, artifactRepo); len(missing) > 0 {
				e.mark(stateMu, state, current, PlanTaskState{
					TaskID: current.ID,
					Status: StatusBlocked,
					Err:    fmt.Sprintf("wait for the outcome from previous:%s", strings.Join(missing, ",")),
				}, req, artifactRepo)

				e.addGaps(stateMu, state, []Gap{{
					Code:     CodeTaskGateFailed,
					TaskID:   current.ID,
					Section:  current.Section,
					Detail:   "upstream artifacts missing:" + strings.Join(missing, ","),
					Severity: SeverityFail,
				}}, req)
				continue
			}

			if err := scope.Go(ctx, concurrency.RoutineSpec{
				Name: "sop-task-" + current.ID,
				Fn: func(runCtx context.Context) error {
					e.runTask(runCtx, req, current, state, stateMu, artifactRepo)
					return runCtx.Err()
				},
			}); err != nil {
				e.mark(stateMu, state, current, PlanTaskState{
					TaskID: current.ID,
					Status: StatusFailed,
					Err:    "dispatch:" + err.Error(),
				}, req, artifactRepo)
				continue
			}

			dispatched = append(dispatched, current)
			dispatchedTotal++
		}

		if len(dispatched) == 0 {
			continue
		}

		waitCtx, cancel := context.WithTimeout(context.Background(), e.waveWait(waveTasks))
		waitErr := scope.Wait(waitCtx)
		cancel()
		scope.Cancel()
		if waitErr != nil {
			//波次没收敛:把仍然在跑的任务标记超时,并且停止后续波次(依赖链已断)
			aborted = e.markNotFinish(dispatched, waitErr, state, stateMu, req, artifactRepo)
			state.AbortReason = "timeout:" + waitErr.Error() // 波次超时
		}

		// 波次收敛后 ctx已取消,立刻停止,不再进入下一波
		if ctxErr := ctx.Err(); ctxErr != nil {
			aborted = true
			state.AbortReason = getAbortReason(ctxErr)
		}
	}

	state.Dispatched = dispatchedTotal
	e.finishUnreached(req, state, stateMu, artifactRepo, aborted)

	// 终态写入,必须在finishUnreached之后
	_ = e.planStorage.MarkPlanStatus(ctx, req.PlanMem.NegID, getPlanStatus(aborted, state.AbortReason, state))

	return PlanResult{
		State: state,
		Gaps:  state.Gaps,
		Waves: req.PlanMem.Waves,
	}, nil
}

// =========================== inner functions & methods ==========================

func (e *PlanChatBotRunner) runTask(ctx context.Context, req PlanRequest, planTask PlanTask,
	planState *PlanState, stateMu *sync.Mutex, artifactRepo *ArtifactMgr) {

	switch planTask.Kind {
	case chatCommon.PlanTaskTool:
		e.runToolTask(ctx, req, planTask, planState, stateMu, artifactRepo)
	case chatCommon.PlanTaskMerge:
		e.runMergeTask(planTask, planState, stateMu, artifactRepo, req)
	case chatCommon.PlanTaskCheck, chatCommon.PlanTaskLLM:
		e.mark(stateMu, planState, planTask, PlanTaskState{
			TaskID: planTask.ID,
			Status: StatusSkipped,
			Err:    fmt.Sprintf("unsupported task kind:%s", planTask.Kind.String()),
		}, req, artifactRepo)

		kind := planTask.Kind.String()
		e.addGaps(stateMu, planState, []Gap{{
			Code:     CodeTaskGateUnImplemented,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   fmt.Sprintf("unimplemented task kind:%s", kind),
			Severity: SeverityFail,
		}}, req)
	default:
		e.mark(stateMu, planState, planTask, PlanTaskState{
			TaskID: planTask.ID,
			Status: StatusFailed,
			Err:    "unknown task kind",
		}, req, artifactRepo)
	}
}

func (e *PlanChatBotRunner) runToolTask(ctx context.Context, req PlanRequest, planTask PlanTask, planState *PlanState, stateMu *sync.Mutex, artifactsRepo *ArtifactMgr) {
	// 幂等:同轮已成功直接跳过
	if st, ok := planState.TaskStates[planTask.ID]; ok && st.Status == StatusSucceeded {
		return
	}

	args, err := artifactsRepo.RenderArgs(planTask.Args)
	if err != nil {
		e.mark(stateMu, planState, planTask, PlanTaskState{
			TaskID: planTask.ID,
			Status: StatusFailed,
			Err:    err.Error(),
		}, req, artifactsRepo)
		e.addGaps(stateMu, planState, []Gap{{
			Code:     CodeTaskGateArgResolve,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   err.Error(),
			Severity: SeverityFail,
		}}, req)
		return
	}
	if req.Tool == nil {
		e.mark(stateMu, planState, planTask, PlanTaskState{
			TaskID: planTask.ID,
			Status: StatusBlocked,
			Err:    fmt.Sprintf("no tool found in task:%s", planTask.ID),
		}, req, artifactsRepo)
		return
	}

	raw, err := req.Tool.Invoke(ctx, req.PlanMem.NegID, req.SessionID, planTask.Action, args)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			// ctx已取消时工具根本没启动,如果直接跳过记录到表中会造成统计失真
			e.mark(stateMu, planState, planTask, PlanTaskState{
				TaskID: planTask.ID,
				Status: StatusCanceled,
				Err:    "canceled: " + ctxErr.Error(),
			}, req, artifactsRepo)
			return
		}
		e.mark(stateMu, planState, planTask, PlanTaskState{
			TaskID: planTask.ID,
			Status: StatusFailed,
			Err:    err.Error(),
		}, req, artifactsRepo)

		e.addGaps(stateMu, planState, []Gap{{
			Code:     CodeTaskGateToolFailed,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   err.Error(),
			Severity: SeverityFail,
		}}, req)

		return
	}

	artifact, err := e.extractors.Extract(planTask, raw)
	if err != nil {
		e.mark(stateMu, planState, planTask, PlanTaskState{
			TaskID: planTask.ID,
			Status: StatusFailed,
			Err:    err.Error(),
		}, req, artifactsRepo)
		e.addGaps(stateMu, planState, []Gap{{
			Code:     CodeTaskGateExtractFailed,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   err.Error(),
			Severity: SeverityFail,
		}}, req)

		return
	}

	// 跨步契约自检: extractor 产出的产物名必须等于计划声明的 Procedures
	// 两者不一致时,下游 missingNeeds 只会得到 "blocked",找不出原因,所以在源头上直接失败并给出问题可读原因
	if declared := strings.TrimSpace(planTask.Produces); declared != pCommon.BlankString && artifact.Name != declared {
		err := fmt.Errorf("artifact name mismatch:plan declares %q, extractor produced %q", declared, artifact.Name)
		e.mark(stateMu, planState, planTask, PlanTaskState{
			TaskID: planTask.ID,
			Status: StatusFailed,
			Err:    err.Error(),
		}, req, artifactsRepo)
		e.addGaps(stateMu, planState, []Gap{{
			Code:     CodeTaskGateExtractFailed,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   err.Error(),
			Severity: SeverityFail,
		}}, req)
		return
	}

	artifactsRepo.Put(artifact)

	// 任务执行结果检查:每步执行完立即判断(纯函数,可在任务写成内跑)
	gaps := e.barriers.Evaluate(TaskBarrierInput{
		Task:   planTask,
		Output: artifact,
		Lookup: artifactsRepo.Get,
		Spec:   req.Spec,
	})

	status := StatusSucceeded
	for _, gap := range gaps {
		if gap.Severity == SeverityFail {
			status = StatusFailed
			break
		}
	}

	stateMu.Lock()
	planState.Artifacts[artifact.Name] = artifact
	stateMu.Unlock()

	e.mark(stateMu, planState, planTask, PlanTaskState{
		TaskID:   planTask.ID,
		Status:   status,
		Artifact: artifact.Name,
		GatePass: status == StatusSucceeded,
	}, req, artifactsRepo)
	if len(gaps) > 0 {
		e.addGaps(stateMu, planState, gaps, req)
	}

	_ = e.planStorage.SaveArtifact(ctx, req.TurnID, artifact)
}

func (e *PlanChatBotRunner) runMergeTask(planTask PlanTask, planState *PlanState, stateMu *sync.Mutex, artifactRepo *ArtifactMgr, req PlanRequest) {
	parts := make([]string, 0, len(planTask.Needs))
	for _, need := range planTask.Needs {
		text, err := artifactRepo.RenderArg("${" + need + ".text}")
		if err != nil {
			e.mark(stateMu, planState, planTask, PlanTaskState{
				TaskID: planTask.ID,
				Status: StatusBlocked,
				Err:    err.Error(),
			}, req, artifactRepo)
			return
		}

		parts = append(parts, text)
	}

	content := strings.Join(parts, "\n\n")
	artifact := Artifact{
		Name:         planTask.Produces,
		ArtifactKind: ArtifactKindText,
		Context:      content,
		Fields: map[string]string{
			"parts":  fmt.Sprintf("%d", len(parts)),
			"length": fmt.Sprintf("%d", len([]rune(content))),
		},
	}
	artifactRepo.Put(artifact)

	stateMu.Lock()
	planState.Artifacts[artifact.Name] = artifact
	stateMu.Unlock()

	e.mark(stateMu, planState, planTask, PlanTaskState{
		TaskID:   planTask.ID,
		Status:   StatusSucceeded,
		Artifact: artifact.Name,
		GatePass: true,
	}, req, artifactRepo)

	// merge产物必须落库,否则中断续跑时 draft 缺失,save/verify 直接blocked
	_ = e.planStorage.SaveArtifact(context.Background(), req.TurnID, artifact)
}

const llmTaskWait = 600 * time.Second

// waveWait 波次收敛上限:波内只要有 llm 步就按 llmTaskWait 放宽,
// 否则用默认 tasksWait。避免因为时间过短而被判定为中断
func (e *PlanChatBotRunner) waveWait(tasks []PlanTask) time.Duration {
	wait := e.tasksWait
	for _, task := range tasks {
		if task.Kind == chatCommon.PlanTaskLLM && wait < llmTaskWait {
			wait = llmTaskWait
		}
	}

	return wait
}

func (e *PlanChatBotRunner) mark(stateMu *sync.Mutex, planState *PlanState, task PlanTask, taskState PlanTaskState, req PlanRequest,
	artifacts *ArtifactMgr) {
	stateMu.Lock()
	taskState.Tries = planState.Round + 1
	planState.TaskStates[task.ID] = taskState
	stateMu.Unlock()

	req.Sink.OnTask(task, taskState)

	_ = e.planStorage.SaveTask(context.Background(), req.TurnID, task, taskState, getToolDigest(task, artifacts))
}

// 给计划里有、本轮没跑的任务补状态
// 任务没派发就一个都不写,即dispatched == 0的条件 == true
// 否则统计信息会失真
func (e *PlanChatBotRunner) finishUnreached(req PlanRequest, planState *PlanState, stateMu *sync.Mutex, artifacts *ArtifactMgr, aborted bool) {
	if planState.Dispatched == 0 {
		return
	}

	for _, task := range req.PlanMem.Tasks {
		stateMu.Lock()
		_, seen := planState.TaskStates[task.ID]
		stateMu.Unlock()

		if seen {
			continue
		}

		status := StatusCanceled
		reason := "canceled: user interrupted or wave aborted"
		switch {
		case task.Conditional:
			// 条件任务未激活:是信息不是失败
			status = StatusSkipped
			reason = "conditional task not activated:" + task.When
		case !aborted:
			// 未中断却没跑:说明上游产物缺失导致整链阻塞
			status = StatusBlocked
			reason = "not scheduled: upstream artifacts unavailable"
		}

		e.mark(stateMu, planState, task, PlanTaskState{
			TaskID: task.ID,
			Status: status,
			Err:    reason,
		}, req, artifacts)
	}
}

func (e *PlanChatBotRunner) addGaps(stateMu *sync.Mutex, planState *PlanState, gaps []Gap, req PlanRequest) {
	if len(gaps) == 0 {
		return
	}

	stateMu.Lock()
	planState.Gaps = append(planState.Gaps, gaps...)
	round := planState.Round
	stateMu.Unlock()

	req.Sink.OnGate(PlanTask{ID: gaps[0].TaskID}, gaps)

	_ = e.planStorage.SaveGaps(context.Background(), req.TurnID, round, gaps)
}

func (e *PlanChatBotRunner) markInterrupt(planTasks []PlanTask, planState *PlanState, stateMu *sync.Mutex,
	req PlanRequest, artifacts *ArtifactMgr) bool {
	for _, task := range planTasks {
		stateMu.Lock()
		curState, ok := planState.TaskStates[task.ID]
		stateMu.Unlock()

		if ok && IsTerminal(curState.Status) {
			continue
		}

		e.mark(stateMu, planState, task, PlanTaskState{
			TaskID: task.ID,
			Status: StatusCanceled,
			Err:    "canceled: user interrupted",
		}, req, artifacts)
	}

	return true
}

// 波次超时:把未终态任务标记为超时 timeout,返回"是否应终止任务"
func (e *PlanChatBotRunner) markNotFinish(planTasks []PlanTask, waitErr error, planState *PlanState, stateMu *sync.Mutex,
	req PlanRequest, artifacts *ArtifactMgr) bool {
	for _, task := range planTasks {
		stateMu.Lock()
		curState, ok := planState.TaskStates[task.ID]
		stateMu.Unlock()

		if ok && IsTerminal(curState.Status) {
			continue
		}

		e.mark(stateMu, planState, task, PlanTaskState{
			TaskID: task.ID,
			Status: StatusTimeout,
			Err:    waitErr.Error(),
		}, req, artifacts)

		e.addGaps(stateMu, planState, []Gap{{
			Code:     CodeTaskGateTimeout,
			TaskID:   task.ID,
			Section:  task.Section,
			Detail:   "wave unfinished in the timeout:" + waitErr.Error(),
			Severity: SeverityFail,
		}}, req)
	}

	return true // 依赖链已断,不再进入后续波次
}

// 把断点续跑带回来的产物装进repo
func resumeArtifact(repo *ArtifactMgr, state *PlanState) {
	if state == nil {
		return
	}

	for _, artifact := range state.Artifacts {
		repo.Put(artifact)
	}
}

// 取某波次里"尚未成功"的可调度任务
func getSchedulableAt(tasks []PlanTask, wave int, state *PlanState, stateMu *sync.Mutex) []PlanTask {
	out := make([]PlanTask, 0, 4)

	for _, task := range tasks {
		if task.Depth != wave {
			continue
		}

		if task.Conditional && !conditionMet(task, tasks, state, stateMu) {
			continue // 已成功,不重跑
		}

		out = append(out, task)
	}

	return out
}

func conditionMet(task PlanTask, tasks []PlanTask, planState *PlanState, stateMu *sync.Mutex) bool {
	gate := parseGateFailedOf(task.When)
	if gate == pCommon.BlankString {
		return false
	}

	stateMu.Lock()
	defer stateMu.Unlock()

	for _, candidate := range tasks {
		if candidate.Conditional || candidate.Gate != gate {
			continue
		}

		if st, ok := planState.TaskStates[candidate.ID]; ok && st.Status == StatusFailed {
			return true
		}
	}

	return false
}

// 返回尚未产出的依赖产物
func missingNeeds(task PlanTask, artifactRepo *ArtifactMgr) []string {
	missing := make([]string, 0, len(task.Needs))

	for _, need := range task.Needs {
		if _, ok := artifactRepo.Get(need); !ok {
			missing = append(missing, need)
		}
	}

	return missing
}

func getToolDigest(task PlanTask, repo *ArtifactMgr) string {
	if task.Kind != chatCommon.PlanTaskTool {
		return ""
	}

	args, err := repo.RenderArgs(task.Args)
	if err != nil {
		return pCommon.BlankString
	}

	result, _ := hash.SHA256(task.Action + "|" + pCommon.JoinStringFromMap(args))
	return result
}

func getAbortReason(ctxErr error) string {
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		return "timeout:" + ctxErr.Error()
	}

	return "canceled:" + ctxErr.Error()
}

func getPlanStatus(aborted bool, abortReason string, state *PlanState) string {
	switch {
	case strings.HasPrefix(abortReason, "cancel:"):
		return StatusCanceled
	case strings.HasPrefix(abortReason, "timeout:"):
		return StatusFailed
	case aborted:
		return StatusCanceled
	}

	for _, gap := range state.Gaps {
		if gap.Severity == SeverityFail {
			return StatusFailed
		}
	}

	for _, taskState := range state.TaskStates {
		switch taskState.Status {
		case StatusFailed, StatusTimeout:
			return StatusFailed
		case StatusCanceled:
			return StatusCanceled
		}
	}

	return StatusSucceeded
}
