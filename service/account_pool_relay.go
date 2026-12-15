package service

import (
	"context"
	"crypto/tls"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	kittypes "github.com/QuantumNous/new-api/relaykit/types"
	hosttypes "github.com/QuantumNous/new-api/types"
	"golang.org/x/net/http/httpguts"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var (
	errAccountPoolAttemptUnavailable  = errors.New("Account pool is unavailable")
	ErrAccountPoolCandidatesExhausted = errors.New("Account pool candidates are exhausted")
)

// AccountPoolAttempt is one immutable, host-owned credential authorization, not
// a capacity lease. Only the encrypted account document is retained between
// credential reads. The host acquires the shared channel/account lease after
// Prepare and releases it before ForceRefresh or another selection.
type AccountPoolAttempt struct {
	account         model.Account
	accountName     string
	source          string
	bindingPriority int
	bindingWeight   int
	channel         accountPoolChannelSnapshot
	dispatchClaimed atomic.Bool
	dispatched      atomic.Bool
	refreshClaimed  atomic.Bool
}

type accountPoolChannelSnapshot struct {
	id           int
	platform     string
	baseURL      string
	policy       model.Channel
	settings     map[string]common.RawMessage
	pool         *dto.ChannelAccountPool
	bindings     []dto.ChannelAccountBinding
	allocation   model.ChannelAllocation
	entry        model.ChannelKeyEntry
	channelLimit *int
}

// PrepareAccountPoolAttempt performs refresh before any generation admission.
// It never stores an account credential in the channel, request API key or cache.
func PrepareAccountPoolAttempt(ctx context.Context, channel *model.Channel, excludedAccountIDs []int) (*AccountPoolAttempt, *kittypes.NewAPIError) {
	if ctx == nil || ctx.Err() != nil || channel == nil || channel.Id <= 0 || channel.Type != constant.ChannelTypeAccountPool || model.DB == nil {
		return nil, accountPoolUnavailableError()
	}
	current, err := readAccountPoolChannelSnapshot(ctx, channel.Id)
	if err != nil {
		return nil, accountPoolUnavailableError()
	}
	if !sameAuthorizationPolicy(channel, current) {
		return nil, accountPoolUnavailableError()
	}

	ids := make([]int, len(current.bindings))
	for i := range current.bindings {
		ids[i] = current.bindings[i].AccountID
	}
	// Normalization bounds this one accounts query to at most 1000 positive IDs.
	// Credential-bearing queries never inherit DB.Debug's SQL logger.
	var accounts []model.Account
	if model.DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where("id IN ?", ids).Limit(len(ids)).Find(&accounts).Error != nil {
		return nil, accountPoolUnavailableError()
	}
	candidates, err := AccountPoolBoundCandidates(accounts, current.pool, time.Now())
	if err != nil {
		return nil, accountPoolUnavailableError()
	}
	candidates = slices.DeleteFunc(candidates, func(candidate AccountPoolCandidate) bool {
		return slices.Contains(excludedAccountIDs, candidate.Account.Id)
	})
	for len(candidates) > 0 {
		if ctx.Err() != nil {
			return nil, accountPoolUnavailableError()
		}
		totalWeight := 0
		priority := candidates[0].Priority
		for _, candidate := range candidates {
			if candidate.Priority != priority {
				break
			}
			// The frozen normalizer caps both count and weight at 1000/1000000,
			// keeping the sum within int32 as well as the host's int.
			if candidate.Weight <= 0 || candidate.Weight > 1_000_000 || totalWeight > 1_000_000_000-candidate.Weight {
				return nil, accountPoolUnavailableError()
			}
			totalWeight += candidate.Weight
		}
		if totalWeight <= 0 {
			return nil, accountPoolUnavailableError()
		}
		selected, err := DrawAccountPoolCandidate(candidates, rand.IntN(totalWeight))
		if err != nil {
			return nil, accountPoolUnavailableError()
		}
		index := slices.IndexFunc(candidates, func(candidate AccountPoolCandidate) bool { return candidate.Account.Id == selected.Account.Id })
		if index < 0 {
			return nil, accountPoolUnavailableError()
		}
		candidates = slices.Delete(candidates, index, index+1)
		account := &selected.Account
		if !accountPoolRefreshEligible(account, account) {
			continue
		}
		policy, policyErr := model.GetAccountQuotaPolicy(ctx, account.Id)
		if policyErr != nil || policy == nil {
			return nil, accountPoolUnavailableError()
		}
		if policy.State == model.AccountQuotaStatePaused {
			continue
		}
		if policy.AccountID != account.Id || policy.State != model.AccountQuotaStateActive {
			return nil, accountPoolUnavailableError()
		}
		stored, err := RefreshAccountCredential(ctx, account, 0)
		if err != nil || stored == nil || stored.Id != account.Id || stored.Platform != account.Platform || stored.Type != account.Type ||
			stored.ImportData != account.ImportData || stored.Extra != account.Extra || stored.ExpiresAt != account.ExpiresAt || stored.ProxyId != nil {
			return nil, accountPoolUnavailableError()
		}
		opened, err := stored.OpenCredentials()
		if err != nil {
			continue
		}
		var secrets []string
		for _, raw := range opened {
			secrets = append(secrets, accountCredentialStrings(raw)...)
		}
		name := redactAccountText(stored.Name, secrets)
		clearAccountCredentialValues(opened)
		attempt := &AccountPoolAttempt{
			account: *stored, accountName: name, source: accountPoolSourceLabel(stored),
			bindingPriority: selected.Priority, bindingWeight: selected.Weight, channel: current,
		}
		// Refresh returns a durable winner, not permission to use bytes after a
		// concurrent unbind, quota pause, credential replacement or proxy edit.
		if attempt.Revalidate(ctx) != nil {
			return nil, accountPoolUnavailableError()
		}
		return attempt, nil
	}
	return nil, kittypes.NewErrorWithStatusCode(ErrAccountPoolCandidatesExhausted, kittypes.ErrorCode("account_pool_unavailable"), http.StatusServiceUnavailable, kittypes.ErrOptionWithNoRecordErrorLog())
}

// The already selected routing policy must still authorize a newly prepared
// credential. ID/type-only descriptors carry no policy snapshot to compare.
func sameAuthorizationPolicy(channel *model.Channel, current accountPoolChannelSnapshot) bool {
	if channel.Status == 0 {
		return true
	}
	source, err := accountPoolChannelPolicy(channel)
	return err == nil && reflect.DeepEqual(source.policy, current.policy) && reflect.DeepEqual(source.settings, current.settings) &&
		source.allocation.ChannelID == current.allocation.ChannelID && source.allocation.EntryID == current.allocation.EntryID &&
		source.allocation.Revision == current.allocation.Revision && source.allocation.Key == current.allocation.Key &&
		source.allocation.UpstreamProtocol == current.allocation.UpstreamProtocol
}

func (a *AccountPoolAttempt) AccountID() int {
	if a == nil {
		return 0
	}
	return a.account.Id
}

func (a *AccountPoolAttempt) LogIdentity() relaycommon.AccountPoolIdentity {
	if a == nil || !a.Dispatched() {
		return relaycommon.AccountPoolIdentity{}
	}
	return relaycommon.AccountPoolIdentity{
		AccountID: a.account.Id, AccountName: a.accountName, Source: a.source,
		ChannelID: a.channel.id, KeyEntryID: a.channel.allocation.EntryID,
		Priority: a.bindingPriority, Weight: a.bindingWeight,
	}
}

func (a *AccountPoolAttempt) Platform() string {
	if a == nil {
		return ""
	}
	return a.channel.platform
}

func (a *AccountPoolAttempt) GetBaseURL() string {
	if a == nil {
		return ""
	}
	return a.channel.baseURL
}

func (a *AccountPoolAttempt) Allocation() model.ChannelAllocation {
	if a == nil {
		return model.ChannelAllocation{}
	}
	allocation := a.channel.allocation
	if allocation.MaxConcurrentRequests != nil {
		allocation.MaxConcurrentRequests = common.GetPointer(*allocation.MaxConcurrentRequests)
	}
	return allocation
}

// String and GoString prevent diagnostic formatting from printing the private
// encrypted envelopes or operator-authored channel configuration.
func (a *AccountPoolAttempt) String() string   { return "account pool attempt" }
func (a *AccountPoolAttempt) GoString() string { return "account pool attempt" }

func (a *AccountPoolAttempt) Revalidate(ctx context.Context) error {
	_, _, err := a.currentCredential(ctx)
	return err
}

func (a *AccountPoolAttempt) ClaudeAccessToken(ctx context.Context) (string, error) {
	if a == nil || a.Platform() != "anthropic" {
		return "", errAccountPoolAttemptUnavailable
	}
	access, _, err := a.currentCredential(ctx)
	return access, err
}

func (a *AccountPoolAttempt) CodexCredential(ctx context.Context) (*hosttypes.CodexOAuthKey, error) {
	if a == nil || a.Platform() != "openai" {
		return nil, errAccountPoolAttemptUnavailable
	}
	access, accountID, err := a.currentCredential(ctx)
	if err != nil {
		return nil, errAccountPoolAttemptUnavailable
	}
	// Neither the refresh grant nor the ID token is needed for generation.
	return &hosttypes.CodexOAuthKey{AccessToken: access, AccountID: accountID}, nil
}

// BeforeDispatch belongs directly beside the real transport send, after final
// header overrides, preprocessing and budget admission. It acquires no capacity.
func (a *AccountPoolAttempt) SanitizeResponseJSON(raw []byte) ([]byte, error) {
	if a == nil {
		return nil, errAccountPoolAttemptUnavailable
	}
	values, err := a.account.OpenCredentials()
	if err != nil {
		return nil, errAccountPoolAttemptUnavailable
	}
	secrets := []string{a.account.Credentials}
	for _, value := range values {
		secrets = append(secrets, accountCredentialStrings(value)...)
	}
	clearAccountCredentialValues(values)
	slices.SortFunc(secrets, func(left, right string) int { return len(right) - len(left) })
	clean, err := redactAccountCredentialResponse(common.RawMessage(raw), secrets)
	if err != nil {
		return nil, errAccountPoolAttemptUnavailable
	}
	return clean, nil
}

// redactAccountCredentialResponse changes string values only. JSON numbers and
// provider usage facts remain raw, including explicit zeros and large integers.
func redactAccountCredentialResponse(raw common.RawMessage, secrets []string) (common.RawMessage, error) {
	switch common.GetJsonType(raw) {
	case "string":
		var text string
		if err := common.Unmarshal(raw, &text); err != nil {
			return nil, errAccountPoolAttemptUnavailable
		}
		redacted := redactAccountText(text, secrets)
		if redacted == text {
			return raw, nil
		}
		return common.Marshal(redacted)
	case "object":
		var fields map[string]common.RawMessage
		if common.Unmarshal(raw, &fields) != nil || fields == nil {
			return nil, errAccountPoolAttemptUnavailable
		}
		changed := false
		for key, value := range fields {
			clean, err := redactAccountCredentialResponse(value, secrets)
			if err != nil {
				return nil, err
			}
			if string(clean) != string(value) {
				fields[key], changed = clean, true
			}
		}
		if changed {
			return common.Marshal(fields)
		}
	case "array":
		var items []common.RawMessage
		if common.Unmarshal(raw, &items) != nil {
			return nil, errAccountPoolAttemptUnavailable
		}
		changed := false
		for i, value := range items {
			clean, err := redactAccountCredentialResponse(value, secrets)
			if err != nil {
				return nil, err
			}
			if string(clean) != string(value) {
				items[i], changed = clean, true
			}
		}
		if changed {
			return common.Marshal(items)
		}
	case "null", "number", "boolean":
	default:
		return nil, errAccountPoolAttemptUnavailable
	}
	return raw, nil
}

func (a *AccountPoolAttempt) BeforeDispatch(ctx context.Context) error {
	if a == nil || !a.dispatchClaimed.CompareAndSwap(false, true) {
		return errAccountPoolAttemptUnavailable
	}
	if a.Revalidate(ctx) != nil {
		return errAccountPoolAttemptUnavailable
	}
	if model.RecordAccountPoolRuntime(ctx, &a.account, model.AccountPoolRuntimeOutcome{Dispatched: true}) != nil {
		return errAccountPoolAttemptUnavailable
	}
	a.dispatched.Store(true)
	return nil
}

func (a *AccountPoolAttempt) ForceRefreshAttempted() bool {
	return a != nil && a.refreshClaimed.Load()
}

func (a *AccountPoolAttempt) Dispatched() bool {
	return a != nil && a.dispatched.Load()
}

// ForceRefresh is invoked only for a received 401, after the host has ended the
// generation attempt and released its lease. The returned attempt must acquire
// a new shared lease; the old attempt is never mutated into a new credential.
func (a *AccountPoolAttempt) ForceRefresh(ctx context.Context) (*AccountPoolAttempt, *kittypes.NewAPIError) {
	if a == nil || !a.Dispatched() || !a.refreshClaimed.CompareAndSwap(false, true) {
		return nil, accountPoolUnavailableError()
	}
	// An access token can expire after dispatch or another refresh owner can
	// already have installed its winner. Keep the binding/channel/proxy fence,
	// then let the existing rotating-token owner validate the persisted source.
	if _, err := a.currentAccount(ctx); err != nil {
		return nil, accountPoolUnavailableError()
	}
	stored, err := RefreshAccountCredential(ctx, &a.account, http.StatusUnauthorized)
	if err != nil || stored == nil || stored.Credentials == a.account.Credentials || stored.Id != a.account.Id ||
		stored.Platform != a.account.Platform || stored.Type != a.account.Type || stored.ImportData != a.account.ImportData ||
		stored.Extra != a.account.Extra || stored.ExpiresAt != a.account.ExpiresAt || stored.ProxyId != nil {
		return nil, accountPoolUnavailableError()
	}
	channel, err := readAccountPoolChannelSnapshot(ctx, a.channel.id)
	if err != nil || !a.channel.sameAuthorization(channel) {
		return nil, accountPoolUnavailableError()
	}
	fresh := &AccountPoolAttempt{
		account: *stored, accountName: a.accountName, source: a.source,
		bindingPriority: a.bindingPriority, bindingWeight: a.bindingWeight, channel: channel,
	}
	fresh.refreshClaimed.Store(true)
	if fresh.Revalidate(ctx) != nil {
		return nil, accountPoolUnavailableError()
	}
	return fresh, nil
}

// RecordOutcome accepts received final statuses only. A local preparation,
// decryption, capacity or transport failure is not an upstream auth rejection.
// The host must exhaust its permitted refresh before reporting a final 401.
func (a *AccountPoolAttempt) RecordOutcome(ctx context.Context, status int, retryAfter string) error {
	if !a.Dispatched() {
		return errAccountPoolAttemptUnavailable
	}
	if err := model.RecordAccountPoolRuntime(ctx, &a.account, model.AccountPoolRuntimeOutcome{StatusCode: status, RetryAfter: retryAfter}); err != nil {
		return errAccountPoolAttemptUnavailable
	}
	return nil
}

func (a *AccountPoolAttempt) currentAccount(ctx context.Context) (*model.Account, error) {
	if a == nil || a.account.Id <= 0 || a.account.Credentials == "" || ctx == nil || ctx.Err() != nil || model.DB == nil {
		return nil, errAccountPoolAttemptUnavailable
	}
	channel, err := readAccountPoolChannelSnapshot(ctx, a.channel.id)
	if err != nil || !a.channel.sameAuthorization(channel) {
		return nil, errAccountPoolAttemptUnavailable
	}
	current, err := model.GetAccount(ctx, a.account.Id)
	if err != nil || current == nil || current.Platform != a.account.Platform || current.Type != a.account.Type ||
		current.ImportData != a.account.ImportData || current.Extra != a.account.Extra || current.ExpiresAt != a.account.ExpiresAt ||
		current.ProxyId != nil || a.account.ProxyId != nil || !accountPoolRefreshEligible(current, &a.account) {
		return nil, errAccountPoolAttemptUnavailable
	}
	// Reuse the frozen resolver for current membership, enabled/weight policy,
	// manual eligibility and cooldowns. Stored quota pause is a separate gate.
	candidates, err := AccountPoolBoundCandidates([]model.Account{*current}, channel.pool, time.Now())
	if err != nil || len(candidates) != 1 || candidates[0].Account.Id != a.account.Id || checkAccountPoolQuota(ctx, current.Id) != nil {
		return nil, errAccountPoolAttemptUnavailable
	}
	return current, nil
}

func (a *AccountPoolAttempt) currentCredential(ctx context.Context) (string, string, error) {
	current, err := a.currentAccount(ctx)
	if err != nil || current.Credentials != a.account.Credentials {
		return "", "", errAccountPoolAttemptUnavailable
	}
	values, err := a.account.OpenCredentials()
	if err != nil {
		return "", "", errAccountPoolAttemptUnavailable
	}
	defer clearAccountCredentialValues(values)
	pending, err := accountCredentialRefreshPending(values)
	if err != nil || pending {
		return "", "", errAccountPoolAttemptUnavailable
	}
	expiresAt, err := accountCredentialExpiry(values)
	if err != nil || expiresAt > 0 && expiresAt <= time.Now().Unix() {
		return "", "", errAccountPoolAttemptUnavailable
	}
	var access string
	if raw, present := values["access_token"]; present && common.Unmarshal(raw, &access) != nil {
		return "", "", errAccountPoolAttemptUnavailable
	}
	access = strings.TrimSpace(access)
	if access == "" && a.account.Type == "setup-token" {
		if common.Unmarshal(values["token"], &access) != nil {
			return "", "", errAccountPoolAttemptUnavailable
		}
		access = strings.TrimSpace(access)
	}
	if !validAccountPoolHeaderCredential(access) {
		return "", "", errAccountPoolAttemptUnavailable
	}
	var accountID string
	if a.Platform() == "openai" {
		for _, name := range []string{"account_id", "chatgpt_account_id", "organization_id"} {
			raw, present := values[name]
			if !present {
				continue
			}
			if common.Unmarshal(raw, &accountID) != nil {
				return "", "", errAccountPoolAttemptUnavailable
			}
			accountID = strings.TrimSpace(accountID)
			if accountID != "" {
				break
			}
		}
		if !validAccountPoolHeaderCredential(accountID) {
			return "", "", errAccountPoolAttemptUnavailable
		}
	}
	if ctx.Err() != nil {
		return "", "", errAccountPoolAttemptUnavailable
	}
	return access, accountID, nil
}

// accountPoolSourceLabel reports the approved credential provenance recorded by
// the unified import: a fixed source enum, never a file name, path, URL, account
// note or any credential. An absent import document is a local account; an
// unreadable or unrecognised one yields no label instead of a guessed source.
func accountPoolSourceLabel(account *model.Account) string {
	if account == nil || account.ImportData == "" {
		return "local"
	}
	raw, err := account.OpenImportData()
	if err != nil {
		return ""
	}
	var state struct {
		Source string `json:"source"`
	}
	if common.Unmarshal(raw, &state) != nil {
		return ""
	}
	if slices.Contains([]string{"native-account-json", "cliproxy-auth-files", "cnb2api-panel", "codearts2api", "codebuddy2api", "zcode2api"}, state.Source) {
		return state.Source
	}
	return ""
}

func checkAccountPoolQuota(ctx context.Context, accountID int) error {
	policy, err := model.GetAccountQuotaPolicy(ctx, accountID)
	if err != nil || policy == nil || policy.AccountID != accountID || policy.State != model.AccountQuotaStateActive {
		// quota_paused is rejected independently of Account.Status/Schedulable.
		// Unknown states and failed reads also fail closed.
		return errAccountPoolAttemptUnavailable
	}
	return nil
}

func validAccountPoolHeaderCredential(value string) bool {
	if value == "" || len(value) > 8192 || !httpguts.ValidHeaderFieldValue(value) {
		return false
	}
	for i := range len(value) {
		if value[i] < 0x21 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

func readAccountPoolChannelSnapshot(ctx context.Context, id int) (accountPoolChannelSnapshot, error) {
	channel, err := model.ReadChannelKeyEntriesSnapshot(ctx, id)
	if err != nil {
		return accountPoolChannelSnapshot{}, errAccountPoolAttemptUnavailable
	}
	snapshot, err := accountPoolChannelPolicy(channel)
	if err != nil {
		return accountPoolChannelSnapshot{}, errAccountPoolAttemptUnavailable
	}
	// Preserve the complete allocation policy, including fields excluded from
	// its JSON projection. This also distinguishes a pure capacity edit from a
	// stale revision accompanied by changed authentication or model scope.
	if model.DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where("id = ? AND channel_id = ? AND retired_at = 0", snapshot.allocation.EntryID, id).First(&snapshot.entry).Error != nil ||
		snapshot.entry.ConfigRevision != snapshot.allocation.Revision || snapshot.entry.Key != "" || snapshot.entry.CredentialRef != "" ||
		snapshot.entry.Position != 0 || snapshot.entry.Status != common.ChannelStatusEnabled {
		return accountPoolChannelSnapshot{}, errAccountPoolAttemptUnavailable
	}
	return snapshot, nil
}

func accountPoolChannelPolicy(channel *model.Channel) (accountPoolChannelSnapshot, error) {
	var snapshot accountPoolChannelSnapshot
	if channel == nil || channel.Id <= 0 || channel.Type != constant.ChannelTypeAccountPool ||
		channel.Status != common.ChannelStatusEnabled || channel.ChannelInfo.IsMultiKey || channel.Key != "" ||
		len(channel.KeyEntryIDs) != 1 || len(channel.KeyEntryRevisions) != 1 || channel.ChannelInfo.KeyEntryRevision <= 0 {
		return snapshot, errAccountPoolAttemptUnavailable
	}
	var settings dto.ChannelSettings
	var rawSettings map[string]common.RawMessage
	if channel.Setting == nil || common.UnmarshalJsonStr(*channel.Setting, &settings) != nil ||
		common.UnmarshalJsonStr(*channel.Setting, &rawSettings) != nil || rawSettings == nil || settings.AccountPool == nil ||
		settings.AccountPool.Platform != "anthropic" && settings.AccountPool.Platform != "openai" ||
		settings.Proxy != "" || settings.TLSInsecureSkipVerify ||
		len(settings.BaseURLs) != 0 || settings.ValidateRequestLimits() != nil || settings.ValidateHTTPTransport() != nil ||
		settings.ValidateSupportedEndpoints() != nil {
		return snapshot, errAccountPoolAttemptUnavailable
	}
	bindings, err := settings.AccountPool.NormalizedBindings()
	if err != nil || len(bindings) == 0 || len(bindings) > 1000 {
		return snapshot, errAccountPoolAttemptUnavailable
	}
	for _, binding := range bindings {
		if binding.AccountID <= 0 {
			return snapshot, errAccountPoolAttemptUnavailable
		}
	}
	allocation, ok := channel.ChannelAllocationByPosition(0)
	if !ok || allocation.ChannelID != channel.Id || allocation.EntryID <= 0 || allocation.Revision <= 0 || allocation.Key != "" || allocation.CredentialRef != "" {
		return snapshot, errAccountPoolAttemptUnavailable
	}
	if status, present := channel.ChannelInfo.MultiKeyStatusList[0]; present && status != common.ChannelStatusEnabled {
		return snapshot, errAccountPoolAttemptUnavailable
	}
	protocol, err := dto.NormalizeChannelUpstreamProtocol(allocation.UpstreamProtocol)
	if err != nil || protocol != dto.ChannelUpstreamProtocolInherit &&
		!(settings.AccountPool.Platform == "anthropic" && protocol == dto.ChannelEndpointMessages ||
			settings.AccountPool.Platform == "openai" && protocol == dto.ChannelEndpointResponses) {
		return snapshot, errAccountPoolAttemptUnavailable
	}
	baseURL := "https://api.anthropic.com"
	if settings.AccountPool.Platform == "openai" {
		baseURL = "https://chatgpt.com"
	}
	if channel.BaseURL != nil && strings.TrimSpace(*channel.BaseURL) != "" {
		baseURL = strings.TrimSpace(*channel.BaseURL)
	}
	// Reuse channel URL syntax validation; bearer credentials additionally
	// require verified HTTPS, with only explicit loopback development exempted.
	addresses := dto.ChannelSettings{BaseURLs: []string{baseURL}}
	if addresses.NormalizeUpstreamURLs() != nil {
		return snapshot, errAccountPoolAttemptUnavailable
	}
	parsed, err := url.Parse(addresses.BaseURLs[0])
	if err != nil {
		return snapshot, errAccountPoolAttemptUnavailable
	}
	loopback := parsed.Hostname() == "localhost"
	if ip := net.ParseIP(parsed.Hostname()); ip != nil {
		loopback = ip.IsLoopback()
	}
	if parsed.Scheme != "https" && (parsed.Scheme != "http" || !loopback) {
		return snapshot, errAccountPoolAttemptUnavailable
	}
	if port := parsed.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return snapshot, errAccountPoolAttemptUnavailable
		}
	}
	// Retain unknown policy fields, model/group restrictions, header overrides
	// and proxy/destination configuration. A cap-only edit is not revocation.
	delete(rawSettings, "max_concurrent_requests")
	info := channel.ChannelInfo
	info.KeyEntryRevision = 0
	policy := model.Channel{
		Id: channel.Id, Type: channel.Type, Key: channel.Key, Status: channel.Status, BaseURL: channel.BaseURL, Other: channel.Other,
		OpenAIOrganization: channel.OpenAIOrganization, Models: channel.Models, Group: channel.Group, ModelMapping: channel.ModelMapping,
		StatusCodeMapping: channel.StatusCodeMapping, ParamOverride: channel.ParamOverride, HeaderOverride: channel.HeaderOverride,
		OtherSettings: channel.OtherSettings, ChannelInfo: info,
	}
	if allocation.MaxConcurrentRequests != nil {
		allocation.MaxConcurrentRequests = common.GetPointer(*allocation.MaxConcurrentRequests)
	}
	if settings.MaxConcurrentRequests != nil {
		settings.MaxConcurrentRequests = common.GetPointer(*settings.MaxConcurrentRequests)
	}
	return accountPoolChannelSnapshot{
		id: channel.Id, platform: settings.AccountPool.Platform, baseURL: strings.TrimRight(addresses.BaseURLs[0], "/"),
		policy: policy, settings: rawSettings, pool: settings.AccountPool, bindings: bindings, allocation: allocation,
		channelLimit: settings.MaxConcurrentRequests,
	}, nil
}

func (snapshot accountPoolChannelSnapshot) sameAuthorization(current accountPoolChannelSnapshot) bool {
	if snapshot.id != current.id || snapshot.platform != current.platform || snapshot.baseURL != current.baseURL ||
		!reflect.DeepEqual(snapshot.policy, current.policy) || !reflect.DeepEqual(snapshot.settings, current.settings) ||
		!reflect.DeepEqual(snapshot.bindings, current.bindings) ||
		snapshot.allocation.EntryID != current.allocation.EntryID || snapshot.allocation.Key != current.allocation.Key ||
		snapshot.allocation.UpstreamProtocol != current.allocation.UpstreamProtocol {
		return false
	}
	before, after := snapshot.entry, current.entry
	if after.ConfigRevision < before.ConfigRevision {
		return false
	}
	// Configuration revisions normally match exactly. The one exception is an
	// observable cap-only edit: all other durable allocation fields must match.
	limitChanged := !reflect.DeepEqual(before.MaxConcurrentRequests, after.MaxConcurrentRequests) ||
		!reflect.DeepEqual(snapshot.channelLimit, current.channelLimit)
	if before.ConfigRevision != after.ConfigRevision && !limitChanged {
		return false
	}
	before.ConfigRevision, after.ConfigRevision = 0, 0
	before.MaxConcurrentRequests, after.MaxConcurrentRequests = nil, nil
	before.UpdatedTime, after.UpdatedTime = 0, 0
	return reflect.DeepEqual(before, after)
}

var accountPoolRelayClients sync.Map // HTTPTransportPolicy -> *http.Client, never credentials

// GetAccountPoolRelayHTTPClient preserves generation timeouts while requiring
// certificate validation, independently of the legacy relay TLS opt-out.
func GetAccountPoolRelayHTTPClient(settings dto.ChannelSettings) (*http.Client, error) {
	if settings.Proxy != "" || settings.TLSInsecureSkipVerify {
		return nil, errAccountPoolAttemptUnavailable
	}
	policy := NormalizeHTTPTransportPolicy(settings)
	policy.TLSInsecureSkipVerify = false
	policy.UpstreamFirstByteTimeoutSeconds = EffectiveUpstreamFirstByteTimeoutSeconds(settings)
	if value, ok := accountPoolRelayClients.Load(policy); ok {
		return value.(*http.Client), nil
	}
	client := newDirectHTTPClient(policy, &tls.Config{MinVersion: tls.VersionTLS12})
	value, loaded := accountPoolRelayClients.LoadOrStore(policy, client)
	if loaded {
		client.CloseIdleConnections()
	}
	return value.(*http.Client), nil
}

func accountPoolUnavailableError() *kittypes.NewAPIError {
	return kittypes.NewErrorWithStatusCode(errAccountPoolAttemptUnavailable, kittypes.ErrorCode("account_pool_unavailable"),
		http.StatusServiceUnavailable, kittypes.ErrOptionWithNoRecordErrorLog())
}
