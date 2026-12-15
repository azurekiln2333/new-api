package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// ReviewPosition is copied from R10's authorized turn/message metadata. The
// pipeline never derives a session or hashes message content itself.
type ReviewPosition struct {
	TurnSeq      int64
	Turn         int
	MessageIndex int
	MessageHash  string
}

// ReviewWindow carries text together with the R10 position of each turn's last
// new message. Unavailable distinguishes dropped/unreadable capture from a real
// empty message; absence of bytes is not evidence that a turn was reviewed.
type ReviewWindow struct {
	Turns       []ReviewInputTurn
	Positions   map[int64]ReviewPosition
	Unavailable bool
}

type ReviewTurnSource interface {
	ReviewTurnsSince(ctx context.Context, run ReviewRun) (ReviewWindow, error)
}

// ReviewCursorStore is implemented by the R10 adapter. Claim binds the exact
// budgeted target, not the end of an arbitrarily larger loaded window. AdvanceTx
// uses the caller's primary transaction and the unexpired database-time fence.
// RenewTx rechecks that same fence before writing an outcome in that transaction.
type ReviewCursorStore interface {
	Claim(ctx context.Context, run ReviewRun, target ReviewPosition) (ReviewClaimLease, bool, error)
	Renew(ctx context.Context, lease ReviewClaimLease) (bool, error)
	RenewTx(tx *gorm.DB, lease ReviewClaimLease) (bool, error)
	AdvanceTx(tx *gorm.DB, lease ReviewClaimLease, target ReviewPosition) (bool, error)
	Release(ctx context.Context, lease ReviewClaimLease) error
}

// ReviewResultSink uses the existing audit outbox on the caller's primary
// transaction. ResultExistsTx must validate the operation's tenant, instance,
// policy, session and exact position; an unrelated event-id collision is an
// error, not a completed review. Neither method may use a separate DB handle.
type ReviewResultSink interface {
	ResultExistsTx(tx *gorm.DB, run ReviewRun, lease ReviewClaimLease) (bool, error)
	WriteTx(tx *gorm.DB, result ReviewResult) error
}

type ReviewClaimLease struct {
	OperationID string
	Token       string
	Handle      any
}

// ReviewRun is built from a saved plugin instance and an authorized R10 source,
// not submitted JSON. Consumer includes the instance's policy revision.
type ReviewRun struct {
	Consumer        string
	InstanceID      string
	SourceRequestID string
	UserID          int
	TokenID         int
	SessionID       string
	FromTurnSeq      int64
	FromTurn         int
	FromMessageIndex int
	FromMessageHash  string
	ContextTurns     int
}

// ReviewResult contains only private evidence and references, never source text,
// model prose, credentials, or a made-up self-contained classification.
type ReviewResult struct {
	OperationID string
	Consumer    string
	InstanceID  string
	SessionID   string
	UserID      int
	TokenID     int
	RequestID   string
	FromTurnSeq int64
	ToTurnSeq   int64
	Target      ReviewPosition
	Coverage    ReviewPayloadCoverage
	Truncated   bool
	Verdict     string
	Category    string
}

// The guarded #107 adapter belongs in controller registration: requestplugin
// already imports service, so importing it here would create a package cycle.
// It uses the saved InstanceID and originating user/request from run.
type ReviewReviewer interface {
	Review(ctx context.Context, run ReviewRun, payload ReviewPayload) (ReviewVerdict, error)
}

type ReviewVerdict struct {
	Verdict  string
	Category string
	Failure  string
}

type ReviewPipelineDeps struct {
	DB       *gorm.DB
	Turns    ReviewTurnSource
	Cursors  ReviewCursorStore
	Sink     ReviewResultSink
	Reviewer ReviewReviewer
}

var (
	ErrReviewDependencyMissing = errors.New("review pipeline dependency missing")
	errReviewClaimLost = errors.New("review claim lost")
)

// ReviewPipeline is a transaction-safe orchestration unit. Runtime discovery,
// concrete R10 adapters and guarded-host registration are separate integration
// gates; having this type alone does not enable asynchronous moderation.
type ReviewPipeline struct {
	Deps   ReviewPipelineDeps
	Budget ReviewBudgetRequest
}

func (p ReviewPipeline) Run(ctx context.Context, run ReviewRun) (ReviewRunOutcome, error) {
	if p.Deps.DB == nil || p.Deps.Turns == nil || p.Deps.Cursors == nil || p.Deps.Sink == nil || p.Deps.Reviewer == nil {
		return ReviewRunOutcome{}, ErrReviewDependencyMissing
	}
	if ctx == nil || run.SessionID == "" || run.Consumer == "" || run.InstanceID == "" ||
		run.SourceRequestID == "" || len(run.SourceRequestID) > 128 || run.UserID <= 0 || run.TokenID < 0 {
		return ReviewRunOutcome{}, errors.New("review run is missing its server source identity")
	}
	if err := ctx.Err(); err != nil {
		return ReviewRunOutcome{}, err
	}
	window, err := p.Deps.Turns.ReviewTurnsSince(ctx, run)
	if err != nil {
		return ReviewRunOutcome{}, err
	}
	if window.Unavailable {
		return ReviewRunOutcome{Reason: ReviewOutcomeSourceUnavailable}, nil
	}
	if reviewRangeStart(window.Turns) < 0 {
		return ReviewRunOutcome{Reason: ReviewOutcomeNothingNew}, nil
	}
	payload := BuildReviewPayload(window.Turns, p.Budget)
	reviewed := payload.ReviewedTurnPrefix(window.Turns)
	if len(reviewed) == 0 {
		return ReviewRunOutcome{Reason: ReviewOutcomeNoCompleteTurn, Coverage: payload.Coverage}, nil
	}
	// Do not ask the host to classify content beyond the completion boundary:
	// its verdict must not be attributed to an earlier fully covered turn when
	// the actual violation was only in a following, truncated turn.
	last := reviewed[len(reviewed)-1]
	kept := payload.Turns[:0]
	payload.Coverage.UsedBytes = 0
	payload.Coverage.MessageCount = 0
	hasNewText := false
	for _, turn := range payload.Turns {
		if turn.New && turn.TurnSeq > last.TurnSeq {
			continue
		}
		kept = append(kept, turn)
		for _, message := range turn.Messages {
			payload.Coverage.UsedBytes += len(message.Text)
			payload.Coverage.MessageCount++
			if turn.New && strings.TrimSpace(message.Text) != "" {
				hasNewText = true
			}
		}
	}
	payload.Turns = kept
	payload.Coverage.TurnCount = len(kept)
	payload.Coverage.FromTurnSeq = kept[0].TurnSeq
	payload.Coverage.ToTurnSeq = kept[len(kept)-1].TurnSeq
	if !hasNewText {
		return ReviewRunOutcome{Reason: ReviewOutcomeNothingNew, Coverage: payload.Coverage}, nil
	}
	target, ok := window.Positions[last.TurnSeq]
	if !ok || target.TurnSeq != last.TurnSeq || target.Turn != last.Turn || target.MessageIndex < 0 || len(target.MessageHash) != 64 {
		return ReviewRunOutcome{}, errors.New("review source has no exact R10 completion position")
	}
	lease, claimed, err := p.Deps.Cursors.Claim(ctx, run, target)
	if err != nil {
		return ReviewRunOutcome{}, err
	}
	if !claimed {
		return ReviewRunOutcome{Reason: ReviewOutcomeClaimedElsewhere}, nil
	}
	if lease.OperationID == "" || lease.Token == "" {
		return ReviewRunOutcome{}, errors.New("review claim has no operation identity or fence")
	}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := p.Deps.Cursors.Release(releaseCtx, lease); err != nil {
			common.SysLog(common.LogText("audit review claim release failed"))
		}
	}()

	outcome := ReviewRunOutcome{OperationID: lease.OperationID, Coverage: payload.Coverage}
	exists := false
	// Recovery reconciles an already durable exact result without another model
	// call. Progress and its result obligation are committed together below too.
	err = p.Deps.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		valid, err := p.Deps.Cursors.RenewTx(tx, lease)
		if err != nil {
			return err
		}
		if !valid {
			return errReviewClaimLost
		}
		exists, err = p.Deps.Sink.ResultExistsTx(tx, run, lease)
		if err != nil || !exists {
			return err
		}
		advanced, err := p.Deps.Cursors.AdvanceTx(tx, lease, target)
		if err != nil {
			return err
		}
		if !advanced {
			return errReviewClaimLost
		}
		return nil
	})
	if errors.Is(err, errReviewClaimLost) {
		outcome.Reason = ReviewOutcomeClaimLost
		return outcome, nil
	}
	if err != nil {
		return outcome, err
	}
	if exists {
		outcome.Reason = ReviewOutcomeAlreadyReviewed
		outcome.AdvancedTurns = len(reviewed)
		return outcome, nil
	}

	// The #107 request has a bounded deadline. Renew immediately before dispatch
	// and again inside the commit transaction; no stale worker can write after
	// the network returns. The scheduler cancels this context on CPU pause.
	valid, err := p.Deps.Cursors.Renew(ctx, lease)
	if err != nil {
		return outcome, err
	}
	if !valid {
		outcome.Reason = ReviewOutcomeClaimLost
		return outcome, nil
	}
	verdict, err := p.Deps.Reviewer.Review(ctx, run, payload)
	if err != nil {
		outcome.Reason = ReviewOutcomeReviewFailed
		return outcome, err
	}
	if verdict.Failure != "" || verdict.Verdict != "allowed" && verdict.Verdict != "violates" {
		outcome.Reason = ReviewOutcomeReviewFailed
		return outcome, errors.New("review host returned no valid decision")
	}
	if err := ctx.Err(); err != nil {
		outcome.Reason = ReviewOutcomeReviewFailed
		return outcome, err
	}

	outcome.Reason = ReviewOutcomeResultFailed
	err = p.Deps.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		valid, err := p.Deps.Cursors.RenewTx(tx, lease)
		if err != nil {
			return err
		}
		if !valid {
			return errReviewClaimLost
		}
		exists, err = p.Deps.Sink.ResultExistsTx(tx, run, lease)
		if err != nil {
			return err
		}
		if !exists {
			if err := p.Deps.Sink.WriteTx(tx, ReviewResult{
				OperationID: lease.OperationID, Consumer: run.Consumer, InstanceID: run.InstanceID,
				SessionID: run.SessionID, UserID: run.UserID, TokenID: run.TokenID,
				RequestID: run.SourceRequestID, FromTurnSeq: run.FromTurnSeq,
				ToTurnSeq: target.TurnSeq, Target: target,
				Coverage: payload.Coverage, Truncated: payload.Coverage.Truncated,
				Verdict: verdict.Verdict, Category: verdict.Category,
			}); err != nil {
				return err
			}
		}
		outcome.Reason = ReviewOutcomeAdvanceFailed
		advanced, err := p.Deps.Cursors.AdvanceTx(tx, lease, target)
		if err != nil {
			return err
		}
		if !advanced {
			return errReviewClaimLost
		}
		return nil
	})
	if errors.Is(err, errReviewClaimLost) {
		outcome.Reason = ReviewOutcomeClaimLost
		return outcome, nil
	}
	if err != nil {
		return outcome, fmt.Errorf("review completion transaction: %w", err)
	}
	outcome.Ran = !exists
	outcome.Reason = ReviewOutcomeReviewed
	if exists {
		outcome.Reason = ReviewOutcomeAlreadyReviewed
	}
	outcome.AdvancedTurns = len(reviewed)
	return outcome, nil
}

type ReviewRunOutcome struct {
	OperationID   string
	Ran           bool
	Reason        string
	Coverage      ReviewPayloadCoverage
	AdvancedTurns int
}

const (
	ReviewOutcomeReviewed         = "reviewed"
	ReviewOutcomeClaimedElsewhere = "claim_held_elsewhere"
	ReviewOutcomeAlreadyReviewed  = "already_reviewed"
	ReviewOutcomeNothingNew       = "nothing_new"
	ReviewOutcomeSourceUnavailable = "source_unavailable"
	ReviewOutcomeReviewFailed     = "review_failed"
	ReviewOutcomeResultFailed     = "result_write_failed"
	ReviewOutcomeAdvanceFailed    = "advance_failed"
	ReviewOutcomeClaimLost        = "claim_lost"
	ReviewOutcomeNoCompleteTurn   = "no_complete_turn"
)
