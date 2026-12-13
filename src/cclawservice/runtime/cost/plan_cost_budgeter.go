/**
* 计划成本估算 -> token
*
* 设计边界:
* - 只做"协商和计划阶段"的估算,不追求精确;审批页给的是一个可解释的量级;
* - 不依赖SKILL.md的schema,而是依赖于参与的原始材料的"文件数 + 总字节"两个最大的cost 因素
*	跳过artifact与隐藏目录
* - 扫描深度/条数上限,典型案件目录 < 10ms,不会拖慢审批前的预览
*
**/

package cost

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	bizCommon "my.favorite/cclawservice/biz/common"
	pCommon "my.favorite/platformutility/common"
)

const (
	// DefaultLLMTaskMaxTokens 单次 LLM 任务的输出 token 默认上限。
	// 导出是因为"预算口径"现在是 cost 包的职责(见 ResolveLLMTaskMaxTokens),
	// 执行侧(sop_llm_invoker)与估算侧必须共用同一个值。
	DefaultLLMTaskMaxTokens = 16384

	// defaultMaterialTokensPerFile 单分材料文件的token估算,800 作为保守值
	defaultMaterialTokensPerFile = 800

	// defaultMaterialTokensCapability 材料 总的上限:避免 500 份材料把预估推到无意义的数字
	defaultMaterialTokensCapability int64 = 80_000

	// defaultMaterialIngestTimeoutPerFile 单份材料解析耗时估算
	defaultMaterialIngestTimeoutPerFile = 200 * time.Millisecond

	// 扫描条数与扫描深度的上限
	defaultMaterialScanLimit = 500
	defaultMaterialScanDepth = 4

	estMsPerLLmCall      = 60000
	estLLmLatencyFloorMs = 15000  // 单次LLM调用耗时地板值
	estLLmLatencyCeilMs  = 300000 //单次LLM调用耗时天花板值

	// ===== 材料解析(字节模型) =====
	defaultMaterialIngestMsPerMB     int64 = 3200
	defaultMaterialManifestMsPerFile int64 = 250

	// 只有份数、没有字节数时的 OCR 放大系数(旧口径,兜底用)
	defaultMaterialOCRLegacyFactor = 6.0

	// ===== LLM 单步耗时(token 模型) =====
	defaultEstLlmPrefillMs    int64   = 12000
	defaultEstLlmSoloTokensPS float64 = 200
	defaultEstLlmAggTokensPS  float64 = 650

	// 预算 → 实际输出的填充率。实测单章通常只写到 2~4k tokens,
	// 而章节预算是 16k~24k,故取 0.12(高估会让估算虚高、低估会让 P50 偏低)
	defaultEstLlmFillRatio = 0.12

	// 计划期拿到的 prompt token 估算:系统提示 + 章节指令 + 材料摘录(≈30193 字 ≈ 18k tokens)。
	// P1 会用真实 prompt_tokens 替换这个常数。
	defaultEstLlmPromptTokens int64 = 18000

	// 估算参数的环境变量键(便于按 provider / 材料规模现场标定,无需改代码重新编译)
	envEstLlmPrefillMs    = "CCLAW_EST_LLM_PREFILL_MS"
	envEstLlmSoloTokensPS = "CCLAW_EST_LLM_SOLO_TPS"
	envEstLlmAggTokensPS  = "CCLAW_EST_LLM_AGG_TPS"
	envEstLlmFillPct      = "CCLAW_EST_LLM_FILL_PCT"
	envEstLlmPromptTokens = "CCLAW_EST_LLM_PROMPT_TOKENS"
	envEstIngestMsPerMB   = "CCLAW_EST_INGEST_MS_PER_MB"
	envEstIngestMsPerFile = "CCLAW_EST_INGEST_MS_PER_FILE"
)

// PlanPayload  计划规模:只服务预算与canDelegate
type PlanPayload struct {
	TaskCount  int           `json:"taskCount"`
	WaveCount  int           `json:"waveCount"`
	EstTokens  int64         `json:"estTokens"`
	EstLatency time.Duration `json:"-"` // 纳秒,内部使用

	EstLatencyMs int64 `json:"estLatencyMs"`

	// P90 ms
	EstLatencyP90Ms int64 `json:"estLatencyP90Ms,omitempty"`

	// 材料规模(审计/复现用):本次估算基于多少分材料、多少字节
	MaterialFiles int   `json:"materialFiles,omitempty"`
	MaterialBytes int64 `json:"materialBytes,omitempty"`
}

// MaterialLatencyConfig 解析材料耗时的标定参数(0值=默认值)
type MaterialLatencyConfig struct {
	MsPerMB           int64   // 每MB解析耗时
	MsManifestPerFile int64   // 每文件的固定开销,打开/登记/写manifest
	OtherFactor       float64 // 其他因素,ocr的放大系数
}

// MaterialScaleSnapshot 材料规模快照:计划阶段的成本预估输入
type MaterialScaleSnapshot struct {
	Files     int   `json:"files"`
	Bytes     int64 `json:"bytes"`
	Truncated bool  `json:"truncated,omitempty"`
	Scanned   bool  `json:"scanned,omitempty"`

	MaterialTokensPerFile        int
	MaterialTokensCapacity       int64
	MaterialIngestTimeoutPerFile time.Duration
}

func DefaultScaleSnapShot() MaterialScaleSnapshot {
	return MaterialScaleSnapshot{
		MaterialTokensPerFile:        defaultMaterialTokensPerFile,
		MaterialTokensCapacity:       defaultMaterialTokensCapability,
		MaterialIngestTimeoutPerFile: defaultMaterialIngestTimeoutPerFile,
	}
}

func (c MaterialLatencyConfig) normalize() MaterialLatencyConfig {
	if c.MsPerMB <= 0 {
		c.MsPerMB = defaultMaterialIngestMsPerMB
	}

	if c.MsManifestPerFile <= 0 {
		c.MsManifestPerFile = defaultMaterialManifestMsPerFile
	}

	if c.OtherFactor <= 0 {
		c.OtherFactor = defaultMaterialOCRLegacyFactor
	}

	return c
}

// ScanMaterialScale 统计原始材料目录规模
// - root:目标目录
func ScanMaterialScale(root string) MaterialScaleSnapshot {
	scale := DefaultScaleSnapShot()
	dir := strings.TrimSpace(root)
	if dir == pCommon.BlankString {
		return scale
	}

	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return scale
	}

	scale.Scanned = true
	cleanRoot := filepath.Clean(dir)
	baseDepth := strings.Count(cleanRoot, string(filepath.Separator))
	_ = filepath.WalkDir(cleanRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}

		name := strings.ToLower(entry.Name())
		if entry.IsDir() {
			if path == cleanRoot {
				return nil
			}

			// 生成物 / 依赖 / 缓存:与ingest的跳过集合保持一致
			switch name {
			case "reports", ".git", "node_modules", ".venv", "__pycache__", "temp", "tmp":
				return fs.SkipDir
			}

			if strings.HasPrefix(name, ".") {
				return fs.SkipDir
			}

			if strings.Count(filepath.Clean(path), string(filepath.Separator))-baseDepth >= defaultMaterialScanDepth {
				return fs.SkipDir
			}

			return nil
		}

		if strings.HasPrefix(name, ".") {
			return nil
		}

		fileInfo, statErr := entry.Info()
		if statErr != nil {
			return nil
		}

		scale.Files++
		scale.Bytes += fileInfo.Size()

		if scale.Files >= defaultMaterialScanLimit {
			scale.Truncated = true
			return fs.SkipAll
		}

		return nil
	})

	return scale
}

func EstimateMaterialsToken(scale MaterialScaleSnapshot, perFile int, tokensCap int64) int64 {
	if !scale.Scanned || scale.Files <= 0 {
		return 0
	}

	if perFile <= 0 {
		perFile = defaultMaterialTokensPerFile
	}

	tokens := int64(scale.Files) * int64(perFile)

	if tokensCap <= 0 {
		tokensCap = defaultMaterialTokensCapability
	}

	if tokens > tokensCap {
		tokens = tokensCap
	}

	return tokens
}

// EstimateMaterialLatency 估算将材料解析完的耗时
func EstimateMaterialLatency(scale MaterialScaleSnapshot, cfg MaterialLatencyConfig) time.Duration {
	if !scale.Scanned || scale.Files <= 0 {
		return 0
	}

	cfg = cfg.normalize()
	if scale.Bytes > 0 {
		megaBytes := float64(scale.Bytes) / (1024 * 1024)
		ms := int64(megaBytes*float64(cfg.MsPerMB)) + int64(scale.Files)*cfg.MsManifestPerFile
		return time.Duration(ms) * time.Millisecond
	}

	perFile := time.Duration(cfg.MsManifestPerFile) * time.Millisecond
	if perFile <= 0 {
		perFile = defaultMaterialIngestTimeoutPerFile
	}
	return time.Duration(float64(scale.Files) * float64(perFile) * 0.6 * cfg.OtherFactor)
}

// ================================== LLM 耗时 =================================

type LLMTimeProfile struct {
	PrefillMs        int64   // 首字节 + 链接 + 预填充固定开销
	SoloTokensPerSec float64 // 单步独占每秒处理的token数量,输入+输出
	AggTokensPerSec  float64 // 同波并发每秒的聚合吞吐
	FillRatio        float64 // 输出预算 -> 实际输出的比例
	PromptTokens     int64   // 单步 prompt token估算
}

func DefaultLLMTimeProfile() LLMTimeProfile {
	return LLMTimeProfile{
		PrefillMs:        defaultEstLlmPrefillMs,
		SoloTokensPerSec: defaultEstLlmSoloTokensPS,
		AggTokensPerSec:  defaultEstLlmAggTokensPS,
		FillRatio:        defaultEstLlmFillRatio,
		PromptTokens:     defaultEstLlmPromptTokens,
	}
}

func (p LLMTimeProfile) normalize() LLMTimeProfile {
	if p.PrefillMs <= 0 {
		p.PrefillMs = defaultEstLlmPrefillMs
	}

	if p.SoloTokensPerSec <= 0 {
		p.SoloTokensPerSec = defaultEstLlmSoloTokensPS
	}
	if p.AggTokensPerSec <= 0 {
		p.AggTokensPerSec = defaultEstLlmAggTokensPS
	}
	if p.FillRatio <= 0 {
		p.FillRatio = defaultEstLlmFillRatio
	}
	if p.PromptTokens <= 0 {
		p.PromptTokens = defaultEstLlmPromptTokens
	}

	return p
}

// StepTokens 单步要处理的token总量 = prompt + 实际输出
func (p LLMTimeProfile) StepTokens(outputBudgetTokens int) int64 {
	pf := p.normalize()
	if outputBudgetTokens <= 0 {
		return pf.PromptTokens
	}

	return pf.PromptTokens + int64(float64(outputBudgetTokens)*pf.FillRatio)
}

// StepMs 单步独占时的耗时
func (p LLMTimeProfile) StepMs(tokens int64) int64 {
	pf := p.normalize()
	if tokens <= 0 {
		return pf.PrefillMs
	}

	return pf.PrefillMs + int64(float64(tokens)/pf.SoloTokensPerSec*1000)
}

// ParallelMs 一波内的聚合耗时
func (p LLMTimeProfile) ParallelMs(totalTokens int64) int64 {
	pf := p.normalize()
	if totalTokens <= 0 {
		return pf.PrefillMs
	}

	return pf.PrefillMs + int64(float64(totalTokens)/pf.AggTokensPerSec*1000)
}

// ResolveLLMTaskMaxTokens 解析单步 LLM 的输出 token 预算
func ResolveLLMTaskMaxTokens(maxTokens int, section string, content bizCommon.ISopContentPolicy) int {
	if maxTokens <= 0 {
		maxTokens = bizCommon.GetContentPolicy(content).SectionOutputBudgetTokens(section)
	}

	if maxTokens <= DefaultLLMTaskMaxTokens {
		maxTokens = DefaultLLMTaskMaxTokens
	}

	return maxTokens
}
