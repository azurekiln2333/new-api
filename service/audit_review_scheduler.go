package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// ReviewWorker is one unit of background review work. It must honor cancellation
// before committing findings. Run waits for a canceled worker to finish before
// another worker can start.
type ReviewWorker func(ctx context.Context) error

// ReviewSchedulerState describes the most recent gate and worker lifecycle.
type ReviewSchedulerState struct {
	Running   bool
	Paused    bool
	Reason    string
	CheckedAt time.Time
}

// ReviewScheduler runs one worker at a time while CPU samples show headroom.
// Configure its fields before Run; Config may read a synchronized live policy.
// OnState is called serially by Run and must return promptly.
type ReviewScheduler struct {
	// Status defaults to common.GetSystemStatus.
	Status func() common.SystemStatus
	// Config defaults to the fixed ReviewDefaultCPUThreshold policy.
	Config func() ReviewSchedulerConfig
	// Interval is the CPU check period, including during active work.
	Interval time.Duration
	// MaxRuns bounds invocations per Run call. Zero means unlimited.
	MaxRuns int
	OnState func(ReviewSchedulerState)

	// ticks supplies deterministic gate checks in package tests.
	ticks  <-chan time.Time
	mu     sync.Mutex
	active bool
	state  ReviewSchedulerState
}

const reviewSchedulerPollInterval = time.Second

// State returns the last observed scheduler state.
func (s *ReviewScheduler) State() ReviewSchedulerState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Run checks CPU while work is in flight as well as before admission. A closed
// gate cancels the current worker immediately when sampled. Its completion is
// joined before any replacement is admitted, including across concurrent callers.
func (s *ReviewScheduler) Run(ctx context.Context, worker ReviewWorker) error {
	if worker == nil {
		return nil
	}
	s.mu.Lock()
	if s.active {
		s.mu.Unlock()
		return errors.New("review scheduler already running")
	}
	s.active = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active = false
		s.mu.Unlock()
	}()

	ticks := s.ticks
	if ticks == nil {
		ticker := time.NewTicker(s.pollInterval())
		defer ticker.Stop()
		ticks = ticker.C
	}
	status := s.statusReader()
	runs := 0
	for {
		if err := ctx.Err(); err != nil {
			s.record(ReviewSchedulerState{Reason: "canceled"})
			return err
		}
		decision := CheckReviewGate(status(), s.configReader())
		if !decision.Run {
			s.record(ReviewSchedulerState{Paused: true, Reason: decision.Reason})
			select {
			case <-ctx.Done():
				s.record(ReviewSchedulerState{Paused: true, Reason: "canceled"})
				return ctx.Err()
			case <-ticks:
				continue
			}
		}

		workerCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		s.record(ReviewSchedulerState{Running: true, Reason: decision.Reason})
		runs++
		go func() {
			done <- worker(workerCtx)
		}()

		var workerErr error
		gateClosed := false
	monitor:
		for {
			select {
			case <-ctx.Done():
				cancel()
				<-done
				s.record(ReviewSchedulerState{Reason: "canceled"})
				return ctx.Err()
			case workerErr = <-done:
				break monitor
			case <-ticks:
				decision = CheckReviewGate(status(), s.configReader())
				if !decision.Run {
					cancel()
					gateClosed = true
					s.record(ReviewSchedulerState{Running: true, Paused: true, Reason: decision.Reason})
					workerErr = <-done
					break monitor
				}
			}
		}
		cancel()
		if err := ctx.Err(); err != nil {
			s.record(ReviewSchedulerState{Reason: "canceled"})
			return err
		}
		if gateClosed {
			s.record(ReviewSchedulerState{Paused: true, Reason: decision.Reason})
			if workerErr != nil && !errors.Is(workerErr, context.Canceled) {
				return workerErr
			}
		} else if workerErr != nil {
			s.record(ReviewSchedulerState{Reason: workerErr.Error()})
			return workerErr
		} else {
			s.record(ReviewSchedulerState{Reason: "idle"})
		}
		if s.MaxRuns > 0 && runs >= s.MaxRuns {
			if !gateClosed {
				s.record(ReviewSchedulerState{Reason: "completed"})
			}
			return nil
		}
		select {
		case <-ctx.Done():
			s.record(ReviewSchedulerState{Paused: gateClosed, Reason: "canceled"})
			return ctx.Err()
		case <-ticks:
		}
	}
}

func (s *ReviewScheduler) record(state ReviewSchedulerState) {
	state.CheckedAt = time.Now()
	s.mu.Lock()
	s.state = state
	s.mu.Unlock()
	if s.OnState != nil {
		s.OnState(state)
	}
}

func (s *ReviewScheduler) statusReader() func() common.SystemStatus {
	if s.Status != nil {
		return s.Status
	}
	return common.GetSystemStatus
}

func (s *ReviewScheduler) configReader() ReviewSchedulerConfig {
	if s.Config != nil {
		return s.Config()
	}
	return ReviewSchedulerConfig{CPUThreshold: ReviewDefaultCPUThreshold}
}

func (s *ReviewScheduler) pollInterval() time.Duration {
	if s.Interval > 0 {
		return s.Interval
	}
	return reviewSchedulerPollInterval
}
