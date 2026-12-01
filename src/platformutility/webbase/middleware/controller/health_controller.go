package controller

import (
	"github.com/gin-gonic/gin"
	"my.favorite/platformutility"
	"my.favorite/platformutility/common"
	"my.favorite/platformutility/webbase/middleware/basic"
)

type HealthController struct {
	BaseController
}

var healthController = common.GetSingleton(func() *HealthController {
	return &HealthController{
		BaseController: BaseController{
			Type: basic.APIGroupCommon,
			Name: "HealthController",
		},
	}
}).Instance()

func GetHealthController() *HealthController {
	return healthController
}

// OK (健康检测函数)
//
//	@Summary		健康检测函数
//	@Description	返回健康检测结果，JSON
//	@Tags			健康检测
//	@Accept			json
//	@Produce		json
//	@Success		200	{object}	basic.CommonResponse
//	@Failure		400	{object}	basic.CommonResponse
//	@Router			/heartbeat [get]
func (hc *HealthController) OK(c *gin.Context) string {
	//basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, nil)

	return platformutility.GetVersion()
}
