//go:build mihomo_real_engine

package service

import (
	"testing"
)

// Placeholder owned by p4V: the real mihomo CI smoke test lands here with
// build tag mihomo_real_engine. Stages 1 and 2 only require this file to exist
// so the tag compiles.
func TestRealMihomoPlaceholder(t *testing.T) {
	t.Skip("p4V owns the real-engine CI test")
}
