package controller

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	cCommon "my.favorite/cclawservice/common"
	"my.favorite/cclawservice/config"
	myException "my.favorite/cclawservice/exception"
	"my.favorite/cclawservice/harness/observatory"
	"my.favorite/cclawservice/request"
	"my.favorite/cclawservice/runtime"
	chatCommon "my.favorite/cclawservice/runtime/common"
	"my.favorite/cclawservice/service"
	"my.favorite/platformutility/apperr"
	"my.favorite/platformutility/common"
	"my.favorite/platformutility/concurrency"
	pException "my.favorite/platformutility/exception"
	"my.favorite/platformutility/webbase/middleware/basic"
	baseController "my.favorite/platformutility/webbase/middleware/controller"
	pService "my.favorite/platformutility/webbase/middleware/service"
)

const (
	SessionLimitPage = 15
)

type ChatController struct {
	baseController.BaseController

	chattingConfig config.ChatConfig
	concurrent     concurrency.IConcurrencyController //全局并发控制器
}

var chatController = common.GetSingleton(func() *ChatController {
	return &ChatController{
		BaseController: baseController.BaseController{
			Type:    basic.APIGroupRequire,
			Name:    "chatController",
			Service: nil,
		},
	}
}).Instance()

func GetChatController(cfg config.ChatConfig, svc pService.IService, cc concurrency.IConcurrencyController) *ChatController {
	if svc == nil || cc == nil {
		panic("parameters of chatting service cannot be nil")
	}

	chatController.chattingConfig = cfg // 聊天的配置信息
	chatController.Service = svc
	chatController.concurrent = cc

	return chatController
}

// GetSessions 根据当前登录的用户返回聊天的主题列表
//
// @Summary		获取聊天列表
// @Description 根据当前登录用户获取聊天历史列表(按开始时间倒序,最多 SessionLimitPage 条)
// @Tags		主题列表
// @Accept		json
// @Produce		json
// @Param		AUTHORIZATION	header	string	true	"Login成功返回后得到的token"
// @Param		NONCE 			query	string	true	"salt"
// @Param		TIMESTAMP		query	string	true	"数值,表示请求段请求的时间(秒数)"
// @Param		SIGNATURE		query	string	true	"请求内容的签名"
// @Success 	200				{object}	basic.CommonResponse
// @Failure		400				{object}	basic.CommonResponse
// @Router		/api/getSessions [post]
func (cc *ChatController) GetSessions(c *gin.Context) {
	chatService, ok := cc.getChattingService(c)
	if !ok {
		return
	}

	// 用户身份以服务端认证结果为准,GET 请求无需请求体
	login, ok := getAuthentication(c)
	if !ok {
		return
	}

	loginName := strings.TrimSpace(login.LoginName)
	if len(loginName) == 0 {
		respondAgentError(c, pException.ParameterEmptyErrorEx2("sender should not be empty"))
		return
	}

	sessions, err := chatService.GetSessions(loginName, SessionLimitPage)
	if err != nil {
		respondAgentError(c, err)
		return
	}

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, sessions)
}

// GetSessionTurns 返回指定会话最近若干轮的对话明细(问题/回答正文)
//
// @Summary		获取会话轮次明细
// @Description 按 sessionId 返回最近 SessionLimitPage 轮对话:含提问与回复正文
// @Tags		主题列表
// @Accept		json
// @Produce		json
// @Param		AUTHORIZATION	header	string	true	"Login成功返回后得到的token"
// @Param		NONCE 			query	string	true	"salt"
// @Param		TIMESTAMP		query	string	true	"数值,表示请求段请求的时间(秒数)"
// @Param		SIGNATURE		query	string	true	"请求内容的签名"
// @Param		body			body	request.SessionTurnsRequest true "会话标识"
// @Success 	200				{object}	basic.CommonResponse
// @Failure		400				{object}	basic.CommonResponse
// @Router		/api/getSessionTurns [post]
func (cc *ChatController) GetSessionTurns(c *gin.Context) {
	chatService, ok := cc.getChattingService(c)
	if !ok {
		return
	}

	// 身份以服务端认证结果为准；只读查询不需要聊天消息体，仅取 sessionId
	login, ok := getAuthentication(c)
	if !ok {
		return
	}

	var req request.SessionTurnsRequest
	if err := c.ShouldBindBodyWithJSON(&req); err != nil {
		respondKind(c, myException.ChatParameterKind)
		return
	}

	// 会话 ID 与写入时保持同一规整规则(单位编码前缀 + 紧凑 ID)，兼容旧客户端传入的裸 UUID
	sessionId := strings.TrimSpace(req.SessionId)
	if len(sessionId) == 0 {
		respondAgentError(c, pException.ParameterEmptyError)
		return
	}
	prefix := cCommon.NormalizeCompactId(login.ComCode)
	sessionId = cCommon.NormalizeCompactId(prefix + strings.TrimPrefix(cCommon.NormalizeCompactId(sessionId), prefix))

	turns, err := chatService.GetSessionTurns(sessionId, login.LoginName, SessionLimitPage)
	if err != nil {
		respondAgentError(c, err)
		return
	}

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, turns)
}

// Chat 接收一条聊天消息并返回应答
//
//	@Summary		发送聊天消息
//	@Description	接收 cclawchat 聊天界面发来的消息并返回 AI 应答
//	@Tags			聊天管理
//	@Accept			json
//	@Produce		json
//	@Param			AUTHORIZATION	header		string				true	"Login成功返回后得到的token"
//	@Param			NONCE			query		string				true	"盐"
//	@Param			TIMESTAMP		query		string				true	"数值,表示请求端请求的时间(秒数)"
//	@Param			SIGNATURE		query		string				true	"对请求内容的签名"
//	@Param			body		body			request.ChatRequest	true	"聊天内容"
//	@Success		200			{object}		request.ChatResponse
//	@Failure		400			{object}		basic.CommonResponse
//	@Router			/api/chat [post]
func (cc *ChatController) Chat(c *gin.Context) {
	chatService, ok := cc.getChattingService(c)
	if !ok {
		return
	}

	loginSession, ok := getAuthentication(c)
	if !ok {
		return
	}

	// 全局聊天并发闸:同步/流式共用总预算,满则 503(快速拒绝,不排队)
	userKey := "user:" + loginSession.LoginName // 获得用户的唯一键,用来控制每个实例的并发

	var release func()
	var err error
	if release, err = cc.concurrent.TryAcquire(context.Background(), userKey, cc.chattingConfig.Chat.MaxRoutines); err != nil {
		if kind := apperr.Of(err); kind != nil {
			respondKind(c, kind)
			return
		}
		respondKind(c, myException.ChatServerBusyKind)
		return
	}
	defer release()

	// 构建command
	cmd, ok := cc.bind(c)
	if !ok {
		return
	}

	reply, err := chatService.Send(c.Request.Context(), *cmd)
	if err != nil {
		respondChatError(c, err)
		return
	}

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess,
		&request.ChatResponse{
			SenderId:    cmd.Sender,
			SessionId:   cmd.SessionId,
			ChatType:    cmd.ChatType,
			ChatChannel: cmd.ChatChannel,
			TurnId:      cmd.TurnID, // 回显规范化后的值,保证客户端定位本轮
			Reply:       reply.Content,
			RespTime:    reply.At,
		},
	)
}

// ChatStream 接收一条聊天消息并以 SSE 流式返回 AI 应答
//
//	@Summary		流式发送聊天消息
//	@Description	接收 cclawchat 聊天界面发来的消息,以 SSE(Server-Sent Events)流式返回 AI 应答;增量在 data 的 {"reply":"..."} 中,[DONE] 表示结束,error 事件表示失败
//	@Tags			聊天管理
//	@Accept			json
//	@Produce		text/event-stream
//	@Param			AUTHORIZATION	header		string			true	"Login成功返回后得到的token"
//	@Param			NONCE			query		string			true	"盐"
//	@Param			TIMESTAMP		query		string			true	"数值,表示请求端请求的时间(秒数)"
//	@Param			SIGNATURE		query		string			true	"对请求内容的签名秒数"
//	@Param			body			body		request.ChatRequest	true	"聊天内容"
//	@Failure		400			{object} 		basic.CommonResponse
//	@Success		200			{object}		request.ChatResponse
//	@Router			/api/chat/stream [post]
func (cc *ChatController) ChatStream(c *gin.Context) {
	chatService, ok := cc.getChattingService(c)
	if !ok {
		return
	}

	loginSession, ok := getAuthentication(c)
	if !ok {
		return
	}

	// 全局聊天并发闸:同步/流式共用总预算,满则 503(此时尚未写 SSE 头,可回普通 JSON)
	userKey := "user:" + loginSession.LoginName
	var release func()
	var err error
	if release, err = cc.concurrent.TryAcquire(c.Request.Context(), userKey, cc.chattingConfig.Chat.MaxRoutines); err != nil {
		if kind := apperr.Of(err); kind != nil {
			respondKind(c, kind)
			return
		}
		respondKind(c, myException.ChatServerBusyKind)
		return
	}
	defer release()

	cmd, ok := cc.bind(c)
	if !ok {
		return
	}

	// cmd.TurnID 已由NewCommand 保证非空
	presenter, ok := NewSSEPresenter(c, cmd.TurnID, func(turnID string) {
		_ = chatService.Interrupt(cmd.Sender, cmd.SessionId, turnID)
	})
	if !ok {
		return
	}
	defer presenter.Close()

	if _, err := chatService.Stream(c.Request.Context(), *cmd, presenter); err != nil {
		presenter.Fail(err)
		return
	}

	presenter.Done()
}

// ApproveChat 审批决策
//
//	@Summary		审批决策
//	@Description	对审批流程进行审批
//	@Tags			审批决策
//	@Accept			json
//	@Produce		json
//	@Param			AUTHORIZATION	header		string	true	"Login成功返回后得到的token"
//	@Param			NONCE			query		string	true	"盐"
//	@Param			TIMESTAMP		query		string	true	"数值,表示请求端请求的时间(秒数)"
//	@Param			SIGNATURE		query		string	true	"对请求内容的签名秒数"
//	@Param			body		body		request.ChatApprovalRequest	true	"决策参数"
//	@Success		200			{object}	basic.CommonResponse
//	@Failure		400			{object}	basic.CommonResponse
//	@Router			/api/chat/approve [post]
func (cc *ChatController) ApproveChat(c *gin.Context) {
	chatService, ok := cc.getChattingService(c)
	if !ok {
		return
	}

	loginSession, ok := getAuthentication(c)
	if !ok {
		return
	}

	var req request.ChatApprovalRequest
	if err := c.ShouldBindBodyWithJSON(&req); err != nil || strings.TrimSpace(req.TurnId) == common.BlankString {
		respondKind(c, myException.ChatParameterKind)
		return
	}

	if err := chatService.Approve(req.NegID, loginSession.LoginName, req.TurnId, observatory.InteractiveApprovalPlan, req.Approved); err != nil {
		respondChatError(c, err)
		return
	}

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, nil)
}

// InterruptChat 中断进行中的流式聊天
//
//	@Summary		中断流式聊天
//	@Description	用户点击中断按钮后,立即停止指定会话正在进行的思考/推理/流式输出,并通知大模型停止。仅在聊天已开始(流式进行中)时支持,否则返回"未在聊天"错误。
//	@Tags			聊天管理
//	@Accept			json
//	@Produce		json
//	@Param			AUTHORIZATION	header		string	true	"Login成功返回后得到的token"
//	@Param			NONCE			query		string	true	"盐"
//	@Param			TIMESTAMP		query		string	true	"数值,表示请求端请求的时间(秒数)"
//	@Param			SIGNATURE		query		string	true	"对请求内容的签名秒数"
//	@Param			body		body		request.ChatInterruptRequest	true	"中断参数"
//	@Success		200			{object}	basic.CommonResponse
//	@Failure		400			{object}	basic.CommonResponse
//	@Router			/api/chat/interrupt [post]
func (cc *ChatController) InterruptChat(c *gin.Context) {
	chatService, ok := cc.getChattingService(c)
	if !ok {
		return
	}

	// 发送者以服务端认证信息为准(认证 interceptor 已写入上下文),确保只能中断自己的轮次
	loginSession, ok := getAuthentication(c)
	if !ok {
		return
	}

	var req request.ChatInterruptRequest
	if err := c.ShouldBindBodyWithJSON(&req); err != nil || strings.TrimSpace(req.TurnId) == "" {
		respondKind(c, myException.ChatParameterKind)
		return
	}

	if err := chatService.Interrupt(loginSession.LoginName, req.SessionId, req.TurnId); err != nil {
		respondChatError(c, err)
		return
	}

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, nil)
}

// ViewFile 读取已生成的报告文件内容(供 UI 查看报告)
//
//	@Summary		查看报告文件
//	@Description	按 plan.result.reportPath 读取报告文件正文;仅允许读取 <workspace>/reports 下的文件
//	@Tags			聊天管理
//	@Accept			json
//	@Produce		json
//	@Param			AUTHORIZATION	header		string							true	"Login成功返回后得到的token"
//	@Param			NONCE			query		string							true	"盐"
//	@Param			TIMESTAMP		query		string							true	"数值,表示请求端请求的时间(秒数)"
//	@Param			SIGNATURE		query		string							true	"对请求内容的签名"
//	@Param			body			body		request.ChatViewFileRequest	true	"报告文件路径"
//	@Success		200				{object}	basic.CommonResponse
//	@Failure		400				{object}	basic.CommonResponse
//	@Router			/api/chat/viewReport [post]
func (cc *ChatController) ViewFile(c *gin.Context) {
	chatService, ok := cc.getChattingService(c)
	if !ok {
		return
	}

	if _, ok := getAuthentication(c); !ok {
		return
	}

	var req request.ChatViewFileRequest
	if err := c.ShouldBindBodyWithJSON(&req); err != nil {
		respondKind(c, myException.ChatParameterKind)
		return
	}

	chunk, err := chatService.ReadReportFile(req.Path, req.Offset, req.Limit)
	if err != nil {
		respondChatError(c, err)
		return
	}

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, chunk)
}

// GetPlans 获取当前登录用户的尽职调查执行结果（我的工作台）
//
//	@Summary		获取工作台执行结果
//	@Description	按当前登录用户查询其执行过的 NPA 尽调计划结果：债务人、金额、创建日期、状态、DAG、节点运行态与报告文件
//	@Tags			聊天管理
//	@Accept			json
//	@Produce		json
//	@Param			AUTHORIZATION	header		string						true	"Login成功返回后得到的token"
//	@Param			NONCE			query		string						true	"盐"
//	@Param			TIMESTAMP		query		string						true	"数值,表示请求端请求的时间(秒数)"
//	@Param			SIGNATURE		query		string						true	"对请求内容的签名"
//	@Param			body			body		request.PlanResultRequest	true	"查询条件"
//	@Success		200				{object}	basic.CommonResponse
//	@Failure		400				{object}	basic.CommonResponse
//	@Router			/api/plan/results [post]
func (cc *ChatController) GetPlans(c *gin.Context) {
	chatService, ok := cc.getChattingService(c)
	if !ok {
		return
	}

	loginSession, ok := getAuthentication(c)
	if !ok {
		return
	}

	loginName := strings.TrimSpace(loginSession.LoginName)
	if len(loginName) == 0 {
		respondAgentError(c, pException.ParameterEmptyErrorEx2("sender should not be empty"))
		return
	}

	var req request.PlanResultRequest
	if err := c.ShouldBindBodyWithJSON(&req); err != nil {
		respondKind(c, myException.ChatParameterKind)
		return
	}

	items, err := chatService.GetPlans(loginName, req.Offset, req.Limit)
	if err != nil {
		respondAgentError(c, err)
		return
	}

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, items)
}

// ================================ private functions & methods ===============================

// 将一次HTTP请求转换为chat.Command
func (cc *ChatController) bind(c *gin.Context) (*chatCommon.Command, bool) {
	login, ok := getAuthentication(c)
	if !ok {
		return nil, false
	}

	var req request.ChatRequest
	if err := c.ShouldBindBodyWithJSON(&req); err != nil {
		respondKind(c, myException.ChatParameterKind)
		return nil, false
	}

	cmd, err := runtime.NewCommand(login.ComCode, login.LoginName, &req)
	if err != nil {
		respondChatError(c, myException.ChatParameterKind)
		return nil, false
	}

	return cmd, true
}

// getChatService 获取当前注入的 ChatService
func (cc *ChatController) getChattingService(c *gin.Context) (*service.ChattingService, bool) {
	svc, ok := cc.GetService().(*service.ChattingService)
	if !ok || svc == nil {
		//内部服务器错误
		basic.GetBaseResponser().WriteWithErrorAndAbort(c, http.StatusInternalServerError, basic.ConstInternalServerError, basic.ConstInternalServerErrorMsg, nil)
		return nil, false
	}
	return svc, true
}
