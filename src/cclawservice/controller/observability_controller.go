/**
* 专门面向可观测性的面向UI 的API 函数定义
*
**/

package controller

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	cCommon "my.favorite/cclawservice/common"
	exception2 "my.favorite/cclawservice/exception"
	"my.favorite/cclawservice/harness/observatory"
	"my.favorite/cclawservice/harness/observatory/metrics"
	"my.favorite/cclawservice/request"
	"my.favorite/cclawservice/service"
	"my.favorite/platformutility/common"
	"my.favorite/platformutility/webbase/middleware/basic"
	baseController "my.favorite/platformutility/webbase/middleware/controller"
	pService "my.favorite/platformutility/webbase/middleware/service"
)

const (
	defaultDiagnosticPageSize = 100
	maxDiagnosticPageSize     = 500
)

type ObservabilityController struct {
	baseController.BaseController

	exportService pService.IService
}

var observabilityController = common.GetSingleton(func() *ObservabilityController {
	return &ObservabilityController{
		exportService: nil,
	}
}).Instance()

func GetObservabilityController(svc1 pService.IService, svc2 pService.IService) *ObservabilityController {
	if svc1 == nil || svc2 == nil {
		return nil
	}

	observabilityController.exportService = svc1
	observabilityController.Service = svc2
	return observabilityController
}

// Diagnostic 返回指定回合的探测与审批明细
//
//	@Summary		诊断信息,用于可观测性的排除故障明细
//	@Description	按 turnId 返回协商探测与审批记录（只读）
//	@Tags			可观测性
//	@Accept			json
//	@Produce		json
//	@Param			AUTHORIZATION	header	string	true	"Login成功返回后得到的token"
//	@Param			NONCE			query	string	true	"盐"
//	@Param			TIMESTAMP		query	string	true	"请求时间(秒)"
//	@Param			SIGNATURE		query	string	true	"签名"
//	@Success		200				{object}	basic.CommonResponse
//	@Failure		400				{object}	basic.CommonResponse
//	@Router			/api/diagnostic [post]
func (oc *ObservabilityController) Diagnostic(c *gin.Context) {
	svc, _, ok := oc.getObservabilityService(c)
	if !ok {
		return
	}

	loginSession, ok := getAuthentication(c)
	if !ok {
		return
	}

	var req request.DiagnosticRequest
	if err := c.ShouldBindBodyWithJSON(&req); err != nil {
		respondKind(c, exception2.DiagnosticParameterKind)
		return
	}

	turnId := cCommon.NormalizeCompactId(req.TurnId)
	if len(turnId) == 0 {
		respondKind(c, exception2.DiagnosticParameterKind)
		return
	}

	from, to, err := cCommon.NormalizeLocalTime(req.From, req.To, cCommon.DefaultQueryWindowWeek)
	if err != nil {
		respondKind(c, exception2.DiagnosticParameterKind)
		return
	}

	req.Limit = cCommon.NormalizeLimit(req.Limit, 0, maxDiagnosticPageSize, defaultDiagnosticPageSize, maxDiagnosticPageSize)
	probes, err := svc.Probes(loginSession.ComCode, turnId, from, to, req.AfterId, req.Limit)
	if err != nil {
		respondKind(c, exception2.DatabaseQueryKind)
		return
	}

	approvals, err := svc.Approvals(loginSession.ComCode, turnId, from, to, req.AfterId, req.Limit)
	if err != nil {
		respondKind(c, exception2.DatabaseQueryKind)
		return
	}

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, request.DiagnosticResponse{
		TurnId:    turnId,
		From:      from,
		To:        to,
		Probes:    probes,
		Approvals: approvals,
	})
}

// DiagnosticExportStart 创建异步导出任务,立即返回taskId
//
//	@Summary		创建导出任务
//	@Description	异步导出指定回合的探测/审批明细;立即返回taskId
//	@Tags			可观测性
//	@Accept			json
//	@Produce		json
//	@Param			AUTHORIZATION	header	string	true	"Login成功返回后得到的token"
//	@Param			NONCE			query	string	true	"盐"
//	@Param			TIMESTAMP		query	string	true	"请求时间(秒)"
//	@Param			SIGNATURE		query	string	true	"签名"
//	@Param			turnId			path	string	true	"回合标识"
//	@Success		200				{object}	basic.CommonResponse
//	@Failure		400				{object}	basic.CommonResponse
//	@Router			/api/diagnostic/export [post]
func (oc *ObservabilityController) DiagnosticExportStart(c *gin.Context) {
	_, exportService, ok := oc.getObservabilityService(c)
	if !ok {
		return
	}
	loginSession, ok := getAuthentication(c)
	if !ok {
		return
	}

	var req request.DiagnosticRequest
	if err := c.ShouldBindBodyWithJSON(&req); err != nil {
		respondKind(c, exception2.DiagnosticParameterKind)
		return
	}

	turnId := cCommon.NormalizeCompactId(req.TurnId)
	if len(turnId) == 0 {
		respondKind(c, exception2.DiagnosticParameterKind)
		return
	}

	from, to, err := cCommon.NormalizeLocalTime(req.From, req.To, cCommon.DefaultQueryWindowWeek)
	if err != nil {
		respondKind(c, exception2.DiagnosticParameterKind)
		return
	}
	to = to / 60 * 60 // 对齐到分钟
	if from >= to {
		from = to - cCommon.DefaultQueryWindowWeek
	}

	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if len(kind) == 0 {
		kind = "all"
	}

	if kind != "probe" && kind != "approval" && kind != "all" {
		respondKind(c, exception2.DiagnosticParameterKind)
		return
	}
	maxRows := req.MaxRows
	if maxRows <= 0 {
		maxRows = 1000
	}
	if maxRows > 5000 {
		maxRows = 5000
	}

	task, err := exportService.Start(service.ExportStartInput{
		ComCode: loginSession.ComCode,
		Owner:   loginSession.LoginName,
		TurnId:  turnId,
		Kind:    kind,
		From:    from,
		To:      to,
		MaxRows: maxRows,
	})

	if err != nil {
		respondKind(c, exception2.DiagnosticRuntimeKind)
		return
	}

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, task)
}

// DiagnosticExportStatus 创建异步导出任务,立即返回taskId
//
//	@Summary		查询导出任务的状态
//	@Description	根据taskId查询导出任务的状态
//	@Tags			可观测性
//	@Accept			json
//	@Produce		json
//	@Param			AUTHORIZATION	header	string	true	"Login成功返回后得到的token"
//	@Param			NONCE			query	string	true	"盐"
//	@Param			TIMESTAMP		query	string	true	"请求时间(秒)"
//	@Param			SIGNATURE		query	string	true	"签名"
//	@Param			turnId			path	string	true	"回合标识"
//	@Success		200				{object}	basic.CommonResponse
//	@Failure		400				{object}	basic.CommonResponse
//	@Router			/api/diagnostic/status [post]
func (oc *ObservabilityController) DiagnosticExportStatus(c *gin.Context) {
	_, exportService, ok := oc.getObservabilityService(c)
	if !ok {
		return
	}
	loginSession, ok := getAuthentication(c)
	if !ok {
		return
	}

	var req request.DiagnosticExportTaskRequest
	if err := c.ShouldBindBodyWithJSON(&req); err != nil {
		respondKind(c, exception2.DiagnosticParameterKind)
		return
	}

	task, err := exportService.Status(loginSession.ComCode, loginSession.LoginName, req.TaskId)
	if err != nil {
		respondKind(c, exception2.DiagnosticRuntimeKind)
		return
	}

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, task)
}

// DiagnosticExportCancel 取消导出任务
//
//	@Summary		取消导出任务
//	@Description	根据taskId取消导出任务
//	@Tags			可观测性
//	@Accept			json
//	@Produce		json
//	@Param			AUTHORIZATION	header	string	true	"Login成功返回后得到的token"
//	@Param			NONCE			query	string	true	"盐"
//	@Param			TIMESTAMP		query	string	true	"请求时间(秒)"
//	@Param			SIGNATURE		query	string	true	"签名"
//	@Param			turnId			path	string	true	"回合标识"
//	@Success		200				{object}	basic.CommonResponse
//	@Failure		400				{object}	basic.CommonResponse
//	@Router			/api/diagnostic/cancel [post]
func (oc *ObservabilityController) DiagnosticExportCancel(c *gin.Context) {
	_, exportService, ok := oc.getObservabilityService(c)
	if !ok {
		return
	}
	loginSession, ok := getAuthentication(c)
	if !ok {
		return
	}

	var req request.DiagnosticExportTaskRequest
	if err := c.ShouldBindBodyWithJSON(&req); err != nil {
		respondKind(c, exception2.DiagnosticParameterKind)
		return
	}

	task, err := exportService.Cancel(loginSession.ComCode, loginSession.LoginName, strings.TrimSpace(req.TaskId))
	if err != nil {
		// 写错误信息
		respondKind(c, exception2.DiagnosticRuntimeKind)
		return
	}

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, task)
}

// DiagnosticExportDownload 下载任务完成的导出文件
//
//	@Summary		下载文件
//	@Description	根据taskId下载已经完成的结果文件
//	@Tags			可观测性
//	@Accept			json
//	@Produce		json
//	@Param			AUTHORIZATION	header	string	true	"Login成功返回后得到的token"
//	@Param			NONCE			query	string	true	"盐"
//	@Param			TIMESTAMP		query	string	true	"请求时间(秒)"
//	@Param			SIGNATURE		query	string	true	"签名"
//	@Param			turnId			path	string	true	"回合标识"
//	@Success		200				{object}	basic.CommonResponse
//	@Failure		400				{object}	basic.CommonResponse
//	@Router			/api/diagnostic/download [post]
func (oc *ObservabilityController) DiagnosticExportDownload(c *gin.Context) {
	_, exportService, ok := oc.getObservabilityService(c)
	if !ok {
		return
	}

	loginSession, ok := getAuthentication(c)
	if !ok {
		return
	}

	var req request.DiagnosticExportTaskRequest
	if err := c.ShouldBindBodyWithJSON(&req); err != nil {
		respondKind(c, exception2.DiagnosticParameterKind)
		return
	}

	file, fileName, err := exportService.VerifyFile(loginSession.ComCode, loginSession.LoginName, strings.TrimSpace(req.TaskId))
	if err != nil {
		respondKind(c, exception2.DiagnosticRuntimeKind)
		return
	}

	c.Header("Content-Type", "text/csv;charset=UTF-8")
	c.Header("Content-Disposition", "attachment; filename=\""+fileName+"\"")
	c.File(file)

	metrics.GetMetricsRepo().Counter("export_download_total", metrics.Labels{}).Inc()
}

// Metric 获取当前用户的metrics
//
// @Summary		获取metrics
// @Description 根据用户,session获取metrics
// @Tags		metrics
// @Accept		json
// @Produce		json
// @Param		AUTHORIZATION	header	string	true	"Login成功返回后得到的token"
// @Param		NONCE 			query	string	true	"salt"
// @Param		TIMESTAMP		query	string	true	"数值,表示请求段请求的时间(秒数)"
// @Param		SIGNATURE		query	string	true	"请求内容的签名"
// @Success 	200				{object}	basic.CommonResponse
// @Failure		400				{object}	basic.CommonResponse
// @Router		/api/metric [get/post]
func (oc *ObservabilityController) Metric(c *gin.Context) {
	svc, _, ok := oc.getObservabilityService(c)
	if !ok {
		return
	}

	_, ok = getAuthentication(c)
	if !ok {
		return
	}

	// ?format=prom供内部collector抓取
	if strings.EqualFold(c.Query("format"), "prom") {
		c.Header("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		c.String(http.StatusOK, observatory.MetricsText())
		return
	}

	m := svc.Metrics()
	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, m)
}

// ================================ private functions & methods ================================

func (oc *ObservabilityController) getObservabilityService(c *gin.Context) (*service.ObservabilityService, *service.ExportService, bool) {
	svc1, ok := oc.GetService().(*service.ObservabilityService)
	if !ok || svc1 == nil {
		basic.GetBaseResponser().WriteWithErrorAndAbort(c, http.StatusInternalServerError, basic.ConstInternalServerError, basic.ConstInternalServerErrorMsg, nil)
		return nil, nil, false
	}

	svc2, ok2 := oc.exportService.(*service.ExportService)
	if !ok2 || svc2 == nil {
		basic.GetBaseResponser().WriteWithErrorAndAbort(c, http.StatusInternalServerError, basic.ConstInternalServerError, basic.ConstInternalServerErrorMsg, nil)
		return nil, nil, false
	}

	return svc1, svc2, true
}
