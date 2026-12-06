package request_plugin_setting

import (
	_ "embed"
	"strings"
)

//go:embed blocked_words_preset.txt
var blockedWordsPreset string

// BlockedWordsPreset returns the seed keywords in their original order and
// spelling, with blank lines and exact duplicate trimmed lines removed.
func BlockedWordsPreset() string {
	words := make([]string, 0)
	seen := make(map[string]struct{})
	for line := range strings.SplitSeq(blockedWordsPreset, "\n") {
		word := strings.TrimSpace(line)
		if word == "" {
			continue
		}
		if _, exists := seen[word]; exists {
			continue
		}
		seen[word] = struct{}{}
		words = append(words, word)
	}
	return strings.Join(words, "\n")
}
