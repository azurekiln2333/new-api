package middleware

import (
	"container/list"
	"errors"
	"maps"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// This per-process queue drains CPU backlogs before channel selection. It
// neither acquires nor reports channel or key capacity.
type admissionQueue struct {
	mu                     sync.Mutex
	waiting                list.List
	draining               atomic.Bool
	active, limit, healthy int
	lastWait               time.Duration
	rejected               map[string]uint64
}

var cpuQueue = admissionQueue{limit: 1, rejected: make(map[string]uint64)}

type AdmissionStats struct {
	Depth      int               `json:"depth"`
	Limit      int               `json:"limit"`
	LastWaitMS int64             `json:"last_wait_ms"`
	Rejections map[string]uint64 `json:"rejections"`
}

func GetAdmissionStats() AdmissionStats {
	cpuQueue.mu.Lock()
	defer cpuQueue.mu.Unlock()
	return AdmissionStats{
		Depth:      cpuQueue.waiting.Len(),
		Limit:      cpuQueue.limit,
		LastWaitMS: cpuQueue.lastWait.Milliseconds(),
		Rejections: maps.Clone(cpuQueue.rejected),
	}
}

func countGatewayRejection(c *gin.Context, reason string) {
	c.Set("gateway_rejection_counted", true)
	cpuQueue.mu.Lock()
	cpuQueue.rejected[reason]++
	cpuQueue.mu.Unlock()
}

// Only the head polls CPU for admission. Hand-offs wake the next waiter
// immediately, including when the head disconnects or reaches its deadline.
func (q *admissionQueue) notifyHead() {
	if head := q.waiting.Front(); head != nil {
		select {
		case head.Value.(chan struct{}) <- struct{}{}:
		default:
		}
	} else if q.active == 0 {
		q.draining.Store(false)
		q.limit, q.healthy = 1, 0
	}
}

func (q *admissionQueue) serve(c *gin.Context) {
	start := time.Now()
	config := common.GetPerformanceMonitorConfig()
	deadline := start.Add(time.Duration(config.CPUQueueMaxWaitSeconds) * time.Second)
	wake := make(chan struct{}, 1)
	q.mu.Lock()
	if q.waiting.Len() >= config.CPUQueueMaxLength {
		q.mu.Unlock()
		c.Header("Retry-After", "1")
		abortAdmission(c, http.StatusTooManyRequests, "cpu_queue_full", errors.New("CPU queue is full"))
		return
	}
	q.draining.Store(true)
	entry := q.waiting.PushBack(wake)
	q.mu.Unlock()
	ctx := c.Request.Context()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
		case <-wake:
		case <-timer.C:
		}
		q.mu.Lock()
		remaining := time.Until(deadline)
		head := entry == q.waiting.Front()
		enabled := common.GetPerformanceMonitorConfig().CPUQueueEnabled
		var overload *common.SystemOverload
		if head || !enabled {
			overload = systemOverload()
		}
		cancelled := ctx.Err() != nil
		blocked := !head || q.active >= q.limit || overload != nil
		hardStop := overload != nil && overload.Resource != "cpu"
		if !cancelled && remaining > 0 && enabled && !hardStop && blocked {
			q.mu.Unlock()
			timer.Reset(min(remaining, time.Second))
			continue
		}
		q.waiting.Remove(entry)
		q.lastWait = time.Since(start)
		admitted := !cancelled && remaining > 0 && overload == nil
		if admitted {
			q.active++
		}
		if head {
			q.notifyHead()
		}
		q.mu.Unlock()
		switch {
		case cancelled:
			c.Abort()
		case remaining <= 0:
			c.Header("Retry-After", "1")
			abortAdmission(c, http.StatusTooManyRequests, "cpu_queue_timeout", errors.New("CPU queue wait timed out"))
		case overload != nil:
			abortForOverload(c, overload)
		default:
			defer q.complete(time.Now())
			c.Next()
		}
		return
	}
}

// Add one after a window of timely completions. Halve the drain window on
// pressure or slow service; the node's ordinary healthy fast path stays free.
func (q *admissionQueue) complete(start time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.active--
	if systemOverload() != nil || time.Since(start) > 5*time.Second {
		q.limit = max(1, q.limit/2)
		q.healthy = 0
	} else {
		q.healthy++
		if q.healthy >= q.limit {
			q.limit = min(q.limit+1, common.GetPerformanceMonitorConfig().CPUQueueMaxLength)
			q.healthy = 0
		}
	}
	q.notifyHead()
}
