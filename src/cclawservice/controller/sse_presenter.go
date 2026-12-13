/**
* SSEPresenter 是chat.ISink 在HTTP/SSE协议侧的唯一实现
*
* 职责:
*	- 设置SSE响应头、串行化写入(gin.ResponseWriter 非并发安全);
*	- 空闲心跳,避免代理/浏览器因静默断流
*	- 客户端断开检测:停写 + 主动取消上游(与用户点"中断按钮"同源)
*	- 业务错误 --> SSE 事件的映射(interrupt / notice / error)
* 不负责:
*	业务判断(是否已输出、是否该重试)、历史记账、错误分类(按Kind分支)
 */

package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	cCommon "my.favorite/cclawservice/common"
	myException "my.favorite/cclawservice/exception"
	"my.favorite/cclawservice/harness/observatory"
	"my.favorite/platformutility/apperr"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/concurrency"
	"my.favorite/platformutility/logging"
	"my.favorite/platformutility/webbase/middleware/basic"
)

const (
	SSEStreamHeartbeatSecs         = 15 // SSE 空闲心跳间隔(秒)
	SSEStreamHeartbeatDrainTimeout = 5  // SSE 空闲routine退出的最大时间

	SSEChatThinkingLimitTimeout = 90  // 只是思考无正文内容的最大超时时间,防止UI被卡死
	SSEToolCallingLimitTimeout  = 300 // 工具执行硬性兜底停止时间:工具卡死/上游静默
)

// SSEPresenter 一次流式聊天协议的适配层
// 声明周期:一个http请求一个实例,Close 必须在Handler返回前调用
type SSEPresenter struct {
	ginCtx     *gin.Context
	respWriter gin.ResponseWriter
	flusher    http.Flusher

	ctx context.Context // 客户端断开时被取消

	chatTurnID string

	interrupt func(turnID string) // 客户端主动取消

	lock           sync.Mutex
	lastAt         time.Time // 最后一次写出的时刻,milli-second
	lastProgressAt time.Time //最后一次出现内容的时刻(OnDelta更新,OnReasoning不更新)
	timedOut       bool      // 看门狗已主动终止:Fail 不再重复报错
	dead           bool      // 客户端是否已经断开
	streamed       bool      // 是否下发过 **正式正文**(不包含思考/工具事件)
	usageEmitted   bool      // token 用量事件是否已下发(每轮只发一次)

	runningTools map[int]struct{}

	// 输出内容的goroutine scope
	sseHeartbeatScope concurrency.IRoutineScope

	closeOnce sync.Once

	awaitingApproval bool // 正在等人工审批:期间不判定"思考卡住"
}

func NewSSEPresenter(gc *gin.Context, turnID string, interrupt func(turnID string)) (*SSEPresenter, bool) {
	flusher, ok := gc.Writer.(http.Flusher)
	if !ok {
		basic.GetBaseResponser().Failure(gc, http.StatusInternalServerError,
			basic.ConstInternalServerError, basic.ConstInternalServerErrorMsg, nil)
		return nil, false
	}

	gc.Header("Content-Type", "text/event-stream")
	gc.Header("Cache-Control", "no-cache")
	gc.Header("Connection", "keep-alive")
	gc.Header("X-Accel-Buffering", "no") // 关闭反向代理缓冲,保证逐块到达浏览器

	presenter := &SSEPresenter{
		ginCtx:         gc,
		respWriter:     gc.Writer,
		flusher:        flusher,
		ctx:            gc.Request.Context(),
		chatTurnID:     turnID,
		interrupt:      interrupt,
		lastAt:         pCommon.GetDatetimeUtilityInstance().GetNow(),
		lastProgressAt: pCommon.GetDatetimeUtilityInstance().GetNow(),
		runningTools:   make(map[int]struct{}),
	}
	presenter.startHeartbeat()

	return presenter, true
}

// SetAwaitingApproval 进入/退出审批等待
// 进入时重置 lastProgressAt,避免"审批提前已经思考了 80s"直接将额度耗尽
func (p *SSEPresenter) SetAwaitingApproval(awaiting bool) {
	p.lock.Lock()
	defer p.lock.Unlock()

	p.awaitingApproval = awaiting
	if awaiting {
		p.lastProgressAt = pCommon.GetDatetimeUtilityInstance().GetNow()
	}
}

func (p *SSEPresenter) IsStreamed() bool {
	return true
}

func (p *SSEPresenter) OnDelta(delta string) {
	p.lock.Lock()
	p.streamed = true
	p.lastProgressAt = pCommon.GetDatetimeUtilityInstance().GetNow()
	p.lock.Unlock()

	p.emit("message", gin.H{
		"reply": delta,
	})
}

func (p *SSEPresenter) OnReasoning(delta string) {
	p.emit("thinking", gin.H{
		"delta": delta,
	})
}

func (p *SSEPresenter) OnToolIntent(index int, name string) {
	p.lock.Lock()
	p.lastProgressAt = pCommon.GetDatetimeUtilityInstance().GetNow()
	p.lock.Unlock()
}

func (p *SSEPresenter) OnStatus(code, text string) {
	p.lock.Lock()
	p.lastProgressAt = pCommon.GetDatetimeUtilityInstance().GetNow()
	p.lock.Unlock()

	p.emit("status", gin.H{
		"status": code,
		"text":   text,
	})
}

// OnPlanApproval 下发"计划待审批"并附带协商ID
//
// negId 是客户端回传审批决策时必须带上的凭据:
// 它把这次人工决策写进与本次协商同一条记录,便于"协商->审批->执行"串联审计。
func (p *SSEPresenter) OnPlanApproval(negID, text string) {
	p.lock.Lock()
	p.lastProgressAt = pCommon.GetDatetimeUtilityInstance().GetNow()
	p.lock.Unlock()

	p.emit("status", gin.H{
		"status": "plan.approval",
		"text":   text,
		"negId":  negID,
	})
}

func (p *SSEPresenter) OnTool(evt cCommon.ToolEvent) {
	p.lock.Lock()
	p.lastProgressAt = pCommon.GetDatetimeUtilityInstance().GetNow()
	switch evt.Phase {
	case cCommon.ChatToolEventRunning:
		p.runningTools[evt.Seq] = struct{}{}
	case cCommon.ChatToolEventDone, cCommon.ChatToolEventError:
		delete(p.runningTools, evt.Seq)
	}
	p.lock.Unlock()

	payload := gin.H{
		"phase":  evt.Phase,
		"seq":    evt.Seq,
		"name":   evt.Name,
		"detail": evt.Detail,
	}
	if evt.TaskID != pCommon.BlankString {
		payload["taskId"] = evt.TaskID
	}
	p.emit("tool", payload)
}

func (p *SSEPresenter) OnNotice(code, message string) {
	p.emit("notice", gin.H{
		"code": code,
		"msg":  message,
	})
}

func (p *SSEPresenter) OnJournal(err error) {
	if err != nil {
		logging.LogErrorF("chat controller: journal unavailable for turn %s,error=%s", p.chatTurnID, err.Error())
	}
}

func (p *SSEPresenter) OnFinishReason(reason string) {
}

func (p *SSEPresenter) OnTiming(timing cCommon.TurnTimingView) {
	p.emit("timing", gin.H{
		"time": timing,
	})
}

// OnPlanTask 下发结构化的计划单步事件
func (p *SSEPresenter) OnPlanTask(event cCommon.PlanTaskEvent) {
	p.lock.Lock()
	p.lastProgressAt = pCommon.GetDatetimeUtilityInstance().GetNow()
	p.lock.Unlock()

	p.emit("plan.task", event)
}

func (p *SSEPresenter) Done() {
	// 收尾前先下发本轮 token 用量(前端「输出」面板使用),必须早于 [DONE],否则解析器已收尾
	p.emitUsage()

	p.emit("message", "[DONE]")
}

// Fail 把业务错误翻译成 SSE 事件
// 四种情形:
// - 客户端已经断开 -> 静默结束,不再尝试写
// - 用户主动中断 -> 有正文则正常收尾;无正文则发interrupt事件让UI停止正常收尾
// - 已输出正文 -> 先提示可能不完整,再按需给出可行的错误文案,最后[DONE]
// - 尚未输出任何正文 -> 发error事件,notify前端用醒目样式渲染
func (p *SSEPresenter) Fail(err error) {
	// 失败收尾也把已产生的用量发下去(用户仍然能看到本轮花了多少 token)
	p.emitUsage()

	p.lock.Lock()
	dead, streamed, timedOut := p.dead, p.streamed, p.timedOut
	p.lock.Unlock()

	if dead || timedOut || p.ctx.Err() != nil {
		return // 已由看门狗给出明确提示并收尾,避免再叠一条 error
	}

	switch {
	case errors.Is(err, myException.ChatCanceledKind):
		if streamed {
			p.emit("message", "[DONE]")
			return
		}

		p.emit("interrupt", gin.H{
			"interrupt": true,
			"msg":       myException.ChatCanceledKind.Msg,
		})

	case streamed:
		p.emit("notice", gin.H{
			"code": cCommon.ChatNoticeIncomplete,
			"msg":  cCommon.ChatNoticeIncompleteMsg,
		})

		// 必须显式提醒用户错误(欠费/密钥无效/内容合规/超时等)：
		// 不得因"已输出内容"而降级 -- 否则用户只看到"可能不完整",即不知道原因也无法处理
		if apperr.Notify(err) {
			p.emit("notice", gin.H{
				"code":  cCommon.ChatNoticeError,
				"msg":   myException.GetChatErrorUserMsg(err),
				"level": cCommon.ChatNoticeLevelError,
			})
		}
		p.emit("message", "[DONE]")
	default:
		p.emit("error", gin.H{
			"msg":    myException.GetChatErrorUserMsg(err),
			"notify": apperr.Notify(err),
		})
	}
}

// Close 停止心跳并等待其退出,必须defer 在handler里调用
// 否则handler返回后可能有goroutine持有gin.Context并写响应
func (p *SSEPresenter) Close() {
	p.closeOnce.Do(func() {
		if p.sseHeartbeatScope == nil {
			return
		}

		p.sseHeartbeatScope.Cancel() // 取消任务
		drainCtx, cancel := context.WithTimeout(context.Background(), time.Duration(SSEStreamHeartbeatDrainTimeout)*time.Second)
		defer cancel()

		if err := p.sseHeartbeatScope.Wait(drainCtx); err != nil {
			logging.LogWarnF("sse presenter: keepalive of turn %s not drained within %s:%s",
				p.chatTurnID, SSEStreamHeartbeatDrainTimeout, err.Error())
		}
	})
}

// ================================ private functions & methods ====================================

// emitUsage 把本轮 token 用量下发给前端「输出」面板。
// 数据来源:observatory 按 turnId 累加的 usage(每次上游调用结束时写入)。
// 每轮只发一次;无用量(纯前端错误/未调用上游)时静默跳过。
func (p *SSEPresenter) emitUsage() {
	p.lock.Lock()
	if p.usageEmitted {
		p.lock.Unlock()
		return
	}
	p.usageEmitted = true
	p.lock.Unlock()

	usage, ok := observatory.GetTurnUsage(p.chatTurnID)
	if !ok {
		return
	}

	p.emit("usage", gin.H{
		"usage": usage,
	})
}

// 串行写出一个SSE事件
func (p *SSEPresenter) emit(name string, payload any) {
	p.lock.Lock()
	if p.dead || p.timedOut {
		// timeout 之后已经发过 [DONE],再写任何事件都会被前端丢弃
		// 只会造成"日志显示已回复、用户看到超时"的错觉
		p.lock.Unlock()
		return
	}

	if p.ctx.Err() != nil {
		// 客户端断开:停止一切写入,并主动取消上游(与用户点中断同源)
		// 否则会"写错误被忽略后仍空转转发"直到上游自然结束
		p.dead = true
		p.lock.Unlock()
		p.fireInterrupt()
		return
	}

	p.ginCtx.SSEvent(name, payload)
	p.flusher.Flush()
	p.lastAt = pCommon.GetDatetimeUtilityInstance().GetNow()
	p.lock.Unlock()
}

func (p *SSEPresenter) abortStalled(stalled time.Duration, runningTools int) {
	p.lock.Lock()
	if p.timedOut {
		p.lock.Unlock()
		return
	}

	p.timedOut = true
	p.lock.Unlock()

	detail := "模型长时间只有思考,没有产出"
	if runningTools > 0 {
		detail = fmt.Sprintf("%d 个工具执行长时间无进展", runningTools)
	}

	logging.LogWarnF("sse presenter: turn %s stalled for %s, running_tools=%d (%s), abort",
		p.chatTurnID, stalled, runningTools, detail)

	p.emit("notice", gin.H{
		"code":  cCommon.ChatNoticeThinkingTimeout,
		"msg":   cCommon.ChatNoticeTimeoutMsg,
		"level": cCommon.ChatNoticeLevelError,
	})

	// UI 端靠 data="[DONE]" 触发收尾;不发这一条,UI 会一直停在"流式中"
	p.emit("message", "[DONE]")

	p.fireInterrupt() // 必须锁外调用(内部会回打 turnRegistrator)
}

// 在锁外调用中断回调
// 锁内调用有死锁风险
func (p *SSEPresenter) fireInterrupt() {
	if p.interrupt == nil || p.chatTurnID == pCommon.BlankString {
		return
	}

	p.interrupt(p.chatTurnID)
}

// 空闲心跳:长时间无任何事件时发一行保活
// 避免代理/浏览器因静默而主动断开 SSE
func (p *SSEPresenter) startHeartbeat() {
	interval := time.Duration(SSEStreamHeartbeatSecs) * time.Second
	if interval <= 0 {
		return
	}

	p.sseHeartbeatScope = concurrency.GetTaskManager().NewScope("sse:"+p.chatTurnID, 1)
	if err := p.sseHeartbeatScope.Go(p.ctx, concurrency.RoutineSpec{
		Name: "sse-keepalive",
		Fn: func(ctx context.Context) error {
			p.heartbeatLoop(ctx, interval)
			return nil
		},
	}); err != nil {
		// 只在manger close或draining时发生,心跳尽力而为 -> 不阻断请求
		logging.LogWarnF("sse presenter: keepalive of turn %s not started:%s", p.chatTurnID, err.Error())
	}
}

func (p *SSEPresenter) heartbeatLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	first := true //首个tick仅仅做keep alive

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			p.lock.Lock()
			idle, dead := now.Sub(p.lastAt), p.dead
			lastProgress, timedOut := p.lastProgressAt, p.timedOut
			awaitingApproval := p.awaitingApproval
			runningToolLength := len(p.runningTools)
			p.lock.Unlock()

			if dead || timedOut {
				return
			}

			// 看门狗必须放在idle判断之前,否则会被下面的continue跳过,等待审批期间跳过思考
			// writing不走idle:思考不停刷新 lastAt,idle永远 < interval
			if !first && !awaitingApproval {
				stalled := now.Sub(lastProgress)

				stallLimit := time.Duration(SSEChatThinkingLimitTimeout) * time.Second
				if runningToolLength > 0 {
					stallLimit = time.Duration(SSEToolCallingLimitTimeout) * time.Second
				}

				if stalled >= stallLimit {
					p.abortStalled(stalled, runningToolLength)
					return
				}
			}
			first = false

			if idle < interval {
				continue // 期间有事件往来,无需心跳
			}

			p.emit("heartbeat", gin.H{"ts": pCommon.GetDatetimeUtilityInstance().GetCurrentDatetime().Timestamp})
		}
	}
}

// compile assert
var _ cCommon.ISink = (*SSEPresenter)(nil)
var _ cCommon.IApprovalAwareSink = (*SSEPresenter)(nil)
var _ cCommon.IPlanApprovalSink = (*SSEPresenter)(nil)
var _ cCommon.ITimingAwareSink = (*SSEPresenter)(nil)
var _ cCommon.IPlanTaskSink = (*SSEPresenter)(nil)
