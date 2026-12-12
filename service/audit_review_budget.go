package service

import (
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

// Review payload policy. The async session review is fed from the raw request
// store, so this file only decides what part of one session turn range is sent to
// the reviewer model. It reads no store and calls no model.
const (
	// ReviewDefaultTextBudget bounds the text sent for one review run. It stays
	// below ReviewMaxTextBudget so the gateway, not the reviewer provider, decides
	// the ceiling.
	ReviewDefaultTextBudget = 96 << 10
	// ReviewMaxTextBudget is the largest budget a caller may request. The sync
	// reviewer host already bounds its own input, and this keeps the async run
	// under the same ceiling instead of inventing a larger one.
	ReviewMaxTextBudget = 128 << 10
	// ReviewDefaultContextTurns is the number of preceding turns reported as
	// metadata for orientation. Context text is only sent while budget remains.
	ReviewDefaultContextTurns = 8
	// ReviewMaxContextTurns caps the requested context window.
	ReviewMaxContextTurns = 50
	// ReviewPreviewBytes bounds one tool, file or media item: a review needs to
	// know what the item is, not to read a whole dump.
	ReviewPreviewBytes = 512
	// ReviewPriorTextBytes bounds one preceding user/assistant message included
	// as context, so an old giant turn cannot consume the new-message budget.
	ReviewPriorTextBytes = 2 << 10
)

// Truncation and omission reasons recorded in the coverage note. They are fixed
// strings because they are rendered in the review record.
const (
	ReviewReasonBudget         = "budget"
	ReviewReasonPreview        = "preview"
	ReviewReasonProviderLimit  = "provider_limit"
	ReviewReasonMessageOmitted = "message_omitted"
	// ReviewReasonTurnIncomplete marks an unreviewed turn the run could not cover
	// whole: either it was withheld, or it was sent with a message cut. An operator
	// can then tell a complete review of a smaller range from a partial one.
	ReviewReasonTurnIncomplete = "turn_incomplete"
)

// ReviewMessageKind separates ordinary conversation text from bulky payloads
// that only need identification.
type ReviewMessageKind string

const (
	ReviewKindMessage ReviewMessageKind = ""
	ReviewKindTool    ReviewMessageKind = "tool"
	ReviewKindFile    ReviewMessageKind = "file"
	ReviewKindMedia   ReviewMessageKind = "media"
)

// ReviewInputMessage is one message the reviewer would see.
type ReviewInputMessage struct {
	Index int
	Role  string
	Kind  ReviewMessageKind
	Text  string
}

// ReviewInputTurn is one stored session turn.
type ReviewInputTurn struct {
	TurnSeq int64
	Turn    int
	// New marks the turn range the cursor has not reviewed yet. Those messages
	// are the reason this run exists and are kept before any context text.
	New      bool
	Messages []ReviewInputMessage
}

// ReviewPayloadMessage is the budgeted form of one input message.
type ReviewPayloadMessage struct {
	Index     int
	Role      string
	Kind      ReviewMessageKind
	Text      string
	Truncated bool
}

// ReviewPayloadTurn is the budgeted form of one turn. SourceBytes is the size of
// the stored text so a reviewer can tell how much it did not see.
type ReviewPayloadTurn struct {
	TurnSeq     int64
	Turn        int
	New         bool
	SourceBytes int
	Messages    []ReviewPayloadMessage
}

// ReviewPayloadCoverage states exactly what the reviewer received. Uncovered
// content is never described as reviewed.
type ReviewPayloadCoverage struct {
	// FromTurnSeq and ToTurnSeq span every turn in the payload, context included,
	// so a reader can see the window the model was shown.
	FromTurnSeq int64
	ToTurnSeq   int64
	// TurnCount and MessageCount describe the payload, not the stored range.
	TurnCount    int
	MessageCount int
	// BudgetBytes is the ceiling and UsedBytes what the payload spent.
	BudgetBytes int
	UsedBytes   int
	// ReviewedTurns is the number of turns in ReviewedTurnPrefix: the only part of
	// the range a cursor may cross. Context turns are never counted.
	ReviewedTurns int
	// UnreviewedTurns counts turns of the range not covered whole, whether withheld
	// by the budget or sent with a message cut. A run that sends the oldest turns
	// and drops the newest is incomplete, not truncation-free.
	UnreviewedTurns int
	// Truncated says content this run was meant to carry reached the reviewer
	// shortened, dropped, or not at all.
	Truncated bool
	// Reasons names every way the run was shortened.
	Reasons []string
}

// ReviewPayload is one bounded review request.
type ReviewPayload struct {
	Turns    []ReviewPayloadTurn
	Coverage ReviewPayloadCoverage
}

// ReviewedTurnPrefix returns the turns of the payload that were reviewed
// completely, in append order, always marked New. It is the boundary the cursor
// may cross: the first turn of the range that is absent, cut, or short of a
// message ends the prefix, so no turn is skipped while the cursor moves past it.
// Turns before the range are context and are never part of it.
func (p ReviewPayload) ReviewedTurnPrefix(turns []ReviewInputTurn) []ReviewInputTurn {
	firstNew := reviewRangeStart(turns)
	if firstNew < 0 {
		return nil
	}
	covered := make(map[int64]ReviewPayloadTurn, len(p.Turns))
	for _, turn := range p.Turns {
		covered[turn.TurnSeq] = turn
	}
	prefix := make([]ReviewInputTurn, 0, len(turns)-firstNew)
	for _, turn := range turns[firstNew:] {
		budgeted, present := covered[turn.TurnSeq]
		if !present || !auditReviewTurnFullyCovered(turn, budgeted) {
			break
		}
		// The prefix is the reviewed part of the range, so it is marked reviewed
		// even when the source reader left New unset on a turn that append order puts
		// inside the range. A consumer must never mistake it for context.
		reviewed := turn
		reviewed.New = true
		prefix = append(prefix, reviewed)
	}
	return prefix
}

// reviewRangeStart returns the index of the first unreviewed turn, or -1 when
// none is flagged. Append order decides the rest of the range: everything from
// this index onward is unreviewed, even if a reader left New unset on a later
// turn. Treating such a turn as context would let a run drop unreviewed content
// without saying so.
func reviewRangeStart(turns []ReviewInputTurn) int {
	for index, turn := range turns {
		if turn.New {
			return index
		}
	}
	return -1
}

// auditReviewTurnFullyCovered reports whether every non-empty source message of a
// turn reached the reviewer untruncated. An empty message carries no content to
// review, so leaving it out does not make the turn partially reviewed.
func auditReviewTurnFullyCovered(source ReviewInputTurn, budgeted ReviewPayloadTurn) bool {
	received := make(map[int]ReviewPayloadMessage, len(budgeted.Messages))
	for _, message := range budgeted.Messages {
		received[message.Index] = message
	}
	for _, message := range source.Messages {
		if message.Text == "" {
			continue
		}
		sent, present := received[message.Index]
		if !present || sent.Truncated || sent.Text == "" {
			return false
		}
	}
	return true
}

// ReviewBudgetRequest is the caller's intent. Both bounds are clamped, never
// trusted: a caller cannot raise the ceiling above ReviewMaxTextBudget.
type ReviewBudgetRequest struct {
	TextBudget int
	// ContextTurns is how many preceding turns may be sent for orientation.
	ContextTurns int
	// ProviderTextLimit is the reviewer model's own input limit when known; a
	// smaller provider limit always wins over the configured budget.
	ProviderTextLimit int
}

// EffectiveTextBudget returns the byte budget this request may use, after
// clamping to the hard ceiling and to the provider limit.
func (r ReviewBudgetRequest) EffectiveTextBudget() int {
	budget := r.TextBudget
	if budget <= 0 {
		budget = ReviewDefaultTextBudget
	}
	if budget > ReviewMaxTextBudget {
		budget = ReviewMaxTextBudget
	}
	if r.ProviderTextLimit > 0 && r.ProviderTextLimit < budget {
		budget = r.ProviderTextLimit
	}
	return budget
}

// EffectiveContextTurns returns the context window this request may use.
func (r ReviewBudgetRequest) EffectiveContextTurns() int {
	turns := r.ContextTurns
	if turns < 0 {
		turns = 0
	}
	if turns > ReviewMaxContextTurns {
		turns = ReviewMaxContextTurns
	}
	return turns
}

// BuildReviewPayload assembles one bounded review request. The unreviewed range
// is filled from the cursor forward, oldest turn first, so the payload is always
// the prefix the cursor can actually cross: a newest-first fill would send the
// tail of a long range, leave the contiguous prefix empty, and re-review the same
// tail forever without ever advancing. Context text then comes from the turns
// immediately before that prefix, newest first, out of a reserved share of the
// budget. Bulky items are reduced to an identified preview, long text is cut on a
// UTF-8 boundary, and the coverage note records the real range and every reason
// something was shortened or dropped.
//
// Everything at or after the first unreviewed turn belongs to the range by
// append order, whatever the reader marked on it. A turn the budget cannot hold
// ends the range, and the turns left unreviewed are counted in UnreviewedTurns: a
// run that sends the oldest turns whole and silently drops the newest ones has not
// reviewed the range, and must not report it as truncation-free.
func BuildReviewPayload(turns []ReviewInputTurn, request ReviewBudgetRequest) ReviewPayload {
	budget := request.EffectiveTextBudget()
	payload := ReviewPayload{Coverage: ReviewPayloadCoverage{BudgetBytes: budget}}
	remaining := budget
	chosen := make([]bool, len(turns))
	selected := make([]ReviewPayloadTurn, len(turns))

	// firstNew is the first unreviewed turn. Without one there is no range to
	// review, so only recent context is gathered.
	firstNew := reviewRangeStart(turns)
	if firstNew < 0 {
		firstNew = len(turns)
	}

	// Reserve part of the budget for context, but never more than a quarter, so
	// the reviewed work always keeps three quarters of it.
	contextTurns := request.EffectiveContextTurns()
	contextReserve := min(remaining/4, contextTurns*ReviewPriorTextBytes)
	newBudget := remaining - contextReserve

	// Fill the unreviewed range oldest first. The first turn that cannot be sent
	// whole ends the range: adding a later turn would spend budget on content the
	// cursor cannot reach yet, and every turn left after it is counted as omitted.
	for index := firstNew; index < len(turns); index++ {
		turn := turns[index]
		// Append order makes every turn at or after the first unreviewed one part of
		// the range, even when a reader left New unset on it. Treating such a turn as
		// context would let the run drop unreviewed content without saying so.
		turn.New = true
		budgeted, used, complete := budgetReviewTurn(turn, 0, newBudget, &payload.Coverage)
		if len(turn.Messages) == 0 {
			// A turn with no stored message carries no content, so it is covered by
			// definition. Skipping it would break the contiguous prefix and stall the
			// cursor forever behind a turn that has nothing to review.
			selected[index] = budgeted
			chosen[index] = true
			continue
		}
		if len(budgeted.Messages) == 0 {
			break
		}
		selected[index] = budgeted
		chosen[index] = true
		newBudget -= used
		remaining -= used
		// A turn whose messages were all cut, or that had to omit one, was not
		// reviewed whole. It is still sent, so the reviewer can judge the boundary,
		// but the cursor stays below it.
		if !complete {
			break
		}
	}

	// Context is the turns immediately before the reviewed range, newest first,
	// capped per message so an old giant turn cannot crowd out the range itself.
	// Everything before firstNew is context by position, so no unreviewed turn can
	// be relabelled as context to hide it.
	for index := firstNew - 1; index >= 0 && contextTurns > 0; index-- {
		turn := turns[index]
		budgeted, used, _ := budgetReviewTurn(turn, ReviewPriorTextBytes, remaining, &payload.Coverage)
		if len(budgeted.Messages) == 0 {
			continue
		}
		selected[index] = budgeted
		chosen[index] = true
		remaining -= used
		contextTurns--
	}

	for index, turn := range selected {
		if !chosen[index] {
			continue
		}
		if len(payload.Turns) == 0 {
			payload.Coverage.FromTurnSeq = turn.TurnSeq
		}
		payload.Coverage.ToTurnSeq = turn.TurnSeq
		payload.Coverage.MessageCount += len(turn.Messages)
		payload.Turns = append(payload.Turns, turn)
	}
	payload.Coverage.TurnCount = len(payload.Turns)
	payload.Coverage.UsedBytes = budget - remaining
	// ReviewedTurns is derived from the same prefix rule the cursor uses, so a run
	// cannot report one set of reviewed turns and advance over another.
	reviewed := payload.ReviewedTurnPrefix(turns)
	payload.Coverage.ReviewedTurns = len(reviewed)
	payload.Coverage.UnreviewedTurns = max((len(turns)-firstNew)-len(reviewed), 0)
	if payload.Coverage.UnreviewedTurns > 0 {
		payload.Coverage.Truncated = true
		payload.Coverage.Reasons = appendReason(payload.Coverage.Reasons, ReviewReasonTurnIncomplete)
	}
	if payload.Coverage.Truncated && request.ProviderTextLimit > 0 && budget == request.ProviderTextLimit {
		payload.Coverage.Reasons = appendReason(payload.Coverage.Reasons, ReviewReasonProviderLimit)
	}
	return payload
}

// budgetReviewTurn spends at most remaining bytes on one turn and reports whether
// every message of that turn was included untruncated. Messages are budgeted
// newest first so a turn that does not fit keeps its most recent content, then
// restored to chronological order.
func budgetReviewTurn(turn ReviewInputTurn, messageLimit, remaining int, coverage *ReviewPayloadCoverage) (ReviewPayloadTurn, int, bool) {
	budgeted := ReviewPayloadTurn{TurnSeq: turn.TurnSeq, Turn: turn.Turn, New: turn.New}
	for _, message := range turn.Messages {
		budgeted.SourceBytes += len(message.Text)
	}
	used := 0
	complete := true
	for messageIndex := len(turn.Messages) - 1; messageIndex >= 0; messageIndex-- {
		message := turn.Messages[messageIndex]
		text, truncated, reason := reviewMessageText(message, messageLimit, remaining-used)
		if truncated {
			coverage.Truncated = true
			coverage.Reasons = appendReason(coverage.Reasons, reason)
		}
		if text == "" && message.Text != "" {
			coverage.Reasons = appendReason(coverage.Reasons, ReviewReasonMessageOmitted)
			complete = false
			continue
		}
		if truncated {
			complete = false
		}
		used += len(text)
		budgeted.Messages = append(budgeted.Messages, ReviewPayloadMessage{
			Index: message.Index, Role: message.Role, Kind: message.Kind, Text: text, Truncated: truncated,
		})
	}
	slices.Reverse(budgeted.Messages)
	return budgeted, used, complete
}

// reviewMessageText bounds both the preview and its truncation marker. It also
// removes invalid UTF-8 before passing text to the reviewer.
func reviewMessageText(message ReviewInputMessage, limit, remaining int) (string, bool, string) {
	if message.Text == "" {
		return "", false, ""
	}
	if remaining <= 0 {
		return "", true, ReviewReasonBudget
	}
	effective := remaining
	if limit > 0 {
		effective = min(effective, limit)
	}
	reason := ReviewReasonBudget
	if message.Kind != ReviewKindMessage {
		effective = min(effective, ReviewPreviewBytes)
		reason = ReviewReasonPreview
	}
	if len(message.Text) > effective {
		return cutReviewText(message.Text, effective), true, reason
	}
	if !utf8.ValidString(message.Text) {
		return strings.ToValidUTF8(message.Text, ""), true, reason
	}
	return message.Text, false, ""
}

// cutReviewText includes the marker in the byte ceiling and drops incomplete
// runes. Tiny budgets omit the marker rather than exceeding the provider limit.
func cutReviewText(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	const marker = "…"
	if limit < len(marker) {
		return strings.ToValidUTF8(text[:min(len(text), limit)], "")
	}
	return strings.ToValidUTF8(text[:min(len(text), limit-len(marker))], "") + marker
}

func appendReason(reasons []string, reason string) []string {
	if slices.Contains(reasons, reason) {
		return reasons
	}
	return append(reasons, reason)
}

// ReviewSchedulerConfig is the CPU-idle policy for background review workers. It
// is separate from the relay overload threshold: a review must pause well before
// the gateway refuses customer traffic.
type ReviewSchedulerConfig struct {
	// CPUThreshold is the paused-above percentage. Zero falls back to the default
	// threshold, so an unset configuration can never disable the gate.
	CPUThreshold int
}

// ReviewDefaultCPUThreshold keeps review work off a busy gateway. The relay
// overload threshold defaults to 90%, so 60% leaves headroom for a traffic spike
// caused by the reviews themselves.
const ReviewDefaultCPUThreshold = 60

// DefaultReviewSchedulerConfig exposes the default policy for configuration UIs.
// The runtime fallback uses the fixed constant so mutating this value cannot
// silently change admission for schedulers without an explicit Config reader.
var DefaultReviewSchedulerConfig = ReviewSchedulerConfig{CPUThreshold: ReviewDefaultCPUThreshold}

// ReviewGateDecision is why a worker may or may not start one unit of work.
type ReviewGateDecision struct {
	Run    bool
	Reason string
}

// Review gate reasons. They are recorded with the run so an idle worker is
// explainable without logs.
const (
	ReviewGateCPUHigh    = "cpu_above_threshold"
	ReviewGateCPUUnknown = "cpu_unavailable"
	ReviewGateAllowed    = "cpu_below_threshold"
)

// CheckReviewGate decides whether one unit of background review may run now. A
// missing or stale CPU sample pauses the worker: running background inference on
// a 2-core gateway without evidence that it is idle is how overload starts, so a
// lost CPU reading pauses instead of releasing work.
//
// A zero or negative threshold means "use the default", never "disable the
// gate": there is no configuration path through which review work runs without a
// valid CPU sample.
func CheckReviewGate(status common.SystemStatus, config ReviewSchedulerConfig) ReviewGateDecision {
	threshold := config.CPUThreshold
	if threshold <= 0 || threshold > 100 {
		threshold = ReviewDefaultCPUThreshold
	}
	// A reading exactly at the threshold pauses, so the worker stops before the
	// gateway reaches the relay's own overload threshold.
	if !status.CPUValid() || math.IsNaN(status.CPUUsage) || math.IsInf(status.CPUUsage, 0) || status.CPUUsage < 0 || status.CPUUsage > 100 {
		return ReviewGateDecision{Reason: ReviewGateCPUUnknown}
	}
	if status.CPUUsage >= float64(threshold) {
		return ReviewGateDecision{Reason: ReviewGateCPUHigh}
	}
	return ReviewGateDecision{Run: true, Reason: ReviewGateAllowed}
}
