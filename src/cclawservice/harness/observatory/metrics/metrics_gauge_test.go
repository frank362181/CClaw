package metrics

import (
	"strings"
	"testing"
)

// TestGaugeRenderAndSnapshot 验证 3-1:
// ①Gauge 可 Set 递增/递减 ②Render 输出 # TYPE ... gauge ③Snapshot 带标签键
func TestGaugeRenderAndSnapshot(t *testing.T) {
	repo := GetMetricsRepo()

	series := repo.Gauge("obs_sink_queue_depth", Labels{"kind": "probe"})
	if series == nil {
		t.Fatal("Gauge() 返回 nil")
	}

	series.Set(3)
	snapshot := repo.Snapshot()
	if got := snapshot[`obs_sink_queue_depth{kind="probe"}`]; got != 3 {
		t.Fatalf("Set(3) 后 snapshot=%v, want 3", got)
	}

	//Gauge 必须可减:这是与 Counter 的本质区别
	series.Set(1)
	if got := repo.Snapshot()[`obs_sink_queue_depth{kind="probe"}`]; got != 1 {
		t.Fatalf("Set(1) 后 snapshot=%v, want 1", got)
	}

	series.Add(-1)
	if got := repo.Snapshot()[`obs_sink_queue_depth{kind="probe"}`]; got != 0 {
		t.Fatalf("Add(-1) 后 snapshot=%v, want 0", got)
	}

	text := repo.Render()
	if !strings.Contains(text, "# TYPE obs_sink_queue_depth gauge") {
		t.Fatalf("Render 缺少 gauge 类型行:\n%s", text)
	}
	if !strings.Contains(text, `obs_sink_queue_depth{kind="probe"} 0`) {
		t.Fatalf("Render 缺少 gauge 样本行:\n%s", text)
	}
}

// TestGaugeCustomBucketsRender 回归:Render 必须用本系列自己的桶,不能越界
func TestGaugeCustomBucketsRender(t *testing.T) {
	repo := GetMetricsRepo()
	repo.Histogram(MetricDiagnosticSinkBatch, Labels{"kind": "probe"}).Observe(3)
	text := repo.Render()
	if !strings.Contains(text, MetricDiagnosticSinkBatch+"_count") {
		t.Fatalf("Render 缺少 histogram count 行:\n%s", text)
	}
}
