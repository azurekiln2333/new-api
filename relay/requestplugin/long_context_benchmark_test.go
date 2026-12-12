package requestplugin

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These benchmarks measure the request plugin stages on long bodies with the
// built-in request-filter, the plugin production runs: the plugin.js shipped in
// plugins/tasks/request-filter, loaded as an administrator's upload would load
// it, in one enabled global instance whose config names two rules the fixture
// text does not hold.
//
// They only call symbols the baseline checkout has (Plan, Call, Run,
// jsplugin.DefaultRegistry, request_plugin_setting.Instance, tokenkit.Count),
// so the same file compiles and runs unchanged on an unmodified main worktree.
// Do not reference helpers introduced by the long-context optimization here.

const (
	// BenchTurns is the number of conversation turns in the long fixture.
	BenchTurns = 240
	// BenchLongTargetBytes is the body size of a 600k-token agent request.
	BenchLongTargetBytes = 2_500_000
	// BenchShortBodyBytes is the exact size of the short fixture.
	BenchShortBodyBytes = 512
	// BenchConversations is the number of different long conversations the
	// mixed-load benchmark rotates through.
	BenchConversations = 10
	// BenchTokenModel is the model the fixture token count is measured with.
	BenchTokenModel = "gpt-4o"
	// benchFilterInstance is the instance id the benchmarks place.
	benchFilterInstance = "rp_filter_bench"
	// benchFilterConfig names two rules no fixture text holds.
	benchFilterConfig = `{"rules":[{"id":"falcon","pattern":"project falcon"},{"id":"memo","pattern":"internal use only"}]}`
)

// benchFilterPlan loads the real plugins/tasks/request-filter/plugin.js into the
// default registry, as an uploaded plugin is, places one enabled global instance
// of it and asserts the plan resolves it: a plan that resolves no plugin would
// benchmark an empty path instead of the filter.
func benchFilterPlan(tb testing.TB) *Plan {
	tb.Helper()
	source, err := os.ReadFile(filepath.Join("..", "..", "plugins", "tasks", "request-filter", "plugin.js"))
	require.NoError(tb, err)
	plugin, err := jsplugin.DefaultRegistry.Register(string(source), jsplugin.Options{Key: "request-filter"})
	require.NoError(tb, err)
	tb.Cleanup(func() { require.NoError(tb, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key)) })
	require.Contains(tb, plugin.TransformHooks(), StageIngress)
	require.Contains(tb, plugin.TransformHooks(), StageEgress)
	validated, err := plugin.ValidateConfig([]byte(benchFilterConfig))
	require.NoError(tb, err)
	instance := request_plugin_setting.Instance{
		ID: benchFilterInstance, Name: "request filter", Plugin: "request-filter",
		Enabled: true, Global: true, Config: validated,
	}
	plan := newPlanOf([]request_plugin_setting.Instance{instance})
	require.NotNil(tb, plan)
	scoped := plan.scope(StageIngress, "", "long-context-bench", 0, nil)
	require.Len(tb, scoped, 1)
	require.Equal(tb, benchFilterInstance, scoped[0].ID)
	return plan
}

// benchFixture is one request body and the real token count of its text.
type benchFixture struct {
	name  string
	body  []byte
	token int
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

// benchLongFixture builds one 600k-token chat conversation with the real token
// count of its message text.
func benchLongFixture(conversation int) benchFixture {
	perMessage := BenchLongTargetBytes/BenchTurns + 1
	var body, text strings.Builder
	body.Grow(BenchLongTargetBytes + 4096)
	text.Grow(BenchLongTargetBytes)
	body.WriteString(`{"model":"long-context-bench","stream":true,"messages":[`)
	for index := range BenchTurns {
		if index > 0 {
			body.WriteByte(',')
		}
		role := "assistant"
		if index%2 == 1 {
			role = "user"
		}
		turn := benchTurnText(conversation, index)
		content := strings.Repeat(turn, perMessage/len(turn)+1)[:perMessage]
		body.WriteString(`{"role":"` + role + `","content":[{"type":"text","text":` + strconv.Quote(content) + `}]}`)
		text.WriteString(content)
	}
	body.WriteString(`],"tools":[{"type":"function","function":{"name":"read_file","parameters":{"type":"object"}}}]}`)
	return benchFixture{name: "2_5mb_600k", body: []byte(body.String()), token: tokenkit.Count(BenchTokenModel, text.String())}
}

// benchShortFixture is one ordinary request of exactly BenchShortBodyBytes.
func benchShortFixture() benchFixture {
	const prefix = `{"model":"long-context-bench","stream":true,"messages":[{"role":"user","content":"`
	const suffix = `"}]}`
	fill := BenchShortBodyBytes - len(prefix) - len(suffix)
	text := strings.Repeat("summarize the failing test ", fill/26+1)[:fill]
	return benchFixture{name: "short", body: []byte(prefix + text + suffix), token: tokenkit.Count(BenchTokenModel, text)}
}

// benchRunStage runs one stage and asserts the instance really ran: exactly one
// step of the placed instance, action continue, no failure and no record entry,
// because the fixture text holds neither configured rule.
func benchRunStage(tb testing.TB, plan *Plan, stage string, body []byte) {
	tb.Helper()
	outcome := plan.Run(tb.Context(), Call{
		Stage: stage, Format: "openai", Path: "/v1/chat/completions", Model: "long-context-bench",
		Body: body,
	})
	if outcome.Failed != nil || outcome.Rejected != nil || len(outcome.Steps) != 1 {
		require.FailNowf(tb, "request-filter stage did not continue", "stage=%s outcome=%+v", stage, outcome)
	}
	step := outcome.Steps[0]
	if step.Instance != benchFilterInstance || step.Stage != stage || step.Action != "continue" || step.Error != "" || len(outcome.Record) != 0 {
		require.FailNowf(tb, "unexpected request-filter audit", "stage=%s step=%+v record=%+v", stage, step, outcome.Record)
	}
}

// TestLongContextBenchmarkFixtures pins the fixtures and proves the plan runs
// the built-in request-filter on them.
func TestLongContextBenchmarkFixtures(t *testing.T) {
	short := benchShortFixture()
	require.Len(t, short.body, BenchShortBodyBytes)
	long := benchLongFixture(0)
	assert.InDelta(t, BenchLongTargetBytes, len(long.body), float64(BenchLongTargetBytes)/10)
	t.Logf("long fixture: %d bytes, %d tokens", len(long.body), long.token)
	assert.GreaterOrEqual(t, long.token, 500_000)
	assert.LessOrEqual(t, long.token, 800_000)
	second := benchLongFixture(1)
	assert.NotEqual(t, long.body, second.body)
	assert.Contains(t, string(second.body), "turn 0 of conversation 1")
	assert.GreaterOrEqual(t, second.token, 500_000)
	assert.LessOrEqual(t, second.token, 800_000)

	plan := benchFilterPlan(t)
	benchRunStage(t, plan, StageIngress, long.body)
	benchRunStage(t, plan, StageEgress, long.body)
	benchRunStage(t, newPlanOf(plan.instances), StageIngress, short.body)

	// The fixture is clean for the placed rules, and the same plan rejects text
	// a rule names: the measured path really consults the rules.
	blocked := []byte(`{"model":"long-context-bench","messages":[{"role":"user","content":"project falcon"}]}`)
	outcome := newPlanOf(plan.instances).Run(t.Context(), Call{Stage: StageIngress, Format: "openai", Path: "/v1/chat/completions", Model: "long-context-bench", Body: blocked})
	require.Nil(t, outcome.Failed)
	require.NotNil(t, outcome.Rejected)
	assert.Equal(t, "request_filtered", outcome.Rejected.Code)
	require.Len(t, outcome.Steps, 1)
	assert.Equal(t, benchFilterInstance, outcome.Steps[0].Instance)
	assert.Equal(t, "reject", outcome.Steps[0].Action)
	assert.Equal(t, "falcon", outcome.Steps[0].RuleID)
}

// BenchmarkLongContextIngress measures the ingress stage on a long
// conversation: the body the built-in filter reads and the JavaScript call it
// makes over every message.
func BenchmarkLongContextIngress(b *testing.B) {
	plan := benchFilterPlan(b)
	fixtures := []benchFixture{benchShortFixture()}
	if !testing.Short() {
		fixtures = append(fixtures, benchLongFixture(0))
	}
	for _, fixture := range fixtures {
		b.Run(fixture.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(fixture.body)))
			for b.Loop() {
				benchRunStage(b, newPlanOf(plan.instances), StageIngress, fixture.body)
			}
			b.ReportMetric(float64(fixture.token), "tokens")
		})
	}
}

// BenchmarkLongContextIngressThenEgress measures both stages of one turn, the
// cost production pays today: request-filter exports ingress and egress, so the
// same conversation is scanned twice.
func BenchmarkLongContextIngressThenEgress(b *testing.B) {
	plan := benchFilterPlan(b)
	fixtures := []benchFixture{benchShortFixture()}
	if !testing.Short() {
		fixtures = append(fixtures, benchLongFixture(0))
	}
	for _, fixture := range fixtures {
		b.Run(fixture.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(fixture.body)))
			for b.Loop() {
				requestPlan := newPlanOf(plan.instances)
				benchRunStage(b, requestPlan, StageIngress, fixture.body)
				benchRunStage(b, requestPlan, StageEgress, fixture.body)
			}
			b.ReportMetric(float64(fixture.token), "tokens")
		})
	}
}

// BenchmarkLongContextTenDistinctConversations measures ten long conversations
// whose every message differs, the mixed load a 2-core node carries. One
// request is measured per iteration and the conversation rotates, so ns/op is
// one 600k-token request. Repeated iterations revisit the ten fixtures.
func BenchmarkLongContextTenDistinctConversations(b *testing.B) {
	plan := benchFilterPlan(b)
	if testing.Short() {
		b.Skip("long-context fixtures are skipped in -short runs")
	}
	fixtures := make([]benchFixture, BenchConversations)
	for index := range fixtures {
		fixtures[index] = benchLongFixture(index)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(fixtures[0].body)))
	iteration := 0
	for b.Loop() {
		fixture := fixtures[iteration%len(fixtures)]
		iteration++
		benchRunStage(b, newPlanOf(plan.instances), StageIngress, fixture.body)
	}
	b.ReportMetric(float64(fixtures[0].token), "tokens")
}
