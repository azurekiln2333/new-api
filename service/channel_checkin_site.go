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
	"github.com/QuantumNous/new-api/relaykit/dto"
)

const (
	channelCheckinResponseLimit = 1 << 20
	channelCheckinHTTPTimeout   = 15 * time.Second
)

var (
	ErrChannelCheckinRequiresHuman     = errors.New("channel check-in requires human verification")
	ErrChannelCheckinAlreadyDone       = errors.New("channel check-in is already complete")
	ErrChannelCheckinUnavailable       = errors.New("channel check-in is unavailable")
	ErrChannelCheckinNotConfirmed      = errors.New("channel check-in result is not confirmed")
	ErrChannelCheckinSiteDisabled      = errors.New("channel check-in is disabled by the site")
	ErrChannelCheckinCredential        = errors.New("channel check-in account credential is unavailable")
	ErrChannelCheckinCredentialExpired = errors.New("channel check-in account credential requires renewal")
	ErrChannelCheckinSiteRequest       = errors.New("channel check-in site request failed")
)

type channelCheckinCredentials struct {
	AccessToken string
	UserID      string
}

type channelCheckinHTTPResult struct {
	StatusCode int
	Body       []byte
}

type channelCheckinSiteAdapter struct {
	client          *http.Client
	validateTarget  func(context.Context, ChannelCheckinTarget) error
	validateURL     func(string) error
	loadCredentials func(context.Context, ChannelCheckinTarget) (channelCheckinCredentials, error)
}

// NewChannelCheckinSiteAdapter returns the production provider implementation
// for the runner's ChannelCheckinExecutor registration. It never performs
// password login, token refresh, or interactive challenge automation.
func NewChannelCheckinSiteAdapter() ChannelCheckinExecutor {
	return &channelCheckinSiteAdapter{}
}

func (adapter *channelCheckinSiteAdapter) CheckStatus(ctx context.Context, target ChannelCheckinTarget) (ChannelCheckinSiteStatus, error) {
	if err := adapter.validate(ctx, target); err != nil {
		return ChannelCheckinSiteStatus{}, err
	}
	credentials, err := adapter.credentials(ctx, target)
	if err != nil {
		return ChannelCheckinSiteStatus{}, err
	}
	switch target.SiteType {
	case "sub2api":
		status, _, err := adapter.checkSub2APIStatus(ctx, target, credentials)
		return status, err
	case "newapi":
		status, _, err := adapter.checkNewAPIStatus(ctx, target, credentials)
		return status, err
	default:
		return ChannelCheckinSiteStatus{}, ErrChannelCheckinUnavailable
	}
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
	credentials, err := adapter.credentials(ctx, target)
	if err != nil {
		return preflight, err
	}
	defer channelCheckinWipeString(&credentials.AccessToken)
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
func (adapter *channelCheckinSiteAdapter) confirmAfterSubmit(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinCredentials, period string) (ChannelCheckinSiteStatus, error) {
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
func (adapter *channelCheckinSiteAdapter) readStatus(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinCredentials) (ChannelCheckinSiteStatus, error) {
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

func (adapter *channelCheckinSiteAdapter) credentials(ctx context.Context, target ChannelCheckinTarget) (channelCheckinCredentials, error) {
	if adapter.loadCredentials != nil {
		credentials, err := adapter.loadCredentials(ctx, target)
		if err != nil || strings.TrimSpace(credentials.AccessToken) == "" ||
			target.SiteType == "newapi" && strings.TrimSpace(credentials.UserID) == "" {
			channelCheckinWipeString(&credentials.AccessToken)
			return channelCheckinCredentials{}, ErrChannelCheckinCredential
		}
		return credentials, nil
	}
	account, err := model.GetAccount(ctx, target.AccountID)
	if err != nil || account.DeletedAt.Valid || account.Status != "active" ||
		account.Platform != target.SiteType || (account.Type != "upstream" && account.Type != "apikey" && account.Type != "oauth") ||
		account.ExpiresAt > 0 && account.ExpiresAt <= time.Now().Unix() {
		return channelCheckinCredentials{}, ErrChannelCheckinCredential
	}
	values, err := account.OpenCredentials()
	if err != nil {
		return channelCheckinCredentials{}, ErrChannelCheckinCredential
	}
	defer clearAccountCredentialValues(values)
	var accessToken string
	for _, key := range []string{"access_token", "api_key"} {
		if common.Unmarshal(values[key], &accessToken) == nil && strings.TrimSpace(accessToken) != "" {
			break
		}
	}
	if accessToken == "" && (account.Type == "upstream" || account.Type == "apikey") {
		_ = common.Unmarshal(values["token"], &accessToken)
	}
	if strings.TrimSpace(accessToken) == "" || len(accessToken) > 8192 || strings.ContainsAny(accessToken, "\r\n\x00") {
		channelCheckinWipeString(&accessToken)
		return channelCheckinCredentials{}, ErrChannelCheckinCredential
	}
	if expiry, expiryErr := accountCredentialExpiry(values); expiryErr != nil {
		channelCheckinWipeString(&accessToken)
		return channelCheckinCredentials{}, ErrChannelCheckinCredential
	} else if expiry > 0 && expiry <= time.Now().Unix() {
		channelCheckinWipeString(&accessToken)
		return channelCheckinCredentials{}, ErrChannelCheckinCredentialExpired
	}
	credentials := channelCheckinCredentials{AccessToken: accessToken}
	if target.SiteType == "newapi" {
		for _, key := range []string{"user_id", "new_api_user_id"} {
			if credentials.UserID = channelCheckinCredentialIdentity(values[key]); credentials.UserID != "" {
				break
			}
		}
		if credentials.UserID == "" {
			channelCheckinWipeString(&credentials.AccessToken)
			return channelCheckinCredentials{}, ErrChannelCheckinCredential
		}
	}
	return credentials, nil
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

func (adapter *channelCheckinSiteAdapter) checkSub2APIStatus(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinCredentials) (ChannelCheckinSiteStatus, string, error) {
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
		status.RequiresHuman, status.Result = true, "requires_human"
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

func (adapter *channelCheckinSiteAdapter) checkNewAPIStatus(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinCredentials) (ChannelCheckinSiteStatus, string, error) {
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
			return ChannelCheckinSiteStatus{RequiresHuman: true, Result: "requires_human"}, nil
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
		status.RequiresHuman, status.Result = true, "requires_human"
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

func (adapter *channelCheckinSiteAdapter) postClaim(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinCredentials, route string) error {
	response, err := adapter.request(ctx, target, credentials, http.MethodPost, route)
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
			return ErrChannelCheckinRequiresHuman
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

func (adapter *channelCheckinSiteAdapter) get(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinCredentials, endpoint string) (channelCheckinHTTPResult, error) {
	response, err := adapter.request(ctx, target, credentials, http.MethodGet, endpoint)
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

// channelCheckinTargetEgress loads the checked-in channel's settings so the
// site request uses the channel proxy and, on a channel bound to an egress
// node, leaves from that node. A channel that cannot be read fails closed
// instead of checking in from this process.
func channelCheckinTargetEgress(ctx context.Context, channelID int) (dto.ChannelSettings, error) {
	if channelID <= 0 {
		return dto.ChannelSettings{}, ErrChannelCheckinSiteRequest
	}
	channel, err := model.CacheGetChannel(channelID)
	if err != nil || channel == nil {
		return dto.ChannelSettings{}, ErrChannelCheckinSiteRequest
	}
	_ = ctx
	return channel.GetSetting(), nil
}

func (adapter *channelCheckinSiteAdapter) request(ctx context.Context, target ChannelCheckinTarget, credentials channelCheckinCredentials, method, endpoint string) (channelCheckinHTTPResult, error) {
	if err := ctx.Err(); err != nil {
		return channelCheckinHTTPResult{}, err
	}
	if err := adapter.validate(ctx, target); err != nil {
		return channelCheckinHTTPResult{}, err
	}
	requestURL, err := channelCheckinEndpoint(target.SiteURL, endpoint)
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
	if method == http.MethodPost {
		requestBody = strings.NewReader("{}")
	}
	request, err := http.NewRequestWithContext(ctx, method, requestURL, requestBody)
	if err != nil {
		return channelCheckinHTTPResult{}, ErrChannelCheckinUnavailable
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cache-Control", "no-store")
	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Origin", channelCheckinOrigin(model.CanonicalChannelCheckinSiteURL(target.SiteURL)))
	request.Header.Set("Referer", model.CanonicalChannelCheckinSiteURL(target.SiteURL)+"/")
	request.Header.Set("X-Requested-With", "XMLHttpRequest")
	request.Header.Set("Authorization", "Bearer "+credentials.AccessToken)
	if target.SiteType == "newapi" {
		request.Header.Set("New-Api-User", credentials.UserID)
	}
	client := adapter.client
	if client == nil {
		settings, settingsErr := channelCheckinTargetEgress(ctx, target.ChannelID)
		if settingsErr != nil {
			return channelCheckinHTTPResult{}, ErrChannelCheckinSiteRequest
		}
		egressClient, egressErr := ChannelEgressClient(ctx, ChannelEgressRequest{
			ChannelID: target.ChannelID, Settings: settings, Purpose: ChannelEgressCheckin,
		})
		if egressErr != nil {
			// A bound channel refuses rather than checking in from this process.
			return channelCheckinHTTPResult{}, ErrChannelCheckinSiteRequest
		}
		client = egressClient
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
