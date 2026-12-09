/**
* 聊天域业务码的「段完整性 / 冻结表」守卫测试。
*
* 与 error_codes_test.go 的分工:
*   - error_codes_test.go —— 逐个锁定 name / code / httpStatus(对外契约,逐值断言);
*   - 本文件 —— 锁定结构性约束:基址不漂移、段内不重复、不越界、命名前缀合规;
*     并用一张「冻结表」把已发布的 code 数值焊死,防止 iota 顺序变动后再也不可能悄悄改回。
*
* 为什么需要单独一份:
*   历史上 iota 中间插入常量,导致 8 个已经发布的业务码整体后移(前端按 code 分支全部错位)。
*   逐值断言能发现"值变了",但如果有人新增常量"恰好"占用了旧码的位置,
*   逐值断言与段内唯一性都可能同时通过 —— 冻结表能兜住这种情况。
**/

package exception

import (
	"strings"
	"testing"

	"my.favorite/platformutility/apperr"
)

// wantChatCodeBandBase 聊天域业务码基址(4600 段,自 +1 起分配)。
const wantChatCodeBandBase = 4600

// chatBandKinds 聊天域(含 harness.* / session.* 共段)的全部对外 Kind。
// 新增 Kind 时**必须**同步本列表与 TestChatCodeFrozen 的冻结表。
// 注意:不要与 error_utility.go 里的 chatKinds(map,仅 chat.* 子集)重名。
func chatBandKinds() []*apperr.Kind {
	return []*apperr.Kind{
		ChatParameterKind,
		ChatAgentNotFoundKind,
		ChatLLMKind,
		ChatCanceledKind,
		ChatNotActiveKind,
		ChatBusyKind,
		ChatServerBusyKind,
		ChatToolLoopKind,
		ChatLLMQuotaKind,
		ChatRunTimeoutKind,
		ChatLLMAuthKind,
		ChatLLMForbiddenKind,
		ChatLLMNotFoundKind,
		ChatLLMInvalidRequestKind,
		ChatLLMRateLimitKind,
		ChatLLMContentFilterKind,
		AgentFileUnavailableKind,
		ToolExecutionConfigKind,
		ToolArgInvalidKind,
		SandboxExecutorKind,
		ChatToolLoopGuardKind,
		ToolLoopExceededKind,
		ToolExecutionMisMatchedKind,
		ToolExecutionNoResultKind,
		ChatResponseTooLargeKind,
		SessionOwnershipConflictKind,
	}
}

// TestChatCodeBandBaseNotDrifted 平台基址漂移会让所有对外业务码整体平移,必须显式失败。
func TestChatCodeBandBaseNotDrifted(t *testing.T) {
	if codeErrorHarnessChatBase != wantChatCodeBandBase {
		t.Fatalf("聊天域基址漂移: 实际 %d, 期望 %d(所有对外业务码会整体偏移,需重新确认后更新本测试)",
			codeErrorHarnessChatBase, wantChatCodeBandBase)
	}
}

// TestChatCodeBandIntegrity 段内不重复、不越界、命名前缀合规。
func TestChatCodeBandIntegrity(t *testing.T) {
	const bandWidth = 99 // 4601..4699

	seen := make(map[int]string, len(chatBandKinds()))
	for _, kind := range chatBandKinds() {
		if kind == nil {
			t.Fatalf("chatBandKinds() 中存在 nil Kind,请检查注册表")
		}

		if kind.Code <= wantChatCodeBandBase || kind.Code > wantChatCodeBandBase+bandWidth {
			t.Errorf("%s: 码值 %d 越界,应落在 (%d, %d]",
				kind.Name, kind.Code, wantChatCodeBandBase, wantChatCodeBandBase+bandWidth)
		}

		if prev, ok := seen[kind.Code]; ok {
			t.Errorf("码值 %d 被重复使用: %s 与 %s", kind.Code, prev, kind.Name)
		}
		seen[kind.Code] = kind.Name

		switch {
		case strings.HasPrefix(kind.Name, "chat."),
			strings.HasPrefix(kind.Name, "harness."),
			strings.HasPrefix(kind.Name, "session."):
		default:
			t.Errorf("%s: 命名未落在约定前缀(chat. / harness. / session.)", kind.Name)
		}

		if kind.HTTPStatus < 0 {
			t.Errorf("%s: HTTPStatus 非法: %d", kind.Name, kind.HTTPStatus)
		}

		if strings.TrimSpace(kind.Msg) == "" {
			t.Errorf("%s: 用户文案为空", kind.Name)
		}
	}
}

// TestChatBandCoversChatKindSet 一致性:error_utility.go 里的 chatKinds(仅 chat.* 子集,
// 用于 LlmError 透传判定)必须全部包含在 chatBandKinds 里,避免两处清单分叉。
func TestChatBandCoversChatKindSet(t *testing.T) {
	inBand := make(map[*apperr.Kind]struct{}, len(chatBandKinds()))
	for _, kind := range chatBandKinds() {
		inBand[kind] = struct{}{}
	}

	for kind := range chatKinds {
		if _, ok := inBand[kind]; !ok {
			t.Errorf("%s 在 error_utility.go 的 chatKinds 中,但未登记到 chatBandKinds 清单", kind.Name)
		}
	}
}

// TestChatCodeFrozen 冻结表:已发布的对外业务码数值不可变更。
//
// 新增错误时:在下方 map 追加一行(使用 4627 起的未占用号),
// 同时更新 error_harness.go 的显式常量与本表 —— 两步缺一不可。
func TestChatCodeFrozen(t *testing.T) {
	frozen := map[string]int{
		"chat.parameter":                     4601,
		"chat.agent_not_found":               4602,
		"chat.llm":                           4603,
		"chat.canceled":                      4604,
		"chat.not_active":                    4605,
		"chat.busy":                          4606,
		"chat.server_busy":                   4607,
		"chat.tool_loop":                     4608,
		"chat.llm.quota":                     4609,
		"chat.run_timeout":                   4610,
		"chat.llm.auth":                      4611,
		"chat.llm.forbidden":                 4612,
		"chat.llm.not_found":                 4613,
		"chat.llm.invalid_request":           4614,
		"chat.llm.rate_limit":                4615,
		"chat.llm.content_filter":            4616,
		"harness.agent_file_unavailable":     4617,
		"harness.tool_execution_config":      4618,
		"harness.tool_arg_invalid":           4619,
		"harness.sandbox_executor":           4620,
		"chat.tool_loop_guard":               4621,
		"harness.tool_loop_exceeded":         4622,
		"harness.tool_execution_mis_matched": 4623,
		"harness.tool_execution_no_result":   4624,
		"harness.chat_response_too_large":    4625,
		"session.ownership":                  4626,
	}

	kinds := chatBandKinds()
	if len(frozen) != len(kinds) {
		t.Fatalf("冻结表与 chatBandKinds() 数量不一致: frozen=%d kinds=%d(新增 Kind 时两处都要改)",
			len(frozen), len(kinds))
	}

	for _, kind := range kinds {
		want, ok := frozen[kind.Name]
		if !ok {
			t.Errorf("%s: 未登记到冻结表,新码请追加到 map 并同步 error_harness.go", kind.Name)
			continue
		}
		if kind.Code != want {
			t.Errorf("%s: 已发布的业务码被改动,期望 %d,实际 %d(对外契约破坏)", kind.Name, want, kind.Code)
		}
	}

	// 反向:冻结表里的每个名字都能在注册表中反查到同一个 Kind
	for name, code := range frozen {
		got := apperr.LookupByName(name)
		if got == nil {
			t.Errorf("%s: 注册表反查失败(未注册或被改名)", name)
			continue
		}
		if got.Code != code {
			t.Errorf("%s: 注册表码值 %d 与冻结表 %d 不一致", name, got.Code, code)
		}
	}
}
