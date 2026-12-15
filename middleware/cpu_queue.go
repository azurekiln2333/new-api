package middleware

import (
	"container/list"
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

const (
	// cpuQueueDrainInterval paces admission of queued giant requests once CPU
	// pressure clears so a backlog does not re-spike local parsing CPU, without
	// ever holding a slot across upstream LLM I/O.
	cpuQueueDrainInterval = 200 * time.Millisecond
	// cpuQueueOverloadPollInterval is how often only the queue head rechecks
	// systemOverload() while CPU is overloaded.
	cpuQueueOverloadPollInterval = time.Second
	// cpuQueueRetryAfterSeconds aligns with the 5-second system monitor interval
	// so rejected clients do not hammer the queue every second.
	cpuQueueRetryAfterSeconds = "5"
)

// admissionQueue is a per-process FIFO gate for giant requests under CPU
// pressure. It paces local admission only and never holds a concurrency slot
// across upstream relay execution.
type admissionQueue struct {
	mu          sync.Mutex
	waiting     list.List
	draining    atomic.Bool
	nextAdmitAt time.Time
	lastWait    time.Duration
}

type admissionQueueEntry struct {
	wake      chan struct{}
	startedAt time.Time
}

type admissionWaitKey struct{}

// AdmissionWait lets a WebSocket cancel only the queued part of one turn.
type AdmissionWait struct {
	cancel    chan struct{}
	cancelled atomic.Bool
}

func WithAdmissionWait(ctx context.Context) (context.Context, *AdmissionWait) {
	wait := &AdmissionWait{cancel: make(chan struct{}, 1)}
	return context.WithValue(ctx, admissionWaitKey{}, wait), wait
}

func (wait *AdmissionWait) Cancel() {
	select {
	case wait.cancel <- struct{}{}:
	default:
	}
}

func (wait *AdmissionWait) Cancelled() bool {
	return wait.cancelled.Load()
}

var cpuQueue admissionQueue

type AdmissionStats struct {
	Depth        int               `json:"depth"`
	Limit        int               `json:"limit"`
	OldestWaitMS int64             `json:"oldest_wait_ms"`
	LastWaitMS   int64             `json:"last_wait_ms"`
	Rejections   map[string]uint64 `json:"rejections"`
}

func GetAdmissionStats() AdmissionStats {
	cpuQueue.mu.Lock()
	var oldestWait time.Duration
	if first := cpuQueue.waiting.Front(); first != nil {
		oldestWait = max(0, time.Since(first.Value.(*admissionQueueEntry).startedAt))
	}
	depth := cpuQueue.waiting.Len()
	lastWaitMS := cpuQueue.lastWait.Milliseconds()
	cpuQueue.mu.Unlock()

	return AdmissionStats{
		Depth:        depth,
		Limit:        common.GetPerformanceMonitorConfig().CPUQueueMaxLength,
		OldestWaitMS: oldestWait.Milliseconds(),
		LastWaitMS:   lastWaitMS,
		Rejections:   GetGatewayRejections(),
	}
}

// notifyHead wakes the next waiter, or exits draining immediately once the
// queue is empty. Caller must hold q.mu.
func (q *admissionQueue) notifyHead() {
	if head := q.waiting.Front(); head != nil {
		select {
		case head.Value.(*admissionQueueEntry).wake <- struct{}{}:
		default:
		}
		return
	}
	q.draining.Store(false)
	q.nextAdmitAt = time.Time{}
}

func (q *admissionQueue) serve(c *gin.Context, cfg common.PerformanceMonitorConfig) {
	start := time.Now()
	deadline := start.Add(time.Duration(cfg.CPUQueueMaxWaitSeconds) * time.Second)
	wake := make(chan struct{}, 1)

	q.mu.Lock()
	if q.waiting.Len() >= cfg.CPUQueueMaxLength {
		q.mu.Unlock()
		c.Header("Retry-After", cpuQueueRetryAfterSeconds)
		abortAdmission(c, http.StatusTooManyRequests, "cpu_queue_full", errors.New("CPU queue is full"))
		return
	}
	q.draining.Store(true)
	entry := q.waiting.PushBack(&admissionQueueEntry{wake: wake, startedAt: start})
	q.mu.Unlock()

	ctx := c.Request.Context()
	wait, _ := ctx.Value(admissionWaitKey{}).(*AdmissionWait)
	var cancel <-chan struct{}
	if wait != nil {
		cancel = wait.cancel
	}

	// Non-head entries sleep until woken as head, cancelled, or past deadline.
	// Only the head schedules short recheck/pacing ticks.
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
		case <-wake:
		case <-timer.C:
		case <-cancel:
			wait.cancelled.Store(true)
		}

		now := time.Now()
		q.mu.Lock()
		remaining := deadline.Sub(now)
		head := entry == q.waiting.Front()
		enabled := common.GetPerformanceMonitorConfig().CPUQueueEnabled
		var overload *common.SystemOverload
		if head || !enabled {
			overload = systemOverload()
		}
		// A hand-off or recheck can wake at the same time as a cancel.
		select {
		case <-cancel:
			wait.cancelled.Store(true)
		default:
		}
		cancelled := ctx.Err() != nil || (wait != nil && wait.cancelled.Load())
		hardStop := overload != nil && overload.Resource != "cpu"

		if !cancelled && remaining > 0 && enabled && !hardStop {
			if !head {
				q.mu.Unlock()
				timer.Reset(remaining)
				continue
			}
			if overload != nil {
				q.mu.Unlock()
				timer.Reset(min(remaining, cpuQueueOverloadPollInterval))
				continue
			}
			if paceWait := q.nextAdmitAt.Sub(now); paceWait > 0 {
				q.mu.Unlock()
				timer.Reset(min(remaining, paceWait))
				continue
			}
		}

		q.waiting.Remove(entry)
		q.lastWait = now.Sub(start)
		admitted := !cancelled && remaining > 0 && overload == nil
		if admitted && q.waiting.Len() > 0 {
			q.nextAdmitAt = now.Add(cpuQueueDrainInterval)
		}
		if head || q.waiting.Len() == 0 {
			q.notifyHead()
		}
		q.mu.Unlock()

		switch {
		case cancelled:
			c.Abort()
		case remaining <= 0:
			c.Header("Retry-After", cpuQueueRetryAfterSeconds)
			abortAdmission(c, http.StatusTooManyRequests, "cpu_queue_timeout", errors.New("CPU queue wait timed out"))
		case overload != nil:
			abortForOverload(c, overload)
		default:
			c.Next()
		}
		return
	}
}
