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

	bizCommon "my.favorite/cclawservice/biz/common"
	cCommon "my.favorite/cclawservice/common"
	"my.favorite/cclawservice/common/llmproto"
	chatCommon "my.favorite/cclawservice/runtime/common"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/common/hash"
	"my.favorite/platformutility/concurrency"
	"my.favorite/platformutility/logging"
)

const (
	llmTaskWait = 900 * time.Second // 单波次收敛上限时间值

	// 单个LLM任务的墙钟预算:超时立即降级/失败,避免单段重试 * 慢 provider 而将整个波次拖过上限
	llmTaskTimeBudget = 6 * time.Minute

	// LLM生成期的心跳间隔:必须明显小于SSE看门狗的停滞阈值,否则会被误判为卡死
	llmHeartbeatInterval = 20 * time.Second
)

// Extractors 按照工具名索引的抽取器
type Extractors struct {
	extractorByTool map[string]chatCommon.ArtifactExtractor
}

func NewExtractors() *Extractors {
	return &Extractors{
		extractorByTool: make(map[string]chatCommon.ArtifactExtractor, 8),
	}
}

func (e *Extractors) RegisterExtractor(toolName string, extractor chatCommon.ArtifactExtractor) {
	toolName = strings.ToLower(toolName)
	if len(toolName) == 0 {
		return
	}

	e.extractorByTool[toolName] = extractor
}

func (e *Extractors) Extract(planTask chatCommon.PlanTask, rawData string) (bizCommon.Artifact, error) {
	extractor, ok := e.extractorByTool[strings.ToLower(planTask.Action)]
	if !ok {
		return bizCommon.Artifact{}, fmt.Errorf("executor:tool %s not found in extractors", planTask.Action)
	}

	return extractor(planTask, rawData)
}

type SopChatBotParams struct {
	ConGate concurrency.IConcurrencyController
	Sink    cCommon.ISink

	Extractors *Extractors
	Barriers   *BarrierRepository
	PlanStorge chatCommon.IPlanStorage

	LLM     chatCommon.ISopLLMInvoker
	Checker bizCommon.ISOPChecker
	Content bizCommon.ISopContentPolicy // 内容策略(材料、摘要等)
}

type SopChatBotRunner struct {
	conGate concurrency.IConcurrencyController
	sink    cCommon.ISink

	extractors  *Extractors
	barriers    *BarrierRepository
	planStorage chatCommon.IPlanStorage

	llm     chatCommon.ISopLLMInvoker
	checker bizCommon.ISOPChecker
	content bizCommon.ISopContentPolicy

	maxRoutines int           // 单波并发上限
	tasksWait   time.Duration // 单波收敛上限
}

// NewSopChatBotRunner SopChatBotRunner 每次都新建,避免并发情况下后一次的调用将前一次的给覆盖掉
func NewSopChatBotRunner(chatBotParams SopChatBotParams) *SopChatBotRunner {
	planExecutor := &SopChatBotRunner{
		conGate: chatBotParams.ConGate,
		sink:    chatBotParams.Sink,

		extractors:  chatBotParams.Extractors,
		barriers:    chatBotParams.Barriers,
		planStorage: chatBotParams.PlanStorge,

		llm:     chatBotParams.LLM,
		checker: chatBotParams.Checker,
		content: bizCommon.GetContentPolicy(chatBotParams.Content),

		maxRoutines: 8,
		tasksWait:   time.Duration(600) * time.Second,
	}

	if planExecutor.extractors == nil {
		planExecutor.extractors = NewExtractors()
	}
	if planExecutor.barriers == nil {
		planExecutor.barriers = NewBarrierRepository()
	}
	if planExecutor.planStorage == nil {
		planExecutor.planStorage = chatCommon.NewNoPlanStorage() //Plan存储的兜底
	}

	if planExecutor.llm == nil {
		planExecutor.llm = NopLLMInvoker{}
	}

	if planExecutor.checker == nil {
		planExecutor.checker = bizCommon.NopChecker{}
	}

	return planExecutor
}

// Run 按波次执行计划
func (e *SopChatBotRunner) Run(ctx context.Context, req chatCommon.PlanRequest) (chatCommon.PlanResult, error) {
	state := req.ResumedState
	if state == nil {
		state = chatCommon.NewPlanState(req.TurnID, req.SessionID, req.PlanMem.SkillID, req.Spec)
	} else {
		state.TurnID, state.SessionID, state.Spec = req.TurnID, req.SessionID, req.Spec
	}

	artifactRepo := chatCommon.NewArtifactMgr()
	resumeArtifact(artifactRepo, state)

	// 新一轮开始时:确保同一轮 turnID 的历史临时文件,防止读到上一轮旧的 draft
	if len(state.Artifacts) == 0 {
		cleanupTextArtifacts(req.TurnID)
	}

	if err := e.planStorage.SavePlan(ctx, req.PlanMem.NegID, req.TurnID, req.SessionID, req.PlanMem, req.Spec); err != nil {
		// plan保存失败就返回,即缺失审计
		return chatCommon.PlanResult{}, fmt.Errorf("executor:failed to save:%w", err)
	}

	// 必须在SavePlan之后
	_ = e.planStorage.MarkPlanStatus(ctx, req.PlanMem.NegID, chatCommon.StatusRunning)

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
		dispatched := make([]chatCommon.PlanTask, 0, len(waveTasks))
		for _, task := range waveTasks {
			current := task

			// 取消后不再派发任务
			if ctx.Err() != nil {
				break
			}

			// 上游产物缺失 -> 本步 blocked,且不在派发(否则依赖约束形同虚设)
			if missing := missingNeeds(current, artifactRepo); len(missing) > 0 {
				e.mark(stateMu, state, current, chatCommon.PlanTaskState{
					TaskID: current.ID,
					Status: chatCommon.StatusBlocked,
					Err:    fmt.Sprintf("wait for the outcome from previous:%s", strings.Join(missing, ",")),
				}, req, artifactRepo)

				e.addGaps(stateMu, state, []chatCommon.Gap{{
					Code:     chatCommon.CodeTaskGateFailed,
					TaskID:   current.ID,
					Section:  current.Section,
					Detail:   "upstream artifacts missing:" + strings.Join(missing, ","),
					Severity: chatCommon.SeverityFail,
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
				e.mark(stateMu, state, current, chatCommon.PlanTaskState{
					TaskID: current.ID,
					Status: chatCommon.StatusFailed,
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

	// 计划终态后清理
	cleanupTextArtifacts(req.TurnID)

	return chatCommon.PlanResult{
		State: state,
		Gaps:  state.Gaps,
		Waves: req.PlanMem.Waves,
	}, nil
}

// =========================== inner functions & methods ==========================

func (e *SopChatBotRunner) runTask(ctx context.Context, req chatCommon.PlanRequest, planTask chatCommon.PlanTask,
	planState *chatCommon.PlanState, stateMu *sync.Mutex, artifactRepo *chatCommon.ArtifactMgr) {

	switch planTask.Kind {
	case chatCommon.PlanTaskTool:
		e.runToolTask(ctx, req, planTask, planState, stateMu, artifactRepo)
	case chatCommon.PlanTaskLLM:
		e.runLLMTask(ctx, req, planTask, planState, stateMu, artifactRepo)
	case chatCommon.PlanTaskMerge:
		e.runMergeTask(planTask, planState, stateMu, artifactRepo, req)
	case chatCommon.PlanTaskCheck:
		e.runCheckTask(ctx, req, planTask, planState, stateMu, artifactRepo)
	default:
		e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
			TaskID: planTask.ID,
			Status: chatCommon.StatusFailed,
			Err:    "unknown task kind" + planTask.Kind.String(),
		}, req, artifactRepo)
	}
}

func (e *SopChatBotRunner) runToolTask(ctx context.Context, req chatCommon.PlanRequest, planTask chatCommon.PlanTask, planState *chatCommon.PlanState, stateMu *sync.Mutex, artifactsRepo *chatCommon.ArtifactMgr) {
	// 幂等:同轮已成功直接跳过
	if st, ok := planState.TaskStates[planTask.ID]; ok && st.Status == chatCommon.StatusSucceeded {
		return
	}

	// 工具参数可能出现 ${x.path}:先把有正文但文件缺失的产物补落盘
	materializeTextArtifacts(req.TurnID, artifactsRepo)

	args, err := artifactsRepo.RenderArgs(planTask.Args)
	if size := chatCommon.CalcToolArgsBytes(args); size > chatCommon.DefaultToolArgsMaxBytes {
		//参数体积过大,写告警日志
		logging.LogWarnF("plan tool args large: turn=%s task=%s tool=%s bytes=%d keys=%s",
			req.TurnID, planTask.ID, planTask.Action, size, chatCommon.BuildToolArgsKeys(args))
	}
	if err != nil {
		e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
			TaskID: planTask.ID,
			Status: chatCommon.StatusFailed,
			Err:    err.Error(),
		}, req, artifactsRepo)
		e.addGaps(stateMu, planState, []chatCommon.Gap{{
			Code:     chatCommon.CodeTaskGateArgResolve,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   err.Error(),
			Severity: chatCommon.SeverityFail,
		}}, req)
		return
	}
	if req.Tool == nil {
		e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
			TaskID: planTask.ID,
			Status: chatCommon.StatusBlocked,
			Err:    fmt.Sprintf("no tool found in task:%s", planTask.ID),
		}, req, artifactsRepo)
		return
	}

	//raw, err := req.Tool.Invoke(ctx, req.PlanMem.NegID, req.SessionID, planTask.Action, args)
	raw, err := invokeTaskTool(ctx, req.Tool, req.PlanMem.NegID, req.SessionID, planTask.ID, planTask.Action, args)
	if err != nil {
		gapDetail := err.Error()
		if strings.Contains(strings.ToLower(gapDetail), "args too large") {
			gapDetail += "（提示：该工具参数过大，应改用文件路径传参，例如 content_file: ${draft.path}）"
		}

		if ctxErr := ctx.Err(); ctxErr != nil {
			// ctx已取消时工具根本没启动,如果直接跳过记录到表中会造成统计失真
			e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
				TaskID: planTask.ID,
				Status: chatCommon.StatusCanceled,
				Err:    "canceled: " + ctxErr.Error(),
			}, req, artifactsRepo)
			return
		}
		e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
			TaskID: planTask.ID,
			Status: chatCommon.StatusFailed,
			Err:    err.Error(),
		}, req, artifactsRepo)

		e.addGaps(stateMu, planState, []chatCommon.Gap{{
			Code:     chatCommon.CodeTaskGateToolFailed,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   err.Error(),
			Severity: chatCommon.SeverityFail,
		}}, req)

		return
	}

	artifact, err := e.extractors.Extract(planTask, raw)
	if err != nil {
		e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
			TaskID: planTask.ID,
			Status: chatCommon.StatusFailed,
			Err:    err.Error(),
		}, req, artifactsRepo)
		e.addGaps(stateMu, planState, []chatCommon.Gap{{
			Code:     chatCommon.CodeTaskGateExtractFailed,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   err.Error(),
			Severity: chatCommon.SeverityFail,
		}}, req)

		return
	}

	// 跨步契约自检: extractor 产出的产物名必须等于计划声明的 Procedures
	// 两者不一致时,下游 missingNeeds 只会得到 "blocked",找不出原因,所以在源头上直接失败并给出问题可读原因
	if declared := strings.TrimSpace(planTask.Produces); declared != pCommon.BlankString && artifact.Name != declared {
		err := fmt.Errorf("artifact name mismatch:plan declares %q, extractor produced %q", declared, artifact.Name)
		e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
			TaskID: planTask.ID,
			Status: chatCommon.StatusFailed,
			Err:    err.Error(),
		}, req, artifactsRepo)
		e.addGaps(stateMu, planState, []chatCommon.Gap{{
			Code:     chatCommon.CodeTaskGateExtractFailed,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   err.Error(),
			Severity: chatCommon.SeverityFail,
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

	status := chatCommon.StatusSucceeded
	for _, gap := range gaps {
		if gap.Severity == chatCommon.SeverityFail {
			status = chatCommon.StatusFailed
			break
		}
	}

	stateMu.Lock()
	planState.Artifacts[artifact.Name] = artifact
	stateMu.Unlock()

	e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
		TaskID:   planTask.ID,
		Status:   status,
		Artifact: artifact.Name,
		GatePass: status == chatCommon.StatusSucceeded,
	}, req, artifactsRepo)
	if len(gaps) > 0 {
		e.addGaps(stateMu, planState, gaps, req)
	}

	_ = e.planStorage.SaveArtifact(ctx, req.TurnID, artifact)
}

// 执行 llm 任务(compose的一段/evaluate)
// - 产出文本产物(ArtifactKindText),供下游needs使用
// - 模型调用失败/空产出 -> StatusFailed + Gap(llm_failed)
// - 不在这里做"修稿循环":OnFail / MaxRounds 交给 evaluate的结论驱动
func (e *SopChatBotRunner) runLLMTask(ctx context.Context, req chatCommon.PlanRequest, planTask chatCommon.PlanTask, planState *chatCommon.PlanState,
	stateMu *sync.Mutex, artifactRepo *chatCommon.ArtifactMgr) {

	stateMu.Lock()
	st, ok := planState.TaskStates[planTask.ID]
	stateMu.Unlock()
	if ok && st.Status == chatCommon.StatusSucceeded {
		return
	}

	invoker := req.LLM
	if invoker == nil {
		invoker = e.llm
	}

	e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
		TaskID: planTask.ID,
		Status: chatCommon.StatusRunning,
	}, req, artifactRepo)

	// 非流式 llm 调用可能持续数分钟,期间必须发心跳,否则SSE看门狗会abort整轮
	stopHeartbeat := e.startLLMHeartbeat(ctx, req, planTask)
	defer stopHeartbeat() // 兜底:任何panic/提前返回都不留下心跳残留(停止函数幂等)

	taskCtx, cancelTask := context.WithTimeout(ctx, llmTaskTimeBudget)
	defer cancelTask()

	tries := planTask.MaxTries
	if tries <= 0 {
		tries = 1
	}
	var (
		result  chatCommon.LLMTaskResponse
		lastErr error
	)
	for attempt := 0; attempt < tries; attempt++ {
		result, lastErr = invoker.InvokeLLMTask(taskCtx, chatCommon.BuildLLMTaskRequest(req, planTask, artifactRepo, e.content))
		if lastErr == nil {
			break
		}

		if taskCtx.Err() != nil {
			lastErr = fmt.Errorf("llm task %s: 超过单任务预算 %s (%w)", planTask.ID, llmTaskTimeBudget, taskCtx.Err())
			break // 已无重试机会
		}

		if attempt == tries-1 {
			break // 已无重试机会
		}

		backoff := time.Duration(attempt+1) * 2 * time.Second
		logging.LogWarnF("plan llm task: turn=%s task=%s attempt %d/%d failed: %s, retry in %s",
			req.TurnID, planTask.ID, attempt+1, tries, lastErr.Error(), backoff)
		select {
		case <-ctx.Done():
			lastErr = ctx.Err() // 外层取消
		case <-taskCtx.Done():
			lastErr = fmt.Errorf("llm task %s:超过单任务预算 %s (%w)", planTask.ID, llmTaskTimeBudget, taskCtx.Err())
		case <-time.After(backoff):
		}
		if lastErr != nil && (ctx.Err() != nil || taskCtx.Err() != nil) {
			break
		}
	}

	stopHeartbeat() // 提前停止:后面的降级/门禁流程不该再报"生成中"(defer兜底,此处幂等)

	if lastErr != nil {
		// 降级处理
		if planTask.OnFail != chatCommon.PlanStatusFailed {
			e.degradeLLMTask(ctx, req, planTask, planState, stateMu, artifactRepo, lastErr)
			return
		}
		status := chatCommon.StatusFailed
		if ctxErr := ctx.Err(); ctxErr != nil {
			status = chatCommon.StatusCanceled
		}

		e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
			TaskID: planTask.ID,
			Status: status,
			Err:    "llm:" + lastErr.Error(),
		}, req, artifactRepo)
		e.addGaps(stateMu, planState, []chatCommon.Gap{{
			Code:     chatCommon.CodeTaskGateLLMFailed,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   lastErr.Error(),
			Severity: chatCommon.SeverityFail,
		}}, req)
		return
	}

	// 没有出错
	text := strings.TrimSpace(result.Text)
	text = e.content.StripLeadingHeading(text, planTask.Section, 2)
	// 1. 产出内容为空
	if text == pCommon.BlankString {
		e.degradeLLMTask(ctx, req, planTask, planState, stateMu, artifactRepo,
			fmt.Errorf("empty content after normalize (finish_reason=%s)", result.FinishReason))
		return
	}

	// 2. 有实际内容
	body := text
	if heading := strings.TrimSpace(e.content.SectionHeading(planTask.Section)); heading != pCommon.BlankString {
		body = heading + "\n\n" + text
	}

	if strings.EqualFold(result.FinishReason, llmproto.FinishReasonLength) {
		e.addGaps(stateMu, planState, []chatCommon.Gap{{
			Code:     chatCommon.CodeTaskGateLLMTruncated,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   "输出达到 max_tokens 上限，已保留已生成部分；建议拆段或调大预算",
			Severity: chatCommon.SeverityWarning,
		}}, req)
	}

	// 产生了输出内容
	digest, _ := hash.SHA256(body)
	artifact := bizCommon.Artifact{
		Name:         planTask.Produces,
		ArtifactKind: bizCommon.ArtifactKindText,
		Context:      body,
		Digest:       digest,
		Fields: map[string]string{
			"role":    planTask.Action,
			"section": planTask.Section,
			"length":  fmt.Sprintf("%d", len([]rune(text))),
			"finish":  result.FinishReason,
		},
	}

	name := strings.TrimSpace(planTask.Produces)
	if name == pCommon.BlankString {
		// 没有产物名 = 无内容可落地(不进 t_artifact,不进planState,不出现在终稿中产出)
		e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
			TaskID:   planTask.ID,
			Status:   chatCommon.StatusFailed,
			GatePass: false,
			Err:      "llm:produces is empty,output dropped",
		}, req, artifactRepo)
		e.addGaps(stateMu, planState, []chatCommon.Gap{{
			Code:     chatCommon.CodeTaskGateLLMFailed,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   "任务未声明 produces,生成内容无法落地（请在 SKILL.md 补 produces）",
			Severity: chatCommon.SeverityFail,
		}}, req)
		return
	}

	artifactRepo.Put(artifact)

	stateMu.Lock()
	planState.Artifacts[artifact.Name] = artifact
	stateMu.Unlock()

	e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
		TaskID:   planTask.ID,
		Status:   chatCommon.StatusSucceeded,
		Artifact: artifact.Name,
		GatePass: true,
	}, req, artifactRepo)

	_ = e.planStorage.SaveArtifact(ctx, req.TurnID, artifact)
}

// degradeLLMTask 段级降级：写入占位产物 + 警告 Gap + 任务记 succeeded，
// 保证下游 needs 拿得到产物，不因单段失败而整链连坐。
func (e *SopChatBotRunner) degradeLLMTask(ctx context.Context, req chatCommon.PlanRequest, planTask chatCommon.PlanTask,
	planState *chatCommon.PlanState, stateMu *sync.Mutex, artifactRepo *chatCommon.ArtifactMgr, cause error) {
	// 没有下游消费者这个占位产物,写了只会产生空名 artifact,直接按失败处理
	if strings.TrimSpace(planTask.Produces) == pCommon.BlankString {
		causeText := "unknown"
		if cause != nil {
			causeText = pCommon.TruncateRunes(cause.Error(), 200, cCommon.TruncatedMarker)
		}

		e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
			TaskID:   planTask.ID,
			Status:   chatCommon.StatusFailed,
			GatePass: false,
			Err:      "degraded:no_produces:" + causeText,
		}, req, artifactRepo)
		e.addGaps(stateMu, planState, []chatCommon.Gap{{
			Code:     chatCommon.CodeTaskGateLLMFailed,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   "任务未声明 produces,降级无处落盘：" + causeText,
			Severity: chatCommon.SeverityFail,
		}}, req)
		return
	}

	reason := "unknown"
	if cause != nil {
		reason = pCommon.TruncateRunes(cause.Error(), 200, cCommon.TruncatedMarker)
	}

	degradedBody := fmt.Sprintf("> %s：%s\n>\n> 请人工补写后重新生成。\n", bizCommon.DegradedSectionMarker, reason)
	if heading := e.content.SectionHeading(planTask.Section); heading != pCommon.BlankString {
		degradedBody = heading + "\n\n" + degradedBody
	}

	degraded := bizCommon.Artifact{
		Name:         planTask.Produces,
		ArtifactKind: bizCommon.ArtifactKindText,
		Context:      degradedBody,
		Fields:       map[string]string{"degraded": "true", "section": planTask.Section},
	}

	// 占位产物也落盘,确保 ${x.path} 对任何文本产物都可用
	if path, err := writeTextArtifact(req.TurnID, degraded.Name, degraded.Context); err == nil {
		degraded.AbsolutePath = path
		degraded.Fields["path"] = path
	} else {
		logging.LogWarnF("plan degrade: write placeholder file failed: turn=%s name=%s error=%s",
			req.TurnID, degraded.Name, err.Error())
	}
	artifactRepo.Put(degraded)

	stateMu.Lock()
	planState.Artifacts[degraded.Name] = degraded
	stateMu.Unlock()

	e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
		TaskID:   planTask.ID,
		Status:   chatCommon.StatusDegraded,
		Artifact: degraded.Name,
		GatePass: false,
		Err:      "degraded:" + reason,
	}, req, artifactRepo)

	e.addGaps(stateMu, planState, []chatCommon.Gap{{
		Code:     chatCommon.CodeTaskGateLLMFailed,
		TaskID:   planTask.ID,
		Section:  planTask.Section,
		Detail:   "已降级为占位内容：" + reason,
		Severity: chatCommon.SeverityWarning,
	}}, req)

	_ = e.planStorage.SaveArtifact(ctx, req.TurnID, degraded)
}

func (e *SopChatBotRunner) runCheckTask(ctx context.Context, req chatCommon.PlanRequest, planTask chatCommon.PlanTask, planState *chatCommon.PlanState,
	stateMu *sync.Mutex, artifactRepo *chatCommon.ArtifactMgr) {
	stateMu.Lock()
	st, ok := planState.TaskStates[planTask.ID]
	stateMu.Unlock()
	if ok && st.Status == chatCommon.StatusSucceeded {
		return
	}

	checker := req.Checker
	if checker == nil {
		checker = e.checker
	}
	e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
		TaskID: planTask.ID,
		Status: chatCommon.StatusRunning,
	}, req, artifactRepo)

	materials := make(map[string]bizCommon.Artifact, len(planTask.Needs))
	for _, name := range planTask.Needs {
		if a, hit := artifactRepo.Get(name); hit {
			materials[name] = a
		}
	}

	checkResponses := checker.RunCheck(ctx, bizCommon.CheckTaskRequest{
		TurnID:    req.TurnID,
		SessionID: req.SessionID,
		NegID:     req.PlanMem.NegID,
		TaskID:    planTask.ID,
		Checks:    append([]string(nil), planTask.Checks...),
		Materials: materials,
		Spec:      chatCommon.SpecFields(req.Spec),
	})
	gaps := make([]chatCommon.Gap, 0, len(checkResponses))
	status := chatCommon.StatusSucceeded
	fatalFail := strings.EqualFold(strings.TrimSpace(planTask.OnFail), chatCommon.PlanStatusFailed)
	for _, resp := range checkResponses {
		if resp.Passed {
			logging.LogInfoF("plan check passed: turn=%s task=%s code=%s detail=%s",
				req.TurnID, planTask.ID, resp.Code, resp.Detail)
			continue // 通过项,不产Gap
		}

		severity := chatCommon.SeverityWarning
		detail := resp.Detail
		if resp.Fail {
			if fatalFail {
				// 只有显式声明on_fail:failed 的检查步骤才能将整轮认为失败
				severity = chatCommon.SeverityFail
				status = chatCommon.StatusFailed
			} else {
				severity = chatCommon.SeverityWarning
				detail = "校验未通过（不阻断）：" + resp.Detail
			}
		}

		gaps = append(gaps, chatCommon.Gap{
			Code:     resp.Code,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   detail,
			Severity: severity,
		})
	}

	// 检查结论本身也是产物,便于evaluate / 审计引用
	verdict := BuildCheckVerdict(planTask, checkResponses)
	digest, _ := hash.SHA256(verdict)
	artifact := bizCommon.Artifact{
		Name:         planTask.Produces,
		ArtifactKind: bizCommon.ArtifactKindText,
		Context:      verdict,
		Digest:       digest,
		Fields: map[string]string{
			"checks": fmt.Sprintf("%d", len(planTask.Checks)),
			"failed": fmt.Sprintf("%d", CountFailCheckResponse(checkResponses)),
			"passed": fmt.Sprintf("%t", status == chatCommon.StatusSucceeded),
		},
	}
	artifactRepo.Put(artifact)

	stateMu.Lock()
	planState.Artifacts[artifact.Name] = artifact
	stateMu.Unlock()

	e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
		TaskID:   planTask.ID,
		Status:   status,
		Artifact: artifact.Name,
		GatePass: status == chatCommon.StatusSucceeded,
		Err:      CheckFirstFailDetail(checkResponses),
	}, req, artifactRepo)
	if len(gaps) > 0 {
		e.addGaps(stateMu, planState, gaps, req)
	}

	_ = e.planStorage.SaveArtifact(ctx, req.TurnID, artifact)
}

func (e *SopChatBotRunner) runMergeTask(planTask chatCommon.PlanTask, planState *chatCommon.PlanState, stateMu *sync.Mutex, artifactRepo *chatCommon.ArtifactMgr, req chatCommon.PlanRequest) {
	parts := make([]string, 0, len(planTask.Needs))
	for _, need := range planTask.Needs {
		text, err := artifactRepo.RenderArg("${" + need + ".text}")
		if err != nil {
			e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
				TaskID: planTask.ID,
				Status: chatCommon.StatusBlocked,
				Err:    err.Error(),
			}, req, artifactRepo)
			return
		}

		parts = append(parts, text)
	}

	content := strings.Join(parts, "\n\n")
	fields := map[string]string{
		"parts":  fmt.Sprintf("%d", len(parts)),
		"length": fmt.Sprintf("%d", len([]rune(content))),
	}
	path, writeErr := writeTextArtifact(req.TurnID, planTask.Produces, content)
	if writeErr != nil {
		// 不能静默降级：否则 save 拿不到文件，失败点会漂移到"文件不存在"，
		// 比这里的真实原因更难排查。
		e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
			TaskID: planTask.ID,
			Status: chatCommon.StatusFailed,
			Err:    "merge: write artifact file failed: " + writeErr.Error(),
		}, req, artifactRepo)
		e.addGaps(stateMu, planState, []chatCommon.Gap{{
			Code:     chatCommon.CodeTaskGateExtractFailed,
			TaskID:   planTask.ID,
			Section:  planTask.Section,
			Detail:   "合并产物落盘失败（下游无法按路径读取）：" + writeErr.Error(),
			Severity: chatCommon.SeverityFail,
		}}, req)
		return
	}
	fields["path"] = path

	artifact := bizCommon.Artifact{
		Name:         planTask.Produces,
		ArtifactKind: bizCommon.ArtifactKindText,
		Context:      content,
		AbsolutePath: path,
		Fields:       fields,
	}
	artifactRepo.Put(artifact)

	stateMu.Lock()
	planState.Artifacts[artifact.Name] = artifact
	stateMu.Unlock()

	e.mark(stateMu, planState, planTask, chatCommon.PlanTaskState{
		TaskID:   planTask.ID,
		Status:   chatCommon.StatusSucceeded,
		Artifact: artifact.Name,
		GatePass: true,
	}, req, artifactRepo)

	// merge产物必须落库,否则中断续跑时 draft 缺失,save/verify 直接blocked
	_ = e.planStorage.SaveArtifact(context.Background(), req.TurnID, artifact)
}

// waveWait 波次收敛上限:波内只要有 llm 步就按 llmTaskWait 放宽,
// 否则用默认 tasksWait。避免因为时间过短而被判定为中断
func (e *SopChatBotRunner) waveWait(tasks []chatCommon.PlanTask) time.Duration {
	wait := e.tasksWait
	for _, task := range tasks {
		if task.Kind == chatCommon.PlanTaskLLM && wait < llmTaskWait {
			wait = llmTaskWait
		}
	}

	return wait
}

func (e *SopChatBotRunner) mark(stateMu *sync.Mutex, planState *chatCommon.PlanState, task chatCommon.PlanTask, taskState chatCommon.PlanTaskState, req chatCommon.PlanRequest,
	artifacts *chatCommon.ArtifactMgr) {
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
func (e *SopChatBotRunner) finishUnreached(req chatCommon.PlanRequest, planState *chatCommon.PlanState, stateMu *sync.Mutex, artifacts *chatCommon.ArtifactMgr, aborted bool) {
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

		status := chatCommon.StatusCanceled
		reason := "canceled: user interrupted or wave aborted"
		switch {
		case task.Conditional:
			// 条件任务未激活:是信息不是失败
			status = chatCommon.StatusSkipped
			reason = "conditional task not activated:" + task.When
		case !aborted:
			// 未中断却没跑:说明上游产物缺失导致整链阻塞
			status = chatCommon.StatusBlocked
			reason = "not scheduled: upstream artifacts unavailable"
		}

		e.mark(stateMu, planState, task, chatCommon.PlanTaskState{
			TaskID: task.ID,
			Status: status,
			Err:    reason,
		}, req, artifacts)
	}
}

func (e *SopChatBotRunner) addGaps(stateMu *sync.Mutex, planState *chatCommon.PlanState, gaps []chatCommon.Gap, req chatCommon.PlanRequest) {
	if len(gaps) == 0 {
		return
	}

	stateMu.Lock()
	planState.Gaps = append(planState.Gaps, gaps...)
	round := planState.Round
	stateMu.Unlock()

	// 阻断型缺口不逐条上报:它们都是同一个根因的级联(upstream artifacts missing)
	notify := make([]chatCommon.Gap, 0, len(gaps))
	for _, gap := range gaps {
		if gap.Code == chatCommon.CodeTaskGateFailed {
			continue
		}

		notify = append(notify, gap)
	}
	if len(notify) > 0 {
		req.Sink.OnGate(chatCommon.PlanTask{ID: notify[0].TaskID}, notify)
	}

	_ = e.planStorage.SaveGaps(context.Background(), req.TurnID, round, gaps)
}

func (e *SopChatBotRunner) markInterrupt(planTasks []chatCommon.PlanTask, planState *chatCommon.PlanState, stateMu *sync.Mutex,
	req chatCommon.PlanRequest, artifacts *chatCommon.ArtifactMgr) bool {
	for _, task := range planTasks {
		stateMu.Lock()
		curState, ok := planState.TaskStates[task.ID]
		stateMu.Unlock()

		if ok && IsTerminal(curState.Status) {
			continue
		}

		e.mark(stateMu, planState, task, chatCommon.PlanTaskState{
			TaskID: task.ID,
			Status: chatCommon.StatusCanceled,
			Err:    "canceled: user interrupted",
		}, req, artifacts)
	}

	return true
}

// 波次超时:把未终态任务标记为超时 timeout,返回"是否应终止任务"
func (e *SopChatBotRunner) markNotFinish(planTasks []chatCommon.PlanTask, waitErr error, planState *chatCommon.PlanState, stateMu *sync.Mutex,
	req chatCommon.PlanRequest, artifacts *chatCommon.ArtifactMgr) bool {
	for _, task := range planTasks {
		stateMu.Lock()
		curState, ok := planState.TaskStates[task.ID]
		stateMu.Unlock()

		if ok && IsTerminal(curState.Status) {
			continue
		}

		e.mark(stateMu, planState, task, chatCommon.PlanTaskState{
			TaskID: task.ID,
			Status: chatCommon.StatusTimeout,
			Err:    waitErr.Error(),
		}, req, artifacts)

		e.addGaps(stateMu, planState, []chatCommon.Gap{{
			Code:     chatCommon.CodeTaskGateTimeout,
			TaskID:   task.ID,
			Section:  task.Section,
			Detail:   "wave unfinished in the timeout:" + waitErr.Error(),
			Severity: chatCommon.SeverityFail,
		}}, req)
	}

	return true // 依赖链已断,不再进入后续波次
}

// startLLMHeartbeat 启动LLM生成期的心跳上报,返回停止函数(幂等,可安全defer多次)
func (e *SopChatBotRunner) startLLMHeartbeat(ctx context.Context, req chatCommon.PlanRequest, planTask chatCommon.PlanTask) func() {
	scope := concurrency.GetTaskManager().NewScope(fmt.Sprintf("%s:llm-heartbeat:%s", req.TurnID, planTask.ID), 1)
	if err := scope.Go(ctx, concurrency.RoutineSpec{
		Name: "sop-llm-heartbeat-" + planTask.ID,
		Fn: func(runCtx context.Context) error {
			runLLMHeartbeat(runCtx, e.content, req, planTask, llmHeartbeatInterval)
			return nil
		},
	}); err != nil {
		// manager关停中或名额被拒:心跳只是尽力而为,绝不阻断LLM调用
		scope.Cancel() // 未启动的scope要摘掉,避免 Stats().Scopes 长跑不降
		logging.LogWarnF("plan llm task: heartbeat not started,turn=%s,task=%s,err:%s", req.TurnID, planTask.ID, err.Error())
		return func() {}
	}

	var once sync.Once
	return func() {
		once.Do(scope.Cancel)
	}
}

// runLLMHeartbeat 周期上报"生成中",直到runCtx结束(scope取消/上层ctx取消)
func runLLMHeartbeat(runCtx context.Context, content bizCommon.ISopContentPolicy, req chatCommon.PlanRequest, planTask chatCommon.PlanTask, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	begin := pCommon.GetDatetimeUtilityInstance().GetNow()
	for {
		select {
		case <-runCtx.Done():
			return
		case <-ticker.C:
			elapsed := int(time.Since(begin).Seconds())
			req.Sink.OnTask(planTask, chatCommon.PlanTaskState{
				TaskID: planTask.ID,
				Status: chatCommon.StatusRunning,
				Note:   fmt.Sprintf("%s 生成中… (%ds)", GetTaskLabel(content, planTask), elapsed),
			})
		}
	}
}

// 优先调用带有TaskID的调用路径
func invokeTaskTool(ctx context.Context, invoker chatCommon.ISopToolInvoker, negID, sessionID, taskID, toolName string, args map[string]string) (string, error) {
	if taskInvoker, ok := invoker.(chatCommon.ISopToolInvoker); ok {
		return taskInvoker.InvokeTask(ctx, negID, sessionID, taskID, toolName, args)
	}
	return invoker.Invoke(ctx, negID, sessionID, toolName, args)
}

// 把断点续跑带回来的产物装进repo
func resumeArtifact(repo *chatCommon.ArtifactMgr, state *chatCommon.PlanState) {
	if state == nil {
		return
	}

	for _, artifact := range state.Artifacts {
		repo.Put(artifact)
	}
}

// 取某波次里"尚未成功"的可调度任务
func getSchedulableAt(tasks []chatCommon.PlanTask, wave int, state *chatCommon.PlanState, stateMu *sync.Mutex) []chatCommon.PlanTask {
	out := make([]chatCommon.PlanTask, 0, 4)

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

// conditionMet 条件任务是否激活
func conditionMet(task chatCommon.PlanTask, tasks []chatCommon.PlanTask, planState *chatCommon.PlanState, stateMu *sync.Mutex) bool {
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

		st, ok := planState.TaskStates[candidate.ID]
		if !ok || !IsTerminal(st.Status) {
			continue // 任务还没跑完,谈不上 gate 失败
		}

		if st.Status == chatCommon.StatusFailed || st.Status == chatCommon.StatusTimeout {
			return true
		}

		// warn 级 gap同样视为"报出了问题"(如 ocr_required)
		for _, gap := range planState.Gaps {
			if gap.TaskID == candidate.ID {
				return true
			}
		}
	}

	return false
}

// 返回尚未产出的依赖产物
func missingNeeds(task chatCommon.PlanTask, artifactRepo *chatCommon.ArtifactMgr) []string {
	missing := make([]string, 0, len(task.Needs))

	for _, need := range task.Needs {
		if _, ok := artifactRepo.Get(need); !ok {
			missing = append(missing, need)
		}
	}

	return missing
}

func getToolDigest(task chatCommon.PlanTask, repo *chatCommon.ArtifactMgr) string {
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

func getPlanStatus(aborted bool, abortReason string, state *chatCommon.PlanState) string {
	switch {
	case strings.HasPrefix(abortReason, "cancel:"):
		return chatCommon.StatusCanceled
	case strings.HasPrefix(abortReason, "timeout:"):
		return chatCommon.StatusFailed
	case aborted:
		return chatCommon.StatusCanceled
	}

	for _, gap := range state.Gaps {
		if gap.Severity != chatCommon.SeverityFail {
			continue
		}

		if st, ok := state.TaskStates[gap.TaskID]; ok && st.Status == chatCommon.StatusSucceeded {
			continue
		}

		return chatCommon.StatusFailed
	}

	for _, taskState := range state.TaskStates {
		switch taskState.Status {
		case chatCommon.StatusFailed, chatCommon.StatusTimeout:
			return chatCommon.StatusFailed
		case chatCommon.StatusCanceled:
			return chatCommon.StatusCanceled
		case chatCommon.StatusDegraded:
			return chatCommon.StatusDegraded
		}
	}

	return chatCommon.StatusSucceeded
}
