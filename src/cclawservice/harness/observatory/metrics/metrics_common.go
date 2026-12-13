/**
* metrics对外暴露的常量和struct
**/

package metrics

import (
	"strings"

	pCommon "my.favorite/platformutility/common"
)

// MetricLLMTTFSMs 指标度量项目名称
const (
	MetricLLMCallTotal        = "llm_call_total"
	MetricTurnCompletedTotal  = "turn_completed_total"
	MetricLLMTTFSMs           = "llm_ttfs_ms"
	MetricLLMTotalMs          = "llm_total_ms"
	MetricTurnTotalMs         = "turn_total_ms"
	MetricNegotiationMs       = "negotiation_ms"
	MetricToolMs              = "tool_ms"
	MetricApproveWaitMs       = "approve_wait_ms"
	MetricDiagnosticSinkBatch = "obs_sink_batch"
	MetricPersistLagMs        = "obs_persist_lag_ms"
	MetricFlushDurationMs     = "obs_flush_duration_ms"
	MetricSinkQueueDepth      = "obs_sink_queue_depth" // MetricSinkQueueDepth 异步sink队列积压深度(瞬时值,Gauge)
	MetricExportDurationMs    = "export_duration_ms"
)

// 指标说明表(Prometheus # HELP)
// 约定：
//   - 每个队外暴露的指标必须在此登记中文说明
//   - Render 时若发现未登记,会额外输出 obs_metric_help_missing_total{metric="x"} 1,
//     让"漏写 HELP" 在 /mertics 上可被发现,而不是靠人 review
var helpTable = map[string]string{
	// ---- 协商 / 计划 ----
	"negotiation_total":            "协商轮次的裁决结果计数(按 decision/reason 切分)",
	"negotiation_ms":               "一次协商的总耗时(毫秒)",
	"plan_dag_wave_mismatch_total": "DAG 的 waveCount 与实际波次不一致的次数(数据一致性缺陷计数)",

	// ---- 工具 / 拒绝 / 审批 ----
	"tool_total":                "工具调用次数(按阶段/工具名/结果切分)",
	"tool_ms":                   "单次工具调用耗时(毫秒)",
	"deny_total":                "策略拒绝次数(按规则与阶段切分)",
	"deny_sensitive_total":      "命中敏感规则(denyRoots 等)的拒绝次数",
	"approve_total":             "审批裁决次数(不区分是否落库成功)",
	"approve_persisted_total":   "审批裁决成功落库的次数",
	"approve_no_waiter_total":   "裁决时已无等待者的审批次数(超时/中断后的迟到裁决)",
	"approve_wait_ms":           "从发起审批到做出裁决的等待时长(毫秒)",
	"approval_failed_total":     "审批事件处理失败次数(落库/广播等)",
	"obs_pending_abandon_total": "启动时被收敛为 interrupted 的遗留 pending 审批条数",
	"obs_pending_approvals":     "当前超过告警阈值仍未裁决的审批条数(瞬时值)",

	// ---- 保留期 ----
	"obs_retention_purged_total": "按保留期删除的历史记录条数",

	// ---- 脱敏 ----
	"obs_redact_applied_total": "脱敏规则实际生效(改写了内容)的次数",
	"obs_redact_would_total":   "dryRun 模式下本应被改写但未改写的次数",

	// ---- 异步 sink ----
	"obs_sink_queue_depth":   "异步落库队列当前积压条数(瞬时值,0 表示已排空)",
	"obs_sink_batch":         "单次批量落库的行数分布",
	"obs_flush_total":        "成功落库的明细条数(累计)",
	"obs_flush_failed_total": "落库失败被丢弃的明细条数(累计)",
	"obs_flush_duration_ms":  "单次批量落库耗时(毫秒)",
	"obs_persist_lag_ms":     "从入队到落库完成的排队延迟(毫秒)",
	"obs_dropped_total":      "队列满导致被丢弃的明细条数(累计)",

	// ---- LLM / 回合 ----
	"llm_call_total":       "LLM 调用次数(按供应商/模型/流式/结果切分)",
	"llm_ttfs_ms":          "LLM 首字节(TTFT)延迟(毫秒)",
	"llm_total_ms":         "LLM 单次调用总耗时(毫秒)",
	"llm_tokens_total":     "LLM token 使用量(按 prompt/cached/completion 切分)",
	"llm_cost_total":       "LLM 成本估算(按供应商/模型切分,单位:计价币种)",
	"turn_completed_total": "聊天回合完成次数(按结果切分)",
	"turn_total_ms":        "聊天回合端到端耗时(毫秒)",

	// ---- 导出 ----
	"export_task_total":         "导出任务终态计数(按状态切分)",
	"export_task_reused_total":  "同一纬度(租户/用户/回合/类型/区间)导出任务被复用而未新建的次数",
	"export_task_expired_total": "因超过 TTL 被清理的导出任务数",
	"export_rows_total":         "导出的数据行数(累计)",
	"export_bytes_total":        "导出文件字节数(累计)",
	"export_duration_ms":        "单个导出任务从开始到完成的总耗时(毫秒)",
	"export_download_total":     "导出文件下载次数",

	// ---- 指标自检 ----
	"obs_metrics_help_missing_total": "未登记 HELP 说明的指标被渲染的次数(应为 0)",
	"obs_label_rejected_total":       "因标签白名单/基数控制被丢弃的标签个数",
}

func helpOf(name string) string {
	return helpTable[name]
}

func escapeHelp(help string) string {
	if strings.TrimSpace(help) == pCommon.BlankString {
		return pCommon.BlankString
	}

	help = strings.ReplaceAll(help, `\`, `\\`)
	return strings.ReplaceAll(help, "\n", `\n`)
}

type Labels map[string]string
