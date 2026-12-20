package service

// ChannelWaitPendingForTest reports whether a live local queue entry exists
// for the channel. Tests use it to prove a request parked on the queue while a
// slot was held, instead of dispatching or failing immediately.
func ChannelWaitPendingForTest(channelID int) bool {
	localChannelWait.mu.Lock()
	defer localChannelWait.mu.Unlock()
	for _, entry := range localChannelWait.entries {
		if entry.ctx.Err() != nil {
			continue
		}
		for _, candidate := range entry.candidates {
			if candidate.ChannelID == channelID {
				return true
			}
		}
	}
	return false
}
