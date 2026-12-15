package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type fakeTurnSource struct {
	window ReviewWindow
	err    error
	calls  int
}

func (f *fakeTurnSource) ReviewTurnsSince(_ context.Context, _ ReviewRun) (ReviewWindow, error) {
	f.calls++
	return f.window, f.err
}

type reviewPipelineCursorFixture struct {
	SessionID string `gorm:"primaryKey"`
	Consumer  string `gorm:"primaryKey"`
	UserID    int
	TokenID   int
	TurnSeq   int64
	Turn      int
	MessageIndex int
	MessageHash string
	ClaimToken string
	ClaimUntil int64
	TargetTurnSeq int64
	TargetTurn int
	TargetMessageIndex int
	TargetMessageHash string
}

func (reviewPipelineCursorFixture) TableName() string { return "test_request_review_cursors" }

type fakeCursorStore struct {
	db          *gorm.DB
	claimable   bool
	claimErr    error
	failAdvance bool
	advanceCalls int
	released    int
}

func (f *fakeCursorStore) Claim(ctx context.Context, run ReviewRun, target ReviewPosition) (ReviewClaimLease, bool, error) {
	if f.claimErr != nil {
		return ReviewClaimLease{}, false, f.claimErr
	}
	if !f.claimable {
		return ReviewClaimLease{}, false, nil
	}
	token := common.GetUUID()
	operationID := reviewOperationID(run.Consumer, fmt.Sprint(run.UserID), fmt.Sprint(run.TokenID), run.SessionID,
		fmt.Sprint(run.FromTurnSeq), fmt.Sprint(target.TurnSeq), fmt.Sprint(target.MessageIndex), target.MessageHash)
	var lease ReviewClaimLease
	claimed := false
	err := f.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := reviewPipelineCursorFixture{
			SessionID: run.SessionID, Consumer: run.Consumer, UserID: run.UserID, TokenID: run.TokenID,
			TurnSeq: run.FromTurnSeq, Turn: run.FromTurn, MessageIndex: run.FromMessageIndex, MessageHash: run.FromMessageHash,
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		var current reviewPipelineCursorFixture
		if err := tx.Where("session_id = ? AND consumer = ?", run.SessionID, run.Consumer).Take(&current).Error; err != nil {
			return err
		}
		now := common.GetTimestamp()
		if current.UserID != run.UserID || current.TokenID != run.TokenID || current.TurnSeq != run.FromTurnSeq ||
			current.Turn != run.FromTurn || current.MessageIndex != run.FromMessageIndex || current.MessageHash != run.FromMessageHash ||
			current.ClaimToken != "" && current.ClaimUntil > now {
			return nil
		}
		result := tx.Model(&reviewPipelineCursorFixture{}).
			Where("session_id = ? AND consumer = ? AND user_id = ? AND token_id = ? AND turn_seq = ? AND (claim_token = '' OR claim_until <= ?)",
				run.SessionID, run.Consumer, run.UserID, run.TokenID, run.FromTurnSeq, now).
			Updates(map[string]any{
				"claim_token": token, "claim_until": now + 60,
				"target_turn_seq": target.TurnSeq, "target_turn": target.Turn,
				"target_message_index": target.MessageIndex, "target_message_hash": target.MessageHash,
			})
		if result.Error != nil {
			return result.Error
		}
		claimed = result.RowsAffected == 1
		if claimed {
			lease = ReviewClaimLease{OperationID: operationID, Token: token}
		}
		return nil
	})
	return lease, claimed, err
}

func (f *fakeCursorStore) Renew(ctx context.Context, lease ReviewClaimLease) (bool, error) {
	var valid int64
	err := f.db.WithContext(ctx).Model(&reviewPipelineCursorFixture{}).
		Where("claim_token = ? AND claim_until > ?", lease.Token, common.GetTimestamp()).Count(&valid).Error
	return valid == 1, err
}

func (f *fakeCursorStore) WithClaim(ctx context.Context, lease ReviewClaimLease, write func(*gorm.DB) error) (bool, error) {
	owned := false
	err := f.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&reviewPipelineCursorFixture{}).
			Where("claim_token = ? AND claim_until > ?", lease.Token, common.GetTimestamp()).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return nil
		}
		owned = true
		return write(tx)
	})
	return owned, err
}

func (f *fakeCursorStore) AdvanceTx(tx *gorm.DB, lease ReviewClaimLease, target ReviewPosition) (bool, error) {
	f.advanceCalls++
	if f.failAdvance {
		return false, nil
	}
	result := tx.Model(&reviewPipelineCursorFixture{}).
		Where("claim_token = ? AND target_turn_seq = ? AND target_turn = ? AND target_message_index = ? AND target_message_hash = ?",
			lease.Token, target.TurnSeq, target.Turn, target.MessageIndex, target.MessageHash).
		Updates(map[string]any{
			"turn_seq": target.TurnSeq, "turn": target.Turn,
			"message_index": target.MessageIndex, "message_hash": target.MessageHash,
			"claim_token": "", "claim_until": 0,
			"target_turn_seq": 0, "target_turn": 0, "target_message_index": -1, "target_message_hash": "",
		})
	return result.RowsAffected == 1, result.Error
}

func (f *fakeCursorStore) Release(ctx context.Context, lease ReviewClaimLease) error {
	f.released++
	return f.db.WithContext(ctx).Model(&reviewPipelineCursorFixture{}).
		Where("claim_token = ?", lease.Token).
		Updates(map[string]any{"claim_token": "", "claim_until": 0}).Error
}

func (f *fakeCursorStore) position(ctx context.Context, sessionID, consumer string) reviewPipelineCursorFixture {
	var row reviewPipelineCursorFixture
	require.NoError(tFromContext(ctx, f.db.Where("session_id = ? AND consumer = ?", sessionID, consumer).Take(&row)))
	return row
}

// tFromContext keeps the private cursor read inside the test helper's caller;
// database errors are returned to require.NoError without hiding their cause.
func tFromContext(_ context.Context, result *gorm.DB) error { return result.Error }

type fakeReviewer struct {
	verdict ReviewVerdict
	err     error
	calls   int
	actors  []ReviewActor
	ids     []string
	text    []string
}

func (f *fakeReviewer) Review(_ context.Context, actor ReviewActor, instanceID, selectedText string) (ReviewVerdict, error) {
	f.calls++
	f.actors = append(f.actors, actor)
	f.ids = append(f.ids, instanceID)
	f.text = append(f.text, selectedText)
	return f.verdict, f.err
}

type reviewPipelineFixture struct {
	db       *gorm.DB
	cursors  *fakeCursorStore
	source   *fakeTurnSource
	sink     AuditOutboxReviewSink
	reviewer *fakeReviewer
}

func newReviewPipelineFixture(t *testing.T, window ReviewWindow) *reviewPipelineFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/review.db?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(4)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		assert.NoError(t, pool.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.AuditEventOutbox{}, &reviewPipelineCursorFixture{}))
	return &reviewPipelineFixture{
		db: db, cursors: &fakeCursorStore{db: db, claimable: true},
		source: &fakeTurnSource{window: window}, sink: AuditOutboxReviewSink{},
		reviewer: &fakeReviewer{verdict: ReviewVerdict{Verdict: "allowed", Category: "none"}},
	}
}

func (f *reviewPipelineFixture) pipeline(budget ReviewBudgetRequest) ReviewPipeline {
	return ReviewPipeline{Deps: ReviewPipelineDeps{Turns: f.source, Cursors: f.cursors, Sink: f.sink, Reviewer: f.reviewer}, Budget: budget}
}

func reviewRunForTest() ReviewRun {
	return ReviewRun{Consumer: "instance-1:revision-1", InstanceID: "instance-1", UserID: 7, TokenID: 8,
		SessionID: "session-1", SourceRequestID: "request-1", FromTurnSeq: 0, ContextTurns: 8}
}

func reviewWindowForTest(turns ...ReviewInputTurn) ReviewWindow {
	window := ReviewWindow{Turns: turns, Positions: make(map[int64]ReviewPosition)}
	for _, turn := range turns {
		if !turn.New || len(turn.Messages) == 0 {
			continue
		}
		message := turn.Messages[len(turn.Messages)-1]
		window.Positions[turn.TurnSeq] = ReviewPosition{
			TurnSeq: turn.TurnSeq, Turn: turn.Turn, MessageIndex: message.Index,
			MessageHash: strings.Repeat("a", 64), RequestID: fmt.Sprintf("request-%d", turn.Turn), Ref: fmt.Sprintf("ref-%d", turn.Turn),
		}
		window.SourceRequestIDs = append(window.SourceRequestIDs, fmt.Sprintf("request-%d", turn.Turn))
	}
	return window
}

func readReviewEvents(t *testing.T, db *gorm.DB) []model.AuditEventOutbox {
	t.Helper()
	var rows []model.AuditEventOutbox
	require.NoError(t, db.Where("action LIKE ?", "request_plugin.review_%").Order("event_id").Find(&rows).Error)
	return rows
}

func TestReviewPipelineWritesDurableResultAndCursorAtomically(t *testing.T) {
	turns := []ReviewInputTurn{
		{TurnSeq: 1, Turn: 1, Messages: []ReviewInputMessage{{Index: 0, Role: "user", Text: "earlier context"}}},
		{TurnSeq: 2, Turn: 2, New: true, Messages: []ReviewInputMessage{{Index: 0, Role: "user", Text: "new request content"}}},
	}
	fixture := newReviewPipelineFixture(t, reviewWindowForTest(turns...))
	outcome, err := fixture.pipeline(ReviewBudgetRequest{TextBudget: ReviewDefaultTextBudget, ContextTurns: 8}).Run(t.Context(), reviewRunForTest())
	require.NoError(t, err)
	assert.True(t, outcome.Ran)
	assert.Equal(t, ReviewOutcomeReviewed, outcome.Reason)
	require.Len(t, fixture.reviewer.actors, 1)
	assert.Equal(t, 7, fixture.reviewer.actors[0].UserID, "the saved target user, never the root/reviewer owner, reaches #107")
	assert.Equal(t, "request-2", fixture.reviewer.actors[0].SourceRequestID)
	assert.Equal(t, "instance-1", fixture.ids[0])
	assert.NotEmpty(t, strings.TrimSpace(fixture.text[0]))
	rows := readReviewEvents(t, fixture.db)
	require.Len(t, rows, 2, "the reservation and terminal result use the existing outbox")
	var cursor reviewPipelineCursorFixture
	require.NoError(t, fixture.db.Where("session_id = ? AND consumer = ?", "session-1", "instance-1:revision-1").Take(&cursor).Error)
	assert.EqualValues(t, 2, cursor.TurnSeq)
	assert.Empty(t, cursor.ClaimToken)
	state, err := fixture.sink.StateTx(fixture.db, ReviewResult{
		OperationID: fixture.reviewerOperationID(rows), Consumer: "instance-1:revision-1", InstanceID: "instance-1",
		SessionID: "session-1", UserID: 7, TokenID: 8, RequestID: "request-2", SourceRequestIDs: []string{"request-2"},
		FromTurnSeq: 0, ToTurnSeq: 2, Target: ReviewPosition{TurnSeq: 2, Turn: 2, MessageIndex: 0, MessageHash: strings.Repeat("a", 64), RequestID: "request-2", Ref: "ref-2"},
		Coverage: outcome.Coverage, State: ReviewCommitComplete, Verdict: "allowed", Category: "none",
	})
	require.NoError(t, err)
	assert.Equal(t, ReviewCommitComplete, state)
}

func (f *reviewPipelineFixture) reviewerOperationID(rows []model.AuditEventOutbox) string {
	for _, row := range rows {
		if row.Action == "request_plugin.review_pending" {
			params := decodeReviewOutboxParams(f.db, row.ParamsJson)
			return reviewAuditParamString(params, "operation_id")
		}
	}
	return ""
}

func decodeReviewOutboxParams(db *gorm.DB, raw string) model.AuditFields {
	var envelope struct {
		Other *model.AuditOther `json:"other"`
	}
	if err := common.UnmarshalJsonStr(raw, &envelope); err != nil || envelope.Other == nil {
		return nil
	}
	return envelope.Other.RootInfo
}

func TestReviewPipelineFailedAdvanceRollsBackTerminalAuditAndDoesNotRedispatch(t *testing.T) {
	turns := []ReviewInputTurn{{TurnSeq: 1, Turn: 1, New: true, Messages: []ReviewInputMessage{{Index: 0, Role: "user", Text: "private text"}}}}
	fixture := newReviewPipelineFixture(t, reviewWindowForTest(turns...))
	fixture.cursors.failAdvance = true
	outcome, err := fixture.pipeline(ReviewBudgetRequest{}).Run(t.Context(), reviewRunForTest())
	require.Error(t, err)
	assert.Equal(t, ReviewOutcomeAdvanceFailed, outcome.Reason)
	assert.Equal(t, 1, fixture.reviewer.calls)
	rows := readReviewEvents(t, fixture.db)
	require.Len(t, rows, 1, "the pending reservation survives, but terminal write rolls back with cursor failure")
	assert.Equal(t, "request_plugin.review_pending", rows[0].Action)
	assert.NotContains(t, rows[0].Content, "private text")
	fixture.cursors.failAdvance = false
	outcome, err = fixture.pipeline(ReviewBudgetRequest{}).Run(t.Context(), reviewRunForTest())
	require.NoError(t, err)
	assert.Equal(t, ReviewOutcomePendingUnknown, outcome.Reason)
	assert.Equal(t, 1, fixture.reviewer.calls, "retry never charges the guarded host twice for an unknown result")
	assert.Len(t, readReviewEvents(t, fixture.db), 1)
}

func TestReviewPipelineRecordsUnknownHostResultAndNeverRetriesIt(t *testing.T) {
	turns := []ReviewInputTurn{{TurnSeq: 1, Turn: 1, New: true, Messages: []ReviewInputMessage{{Index: 0, Role: "user", Text: "review me"}}}}
	fixture := newReviewPipelineFixture(t, reviewWindowForTest(turns...))
	fixture.reviewer.verdict = ReviewVerdict{Failure: "timeout"}
	outcome, err := fixture.pipeline(ReviewBudgetRequest{}).Run(t.Context(), reviewRunForTest())
	require.NoError(t, err)
	assert.Equal(t, ReviewOutcomePendingUnknown, outcome.Reason)
	assert.Equal(t, "timeout", outcome.Failure)
	assert.Zero(t, fixture.cursors.advanceCalls)
	rows := readReviewEvents(t, fixture.db)
	require.Len(t, rows, 1)
	assert.Equal(t, "request_plugin.review_pending", rows[0].Action)
	fixture.reviewer.verdict = ReviewVerdict{Verdict: "allowed", Category: "none"}
	outcome, err = fixture.pipeline(ReviewBudgetRequest{}).Run(t.Context(), reviewRunForTest())
	require.NoError(t, err)
	assert.Equal(t, ReviewOutcomePendingUnknown, outcome.Reason)
	assert.Equal(t, 1, fixture.reviewer.calls, "an unknown previous dispatch stays fail-closed")
}

func TestReviewPipelineDoesNotDispatchEmptyOrDroppedPayloads(t *testing.T) {
	for _, state := range []ReviewCommitState{ReviewCommitNoPayload, ReviewCommitSourceUnavailable, ReviewCommitIncomplete} {
		t.Run(string(state), func(t *testing.T) {
			window := ReviewWindow{Unavailable: state == ReviewCommitSourceUnavailable, UnavailableRef: "capture-ref", UnavailableRequestID: "request-dropped"}
			if state == ReviewCommitNoPayload {
				window = reviewWindowForTest(ReviewInputTurn{TurnSeq: 1, Turn: 1, New: true, Messages: []ReviewInputMessage{{Index: 0, Role: "user", Text: " "}}})
			}
			if state == ReviewCommitIncomplete {
				window = reviewWindowForTest(ReviewInputTurn{TurnSeq: 1, Turn: 1, New: true, Messages: []ReviewInputMessage{{Index: 0, Role: "user", Text: reviewLongText(ReviewMaxTextBudget + 1)}}})
			}
			fixture := newReviewPipelineFixture(t, window)
			outcome, err := fixture.pipeline(ReviewBudgetRequest{TextBudget: 1}).Run(t.Context(), reviewRunForTest())
			require.NoError(t, err)
			assert.Zero(t, fixture.reviewer.calls, "empty, dropped and unreviewable turns never call #107")
			rows := readReviewEvents(t, fixture.db)
			require.Len(t, rows, 1, "the terminal provenance is recorded in the existing outbox")
			assert.Equal(t, "request_plugin.review_result", rows[0].Action)
			params := decodeReviewOutboxParams(fixture.db, rows[0].ParamsJson)
			assert.Equal(t, string(state), reviewAuditParamString(params, "state"))
			assert.Contains(t, []string{ReviewOutcomeNothingNew, ReviewOutcomeNoCompleteTurn, ReviewOutcomeSourceUnavailable}, outcome.Reason)
			var cursors int64
			require.NoError(t, fixture.db.Model(&reviewPipelineCursorFixture{}).Count(&cursors).Error)
			assert.Zero(t, cursors)
		})
	}
}

func TestReviewPipelinePendingAndResultShareClaimTransaction(t *testing.T) {
	turns := []ReviewInputTurn{{TurnSeq: 1, Turn: 1, New: true, Messages: []ReviewInputMessage{{Index: 0, Role: "user", Text: "text"}}}}
	fixture := newReviewPipelineFixture(t, reviewWindowForTest(turns...))
	fixture.cursors.failAdvance = true
	_, _ = fixture.pipeline(ReviewBudgetRequest{}).Run(t.Context(), reviewRunForTest())
	var resultCount int64
	require.NoError(t, fixture.db.Model(&model.AuditEventOutbox{}).Where("action = ?", "request_plugin.review_result").Count(&resultCount).Error)
	assert.Zero(t, resultCount, "a cursor fence failure rolls the terminal audit write back")
	assert.EqualValues(t, 1, auditReviewOutboxCount(t, fixture.db, "request_plugin.review_pending"))
}

func auditReviewOutboxCount(t *testing.T, db *gorm.DB, action string) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.Model(&model.AuditEventOutbox{}).Where("action = ?", action).Count(&count).Error)
	return count
}

// Review payload and CPU policy contracts live in audit_review_budget_test.go;
// this file covers pipeline outcomes and the single-transaction evidence fence.
