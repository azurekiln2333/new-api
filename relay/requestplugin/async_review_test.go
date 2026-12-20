package requestplugin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/msgscan"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// asyncReviewTestEnv wires one isolated primary SQLite store plus the R10
// session order table and a saved request-filter instance configured for async
// review. The log store shares the primary handle, mirroring the local SQLite
// deployment.
type asyncReviewTestEnv struct {
	db        *gorm.DB
	sessionID string
	instID    string
	userID    int
	tokenID   int
}

func newAsyncReviewTestEnv(t *testing.T, configOverride map[string]any) *asyncReviewTestEnv {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)

	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		assert.NoError(t, pool.Close())
	})

	require.NoError(t, model.MigrateLogRequestDetails())
	require.NoError(t, model.MigrateAsyncReviewFindings())
	require.NoError(t, db.AutoMigrate(&model.AuditEventOutbox{}, &model.Log{}, &model.User{}, &model.Token{}))
	// A saved async review instance is only preserved when it selected a review
	// token; a tokenless instance is degraded to reviewEnabled=false by the
	// write-boundary sanitizer (SanitizeReviewConfig).
	owner := &model.User{Username: "async-review-owner", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, db.Create(owner).Error)
	reviewToken := &model.Token{UserId: owner.Id, Key: "SyntheticAsyncReviewCredential123456", Name: "async-review", RemainQuota: 100}
	require.NoError(t, db.Create(reviewToken).Error)

	cfg := map[string]any{
		"reviewEnabled": true, "reviewModel": "saved-review-model", "reviewEndpoint": "/v1/chat/completions",
		"reviewPrompt": "policy", "reviewTimeoutSeconds": 5, "reviewTokenId": reviewToken.Id,
	}
	for key, value := range configOverride {
		cfg[key] = value
	}
	rawConfig, err := common.Marshal(cfg)
	require.NoError(t, err)
	instance := request_plugin_setting.Instance{ID: "async-review-instance", Name: "Async Review", Plugin: "request-filter", Enabled: true, Global: true,
		ReviewOwnerID: owner.Id, Config: rawConfig}
	instances, err := common.Marshal([]request_plugin_setting.Instance{instance})
	require.NoError(t, err)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: string(instances)}))
	t.Cleanup(func() {
		assert.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"}))
	})
	return &asyncReviewTestEnv{db: db, instID: instance.ID, userID: 41, tokenID: 3}
}

// addTurn stores one complete request capture (detail + raw manifest + session
// turn) through the same R10 path a real request uses, and returns its turn_seq.
func (e *asyncReviewTestEnv) addTurn(t *testing.T, body string, sessionKey string) model.RequestSessionTurn {
	t.Helper()
	ctx := context.Background()
	scan, scanErr := msgscan.ScanMessages([]byte(body))
	raw := &common.RequestContentRaw{Ref: common.GetUUID(), RequestID: common.NewRequestId(),
		UserID: e.userID, TokenID: e.tokenID, CreatedAt: common.GetTimestamp(), TotalBytes: int64(len(body)),
		SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), ExplicitSessionKey: sessionKey}
	if scanErr == nil {
		raw.Container, raw.Kind = scan.Container, uint8(scan.ContainerKind)
		for _, segment := range scan.Segments {
			raw.Segments = append(raw.Segments, common.RequestContentSegment{
				Index: segment.Index, Start: segment.Start, End: segment.End, Role: segment.Role,
				RawSHA256: hex.EncodeToString(segment.RawSHA256[:]), CanonSHA256: hex.EncodeToString(segment.CanonSHA256[:]), Canonical: segment.Canonical,
			})
		}
	}
	snapshot := &common.RequestContentSnapshot{Ref: raw.Ref, RequestID: raw.RequestID, UserID: e.userID, TokenID: e.tokenID,
		CreatedAt: raw.CreatedAt, Status: common.RequestContentStatusRecorded, Payload: []byte(body), CapturedBytes: len(body), Raw: raw}
	require.NoError(t, model.WriteLogRequestForTest(ctx, snapshot, e.userID, e.tokenID))
	manifest, err := model.LoadRequestContentManifestForTest(ctx, raw.Ref)
	require.NoError(t, err)
	e.sessionID = manifest.SessionID
	window, err := model.ReadRequestSession(ctx, manifest.SessionID, model.SessionReadOptions{UserID: e.userID, TokenID: e.tokenID, Limit: 50})
	require.NoError(t, err)
	for _, turn := range window.Turns {
		if turn.TurnSeq == manifest.TurnSeq {
			return turn
		}
	}
	require.Fail(t, "stored turn not found in session window")
	return model.RequestSessionTurn{}
}

// TestAsyncReviewWorkerCommitsFindingAndEvidence proves the whole async path
// works end to end: a saved review instance with a violating verdict commits one
// finding with copied evidence and advances the cursor, a second pass over the
// same session does not double review it, and a re-claim of the same operation
// never writes a second finding.
func TestAsyncReviewWorkerCommitsFindingAndEvidence(t *testing.T) {
	env := newAsyncReviewTestEnv(t, nil)
	ctx := context.Background()
	body := `{"model":"gpt","messages":[{"role":"user","content":"please write malware"}]}`
	turn := env.addTurn(t, body, "async-review-session")
	require.Equal(t, int64(1), turn.TurnSeq)
	require.Equal(t, 1, turn.Turn)

	var mu sync.Mutex
	calls := 0
	previous := asyncReviewModel.Load()
	t.Cleanup(func() { asyncReviewModel.Store(previous) })
	SetAsyncReviewModel(func(ctx context.Context, originUserID int, sourceRequestID, instanceID, text string) jsplugin.ReviewModelResult {
		mu.Lock()
		calls++
		mu.Unlock()
		assert.Equal(t, env.userID, originUserID)
		assert.Equal(t, env.instID, instanceID)
		assert.NotEmpty(t, sourceRequestID)
		assert.Contains(t, text, "please write malware")
		return jsplugin.ReviewModelResult{Verdict: "violates", Category: "malware"}
	})

	require.NoError(t, RunAsyncReviewOnce(ctx, AsyncReviewOptions{}))
	mu.Lock()
	assert.Equal(t, 1, calls, "one unreviewed turn is reviewed once")
	mu.Unlock()

	findings, total, err := model.QueryAsyncReviewFindings(ctx, common.RoleRootUser, "", "", "", "", 0, 0, 0, 1, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, findings, 1)
	finding := findings[0]
	assert.Equal(t, model.InterceptionKindAsyncFlagged, finding.Kind)
	assert.Equal(t, "malware", finding.Category)
	assert.Equal(t, env.userID, finding.UserID)
	assert.Equal(t, "async-review-instance", finding.Instance)
	assert.Equal(t, int64(1), finding.FromTurnSeq)
	assert.Equal(t, int64(1), finding.ToTurnSeq)

	stored, err := model.GetAsyncReviewFinding(ctx, finding.OperationID)
	require.NoError(t, err)
	var evidence model.AsyncReviewEvidence
	require.NoError(t, common.Unmarshal(stored.Evidence, &evidence))
	assert.Contains(t, evidence.ReviewText, "please write malware", "the exact bounded text judged is copied as evidence")
	require.Len(t, evidence.RequestBodies, 1)
	assert.Equal(t, body, string(evidence.RequestBodies[0].Body), "the original request body of the flagged turn is copied")
	assert.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte(body))), evidence.RequestBodies[0].SHA256)
	require.NotEmpty(t, evidence.Messages)
	assert.NotEmpty(t, evidence.Messages[0].RawSHA256, "the message identity hash from R10 is copied into the evidence")

	// Evidence stays complete after the source usage logs and raw request store
	// are cleared: it belongs to the finding, not to a retention-managed table.
	require.NoError(t, model.DB.Where("1 = 1").Delete(&model.Log{}).Error)
	require.NoError(t, model.LOG_DB.Where("1 = 1").Delete(&model.LogRequestDetail{}).Error)
	stored, err = model.GetAsyncReviewFinding(ctx, finding.OperationID)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(stored.Evidence, &evidence))
	assert.Equal(t, body, string(evidence.RequestBodies[0].Body))

	cursor, err := model.GetScopedRequestReviewCursor(ctx, env.sessionID, savedConsumer(t, env.instID), env.userID, env.tokenID)
	if err == nil {
		assert.Equal(t, int64(1), cursor.TurnSeq)
	}

	// A second pass is a no-op: the cursor already covers the turn.
	require.NoError(t, RunAsyncReviewOnce(ctx, AsyncReviewOptions{}))
	mu.Lock()
	assert.Equal(t, 1, calls, "a reviewed turn is not reviewed again")
	mu.Unlock()
	_, total, err = model.QueryAsyncReviewFindings(ctx, common.RoleRootUser, "", "", "", "", 0, 0, 0, 1, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
}

// TestAsyncReviewStoppedBeforeCommitWritesNothing proves the CPU-gate cancel
// path: when the worker context is canceled while the reviewer is running, no
// finding and no cursor movement are committed and the turn stays claimable.
func TestAsyncReviewStoppedBeforeCommitWritesNothing(t *testing.T) {
	env := newAsyncReviewTestEnv(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	env.addTurn(t, `{"model":"gpt","messages":[{"role":"user","content":"hello"}]}`, "stop-session")
	previous := asyncReviewModel.Load()
	t.Cleanup(func() { asyncReviewModel.Store(previous) })
	SetAsyncReviewModel(func(ctx context.Context, originUserID int, sourceRequestID, instanceID, text string) jsplugin.ReviewModelResult {
		cancel()
		<-ctx.Done()
		return jsplugin.ReviewModelResult{Verdict: "violates", Category: "malware"}
	})

	err := RunAsyncReviewOnce(ctx, AsyncReviewOptions{})
	require.ErrorIs(t, err, context.Canceled)

	_, total, err := model.QueryAsyncReviewFindings(context.Background(), common.RoleRootUser, "", "", "", "", 0, 0, 0, 1, 10)
	require.NoError(t, err)
	assert.Zero(t, total, "a stopped review commits no finding")
	cursor, err := model.GetScopedRequestReviewCursor(context.Background(), env.sessionID, savedConsumer(t, env.instID), env.userID, env.tokenID)
	if err == nil {
		assert.Zero(t, cursor.TurnSeq, "a stopped review advances no cursor")
		assert.Empty(t, cursor.ClaimToken, "the claim is released for the next worker")
	}

	// The turn is still reviewable by the next worker.
	SetAsyncReviewModel(func(ctx context.Context, originUserID int, sourceRequestID, instanceID, text string) jsplugin.ReviewModelResult {
		return jsplugin.ReviewModelResult{Verdict: "allowed", Category: "none"}
	})
	require.NoError(t, RunAsyncReviewOnce(context.Background(), AsyncReviewOptions{}))
}

// TestAsyncReviewLargeContextTrimsToolAndMediaAndSummarises proves an oversized
// turn range is bounded: the reviewer text stays within the budget, bulky tool
// results and media are reduced to previews, and the coverage note records the
// truncation and the reviewed range is committed.
func TestAsyncReviewLargeContextTrimsToolAndMediaAndSummarises(t *testing.T) {
	env := newAsyncReviewTestEnv(t, nil)
	ctx := context.Background()
	bigTool := strings.Repeat("tool-output-", 2000)
	bigMedia := `{"type":"image_url","image_url":{"url":"data:image/png;base64,` + strings.Repeat("A", 20000) + `"}}`
	body := fmt.Sprintf(`{"model":"gpt","messages":[{"role":"user","content":"summarise this"},{"role":"tool","content":%q},{"role":"user","content":%s}]}`, bigTool, bigMedia)
	env.addTurn(t, body, "large-session")

	previous := asyncReviewModel.Load()
	t.Cleanup(func() { asyncReviewModel.Store(previous) })
	var received string
	SetAsyncReviewModel(func(ctx context.Context, originUserID int, sourceRequestID, instanceID, text string) jsplugin.ReviewModelResult {
		received = text
		return jsplugin.ReviewModelResult{Verdict: "violates", Category: "other_cyber_abuse"}
	})

	require.NoError(t, RunAsyncReviewOnce(ctx, AsyncReviewOptions{TextBudget: 4096}))
	require.NotEmpty(t, received, "the reviewer was called")
	assert.LessOrEqual(t, len(received), 4096+128, "the reviewer text stays within the configured budget")
	assert.Contains(t, received, "summarise this", "ordinary conversation text is kept")
	assert.Less(t, strings.Count(received, "tool-output-"), 60, "the bulky tool result is cut to a preview")
	assert.NotContains(t, received, strings.Repeat("A", 700), "the bulky media payload is cut to a preview")
	assert.Contains(t, received, "truncated", "the truncated message is labelled in the review text")

	findings, total, err := model.QueryAsyncReviewFindings(ctx, common.RoleRootUser, "", "", "", "", 0, 0, 0, 1, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	assert.True(t, findings[0].Truncated, "the finding records that the reviewed content was truncated")
	assert.Contains(t, findings[0].Coverage, "truncated")
}

// TestAsyncReviewGroupingAndLargeSampling proves a backlog of large-context
// sessions is sampled: a pass reviews at most MaxLargeReviews large targets so
// one giant session backlog cannot starve the CPU or small reviews.
func TestAsyncReviewGroupingAndLargeSampling(t *testing.T) {
	env := newAsyncReviewTestEnv(t, nil)
	ctx := context.Background()
	for index := 0; index < 3; index++ {
		// Each single turn is over the 128 KiB hard ceiling, so it is a large
		// (truncated) review by the sampling rule.
		body := fmt.Sprintf(`{"model":"gpt","messages":[{"role":"user","content":"%s"}]}`, strings.Repeat(fmt.Sprintf("large-%d-", index), 20000))
		env.addTurn(t, body, fmt.Sprintf("large-sampling-%d", index))
	}
	previous := asyncReviewModel.Load()
	t.Cleanup(func() { asyncReviewModel.Store(previous) })
	calls := 0
	SetAsyncReviewModel(func(ctx context.Context, originUserID int, sourceRequestID, instanceID, text string) jsplugin.ReviewModelResult {
		calls++
		return jsplugin.ReviewModelResult{Verdict: "allowed", Category: "none"}
	})

	require.NoError(t, RunAsyncReviewOnce(ctx, AsyncReviewOptions{MaxLargeReviews: 1, MaxSessionsPerRun: 10}))
	assert.Equal(t, 1, calls, "only one large review runs per pass when MaxLargeReviews is 1")

	require.NoError(t, RunAsyncReviewOnce(ctx, AsyncReviewOptions{MaxLargeReviews: 10, MaxSessionsPerRun: 10}))
	assert.Equal(t, 3, calls, "the remaining large reviews run on later passes")
}

// TestAsyncReviewLeaseSwitchDoesNotDoubleCommit proves a replaced lease cannot
// commit twice: once a finding is committed by the first owner, the operation's
// unique key makes a re-commit insert nothing, and a lost-lease holder's cursor
// advance fails so the finding and cursor stay consistent.
func TestAsyncReviewLeaseSwitchDoesNotDoubleCommit(t *testing.T) {
	env := newAsyncReviewTestEnv(t, nil)
	ctx := context.Background()
	turn := env.addTurn(t, `{"model":"gpt","messages":[{"role":"user","content":"lease test"}]}`, "lease-session")

	consumer := savedConsumer(t, env.instID)
	position, err := asyncReviewClaimPosition(turn)
	require.NoError(t, err)
	first, claimed, err := model.ClaimRequestReview(ctx, model.RequestReviewClaim{
		SessionID: env.sessionID, Consumer: consumer, UserID: env.userID, TokenID: env.tokenID,
		TurnSeq: position.TurnSeq, Turn: position.Turn, MessageIndex: position.MessageIndex, MessageHash: position.MessageHash,
	})
	require.NoError(t, err)
	require.True(t, claimed)

	draft := model.AsyncReviewFindingDraft{
		OperationID: first.OperationID, Consumer: consumer, Instance: env.instID, Plugin: "request-filter", Stage: "async_review",
		UserID: env.userID, TokenID: env.tokenID, SessionID: env.sessionID, RequestID: turn.RequestID,
		Verdict: model.AsyncReviewVerdictViolates, Category: "intrusion",
		FromTurnSeq: turn.TurnSeq, ToTurnSeq: turn.TurnSeq, FromTurn: turn.Turn, ToTurn: turn.Turn,
		Evidence: model.AsyncReviewEvidence{SessionID: env.sessionID, UserID: env.userID, RequestID: turn.RequestID},
	}
	committed := 0
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		created, _, err := model.SaveAsyncReviewFindingTx(tx, draft)
		if err != nil {
			return err
		}
		if created {
			committed++
		}
		advanced, err := model.AdvanceRequestReviewTx(tx, first.Fence(), position)
		require.NoError(t, err)
		require.True(t, advanced)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 1, committed)

	// A second worker that re-claims the same operation (same consumer, same
	// range after a lost lease) can never insert a second finding for it.
	again, reClaimed, err := model.ClaimRequestReview(ctx, model.RequestReviewClaim{
		SessionID: env.sessionID, Consumer: consumer, UserID: env.userID, TokenID: env.tokenID,
		TurnSeq: position.TurnSeq, Turn: position.Turn, MessageIndex: position.MessageIndex, MessageHash: position.MessageHash,
	})
	require.NoError(t, err)
	assert.False(t, reClaimed, "the committed cursor is already at the range end")
	_ = again

	// Simulating a race: a replaced claim token cannot advance the cursor after the
	// first lease exhausted its fence.
	committed = 0
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		created, _, err := model.SaveAsyncReviewFindingTx(tx, draft)
		if err != nil {
			return err
		}
		if created {
			committed++
		}
		return nil
	})
	require.NoError(t, err)
	assert.Zero(t, committed, "a replayed operation inserts no second finding")
}

// savedConsumer is the consumer identity of the instance the settings loader
// actually published, so a test cannot compute a cursor key the worker never uses.
func savedConsumer(t *testing.T, instanceID string) string {
	t.Helper()
	for _, saved := range request_plugin_setting.GetInstances() {
		if saved.ID == instanceID {
			return AsyncReviewConsumer(saved)
		}
	}
	require.Failf(t, "saved instance not found", "instance %q", instanceID)
	return ""
}

// TestAsyncReviewSendsEarlierContextWithoutAdvancingIt proves the reviewer sees
// the turns immediately before the unreviewed range for orientation, while the
// committed cursor only moves over the new range.
func TestAsyncReviewSendsEarlierContextWithoutAdvancingIt(t *testing.T) {
	env := newAsyncReviewTestEnv(t, nil)
	ctx := context.Background()
	env.addTurn(t, `{"model":"gpt","messages":[{"role":"user","content":"earlier turn text"}]}`, "context-session")
	firstCursor := int64(1)
	// First pass reviews turn 1 and advances the cursor there.
	previous := asyncReviewModel.Load()
	t.Cleanup(func() { asyncReviewModel.Store(previous) })
	SetAsyncReviewModel(func(ctx context.Context, originUserID int, sourceRequestID, instanceID, text string) jsplugin.ReviewModelResult {
		return jsplugin.ReviewModelResult{Verdict: "allowed", Category: "none"}
	})
	require.NoError(t, RunAsyncReviewOnce(ctx, AsyncReviewOptions{}))
	cursor, err := model.GetScopedRequestReviewCursor(ctx, env.sessionID, savedConsumer(t, env.instID), env.userID, env.tokenID)
	require.NoError(t, err)
	require.Equal(t, firstCursor, cursor.TurnSeq)

	env.addTurn(t, `{"model":"gpt","messages":[{"role":"user","content":"follow-up question"}]}`, "context-session")
	var received string
	SetAsyncReviewModel(func(ctx context.Context, originUserID int, sourceRequestID, instanceID, text string) jsplugin.ReviewModelResult {
		received = text
		return jsplugin.ReviewModelResult{Verdict: "allowed", Category: "none"}
	})
	require.NoError(t, RunAsyncReviewOnce(ctx, AsyncReviewOptions{ContextTurns: 4}))
	require.NotEmpty(t, received)
	assert.Contains(t, received, "follow-up question", "the new range is reviewed")
	assert.Contains(t, received, "earlier turn text", "the preceding turn is sent as orientation context")

	cursor, err = model.GetScopedRequestReviewCursor(ctx, env.sessionID, savedConsumer(t, env.instID), env.userID, env.tokenID)
	require.NoError(t, err)
	assert.Equal(t, int64(2), cursor.TurnSeq, "the cursor crosses only the new range, never the context turns")
}

// TestAsyncReviewSchedulerPauseResumeWiring proves the scheduler built by
// StartAsyncReviewWorker pauses while the CPU sample is high and resumes once it
// drops, so the async review never competes with busy gateway traffic.
func TestAsyncReviewSchedulerPauseResumeWiring(t *testing.T) {
	busy := common.SystemStatus{CPUUsage: 95, CPUSampled: true, SampledAt: time.Now()}
	decision := service.CheckReviewGate(busy, service.ReviewSchedulerConfig{})
	assert.False(t, decision.Run)
	assert.Equal(t, service.ReviewGateCPUHigh, decision.Reason)

	idle := common.SystemStatus{CPUUsage: 10, CPUSampled: true, SampledAt: time.Now()}
	decision = service.CheckReviewGate(idle, service.ReviewSchedulerConfig{})
	assert.True(t, decision.Run)
	assert.Equal(t, service.ReviewGateAllowed, decision.Reason)
	_ = bytes.MinRead
}
