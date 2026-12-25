package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestChannelCheckinScheduleValidation(t *testing.T) {
	for _, test := range []struct {
		name   string
		clock  string
		zone   string
		jitter int
		paused bool
		want   model.ChannelCheckinSchedule
		fail   bool
	}{
		{name: "plain plan", clock: "08:30", zone: "UTC", jitter: 0, want: model.ChannelCheckinSchedule{DailyTime: "08:30", TimeZone: "UTC"}},
		{name: "paused plan keeps values", clock: "23:59", zone: "America/New_York", jitter: 120, paused: true, want: model.ChannelCheckinSchedule{DailyTime: "23:59", TimeZone: "America/New_York", JitterSeconds: 7200, Paused: true}},
		{name: "unset timezone", clock: "08:00", zone: "", fail: true},
		{name: "local timezone is not explicit", clock: "08:00", zone: "Local", fail: true},
		{name: "unknown timezone", clock: "08:00", zone: "Mars/Olympus", fail: true},
		{name: "unpadded hour", clock: "8:00", zone: "UTC", fail: true},
		{name: "hour out of range", clock: "24:00", zone: "UTC", fail: true},
		{name: "minute out of range", clock: "08:60", zone: "UTC", fail: true},
		{name: "empty clock", clock: "", zone: "UTC", fail: true},
		{name: "negative jitter", clock: "08:00", zone: "UTC", jitter: -1, fail: true},
		{name: "jitter above 120 minutes", clock: "08:00", zone: "UTC", jitter: 121, fail: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := ValidateChannelCheckinSchedule(test.clock, test.zone, test.jitter, test.paused)
			if test.fail {
				require.ErrorIs(t, err, ErrChannelCheckinScheduleInvalid)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestSaveChannelCheckinScheduleRearmsAndKeepsRunningClaim(t *testing.T) {
	channel, state := setupChannelCheckinRunnerTest(t)
	require.NoError(t, model.DB.Model(channel).Update("base_url", "https://site.example.invalid").Error)
	channel.BaseURL = common.GetPointer("https://site.example.invalid")
	state.SiteURL = "https://site.example.invalid"
	require.NoError(t, model.DB.Save(state).Error)

	now := time.Date(2026, time.March, 4, 6, 0, 0, 0, time.UTC)
	schedule, err := ValidateChannelCheckinSchedule("09:00", "Asia/Shanghai", 10, false)
	require.NoError(t, err)
	saved, err := SaveChannelCheckinSchedule(t.Context(), channel, schedule, now, model.CheckinAuditMeta{ActorUserId: 7, ActorRole: common.RoleRootUser})
	require.NoError(t, err)
	assert.Equal(t, "09:00", saved.DailyTime)
	assert.Equal(t, "Asia/Shanghai", saved.TimeZone)
	assert.Equal(t, 600, saved.JitterSeconds)
	assert.False(t, saved.Paused)
	assert.Equal(t, state.PlanVersion+1, saved.PlanVersion, "saving a plan supersedes the old claim")
	// 09:00 Shanghai is 01:00 UTC; the 06:00 UTC now is 14:00 Shanghai, so the
	// saved plan rolls to the next local day instead of back-filling today.
	assert.Equal(t, "2026-03-05", saved.ScheduledDay)
	assert.GreaterOrEqual(t, saved.NextRunAt, time.Date(2026, time.March, 5, 1, 0, 0, 0, time.UTC).Unix())
	assert.LessOrEqual(t, saved.NextRunAt, time.Date(2026, time.March, 5, 1, 10, 0, 0, time.UTC).Unix())

	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.First(&stored, state.ChannelID).Error)
	assert.Equal(t, "09:00", stored.DailyTime)
	assert.Equal(t, saved.NextRunAt, stored.NextRunAt)
	assert.Zero(t, stored.ReviewNextRunAt)
	assert.Zero(t, stored.RetryCount)
	var audits int64
	require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ?", "channel.checkin.schedule").Count(&audits).Error)
	assert.Equal(t, int64(1), audits)

	// Pause the plan; a check-in already running holds the version it read and
	// its settlement must be rejected so it cannot overwrite the pause.
	require.NoError(t, model.DB.Model(&model.ChannelCheckinState{}).Where("channel_id = ?", state.ChannelID).Update("paused", true).Error)
	outcome, err := func() (model.CheckinSettleOutcome, error) {
		var result model.CheckinSettleOutcome
		settleErr := model.DB.Transaction(func(tx *gorm.DB) error {
			var txErr error
			result, txErr = model.SettleChannelCheckinTx(tx, model.CheckinSettleInput{
				ChannelID: state.ChannelID, AccountID: state.AccountID, BindingID: state.BindingID,
				PlanVersion: state.PlanVersion, Updates: map[string]any{"result": ChannelCheckinResultUnavailable, "next_run_at": int64(1), "paused": false}, Now: now.Unix(),
			})
			return txErr
		})
		return result, settleErr
	}()
	require.NoError(t, err)
	assert.True(t, outcome.Stale, "a stale automatic settlement must be rejected")
	require.NoError(t, model.DB.First(&stored, state.ChannelID).Error)
	assert.True(t, stored.Paused, "the running claim must not clear the saved pause")
	assert.NotEqual(t, int64(1), stored.NextRunAt)
}

func TestSaveChannelCheckinScheduleRequiresLiveBinding(t *testing.T) {
	channel, _ := setupChannelCheckinRunnerTest(t)
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Delete(&model.ChannelCheckinState{}).Error)
	schedule, err := ValidateChannelCheckinSchedule("08:00", "UTC", 0, false)
	require.NoError(t, err)
	_, err = SaveChannelCheckinSchedule(t.Context(), channel, schedule, time.Now(), model.CheckinAuditMeta{})
	require.ErrorIs(t, err, ErrChannelCheckinNotConfigured)

	// A channel whose site changed no longer owns the stored binding: the
	// stale row must be refused rather than rewritten for the new site.
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Delete(&model.ChannelCheckinState{}).Error)
	require.NoError(t, model.DB.Model(channel).Update("base_url", "https://other.example.invalid").Error)
	other, err := model.GetChannelById(channel.Id, false)
	require.NoError(t, err)
	require.Equal(t, "https://other.example.invalid", other.GetBaseURL())
	require.Equal(t, "newapi", other.SiteTypeValue())
	createData := map[string]any{"channel_id": channel.Id, "account_id": 1, "binding_id": "binding-stale", "site_url": "https://site.example.invalid", "time_zone": "UTC", "daily_time": "08:00"}
	require.NoError(t, model.DB.Model(&model.ChannelCheckinState{}).Create(createData).Error)
	_, err = SaveChannelCheckinSchedule(t.Context(), other, schedule, time.Now(), model.CheckinAuditMeta{})
	require.ErrorIs(t, err, ErrChannelCheckinNotConfigured)
}

func TestChannelCheckinPauseSkipsAutomaticWorkAndKeepsManualQueue(t *testing.T) {
	channel, state := setupChannelCheckinRunnerTest(t)
	now := time.Date(2026, time.March, 4, 8, 30, 0, 0, time.UTC)
	due := model.ChannelCheckinState{
		ChannelID: 1, AccountID: 2, BindingID: "b", SiteURL: "https://site.example.invalid/api",
		TimeZone: "UTC", DailyTime: "08:00", ScheduledDay: "2026-03-04", NextRunAt: now.Add(-time.Hour).Unix(),
	}
	assert.True(t, ChannelCheckinDueAt(due, now))

	due.Paused = true
	assert.False(t, ChannelCheckinDueAt(due, now), "a paused automatic plan is never due")

	due.ReviewNextRunAt = now.Add(-time.Hour).Unix()
	assert.False(t, ChannelCheckinDueAt(due, now), "a paused review slot is never due")

	due.PendingAction = string(ChannelCheckinActionCheck)
	due.PendingNextRunAt = now.Add(-time.Minute).Unix()
	assert.True(t, ChannelCheckinDueAt(due, now), "a queued manual action still runs while paused")

	// The runner skips a paused automatic row entirely, then still claims a
	// manual row on the same paused binding.
	executor := &channelCheckinTestExecutor{
		status: ChannelCheckinSiteStatus{Period: "2026-12-17", Eligible: true, Result: ChannelCheckinResultEligible},
		final:  ChannelCheckinSiteStatus{Period: "2026-12-17", CheckedIn: true, Result: ChannelCheckinResultCheckedIn},
	}
	RegisterChannelCheckinExecutor(executor)
	state.Paused = true
	state.ScheduledDay = "2026-03-04"
	state.NextRunAt = time.Now().Add(-time.Hour).Unix()
	state.ReviewNextRunAt = time.Now().Add(-time.Hour).Unix()
	state.PendingAction = ""
	state.RequestID = ""
	require.NoError(t, model.DB.Save(state).Error)
	processed, err := runDueChannelCheckinsAt(t.Context(), 10, time.Now())
	require.NoError(t, err)
	assert.Zero(t, processed, "the paused automatic row must not be claimed")
	assert.Zero(t, executor.submitCount())

	state.PendingAction = string(ChannelCheckinActionSubmit)
	state.RequestID = "manual-1"
	state.PendingNextRunAt = time.Now().Add(-time.Minute).Unix()
	require.NoError(t, model.DB.Save(state).Error)
	processed, err = runDueChannelCheckinsAt(t.Context(), 10, time.Now())
	require.NoError(t, err)
	assert.Equal(t, 1, processed, "a manual check-in still runs while paused")
	assert.Equal(t, 1, executor.submitCount())

	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.First(&stored, channel.Id).Error)
	assert.True(t, stored.Paused, "settling must not clear the pause")
	assert.Equal(t, ChannelCheckinResultCheckedIn, stored.Result)
}

func TestChannelCheckinPauseStopsPostSettlementRearm(t *testing.T) {
	channel, state := setupChannelCheckinRunnerTest(t)
	require.NoError(t, model.DB.Model(channel).Update("base_url", "https://site.example.invalid").Error)
	channel.BaseURL = common.GetPointer("https://site.example.invalid")
	now := time.Now()
	state.SiteURL = "https://site.example.invalid"
	state.Paused = true
	state.ScheduledDay = "2026-12-17"
	state.NextRunAt = now.Add(time.Hour).Unix()
	require.NoError(t, model.DB.Save(state).Error)

	// A confirmed check-in on a paused row records the result but arms nothing.
	err := settleChannelCheckinResult(t.Context(), state, ChannelCheckinResultCheckedIn, channelCheckinFloat(1), "USD", true, true, false, now, model.ChannelCheckinTaskLease{}, true)
	require.NoError(t, err)
	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.First(&stored, state.ChannelID).Error)
	assert.True(t, stored.Paused)
	assert.Equal(t, ChannelCheckinResultCheckedIn, stored.Result)
	assert.Zero(t, stored.NextRunAt)
	assert.Zero(t, stored.ScheduledDay)

	// A transient automatic failure on a paused row does not schedule a retry.
	err = settleChannelCheckinResult(t.Context(), state, ChannelCheckinResultUnavailable, nil, "", false, false, true, now, model.ChannelCheckinTaskLease{}, true)
	require.NoError(t, err)
	require.NoError(t, model.DB.First(&stored, state.ChannelID).Error)
	assert.Zero(t, stored.NextRunAt)
	assert.Zero(t, stored.ReviewNextRunAt)

	// Resuming re-arms from now: the paused period is not made up.
	saved, err := SaveChannelCheckinSchedule(t.Context(), channel, model.ChannelCheckinSchedule{DailyTime: "08:00", TimeZone: "UTC"}, now, model.CheckinAuditMeta{})
	require.NoError(t, err)
	assert.False(t, saved.Paused)
	assert.Greater(t, saved.NextRunAt, now.Unix())
	assert.Equal(t, "UTC", saved.TimeZone)
}

func TestChannelCheckinSummaryExposesScheduleAndHumanReason(t *testing.T) {
	base := model.ChannelCheckinState{
		ChannelID: 5, AccountID: 9, SiteURL: "https://site.example.invalid/api/",
		DailyTime: "07:15", TimeZone: "Asia/Shanghai", JitterSeconds: 900, Paused: true,
		Result: ChannelCheckinResultCheckedIn, HumanReason: ChannelCheckinHumanReasonCodeRequired,
	}
	summary := ChannelCheckinSummaryOf(base)
	assert.Equal(t, "07:15", summary.DailyTime)
	assert.Equal(t, "Asia/Shanghai", summary.TimeZone)
	assert.Equal(t, 15, summary.JitterMinutes)
	assert.True(t, summary.Paused)
	assert.Empty(t, summary.HumanReason, "a non-human result never carries a human reason")

	for _, test := range []struct {
		stored string
		want   string
	}{
		{ChannelCheckinHumanReasonCodeRequired, ChannelCheckinHumanReasonCodeRequired},
		{ChannelCheckinHumanReasonSiteChallenge, ChannelCheckinHumanReasonSiteChallenge},
		{ChannelCheckinHumanReasonCredentialsInvalid, ChannelCheckinHumanReasonCredentialsInvalid},
		{"", ChannelCheckinHumanReasonCodeRequired},
		{"legacy-value", ChannelCheckinHumanReasonCodeRequired},
	} {
		base.Result, base.HumanReason = ChannelCheckinResultRequiresHuman, test.stored
		assert.Equal(t, test.want, ChannelCheckinSummaryOf(base).HumanReason, test.stored)
	}

	// The runner records the reason the adapter reported, and the next
	// ordinary outcome clears it.
	_, state := setupChannelCheckinRunnerTest(t)
	for _, test := range []struct {
		name   string
		status ChannelCheckinSiteStatus
		err    error
		want   string
	}{
		{name: "site challenge from status", status: ChannelCheckinSiteStatus{RequiresHuman: true, HumanReason: ChannelCheckinHumanReasonSiteChallenge}, want: ChannelCheckinHumanReasonSiteChallenge},
		{name: "credentials invalid from error", err: ErrChannelCheckinCredential, want: ChannelCheckinHumanReasonCredentialsInvalid},
		{name: "challenge error", err: channelCheckinSiteChallenge(), want: ChannelCheckinHumanReasonSiteChallenge},
		{name: "unanswered second factor", status: ChannelCheckinSiteStatus{RequiresHuman: true}, want: ChannelCheckinHumanReasonCodeRequired},
	} {
		t.Run(test.name, func(t *testing.T) {
			executor := &channelCheckinTestExecutor{status: test.status, statusErr: test.err}
			RegisterChannelCheckinExecutor(executor)
			row := *state
			row.PendingAction = ""
			row.RequestID = ""
			row.NextRunAt = time.Now().Add(-time.Minute).Unix()
			row.ScheduledDay = time.Now().UTC().Format(time.DateOnly)
			require.NoError(t, model.DB.Save(&row).Error)
			_, err := runDueChannelCheckinsAt(t.Context(), 10, time.Now())
			require.NoError(t, err)
			var stored model.ChannelCheckinState
			require.NoError(t, model.DB.First(&stored, row.ChannelID).Error)
			assert.Equal(t, ChannelCheckinResultRequiresHuman, stored.Result)
			assert.Equal(t, test.want, stored.HumanReason)
			assert.Equal(t, test.want, ChannelCheckinSummaryOf(stored).HumanReason)
		})
	}
	executor := &channelCheckinTestExecutor{status: ChannelCheckinSiteStatus{Period: "2026-12-17", Eligible: true, Result: ChannelCheckinResultEligible}}
	RegisterChannelCheckinExecutor(executor)
	row := *state
	row.PendingAction = string(ChannelCheckinActionCheck)
	row.RequestID = "clear-reason"
	row.PendingNextRunAt = time.Now().Add(-time.Minute).Unix()
	row.Result = ChannelCheckinResultRequiresHuman
	row.HumanReason = ChannelCheckinHumanReasonCodeRequired
	require.NoError(t, model.DB.Save(&row).Error)
	processed, err := runDueChannelCheckinsAt(t.Context(), 10, time.Now())
	require.NoError(t, err)
	assert.Equal(t, 1, processed)
	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.First(&stored, row.ChannelID).Error)
	assert.Equal(t, ChannelCheckinResultEligible, stored.Result)
	assert.Empty(t, stored.HumanReason)
	assert.Empty(t, ChannelCheckinSummaryOf(stored).HumanReason)
}

// channelCheckinLoginFixture prepares one binding awaiting a human code and a
// channel whose canonical site URL matches it.
func channelCheckinLoginFixture(t *testing.T) (*model.Channel, *model.ChannelCheckinState) {
	t.Helper()
	channel, state := setupChannelCheckinRunnerTest(t)
	const site = "https://site.example.invalid"
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).Update("base_url", "https://site.example.invalid").Error)
	channel.BaseURL = common.GetPointer("https://site.example.invalid")
	state.SiteURL = site
	state.Result = ChannelCheckinResultRequiresHuman
	state.HumanReason = ChannelCheckinHumanReasonCodeRequired
	state.PendingAction = ""
	state.RequestID = ""
	state.NextRunAt = time.Now().Add(time.Hour).Unix()
	state.ScheduledDay = time.Now().Add(time.Hour).UTC().Format(time.DateOnly)
	require.NoError(t, model.DB.Save(state).Error)
	channelCheckinLoginClearFailures(state.AccountID)
	return channel, state
}

func TestChannelCheckinLoginAcceptsHumanCodeAndClearsReason(t *testing.T) {
	channel, state := channelCheckinLoginFixture(t)
	now := time.Unix(1_800_000_000, 0)
	var receivedBody string
	saved := false
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch request.Method + " " + request.URL.Path {
				case "GET /api/user/login/encryption-key":
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				case "POST /api/user/login":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"require_2fa":true}}`), nil
				case "POST /api/user/login/2fa":
					body, _ := io.ReadAll(request.Body)
					receivedBody = string(body)
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"access_token":"synthetic-access","session":{"sid":"synthetic-sid"}}}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{
				AccessToken: "synthetic-expired", RefreshToken: "synthetic-refresh-1", ExpiresAt: now.Add(-time.Minute).Unix(),
				Username: "synthetic@example.invalid", Password: "synthetic-password",
			}, nil
		},
		saveSession: func(_ context.Context, _ ChannelCheckinTarget, session channelCheckinSession) error {
			saved = true
			assert.Equal(t, "synthetic-access", session.AccessToken)
			assert.Equal(t, "synthetic-sid", session.SessionID)
			// The submitted code is never written to the account credentials.
			assert.Empty(t, session.SuppliedCode, "saved sessions never carry the code")
			assert.Empty(t, session.TOTP)
			return nil
		},
		nowFunc: func() time.Time { return now },
	}

	got, reason, err := adapter.loginWithCode(t.Context(), channel, now, "654321", model.CheckinAuditMeta{ActorUserId: 3, ActorRole: common.RoleRootUser, AuthMethod: "session"})
	require.NoError(t, err, "login failed: %v", err)
	assert.Empty(t, reason)
	assert.True(t, saved, "the rotated token pair is written back")
	assert.Equal(t, ChannelCheckinResultEligible, got.Result)
	assert.Empty(t, got.HumanReason)

	var payload struct {
		Code string `json:"code"`
	}
	require.NoError(t, common.Unmarshal([]byte(receivedBody), &payload))
	assert.Equal(t, "654321", payload.Code, "the human code answers the second factor when no TOTP secret is stored: body=%q", receivedBody)

	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.First(&stored, state.ChannelID).Error)
	assert.Equal(t, ChannelCheckinResultEligible, stored.Result)
	assert.Empty(t, stored.HumanReason)
	assert.Equal(t, ChannelCheckinHumanReasonCodeRequired, state.HumanReason, "the in-memory row keeps what was read; the stored row changed")

	// The code never appears in any stored audit event.
	var events []model.AuditLog
	require.NoError(t, model.DB.Find(&events).Error)
	for _, event := range events {
		encoded, marshalErr := common.Marshal(event)
		require.NoError(t, marshalErr)
		assert.NotContains(t, string(encoded), "654321")
	}
}

func TestChannelCheckinLoginRejectsChallengesAndRateLimits(t *testing.T) {
	channel, state := channelCheckinLoginFixture(t)
	now := time.Unix(1_800_000_000, 0)
	calls := 0
	var accept, challenge atomic.Bool
	challenge.Store(true)
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch request.Method + " " + request.URL.Path {
				case "GET /api/user/login/encryption-key":
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				case "POST /api/user/login":
					calls++
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"require_2fa":true}}`), nil
				case "POST /api/user/login/2fa":
					calls++
					if accept.Load() {
						return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"access_token":"synthetic-access","session":{"sid":"synthetic-sid"}}}`), nil
					}
					if challenge.Load() {
						return channelCheckinResponse(http.StatusForbidden, `{"success":false,"message":"Turnstile verification required"}`), nil
					}
					return channelCheckinResponse(http.StatusOK, `{"success":false,"message":"invalid verification code"}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{Username: "synthetic@example.invalid", Password: "synthetic-password"}, nil
		},
		saveSession: func(context.Context, ChannelCheckinTarget, channelCheckinSession) error { return nil },
		nowFunc:     func() time.Time { return now },
	}

	// A site-side challenge is never bypassed and is reported as such.
	_, reason, err := adapter.loginWithCode(t.Context(), channel, now, "111111", model.CheckinAuditMeta{})
	require.ErrorIs(t, err, ErrChannelCheckinSiteChallenge, "login failed: %v", err)
	assert.Equal(t, ChannelCheckinHumanReasonSiteChallenge, reason)
	assert.Equal(t, 2, calls, "a challenge is never retried")
	assert.Zero(t, channelCheckinLoginRetryAfter(state.AccountID, now), "a site challenge does not burn the code allowance")
	challenge.Store(false)

	// Five rejected codes exhaust the allowance; the sixth attempt is refused
	// before the site is called.
	channelCheckinLoginClearFailures(state.AccountID)
	for i := range channelCheckinLoginAttemptMax {
		_, reason, err = adapter.loginWithCode(t.Context(), channel, now, "000000", model.CheckinAuditMeta{})
		require.ErrorIs(t, err, ErrChannelCheckinLoginCodeInvalid, "attempt %d", i+1)
		assert.Equal(t, ChannelCheckinHumanReasonCodeRequired, reason)
	}
	callsBefore := calls
	_, _, err = adapter.loginWithCode(t.Context(), channel, now, "000000", model.CheckinAuditMeta{})
	require.ErrorIs(t, err, ErrChannelCheckinLoginRateLimited)
	assert.Equal(t, callsBefore, calls, "a rate-limited attempt never reaches the site")
	assert.Positive(t, channelCheckinLoginRetryAfter(state.AccountID, now))
	// The window expires and a correct code succeeds again.
	channelCheckinLoginClearFailures(state.AccountID)
	accept.Store(true)
	got, _, err := adapter.loginWithCode(t.Context(), channel, now.Add(channelCheckinLoginAttemptWindow+time.Minute), "222222", model.CheckinAuditMeta{})
	require.NoError(t, err)
	assert.Equal(t, ChannelCheckinResultEligible, got.Result)
}

func TestChannelCheckinLoginRunsUnderTheRenewalLock(t *testing.T) {
	channel, state := channelCheckinLoginFixture(t)
	now := time.Unix(1_800_000_000, 0)
	var lockMu sync.Mutex
	lockHeld, peak := 0, 0
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				if request.URL.Path == "/api/user/login/2fa" {
					lockMu.Lock()
					peak = max(peak, lockHeld)
					lockMu.Unlock()
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"access_token":"synthetic-access","session":{"sid":"synthetic-sid"}}}`), nil
				}
				if request.URL.Path == "/api/user/login" {
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"require_2fa":true}}`), nil
				}
				return channelCheckinResponse(http.StatusNotFound, `{}`), nil
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{Username: "synthetic@example.invalid", Password: "synthetic-password"}, nil
		},
		saveSession: func(context.Context, ChannelCheckinTarget, channelCheckinSession) error { return nil },
		nowFunc:     func() time.Time { return now },
		lockAccount: func(_ context.Context, accountID int) (func(), error) {
			assert.Equal(t, state.AccountID, accountID)
			lockMu.Lock()
			lockHeld++
			lockMu.Unlock()
			return func() {
				lockMu.Lock()
				lockHeld--
				lockMu.Unlock()
			}, nil
		},
	}
	_, _, err := adapter.loginWithCode(t.Context(), channel, now, "654321", model.CheckinAuditMeta{})
	require.NoError(t, err, "login failed: %v", err)
	lockMu.Lock()
	defer lockMu.Unlock()
	assert.Equal(t, 1, peak, "the login runs with the per-account renewal lock held")
	assert.Zero(t, lockHeld, "and releases it afterwards")
}

var _ = errors.Is
