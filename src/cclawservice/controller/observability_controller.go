/**
* 专门面向可观测性的面向UI 的API 函数定义
*
**/

package controller

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	cCommon "my.favorite/cclawservice/common"
	exception2 "my.favorite/cclawservice/exception"
	"my.favorite/cclawservice/harness/observatory"
	"my.favorite/cclawservice/request"
	"my.favorite/cclawservice/service"
	"my.favorite/platformutility/common"
	"my.favorite/platformutility/webbase/middleware/basic"
	baseController "my.favorite/platformutility/webbase/middleware/controller"
	pService "my.favorite/platformutility/webbase/middleware/service"
)

type ObservabilityController struct {
	baseController.BaseController
}

var observabilityController = common.GetSingleton(func() *ObservabilityController {
	return &ObservabilityController{}
}).Instance()

func GetObservabilityController(svc pService.IService) *ObservabilityController {
	if svc == nil {
		return nil
	}

	observabilityController.Service = svc
	return observabilityController
}

// Diagnostic 返回指定回合的探测与审批明细
//
//	@Summary		回合排障明细
//	@Description	按 turnId 返回协商探测与审批记录（只读）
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
//	@Router			/api/diagnostic [post]
func (oc *ObservabilityController) Diagnostic(c *gin.Context) {
	svc, ok := oc.getObservabilityService(c)
	if !ok {
		return
	}

	_, ok = getAuthentication(c)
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

	from, to, err := cCommon.NormalizeLocalTime(req.From, req.To, time.UTC)
	if err != nil {
		respondKind(c, exception2.DiagnosticParameterKind)
		return
	}

	probes, err := svc.Probes(turnId, from, to)
	if err != nil {
		respondKind(c, exception2.DatabaseQueryKind)
		return
	}

	approvals, err := svc.Approvals(turnId, from, to)
	if err != nil {
		respondKind(c, exception2.DatabaseQueryKind)
		return
	}

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, request.DiagnosticResponse{
		TurnId:    turnId,
		Probes:    probes,
		Approvals: approvals,
	})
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
	svc, ok := oc.getObservabilityService(c)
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

	metrics := svc.Metrics()
	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, metrics)
}

// ================================ private functions & methods ================================

func (oc *ObservabilityController) getObservabilityService(c *gin.Context) (*service.ObservabilityService, bool) {
	svc, ok := oc.GetService().(*service.ObservabilityService)
	if !ok || svc == nil {
		basic.GetBaseResponser().WriteWithErrorAndAbort(c, http.StatusInternalServerError, basic.ConstInternalServerError, basic.ConstInternalServerErrorMsg, nil)
		return nil, false
	}

	return svc, true
}
