package model

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hostreasoning "github.com/QuantumNous/new-api/setting/reasoning"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

type Channel struct {
	Id                 int     `json:"id"`
	Type               int     `json:"type" gorm:"default:0"`
	Key                string  `json:"key" gorm:"not null"`
	OpenAIOrganization *string `json:"openai_organization"`
	TestModel          *string `json:"test_model"`
	Status             int     `json:"status" gorm:"default:1"`
	Hidden             bool    `json:"hidden"`
	Name               string  `json:"name" gorm:"index"`
	Weight             *uint   `json:"weight" gorm:"default:0"`
	CreatedTime        int64   `json:"created_time" gorm:"bigint"`
	TestTime           int64   `json:"test_time" gorm:"bigint"`
	ResponseTime       int     `json:"response_time"` // in milliseconds
	SiteType           *string `json:"site_type,omitempty" gorm:"type:varchar(16)"`
	BaseURL            *string `json:"base_url" gorm:"column:base_url;default:''"`
	Other              string  `json:"other"`
	Balance            float64 `json:"balance"` // in USD
	BalanceUpdatedTime int64   `json:"balance_updated_time" gorm:"bigint"`
	Models             string  `json:"models"`
	Group              string  `json:"group" gorm:"type:varchar(64);default:'default'"`
	UsedQuota          int64   `json:"used_quota" gorm:"bigint;default:0"`
	ModelMapping       *string `json:"model_mapping" gorm:"type:text"`
	//MaxInputTokens     *int    `json:"max_input_tokens" gorm:"default:0"`
	StatusCodeMapping *string `json:"status_code_mapping" gorm:"type:varchar(1024);default:''"`
	Priority          *int64  `json:"priority" gorm:"bigint;default:0"`
	AutoBan           *int    `json:"auto_ban" gorm:"default:1"`
	OtherInfo         string  `json:"other_info"`
	Tag               *string `json:"tag" gorm:"index"`
	Setting           *string `json:"setting" gorm:"type:text"` // 渠道额外设置
	ParamOverride     *string `json:"param_override" gorm:"type:text"`
	HeaderOverride    *string `json:"header_override" gorm:"type:text"`
	Remark            *string `json:"remark" gorm:"type:varchar(255)" validate:"max=255"`
	// add after v0.8.5
	ChannelInfo ChannelInfo `json:"channel_info" gorm:"type:json"`

	OtherSettings string `json:"settings" gorm:"column:settings"` // 其他设置，存储azure版本等不需要检索的信息，详见dto.ChannelOtherSettings

	// cache info
	Keys []string `json:"-" gorm:"-"`
	// KeyEntryIDs holds the stable allocation ID per key position, and
	// KeyEntryRevisions the allocation's configuration revision. The
	// authoritative rows live in channel_key_entries; this is the loaded
	// projection (see channel_key_entry.go). KeyEntryIDStrings is the same list
	// as decimal strings for JSON, because a JavaScript client cannot hold a
	// 64-bit integer exactly.
	KeyEntryIDs       []int64  `json:"-" gorm:"-"`
	KeyEntryRevisions []int64  `json:"-" gorm:"-"`
	KeyEntryIDStrings []string `json:"key_entry_ids,omitempty" gorm:"-"`
	// KeyEntryNames is an independent, read-only management snapshot keyed by
	// stable allocation ID, excluded from SQL and public channel JSON.
	KeyEntryNames map[int64]string `json:"-" gorm:"-"`
	// KeyEntryRemarks is a read-only, ID-keyed management snapshot, never a
	// positional configuration input or part of the public channel response.
	KeyEntryRemarks            map[int64]string `json:"-" gorm:"-"`
	KeyEntryConcurrentRequests map[int64]*int   `json:"-" gorm:"-"`
	KeyEntryPriorities         map[int64]*int64 `json:"-" gorm:"-"`
	KeyEntryWeights            map[int64]*uint  `json:"-" gorm:"-"`
	// BalanceDetail is the last balance query in channel responses; see
	// GetBalanceDetail.
	BalanceDetail *ChannelBalanceDetail `json:"balance_detail,omitempty" gorm:"-"`

	validateAccountPool bool `json:"-" gorm:"-"`
}

// Visibility filters are separate from persisted channel status values.
const (
	ChannelListFilterHidden    = -2
	ChannelListFilterNotHidden = -3
)

const (
	ChannelStatusReasonAllKeysDisabled = "All keys are disabled"
	MaxChannelSettingBytes             = 65535
)

var ErrChannelAccountPoolInvalid = errors.New("Invalid channel account pool")

type ChannelInfo struct {
	IsMultiKey             bool                  `json:"is_multi_key"`                        // 是否多Key模式
	MultiKeySize           int                   `json:"multi_key_size"`                      // 多Key模式下的Key数量
	MultiKeyStatusList     map[int]int           `json:"multi_key_status_list"`               // key状态列表，key index -> status
	MultiKeyDisabledReason map[int]string        `json:"multi_key_disabled_reason,omitempty"` // key禁用原因列表，key index -> reason
	MultiKeyDisabledTime   map[int]int64         `json:"multi_key_disabled_time,omitempty"`   // key禁用时间列表，key index -> time
	MultiKeyPollingIndex   int                   `json:"multi_key_polling_index"`             // 多Key模式下轮询的key索引
	MultiKeyMode           constant.MultiKeyMode `json:"multi_key_mode"`
	// 每个key可用的模型，key index -> models；缺失或空表示该key可用渠道全部模型
	MultiKeyModels            map[int][]string `json:"multi_key_models,omitempty"`
	MultiKeyModelMappings     map[int]string   `json:"multi_key_model_mappings,omitempty"`
	MultiKeyModelMappingModes map[int]string   `json:"multi_key_model_mapping_modes,omitempty"`
	MultiKeyScopeModes        map[int]string   `json:"multi_key_scope_modes,omitempty"`
	// Derived from stable allocation rows; omitted entries inherit channel policy.
	MultiKeyUpstreamProtocols map[int]string `json:"multi_key_upstream_protocols,omitempty"`
	// 独占某个key的用户，key index -> user id；缺失或0表示公共key
	MultiKeyUsers map[int]int `json:"multi_key_users,omitempty"`
	// ModelUnavailable records upstream refusals that named a model as
	// unavailable to one credential. It never changes Models or key status.
	ModelUnavailable []ChannelModelUnavailability `json:"model_unavailable,omitempty"`
	// KeyEntryRevision changes whenever an allocation of the channel is added,
	// removed, reordered, replaced or rebind, so a client or an internal task
	// holding an older snapshot can detect that its allocation IDs are stale.
	KeyEntryRevision int64 `json:"key_entry_revision,omitempty"`
	// AuthorizationEpoch fences channel-level authorization/transport ABA.
	// It never partitions occupancy or invalidates an admitted Redis owner.
	AuthorizationEpoch int64 `json:"authorization_epoch,string,omitempty"`
	// ConcurrencyGroups are named shared pools inside one multi-key channel: the
	// Keys assigned to a group share a single Redis pool keyed by -groupID.
	ConcurrencyGroups        []ChannelConcurrencyGroup `json:"concurrency_groups,omitempty"`
	ConcurrencyGroupSequence int64                     `json:"concurrency_group_sequence,string,omitempty"`
	// KeyConcurrencyGroups maps a stable Key entry ID (decimal string) to the
	// group whose limit it shares. A Key in a group cannot also hold an
	// independent MaxConcurrentRequests pool.
	KeyConcurrencyGroups map[string]int64 `json:"key_concurrency_groups,omitempty"`
}

// ChannelModelUnavailability is one observation that a credential of the
// channel cannot serve a model upstream. UpstreamModel is the model the
// channel's mapping sends upstream, KeyFingerprint identifies the credential
// without storing it, and Reason is a fixed code rather than upstream text.
type ChannelModelUnavailability struct {
	UpstreamModel  string `json:"upstream_model"`
	KeyFingerprint string `json:"key_fingerprint"`
	KeyIndex       int    `json:"key_index"`
	StatusCode     int    `json:"status_code"`
	Evidence       string `json:"evidence"`
	ObservedAt     int64  `json:"observed_at"`
}

type ChannelSortOptions struct {
	SortBy    string
	SortOrder string
	IDSort    bool
}

var channelSortColumns = map[string]string{
	"id":            "id",
	"name":          "name",
	"priority":      "priority",
	"balance":       "balance",
	"response_time": "response_time",
	"test_time":     "test_time",
}

func NewChannelSortOptions(sortBy string, sortOrder string, idSort bool) ChannelSortOptions {
	normalizedSortBy := strings.ToLower(strings.TrimSpace(sortBy))
	normalizedSortOrder := strings.ToLower(strings.TrimSpace(sortOrder))
	if _, ok := channelSortColumns[normalizedSortBy]; !ok {
		normalizedSortBy = ""
		normalizedSortOrder = ""
	} else if normalizedSortOrder != "asc" {
		normalizedSortOrder = "desc"
	}

	return ChannelSortOptions{
		SortBy:    normalizedSortBy,
		SortOrder: normalizedSortOrder,
		IDSort:    idSort,
	}
}

func (options ChannelSortOptions) Apply(query *gorm.DB) *gorm.DB {
	if columnName, ok := channelSortColumns[options.SortBy]; ok {
		column := clause.Column{Name: columnName}
		if columnName == "priority" {
			// Routing treats a missing priority as zero on every database.
			column = clause.Column{Name: "COALESCE(priority, 0)", Raw: true}
		}
		return query.Order(clause.OrderByColumn{
			Column: column,
			Desc:   options.SortOrder != "asc",
		}).Order(clause.OrderByColumn{Column: clause.Column{Name: "id"}, Desc: true})
	}
	if options.IDSort {
		return query.Order(clause.OrderByColumn{
			Column: clause.Column{Name: "id"},
			Desc:   true,
		})
	}
	return query.Order(clause.OrderByColumn{
		Column: clause.Column{Name: "COALESCE(priority, 0)", Raw: true},
		Desc:   true,
	}).Order(clause.OrderByColumn{Column: clause.Column{Name: "id"}, Desc: true})
}

func resolveChannelSortOptions(idSort bool, sortOptions []ChannelSortOptions) ChannelSortOptions {
	if len(sortOptions) == 0 {
		return NewChannelSortOptions("", "", idSort)
	}
	options := sortOptions[0]
	options.IDSort = options.IDSort || idSort
	return options
}

func NormalizeChannelGroupFilter(group string) string {
	group = strings.TrimSpace(group)
	if group == "" || strings.EqualFold(group, "all") || strings.EqualFold(group, "null") {
		return ""
	}
	return group
}

func channelGroupFilterCondition() string {
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		return `CONCAT(',', ` + commonGroupCol + `, ',') LIKE ? ESCAPE '!'`
	}
	return `(',' || ` + commonGroupCol + ` || ',') LIKE ? ESCAPE '!'`
}

func channelGroupFilterPattern(group string) string {
	group = strings.NewReplacer(
		"!", "!!",
		"%", "!%",
		"_", "!_",
	).Replace(group)
	return "%," + group + ",%"
}

func ApplyChannelGroupFilter(query *gorm.DB, group string) *gorm.DB {
	group = NormalizeChannelGroupFilter(group)
	if group == "" {
		return query
	}
	return query.Where(channelGroupFilterCondition(), channelGroupFilterPattern(group))
}

// Value implements driver.Valuer interface
// 必须返回 string 而非 []byte:PG simple protocol 下 []byte 参数按 bytea
// 编码,写 json 列会触发 SQLSTATE 22P02。
func (c ChannelInfo) Value() (driver.Value, error) {
	b, err := common.Marshal(&c)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// Scan implements sql.Scanner interface
func (c *ChannelInfo) Scan(value any) error {
	// A reused destination must not retain an epoch omitted from the stored row.
	c.AuthorizationEpoch = 0
	return common.Unmarshal(jsonScanBytes(value), c)
}

// ReconcileAuthorizationEpoch runs on the freshly locked channel snapshot.
// Only channel-wide eligibility/transport changes advance it; allocation-level
// edits retain their existing strict ConfigRevision. Capacity and presentation
// fields do not invalidate an otherwise identical upstream credential pin.
func (channel *Channel) ReconcileAuthorizationEpoch(previous *Channel) error {
	if previous == nil || previous.ChannelInfo.AuthorizationEpoch < 0 {
		return ErrChannelKeyEntryRevisionStale
	}
	channel.ChannelInfo.AuthorizationEpoch = previous.ChannelInfo.AuthorizationEpoch
	changed := channel.Type != previous.Type || channel.Status != previous.Status || channel.Models != previous.Models || channel.Group != previous.Group ||
		!reflect.DeepEqual(channel.BaseURL, previous.BaseURL) || !reflect.DeepEqual(channel.ModelMapping, previous.ModelMapping) ||
		!reflect.DeepEqual(channel.ParamOverride, previous.ParamOverride) || !reflect.DeepEqual(channel.HeaderOverride, previous.HeaderOverride) ||
		!reflect.DeepEqual(channel.OpenAIOrganization, previous.OpenAIOrganization) || channel.Other != previous.Other
	for index, documents := range [][2]*string{{previous.Setting, channel.Setting}, {&previous.OtherSettings, &channel.OtherSettings}} {
		values := [2]map[string]common.RawMessage{}
		for side, document := range documents {
			raw := ""
			if document != nil {
				raw = *document
			}
			if strings.TrimSpace(raw) == "" {
				continue
			}
			if common.UnmarshalJsonStr(raw, &values[side]) != nil || values[side] == nil {
				if !reflect.DeepEqual(documents[0], documents[1]) {
					changed = true
				}
				continue
			}
			if index == 0 {
				delete(values[side], "max_concurrent_requests")
				delete(values[side], "homepage_url")
			} else {
				for key := range values[side] {
					if strings.HasPrefix(key, "upstream_model_update_") {
						delete(values[side], key)
					}
				}
			}
			// SetSetting always emits an empty proxy; omitted and empty both
			// select the direct transport. Preserve false/zero/unknown values:
			// pointer-valued policy fields distinguish them from inheritance.
			if index == 0 && string(values[side]["proxy"]) == `""` {
				delete(values[side], "proxy")
			}
			if len(values[side]) == 0 {
				values[side] = nil
			}
		}
		changed = changed || !reflect.DeepEqual(values[0], values[1])
	}
	if !changed {
		return nil
	}
	if previous.ChannelInfo.AuthorizationEpoch == math.MaxInt64 {
		return ErrChannelKeyEntryRevisionStale
	}
	channel.ChannelInfo.AuthorizationEpoch++
	return nil
}

func (channel *Channel) GetKeys() []string {
	if channel.Key == "" {
		return []string{}
	}
	if len(channel.Keys) > 0 {
		return channel.Keys
	}
	trimmed := strings.TrimSpace(channel.Key)
	// If the key starts with '[', try to parse it as a JSON array (e.g., for Vertex AI scenarios)
	if strings.HasPrefix(trimmed, "[") {
		var arr []json.RawMessage
		if err := common.Unmarshal([]byte(trimmed), &arr); err == nil {
			res := make([]string, len(arr))
			for i, v := range arr {
				res[i] = string(v)
			}
			return res
		}
	}
	// Otherwise, fall back to splitting by newline
	keys := strings.Split(strings.Trim(channel.Key, "\n"), "\n")
	return keys
}

func (channel *Channel) GetNextEnabledKey() (string, int, *types.NewAPIError) {
	return channel.GetNextEnabledKeyFor("", 0)
}

// GetNextEnabledKeyFor selects the key that serves one request.
//
// modelName is the requested model; an empty name means no model filter.
// userId > 0 is a forwarded request: keys bound to that user win, and when they
// cannot serve the request only public keys are eligible. userId <= 0 is an
// administrative caller (channel test), where every key stays eligible.
func (channel *Channel) GetNextEnabledKeyFor(modelName string, userId int, excludedEntryIDs ...int64) (string, int, *types.NewAPIError) {
	return channel.GetRoutedKeyFor(modelName, userId, 0, nil, excludedEntryIDs...)
}

// GetRoutedKeyFor rechecks an exact allocation or applies the saved order
// within a constrained channel. Neither path advances the polling cursor.
func (channel *Channel) GetRoutedKeyFor(modelName string, userId int, entryID int64, order []KeyRouteRef, excludedEntryIDs ...int64) (string, int, *types.NewAPIError) {
	var budgetAllowed map[int64]bool
	if ChannelBudgetsEnabled() && userId > 0 {
		var err error
		budgetAllowed, err = ChannelBudgetAllows(context.Background(), channel.Id, channel.KeyEntryIDs)
		if err != nil {
			return "", 0, types.NewError(errors.New("channel budget is unavailable, retry the request"), types.ErrorCodeUpdateDataError)
		}
	}
	entryEligible := func(index int) bool {
		id := channel.ChannelKeyEntryID(index)
		if entryID > 0 && id != entryID || slices.Contains(excludedEntryIDs, id) {
			return false
		}
		return budgetAllowed == nil || id > 0 && budgetAllowed[id]
	}
	// If not in multi-key mode, return the original key string directly. A
	// single credential recorded as unable to serve the model is refused here
	// too, so a pin or queued candidate recheck that skipped selection cannot
	// forward a known-unavailable combination. An expired record offers this
	// request as the single probe of the combination.
	if !channel.ChannelInfo.IsMultiKey {
		if !entryEligible(0) || !channel.KeyServesModel(0, modelName) {
			return "", 0, types.NewError(errors.New("no enabled key serves this request"), types.ErrorCodeChannelKeyScopeUnsatisfied)
		}
		if len(channel.ChannelInfo.ModelUnavailable) > 0 {
			if upstreamModel, ok := channel.RoutingUpstreamModelNameForKey(0, modelName); ok {
				now := common.GetTimestamp()
				unavailable, probe := channel.keyModelUnavailabilityProbe(0, upstreamModel, now)
				if unavailable {
					return "", 0, types.NewError(errors.New("no enabled key serves this request"), types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithStatusCode(http.StatusServiceUnavailable))
				}
				if probe != nil {
					if !claimChannelModelUnavailabilityProbe(channel.Id, probe, now) {
						return "", 0, types.NewError(errors.New("no enabled key serves this request"), types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithStatusCode(http.StatusServiceUnavailable))
					}
					SetProbedChannelModelUnavailability(channel.Id, probe.KeyFingerprint, probe.UpstreamModel)
				}
			}
		}
		return channel.Key, 0, nil
	}

	// Obtain all keys (split by \n)
	keys := channel.GetKeys()
	if len(keys) == 0 {
		// No keys available, return error, should disable the channel
		return "", 0, types.NewError(errors.New("no keys available"), types.ErrorCodeChannelNoAvailableKey)
	}

	lock := GetChannelPollingLock(channel.Id)
	lock.Lock()
	defer lock.Unlock()

	statusList := channel.ChannelInfo.MultiKeyStatusList
	// helper to get key status, default to enabled when missing
	getStatus := func(idx int) int {
		if statusList == nil {
			return common.ChannelStatusEnabled
		}
		if status, ok := statusList[idx]; ok {
			return status
		}
		return common.ChannelStatusEnabled
	}

	// Collect the enabled keys that may serve this request. Without any key
	// scope or user binding this is exactly the previous set of enabled keys.
	// A key recorded as unable to serve the model upstream is skipped while its
	// record is fresh, so a retry uses another key of the same channel instead
	// of repeating the refusal. Once that record expired, the first key that
	// slips into pending is offered as the single probe of its combination.
	enabledIdx := make([]int, 0, len(keys))
	candidates := make([]int, 0, len(keys))
	boundIdx := make([]int, 0, len(keys))
	type expiredProbe struct {
		index int
		entry ChannelModelUnavailability
	}
	pending := make([]expiredProbe, 0, 1)
	now := common.GetTimestamp()
	for i := range keys {
		if getStatus(i) != common.ChannelStatusEnabled {
			continue
		}
		enabledIdx = append(enabledIdx, i)
		if !entryEligible(i) || !channel.KeyServesModel(i, modelName) {
			continue
		}
		if len(channel.ChannelInfo.ModelUnavailable) > 0 {
			upstreamModel, _ := channel.RoutingUpstreamModelNameForKey(i, modelName)
			unavailable, probe := channel.keyModelUnavailabilityProbe(i, upstreamModel, now)
			if unavailable {
				continue
			}
			if probe != nil {
				pending = append(pending, expiredProbe{index: i, entry: *probe})
				continue
			}
		}
		owner := channel.ChannelInfo.MultiKeyUsers[i]
		if userId > 0 && owner != 0 && owner != userId {
			// A key bound to another user is never used for this request.
			continue
		}
		if userId > 0 && owner == userId {
			boundIdx = append(boundIdx, i)
		}
		candidates = append(candidates, i)
	}
	// If no specific status list or none enabled, return an explicit error so caller can
	// properly handle a channel with no available keys (e.g. mark channel disabled).
	// Returning the first key here caused requests to keep using an already-disabled key.
	if len(enabledIdx) == 0 {
		return "", 0, types.NewError(errors.New("no enabled keys"), types.ErrorCodeChannelNoAvailableKey)
	}
	// Enabled keys exist but none may serve this request. The channel itself is
	// healthy, so this error is retryable elsewhere and must not disable it.
	if len(candidates) == 0 && len(pending) > 0 {
		// No healthy key serves the model. The oldest expired record offers its
		// credential as the one probe of this combination.
		probe := pending[0]
		for _, candidate := range pending[1:] {
			if candidate.entry.ObservedAt < probe.entry.ObservedAt {
				probe = candidate
			}
		}
		if claimChannelModelUnavailabilityProbe(channel.Id, &probe.entry, now) {
			SetProbedChannelModelUnavailability(channel.Id, probe.entry.KeyFingerprint, probe.entry.UpstreamModel)
			return keys[probe.index], probe.index, nil
		}
	}
	if len(candidates) == 0 {
		return "", 0, types.NewError(errors.New("no enabled key serves this request"), types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithStatusCode(http.StatusServiceUnavailable))
	}
	if len(boundIdx) > 0 {
		// A key bound to the requesting user is exclusive to that user, so it is
		// preferred over the public keys of the same channel.
		candidates = boundIdx
	}

	if entryID > 0 {
		idx := candidates[0]
		return keys[idx], idx, nil
	}
	if len(order) > 0 {
		eligible := make(map[int64]int, len(candidates))
		for _, idx := range candidates {
			eligible[channel.ChannelKeyEntryID(idx)] = idx
		}
		for _, ref := range order {
			if idx, ok := eligible[ref.EntryID]; ok && ref.ChannelID == channel.Id {
				return keys[idx], idx, nil
			}
		}
	}
	switch channel.ChannelInfo.MultiKeyMode {
	case constant.MultiKeyModeRandom:
		// Randomly pick one eligible key
		selectedIdx := candidates[rand.Intn(len(candidates))]
		return keys[selectedIdx], selectedIdx, nil
	case constant.MultiKeyModePolling:
		// Use channel-specific lock to ensure thread-safe polling

		channelInfo, err := CacheGetChannelInfo(channel.Id)
		if err != nil {
			return "", 0, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		}
		defer func() {
			if common.DebugEnabled {
				logger.LogDebug(nil, "channel %d polling index: %d", channel.Id, channel.ChannelInfo.MultiKeyPollingIndex)
			}
			if !common.MemoryCacheEnabled {
				_ = channel.SaveChannelInfo()
			} else {
				// CacheUpdateChannel(channel)
			}
		}()
		// Start from the saved polling index and look for the next enabled key
		eligible := make(map[int]struct{}, len(candidates))
		for _, idx := range candidates {
			eligible[idx] = struct{}{}
		}
		start := channelInfo.MultiKeyPollingIndex
		if start < 0 || start >= len(keys) {
			start = 0
		}
		for i := range keys {
			idx := (start + i) % len(keys)
			if _, ok := eligible[idx]; ok {
				// update polling index for next call (point to the next position)
				channel.ChannelInfo.MultiKeyPollingIndex = (idx + 1) % len(keys)
				return keys[idx], idx, nil
			}
		}
		// Fallback – should not happen, but return the first eligible key
		return keys[candidates[0]], candidates[0], nil
	default:
		// Unknown mode, default to the first eligible key
		return keys[candidates[0]], candidates[0], nil
	}
}

// KeyServesModel reports whether the key at idx may serve modelName. A nonempty
// saved list is always an allowlist, including legacy entries marked all.
// Scopes may name the request alias or the channel's exact upstream target.
func (channel *Channel) KeyServesModel(idx int, modelName string) bool {
	if _, err := channel.KeyModelMappingMode(idx); err != nil {
		return false
	}
	if modelName != "" {
		if _, ok := channel.RoutingUpstreamModelNameForKey(idx, modelName); !ok {
			return false
		}
	}
	if modelName == "" {
		return true
	}
	scope := channel.ChannelInfo.MultiKeyModels[idx]
	mode := channel.ChannelInfo.MultiKeyScopeModes[idx]
	if mode != "" && mode != "all" && mode != "allowlist" {
		return false
	}
	if len(scope) > 0 || mode == "allowlist" {
		return channel.keyScopeServesModel(idx, scope, modelName)
	}
	return true
}

// keyScopeServesModel matches an allocation's upstream capability without
// changing the request namespace used by channel, token or group authorization.
// Direct aliases remain supported; only the final mapped target is a fallback.
func (channel *Channel) keyScopeServesModel(index int, scope []string, modelName string) bool {
	if len(scope) == 0 {
		return false
	}
	if slices.Contains(scope, modelName) {
		return true
	}
	upstreamModel, ok := channel.RoutingUpstreamModelNameForKey(index, modelName)
	return ok && upstreamModel != modelName && slices.Contains(scope, upstreamModel)
}

// Evidence values of a stored model-unavailability observation. They are fixed
// codes, never upstream text.
const (
	ChannelModelUnavailableEvidenceCode    = "error_code"
	ChannelModelUnavailableEvidenceMessage = "error_message"

	// A channel keeps the newest observations; older ones are dropped so the
	// channel_info column stays bounded.
	channelModelUnavailableLimit          = 64
	channelModelUnavailableMaxModelLength = 128
)

// ChannelKeyFingerprint identifies a credential without storing it: a one-way
// hash prefix that survives key reordering and is never the key itself.
func ChannelKeyFingerprint(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16])
}

// RoutingUpstreamModelName resolves the model a request for modelName is sent
// upstream as, following the channel's model mapping the same way the relay
// does (relay/helper.ModelMappedHelper): chained hops, the base name of a
// reasoning suffix at any hop, and a stop at a self-map. ok is false for an
// unreadable mapping or a cycle, where no observation applies. The hop walk
// reuses followChannelModelMapping, so the model package keeps one resolver.
func (channel *Channel) RoutingUpstreamModelName(modelName string) (string, bool) {
	if modelName == "" {
		return "", false
	}
	raw := strings.TrimSpace(channel.GetModelMapping())
	if raw == "" || raw == "{}" {
		return modelName, true
	}
	mapping := make(map[string]string)
	if err := common.UnmarshalJsonStr(raw, &mapping); err != nil {
		return "", false
	}
	// The relay also resolves a reasoning-suffixed name through its base name
	// at any hop; pre-filling those entries keeps both resolvers in step.
	candidates := make([]string, 0, len(mapping)+1)
	candidates = append(candidates, modelName)
	for _, target := range mapping {
		candidates = append(candidates, target)
	}
	for _, candidate := range candidates {
		if mapping[candidate] == "" {
			mapping[candidate] = mapping[hostreasoning.BaseModelName(candidate)]
		}
	}
	upstream, cycle := followChannelModelMapping(mapping, modelName)
	if cycle || upstream == "" {
		return "", false
	}
	return upstream, true
}

// KeyModelMappingMode reads the authoritative projection, deriving missing
// legacy modes without rewriting the allocation.
func (channel *Channel) KeyModelMappingMode(index int) (string, error) {
	return NormalizeKeyModelMappingMode(channel.ChannelInfo.MultiKeyModelMappingModes[index], channel.ChannelInfo.MultiKeyModelMappings[index])
}

// GetModelMappingForKey is the shared effective-map resolver for routing,
// visibility, previews and dispatch. Replacement never parses inherited edges.
func (channel *Channel) GetModelMappingForKey(index int) (string, error) {
	mode, err := channel.KeyModelMappingMode(index)
	if err != nil {
		return "", err
	}
	if mode == KeyModelMappingInherit {
		return channel.GetModelMapping(), nil
	}
	override, err := normalizeKeyModelMapping(channel.ChannelInfo.MultiKeyModelMappings[index])
	if err != nil {
		return "", err
	}
	if mode == KeyModelMappingReplace {
		return override, nil
	}
	mapping := map[string]string{}
	if inherited := strings.TrimSpace(channel.GetModelMapping()); inherited != "" {
		if common.UnmarshalJsonStr(inherited, &mapping) != nil || mapping == nil {
			return "", errors.New("Invalid key model mapping")
		}
	}
	if override != "" {
		var keyMapping map[string]string
		if common.UnmarshalJsonStr(override, &keyMapping) != nil || keyMapping == nil {
			return "", errors.New("Invalid key model mapping")
		}
		maps.Copy(mapping, keyMapping)
	}
	encoded, err := common.Marshal(mapping)
	return string(encoded), err
}

// RoutingUpstreamModelNameForKey shares the relay-compatible chain resolver,
// but applies the selected Key's exact-source overrides first.
func (channel *Channel) RoutingUpstreamModelNameForKey(index int, modelName string) (string, bool) {
	mapping, err := channel.GetModelMappingForKey(index)
	if err != nil {
		return "", false
	}
	candidate := *channel
	candidate.ModelMapping = &mapping
	return candidate.RoutingUpstreamModelName(modelName)
}

// keyEnabled reports whether the key at idx is enabled. A single-key channel
// carries the channel status instead of a per-key status.
func (channel *Channel) keyEnabled(idx int) bool {
	if !channel.ChannelInfo.IsMultiKey {
		return idx == 0
	}
	status, ok := channel.ChannelInfo.MultiKeyStatusList[idx]
	return !ok || status == common.ChannelStatusEnabled
}

// keyModelUnavailable reports whether the credential at idx is recorded as
// unable to serve upstreamModel. The fingerprint, not the stored index,
// identifies the credential, so reordering keys never inherits an observation.
func (channel *Channel) keyModelUnavailable(idx int, upstreamModel string) bool {
	if upstreamModel == "" {
		return false
	}
	keys := channel.GetKeys()
	if idx < 0 || idx >= len(keys) {
		return false
	}
	fingerprint := ChannelKeyFingerprint(keys[idx])
	if fingerprint == "" {
		return false
	}
	return slices.ContainsFunc(channel.ChannelInfo.ModelUnavailable, func(entry ChannelModelUnavailability) bool {
		return entry.UpstreamModel == upstreamModel && entry.KeyFingerprint == fingerprint
	})
}

// ChannelModelUnavailableProbeIntervalSeconds bounds how long a recorded
// upstream model refusal keeps a credential out of routing. After it, one real
// request may probe the combination again: a success clears the record and a
// new refusal restarts the interval. Without it, a provider that refused a
// model once would block that combination until an administrator restored it by
// hand.
const ChannelModelUnavailableProbeIntervalSeconds int64 = 30 * 60

// channelModelUnavailableFresh reports whether the record is still inside its
// interval. A record without a usable timestamp counts as fresh: an unknown age
// never widens routing.
func channelModelUnavailableFresh(entry ChannelModelUnavailability, now int64) bool {
	if entry.ObservedAt <= 0 {
		return true
	}
	return now-entry.ObservedAt < ChannelModelUnavailableProbeIntervalSeconds
}

// keyModelUnavailabilityProbe decides how routing treats one recorded refusal
// of the credential at idx: skip it while fresh, offer it as the single expired
// probe otherwise. It reports the (possibly expired) entry it decided on so the
// attempt can be told apart from an ordinary request.
func (channel *Channel) keyModelUnavailabilityProbe(idx int, upstreamModel string, now int64) (unavailable bool, probe *ChannelModelUnavailability) {
	if upstreamModel == "" {
		return false, nil
	}
	keys := channel.GetKeys()
	if idx < 0 || idx >= len(keys) {
		return false, nil
	}
	fingerprint := ChannelKeyFingerprint(keys[idx])
	if fingerprint == "" {
		return false, nil
	}
	for entryIndex := range channel.ChannelInfo.ModelUnavailable {
		entry := &channel.ChannelInfo.ModelUnavailable[entryIndex]
		if entry.UpstreamModel != upstreamModel || entry.KeyFingerprint != fingerprint {
			continue
		}
		if channelModelUnavailableFresh(*entry, now) {
			return true, nil
		}
		return false, entry
	}
	return false, nil
}

// channelModelUnavailabilityProbeTTL bounds a probe slot while its request is
// in flight. A probe that crashes or never reports back therefore frees the
// slot instead of blocking the combination until its record expires again.
const channelModelUnavailabilityProbeTTL = 2 * time.Minute

// channelModelUnavailabilityProbes remembers which combinations an expired
// record offered as the single in-flight probe. The key combines the channel,
// the key fingerprint and the upstream model. One node serves one probe
// locally; with Redis the slot is claimed across nodes with SET NX and a short
// TTL, never with a database row lock on the channel or option tables.
var channelModelUnavailabilityProbes sync.Map

func channelModelUnavailabilityProbeRedisKey(channelID int, fingerprint, upstreamModel string) string {
	sum := sha256.Sum256([]byte(upstreamModel))
	return "channel:model_unavailable_probe:" + strconv.Itoa(channelID) + ":" + fingerprint + ":" + hex.EncodeToString(sum[:8])
}

// claimChannelModelUnavailabilityProbe reports whether this request may be the
// one real attempt of an expired combination. With Redis the claim is atomic
// across nodes; without it the process itself is the only runtime.
func claimChannelModelUnavailabilityProbe(channelID int, entry *ChannelModelUnavailability, now int64) bool {
	if entry == nil || entry.UpstreamModel == "" || entry.KeyFingerprint == "" {
		return false
	}
	key := channelModelUnavailabilityProbeRedisKey(channelID, entry.KeyFingerprint, entry.UpstreamModel)
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		owner := strconv.FormatInt(now, 10) + ":" + common.GetRandomString(8)
		acquired, err := common.RDB.SetNX(ctx, key, owner, channelModelUnavailabilityProbeTTL).Result()
		if err == nil {
			return acquired
		}
		// A Redis failure must not widen routing: fall back to the process slot.
	}
	if _, loaded := channelModelUnavailabilityProbes.LoadOrStore(key, now); loaded {
		return false
	}
	return true
}

// SetProbedChannelModelUnavailability records that the current attempt is the
// expired probe of one credential and upstream model, so the caller can clear
// the record on success.
func SetProbedChannelModelUnavailability(channelID int, fingerprint, upstreamModel string) {
	if channelID <= 0 || fingerprint == "" || upstreamModel == "" {
		return
	}
	probedChannelModelUnavailability.Store(channelModelUnavailabilityProbeRedisKey(channelID, fingerprint, upstreamModel), struct{}{})
}

// ProbedChannelModelUnavailability reports whether the current attempt was
// offered as the expired probe of one credential and upstream model.
func ProbedChannelModelUnavailability(channelID int, fingerprint, upstreamModel string) bool {
	if channelID <= 0 || fingerprint == "" || upstreamModel == "" {
		return false
	}
	_, ok := probedChannelModelUnavailability.Load(channelModelUnavailabilityProbeRedisKey(channelID, fingerprint, upstreamModel))
	return ok
}

// ForgetChannelModelUnavailabilityProbe releases the single-probe slot once the
// attempt has finished, so a failure that wrote no new record can be probed
// again instead of waiting for the TTL.
func ForgetChannelModelUnavailabilityProbe(channelID int, fingerprint, upstreamModel string) error {
	key := channelModelUnavailabilityProbeRedisKey(channelID, fingerprint, upstreamModel)
	probedChannelModelUnavailability.Delete(key)
	channelModelUnavailabilityProbes.Delete(key)
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := common.RDB.Del(ctx, key).Err(); err != nil {
			return err
		}
	}
	return nil
}

var probedChannelModelUnavailability sync.Map

// ModelUnavailableForServingKeys reports whether every enabled key that may
// serve modelName is recorded as unable to serve the model upstream. Other
// models, other keys and the configured model list stay untouched.
// An omitted user ID includes every credential (administrative inspection).
// Zero selects public credentials; a positive ID also permits that user's keys.
func (channel *Channel) ModelUnavailableForServingKeys(modelName string, userIDs ...int) bool {
	if len(channel.ChannelInfo.ModelUnavailable) == 0 || modelName == "" {
		return false
	}
	keys := channel.GetKeys()
	serving := 0
	for i := range keys {
		if !channel.keyEnabled(i) || !channel.KeyServesModel(i, modelName) {
			continue
		}
		if len(userIDs) > 0 && channel.ChannelInfo.IsMultiKey {
			owner := channel.ChannelInfo.MultiKeyUsers[i]
			if owner != 0 && owner != userIDs[0] {
				continue
			}
		}
		serving++
		upstreamModel, ok := channel.RoutingUpstreamModelNameForKey(i, modelName)
		if !ok || !channel.keyModelUnavailable(i, upstreamModel) {
			return false
		}
	}
	return serving > 0
}

// channelServesConfiguredModel reports whether the channel still lists the
// requested model, so an observation of a removed model is not recorded.
func channelServesConfiguredModel(channel *Channel, modelName string) bool {
	models := channel.GetModels()
	if slices.Contains(models, modelName) {
		return true
	}
	normalized := ratio_setting.RoutingMatchModelName(modelName)
	return normalized != "" && normalized != modelName && slices.Contains(models, normalized)
}

// RecordChannelModelUnavailability persists that one credential of the channel
// cannot serve the model a request for originModel reaches upstream. It records
// nothing when the stored configuration no longer matches the attempt: a
// replaced or disabled key, a changed mapping, a disabled channel, a model the
// channel no longer serves, or a mapping that now resolves a different model
// than the attempt sent. attemptMapping is the raw model mapping the failed
// attempt used and attemptedUpstreamModel the model that attempt sent. A supplied
// allocation identifies the selected stable row and its configuration revision;
// credential-only legacy callers must match exactly one current allocation.
// Reports whether it wrote.
func RecordChannelModelUnavailability(channelID int, originModel, key, attemptMapping, attemptedUpstreamModel string, statusCode int, evidence string, selected ...ChannelAllocation) (bool, error) {
	fingerprint := ChannelKeyFingerprint(key)
	if channelID <= 0 || originModel == "" || fingerprint == "" || len(selected) > 1 {
		return false, nil
	}
	var allocation ChannelAllocation
	if len(selected) == 1 {
		allocation = selected[0]
		if allocation.ChannelID != channelID || allocation.EntryID <= 0 || allocation.Revision <= 0 {
			return false, nil
		}
	}
	pollingLock := GetChannelPollingLock(channelID)
	pollingLock.Lock()
	defer pollingLock.Unlock()
	written := false
	_, err := UpdateChannelLocked(channelID, func(channel *Channel) error {
		written = false
		if channel.Status != common.ChannelStatusEnabled {
			return nil
		}
		if !channelServesConfiguredModel(channel, originModel) {
			return nil
		}
		keys := channel.GetKeys()
		index := -1
		if len(selected) == 1 {
			index = slices.Index(channel.KeyEntryIDs, allocation.EntryID)
			if index < 0 || index >= len(keys) || index >= len(channel.KeyEntryRevisions) ||
				channel.KeyEntryRevisions[index] != allocation.Revision || ChannelKeyFingerprint(keys[index]) != fingerprint {
				return nil
			}
			// A channel-wide transport/eligibility change (for example a BaseURL
			// edit) advances the epoch but leaves the entry revision intact. A late
			// observation from the old transport must not be attributed to the new
			// one, so the caller's epoch has to still be the current epoch. Compare
			// strictly: newly inserted channels (and rows predating the field) start
			// at 0, so the first edit moves 0 to 1 and must still reject the old
			// attempt. Negative values are not a valid recorded epoch.
			if allocation.AuthorizationEpoch < 0 || channel.ChannelInfo.AuthorizationEpoch != allocation.AuthorizationEpoch {
				return nil
			}
		} else {
			for i, candidate := range keys {
				if ChannelKeyFingerprint(candidate) != fingerprint {
					continue
				}
				if index >= 0 {
					return nil // identical credential text cannot identify an allocation
				}
				index = i
			}
		}
		if index < 0 || !channel.keyEnabled(index) || !channel.KeyServesModel(index, originModel) {
			return nil
		}
		mapping, err := channel.GetModelMappingForKey(index)
		if err != nil || mapping != attemptMapping {
			return nil
		}
		upstreamModel, ok := channel.RoutingUpstreamModelNameForKey(index, originModel)
		if !ok || upstreamModel == "" || len(upstreamModel) > channelModelUnavailableMaxModelLength ||
			attemptedUpstreamModel != "" && upstreamModel != attemptedUpstreamModel {
			return nil
		}
		channel.ChannelInfo.ModelUnavailable = appendChannelModelUnavailability(channel.ChannelInfo.ModelUnavailable, ChannelModelUnavailability{
			UpstreamModel:  upstreamModel,
			KeyFingerprint: fingerprint,
			KeyIndex:       index,
			StatusCode:     statusCode,
			Evidence:       evidence,
			ObservedAt:     common.GetTimestamp(),
		})
		written = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if written {
		return true, CacheRefreshChannelModelUnavailability(channelID)
	}
	return false, nil
}

// appendChannelModelUnavailability refreshes the observation of the same
// credential and model and keeps the stored list bounded.
func appendChannelModelUnavailability(entries []ChannelModelUnavailability, entry ChannelModelUnavailability) []ChannelModelUnavailability {
	entries = slices.DeleteFunc(slices.Clone(entries), func(existing ChannelModelUnavailability) bool {
		return existing.UpstreamModel == entry.UpstreamModel && existing.KeyFingerprint == entry.KeyFingerprint
	})
	entries = append(entries, entry)
	if len(entries) > channelModelUnavailableLimit {
		entries = entries[len(entries)-channelModelUnavailableLimit:]
	}
	return entries
}

// RestoreChannelModelUnavailability clears stored observations so the next
// request probes the combination again. An empty upstreamModel clears every
// model and an empty keyFingerprint clears every credential of the selected
// models. The fingerprint identifies the credential, so a reordered key list
// never restores the wrong entry.
func RestoreChannelModelUnavailability(channelID int, upstreamModel, keyFingerprint string) (bool, error) {
	if channelID <= 0 {
		return false, nil
	}
	pollingLock := GetChannelPollingLock(channelID)
	pollingLock.Lock()
	defer pollingLock.Unlock()
	written := false
	_, err := UpdateChannelLocked(channelID, func(channel *Channel) error {
		written = false
		entries := channel.ChannelInfo.ModelUnavailable
		if len(entries) == 0 {
			return nil
		}
		kept := slices.DeleteFunc(slices.Clone(entries), func(entry ChannelModelUnavailability) bool {
			if upstreamModel != "" && entry.UpstreamModel != upstreamModel {
				return false
			}
			return keyFingerprint == "" || entry.KeyFingerprint == keyFingerprint
		})
		if len(kept) == len(entries) {
			return nil
		}
		if len(kept) == 0 {
			kept = nil
		}
		channel.ChannelInfo.ModelUnavailable = kept
		written = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if written {
		return true, CacheRefreshChannelModelUnavailability(channelID)
	}
	return false, nil
}

// ClearChannelModelUnavailability removes the record of one credential and
// upstream model after a real request proved the combination works. It writes
// only that pair: other models and other credentials keep their records.
func ClearChannelModelUnavailability(channelID int, keyFingerprint, upstreamModel string) (bool, error) {
	if channelID <= 0 || keyFingerprint == "" || upstreamModel == "" {
		return false, nil
	}
	return RestoreChannelModelUnavailability(channelID, upstreamModel, keyFingerprint)
}

// modelsServedByKeys returns the subset of models that at least one of the
// given keys may serve. A model with no serving key is dropped, so an all-bound
// channel contributes nothing to the group it no longer serves.
func (channel *Channel) modelsServedByKeys(keyIndexes []int, models []string) []string {
	if len(keyIndexes) == 0 {
		return nil
	}
	served := make([]string, 0, len(models))
	for _, model := range models {
		for _, idx := range keyIndexes {
			if channel.KeyServesModel(idx, model) {
				served = append(served, model)
				break
			}
		}
	}
	return served
}

// PublicModels returns the models the channel's unbound keys serve, always
// intersected with the channel's own model list. Key enable status is ignored
// because abilities do not change while a key is temporarily disabled.
func (channel *Channel) PublicModels() []string {
	models := channel.GetModels()
	if !channel.ChannelInfo.IsMultiKey {
		return channel.modelsServedByKeys([]int{0}, models)
	}
	keys := channel.GetKeys()
	public := make([]int, 0, len(keys))
	for i := range keys {
		if channel.ChannelInfo.MultiKeyUsers[i] == 0 {
			public = append(public, i)
		}
	}
	return channel.modelsServedByKeys(public, models)
}

// UserBoundModels returns the models served by the keys bound to userId that are
// enabled, intersected with the channel's own model list. It returns nil when
// the user has no bound key on this channel.
func (channel *Channel) UserBoundModels(userId int) []string {
	if !channel.ChannelInfo.IsMultiKey || userId <= 0 {
		return nil
	}
	keys := channel.GetKeys()
	var allowed map[int64]bool
	if ChannelBudgetsEnabled() {
		var err error
		allowed, err = ChannelBudgetAllows(context.Background(), channel.Id, channel.KeyEntryIDs)
		if err != nil {
			return nil
		}
	}
	statusList := channel.ChannelInfo.MultiKeyStatusList
	bound := make([]int, 0, len(keys))
	for i := range keys {
		if allowed != nil && !allowed[channel.ChannelKeyEntryID(i)] {
			continue
		}
		if channel.ChannelInfo.MultiKeyUsers[i] != userId {
			continue
		}
		if status, ok := statusList[i]; ok && status != common.ChannelStatusEnabled {
			continue
		}
		bound = append(bound, i)
	}
	var models []string
	for _, modelName := range channel.GetModels() {
		for _, index := range bound {
			upstreamModel, _ := channel.RoutingUpstreamModelNameForKey(index, modelName)
			if channel.KeyServesModel(index, modelName) && !channel.keyModelUnavailable(index, upstreamModel) {
				models = append(models, modelName)
				break
			}
		}
	}
	return models
}

func (channel *Channel) SaveChannelInfo() error {
	// The polling caller already holds the per-channel polling lock. Merge only
	// its cursor; the request snapshot may predate a model observation or key edit.
	_, err := UpdateChannelLocked(channel.Id, func(stored *Channel) error {
		if stored.Key == channel.Key {
			stored.ChannelInfo.MultiKeyPollingIndex = channel.ChannelInfo.MultiKeyPollingIndex
		}
		return nil
	})
	return err
}

func (channel *Channel) GetModels() []string {
	if channel.Models == "" {
		return []string{}
	}
	return strings.Split(strings.Trim(channel.Models, ","), ",")
}

func (channel *Channel) GetGroups() []string {
	if channel.Group == "" {
		return []string{}
	}
	groups := strings.Split(strings.Trim(channel.Group, ","), ",")
	for i, group := range groups {
		groups[i] = strings.TrimSpace(group)
	}
	return groups
}

func (channel *Channel) GetOtherInfo() map[string]any {
	otherInfo := make(map[string]any)
	if channel.OtherInfo != "" {
		err := common.Unmarshal([]byte(channel.OtherInfo), &otherInfo)
		if err != nil {
			common.SysLog(common.LogText("failed to unmarshal other info: channel_id=%d, tag=%s, name=%s, error=%v", channel.Id, channel.GetTag(), channel.Name, err))
		}
	}
	return otherInfo
}

func (channel *Channel) SetOtherInfo(otherInfo map[string]any) {
	otherInfoBytes, err := json.Marshal(otherInfo)
	if err != nil {
		common.SysLog(common.LogText("failed to marshal other info: channel_id=%d, tag=%s, name=%s, error=%v", channel.Id, channel.GetTag(), channel.Name, err))
		return
	}
	channel.OtherInfo = string(otherInfoBytes)
}

func (channel *Channel) GetTag() string {
	if channel.Tag == nil {
		return ""
	}
	return *channel.Tag
}

func (channel *Channel) SetTag(tag string) {
	channel.Tag = &tag
}

func (channel *Channel) GetAutoBan() bool {
	if channel.AutoBan == nil {
		return false
	}
	return *channel.AutoBan == 1
}

// ErrChannelOtherInfoBusy reports a channel whose other_info other writers
// kept changing through every attempt of UpdateChannelOtherInfo.
var ErrChannelOtherInfoBusy = errors.New("channel other_info kept changing during the update")

const channelOtherInfoAttempts = 5

// UpdateChannelOtherInfo runs update on the stored channel and writes the
// other_info it leaves, with the columns update returns, only while the
// stored other_info is still the one read. When another writer, on any node,
// changed it in between, the channel is read again and update runs on that,
// so neither change is lost: update may run more than once and must not wait
// on the network. It returns nil to write nothing, and written reports a
// write. Only the returned columns and other_info are written, so a stale
// read never puts back the key, counters or settings. On SQLite, which serves
// one node, the channel's key lock also keeps the locked updates of this
// process out.
func UpdateChannelOtherInfo(channelID int, update func(channel *Channel) (map[string]any, error)) (written bool, err error) {
	var allocationMarker Channel
	if err := DB.Select("id", "channel_info").First(&allocationMarker, channelID).Error; err != nil {
		return false, err
	}
	if allocationMarker.ChannelInfo.KeyEntryRevision > 0 {
		return UpdateChannelOtherInfoLocked(context.Background(), channelID, update)
	}
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		lock := sqliteChannelKeyLock(channelID)
		lock.Lock()
		defer lock.Unlock()
	}
	for range channelOtherInfoAttempts {
		var channel Channel
		if err := DB.First(&channel, "id = ?", channelID).Error; err != nil {
			return false, err
		}
		read := channel.OtherInfo
		updates, err := update(&channel)
		if err != nil || updates == nil {
			return false, err
		}
		updates["other_info"] = channel.OtherInfo
		query := DB.Model(&Channel{}).Where("id = ?", channelID)
		if read == "" {
			query = query.Where("(other_info IS NULL OR other_info = ?)", "")
		} else {
			query = query.Where("other_info = ?", read)
		}
		result := query.Updates(updates)
		if result.Error != nil {
			return false, result.Error
		}
		if result.RowsAffected > 0 {
			return true, nil
		}
		// MySQL counts changed rows only: when other_info is still the one
		// read, the row matched and already held every value written.
		if common.UsingMainDatabase(common.DatabaseTypeMySQL) && channel.OtherInfo == read {
			var stored Channel
			if err := DB.Select("other_info").First(&stored, "id = ?", channelID).Error; err != nil {
				return false, err
			}
			if stored.OtherInfo == read {
				return true, nil
			}
		}
	}
	return false, ErrChannelOtherInfoBusy
}

// UpdateChannelOtherInfoLocked validates and applies a completed management
// result against one current, locked row. The callback must not perform network
// I/O. Unlike the other_info CAS, the row lock also protects key and policy
// comparisons from concurrent configuration edits.
func UpdateChannelOtherInfoLocked(ctx context.Context, channelID int, update func(channel *Channel) (map[string]any, error)) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		lock := sqliteChannelKeyLock(channelID)
		lock.Lock()
		defer lock.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	written := false
	db := DB.WithContext(ctx).Session(&gorm.Session{Logger: gormlogger.Discard})
	err := db.Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			// A custom SQLite DSN may use deferred transactions. Take its writer
			// lock before reading, as credential rotation does.
			if err := tx.Model(&Channel{}).Where("1 = 0").UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
				return err
			}
		}
		var channel Channel
		if err := lockForUpdate(tx).First(&channel, "id = ?", channelID).Error; err != nil {
			return err
		}
		previous := channel
		beforeInfo, err := common.Marshal(channel.ChannelInfo)
		if err != nil {
			return err
		}
		updates, err := update(&channel)
		if err != nil || updates == nil {
			return err
		}
		if err := channel.ReconcileAuthorizationEpoch(&previous); err != nil {
			return err
		}
		if channel.ChannelInfo.AuthorizationEpoch != previous.ChannelInfo.AuthorizationEpoch {
			updates["channel_info"] = channel.ChannelInfo
		}
		if channel.ChannelInfo.KeyEntryRevision > 0 && channelKeyProjectionChanged(beforeInfo, channel.ChannelInfo) {
			entries, err := loadActiveChannelKeyEntries(tx, channelID)
			if err != nil {
				return err
			}
			syncKeyEntryAttributesFromProjection(entries, &channel)
			if err := persistKeyEntries(tx, &channel, entries, nil); err != nil {
				return err
			}
			updates["channel_info"] = channel.ChannelInfo
		}
		updates["other_info"] = channel.OtherInfo
		if err := tx.Model(&Channel{}).Where("id = ?", channelID).Updates(updates).Error; err != nil {
			return err
		}
		// A catalog write that drops a model prunes that exact pair in this same
		// transaction, judged against the catalog read under the row lock. Without
		// it, removing and re-adding a model (for example an upstream sync that
		// removes, then restores, the same catalog) would revive the old
		// measurement, its run fence and any mismatch verdict built on it.
		if nextModels, ok := updates["models"].(string); ok {
			removed := removedChannelModels(channel.Models, nextModels)
			if err := DeleteChannelModelFingerprintModelsTx(tx, channelID, removed); err != nil {
				return err
			}
		}
		written = true
		return nil
	})
	return written && err == nil, err
}

func GetAllChannels(startIdx int, num int, selectAll bool, idSort bool, sortOptions ...ChannelSortOptions) ([]*Channel, error) {
	var channels []*Channel
	var err error
	order := resolveChannelSortOptions(idSort, sortOptions)
	ctx := WithBatchedChannelKeyEntries(context.Background())
	if selectAll {
		err = order.Apply(DB.WithContext(ctx)).Find(&channels).Error
	} else {
		err = order.Apply(DB.WithContext(ctx)).Limit(num).Offset(startIdx).Omit("key").Find(&channels).Error
	}
	if err != nil {
		return nil, err
	}
	if err := ProjectChannelKeyEntries(DB, ctx, channels, !selectAll); err != nil {
		return nil, err
	}
	return channels, nil
}

// ApplyChannelListStatusFilter applies management visibility before counts and
// pagination. Only Hidden includes hidden channels, regardless of enabled state.
// All (including the retired NotHidden sentinel) keeps legacy NULL rows visible.
// Relay and other internal unfiltered readers must not use this list filter.
func ApplyChannelListStatusFilter(query *gorm.DB, statusFilter int) *gorm.DB {
	if statusFilter == ChannelListFilterHidden {
		return query.Where("hidden = ?", true)
	}
	query = query.Where("(hidden = ? OR hidden IS NULL)", false)
	switch statusFilter {
	case common.ChannelStatusEnabled:
		return query.Where("status = ?", common.ChannelStatusEnabled)
	case 0:
		return query.Where("status != ?", common.ChannelStatusEnabled)
	default:
		return query
	}
}

// ChannelSearchQueryFiltered builds the base filtered query behind
// /api/channel/search supports: keyword (id/name/key/base_url plus model), group,
// status (enabled / disabled / all / hidden) and type. The caller adds pagination,
// ordering or aggregate projection, so the total and type counts are SQL
// aggregates over the same filter instead of the in-memory result set.
func ChannelSearchQueryFiltered(ctx context.Context, keyword, group, modelKeyword string, statusFilter int, typeFilter int) *gorm.DB {
	if ctx == nil {
		ctx = context.Background()
	}
	modelsCol := "`models`"
	baseURLCol := "`base_url`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		modelsCol = `"models"`
		baseURLCol = `"base_url"`
	}
	query := DB.WithContext(ctx).Model(&Channel{})
	whereClause := "(id = ? OR name LIKE ? OR " + commonKeyCol + " = ? OR " + baseURLCol + " LIKE ?) AND " + modelsCol + " LIKE ?"
	args := []any{common.String2Int(keyword), "%" + keyword + "%", keyword, "%" + keyword + "%", "%" + modelKeyword + "%"}
	query = ApplyChannelGroupFilter(query.Where(whereClause, args...), group)
	query = ApplyChannelListStatusFilter(query, statusFilter)
	if typeFilter >= 0 {
		query = query.Where("type = ?", typeFilter)
	}
	return query
}

// ListChannelsPage reads one page of channels through SQL with the same filters
// and ordering the tag-mode listing uses, projecting allocations in bounded
// chunks. The returned total is the SQL count of the filtered set, so callers no
// longer load the whole table to paginate or to size the result.
func ListChannelsPage(ctx context.Context, query *gorm.DB, startIdx, pageSize int, omitKey bool, sortOptions ChannelSortOptions) ([]*Channel, int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var total int64
	if err := query.WithContext(ctx).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	channels := make([]*Channel, 0)
	// Marking the context makes AfterFind defer to the batch projection below,
	// so the page read does not run one allocation query per row.
	pageQuery := sortOptions.Apply(query.WithContext(WithBatchedChannelKeyEntries(ctx))).Limit(pageSize).Offset(startIdx)
	if omitKey {
		pageQuery = pageQuery.Omit("key")
	}
	if err := pageQuery.Find(&channels).Error; err != nil {
		return nil, 0, err
	}
	// Project through the caller's connection (same session/transaction), never a
	// global handle: NewDB in ProjectChannelKeyEntries strips the query's model,
	// where and limit clauses, leaving a plain allocation read.
	if err := ProjectChannelKeyEntries(query, ctx, channels, omitKey); err != nil {
		return nil, 0, err
	}
	return channels, total, nil
}

// CountChannelTypesByQuery reads the per-type channel counts of a filtered
// query in one grouped aggregate instead of deriving them from every matching
// row. It is distinct from CountChannelsByType(channelType int), which counts a
// single type.
func CountChannelTypesByQuery(query *gorm.DB) (map[int64]int64, error) {
	type row struct {
		Type  int64 `gorm:"column:type"`
		Count int64 `gorm:"column:count"`
	}
	var rows []row
	if err := query.Select("type, count(*) as count").Group("type").Find(&rows).Error; err != nil {
		return nil, err
	}
	counts := make(map[int64]int64, len(rows))
	for i := range rows {
		counts[rows[i].Type] = rows[i].Count
	}
	return counts, nil
}

// ChannelTagSearchSubquery expresses, as a SQL subquery, the set of tags whose
// channels match the tag-search filters. Callers use it as `tag IN (subquery)` so
// they can filter, count and page in SQL instead of expanding every matching tag
// into channel rows in memory. The matching conditions are identical to
// searchTags, so the same tags are selected.
func ChannelTagSearchSubquery(ctx context.Context, keyword, group, model string) *gorm.DB {
	if ctx == nil {
		ctx = context.Background()
	}
	modelsCol := "`models`"
	baseURLCol := "`base_url`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		modelsCol = `"models"`
		baseURLCol = `"base_url"`
	}
	whereClause := "(id = ? OR name LIKE ? OR " + commonKeyCol + " = ? OR " + baseURLCol + " LIKE ?) AND " + modelsCol + " LIKE ?"
	args := []any{common.String2Int(keyword), "%" + keyword + "%", keyword, "%" + keyword + "%", "%" + model + "%"}
	query := DB.WithContext(ctx).Model(&Channel{}).Select("tag").Where("tag != ''").Where(whereClause, args...)
	return ApplyChannelGroupFilter(query, group)
}

// ChannelTagSearchQuery builds the channel listing query for tag mode: the same
// status/type filters as a normal search, narrowed to the tags the tag-search
// subquery matches. The caller adds the ordering and the page window.
func ChannelTagSearchQuery(ctx context.Context, keyword, group, model string, statusFilter int, typeFilter int) *gorm.DB {
	tagSubquery := ChannelTagSearchSubquery(ctx, keyword, group, model)
	// A bare `tag IN (subquery)` keeps the SQL the same on SQLite, MySQL and
	// PostgreSQL; wrapping the subquery in a derived table would need a dialect
	// alias rule for no benefit.
	query := DB.WithContext(ctx).Model(&Channel{}).Where("tag IN (?)", tagSubquery)
	// The original tag mode filtered the per-tag channel fetch by group as well as
	// the tag search, so the outer query carries the same group filter.
	query = ApplyChannelGroupFilter(query, group)
	query = ApplyChannelListStatusFilter(query, statusFilter)
	if typeFilter >= 0 {
		query = query.Where("type = ?", typeFilter)
	}
	return query
}

func GetChannelsByTag(tag string, idSort bool, selectAll bool, sortOptions ...ChannelSortOptions) ([]*Channel, error) {
	var channels []*Channel
	order := resolveChannelSortOptions(idSort, sortOptions)
	ctx := WithBatchedChannelKeyEntries(context.Background())
	query := order.Apply(DB.WithContext(ctx).Where("tag = ?", tag))
	if !selectAll {
		query = query.Omit("key")
	}
	if err := query.Find(&channels).Error; err != nil {
		return nil, err
	}
	if err := ProjectChannelKeyEntries(DB, ctx, channels, !selectAll); err != nil {
		return nil, err
	}
	return channels, nil
}

func SearchChannels(keyword string, group string, model string, idSort bool, sortOptions ...ChannelSortOptions) ([]*Channel, error) {
	var channels []*Channel
	modelsCol := "`models`"

	// 如果是 PostgreSQL，使用双引号
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		modelsCol = `"models"`
	}

	baseURLCol := "`base_url`"
	// 如果是 PostgreSQL，使用双引号
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		baseURLCol = `"base_url"`
	}

	order := resolveChannelSortOptions(idSort, sortOptions)

	// 构造基础查询
	baseQuery := DB.Model(&Channel{}).Omit("key")

	// 构造WHERE子句
	whereClause := "(id = ? OR name LIKE ? OR " + commonKeyCol + " = ? OR " + baseURLCol + " LIKE ?) AND " + modelsCol + " LIKE ?"
	args := []any{common.String2Int(keyword), "%" + keyword + "%", keyword, "%" + keyword + "%", "%" + model + "%"}
	baseQuery = ApplyChannelGroupFilter(baseQuery.Where(whereClause, args...), group)

	// 执行查询
	err := order.Apply(baseQuery).Find(&channels).Error
	if err != nil {
		return nil, err
	}
	return channels, nil
}

// GetChannelById loads a channel directly from the database, bypassing the
// in-memory channel cache.
//
// WARNING: do NOT call this on request hot paths (middleware, distribution,
// relay submit/retry, polling). Every call is a synchronous DB query and will
// not see cache-only state. Use CacheGetChannel instead: it serves from the
// in-memory cache and falls back to this function automatically when
// MemoryCacheEnabled is false. Direct use is appropriate only where fresh DB
// state is required, e.g. admin CRUD, channel testing, or cache (re)building.
func GetChannelById(id int, selectAll bool) (*Channel, error) {
	channel := &Channel{Id: id}
	var err error = nil
	if selectAll {
		err = DB.First(channel, "id = ?", id).Error
	} else {
		err = DB.Omit("key").First(channel, "id = ?", id).Error
	}
	if err != nil {
		return nil, err
	}
	return channel, nil
}

func BatchInsertChannels(channels []Channel) error {
	if len(channels) == 0 {
		return nil
	}
	tx := DB.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
			panic(r)
		}
	}()

	// Keep each chunk backed by channels so generated IDs reach the caller.
	for chunk := range slices.Chunk(channels, 50) {
		if err := tx.Create(&chunk).Error; err != nil {
			tx.Rollback()
			return err
		}
		for i := range chunk {
			channel_ := &chunk[i]
			channel_.ChannelInfo.KeyEntryRevision = 0
			if err := CreateChannelKeyEntries(tx, channel_); err != nil {
				tx.Rollback()
				return err
			}
			if err := tx.Model(&Channel{}).Where("id = ?", channel_.Id).UpdateColumn("channel_info", channel_.ChannelInfo).Error; err != nil {
				tx.Rollback()
				return err
			}
			if err := channel_.AddAbilities(tx); err != nil {
				tx.Rollback()
				return err
			}
		}
	}
	if err := tx.Commit().Error; err != nil {
		return err
	}
	BumpSyncTopic(SyncTopicChannels)
	return nil
}

func BatchDeleteChannels(ids []int) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	channelPublicationLock.Lock()
	defer channelPublicationLock.Unlock()
	// 使用事务 分批删除channel表和abilities表
	tx := DB.Begin()
	if tx.Error != nil {
		return 0, tx.Error
	}
	var deletedCount int64
	var lockedIDs []int
	if err := lockForUpdate(tx.Model(&Channel{}).Select("id").Where("id IN ?", ids).Order("id")).Pluck("id", &lockedIDs).Error; err != nil {
		tx.Rollback()
		return 0, err
	}
	for _, chunk := range lo.Chunk(lockedIDs, 200) {
		for _, id := range chunk {
			if err := RetireChannelKeyEntries(tx, id); err != nil {
				tx.Rollback()
				return 0, err
			}
		}
		if err := pruneModelChannelPriorityTx(tx, chunk); err != nil {
			tx.Rollback()
			return 0, err
		}
		if err := pruneModelKeyRouteTx(tx, chunk); err != nil {
			tx.Rollback()
			return 0, err
		}
		if err := DeleteChannelModelFingerprintSnapshotsTx(tx, chunk); err != nil {
			tx.Rollback()
			return 0, err
		}
		if err := pruneChannelCheckinsTx(tx, chunk); err != nil {
			tx.Rollback()
			return 0, err
		}
		result := tx.Where("id in (?)", chunk).Delete(&Channel{})
		if result.Error != nil {
			tx.Rollback()
			return 0, result.Error
		}
		deletedCount += result.RowsAffected
		if err := tx.Where("channel_id in (?)", chunk).Delete(&Ability{}).Error; err != nil {
			tx.Rollback()
			return 0, err
		}
	}
	if err := tx.Commit().Error; err != nil {
		return 0, err
	}
	publishModelChannelPriorityDeletion(lockedIDs)
	publishModelKeyRouteDeletion(lockedIDs)
	BumpSyncTopic(SyncTopicChannels)
	return deletedCount, nil
}

func (channel *Channel) GetPriority() int64 {
	if channel.Priority == nil {
		return 0
	}
	return *channel.Priority
}

func (channel *Channel) GetWeight() int {
	if channel.Weight == nil {
		return 0
	}
	return int(*channel.Weight)
}

func (channel *Channel) GetBaseURL() string {
	if channel == nil || channel.BaseURL == nil {
		return ""
	}
	url := *channel.BaseURL
	if url == "" {
		url = constant.GetChannelBaseURL(channel.Type)
	}
	return url
}

// SiteTypeValue returns the configured site check-in provider or an empty string.
func (channel *Channel) SiteTypeValue() string {
	if channel == nil || channel.SiteType == nil {
		return ""
	}
	return *channel.SiteType
}

// IsMultiKey reports whether the channel owns multiple upstream key entries.
func (channel *Channel) IsMultiKey() bool {
	return channel != nil && len(channel.KeyEntryIDs) > 0
}

// GetBaseURLs returns a fresh ordered pool without selecting an attempt URL.
func (channel *Channel) GetBaseURLs() []string {
	settings := channel.GetSetting()
	if len(settings.BaseURLs) > 0 {
		return slices.Clone(settings.BaseURLs)
	}
	baseURL := channel.GetBaseURL()
	if baseURL == "" {
		baseURL = constant.GetChannelBaseURL(channel.Type)
	}
	if baseURL == "" {
		return nil
	}
	return []string{baseURL}
}

// SelectUpstreamBaseURL chooses one address for a new attempt. Callers retain the
// returned value through request preparation and transport retries; key selection
// and homepage navigation never influence this draw.
func (channel *Channel) SelectUpstreamBaseURL() (string, error) {
	if channel == nil {
		return "", errors.New("channel is required")
	}
	var settings dto.ChannelSettings
	if channel.Setting != nil && *channel.Setting != "" {
		if err := common.UnmarshalJsonStr(*channel.Setting, &settings); err != nil {
			return "", errors.New("invalid channel upstream address settings")
		}
	}
	if len(settings.BaseURLs) > 0 {
		if channel.Type != constant.ChannelTypeOpenAI && channel.Type != constant.ChannelTypeAnthropic {
			return "", errors.New("base_urls is only supported for OpenAI and Anthropic channels")
		}
		if err := settings.NormalizeUpstreamURLs(); err != nil {
			return "", err
		}
		return strings.TrimRight(settings.BaseURLs[rand.Intn(len(settings.BaseURLs))], "/"), nil
	}
	baseURL := channel.GetBaseURL()
	if baseURL == "" && (channel.Type == constant.ChannelTypeOpenAI || channel.Type == constant.ChannelTypeAnthropic) {
		baseURL = constant.GetChannelBaseURL(channel.Type)
	}
	return baseURL, nil
}

func (channel *Channel) GetHomepageURL() string {
	if homepage := channel.GetSetting().HomepageURL; homepage != "" {
		return homepage
	}
	if urls := channel.GetBaseURLs(); len(urls) > 0 {
		return urls[0]
	}
	return ""
}

// PreserveUpstreamSettings keeps additive fields an older editor cannot submit.
// Explicit null/empty fields still clear them. Other setting replacement semantics
// remain unchanged, and unknown JSON properties in the request are retained.
func (channel *Channel) PreserveUpstreamSettings(previous *Channel) error {
	if channel.Setting == nil || previous == nil || previous.Setting == nil {
		return nil
	}
	var submitted, stored map[string]json.RawMessage
	if strings.TrimSpace(*channel.Setting) != "" {
		if err := common.UnmarshalJsonStr(*channel.Setting, &submitted); err != nil {
			return err
		}
	}
	if strings.TrimSpace(*previous.Setting) != "" {
		if err := common.UnmarshalJsonStr(*previous.Setting, &stored); err != nil {
			return err
		}
	}
	changed := false
	for _, field := range []string{"account_pool", "base_urls", "homepage_url"} {
		if _, present := submitted[field]; present {
			continue
		}
		if value, present := stored[field]; present {
			if submitted == nil {
				submitted = make(map[string]json.RawMessage)
			}
			submitted[field] = value
			changed = true
		}
	}
	if !changed {
		return nil
	}
	encoded, err := common.Marshal(submitted)
	if err != nil {
		return err
	}
	channel.Setting = common.GetPointer(string(encoded))
	return nil
}

func (channel *Channel) GetModelMapping() string {
	if channel.ModelMapping == nil {
		return ""
	}
	return *channel.ModelMapping
}

func (channel *Channel) GetStatusCodeMapping() string {
	if channel.StatusCodeMapping == nil {
		return ""
	}
	return *channel.StatusCodeMapping
}

func (channel *Channel) BeforeSave(_ *gorm.DB) error {
	if channel.Setting != nil && len(*channel.Setting) > MaxChannelSettingBytes {
		return fmt.Errorf("channel setting exceeds %d bytes", MaxChannelSettingBytes)
	}
	return nil
}

func (channel *Channel) BeforeCreate(tx *gorm.DB) error {
	if err := channel.BeforeSave(tx); err != nil {
		return err
	}
	return ValidateChannelAccountPool(tx, channel)
}

// RequireAccountPoolValidation marks a locked channel edit that changed the
// effective account pool. The save hook then validates references on the same
// transaction and account rows are never touched by request admission.
func (channel *Channel) RequireAccountPoolValidation() {
	channel.validateAccountPool = true
}

// ValidateChannelAccountPool validates explicit account references against the
// transaction's current account rows. This is a control-plane save check only;
// request admission never locks or queries account rows through this function.
func ValidateChannelAccountPool(tx *gorm.DB, channel *Channel) error {
	if tx == nil || channel == nil {
		return ErrChannelAccountPoolInvalid
	}
	var settings dto.ChannelSettings
	if channel.Setting != nil && *channel.Setting != "" {
		// The hook validates pool references, not settings format. A row whose
		// settings cannot be read keeps no readable pool key, so an unrelated
		// malformed value stays with the format checks on the write path.
		var fields map[string]json.RawMessage
		if common.UnmarshalJsonStr(*channel.Setting, &fields) != nil {
			return nil
		}
		if _, exists := fields["account_pool"]; !exists {
			return nil
		}
		if err := common.UnmarshalJsonStr(*channel.Setting, &settings); err != nil {
			return ErrChannelAccountPoolInvalid
		}
	}
	config := settings.AccountPool
	if config == nil {
		return nil
	}
	if err := config.Validate(); err != nil {
		return ErrChannelAccountPoolInvalid
	}
	bindings := config.EffectiveBindings()
	if len(bindings) == 0 {
		return nil
	}
	accountIDs := make([]int, 0, len(bindings))
	for _, binding := range bindings {
		accountIDs = append(accountIDs, binding.AccountID)
	}
	slices.Sort(accountIDs)
	accounts := make([]Account, 0, len(accountIDs))
	query := lockForUpdate(tx.Session(&gorm.Session{Logger: gormlogger.Discard, NewDB: true}).Where("id IN ?", accountIDs)).Order("id")
	if err := query.Find(&accounts).Error; err != nil || len(accounts) != len(accountIDs) {
		return ErrChannelAccountPoolInvalid
	}
	now := time.Now().Unix()
	for _, account := range accounts {
		compatibleType := config.Platform == "anthropic" && (account.Type == "oauth" || account.Type == "setup-token") ||
			config.Platform == "openai" && account.Type == "oauth"
		if account.Platform != config.Platform || !compatibleType || account.Status != "active" || !account.Schedulable ||
			account.QuotaPaused || account.Credentials == "" || account.ExpiresAt > 0 && account.ExpiresAt <= now {
			return ErrChannelAccountPoolInvalid
		}
	}
	return nil
}

func (channel *Channel) Insert() error {
	return channel.InsertWithEgressIdentity(nil)
}

func (channel *Channel) InsertWithEgressIdentity(identity *AuthSessionIdentity) error {
	err := DB.Session(&gorm.Session{Logger: gormlogger.Discard}).Transaction(func(tx *gorm.DB) error {
		if err := validateChannelEgressPolicyForInsert(tx, []Channel{*channel}, identity); err != nil {
			return err
		}
		channel.ChannelInfo.KeyEntryRevision = 0
		channel.ChannelInfo.AuthorizationEpoch = 0
		if err := tx.Create(channel).Error; err != nil {
			return err
		}
		if err := CreateChannelKeyEntries(tx, channel); err != nil {
			return err
		}
		if err := tx.Model(&Channel{}).Where("id = ?", channel.Id).UpdateColumn("channel_info", channel.ChannelInfo).Error; err != nil {
			return err
		}
		return channel.AddAbilities(tx)
	})
	if err == nil {
		BumpSyncTopic(SyncTopicChannels)
	}
	return err
}

// remapKeyScopes keeps model scopes and user bindings attached to the same key
// when the key list changes under UpdateChannelLocked. Static keys use their
// contents; plugin credentials use their account identity so token refreshes
// keep the bindings.
func (info *ChannelInfo) remapKeyScopes(previousKeys, keys []string) {
	if len(info.MultiKeyModels) == 0 && len(info.MultiKeyUsers) == 0 {
		return
	}
	previousIndex := make(map[string]int, len(previousKeys))
	for i, key := range previousKeys {
		identity := keyScopeIdentity(key, i)
		if _, ok := previousIndex[identity]; !ok {
			previousIndex[identity] = i
		}
	}
	models := make(map[int][]string, len(info.MultiKeyModels))
	users := make(map[int]int, len(info.MultiKeyUsers))
	for i, key := range keys {
		oldIndex, ok := previousIndex[keyScopeIdentity(key, i)]
		if !ok {
			continue
		}
		if scope, ok := info.MultiKeyModels[oldIndex]; ok {
			models[i] = scope
		}
		if owner, ok := info.MultiKeyUsers[oldIndex]; ok {
			users[i] = owner
		}
	}
	if len(models) == 0 {
		models = nil
	}
	if len(users) == 0 {
		users = nil
	}
	info.MultiKeyModels, info.MultiKeyUsers = models, users
}

func keyScopeIdentity(key string, index int) string {
	key = strings.TrimSpace(key)
	if credential, ok := jsplugin.ParseCredential(key); ok {
		if credential.AccountID == "" {
			return fmt.Sprintf("credential-index\x00%s\x00%d", credential.Plugin, index)
		}
		return "credential\x00" + credential.Plugin + "\x00" + credential.AccountID
	}
	return "key\x00" + key
}

// Update writes an edited channel, all but its key: a key changes only through
// UpdateChannelLocked, so an edit never writes back a key a refresh replaced
// after the edit read it.
func (channel *Channel) Update() error {
	// Multi-key management already holds the polling lock across read and edit.
	// UpdateChannelLocked supplies the database/process lock for this merge.
	stored, err := UpdateChannelLocked(channel.Id, func(stored *Channel) error {
		// An index-based scope edit from an old key list cannot be reassigned to
		// a replacement credential. Ask the caller to reload its channel instead.
		if channel.Key != "" && stored.Key != channel.Key {
			return ErrChannelKeyChanged
		}
		// Legacy callers edit model scopes/bindings. Runtime key status, disable
		// reasons, polling position and observations belong to the stored row.
		stored.ChannelInfo.MultiKeyModels = channel.ChannelInfo.MultiKeyModels
		stored.ChannelInfo.MultiKeyUsers = channel.ChannelInfo.MultiKeyUsers
		if stored.ChannelInfo.IsMultiKey {
			stored.ChannelInfo.MultiKeySize = len(stored.GetKeys())
			for index := range stored.ChannelInfo.MultiKeyStatusList {
				if index < 0 || index >= stored.ChannelInfo.MultiKeySize {
					delete(stored.ChannelInfo.MultiKeyStatusList, index)
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	channel.ChannelInfo = stored.ChannelInfo
	return channel.saveConfiguration("key", "channel_info", "status", "other_info")
}

// UpdateConfig saves an ordinary channel edit without writing the key or its
// runtime metadata. Explicit key/mode edits are merged by UpdateChannelLocked.
func (channel *Channel) UpdateConfig() error {
	return channel.saveConfiguration("key", "channel_info")
}

func (channel *Channel) saveConfiguration(omit ...string) error {
	omit = append(omit, "hidden")
	if err := DB.Transaction(func(tx *gorm.DB) error {
		var current Channel
		if err := lockForUpdate(tx).First(&current, "id = ?", channel.Id).Error; err != nil {
			return err
		}
		baseline := current
		if err := current.MergeSettingPatch(channel.Setting); err != nil {
			return err
		}
		channel.Setting = current.Setting
		// Only an actual egress policy edit joins the egress write order. Every
		// other settings save must neither depend on the egress lock anchor row
		// nor serialize behind egress management writes.
		egressChanged, err := EgressPolicyChanged(baseline.Setting, channel.Setting)
		if err != nil {
			return err
		}
		if egressChanged {
			if err := LockEgressPolicyTx(tx); err != nil {
				return err
			}
			if err := EgressChannelPolicyChangedTx(tx, &baseline, channel, nil); err != nil {
				return err
			}
		}
		if err := tx.Model(channel).Omit(omit...).Updates(channel).Error; err != nil {
			return err
		}
		var updated Channel
		if err := tx.First(&updated, "id = ?", channel.Id).Error; err != nil {
			return err
		}
		if err := invalidateChannelCheckinTx(tx, &current, &updated); err != nil {
			return err
		}
		if err := updated.ReconcileAuthorizationEpoch(&current); err != nil {
			return err
		}
		if updated.ChannelInfo.AuthorizationEpoch != current.ChannelInfo.AuthorizationEpoch {
			if err := tx.Model(&Channel{}).Where("id = ?", channel.Id).UpdateColumn("channel_info", updated.ChannelInfo).Error; err != nil {
				return err
			}
		}
		return markChannelCapacityPolicyPendingTx(tx, &updated)
	}); err != nil {
		return err
	}
	defer BumpSyncTopic(SyncTopicChannels)
	// Read into an empty value so decoding channel_info cannot retain map
	// entries from the edit's stale snapshot.
	var stored Channel
	if err := DB.First(&stored, "id = ?", channel.Id).Error; err != nil {
		return err
	}
	*channel = stored
	return channel.UpdateAbilities(nil)
}

func (channel *Channel) UpdateResponseTime(responseTime int64) {
	err := DB.Model(channel).Select("response_time", "test_time").Updates(Channel{
		TestTime:     common.GetTimestamp(),
		ResponseTime: int(responseTime),
	}).Error
	if err != nil {
		common.SysLog(common.LogText("failed to update response time: channel_id=%d, error=%v", channel.Id, err))
	}
}

func (channel *Channel) UpdateBalance(balance float64) {
	err := DB.Model(channel).Select("balance_updated_time", "balance").Updates(Channel{
		BalanceUpdatedTime: common.GetTimestamp(),
		Balance:            balance,
	}).Error
	if err != nil {
		common.SysLog(common.LogText("failed to update balance: channel_id=%d, error=%v", channel.Id, err))
	}
}

func (channel *Channel) Delete() error {
	// Deletion stays idempotent when another administrator already removed
	// the row. Retire any surviving allocations and clean abilities as before.
	channelPublicationLock.Lock()
	defer channelPublicationLock.Unlock()
	err := channelBudgetTransaction(context.Background(), channel.Id, true, func(tx *gorm.DB) error {
		if err := RetireChannelKeyEntries(tx, channel.Id); err != nil {
			return err
		}
		if err := pruneModelChannelPriorityTx(tx, []int{channel.Id}); err != nil {
			return err
		}
		if err := pruneModelKeyRouteTx(tx, []int{channel.Id}); err != nil {
			return err
		}
		if err := DeleteChannelModelFingerprintSnapshotsTx(tx, []int{channel.Id}); err != nil {
			return err
		}
		if err := tx.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error; err != nil {
			return err
		}
		if err := pruneChannelCheckinsTx(tx, []int{channel.Id}); err != nil {
			return err
		}
		return tx.Delete(&Channel{}, channel.Id).Error
	})
	if err == nil {
		publishModelChannelPriorityDeletion([]int{channel.Id})
		publishModelKeyRouteDeletion([]int{channel.Id})
		BumpSyncTopic(SyncTopicChannels)
	}
	return err
}

var channelStatusLock sync.Mutex

// channelPollingLocks stores locks for each channel.id to ensure thread-safe polling
var channelPollingLocks sync.Map

// GetChannelPollingLock returns or creates a mutex for the given channel ID
func GetChannelPollingLock(channelId int) *sync.Mutex {
	if lock, exists := channelPollingLocks.Load(channelId); exists {
		return lock.(*sync.Mutex)
	}
	// Create new lock for this channel
	newLock := &sync.Mutex{}
	actual, _ := channelPollingLocks.LoadOrStore(channelId, newLock)
	return actual.(*sync.Mutex)
}

// CleanupChannelPollingLocks removes locks for channels that no longer exist
// This is optional and can be called periodically to prevent memory leaks
func CleanupChannelPollingLocks() {
	var activeChannelIds []int
	DB.Model(&Channel{}).Pluck("id", &activeChannelIds)

	activeChannelSet := make(map[int]bool)
	for _, id := range activeChannelIds {
		activeChannelSet[id] = true
	}

	channelPollingLocks.Range(func(key, value any) bool {
		channelId := key.(int)
		if !activeChannelSet[channelId] {
			channelPollingLocks.Delete(channelId)
		}
		return true
	})
}

// sqlitePluginRefreshLocks serialize the credential refreshes of a channel on
// SQLite, which serves one node: channel id -> chan struct{} of capacity one.
var sqlitePluginRefreshLocks sync.Map

// pluginRefreshLockSpace is the first key of the PostgreSQL advisory locks of
// credential refreshes; the channel id is the second.
const pluginRefreshLockSpace = 0x6e617069

// WithPluginCredentialRefreshLock runs refresh while no other node or
// goroutine refreshes a credential of the channel, so a refresh token goes out
// once even when several nodes need a fresh credential at the same time. MySQL
// holds a named lock and PostgreSQL a transaction advisory lock, each on a
// connection of its own, and SQLite, which serves one node, a process lock.
// None of them locks the channel row: no writer of the channel waits for the
// network call refresh makes. ctx bounds the wait for the lock only.
func WithPluginCredentialRefreshLock(ctx context.Context, channelID int, refresh func() error) error {
	switch {
	case common.UsingMainDatabase(common.DatabaseTypeMySQL):
		name := fmt.Sprintf("new-api:plugin-refresh:%d", channelID)
		wait := 0
		if deadline, ok := ctx.Deadline(); ok {
			wait = max(int(time.Until(deadline)/time.Second), 0)
		}
		return DB.WithContext(ctx).Connection(func(conn *gorm.DB) error {
			var acquired sql.NullInt64
			if err := conn.Raw("SELECT GET_LOCK(?, ?)", name, wait).Row().Scan(&acquired); err != nil {
				return err
			}
			if acquired.Int64 != 1 {
				return ErrPluginRefreshLockTimeout
			}
			// The lock belongs to this connection until released, whatever
			// happened to ctx meanwhile.
			defer conn.WithContext(context.Background()).Exec("DO RELEASE_LOCK(?)", name)
			return refresh()
		})
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		// The commit releases the lock; it must not fail because ctx ended
		// while refresh ran.
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.WithContext(ctx).Exec("SELECT pg_advisory_xact_lock(?, ?)", pluginRefreshLockSpace, channelID).Error; err != nil {
				return err
			}
			return refresh()
		})
	default:
		value, _ := sqlitePluginRefreshLocks.LoadOrStore(channelID, make(chan struct{}, 1))
		lock := value.(chan struct{})
		select {
		case lock <- struct{}{}:
		case <-ctx.Done():
			return ErrPluginRefreshLockTimeout
		}
		defer func() { <-lock }()
		return refresh()
	}
}

// ErrPluginRefreshLockTimeout reports a credential refresh that waited for
// another refresh of the channel longer than it may.
var ErrPluginRefreshLockTimeout = errors.New("timed out waiting for another credential refresh of the channel")

func handlerMultiKeyUpdate(channel *Channel, usingKey string, status int, reason string) {
	keys := channel.GetKeys()
	if len(keys) == 0 {
		channel.Status = status
	} else {
		keyIndex := -1
		for i, key := range keys {
			if key == usingKey {
				keyIndex = i
				break
			}
		}
		if keyIndex < 0 {
			if usingKey != "" {
				common.SysLog(common.LogText("failed to update multi-key status: channel_id=%d, using key not found", channel.Id))
				return
			}
			channel.Status = status
			info := channel.GetOtherInfo()
			info["status_reason"] = reason
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
			return
		}
		if channel.ChannelInfo.MultiKeyStatusList == nil {
			channel.ChannelInfo.MultiKeyStatusList = make(map[int]int)
		}
		if status == common.ChannelStatusEnabled {
			delete(channel.ChannelInfo.MultiKeyStatusList, keyIndex)
		} else {
			channel.ChannelInfo.MultiKeyStatusList[keyIndex] = status
			if channel.ChannelInfo.MultiKeyDisabledReason == nil {
				channel.ChannelInfo.MultiKeyDisabledReason = make(map[int]string)
			}
			if channel.ChannelInfo.MultiKeyDisabledTime == nil {
				channel.ChannelInfo.MultiKeyDisabledTime = make(map[int]int64)
			}
			channel.ChannelInfo.MultiKeyDisabledReason[keyIndex] = reason
			channel.ChannelInfo.MultiKeyDisabledTime[keyIndex] = common.GetTimestamp()
		}
		if !hasEnabledMultiKey(keys, channel.ChannelInfo.MultiKeyStatusList) {
			channel.Status = common.ChannelStatusAutoDisabled
			info := channel.GetOtherInfo()
			info["status_reason"] = ChannelStatusReasonAllKeysDisabled
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
		} else if status == common.ChannelStatusEnabled {
			channel.Status = common.ChannelStatusEnabled
		}
	}
}

func hasEnabledMultiKey(keys []string, statusList map[int]int) bool {
	for i := range keys {
		if statusList == nil {
			return true
		}
		status, ok := statusList[i]
		if !ok || status == common.ChannelStatusEnabled {
			return true
		}
	}
	return false
}

func UpdateChannelStatus(channelId int, usingKey string, status int, reason string) (changed bool) {
	return updateChannelStatus(context.Background(), channelId, usingKey, status, reason, nil)
}

// UpdateChannelStatusChecked changes status only if a short, locked check of
// current configuration still accepts the completed management result.
func UpdateChannelStatusChecked(ctx context.Context, channelID int, usingKey string, status int, reason string, check func(*Channel) bool) bool {
	if check == nil {
		return false
	}
	return updateChannelStatus(ctx, channelID, usingKey, status, reason, check)
}

func updateChannelStatus(ctx context.Context, channelId int, usingKey string, status int, reason string, check func(*Channel) bool) (changed bool) {
	if usingKey != "" {
		current, err := GetChannelById(channelId, true)
		if err != nil {
			return false
		}
		if current.ChannelInfo.KeyEntryRevision > 0 {
			matches := 0
			position := -1
			for i, key := range allocationKeyList(current) {
				if key == usingKey {
					matches++
					position = i
				}
			}
			// Legacy text-only status callers cannot disambiguate duplicate allocations.
			if matches != 1 {
				return false
			}
			selected, ok := current.ChannelAllocationByPosition(position)
			if !ok {
				return false
			}
			return UpdateChannelAllocationStatusChecked(ctx, selected, status, reason, check)
		}
	}
	// A status set by hand names no key and is never an automatic disable; it
	// reaches every node within seconds. An automatic change, a disable after a
	// failure or the re-enable after a test of the key it used, is left to the
	// periodic channel sync: the keys of busy channels change status often, and
	// each bump reloads the whole channel cache on every node.
	bump := usingKey == "" && status != common.ChannelStatusAutoDisabled
	// Runs after the ability update deferred below.
	defer func() {
		if changed && bump {
			BumpSyncTopic(SyncTopicChannels)
		}
	}()
	if common.MemoryCacheEnabled {
		channelStatusLock.Lock()
		defer channelStatusLock.Unlock()
	}

	// ChannelInfo stores both multi-key status and the polling cursor. Hold the
	// same per-channel lock from the first read through persistence so neither
	// writer can save a stale JSON snapshot over the other.
	pollingLock := GetChannelPollingLock(channelId)
	pollingLock.Lock()
	defer pollingLock.Unlock()

	if common.MemoryCacheEnabled && check == nil {
		channelCache, _ := CacheGetChannel(channelId)
		if channelCache == nil {
			return false
		}
		// A request failure must not replace an admin's manual disable;
		// otherwise automatic recovery could re-enable the channel later.
		if status == common.ChannelStatusAutoDisabled && channelCache.Status == common.ChannelStatusManuallyDisabled {
			return false
		}
		if channelCache.ChannelInfo.IsMultiKey {
			beforeStatus := channelCache.Status
			// 如果是多Key模式，更新缓存中的状态
			handlerMultiKeyUpdate(channelCache, usingKey, status, reason)
			if beforeStatus != channelCache.Status {
				CacheUpdateChannelStatus(channelId, channelCache.Status)
			}
			//CacheUpdateChannel(channelCache)
			//return true
		} else {
			// 如果缓存渠道存在，且状态已是目标状态，直接返回
			if channelCache.Status == status {
				return false
			}
			CacheUpdateChannelStatus(channelId, status)
		}
	}

	shouldUpdateAbilities := false
	defer func() {
		if shouldUpdateAbilities {
			err := UpdateAbilityStatus(channelId, status == common.ChannelStatusEnabled)
			if err != nil {
				common.SysLog(common.LogText("failed to update ability status: channel_id=%d, error=%v", channelId, err))
			}
		}
	}()
	// The status, the key statuses and the status reason are written from the
	// stored row, keeping what another writer stores in other_info meanwhile.
	var source Channel
	var committed *Channel
	update := func(channel *Channel) (map[string]any, error) {
		shouldUpdateAbilities = false
		source = *channel
		if check != nil && !check(channel) {
			return nil, nil
		}
		// Check the stored row too, since this node's cache may be stale.
		if status == common.ChannelStatusAutoDisabled && channel.Status == common.ChannelStatusManuallyDisabled {
			return nil, nil
		}
		// The master runs a plugin's scheduled hook when a key is disabled
		// automatically, so another node's disable reaches it within seconds.
		if status == common.ChannelStatusAutoDisabled && !common.IsMasterNode && channelPluginHasHook(channel, "scheduled") {
			bump = true
		}
		// A manual channel operation must replace the exhaustion reason even
		// when the status value is already manually disabled.
		overridesKeyExhaustion := channel.ChannelInfo.IsMultiKey && usingKey == "" &&
			status == common.ChannelStatusManuallyDisabled && reason != ChannelStatusReasonAllKeysDisabled &&
			channel.GetOtherInfo()["status_reason"] == ChannelStatusReasonAllKeysDisabled
		if channel.Status == status && !overridesKeyExhaustion {
			return nil, nil
		}

		if channel.ChannelInfo.IsMultiKey {
			beforeStatus := channel.Status
			handlerMultiKeyUpdate(channel, usingKey, status, reason)
			shouldUpdateAbilities = beforeStatus != channel.Status
		} else {
			info := channel.GetOtherInfo()
			info["status_reason"] = reason
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
			channel.Status = status
			shouldUpdateAbilities = true
		}
		updates := map[string]any{"status": channel.Status}
		if channel.ChannelInfo.IsMultiKey {
			updates["channel_info"] = channel.ChannelInfo
		}
		committed = channel
		return updates, nil
	}
	var written bool
	var err error
	if check == nil {
		written, err = UpdateChannelOtherInfo(channelId, update)
	} else {
		written, err = UpdateChannelOtherInfoLocked(ctx, channelId, update)
	}
	shouldUpdateAbilities = shouldUpdateAbilities && written
	if written && check != nil {
		// Publish only the status fields after the guarded write commits. Never
		// let an obsolete result mutate cache before its database check.
		bump = true
		publishChannelStatus(&source, committed)
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		common.SysLog(common.LogText("failed to update channel status: channel_id=%d, status=%d, error=%v", channelId, status, err))
	}
	return written
}

// publishChannelStatus preserves the current cached configuration when a delayed
// status write commits. Allocation revisions also prevent an older status result
// from replacing a newer result for identical credentials.
func publishChannelStatus(source, committed *Channel) {
	if !common.MemoryCacheEnabled {
		return
	}
	channelSyncLock.Lock()
	defer channelSyncLock.Unlock()
	cached, ok := channelsIDM[committed.Id]
	if !ok || cached.Type != source.Type || cached.Key != source.Key || cached.Status != source.Status ||
		cached.ChannelInfo.IsMultiKey != source.ChannelInfo.IsMultiKey || cached.GetBaseURL() != source.GetBaseURL() ||
		cached.ChannelInfo.KeyEntryRevision != source.ChannelInfo.KeyEntryRevision || cached.ChannelInfo.AuthorizationEpoch != source.ChannelInfo.AuthorizationEpoch ||
		!slices.Equal(cached.KeyEntryIDs, source.KeyEntryIDs) || !slices.Equal(cached.KeyEntryRevisions, source.KeyEntryRevisions) ||
		!reflect.DeepEqual(cached.ChannelInfo.MultiKeyModels, source.ChannelInfo.MultiKeyModels) ||
		!maps.Equal(cached.ChannelInfo.MultiKeyScopeModes, source.ChannelInfo.MultiKeyScopeModes) ||
		!maps.Equal(cached.ChannelInfo.MultiKeyUsers, source.ChannelInfo.MultiKeyUsers) ||
		cached.OtherSettings != source.OtherSettings || cached.Other != source.Other ||
		cached.Models != source.Models || cached.Group != source.Group ||
		!reflect.DeepEqual(cached.ModelMapping, source.ModelMapping) ||
		!reflect.DeepEqual(cached.ParamOverride, source.ParamOverride) ||
		!reflect.DeepEqual(cached.OpenAIOrganization, source.OpenAIOrganization) ||
		!reflect.DeepEqual(cached.HeaderOverride, source.HeaderOverride) {
		return
	}
	sameSettings := reflect.DeepEqual(cached.Setting, source.Setting)
	if !sameSettings {
		// Admission-only cap changes do not invalidate a completed result.
		// Preserve every other raw setting, including unknown provider fields.
		cachedSetting, sourceSetting := "{}", "{}"
		if cached.Setting != nil && *cached.Setting != "" {
			cachedSetting = *cached.Setting
		}
		if source.Setting != nil && *source.Setting != "" {
			sourceSetting = *source.Setting
		}
		var cachedSettings, sourceSettings map[string]json.RawMessage
		if common.UnmarshalJsonStr(cachedSetting, &cachedSettings) == nil && cachedSettings != nil &&
			common.UnmarshalJsonStr(sourceSetting, &sourceSettings) == nil && sourceSettings != nil {
			delete(cachedSettings, "max_concurrent_requests")
			delete(sourceSettings, "max_concurrent_requests")
			sameSettings = reflect.DeepEqual(cachedSettings, sourceSettings)
		}
	}
	if !sameSettings {
		return
	}
	updated := *cached
	updated.ChannelInfo.MultiKeyStatusList = committed.ChannelInfo.MultiKeyStatusList
	updated.ChannelInfo.MultiKeyDisabledReason = committed.ChannelInfo.MultiKeyDisabledReason
	updated.ChannelInfo.MultiKeyDisabledTime = committed.ChannelInfo.MultiKeyDisabledTime
	updated.ChannelInfo.KeyEntryRevision = committed.ChannelInfo.KeyEntryRevision
	updated.ChannelInfo.AuthorizationEpoch = committed.ChannelInfo.AuthorizationEpoch
	updated.KeyEntryRevisions = committed.KeyEntryRevisions
	other, committedOther := updated.GetOtherInfo(), committed.GetOtherInfo()
	for _, key := range []string{"status_reason", "status_time"} {
		if value, exists := committedOther[key]; exists {
			other[key] = value
		} else {
			delete(other, key)
		}
	}
	updated.SetOtherInfo(other)
	channelsIDM[updated.Id] = &updated
	cacheUpdateChannelStatusLocked(updated.Id, committed.Status)
	if cached.Status != common.ChannelStatusEnabled && committed.Status == common.ChannelStatusEnabled {
		// A full reload used to restore these routes. Rebuild only this
		// channel's public routes from the retained current configuration.
		for _, ability := range updated.channelAbilities() {
			if group2model2channels[ability.Group] == nil {
				group2model2channels[ability.Group] = make(map[string][]int)
			}
			ids := group2model2channels[ability.Group][ability.Model]
			if !slices.Contains(ids, updated.Id) {
				ids = append(ids, updated.Id)
				slices.SortStableFunc(ids, func(a, b int) int {
					return cmp.Compare(channelsIDM[b].GetPriority(), channelsIDM[a].GetPriority())
				})
				group2model2channels[ability.Group][ability.Model] = ids
			}
		}
	}
}

// channelPluginHasHook reports a task plugin channel whose plugin exports
// hook. It reads the setting without GetSetting, which clears an invalid
// stored setting.
func channelPluginHasHook(ch *Channel, hook string) bool {
	var setting dto.ChannelSettings
	if ch.Type != constant.ChannelTypeTaskPlugin || ch.Setting == nil || common.UnmarshalJsonStr(*ch.Setting, &setting) != nil {
		return false
	}
	plugin, ok := jsplugin.DefaultRegistry.Get(setting.TaskPluginKey)
	return ok && plugin.HasProviderHook(hook)
}

func EnableChannelByTag(tag string) error {
	defer BumpSyncTopic(SyncTopicChannels)
	// Resolve the rows first and apply the same atomic, epoch-advancing status
	// write as a per-channel disable so a tag enable cannot revive an old HTTP
	// result that finished while the channel was disabled.
	var ids []int
	if err := DB.Model(&Channel{}).Where("tag = ?", tag).Pluck("id", &ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := updateChannelStatusAtomic(id, common.ChannelStatusEnabled, "manual tag operation", &tag); err != nil {
			return err
		}
	}
	return nil
}

func DisableChannelByTag(tag string) error {
	defer BumpSyncTopic(SyncTopicChannels)
	// Explicit tag-level disable also cancels automatic restoration for
	// channels that were already disabled because all keys were unavailable.
	var ids []int
	if err := DB.Model(&Channel{}).Where("tag = ?", tag).Pluck("id", &ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		// The tag is re-checked under the row lock: a channel another writer
		// moved to a different tag after this list was read is skipped.
		if _, err := updateChannelStatusAtomic(id, common.ChannelStatusManuallyDisabled, "manual tag operation", &tag); err != nil {
			return err
		}
	}
	return nil
}

func EditChannelByTag(tag string, newTag *string, modelMapping *string, models *string, group *string, priority *int64, weight *uint, paramOverride *string, headerOverride *string) error {
	defer BumpSyncTopic(SyncTopicChannels)
	// Every row is edited under the same locked configuration transaction as a
	// single-channel save: transport, catalog, group and override edits advance
	// its authorization epoch, while priority and weight do not.
	var ids []int
	if err := DB.Model(&Channel{}).Where("tag = ?", tag).Pluck("id", &ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := updateChannelConfigAtomic(id, ChannelConfigEdit{Apply: func(_ *Channel, stored *Channel) error {
			if newTag != nil && *newTag != tag {
				stored.Tag = newTag
			}
			if modelMapping != nil {
				stored.ModelMapping = modelMapping
			}
			if models != nil && *models != "" {
				stored.Models = *models
			}
			if group != nil && *group != "" {
				stored.Group = *group
			}
			if priority != nil {
				stored.Priority = priority
			}
			if weight != nil {
				stored.Weight = weight
			}
			if paramOverride != nil {
				stored.ParamOverride = paramOverride
			}
			if headerOverride != nil {
				stored.HeaderOverride = headerOverride
			}
			return nil
		}}, &tag); err != nil {
			return err
		}
	}
	return nil
}

func UpdateChannelUsedQuota(id int, quota int) {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeChannelUsedQuota, id, quota)
		return
	}
	updateChannelUsedQuota(id, quota)
}

func updateChannelUsedQuota(id int, quota int) error {
	err := DB.Model(&Channel{}).Where("id = ?", id).Update("used_quota", gorm.Expr("used_quota + ?", quota)).Error
	if err != nil {
		common.SysLog(common.LogText("failed to update channel used quota: channel_id=%d, delta_quota=%d, error=%v", id, quota, err))
	}
	return err
}

func DeleteChannelByStatus(status int64) (int64, error) {
	channelPublicationLock.Lock()
	defer channelPublicationLock.Unlock()
	var ids []int
	var deletedCount int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		query := lockForUpdate(tx.Model(&Channel{}).Select("id").Where("status = ?", status))
		if err := query.Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := pruneModelChannelPriorityTx(tx, ids); err != nil {
			return err
		}
		if err := pruneModelKeyRouteTx(tx, ids); err != nil {
			return err
		}
		if err := DeleteChannelModelFingerprintSnapshotsTx(tx, ids); err != nil {
			return err
		}
		if err := pruneChannelCheckinsTx(tx, ids); err != nil {
			return err
		}
		result := tx.Where("id IN ?", ids).Delete(&Channel{})
		deletedCount = result.RowsAffected
		return result.Error
	})
	if err != nil {
		return 0, err
	}
	if len(ids) > 0 {
		publishModelChannelPriorityDeletion(ids)
		publishModelKeyRouteDeletion(ids)
		BumpSyncTopic(SyncTopicChannels)
	}
	return deletedCount, nil
}

func DeleteDisabledChannel() (int64, error) {
	channelPublicationLock.Lock()
	defer channelPublicationLock.Unlock()
	var ids []int
	var deletedCount int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		query := lockForUpdate(tx.Model(&Channel{}).Select("id").Where("status = ? or status = ?", common.ChannelStatusAutoDisabled, common.ChannelStatusManuallyDisabled))
		if err := query.Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := pruneModelChannelPriorityTx(tx, ids); err != nil {
			return err
		}
		if err := pruneModelKeyRouteTx(tx, ids); err != nil {
			return err
		}
		if err := DeleteChannelModelFingerprintSnapshotsTx(tx, ids); err != nil {
			return err
		}
		if err := pruneChannelCheckinsTx(tx, ids); err != nil {
			return err
		}
		result := tx.Where("id IN ?", ids).Delete(&Channel{})
		deletedCount = result.RowsAffected
		return result.Error
	})
	if err != nil {
		return 0, err
	}
	if len(ids) > 0 {
		publishModelChannelPriorityDeletion(ids)
		publishModelKeyRouteDeletion(ids)
		BumpSyncTopic(SyncTopicChannels)
	}
	return deletedCount, nil
}

func GetPaginatedTags(offset int, limit int) ([]*string, error) {
	return GetPaginatedChannelTags(DB.Model(&Channel{}), offset, limit)
}

func GetPaginatedChannelTags(query *gorm.DB, offset int, limit int) ([]*string, error) {
	var tags []*string
	err := query.
		Select("DISTINCT tag").
		Where("tag is not null AND tag != ''").
		Order(clause.OrderByColumn{Column: clause.Column{Name: "tag"}}).
		Offset(offset).
		Limit(limit).
		Find(&tags).Error
	return tags, err
}

// SearchTags lists the tags matching a keyword. It exists for callers without a
// request context; request paths use SearchTagsWithContext so a cancelled client
// request also cancels this query.
func SearchTags(keyword string, group string, model string, idSort bool) ([]*string, error) {
	return searchTags(context.Background(), keyword, group, model, idSort)
}

// SearchTagsWithContext is SearchTags bound to the caller's request context.
func SearchTagsWithContext(ctx context.Context, keyword string, group string, model string, idSort bool) ([]*string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return searchTags(ctx, keyword, group, model, idSort)
}

func searchTags(ctx context.Context, keyword string, group string, model string, idSort bool) ([]*string, error) {
	var tags []*string
	modelsCol := "`models`"

	// 如果是 PostgreSQL，使用双引号
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		modelsCol = `"models"`
	}

	baseURLCol := "`base_url`"
	// 如果是 PostgreSQL，使用双引号
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		baseURLCol = `"base_url"`
	}

	order := "priority desc"
	if idSort {
		order = "id desc"
	}

	// 构造基础查询
	baseQuery := DB.WithContext(ctx).Model(&Channel{}).Omit("key")

	// 构造WHERE子句
	whereClause := "(id = ? OR name LIKE ? OR " + commonKeyCol + " = ? OR " + baseURLCol + " LIKE ?) AND " + modelsCol + " LIKE ?"
	args := []any{common.String2Int(keyword), "%" + keyword + "%", keyword, "%" + keyword + "%", "%" + model + "%"}
	baseQuery = ApplyChannelGroupFilter(baseQuery.Where(whereClause, args...), group)

	subQuery := baseQuery.
		Select("tag").
		Where("tag != ''").
		Order(order)

	err := DB.WithContext(ctx).Table("(?) as sub", subQuery).
		Select("DISTINCT tag").
		Find(&tags).Error

	if err != nil {
		return nil, err
	}

	return tags, nil
}

// NormalizeUpstreamSettings validates and normalizes only additive upstream
// properties, preserving absent/null fields and unrelated raw JSON members.
func (channel *Channel) NormalizeUpstreamSettings() error {
	if channel.Setting != nil && len(*channel.Setting) > MaxChannelSettingBytes {
		return fmt.Errorf("channel setting exceeds %d bytes", MaxChannelSettingBytes)
	}
	channelParams := &dto.ChannelSettings{}
	if channel.Setting != nil && *channel.Setting != "" {
		if err := common.UnmarshalJsonStr(*channel.Setting, channelParams); err != nil {
			return err
		}
	}
	baseURLs := slices.Clone(channelParams.BaseURLs)
	homepage := channelParams.HomepageURL
	if err := channelParams.NormalizeUpstreamURLs(); err != nil {
		return err
	}
	if (len(channelParams.BaseURLs) > 0 || channelParams.HomepageURL != "") &&
		channel.Type != constant.ChannelTypeOpenAI && channel.Type != constant.ChannelTypeAnthropic {
		return fmt.Errorf("base_urls and homepage_url are only supported for OpenAI and Anthropic channels")
	}
	if slices.Equal(baseURLs, channelParams.BaseURLs) && homepage == channelParams.HomepageURL {
		return nil
	}
	var raw map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(*channel.Setting, &raw); err != nil {
		return err
	}
	if !slices.Equal(baseURLs, channelParams.BaseURLs) {
		encoded, err := common.Marshal(channelParams.BaseURLs)
		if err != nil {
			return err
		}
		raw["base_urls"] = encoded
	}
	if homepage != channelParams.HomepageURL {
		encoded, err := common.Marshal(channelParams.HomepageURL)
		if err != nil {
			return err
		}
		raw["homepage_url"] = encoded
	}
	encoded, err := common.Marshal(raw)
	if err != nil {
		return err
	}
	if len(encoded) > MaxChannelSettingBytes {
		return fmt.Errorf("channel setting exceeds %d bytes", MaxChannelSettingBytes)
	}
	channel.Setting = common.GetPointer(string(encoded))
	return nil
}

func (channel *Channel) ValidateSettings() error {
	if channel.Setting != nil && len(*channel.Setting) > MaxChannelSettingBytes {
		return fmt.Errorf("channel setting exceeds %d bytes", MaxChannelSettingBytes)
	}
	if err := channel.NormalizeUpstreamSettings(); err != nil {
		return err
	}
	channelParams := &dto.ChannelSettings{}
	if channel.Setting != nil && *channel.Setting != "" {
		err := common.Unmarshal([]byte(*channel.Setting), channelParams)
		if err != nil {
			return err
		}
	}
	if _, err := common.ParseProxyURLStrict(channelParams.Proxy); err != nil {
		return fmt.Errorf("invalid channel proxy: %w", err)
	}
	if err := channelParams.ValidateHTTPTransport(); err != nil {
		return err
	}
	if err := channelParams.ValidateRequestLimits(); err != nil {
		return err
	}
	if err := channelParams.NormalizeEgressNodePolicy(); err != nil {
		return err
	}
	if err := common.ValidateChannelSupportedEndpoints(channel.Type, channelParams); err != nil {
		return err
	}
	channelOtherSettings := &dto.ChannelOtherSettings{}
	if channel.OtherSettings != "" {
		err := common.UnmarshalJsonStr(channel.OtherSettings, channelOtherSettings)
		if err != nil {
			return err
		}
	}
	if err := channelOtherSettings.ValidateToolLossPolicy(); err != nil {
		return err
	}
	if preset := common.GetAdvancedCustomPreset(channel.Type); preset != nil {
		channelOtherSettings.AdvancedCustom = preset
	}
	if constant.IsAdvancedCustomChannel(channel.Type) {
		if channelOtherSettings.AdvancedCustom == nil {
			return fmt.Errorf("advanced_custom is required")
		}
	}
	if channelOtherSettings.AdvancedCustom != nil {
		if err := channelOtherSettings.AdvancedCustom.Validate(); err != nil {
			return err
		}
	}
	if constant.IsAdvancedCustomChannel(channel.Type) && channelOtherSettings.UpstreamModelUpdateCheckEnabled {
		if _, ok := channelOtherSettings.AdvancedCustom.ModelListRoute(); !ok {
			return fmt.Errorf("advanced custom channels require a %s route when upstream model update checks are enabled", dto.AdvancedCustomModelListPath)
		}
	}
	return nil
}

// ModelIDCaseInsensitive resolves inheritance at admission time, not cache load.
func (channel *Channel) ModelIDCaseInsensitive() bool {
	if channel == nil {
		return false
	}
	var settings dto.ChannelSettings
	if channel.Setting != nil && *channel.Setting != "" {
		if common.UnmarshalJsonStr(*channel.Setting, &settings) != nil {
			return false
		}
	}
	if settings.ModelIDCaseInsensitive != nil {
		return *settings.ModelIDCaseInsensitive
	}
	return model_setting.GetGlobalSettings().ModelIDCaseInsensitive
}

// AdmitsModelIdentity never folds scopes, mappings, prices or upstream names.
// A resolved catalog spelling must remain configured exactly, even when the
// caller-visible name also has a legacy routing alias on another channel.
func (channel *Channel) AdmitsModelIdentity(requested, canonical string, catalogModels ...string) bool {
	if channel == nil {
		return false
	}
	if len(catalogModels) > 0 && catalogModels[0] != "" {
		if !slices.Contains(channel.GetModels(), catalogModels[0]) {
			return false
		}
	} else if !channelServesConfiguredModel(channel, canonical) {
		return false
	}
	return requested == "" || requested == canonical ||
		FoldModelIDASCII(requested) == FoldModelIDASCII(canonical) && channel.ModelIDCaseInsensitive()
}

// MergeSettingPatch preserves account-pool, model-case and egress settings for
// older clients that replace the setting object without knowing newly added
// fields. Other setting replacement semantics remain unchanged; explicit null
// restores inheritance.
func (channel *Channel) MergeSettingPatch(patch *string) error {
	if patch == nil {
		return nil
	}
	var updates map[string]json.RawMessage
	if *patch != "" {
		if err := common.UnmarshalJsonStr(*patch, &updates); err != nil {
			return err
		}
	}
	if channel.Setting == nil || *channel.Setting == "" {
		channel.Setting = patch
		return nil
	}
	var stored map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(*channel.Setting, &stored); err != nil {
		return err
	}
	if stored == nil {
		stored = make(map[string]json.RawMessage)
	}
	if updates == nil {
		updates = make(map[string]json.RawMessage)
	}
	injected := false
	if _, supplied := updates["account_pool"]; !supplied {
		if value, exists := stored["account_pool"]; exists {
			updates["account_pool"] = value
			injected = true
		}
	}
	if _, supplied := updates["model_id_case_insensitive"]; !supplied {
		if value, exists := stored["model_id_case_insensitive"]; exists {
			updates["model_id_case_insensitive"] = value
			injected = true
		}
	}
	mode, modeProvided := updates["egress_node_mode"]
	if !modeProvided || common.GetJsonType(mode) == "null" {
		if value, exists := stored["egress_node_mode"]; exists {
			updates["egress_node_mode"] = value
			mode = value
			injected = true
		}
	}
	modeValue := ""
	if common.GetJsonType(mode) == "string" {
		_ = common.Unmarshal(mode, &modeValue)
	}
	if modeValue == "" {
		if storedMode, exists := stored["egress_node_mode"]; exists {
			updates["egress_node_mode"] = storedMode
			injected = true
			if common.GetJsonType(storedMode) == "string" {
				_ = common.Unmarshal(storedMode, &modeValue)
			}
		}
	}
	if modeValue != dto.EgressNodeModeDirect {
		refs, refsProvided := updates["egress_node_refs"]
		if !refsProvided || common.GetJsonType(refs) == "null" {
			if storedRefs, exists := stored["egress_node_refs"]; exists {
				updates["egress_node_refs"] = storedRefs
				injected = true
			}
		}
	}
	if !injected {
		// Nothing from the stored setting had to be carried over, so keep the
		// client's raw object verbatim instead of re-encoding map key order.
		channel.Setting = patch
		return nil
	}
	encoded, err := common.Marshal(updates)
	if err != nil {
		return err
	}
	channel.Setting = common.GetPointer(string(encoded))
	return nil
}

func (channel *Channel) GetSetting() dto.ChannelSettings {
	setting := dto.ChannelSettings{}
	if channel.Setting != nil && *channel.Setting != "" {
		err := common.Unmarshal([]byte(*channel.Setting), &setting)
		if err != nil {
			common.SysLog(common.LogText("failed to unmarshal setting: channel_id=%d, error=%v", channel.Id, err))
			channel.Setting = nil // 清空设置以避免后续错误
			// Only the cleared column is written: the rest of this copy, its key
			// included, may be older than the stored channel.
			_ = DB.Model(&Channel{}).Where("id = ?", channel.Id).Update("setting", nil).Error
		}
	}
	return setting
}

func (channel *Channel) SetSetting(setting dto.ChannelSettings) {
	settingBytes, err := common.Marshal(setting)
	if err != nil {
		common.SysLog(common.LogText("failed to marshal setting: channel_id=%d, error=%v", channel.Id, err))
		return
	}
	channel.Setting = common.GetPointer[string](string(settingBytes))
}

func (channel *Channel) GetOtherSettings() dto.ChannelOtherSettings {
	setting := dto.ChannelOtherSettings{}
	if channel.OtherSettings != "" {
		err := common.UnmarshalJsonStr(channel.OtherSettings, &setting)
		if err != nil {
			common.SysLog(common.LogText("failed to unmarshal setting: channel_id=%d, error=%v", channel.Id, err))
			channel.OtherSettings = "{}" // 清空设置以避免后续错误
			// Only the cleared column is written, as in GetSetting.
			_ = DB.Model(&Channel{}).Where("id = ?", channel.Id).Update("settings", channel.OtherSettings).Error
		}
	}
	if preset := common.GetAdvancedCustomPreset(channel.Type); preset != nil {
		setting.AdvancedCustom = preset
	}
	return setting
}

func (channel *Channel) SetOtherSettings(setting dto.ChannelOtherSettings) {
	settingBytes, err := common.Marshal(setting)
	if err != nil {
		common.SysLog(common.LogText("failed to marshal setting: channel_id=%d, error=%v", channel.Id, err))
		return
	}
	channel.OtherSettings = string(settingBytes)
}

func (channel *Channel) GetParamOverride() map[string]any {
	paramOverride := make(map[string]any)
	if channel.ParamOverride != nil && *channel.ParamOverride != "" {
		err := common.Unmarshal([]byte(*channel.ParamOverride), &paramOverride)
		if err != nil {
			common.SysLog(common.LogText("failed to unmarshal param override: channel_id=%d, error=%v", channel.Id, err))
		}
	}
	return paramOverride
}

func (channel *Channel) GetHeaderOverride() map[string]any {
	headerOverride := make(map[string]any)
	if channel.HeaderOverride != nil && *channel.HeaderOverride != "" {
		err := common.Unmarshal([]byte(*channel.HeaderOverride), &headerOverride)
		if err != nil {
			common.SysLog(common.LogText("failed to unmarshal header override: channel_id=%d, error=%v", channel.Id, err))
		}
	}
	return headerOverride
}

func GetChannelsByIds(ids []int) ([]*Channel, error) {
	var channels []*Channel
	err := DB.Where("id in (?)", ids).Find(&channels).Error
	return channels, err
}

// GetChannelConcurrencySettings reads only the fields needed by the live
// dashboard sampler, avoiding channel credentials and large key metadata on
// each refresh.
func GetChannelConcurrencySettings(ids []int) ([]*Channel, error) {
	var channels []*Channel
	err := DB.Select("id", "setting").Where("id IN ?", ids).Find(&channels).Error
	return channels, err
}

func BatchSetChannelTag(ids []int, tag *string) error {
	// 开启事务
	tx := DB.Begin()
	if tx.Error != nil {
		return tx.Error
	}

	// 更新标签
	err := tx.Model(&Channel{}).Where("id in (?)", ids).Update("tag", tag).Error
	if err != nil {
		tx.Rollback()
		return err
	}

	// Read our uncommitted tag changes before rebuilding abilities.
	var channels []*Channel
	err = tx.Where("id in (?)", ids).Find(&channels).Error
	if err != nil {
		tx.Rollback()
		return err
	}

	for _, channel := range channels {
		err = channel.UpdateAbilities(tx)
		if err != nil {
			tx.Rollback()
			return err
		}
	}

	// 提交事务
	if err = tx.Commit().Error; err != nil {
		return err
	}
	BumpSyncTopic(SyncTopicChannels)
	return nil
}

// CountAllChannels returns total channels in DB
func CountAllChannels() (int64, error) {
	var total int64
	err := DB.Model(&Channel{}).Count(&total).Error
	return total, err
}

// CountAllTags returns number of non-empty distinct tags
func CountAllTags() (int64, error) {
	return CountChannelTags(DB.Model(&Channel{}))
}

func CountChannelTags(query *gorm.DB) (int64, error) {
	var total int64
	err := query.Where("tag is not null AND tag != ''").Distinct("tag").Count(&total).Error
	return total, err
}

// Get channels of specified type with pagination
func GetChannelsByType(startIdx int, num int, idSort bool, channelType int) ([]*Channel, error) {
	var channels []*Channel
	order := "priority desc"
	if idSort {
		order = "id desc"
	}
	err := DB.Where("type = ?", channelType).Order(order).Limit(num).Offset(startIdx).Omit("key").Find(&channels).Error
	return channels, err
}

// Count channels of specific type
func CountChannelsByType(channelType int) (int64, error) {
	var count int64
	err := DB.Model(&Channel{}).Where("type = ?", channelType).Count(&count).Error
	return count, err
}

// Return map[type]count for all channels
func CountChannelsGroupByType() (map[int64]int64, error) {
	type result struct {
		Type  int64 `gorm:"column:type"`
		Count int64 `gorm:"column:count"`
	}
	var results []result
	err := DB.Model(&Channel{}).Select("type, count(*) as count").Group("type").Find(&results).Error
	if err != nil {
		return nil, err
	}
	counts := make(map[int64]int64)
	for _, r := range results {
		counts[r.Type] = r.Count
	}
	return counts, nil
}
