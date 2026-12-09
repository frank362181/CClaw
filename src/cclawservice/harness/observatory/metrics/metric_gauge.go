/**
* 登记当前正在对列中的待处理的项
**/

package metrics

import "sync/atomic"

type GaugeSeries struct {
	value atomic.Int64
}

func (g *GaugeSeries) Set(v int64)     { g.value.Store(v) }
func (g *GaugeSeries) Add(delta int64) { g.value.Add(delta) }
func (g *GaugeSeries) Inc()            { g.value.Add(1) }
func (g *GaugeSeries) Dec()            { g.value.Add(-1) }
func (g *GaugeSeries) Load() int64     { return g.value.Load() }
