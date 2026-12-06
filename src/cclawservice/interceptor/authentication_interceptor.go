/*
* 是否需要用户校验的interceptor
 */

package interceptor

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"my.favorite/cclawservice/common"
	exception2 "my.favorite/cclawservice/exception"
	"my.favorite/cclawservice/request"
	"my.favorite/platformutility/apperr"
	common2 "my.favorite/platformutility/common"
	"my.favorite/platformutility/logging"
	"my.favorite/platformutility/webbase/middleware/basic"
	"my.favorite/platformutility/webbase/middleware/service"
)

type AuthenticationInterceptor struct {
	basic.BaseInterceptor

	UnWantedTokenUrls []string //不需要token的URL列表

	// 业务处理的Service
	loginService service.IService
}

var authenticationInterceptor = common2.GetSingleton(func() *AuthenticationInterceptor {
	return &AuthenticationInterceptor{
		BaseInterceptor: basic.BaseInterceptor{
			Order:           1,
			InterceptorName: "authentication_interceptor",
		},
		loginService: nil,
	}
}).Instance()

func GetAuthenticationInterceptor(svc service.IService) *AuthenticationInterceptor {
	authenticationInterceptor.loginService = svc
	return authenticationInterceptor
}

func (i *AuthenticationInterceptor) SetupUnwantedTokenUrls(urls []string) {
	for _, url := range urls {
		i.UnWantedTokenUrls = append(i.UnWantedTokenUrls, url)
	}
}

func (i *AuthenticationInterceptor) GetService() service.IService {
	return i.loginService
}

func (i *AuthenticationInterceptor) PreHandle(c *gin.Context) bool {
	reqInfo := basic.GetBaseRequester().GetOrCreateRequestInfo(c)

	if i.unwantedTokenUrl(reqInfo.RequestPath) {
		return true
	}

	//此时需要先判断token的情况,为空、过期、不存在等
	token := c.GetHeader(basic.ConstHeaderToken)
	token = strings.TrimSpace(token)
	if len(token) == 0 {
		basic.GetBaseResponser().WriteWithErrorAndAbort(c, exception2.NonTokenKind.HTTPStatus, exception2.NonTokenKind.Code, exception2.NonTokenKind.Msg, nil)
		return false
	}

	// 此时要从数据库中获取指定的token，此时是i必须要经过登录的API
	userService, ok := i.loginService.(interface {
		GetUserByToken(string) (*request.LoginSession, error)
	})
	if !ok {
		//服务器内部出错
		basic.GetBaseResponser().WriteWithErrorAndAbort(c, http.StatusInternalServerError, basic.ConstInternalServerError, basic.ConstInternalServerErrorMsg, nil)
		return false
	}
	loginSession, err1 := userService.GetUserByToken(token)
	if err1 != nil {
		kind := apperr.Of(err1)
		if kind != nil && errors.Is(kind, exception2.InvalidTokenKind) {
			// 真正的 token 无效/过期/被替换
			basic.GetBaseResponser().WriteWithErrorAndAbort(c, kind.HTTPStatus, kind.Code, kind.Msg, nil)
		}

		// 其余的错误,查库抖动/链接超时等不能伪装成需要重新登录
		logging.LogErrorF("authentication interceptor: token lookup failed,path=%s,error=%s", reqInfo.RequestPath, err1.Error())
		basic.GetBaseResponser().WriteWithErrorAndAbort(c, http.StatusInternalServerError, basic.ConstInternalServerError, basic.ConstInternalServerErrorMsg, nil)
		return false
	}

	if loginSession == nil {
		basic.GetBaseResponser().WriteWithErrorAndAbort(c, exception2.InvalidTokenKind.HTTPStatus, exception2.InvalidTokenKind.Code, exception2.InvalidTokenKind.Msg, nil)
		return false
	}

	c.Set(common.ContextAuthenticatedUser, loginSession)
	return true
}

func (i *AuthenticationInterceptor) PostHandle(c *gin.Context) {}

func (i *AuthenticationInterceptor) AfterCompletion(c *gin.Context) {

}

// ========================== private functions & methods ==================================

/*
* 对是否是不需要token的request path进行判断
 */
func (i *AuthenticationInterceptor) unwantedTokenUrl(requestPath string) bool {
	requestPath = strings.TrimRight(strings.TrimSpace(requestPath), "/")
	for _, url := range i.UnWantedTokenUrls {
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(url), "/"), requestPath) {
			return true
		}
	}

	return false
}
