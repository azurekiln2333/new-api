package service

import (
	"context"
	"strings"
)

// UpdateFingerprintBank downloads, verifies and adopts the published release.
// expectedDetector, when non-empty, binds the update to the release the
// administrator confirmed in the preceding check.
func UpdateFingerprintBank(ctx context.Context, expectedDetector string, actorID int) (FingerprintBankStatus, error) {
	fetcher := newFingerprintBankFetcher()
	if expectedDetector != "" {
		fetcher.expectedDetector = strings.ToLower(strings.TrimSpace(expectedDetector))
	}
	return fingerprintBankUpdate(ctx, fetcher, actorID)
}

// ResetFingerprintBank returns every instance to the built-in bank.
func ResetFingerprintBank(ctx context.Context) (FingerprintBankStatus, error) {
	return fingerprintBankReset(ctx)
}
