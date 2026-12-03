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
	"my.favorite/platformutility/concurrency"
	"my.favorite/platformutility/logging"
)

const (
	diagnosticDaemonName    = "diagnostic-sink"
	diagnosticCapacity      = 256                    // 对列容量
	diagnosticBatchSize     = 32                     // 攒满即写,避免单条insert
	diagnosticFlushInterval = 200 * time.Millisecond // 刷新频次
)

type diagnosticSink struct {
	accessor dataaccessor.IObservabilityAccessor

	queue chan dataobject.TNegotiationProbe // 存放对象的名称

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
		queue:    make(chan dataobject.TNegotiationProbe, diagnosticCapacity),
	}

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
	case s.queue <- v:
		return true
	default:
		n := s.dropped.Add(1)
		metrics.GetMetricsRepo().
			Counter("diagnostic_dropped_total", metrics.Labels{"kind": "probe"}).
			Inc()

		if n%64 == 0 {
			// 间歇性打印日志
			logging.LogInfoF("diagnostic sink: queue full, dropped = %d,capacity = %d", n, diagnosticCapacity)
		}

		return true
	}
}

func (s *diagnosticSink) run(ctx context.Context) error {
	ticker := time.NewTicker(diagnosticFlushInterval)
	defer ticker.Stop()

	batch := make([]dataobject.TNegotiationProbe, 0, diagnosticBatchSize)

	for {
		select {
		case <-ctx.Done():
			s.closed.Store(true)

			// 关停:把对列里已有的尽量写完(非阻塞,避免 Daemon.Drain 超时)
			for {
				select {
				case row := <-s.queue:
					batch = append(batch, row)
					if len(batch) >= diagnosticBatchSize {
						batch = s.flush(batch)
					}
				default:
					batch = s.flush(batch)
					logging.LogWarnF("diagnostic sink: flush worker exit,flushed=%d,dropped=%d", s.flushed.Load(), s.dropped.Load())
					return nil
				}
			}

		case row := <-s.queue:
			batch = append(batch, row)
			if len(batch) >= diagnosticBatchSize {
				batch = s.flush(batch)
			}
		case <-ticker.C:
			batch = s.flush(batch)
		}
	}
}

func (s *diagnosticSink) flush(batch []dataobject.TNegotiationProbe) []dataobject.TNegotiationProbe {
	if len(batch) == 0 {
		return batch
	}

	size := len(batch)
	metricsRepo := metrics.GetMetricsRepo()
	err := s.accessor.AppendProbes(batch)
	if err != nil {
		// 系统性失败,立即重试一次即暴露,避免每200毫秒都失败
		if retryErr := s.accessor.AppendProbes(batch); retryErr == nil {
			err = nil
		} else {
			err = retryErr
		}
	}

	if err != nil {
		metricsRepo.Counter("diagnostic_flush_failed_total", metrics.Labels{"kind": "probe"}).Add(int64(size))
		logging.LogErrorF("diagnostic sink: flush failed count=%d,error=%s", size, err.Error())
		return batch[:0]
	}

	s.flushed.Add(int64(size))
	metricsRepo.Counter("diagnostic_flush_total", metrics.Labels{"kind": "probe"}).Add(int64(size))
	metricsRepo.Histogram("diagnostic_sink_batch", metrics.Labels{"kind": "probe"}).Observe(float64(size))

	return batch[:0] //在本类内所有写数据库都是同步, 复用底层数据
}
