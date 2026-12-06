/**
* metrics对外暴露的常量和struct
**/

package metrics

// MetricLLMTTFSMs 指标度量项目名称
const (
	MetricLLMTTFSMs           = "llm_ttfs_ms"
	MetricToolMs              = "tool_ms"
	MetricDiagnosticSinkBatch = "obs_sink_batch"
)

type Labels map[string]string
