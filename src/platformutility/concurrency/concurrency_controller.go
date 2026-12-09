/**
* 并发计数器
*
* 目标:限制同一时刻“进行中”的数量,防止无上限占用 goroutine/上游流,制造背压。
* 现两个实例:
*   - max:允许的最大的链接数;
*   - active:当前活动的链接数量。
*
**/

package concurrency

import (
	"context"
	"sync"

	"my.favorite/cclawservice/exception"
	pCommon "my.favorite/platformutility/common"
)

const (
	DefaultMaxWaitSeconds = 10 // context获取锁最大的等待时间,unit=second
)

type runningCounter struct {
	active int
}

type ConcurrentController struct {
	lock sync.Mutex

	max    int // 支持的聊天的最大链接数
	active int // 当前活跃的聊天链接数

	running map[string]*runningCounter // 已经在运行的计数
}

var concurrentController = pCommon.GetSingleton(func() *ConcurrentController {
	return &ConcurrentController{
		max:    0,
		active: 0,
	}
}).Instance()

func GetConcurrentController(maxConcurrency int) IConcurrencyController {
	if maxConcurrency <= 0 {
		panic("maxConcurrency must be greater than 0")
	}
	concurrentController.max = maxConcurrency // set the concurrency
	return concurrentController
}

func (cc *ConcurrentController) MaxConcurrent() int {
	return cc.max
}

func (cc *ConcurrentController) Active() int {
	return cc.active
}

// TryAcquire 为了接口兼容,这里key,limit并无用处
func (cc *ConcurrentController) TryAcquire(ctx context.Context, key string, limit int) (release func(), err error) {
	cc.lock.Lock()
	defer cc.lock.Unlock()

	if cc.max-cc.active <= 0 {
		return nil, exception.ChatServerBusyKind.Newf("server busy: global capacity reached")
	}

	if key != pCommon.BlankString && limit > 0 {
		if cc.running == nil {
			cc.running = make(map[string]*runningCounter)
		}
		counter := cc.running[key]
		if counter == nil {
			counter = &runningCounter{}
			cc.running[key] = counter
		}

		if counter.active >= limit {
			// 当前用户的并发实例已经超限
			return nil, exception.ChatBusyKind.Newf("chat busy:per-key capacity reached:%s", key)
		}

		counter.active++
		cc.active++

		return func() {
			cc.lock.Lock()
			defer cc.lock.Unlock()

			counter.active--
			cc.active--
			if counter.active <= 0 {
				delete(cc.running, key)
			}
		}, nil
	}

	cc.active++
	return func() {
		cc.lock.Lock()
		defer cc.lock.Unlock()
		cc.active--
	}, nil
}

func (cc *ConcurrentController) Destroy() {}
