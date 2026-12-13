/**
* 指标内核: Counter / Gauge / Histogram + OpenMetrics
*
* 设计:
* - 不引入Prometheus/client_golang,避免 5 个指标增加依赖
* - 标签值必须白名单化,turn_id/路径一律不进标签
* - 渲染是无锁快照,拉取频率低(GET /metrics),开销可忽略
* - Metrics设计构成: 度量项 -> 维度/标签(Label) -> 观测值
*   - 度量项:回答测的是什么
*	- 纬度/标签:回答按什么切分
* 	- 观测值: 是多少
*
**/

package metrics

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	pCommon "my.favorite/platformutility/common"
)

const labelSeparator = "\x1f" // 内部 key 分隔符,避免与标签值冲突

// 延迟直方图桶(毫秒)
var (
	bucketFastMs   = []float64{1, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000}                                   // TTFT / 工具调用 耗时的bucket
	bucketTurnMs   = []float64{100, 250, 500, 1000, 2500, 5000, 10000, 20000, 30000, 60000, 120000, 300000, 900000} // 回合 / 协商
	bucketExportMs = []float64{500, 1000, 2500, 5000, 10000, 30000, 60000, 120000, 300000, 600000, 1800000}
	bucketSizeRows = []float64{1, 2, 4, 8, 16, 32, 64} // sink 批量 / 导出行
	latencyBuckets = bucketTurnMs
)

var bucketProfiles = map[string][]float64{
	MetricLLMTTFSMs:           bucketFastMs,   // 首字节的bucket
	MetricToolMs:              bucketFastMs,   // 工具调用的bucket
	MetricPersistLagMs:        bucketFastMs,   // 排队延迟
	MetricFlushDurationMs:     bucketFastMs,   // 单次执行落库
	MetricDiagnosticSinkBatch: bucketSizeRows, //批量行数
	MetricLLMTotalMs:          bucketTurnMs,   // LLM 单次总耗时
	MetricTurnTotalMs:         bucketTurnMs,   //  回合
	MetricNegotiationMs:       bucketTurnMs,   // 协商
	MetricApproveWaitMs:       bucketTurnMs,   //审批等待
	MetricExportDurationMs:    bucketExportMs, // 导出(量级不同,单独一套)
}

type CounterSeries struct {
	value atomic.Int64
}

type HistogramSeries struct {
	buckets      []float64      // 本系列实际使用的桶
	bucketCounts []atomic.Int64 // 每个同的累积样本数
	sampleSum    atomic.Int64   // 所有观测值的总和
	sampleCount  atomic.Int64   // 观测样本总个数
}

// Metrics 构成:度量项->标签(label)->观测
type Metrics struct {
	lock sync.RWMutex

	counters   map[string]map[string]*CounterSeries // name -> labelKey -> series
	histograms map[string]map[string]*HistogramSeries
	gauges     map[string]map[string]*GaugeSeries // name -> LabelKey -> Series
	helps      map[string]string
}

var defaultIndicators = pCommon.GetSingleton(func() *Metrics {
	return &Metrics{
		counters:   make(map[string]map[string]*CounterSeries),
		histograms: make(map[string]map[string]*HistogramSeries),
		gauges:     make(map[string]map[string]*GaugeSeries),
		helps:      make(map[string]string),
	}
}).Instance()

func GetMetricsRepo() *Metrics {
	return defaultIndicators
}

func (repo *Metrics) Gauge(name string, labels Labels) *GaugeSeries {
	labelKey, _ := canonicalKey(labels)

	repo.lock.RLock()
	series := repo.gauges[name][labelKey]
	repo.lock.RUnlock()

	if series != nil {
		return series
	}

	repo.lock.Lock()
	defer repo.lock.Unlock()

	if repo.gauges[name] == nil {
		repo.gauges[name] = make(map[string]*GaugeSeries)
	}

	if series = repo.gauges[name][labelKey]; series == nil {
		series = &GaugeSeries{}
		repo.gauges[name][labelKey] = series
	}

	return series
}

func (repo *Metrics) Counter(name string, labels Labels) *CounterSeries {
	key, _ := canonicalKey(labels)
	repo.lock.RLock()
	series := repo.counters[name][key]
	repo.lock.RUnlock()

	if series != nil {
		return series
	}

	repo.lock.Lock()
	defer repo.lock.Unlock()

	if repo.counters[name] == nil {
		repo.counters[name] = make(map[string]*CounterSeries)
	}

	if series = repo.counters[name][key]; series == nil {
		series = &CounterSeries{}
		repo.counters[name][key] = series
	}

	// 记录canonical 标签串,渲染时用
	repo.helps[name] = pCommon.BlankString

	return series
}

func (repo *Metrics) Histogram(name string, labels Labels) *HistogramSeries {
	repo.lock.RLock()
	labelKey, _ := canonicalKey(labels)
	if series, ok := repo.histograms[name][labelKey]; ok {
		repo.lock.RUnlock()
		return series
	}
	repo.lock.RUnlock()

	repo.lock.Lock()
	defer repo.lock.Unlock()

	if repo.histograms[name] == nil {
		repo.histograms[name] = make(map[string]*HistogramSeries, 8)
	}
	if series := repo.histograms[name][labelKey]; series != nil {
		return series
	}

	bucket, ok := bucketProfiles[name]
	if !ok {
		bucket = latencyBuckets
	}
	series := &HistogramSeries{
		buckets:      bucket,
		bucketCounts: make([]atomic.Int64, len(bucket)),
	}
	repo.histograms[name][labelKey] = series
	return series
}

// Render 输出 OpenMetrics(text)文本
func (repo *Metrics) Render() string {
	repo.lock.RLock()
	defer repo.lock.RUnlock()

	var builder strings.Builder
	missing := make([]string, 0, 4)
	writeHeader := func(name, metricType string) {
		if help := helpOf(name); help != pCommon.BlankString {
			_, _ = fmt.Fprintf(&builder, "# HELP %s %s\n", name, escapeHelp(help))
		} else {
			missing = append(missing, name) // 漏写 HELP
		}

		_, _ = fmt.Fprintf(&builder, "# TYPE %s %s\n", name, metricType)
	}
	counterNames := pCommon.SortSlice(repo.counters)
	for _, name := range counterNames {
		if strings.ContainsRune(name, '\x00') {
			continue
		}

		writeHeader(name, "counter")
		for key, series := range repo.counters[name] {
			if series == nil {
				continue
			}

			_, _ = fmt.Fprintf(&builder, "%s%s %d\n", name, renderLabels(key), series.value.Load())
		}
	}

	gaugeNames := pCommon.SortSlice(repo.gauges)
	for _, name := range gaugeNames {
		writeHeader(name, "gauge")
		for key, series := range repo.gauges[name] {
			if series == nil {
				continue
			}

			_, _ = fmt.Fprintf(&builder, "%s%s %d\n", name, renderLabels(key), series.value.Load())
		}
	}

	histogramNames := pCommon.SortSlice(repo.histograms)
	for _, name := range histogramNames {
		writeHeader(name, "histogram")
		for key, series := range repo.histograms[name] {
			if series == nil {
				continue
			}

			for i, b := range series.buckets {
				_, _ = fmt.Fprintf(&builder, "%s_bucket%s %d\n", name, renderLabelsWithLE(key, b), series.bucketCounts[i].Load())
			}

			_, _ = fmt.Fprintf(&builder, "%s_bucket%s %d\n", name, renderLabelsWithLE(key, math.Inf(1)), series.sampleCount.Load())
			_, _ = fmt.Fprintf(&builder, "%s_sum%s %d\n", name, renderLabels(key), series.sampleSum.Load())
			_, _ = fmt.Fprintf(&builder, "%s_count%s %d\n", name, renderLabels(key), series.sampleCount.Load())
		}
	}

	if len(missing) > 0 {
		_, _ = fmt.Fprintf(&builder, "# HELP obs_metrics_help_missing_total %s\n", escapeHelp(helpTable["obs_metrics_help_missing_total"]))
		_, _ = fmt.Fprintf(&builder, "# TYPE obs_metrics_help_missing_total counter\n")
		for _, name := range missing {
			_, _ = fmt.Fprintf(&builder, "obs_metrics_help_missing_total{metric=%q} 1\n", name)
		}
	}

	return builder.String()
}

// Quantile 将同名指标合并后取分位值
// 给 llm 调用一次大概要多久这里估算值提供参考依据,不需要知道 哪个model/provider
func (repo *Metrics) Quantile(name string, q float64) (float64, bool) {
	repo.lock.RLock()
	seriesMap := repo.histograms[name]
	series := make([]*HistogramSeries, 0, len(seriesMap))
	for _, item := range seriesMap {
		series = append(series, item)
	}
	repo.lock.RUnlock()

	if len(series) == 0 {
		return 0, false
	}

	buckets := series[0].buckets
	counts := make([]int64, len(buckets))
	var total int64
	for _, item := range series {
		if len(item.buckets) != len(buckets) {
			continue
		}

		for i := range buckets {
			counts[i] += item.bucketCounts[i].Load()
		}

		total += item.sampleCount.Load()
	}

	return quantileOfBuckets(buckets, counts, total, q)
}

// Snapshot 返回快照
func (repo *Metrics) Snapshot() map[string]float64 {
	repo.lock.RLock()
	defer repo.lock.RUnlock()

	snapshot := make(map[string]float64, len(repo.counters)+len(repo.histograms)+len(repo.gauges))

	for name, seriesMap := range repo.counters {
		if strings.ContainsRune(name, '\x00') {
			continue
		}

		for key, series := range seriesMap {
			if series == nil {
				continue
			}

			snapshot[name+renderLabels(key)] = float64(series.value.Load())
		}
	}

	for name, gaugeMap := range repo.gauges {
		for key, series := range gaugeMap {
			if series == nil {
				continue
			}

			snapshot[name+renderLabels(key)] = float64(series.value.Load())
		}
	}

	for name, histogramMap := range repo.histograms {
		for key, series := range histogramMap {
			snapshot[name+"_count"+renderLabels(key)] = float64(series.sampleCount.Load())
			snapshot[name+"_sum"+renderLabels(key)] = float64(series.sampleSum.Load())
		}
	}

	return snapshot
}

func (c *CounterSeries) Inc()            { c.value.Add(1) }
func (c *CounterSeries) Add(delta int64) { c.value.Add(delta) }
func (c *CounterSeries) AddFloat(delta float64) {
	tmpValue, err := pCommon.Float64ToInt64(delta)
	if err != nil {
		return
	}

	c.value.Add(tmpValue)
}

func (h *HistogramSeries) Observe(v float64) {
	ms := int64(v)
	for i, b := range h.buckets {
		if float64(ms) <= b {
			h.bucketCounts[i].Add(1) // 桶的样本数+1
		}
	}

	h.sampleSum.Add(ms)  // 所有观测值的总和
	h.sampleCount.Add(1) // 观测的样本数
}

func (h *HistogramSeries) Quantile(q float64) (float64, bool) {
	if h == nil {
		return 0, false
	}

	counts := make([]int64, len(h.buckets))
	for i := range h.buckets {
		counts[i] = h.bucketCounts[i].Load()
	}

	return quantileOfBuckets(h.buckets, counts, h.sampleCount.Load(), q)
}

func quantileOfBuckets(buckets []float64, counts []int64, total int64, q float64) (float64, bool) {
	if total <= 0 || len(buckets) == 0 {
		return 0, false
	}

	if q <= 0 {
		q = 0
	}

	if q > 1 {
		q = 1
	}

	target := int64(math.Ceil(float64(total) * q))
	if target < 1 {
		target = 1
	}

	for i, bucket := range buckets {
		if counts[i] >= target {
			return bucket, true
		}
	}

	return buckets[len(buckets)-1], true
}

func canonicalKey(labels Labels) (string, string) {
	if len(labels) == 0 {
		return pCommon.BlankString, pCommon.BlankString
	}

	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var key, text strings.Builder
	for _, k := range keys {
		v := pCommon.SanitizeCode(labels[k], 32)
		key.WriteString(k)
		key.WriteString("=")
		key.WriteString(v)
		key.WriteString(labelSeparator)
		text.WriteString(k + `="` + v + `",`)
	}

	return key.String(), text.String()
}

func renderLabels(key string) string {
	if key == pCommon.BlankString {
		return pCommon.BlankString
	}

	return "{" + renderLabelPairs(key) + "}"
}

func renderLabelsWithLE(key string, le float64) string {
	// 用'f'确定格式,避免 1.8e+06这种科学计算法;+Inf仍输出标准写法
	leText := strconv.FormatFloat(le, 'f', -1, 64)
	pair := fmt.Sprintf(`le="%s"`, leText)
	if key == pCommon.BlankString {
		return "{" + pair + "}"
	}

	return "{" + renderLabelPairs(key) + "," + pair + "}"
}

func renderLabelPairs(key string) string {
	parts := pCommon.SplitStringEx(strings.TrimSuffix(key, labelSeparator), labelSeparator)
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}

		out = append(out, kv[0]+`="`+kv[1]+`"`)
	}

	return strings.Join(out, ",")
}
