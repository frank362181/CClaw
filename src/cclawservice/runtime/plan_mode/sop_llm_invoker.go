/**
* SOP 计划里 llm/check任务在service侧实现
*
* - llm:用非流式一次性调用,把材料摘录拼进 user prompt
**/

package plan_mode

import (
	"context"
	"fmt"
	"strings"

	bizCommon "my.favorite/cclawservice/biz/common"
	"my.favorite/cclawservice/common/llmproto"
	"my.favorite/cclawservice/harness/security"
	chatCommon "my.favorite/cclawservice/runtime/common"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/logging"
)

const (
	llmInvokeMaxAttempts = 2
	llmInvokeMaxBudget   = 32768 // 保证重试时真的能拿到更大的budget预算
)

type SopLLMInvoker struct {
	turnState *chatCommon.TurnState
	transport chatCommon.ITransportClient
	content   bizCommon.ISopContentPolicy
}

var _ chatCommon.ISopLLMInvoker = (*SopLLMInvoker)(nil)

var ZeroSopLLMInvokerResponse = chatCommon.LLMTaskResponse{}

func NewSopLLMInvoker(turnState *chatCommon.TurnState, transport chatCommon.ITransportClient, content bizCommon.ISopContentPolicy) *SopLLMInvoker {
	return &SopLLMInvoker{
		turnState: turnState,
		transport: transport,
		content:   content,
	}
}

func (v *SopLLMInvoker) InvokeLLMTask(ctx context.Context, llmTaskReq chatCommon.LLMTaskRequest) (chatCommon.LLMTaskResponse, error) {
	if v.transport == nil {
		return ZeroSopLLMInvokerResponse, nil
	}

	//materials, used := npa.BuildSectionMaterialDigest(llmTaskReq.Section, llmTaskReq.Materials, llmTaskReq.Budget)
	materials, used := v.content.DigestMaterials(bizCommon.SopDigestRequest{
		SkillID:   llmTaskReq.Role, // 兼容:调用方未传SkillID时为空,不影响摘要
		Role:      llmTaskReq.Role,
		Section:   llmTaskReq.Section,
		Materials: llmTaskReq.Materials,
		Budget:    llmTaskReq.Budget,
	})
	logging.LogInfoF("plan llm material scope: task=%s section=%s budget=%d used=%d",
		llmTaskReq.TaskID, llmTaskReq.Section, llmTaskReq.Budget, used)

	user := llmTaskReq.Instruction
	if materials != pCommon.BlankString {
		user += "\n\n=== 材料摘录（共 " + fmt.Sprintf("%d", used) + " 字，超出部分已截断）===\n" + materials
	}

	providerMax := v.turnState.Provider.MaxOutput()
	if providerMax <= 0 {
		providerMax = llmInvokeMaxBudget
	}

	base := llmTaskReq.MaxTokens
	if base <= 0 {
		base = providerMax
	}
	if base <= 0 {
		base = chatCommon.DefaultLLMTaskMaxTokens
	}

	var lastErr error
	best := chatCommon.LLMTaskResponse{}
	for attempt := 0; attempt <= llmInvokeMaxAttempts; attempt++ {
		current := user
		maxTokens := base
		if attempt > 0 {
			// 关键 1：finish = length,说明预算被思考吃满：直接顶到可用的上限
			maxTokens = llmInvokeMaxBudget
			if maxTokens > providerMax {
				maxTokens = providerMax
			}
			// 关键 2：破前缀缓存 + 让生成路径不同，避免"同参必然复现"
			current += fmt.Sprintf("\n\n[重新生成 #%d：上一次输出被截断（finish=length），请直接给出完整正文，从上次中断处继续写，不要重复已输出内容]", attempt+1)
		}

		maxTokens = security.CalcTurnOutputTokens(int(v.turnState.Provider.ContextWindow()), maxTokens, llmTaskReq.System, current)
		if maxTokens <= 0 {
			return ZeroSopLLMInvokerResponse, fmt.Errorf("llm task %s: 预算不足（窗口 %d tokens），请缩短材料或拆段",
				llmTaskReq.TaskID, v.turnState.Provider.ContextWindow())
		}

		reply, err := v.transport.SimpleComplete(ctx, v.turnState.Provider.Llm, llmTaskReq.System, current, maxTokens)
		if err == nil {
			content := strings.TrimSpace(reply.Content)
			if content != pCommon.BlankString {
				// 记录"最完整的残文",供全部重试失败时兜底
				if len([]rune(content)) > len([]rune(best.Text)) {
					best = chatCommon.LLMTaskResponse{Text: content, FinishReason: reply.FinishReason}
				}

				if !needBiggerBudget(reply.FinishReason, content) {
					return chatCommon.LLMTaskResponse{Text: content, FinishReason: reply.FinishReason}, nil
				}

				lastErr = fmt.Errorf("llm task %s: 正文被截断（finish=%s, max_tokens=%d, runes=%d）",
					llmTaskReq.TaskID, reply.FinishReason, maxTokens, len([]rune(content)))
			}
		} else {
			lastErr = err
		}

		logging.LogWarnF("plan llm invoke: task=%s attempt %d/%d failed(max_tokens=%d)",
			llmTaskReq.TaskID, attempt+1, llmInvokeMaxAttempts+1, maxTokens)

		if ctx.Err() != nil {
			break
		}
	}

	if lastErr == nil || best.Text == pCommon.BlankString {
		return ZeroSopLLMInvokerResponse, lastErr
	}

	return best, lastErr
}

// // =============================== check 任务===========================
//
//	type SopLLMChecker struct {
//		turnState *chatCommon.TurnState
//	}
//
// var _ bizCommon.ISOPChecker = (*SopLLMChecker)(nil)
//
//	func NewSopLLMChecker(turnState *chatCommon.TurnState) *SopLLMChecker {
//		return &SopLLMChecker{
//			turnState: turnState,
//		}
//	}
//
//	func (c *SopLLMChecker) RunCheck(ctx context.Context, req bizCommon.CheckTaskRequest) []bizCommon.CheckTaskResponse {
//		draft := materialRaw(req.Materials["draft"], 0)
//
//		metricsText := materialText(req.Materials["extracted_metrics"], 0)
//		parsedText := materialText(req.Materials["parsed_context"], 0)
//
//		metricsRaw := materialRaw(req.Materials["extracted_metrics"], 0)
//		parsedRaw := materialRaw(req.Materials["parsed_context"], 0)
//
//		checkResponses := npa.VerifyReport(npa.VerifyRequest{
//			Checks:      req.Checks,
//			Draft:       draft,
//			MetricsText: metricsText,
//			ParsedText:  parsedText,
//			MetricsJson: metricsRaw,
//			ParsedJson:  parsedRaw,
//			Spec:        req.Spec,
//		})
//
//		out := make([]bizCommon.CheckTaskResponse, 0, len(checkResponses))
//		for _, resp := range checkResponses {
//			out = append(out, bizCommon.CheckTaskResponse{
//				Code:   resp.Code,
//				Detail: resp.Detail,
//				Fail:   resp.Fail,
//				Passed: resp.Passed,
//			})
//		}
//
//		return out
//	}
func needBiggerBudget(finish, content string) bool {
	if !strings.EqualFold(finish, llmproto.FinishReasonLength) {
		return false
	}

	// 空正文必然要重试；有正文但缺句末标点，同样视为被截断
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return true
	}

	last := []rune(trimmed)
	switch string(last[len(last)-1]) {
	case "。", "！", "？", "；", "…", "”", "）", ")", "|", "`":
		// 结尾完整：不再重试（已经是 length 但恰好收尾，重试收益低）
		return false
	}

	return true
}

//
//// 取单个产物的正文:text 直接用 context；file读取文件(JSON 递归抽取 content/text)
//func materialText(artifact bizCommon.Artifact, limit int) string {
//	raw := strings.TrimSpace(artifact.Context)
//	if raw == pCommon.BlankString && artifact.AbsolutePath != pCommon.BlankString {
//		data, err := os.ReadFile(artifact.AbsolutePath)
//		if err == nil {
//			if strings.EqualFold(filepath.Ext(artifact.AbsolutePath), ".json") {
//				raw = pCommon.FlattenJSONEx(data)
//			} else {
//				raw = string(data)
//			}
//		}
//	}
//
//	if limit <= 0 || limit > defaultSopCheckCorpusCapacity {
//		limit = defaultSopCheckCorpusCapacity
//	}
//
//	if len([]rune(raw)) > limit {
//		raw = pCommon.TruncateRunes(raw, limit, common.TruncatedMarker)
//	}
//
//	return raw
//}
//
//func materialRaw(artifact bizCommon.Artifact, limit int) string {
//	raw := strings.TrimSpace(artifact.Context)
//	if artifact.AbsolutePath != pCommon.BlankString {
//		if data, err := os.ReadFile(artifact.AbsolutePath); err == nil {
//			raw = string(data)
//		}
//	}
//	if limit > 0 && len([]rune(raw)) > limit {
//		raw = pCommon.TruncateRunes(raw, limit, common.TruncatedMarker)
//	}
//
//	return raw
//}

type NopLLMInvoker struct{}

func (NopLLMInvoker) InvokeLLMTask(context.Context, chatCommon.LLMTaskRequest) (chatCommon.LLMTaskResponse, error) {
	return chatCommon.LLMTaskResponse{}, fmt.Errorf("技能未注册 LLM 执行器(ISopLLMInvoker),本步骤无法执行")
}

var _ chatCommon.ISopLLMInvoker = NopLLMInvoker{}
