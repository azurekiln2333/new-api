package common

import "strings"

// secretMask replaces every sensitive value. It is the only mask written to
// storage; callers never keep the original value.
const secretMask = "***"

// MaskCredential masks a bearer credential for display. Anything short enough to
// be brute-forced or replayed is masked whole, so no prefix of a live secret is
// ever stored.
func MaskCredential(credential string) string {
	trimmed := strings.TrimSpace(credential)
	if trimmed == "" {
		return ""
	}
	parts := strings.Fields(trimmed)
	scheme := parts[0]
	switch strings.ToLower(scheme) {
	case "bearer", "basic", "digest", "token", "apikey", "api-key":
		if len(parts) > 1 {
			return scheme + " " + secretMask
		}
		return secretMask
	}
	return secretMask
}
