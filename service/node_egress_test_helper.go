package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// ClearNodeEgressProbeMemoryForTest drops this process's probe observations, the
// way a restart does, while leaving the shared Redis record intact. Handler
// tests use it to prove the list still shows the last result after a restart.
func ClearNodeEgressProbeMemoryForTest() {
	requireNodeEgressTestProcess()
	nodeEgressProbes.Lock()
	nodeEgressProbes.observations = map[nodeEgressProbeKey]NodeEgressProbeObservation{}
	nodeEgressProbes.Unlock()
}

// RunNodeEgressProbeRoundForTest runs one background round synchronously and
// returns how many targets started, so a handler test reads a finished round
// instead of racing a ticker.
func RunNodeEgressProbeRoundForTest() int {
	requireNodeEgressTestProcess()
	return refreshNodeEgressProbes(context.Background())
}

// RecordNodeEgressProbeForTest records one probe observation for a target, the
// way a finished round does, so a handler test can drive failure states without
// depending on a live network endpoint.
func RecordNodeEgressProbeForTest(instance *model.SystemInstance, info *SystemInstanceEgressInfo, observation NodeEgressProbeObservation) {
	requireNodeEgressTestProcess()
	if observation.CheckedAt == nil {
		now := common.GetTimestamp()
		observation.CheckedAt = &now
	}
	recordNodeEgressProbe(instance, info, observation, *observation.CheckedAt)
}

func requireNodeEgressTestProcess() {
	if !testing.Testing() {
		panic("node egress probe test helper called outside a test process")
	}
}
