package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Human re-login of a check-in account (the `POST /checkin/login` contract).
// The one-time code is only ever held in memory and sent to the site: it is
// never written to the database, logged, recorded in an audit event or stored
// in the account credentials. Rejected codes are charged against a bounded
// per-account allowance, and the login runs under the same per-account
// renewal lock as the automatic renewal so the two flows cannot overwrite each
// other's rotated tokens. A site-side challenge (Turnstile, captcha, passkey
// only) is never bypassed and is reported as site_challenge.

const (
	// channelCheckinLoginAttemptMax is the number of rejected codes a bound
	// account tolerates inside the window before new attempts are refused.
	channelCheckinLoginAttemptMax    = 5
	channelCheckinLoginAttemptWindow = 15 * time.Minute
	channelCheckinLoginCodeMax       = 64
)

var (
	// ErrChannelCheckinLoginCodeInvalid reports a submitted code the site
	// rejected: wrong code, expired challenge or a missing second factor.
	ErrChannelCheckinLoginCodeInvalid = errors.New("channel check-in login code is invalid")
	// ErrChannelCheckinLoginRateLimited reports an account whose rejected
	// codes exhausted the allowance for the current window.
	ErrChannelCheckinLoginRateLimited = errors.New("channel check-in login is rate limited")
	// ErrChannelCheckinLoginCredentials reports a login that could not reach
	// a challenge because the stored account credentials are unusable or the
	// site rejected them.
	ErrChannelCheckinLoginCredentials = errors.New("channel check-in login requires valid account credentials")
)

type channelCheckinLoginFailure struct {
	count   int
	expires time.Time
}

var channelCheckinLoginFailures = struct {
	mutex  sync.Mutex
	counts map[int]channelCheckinLoginFailure
}{counts: map[int]channelCheckinLoginFailure{}}

// channelCheckinLoginRetryAfter reports the remaining window when accountID
// already exhausted its failure allowance; zero means a new attempt is allowed.
func channelCheckinLoginRetryAfter(accountID int, now time.Time) time.Duration {
	channelCheckinLoginFailures.mutex.Lock()
	defer channelCheckinLoginFailures.mutex.Unlock()
	entry, ok := channelCheckinLoginFailures.counts[accountID]
	if !ok || !entry.expires.After(now) || entry.count < channelCheckinLoginAttemptMax {
		return 0
	}
	return entry.expires.Sub(now)
}

// channelCheckinLoginChargeFailure records one rejected code for accountID.
func channelCheckinLoginChargeFailure(accountID int, now time.Time) {
	channelCheckinLoginFailures.mutex.Lock()
	defer channelCheckinLoginFailures.mutex.Unlock()
	entry, ok := channelCheckinLoginFailures.counts[accountID]
	if !ok || !entry.expires.After(now) {
		entry = channelCheckinLoginFailure{expires: now.Add(channelCheckinLoginAttemptWindow)}
	}
	entry.count++
	channelCheckinLoginFailures.counts[accountID] = entry
}

// channelCheckinLoginClearFailures drops the allowance after a successful login.
func channelCheckinLoginClearFailures(accountID int) {
	channelCheckinLoginFailures.mutex.Lock()
	delete(channelCheckinLoginFailures.counts, accountID)
	channelCheckinLoginFailures.mutex.Unlock()
}

// LoginChannelCheckin re-authenticates one bound check-in account with a
// one-time second-factor code supplied by a human, and reports the reason when
// the site still demands a human step. It returns the refreshed check-in state
// on success; the human_reason of the failure names site_challenge or
// credentials_invalid (code_required for a rejected code).
func LoginChannelCheckin(ctx context.Context, channel *model.Channel, now time.Time, code string, meta model.CheckinAuditMeta) (model.ChannelCheckinState, string, error) {
	if channel == nil || channel.Id <= 0 {
		return model.ChannelCheckinState{}, "", ErrChannelCheckinNotConfigured
	}
	code = strings.TrimSpace(code)
	if code == "" || len(code) > channelCheckinLoginCodeMax || strings.ContainsAny(code, " \t\r\n\x00\v\f") {
		return model.ChannelCheckinState{}, ChannelCheckinHumanReasonCodeRequired, ErrChannelCheckinLoginCodeInvalid
	}
	adapter, ok := NewChannelCheckinSiteAdapter().(*channelCheckinSiteAdapter)
	if !ok {
		return model.ChannelCheckinState{}, "", ErrChannelCheckinUnavailable
	}
	return adapter.loginWithCode(ctx, channel, now, code, meta)
}

func (adapter *channelCheckinSiteAdapter) loginWithCode(ctx context.Context, channel *model.Channel, now time.Time, code string, meta model.CheckinAuditMeta) (model.ChannelCheckinState, string, error) {
	var state model.ChannelCheckinState
	if err := model.DB.WithContext(ctx).Where("channel_id = ?", channel.Id).Take(&state).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return model.ChannelCheckinState{}, "", ErrChannelCheckinNotConfigured
		}
		return model.ChannelCheckinState{}, "", err
	}
	siteType := channel.SiteTypeValue()
	siteURL := ChannelSiteURL(channel)
	if state.AccountID <= 0 || state.BindingID == "" || !state.IsCanonicalChannelCheckinSite() ||
		(siteType != "newapi" && siteType != "sub2api") || siteURL == "" || siteURL != model.CanonicalChannelCheckinSiteURL(state.SiteURL) {
		return model.ChannelCheckinState{}, "", ErrChannelCheckinNotConfigured
	}
	target := ChannelCheckinTarget{
		ChannelID: channel.Id, SiteType: siteType, AccountID: state.AccountID,
		BindingID: state.BindingID, SiteURL: siteURL,
	}
	if err := adapter.validate(ctx, target); err != nil {
		return model.ChannelCheckinState{}, "", err
	}
	if wait := channelCheckinLoginRetryAfter(state.AccountID, now); wait > 0 {
		return model.ChannelCheckinState{}, ChannelCheckinHumanReasonCodeRequired, ErrChannelCheckinLoginRateLimited
	}
	// The same per-account lock as the automatic renewal: the interactive
	// login and a concurrent renewal cannot overwrite each other's tokens.
	unlock, err := adapter.acquireRenewLock(ctx, state.AccountID)
	if err != nil {
		return model.ChannelCheckinState{}, "", err
	}
	defer unlock()
	source := adapter.sessionSource()
	session, err := source.Load(ctx, target)
	if err != nil {
		channelCheckinLoginChargeFailure(state.AccountID, now)
		return model.ChannelCheckinState{}, ChannelCheckinHumanReasonCredentialsInvalid, ErrChannelCheckinLoginCredentials
	}
	defer session.wipe()
	// The supplied code answers the site's second-factor challenge. A stored
	// TOTP secret, when present, still answers first; the supplied code is the
	// human's answer when the site asks and no secret answered it.
	session.SuppliedCode = code
	loggedIn, err := adapter.loginSession(ctx, target, session)
	if err != nil {
		switch {
		case errors.Is(err, ErrChannelCheckinSiteChallenge):
			return model.ChannelCheckinState{}, ChannelCheckinHumanReasonSiteChallenge, err
		case errors.Is(err, ErrChannelCheckinRequiresHuman):
			channelCheckinLoginChargeFailure(state.AccountID, now)
			return model.ChannelCheckinState{}, ChannelCheckinHumanReasonCodeRequired, ErrChannelCheckinLoginCodeInvalid
		case errors.Is(err, errChannelCheckinRenewAuth):
			// The site rejected the second-factor attempt (wrong, expired or
			// already used code). This is the interactive code's own failure
			// and it consumes the allowance.
			channelCheckinLoginChargeFailure(state.AccountID, now)
			return model.ChannelCheckinState{}, ChannelCheckinHumanReasonCodeRequired, ErrChannelCheckinLoginCodeInvalid
		case errors.Is(err, ErrChannelCheckinCredential), errors.Is(err, ErrChannelCheckinCredentialExpired):
			channelCheckinLoginChargeFailure(state.AccountID, now)
			return model.ChannelCheckinState{}, ChannelCheckinHumanReasonCredentialsInvalid, ErrChannelCheckinLoginCredentials
		default:
			// A site or transport failure: not a rejected code and not a
			// challenge, so the allowance is not charged and the caller
			// sees the transient failure.
			return model.ChannelCheckinState{}, "", fmt.Errorf("%w: %v", ErrChannelCheckinSiteRequest, err)
		}
	}
	if loggedIn.Renewed {
		loggedIn.SuppliedCode = ""
		if saveErr := source.Save(ctx, target, loggedIn); saveErr != nil {
			return model.ChannelCheckinState{}, ChannelCheckinHumanReasonCredentialsInvalid, ErrChannelCheckinCredential
		}
	}
	loggedIn.wipe()
	if err := settleChannelCheckinRelogin(ctx, &state, now, meta); err != nil {
		return model.ChannelCheckinState{}, "", err
	}
	if err := model.DB.WithContext(ctx).Where("channel_id = ?", channel.Id).Take(&state).Error; err != nil {
		return model.ChannelCheckinState{}, "", err
	}
	channelCheckinLoginClearFailures(state.AccountID)
	return state, "", nil
}

// settleChannelCheckinRelogin records a successful human re-login on a row
// waiting for a human step: the human reason clears and the result becomes
// eligible. Any other stored result is left alone; only the audit is written.
// The update is keyed on the binding and plan version so a stale writer never
// clears a newer plan, and the audit commits with it. The code is never part
// of the audit params.
func settleChannelCheckinRelogin(ctx context.Context, state *model.ChannelCheckinState, now time.Time, meta model.CheckinAuditMeta) error {
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if state.Result == ChannelCheckinResultRequiresHuman {
			res := tx.Model(&model.ChannelCheckinState{}).
				Where("channel_id = ? AND binding_id = ? AND account_id = ? AND plan_version = ? AND result = ?",
					state.ChannelID, state.BindingID, state.AccountID, state.PlanVersion, ChannelCheckinResultRequiresHuman).
				Updates(map[string]any{
					"last_checked_at": now.Unix(), "result": ChannelCheckinResultEligible, "human_reason": "",
					"retry_count": 0, "review_next_run_at": int64(0),
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected > 0 {
				state.Result, state.HumanReason, state.RetryCount, state.ReviewNextRunAt = ChannelCheckinResultEligible, "", 0, 0
			}
		}
		return model.RecordChannelCheckinAuditTx(tx, meta, "channel.checkin.login", "", true, "Channel check-in account logged in", map[string]any{
			"channel_id": state.ChannelID, "account_id": state.AccountID, "at": now.Unix(),
		}, now.Unix())
	})
}
