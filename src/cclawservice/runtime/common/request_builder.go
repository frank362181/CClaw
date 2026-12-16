/*
* 定义构建http request函数
**/

package common

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	bizCommon "my.favorite/cclawservice/biz/common"
	"my.favorite/cclawservice/common/llmproto"
	"my.favorite/cclawservice/harness/security"
	"my.favorite/cclawservice/model/dataobject"
	"my.favorite/cclawservice/runtime/cost"
	pCommon "my.favorite/platformutility/common"
)

const (
	LlmProviderEndpoint = "/chat/completions" // LLM API 请求时的访问端点URL
)

// BuildChatCompletionRequestWithToolChoice 将 chat 的请求翻译成协议请求
// 职责边界:消息序列的 **内容** 由 chat/装配器决定,该函数只补 “协议必需品”
func BuildChatCompletionRequestWithToolChoice(p Provider, req llmproto.LlmRequest, stream bool) llmproto.ChatCompletionRequest {
	r := llmproto.ChatCompletionRequest{
		Model:      p.Llm.GetModelName(),
		Messages:   req.Messages,
		Stream:     stream,
		Tools:      req.Tools,
		ToolChoice: strings.TrimSpace(req.ToolChoice),
	}

	// 非流式请求按provider配置发送 enable_thinking;流式保持nil(不关闭thinking)
	if !stream {
		r.EnableThinking = new(p.Llm.ThkNonStreaming)
	}

	// 例外:强制调用(tool_choice=required)与 thinking 互斥,必须显式关闭思考(流式也一样)
	// 这是唯一的think-off落脚点
	if r.ToolChoice == llmproto.ToolChoiceRequired {
		r.EnableThinking = new(false)
	}
	// 显式要求关闭思考
	if req.DisableThinking {
		r.EnableThinking = new(false)
	}

	mt := security.DynamicMaxTokens(p.Llm, req.Messages)
	if mt == 0 {
		r.MaxTokens = nil // 应用LLM厂家默认
	} else {
		r.MaxTokens = &mt
	}

	// 调用方显式指定时覆盖(维护调用/路由分类需要固定预算)
	// 不能让随历史体积漂移 1 个token
	if req.MaxTokens > 0 {
		r.MaxTokens = new(req.MaxTokens)
	}

	// 流式 Usage按provider能力开启
	if stream && p.Llm.UsageInStreaming {
		r.StreamOptions = &llmproto.StreamOptions{IncludeUsage: true}
	}
	return r
}

func BuildChatCompletionRequestWithString(llm dataobject.TLlm, messages []llmproto.ChatMessage, maxTokens int, stream bool) llmproto.ChatCompletionRequest {
	req := llmproto.ChatCompletionRequest{
		Model:     llm.GetModelName(),
		Messages:  messages,
		Stream:    stream,
		MaxTokens: nil,
	}

	if maxTokens > 0 {
		req.MaxTokens = &(maxTokens)
	}

	// 仅非流失请求按 llm配置发送 enable_thinking(非流式模式下)
	// 流式请求保持 nil:thinking 由流式默认开启并经reasoning_content返回,不在此关闭
	if !stream {
		req.EnableThinking = &(llm.ThkNonStreaming)
	}

	return req
}

func BuildHttpRequest(ctx context.Context, p Provider, req llmproto.ChatCompletionRequest) (*http.Request, error) {
	if strings.TrimSpace(req.Model) == pCommon.BlankString {
		return nil, fmt.Errorf("blank model")
	}

	if len(req.Messages) == 0 {
		return nil, fmt.Errorf("no messages")
	}

	baseUrl := strings.TrimSpace(p.Llm.BaseUrl)
	if baseUrl == pCommon.BlankString {
		return nil, fmt.Errorf("blank url")
	}

	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	endpoint := strings.TrimRight(baseUrl, "/") + LlmProviderEndpoint
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	httpReq.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(p.Llm.ApiKey); key != pCommon.BlankString {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}

	return httpReq, nil
}

// BuildLLMTaskRequest 组装一次 llm 任务的请求
func BuildLLMTaskRequest(req PlanRequest, planTask PlanTask, repo *ArtifactMgr, content bizCommon.ISopContentPolicy) LLMTaskRequest {
	content = bizCommon.GetContentPolicy(content)

	materials := make(map[string]bizCommon.Artifact, len(planTask.Needs))
	for _, need := range planTask.Needs {
		if a, ok := repo.Get(need); ok {
			materials[need] = a
		}
	}

	budget := planTask.Contract.MaxChars
	if budget <= 0 {
		budget = DefaultLLMTaskBudget
	}

	taskInstructionReq := bizCommon.SopTaskInstructionRequest{
		SkillID:      req.PlanMem.SkillID,
		TaskID:       planTask.ID,
		Role:         planTask.Action,
		Section:      planTask.Section,
		Action:       planTask.Action,
		Produces:     planTask.Produces,
		Needs:        planTask.Needs,
		Policy:       planTask.Policy,
		Cite:         planTask.Contract.Cite,
		ForbidInvent: planTask.Contract.ForbidInvent,
		MaxChars:     planTask.Contract.MaxChars,
	}
	commonInstruction := content.CommonInstruction(taskInstructionReq)
	taskInstruction := content.TaskInstruction(taskInstructionReq)

	// 章节预算输出的token
	maxTokens := cost.ResolveLLMTaskMaxTokens(planTask.Contract.MaxTokens, planTask.Section, content) //planTask.Contract.MaxTokens
	return LLMTaskRequest{
		TurnID:            req.TurnID,
		SessionID:         req.SessionID,
		NegID:             req.PlanMem.NegID,
		TaskID:            planTask.ID,
		Role:              planTask.Action,
		Section:           planTask.Section,
		Policy:            planTask.Policy,
		Cite:              planTask.Contract.Cite,
		ForbidInvent:      planTask.Contract.ForbidInvent,
		RolePrompt:        content.RolePrompt(planTask.Action),
		CommonInstruction: commonInstruction,
		Instruction:       taskInstruction,
		Materials:         materials,
		Budget:            budget,
		MaxTokens:         maxTokens,
	}
}

// ============================ llm 任务 user prompt 组装 ============================
//
// 【前缀缓存契约】user 消息必须"静态在前、动态在后"：
//  1. 公共写作要求     —— 同波次各任务逐字节一致
//  2. 公共材料摘录     —— 结构化摘要 + 锚点材料，同波次各任务逐字节一致
//  3. 本次任务专属指令 —— 章节名/产物名/依赖产物
//  4. 本次任务专属材料 —— 章节专属产物 + 按章节关键词补选的材料
//  5. 统计信息         —— 各任务字数不同，只能放最末尾
//
// 前缀中一旦出现随任务变化的字段（章节名、字数等），从该字节起之后的内容都会
// 命中不了上游前缀缓存。
const (
	llmTaskCommonMaterialHeader  = "\n\n=== 材料摘录 ===\n"
	llmTaskSectionDivider        = "\n\n=== 本次任务 ===\n"
	llmTaskSectionMaterialHeader = "\n\n=== 补充材料 ===\n"
)

// BuildLLMTaskCommon 组装 user prompt的公共部分
func BuildLLMTaskCommon(commonInstruction string, digest bizCommon.SopMaterialDigest) string {
	var sb strings.Builder
	writeLLMTaskPromptBlock(&sb, pCommon.BlankString, commonInstruction)
	writeLLMTaskPromptBlock(&sb, llmTaskCommonMaterialHeader, digest.Common)

	return sb.String()
}

func BuildLLMTaskUserPrompt(commonInstruction, taskInstruction string, digest bizCommon.SopMaterialDigest) string {
	var sb strings.Builder

	writeLLMTaskPromptBlock(&sb, pCommon.BlankString, commonInstruction)
	writeLLMTaskPromptBlock(&sb, llmTaskCommonMaterialHeader, digest.Common)
	writeLLMTaskPromptBlock(&sb, llmTaskSectionDivider, taskInstruction)
	writeLLMTaskPromptBlock(&sb, llmTaskSectionMaterialHeader, digest.Section)

	if used := digest.Used(); used > 0 &&
		(strings.TrimSpace(digest.Common) != pCommon.BlankString || strings.TrimSpace(digest.Section) != pCommon.BlankString) {
		// 字数统计逐任务不同:只能放在末尾
		sb.WriteString("\n\n（材料摘录合计 " + fmt.Sprintf("%d", used) + " 字，超出部分已截断）")
	}

	return sb.String()
}

// =============================== private functions & methods =============================

// 按固定格式追加一个 prompt块(空内容整体跳过)
func writeLLMTaskPromptBlock(sb *strings.Builder, sep, body string) {
	body = strings.TrimRight(strings.TrimSpace(body), "\n")
	if body == pCommon.BlankString {
		return
	}

	if sep != pCommon.BlankString {
		sb.WriteString(sep)
	}

	sb.WriteString(body)
}
