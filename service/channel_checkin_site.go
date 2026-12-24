package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	channelCheckinResponseLimit = 1 << 20
	channelCheckinHTTPTimeout   = 15 * time.Second
)

var (
	ErrChannelCheckinRequiresHuman = errors.New("channel check-in requires human verification")
	// ErrChannelCheckinSiteChallenge marks a human challenge the site itself
	// requires (Turnstile, captcha, passkey) that no submitted code can answer.
	ErrChannelCheckinSiteChallenge     = errors.New("channel check-in requires a site-side challenge")
	ErrChannelCheckinAlreadyDone       = errors.New("channel check-in is already complete")
	ErrChannelCheckinUnavailable       = errors.New("channel check-in is unavailable")
	ErrChannelCheckinNotConfirmed      = errors.New("channel check-in result is not confirmed")
	ErrChannelCheckinSiteDisabled      = errors.New("channel check-in is disabled by the site")
	ErrChannelCheckinCredential        = errors.New("channel check-in account credential is unavailable")
	ErrChannelCheckinCredentialExpired = errors.New("channel check-in account credential requires renewal")
	ErrChannelCheckinSiteRequest       = errors.New("channel check-in site request failed")
)

type channelCheckinHTTPResult struct {
	StatusCode int
	Body       []byte
}

type channelCheckinSiteAdapter struct {
	client         *http.Client
	clientFactory  func(ChannelCheckinTarget) (*http.Client, error)
	validateTarget func(context.Context, ChannelCheckinTarget) error
	validateURL    func(string) error
	loadSession    func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error)
	saveSession    func(context.Context, ChannelCheckinTarget, channelCheckinSession) error
	nowFunc        func() time.Time
	lockAccount    func(context.Context, int) (func(), error)
	egress         func(context.Context, ChannelCheckinTarget) (*model.Proxy, error)
}

// NewChannelCheckinSiteAdapter returns the production provider implementation
// for the runner's ChannelCheckinExecutor registration. It uses the stored
// access token; when it is missing or near expiry it renews it with the
// refresh token, then with the account password (TOTP included). A human
// verification challenge stops renewal and surfaces as requires_human.
func NewChannelCheckinSiteAdapter() ChannelCheckinExecutor {
	return &channelCheckinSiteAdapter{}
}

// channelCheckinRequest is one site HTTP call. The authenticated calls of
// CheckStatus / SubmitReserved carry the session access token; renewal calls
// (refresh, login, encryption key) never send the expired token.
type channelCheckinRequest struct {
	method         string
	endpoint       string
	body           []byte
	sessionID      string
	newAPIRefresh  bool
	sub2APIHeaders bool
	auth           bool
	session        channelCheckinSession
}

// httpClient returns the HTTP client for one site request. A channel with a
// bound egress proxy sends check-in, login and renewal through it; without a
// bind the SSRF-protected client is used. A bound egress that cannot be
// resolved fails closed: the request never falls back to a direct connection.
func (adapter *channelCheckinSiteAdapter) httpClient(ctx context.Context, target ChannelCheckinTarget) (*http.Client, error) {
	if adapter.clientFactory != nil {
		client, err := adapter.clientFactory(target)
		if err != nil || client == nil {
			return nil, ErrChannelCheckinSiteRequest
		}
		return client, nil
	}
	// A failed egress lookup never degrades to a direct connection: when the
	// account has a bound proxy every request goes through it or fails.
	if adapter.egress != nil {
		proxy, err := adapter.egressProxy(ctx, target)
		if err != nil {
			return nil, ErrChannelCheckinSiteRequest
		}
		if proxy == nil {
			return adapter.directClient(ctx, target)
		}
		client, clientErr := NewManagedProxyHTTPClient(proxy)
		if clientErr != nil {
			return nil, ErrChannelCheckinSiteRequest
		}
		return client, nil
	}
	if adapter.client != nil {
		return adapter.client, nil
	}
	proxy, err := adapter.egressProxy(ctx, target)
	if err != nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	if proxy == nil {
		return adapter.directClient(ctx, target)
	}
	client, clientErr := NewManagedProxyHTTPClient(proxy)
	if clientErr != nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	return client, nil
}

// directClient is the SSRF-protected client used when the account has no bound
// proxy. A channel whose egress policy restricts it to cluster nodes wraps the
// transport with the node egress router (WithNodeEgressTransport), so
// check-in, login and renewal use the channel's bound egress exactly like
// relay traffic.
func (adapter *channelCheckinSiteAdapter) directClient(ctx context.Context, target ChannelCheckinTarget) (*http.Client, error) {
	client := adapter.client
	if client == nil {
		client = GetSSRFProtectedHTTPClient()
	}
	if client == nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	if adapter.client != nil {
		return client, nil
	}
	channel, err := model.GetChannelById(target.ChannelID, false)
	if err != nil || channel == nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	settings, err := model.ReadChannelEgressSettings(channel.Setting)
	if err != nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	if settings.EgressNodeMode == "" || settings.EgressNodeMode == "direct" {
		return client, nil
	}
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	wrapped, err := WithNodeEgressTransport(WithNodeEgressChannelTest(ctx), target.ChannelID, settings, transport)
	if err != nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	clientCopy := *client
	clientCopy.Transport = wrapped
	return &clientCopy, nil
}

// egressProxy resolves the egress node bound to the account of the target, or
// nil when the account has no bound proxy (the site is then fetched directly
// through the SSRF-protected client). Every check-in, login and renewal request
// of a bound account goes through that proxy; an unavailable proxy fails closed.
func (adapter *channelCheckinSiteAdapter) egressProxy(ctx context.Context, target ChannelCheckinTarget) (*model.Proxy, error) {
	if adapter.egress != nil {
		return adapter.egress(ctx, target)
	}
	account, err := model.GetAccount(ctx, target.AccountID)
	if err != nil || account == nil || account.DeletedAt.Valid {
		return nil, ErrChannelCheckinCredential
	}
	if account.ProxyId == nil || *account.ProxyId <= 0 {
		return nil, nil
	}
	proxy, err := model.GetProxy(ctx, *account.ProxyId)
	if err != nil || proxy == nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	return proxy, nil
}

func (adapter *channelCheckinSiteAdapter) CheckStatus(ctx context.Context, target ChannelCheckinTarget) (ChannelCheckinSiteStatus, error) {
	if err := adapter.validate(ctx, target); err != nil {
		return ChannelCheckinSiteStatus{}, err
	}
	session, err := adapter.resolveSession(ctx, target)
	if err != nil {
		return channelCheckinRenewStatus(err)
	}
	defer session.wipe()
	switch target.SiteType {
	case "sub2api":
		status, _, err := adapter.checkSub2APIStatus(ctx, target, session)
		return status, err
	case "newapi":
		status, _, err := adapter.checkNewAPIStatus(ctx, target, session)
		return status, err
	default:
		return ChannelCheckinSiteStatus{}, ErrChannelCheckinUnavailable
	}
}

// channelCheckinRenewStatus maps a renewal failure to the adapter contract: an
// account that needs a human is reported as requires_human, not an error, so
// the runner records it as such.
func channelCheckinRenewStatus(err error) (ChannelCheckinSiteStatus, error) {
	if errors.Is(err, ErrChannelCheckinRequiresHuman) {
		status := ChannelCheckinSiteStatus{RequiresHuman: true, Result: "requires_human"}
		if errors.Is(err, ErrChannelCheckinSiteChallenge) {
			status.HumanReason = ChannelCheckinHumanReasonSiteChallenge
		}
		return status, err
	}
	return ChannelCheckinSiteStatus{}, err
}

// SubmitReserved performs the single reserved POST and remembers the outcome
// of the one read-only confirmation that follows it. It never re-reads the
// status before the POST: the caller already read and authorized the status
// and decided the period is eligible; the POST endpoint depends on the site
// type only. Credentials unavailable before the POST return the error without
// sending anything. Once the POST was sent the outcome is final: CheckedIn
// only when the confirmation read succeeded and named the expected period.
// The error is ErrChannelCheckinNotConfirmed (wrapping a read failure when the
// confirmation could not be read) for an unconfirmed claim, or the explicit
// RequiresHuman / SiteDisabled / Unavailable classification.
func (adapter *channelCheckinSiteAdapter) SubmitReserved(ctx context.Context, target ChannelCheckinTarget, period string, preflight ChannelCheckinSiteStatus) (ChannelCheckinSiteStatus, error) {
	if err := adapter.validate(ctx, target); err != nil {
		return ChannelCheckinSiteStatus{}, err
	}
	if period == "" || len(period) > 32 || strings.ContainsAny(period, "\r\n\x00") {
		return ChannelCheckinSiteStatus{}, ErrChannelCheckinUnavailable
	}
	if preflight.CheckedIn {
		return preflight, ErrChannelCheckinAlreadyDone
	}
	if preflight.RequiresHuman {
		return preflight, ErrChannelCheckinRequiresHuman
	}
	if preflight.Disabled {
		return preflight, ErrChannelCheckinSiteDisabled
	}
	if !preflight.Eligible || preflight.Result != "eligible" {
		return preflight, ErrChannelCheckinUnavailable
	}
	credentials, err := adapter.resolveSession(ctx, target)
	if err != nil {
		return channelCheckinRenewStatus(err)
	}
	defer credentials.wipe()
	postErr := adapter.postClaim(ctx, target, credentials, "/api/user/checkin")
	if errors.Is(postErr, ErrChannelCheckinRequiresHuman) || errors.Is(postErr, ErrChannelCheckinSiteDisabled) {
		return preflight, postErr
	}
	// One read-only confirmation of the outcome; never a second POST.
	confirmed, confirmErr := adapter.confirmAfterSubmit(ctx, target, credentials, period)
	if confirmErr != nil {
		if errors.Is(confirmErr, ErrChannelCheckinRequiresHuman) || errors.Is(confirmErr, ErrChannelCheckinSiteDisabled) {
			return confirmed, confirmErr
		}
		if errors.Is(confirmErr, ErrChannelCheckinNotConfirmed) {
			return confirmed, confirmErr
		}
		if postErr != nil {
			return confirmed, fmt.Errorf("%w: %w", ErrChannelCheckinNotConfirmed, postErr)
		}
		return confirmed, fmt.Errorf("%w: %w", ErrChannelCheckinNotConfirmed, confirmErr)
	}
	confirmed.Result = ChannelCheckinResultCheckedIn
	confirmed.CheckedIn = true
	return confirmed, nil
}

// confirmAfterSubmit performs the one confirmation read after the POST. It
// never treats a read failure, an incomplete payload or a result for another
// period as success.
func (adapter *channelCheckinSiteAdapter) confirmAfterSubmit(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinSession, period string) (ChannelCheckinSiteStatus, error) {
	confirmed, err := adapter.readStatus(ctx, target, credentials)
	if err != nil {
		return confirmed, ErrChannelCheckinNotConfirmed
	}
	if confirmed.RequiresHuman {
		confirmed.Result = ChannelCheckinResultRequiresHuman
		return confirmed, ErrChannelCheckinRequiresHuman
	}
	if confirmed.Disabled {
		confirmed.Result = ChannelCheckinResultUnavailable
		return confirmed, ErrChannelCheckinSiteDisabled
	}
	if confirmed.Period != "" && confirmed.Period != period {
		confirmed.Result = ChannelCheckinResultPending
		confirmed.CheckedIn = false
		return confirmed, ErrChannelCheckinNotConfirmed
	}
	if !confirmed.CheckedIn {
		confirmed.Result = ChannelCheckinResultPending
		confirmed.Eligible = false
		return confirmed, ErrChannelCheckinNotConfirmed
	}
	return confirmed, nil
}
func (adapter *channelCheckinSiteAdapter) readStatus(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinSession) (ChannelCheckinSiteStatus, error) {
	switch target.SiteType {
	case "sub2api":
		status, _, err := adapter.checkSub2APIStatus(ctx, target, credentials)
		return status, err
	case "newapi":
		status, _, err := adapter.checkNewAPIStatus(ctx, target, credentials)
		return status, err
	}
	return ChannelCheckinSiteStatus{}, ErrChannelCheckinUnavailable
}

func (adapter *channelCheckinSiteAdapter) validate(ctx context.Context, target ChannelCheckinTarget) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if target.ChannelID <= 0 || target.AccountID <= 0 || target.BindingID == "" ||
		(target.SiteType != "sub2api" && target.SiteType != "newapi") {
		return ErrChannelCheckinUnavailable
	}
	if adapter.validateTarget != nil {
		if err := adapter.validateTarget(ctx, target); err != nil {
			return ErrChannelCheckinUnavailable
		}
	} else {
		var channel model.ChannelCheckinState
		if err := model.DB.WithContext(ctx).Where("channel_id = ?", target.ChannelID).Take(&channel).Error; err != nil ||
			channel.AccountID != target.AccountID || channel.BindingID != target.BindingID || channel.SiteURL != target.SiteURL {
			return ErrChannelCheckinUnavailable
		}
		storedChannel, err := model.GetChannelById(target.ChannelID, false)
		if err != nil || storedChannel.SiteType == nil || *storedChannel.SiteType != target.SiteType {
			return ErrChannelCheckinUnavailable
		}
	}
	parsed, err := url.Parse(target.SiteURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" || len(target.SiteURL) > 2048 {
		return ErrChannelCheckinUnavailable
	}
	if adapter.validateURL != nil {
		if err := adapter.validateURL(target.SiteURL); err != nil {
			return ErrChannelCheckinUnavailable
		}
		return nil
	}
	if err := ValidateSSRFProtectedFetchURL(target.SiteURL); err != nil {
		return ErrChannelCheckinUnavailable
	}
	return nil
}

func channelCheckinCredentialIdentity(raw common.RawMessage) string {
	var text string
	if common.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var id int64
	if common.Unmarshal(raw, &id) == nil && id > 0 {
		return strconv.FormatInt(id, 10)
	}
	return ""
}

func (adapter *channelCheckinSiteAdapter) checkSub2APIStatus(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinSession) (ChannelCheckinSiteStatus, string, error) {
	for _, variant := range []struct {
		name string
		path string
	}{
		{name: "legacy", path: "/api/checkin/status"},
		{name: "v1", path: "/api/v1/check-in/status"},
		{name: "user", path: "/api/v1/user/checkin"},
		{name: "redeem", path: "/api/v1/redeem/checkin"},
	} {
		response, err := adapter.get(ctx, target, credentials, variant.path)
		if errors.Is(err, errChannelCheckinRouteMissing) {
			continue
		}
		if err != nil {
			return ChannelCheckinSiteStatus{}, "", err
		}
		status, parseErr := parseSub2APICheckinStatus(response.Body, variant.name)
		if parseErr != nil {
			return ChannelCheckinSiteStatus{}, "", ErrChannelCheckinSiteRequest
		}
		return status, strings.TrimSuffix(variant.path, "/status"), nil
	}
	return ChannelCheckinSiteStatus{Result: "unavailable"}, "", nil
}

func parseSub2APICheckinStatus(body []byte, variant string) (ChannelCheckinSiteStatus, error) {
	var envelope struct {
		Code    common.RawMessage            `json:"code"`
		Data    map[string]common.RawMessage `json:"data"`
		Message string                       `json:"message"`
	}
	if len(body) == 0 || common.Unmarshal(body, &envelope) != nil || envelope.Data == nil ||
		!channelCheckinSuccessCode(envelope.Code) {
		return ChannelCheckinSiteStatus{}, ErrChannelCheckinSiteRequest
	}
	data := envelope.Data
	status := ChannelCheckinSiteStatus{}
	if channelCheckinRequiresHuman(data) {
		status.RequiresHuman, status.Result, status.HumanReason = true, "requires_human", ChannelCheckinHumanReasonSiteChallenge
		return status, nil
	}
	if raw := data["period_key"]; len(raw) > 0 {
		status.Period = channelCheckinSafePeriod(raw)
	}
	if status.Period == "" {
		status.Period = channelCheckinSafePeriod(data["check_in_date"])
	}
	if status.Period == "" {
		status.Period = channelCheckinSafePeriod(data["date"])
	}
	status.Balance = channelCheckinOptionalNumber(data["balance"])
	if status.Balance == nil {
		status.Balance = channelCheckinOptionalNumber(data["remaining"])
	}
	if status.Balance != nil {
		status.BalanceUnit = channelCheckinBalanceUnit(data)
	}
	enabled, hasEnabled := channelCheckinOptionalBool(data["enabled"])
	if hasEnabled && !enabled {
		status.Disabled = true
		status.Result = "unavailable"
		return status, nil
	}
	var checked, hasChecked bool
	var eligible, hasEligible bool
	switch variant {
	case "legacy":
		checked, hasChecked = channelCheckinOptionalBool(data["checked_in"])
		eligible, hasEligible = channelCheckinOptionalBool(data["can_checkin"])
		if !hasChecked && hasEligible {
			if eligible {
				// can_checkin=true without checked_in means not yet checked in.
				checked = false
			} else {
				// can_checkin=false alone does not prove the check-in happened;
				// treat it as unavailable instead of a confirmed success.
				status.Result = "unavailable"
				status.Eligible = false
				return status, nil
			}
			hasChecked = true
		}
	case "v1":
		checked, hasChecked = channelCheckinOptionalBool(data["checked_in_today"])
		eligible, hasEligible = true, true
	case "user":
		checked, hasChecked = channelCheckinOptionalBool(data["claimed_today"])
		if !hasChecked {
			checked, hasChecked = channelCheckinOptionalBool(data["checked_in"])
		}
		eligible, hasEligible = true, true
	case "redeem":
		checked, hasChecked = channelCheckinOptionalBool(data["checked_in"])
		eligible, hasEligible = channelCheckinOptionalBool(data["reward_enabled"])
		if !hasEligible {
			reward := channelCheckinOptionalNumber(data["reward"])
			eligible, hasEligible = reward != nil && *reward > 0, reward != nil
		}
	default:
		return ChannelCheckinSiteStatus{}, ErrChannelCheckinSiteRequest
	}
	if !hasChecked || !hasEligible {
		return ChannelCheckinSiteStatus{}, ErrChannelCheckinSiteRequest
	}
	status.CheckedIn = checked
	status.Eligible = eligible && !checked
	switch {
	case checked:
		status.Result = "checked_in"
	case status.Eligible:
		status.Result = "eligible"
	default:
		status.Result = "unavailable"
	}
	return status, nil
}

func (adapter *channelCheckinSiteAdapter) checkNewAPIStatus(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinSession) (ChannelCheckinSiteStatus, string, error) {
	response, err := adapter.get(ctx, target, credentials, "/api/user/checkin")
	if err != nil {
		if errors.Is(err, ErrChannelCheckinCredential) {
			return ChannelCheckinSiteStatus{RequiresHuman: true, Result: "requires_human"}, "/api/user/checkin", nil
		}
		return ChannelCheckinSiteStatus{}, "", err
	}
	status, parseErr := parseNewAPICheckinStatus(response.Body)
	if parseErr != nil {
		return ChannelCheckinSiteStatus{}, "", ErrChannelCheckinSiteRequest
	}
	if status.RequiresHuman || !status.Eligible && !status.CheckedIn {
		return status, "/api/user/checkin", nil
	}
	quotaResponse, quotaErr := adapter.get(ctx, target, credentials, "/api/user/self")
	if quotaErr != nil {
		return ChannelCheckinSiteStatus{}, "", quotaErr
	}
	siteResponse, siteErr := adapter.get(ctx, target, credentials, "/api/status")
	if siteErr != nil && !errors.Is(siteErr, errChannelCheckinRouteMissing) {
		return ChannelCheckinSiteStatus{}, "", siteErr
	}
	var siteBody []byte
	if siteErr == nil {
		siteBody = siteResponse.Body
	}
	balance, unit, quotaErr := parseNewAPIQuota(quotaResponse.Body, siteBody)
	if quotaErr != nil {
		return ChannelCheckinSiteStatus{}, "", ErrChannelCheckinSiteRequest
	}
	status.Balance, status.BalanceUnit = balance, unit
	return status, "/api/user/checkin", nil
}

func parseNewAPICheckinStatus(body []byte) (ChannelCheckinSiteStatus, error) {
	var envelope struct {
		Success *bool                        `json:"success"`
		Message string                       `json:"message"`
		Data    map[string]common.RawMessage `json:"data"`
	}
	if len(body) == 0 || common.Unmarshal(body, &envelope) != nil {
		return ChannelCheckinSiteStatus{}, ErrChannelCheckinSiteRequest
	}
	if envelope.Success == nil || !*envelope.Success {
		if channelCheckinHumanMessage(envelope.Message) {
			return ChannelCheckinSiteStatus{RequiresHuman: true, Result: "requires_human", HumanReason: ChannelCheckinHumanReasonSiteChallenge}, nil
		}
		if channelCheckinUnavailableMessage(envelope.Message) {
			// This repository's own New API reports a disabled check-in as
			// success=false with a fixed message; it is terminal, not transient.
			return ChannelCheckinSiteStatus{Disabled: true, Result: "unavailable"}, nil
		}
		return ChannelCheckinSiteStatus{}, ErrChannelCheckinSiteRequest
	}
	if envelope.Data == nil {
		return ChannelCheckinSiteStatus{}, ErrChannelCheckinSiteRequest
	}
	data := envelope.Data
	status := ChannelCheckinSiteStatus{}
	if channelCheckinRequiresHuman(data) {
		status.RequiresHuman, status.Result, status.HumanReason = true, "requires_human", ChannelCheckinHumanReasonSiteChallenge
		return status, nil
	}
	enabled, hasEnabled := channelCheckinOptionalBool(data["enabled"])
	if hasEnabled && !enabled {
		status.Disabled = true
		status.Result = "unavailable"
		return status, nil
	}
	statsRaw := data["stats"]
	var stats map[string]common.RawMessage
	if len(statsRaw) > 0 && common.Unmarshal(statsRaw, &stats) != nil {
		return ChannelCheckinSiteStatus{}, ErrChannelCheckinSiteRequest
	}
	checked, hasChecked := channelCheckinOptionalBool(stats["checked_in_today"])
	if !hasChecked {
		return ChannelCheckinSiteStatus{}, ErrChannelCheckinSiteRequest
	}
	status.CheckedIn = checked
	status.Eligible = !checked
	if checked {
		status.Result = "checked_in"
	} else {
		status.Result = "eligible"
	}
	for _, raw := range []common.RawMessage{data["period"], data["period_key"], data["checkin_date"], stats["checkin_date"]} {
		if status.Period = channelCheckinSafePeriod(raw); status.Period != "" {
			break
		}
	}
	return status, nil
}

func parseNewAPIQuota(body, siteBody []byte) (*float64, string, error) {
	var envelope struct {
		Success *bool                        `json:"success"`
		Data    map[string]common.RawMessage `json:"data"`
	}
	if len(body) == 0 || common.Unmarshal(body, &envelope) != nil || envelope.Success == nil || !*envelope.Success || envelope.Data == nil {
		return nil, "", ErrChannelCheckinSiteRequest
	}
	user := envelope.Data
	if raw := envelope.Data["user"]; len(raw) > 0 {
		if common.Unmarshal(raw, &user) != nil || user == nil {
			return nil, "", ErrChannelCheckinSiteRequest
		}
	}
	quotaRaw := user["quota"]
	if len(quotaRaw) == 0 || bytes.Equal(bytes.TrimSpace(quotaRaw), []byte("null")) {
		return nil, "", nil
	}
	quota := channelCheckinOptionalNumber(quotaRaw)
	if quota == nil {
		return nil, "", ErrChannelCheckinSiteRequest
	}
	var site struct {
		Success *bool `json:"success"`
		Data    struct {
			QuotaPerUnit       *float64 `json:"quota_per_unit"`
			DisplayInCurrency  *bool    `json:"display_in_currency"`
			QuotaDisplayType   string   `json:"quota_display_type"`
			USDExchangeRate    *float64 `json:"usd_exchange_rate"`
			CustomCurrencyRate *float64 `json:"custom_currency_exchange_rate"`
		} `json:"data"`
	}
	// Without a valid public unit contract, preserve the provider quantity as
	// quota rather than pretending it is a USD balance.
	if len(siteBody) == 0 || common.Unmarshal(siteBody, &site) != nil || site.Success == nil || !*site.Success {
		return quota, "quota", nil
	}
	displayType := strings.ToUpper(strings.TrimSpace(site.Data.QuotaDisplayType))
	if displayType == "" {
		if site.Data.DisplayInCurrency != nil && !*site.Data.DisplayInCurrency {
			displayType = "TOKENS"
		} else {
			displayType = "USD"
		}
	}
	if displayType == "TOKENS" {
		return quota, "tokens", nil
	}
	if site.Data.QuotaPerUnit == nil || math.IsNaN(*site.Data.QuotaPerUnit) || math.IsInf(*site.Data.QuotaPerUnit, 0) || *site.Data.QuotaPerUnit <= 0 {
		return quota, "quota", nil
	}
	amount := *quota / *site.Data.QuotaPerUnit
	switch displayType {
	case "USD":
		return &amount, "USD", nil
	case "CNY":
		rate := 7.3
		if site.Data.USDExchangeRate != nil {
			if math.IsNaN(*site.Data.USDExchangeRate) || math.IsInf(*site.Data.USDExchangeRate, 0) || *site.Data.USDExchangeRate <= 0 {
				return nil, "", ErrChannelCheckinSiteRequest
			}
			rate = *site.Data.USDExchangeRate
		}
		amount *= rate
		return &amount, "CNY", nil
	case "CUSTOM":
		if site.Data.CustomCurrencyRate == nil || math.IsNaN(*site.Data.CustomCurrencyRate) || math.IsInf(*site.Data.CustomCurrencyRate, 0) || *site.Data.CustomCurrencyRate <= 0 {
			return quota, "quota", nil
		}
		amount *= *site.Data.CustomCurrencyRate
		return &amount, "custom", nil
	default:
		return quota, "quota", nil
	}
}

func (adapter *channelCheckinSiteAdapter) postClaim(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinSession, route string) error {
	response, err := adapter.request(ctx, target, channelCheckinRequest{method: http.MethodPost, endpoint: route, body: []byte("{}"), auth: true, session: credentials, sub2APIHeaders: target.SiteType == "sub2api"})
	if err != nil {
		if errors.Is(err, ErrChannelCheckinRequiresHuman) || errors.Is(err, ErrChannelCheckinAlreadyDone) || errors.Is(err, ErrChannelCheckinUnavailable) {
			return err
		}
		return ErrChannelCheckinSiteRequest
	}
	if response.StatusCode == http.StatusConflict {
		return ErrChannelCheckinSiteRequest
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if channelCheckinBodyNeedsHuman(response.Body) {
			return channelCheckinSiteChallenge()
		}
		if channelCheckinBodyAlreadyDone(response.Body) {
			return ErrChannelCheckinAlreadyDone
		}
		if channelCheckinBodyUnavailable(response.Body) {
			return ErrChannelCheckinUnavailable
		}
		return ErrChannelCheckinSiteRequest
	}
	var outcome struct {
		Code    common.RawMessage `json:"code"`
		Success *bool             `json:"success"`
		Message string            `json:"message"`
	}
	if len(response.Body) == 0 || common.Unmarshal(response.Body, &outcome) != nil {
		return ErrChannelCheckinSiteRequest
	}
	if outcome.Success != nil {
		if !*outcome.Success {
			return channelCheckinResultFromMessage(outcome.Message)
		}
		return nil
	}
	if channelCheckinSuccessCode(outcome.Code) {
		return nil
	}
	return channelCheckinResultFromMessage(outcome.Message)
}

func channelCheckinResultFromMessage(message string) error {
	switch {
	case channelCheckinHumanMessage(message):
		return ErrChannelCheckinRequiresHuman
	case channelCheckinAlreadyMessage(message):
		return ErrChannelCheckinAlreadyDone
	case channelCheckinUnavailableMessage(message):
		return ErrChannelCheckinUnavailable
	default:
		return ErrChannelCheckinSiteRequest
	}
}

var errChannelCheckinRouteMissing = errors.New("channel check-in route missing")

func (adapter *channelCheckinSiteAdapter) get(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinSession, endpoint string) (channelCheckinHTTPResult, error) {
	response, err := adapter.request(ctx, target, channelCheckinRequest{method: http.MethodGet, endpoint: endpoint, auth: true, session: credentials, sub2APIHeaders: target.SiteType == "sub2api"})
	if err != nil {
		return channelCheckinHTTPResult{}, err
	}
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed {
		return channelCheckinHTTPResult{}, errChannelCheckinRouteMissing
	}
	if response.StatusCode == http.StatusUnauthorized {
		return channelCheckinHTTPResult{}, ErrChannelCheckinCredentialExpired
	}
	if response.StatusCode == http.StatusForbidden && channelCheckinBodyNeedsHuman(response.Body) {
		return channelCheckinHTTPResult{}, ErrChannelCheckinRequiresHuman
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return channelCheckinHTTPResult{}, ErrChannelCheckinSiteRequest
	}
	return response, nil
}

func (adapter *channelCheckinSiteAdapter) request(ctx context.Context, target ChannelCheckinTarget, call channelCheckinRequest) (channelCheckinHTTPResult, error) {
	if err := ctx.Err(); err != nil {
		return channelCheckinHTTPResult{}, err
	}
	switch call.method {
	case http.MethodGet, http.MethodPost:
	default:
		return channelCheckinHTTPResult{}, ErrChannelCheckinUnavailable
	}
	if err := adapter.validate(ctx, target); err != nil {
		return channelCheckinHTTPResult{}, err
	}
	requestURL, err := channelCheckinEndpoint(target.SiteURL, call.endpoint)
	if err != nil {
		return channelCheckinHTTPResult{}, ErrChannelCheckinUnavailable
	}
	if adapter.validateURL != nil {
		if err := adapter.validateURL(requestURL); err != nil {
			return channelCheckinHTTPResult{}, ErrChannelCheckinUnavailable
		}
	} else if err := ValidateSSRFProtectedFetchURL(requestURL); err != nil {
		return channelCheckinHTTPResult{}, ErrChannelCheckinUnavailable
	}
	var requestBody io.Reader
	if len(call.body) > 0 {
		requestBody = bytes.NewReader(call.body)
	}
	request, err := http.NewRequestWithContext(ctx, call.method, requestURL, requestBody)
	if err != nil {
		return channelCheckinHTTPResult{}, ErrChannelCheckinUnavailable
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cache-Control", "no-store")
	if len(call.body) > 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Origin", channelCheckinOrigin(model.CanonicalChannelCheckinSiteURL(target.SiteURL)))
	request.Header.Set("Referer", model.CanonicalChannelCheckinSiteURL(target.SiteURL)+"/")
	request.Header.Set("X-Requested-With", "XMLHttpRequest")
	if call.sub2APIHeaders {
		request.Header.Set("X-User-UI-Request", "1")
	}
	if call.auth {
		request.Header.Set("Authorization", "Bearer "+call.session.AccessToken)
		if target.SiteType == "newapi" {
			request.Header.Set("New-Api-User", call.session.UserID)
		}
	}
	if call.newAPIRefresh && call.sessionID != "" {
		request.Header.Set("X-Auth-Session", call.sessionID)
	}
	client, err := adapter.httpClient(ctx, target)
	if err != nil {
		return channelCheckinHTTPResult{}, err
	}
	if client == nil {
		return channelCheckinHTTPResult{}, ErrChannelCheckinSiteRequest
	}
	clientCopy := *client
	clientCopy.Timeout = channelCheckinHTTPTimeout
	clientCopy.Jar = nil
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := clientCopy.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return channelCheckinHTTPResult{}, ctx.Err()
		}
		return channelCheckinHTTPResult{}, ErrChannelCheckinSiteRequest
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, channelCheckinResponseLimit+1))
	if err != nil || len(body) > channelCheckinResponseLimit {
		channelCheckinWipeBytes(&body)
		return channelCheckinHTTPResult{}, ErrChannelCheckinSiteRequest
	}
	return channelCheckinHTTPResult{StatusCode: response.StatusCode, Body: body}, nil
}

func channelCheckinEndpoint(base, endpoint string) (string, error) {
	base = model.CanonicalChannelCheckinSiteURL(base)
	parsed, err := url.Parse(base)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", ErrChannelCheckinUnavailable
	}
	if !strings.HasPrefix(endpoint, "/") || strings.ContainsAny(endpoint, "?#\\\r\n\x00") {
		return "", ErrChannelCheckinUnavailable
	}
	parsed.Path = path.Join("/", parsed.Path, endpoint)
	parsed.RawPath = ""
	return parsed.String(), nil
}

func channelCheckinWipeString(value *string) {
	if value == nil {
		return
	}
	*value = ""
}

func channelCheckinBalanceUnit(data map[string]common.RawMessage) string {
	var unit string
	if common.Unmarshal(data["balance_unit"], &unit) == nil || common.Unmarshal(data["unit"], &unit) == nil {
		unit = strings.TrimSpace(unit)
		if len(unit) <= 16 && !strings.ContainsAny(unit, "\r\n\x00") {
			return unit
		}
	}
	return ""
}

func channelCheckinWipeBytes(value *[]byte) {
	if value != nil {
		clear(*value)
	}
}

func channelCheckinOrigin(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

func channelCheckinSuccessCode(raw common.RawMessage) bool {
	var number int
	if common.Unmarshal(raw, &number) == nil {
		return number == 0
	}
	var text string
	return common.Unmarshal(raw, &text) == nil && text == "0"
}

func channelCheckinOptionalBool(raw common.RawMessage) (bool, bool) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return false, false
	}
	var value bool
	if common.Unmarshal(raw, &value) != nil {
		return false, false
	}
	return value, true
}

func channelCheckinOptionalNumber(raw common.RawMessage) *float64 {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil
	}
	var number float64
	if common.Unmarshal(raw, &number) != nil {
		var text string
		if common.Unmarshal(raw, &text) != nil || strings.TrimSpace(text) == "" {
			return nil
		}
		parsed, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err != nil {
			return nil
		}
		number = parsed
	}
	if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 || number > 1e18 {
		return nil
	}
	return &number
}

func channelCheckinSafePeriod(raw common.RawMessage) string {
	var value string
	if common.Unmarshal(raw, &value) != nil {
		return ""
	}
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 32 || strings.ContainsAny(value, "\r\n\x00") {
		return ""
	}
	return value
}

// channelCheckinSiteChallenge reports a human challenge the site itself
// requires. It wraps ErrChannelCheckinRequiresHuman so every existing check
// still sees a human outcome, while errors.Is on the site challenge lets the
// summary say that a submitted code cannot answer it.
var channelCheckinSiteChallenge = func() error {
	return fmt.Errorf("%w: %w", ErrChannelCheckinRequiresHuman, ErrChannelCheckinSiteChallenge)
}

func channelCheckinRequiresHuman(data map[string]common.RawMessage) bool {
	for _, key := range []string{"captcha_required", "captcha_enabled", "turnstile_required", "turnstile_enabled", "requires_human"} {
		if value, ok := channelCheckinOptionalBool(data[key]); ok && value {
			return true
		}
	}
	return false
}

func channelCheckinHumanMessage(value string) bool {
	value = strings.ToLower(value)
	for _, marker := range []string{"turnstile", "captcha", "验证码", "人机验证", "需要验证"} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}

func channelCheckinAlreadyMessage(value string) bool {
	value = strings.ToLower(value)
	for _, marker := range []string{"already checked", "already claimed", "已签到", "今日已签", "重复签到"} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}

func channelCheckinUnavailableMessage(value string) bool {
	value = strings.ToLower(value)
	for _, marker := range []string{"not enabled", "disabled", "未启用", "未开启", "已关闭"} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}

func channelCheckinBodyNeedsHuman(body []byte) bool {
	var envelope struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = common.Unmarshal(body, &envelope)
	return channelCheckinHumanMessage(envelope.Message) || channelCheckinHumanMessage(envelope.Error)
}

func channelCheckinBodyAlreadyDone(body []byte) bool {
	var envelope struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = common.Unmarshal(body, &envelope)
	return channelCheckinAlreadyMessage(envelope.Message) || channelCheckinAlreadyMessage(envelope.Error)
}

func channelCheckinBodyUnavailable(body []byte) bool {
	var envelope struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = common.Unmarshal(body, &envelope)
	return channelCheckinUnavailableMessage(envelope.Message) || channelCheckinUnavailableMessage(envelope.Error)
}
