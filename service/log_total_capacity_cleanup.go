package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	logTotalCapacitySweepInterval  = 1 * time.Minute
	logTotalCapacitySweepTimeout   = 5 * time.Minute
	logTotalCapacitySweepBatch     = 1000
	logTotalCapacitySweepDebounce  = 5 * time.Second
)

// StartLogTotalCapacityCleanup sweeps the combined log tables toward the
// configured total ceiling. Only the master node runs it; live writes nudge
// the sweeper through model.LogTotalCapacityPressureNotify() so a burst wakes
// cleanup instead of waiting for the next tick. Each call is bounded by the
// model's 1000-row batch cap, inter-batch yield and per-run time budget.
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
	ctx, cancel := context.WithTimeout(context.Background(), logTotalCapacitySweepTimeout)
	defer cancel()
	if err := model.MaintainLogTotalCapacity(ctx, common.GetTimestamp(), logTotalCapacitySweepBatch); err != nil {
		common.SysError(common.LogText("failed to maintain total log capacity: %s", err.Error()))
	}
}
