package common

import (
	"strings"
	"testing"
)

// Keep this fixture independent of helpers introduced by the optimization so
// the same benchmark can measure the baseline checkout.
func BenchmarkRequestContentBudget(b *testing.B) {
	for _, fixture := range []struct {
		name  string
		value string
	}{
		{name: "short", value: "Summarize the request in one sentence."},
		{name: "long_ascii", value: strings.Repeat("Read the source and check its behavior. ", 24*1024)},
		{name: "long_cjk", value: strings.Repeat("阅读源码并检查实际行为😀。", 24*1024)},
		{name: "long_escaped", value: strings.Repeat("<tag>\"quoted\" & \\path\n\t\u2028\u2029", 24*1024)},
		{name: "long_invalid_utf8", value: strings.Repeat("request \xff data \xe3\x81😀\n", 24*1024)},
	} {
		b.Run(fixture.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				budget := RequestContentDefaultMaxBytes
				truncated := false
				boundRequestContent(fixture.value, &budget, 0, &truncated)
			}
		})
	}
}
