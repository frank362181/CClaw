/**
* harness 调用侧的运行时错误(runtime client:构造请求/解析响应/空响应等)。
*
* 归属:属**内部成因**类错误 —— 在聊天链路上会被 exception.LlmError 归一化为
* ChatLLMKind(502 + 可读文案),因此不对外暴露业务码(Code=0)。
*
* 相关:上游 LLM 协议类型与解析/分类在 llmproto 包;聊天域 Kind 表见 error_harness.go。
**/

package exception

import (
	"net/http"

	"my.favorite/platformutility/apperr"
	"my.favorite/platformutility/webbase/middleware/basic"
)

// codeRuntimeClientError harness 调用侧内部错误(域内单独占 1 个码位 → 4501)。
const (
	codeRuntimeError = codeErrorRuntimeBase + 1 + iota
	codePermissionDeniedError
	codeDiagnosticParameterError
	codeDiagnosticRuntimeError
)

// RuntimeKind 内部运行时错误
var (
	RuntimeKind = apperr.Register(apperr.Kind{
		Name:       "harness.runtime_client",
		Code:       codeRuntimeError,
		HTTPStatus: http.StatusInternalServerError,
		Msg:        basic.ConstInternalServerErrorMsg,
	})

	PermissionDeniedKind = apperr.Register(apperr.Kind{
		Name:       "harness.permission_denied",
		Code:       codePermissionDeniedError,
		HTTPStatus: http.StatusOK,
		Msg:        "无权限",
	})

	DiagnosticParameterKind = apperr.Register(apperr.Kind{
		Name:       "harness.diagnostic_parameter",
		Code:       codeDiagnosticParameterError,
		HTTPStatus: http.StatusOK,
		Msg:        "observability 请求参数异常",
	})

	DiagnosticRuntimeKind = apperr.Register(apperr.Kind{
		Name:       "harness.diagnostic_runtime",
		Code:       codeDiagnosticRuntimeError,
		HTTPStatus: http.StatusOK,
		Msg:        "可观测性运行时错误",
	})
)

// RuntimeErr 运行时客户端错误的哨兵(errors.Is 用)。
var RuntimeErr = RuntimeKind.Sentinel()
var PermissionDeniedErr = PermissionDeniedKind.Sentinel()
