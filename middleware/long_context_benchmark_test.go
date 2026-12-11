package middleware

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/tokenkit"
)

// BenchmarkLongContextChannelSelect measures the real channel-selection entry
// point: the distributor's JSON body scan followed by the goal-turn
// classification that decides channel eligibility. Agent clients resend the
// whole conversation on every turn, so the long fixture is agent-shaped tool
// history at long-context size with no goal-turn descriptor, and it reports the
// exact tokenkit count so the work is described in tokens, not bytes alone.
//
// It calls only getModelFromJSONBody and
// service.ApplyGoalTurnConstraintFromRequest, which both exist on the baseline
// commit, so the same file runs unchanged against a baseline worktree and the
// two revisions are directly comparable.
func BenchmarkLongContextChannelSelect(b *testing.B) {
	previousMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	b.Cleanup(func() { gin.SetMode(previousMode) })
	for _, fixture := range []struct {
		name        string
		targetBytes int
	}{
		{name: "short_512_bytes", targetBytes: 512},
		{name: "long_context_600k_tokens", targetBytes: 2_500_000},
	} {
		b.Run(fixture.name, func(b *testing.B) {
			body, text := longContextChannelSelectBody(b, fixture.targetBytes)
			tokens := tokenkit.Count("gpt-4o", text)
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				// A fresh context per iteration keeps the scan cache and the
				// channel constraints from leaking across turns.
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
				if _, err := getModelFromJSONBody(c); err != nil {
					b.Fatal(err)
				}
				service.ApplyGoalTurnConstraintFromRequest(c)
				common.CleanupBodyStorage(c)
			}
			// A custom metric reported inside the loop is cleared by b.Loop, so
			// the token size of the fixture is reported once the run completes.
			b.ReportMetric(float64(tokens), "tokens/op")
		})
	}
}

// TestLongContextChannelSelectFixture keeps the benchmark honest: the short
// fixture stays near 512 bytes and the long one is real agent traffic whose
// tokenkit count reaches the long-context band production sees, not a run of
// one repeated paragraph that BPE compresses below that band.
func TestLongContextChannelSelectFixture(t *testing.T) {
	shortBody, shortText := longContextChannelSelectBody(t, 512)
	require.LessOrEqual(t, len(shortBody), 1024)
	require.Greater(t, len(shortText), 100)

	longBody, longText := longContextChannelSelectBody(t, 2_500_000)
	tokens := tokenkit.Count("gpt-4o", longText)
	require.GreaterOrEqual(t, len(longBody), 2_500_000)
	require.Greater(t, tokens, 500_000)
	require.Less(t, tokens, 700_000)
	t.Logf("LONG_CONTEXT_FIXTURE bytes=%d tokens=%d", len(longBody), tokens)
}

// longContextChannelSelectBody builds an OpenAI chat body whose conversation
// text reaches targetBytes, plus the text for token counting. The long fixture
// alternates operator prose with distinct tool history: a single repeated
// paragraph compresses under BPE and understates the prompt a real agent turn
// carries, while records that change every value, including Unicode, keep the
// token count at the long-context size the relay actually serves. The text
// avoids goal wording so the classification always falls through to the header.
func longContextChannelSelectBody(tb testing.TB, targetBytes int) ([]byte, string) {
	tb.Helper()
	const paragraph = "The relay node accepted the connection and forwarded the request upstream. " +
		"The operator reviewed the incident timeline and confirmed the queue drained normally. " +
		"A short note follows the summary so the model has context for the next step. "
	var content strings.Builder
	content.Grow(targetBytes + 512)
	if targetBytes <= 1024 {
		for content.Len() < targetBytes {
			content.WriteString(paragraph)
		}
	} else {
		for record := 0; content.Len() < targetBytes; record++ {
			content.WriteString(paragraph)
			fmt.Fprintf(&content, "tool_call_%d: read service/handler_%d.go\n", record, record%97)
			fmt.Fprintf(&content, "func handle_%d(ctx context.Context) error { return process(ctx, %d) }\n", record, record)
			fmt.Fprintf(&content, "tool_result: {\"row\":%d,\"status\":\"ok\",\"message\":\"审查通过 — café naïve 🙂 日本語 한국어\",\"path\":\"/api/models/%d\"}\n", record, record)
		}
	}
	text := content.String()
	body, err := common.Marshal(map[string]any{
		"model": "gpt-4o",
		"messages": []map[string]string{
			{"role": "system", "content": "Reply briefly and keep the working set small."},
			{"role": "user", "content": text},
		},
	})
	require.NoError(tb, err)
	return body, text
}
