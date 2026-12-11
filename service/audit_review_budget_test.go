package service

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReviewBudgetClampsToHardCeiling proves a caller cannot raise the reviewer
// payload above the hard ceiling, and that a smaller provider limit wins.
func TestReviewBudgetClampsToHardCeiling(t *testing.T) {
	assert.Equal(t, ReviewDefaultTextBudget, ReviewBudgetRequest{}.EffectiveTextBudget())
	assert.Equal(t, ReviewMaxTextBudget, ReviewBudgetRequest{TextBudget: 1 << 30}.EffectiveTextBudget())
	assert.Equal(t, 4<<10, ReviewBudgetRequest{TextBudget: 1 << 30, ProviderTextLimit: 4 << 10}.EffectiveTextBudget())
	assert.Equal(t, ReviewDefaultTextBudget, ReviewBudgetRequest{TextBudget: -1}.EffectiveTextBudget())

	assert.Equal(t, 0, ReviewBudgetRequest{ContextTurns: -5}.EffectiveContextTurns())
	assert.Equal(t, ReviewMaxContextTurns, ReviewBudgetRequest{ContextTurns: 5000}.EffectiveContextTurns())
	assert.Equal(t, ReviewDefaultContextTurns, ReviewBudgetRequest{ContextTurns: ReviewDefaultContextTurns}.EffectiveContextTurns())
}

// TestReviewPayloadKeepsNewTurnsBeforeContext proves the new (unreviewed) turns
// are what the payload is for: they are kept whole when they fit, and a context
// message is capped so it cannot crowd them out.
func TestReviewPayloadKeepsNewTurnsBeforeContext(t *testing.T) {
	newText := strings.Repeat("n", 1000)
	contextText := strings.Repeat("c", 5000)
	turns := []ReviewInputTurn{
		{TurnSeq: 1, Turn: 1, Messages: []ReviewInputMessage{{Index: 0, Role: "user", Text: contextText}}},
		{TurnSeq: 2, Turn: 2, New: true, Messages: []ReviewInputMessage{{Index: 0, Role: "user", Text: newText}}},
	}
	payload := BuildReviewPayload(turns, ReviewBudgetRequest{TextBudget: 4000, ContextTurns: 4})

	require.Len(t, payload.Turns, 2)
	assert.False(t, payload.Turns[0].New)
	assert.True(t, payload.Turns[1].New)
	assert.Equal(t, newText, payload.Turns[1].Messages[0].Text, "the new turn is sent whole when it fits")
	assert.LessOrEqual(t, len(payload.Turns[0].Messages[0].Text), ReviewPriorTextBytes,
		"an earlier context message is capped so it cannot consume the new-turn budget")
	assert.True(t, payload.Turns[0].Messages[0].Truncated)
	assert.True(t, payload.Coverage.Truncated)
	assert.Contains(t, payload.Coverage.Reasons, ReviewReasonBudget)
	assert.LessOrEqual(t, payload.Coverage.UsedBytes, payload.Coverage.BudgetBytes)
	assert.EqualValues(t, 1, payload.Coverage.FromTurnSeq)
	assert.EqualValues(t, 2, payload.Coverage.ToTurnSeq)
}

// TestReviewPayloadPreviewsBulkyItems proves tool, file and media payloads are
// identified by a short preview instead of being sent whole, and that the cut
// never splits a rune.
func TestReviewPayloadPreviewsBulkyItems(t *testing.T) {
	huge := strings.Repeat("t", 40000)
	turns := []ReviewInputTurn{{TurnSeq: 1, Turn: 1, New: true, Messages: []ReviewInputMessage{
		{Index: 0, Role: "user", Text: "please read this file"},
		{Index: 1, Role: "tool", Kind: ReviewKindTool, Text: huge},
		{Index: 2, Role: "user", Kind: ReviewKindFile, Text: huge},
		{Index: 3, Role: "user", Kind: ReviewKindMedia, Text: strings.Repeat("图", 5000)},
	}}}
	payload := BuildReviewPayload(turns, ReviewBudgetRequest{TextBudget: 100000})

	require.Len(t, payload.Turns, 1)
	messages := payload.Turns[0].Messages
	require.Len(t, messages, 4)
	assert.Equal(t, "please read this file", messages[0].Text)
	for _, message := range messages[1:] {
		assert.LessOrEqual(t, len(message.Text), ReviewPreviewBytes,
			"a bulky item is a preview, not the whole payload")
		assert.True(t, message.Truncated)
	}
	assert.Contains(t, payload.Coverage.Reasons, ReviewReasonPreview)
	// The rune-safe cut must produce valid UTF-8.
	for _, message := range messages {
		assert.Equal(t, strings.ToValidUTF8(message.Text, ""), message.Text)
	}
	assert.Equal(t, len([]byte(messages[3].Text)), len(messages[3].Text))
}

// TestReviewPayloadOmitsWhatDoesNotFit proves a message that cannot fit at all is
// omitted and recorded, and never reported as reviewed.
func TestReviewPayloadOmitsWhatDoesNotFit(t *testing.T) {
	turns := []ReviewInputTurn{{TurnSeq: 1, Turn: 1, New: true, Messages: []ReviewInputMessage{
		{Index: 0, Role: "user", Text: strings.Repeat("a", 500)},
		{Index: 1, Role: "assistant", Text: strings.Repeat("b", 500)},
	}}}
	payload := BuildReviewPayload(turns, ReviewBudgetRequest{TextBudget: 60})

	require.Len(t, payload.Turns, 1)
	require.Len(t, payload.Turns[0].Messages, 1, "only what fits is sent")
	assert.Equal(t, 1, payload.Turns[0].Messages[0].Index, "the newest message is kept")
	assert.Equal(t, 1000, payload.Turns[0].SourceBytes, "the omitted size stays visible")
	assert.Contains(t, payload.Coverage.Reasons, ReviewReasonMessageOmitted)
	assert.True(t, payload.Coverage.Truncated)
	assert.LessOrEqual(t, payload.Coverage.UsedBytes, 60)
}

// TestReviewPayloadEmptyInput proves an empty run is not an error and reports a
// zero range.
func TestReviewPayloadEmptyInput(t *testing.T) {
	payload := BuildReviewPayload(nil, ReviewBudgetRequest{})
	assert.Empty(t, payload.Turns)
	assert.Zero(t, payload.Coverage.FromTurnSeq)
	assert.Zero(t, payload.Coverage.ToTurnSeq)
	assert.Zero(t, payload.Coverage.MessageCount)
}

// TestReviewGatePausesOnHighOrUnknownCPU proves the background worker starts only
// with a real, recent CPU reading below the threshold.
func TestReviewGatePausesOnHighOrUnknownCPU(t *testing.T) {
	config := ReviewSchedulerConfig{CPUThreshold: 60}
	now := time.Now()
	valid := common.SystemStatus{SampledAt: now, SampledEnabled: true, CPUSampled: true}

	high := valid
	high.CPUUsage = 61
	decision := CheckReviewGate(high, config)
	assert.False(t, decision.Run)
	assert.Equal(t, ReviewGateCPUHigh, decision.Reason)

	atThreshold := valid
	atThreshold.CPUUsage = 60
	assert.False(t, CheckReviewGate(atThreshold, config).Run, "pausing at the threshold leaves headroom instead of racing it")

	idle := valid
	idle.CPUUsage = 12
	decision = CheckReviewGate(idle, config)
	assert.True(t, decision.Run)
	assert.Equal(t, ReviewGateAllowed, decision.Reason)

	// No sample, a disabled monitor, and a stale sample all pause the worker.
	assert.Equal(t, ReviewGateCPUUnknown, CheckReviewGate(common.SystemStatus{}, config).Reason)
	disabled := valid
	disabled.SampledEnabled = false
	assert.False(t, CheckReviewGate(disabled, config).Run)
	stale := idle
	stale.SampledAt = now.Add(-2 * time.Minute)
	assert.Equal(t, ReviewGateCPUUnknown, CheckReviewGate(stale, config).Reason)

	// An unset threshold means the default, never "disabled": without a valid CPU
	// sample the worker still does not run.
	assert.Equal(t, ReviewGateCPUUnknown, CheckReviewGate(common.SystemStatus{}, ReviewSchedulerConfig{}).Reason)
	assert.False(t, CheckReviewGate(common.SystemStatus{}, ReviewSchedulerConfig{CPUThreshold: -1}).Run)
	zeroConfig := ReviewSchedulerConfig{}
	busy := valid
	busy.CPUUsage = float64(ReviewDefaultCPUThreshold)
	assert.Equal(t, ReviewGateCPUHigh, CheckReviewGate(busy, zeroConfig).Reason,
		"a zero threshold must still pause at the default threshold")
	assert.True(t, CheckReviewGate(idle, zeroConfig).Run)
}

// TestReviewSchedulerDefaultsLeaveRelayHeadroom proves the review gate pauses below
// the relay's own overload threshold, so review work cannot cause a customer
// rejection. Both values are asserted explicitly, not read from live settings a
// user can change.
func TestReviewSchedulerDefaultsLeaveRelayHeadroom(t *testing.T) {
	assert.Equal(t, ReviewDefaultCPUThreshold, DefaultReviewSchedulerConfig.CPUThreshold)
	assert.Greater(t, 90, ReviewDefaultCPUThreshold, "background review must pause before the relay refuses traffic")
	assert.Greater(t, ReviewMaxTextBudget, ReviewDefaultTextBudget)
}

func TestReviewPayloadBoundsTinyUTF8BudgetsAndCoverage(t *testing.T) {
	for _, budget := range []int{1, 2, 3, 4, 5, 60} {
		payload := BuildReviewPayload([]ReviewInputTurn{
			{TurnSeq: 1, Messages: []ReviewInputMessage{{Text: "earlier context"}}},
			{TurnSeq: 2, New: true, Messages: []ReviewInputMessage{{Text: strings.Repeat("图", 50)}}},
		}, ReviewBudgetRequest{TextBudget: budget})
		used := 0
		for _, turn := range payload.Turns {
			for _, message := range turn.Messages {
				used += len(message.Text)
				assert.Equal(t, message.Text, strings.ToValidUTF8(message.Text, ""))
			}
		}
		assert.LessOrEqual(t, used, budget)
		assert.Equal(t, used, payload.Coverage.UsedBytes)
		assert.True(t, payload.Coverage.Truncated)
		assert.Equal(t, len(payload.Turns), payload.Coverage.TurnCount)
		if len(payload.Turns) > 0 {
			assert.EqualValues(t, 2, payload.Coverage.FromTurnSeq)
			assert.EqualValues(t, 2, payload.Coverage.ToTurnSeq)
		} else {
			assert.Zero(t, payload.Coverage.FromTurnSeq)
			assert.Zero(t, payload.Coverage.ToTurnSeq)
		}
	}
}

func TestReviewPayloadPrioritizesNewMessagesAcrossTurns(t *testing.T) {
	payload := BuildReviewPayload([]ReviewInputTurn{
		{TurnSeq: 1, New: true, Messages: []ReviewInputMessage{{Text: "new"}}},
		{TurnSeq: 2, Messages: []ReviewInputMessage{{Text: strings.Repeat("c", 100)}}},
	}, ReviewBudgetRequest{TextBudget: 3, ContextTurns: 1})
	require.Len(t, payload.Turns, 1)
	assert.True(t, payload.Turns[0].New)
	assert.Equal(t, "new", payload.Turns[0].Messages[0].Text)
	assert.True(t, payload.Coverage.Truncated)
}

func TestReviewGateRejectsInvalidCPUAndThreshold(t *testing.T) {
	for _, usage := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1, 101} {
		assert.False(t, CheckReviewGate(idleStatus(usage), ReviewSchedulerConfig{}).Run)
	}
	assert.False(t, CheckReviewGate(idleStatus(70), ReviewSchedulerConfig{CPUThreshold: 1000}).Run)
}
