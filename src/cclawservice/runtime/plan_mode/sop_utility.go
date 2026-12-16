/**
* 编排层所需的工具函数
**/

package plan_mode

import (
	"fmt"
	"strings"

	bizCommon "my.favorite/cclawservice/biz/common"
	cCommon "my.favorite/cclawservice/common"
	"my.favorite/cclawservice/common/llmproto"
	chatCommon "my.favorite/cclawservice/runtime/common"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/common/hash"
)

// plan_json的初始版本,变更时 + 1
const planSnapshotVersion = 1

type planWriteFormat struct {
	Version int `json:"version"`
	chatCommon.Plan
}

func MarshalPlanToJson(plan chatCommon.Plan) (string, error) {
	data, err := pCommon.MarshalJson(planWriteFormat{
		Version: planSnapshotVersion,
		Plan:    plan,
	})

	if err != nil {
		return pCommon.BlankString, fmt.Errorf("plan digest: marshal failed: %w", err)
	}

	return data, nil
}

func UnmarshalPlanFromJson(text string) (chatCommon.Plan, error) {
	var writeFormat planWriteFormat
	if err := pCommon.UnmarshalJson(text, &writeFormat); err != nil {
		return chatCommon.Plan{}, fmt.Errorf("plan digest: unmarshal failed: %w", err)
	}

	if writeFormat.Version != planSnapshotVersion {
		return chatCommon.Plan{}, fmt.Errorf("plan digest: version mismatch, want %d, got %d", planSnapshotVersion, writeFormat.Version)
	}

	return writeFormat.Plan, nil
}

// GetFingerprintOfPlan 这里要去掉Targets/Warnings(包含LLM生成的reason文案,会有较大的幻觉)
// 若计入指纹,同一turn重新展开时很有可能导致plan不一致
func GetFingerprintOfPlan(plan chatCommon.Plan) string {
	executable := plan

	// 展示/估算字段不参与指纹计算
	executable.Targets = nil
	executable.Warnings = nil
	executable.EstTokens = 0
	executable.EstLatency = 0
	executable.MaterialFiles = 0
	executable.MaterialBytes = 0

	text, err := MarshalPlanToJson(executable)
	if err != nil {
		return pCommon.BlankString
	}

	digest, err := hash.SHA256(text)
	if err != nil {
		return pCommon.BlankString
	}

	return digest
}

func IsTerminal(status string) bool {
	switch status {
	case chatCommon.StatusSucceeded, chatCommon.StatusDegraded, chatCommon.StatusFailed, chatCommon.StatusSkipped,
		chatCommon.StatusBlocked, chatCommon.StatusCanceled, chatCommon.StatusTimeout:
		return true
	default:
		return false
	}
}

//// GetSOPChatResultSummary 面向用户的执行摘要
//// 分母"计划任务总数"而不是"已进 TaskStates的数量"
//// 否则波次中断会把共N步报成只执行 n 步
//func GetSOPChatResultSummary(result chatCommon.PlanResult, total int) string {
//	if result.State == nil {
//		return pCommon.BlankString
//	}
//
//	count := make(map[string]int, 8)
//	for _, st := range result.State.TaskStates {
//		count[st.Status]++
//	}
//	lines := make([]string, 0, 6)
//	lines = append(lines, fmt.Sprintf("计划 %d 个步骤(成功 %d,降级 %d,失败 %d,阻塞 %d,跳过 %d,取消 %d)。",
//		total,
//		count[chatCommon.StatusSucceeded],
//		count[chatCommon.StatusDegraded],
//		count[chatCommon.StatusFailed]+count[chatCommon.StatusTimeout],
//		count[chatCommon.StatusBlocked],
//		count[chatCommon.StatusSkipped],
//		count[chatCommon.StatusCanceled],
//	))
//	degraded := make([]string, 0, 2)
//	for taskId, st := range result.State.TaskStates {
//		if st.Status == chatCommon.StatusDegraded {
//			degraded = append(degraded, taskId)
//		}
//	}
//	if len(degraded) > 0 {
//		sort.Strings(degraded)
//		lines = append(lines, fmt.Sprintf("降级 %d 段（内容为占位，需人工补写）：%s", len(degraded), strings.Join(degraded, "、")))
//	}
//	if names := result.State.SortedArtifacts(); len(names) > 0 {
//		lines = append(lines, "产出:"+strings.Join(names, "、"))
//	}
//
//	// 失败按"根因码"聚合:同一个code只列一次并给次数 + 首条细节
//	type cause struct {
//		count   int
//		detail  string
//		blocked bool // 是否阻断
//	}
//	causes := make(map[string]*cause, 4)
//	order := make([]string, 0, 4)
//	for _, gap := range result.Gaps {
//		if gap.Severity != chatCommon.SeverityFail {
//			continue
//		}
//
//		item, ok := causes[gap.Code]
//		if !ok {
//			item = &cause{detail: gap.Detail}
//			causes[gap.Code] = item
//			order = append(order, gap.Code)
//		}
//		item.count++
//		if item.detail == pCommon.BlankString {
//			item.detail = gap.Detail
//		}
//		if gap.Code == chatCommon.CodeTaskGateFailed {
//			item.blocked = true // 依赖被上游阻断,不是新问题
//		}
//	}
//
//	if len(order) > 0 {
//		sort.SliceStable(order, func(i, j int) bool { return !causes[order[i]].blocked && causes[order[j]].blocked })
//		parts := make([]string, 0, len(order))
//		for _, code := range order {
//			item := causes[code]
//			text := code
//			if item.count > 1 {
//				text = fmt.Sprintf("%s (%d)", code, item.count)
//			}
//			if item.detail != pCommon.BlankString {
//				text += "(" + pCommon.TruncateRunes(item.detail, 120, cCommon.TruncatedMarker) + ")"
//			}
//			parts = append(parts, text)
//		}
//		lines = append(lines, "未通过的校验："+strings.Join(parts, "；"))
//
//		if _, ok := causes[chatCommon.CodeTaskGateUnImplemented]; ok {
//			lines = append(lines, "说明：计划里有执行器未实现的任务类型（llm/check），报告未生成。")
//		}
//	}
//
//	return strings.Join(lines, "\n")
//}

func SpecFieldsChanged(before, after bizCommon.ISpec) bool {
	if before == nil || after == nil {
		return (before == nil) != (after == nil)
	}

	beforeFields, afterFields := before.Fields(), after.Fields()
	if len(beforeFields) != len(afterFields) {
		return true
	}

	for key, value := range beforeFields {
		if afterFields[key] != value {
			return true
		}
	}

	return false
}

// DescribeToolCalls 将工具调用列表压成扁的string,方便日志输出
func DescribeToolCalls(calls []llmproto.ToolCall) string {
	if len(calls) == 0 {
		return pCommon.BlankString
	}

	var builder strings.Builder
	for i, call := range calls {
		if i > 0 {
			builder.WriteString(";")
		}

		builder.WriteString(call.Function.Name)
		builder.WriteString("(")
		builder.WriteString(pCommon.TruncateRunes(call.Function.Arguments, 512, cCommon.TruncatedMarker))
		builder.WriteString(")")
	}

	return builder.String()
}

// CountFailCheckResponse 从检查的响应结果中计算Fail的数量
func CountFailCheckResponse(checkResponses []bizCommon.CheckTaskResponse) int {
	n := 0
	for _, checkResponse := range checkResponses {
		if checkResponse.Fail {
			n++
		}
	}

	return n
}

// CheckFirstFailDetail 返回第一个错误的检查结论的详细信息
func CheckFirstFailDetail(checkResponses []bizCommon.CheckTaskResponse) string {
	for _, checkResponse := range checkResponses {
		if checkResponse.Fail {
			return checkResponse.Code + ":" + checkResponse.Detail
		}
	}

	return pCommon.BlankString
}

func BuildCheckVerdict(planTask chatCommon.PlanTask, checkResponses []bizCommon.CheckTaskResponse) string {
	var sb strings.Builder
	sb.WriteString("# 校验结论 " + planTask.ID + "\n")
	if len(checkResponses) == 0 {
		sb.WriteString("- 全部通过\n")
		return sb.String()
	}

	for _, checkResponse := range checkResponses {
		level := "WARN"
		switch {
		case checkResponse.Fail:
			level = "FAIL"
		case checkResponse.Passed:
			level = "PASS"
		}

		sb.WriteString(fmt.Sprintf("- [%s] %s: %s\n", level, checkResponse.Code, checkResponse.Detail))
	}
	return sb.String()
}
