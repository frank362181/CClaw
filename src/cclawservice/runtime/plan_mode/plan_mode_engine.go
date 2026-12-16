/**
* plan_mode_engine引擎
*
* 从chatting_service.go中收拢的方法实现plan mode下的功能
**/

package plan_mode

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	bizCommon "my.favorite/cclawservice/biz/common"
	cCommon "my.favorite/cclawservice/common"
	"my.favorite/cclawservice/config"
	"my.favorite/cclawservice/exception"
	hCommon "my.favorite/cclawservice/harness/common"
	"my.favorite/cclawservice/harness/observatory"
	"my.favorite/cclawservice/harness/toolexecutor"
	"my.favorite/cclawservice/model/dataobject"
	chatCommon "my.favorite/cclawservice/runtime/common"
	"my.favorite/cclawservice/runtime/cost"
	"my.favorite/platformutility/apperr"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/common/hash"
	"my.favorite/platformutility/concurrency"
	"my.favorite/platformutility/logging"
)

// PlanModeEngineParams engine的参数注入
// 由service组合注入
type PlanModeEngineParams struct {
	Config     config.ChatConfig
	Negotiator INegotiator // nil -> NopNegotiator
	Storage    chatCommon.IPlanStorage
	ConGate    concurrency.IConcurrencyController
	Extractors *Extractors
	Barriers   *BarrierRepository
}

type PlanModeEngine struct {
	chatConfig config.ChatConfig
	negotiator INegotiator
	conGate    concurrency.IConcurrencyController
	storage    chatCommon.IPlanStorage
	extractors *Extractors
	barriers   *BarrierRepository
}

func NewPlanModeEngine(engineParams PlanModeEngineParams) *PlanModeEngine {
	negotiator := engineParams.Negotiator
	if negotiator == nil {
		negotiator = NopNegotiator{}
	}

	extractors := engineParams.Extractors
	if extractors == nil {
		extractors = NewExtractors()
	}

	barriers := engineParams.Barriers
	if barriers == nil {
		barriers = NewBarrierRepository()
	}
	storage := engineParams.Storage
	if storage == nil {
		storage = chatCommon.NopPlanStorage{}
	}
	return &PlanModeEngine{
		chatConfig: engineParams.Config,
		negotiator: negotiator,
		conGate:    engineParams.ConGate,
		storage:    storage,
		extractors: extractors,
		barriers:   barriers,
	}
}

func (engine *PlanModeEngine) NegotiateArgument(ctx context.Context, input NegotiationInput) NegotiationOutput {
	if input.Sink == nil {
		input.Sink = cCommon.NopSink{}
	}

	if input.NegSpec == nil {
		// 无业务规约,该技能不支持plan mode
		logging.LogWarnF("plan mode:no negotiation spec,skill=%s,turn=%s", input.SkillID, input.TurnID)
		return NegotiationOutput{}
	}

	var outcome NegotiationOutput
	if engine.chatConfig.Chat.Mode == cCommon.PlanModeForce {
		outcome = engine.forceSpec(ctx, input)
	} else {
		outcome = engine.negotiateSpec(ctx, input)
	}

	if !outcome.Ready {
		return outcome
	}

	persisted := engine.loadSpecFields(ctx, input.SessionID, input.TurnID)
	ensuedID := input.NegSpec.EnsureID(outcome.Spec, persisted)
	if SpecFieldsChanged(outcome.Spec, ensuedID) {
		if issues := input.NegSpec.Validate(ensuedID, input.SkillDoc.FrontMatter); len(issues) > 0 {
			logging.LogWarnF("plan mode: spec still invalid after system fields filled,"+
				"turn=%s,skill=%s,issues=%v; Validate must NOT require system-generated fields",
				input.TurnID, input.SkillID, issues)
		}
	}

	outcome.Spec = ensuedID
	return outcome
}

func (engine *PlanModeEngine) Run(ctx context.Context, engineInput PlanModeEngineInput) (PlanModeEngineOutput, error) {
	sink := engineInput.Sink
	if sink == nil {
		sink = cCommon.NopSink{}
	}

	content := bizCommon.GetContentPolicy(engineInput.Content)
	runner := NewSopChatBotRunner(SopChatBotParams{
		ConGate:    engine.conGate,
		Sink:       sink,
		Extractors: engine.extractors,
		Barriers:   engine.barriers,
		PlanStorge: engine.storage,

		LLM:     engineInput.LLM,
		Checker: engineInput.Checker,
		Content: content,
	})

	ctx = observatory.WithStage(ctx, observatory.StageExecution) // 添加阶段标识
	planResult, err := runner.Run(ctx, chatCommon.PlanRequest{
		AgentId:      engineInput.AgentID,
		TurnID:       engineInput.TurnID,
		SessionID:    engineInput.SessionID,
		PlanMem:      engineInput.Plan,
		Spec:         engineInput.Spec,
		Sink:         NewNegotiationEventSink(sink, len(engineInput.Plan.Tasks), content),
		Tool:         engineInput.Tool,
		LLM:          engineInput.LLM,
		Checker:      engineInput.Checker,
		Content:      content,
		ResumedState: engine.loadResumeState(ctx, engineInput.SessionID, engineInput.TurnID, engineInput.Plan),
		StartAt:      engineInput.StartAt,
	})

	if err != nil {
		return PlanModeEngineOutput{}, err
	}

	summary := BuildSOPResultSummary(planResult, engineInput.Plan, len(engineInput.Plan.Tasks), content, engineInput.Result)
	if payload, marshalErr := pCommon.MarshalJson(summary); marshalErr == nil {
		sink.OnStatus(cCommon.ChatStatusPlanResult, payload)
	} else {
		logging.LogWarnF("plan mode: marshal result summary failed, turn=%s,error=%s", engineInput.TurnID, marshalErr.Error())
	}
	return PlanModeEngineOutput{
		Answer: FormatSOPResultSummary(summary), //GetSOPChatResultSummary(planResult, len(engineInput.Plan.Tasks)),
		State:  planResult.State,
		Gaps:   planResult.Gaps,
		Waves:  planResult.Waves,
	}, nil
}

// PreviewPlan 把SOP大纲展开成计划,并向用户播报预览
// 展开失败不会回退为错误,而是降级为单轮(返回 ok = false)
func (engine *PlanModeEngine) PreviewPlan(turnID, skillID string, doc hCommon.SkillDocument, spec bizCommon.ISpec, targets []NegotiationTarget,
	sink cCommon.ISink, content bizCommon.ISopContentPolicy, display bizCommon.IPlanDisplayPolicy) (chatCommon.Plan, bool) {
	if sink == nil {
		sink = cCommon.NopSink{}
	}

	display = bizCommon.GetPlanDisplayPolicy(display)
	content = bizCommon.GetContentPolicy(content)

	materialRoots := display.MaterialsRoot(spec)
	scale := cost.ScanMaterialScale(materialRoots)

	defaultPlanArgs := chatCommon.DefaultPlanArguments()
	defaultPlanArgs.KnownTools = hCommon.ConvertBasicTools2Map(doc.FrontMatter)
	defaultPlanArgs.ScaleSnapshot = scale
	defaultPlanArgs.Content = content

	plan, err := BuildPlanFromSkillSOPOutline(skillID, doc.FrontMatter.SOPOutLines, spec, defaultPlanArgs)
	if err != nil {
		logging.LogWarnF("plan mode:build plan failed,skill=%s,turn=%s,error=%s", skillID, turnID, err.Error())
		sink.OnNotice(cCommon.ChatNoticeIncomplete, "流程定义有误,已改为直接回答:"+err.Error())
		return chatCommon.Plan{}, false
	}

	// 多目标
	plan.Targets = ToPlanTargets(targets)
	plan.Warnings = BuildTargetWarnings(targets, materialRoots) //BuildTargetWarnings(targets, spec.Fields()["project_dir"])
	headers := display.Headers(spec)

	// 计划必须对人可见,用户才能判断"是否该跑"
	// 文案只放技能提供的业务标识(headers):材料目录属于实现细节,不应出现在聊天UI上
	verb := "计划就绪"
	if engine.chatConfig.Negotiation.RequireApproval {
		verb = "计划待确认"
	}

	preview := verb
	if len(headers) > 0 {
		parts := make([]string, 0, len(headers))
		for _, h := range headers {
			value := strings.TrimSpace(h.Value)
			if value == pCommon.BlankString {
				continue
			}

			label := strings.TrimSpace(h.Label)
			if label == pCommon.BlankString {
				label = h.Key
			}
			parts = append(parts, label+" "+value)
		}
		if len(parts) > 0 {
			preview += "：" + strings.Join(parts, "，")
		}
	}
	preview += fmt.Sprintf("，%d 个步骤 / %d 个波次 / 预计 ~%d tokens", plan.TaskCount, plan.WaveCount, plan.EstTokens)

	materialTokens := int64(0)
	if scale.Scanned && scale.Files > 0 {
		suffix := pCommon.BlankString
		if scale.Truncated {
			// 如果超过 500份材料被截断,明确标注
			suffix = "+"
		}
		materialTokens = cost.EstimateMaterialsToken(scale, defaultPlanArgs.ScaleSnapshot.MaterialTokensPerFile, defaultPlanArgs.ScaleSnapshot.MaterialTokensCapacity)
		preview += fmt.Sprintf("（材料 %d%s 份 / %.1f MB，其中材料正文约 %d tokens）",
			scale.Files, suffix, float64(scale.Bytes)/(1024*1024), materialTokens)
	}
	if plan.EstLatency > 0 {
		preview += fmt.Sprintf(" / 预计耗时 ~%s", (plan.EstLatency / time.Second * time.Second).String())
	}
	sink.OnStatus("plan.preview", preview)

	// 显示DAG(结构化字段:UI据此自己排版,不依赖preview的文案格式)
	dag := BuildDAG(plan, content, scale)
	dag.Headers = headers
	dag.MaterialTokens = materialTokens
	if payload, err := pCommon.MarshalJson(dag); err == nil {
		sink.OnStatus("plan.dag", payload)
	} else {
		logging.LogWarnF("plan mode: marshal dag failed: turn=%s,error=%s", turnID, err.Error())
	}

	if len(plan.Targets) > 0 {
		// 结构化明细:前端渲染
		if payload, err := pCommon.MarshalJson(plan.Targets); err == nil {
			sink.OnStatus("plan.targets", payload)
		} else {
			logging.LogWarnF("plan mode: marshal targets failed: turn=%s,error=%s", turnID, err.Error())
		}
	}

	return plan, true
}

// SaveDraft 只落计划、不执行:审批通过前留一份可审计的快照
// 此函数不会产生重复行,真正执行时会被同一条记录覆盖
func (engine *PlanModeEngine) SaveDraft(ctx context.Context, negID, turnID, sessionID string, plan chatCommon.Plan, spec bizCommon.ISpec) error {
	if engine.storage == nil {
		return nil
	}

	if err := engine.storage.SavePlan(ctx, negID, turnID, sessionID, plan, spec); err != nil {
		return err
	}

	// 多目标
	if gaps := BuildPlanTargetGap(plan.Targets); len(gaps) > 0 {
		if err := engine.storage.SaveGaps(ctx, turnID, 0, gaps); err != nil {
			logging.LogWarnF("plan mode:save target gaps failed,turn=%s,count=%d,error=%s", turnID, len(gaps), err.Error())
		}
	}

	return engine.storage.MarkPlanStatus(ctx, negID, chatCommon.StatusPending)
}

func (engine *PlanModeEngine) MarkPlanStatus(ctx context.Context, negID string, status string) error {
	if engine.storage == nil {
		return nil
	}

	return engine.storage.MarkPlanStatus(ctx, negID, status)
}

// ============================= private functions & methods ===============================

func (engine *PlanModeEngine) loadResumeState(ctx context.Context, sessionId, turnID string, plan chatCommon.Plan) *chatCommon.PlanState {
	if engine.storage == nil {
		return nil
	}

	loaded, err := engine.storage.Load(ctx, sessionId, turnID)
	if err != nil {
		logging.LogWarnF("plan mode: load resume state failed,turnID=%s,error:%s", turnID, err.Error())
		return nil
	}

	if loaded == nil {
		return nil
	}

	if loaded.PlanDigest != GetFingerprintOfPlan(plan) {
		logging.LogWarnF("plan mode:fingerprint changed,turn=%s,drop resume state", turnID)
		return nil
	}

	return loaded.State
}

func (engine *PlanModeEngine) negotiateSpec(ctx context.Context, input NegotiationInput) NegotiationOutput {
	input.Sink.OnStatus("plan.negotiating", "正在确认需求...")

	retry := engine.chatConfig.Negotiation.ArgRetry
	if retry < 0 {
		retry = 0
	}
	if retry > 2 {
		retry = 2 // 最大重试 3 次
	}

	feedback := pCommon.BlankString
	var result NegotiationResponse
	var err error
	for attempt := 0; attempt <= retry; attempt++ {
		result, err = engine.negotiator.Negotiate(ctx, NegotiationRequest{
			TurnID:               input.TurnID,
			SessionID:            input.SessionID,
			Provider:             input.Provider,
			Attempt:              attempt + 1,
			Question:             input.Message, // 用户的问题
			SkillId:              input.SkillID,
			SkillName:            input.SkillDoc.FrontMatter.Name,
			SkillDesc:            input.SkillDoc.FrontMatter.Description,
			SOPSteps:             GetSOPStepSummary(input.SkillDoc.FrontMatter.SOPOutLines),
			WorkRoot:             input.WorkRoot,
			Rules:                input.Rules,
			NegSpec:              input.NegSpec,
			SystemTools:          input.SystemTools,          // 添加进系统工具
			SystemToolExtraFacts: input.SystemToolExtraFacts, // 添加进系统工具额外注入到system prompt的数据
			Feedback:             feedback,
			SystemToolInvoker:    input.SystemToolInvoker, // 系统工具执行入口
		})

		if err != nil {
			result = NegotiationResponse{Decision: DecisionFailed, Reason: err.Error()}
		}

		// 登记negotiate,协商过程留痕
		observatory.OnNegotiate(observatory.NegotiationEvent{
			NegID:      result.NegID,
			SessionID:  input.SessionID,
			Attempt:    attempt + 1,
			TurnID:     input.TurnID,
			SkillId:    input.SkillID,
			Decision:   string(result.Decision),
			ReasonCode: result.Reason,
			Rounds:     result.Rounds,
			ElapsedMs:  result.ElapsedMs,
		})

		// 单点留痕,每次协商写协商结论
		engine.reportDecision(ctx, input, string(result.Decision), attempt+1, result)

		switch result.Decision {
		case DecisionProceed:
			if len(result.Targets) > 0 && len(UsableTargets(result.Targets)) == 0 && attempt < retry {
				// 有targets但无任何可用目标 -> 按need_more_info打回
				feedback = DemoteProceedFeedback()
				result.Reason = feedback
				result.Decision = DecisionValidateFailed
				engine.reportDecision(ctx, input, string(DecisionValidateFailed), attempt+1, result)
				logging.LogWarnF("plan mode:proceed without usable target,turn=%s,attempt=%d,targets=%d", input.TurnID, attempt+1, len(result.Targets))
				continue
			}

			decoded, ok := input.NegSpec.ToSpec(result.Arg, input.SkillDoc.FrontMatter)
			if !ok {
				// proceed 却没有可用参数:按协商失败处理,不要带着空 spec 去建计划
				feedback = "已判定为需要执行,但缺少必要参数;请用 " + IntentionToolStart + " 重新提交。"
				result.Reason = feedback
				result.Decision = DecisionValidateFailed
				engine.reportDecision(ctx, input, string(DecisionValidateFailed), attempt+1, result)
				logging.LogWarnF("plan mode:proceed without spec,turn=%s,attempt=%d,type=%T", input.TurnID, attempt+1, result.Arg)
				continue
			}
			issues := input.NegSpec.Validate(decoded, input.SkillDoc.FrontMatter)
			if len(issues) == 0 {
				projectDir := decoded.Fields()["project_dir"]
				materialsRoot := input.SystemToolExtraFacts["materials_root"]
				if deniedPath, deniedErr := engine.checkReadPaths(input.NegSpec, decoded, input.Rules, input.WorkRoot); deniedErr != nil {
					rule := "read-outside-root"
					configFault := errors.Is(exception.ToolExecutionConfigKind, apperr.Of(deniedErr))
					if configFault {
						rule = "config-error"
						logging.LogErrorF("plan mode: read roots misconfigured,turn=%s,dir=%s,error=%s",
							input.TurnID, observatory.MaskPath(deniedPath), observatory.MaskLog(deniedErr.Error()))
					}

					observatory.OnDeny(observatory.DenyEvent{
						ComCode:   observatory.ComCodeFrom(ctx),
						NegID:     result.NegID,
						Attempt:   attempt + 1,
						TurnID:    input.TurnID,
						SessionID: input.SessionID,
						Stage:     observatory.StageNegotiation,
						Tool:      "plan.path_guard",
						Rule:      rule,
						Sender:    input.Sender,
						Decision:  observatory.ApprovalDecisionRejected,
						Reason:    deniedErr.Error(),
						Path:      deniedPath, // 被拒绝的路径
						Sensitive: false,
					})
					if configFault {
						return NegotiationOutput{
							NegID:   result.NegID,
							End:     true,
							Answer:  "服务端材料根配置异常,暂时无法确认材料目录。请联系管理员检查 toolRule.readRoots / materials_root配置。",
							Attempt: attempt + 1,
						}
					}
					feedback = "材料目录不可用,必须位于材料根内;请向用户确认目录,或改用可访问的路径。"
					result.Reason = feedback
					result.Decision = DecisionValidateFailed
					engine.reportDecision(ctx, input, string(DecisionValidateFailed), attempt+1, result)
					logging.LogWarnF("plan mode: path denied,path=%s,turn=%s,dir=%s,error=%s", deniedPath, input.TurnID, projectDir, observatory.MaskLog(deniedErr.Error()))
					continue
				}

				if !pCommon.WithinRoots(projectDir, []string{materialsRoot}) {
					feedback = "材料目录必须位于材料根目录内:" + materialsRoot + "\n请确认目录,或改用材料根下的子目录。"
					result.Reason = feedback
					result.Decision = DecisionValidateFailed
					engine.reportDecision(ctx, input, string(DecisionValidateFailed), attempt+1, result)
					logging.LogWarnF("plan mode:project dir outside materials root,turn=%s,dir=%s,root=%s",
						input.TurnID, projectDir, materialsRoot)
					continue
				}
				targets := MarkPrimaryTargetWithDefault(result.Targets, projectDir)

				engine.reportDecision(ctx, input, string(DecisionProceed), attempt+1, result)
				return NegotiationOutput{NegID: result.NegID, Ready: true, Spec: decoded, Targets: targets, Warnings: BuildTargetWarnings(targets, projectDir), Attempt: attempt + 1}
			}

			// 此时参数不能满足要求
			feedback = input.NegSpec.FormatIssues(issues)
			if strings.TrimSpace(feedback) == pCommon.BlankString {
				feedback = "参数不满足要求:" + strings.Join(issues, ",")
			}
			result.Reason = feedback
			result.Decision = DecisionValidateFailed
			engine.reportDecision(ctx, input, string(DecisionValidateFailed), attempt+1, result)
			logging.LogWarnF("plan mode:spec rejected,turn=%s,attempt=%d,issues=%d", input.TurnID, attempt+1, len(issues))
			continue
		case DecisionNeedMoreInfo:
			if usable := UsableTargets(result.Targets); len(usable) > 0 && attempt < retry {
				// 确保只要存在一个就退回proceed,而非need_more_info
				engine.reportDecision(ctx, input, string(DecisionValidateFailed), attempt+1, result)
				feedback = PromptNeedMoreInfoFeedback(usable[0])
				logging.LogWarnF("plan mode:need_more_info promoted,usable=%d,turn=%s,attempt=%d", len(usable), input.TurnID, attempt+1)
				continue
			}
			engine.reportDecision(ctx, input, string(DecisionNeedMoreInfo), attempt+1, result)
			return NegotiationOutput{NegID: result.NegID, End: true, Answer: NeedMoreInfoText(result), Attempt: attempt + 1}
		case DecisionNotApplicable:
			engine.reportDecision(ctx, input, string(DecisionNotApplicable), attempt+1, result)
			logging.LogInfoF("plan mode:not applicable,turn=%s,reason=%s", input.TurnID, observatory.MaskLog(result.Reason))
			return NegotiationOutput{NegID: result.NegID, Attempt: attempt + 1} // 用户仅在问用法/概念：单轮聊天就能解决问题
		default:
			engine.reportDecision(ctx, input, string(DecisionFailed), attempt+1, result)
			logging.LogInfoF("plan mode:negotiate failed,turn=%s,reason=%s", input.TurnID, observatory.MaskLog(result.Reason))

			if input.Sink != nil {
				input.Sink.OnNotice(cCommon.ChatNoticeIncomplete, fmt.Sprintf("%s ( %s ) ", cCommon.ChatNoticeNegotiationStopped, result.Reason))
			}
			return NegotiationOutput{
				NegID:   result.NegID,
				End:     true,
				Answer:  "没生成执行计划:" + result.Reason + "。\n请补充材料目录的绝对路径（或债务人姓名），我再重试。",
				Attempt: attempt + 1,
			}
		}
	}

	// 重试用尽:明确告诉用户缺了什么,而不是静默退回
	result.Reason = feedback
	result.Decision = DecisionValidateFailed
	engine.reportDecision(ctx, input, string(DecisionValidateFailed), retry+1, result)
	return NegotiationOutput{NegID: result.NegID, End: true, Answer: "材料信息不完整,暂时无法执行。\n" + feedback, Attempt: retry}
}

func (engine *PlanModeEngine) forceSpec(ctx context.Context, input NegotiationInput) NegotiationOutput {
	candidate, issues := input.NegSpec.Default(input.SkillDoc.FrontMatter)

	var negResponse NegotiationResponse
	if len(issues) > 0 {
		negResponse = NegotiationResponse{NegID: pCommon.GenerateUUID(), Decision: DecisionValidateFailed, Reason: input.NegSpec.FormatIssues(issues)}
		engine.reportDecision(ctx, input, string(DecisionValidateFailed), 0, negResponse)

		// force语义:不静默回退,明确报错
		userText := input.NegSpec.FormatIssuesForUser(issues)
		if strings.TrimSpace(userText) == pCommon.BlankString {
			userText = strings.Join(issues, "\n")
		}
		input.Sink.OnNotice(cCommon.ChatNoticeError, "force模式参数不可用(请检查[negotiation.projectDir]配置项:\n)"+userText)
		return NegotiationOutput{NegID: negResponse.NegID, End: true, Answer: "force模式参数不可用(请检查[negotiation.projectDir]配置项):\n" + userText, Attempt: 0}
	}

	negResponse = NegotiationResponse{NegID: pCommon.GenerateUUID(), Decision: DecisionProceed}
	engine.reportDecision(ctx, input, string(DecisionProceed), 0, negResponse)
	return NegotiationOutput{NegID: negResponse.NegID, Ready: true, Spec: candidate, Attempt: 0}
}

func (engine *PlanModeEngine) reportDecision(ctx context.Context, input NegotiationInput, decision string, attempt int, result NegotiationResponse) {
	if engine.storage == nil {
		return
	}

	negId := result.NegID
	engine.storage.SaveDecision(ctx, dataobject.TIntentionDecision{
		NegID:        negId,
		Sender:       input.Sender,
		SessionId:    input.SessionID,
		TurnId:       input.TurnID,
		Attempt:      attempt,
		SkillId:      input.SkillID,
		Question:     pCommon.TruncateRunes(input.Message, 480, cCommon.TruncatedMarker),
		Decision:     decision,
		Reason:       pCommon.TruncateRunes(result.Reason, 480, cCommon.TruncatedMarker),
		Missing:      pCommon.TruncateRunes(strings.Join(result.Missing, ","), 480, cCommon.TruncatedMarker),
		Rounds:       result.Rounds,
		OperatorHash: hash.Sha256Ex(input.Sender),
		ElapsedMs:    result.ElapsedMs,
	})
}

func (engine *PlanModeEngine) loadSpecFields(ctx context.Context, sessionId, turnId string) map[string]string {
	if engine.storage == nil || strings.TrimSpace(turnId) == pCommon.BlankString {
		return nil
	}

	resumer, err := engine.storage.Load(ctx, sessionId, turnId)
	if err != nil {
		logging.LogWarnF("plan mode: load resumed spec failed,turn=%s,error=%s", turnId, err.Error())
		return nil
	}

	if resumer == nil {
		return nil
	}

	return resumer.SpecFields
}

func (engine *PlanModeEngine) checkReadPaths(negSpec bizCommon.INegotiationSpec, spec bizCommon.ISpec, rules toolexecutor.ToolConfigRules, workRoot string) (string, error) {
	for _, readPath := range negSpec.ReadPaths(spec) {
		if strings.TrimSpace(readPath) == pCommon.BlankString {
			continue
		}

		if _, err := rules.CheckReadPath(readPath, workRoot); err != nil {
			return readPath, err
		}
	}

	return pCommon.BlankString, nil
}
