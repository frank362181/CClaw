package plan_mode

import (
	"context"
	"testing"

	bizCommon "my.favorite/cclawservice/biz/common"
	chatCommon "my.favorite/cclawservice/runtime/common"
)

// TestNewSopChatBotRunnerFillsMissingExecutors 技能未注册执行器时必须兜底成"显式失败",
// 既不能让 nil 走到 goroutine 里 panic,也不能静默当成成功。
func TestNewSopChatBotRunnerFillsMissingExecutors(t *testing.T) {
	runner := NewSopChatBotRunner(SopChatBotParams{})
	if runner.llm == nil {
		t.Fatal("llm 执行器未兜底,调用点会 nil panic")
	}
	if runner.checker == nil {
		t.Fatal("checker 未兜底,调用点会 nil panic")
	}

	if _, err := runner.llm.InvokeLLMTask(context.Background(), chatCommon.LLMTaskRequest{}); err == nil {
		t.Fatal("未注册 llm 执行器时应返回错误,而不是空响应冒充成功")
	}

	responses := runner.checker.RunCheck(context.Background(), bizCommon.CheckTaskRequest{})
	if len(responses) != 1 || responses[0].Passed || !responses[0].Fail {
		t.Fatalf("未注册校验器时应返回一条阻断级失败, got %+v", responses)
	}
}
