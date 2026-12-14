/**
* 意图识别的三个内置工具
*
* 设计原因:
* - 协商阶段只允许只读操作,不能把执行业务的工具暴露给LLM
* - 只读探测需要稳定、0副作用、0启动成本,Go实现较为合适
* - 路径策略与ToolConfigRules同源
**/

package plan_mode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	bizCommon "my.favorite/cclawservice/biz/common"
	cCommon "my.favorite/cclawservice/common"
	"my.favorite/cclawservice/common/llmproto"
	"my.favorite/cclawservice/harness/observatory"
	"my.favorite/cclawservice/harness/security"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/common/hash"
	"my.favorite/platformutility/logging"
)

const (
	IntentionToolStart = "intention_start" // 表态并提交参数
)

// ProbeExecution 探测执行结果
type ProbeExecution struct {
	Body    string
	Outcome observatory.ProbeOutcome
	Rule    string
}

// GetNegotiationTools 返回内置的协商执行工具schema
func GetNegotiationTools(skillId string, spec bizCommon.INegotiationSpec, extraTools []llmproto.Tool, last bool) ([]llmproto.Tool, string) {
	if last {
		// 表示最后一轮终止的工具.
		// 有些LLM Provider 不支持 ToolChoiceRequire模式
		return []llmproto.Tool{getIntentionStartToolSchema(skillId, spec)}, llmproto.ToolChoiceAuto
	}

	tools := make([]llmproto.Tool, 0, len(extraTools)+1)

	// 将重复的过滤掉
	for _, tool := range extraTools {
		name := strings.ToLower(strings.TrimSpace(tool.Function.Name))
		if name == pCommon.BlankString || name == IntentionToolStart {
			continue // 终止工具语义不允许被技能声明覆盖
		}

		tool.Function.Name = name
		tools = append(tools, tool)
	}

	tools = append(tools, getIntentionStartToolSchema(skillId, spec))
	return tools, llmproto.ToolChoiceAuto
}

// ExecProbe 执行内置的协商工具
func ExecProbe(ctx context.Context, negID string, req NegotiationRequest, call llmproto.ToolCall) ProbeExecution {
	toolName := strings.ToLower(strings.TrimSpace(call.Function.Name))

	if IsIntentionStart(toolName) {
		return ProbeExecution{Body: `{"error":"intention_start must not be dispatched"}`}
	}

	if ctx == nil || ctx.Err() != nil {
		reason := "context is nil"
		if ctx != nil {
			reason = ctx.Err().Error()
		}

		logging.LogWarnF("plan probe: skipped, tool=%s, reason=%s", toolName, reason)
		return ProbeExecution{Body: `{"error":"probe skipped: ` + reason + `"}`}
	}

	if req.SystemToolInvoker == nil {
		return ProbeExecution{Body: `{"error":"tool execution channel unavailable"}`}
	}

	start := pCommon.GetDatetimeUtilityInstance().GetNow()
	ctx = observatory.WithStage(ctx, observatory.StageNegotiation)
	body, err := req.SystemToolInvoker.InvokeRaw(ctx, negID, req.SessionID, toolName, call.Function.Arguments)
	elapsed := pCommon.MilliDiff(start)

	outcome := observatory.ProbeOutcomeOK
	rule := pCommon.BlankString
	outHead := body
	payload := body // 回灌给模型的内容;失败时必须替换成可纠正的错误payload
	advice := security.GenerateEmptyDenialAdvice()
	if err != nil {
		outcome = observatory.ProbeOutcomeError
		outHead = err.Error()

		if deniedErr, ok := errors.AsType[*security.DeniedError](err); ok {
			outcome = observatory.ProbeOutcomeDenied
			rule = deniedErr.Rule // 例:read-outside-root
			advice = deniedErr.Advice
		}
		payload = probeErrorPayload(rule, err.Error(), req.SystemToolExtraFacts, advice)
	} else if strings.Contains(outHead, `"error"`) {
		outcome = observatory.ProbeOutcomeError
		rule = "tool_error_payload"
		payload = probeErrorPayload(rule, outHead, req.SystemToolExtraFacts, advice)
	}

	observatory.OnProbe(observatory.ProbeEvent{
		ComCode:    observatory.ComCodeFrom(ctx),
		NegID:      negID,
		SessionID:  req.SessionID,
		TurnID:     req.TurnID,
		Attempt:    req.Attempt,
		Round:      req.Round,
		MaxRounds:  req.MaxRounds,
		Seq:        req.Seq,
		Tool:       toolName,
		ArgsDigest: hash.Sha256Ex(call.Function.Arguments),
		ArgsBytes:  len(call.Function.Arguments),
		Outcome:    outcome,
		ElapsedMs:  elapsed,
		OutBytes:   len(body),
		OutDigest:  hash.Sha256Ex(outHead),
		OutHead:    outHead,
		Rule:       rule,
	})

	logging.LogInfoF("plan probe: turn=%s tool=%s args=%s elapsed=%d ms ok=%v out=%s",
		req.TurnID, toolName,
		observatory.MaskLog(pCommon.TruncateRunes(call.Function.Arguments, 200, cCommon.TruncatedMarker)),
		pCommon.MilliDiff(start), err == nil,
		observatory.MaskLog(pCommon.TruncateRunes(body, 300, cCommon.TruncatedMarker)))

	return ProbeExecution{Body: payload, Rule: rule, Outcome: outcome}
}

func getIntentionStartToolSchema(skillId string, spec bizCommon.INegotiationSpec) llmproto.Tool {
	properties := map[string]any{
		"decision": map[string]any{
			"type":        "string",
			"enum":        []string{"proceed", "need_more_info", "not_applicable"},
			"description": "proceed=执行流程;need_more_info=信息不足需要追问用户;not_applicable=用户只是在询问用法,不需要执行流程",
		},
		"reason": map[string]any{
			"type":        "string",
			"description": "为什么这么判断,一句话。必填。",
		},
		"missing": map[string]any{
			"type":        "string",
			"items":       map[string]any{"type": "string"},
			"description": "decision=need_more_info 时必填:缺哪些信息",
		},
		"targets": map[string]any{
			"type":        "array",
			"description": "用户一次点名多个目标时必填:逐条给出每个目标的探测结果;只有一个目标时可省略",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string", "description": "目标名(债务人姓名等)"},
					"project_dir": map[string]any{"type": "string", "description": "命中的材料目录绝对路径;未找到留空"},
					"found":       map[string]any{"type": "boolean", "description": "是否找到该目标的材料"},
					"reason":      map[string]any{"type": "string", "description": "未找到/未执行的原因"},
				},
				"required": []string{"name", "found"},
			},
		},
	}

	if params, required := negotiateParams(spec); params != nil {
		specObject := map[string]any{
			"type":       "object",
			"properties": params,
		}

		if len(required) > 0 {
			specObject["required"] = required
		}

		properties["spec"] = specObject
	}
	return llmproto.Tool{
		Type: "function",
		Function: llmproto.ToolFunction{
			Name: IntentionToolStart,
			Description: fmt.Sprintf("表态工具:说明是否执行 %s 的 SOP 流程,并在执行时给出参数。"+
				"不要用普通文本回答,必须调用本工具。", skillId),
			Parameters: map[string]any{
				"type":       "object",
				"properties": properties,
				"required":   []string{"decision", "reason"},
			},
		},
	}
}

func probeErrorPayload(rule, message string, extraFact map[string]string, advice security.DenialAdvice) string {
	payload := map[string]any{
		"error": message,
		"rule":  rule,
	}

	if !advice.Empty() {
		// 同一口径:允许的根/建议路径/下一步,直接来自 security,避免两处各写一份
		payload["hint"] = advice.Hint
		payload["next"] = advice.Next
		if len(advice.AllowedRoots) > 0 {
			payload["allowed_roots"] = advice.AllowedRoots
		}
		if advice.SuggestPath != pCommon.BlankString {
			payload["suggest_path"] = advice.SuggestPath
		}

		if encoded, encodeErr := pCommon.MarshalJson(payload); encodeErr == nil {
			return encoded
		}
	}

	materialsRoot := strings.TrimSpace(extraFact["materials_root"])
	switch rule {
	case security.DenialRuleReadOutsideRoot, security.DenialRuleInvalidPath, security.DenialRuleWriteOutsideRoot,
		security.DenialRuleNoWriteRoot:
		payload["hint"] = "path必须位于materials_root之内"
		if materialsRoot != pCommon.BlankString {
			payload["materials_root"] = materialsRoot

		}
		payload["next"] = "用glob的path=materials_root(或其子目录)重新探测一次"
	case security.DenialRuleDenyPath:
		payload["hint"] = "该路径命中禁止访问的根,不要重试统一路径"
		payload["next"] = "换一个允许的目录;若无可探测目录,直接用 " + IntentionToolStart + " 并decision=need_more_info"
	default:
		payload["next"] = "不要反复换参数试探;必要时调用 " + IntentionToolStart + " 并decision=need_more_info"
	}

	encoded, encodeErr := pCommon.MarshalJson(payload)
	if encodeErr != nil {
		return `{"error":"probe failed"}`
	}

	return encoded
}

// ================================ parse intention tool arguments==============================

type negotiationStartArgument struct {
	Decision string              `json:"decision"`
	Reason   string              `json:"reason"`
	Missing  []string            `json:"missing"`
	Targets  []NegotiationTarget `json:"targets"` // 协商结果目标,多目标时必填
	Spec     json.RawMessage     `json:"spec"`    // 业务参数,保持原样
}

// ParseNegotiationStartArg 对intentionNegotiation 的参数进行解析,形成NegotiationResult,校验在biz层进行
func ParseNegotiationStartArg(raw string, spec bizCommon.INegotiationSpec) (NegotiationResponse, error) {
	var args negotiationStartArgument
	if err := pCommon.UnmarshalJson(raw, &args); err != nil {
		return NegotiationResponse{}, fmt.Errorf("negotiation: invalid argument: %w", err)
	}

	decision := NegotiationDecision(strings.TrimSpace(args.Decision))
	if !decision.Valid() {
		return NegotiationResponse{}, fmt.Errorf("negotiation: unknown decision: %s", args.Decision)
	}

	missing := make([]string, 0, len(args.Missing))
	for _, m := range args.Missing {
		if trimmed := strings.TrimSpace(m); trimmed != pCommon.BlankString {
			missing = append(missing, m)
		}
	}

	// 归一化:found=true 却没给目录 -> 视为未命中,避免脏目标流进计划
	targets := make([]NegotiationTarget, 0, len(args.Targets))
	for _, t := range args.Targets {
		name := strings.TrimSpace(t.Name)
		if name == pCommon.BlankString {
			continue
		}

		target := NegotiationTarget{
			Name:       name,
			ProjectDir: strings.TrimSpace(t.ProjectDir),
			Found:      t.Found,
			Reason:     t.Reason,
		}

		if target.Found && target.ProjectDir == pCommon.BlankString {
			target.Found = false
			if target.Reason == pCommon.BlankString {
				target.Reason = "未给出材料目录"
			}
		}
		targets = append(targets, target)
	}

	decoded, err := decodeNegotiationParams(spec, args.Spec)
	if err != nil {
		return NegotiationResponse{}, err
	}
	return NegotiationResponse{
		Decision: decision,
		Reason:   strings.TrimSpace(args.Reason),
		Missing:  missing,
		Targets:  targets,
		Arg:      decoded,
	}, nil
}

//// ================================fs_list/fs_stat ====================================
//type fsDirEntry struct {
//	Name string `json:"name"`
//	Size int64  `json:"size"`
//	Type string `json:"type"`
//}
//
//type dirListResult struct {
//	Path      string         `json:"path"`
//	Exists    bool           `json:"exists"`
//	IsDir     bool           `json:"isDir"`
//	FileCount int            `json:"fileCount"`
//	DirCount  int            `json:"dirCount"`
//	ExtCount  map[string]int `json:"extCount"`
//	Entries   []fsDirEntry   `json:"entries"`
//	Truncated bool           `json:"truncated"`
//	Hint      string         `json:"hint"`
//}
//
//type dirStatResult struct {
//	Path   string `json:"path"`
//	Exists bool   `json:"exists"`
//	IsDir  bool   `json:"isDir"`
//	Size   int64  `json:"size"`
//}
//
//// 对intentionNegotiation的工具进行解析
//func executeFsList(argsRaw, workRoot string, rules toolexecutor.ToolConfigRules) (string, error) {
//	var tempArg struct {
//		Path      string `json:"path"`
//		Recursive bool   `json:"recursive"`
//	}
//
//	if err := pCommon.UnmarshalJson(argsRaw, &tempArg); err != nil {
//		return pCommon.BlankString, fmt.Errorf("negotiation: invalid argument while fs list,error: %w", err)
//	}
//
//	resolved, err := rules.CheckReadPath(tempArg.Path, workRoot)
//	if err != nil {
//		return pCommon.BlankString, err
//	}
//
//	result := dirListResult{Path: resolved, ExtCount: make(map[string]int, 8), Entries: make([]fsDirEntry, 0, 16)}
//	items, readErr := os.ReadDir(resolved)
//	if readErr != nil {
//		// 目录不存在时不能报错:模型需要知道"路径不存在",再决定追问还是换路径
//		result.Hint = readErr.Error()
//		return pCommon.MarshalJson(result)
//	}
//	if info, statErr := os.Stat(resolved); statErr == nil {
//		result.Exists, result.IsDir = true, info.IsDir()
//	}
//
//	for _, item := range items {
//		if item.IsDir() {
//			result.DirCount++
//			if len(result.Entries) < maxListEntries {
//				result.Entries = append(result.Entries, fsDirEntry{Name: item.Name() + "/", Type: "dir"})
//			}
//			continue
//		}
//
//		info, infoErr := item.Info()
//		if infoErr != nil {
//			continue
//		}
//
//		result.FileCount++
//		if ext := strings.ToLower(filepath.Ext(item.Name())); ext != pCommon.BlankString {
//			result.ExtCount[ext]++
//		}
//		if len(result.Entries) < maxListEntries {
//			result.Entries = append(result.Entries, fsDirEntry{Name: item.Name(), Size: info.Size(), Type: "file"})
//		} else {
//			result.Truncated = true
//		}
//	}
//
//	if tempArg.Recursive {
//		// 递归探测
//		for _, item := range items {
//			if !item.IsDir() || len(result.Entries) >= maxListEntries {
//				continue
//			}
//
//			subEntries, subErr := os.ReadDir(filepath.Join(resolved, item.Name()))
//			if subErr != nil {
//				continue
//			}
//
//			for _, subEntry := range subEntries {
//				if len(result.Entries) >= maxListEntries {
//					result.Truncated = true
//					break
//				}
//
//				entryName := item.Name() + "/" + subEntry.Name()
//				// 子目录必须独立判断
//				if subEntry.IsDir() {
//					result.DirCount++
//					result.Entries = append(result.Entries, fsDirEntry{Name: entryName + "/", Type: "dir"})
//					continue
//				}
//
//				result.FileCount++ // 递归也要统计,与extCount 保持同一口径
//				if ext := strings.ToLower(filepath.Ext(subEntry.Name())); ext != pCommon.BlankString {
//					result.ExtCount[ext]++
//				}
//				result.Entries = append(result.Entries, fsDirEntry{Name: entryName, Type: "file"})
//			}
//		}
//	}
//
//	if len(result.ExtCount) == 0 {
//		result.Hint = "目录内没有发现任何带扩展名的文件"
//	}
//
//	return pCommon.MarshalJson(result)
//}
//
//func executeFsStat(argsRaw, workRoot string, rules toolexecutor.ToolConfigRules) (string, error) {
//	var tempArg struct {
//		Path string `json:"path"`
//	}
//	if err := pCommon.UnmarshalJson(argsRaw, &tempArg); err != nil {
//		return pCommon.BlankString, fmt.Errorf("negotiation: invalid argument while fs state,error: %w", err)
//	}
//
//	resolved, err := rules.CheckReadPath(tempArg.Path, workRoot)
//	if err != nil {
//		return pCommon.BlankString, err
//	}
//
//	result := dirStatResult{
//		Path: resolved,
//	}
//	info, statErr := os.Stat(resolved)
//	if statErr == nil {
//		result.Exists, result.IsDir, result.Size = true, info.IsDir(), info.Size()
//	}
//
//	return pCommon.MarshalJson(result)
//}
