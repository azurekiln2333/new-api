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
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Account{}, &model.ChannelCheckinState{}, &model.ChannelCheckinAttempt{}, &model.AuditEventOutbox{}, &model.AuditLog{}, &model.SystemTask{}, &model.SystemTaskLock{}))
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
	account := &model.Account{Name: "runner-account", Platform: "newapi", Type: "upstream", Status: "active"}
	require.NoError(t, db.Create(account).Error)
	state := &model.ChannelCheckinState{
		ChannelID: channel.Id, AccountID: account.Id, BindingID: "binding-runner", SiteURL: base,
		TimeZone: "UTC", DailyTime: "08:00", JitterSeconds: 0,
	}
	require.NoError(t, db.Create(state).Error)
	return channel, state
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
