package service

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type channelCheckinTestExecutor struct {
	mu        sync.Mutex
	status    ChannelCheckinSiteStatus
	statusErr error
	submitErr error
	final     ChannelCheckinSiteStatus
	submitN   int
	periods   []string
}

func (e *channelCheckinTestExecutor) CheckStatus(context.Context, ChannelCheckinTarget) (ChannelCheckinSiteStatus, error) {
	return e.status, e.statusErr
}

// scriptedChannelCheckinExecutor returns the next configured outcome per
// CheckStatus call, so one run can observe a revoked token and the renewal
// that follows it.
type scriptedChannelCheckinExecutor struct {
	mu      sync.Mutex
	status  []ChannelCheckinSiteStatus
	errors  []error
	checked int
	submits int
}

func (e *scriptedChannelCheckinExecutor) CheckStatus(context.Context, ChannelCheckinTarget) (ChannelCheckinSiteStatus, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	index := e.checked
	e.checked++
	if index >= len(e.errors) {
		index = len(e.errors) - 1
	}
	if index < 0 {
		return ChannelCheckinSiteStatus{}, nil
	}
	return e.status[index], e.errors[index]
}

func (e *scriptedChannelCheckinExecutor) SubmitReserved(context.Context, ChannelCheckinTarget, string, ChannelCheckinSiteStatus) (ChannelCheckinSiteStatus, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.submits++
	return ChannelCheckinSiteStatus{}, nil
}

// SubmitReserved mirrors the adapter contract: it records the period it was
// given and reports the configured final confirmation with the outcome error.
func (e *channelCheckinTestExecutor) SubmitReserved(_ context.Context, _ ChannelCheckinTarget, period string, preflight ChannelCheckinSiteStatus) (ChannelCheckinSiteStatus, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.submitN++
	e.periods = append(e.periods, period)
	if e.submitErr != nil {
		return e.final, e.submitErr
	}
	return e.final, nil
}

func (e *channelCheckinTestExecutor) reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.submitN = 0
	e.periods = nil
}

func (e *channelCheckinTestExecutor) submitCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.submitN
}

func setupChannelCheckinRunnerTest(t *testing.T) (*model.Channel, *model.ChannelCheckinState) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "checkin-runner.db")), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Account{}, &model.ChannelCheckinState{}, &model.ChannelCheckinAttempt{}, &model.AuditEventOutbox{}, &model.AuditLog{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.AuthFlow{}))
	previous, previousType := model.DB, common.MainDatabaseType()
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		RegisterChannelCheckinExecutor(nil)
		RegisterChannelCheckinAuthorization(ChannelCheckinAuthorization{})
		model.DB = previous
		common.SetMainDatabaseType(previousType)
		if connection, err := db.DB(); err == nil {
			_ = connection.Close()
		}
	})
	base := "https://site.example.invalid/api"
	channel := &model.Channel{
		Name: "checkin-runner-" + t.Name(), Type: 1, Models: "checkin-model", Key: "test-key", Group: "default",
		Status: common.ChannelStatusEnabled, BaseURL: &base, SiteType: common.GetPointer("newapi"),
	}
	require.NoError(t, db.Create(channel).Error)
	// GORM writes the column default back into the struct; read the stored row so
	// the fixture matches what the runner will re-read inside its transaction.
	require.NoError(t, db.Where("id = ?", channel.Id).Take(channel).Error)
	account := &model.Account{Name: "runner-account", Platform: "newapi", Type: "upstream", Status: "active"}
	require.NoError(t, db.Create(account).Error)
	state := &model.ChannelCheckinState{
		ChannelID: channel.Id, AccountID: account.Id, BindingID: "binding-runner", SiteURL: base,
		TimeZone: "UTC", DailyTime: "08:00", JitterSeconds: 0,
	}
	require.NoError(t, db.Create(state).Error)
	return channel, state
}

// The binding authorization consumes a step-up proof, which writes its own
// transaction. Running that write while the queue transaction holds the same
// SQLite write lock deadlocks for the whole busy timeout and starves every
// other writer, so the authorization must run before the transaction opens.
func TestQueueExistingOrBindChannelCheckinAuthorizesOutsideTheTransaction(t *testing.T) {
	channel, state := setupChannelCheckinRunnerTest(t)
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Delete(&model.ChannelCheckinState{}).Error)

	authorized := false
	_, created, err := QueueExistingOrBindChannelCheckin(t.Context(), channel, string(ChannelCheckinActionCheck), state.AccountID, 1, time.Now(), model.CheckinAuditMeta{}, func(accountID int) bool {
		authorized = true
		require.Equal(t, state.AccountID, accountID)
		// The authorization's own write must complete while the queue is queued.
		proof := &model.AuthFlow{
			TokenHash: common.GetUUID(), Purpose: "security_proof", UserId: 1,
			ExpiresAt: time.Now().Add(time.Minute),
		}
		require.NoError(t, model.DB.Create(proof).Error)
		require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("id = ?", proof.Id).Update("consumed_at", time.Now()).Error)
		return true
	})
	require.NoError(t, err)
	assert.True(t, authorized, "a channel without a binding must be authorized")
	assert.True(t, created)

	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Take(&stored).Error)
	assert.Equal(t, state.AccountID, stored.AccountID)
	assert.Equal(t, string(ChannelCheckinActionCheck), stored.PendingAction)
}

func TestQueueExistingOrBindChannelCheckinKeepsAValidBindingUnauthorized(t *testing.T) {
	channel, state := setupChannelCheckinRunnerTest(t)

	_, created, err := QueueExistingOrBindChannelCheckin(t.Context(), channel, string(ChannelCheckinActionCheck), 0, 1, time.Now(), model.CheckinAuditMeta{}, func(int) bool {
		t.Fatal("an existing valid binding must not re-authorize the account")
		return false
	})
	require.NoError(t, err)
	assert.True(t, created)

	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Take(&stored).Error)
	assert.Equal(t, state.AccountID, stored.AccountID, "the existing binding must be kept")
	assert.Equal(t, string(ChannelCheckinActionCheck), stored.PendingAction)
}

func TestQueueExistingOrBindChannelCheckinWritesNothingWhenUnauthorized(t *testing.T) {
	channel, state := setupChannelCheckinRunnerTest(t)
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Delete(&model.ChannelCheckinState{}).Error)

	_, created, err := QueueExistingOrBindChannelCheckin(t.Context(), channel, string(ChannelCheckinActionCheck), state.AccountID, 1, time.Now(), model.CheckinAuditMeta{}, func(int) bool { return false })
	require.ErrorIs(t, err, ErrChannelCheckinForbidden)
	assert.False(t, created)

	var count int64
	require.NoError(t, model.DB.Model(&model.ChannelCheckinState{}).Where("channel_id = ?", channel.Id).Count(&count).Error)
	assert.Zero(t, count, "a rejected binding must persist nothing")
}

// The binding may be removed or repointed after the outer read saw it as valid.
// The transaction must then refuse to write a new binding the caller never
// authorized.
func TestQueueExistingOrBindChannelCheckinRejectsBindingChangedBeforeTransaction(t *testing.T) {
	channel, state := setupChannelCheckinRunnerTest(t)
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Delete(&model.ChannelCheckinState{}).Error)

	_, created, err := queueExistingOrBindCheckinTx(model.DB, channel, string(ChannelCheckinActionCheck), channel.SiteTypeValue(), ChannelSiteURL(channel), 0, 1, time.Now(), model.CheckinAuditMeta{})
	require.ErrorIs(t, err, ErrChannelCheckinForbidden)
	assert.False(t, created)

	var count int64
	require.NoError(t, model.DB.Model(&model.ChannelCheckinState{}).Where("channel_id = ?", channel.Id).Count(&count).Error)
	assert.Zero(t, count, "an unauthorized binding change must persist nothing")

	require.NoError(t, model.DB.Create(&model.ChannelCheckinState{
		ChannelID: channel.Id, AccountID: state.AccountID, BindingID: "binding-stale", SiteURL: "https://other.example.invalid/api",
	}).Error)
	_, created, err = queueExistingOrBindCheckinTx(model.DB, channel, string(ChannelCheckinActionCheck), channel.SiteTypeValue(), ChannelSiteURL(channel), 0, 1, time.Now(), model.CheckinAuditMeta{})
	require.ErrorIs(t, err, ErrChannelCheckinForbidden)
	assert.False(t, created)

	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Take(&stored).Error)
	assert.Equal(t, "binding-stale", stored.BindingID, "the stale binding must not be replaced without authorization")
}

func TestRunDueChannelCheckinsExecutesPendingCheckinWithSingleSubmit(t *testing.T) {
	_, state := setupChannelCheckinRunnerTest(t)
	executor := &channelCheckinTestExecutor{status: ChannelCheckinSiteStatus{
		Period: "2026-12-17", Eligible: true, Result: ChannelCheckinResultEligible,
		Balance: channelCheckinFloat(12.5), BalanceUnit: "USD",
	}, final: ChannelCheckinSiteStatus{
		Period: "2026-12-17", CheckedIn: true, Result: ChannelCheckinResultCheckedIn,
		Balance: channelCheckinFloat(12.5), BalanceUnit: "USD",
	}}
	RegisterChannelCheckinExecutor(executor)
	state.PendingAction = string(ChannelCheckinActionSubmit)
	state.NextRunAt = time.Now().Add(-time.Minute).Unix()
	state.PendingNextRunAt = state.NextRunAt
	state.RequestID = "request-1"
	require.NoError(t, model.DB.Save(state).Error)

	processed, err := RunDueChannelCheckins(t.Context(), 10)
	require.NoError(t, err)
	assert.Equal(t, 1, processed)
	assert.Equal(t, 1, executor.submitCount())
	assert.Equal(t, []string{"2026-12-17"}, executor.periods)

	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.First(&stored, state.ChannelID).Error)
	assert.Empty(t, stored.PendingAction)
	assert.Equal(t, ChannelCheckinResultCheckedIn, stored.Result)
	assert.Greater(t, stored.NextRunAt, time.Now().Unix())
	assert.NotZero(t, stored.LastConfirmedAt)
}

func TestRunDueChannelCheckinsStopsOnRequiresHumanAndKeepsStateReadOnly(t *testing.T) {
	_, state := setupChannelCheckinRunnerTest(t)
	executor := &channelCheckinTestExecutor{status: ChannelCheckinSiteStatus{
		RequiresHuman: true, Result: ChannelCheckinResultRequiresHuman,
	}}
	RegisterChannelCheckinExecutor(executor)
	state.PendingAction = string(ChannelCheckinActionSubmit)
	state.PendingNextRunAt = time.Now().Add(-time.Minute).Unix()
	state.NextRunAt = time.Now().Add(-time.Minute).Unix()
	require.NoError(t, model.DB.Save(state).Error)

	processed, err := RunDueChannelCheckins(t.Context(), 10)
	require.NoError(t, err)
	assert.Equal(t, 1, processed)
	assert.Zero(t, executor.submitCount(), "requires_human must stop automatic submission")

	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.First(&stored, state.ChannelID).Error)
	assert.Equal(t, ChannelCheckinResultRequiresHuman, stored.Result)
	assert.Empty(t, stored.PendingAction)
}

func TestRunDueChannelCheckinsReportsWhyAHumanIsNeeded(t *testing.T) {
	cases := []struct {
		name       string
		outcomes   []error
		wantResult string
		wantReason string
		wantChecks int
	}{
		{
			name:       "session that could not be renewed asks for the credentials",
			outcomes:   []error{ErrChannelCheckinCredentialExpired},
			wantResult: ChannelCheckinResultRequiresHuman,
			wantReason: ChannelCheckinHumanReasonCredentialsInvalid,
			wantChecks: 1,
		},
		{
			name:       "human challenge is terminal",
			outcomes:   []error{ErrChannelCheckinRequiresHuman},
			wantResult: ChannelCheckinResultRequiresHuman,
			wantReason: ChannelCheckinHumanReasonCodeRequired,
			wantChecks: 1,
		},
		{
			name:       "rejected credential asks for the credentials",
			outcomes:   []error{ErrChannelCheckinCredential},
			wantResult: ChannelCheckinResultRequiresHuman,
			wantReason: ChannelCheckinHumanReasonCredentialsInvalid,
			wantChecks: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, state := setupChannelCheckinRunnerTest(t)
			executor := &scriptedChannelCheckinExecutor{errors: tc.outcomes, status: []ChannelCheckinSiteStatus{
				{Result: ChannelCheckinResultEligible, Eligible: true}, {Result: ChannelCheckinResultEligible, Eligible: true},
			}}
			RegisterChannelCheckinExecutor(executor)
			slot := time.Now().UTC().Add(-time.Minute)
			state.ScheduledDay, state.NextRunAt = slot.Format(time.DateOnly), slot.Unix()
			require.NoError(t, model.DB.Save(state).Error)

			processed, err := RunDueChannelCheckins(t.Context(), 10)
			require.NoError(t, err)
			assert.Equal(t, 1, processed)
			assert.Equal(t, tc.wantChecks, executor.checked, "status reads")
			var stored model.ChannelCheckinState
			require.NoError(t, model.DB.First(&stored, state.ChannelID).Error)
			assert.Equal(t, tc.wantResult, stored.Result)
			assert.Equal(t, tc.wantReason, stored.HumanReason)
			assert.Greater(t, stored.NextRunAt, time.Now().Unix(), "the daily plan moves on")
			assert.Zero(t, executor.submits, "a check never posts a claim")
		})
	}
}

func TestRunDueChannelCheckinsDoesNotSubmitAgainAfterReservedPeriod(t *testing.T) {
	_, state := setupChannelCheckinRunnerTest(t)
	executor := &channelCheckinTestExecutor{status: ChannelCheckinSiteStatus{
		Period: "2026-12-17", Eligible: true, Result: ChannelCheckinResultEligible,
	}}
	RegisterChannelCheckinExecutor(executor)
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		_, err := state.ReserveAttemptTx(tx, "2026-12-17", time.Now().Unix()-1)
		return err
	}))
	state.PendingAction = string(ChannelCheckinActionSubmit)
	state.PendingNextRunAt = time.Now().Add(-time.Minute).Unix()
	state.NextRunAt = time.Now().Add(-time.Minute).Unix()
	require.NoError(t, model.DB.Save(state).Error)

	processed, err := RunDueChannelCheckins(t.Context(), 10)
	require.NoError(t, err)
	assert.Equal(t, 1, processed)
	assert.Zero(t, executor.submitCount(), "a previously reserved period must never be submitted again")
}

func TestRunDueChannelCheckinsClearsOrphanedBinding(t *testing.T) {
	channel, state := setupChannelCheckinRunnerTest(t)
	require.NoError(t, model.DB.Model(channel).Update("site_type", "none").Error)
	state.PendingAction = string(ChannelCheckinActionSubmit)
	state.PendingNextRunAt = time.Now().Add(-time.Minute).Unix()
	state.NextRunAt = time.Now().Add(-time.Minute).Unix()
	require.NoError(t, model.DB.Save(state).Error)

	_, err := RunDueChannelCheckins(t.Context(), 10)
	require.NoError(t, err)

	var count int64
	require.NoError(t, model.DB.Model(&model.ChannelCheckinState{}).Where("channel_id = ?", channel.Id).Count(&count).Error)
	assert.Zero(t, count)
}

func TestChannelCheckinManualCheckThenCheckinUpgradesAndSubmits(t *testing.T) {
	channel, state := setupChannelCheckinRunnerTest(t)
	executor := &channelCheckinTestExecutor{status: ChannelCheckinSiteStatus{
		Period: "2026-12-17", Eligible: true, Result: ChannelCheckinResultEligible,
	}, final: ChannelCheckinSiteStatus{Period: "2026-12-17", CheckedIn: true, Result: ChannelCheckinResultCheckedIn}}
	RegisterChannelCheckinExecutor(executor)
	StateReadyForManualQueue(t, channel, state)
	_, _, err := QueueChannelCheckin(t.Context(), channel, string(ChannelCheckinActionCheck), 1, time.Now(), *state)
	require.NoError(t, err)
	queued, created, err := QueueChannelCheckin(t.Context(), channel, string(ChannelCheckinActionSubmit), 1, time.Now(), *state)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, string(ChannelCheckinActionSubmit), queued.PendingAction, "checkin must upgrade a pending check")
	require.NoError(t, model.DB.Save(&queued).Error)
	processed, err := RunDueChannelCheckins(t.Context(), 10)
	require.NoError(t, err)
	assert.Equal(t, 1, processed)
	assert.Equal(t, 1, executor.submitCount(), "upgraded manual checkin must submit")
}

func TestChannelCheckinQueuesAuditEvent(t *testing.T) {
	channel, state := setupChannelCheckinRunnerTest(t)
	StateReadyForManualQueue(t, channel, state)
	state.PendingAction = ""
	require.NoError(t, model.DB.Save(state).Error)
	_, _, err := QueueChannelCheckin(t.Context(), channel, string(ChannelCheckinActionCheck), 1, time.Now(), *state)
	require.NoError(t, err)
	var count int64
	require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ?", "channel.checkin.request").Count(&count).Error)
	assert.Equal(t, int64(1), count, "request audit event must actually persist")
}

func TestChannelCheckinPendingZeroBalanceSurfacesInSummary(t *testing.T) {
	_, state := setupChannelCheckinRunnerTest(t)
	executor := &channelCheckinTestExecutor{status: ChannelCheckinSiteStatus{
		Period: "2026-12-17", Eligible: true, Result: ChannelCheckinResultEligible,
		Balance: channelCheckinFloat(0), BalanceUnit: "USD",
	}}
	RegisterChannelCheckinExecutor(executor)
	state.PendingAction = string(ChannelCheckinActionCheck)
	state.RequestID = "req-zero"
	state.PendingNextRunAt = time.Now().Add(-time.Minute).Unix()
	state.NextRunAt = time.Now().Add(-time.Minute).Unix()
	require.NoError(t, model.DB.Save(state).Error)
	_, err := RunDueChannelCheckins(t.Context(), 10)
	require.NoError(t, err)
	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.First(&stored, state.ChannelID).Error)
	require.NotNil(t, stored.Balance)
	assert.Equal(t, float64(0), *stored.Balance)
	assert.Equal(t, "USD", stored.BalanceUnit)
}

func StateReadyForManualQueue(t *testing.T, channel *model.Channel, state *model.ChannelCheckinState) {
	t.Helper()
	state.TimeZone = "UTC"
	state.DailyTime = "08:00"
	state.NextRunAt = time.Now().Add(24 * time.Hour).Unix()
	state.ScheduledDay = time.Now().Add(24 * time.Hour).UTC().Format(time.DateOnly)
	state.PlanVersion = 1
	require.NoError(t, model.DB.Save(state).Error)
}

func TestChannelCheckinEligibleCheckIsTerminalAndPreservesConfirmedAt(t *testing.T) {
	_, state := setupChannelCheckinRunnerTest(t)
	executor := &channelCheckinTestExecutor{status: ChannelCheckinSiteStatus{
		Period: "2026-12-17", Eligible: true, Result: ChannelCheckinResultEligible,
	}}
	RegisterChannelCheckinExecutor(executor)
	state.PendingAction = string(ChannelCheckinActionCheck)
	state.RequestID = "request-check"
	state.PendingNextRunAt = time.Now().Add(-time.Minute).Unix()
	state.LastConfirmedAt = time.Now().Add(-24 * time.Hour).Unix()
	state.NextRunAt = time.Now().Add(-time.Minute).Unix()
	require.NoError(t, model.DB.Save(state).Error)

	processed, err := RunDueChannelCheckins(t.Context(), 10)
	require.NoError(t, err)
	assert.Equal(t, 1, processed)

	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.First(&stored, state.ChannelID).Error)
	assert.Empty(t, stored.PendingAction)
	assert.Empty(t, stored.RequestID)
	assert.Equal(t, ChannelCheckinResultEligible, stored.Result)
	assert.Equal(t, state.LastConfirmedAt, stored.LastConfirmedAt)
}

// Every automatic outcome must leave the plan in the future: a slot left in the
// past is due again on every scheduler tick and hammers the site.
func TestRunDueChannelCheckinsMovesTheAutomaticPlanForward(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 30, 0, 0, time.UTC) // 08:30 in Shanghai
	eligible := ChannelCheckinSiteStatus{Result: ChannelCheckinResultEligible, Eligible: true}
	tomorrow := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC).Unix()
	cases := []struct {
		name       string
		executor   *channelCheckinTestExecutor
		retryCount int
		wantResult string
		wantNext   int64
		wantRetry  int
		wantReason string
	}{
		{name: "submitted", executor: &channelCheckinTestExecutor{status: eligible, final: ChannelCheckinSiteStatus{CheckedIn: true, Result: ChannelCheckinResultCheckedIn}}, wantResult: ChannelCheckinResultCheckedIn, wantNext: tomorrow},
		{name: "already checked in", executor: &channelCheckinTestExecutor{status: ChannelCheckinSiteStatus{CheckedIn: true, Result: ChannelCheckinResultCheckedIn}}, wantResult: ChannelCheckinResultCheckedIn, wantNext: tomorrow},
		{name: "human challenge", executor: &channelCheckinTestExecutor{statusErr: ErrChannelCheckinRequiresHuman}, wantResult: ChannelCheckinResultRequiresHuman, wantNext: tomorrow},
		{name: "site disabled", executor: &channelCheckinTestExecutor{status: ChannelCheckinSiteStatus{Disabled: true}}, wantResult: ChannelCheckinResultUnavailable, wantNext: tomorrow},
		{name: "no status endpoint", executor: &channelCheckinTestExecutor{status: ChannelCheckinSiteStatus{Result: ChannelCheckinResultUnsupported}}, wantResult: ChannelCheckinResultUnsupported, wantNext: tomorrow},
		{name: "no claim endpoint", executor: &channelCheckinTestExecutor{status: eligible, submitErr: ErrChannelCheckinSiteUnsupported, final: ChannelCheckinSiteStatus{FailureReason: "synthetic unsupported route"}}, wantResult: ChannelCheckinResultUnsupported, wantNext: tomorrow, wantReason: "synthetic unsupported route"},
		{name: "transient failure", executor: &channelCheckinTestExecutor{statusErr: ErrChannelCheckinSiteRequest}, wantResult: ChannelCheckinResultUnavailable, wantNext: now.Add(5 * time.Minute).Unix(), wantRetry: 1},
		{name: "retries exhausted", executor: &channelCheckinTestExecutor{statusErr: ErrChannelCheckinSiteRequest}, retryCount: 3, wantResult: ChannelCheckinResultUnavailable, wantNext: tomorrow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, state := setupChannelCheckinRunnerTest(t)
			RegisterChannelCheckinExecutor(tc.executor)
			state.TimeZone, state.ScheduledDay, state.NextRunAt, state.RetryCount = "Asia/Shanghai", "2026-12-24", now.Add(-time.Minute).Unix(), tc.retryCount
			require.NoError(t, model.DB.Save(state).Error)

			processed, err := runDueChannelCheckinsAt(t.Context(), 10, now)
			require.NoError(t, err)
			require.Equal(t, 1, processed)
			var stored model.ChannelCheckinState
			require.NoError(t, model.DB.First(&stored, state.ChannelID).Error)
			assert.Equal(t, tc.wantResult, stored.Result)
			assert.Equal(t, tc.wantNext, stored.NextRunAt)
			assert.Equal(t, tc.wantRetry, stored.RetryCount)

			processed, err = runDueChannelCheckinsAt(t.Context(), 10, now.Add(time.Minute))
			require.NoError(t, err)
			assert.Zero(t, processed, "a settled plan is not due again a minute later")

			var settled []model.AuditEventOutbox
			require.NoError(t, model.DB.Where("action = ?", "channel.checkin.settled").Find(&settled).Error)
			require.Len(t, settled, 1, "one outcome writes one audit event")
			if tc.wantReason != "" {
				assert.Contains(t, settled[0].ParamsJson, tc.wantReason)
			}
		})
	}
}
