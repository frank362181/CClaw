package observatory

import (
	"strings"
	"testing"
	"time"

	"my.favorite/cclawservice/harness/observatory/metrics"
	"my.favorite/cclawservice/model/dataobject"
)

// fakeObservabilityAccessor 只实现 sink 用到的方法,其余返回零值
type fakeObservabilityAccessor struct {
	appended []dataobject.TNegotiationProbe
	failNext bool
}

func (f *fakeObservabilityAccessor) AppendProbes(probes []dataobject.TNegotiationProbe) error {
	if f.failNext {
		return errFake
	}
	f.appended = append(f.appended, probes...)
	return nil
}

func (f *fakeObservabilityAccessor) CountProbes(string, string, int64, int64) (int64, error) { return 0, nil }
func (f *fakeObservabilityAccessor) ListProbes(string, string, int64, int64, int64, int) ([]*dataobject.TNegotiationProbe, error) {
	return nil, nil
}
func (f *fakeObservabilityAccessor) DeleteProbes(int64) (int64, error)        { return 0, nil }
func (f *fakeObservabilityAccessor) SaveApproval(*dataobject.TApproval) error { return nil }
func (f *fakeObservabilityAccessor) FailStagePending(int64, string) (int64, error) {
	return 0, nil
}
func (f *fakeObservabilityAccessor) CountApprovals(string, string, int64, int64) (int64, error) {
	return 0, nil
}
func (f *fakeObservabilityAccessor) ListApprovals(string, string, int64, int64, int64, int) ([]*dataobject.TApproval, error) {
	return nil, nil
}
func (f *fakeObservabilityAccessor) DeleteApprovals(int64) (int64, error)       { return 0, nil }
func (f *fakeObservabilityAccessor) CountPendingApprovals(int64) (int64, error) { return 0, nil }

// 导出任务:接口新增的三方法,本测试不涉及,返回空实现
func (f *fakeObservabilityAccessor) SaveExportTask(*dataobject.TExportTask) error { return nil }
func (f *fakeObservabilityAccessor) ListExportTasks(int64, int) ([]*dataobject.TExportTask, error) {
	return nil, nil
}
func (f *fakeObservabilityAccessor) DeleteExportTasks(int64) (int64, error) { return 0, nil }

type fakeErr string

func (e fakeErr) Error() string { return string(e) }

const errFake = fakeErr("fake append failure")

func newTestSink(acc *fakeObservabilityAccessor) *diagnosticSink {
	return &diagnosticSink{accessor: acc, queue: make(chan sinkItem, 8)}
}

func drainQueue(s *diagnosticSink) []sinkItem {
	batch := make([]sinkItem, 0, 8)
	for {
		select {
		case item := <-s.queue:
			batch = append(batch, item)
		default:
			return batch
		}
	}
}

// TestSinkQueueDepthGauge 验证 3-2:入队后 obs_sink_queue_depth 反映真实积压
func TestSinkQueueDepthGauge(t *testing.T) {
	repo := metrics.GetMetricsRepo()
	s := newTestSink(&fakeObservabilityAccessor{})

	if !s.enqueue(dataobject.TNegotiationProbe{TurnId: "t1"}) {
		t.Fatal("enqueue 返回 false")
	}
	s.enqueue(dataobject.TNegotiationProbe{TurnId: "t2"})

	if got := repo.Snapshot()[`obs_sink_queue_depth{kind="probe"}`]; got != 2 {
		t.Fatalf("入队 2 条后 depth=%v, want 2", got)
	}

	//模拟 worker 取走 1 条后刷新深度
	<-s.queue
	s.markDepth()
	if got := repo.Snapshot()[`obs_sink_queue_depth{kind="probe"}`]; got != 1 {
		t.Fatalf("取走 1 条后 depth=%v, want 1", got)
	}

	//队列排空(worker ticker 也会刷新),depth 必须回到 0
	drainQueue(s)
	s.markDepth()
	if got := repo.Snapshot()[`obs_sink_queue_depth{kind="probe"}`]; got != 0 {
		t.Fatalf("排空后 depth=%v, want 0(否则会误报告警)", got)
	}
}

// TestSinkFlushMetrics 验证 3-2:落库成功时 延迟/耗时/批量 三个直方图 + flush 计数 都有观测
func TestSinkFlushMetrics(t *testing.T) {
	repo := metrics.GetMetricsRepo()
	acc := &fakeObservabilityAccessor{}
	s := newTestSink(acc)

	s.enqueue(dataobject.TNegotiationProbe{TurnId: "t1"})
	s.enqueue(dataobject.TNegotiationProbe{TurnId: "t2"})
	batch := drainQueue(s)
	//人为把入队时间提前 120ms,让 persist lag 可被观测到
	for i := range batch {
		batch[i].enqueuedAt = batch[i].enqueuedAt.Add(-120 * time.Millisecond)
	}

	batch = s.flush(batch)
	if len(acc.appended) != 2 {
		t.Fatalf("落库条数=%d, want 2", len(acc.appended))
	}
	if len(batch) != 0 {
		t.Fatalf("flush 后 batch 未复用清空,len=%d", len(batch))
	}

	snapshot := repo.Snapshot()
	if got := snapshot[`obs_flush_total{kind="probe"}`]; got != 2 {
		t.Fatalf("obs_flush_total=%v, want 2", got)
	}
	for _, key := range []string{
		`obs_flush_duration_ms_count{kind="probe"}`,
		`obs_persist_lag_ms_count{kind="probe"}`,
		MetricBatchCountKey,
	} {
		if _, ok := snapshot[key]; !ok {
			t.Fatalf("缺少指标 %s, 现有: %v", key, snapshot)
		}
	}
	if got := snapshot[`obs_persist_lag_ms_sum{kind="probe"}`]; got < 100 {
		t.Fatalf("persist lag sum=%v, 应 >=100ms(说明 lag 统计的不是真实排队时间)", got)
	}

	text := repo.Render()
	if !strings.Contains(text, `# TYPE obs_persist_lag_ms histogram`) {
		t.Fatalf("Render 缺少 obs_persist_lag_ms 类型行:\n%s", text)
	}
}

// TestSinkFlushFailureMetric 验证落库失败时计数走 failed 且不影响主链路
func TestSinkFlushFailureMetric(t *testing.T) {
	repo := metrics.GetMetricsRepo()
	acc := &fakeObservabilityAccessor{failNext: true}
	s := newTestSink(acc)

	s.enqueue(dataobject.TNegotiationProbe{TurnId: "t1"})
	batch := drainQueue(s)
	batch = s.flush(batch)

	if got := repo.Snapshot()[`obs_flush_failed_total{kind="probe"}`]; got != 1 {
		t.Fatalf("obs_flush_failed_total=%v, want 1", got)
	}
	if len(batch) != 0 {
		t.Fatalf("失败后应丢弃(诊断数据可丢),len=%d", len(batch))
	}
}

const MetricBatchCountKey = `obs_sink_batch_count{kind="probe"}`
