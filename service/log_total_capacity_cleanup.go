package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	logTotalCapacitySweepInterval = 1 * time.Minute
	logTotalCapacitySweepTimeout  = 5 * time.Minute
	// Usage that cannot drop below the limit keeps signalling pressure on every
	// write; the debounce keeps that from running sweeps back to back.
	logTotalCapacitySweepDebounce = 30 * time.Second
	// logTotalCapacityLockType reuses the system task per-type lock so only one
	// node runs the sweep; the lease is longer than the sweep timeout and is
	// released when the sweep finishes.
	logTotalCapacityLockType  = "log_total_capacity_cleanup"
	logTotalCapacityLockLease = 10 * time.Minute
)

// StartLogTotalCapacityCleanup sweeps the combined log tables toward the
// configured total ceiling. Only the master node runs it; live writes nudge
// the sweeper through model.LogTotalCapacityPressureNotify() so a burst wakes
// cleanup instead of waiting for the next tick. Each call is bounded by the
// model's row cap, inter-batch pause and per-run time budget.
func StartLogTotalCapacityCleanup() {
	if !common.IsMasterNode {
		return
	}
	go func() {
		sweepLogTotalCapacity()
		ticker := time.NewTicker(logTotalCapacitySweepInterval)
		defer ticker.Stop()
		pressure := model.LogTotalCapacityPressureNotify()
		lastPressure := time.Time{}
		for {
			select {
			case <-ticker.C:
				sweepLogTotalCapacity()
			case <-pressure:
				if !lastPressure.IsZero() && time.Since(lastPressure) < logTotalCapacitySweepDebounce {
					continue
				}
				sweepLogTotalCapacity()
				lastPressure = time.Now()
			}
		}
	}()
}

func sweepLogTotalCapacity() {
	if !common.IsMasterNode {
		return
	}
	lockedBy := common.NodeName
	acquired, err := model.AcquireSystemTaskTypeLock(logTotalCapacityLockType, lockedBy, common.GetTimestamp()+int64(logTotalCapacityLockLease.Seconds()))
	if err != nil {
		common.SysError(common.LogText("failed to acquire total log capacity lock: %s", err.Error()))
		return
	}
	if !acquired {
		return
	}
	defer func() {
		if err := model.ReleaseSystemTaskTypeLock(logTotalCapacityLockType, lockedBy); err != nil {
			common.SysError(common.LogText("failed to release total log capacity lock: %s", err.Error()))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), logTotalCapacitySweepTimeout)
	defer cancel()
	if err := model.MaintainLogTotalCapacity(ctx, common.GetTimestamp(), 0); err != nil {
		common.SysError(common.LogText("failed to maintain total log capacity: %s", err.Error()))
	}
}
