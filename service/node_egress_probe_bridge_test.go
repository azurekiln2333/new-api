package service

// clearNodeEgressProbeMemoryForTest drops this process's probe memory the way a
// restart does, while leaving the shared record intact.
func clearNodeEgressProbeMemoryForTest() {
	nodeEgressProbes.Lock()
	nodeEgressProbes.observations = map[nodeEgressProbeKey]NodeEgressProbeObservation{}
	nodeEgressProbes.Unlock()
}
