package plan_mode

import (
	"testing"
	"time"

	chatCommon "my.favorite/cclawservice/runtime/common"
	"my.favorite/cclawservice/runtime/cost"
)

// syntheticPlan 一个 13 步 / 7 波次的合成计划,形状与 npa-report 一致:
// ingest(tool) → extract(tool) → 6 章并行 llm → conclusion → merge → save+verify → evaluate
func syntheticPlan() chatCommon.Plan {
	tasks := []chatCommon.PlanTask{
		{
			ID: "ingest", Kind: chatCommon.PlanTaskTool, Action: "npa_ingest", Depth: 0, MaxTries: 2,
			Args: map[string]string{"ocr": "true"},
		},
		{ID: "extract", Kind: chatCommon.PlanTaskTool, Action: "npa_extract_metrics", Depth: 1, MaxTries: 2},
	}

	sections := []string{"basic_info", "contracts", "collateral", "litigation", "valuation", "risk"}
	for _, section := range sections {
		tasks = append(tasks, chatCommon.PlanTask{
			ID: "compose#" + section, Kind: chatCommon.PlanTaskLLM, Action: "analyst", Section: section,
			Depth: 2, MaxTries: 2, MaxRounds: 2,
		})
	}

	tasks = append(tasks,
		chatCommon.PlanTask{
			ID: "compose#conclusion", Kind: chatCommon.PlanTaskLLM, Action: "analyst",
			Section: "conclusion", Depth: 3, MaxTries: 2, MaxRounds: 2,
		},
		chatCommon.PlanTask{ID: "compose_merge", Kind: chatCommon.PlanTaskMerge, Action: "draft", Depth: 4, MaxTries: 1},
		chatCommon.PlanTask{ID: "save", Kind: chatCommon.PlanTaskTool, Action: "npa_save_report", Depth: 5, MaxTries: 2},
		chatCommon.PlanTask{ID: "verify", Kind: chatCommon.PlanTaskCheck, Action: "check", Depth: 5, MaxTries: 1, MaxRounds: 2},
		chatCommon.PlanTask{ID: "evaluate", Kind: chatCommon.PlanTaskLLM, Action: "evaluator", Depth: 6, MaxTries: 2, MaxRounds: 2},
	)

	return chatCommon.Plan{SkillID: "npa-report", Tasks: tasks, Waves: 7}
}

// fullScale 与线上同量级的材料规模:39 份 / 36.4 MB
func fullScale() cost.MaterialScaleSnapshot {
	return cost.MaterialScaleSnapshot{Scanned: true, Files: 39, Bytes: 38195410}
}

// 材料解析必须按字节估算:39 份 / 36.4 MB 应落在实测 120s 附近,而不是旧口径的 4.7s
func TestMaterialLatencyByteFirst(t *testing.T) {
	got := cost.EstimateMaterialLatency(fullScale(), cost.MaterialLatencyConfig{})
	if got < 100*time.Second || got > 160*time.Second {
		t.Fatalf("字节模型应落在 120s 附近, got %s", got)
	}

	// 无字节数时应退回"按份数"的旧口径,且必须明显更小
	onlyFiles := cost.EstimateMaterialLatency(
		cost.MaterialScaleSnapshot{Scanned: true, Files: 39},
		cost.MaterialLatencyConfig{},
	)
	if onlyFiles <= 0 {
		t.Fatalf("无字节数时应退回件数口径而不是 0, got %s", onlyFiles)
	}
	if onlyFiles >= got {
		t.Fatalf("件数口径应明显小于字节模型: filesOnly=%s bytes=%s", onlyFiles, got)
	}

	if zero := cost.EstimateMaterialLatency(cost.MaterialScaleSnapshot{}, cost.MaterialLatencyConfig{}); zero != 0 {
		t.Fatalf("未扫描应为 0, got %s", zero)
	}
}

// LLM 单步耗时必须与输出预算正相关(旧实现与预算无关)
func TestLLMStepMsDependsOnBudget(t *testing.T) {
	pf := cost.DefaultLLMTimeProfile()

	small := pf.StepMs(pf.StepTokens(16384))
	large := pf.StepMs(pf.StepTokens(32768))

	if large <= small {
		t.Fatalf("预算翻倍应更慢: small=%s large=%s",
			time.Duration(small)*time.Millisecond, time.Duration(large)*time.Millisecond)
	}

	// 16384 预算 → prompt 18k + 12%×16384 ≈ 19.9k tokens → ≈ 111s
	if small < 90_000 || small > 140_000 {
		t.Fatalf("单章估算应落在 90~140s 区间, got %s", time.Duration(small)*time.Millisecond)
	}
}

// 同波多步并发应按聚合吞吐计,而不是"最慢一条 × 竞争系数"
func TestWaveAggregatesThroughput(t *testing.T) {
	plan := syntheticPlan()
	pf := cost.DefaultLLMTimeProfile()
	lat := estimatePlanLatency(plan, nil, fullScale())

	waves := collectWaves(plan.Tasks, nil, pf, lat.IngestMs)
	wave2 := waves[2]
	if wave2 == nil || wave2.llmCount != 6 {
		t.Fatalf("第 3 波应有 6 个 LLM 步, got %+v", wave2)
	}

	aggMs := pf.ParallelMs(wave2.sumTokens)
	if aggMs <= wave2.maxMs {
		t.Fatalf("6 步并发的聚合耗时 %s 应大于最慢一条 %s",
			time.Duration(aggMs)*time.Millisecond, time.Duration(wave2.maxMs)*time.Millisecond)
	}
}

// P50 只按"一次成功"算;P90 才叠加重试/修复轮
func TestP50AndP90Shape(t *testing.T) {
	plan := syntheticPlan()
	lat := estimatePlanLatency(plan, nil, fullScale())

	if lat.P90Ms <= lat.P50Ms {
		t.Fatalf("P90 必须大于 P50: p50=%d p90=%d", lat.P50Ms, lat.P90Ms)
	}
	if lat.P50Ms < 300_000 || lat.P50Ms > 900_000 {
		t.Fatalf("P50 应落在 5~15 分钟量级(实测 457~756s), got %s",
			time.Duration(lat.P50Ms)*time.Millisecond)
	}
	if lat.P90Ms < lat.P50Ms*13/10 {
		t.Fatalf("P90 至少应比 P50 高 30%%(重试折算), p50=%d p90=%d", lat.P50Ms, lat.P90Ms)
	}
	if lat.Basis != latencyBasisModel {
		t.Fatalf("P0 的 basis 应为 model, got %s", lat.Basis)
	}

	// 重试只影响 P90:去掉所有 MaxTries/MaxRounds 后 P50 不变、P90 收敛到 P50
	noRetry := syntheticPlan()
	for i := range noRetry.Tasks {
		noRetry.Tasks[i].MaxTries = 1
		noRetry.Tasks[i].MaxRounds = 0
	}
	noRetryLat := estimatePlanLatency(noRetry, nil, fullScale())

	if noRetryLat.P50Ms != lat.P50Ms {
		t.Fatalf("P50 不应受重试参数影响: %d != %d", noRetryLat.P50Ms, lat.P50Ms)
	}
	if noRetryLat.P90Ms != noRetryLat.P50Ms {
		t.Fatalf("无重试时 P90 应等于 P50: p90=%d p50=%d", noRetryLat.P90Ms, noRetryLat.P50Ms)
	}
}

// 节点 EstMs 必须与关键路径用同一个数
// (旧实现 ingest 节点未乘 OCR、关键路径乘了 6,同一张卡片里两个数自相矛盾)
func TestIngestNodeMatchesCriticalPath(t *testing.T) {
	plan := syntheticPlan()
	dag := BuildDAG(plan, nil, fullScale())

	var ingestNode *PlanDAGNode
	for i := range dag.Tasks {
		if dag.Tasks[i].ID == "ingest" {
			ingestNode = &dag.Tasks[i]
		}
	}
	if ingestNode == nil {
		t.Fatal("DAG 缺少 ingest 节点")
	}

	want := cost.EstimateMaterialLatency(fullScale(), cost.MaterialLatencyConfig{OtherFactor: planOCRFactor}).Milliseconds()
	if ingestNode.EstMs != want {
		t.Fatalf("ingest 节点 EstMs 应与材料字节模型一致: node=%d want=%d", ingestNode.EstMs, want)
	}
	if dag.CriticalPathMs != dag.EstLatencyMs {
		t.Fatalf("关键路径应等于 P50 估算: %d != %d", dag.CriticalPathMs, dag.EstLatencyMs)
	}
}

// DAG 必须把 P50/P90 两端都下发,否则 UI 的"预计 9–13 分钟"永远只会显示点值
func TestDAGCarriesLatencyRange(t *testing.T) {
	plan := syntheticPlan()
	lat := estimatePlanLatency(plan, nil, fullScale())
	dag := BuildDAG(plan, nil, fullScale())

	if dag.EstLatencyMs != lat.P50Ms {
		t.Fatalf("estLatencyMs 应为 P50: dag=%d p50=%d", dag.EstLatencyMs, lat.P50Ms)
	}
	if dag.EstLatencyLowMs != lat.P50Ms {
		t.Fatalf("区间下界应为 P50: low=%d p50=%d", dag.EstLatencyLowMs, lat.P50Ms)
	}
	if dag.EstLatencyHighMs != lat.P90Ms {
		t.Fatalf("区间上界应为 P90: high=%d p90=%d", dag.EstLatencyHighMs, lat.P90Ms)
	}
	if dag.EstLatencyHighMs <= dag.EstLatencyLowMs {
		t.Fatalf("区间必须有效(high>low): low=%d high=%d", dag.EstLatencyLowMs, dag.EstLatencyHighMs)
	}
	if dag.EstBasis != latencyBasisModel {
		t.Fatalf("estBasis 应为 model, got %s", dag.EstBasis)
	}
}

// 条件步骤不进初始波次
func TestConditionalTaskIgnored(t *testing.T) {
	withConditional := syntheticPlan()
	withConditional.Tasks = append(withConditional.Tasks, chatCommon.PlanTask{
		ID: "compose#retry", Kind: chatCommon.PlanTaskLLM, Action: "analyst", Depth: 2,
		Conditional: true, When: "gate_failed(materials_manifest)", MaxTries: 2, MaxRounds: 2,
	})

	base := estimatePlanLatency(syntheticPlan(), nil, fullScale())
	extended := estimatePlanLatency(withConditional, nil, fullScale())

	if base.P50Ms != extended.P50Ms || base.P90Ms != extended.P90Ms {
		t.Fatalf("条件步骤不应影响基础估算: base=%+v extended=%+v", base, extended)
	}
}

// 预算解析必须与真实请求同一口径
func TestResolveLLMTaskMaxTokens(t *testing.T) {
	if got := cost.ResolveLLMTaskMaxTokens(0, "", nil); got != cost.DefaultLLMTaskMaxTokens {
		t.Fatalf("空预算应抬到默认值: %d", got)
	}

	if got := cost.ResolveLLMTaskMaxTokens(32768, "", nil); got != 32768 {
		t.Fatalf("显式预算优先: %d", got)
	}

	// 低于默认值时应抬到默认值
	if got := cost.ResolveLLMTaskMaxTokens(1024, "", nil); got != cost.DefaultLLMTaskMaxTokens {
		t.Fatalf("低于默认值应抬到默认值: %d", got)
	}
}
