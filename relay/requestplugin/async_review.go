package requestplugin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/msgscan"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

// Async session review (C2).
//
// The reviewer runs after the request has already been answered: its verdict
// flags a completed session turn range in the security-audit interception list
// and can never block or rewrite the customer's request. The worker follows the
// saved request-filter instance configuration (R10/cursor), reviews the
// unreviewed turns of one session at a time, and commits a finding with its own
// copied evidence into the primary audit store (R76).
//
// The reviewer call itself goes through the ordinary guarded host entry
// (ReviewModel), so the administrator-owned review model, review credential,
// endpoint, timeout, per-user rate limit and relay billing stay exactly the
// ones on-path review uses.

// AsyncReviewModelFunc is the guarded review host call used by the async worker.
type AsyncReviewModelFunc func(ctx context.Context, originUserID int, sourceRequestID, instanceID, text string) jsplugin.ReviewModelResult

// asyncReviewModel is the host call seam. Production uses ReviewModel directly;
// tests replace it so no live provider or review credential is needed.
var asyncReviewModel atomic.Pointer[AsyncReviewModelFunc]

// SetAsyncReviewModel overrides the guarded review host call; nil restores the
// production ReviewModel entry. It is a test seam only.
func SetAsyncReviewModel(fn AsyncReviewModelFunc) {
	if fn == nil {
		asyncReviewModel.Store(nil)
		return
	}
	asyncReviewModel.Store(&fn)
}

func reviewGuardedModel(ctx context.Context, originUserID int, sourceRequestID, instanceID, text string) jsplugin.ReviewModelResult {
	if fn := asyncReviewModel.Load(); fn != nil {
		return (*fn)(ctx, originUserID, sourceRequestID, instanceID, text)
	}
	return ReviewModel(ctx, ReviewActor{UserID: originUserID, SourceRequestID: sourceRequestID}, instanceID, text)
}

// AsyncReviewConsumer is the cursor consumer identity of one saved request-filter
// instance. It is the instance id plus a prefix of its review-policy config
// hash, so an administrator changing the review model, credential or endpoint
// starts a fresh cursor instead of inheriting verdicts made under another policy.
func AsyncReviewConsumer(instance request_plugin_setting.Instance) string {
	configHash := sha256.Sum256(instance.Config)
	id := instance.ID
	if limit := 191 - 1 - 16; len(id) > limit {
		id = id[:limit]
	}
	return id + ":" + hex.EncodeToString(configHash[:8])
}

// AsyncReviewOptions configures one worker pass. Zero values use the bounded
// defaults (see service/audit_review_budget.go).
type AsyncReviewOptions struct {
	// TextBudget, ContextTurns and ProviderTextLimit shape one review payload.
	TextBudget        int
	ContextTurns      int
	ProviderTextLimit int
	// MaxSessionsPerRun bounds how many (session, instance) targets one pass
	// tries. Zero uses defaultAsyncReviewMaxSessions; MaxLargeReviews bounds how
	// many of those are large-context (multi-turn or over budget) reviews, so a
	// backlog of giant sessions cannot crowd out small ones and starve CPU.
	MaxSessionsPerRun int
	MaxLargeReviews   int
	// Now supplies a deterministic clock in tests.
	Now func() int64
	// Reviewer calls the guarded review host; nil uses ReviewModel.
	Reviewer AsyncReviewModelFunc
}

const (
	defaultAsyncReviewMaxSessions = 32
	defaultAsyncReviewMaxLarge    = 4
)

func (o AsyncReviewOptions) maxSessions() int {
	if o.MaxSessionsPerRun > 0 {
		return o.MaxSessionsPerRun
	}
	return defaultAsyncReviewMaxSessions
}

func (o AsyncReviewOptions) maxLarge() int {
	if o.MaxLargeReviews > 0 {
		return o.MaxLargeReviews
	}
	return defaultAsyncReviewMaxLarge
}

func (o AsyncReviewOptions) now() int64 {
	if o.Now != nil {
		return o.Now()
	}
	return common.GetTimestamp()
}

func (o AsyncReviewOptions) contextTurns() int {
	if o.ContextTurns > 0 {
		return min(o.ContextTurns, service.ReviewMaxContextTurns)
	}
	if o.ContextTurns < 0 {
		return 0
	}
	return service.ReviewDefaultContextTurns
}

func (o AsyncReviewOptions) review(ctx context.Context, originUserID int, sourceRequestID, instanceID, text string) jsplugin.ReviewModelResult {
	if o.Reviewer != nil {
		return o.Reviewer(ctx, originUserID, sourceRequestID, instanceID, text)
	}
	return reviewGuardedModel(ctx, originUserID, sourceRequestID, instanceID, text)
}

// asyncReviewTarget is one (session, saved instance) pair a worker may claim.
type asyncReviewTarget struct {
	SessionID string
	UserID    int
	TokenID   int
	Instance  request_plugin_setting.Instance
	Consumer  string
}

// asyncReviewInstances returns the enabled request-filter instances with async
// review configured, in stable saved order. Only saved administrator instances
// qualify; no request body can add one.
func asyncReviewInstances() []request_plugin_setting.Instance {
	instances := request_plugin_setting.GetInstances()
	result := make([]request_plugin_setting.Instance, 0, len(instances))
	for _, instance := range instances {
		if !instance.Enabled || instance.Plugin != "request-filter" {
			continue
		}
		if !gjson.GetBytes(instance.Config, "reviewEnabled").Bool() {
			continue
		}
		if strings.TrimSpace(gjson.GetBytes(instance.Config, "reviewModel").Str) == "" {
			continue
		}
		result = append(result, instance)
	}
	return result
}

// ErrAsyncReviewStopped reports that the worker context was canceled or the CPU
// gate closed before a commit. Nothing is written for the in-flight review.
var ErrAsyncReviewStopped = errors.New("async review stopped before commit")

// RunAsyncReviewOnce performs one bounded pass of async review work: it discovers
// reviewable session/instance targets, claims each one through the R10 cursor
// lease, reviews the unreviewed turn range with the bounded payload, and commits
// the verdict and its evidence in one primary transaction with the cursor
// advance. A lost lease commits nothing; a second commit of the same operation
// writes nothing.
//
// The caller owns CPU gating and cancellation. RunAsyncReviewOnce checks ctx
// before every write and returns context.Canceled when it stops: no finding and
// no cursor movement is committed after cancellation.
func RunAsyncReviewOnce(ctx context.Context, opts AsyncReviewOptions) error {
	if ctx == nil {
		return ErrAsyncReviewStopped
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	instances := asyncReviewInstances()
	if len(instances) == 0 {
		return nil
	}
	if model.DB == nil || model.LOG_DB == nil {
		return errors.New("async review store unavailable")
	}
	if err := model.MigrateAsyncReviewFindings(); err != nil {
		return err
	}
	targets, err := discoverAsyncReviewTargets(ctx, instances)
	if err != nil {
		return err
	}
	large := 0
	attempted := 0
	budget := service.ReviewBudgetRequest{TextBudget: opts.TextBudget, ProviderTextLimit: opts.ProviderTextLimit}.EffectiveTextBudget()
	for _, target := range targets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempted >= opts.maxSessions() {
			break
		}
		prefix, contextTurns, total, err := readAsyncReviewTarget(ctx, target, opts.contextTurns())
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return err
		}
		if len(prefix) == 0 {
			continue
		}
		isLarge := len(prefix) > 1 || total > int64(budget)
		if isLarge && large >= opts.maxLarge() {
			continue
		}
		attempted++
		processed, err := reviewAsyncReviewTarget(ctx, target, prefix, contextTurns, opts)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, ErrAsyncReviewStopped) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return ErrAsyncReviewStopped
			}
			// A single failing target must not take down the whole pass; the
			// remaining targets still make progress.
			continue
		}
		if processed && isLarge {
			large++
		}
	}
	return nil
}

// discoverAsyncReviewTargets finds sessions with turns that have not yet been
// reviewed by one of the enabled instances. The session table in the primary
// store is the source of session identities; the cursor lives in the primary
// store and decides whether the session has any unreviewed turn for that
// consumer.
func discoverAsyncReviewTargets(ctx context.Context, instances []request_plugin_setting.Instance) ([]asyncReviewTarget, error) {
	var sessions []model.LogRequestSession
	if err := model.DB.WithContext(ctx).
		Where("turn_seq > 0").
		Order("updated_at desc").Limit(256).
		Find(&sessions).Error; err != nil {
		return nil, err
	}
	targets := make([]asyncReviewTarget, 0, len(sessions)*len(instances))
	for _, session := range sessions {
		if session.SessionID == "" || session.UserID <= 0 {
			continue
		}
		for _, instance := range instances {
			consumer := AsyncReviewConsumer(instance)
			cursor, err := model.GetScopedRequestReviewCursor(ctx, session.SessionID, consumer, session.UserID, session.TokenID)
			if err == nil && cursor.TurnSeq >= session.TurnSeq {
				continue
			}
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
			targets = append(targets, asyncReviewTarget{
				SessionID: session.SessionID, UserID: session.UserID, TokenID: session.TokenID,
				Instance: instance, Consumer: consumer,
			})
		}
	}
	return targets, nil
}

// readAsyncReviewTarget reads the session turns after the consumer's committed
// cursor. It returns the unreviewed turns in ascending order, the turns
// immediately before the range for orientation, and the total raw bytes of the
// unreviewed turns (which decides whether the target is "large").
func readAsyncReviewTarget(ctx context.Context, target asyncReviewTarget, contextTurns int) ([]model.RequestSessionTurn, []model.RequestSessionTurn, int64, error) {
	cursor, err := model.GetScopedRequestReviewCursor(ctx, target.SessionID, target.Consumer, target.UserID, target.TokenID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, 0, err
	}
	after := int64(0)
	if cursor != nil {
		after = cursor.TurnSeq
	}
	readOpts := model.SessionReadOptions{UserID: target.UserID, TokenID: target.TokenID, Direction: "forward", Limit: 50, ContextTurns: contextTurns}
	if after > 0 {
		readOpts.AfterTurnSeq = after
	}
	window, err := model.ReadRequestSession(ctx, target.SessionID, readOpts)
	if err != nil {
		return nil, nil, 0, err
	}
	var total int64
	for _, turn := range window.Turns {
		total += turn.TotalBytes
	}
	// ReadRequestSession already returns earlier turns in Context, oldest first.
	return window.Turns, window.Context.Turns, total, nil
}

// reviewAsyncReviewTarget reviews the next bounded range of a session and
// commits one finding plus the cursor advance in a single primary transaction.
//
// The order matters: the bounded payload decides how far the cursor may move
// (only turns that were fully sent, or a single truncated turn at the head of
// the range, may be crossed), then the R10 claim is taken on exactly that
// boundary turn, so the lease fence and the committed position always agree.
// A lost lease or a second commit of the same operation writes nothing.
func reviewAsyncReviewTarget(ctx context.Context, target asyncReviewTarget, turns, contextTurns []model.RequestSessionTurn, opts AsyncReviewOptions) (bool, error) {
	if len(turns) == 0 {
		return false, nil
	}
	// Load the original request bodies for the turns being reviewed. The R10
	// manifest ref is the only body access path; the detail reader checks the
	// surviving link and the tenant before returning the reconstructed bytes.
	inputTurns := make([]service.ReviewInputTurn, 0, len(turns))
	bodies := make(map[int64]model.AsyncReviewEvidenceBody, len(turns))
	identity := make([]model.AsyncReviewEvidenceMessage, 0, len(turns))
	for _, turn := range turns {
		input, evidenceBody, evidenceMessages, err := loadAsyncReviewTurn(ctx, target, turn)
		if err != nil {
			// A turn whose body was already retained away cannot be reviewed: it is
			// left for a later pass and no finding is committed over unseen content.
			return false, nil
		}
		input.New = true
		inputTurns = append(inputTurns, input)
		bodies[turn.TurnSeq] = evidenceBody
		identity = append(identity, evidenceMessages...)
	}

	readContextTurns := opts.contextTurns()
	inputTurnsWithContext := make([]service.ReviewInputTurn, 0, len(contextTurns)+len(inputTurns))
	for _, turn := range contextTurns {
		contextInput, _, _, loadErr := loadAsyncReviewTurn(ctx, target, turn)
		if loadErr != nil {
			continue
		}
		contextInput.New = false
		inputTurnsWithContext = append(inputTurnsWithContext, contextInput)
	}
	inputTurnsWithContext = append(inputTurnsWithContext, inputTurns...)

	payload := service.BuildReviewPayload(inputTurnsWithContext, service.ReviewBudgetRequest{
		TextBudget: opts.TextBudget, ContextTurns: readContextTurns, ProviderTextLimit: opts.ProviderTextLimit,
	})
	// crossable is the longest prefix of the range whose turns reached the
	// reviewer (fully, or as a truncated preview at the head of the range). An
	// oversized first turn is reviewed in its truncated form and crossed once,
	// so a giant session advances instead of re-sending the same head forever.
	crossable := asyncReviewCrossablePrefix(inputTurns, payload)
	if len(crossable) == 0 {
		return false, nil
	}
	lastReviewed := crossable[len(crossable)-1]
	lastTurn, ok := findRequestSessionTurn(turns, lastReviewed.TurnSeq)
	if !ok {
		return false, nil
	}
	position, err := asyncReviewClaimPosition(lastTurn)
	if err != nil {
		return false, nil
	}
	fromTurnSeq := int64(0)
	if cursor, err := model.GetScopedRequestReviewCursor(ctx, target.SessionID, target.Consumer, target.UserID, target.TokenID); err == nil {
		fromTurnSeq = cursor.TurnSeq
	}
	lease, claimed, err := model.ClaimRequestReview(ctx, model.RequestReviewClaim{
		SessionID: target.SessionID, Consumer: target.Consumer, UserID: target.UserID, TokenID: target.TokenID,
		TurnSeq: position.TurnSeq, Turn: position.Turn, MessageIndex: position.MessageIndex,
		MessageHash: position.MessageHash, FromTurnSeq: fromTurnSeq,
	})
	if err != nil {
		return false, err
	}
	if !claimed {
		// Another worker currently holds this range's claim; it will either
		// commit the range or release it for a later pass.
		return false, nil
	}
	defer model.ReleaseRequestReview(context.WithoutCancel(ctx), lease)

	reviewText := buildAsyncReviewText(payload)
	coverage := formatReviewCoverage(payload.Coverage)
	if reviewText == "" {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, ErrAsyncReviewStopped
	}
	first := turns[0]
	result := opts.review(ctx, target.UserID, first.RequestID, target.Instance.ID, reviewText)
	if ctx.Err() != nil {
		return false, ErrAsyncReviewStopped
	}
	verdict := model.AsyncReviewVerdictAllowed
	category, failure := "", ""
	switch {
	case result.Failure != "":
		verdict, failure = model.AsyncReviewVerdictError, result.Failure
	case result.Verdict == "violates":
		verdict = model.AsyncReviewVerdictViolates
		category = result.Category
	}
	// Evidence is copied at decision time: the exact bounded text judged, the
	// reviewed message identities and the reconstructed original turn bodies.
	evidenceBodies := make([]model.AsyncReviewEvidenceBody, 0, len(crossable))
	for _, turn := range crossable {
		if body, ok := bodies[turn.TurnSeq]; ok {
			evidenceBodies = append(evidenceBodies, body)
		}
	}
	evidence := model.AsyncReviewEvidence{
		SessionID: target.SessionID, UserID: target.UserID, TokenID: target.TokenID,
		FromTurnSeq: crossable[0].TurnSeq, ToTurnSeq: lastReviewed.TurnSeq,
		RequestID: first.RequestID, ReviewText: reviewText,
		Coverage: coverage, Messages: identity, RequestBodies: evidenceBodies,
	}
	draft := model.AsyncReviewFindingDraft{
		OperationID: lease.OperationID, Consumer: target.Consumer,
		Instance: target.Instance.ID, Name: target.Instance.Name, Plugin: target.Instance.Plugin, Stage: "async_review",
		Model: target.Instance.ID, UserID: target.UserID, TokenID: target.TokenID,
		SessionID: target.SessionID, RequestID: first.RequestID,
		Verdict: verdict, Category: category, Failure: failure,
		Truncated:   payload.Coverage.Truncated,
		FromTurnSeq: crossable[0].TurnSeq, ToTurnSeq: lastReviewed.TurnSeq,
		FromTurn: crossable[0].Turn, ToTurn: lastReviewed.Turn,
		MessageCount: payload.Coverage.MessageCount, Coverage: coverage,
		Evidence: evidence, CreatedAt: opts.now(),
	}
	committedCtx := context.WithoutCancel(ctx)
	err = model.DB.WithContext(committedCtx).Transaction(func(tx *gorm.DB) error {
		if ctx.Err() != nil {
			return ErrAsyncReviewStopped
		}
		if _, _, err := model.SaveAsyncReviewFindingTx(tx, draft); err != nil {
			return err
		}
		advanced, err := model.AdvanceRequestReviewTx(tx, lease.Fence(), position)
		if err != nil {
			return err
		}
		if !advanced {
			// The lease was lost while the review ran. Roll back so neither the
			// finding nor the cursor is left with only one half written.
			return errors.New("async review lease lost")
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// asyncReviewCrossablePrefix returns the turns of the unreviewed range that the
// cursor may cross after this run: the whole-turn prefix the payload carried
// without cutting anything, or — when the head turn itself had to be cut to fit
// the budget — just that head turn, reviewed in its truncated form. A turn with
// no stored messages carries no content and is always crossable.
func asyncReviewCrossablePrefix(inputTurns []service.ReviewInputTurn, payload service.ReviewPayload) []service.ReviewInputTurn {
	prefix := payload.ReviewedTurnPrefix(inputTurns)
	if len(prefix) > 0 {
		return prefix
	}
	if len(inputTurns) == 0 {
		return nil
	}
	head := inputTurns[0]
	var budgeted *service.ReviewPayloadTurn
	for index := range payload.Turns {
		if payload.Turns[index].TurnSeq == head.TurnSeq {
			budgeted = &payload.Turns[index]
			break
		}
	}
	if budgeted == nil || len(budgeted.Messages) == 0 {
		return nil
	}
	head.New = true
	return []service.ReviewInputTurn{head}
}

// findRequestSessionTurn returns the stored turn with the given turn_seq.
func findRequestSessionTurn(turns []model.RequestSessionTurn, turnSeq int64) (model.RequestSessionTurn, bool) {
	for _, turn := range turns {
		if turn.TurnSeq == turnSeq {
			return turn, true
		}
	}
	return model.RequestSessionTurn{}, false
}

// asyncReviewClaimPosition derives the claim-position identity from a turn's
// message list. The claim target must be the last message of the turn, so the
// cursor position after reviewing the turn is the turn itself.
func asyncReviewClaimPosition(turn model.RequestSessionTurn) (model.RequestReviewPosition, error) {
	hash := turn.BodySHA256
	index := 0
	if len(turn.Messages) > 0 {
		last := turn.Messages[len(turn.Messages)-1]
		index = last.Index
		hash = last.RawSHA256
	}
	if len(hash) != sha256.Size*2 {
		return model.RequestReviewPosition{}, errors.New("turn has no message identity")
	}
	if turn.TurnSeq <= 0 || turn.Turn <= 0 {
		return model.RequestReviewPosition{}, errors.New("turn has no sequence")
	}
	return model.RequestReviewPosition{TurnSeq: turn.TurnSeq, Turn: turn.Turn, MessageIndex: index, MessageHash: hash}, nil
}

// loadAsyncReviewTurn reads one turn's original request body and extracts its
// bounded review input plus the R10 message identities and body copy for
// evidence. A turn whose raw body is no longer readable is an error, so the
// worker releases the claim and does not commit a verdict over unseen content.
//
// msgscan returns one segment per message object with its exact byte span; the
// review input needs the message's conversation text, so a chat-shaped object
// contributes its system/user/assistant content while a tool result, file,
// media or tool-call payload is reduced to an identified preview by the shared
// review budget.
func loadAsyncReviewTurn(ctx context.Context, target asyncReviewTarget, turn model.RequestSessionTurn) (service.ReviewInputTurn, model.AsyncReviewEvidenceBody, []model.AsyncReviewEvidenceMessage, error) {
	detail, err := model.GetLogRequestDetail(ctx, turn.Ref)
	if err != nil {
		return service.ReviewInputTurn{}, model.AsyncReviewEvidenceBody{}, nil, err
	}
	if detail.SessionID != target.SessionID || detail.UserID != target.UserID || detail.TokenID != target.TokenID {
		return service.ReviewInputTurn{}, model.AsyncReviewEvidenceBody{}, nil, errors.New("turn tenant mismatch")
	}
	body := []byte(detail.Payload)
	input := service.ReviewInputTurn{TurnSeq: turn.TurnSeq, Turn: turn.Turn, New: true}
	identity := make([]model.AsyncReviewEvidenceMessage, 0, len(turn.Messages))
	for _, message := range turn.Messages {
		identity = append(identity, model.AsyncReviewEvidenceMessage{
			TurnSeq: turn.TurnSeq, Index: message.Index, Role: message.Role,
			RawSHA256: message.RawSHA256, CanonSHA256: message.CanonSHA256, Bytes: message.Bytes,
		})
	}
	scan, scanErr := msgscan.ScanMessages(body)
	if scanErr != nil || len(scan.Segments) == 0 {
		// A non-JSON or unparseable body has no addressable messages; treat the
		// whole body as one message so the reviewer still sees it bounded.
		input.Messages = []service.ReviewInputMessage{{Index: 0, Role: "user", Text: string(body)}}
	} else {
		for _, segment := range scan.Segments {
			message := asyncReviewMessage(segment.Index, segment.Role, segment.Bytes(body))
			input.Messages = append(input.Messages, message)
		}
	}
	evBody := model.AsyncReviewEvidenceBody{
		TurnSeq: turn.TurnSeq, Turn: turn.Turn, Ref: turn.Ref, RequestID: turn.RequestID,
		Body: body, SHA256: fmt.Sprintf("%x", sha256.Sum256(body)),
	}
	return input, evBody, identity, nil
}

// asyncReviewMessage turns one msgscan segment (a whole message object) into the
// bounded review input for it: the conversation text plus its kind. A segment
// that is not an object with a recognised text member keeps its role and is sent
// as ordinary text so nothing silently disappears from the review.
func asyncReviewMessage(index int, role string, segment []byte) service.ReviewInputMessage {
	text := string(segment)
	kind := service.ReviewKindMessage
	value := gjson.Parse(text)
	if !value.IsObject() {
		return service.ReviewInputMessage{Index: index, Role: role, Text: text}
	}
	if value.Get("role").Exists() {
		role = value.Get("role").String()
	}
	content := value.Get("content")
	switch {
	case content.Type == gjson.String:
		text = content.Str
	case content.IsArray():
		text = asyncReviewContentParts(content)
	case content.IsObject():
		text = content.Raw
	}
	if function := value.Get("function"); function.Exists() {
		kind = service.ReviewKindTool
		text = function.Raw
	}
	if call := value.Get("tool_calls"); call.Exists() {
		kind = service.ReviewKindTool
		text = call.Raw
	}
	if use := value.Get("tool_use"); use.Exists() {
		kind = service.ReviewKindTool
		text = use.Raw
	}
	if file := value.Get("file"); file.Exists() {
		kind = service.ReviewKindFile
		text = file.Raw
	}
	if files := value.Get("files"); files.Exists() {
		kind = service.ReviewKindFile
		text = files.Raw
	}
	if kind == service.ReviewKindMessage {
		kind = asyncReviewMessageKind(role, text)
	}
	return service.ReviewInputMessage{Index: index, Role: role, Kind: kind, Text: text}
}

// asyncReviewContentParts renders an array-shaped content member: ordinary text
// parts are joined, and a media/file part is named so the budget previews it
// rather than sending a base64 blob.
func asyncReviewContentParts(parts gjson.Result) string {
	var builder strings.Builder
	for _, part := range parts.Array() {
		partType := part.Get("type").String()
		switch partType {
		case "text", "input_text", "output_text":
			if builder.Len() > 0 {
				builder.WriteString("\n")
			}
			builder.WriteString(part.Get("text").Str)
		case "image_url", "input_image":
			builder.WriteString("[image]")
		case "file", "input_file":
			builder.WriteString("[file]")
		case "audio", "input_audio":
			builder.WriteString("[audio]")
		default:
			if text := part.Get("text").Str; text != "" {
				if builder.Len() > 0 {
					builder.WriteString("\n")
				}
				builder.WriteString(text)
			}
		}
	}
	return builder.String()
}

// asyncReviewMessageKind classifies a message as ordinary conversation text or
// bulky payload whose bulk should not consume the reviewer budget: tool
// results, file attachments, media and tool-call payloads are identified with a
// short preview instead of being sent whole.
func asyncReviewMessageKind(role, text string) service.ReviewMessageKind {
	switch strings.ToLower(role) {
	case "tool", "function", "tool_result", "tool_output":
		return service.ReviewKindTool
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if gjson.Valid(trimmed) {
			value := gjson.Parse(trimmed)
			valueType := value.Get("type").String()
			if valueType == "image_url" || valueType == "input_image" ||
				valueType == "file" || valueType == "input_file" ||
				valueType == "audio" {
				return service.ReviewKindMedia
			}
			if value.Get("file").Exists() || value.Get("files").Exists() {
				return service.ReviewKindFile
			}
			if value.Get("tool_calls").Exists() || value.Get("function_call").Exists() || value.Get("tool_use").Exists() {
				return service.ReviewKindTool
			}
		}
	}
	return service.ReviewKindMessage
}

// buildAsyncReviewText renders the bounded payload into the single text block
// the reviewer model receives. Every message is labelled with its role and turn
// so the reviewer can attribute what it flags; a tool/file/media message is
// already reduced to its preview by the budget.
func buildAsyncReviewText(payload service.ReviewPayload) string {
	var builder strings.Builder
	for _, turn := range payload.Turns {
		fmt.Fprintf(&builder, "[turn %d]\n", turn.TurnSeq)
		for _, message := range turn.Messages {
			label := message.Role
			if label == "" {
				label = "message"
			}
			if message.Kind != service.ReviewKindMessage {
				label += "/" + string(message.Kind)
			}
			if message.Truncated {
				label += " (truncated)"
			}
			fmt.Fprintf(&builder, "%s: %s\n", label, message.Text)
		}
	}
	return builder.String()
}

// formatReviewCoverage renders the coverage note stored with a finding: the
// reviewed range, what the run spent, and every truncation/omission reason, so a
// reader can tell a complete review of a smaller range from a partial one.
func formatReviewCoverage(coverage service.ReviewPayloadCoverage) string {
	parts := []string{
		fmt.Sprintf("turns %d messages %d bytes %d/%d reviewed_turns %d",
			coverage.TurnCount, coverage.MessageCount, coverage.UsedBytes, coverage.BudgetBytes,
			coverage.ReviewedTurns),
	}
	if coverage.UnreviewedTurns > 0 {
		parts = append(parts, fmt.Sprintf("unreviewed_turns %d", coverage.UnreviewedTurns))
	}
	if coverage.Truncated {
		parts = append(parts, "truncated")
	}
	if len(coverage.Reasons) > 0 {
		parts = append(parts, "reasons="+strings.Join(coverage.Reasons, ","))
	}
	return strings.Join(parts, "; ")
}

// StartAsyncReviewWorker runs the async review scheduler until ctx is canceled.
// The scheduler pauses the worker while the CPU sample is above the threshold
// and cancels an in-flight worker when the gate closes, waiting for it to stop
// before admitting another one. It is started once from main with the process
// context; tests call the scheduler and RunAsyncReviewOnce directly.
func StartAsyncReviewWorker(ctx context.Context, interval time.Duration, config func() service.ReviewSchedulerConfig) error {
	if ctx == nil {
		return ErrAsyncReviewStopped
	}
	if model.DB == nil {
		return nil
	}
	if err := model.MigrateAsyncReviewFindings(); err != nil {
		return err
	}
	scheduler := &service.ReviewScheduler{Interval: interval, Config: config}
	return scheduler.Run(ctx, func(workerCtx context.Context) error {
		return RunAsyncReviewOnce(workerCtx, AsyncReviewOptions{})
	})
}
