package service

import (
	"context"
	"errors"
	"sync"
)

// ChannelCheckinAction identifies the durable operation requested by the
// channel check-in runner. A check is read-only; a checkin may submit a reward
// producing operation only after the runner's reservation and audit commit.
type ChannelCheckinAction string

const (
	ChannelCheckinActionCheck  ChannelCheckinAction = "check"
	ChannelCheckinActionSubmit ChannelCheckinAction = "checkin"
)

const (
	ChannelCheckinResultEligible      = "eligible"
	ChannelCheckinResultCheckedIn     = "checked_in"
	ChannelCheckinResultPending       = "pending"
	ChannelCheckinResultUnavailable   = "unavailable"
	ChannelCheckinResultRequiresHuman = "requires_human"
	ChannelCheckinResultUnsupported   = "unsupported"
)

// CheckinDisabledError marks a site that explicitly turned check-in off. It is a
// terminal state, distinct from transient unavailability, and never re-submits.

// ChannelCheckinTarget is the runner-authorized, credential-free target passed
// to a site adapter. AccountID identifies the existing account row; it is never
// a credential and must not be replaced with credential material.
type ChannelCheckinTarget struct {
	ChannelID int
	SiteType  string // "sub2api" or "newapi"
	AccountID int
	BindingID string
	SiteURL   string // canonical, explicitly authorized site root
}

// ChannelCheckinSiteStatus is the safe, provider-independent status returned
// by an adapter. Result is an allowlisted value; provider messages and raw
// response data do not cross this boundary. NextRunAt is the provider-reported
// reset instant when one is returned (0 when unknown).
type ChannelCheckinSiteStatus struct {
	Period        string
	CheckedIn     bool
	Eligible      bool
	Disabled      bool
	RequiresHuman bool
	// HumanReason names why the site needs a human: code_required,
	// site_challenge or credentials_invalid. Empty when RequiresHuman is false.
	HumanReason    string
	Result         string
	Balance        *float64
	BalanceUnit    string
	NextRunAt      int64
	CheckinVariant string
	FailureReason  string
}

// ChannelCheckinExecutor is the provider adapter contract used by the runner.
// ChannelCheckinExecutor is the provider adapter contract used by the runner.
// CheckStatus must remain read-only: it must not log in, refresh credentials,
// or submit a reward-producing operation. SubmitReserved receives a period
// already reserved by the runner and the pre-reservation status the runner
// decided on; it performs the single POST (no further pre-POST read) and
// returns the final confirmation status (CheckedIn set only when confirmed,
// with the post-submit balance) and the outcome error. It must honor
// cancellation.
type ChannelCheckinExecutor interface {
	CheckStatus(ctx context.Context, target ChannelCheckinTarget) (ChannelCheckinSiteStatus, error)
	SubmitReserved(ctx context.Context, target ChannelCheckinTarget, period string, preflight ChannelCheckinSiteStatus) (status ChannelCheckinSiteStatus, err error)
}

var (
	channelCheckinExecutorMu sync.RWMutex
	channelCheckinExecutor   ChannelCheckinExecutor
)

// RegisterChannelCheckinExecutor installs the process-local site adapter used
// by the channel check-in runner. Passing nil disables submission and makes the
// runner fail closed until an adapter is registered again.
func RegisterChannelCheckinExecutor(executor ChannelCheckinExecutor) {
	channelCheckinExecutorMu.Lock()
	channelCheckinExecutor = executor
	channelCheckinExecutorMu.Unlock()
}

func channelCheckinExecutorSnapshot() ChannelCheckinExecutor {
	channelCheckinExecutorMu.RLock()
	defer channelCheckinExecutorMu.RUnlock()
	return channelCheckinExecutor
}

// ErrChannelCheckinAuthorizationUnavailable is returned when the runner or
// adapter has not installed the target/credential authorization seam. It is a
// fixed error and contains no provider or credential details.
var ErrChannelCheckinAuthorizationUnavailable = errors.New("channel check-in authorization is unavailable")

// ChannelCheckinTargetValidator authorizes the saved channel binding, site
// type, account reference and canonical site URL. It must not load or return a
// usable credential.
type ChannelCheckinTargetValidator func(context.Context, ChannelCheckinTarget) error

// ChannelCheckinCredentialValidator validates that the target's referenced
// account is still authorized for this site binding. Credential material stays
// inside the account store and adapter; this seam returns only an error.
type ChannelCheckinCredentialValidator func(context.Context, ChannelCheckinTarget) error

// ChannelCheckinAuthorization is the runner/adapter validation seam. Both
// validators are required; an unset validator fails closed.
type ChannelCheckinAuthorization struct {
	Target     ChannelCheckinTargetValidator
	Credential ChannelCheckinCredentialValidator
}

var channelCheckinAuthorizationStore struct {
	sync.RWMutex
	value ChannelCheckinAuthorization
}

// RegisterChannelCheckinAuthorization installs the server-owned validation
// seam. It does not accept credentials and does not persist or expose them.
func RegisterChannelCheckinAuthorization(authorization ChannelCheckinAuthorization) {
	channelCheckinAuthorizationStore.Lock()
	channelCheckinAuthorizationStore.value = authorization
	channelCheckinAuthorizationStore.Unlock()
}

func channelCheckinAuthorizationSnapshot() ChannelCheckinAuthorization {
	channelCheckinAuthorizationStore.RLock()
	defer channelCheckinAuthorizationStore.RUnlock()
	return channelCheckinAuthorizationStore.value
}

// ValidateChannelCheckinTarget invokes the registered target authorization
// validator and fails closed when the seam has not been configured.
func ValidateChannelCheckinTarget(ctx context.Context, target ChannelCheckinTarget) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	validator := channelCheckinAuthorizationSnapshot().Target
	if validator == nil {
		return ErrChannelCheckinAuthorizationUnavailable
	}
	return validator(ctx, target)
}

// ValidateChannelCheckinCredential invokes the registered credential
// authorization validator. The validator receives only the target identity;
// usable credential values remain owned by the account store and adapter.
func ValidateChannelCheckinCredential(ctx context.Context, target ChannelCheckinTarget) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	validator := channelCheckinAuthorizationSnapshot().Credential
	if validator == nil {
		return ErrChannelCheckinAuthorizationUnavailable
	}
	return validator(ctx, target)
}
