/**
* 协商过程中的所有事件 异步批量落库 sink
*
* 原因:
* - SQLite/PG等数据库,高频次落库会延迟放大且不可预测;
* - 协商细节属于"诊断数据",允许丢弃,不能走反压主链路
*
* 实现约束:
* - 后台worker必须走 concurrency.Daemon,禁止裸go
* - 关停时daemon的ctx被取消,worker必须把对列中的已有数据flush再退出
*
**/

package observatory

import (
	"context"
	"sync/atomic"
	"time"

	"my.favorite/cclawservice/harness/observatory/metrics"
	"my.favorite/cclawservice/model/dataaccessor"
	"my.favorite/cclawservice/model/dataobject"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/concurrency"
	"my.favorite/platformutility/logging"
)

const (
	diagnosticDaemonName    = "diagnostic-sink"
	diagnosticCapacity      = 256                    // 对列容量
	diagnosticBatchSize     = 32                     // 攒满即写,避免单条insert
	diagnosticFlushInterval = 200 * time.Millisecond // 刷新频次
)

type sinkItem struct {
	row        dataobject.TNegotiationProbe
	enqueuedAt time.Time
}

type diagnosticSink struct {
	accessor dataaccessor.IObservabilityAccessor

	queue chan sinkItem // 存放对象的名称

	closed  atomic.Bool  // 表示是否关停
	dropped atomic.Int64 // 对列满被丢弃的条数
	flushed atomic.Int64 // 已成功落库条数
}

func newDiagnosticSink(accessor dataaccessor.IObservabilityAccessor) *diagnosticSink {
	if accessor == nil {
		return nil
	}

	sink := &diagnosticSink{
		accessor: accessor,
		queue:    make(chan sinkItem, diagnosticCapacity),
	}

	// 刚启动时,初始化
	sink.markDepth()

	//与调用方 ctx 解耦;Close()时会CancelDaemon + Drain
	err := concurrency.GetTaskManager().Daemon(concurrency.RoutineSpec{
		Name:  diagnosticDaemonName,
		Panic: concurrency.RecoverPanic,
		Restart: concurrency.TaskRestartPolicy{
			Errored:    true, // worker 意外退出时重启(正常关停返回 nil,不会重启)
			MaxRetries: 3,
			BackOff:    time.Second,
		},
		Fn: sink.run,
	})

	if err != nil {
		logging.LogWarnF("diagnosticSink failed to start sink: %s,error=%s", diagnosticDaemonName, err.Error())
		return nil
	}

	return sink
}

func (s *diagnosticSink) enqueue(v dataobject.TNegotiationProbe) bool {
	if s.closed.Load() {
		return false
	}

	select {
	case s.queue <- sinkItem{row: v, enqueuedAt: pCommon.GetDatetimeUtilityInstance().GetNow()}:
		s.markDepth()
		return true
	default:
		n := s.dropped.Add(1)
		metrics.GetMetricsRepo().
			Counter("obs_dropped_total", metrics.Labels{"kind": "probe"}).
			Inc()
		s.markDepth()

		if n%64 == 0 {
			// 间歇性打印日志
			logging.LogInfoF("diagnostic sink: queue full, dropped = %d,capacity = %d", n, diagnosticCapacity)
		}

		return true
	}
}

func (s *diagnosticSink) markDepth() {
	metrics.GetMetricsRepo().
		Gauge(metrics.MetricSinkQueueDepth, metrics.Labels{"kind": "probe"}).
		Set(int64(len(s.queue)))
}

func (s *diagnosticSink) run(ctx context.Context) error {
	ticker := time.NewTicker(diagnosticFlushInterval)
	defer ticker.Stop()

	batch := make([]sinkItem, 0, diagnosticBatchSize)

	for {
		select {
		case <-ctx.Done():
			s.closed.Store(true)

			// 关停:把对列里已有的尽量写完(非阻塞,避免 Daemon.Drain 超时)
			for {
				select {
				case item := <-s.queue:
					batch = append(batch, item)
					if len(batch) >= diagnosticBatchSize {
						batch = s.flush(batch)
					}
					s.markDepth()
				default:
					batch = s.flush(batch)
					s.markDepth()
					logging.LogWarnF("diagnostic sink: flush worker exit,flushed=%d,dropped=%d", s.flushed.Load(), s.dropped.Load())
					return nil
				}
			}

		case item := <-s.queue:
			batch = append(batch, item)
			s.markDepth()
			if len(batch) >= diagnosticBatchSize {
				batch = s.flush(batch)
			}
		case <-ticker.C:
			batch = s.flush(batch)
			// 空闲期也要刷新,让积压归零可见(否则Gauge永远是最后一次入队时的深度)
			s.markDepth()
		}
	}
}

func (s *diagnosticSink) flush(batch []sinkItem) []sinkItem {
	if len(batch) == 0 {
		return batch
	}

	size := len(batch)
	metricsRepo := metrics.GetMetricsRepo()
	rows := make([]dataobject.TNegotiationProbe, 0, size)
	for _, item := range batch {
		rows = append(rows, item.row)
	}
	startAt := pCommon.GetDatetimeUtilityInstance().GetNow()
	err := s.accessor.AppendProbes(rows)
	if err != nil {
		// 系统性失败,立即重试一次即暴露,避免每200毫秒都失败
		if retryErr := s.accessor.AppendProbes(rows); retryErr == nil {
			err = nil
		} else {
			err = retryErr
		}
	}

	flushMs := pCommon.MilliDiff(startAt)
	metricsRepo.Histogram(metrics.MetricFlushDurationMs, metrics.Labels{"kind": "probe"}).Observe(float64(flushMs))

	if err != nil {
		metricsRepo.Counter("obs_flush_failed_total", metrics.Labels{"kind": "probe"}).Add(int64(size))
		logging.LogErrorF("diagnostic sink: flush failed count=%d,error=%s", size, err.Error())
		return batch[:0]
	}

	lagMs := pCommon.MilliDiff(batch[0].enqueuedAt)
	metricsRepo.Histogram(metrics.MetricPersistLagMs, metrics.Labels{"kind": "probe"}).Observe(float64(lagMs))

	s.flushed.Add(int64(size))
	metricsRepo.Counter("obs_flush_total", metrics.Labels{"kind": "probe"}).Add(int64(size))
	metricsRepo.Histogram(metrics.MetricDiagnosticSinkBatch, metrics.Labels{"kind": "probe"}).Observe(float64(size))

	return batch[:0] //在本类内所有写数据库都是同步, 复用底层数据
}
