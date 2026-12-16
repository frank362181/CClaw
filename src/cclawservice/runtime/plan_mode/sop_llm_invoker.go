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
	"sync"
	"time"

	bizCommon "my.favorite/cclawservice/biz/common"
	"my.favorite/cclawservice/common/llmproto"
	"my.favorite/cclawservice/harness/security"
	chatCommon "my.favorite/cclawservice/runtime/common"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/common/hash"
	"my.favorite/platformutility/logging"
)

const (
	llmInvokeMaxAttempts = 2
	llmInvokeMaxBudget   = 32768 // 保证重试时真的能拿到更大的budget预算

	llmPrevWarmMaxTokens = 16 // 预热请求只需要把公共前缀 prefill 塞进上游缓存,输出给极少 token 即可

	llmPreWarmMinRunes = 2000 // 公共前缀太短预热没意义(命中收益 < 一次 RTT)

	// prompt cache预热的超时时长:足够完成一次 prefill,又不会长时间占用同波次其他任务
	llmPreWarmTimeout = 20 * time.Second
)

type SopLLMInvoker struct {
	turnState *chatCommon.TurnState
	transport chatCommon.ITransportClient
	content   bizCommon.ISopContentPolicy

	// 同一轮里按(system,公共前缀)去重预热,避免并发任务重复发送预热请求
	preWarmMu   sync.Mutex
	preWarmSeen map[string]chan struct{}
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

	contentPolicy := bizCommon.GetContentPolicy(v.content)
	digest := contentPolicy.DigestMaterialsSplit(bizCommon.SopDigestRequest{
		SkillID:   llmTaskReq.Role, // 兼容:调用方未传SkillID时为空,不影响摘要
		Role:      llmTaskReq.Role,
		Section:   llmTaskReq.Section,
		Materials: llmTaskReq.Materials,
		Budget:    llmTaskReq.Budget,
	})
	logging.LogInfoF("plan llm material scope: task=%s section=%s budget=%d used=%d",
		llmTaskReq.TaskID, llmTaskReq.Section, llmTaskReq.Budget, digest.Used())

	providerMax := v.turnState.Provider.MaxOutput()
	if providerMax <= 0 {
		providerMax = llmInvokeMaxBudget
	}

	base := llmTaskReq.MaxTokens
	if base <= 0 {
		base = providerMax
	}

	systemPrompt := v.resolveSystemPrompt(llmTaskReq.RolePrompt)
	commonPromptPrefix := chatCommon.BuildLLMTaskCommon(llmTaskReq.CommonInstruction, digest)
	userPrompt := chatCommon.BuildLLMTaskUserPrompt(llmTaskReq.CommonInstruction, llmTaskReq.Instruction, digest)

	// 同一波次的多个任务共用一段公共前缀:先由第一个任务发送一次预热请求把前缀落盘
	// 其余任务等待预热完成后再发,避免并发首波整波 cached=0
	v.preWarmCommonPrompt(ctx, systemPrompt, commonPromptPrefix, strings.TrimSpace(digest.Common) != pCommon.BlankString, llmTaskReq.TaskID)

	var lastErr error
	best := chatCommon.LLMTaskResponse{}
	for attempt := 0; attempt <= llmInvokeMaxAttempts; attempt++ {
		current := userPrompt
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

		maxTokens = security.CalcTurnOutputTokens(int(v.turnState.Provider.ContextWindow()), maxTokens, systemPrompt, current)
		if maxTokens <= 0 {
			return ZeroSopLLMInvokerResponse, fmt.Errorf("llm task %s: 预算不足（窗口 %d tokens），请缩短材料或拆段",
				llmTaskReq.TaskID, v.turnState.Provider.ContextWindow())
		}

		reply, err := v.transport.SimpleComplete(ctx, v.turnState.Provider.Llm, systemPrompt, current, maxTokens)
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

// 复用当前agent的system prompt,并将静态的角色后缀拼在其后
func (v *SopLLMInvoker) resolveSystemPrompt(rolePrompt string) string {
	rolePrompt = strings.TrimSpace(rolePrompt)
	base := pCommon.BlankString
	if v.turnState != nil {
		base = strings.TrimSpace(v.turnState.SystemPrompt.Prompt)
	}

	if base == pCommon.BlankString {
		return rolePrompt
	}

	if rolePrompt == pCommon.BlankString {
		return base
	}

	return base + "\n\n" + rolePrompt
}

// 在上游缓存里预热"公共前缀"
// 预热只是优化项:失败只记日志,不影响任务本身的执行
func (v *SopLLMInvoker) preWarmCommonPrompt(ctx context.Context, systemPrompt, commonPrefix string, hasCommonMaterial bool, taskId string) {
	if !hasCommonMaterial || len([]rune(commonPrefix)) < llmPreWarmMinRunes {
		return
	}

	key := preWarmKey(systemPrompt, commonPrefix)
	v.preWarmMu.Lock()
	if v.preWarmSeen == nil {
		v.preWarmSeen = make(map[string]chan struct{})
	}

	if task, ok := v.preWarmSeen[key]; ok {
		v.preWarmMu.Unlock()

		select {
		case <-task:
		case <-ctx.Done():
		}
		return
	}
	task := make(chan struct{})
	v.preWarmSeen[key] = task
	v.preWarmMu.Unlock()

	defer func() {
		if r := recover(); r != nil {
			logging.LogWarnF("plan llm preWarm panic: task=%s panic=%v", taskId, r)
		}
		close(task) // 任何路径都必须唤醒等待者
	}()

	warmCtx, cancel := context.WithTimeout(ctx, llmPreWarmTimeout)
	defer cancel()

	start := pCommon.GetDatetimeUtilityInstance().GetNow()
	_, err := v.transport.Complete(warmCtx, chatCommon.Provider{Llm: v.turnState.Provider.Llm}, llmproto.LlmRequest{
		Messages:        chatCommon.BuildSimpleChatMessage(systemPrompt, commonPrefix),
		MaxTokens:       llmPrevWarmMaxTokens,
		DisableThinking: true,
	})
	if err != nil {
		logging.LogWarnF("plan llm cache prewarm failed: task=%s prefix_runes=%d elapsed=%dms error=%s",
			taskId, len([]rune(commonPrefix)), time.Since(start).Milliseconds(), err.Error())
		return
	}

	logging.LogInfoF("plan llm cache prewarm ok: task=%s prefix_runes=%d elapsed=%dms",
		taskId, len([]rune(commonPrefix)), time.Since(start).Milliseconds())
}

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

func preWarmKey(systemPrompt, commonPrefix string) string {
	tempStr := fmt.Sprintf("%s%s%s", systemPrompt, "\x00", commonPrefix)

	temp, _ := hash.SHA256(tempStr)
	return temp
}

type NopLLMInvoker struct{}

func (NopLLMInvoker) InvokeLLMTask(context.Context, chatCommon.LLMTaskRequest) (chatCommon.LLMTaskResponse, error) {
	return chatCommon.LLMTaskResponse{}, fmt.Errorf("技能未注册 LLM 执行器(ISopLLMInvoker),本步骤无法执行")
}

var _ chatCommon.ISopLLMInvoker = NopLLMInvoker{}
