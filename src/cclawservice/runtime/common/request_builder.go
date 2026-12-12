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
	"my.favorite/cclawservice/biz/npa"
	"my.favorite/cclawservice/common/llmproto"
	"my.favorite/cclawservice/harness/security"
	"my.favorite/cclawservice/model/dataobject"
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

func BuildLLMTaskRequest(req PlanRequest, planTask PlanTask, repo *ArtifactMgr) LLMTaskRequest {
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

	var sb strings.Builder
	sb.WriteString("本次任务：")
	if planTask.Section != pCommon.BlankString {
		sb.WriteString("撰写报告章节「" + npa.GetSectionTitle(planTask.Section) + "」")
	} else {
		sb.WriteString("执行 " + planTask.Action + " 任务")
	}
	sb.WriteString("\n")
	if planTask.Produces != pCommon.BlankString {
		sb.WriteString("产物名：" + planTask.Produces + "\n")
	}
	if len(planTask.Needs) > 0 {
		sb.WriteString("依赖产物：" + strings.Join(planTask.Needs, "、") + "\n")
	}
	sb.WriteString("\n要求：\n")
	sb.WriteString("1. **不要输出任何章节标题**（`#`/`##` 开头的一级、二级标题由系统统一添加），直接从「### （一）…」等正文小节开始。\n")
	if strings.EqualFold(planTask.Contract.Cite, "required") {
		sb.WriteString("2. 每个数字/结论后面必须标注来源，格式：[来源:文件名 p页码]；" +
			"材料摘录中的 [pN] 即为页码，引用时必须换成写具体数字（如 p3），不得写「页码待补充」。\n")
	} else {
		sb.WriteString("2. 关键结论尽量标注来源。\n")
	}
	if planTask.Contract.ForbidInvent {
		sb.WriteString("3. 材料中查不到的字段必须写「未见」或「待补充」，严禁编造。\n")
	}
	sb.WriteString("4. 与本章无关的材料片段不要引用。\n")

	// 同一标的在"网络询价/评估价/拍卖起拍价/成交价"中常出现多个数字：
	// 必须写明口径与取值理由，否则不同章节会各取一个价，读者无法判断谁对。
	sb.WriteString("5. 同一标的出现多个价格时，必须注明口径（网络询价/评估价/起拍价/成交价）、对应文书与页码，并说明本章取值理由。\n")
	// 金额统一千分位，便于人工核对（本轮六节写成 1171449，其它节写成 1,171,449）
	sb.WriteString("6. 金额一律使用千分位（如 1,171,449 元），百分比保留一位小数。\n")

	// 章节预算输出的token
	maxTokens := planTask.Contract.MaxTokens
	if maxTokens <= 0 {
		maxTokens = npa.GetSectionOutputBudgetTokens(planTask.Section)
	}
	if maxTokens <= DefaultLLMTaskMaxTokens {
		maxTokens = DefaultLLMTaskMaxTokens
	}
	return LLMTaskRequest{
		TurnID:       req.TurnID,
		SessionID:    req.SessionID,
		NegID:        req.PlanMem.NegID,
		TaskID:       planTask.ID,
		Role:         planTask.Action,
		Section:      planTask.Section,
		Policy:       planTask.Policy,
		Cite:         planTask.Contract.Cite,
		ForbidInvent: planTask.Contract.ForbidInvent,
		System:       npa.GetNPARoleStringPrompt(planTask.Action),
		Instruction:  sb.String(),
		Materials:    materials,
		Budget:       budget,
		MaxTokens:    maxTokens,
	}
}
