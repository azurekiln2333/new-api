package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func idleStatus(cpu float64) common.SystemStatus {
	return common.SystemStatus{CPUUsage: cpu, SampledAt: time.Now(), SampledEnabled: true, CPUSampled: true}
}

func TestReviewSchedulerPausesWhileCPUBusyThenResumes(t *testing.T) {
	for _, name := range []string{"busy", "unknown", "disabled", "stale"} {
		t.Run(name, func(t *testing.T) {
			ticks := make(chan time.Time, 1)
			checks, runs := 0, 0
			var states []ReviewSchedulerState
			scheduler := &ReviewScheduler{
				ticks: ticks, MaxRuns: 1,
				Status: func() common.SystemStatus {
					checks++
					if checks > 1 {
						return idleStatus(10)
					}
					status := idleStatus(90)
					switch name {
					case "unknown":
						return common.SystemStatus{}
					case "disabled":
						status.SampledEnabled = false
					case "stale":
						status.SampledAt = time.Now().Add(-time.Hour)
					}
					return status
				},
				OnState: func(state ReviewSchedulerState) {
					states = append(states, state)
					if state.Paused {
						ticks <- time.Now()
					}
				},
			}
			require.NoError(t, scheduler.Run(t.Context(), func(context.Context) error {
				runs++
				return nil
			}))
			assert.Equal(t, 1, runs)
			require.NotEmpty(t, states)
			assert.True(t, states[0].Paused)
			assert.False(t, scheduler.State().Running)
			assert.Equal(t, "completed", scheduler.State().Reason)
			assert.False(t, scheduler.State().CheckedAt.IsZero())
		})
	}
}

func TestReviewSchedulerCancelsActiveWorkerWhenGateCloses(t *testing.T) {
	for _, name := range []string{"busy", "unknown", "disabled", "stale"} {
		t.Run(name, func(t *testing.T) {
			ticks := make(chan time.Time, 1)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			checks := 0
			workerStopped := make(chan struct{})
			scheduler := &ReviewScheduler{
				ticks: ticks,
				Status: func() common.SystemStatus {
					checks++
					status := idleStatus(10)
					if checks > 1 {
						switch name {
						case "busy":
							status.CPUUsage = 95
						case "unknown":
							return common.SystemStatus{}
						case "disabled":
							status.SampledEnabled = false
						case "stale":
							status.SampledAt = time.Now().Add(-time.Hour)
						}
					}
					return status
				},
				OnState: func(state ReviewSchedulerState) {
					if state.Paused {
						cancel()
					}
				},
			}
			err := scheduler.Run(ctx, func(workerCtx context.Context) error {
				ticks <- time.Now()
				<-workerCtx.Done()
				close(workerStopped)
				return workerCtx.Err()
			})
			require.ErrorIs(t, err, context.Canceled)
			select {
			case <-workerStopped:
			default:
				t.Fatal("Run returned before its canceled worker exited")
			}
			assert.False(t, scheduler.State().Running)
		})
	}
}

func TestReviewSchedulerRunLifecycle(t *testing.T) {
	ticks := make(chan time.Time, 4)
	scheduler := &ReviewScheduler{
		Status: func() common.SystemStatus { return idleStatus(5) }, MaxRuns: 2, ticks: ticks,
		OnState: func(state ReviewSchedulerState) {
			if state.Reason == "idle" {
				ticks <- time.Now()
			}
		},
	}
	for range 2 {
		runs := 0
		require.NoError(t, scheduler.Run(t.Context(), func(context.Context) error {
			// A second caller must not overlap an already active worker.
			assert.Error(t, scheduler.Run(t.Context(), func(context.Context) error {
				t.Error("overlapping worker started")
				return nil
			}))
			runs++
			return nil
		}))
		assert.Equal(t, 2, runs, "MaxRuns is per Run call")
		assert.False(t, scheduler.State().Running)
	}
}

func TestReviewSchedulerStopsOnWorkerError(t *testing.T) {
	failure := errors.New("review provider failed")
	scheduler := &ReviewScheduler{Status: func() common.SystemStatus { return idleStatus(5) }}
	err := scheduler.Run(t.Context(), func(context.Context) error { return failure })
	require.ErrorIs(t, err, failure)
	assert.False(t, scheduler.State().Running)
	assert.Equal(t, failure.Error(), scheduler.State().Reason)
}

func TestReviewSchedulerCarriesContextCancellationToWorker(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scheduler := &ReviewScheduler{Status: func() common.SystemStatus { return idleStatus(5) }, MaxRuns: 1}
	err := scheduler.Run(ctx, func(workerCtx context.Context) error {
		cancel()
		<-workerCtx.Done()
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, scheduler.State().Running)
}

func TestReviewSchedulerDefaultIgnoresMutableConfig(t *testing.T) {
	previous := DefaultReviewSchedulerConfig
	DefaultReviewSchedulerConfig.CPUThreshold = 100
	t.Cleanup(func() { DefaultReviewSchedulerConfig = previous })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scheduler := &ReviewScheduler{
		Status: func() common.SystemStatus { return idleStatus(70) },
		OnState: func(state ReviewSchedulerState) {
			if state.Paused {
				cancel()
			}
		},
	}
	err := scheduler.Run(ctx, func(context.Context) error {
		t.Error("mutable defaults bypassed the CPU gate")
		cancel()
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
}

func TestReviewSchedulerRejectsNilWorker(t *testing.T) {
	scheduler := &ReviewScheduler{Status: func() common.SystemStatus { return idleStatus(1) }}
	require.NoError(t, scheduler.Run(t.Context(), nil))
	assert.False(t, scheduler.State().Running)
}
