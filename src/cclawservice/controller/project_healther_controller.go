package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"my.favorite/platformutility/common"
	"my.favorite/platformutility/webbase/middleware/basic"
	baseController "my.favorite/platformutility/webbase/middleware/controller"
)

type ProjectHealthController struct {
	baseController.BaseController

	version        string
	healthDetector map[string]func() error
}

var projectHealthController = common.GetSingleton(func() *ProjectHealthController {
	return &ProjectHealthController{}
}).Instance()

func GetProjectHealthController(version string, detectors map[string]func() error) *ProjectHealthController {
	projectHealthController.version = version
	projectHealthController.healthDetector = detectors
	return projectHealthController
}

// Health 本系统健康监测
//
// @Summary		健康监测
// @Description 返回当前系统的健康信息
// @Tags		健康信息
// @Accept		json
// @Produce		json
// @Success 	200				{object}	basic.CommonResponse
// @Failure		400				{object}	basic.CommonResponse
// @Router		/heatbeat [get]
func (pc *ProjectHealthController) Health(c *gin.Context) {
	var result = make(map[string]any)
	for name, detector := range pc.healthDetector {
		if err := detector(); err != nil {
			result[name] = "failed: " + err.Error()
			continue
		}

		result[name] = "ok"
	}

	// 添加版本信息
	result["project_version"] = projectHealthController.version
	result["system_version"] = baseController.GetHealthController().OK(c)

	basic.GetBaseResponser().Success(c, http.StatusOK, basic.ConstSuccessCode, basic.ConstSuccess, result)
}
