package common

import (
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fixtures below use tokenkit and the existing baseline storage API,
// and stay inside the symbols the baseline checkout has, so the same file
// compiles and runs on an unmodified main worktree. Do not reference helpers
// introduced by the long-context optimization here.
//
// Every fixture is deterministic: identical bytes on every run, on both sides
// of a comparison. Each benchmark reports the real token count of the text a
// model tokenizes, measured with tokenkit for BenchTokenModel, so a before and
// after run reads per 600k-token request instead of per guessed token.

const (
	// BenchShortBodyBytes is the exact size of the short fixture.
	BenchShortBodyBytes = 512
	// BenchLongTargetBytes is the body size of a 600k-token agent request at
	// roughly 4 bytes per token.
	BenchLongTargetBytes = 2_500_000
	// BenchLongMessages is the number of conversation turns in the long
	// fixture: enough that no single member dominates.
	BenchLongMessages = 240
	// BenchConversations is the number of different long conversations the
	// mixed-load benchmark rotates through.
	BenchConversations = 10
	// BenchTokenModel is the model the fixture text is counted with.
	BenchTokenModel = "gpt-4o"
)

// benchFixture is one request body and the token count of the text it carries.
type benchFixture struct {
	name   string
	body   []byte
	tokens int
}

// benchTurnText is the text of one conversation turn: prose with the
// punctuation agents write, so its tokens per byte match real traffic.
func benchTurnText(conversation, index int) string {
	role := "the assistant"
	if index%2 == 1 {
		role = "the user"
	}
	return "turn " + strconv.Itoa(index) + " of conversation " + strconv.Itoa(conversation) +
		": " + role + " read the request path and confirm the answer. "
}

// benchShortRequest is one ordinary request of exactly BenchShortBodyBytes.
func benchShortRequest() benchFixture {
	const prefix = `{"model":"long-context-bench","stream":true,"messages":[{"role":"user","content":"`
	const suffix = `"}]}`
	fill := BenchShortBodyBytes - len(prefix) - len(suffix)
	text := strings.Repeat("summarize the failing test ", fill/26+1)[:fill]
	return benchFixture{name: "short", body: []byte(prefix + text + suffix), tokens: tokenkit.Count(BenchTokenModel, text)}
}

// benchLongConversation builds one chat conversation of about
// BenchLongTargetBytes bytes.
func benchLongConversation(conversation int) benchFixture {
	perMessage := BenchLongTargetBytes/BenchLongMessages + 1
	var body, text strings.Builder
	body.Grow(BenchLongTargetBytes + 4096)
	text.Grow(BenchLongTargetBytes)
	body.WriteString(`{"model":"long-context-bench","stream":true,"temperature":0.7,"max_tokens":4096,"messages":[`)
	for index := range BenchLongMessages {
		if index > 0 {
			body.WriteByte(',')
		}
		role := "assistant"
		if index%2 == 1 {
			role = "user"
		}
		turn := benchTurnText(conversation, index)
		content := strings.Repeat(turn, perMessage/len(turn)+1)[:perMessage]
		body.WriteString(`{"role":"` + role + `","content":[{"type":"text","text":`)
		body.WriteString(strconv.Quote(content))
		body.WriteString(`}]}`)
		text.WriteString(content)
	}
	body.WriteString(`],"tools":[{"type":"function","function":{"name":"read_file","description":"Read one file","parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}}]}`)
	return benchFixture{name: "2_5mb_600k", body: []byte(body.String()), tokens: tokenkit.Count(BenchTokenModel, text.String())}
}

// benchFixtures is the short fixture and, outside -short runs, the long one.
func benchFixtures(b *testing.B) []benchFixture {
	b.Helper()
	fixtures := []benchFixture{benchShortRequest()}
	if !testing.Short() {
		fixtures = append(fixtures, benchLongConversation(0))
	}
	return fixtures
}

// TestLongContextBenchmarkFixtures pins the fixtures the hosted comparison
// measures and logs their real token counts: the short one is one ordinary
// 512-byte request, the long one is an agent conversation of about 2.5 MB and
// about 600k tokens, and ten of them differ in every message. A fixture that
// drifts makes a before/after comparison meaningless.
func TestLongContextBenchmarkFixtures(t *testing.T) {
	short := benchShortRequest()
	require.Len(t, short.body, BenchShortBodyBytes)
	t.Logf("short fixture: %d bytes, %d tokens", len(short.body), short.tokens)
	long := benchLongConversation(0)
	assert.InDelta(t, BenchLongTargetBytes, len(long.body), float64(BenchLongTargetBytes)/10)
	t.Logf("long fixture: %d bytes, %d tokens", len(long.body), long.tokens)
	assert.GreaterOrEqual(t, long.tokens, 500_000)
	assert.LessOrEqual(t, long.tokens, 800_000)
	second := benchLongConversation(1)
	assert.NotEqual(t, long.body, second.body)
	assert.Contains(t, string(second.body), "turn 0 of conversation 1")
	assert.GreaterOrEqual(t, second.tokens, 500_000)
	assert.LessOrEqual(t, second.tokens, 800_000)
}

// BenchmarkLongContextBodyStorage measures how a body is stored and read back
// through the request body storage the relay already uses: creation from bytes,
// byte access, and an independent second reader.
func BenchmarkLongContextBodyStorage(b *testing.B) {
	for _, fixture := range benchFixtures(b) {
		b.Run(fixture.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(fixture.body)))
			probe := make([]byte, 1)
			for b.Loop() {
				storage, err := CreateBodyStorage(fixture.body)
				if err != nil {
					require.NoError(b, err)
				}
				_, err = storage.Bytes()
				if err != nil {
					require.NoError(b, err)
				}
				reader, err := storage.NewReader()
				if err != nil {
					require.NoError(b, err)
				}
				_, err = reader.Read(probe)
				if err != nil {
					require.NoError(b, err)
				}
				if err = reader.Close(); err != nil {
					require.NoError(b, err)
				}
				if err = storage.Close(); err != nil {
					require.NoError(b, err)
				}
			}
			b.ReportMetric(float64(fixture.tokens), "tokens")
		})
	}
}

// BenchmarkLongContextTopLevelFields measures the read of the few members
// routing, validation and pricing need, which is what the relay does before it
// forwards a body.
func BenchmarkLongContextTopLevelFields(b *testing.B) {
	paths := []string{"model", "stream", "temperature", "max_tokens", "n", "tools"}
	for _, fixture := range benchFixtures(b) {
		b.Run(fixture.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(fixture.body)))
			for b.Loop() {
				stored, err := CreateBodyStorage(fixture.body)
				if err != nil {
					require.NoError(b, err)
				}
				_, err = ReadBodyJSONFields(stored, paths...)
				if err != nil {
					require.NoError(b, err)
				}
				if err = stored.Close(); err != nil {
					require.NoError(b, err)
				}
			}
			b.ReportMetric(float64(fixture.tokens), "tokens")
		})
	}
}

// BenchmarkLongContextConversationDistinct measures ten long conversations
// whose every message differs, the mixed load a 2-core node carries. One
// request is measured per iteration and the conversation rotates, so ns/op is
// one 600k-token request. Repeated iterations revisit the ten fixtures.
func BenchmarkLongContextConversationDistinct(b *testing.B) {
	if testing.Short() {
		b.Skip("long-context fixtures are skipped in -short runs")
	}
	fixtures := make([]benchFixture, BenchConversations)
	for index := range fixtures {
		fixtures[index] = benchLongConversation(index)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(fixtures[0].body)))
	iteration := 0
	for b.Loop() {
		fixture := fixtures[iteration%len(fixtures)]
		iteration++
		storage, err := CreateBodyStorage(fixture.body)
		if err != nil {
			require.NoError(b, err)
		}
		_, err = storage.Bytes()
		if err != nil {
			require.NoError(b, err)
		}
		if err = storage.Close(); err != nil {
			require.NoError(b, err)
		}
	}
	b.ReportMetric(float64(fixtures[0].tokens), "tokens")
}
