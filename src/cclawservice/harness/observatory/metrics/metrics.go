/**
* 指标内核: Counter / Gauge / Histogram + OpenMetrics
* 设计:
* - 不引入Prometheus/client_golang,避免 5 个指标增加依赖
* - 标签值必须白名单化,turn_id/路径一律不进标签
* - 渲染是无锁快照,拉取频率低(GET /metrics),开销可忽略
*
**/

package metrics

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	pCommon "my.favorite/platformutility/common"
)

const labelSeparator = "\x1f" // 内部 key 分隔符,避免与标签值冲突

// 延迟直方图桶(毫秒)
var latencyBuckets = []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 30000, 60000}

type Labels map[string]string

type CounterSeries struct {
	value atomic.Int64

	cost atomic.Int64 // 用来表示成本
}

type HistogramSeries struct {
	counts []atomic.Int64
	sum    atomic.Int64
	count  atomic.Int64
}

type Indicators struct {
	lock sync.RWMutex

	counters   map[string]map[string]*CounterSeries // name -> labelKey -> series
	histograms map[string]map[string]*HistogramSeries
	helps      map[string]string
}

var defaultIndicators = pCommon.GetSingleton(func() *Indicators {
	return &Indicators{
		counters:   make(map[string]map[string]*CounterSeries),
		histograms: make(map[string]map[string]*HistogramSeries),
		helps:      make(map[string]string),
	}
}).Instance()

func GetMetricsRepo() *Indicators {
	return defaultIndicators
}

func (repo *Indicators) Counter(name string, labels Labels) *CounterSeries {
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

func (repo *Indicators) Histogram(name string, labels Labels) *HistogramSeries {
	key, _ := canonicalKey(labels)

	repo.lock.RLock()
	series := repo.histograms[name][key]
	repo.lock.RUnlock()

	if series != nil {
		return series
	}

	repo.lock.Lock()
	defer repo.lock.Unlock()

	if repo.histograms[name] == nil {
		repo.histograms[name] = make(map[string]*HistogramSeries)
	}

	if series = repo.histograms[name][key]; series == nil {
		series = &HistogramSeries{counts: make([]atomic.Int64, len(latencyBuckets))}
		repo.histograms[name][key] = series
	}

	return series
}

// Render 输出 OpenMetrics(text)文本
func (repo *Indicators) Render() string {
	repo.lock.RLock()
	defer repo.lock.RUnlock()

	var builder strings.Builder
	counterNames := pCommon.SortSlice(repo.counters)
	for _, name := range counterNames {
		if strings.ContainsRune(name, '\x00') {
			continue
		}

		_, _ = fmt.Fprintf(&builder, "# TYPE %s counter\n", name)
		for key, series := range repo.counters[name] {
			if series == nil {
				continue
			}

			_, _ = fmt.Fprintf(&builder, "%s%s %d\n", name, renderLabels(key), series.value.Load())
		}
	}

	histogramNames := pCommon.SortSlice(repo.histograms)
	for _, name := range histogramNames {
		_, _ = fmt.Fprintf(&builder, "# TYPE %s histogram\n", name)
		for key, series := range repo.histograms[name] {
			for i, b := range latencyBuckets {
				_, _ = fmt.Fprintf(&builder, "%s_bucket%s %d\n", name, renderLabelsWithLE(key, b), series.counts[i].Load())
			}

			_, _ = fmt.Fprintf(&builder, "%s_bucket%s %d\n", name, renderLabelsWithLE(key, math.Inf(1)), series.count.Load())
			_, _ = fmt.Fprintf(&builder, "%s_sum%s %d\n", name, renderLabels(key), series.sum.Load())
			_, _ = fmt.Fprintf(&builder, "%s_count%s %d\n", name, renderLabels(key), series.count.Load())
		}
	}

	return builder.String()
}

// Snapshot 返回快照
func (repo *Indicators) Snapshot() map[string]float64 {
	repo.lock.RLock()
	defer repo.lock.RUnlock()

	snapshot := make(map[string]float64, len(repo.counters)+len(repo.histograms))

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

	for name, histogramMap := range repo.histograms {
		for key, series := range histogramMap {
			snapshot[name+"_count"+renderLabels(key)] = float64(series.count.Load())
			snapshot[name+"_sum"+renderLabels(key)] = float64(series.sum.Load())
		}
	}

	return snapshot
}

func (c *CounterSeries) Inc()            { c.value.Add(1) }
func (c *CounterSeries) Add(delta int64) { c.value.Add(delta) }
func (c *CounterSeries) AddFloat(delta float64) {
	tmpCost, err := pCommon.Float64ToInt64(delta)
	if err != nil {
		return
	}

	c.cost.Add(tmpCost)
}

func (h *HistogramSeries) Observe(v float64) {
	ms := int64(v)
	for i, b := range latencyBuckets {
		if float64(ms) <= b {
			h.counts[i].Add(1)
		}
	}

	h.sum.Add(ms)
	h.count.Add(1)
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
	pair := fmt.Sprintf(`le="%g"`, le)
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
