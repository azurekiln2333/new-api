package service

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var (
	// ErrChannelCheckinNotConfigured is returned when the channel has no bound
	// site type or check-in account, or a manual request arrived while the
	// stored binding no longer matches the channel configuration.
	ErrChannelCheckinNotConfigured = errors.New("channel check-in is not configured")
	// ErrChannelCheckinUnavailableState is returned when the site adapter, or
	// the account credential it needs, cannot service the request right now.
	ErrChannelCheckinUnavailableState = errors.New("channel check-in is currently unavailable")
	// ErrChannelCheckinForbidden reports a binding change the caller lacks a
	// sensitive check-in binding authorization for.
	ErrChannelCheckinForbidden = errors.New("channel check-in binding is not authorized")
)

type channelCheckinLeaseContextKey struct{}

// ChannelCheckinSummary is the safe state shown to administrators and written
// into audit metadata. It never contains credentials, response bodies, or raw
// provider messages.
type ChannelCheckinSummary struct {
	ChannelID       int      `json:"channel_id"`
	AccountID       int      `json:"account_id"`
	SiteURL         string   `json:"site_url"`
	DailyTime       string   `json:"daily_time"`
	TimeZone        string   `json:"time_zone"`
	JitterMinutes   int      `json:"jitter_minutes"`
	Paused          bool     `json:"paused"`
	HumanReason     string   `json:"human_reason"`
	PendingAction   string   `json:"pending_action"`
	RequestID       string   `json:"request_id"`
	Result          string   `json:"result"`
	LastCheckedAt   int64    `json:"last_checked_at"`
	LastConfirmedAt int64    `json:"last_confirmed_at"`
	NextRunAt       int64    `json:"next_run_at"`
	ReviewNextRunAt int64    `json:"review_next_run_at,omitempty"`
	ScheduledDay    string   `json:"scheduled_day"`
	Balance         *float64 `json:"balance,omitempty"`
	BalanceUnit     string   `json:"balance_unit,omitempty"`
	RetryCount      int      `json:"retry_count"`
}

// Human-attention reasons surfaced by the summary. Only a requires_human
// result carries one; every other state reports an empty reason.
const (
	ChannelCheckinHumanReasonCodeRequired       = "code_required"
	ChannelCheckinHumanReasonSiteChallenge      = "site_challenge"
	ChannelCheckinHumanReasonCredentialsInvalid = "credentials_invalid"
)

func ChannelCheckinSummaryOf(s model.ChannelCheckinState) ChannelCheckinSummary {
	humanReason := ""
	if s.Result == ChannelCheckinResultRequiresHuman {
		humanReason = s.HumanReason
		if humanReason != ChannelCheckinHumanReasonSiteChallenge && humanReason != ChannelCheckinHumanReasonCredentialsInvalid {
			humanReason = ChannelCheckinHumanReasonCodeRequired
		}
	}
	return ChannelCheckinSummary{
		ChannelID: s.ChannelID, AccountID: s.AccountID, SiteURL: model.CanonicalChannelCheckinSiteURL(s.SiteURL),
		DailyTime: s.DailyTime, TimeZone: s.TimeZone, JitterMinutes: s.JitterSeconds / 60, Paused: s.Paused,
		HumanReason:   humanReason,
		PendingAction: s.PendingAction, RequestID: s.RequestID, Result: s.Result,
		LastCheckedAt: s.LastCheckedAt, LastConfirmedAt: s.LastConfirmedAt,
		NextRunAt: s.NextRunAt, ReviewNextRunAt: s.ReviewNextRunAt, ScheduledDay: s.ScheduledDay,
		Balance: s.Balance, BalanceUnit: s.BalanceUnit, RetryCount: s.RetryCount,
	}
}

// channelCheckinHumanReason classifies a requires_human outcome from what the
// adapter reported: a site-side challenge (Turnstile, captcha, passkey) cannot
// be answered with a code, a rejected stored credential needs the account
// edited, and everything else is an unanswered second-factor challenge.
func channelCheckinHumanReason(cause error) string {
	switch {
	case errors.Is(cause, ErrChannelCheckinSiteChallenge):
		return ChannelCheckinHumanReasonSiteChallenge
	case errors.Is(cause, ErrChannelCheckinCredential), errors.Is(cause, ErrChannelCheckinCredentialExpired):
		return ChannelCheckinHumanReasonCredentialsInvalid
	default:
		return ChannelCheckinHumanReasonCodeRequired
	}
}

// channelCheckinHumanReasonOf prefers the adapter's explicit reason and falls
// back to the error chain of the failed call.
func channelCheckinHumanReasonOf(status ChannelCheckinSiteStatus, cause error) string {
	if status.HumanReason != "" {
		return status.HumanReason
	}
	return channelCheckinHumanReason(cause)
}

// WithChannelCheckinLease stores the running system task lease on the handler
// context so reservations and settlements validate it inside their transactions.
func WithChannelCheckinLease(ctx context.Context, lease model.ChannelCheckinTaskLease) context.Context {
	return context.WithValue(ctx, channelCheckinLeaseContextKey{}, lease)
}

func channelCheckinLeaseFrom(ctx context.Context) model.ChannelCheckinTaskLease {
	lease, _ := ctx.Value(channelCheckinLeaseContextKey{}).(model.ChannelCheckinTaskLease)
	return lease
}

// ChannelSiteURL returns the canonical site root used to scope shared check-in
// attempts. It is derived from the channel's effective base URL (including a
// provider default when the explicit value is empty).
func ChannelSiteURL(channel *model.Channel) string {
	if channel == nil {
		return ""
	}
	return model.CanonicalChannelCheckinSiteURL(channel.GetBaseURL())
}

// ToggleChannelCheckinBinding creates or updates the channel's durable check-in
// binding. SiteType must be newapi or sub2api and AccountID must reference an
// active, non-deleted account on the matching platform. A live binding is kept
// when the account, canonical site URL and binding ID are unchanged; a changed
// or missing binding gets a fresh BindingID and a fresh schedule. The channel
// row is re-read inside the binding transaction, which locks the account, and
// the binding audit commits with the binding.
func ToggleChannelCheckinBinding(ctx context.Context, channel *model.Channel, accountID int, now time.Time, schedule model.ChannelCheckinState) (model.ChannelCheckinState, bool, error) {
	return toggleChannelCheckinBinding(ctx, channel, accountID, now, model.CheckinScheduleInput{
		TimeZone: schedule.TimeZone, DailyTime: schedule.DailyTime, JitterSeconds: schedule.JitterSeconds,
	}, model.CheckinAuditMeta{})
}

func toggleChannelCheckinBinding(ctx context.Context, channel *model.Channel, accountID int, now time.Time, input model.CheckinScheduleInput, meta model.CheckinAuditMeta) (model.ChannelCheckinState, bool, error) {
	if channel == nil || channel.Id <= 0 {
		return model.ChannelCheckinState{}, false, ErrChannelCheckinNotConfigured
	}
	siteType := channel.SiteTypeValue()
	if siteType != "newapi" && siteType != "sub2api" {
		return model.ChannelCheckinState{}, false, ErrChannelCheckinNotConfigured
	}
	siteURL := ChannelSiteURL(channel)
	if siteURL == "" || accountID <= 0 {
		return model.ChannelCheckinState{}, false, ErrChannelCheckinNotConfigured
	}
	if input.TimeZone == "" {
		input.TimeZone = "UTC"
	}
	var state model.ChannelCheckinState
	changed := false
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The channel row is locked and re-read first: a binding is only saved
		// for the site type and canonical effective site URL persisted now.
		projection, ok, err := model.LockedChannelCheckinProjection(tx, channel.Id)
		if err != nil {
			return err
		}
		if !ok || projection.SiteType != siteType || projection.SiteURL != siteURL {
			return ErrChannelCheckinNotConfigured
		}
		state, changed, err = model.SaveChannelCheckinBinding(tx, channel.Id, accountID, siteType, siteURL, now.Unix(), input, func(next *model.ChannelCheckinState) error {
			draft := *next
			draft.LastConfirmedAt = 0
			day, runAt, calcErr := NextChannelCheckinRun(draft, now, rand.Float64)
			if calcErr != nil {
				return calcErr
			}
			next.ScheduledDay, next.NextRunAt, next.PlanVersion = day, runAt, 1
			return nil
		}, meta)
		return err
	})
	if err != nil {
		if errors.Is(err, model.ErrChannelCheckinBindingInvalid) {
			return model.ChannelCheckinState{}, false, ErrChannelCheckinNotConfigured
		}
		return model.ChannelCheckinState{}, false, err
	}
	return state, changed, nil
}

// queueExistingOrBindCheckinTx writes one manual action inside the caller's
// transaction. bindAccountID is the account the caller authorized outside this
// transaction, or zero when the binding was already valid then. The binding is
// re-checked here; a binding that changed between the authorization read and
// this transaction without a pre-authorized account fails closed with
// ErrChannelCheckinForbidden instead of writing an unauthorized binding.
func queueExistingOrBindCheckinTx(tx *gorm.DB, channel *model.Channel, action string, siteType, siteURL string, bindAccountID, requestedBy int, now time.Time, meta model.CheckinAuditMeta) (model.ChannelCheckinState, bool, error) {
	var result model.ChannelCheckinState
	created := false
	projection, ok, err := model.LockedChannelCheckinProjection(tx, channel.Id)
	if err != nil {
		return result, false, err
	}
	if !ok || projection.SiteType != siteType || projection.SiteURL != siteURL {
		return result, false, ErrChannelCheckinNotConfigured
	}
	var existing model.ChannelCheckinState
	err = tx.Where("channel_id = ?", channel.Id).Take(&existing).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return result, false, err
	}
	bound := existing.ChannelID != 0 && existing.AccountID > 0 && existing.BindingID != "" &&
		existing.IsCanonicalChannelCheckinSite() && existing.SiteURL == siteURL
	if !bound {
		if bindAccountID <= 0 {
			// The binding this transaction must write was not authorized by the
			// caller: another writer removed or repointed it after the check.
			return result, false, ErrChannelCheckinForbidden
		}
		input := model.CheckinScheduleInput{TimeZone: existing.TimeZone, DailyTime: existing.DailyTime, JitterSeconds: existing.JitterSeconds}
		if input.TimeZone == "" {
			input.TimeZone = "UTC"
		}
		if input.DailyTime == "" {
			input.DailyTime = "08:00"
		}
		if _, _, err := model.SaveChannelCheckinBinding(tx, channel.Id, bindAccountID, siteType, siteURL, now.Unix(), input, func(next *model.ChannelCheckinState) error {
			draft := *next
			draft.LastConfirmedAt = 0
			day, runAt, calcErr := NextChannelCheckinRun(draft, now, rand.Float64)
			if calcErr != nil {
				return calcErr
			}
			next.ScheduledDay, next.NextRunAt, next.PlanVersion = day, runAt, 1
			return nil
		}, meta); err != nil {
			if errors.Is(err, model.ErrChannelCheckinBindingInvalid) {
				return result, false, ErrChannelCheckinNotConfigured
			}
			return result, false, err
		}
		if err := tx.Where("channel_id = ?", channel.Id).Take(&existing).Error; err != nil {
			return result, false, err
		}
	}
	result, created, err = model.QueueChannelCheckinTx(tx, model.CheckinQueueInput{
		ChannelID: channel.Id, AccountID: existing.AccountID, SiteType: siteType, BindingID: existing.BindingID,
		RequestID: common.NewRequestId(), RequestedBy: requestedBy, Action: action, Now: now.Unix(), Meta: meta,
	})
	if err != nil {
		if errors.Is(err, model.ErrChannelCheckinBindingInvalid) {
			return result, false, ErrChannelCheckinNotConfigured
		}
		return result, false, err
	}
	return result, created, nil
}

// channelCheckinBindingNeedsAuthorization reports whether the channel currently
// has no valid binding for the given canonical site, and returns the account a
// pending binding row already names (zero when there is none).
func channelCheckinBindingNeedsAuthorization(ctx context.Context, channelID int, siteURL string) (bool, int, error) {
	var existing model.ChannelCheckinState
	err := model.DB.WithContext(ctx).Where("channel_id = ?", channelID).Take(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	bound := existing.ChannelID != 0 && existing.AccountID > 0 && existing.BindingID != "" &&
		existing.IsCanonicalChannelCheckinSite() && existing.SiteURL == siteURL
	if bound {
		return false, existing.AccountID, nil
	}
	return true, existing.AccountID, nil
}

// QueueExistingOrBindChannelCheckin queues a manual action for one channel in
// a single transaction. An existing valid binding for the channel is used as
// is and only needs the channel action permission the route already enforces.
// When there is no valid binding (no row, or the row no longer matches the
// persisted site), accountID selects a new binding and authorizeBind must
// approve it; an unauthorized attempt returns ErrChannelCheckinForbidden and
// persists nothing.
//
// authorizeBind runs outside the database transaction. It may consume a
// step-up proof, which writes its own transaction, and a nested write while
// this transaction holds the connection's write lock deadlocks on SQLite and
// stalls writers on every dialect.
func QueueExistingOrBindChannelCheckin(ctx context.Context, channel *model.Channel, action string, accountID, requestedBy int, now time.Time, meta model.CheckinAuditMeta, authorizeBind func(accountID int) bool) (model.ChannelCheckinState, bool, error) {
	if channel == nil || channel.Id <= 0 || (action != string(ChannelCheckinActionCheck) && action != string(ChannelCheckinActionSubmit)) {
		return model.ChannelCheckinState{}, false, ErrChannelCheckinNotConfigured
	}
	siteType := channel.SiteTypeValue()
	siteURL := ChannelSiteURL(channel)
	if (siteType != "newapi" && siteType != "sub2api") || siteURL == "" {
		return model.ChannelCheckinState{}, false, ErrChannelCheckinNotConfigured
	}
	if meta.AuthMethod == "" {
		meta.AuthMethod = "session"
	}
	needsAuth, boundAccountID, err := channelCheckinBindingNeedsAuthorization(ctx, channel.Id, siteURL)
	if err != nil {
		return model.ChannelCheckinState{}, false, err
	}
	bindAccountID := 0
	if needsAuth {
		if accountID <= 0 {
			accountID = boundAccountID
		}
		if accountID <= 0 {
			return model.ChannelCheckinState{}, false, ErrChannelCheckinNotConfigured
		}
		if authorizeBind == nil || !authorizeBind(accountID) {
			return model.ChannelCheckinState{}, false, ErrChannelCheckinForbidden
		}
		bindAccountID = accountID
	}
	var result model.ChannelCheckinState
	created := false
	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var txErr error
		result, created, txErr = queueExistingOrBindCheckinTx(tx, channel, action, siteType, siteURL, bindAccountID, requestedBy, now, meta)
		return txErr
	})
	if err != nil {
		return model.ChannelCheckinState{}, false, err
	}
	return result, created, nil
}

// QueueChannelCheckin validates the binding at the requested action and stores
// a durable, idempotent request with a same-transaction audit outbox event.
// The caller passes the timezone and daily schedule chosen for the binding.
// A repeated request while the same action is pending returns the existing
// request ID; a checkin upgrades a pending check.
func QueueChannelCheckin(ctx context.Context, channel *model.Channel, action string, requestedBy int, now time.Time, schedule model.ChannelCheckinState) (model.ChannelCheckinState, bool, error) {
	if channel == nil || channel.Id <= 0 || (action != string(ChannelCheckinActionCheck) && action != string(ChannelCheckinActionSubmit)) {
		return model.ChannelCheckinState{}, false, ErrChannelCheckinNotConfigured
	}
	siteType := channel.SiteTypeValue()
	siteURL := ChannelSiteURL(channel)
	if (siteType != "newapi" && siteType != "sub2api") || siteURL == "" || schedule.AccountID <= 0 || schedule.BindingID == "" {
		return model.ChannelCheckinState{}, false, ErrChannelCheckinNotConfigured
	}
	var state model.ChannelCheckinState
	created := false
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		projection, ok, err := model.LockedChannelCheckinProjection(tx, channel.Id)
		if err != nil {
			return err
		}
		if !ok || projection.SiteType != siteType || projection.SiteURL != siteURL {
			return ErrChannelCheckinNotConfigured
		}
		state, created, err = model.QueueChannelCheckinTx(tx, model.CheckinQueueInput{
			ChannelID: channel.Id, AccountID: schedule.AccountID, SiteType: siteType, BindingID: schedule.BindingID,
			RequestID: common.NewRequestId(), RequestedBy: requestedBy, Action: action, Now: now.Unix(), Meta: model.CheckinAuditMeta{},
		})
		if errors.Is(err, model.ErrChannelCheckinBindingInvalid) {
			return ErrChannelCheckinNotConfigured
		}
		return err
	})
	if err != nil {
		return model.ChannelCheckinState{}, false, err
	}
	return state, created, nil
}

// ChannelCheckinDue reports whether a stored check-in row is due at now.
func ChannelCheckinDue(state model.ChannelCheckinState, now time.Time) bool {
	return ChannelCheckinDueAt(state, now)
}

// ChannelCheckinDueAt is ChannelCheckinDue with an explicit clock. A pending
// manual action is due at PendingNextRunAt and still runs while paused. Without
// one, a paused row is never due: the automatic plan (NextRunAt, and the
// read-only review slot of an unconfirmed submission) stays disarmed until the
// plan is resumed and re-armed. Otherwise the automatic plan is due from its
// ScheduledDay and NextRunAt slot in the binding's zone.
func ChannelCheckinDueAt(state model.ChannelCheckinState, now time.Time) bool {
	if state.PendingAction != "" {
		manualAt := state.PendingNextRunAt
		if manualAt == 0 {
			manualAt = state.NextRunAt
		}
		return manualAt > 0 && now.Unix() >= manualAt
	}
	if state.Paused {
		return false
	}
	if state.ReviewNextRunAt > 0 {
		return now.Unix() >= state.ReviewNextRunAt
	}
	if state.ScheduledDay == "" || state.NextRunAt <= 0 || now.Unix() < state.NextRunAt {
		return false
	}
	return now.In(channelCheckinLocation(state)).Format(time.DateOnly) >= state.ScheduledDay
}

// RunDueChannelCheckins executes up to limit due manual and scheduled check-in
// rows inside the caller's system task lease. Rows are read with a stable
// primary-key cursor so one due kind cannot hide another. Network calls happen
// outside any database transaction.
func RunDueChannelCheckins(ctx context.Context, limit int) (int, error) {
	return runDueChannelCheckinsAt(ctx, limit, time.Now())
}

func runDueChannelCheckinsAt(ctx context.Context, limit int, now time.Time) (int, error) {
	if limit <= 0 {
		limit = 20
	}
	lease := channelCheckinLeaseFrom(ctx)
	due, err := dueChannelCheckins(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	processed := 0
	var firstErr error
	for i := range due {
		if ctx.Err() != nil {
			return processed, ctx.Err()
		}
		candidate := due[i]
		if err := runChannelCheckinBinding(ctx, &candidate, now, lease); err != nil && firstErr == nil {
			firstErr = err
		}
		processed++
	}
	return processed, firstErr
}

// dueChannelCheckins returns at most limit rows that are due at now, walking
// the table with a stable primary-key cursor so rows rejected by the precise
// predicate cannot starve due rows out of the result. The SQL filter uses the
// effective due field of each row's own kind.
func dueChannelCheckins(ctx context.Context, now time.Time, limit int) ([]model.ChannelCheckinState, error) {
	if limit <= 0 {
		return nil, nil
	}
	due := make([]model.ChannelCheckinState, 0, limit)
	cursor := 0
	for len(due) < limit {
		query := model.DB.WithContext(ctx).Model(&model.ChannelCheckinState{}).
			Where("channel_id > ?", cursor).
			Where("(pending_action <> '' AND pending_next_run_at > 0 AND pending_next_run_at <= ?) OR (paused = ? AND pending_action = '' AND review_next_run_at > 0 AND review_next_run_at <= ?) OR (paused = ? AND pending_action = '' AND review_next_run_at = 0 AND next_run_at > 0 AND next_run_at <= ?)", now.Unix(), false, now.Unix(), false, now.Unix()).
			Order("channel_id ASC").Limit(max(limit*2, 64))
		var page []model.ChannelCheckinState
		if err := query.Find(&page).Error; err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		for i := range page {
			cursor = page[i].ChannelID
			if !ChannelCheckinDueAt(page[i], now) {
				continue
			}
			due = append(due, page[i])
			if len(due) >= limit {
				break
			}
		}
	}
	return due, nil
}

// ChannelCheckinHasDue reports whether at least one row is due at now using
// the same effective predicate the runner claims from.
func ChannelCheckinHasDue(ctx context.Context, now time.Time) bool {
	due, err := dueChannelCheckins(ctx, now, 1)
	return err == nil && len(due) > 0
}

func channelCheckinLocation(state model.ChannelCheckinState) *time.Location {
	if state.TimeZone != "" {
		if loaded, err := time.LoadLocation(state.TimeZone); err == nil {
			return loaded
		}
	}
	return time.UTC
}

var (
	// ErrChannelCheckinLeaseLost reports a runner that no longer owns the
	// system task lease; nothing it computed is written.
	ErrChannelCheckinLeaseLost = model.ErrSystemTaskLockLost
	errChannelCheckinStale     = errors.New("channel check-in claim superseded")
	errChannelCheckinChanged   = errors.New("channel check-in binding changed")
)

// channelCheckinBindingCurrent reads the persisted channel inside a short
// transaction and reports the canonical site it names. It never trusts a
// cached channel value when deciding whether a binding is stale.
func channelCheckinBindingCurrent(ctx context.Context, channelID int) (model.ChannelCheckinChannel, bool, error) {
	var current model.ChannelCheckinChannel
	found := false
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		projection, ok, err := model.LockedChannelCheckinProjection(tx, channelID)
		if err != nil {
			return err
		}
		if ok {
			current, found = projection, true
		}
		return nil
	})
	return current, found, err
}

// sameChannelCheckinDay reports whether the last confirmation is on the local day of now.
// worked on: completing it through the current plan is enough.
func sameChannelCheckinDay(lastConfirmedAt int64, now time.Time, state model.ChannelCheckinState) bool {
	return lastConfirmedAt > 0 && time.Unix(lastConfirmedAt, 0).In(channelCheckinLocation(state)).Format(time.DateOnly) == now.In(channelCheckinLocation(state)).Format(time.DateOnly)
}

// runChannelCheckinBinding handles one due row. Every database write is a
// short transaction that validates the task lease, the persisted binding and
// the claim owner; network calls happen outside any transaction.
func runChannelCheckinBinding(ctx context.Context, state *model.ChannelCheckinState, now time.Time, lease model.ChannelCheckinTaskLease) error {
	binding, exists, err := channelCheckinBindingCurrent(ctx, state.ChannelID)
	if err != nil {
		// A short-lived read failure must not delete a valid binding.
		return err
	}
	if !exists || (binding.SiteType != "newapi" && binding.SiteType != "sub2api") ||
		binding.SiteURL != model.CanonicalChannelCheckinSiteURL(state.SiteURL) || state.AccountID <= 0 || state.BindingID == "" {
		// The persisted channel no longer names this binding. Delete only the
		// exact row that was scanned, and only while it still carries the same
		// binding ID and account; a newer binding is kept.
		return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			_, err := model.DeleteStaleChannelCheckinTx(tx, state.ChannelID, state.AccountID, state.BindingID)
			return err
		})
	}
	target := ChannelCheckinTarget{
		ChannelID: state.ChannelID, SiteType: binding.SiteType, AccountID: state.AccountID,
		BindingID: state.BindingID, SiteURL: binding.SiteURL,
	}
	if err := ValidateChannelCheckinTarget(ctx, target); err != nil && !errors.Is(err, ErrChannelCheckinAuthorizationUnavailable) {
		return settleChannelCheckinFailure(ctx, state, now, lease)
	}
	executor := channelCheckinExecutorSnapshot()
	if executor == nil {
		return settleChannelCheckinFailure(ctx, state, now, lease)
	}
	// A stored pending action is manual (read-only check or explicit submit).
	// With no pending action the row is an automatic plan: on its scheduled
	// slot it may submit; on a review slot (ReviewNextRunAt set) it only
	// confirms the period already submitted and never posts.
	manual := state.PendingAction != ""
	review := !manual && state.ReviewNextRunAt > 0
	action := string(ChannelCheckinActionCheck)
	if manual && state.PendingAction == string(ChannelCheckinActionSubmit) || !manual && !review {
		action = string(ChannelCheckinActionSubmit)
	}
	status, err := executor.CheckStatus(ctx, target)
	if err != nil {
		return settleChannelCheckinRenewalFailure(ctx, state, err, now, lease)
	}
	if status.RequiresHuman {
		return settleChannelCheckinHuman(ctx, state, status, nil, now, lease)
	}
	if status.Result == ChannelCheckinResultUnsupported {
		// The site has no check-in endpoint: retrying the same day is useless,
		// so a manual request ends and the daily plan moves to its next slot.
		return settleChannelCheckinResult(ctx, state, ChannelCheckinResultUnsupported, nil, "", false, false, false, now, lease, true)
	}
	if status.Disabled {
		return settleChannelCheckinResult(ctx, state, ChannelCheckinResultUnavailable, status.Balance, status.BalanceUnit, false, false, false, now, lease, true)
	}
	if action == string(ChannelCheckinActionCheck) {
		result := status.Result
		if result == "" {
			result = ChannelCheckinResultUnavailable
		}
		if status.CheckedIn {
			result = ChannelCheckinResultCheckedIn
		} else if status.Eligible {
			result = ChannelCheckinResultEligible
		}
		advance := result == ChannelCheckinResultCheckedIn && !sameChannelCheckinDay(state.LastConfirmedAt, now, *state)
		return settleChannelCheckinResult(ctx, state, result, status.Balance, status.BalanceUnit, advance, true, false, now, lease, true)
	}
	if status.CheckedIn {
		// A confirmation on a later day advances LastConfirmedAt; a same-day
		// confirmation keeps it.
		advance := !sameChannelCheckinDay(state.LastConfirmedAt, now, *state)
		return settleChannelCheckinResult(ctx, state, ChannelCheckinResultCheckedIn, status.Balance, status.BalanceUnit, advance, false, true, now, lease, true)
	}
	if !status.Eligible || status.Result != ChannelCheckinResultEligible {
		if review {
			return settleChannelCheckinReview(ctx, state, status, "", now, lease)
		}
		if manual {
			return settleChannelCheckinResult(ctx, state, ChannelCheckinResultUnavailable, status.Balance, status.BalanceUnit, false, false, false, now, lease, true)
		}
		// Automatic plan: the site is neither checked in nor eligible; re-arm
		// the next day instead of treating it as a transient error.
		return settleChannelCheckinResult(ctx, state, ChannelCheckinResultUnavailable, status.Balance, status.BalanceUnit, false, false, true, now, lease, true)
	}
	if review {
		// A review slot never posts, even when the site would allow a claim;
		// the next automatic slot resumes normal submission.
		return settleChannelCheckinReview(ctx, state, status, "", now, lease)
	}
	period := status.Period
	if period == "" {
		period = nominalChannelCheckinPeriod(state, now)
	}
	outcome, reserveErr := reserveChannelCheckinAttempt(ctx, state, period, now, action, lease)
	if reserveErr != nil {
		if errors.Is(reserveErr, ErrChannelCheckinLeaseLost) {
			return reserveErr
		}
		return settleChannelCheckinFailure(ctx, state, now, lease)
	}
	if !outcome.Won {
		// This period already has a persisted submission intent. Only the site
		// can confirm it; this run stays read-only and never claims checked_in.
		return settleChannelCheckinPending(ctx, state, status, period, now, lease)
	}
	// The single POST happens here, after the reservation committed. The
	// pre-submit status already read above decides eligibility, route and
	// credentials; no further GET stands between the reservation and the POST.
	final, submitErr := submitReservedChannelCheckin(ctx, executor, target, period, status)
	if submitErr != nil && errors.Is(submitErr, ErrChannelCheckinLeaseLost) {
		return submitErr
	}
	if final.Balance != nil {
		if balanceErr := persistChannelCheckinBalance(ctx, target, final, lease, now); balanceErr != nil {
			return balanceErr
		}
	}
	if submitErr == nil && !final.CheckedIn {
		// Contract violation by an executor that reported success without a
		// confirmed status: never record checked_in without confirmation.
		submitErr = ErrChannelCheckinNotConfirmed
	}
	if submitErr == nil {
		advance := !sameChannelCheckinDay(state.LastConfirmedAt, now, *state)
		return settleChannelCheckinResult(ctx, state, ChannelCheckinResultCheckedIn, final.Balance, final.BalanceUnit, advance, false, true, now, lease, true)
	}
	if errors.Is(submitErr, ErrChannelCheckinRequiresHuman) {
		return settleChannelCheckinHuman(ctx, state, final, submitErr, now, lease)
	}
	if errors.Is(submitErr, ErrChannelCheckinAlreadyDone) {
		// The site has this period confirmed; confirm it again read-only so a
		// definitive check-in result and its balance are recorded.
		if final.CheckedIn && final.Period != "" && final.Period != period {
			return settleChannelCheckinReview(ctx, state, final, period, now, lease)
		}
		advance := !sameChannelCheckinDay(state.LastConfirmedAt, now, *state)
		return settleChannelCheckinResult(ctx, state, ChannelCheckinResultCheckedIn, final.Balance, final.BalanceUnit, advance, false, true, now, lease, true)
	}
	if errors.Is(submitErr, ErrChannelCheckinSiteDisabled) || errors.Is(submitErr, ErrChannelCheckinSiteUnsupported) || errors.Is(submitErr, ErrChannelCheckinUnavailable) {
		// The site explicitly refused the single POST: a definitive outcome,
		// never pending. The settlement audit records the cause.
		result := ChannelCheckinResultUnavailable
		if errors.Is(submitErr, ErrChannelCheckinSiteUnsupported) {
			result = ChannelCheckinResultUnsupported
		}
		return settleChannelCheckinResultReason(ctx, state, result, final.Balance, final.BalanceUnit, false, false, false, now, lease, true, final.FailureReason)
	}
	// A claim was sent but its outcome is not confirmed (timeout, lost
	// connection, 409, or a result not yet visible). Keep the period pending:
	// only read-only confirmation runs for it, never a second POST.
	status.Result = ChannelCheckinResultEligible
	return settleChannelCheckinPending(ctx, state, status, period, now, lease)
}

// submitReservedChannelCheckin performs the one allowed POST through the
// executor contract. The adapter returns the final confirmation with its
// outcome; a runner never posts a second time for the period.
func submitReservedChannelCheckin(ctx context.Context, executor ChannelCheckinExecutor, target ChannelCheckinTarget, period string, preflight ChannelCheckinSiteStatus) (ChannelCheckinSiteStatus, error) {
	return executor.SubmitReserved(ctx, target, period, preflight)
}

func reserveChannelCheckinAttempt(ctx context.Context, state *model.ChannelCheckinState, period string, now time.Time, action string, lease model.ChannelCheckinTaskLease) (model.CheckinReserveOutcome, error) {
	var outcome model.CheckinReserveOutcome
	manual := state.PendingAction != ""
	siteType := channelCheckinSiteType(ctx, state.ChannelID)
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		outcome, err = model.ReserveChannelCheckinAttemptTx(tx, model.CheckinReserveInput{
			ChannelID: state.ChannelID, AccountID: state.AccountID, SiteType: siteType,
			BindingID: state.BindingID, SiteURL: model.CanonicalChannelCheckinSiteURL(state.SiteURL),
			Period: period, Action: state.PendingAction, Now: now.Unix(), Plan: state.PlanVersion,
			RequestID: state.RequestID, Manual: manual, Meta: channelCheckinAuditMeta(lease, state), Lease: lease,
		})
		return err
	})
	if err != nil {
		return outcome, err
	}
	if outcome.LeaseLost {
		return outcome, ErrChannelCheckinLeaseLost
	}
	if outcome.Changed {
		return outcome, errChannelCheckinChanged
	}
	if outcome.Stale {
		return outcome, errChannelCheckinStale
	}
	if outcome.RequestID != "" && state.RequestID == "" {
		state.RequestID = outcome.RequestID
	}
	return outcome, nil
}

func channelCheckinAuditMeta(lease model.ChannelCheckinTaskLease, state *model.ChannelCheckinState) model.CheckinAuditMeta {
	meta := model.CheckinAuditMeta{TaskID: lease.TaskID, Runner: lease.RunnerID}
	if state != nil && state.RequestedBy > 0 {
		meta.ActorUserId = state.RequestedBy
		meta.AuthMethod = "session"
	}
	return meta
}

// channelCheckinSiteType reads the site type the persisted channel currently
// names inside a short transaction. The caller already confirmed the binding
// names that same persisted channel, so this is the persisted channel's type.
func channelCheckinSiteType(ctx context.Context, channelID int) string {
	var siteType string
	_ = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		projection, ok, err := model.LockedChannelCheckinProjection(tx, channelID)
		if err == nil && ok {
			siteType = projection.SiteType
		}
		return nil
	})
	return siteType
}

// settleChannelCheckinPending records a reserved or sent claim whose outcome is
// not confirmed: the result is pending, the next automatic slot is a read-only
// review stored in ReviewNextRunAt (never derived from the scan time), and the
// daily plan fields stay untouched.
func settleChannelCheckinPending(ctx context.Context, state *model.ChannelCheckinState, status ChannelCheckinSiteStatus, period string, now time.Time, lease model.ChannelCheckinTaskLease) error {
	base := now
	if state.ReviewNextRunAt > 0 {
		base = time.Unix(state.ReviewNextRunAt, 0)
	} else if state.NextRunAt > 0 && state.NextRunAt < now.Unix() {
		base = time.Unix(state.NextRunAt, 0)
	}
	delay := 30 * time.Minute
	if state.RetryCount >= 1 {
		delay = 6 * time.Hour
	}
	next := base.Add(delay)
	if next.Unix() <= now.Unix() {
		next = now.Add(delay)
	}
	updates := map[string]any{
		"last_checked_at":    now.Unix(),
		"result":             ChannelCheckinResultPending,
		"review_next_run_at": next.Unix(),
		"retry_count":        max(state.RetryCount, 1),
	}
	if status.Balance != nil {
		updates["balance"] = *status.Balance
		updates["balance_unit"] = status.BalanceUnit
	}
	return applyChannelCheckinSettlement(ctx, state, updates, ChannelCheckinResultPending, period, now, lease, true)
}

// settleChannelCheckinRenewalFailure classifies a renewal-stage error: a human
// challenge or a sign-in the site rejected ends the run with the reason to fix,
// a canceled context propagates, and every other failure stays on the bounded
// transient path.
func settleChannelCheckinRenewalFailure(ctx context.Context, state *model.ChannelCheckinState, err error, now time.Time, lease model.ChannelCheckinTaskLease) error {
	if errors.Is(err, ErrChannelCheckinRequiresHuman) || errors.Is(err, ErrChannelCheckinCredential) || errors.Is(err, ErrChannelCheckinCredentialExpired) {
		return settleChannelCheckinHuman(ctx, state, ChannelCheckinSiteStatus{}, err, now, lease)
	}
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return ctx.Err()
	}
	return settleChannelCheckinFailure(ctx, state, now, lease)
}

// settleChannelCheckinReview records an automatic read-only confirmation of a
// period whose claim is already reserved or unconfirmed. It never posts.
func settleChannelCheckinReview(ctx context.Context, state *model.ChannelCheckinState, status ChannelCheckinSiteStatus, period string, now time.Time, lease model.ChannelCheckinTaskLease) error {
	if status.CheckedIn {
		advance := !sameChannelCheckinDay(state.LastConfirmedAt, now, *state)
		if status.Period == "" || period == "" || status.Period == period {
			return settleChannelCheckinResult(ctx, state, ChannelCheckinResultCheckedIn, status.Balance, status.BalanceUnit, advance, false, true, now, lease, true)
		}
	}
	return settleChannelCheckinPending(ctx, state, status, period, now, lease)
}

// settleChannelCheckinHuman records a requires_human outcome with the reason
// the summary surfaces so the console can offer the matching recovery step.
func settleChannelCheckinHuman(ctx context.Context, state *model.ChannelCheckinState, status ChannelCheckinSiteStatus, cause error, now time.Time, lease model.ChannelCheckinTaskLease) error {
	return settleChannelCheckinResultReason(ctx, state, ChannelCheckinResultRequiresHuman, status.Balance, status.BalanceUnit, false, false, false, now, lease, true, channelCheckinHumanReasonOf(status, cause))
}

// settleChannelCheckinFailure records a transient failure before or without a
// reservation: a manual request backs off 5, 15, 45 minutes; an automatic
// plan re-arms with the same backoff and recalculates across the boundary.
func settleChannelCheckinFailure(ctx context.Context, state *model.ChannelCheckinState, now time.Time, lease model.ChannelCheckinTaskLease) error {
	return settleChannelCheckinResult(ctx, state, ChannelCheckinResultUnavailable, nil, "", false, false, true, now, lease, true)
}

// settleChannelCheckinResult persists one outcome. confirmed advances
// LastConfirmedAt; a result that checks in successfully re-arms the next day
// and clears the review slot. An automatic transient failure retries at 5,
// 15, 45 minutes. A manual request keeps its pending action with the backoff
// or is completed.
func settleChannelCheckinResult(ctx context.Context, state *model.ChannelCheckinState, result string, balance *float64, unit string, confirmed bool, terminal bool, rearm bool, now time.Time, lease model.ChannelCheckinTaskLease, audit bool) error {
	return settleChannelCheckinResultReason(ctx, state, result, balance, unit, confirmed, terminal, rearm, now, lease, audit, "")
}

// settleChannelCheckinResultReason is settleChannelCheckinResult with the safe,
// non-provider cause recorded in the settlement audit.
func settleChannelCheckinResultReason(ctx context.Context, state *model.ChannelCheckinState, result string, balance *float64, unit string, confirmed bool, terminal bool, rearm bool, now time.Time, lease model.ChannelCheckinTaskLease, audit bool, reason string) error {
	humanReason := ""
	if result == ChannelCheckinResultRequiresHuman {
		humanReason = reason
	}
	updates := map[string]any{"last_checked_at": now.Unix(), "result": result, "human_reason": humanReason}
	if balance != nil {
		updates["balance"] = *balance
		updates["balance_unit"] = unit
	}
	if confirmed {
		updates["last_confirmed_at"] = now.Unix()
	}
	if state.PendingAction != "" {
		// A manual request keeps its claim until its own action completes: a
		// checked-in result or a terminal outcome, or a transient failure that
		// exhausts the bounded backoff. An observation of the current period
		// never completes someone else's claim.
		if !rearm || result == ChannelCheckinResultCheckedIn {
			updates["pending_action"] = ""
			updates["request_id"] = ""
			updates["pending_next_run_at"] = int64(0)
			updates["retry_count"] = 0
			if result == ChannelCheckinResultCheckedIn {
				rearmChannelCheckinPlan(updates, state, now)
			} else {
				updates["review_next_run_at"] = int64(0)
			}
			return applyChannelCheckinSettlementWithReason(ctx, state, updates, result, "", now, lease, audit, reason)
		}
		retry := state.RetryCount + 1
		if retry > 3 {
			updates["pending_action"] = ""
			updates["request_id"] = ""
			updates["pending_next_run_at"] = int64(0)
			updates["retry_count"] = 0
			return applyChannelCheckinSettlementWithReason(ctx, state, updates, result, "", now, lease, audit, reason)
		}
		updates["retry_count"] = retry
		updates["pending_next_run_at"] = now.Add(channelCheckinRetryDelay(retry)).Unix()
		return applyChannelCheckinSettlementWithReason(ctx, state, updates, result, "", now, lease, audit, reason)
	}
	// Automatic plan. A transient failure retries after 5, 15 and 45 minutes
	// while that stays on the same local day; every other outcome, exhausted
	// retries included, moves to the next daily slot, so a settled plan is
	// never left due in the past.
	if retry := state.RetryCount + 1; rearm && !state.Paused && result != ChannelCheckinResultCheckedIn && retry <= 3 {
		nextAt := now.Add(channelCheckinRetryDelay(retry))
		if sameChannelCheckinDay(now.Unix(), nextAt, *state) {
			updates["plan_version"] = state.PlanVersion + 1
			updates["review_next_run_at"] = int64(0)
			updates["retry_count"] = retry
			updates["scheduled_day"] = nominalChannelCheckinPeriod(state, now)
			updates["next_run_at"] = nextAt.Unix()
			return applyChannelCheckinSettlementWithReason(ctx, state, updates, result, "", now, lease, audit, reason)
		}
	}
	rearmChannelCheckinPlan(updates, state, now)
	updates["retry_count"] = 0
	return applyChannelCheckinSettlementWithReason(ctx, state, updates, result, "", now, lease, audit, reason)
}

func nominalChannelCheckinPeriod(state *model.ChannelCheckinState, now time.Time) string {
	return now.In(channelCheckinLocation(*state)).Format(time.DateOnly)
}

func channelCheckinRetryDelay(retry int) time.Duration {
	switch retry {
	case 1:
		return 5 * time.Minute
	case 2:
		return 15 * time.Minute
	default:
		return 45 * time.Minute
	}
}

// applyChannelCheckinSettlement commits one keyed state transition together
// with its audit outbox event. The claim token (request_id and pending action
// for a manual request, plan_version plus an empty pending action for an
// automatic plan) is the compare-and-set condition; a stale outcome writes
// nothing. Automatic results never write the manual queue fields.
func applyChannelCheckinSettlement(ctx context.Context, state *model.ChannelCheckinState, updates map[string]any, result string, period string, now time.Time, lease model.ChannelCheckinTaskLease, audit bool) error {
	return applyChannelCheckinSettlementWithReason(ctx, state, updates, result, period, now, lease, audit, "")
}

func applyChannelCheckinSettlementWithReason(ctx context.Context, state *model.ChannelCheckinState, updates map[string]any, result string, period string, now time.Time, lease model.ChannelCheckinTaskLease, audit bool, reason string) error {
	manual := state.PendingAction != ""
	input := model.CheckinSettleInput{
		ChannelID: state.ChannelID, AccountID: state.AccountID, BindingID: state.BindingID,
		Manual: manual, RequestID: state.RequestID, PlanVersion: state.PlanVersion,
		Action: state.PendingAction, Updates: updates, Lease: lease, Now: now.Unix(),
		Audit: audit, AuditResult: result, AuditReason: reason,
	}
	if period != "" {
		input.AuditAction = "checkin"
	}
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		outcome, err := model.SettleChannelCheckinTx(tx, input)
		if err != nil {
			return err
		}
		if outcome.LeaseLost {
			return ErrChannelCheckinLeaseLost
		}
		return nil
	})
}

// persistChannelCheckinBalance writes the confirmed USD balance of a single-key
// check-in channel inside a short transaction that re-validates the task lease,
// the binding, the account scope, the single-key mode and the currency before
// writing. A valid zero is kept; a sample not newer than the stored one is
// ignored so a late result cannot overwrite a newer sample.
func persistChannelCheckinBalance(ctx context.Context, target ChannelCheckinTarget, status ChannelCheckinSiteStatus, lease model.ChannelCheckinTaskLease, now time.Time) error {
	if status.Balance == nil || status.BalanceUnit != "USD" {
		return nil
	}
	amount := *status.Balance
	if amount < 0 || amount != amount || amount > 1e18 {
		return nil
	}
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		held, err := lease.HeldTx(tx, now.Unix())
		if err != nil {
			return err
		}
		if !held {
			return ErrChannelCheckinLeaseLost
		}
		projection, ok, err := model.LockedChannelCheckinProjection(tx, target.ChannelID)
		if err != nil {
			return err
		}
		if !ok || projection.SiteType != target.SiteType || projection.SiteURL != target.SiteURL {
			return nil
		}
		var state model.ChannelCheckinState
		if err := tx.Where("channel_id = ?", target.ChannelID).Take(&state).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if state.AccountID != target.AccountID || state.BindingID != target.BindingID || model.CanonicalChannelCheckinSiteURL(state.SiteURL) != target.SiteURL {
			return nil
		}
		var channel model.Channel
		if err := tx.Where("id = ?", target.ChannelID).Take(&channel).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		_, err = model.SaveCheckinBalanceTx(tx, &channel, amount, now.Unix())
		return err
	})
}

// rearmChannelCheckinPlan moves the plan to the next daily slot after today,
// bumping plan_version so any stale automatic settlement is rejected. The
// persisted slot is cleared first: NextChannelCheckinRun returns a stored slot
// unchanged. A slot already planned for a later day is kept.
func rearmChannelCheckinPlan(updates map[string]any, state *model.ChannelCheckinState, now time.Time) {
	updates["plan_version"] = state.PlanVersion + 1
	updates["review_next_run_at"] = int64(0)
	if state.Paused {
		// A paused plan stays disarmed; resuming it computes a fresh slot.
		updates["scheduled_day"], updates["next_run_at"] = "", int64(0)
		return
	}
	today := nominalChannelCheckinPeriod(state, now)
	if state.ScheduledDay > today && state.NextRunAt > now.Unix() {
		return
	}
	next := *state
	next.TimeZone, next.DailyTime = firstNonEmpty(state.TimeZone, "UTC"), firstNonEmpty(state.DailyTime, "08:00")
	next.ScheduledDay, next.NextRunAt, next.LastConfirmedAt = "", 0, now.Unix()
	day, at, err := NextChannelCheckinRun(next, now, rand.Float64)
	if err != nil {
		// An unreadable stored schedule still advances by one day.
		tomorrow := now.Add(24 * time.Hour)
		day, at = nominalChannelCheckinPeriod(state, tomorrow), tomorrow.Unix()
	}
	updates["scheduled_day"], updates["next_run_at"] = day, at
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
