package tokenkit

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tiktoken-go/tokenizer"
	"github.com/tiktoken-go/tokenizer/codec"
)

func TestCountCompatibilityCorpus(t *testing.T) {
	fixtures := []struct {
		name   string
		text   string
		pieces []string
	}{
		{name: "empty"},
		{name: "plain", text: "hello world"},
		{name: "contractions", text: "I'm reviewing it. We'll preserve it; they're ready. 'RE 'S"},
		{name: "unicode", text: "你好，世界！日本語 한국어 café é Ελληνικά Русский 🙂 👩‍💻\r\n"},
		{name: "tool_history", text: tokenizerAgentHistory(7, 64)},
		{name: "invalid_utf8", text: "a\xff\xfeb\xed\xa0\x80c\xe8\x96é"},
		{name: "symbols", text: strings.Repeat("=-*#/\\|_.:;", 15)},
		{name: "merge_ties", text: strings.Repeat("abababa", 128)},
		{name: "before_heap_boundary", text: strings.Repeat("a", 95)},
		{name: "at_heap_boundary", text: strings.Repeat("a", 96)},
		{name: "after_heap_boundary", text: strings.Repeat("a", 97)},
		{name: "before_run_cut", text: strings.Repeat("a", 1023)},
		{name: "at_run_cut", text: strings.Repeat("a", 1024)},
		{
			name:   "after_run_cut",
			text:   strings.Repeat("a", 1025),
			pieces: []string{strings.Repeat("a", 1024), "a"},
		},
		{
			name:   "multibyte_run_cut",
			text:   strings.Repeat("界", 343),
			pieces: []string{strings.Repeat("界", 342), "界"},
		},
		{
			name:   "whitespace_run_cut",
			text:   "a" + strings.Repeat(" ", 1025) + "b",
			pieces: []string{"a" + strings.Repeat(" ", 1024), " b"},
		},
		{
			name:   "cut_then_tool_history",
			text:   strings.Repeat("=", 1025) + "\n" + tokenizerAgentHistory(9, 64),
			pieces: []string{strings.Repeat("=", 1024), "=\n" + tokenizerAgentHistory(9, 64)},
		},
	}
	for _, encoding := range []struct {
		model string
		codec tokenizer.Codec
	}{
		{model: "gpt-6.1-sol", codec: codec.NewO200kBase()},
		{model: "gpt-4", codec: codec.NewCl100kBase()},
	} {
		t.Run(encoding.model, func(t *testing.T) {
			for _, fixture := range fixtures {
				t.Run(fixture.name, func(t *testing.T) {
					pieces := fixture.pieces
					if pieces == nil {
						pieces = []string{fixture.text}
					}
					want := 0
					digest := sha256.New()
					for _, piece := range pieces {
						ids, _, err := encoding.codec.Encode(piece)
						require.NoError(t, err)
						encodedCount, err := encoding.codec.Count(piece)
						require.NoError(t, err)
						assert.Len(t, ids, encodedCount)
						want += len(ids)
						for _, id := range ids {
							var value [8]byte
							binary.LittleEndian.PutUint64(value[:], uint64(id))
							_, err := digest.Write(value[:])
							require.NoError(t, err)
						}
					}
					got := Count(encoding.model, fixture.text)
					assert.Equal(t, want, got)
					// Hosted baseline/candidate comparison checks these records
					// byte-for-byte, including each exact token sequence digest.
					t.Logf("COUNT_COMPAT model=%s fixture=%s count=%d ids_sha256=%x", encoding.model, fixture.name, got, digest.Sum(nil))
				})
			}
		})
	}
}

// These fixtures and the benchmark use only Count's existing public contract so
// the hosted comparison can copy this file unchanged onto the baseline commit.
func BenchmarkCount(b *testing.B) {
	fixtures := []struct {
		name  string
		texts []string
	}{
		{
			name:  "short",
			texts: []string{"Please review func lookup(id string) (Record, error) and preserve the existing billing behavior. 你好，🙂。"},
		},
		{
			name:  "long_ascii",
			texts: []string{strings.Repeat("Review the change, preserve the request contract, and report the exact regression evidence.\n", 32768)},
		},
		{
			name:  "long_cjk",
			texts: []string{strings.Repeat("请检查请求处理、模型选择、错误返回与计费记录；已有功能需要保留。\n", 24576)},
		},
		{
			name:  "long_code_tool",
			texts: []string{tokenizerAgentHistory(0, 8192)},
		},
		{
			name: "long_unicode_distinct",
			texts: []string{
				tokenizerAgentHistory(1, 8192),
				tokenizerAgentHistory(2, 8192),
				tokenizerAgentHistory(3, 8192),
				tokenizerAgentHistory(4, 8192),
			},
		},
		{
			name:  "long_unbroken_run",
			texts: []string{strings.Repeat("超长上下文", 131072)},
		},
	}
	for _, model := range []string{"gpt-6.1-sol", "gpt-4", "claude-opus-5-5"} {
		b.Run(model, func(b *testing.B) {
			for _, fixture := range fixtures {
				b.Run(fixture.name, func(b *testing.B) {
					// Initialize each encoding before timing. Unlike a token-result
					// cache, its immutable vocabulary is reused in production too.
					totalBytes, totalTokens := 0, 0
					for _, text := range fixture.texts {
						totalBytes += len(text)
						totalTokens += Count(model, text)
					}
					b.SetBytes(int64(totalBytes / len(fixture.texts)))
					b.ReportAllocs()
					b.ResetTimer()
					i := 0
					for b.Loop() {
						_ = Count(model, fixture.texts[i%len(fixture.texts)])
						i++
					}
					b.ReportMetric(float64(totalTokens)/float64(len(fixture.texts)), "tokens/op")
				})
			}
		})
	}
}

// Build line-oriented code/tool history, not a single synthetic BPE run. The
// distinct variants change values throughout the request, including Unicode,
// rather than measuring only repeated calls with an identical input string.
func tokenizerAgentHistory(variant, records int) string {
	var text strings.Builder
	text.Grow(records * 224)
	for i := range records {
		fmt.Fprintf(&text, "tool_call_%d_%d: read service/handler_%d.go\nfunc handle_%d(ctx context.Context) error { return process(ctx, %d) }\n", variant, i, i%97, i, variant+i)
		fmt.Fprintf(&text, "tool_result: {\"row\":%d,\"status\":\"ok\",\"message\":\"审查通过 — café naïve é 🙂 日本語 한국어\",\"path\":\"/api/models/%d\"}\n", i, variant*100000+i)
	}
	return text.String()
}
