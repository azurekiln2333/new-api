package service

// ClearNodeEgressProbeMemoryForTest drops this process's probe observations, the
// way a restart does, while leaving the shared Redis record intact. Handler
// tests use it to prove the list still shows the last result after a restart.
func ClearNodeEgressProbeMemoryForTest() {
	nodeEgressProbes.Lock()
	nodeEgressProbes.observations = map[nodeEgressProbeKey]NodeEgressProbeObservation{}
	nodeEgressProbes.Unlock()
}

// WaitForNodeEgressProbeIdleForTest blocks until any in-flight background probe
// round has finished, so a test can stop the round before tearing down Redis.
func WaitForNodeEgressProbeIdleForTest() {
	for !nodeEgressProbeRefreshMu.TryLock() {
	}
	nodeEgressProbeRefreshMu.Unlock()
}
