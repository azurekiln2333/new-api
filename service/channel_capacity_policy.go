package service

import "context"

// FlushChannelCapacityDrains is retained for orderly-shutdown callers from the
// old rollout. Redis TIME and TTL alone own liveness; SQL boots are inert.
func FlushChannelCapacityDrains(context.Context) error { return nil }
