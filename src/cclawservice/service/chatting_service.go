package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"my.favorite/cclawservice/biz"
	bizCommon "my.favorite/cclawservice/biz/common"
	"my.favorite/cclawservice/common"
	"my.favorite/cclawservice/config"
	myException "my.favorite/cclawservice/exception"
	hCommon "my.favorite/cclawservice/harness/common"
	"my.favorite/cclawservice/harness/ctxmgr"
	"my.favorite/cclawservice/harness/observatory"
	"my.favorite/cclawservice/harness/security"
	"my.favorite/cclawservice/harness/toolexecutor"
	"my.favorite/cclawservice/model/dataaccessor"
	"my.favorite/cclawservice/model/dataobject"
	"my.favorite/cclawservice/model/repo"
	"my.favorite/cclawservice/request"
	"my.favorite/cclawservice/runtime"
	chatCommon "my.favorite/cclawservice/runtime/common"
	"my.favorite/cclawservice/runtime/plan_mode"
	core2 "my.favorite/cclawservice/service/core"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/concurrency"
	"my.favorite/platformutility/database/core"
	pException "my.favorite/platformutility/exception"
	"my.favorite/platformutility/logging"
	baseService "my.favorite/platformutility/webbase/middleware/service"
)

// negotiation 的三种揭露
type planModeDecision int

const (
	// 未进入plan mode:技能未激活 / mode = off/协商判定不适用
	planModeDecisionSkip planModeDecision = iota

	// 计划就绪,将进入plan mode
	planModeDecisionRun

	// 已由协商给出结论(追问/参数不可用),答复文本在answer中
	planModeDecisionHandled
)

// 用于service的判断
type planModeResult struct {
	NegID    string // 协商的唯一标识
	Decision planModeDecision
	Plan     chatCommon.Plan               // planModeRun时有效
	Spec     bizCommon.ISpec               // npa.ReportSpec // planModeRun时有效
	NegSpec  bizCommon.INegotiationSpec    // planMode时有效
	Answer   string                        // planModeHandled 时作为本轮文本
	Targets  []plan_mode.NegotiationTarget // 多目标,供展示/审计
}

// ChattingService 只做编排
type ChattingService struct {
	baseService.BaseService

	chattingConfig       config.ChatConfig
	sessionAccessor      dataaccessor.ISessionAccessor
	orchestratorAccessor dataaccessor.IOrchestratorAccessor

	memoryService *ctxmgr.MemoryService

	preparer  chatCommon.ITurnPreparer
	assembler chatCommon.IContextAssembler

	transport         chatCommon.ITransportClient // 简单聊天的transport
	planModeTransport chatCommon.ITransportClient // plan mode模式下的transport

	syncLooper  *runtime.ToolLoop
	asyncLooper *runtime.ToolLoop

	journal          chatCommon.IMemoryJournal
	memoryMaintainer chatCommon.IMemoryMaintainer
	agentConcurrent  concurrency.IConcurrencyController // 按照Agent维度的并发控制器
	turnRegistrator  chatCommon.ITurnRegistrator
	turnReporter     chatCommon.ITurnReporter

	toolConfiguredRules toolexecutor.ToolConfigRules

	planModeEngine *plan_mode.PlanModeEngine
}

var chattingService = pCommon.GetSingleton(func() *ChattingService {
	return &ChattingService{
		turnRegistrator: runtime.GetChatTurnRegistrator(), //流式聊天的轮次注册器,用户用户在UI界面上的中断使用
	}
}).Instance()

func GetChattingService(db core.IBaseDatabase, chattingConfig config.ChatConfig, agentRepo *repo.AgentRepository, toolRules toolexecutor.ToolConfigRules) *ChattingService {
	if db == nil || agentRepo == nil {
		panic("service.GetChattingService: db / agentRepo must not be nil")
	}

	// 初始化session数据库访问类
	chattingService.sessionAccessor, _ = dataaccessor.GetSessionAccessor(db)
	chattingService.orchestratorAccessor, _ = dataaccessor.GetOrchestratorAccessor(db)

	chattingService.chattingConfig = chattingConfig // 设置chatting configurations

	// 1. 传输层
	transport := runtime.NewTransportClient(hCommon.NonStreamTotalTimeout, hCommon.StreamTotalTimeout)
	planModeTransport := runtime.NewTransportClient(hCommon.StreamTotalTimeout, hCommon.StreamTotalTimeout)

	// 2. 装配器
	chattingService.memoryService = ctxmgr.GetMemoryService(db, chattingService.chattingConfig.Chat.SessionRecord)
	assembler := runtime.GetAssembler(chattingService.memoryService)

	chattingService.preparer = runtime.GetChatPreparer(agentRepo, chattingService.chattingConfig.ToolRule.FunctionCalling, transport.SimpleComplete)
	chattingService.agentConcurrent = concurrency.GetConcurrentAdvance()
	chattingService.assembler = assembler
	chattingService.transport = transport
	chattingService.planModeTransport = planModeTransport                         // plan mode transport
	chattingService.syncLooper = runtime.NewToolLoop(transport, assembler, false) // 同步执行
	chattingService.asyncLooper = runtime.NewToolLoop(transport, assembler, true) // 异步执行
	chattingService.memoryMaintainer = runtime.GetMemoryMaintainer(chattingService.memoryService, transport)
	chattingService.journal = runtime.GetMemoryJournal(chattingService.memoryService)
	chattingService.turnRegistrator = runtime.GetChatTurnRegistrator()
	chattingService.turnReporter = runtime.GetTurnReporter()

	chattingService.toolConfiguredRules = toolRules

	// 创建一个plan mode聊天执行器
	extractors := plan_mode.NewExtractors()
	tmpMap := biz.GetNpaExtractors()
	for key, value := range tmpMap {
		extractors.RegisterExtractor(key, value)
	}
	barriers := plan_mode.NewBarrierRepository()
	tmpMap1 := biz.GetNpaBarriers()
	for key, value := range tmpMap1 {
		barriers.Registry(key, value)
	}

	chattingService.planModeEngine = plan_mode.NewPlanModeEngine(plan_mode.PlanModeEngineParams{
		Config:     chattingService.chattingConfig,
		Negotiator: plan_mode.NewIntentionNegotiator(chattingService.transport, chattingService.chattingConfig),
		Storage:    core2.GetOrchestratorStorage(chattingService.orchestratorAccessor),
		ConGate:    chattingService.agentConcurrent,
		Extractors: extractors,
		Barriers:   barriers,
	})

	return chattingService
}

func (s *ChattingService) GetSessions(loginName string, limit int) ([]dataobject.TSession, error) {
	loginName = strings.TrimSpace(loginName)
	if len(loginName) == 0 {
		return nil, pException.ParameterEmptyErrorEx2("chattingService.GetSessions: empty loginName")
	}
	return s.sessionAccessor.ListSessions(loginName, limit)
}

func (s *ChattingService) GetSessionTurns(sessionId string, loginName string, limit int) ([]dataobject.SessionTurnView, error) {
	sessionId = strings.TrimSpace(sessionId)
	loginName = strings.TrimSpace(loginName)
	if len(sessionId) == 0 || len(loginName) == 0 {
		return nil, pException.ParameterEmptyErrorEx2("sessionId or LoginName must not be empty")
	}

	session, err := s.sessionAccessor.GetSession(sessionId)
	if err != nil {
		return nil, err
	}

	if session == nil {
		return []dataobject.SessionTurnView{}, nil
	}

	// 越权保护:只允许读取当前登录用户自己的会话
	if sender := strings.TrimSpace(session.Sender); len(sender) > 0 && !strings.EqualFold(sender, strings.TrimSpace(loginName)) {
		return nil, myException.PermissionDeniedKind.Newf("session %s does not belong to current user", sessionId)
	}

	turns, err := s.sessionAccessor.GetTurns(sessionId, limit)
	if err != nil {
		return nil, err
	}

	if len(turns) == 0 {
		return []dataobject.SessionTurnView{}, nil
	}

	records := s.memoryService.LoadHistoryTurnRecords(session.ChatData, sessionId, loginName)
	toolsByTurn := s.loadTurnTools(turns)
	views := make([]dataobject.SessionTurnView, 0, len(turns))
	for _, turn := range turns {
		view := dataobject.SessionTurnView{
			TurnId:          turn.TurnId,
			Seq:             turn.Seq,
			ChatTime:        turn.ChatTime,
			RespTime:        turn.RespTime,
			Status:          turn.Status,
			InterruptReason: turn.InterruptReason,
			DurationMs:      pCommon.MilliDiff3(turn.ChatTime, turn.RespTime),
			TurnTools:       toolsByTurn[turn.TurnId],
		}

		// 问题记录:chat_index -> user 记录正文
		if record, ok := records[turn.ChatIndex]; ok && record.RecordType == ctxmgr.HistoryRecordTypeUser {
			view.Question = record.Content
		}

		// 首轮提问在落盘前就被中断时 chat_index=0,正文永远读不到;
		// 用会话主题兜底(主题由首条消息生成),否则该轮在 UI 上只剩中断提示、看不到提问。
		if len(view.Question) == 0 && turn.Seq == 1 {
			view.Question = strings.TrimSpace(session.SessionName)
		}

		// 回复记录:resp_index = 0 表示未落盘(中断无产出/写失败)
		if turn.RespIndex > 0 {
			if record, ok := records[turn.RespIndex]; ok && record.RecordType == ctxmgr.HistoryRecordTypeAssistant {
				view.Answer = record.Content
				view.AnswerInterrupted = record.IsInterrupted()
			}
		}

		views = append(views, view)
	}

	return views, nil
}

func (s *ChattingService) Send(ctx context.Context, cmd chatCommon.Command) (chatCommon.Reply, error) {
	return s.chat(ctx, cmd, common.NopSink{})
}

func (s *ChattingService) Stream(ctx context.Context, cmd chatCommon.Command, sink common.ISink) (out chatCommon.Reply, err error) {
	if sink == nil {
		sink = common.NopSink{}
	}

	return s.chat(ctx, cmd, sink)
}

// Approve 区分超时后才点按钮的场景
func (s *ChattingService) Approve(negID, sender, turnId string, kind observatory.InteractiveApprovalType, approved bool) error {
	sender = strings.TrimSpace(sender)
	turnId = common.NormalizeCompactId(turnId)

	if len(sender) == 0 || len(turnId) == 0 {
		return pException.ParameterEmptyErrorEx("chattingService.Approve: empty chatId")
	}

	reply := security.ApprovalResponse{Approval: approved}
	if !security.GetApprovalRegistry().Decide(sender, turnId, kind, reply) {
		logging.LogWarnF("chatting service: approve without waiter, turn=%s,negId=%s,kind=%s,approved=%v",
			turnId, negID, kind, approved)
		observatory.OnCounter("approve_no_waiter_total", map[string]any{"kind": string(kind)})
		return myException.ChatNotActiveKind.Newf("chattingService.Approve: no pending approval:%s(%s)", turnId, kind)
	}

	return nil
}

// Interrupt 等待中的审批被中断
func (s *ChattingService) Interrupt(sender, sessionId, turnId string) error {
	// 中断之后取消在等待的审批
	sessionId = strings.TrimSpace(sessionId)
	sender = strings.TrimSpace(sender)
	turnId = common.NormalizeCompactId(turnId)

	// 通知等待,落库由awaitApproval统一完成
	security.GetApprovalRegistry().Cancel(sender, turnId)

	if !s.turnRegistrator.Cancel(sender, turnId) {
		return myException.ChatNotActiveKind.Newf("chat stream not active: %s", turnId)
	}

	return nil
}

// ReadReportFile 分片读取报告文件内容(供 UI 查看报告)
//   - reportPath 必须落在 <exeDir>/workspace/reports 之内(拒绝任意文件读取)
//   - offset/limit 以字节为单位; limit<=0 用默认值(64KB), 超过上限自发收敛到上限
//   - 分片尾部会回退到 UTF-8 字符边界, 前端按 next 顺序请求即可拼出完整正文
//   - 同文件同分片命中内存 LRU 缓存; 文件被重新生成(大小/修改时间变化)后自动失效
func (s *ChattingService) ReadReportFile(filePath string, offset int64, limit int) (*request.ReportFileChunkView, error) {
	filePath = strings.TrimSpace(filePath)
	if len(filePath) == 0 {
		return nil, pException.ParameterEmptyErrorEx2("chattingService.ReadReportFile: empty report path")
	}

	resolved, err := common.ResolveReportFilePath(filePath, filepath.Join(hCommon.BuildServiceWorkspaceRoot(), "reports"))
	if err != nil {
		return nil, err
	}

	info, err := os.Stat(resolved)
	if err != nil || info.IsDir() {
		return nil, pException.FilePathErrorEx2("report file unavailable:%s", filePath)
	}

	size := info.Size()
	modTimeNano := info.ModTime().UnixNano()

	if offset < 0 {
		offset = 0
	}
	if offset > size {
		offset = size
	}
	if limit <= 0 {
		limit = common.ReportFileChunkDefaultBytes
	}
	if limit > common.ReportFileChunkMaxBytes {
		limit = common.ReportFileChunkMaxBytes
	}
	if limit < utf8.UTFMax {
		// 至少要放得下一个 UTF-8 字符, 否则尾部回退后可能一个字节都读不到
		limit = utf8.UTFMax
	}

	view := &request.ReportFileChunkView{
		Name:   filepath.Base(resolved),
		Path:   resolved,
		Offset: offset,
		Next:   offset,
		Size:   size,
	}
	if offset >= size {
		return view, nil // 已到文件尾: 空分片, next == size
	}

	key := pCommon.GenerateChunkKey(resolved, offset, limit, size, modTimeNano)

	if content, next, hit := pCommon.GetChunkCache().Get(key); hit {
		view.Content = string(content)
		view.Next = next
		view.Cached = true
		return view, nil
	}

	file, err := os.Open(resolved)
	if err != nil {
		return nil, pException.FilePathErrorEx2("open report failed:%s", err.Error())
	}
	defer func(file *os.File) {
		_ = file.Close()
	}(file)

	content, next, err := pCommon.ReadFileChunk(file, size, offset, limit)
	if err != nil {
		return nil, pException.ParameterEmptyErrorEx2("read report failed:%s", err.Error())
	}

	pCommon.GetChunkCache().Put(key, content, next)

	view.Content = string(content)
	view.Next = next
	return view, nil
}

func (s *ChattingService) GetPlans(loginName string, offset, limit int) ([]request.PlanResultResponse, error) {
	loginName = strings.TrimSpace(loginName)
	if loginName == pCommon.BlankString {
		return nil, pException.ParameterEmptyErrorEx("chattingService.GetPlans: empty loginName")
	}

	if s.orchestratorAccessor == nil {
		return []request.PlanResultResponse{}, nil
	}

	if limit <= 0 {
		limit = common.DefaultRecordsLimit
	}
	if limit > common.DefaultRecordsMaxLimit {
		limit = common.DefaultRecordsMaxLimit
	}

	plans, err := s.orchestratorAccessor.GetPlans(loginName, offset, limit)
	if err != nil {
		return nil, err
	}

	items := make([]request.PlanResultResponse, 0, len(plans))
	for _, plan := range plans {
		if plan == nil {
			continue
		}

		items = append(items, core2.BuildPlanResultItem(s.orchestratorAccessor, plan))
	}

	return items, nil
}

// ============================= private functions ===================================

// 编排模版
func (s *ChattingService) chat(ctx context.Context, cmd chatCommon.Command, sink common.ISink) (out chatCommon.Reply, err error) {
	ctx = observatory.WithComCode(ctx, cmd.ComCode)
	ctx = observatory.WithMode(ctx, string(s.chattingConfig.Chat.Mode))
	ctx = observatory.WithTurnID(ctx, cmd.TurnID)

	start := pCommon.GetDatetimeUtilityInstance().GetNow()
	tmpCtx, tTiming := s.turnReporter.Begin(ctx, cmd)
	var firstVisibleMs int64
	defer func() {
		s.turnReporter.End(tmpCtx, tTiming, firstVisibleMs, out, err, start)

		//收尾前将耗时分发到UI端
		core2.EmitTurnTiming(sink, tTiming, start, firstVisibleMs, err)
	}()

	// 1. 准备(路由/provider/技能/prompt/工具预算)
	turn, err := s.preparer.Prepare(tmpCtx, cmd)
	if err != nil {
		return chatCommon.Reply{}, err
	}

	tmpCtx = observatory.WithAgent(tmpCtx, turn.Agent.AgentId) // 将agentId写入路由后的context

	if pt := turn.Timing; pt != nil {
		tTiming.RouteMs, tTiming.SkillMs, tTiming.PromptMs = pt.RouteMs, pt.SkillMs, pt.PromptMs
	}
	tTiming.AgentId = turn.Agent.AgentId // 路由后的权威值,覆盖 0 步的显式值
	turn.Timing = tTiming

	// 四道闸门:技能激活 -> mode -> 协商 -> 校验; 任一不通过都落回下面的单轮路径
	// 协商最可能在argTimeout内完成,协商结束就将结束操作给释放掉
	negotiateCtx := tmpCtx
	releaseNegotiate := func() {}
	if sink.IsStreamed() && s.turnRegistrator != nil {
		negotiateCtx, releaseNegotiate = s.turnRegistrator.Register(tmpCtx, cmd)
	}
	result := s.isPlanMode(negotiateCtx, turn, sink)
	interrupted := negotiateCtx.Err() != nil
	releaseNegotiate() //释放

	if interrupted {
		answer := "已中断"
		sink.OnDelta(answer)
		if sink.IsStreamed() {
			firstVisibleMs = pCommon.MilliDiff(start) // 首字节真是下发时刻
		}
		return chatCommon.Reply{
			SessionID:    turn.Cmd.SessionId,
			TurnID:       turn.Cmd.TurnID,
			FinishReason: "stop",
			At:           pCommon.GetDatetimeUtilityInstance().GetCurrentDatetime().Timestamp,
		}, nil
	}
	switch result.Decision {
	case planModeDecisionRun:
		// 执行plan mode模式
		return s.runPlanMode(tmpCtx, turn, result.Plan, result.Spec, result.NegSpec, sink, start, &firstVisibleMs)
	case planModeDecisionHandled:
		// 协商已经给出结论(追问 / 参数不可用):直接作为本轮答复,不再多跑一轮 LLM
		return s.finishNegotiation(tmpCtx, turn, sink, result.Answer, start, &firstVisibleMs)
	default:
		// 执行一轮对话,即简单聊天
		return s.runSimpleMode(tmpCtx, turn, sink, start, &firstVisibleMs)
	}
}

// 根据用户的问题判断是否执行plan mode模式:技能激活 -> mode -> 协商 -> spec校验
func (s *ChattingService) isPlanMode(ctx context.Context, turn *chatCommon.TurnState, sink common.ISink) planModeResult {
	if turn == nil || s.chattingConfig.Chat.Mode == common.PlanModeOff {
		return planModeResult{Decision: planModeDecisionSkip}
	}

	// 0. 确保同一个用户的请求为串行
	release, ok := concurrency.GetSerializerLimiter().TryEnter(turn.Cmd.Sender)
	if !ok {
		if sink != nil {
			sink.OnNotice(common.ChatNoticeIncomplete, "上一个请求还在确认中,请稍后...")
		}
		return planModeResult{Decision: planModeDecisionHandled, Answer: "上一个请求还在确认中,请稍后再发。"}
	}
	defer release()

	// 1. 获取当前活跃且有sop的skill document
	var activeSkillId string
	var activeSkillDoc hCommon.SkillDocument
	for _, skillId := range turn.ActiveSkills {
		for _, doc := range turn.SkillDocuments {
			if doc.SkillId != skillId {
				continue
			}

			if len(doc.FrontMatter.SOPOutLines) > 0 {
				activeSkillId = skillId
				activeSkillDoc = doc
			}
		}
	}

	if activeSkillId == pCommon.BlankString {
		return planModeResult{Decision: planModeDecisionSkip}
	}

	materialsPath := hCommon.BuildServiceWorkspaceRoot()
	probeRules := s.toolConfiguredRules
	detectedPath := pCommon.DetectAbsolutePath(turn.Cmd.Message)
	probeRules.ReadRoots = plan_mode.GetNegotiationReadPath(materialsPath, detectedPath)
	negotiateStart := pCommon.GetDatetimeUtilityInstance().GetNow()
	defer func() {
		if turn.Timing != nil {
			turn.Timing.NegotiationMs = pCommon.MilliDiff(negotiateStart)
		}
	}()

	// 闸门 3:协商 + spec校验(force 分支、重试、回灌机制在 plan_mode内)
	negSpec := biz.GetNegotiationSpec(activeSkillId, activeSkillDoc.FrontMatter, s.chattingConfig, turn.WorkRoot, materialsPath)
	outcome := s.planModeEngine.NegotiateArgument(ctx, plan_mode.NegotiationInput{
		SessionID: turn.Cmd.SessionId,
		TurnID:    turn.Cmd.TurnID,
		Message:   turn.Cmd.Message,
		Sender:    turn.Cmd.Sender,
		Provider:  turn.Provider.Llm,
		WorkRoot:  turn.WorkRoot,
		SkillID:   activeSkillId,
		SkillDoc:  activeSkillDoc,
		NegSpec:   negSpec,
		Sink:      sink,
		Rules:     s.toolConfiguredRules,

		SystemTools: toolexecutor.GetReadOnlyTools(turn.VisibleTools), // 不传全量工具
		SystemToolExtraFacts: map[string]string{
			"materials_root": materialsPath,
			"detected_path":  detectedPath,
		},

		// 系统工具调用的入口,与当前框架内SKILL.md中定义的工具函数调用保持一致
		SystemToolInvoker: plan_mode.NewSOPTurnToolInvoker(turn, sink, probeRules),
	})

	if outcome.End {
		return planModeResult{NegID: outcome.NegID, Decision: planModeDecisionHandled, Answer: outcome.Answer}
	}

	if !outcome.Ready {
		return planModeResult{NegID: outcome.NegID, Decision: planModeDecisionSkip}
	}

	// 闸门 4:计划展开 + 预览(展开失败降级单轮)
	sopPolicies := biz.GetSopPolicy(activeSkillId)
	plan, ok := s.planModeEngine.PreviewPlan(turn.Cmd.TurnID, activeSkillId, activeSkillDoc, outcome.Spec, outcome.Targets,
		sink, sopPolicies.Content, sopPolicies.PlanDisplay)
	plan.NegID = outcome.NegID // 对协商的唯一标识进行赋值
	plan.Attempt = outcome.Attempt
	if !ok {
		return planModeResult{Decision: planModeDecisionSkip}
	}

	return planModeResult{NegID: outcome.NegID, Decision: planModeDecisionRun, Plan: plan, Spec: outcome.Spec, NegSpec: negSpec, Targets: outcome.Targets}
}

func (s *ChattingService) finishNegotiation(ctx context.Context, turn *chatCommon.TurnState, sink common.ISink,
	answer string, start time.Time, firstVisibleMs *int64) (chatCommon.Reply, error) {
	if sink == nil {
		sink = common.NopSink{}
	}

	if strings.TrimSpace(answer) == pCommon.BlankString {
		answer = "需要补充更多信息才能开始..."
	}

	// 协商结论也是一轮 plan mode:建档+记账(是否该轮不在t_session/t_turn,也不再历史文件里)
	s.beginPlanModeMemory(ctx, turn, sink)

	sink.OnDelta(answer)
	if sink.IsStreamed() {
		*firstVisibleMs = pCommon.MilliDiff(start)
	}

	s.finishPlanModeMemory(ctx, turn, answer)

	return chatCommon.Reply{
		SessionID:    turn.Cmd.SessionId,
		TurnID:       turn.Cmd.TurnID,
		Content:      answer,
		FinishReason: "stop",
		At:           pCommon.GetDatetimeUtilityInstance().GetCurrentDatetime().Timestamp,
	}, nil
}

// 协商已经给出结论时的收尾:把答复作为本轮正文发出,不再调用LLM
// 为何用OnDelta 而非 OnNotice:
//   - OnNotice 是 "收尾提示"(banner),不进入消息正文
//   - 追问需要作为一条正常回答出现在会话里,前端才会渲染成气泡
func (s *ChattingService) runSimpleMode(ctx context.Context, turn *chatCommon.TurnState, sink common.ISink, start time.Time, firstVisibleMs *int64) (chatCommon.Reply, error) {
	// 执行单元:并发控制 -> 中断登记 -> 超时 -> 建档 -> 装配 -> 生成 -> 收尾记账
	simpleChatBot := runtime.NewSimpleChatBotRunner(runtime.SimpleChatBotRunnerParams{
		Assembler:   chattingService.assembler,
		Journal:     chattingService.journal,
		Maintainer:  chattingService.memoryMaintainer,
		ConGate:     chattingService.agentConcurrent,
		Register:    chattingService.turnRegistrator,
		Transport:   chattingService.transport,
		SyncLooper:  chattingService.syncLooper,
		AsyncLooper: chattingService.asyncLooper,
		Rules:       chattingService.toolConfiguredRules,
	})

	res, err := simpleChatBot.Run(ctx, chatCommon.TurnRequest{
		Cmd:         turn.Cmd,
		Turn:        turn,
		Role:        chatCommon.TurnRoleRoot,
		Sink:        sink,
		AllowRecord: true,
		StartAt:     start,
	})

	if err != nil {
		*firstVisibleMs = 0
		return chatCommon.Reply{}, err
	}

	*firstVisibleMs = res.FirstVisibleMs
	return res.TurnReply, nil
}

// 执行计划
func (s *ChattingService) runPlanMode(ctx context.Context, turn *chatCommon.TurnState, plan chatCommon.Plan, arg bizCommon.ISpec,
	negSpec bizCommon.INegotiationSpec, sink common.ISink, start time.Time, firstVisibleMs *int64) (chatCommon.Reply, error) {
	if sink == nil {
		sink = common.NopSink{}
	}

	// 0.记忆体建档
	s.beginPlanModeMemory(ctx, turn, sink)

	// 1.中断登记
	streamCtx := ctx
	if sink.IsStreamed() {
		var done func()
		streamCtx, done = s.turnRegistrator.Register(streamCtx, turn.Cmd)
		defer done()
	}

	// 2.这里可以插入审批闸门
	if s.chattingConfig.Negotiation.RequireApproval {
		approved := s.awaitApproval(streamCtx, turn, plan, arg, sink)

		status := chatCommon.StatusCanceled
		if approved {
			status = chatCommon.PlanStatusApproved
		}

		persistCtx, cancelPersist := context.WithTimeout(context.Background(), time.Second*3)
		defer cancelPersist()
		if err := s.planModeEngine.MarkPlanStatus(persistCtx, plan.NegID, status); err != nil {
			logging.LogWarnF("plan mode: mark %s failed,turn=%s,error=%s", status, turn.Cmd.TurnID, err.Error())
		}
		cancelPersist()

		if !approved && sink.IsStreamed() {
			answer := "已取消执行。如需执行,请重新发起请求。"
			sink.OnDelta(answer)
			*firstVisibleMs = pCommon.MilliDiff(start)
			s.finishPlanModeMemory(ctx, turn, answer) // 取消审批,记录记忆体
			return chatCommon.Reply{
				SessionID:    turn.Cmd.SessionId,
				TurnID:       turn.Cmd.TurnID,
				Content:      answer,
				FinishReason: "stop",
				At:           pCommon.GetDatetimeUtilityInstance().GetCurrentDatetime().Timestamp,
			}, nil
		}
	}

	if negSpec != nil {
		// 走到这里,说明用户已经确认执行,此时必须创建对应的目录
		if err := negSpec.PrepareOutput(arg); err != nil {
			_ = s.planModeEngine.MarkPlanStatus(ctx, plan.NegID, chatCommon.StatusFailed)
			s.interruptPlanModeMemory(ctx, turn, pCommon.BlankString, dataobject.InterruptOther) // 创建报告目录失败,中断,记录记忆体
			return chatCommon.Reply{}, myException.RuntimeKind.Newf("plan mode: prepare output failed,turn=%s,error=%s", turn.Cmd.TurnID, err.Error())
		}
	}

	// 3. 并发控制
	release, err := s.agentConcurrent.TryAcquire(ctx, turn.Agent.AgentId, turn.Agent.MaxConcurrents)
	if err != nil {
		s.interruptPlanModeMemory(ctx, turn, pCommon.BlankString, common.ClassifyInterrupt(ctx, nil, streamCtx, err))
		return chatCommon.Reply{}, err
	}
	defer release()

	// 4. 执行超时
	timeout := time.Duration(pCommon.GetEnvIntDefault(hCommon.EnvPlanModeChatRunTimeout, hCommon.PlanModeChatRunTimeout)) * time.Second
	runCtx, cancel := context.WithTimeout(streamCtx, timeout)
	defer cancel()

	runCtx = observatory.WithNegID(runCtx, plan.NegID)

	// 执行
	sopPolicies := biz.GetSopPolicy(plan.SkillID)
	outcome, runErr := s.planModeEngine.Run(runCtx, plan_mode.PlanModeEngineInput{
		AgentID:   turn.Agent.AgentId,
		TurnID:    turn.Cmd.TurnID,
		SessionID: turn.Cmd.SessionId,
		Plan:      plan,
		Spec:      arg,
		Sink:      sink,
		Tool:      plan_mode.NewSOPTurnToolInvoker(turn, sink, s.toolConfiguredRules),
		LLM:       plan_mode.NewSopLLMInvoker(turn, s.planModeTransport, sopPolicies.Content),
		Checker:   sopPolicies.Checker, //plan_mode.NewSopLLMChecker(turn),
		Content:   sopPolicies.Content,
		Result:    sopPolicies.Result,
		StartAt:   start,
	})
	if runErr != nil {
		_ = s.planModeEngine.MarkPlanStatus(runCtx, plan.NegID, chatCommon.StatusFailed)
		s.interruptPlanModeMemory(ctx, turn, pCommon.BlankString, common.ClassifyInterrupt(ctx, runCtx, streamCtx, runErr))
		return chatCommon.Reply{}, runErr
	}

	// 收尾 + 结果映射
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		// 覆盖是为了兜住 run 提前返回、状态还没写的窗口
		_ = s.planModeEngine.MarkPlanStatus(runCtx, plan.NegID, chatCommon.StatusFailed)
		s.interruptPlanModeMemory(ctx, turn, outcome.Answer, common.ClassifyInterrupt(ctx, runCtx, streamCtx, runErr))
		return chatCommon.Reply{}, myException.ChatRunTimeoutKind.Newf("plan executor run after %d seconds", int(timeout.Seconds()))
	}

	if outcome.Answer != pCommon.BlankString {
		sink.OnDelta(outcome.Answer)
		if sink.IsStreamed() {
			*firstVisibleMs = pCommon.MilliDiff(start)
		}
	}

	// 记忆收尾
	s.finishPlanModeMemory(ctx, turn, outcome.Answer)

	return chatCommon.Reply{
		SessionID:    turn.Cmd.SessionId,
		TurnID:       turn.Cmd.TurnID,
		Content:      outcome.Answer,
		FinishReason: "stop",
		At:           pCommon.GetDatetimeUtilityInstance().GetCurrentDatetime().Timestamp,
	}, nil
}

// 阻塞等待审批,true=放行;false=拒绝/超时/被中断
func (s *ChattingService) awaitApproval(ctx context.Context, turn *chatCommon.TurnState, plan chatCommon.Plan, spec bizCommon.ISpec, sink common.ISink) bool {
	decision, cleanup := security.GetApprovalRegistry().Register(turn.Cmd.Sender, turn.Cmd.TurnID, observatory.InteractiveApprovalPlan)
	defer cleanup()

	// 记录审批等待的时长
	approvalStart := pCommon.GetDatetimeUtilityInstance().GetNow()
	defer func() {
		if turn.Timing != nil {
			turn.Timing.ApprovalMs = pCommon.MilliDiff(approvalStart)
		}
	}()

	// 1. 让看门狗知道"这段静默是与其行为"
	if aware, ok := sink.(common.IApprovalAwareSink); ok {
		aware.SetAwaitingApproval(true)
		defer aware.SetAwaitingApproval(false)
	}

	// 2.保存草稿,即使失败仅仅记录警告
	if err := s.planModeEngine.SaveDraft(ctx, plan.NegID, turn.Cmd.TurnID, turn.Cmd.SessionId, plan, spec); err != nil {
		logging.LogWarnF("plan mode: save draft for approval failed, turn=%s,error=%s", turn.Cmd.TurnID, err.Error())
	}

	// 3. 前端据 status 代码渲染 执行/取消 按钮
	approvalText := fmt.Sprintf("计划已就绪(%d 步 / %d 波次),请确认是否执行", plan.TaskCount, plan.WaveCount)
	if summary := plan.PlanSummary(); summary != pCommon.BlankString {
		approvalText += "\n" + summary
	}
	if len(plan.Warnings) > 0 {
		approvalText += "\n注意:" + strings.Join(plan.Warnings, ";")
	}

	// 审批事件必须带上协商ID:客户端点"执行/取消"时原样回传,用于把人工决策
	// 落在同一条协商记录上(t_approval.neg_id)。不支持该能力的 sink 走旧路径。
	if planApprovalSink, ok := sink.(common.IPlanApprovalSink); ok {
		planApprovalSink.OnPlanApproval(plan.NegID, approvalText)
	} else {
		sink.OnStatus("plan.approval", approvalText)
	}

	// 4.登记确认页面超时时间
	approvalTimeout := time.Duration(s.chattingConfig.Negotiation.ApprovalTimeout) * time.Second
	approvalTimer := time.NewTimer(approvalTimeout)
	defer approvalTimer.Stop()

	// 4. 等待前端页面确认/取消
	start := pCommon.GetDatetimeUtilityInstance().GetNow()
	requestAtS := start.Unix()       // second
	requestAtMs := start.UnixMilli() // milli-second

	// 发起审批请求,即使崩溃也能查到曾请求过
	attempt := plan.Attempt
	if attempt <= 0 {
		attempt = observatory.AttemptFrom(ctx)
	}
	observatory.OnApprove(observatory.ApprovalEvent{
		ComCode:      observatory.ComCodeFrom(ctx),
		NegID:        plan.NegID,
		Attempt:      attempt,
		SessionID:    turn.Cmd.SessionId,
		TurnID:       turn.Cmd.TurnID,
		Kind:         string(observatory.InteractiveApprovalPlan),
		Stage:        observatory.StageApproval,
		RequestedAt:  requestAtS,
		DecidedAt:    requestAtMs, // 未决策,先占位
		Decision:     observatory.ApprovalDecisionPending,
		WaitedMs:     0,
		Sender:       turn.Cmd.Sender,
		WarningCount: len(plan.Warnings),
		Reason:       "wait for approval",
	})

	// 请求落库函数
	reportApprovalFn := func(dec observatory.ApprovalDecision, reason string) {
		now := pCommon.GetDatetimeUtilityInstance().GetNow()
		observatory.OnApprove(observatory.ApprovalEvent{
			ComCode:      observatory.ComCodeFrom(ctx),
			NegID:        plan.NegID,
			SessionID:    turn.Cmd.SessionId,
			TurnID:       turn.Cmd.TurnID,
			Attempt:      plan.Attempt, // probe/deny 对齐
			Kind:         string(observatory.InteractiveApprovalPlan),
			Stage:        observatory.StageApproval,
			RequestedAt:  requestAtS,
			DecidedAt:    now.Unix(),
			Decision:     dec,
			WaitedMs:     now.UnixMilli() - requestAtMs,
			Sender:       turn.Cmd.Sender,
			WarningCount: len(plan.Warnings),
			Reason:       reason,
		})
	}
	approved := false
	select {
	case reply := <-decision:
		switch {
		case reply.Interrupted:
			approved = false
			reportApprovalFn(observatory.ApprovalDecisionInterrupted, "interrupted by user")
			sink.OnNotice(common.ChatNoticeCanceled, "中断,已取消执行")
		case reply.Approval:
			approved = true // 关键
			reportApprovalFn(observatory.ApprovalDecisionApproved, pCommon.BlankString)
		default:
			approved = false
			reportApprovalFn(observatory.ApprovalDecisionRejected, "user rejected")
			sink.OnNotice(common.ChatNoticeCanceled, "已取消执行")
		}
	case <-approvalTimer.C:
		reportApprovalFn(observatory.ApprovalDecisionTimeout, "approval timeout")
		sink.OnNotice(common.ChatNoticeApprovalTimeout, "确认超时,已取消执行")
	case <-ctx.Done():
		// 用户点了"停止"或客户端断开
		reportApprovalFn(observatory.ApprovalDecisionClientGone, ctx.Err().Error())
	}

	return approved
}

func (s *ChattingService) loadTurnTools(turns []dataobject.TTurn) map[string][]dataobject.SessionTurnTool {
	out := make(map[string][]dataobject.SessionTurnTool, len(turns))
	for _, turn := range turns {
		items, err := s.sessionAccessor.GetTurnTools(turn.TurnId)
		if err != nil {
			logging.LogWarnF("session turns: load tools for turn %s error:%s", turn.TurnId, err.Error())
			continue
		}

		if len(items) == 0 {
			continue
		}

		list := make([]dataobject.SessionTurnTool, 0, len(items))
		for _, item := range items {
			list = append(list, dataobject.SessionTurnTool{
				Seq:      item.Seq,
				ToolName: item.ToolName,
				CallTime: item.CallTime,
				RespTime: item.RespTime,
				ToolResp: item.ToolResp,
			})
		}

		out[turn.TurnId] = list
	}

	return out
}

// 为plan mode的一轮建档(t_session + 历史文件头,幂等)
// 归属冲突/建档失败安现有约定降级为"本轮不记账",不阻断聊天
func (s *ChattingService) beginPlanModeMemory(ctx context.Context, turn *chatCommon.TurnState, sink common.ISink) chatCommon.Session {
	if turn == nil || s.journal == nil {
		return chatCommon.Session{}
	}

	if sink == nil {
		sink = common.NopSink{}
	}

	sess, jErr := s.journal.Begin(ctx, turn)
	if errors.Is(jErr, myException.SessionOwnershipConflictKind) {
		sink.OnNotice(common.ChatNoticeNotRecorded, common.ChatNoticeNotRecordedMsg)
	}

	sink.OnJournal(jErr)
	turn.Session = sess
	return sess
}

// 记录plan mode 的正常回复:只传结果摘要,不传报告正文
func (s *ChattingService) finishPlanModeMemory(ctx context.Context, turn *chatCommon.TurnState, answer string) {
	if turn == nil || s.journal == nil || !turn.Session.Recordable() {
		return
	}

	seq := s.journal.Finish(ctx, turn, answer)
	if seq > 0 && s.memoryMaintainer != nil {
		// plan mode 没有 assembler的上下文装配结果(prompt 由 SOP 引擎自建)
		// 传零值 Assembled结果即可:压缩条件不满足时不会误触发,只按轮次/蒸馏街拍做长期记忆维护
		s.memoryMaintainer.Maintain(turn.Session, turn, chatCommon.Assembled{}, seq)
	}
}

// 记录plan mode的残缺/取消/失败的轮次
func (s *ChattingService) interruptPlanModeMemory(ctx context.Context, turn *chatCommon.TurnState, partial string, reason dataobject.InterruptReason) {
	if turn == nil || s.journal == nil || !turn.Session.Recordable() {
		return
	}

	seq := s.journal.FinishPartial(ctx, turn, partial, reason)
	if seq > 0 && s.memoryMaintainer != nil {
		s.memoryMaintainer.Maintain(turn.Session, turn, chatCommon.Assembled{}, seq)
	}
}
