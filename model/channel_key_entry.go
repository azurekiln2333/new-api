package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// channelKeyEntryProjectionChunk bounds an IN list so a large channel set still
// uses many small, indexed queries instead of one oversized list that SQLite's
// bound-parameter limit would reject. The chunk size is constant, so the number
// of queries scales linearly with the channel count but stays valid on every
// supported engine.
const channelKeyEntryProjectionChunk = 200

// ProjectChannelKeyEntries loads the active allocations of the given channels
// in bounded chunks and applies the same projection AfterFind applies per row.
// A reader that loads many channels calls it with the query's transaction so a
// page or a full reload costs a small constant per chunk instead of one query
// per channel. omitKey mirrors the key column omission: the projection derives
// Key from the allocation rows, so a reader that did not select the key column
// clears it again here.
func ProjectChannelKeyEntries(tx *gorm.DB, ctx context.Context, channels []*Channel, omitKey bool) error {
	ids := make([]int, 0, len(channels))
	needs := make([]*Channel, 0, len(channels))
	for _, channel := range channels {
		if channel != nil && channel.Id > 0 && channel.ChannelInfo.KeyEntryRevision != 0 {
			ids = append(ids, channel.Id)
			needs = append(needs, channel)
		}
	}
	if len(needs) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if tx == nil {
		tx = DB
	}
	// NewDB strips the caller's model/where/limit clauses so the projection is a
	// plain channel_key_entries read on the caller's connection, and Context
	// keeps request cancellation and any transaction visible to it.
	scope := tx.Session(&gorm.Session{NewDB: true, Context: ctx})
	byChannel := make(map[int][]ChannelKeyEntry, len(needs))
	for chunk := range slices.Chunk(ids, channelKeyEntryProjectionChunk) {
		var entries []ChannelKeyEntry
		if err := scope.
			Where("retired_at = 0 AND channel_id IN ?", chunk).
			Order("channel_id, position, id").
			Find(&entries).Error; err != nil {
			return err
		}
		for i := range entries {
			byChannel[entries[i].ChannelId] = append(byChannel[entries[i].ChannelId], entries[i])
		}
	}
	for _, channel := range needs {
		if err := channel.applyKeyEntryProjection(byChannel[channel.Id]); err != nil {
			return err
		}
		if omitKey {
			channel.Key = ""
		}
	}
	return nil
}

// ChannelKeyEntry is authoritative after the channel's allocation migration.
// A credential is not an allocation identity; duplicate static credentials have
// distinct rows, permissions, revisions and retained budget history.
type ChannelKeyEntry struct {
	Id                    int64  `json:"id,string" gorm:"primaryKey;autoIncrement"`
	ChannelId             int    `json:"channel_id" gorm:"not null;index:idx_channel_key_entries_order,priority:1"`
	Position              int    `json:"position" gorm:"not null;index:idx_channel_key_entries_order,priority:2"`
	Key                   string `json:"-" gorm:"type:text;not null"`
	CredentialRef         string `json:"-" gorm:"type:varchar(255);not null;default:''"`
	BoundUserId           int    `json:"bound_user_id" gorm:"not null;default:0"`
	ScopeMode             string `json:"scope_mode" gorm:"type:varchar(16);not null;default:'all'"`
	UpstreamProtocol      string `json:"upstream_protocol" gorm:"type:varchar(16);not null;default:'inherit'"`
	Models                string `json:"-" gorm:"type:text;not null"`
	ModelMapping          string `json:"-" gorm:"type:text"`
	ModelMappingMode      string `json:"model_mapping_mode" gorm:"type:varchar(16)"`
	Name                  string `json:"name" gorm:"type:text"`
	Remark                string `json:"remark" gorm:"type:text"`
	MaxConcurrentRequests *int   `json:"max_concurrent_requests"`
	Priority              *int64 `json:"priority" gorm:"type:bigint"`
	Weight                *uint  `json:"weight" gorm:"type:bigint"`
	Status                int    `json:"status" gorm:"not null;default:1"`
	DisabledReason        string `json:"disabled_reason,omitempty" gorm:"type:text"`
	DisabledTime          int64  `json:"disabled_time,omitempty" gorm:"not null;default:0"`
	ConfigRevision        int64  `json:"config_revision" gorm:"not null;default:1"`
	RetiredAt             int64  `json:"retired_at" gorm:"not null;default:0"`
	MergedIntoId          int64  `json:"merged_into_id,string" gorm:"not null;default:0"`
	CreatedTime           int64  `json:"created_time" gorm:"not null;default:0"`
	UpdatedTime           int64  `json:"updated_time" gorm:"not null;default:0"`
}

func (ChannelKeyEntry) TableName() string { return "channel_key_entries" }

const ChannelKeyAllocationTable = "channel_key_entries"

var (
	ErrChannelKeyEntriesAmbiguous   = errors.New("channel key entries are ambiguous for this edit")
	ErrChannelKeyEntryNotFound      = errors.New("channel key allocation not found")
	ErrChannelKeyEntryRevisionStale = errors.New("channel key allocation revision is stale")
	ErrChannelAllocationsInactive   = errors.New("channel allocation budgets are not activated")
)

// SetName preserves an independent display name under the same portable text
// constraints as Remark, including intentional whitespace and empty strings.
func (entry *ChannelKeyEntry) SetName(name string) error {
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 255 || strings.ContainsRune(name, '\x00') {
		return common.NewMessage("Invalid parameters")
	}
	entry.Name = name
	return nil
}

// SetRemark uses the channel memo's 255-character limit without trimming away
// intentional whitespace. NUL is not portable to PostgreSQL text columns.
func (entry *ChannelKeyEntry) SetRemark(remark string) error {
	if !utf8.ValidString(remark) || utf8.RuneCountInString(remark) > 255 || strings.ContainsRune(remark, '\x00') {
		return common.NewMessage("Invalid parameters")
	}
	entry.Remark = remark
	return nil
}

func (entry *ChannelKeyEntry) KeyModels() []string {
	var result []string
	if entry.Models != "" && common.UnmarshalJsonStr(entry.Models, &result) != nil {
		return []string{}
	}
	return result
}
func (entry *ChannelKeyEntry) SetKeyModels(models []string) error {
	normalized := make([]string, 0, len(models))
	for _, name := range models {
		name = strings.TrimSpace(name)
		if name != "" && !slices.Contains(normalized, name) {
			normalized = append(normalized, name)
		}
	}
	slices.Sort(normalized)
	encoded, err := common.Marshal(normalized)
	if err != nil {
		return err
	}
	entry.Models = string(encoded)
	entry.ScopeMode = "all"
	if len(normalized) > 0 {
		entry.ScopeMode = "allowlist"
	}
	return nil
}

const (
	KeyModelMappingInherit = "inherit"
	KeyModelMappingOverlay = "overlay"
	KeyModelMappingReplace = "replace"
)

// NormalizeKeyModelMappingMode derives only legacy missing modes. Unknown modes
// never fall back to inheritance or overlay.
func NormalizeKeyModelMappingMode(mode, raw string) (string, error) {
	switch mode {
	case KeyModelMappingInherit, KeyModelMappingOverlay, KeyModelMappingReplace:
		return mode, nil
	case "":
		normalized, err := normalizeKeyModelMapping(raw)
		if err != nil {
			return "", err
		}
		if normalized == "" {
			return KeyModelMappingInherit, nil
		}
		return KeyModelMappingOverlay, nil
	default:
		return "", errors.New("Invalid key model mapping")
	}
}

// Bounded JSON objects retain exact model-ID spelling. Empty input represents
// an empty map; the mode determines whether it inherits or disables mapping.
func normalizeKeyModelMapping(raw string) (string, error) {
	invalid := errors.New("Invalid key model mapping")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > 65536 || !strings.HasPrefix(raw, "{") {
		return "", invalid
	}
	var mapping map[string]string
	if common.UnmarshalJsonStr(raw, &mapping) != nil || mapping == nil || len(mapping) > 256 {
		return "", invalid
	}
	for source, target := range mapping {
		if source == "" || target == "" || len(source) > 256 || len(target) > 256 ||
			source != strings.TrimSpace(source) || target != strings.TrimSpace(target) ||
			strings.ContainsAny(source+target, "\x00\r\n") {
			return "", invalid
		}
	}
	if len(mapping) == 0 {
		return "", nil
	}
	// Mapping row order is administrator-authored (including explicit A-Z).
	// Validate with the shared codec above, then retain that order while using
	// common.Marshal for JSON string encoding and canonical values. Duplicate
	// object keys collapse to the same last value as the decoded mapping.
	var encoded strings.Builder
	encoded.WriteByte('{')
	seen := make(map[string]bool, len(mapping))
	var encodeErr error
	gjson.Parse(raw).ForEach(func(key, _ gjson.Result) bool {
		source := key.String()
		if seen[source] {
			return true
		}
		keyJSON, err := common.Marshal(source)
		if err != nil {
			encodeErr = err
			return false
		}
		valueJSON, err := common.Marshal(mapping[source])
		if err != nil {
			encodeErr = err
			return false
		}
		if len(seen) > 0 {
			encoded.WriteByte(',')
		}
		seen[source] = true
		encoded.Write(keyJSON)
		encoded.WriteByte(':')
		encoded.Write(valueJSON)
		return true
	})
	if encodeErr != nil {
		return "", encodeErr
	}
	encoded.WriteByte('}')
	return encoded.String(), nil
}

// SetModelMapping validates the map actually used. Omitting mode preserves the
// legacy overlay / clear-to-inherit mutation contract.
func (entry *ChannelKeyEntry) SetModelMapping(raw string, channel *Channel, modes ...string) error {
	normalized, err := normalizeKeyModelMapping(raw)
	if err != nil {
		return err
	}
	mode := ""
	if len(modes) > 0 {
		mode = modes[0]
		if mode == "" {
			return errors.New("Invalid key model mapping")
		}
	}
	mode, err = NormalizeKeyModelMappingMode(mode, normalized)
	if err != nil {
		return err
	}
	if mode == KeyModelMappingInherit {
		normalized = ""
	}
	candidate := *channel
	candidate.ChannelInfo.MultiKeyModelMappings = map[int]string{0: normalized}
	candidate.ChannelInfo.MultiKeyModelMappingModes = map[int]string{0: mode}
	merged, err := candidate.GetModelMappingForKey(0)
	if err != nil {
		return errors.New("Invalid key model mapping")
	}
	var mapping map[string]string
	if merged != "" && common.UnmarshalJsonStr(merged, &mapping) != nil {
		return errors.New("Invalid key model mapping")
	}
	for source := range mapping {
		if _, ok := candidate.RoutingUpstreamModelNameForKey(0, source); !ok {
			return errors.New("Invalid key model mapping")
		}
	}
	entry.ModelMapping = normalized
	entry.ModelMappingMode = mode
	return nil
}

func credentialRefFor(key string) string {
	if credential, ok := jsplugin.ParseCredential(strings.TrimSpace(key)); ok && credential.AccountID != "" {
		return credential.Plugin + ":" + credential.AccountID
	}
	return ""
}
func allocationKeyList(channel *Channel) []string {
	if !channel.ChannelInfo.IsMultiKey {
		if channel.Key == "" {
			return nil
		}
		return []string{channel.Key}
	}
	return channel.GetKeys()
}
func ChannelHasDuplicateCredentials(channel *Channel) bool {
	seen := map[string]bool{}
	for _, key := range allocationKeyList(channel) {
		if seen[key] {
			return true
		}
		seen[key] = true
	}
	return false
}
func hasPrefixKeys(submitted, stored []string) bool {
	return len(submitted) >= len(stored) && slices.Equal(submitted[:len(stored)], stored)
}
func channelInfoChanged(before []byte, after ChannelInfo) bool {
	next, err := common.Marshal(after)
	return err != nil || string(next) != string(before)
}

// channelKeyProjectionChanged reports whether a ChannelInfo edit can change
// what the allocation rows project. The authorization epoch is channel-level
// and never changes a row, so a status or transport edit that only advances it
// must not rewrite every Key or bump KeyEntryRevision.
func channelKeyProjectionChanged(before []byte, after ChannelInfo) bool {
	if !channelInfoChanged(before, after) {
		return false
	}
	var previous ChannelInfo
	if err := common.Unmarshal(before, &previous); err != nil {
		return true
	}
	projection := func(info ChannelInfo) (string, bool) {
		info.AuthorizationEpoch = 0
		encoded, err := common.Marshal(info)
		return string(encoded), err == nil
	}
	previousProjection, previousOK := projection(previous)
	afterProjection, afterOK := projection(after)
	return !previousOK || !afterOK || previousProjection != afterProjection
}
func nextKeyEntryRevision(revision int64) int64 { return revision + 1 }
func formatKeyEntryID(id int64) string          { return strconv.FormatInt(id, 10) }
func (channel *Channel) ChannelKeyEntryIDsAsStrings() []string {
	ids := make([]string, len(channel.KeyEntryIDs))
	for i, id := range channel.KeyEntryIDs {
		ids[i] = formatKeyEntryID(id)
	}
	return ids
}
func entryIDsOf(entries []ChannelKeyEntry) []int64 {
	ids := make([]int64, len(entries))
	for i := range entries {
		ids[i] = entries[i].Id
	}
	return ids
}
func entryRevisionsOf(entries []ChannelKeyEntry) []int64 {
	ids := make([]int64, len(entries))
	for i := range entries {
		ids[i] = entries[i].ConfigRevision
	}
	return ids
}

// loadActiveChannelKeyEntries reads every active allocation of one channel.
func loadActiveChannelKeyEntries(tx *gorm.DB, channelID int) ([]ChannelKeyEntry, error) {
	var entries []ChannelKeyEntry
	err := tx.Where("channel_id = ? AND retired_at = 0", channelID).Order("position, id").Find(&entries).Error
	return entries, err
}

// GetChannelKeyAllocationsForConcurrency reads only stable IDs and the
// independent concurrency override of each active allocation for the bounded
// dashboard batch. It never selects credentials or key text.
func GetChannelKeyAllocationsForConcurrency(channelIDs []int) (map[int][]ChannelKeyEntry, error) {
	result := make(map[int][]ChannelKeyEntry, len(channelIDs))
	if len(channelIDs) == 0 {
		return result, nil
	}
	for chunk := range slices.Chunk(channelIDs, channelKeyEntryProjectionChunk) {
		var entries []ChannelKeyEntry
		err := DB.Session(&gorm.Session{NewDB: true, Context: context.Background()}).
			Select("id", "channel_id", "position", "max_concurrent_requests", "status").
			Where("channel_id IN ? AND retired_at = 0", chunk).
			Order("channel_id, position, id").Find(&entries).Error
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			result[entry.ChannelId] = append(result[entry.ChannelId], entry)
		}
	}
	return result, nil
}

// projectChannelKeyEntriesKey marks a query context whose bulk reader owns the
// allocation projection, so AfterFind does not run the per-row query.
type projectChannelKeyEntriesKey struct{}

// WithBatchedChannelKeyEntries marks ctx so AfterFind defers to
// ProjectChannelKeyEntries for a bulk channel read.
func WithBatchedChannelKeyEntries(ctx context.Context) context.Context {
	return context.WithValue(ctx, projectChannelKeyEntriesKey{}, true)
}

// BatchedChannelKeyEntries reports whether ctx was produced by
// WithBatchedChannelKeyEntries. It lets callers tell an allocation-projected
// read apart from a plain channel row load.
func BatchedChannelKeyEntries(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	marked, _ := ctx.Value(projectChannelKeyEntriesKey{}).(bool)
	return marked
}
func ChannelKeyEntryByID(channelID int, id int64) (*ChannelKeyEntry, error) {
	var entry ChannelKeyEntry
	if err := DB.Where("channel_id = ? AND id = ? AND retired_at = 0", channelID, id).First(&entry).Error; err != nil {
		return nil, ErrChannelKeyEntryNotFound
	}
	return &entry, nil
}

// applyKeyEntryProjection never changes a revision or writes the database.
func (channel *Channel) applyKeyEntryProjection(entries []ChannelKeyEntry) error {
	keys := make([]string, 0, len(entries))
	channel.KeyEntryNames = make(map[int64]string, len(entries))
	channel.KeyEntryRemarks = make(map[int64]string, len(entries))
	channel.KeyEntryConcurrentRequests = make(map[int64]*int, len(entries))
	channel.KeyEntryPriorities = make(map[int64]*int64, len(entries))
	channel.KeyEntryWeights = make(map[int64]*uint, len(entries))
	info := &channel.ChannelInfo
	info.MultiKeyModels = nil
	info.MultiKeyModelMappings = nil
	info.MultiKeyModelMappingModes = nil
	info.MultiKeyScopeModes = nil
	info.MultiKeyUpstreamProtocols = nil
	info.MultiKeyUsers = nil
	info.MultiKeyStatusList = nil
	info.MultiKeyDisabledReason = nil
	info.MultiKeyDisabledTime = nil
	for i := range entries {
		entry := &entries[i]
		if entry.Id > 0 {
			channel.KeyEntryNames[entry.Id] = entry.Name
			channel.KeyEntryRemarks[entry.Id] = entry.Remark
			if entry.MaxConcurrentRequests != nil {
				limit := *entry.MaxConcurrentRequests
				channel.KeyEntryConcurrentRequests[entry.Id] = &limit
			}
			if entry.Priority != nil {
				priority := *entry.Priority
				channel.KeyEntryPriorities[entry.Id] = &priority
			}
			if entry.Weight != nil {
				weight := *entry.Weight
				channel.KeyEntryWeights[entry.Id] = &weight
			}
		}
		protocol, err := dto.NormalizeChannelUpstreamProtocol(entry.UpstreamProtocol)
		if err != nil {
			return err
		}
		if protocol != dto.ChannelUpstreamProtocolInherit {
			if info.MultiKeyUpstreamProtocols == nil {
				info.MultiKeyUpstreamProtocols = make(map[int]string)
			}
			info.MultiKeyUpstreamProtocols[i] = protocol
		}
		mode, err := NormalizeKeyModelMappingMode(entry.ModelMappingMode, entry.ModelMapping)
		if err != nil {
			return err
		}
		if info.MultiKeyModelMappingModes == nil {
			info.MultiKeyModelMappingModes = make(map[int]string)
		}
		info.MultiKeyModelMappingModes[i] = mode
		keys = append(keys, entry.Key)
		if entry.ModelMapping != "" {
			if info.MultiKeyModelMappings == nil {
				info.MultiKeyModelMappings = map[int]string{}
			}
			info.MultiKeyModelMappings[i] = entry.ModelMapping
		}
		models := entry.KeyModels()
		if entry.ScopeMode == "allowlist" || (entry.ScopeMode == "all" && len(models) > 0) {
			if info.MultiKeyScopeModes == nil {
				info.MultiKeyScopeModes = map[int]string{}
			}
			info.MultiKeyScopeModes[i] = entry.ScopeMode
		}
		if len(models) > 0 {
			if info.MultiKeyModels == nil {
				info.MultiKeyModels = map[int][]string{}
			}
			info.MultiKeyModels[i] = models
		}
		if entry.BoundUserId > 0 {
			if info.MultiKeyUsers == nil {
				info.MultiKeyUsers = map[int]int{}
			}
			info.MultiKeyUsers[i] = entry.BoundUserId
		}
		if entry.Status != common.ChannelStatusEnabled {
			if info.MultiKeyStatusList == nil {
				info.MultiKeyStatusList = map[int]int{}
			}
			info.MultiKeyStatusList[i] = entry.Status
			if entry.DisabledReason != "" {
				if info.MultiKeyDisabledReason == nil {
					info.MultiKeyDisabledReason = map[int]string{}
				}
				info.MultiKeyDisabledReason[i] = entry.DisabledReason
			}
			if entry.DisabledTime != 0 {
				if info.MultiKeyDisabledTime == nil {
					info.MultiKeyDisabledTime = map[int]int64{}
				}
				info.MultiKeyDisabledTime[i] = entry.DisabledTime
			}
		}
	}
	channel.Key = ""
	if info.IsMultiKey {
		channel.Key = strings.Join(keys, "\n")
		info.MultiKeySize = len(keys)
	} else if len(keys) > 0 {
		channel.Key = keys[0]
	}
	channel.Keys = nil
	channel.KeyEntryIDs = entryIDsOf(entries)
	channel.KeyEntryRevisions = entryRevisionsOf(entries)
	channel.KeyEntryIDStrings = channel.ChannelKeyEntryIDsAsStrings()
	if info.MultiKeyPollingIndex >= len(keys) {
		info.MultiKeyPollingIndex = 0
	}
	return nil
}

// AfterFind derives the legacy projection from rows, rather than trusting a
// stale compatibility JSON document. A zero marker is a pre-migration row.
//
// A reader that loads many channels disables the hook and calls
// ProjectChannelKeyEntries once for the whole result set, so the projection
// costs one query per page/reload instead of one per channel.
func (channel *Channel) AfterFind(tx *gorm.DB) error {
	if tx.Statement != nil && tx.Statement.Context != nil {
		if _, batched := tx.Statement.Context.Value(projectChannelKeyEntriesKey{}).(bool); batched {
			return nil
		}
	}
	if channel.ChannelInfo.KeyEntryRevision == 0 {
		return nil
	}
	entries, err := loadActiveChannelKeyEntries(tx.Session(&gorm.Session{NewDB: true, Logger: logger.Discard}), channel.Id)
	if err != nil {
		return err
	}
	if err := channel.applyKeyEntryProjection(entries); err != nil {
		return err
	}
	if slices.Contains(tx.Statement.Omits, "key") {
		channel.Key = ""
	}
	return nil
}
func AttachChannelKeyEntries(channels []*Channel) { // compatibility caller; AfterFind owns hydration
	for _, channel := range channels {
		if channel != nil {
			channel.KeyEntryIDStrings = channel.ChannelKeyEntryIDsAsStrings()
		}
	}
}
func syncKeyEntryAttributesFromProjection(entries []ChannelKeyEntry, channel *Channel) bool {
	changed := false
	for i := range entries {
		entry := &entries[i]
		before := *entry
		// Mapping and its mode stay on the stable row, like protocol, Name
		// and Remark; legacy index projections cannot overwrite those policies.
		entry.BoundUserId = channel.ChannelInfo.MultiKeyUsers[i]
		_ = entry.SetKeyModels(channel.ChannelInfo.MultiKeyModels[i])
		if mode := channel.ChannelInfo.MultiKeyScopeModes[i]; mode != "" {
			entry.ScopeMode = mode
		}
		entry.Status = common.ChannelStatusEnabled
		if value, ok := channel.ChannelInfo.MultiKeyStatusList[i]; ok {
			entry.Status = value
		}
		entry.DisabledReason = channel.ChannelInfo.MultiKeyDisabledReason[i]
		entry.DisabledTime = channel.ChannelInfo.MultiKeyDisabledTime[i]
		if entry.Status == common.ChannelStatusEnabled {
			entry.DisabledReason = ""
			entry.DisabledTime = 0
		}
		if !reflect.DeepEqual(before, *entry) {
			entry.ConfigRevision++
			changed = true
		}
	}
	return changed
}
func persistKeyEntries(tx *gorm.DB, channel *Channel, entries, retired []ChannelKeyEntry) error {
	now := common.GetTimestamp()
	managed := map[string]bool{}
	for i := range entries {
		entry := &entries[i]
		protocol, err := dto.NormalizeChannelUpstreamProtocol(entry.UpstreamProtocol)
		if err != nil {
			return err
		}
		if protocol != dto.ChannelUpstreamProtocolInherit && channel.Type != constant.ChannelTypeOpenAI && channel.Type != constant.ChannelTypeAnthropic {
			return errors.New("upstream_protocol is only supported for OpenAI and Anthropic channels")
		}
		entry.UpstreamProtocol = protocol
		entry.ChannelId = channel.Id
		entry.Position = i
		entry.UpdatedTime = now
		if entry.ScopeMode == "" {
			entry.ScopeMode = "all"
		}
		if entry.Models == "" {
			entry.Models = "[]"
		}
		if entry.ScopeMode != "all" && entry.ScopeMode != "allowlist" {
			return errors.New("invalid channel key model scope")
		}
		// Legacy bulk creation can retain an empty middle line. Keep its
		// position for index-based metadata and never choose it for a request.
		if strings.TrimSpace(entry.Key) == "" && channel.ChannelInfo.IsMultiKey {
			entry.Status = common.ChannelStatusManuallyDisabled
		}
		normalizedMapping, err := normalizeKeyModelMapping(entry.ModelMapping)
		if err != nil {
			return err
		}
		entry.ModelMapping = normalizedMapping
		// Validate without storing the derived mode: an empty legacy mode keeps
		// deriving from the saved mapping, so only an explicit mapping action
		// freezes inherit/overlay/replace on the row.
		if _, err := NormalizeKeyModelMappingMode(entry.ModelMappingMode, normalizedMapping); err != nil {
			return err
		}
		if err := entry.SetName(entry.Name); err != nil {
			return err
		}
		if err := entry.SetRemark(entry.Remark); err != nil {
			return err
		}
		if entry.MaxConcurrentRequests != nil && (*entry.MaxConcurrentRequests < 0 || *entry.MaxConcurrentRequests > dto.MaxChannelConcurrentRequests) {
			return common.NewMessage("Invalid parameters")
		}
		if entry.Priority != nil && (*entry.Priority < -maxSortablePriority || *entry.Priority > maxSortablePriority) {
			return common.NewMessage("Invalid parameters")
		}
		if entry.Weight != nil && *entry.Weight > MaxKeyRoutingWeight {
			return common.NewMessage("Invalid parameters")
		}
		entry.CredentialRef = credentialRefFor(entry.Key)
		if entry.CredentialRef != "" {
			if managed[entry.CredentialRef] {
				return errors.New("managed credential allocations must be unique")
			}
			managed[entry.CredentialRef] = true
		}
		if entry.Id == 0 {
			entry.CreatedTime = now
			entry.ConfigRevision = 1
			if entry.Status == 0 {
				entry.Status = common.ChannelStatusEnabled
			}
			if err := tx.Create(entry).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Model(&ChannelKeyEntry{}).Where("id = ? AND channel_id = ? AND retired_at = 0", entry.Id, channel.Id).Select("position", "key", "credential_ref", "bound_user_id", "scope_mode", "upstream_protocol", "models", "model_mapping", "model_mapping_mode", "name", "remark", "max_concurrent_requests", "priority", "weight", "status", "disabled_reason", "disabled_time", "config_revision", "updated_time").Updates(entry).Error; err != nil {
				return err
			}
		}
	}
	for _, entry := range retired {
		if entry.Id > 0 {
			if err := tx.Model(&ChannelKeyEntry{}).Where("id = ? AND channel_id = ? AND retired_at = 0", entry.Id, channel.Id).Updates(map[string]any{"retired_at": now, "merged_into_id": entry.MergedIntoId, "config_revision": entry.ConfigRevision + 1, "updated_time": now}).Error; err != nil {
				return err
			}
			delete(channel.ChannelInfo.KeyConcurrencyGroups, strconv.FormatInt(entry.Id, 10))
		}
	}
	// A membership must never outlive its allocation: the projection is the
	// authoritative surviving set, so prune any orphaned reference here rather
	// than failing a strict document validation on the next write.
	if len(channel.ChannelInfo.KeyConcurrencyGroups) > 0 {
		surviving := make(map[int64]bool, len(entries))
		for i := range entries {
			surviving[entries[i].Id] = true
		}
		for rawID := range channel.ChannelInfo.KeyConcurrencyGroups {
			if id, err := strconv.ParseInt(rawID, 10, 64); err != nil || !surviving[id] {
				delete(channel.ChannelInfo.KeyConcurrencyGroups, rawID)
			}
		}
	}
	if len(channel.ChannelInfo.KeyConcurrencyGroups) == 0 {
		channel.ChannelInfo.KeyConcurrencyGroups = nil
	}
	channel.ChannelInfo.KeyEntryRevision++
	if err := channel.applyKeyEntryProjection(entries); err != nil {
		return err
	}
	return markChannelCapacityPolicyPendingTx(tx, channel)
}

type KeyEdit struct{ Replace bool }

// planKeyEdit accepts provable append/unique legacy edits only. Identical text
// occurrences are never reassigned to another surviving allocation.
func planKeyEdit(entries []ChannelKeyEntry, submitted []string, edit KeyEdit) ([]ChannelKeyEntry, []ChannelKeyEntry, error) {
	old := make([]string, len(entries))
	for i := range entries {
		old[i] = entries[i].Key
	}
	if slices.Equal(old, submitted) {
		return entries, nil, nil
	}
	if !edit.Replace && hasPrefixKeys(submitted, old) {
		result := slices.Clone(entries)
		for _, key := range submitted[len(old):] {
			result = append(result, ChannelKeyEntry{Key: key, Status: common.ChannelStatusEnabled})
		}
		return result, nil, nil
	}
	// A plugin may refresh one credential beside identical static keys. Its
	// account identity and unchanged neighbors prove which allocation changed.
	if len(entries) == len(submitted) {
		rotated := slices.Clone(entries)
		preservesPositions := true
		for i, key := range submitted {
			if key == old[i] {
				continue
			}
			if ref := credentialRefFor(old[i]); ref == "" || ref != credentialRefFor(key) {
				preservesPositions = false
				break
			}
			rotated[i].Key = key
			rotated[i].ConfigRevision++
		}
		if preservesPositions {
			return rotated, nil, nil
		}
	}
	counts := map[string]int{}
	for _, key := range old {
		counts[key]++
		if counts[key] > 1 {
			return nil, nil, ErrChannelKeyEntriesAmbiguous
		}
	}
	counts = map[string]int{}
	for _, key := range submitted {
		counts[key]++
		if counts[key] > 1 {
			return nil, nil, ErrChannelKeyEntriesAmbiguous
		}
	}
	if len(entries) == 1 && len(submitted) == 1 {
		entry := entries[0]
		entry.Key = submitted[0]
		entry.ConfigRevision++
		return []ChannelKeyEntry{entry}, nil, nil
	}
	byKey := map[string]ChannelKeyEntry{}
	for _, entry := range entries {
		byKey[entry.Key] = entry
	}
	result := make([]ChannelKeyEntry, 0, len(submitted))
	for _, key := range submitted {
		if entry, ok := byKey[key]; ok {
			result = append(result, entry)
			delete(byKey, key)
		} else {
			result = append(result, ChannelKeyEntry{Key: key, Status: common.ChannelStatusEnabled})
		}
	}
	var retired []ChannelKeyEntry
	for _, entry := range entries {
		if _, ok := byKey[entry.Key]; ok {
			retired = append(retired, entry)
		}
	}
	return result, retired, nil
}

// This pre-rollout fallback consults the same transaction, never global DB:
// a single-connection pool must not deadlock while checking schema readiness.
func requireInactiveAllocationSchemaTx(tx *gorm.DB) error {
	var marker Option
	err := tx.Where(map[string]any{"key": "internal.channel_budget.active_v1"}).First(&marker).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if marker.Value == "1" || common.GetEnvOrDefaultBool("CHANNEL_BUDGET_ENABLED", false) {
		return errors.New("channel allocation schema is unavailable")
	}
	return nil
}

// AppendChannelKeyEntryTx inserts one new active allocation and returns it with
// its generated ID. A caller that must reference that ID inside the same
// transaction (concurrency group membership) needs the row before
// persistKeyEntries runs, which only assigns IDs after the mutation closure
// returns. Position is a placeholder here; persistKeyEntries rewrites it from
// the caller's entry order before commit.
func AppendChannelKeyEntryTx(tx *gorm.DB, channel *Channel, entry *ChannelKeyEntry, position int) error {
	now := common.GetTimestamp()
	entry.ChannelId = channel.Id
	entry.Position = position
	entry.CreatedTime = now
	entry.UpdatedTime = now
	if entry.ConfigRevision == 0 {
		entry.ConfigRevision = 1
	}
	if entry.Status == 0 {
		entry.Status = common.ChannelStatusEnabled
	}
	if entry.ScopeMode == "" {
		entry.ScopeMode = "all"
	}
	if entry.Models == "" {
		entry.Models = "[]"
	}
	entry.CredentialRef = credentialRefFor(entry.Key)
	return tx.Create(entry).Error
}

func CreateChannelKeyEntries(tx *gorm.DB, channel *Channel) error {
	if channel.ChannelInfo.KeyEntryRevision == 0 && !tx.Migrator().HasTable(&ChannelKeyEntry{}) {
		return requireInactiveAllocationSchemaTx(tx)

	}
	if channel.ChannelInfo.KeyEntryRevision > 0 {
		return nil
	}
	entries := make([]ChannelKeyEntry, 0)
	for i, key := range allocationKeyList(channel) {
		status := common.ChannelStatusEnabled
		if value, ok := channel.ChannelInfo.MultiKeyStatusList[i]; ok {
			status = value
		}
		entry := ChannelKeyEntry{Key: key, BoundUserId: channel.ChannelInfo.MultiKeyUsers[i], ModelMapping: channel.ChannelInfo.MultiKeyModelMappings[i], ModelMappingMode: channel.ChannelInfo.MultiKeyModelMappingModes[i], Status: status, DisabledReason: channel.ChannelInfo.MultiKeyDisabledReason[i], DisabledTime: channel.ChannelInfo.MultiKeyDisabledTime[i], UpstreamProtocol: channel.KeyUpstreamProtocol(i)}
		// Internal channel copies retain source IDs until new rows are created.
		// Legacy rows have no Name projection and therefore start empty.
		entry.Name = channel.KeyEntryNames[channel.ChannelKeyEntryID(i)]
		if limit := channel.KeyEntryConcurrentRequests[channel.ChannelKeyEntryID(i)]; limit != nil {
			value := *limit
			entry.MaxConcurrentRequests = &value
		}
		if err := entry.SetKeyModels(channel.ChannelInfo.MultiKeyModels[i]); err != nil {
			return err
		}
		if mode := channel.ChannelInfo.MultiKeyScopeModes[i]; mode != "" {
			entry.ScopeMode = mode
		}
		entries = append(entries, entry)
	}
	return persistKeyEntries(tx, channel, entries, nil)
}

func ReadChannelKeyEntriesSnapshot(ctx context.Context, channelID int) (*Channel, error) {
	return readChannelKeyEntriesSnapshot(ctx, channelID, true)
}

// ReadChannelKeyEntriesForAdmission is read-only, including legacy channels.
// Allocation migration belongs to startup or explicit management, not traffic.
func ReadChannelKeyEntriesForAdmission(ctx context.Context, channelID int) (*Channel, error) {
	return readChannelKeyEntriesSnapshot(ctx, channelID, false)
}

func readChannelKeyEntriesSnapshot(ctx context.Context, channelID int, migrateLegacy bool) (*Channel, error) {
	if channelID <= 0 {
		return nil, ErrChannelKeyEntryNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	projectionContext := WithBatchedChannelKeyEntries(ctx)
	scope := dbWithContext(projectionContext).Session(&gorm.Session{Logger: logger.Discard})
	var channel Channel
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		// SQLite's production DSN starts GORM transactions with BEGIN IMMEDIATE.
		// Use optimistic autocommit reads so capacity admission never queues as
		// a writer behind a channel edit. The revision/row comparison fences an
		// allocation edit that overlaps the projection.
		consistent := false
		for range 3 {
			var before, after Channel
			if err := scope.Where("id = ?", channelID).First(&before).Error; err != nil {
				return nil, err
			}
			entries, err := loadActiveChannelKeyEntries(scope, channelID)
			if err != nil {
				return nil, err
			}
			if err := scope.Where("id = ?", channelID).First(&after).Error; err != nil {
				return nil, err
			}
			if !reflect.DeepEqual(before, after) {
				continue
			}
			channel = before
			if channel.ChannelInfo.KeyEntryRevision > 0 {
				if err := channel.applyKeyEntryProjection(entries); err != nil {
					return nil, err
				}
			}
			consistent = true
			break
		}
		if !consistent {
			return nil, ErrChannelKeyEntryRevisionStale
		}
	} else {
		// MVCC snapshot isolation reads the channel and authoritative Key rows
		// consistently without SELECT ... FOR UPDATE blocking the traffic path.
		if err := scope.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("id = ?", channelID).First(&channel).Error; err != nil {
				return err
			}
			return ProjectChannelKeyEntries(tx, projectionContext, []*Channel{&channel}, false)
		}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}); err != nil {
			return nil, err
		}
	}
	if channel.ChannelInfo.KeyEntryRevision == 0 {
		if !migrateLegacy {
			return nil, ErrChannelAllocationsInactive
		}
		if err := ensureChannelKeyEntries(ctx, &channel); err != nil {
			return nil, err
		}
	}
	return &channel, nil
}

func EnsureChannelKeyEntries(channel *Channel) error {
	return ensureChannelKeyEntries(context.Background(), channel)
}

func ensureChannelKeyEntries(ctx context.Context, channel *Channel) error {
	if channel == nil || channel.Id <= 0 {
		return ErrChannelKeyEntryNotFound
	}
	var updated Channel
	err := ChannelBudgetTransaction(ctx, channel.Id, func(tx *gorm.DB) error {
		if err := tx.First(&updated, channel.Id).Error; err != nil {
			return err
		}
		if updated.ChannelInfo.KeyEntryRevision > 0 {
			return nil
		}
		if err := CreateChannelKeyEntries(tx, &updated); err != nil {
			return err
		}
		return tx.Model(&Channel{}).Where("id = ?", channel.Id).UpdateColumn("channel_info", updated.ChannelInfo).Error
	})
	if err == nil {
		*channel = updated
	}
	return err
}
func MigrateChannelKeyEntries() error {
	var channels []*Channel
	if err := DB.Session(&gorm.Session{Logger: logger.Discard}).Find(&channels).Error; err != nil {
		return err
	}
	for _, channel := range channels {
		if err := EnsureChannelKeyEntries(channel); err != nil {
			return fmt.Errorf("migrate allocations for channel %d: %w", channel.Id, err)
		}
	}
	return RepairChannelMappedKeyAbilities(context.Background())
}
func RetireChannelKeyEntries(tx *gorm.DB, channelID int) error {
	if !tx.Migrator().HasTable(&ChannelKeyEntry{}) {
		return requireInactiveAllocationSchemaTx(tx)
	}
	return tx.Model(&ChannelKeyEntry{}).Where("channel_id = ? AND retired_at = 0", channelID).Updates(map[string]any{"retired_at": common.GetTimestamp(), "config_revision": gorm.Expr("config_revision + 1")}).Error
}
func (channel *Channel) ChannelKeyEntryID(position int) int64 {
	if position < 0 || position >= len(channel.KeyEntryIDs) {
		return 0
	}
	return channel.KeyEntryIDs[position]
}
func (channel *Channel) ChannelKeyEntryIDsByPosition() []int64 {
	return slices.Clone(channel.KeyEntryIDs)
}

type ChannelAllocation struct {
	ChannelID             int
	EntryID               int64
	Position              int
	Key                   string
	CredentialRef         string
	Name                  string
	Remark                string
	UserID                int
	Revision              int64
	ScopeMode             string
	Models                []string
	ModelMapping          string
	ModelMappingMode      string
	AuthorizationEpoch    int64
	UpstreamProtocol      string
	MaxConcurrentRequests *int
	ConcurrencyGroupID    int64
	ConcurrencyGroupLimit *int
	// AuthorizationFingerprint fingerprints the fields that decide which
	// upstream credential and traffic this allocation may carry. It stays
	// stable across presentation and capacity edits so an established
	// WebSocket pin keeps its credential while CAS still requires Revision.
	AuthorizationFingerprint string
	Priority                 *int64
	Weight                   *uint
}

// EffectiveKeyAuthorizationModels normalizes a stored scope the way
// Channel.KeyServesModel routes it: a nonempty list is always restricted
// (including legacy all+models records), an empty allowlist serves nothing, and
// only an empty all scope is unrestricted (nil). The result is sorted.
func EffectiveKeyAuthorizationModels(scopeMode string, models []string) []string {
	if scopeMode != "" && scopeMode != "all" && scopeMode != "allowlist" {
		// Channel.KeyServesModel rejects unknown modes outright.
		return []string{}
	}
	if len(models) == 0 && scopeMode != "allowlist" {
		return nil
	}
	sorted := slices.Clone(models)
	slices.Sort(sorted)
	if len(sorted) == 0 {
		return []string{}
	}
	return sorted
}

func channelAllocationAuthorizationFingerprint(entryID int64, key, scopeMode string, models []string, upstreamProtocol string, userID, status int) string {
	effective := EffectiveKeyAuthorizationModels(scopeMode, models)
	scope := "all"
	if effective != nil {
		scope = "allowlist"
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%s\x00%d\x00%d",
		entryID, ChannelKeyFingerprint(key), scope, strings.Join(effective, ","), upstreamProtocol, userID, status)))
	return hex.EncodeToString(sum[:16])
}

// KeyUpstreamProtocol reads the authoritative allocation projection. It is a
// dispatch policy, never a restriction on the client's incoming wire format.
func (channel *Channel) KeyUpstreamProtocol(position int) string {
	if protocol := channel.ChannelInfo.MultiKeyUpstreamProtocols[position]; protocol != "" {
		return protocol
	}
	return dto.ChannelUpstreamProtocolInherit
}

func (channel *Channel) ChannelAllocationByPosition(position int) (ChannelAllocation, bool) {
	keys := allocationKeyList(channel)
	if position < 0 || position >= len(keys) || position >= len(channel.KeyEntryRevisions) {
		return ChannelAllocation{}, false
	}
	entryID := channel.KeyEntryIDs[position]
	status := common.ChannelStatusEnabled
	if value, set := channel.ChannelInfo.MultiKeyStatusList[position]; set {
		status = value
	}
	fingerprint := channelAllocationAuthorizationFingerprint(entryID, keys[position],
		channelKeyScopeMode(channel, position), channelKeyModels(channel, position),
		channel.KeyUpstreamProtocol(position), channel.ChannelInfo.MultiKeyUsers[position], status)
	var groupID int64
	var groupLimit *int
	if id := channel.ChannelInfo.KeyConcurrencyGroups[strconv.FormatInt(entryID, 10)]; id > 0 {
		if group, exists := channel.ConcurrencyGroup(id); exists {
			groupID = group.ID
			limit := group.MaxConcurrentRequests
			groupLimit = &limit
		}
	}
	return ChannelAllocation{
		ChannelID:                channel.Id,
		EntryID:                  entryID,
		Position:                 position,
		Key:                      keys[position],
		CredentialRef:            credentialRefFor(keys[position]),
		Name:                     channel.KeyEntryNames[entryID],
		Remark:                   channel.KeyEntryRemarks[entryID],
		UserID:                   channel.ChannelInfo.MultiKeyUsers[position],
		Revision:                 channel.KeyEntryRevisions[position],
		ScopeMode:                channel.ChannelInfo.MultiKeyScopeModes[position],
		Models:                   slices.Clone(channel.ChannelInfo.MultiKeyModels[position]),
		ModelMapping:             channel.ChannelInfo.MultiKeyModelMappings[position],
		ModelMappingMode:         channel.ChannelInfo.MultiKeyModelMappingModes[position],
		AuthorizationEpoch:       channel.ChannelInfo.AuthorizationEpoch,
		UpstreamProtocol:         channel.KeyUpstreamProtocol(position),
		MaxConcurrentRequests:    channel.KeyEntryConcurrentRequests[entryID],
		ConcurrencyGroupID:       groupID,
		ConcurrencyGroupLimit:    groupLimit,
		Priority:                 channel.KeyEntryPriorities[entryID],
		Weight:                   channel.KeyEntryWeights[entryID],
		AuthorizationFingerprint: fingerprint,
	}, true
}

func channelKeyScopeMode(channel *Channel, position int) string {
	if mode := channel.ChannelInfo.MultiKeyScopeModes[position]; mode != "" {
		return mode
	}
	return "all"
}

func channelKeyModels(channel *Channel, position int) []string {
	return channel.ChannelInfo.MultiKeyModels[position]
}

// UpdateChannelAllocationStatus attributes delayed health evidence only to the
// exact selected allocation, row revision and channel authorization epoch.
// Reordering does not change identity; revoke/restore ABA invalidates evidence.
func UpdateChannelAllocationStatus(ctx context.Context, selected ChannelAllocation, status int, reason string) bool {
	return UpdateChannelAllocationStatusChecked(ctx, selected, status, reason, nil)
}
func UpdateChannelAllocationStatusChecked(ctx context.Context, selected ChannelAllocation, status int, reason string, check func(*Channel) bool) bool {
	changed := false
	var source Channel
	committed, _, err := mutateChannelKeyEntries(ctx, selected.ChannelID, 0, func(_ *gorm.DB, current *Channel, entries []ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error) {
		source = *current
		if current.ChannelInfo.AuthorizationEpoch != selected.AuthorizationEpoch || check != nil && !check(current) {
			return nil, nil, nil
		}
		for i := range entries {
			entry := &entries[i]
			if entry.Id != selected.EntryID {
				continue
			}
			if entry.Key != selected.Key || entry.ConfigRevision != selected.Revision || current.Status == common.ChannelStatusManuallyDisabled {
				return nil, nil, nil
			}
			if !current.ChannelInfo.IsMultiKey {
				if current.Status == status {
					return nil, nil, nil
				}
				current.Status = status
				other := current.GetOtherInfo()
				other["status_reason"] = reason
				other["status_time"] = common.GetTimestamp()
				current.SetOtherInfo(other)
				entry.ConfigRevision++
				changed = true
				return entries, nil, nil
			}
			if status == common.ChannelStatusAutoDisabled && entry.Status == common.ChannelStatusManuallyDisabled {
				return nil, nil, nil
			}
			if entry.Status == status {
				return nil, nil, nil
			}
			entry.Status = status
			entry.ConfigRevision++
			entry.DisabledReason = reason
			entry.DisabledTime = common.GetTimestamp()
			if status == common.ChannelStatusEnabled {
				entry.DisabledReason = ""
				entry.DisabledTime = 0
			}
			anyEnabled := slices.ContainsFunc(entries, func(item ChannelKeyEntry) bool { return item.Status == common.ChannelStatusEnabled })
			if !anyEnabled {
				current.Status = common.ChannelStatusAutoDisabled
				other := current.GetOtherInfo()
				other["status_reason"] = ChannelStatusReasonAllKeysDisabled
				current.SetOtherInfo(other)
			} else if status == common.ChannelStatusEnabled && current.GetOtherInfo()["status_reason"] == ChannelStatusReasonAllKeysDisabled {
				current.Status = common.ChannelStatusEnabled
			}
			changed = true
			return entries, nil, nil
		}
		return nil, nil, nil
	})
	if err != nil || !changed {
		return false
	}
	publishChannelStatus(&source, committed)
	BumpTaskAliasChannelRevision()
	InvalidatePricingCache()
	BumpSyncTopic(SyncTopicChannels)
	return true
}

// HasAvailableAllocationBudget is a conservative candidate filter; the ledger
// revalidates the precise allocation and estimate before forwarding.
func (channel *Channel) HasAvailableAllocationBudget(userIDs ...int) bool {
	if !ChannelBudgetsEnabled() {
		return true
	}
	allowed, err := ChannelBudgetAllows(context.Background(), channel.Id, channel.KeyEntryIDs)
	if err != nil {
		return false
	}
	for i, id := range channel.KeyEntryIDs {
		owner := channel.ChannelInfo.MultiKeyUsers[i]
		if len(userIDs) > 0 && owner != 0 && owner != userIDs[0] {
			continue
		}
		if allowed[id] && channel.keyEnabled(i) {
			return true
		}
	}
	return false
}

// ModelsAvailableToUserGroups filters model-list contributions against current
// allocation permissions and budgets without selecting or rotating a credential.
func ModelsAvailableToUserGroups(ctx context.Context, groups []string, userID int) (map[string]bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	active, err := channelBudgetActivation(ctx)
	if err != nil {
		return nil, err
	}
	available := map[string]bool{}
	projectionContext := WithBatchedChannelKeyEntries(ctx)
	scope := DB.Session(&gorm.Session{Logger: logger.Discard})
	beforeID := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		query := scope.WithContext(projectionContext).Where("status = ?", common.ChannelStatusEnabled)
		if beforeID > 0 {
			query = query.Where("id < ?", beforeID)
		}
		var channels []*Channel
		if err := query.Order("id DESC").Limit(channelKeyEntryProjectionChunk).Find(&channels).Error; err != nil {
			return nil, err
		}
		if len(channels) == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return available, nil
		}
		if err := ProjectChannelKeyEntries(scope, projectionContext, channels, false); err != nil {
			return nil, err
		}
		channelIDs := make([]int64, 0, len(channels))
		allocationIDs := make([]int64, 0)
		for _, channel := range channels {
			channelIDs = append(channelIDs, int64(channel.Id))
			allocationIDs = append(allocationIDs, channel.KeyEntryIDs...)
		}
		channelExhausted := make(map[int64]bool)
		keyExhausted := make(map[int64]bool)
		if active {
			for _, budget := range []struct {
				scope     ChannelBudgetScopeType
				ids       []int64
				exhausted map[int64]bool
			}{
				{BudgetScopeChannel, channelIDs, channelExhausted},
				{BudgetScopeKey, allocationIDs, keyExhausted},
			} {
				for chunk := range slices.Chunk(budget.ids, channelKeyEntryProjectionChunk) {
					var accounts []ChannelBudgetAccount
					if err := scope.WithContext(ctx).Where("scope_type = ? AND scope_id IN ?", budget.scope, chunk).Find(&accounts).Error; err != nil {
						return nil, err
					}
					for i := range accounts {
						_, exhausted := budgetCapacity(&accounts[i])
						budget.exhausted[accounts[i].ScopeId] = exhausted
					}
				}
			}
		}
		for _, channel := range channels {
			if channelExhausted[int64(channel.Id)] {
				continue
			}
			models := channel.GetModels()
			channelGroups := channel.GetGroups()
			groupModels := channel.GetOtherSettings().GroupModels
			for i := range allocationKeyList(channel) {
				id := channel.ChannelKeyEntryID(i)
				if id <= 0 || active && keyExhausted[id] || !channel.keyEnabled(i) {
					continue
				}
				owner := channel.ChannelInfo.MultiKeyUsers[i]
				if owner != 0 && owner != userID {
					continue
				}
				for _, name := range models {
					if available[name] || !channel.KeyServesModel(i, name) {
						continue
					}
					upstream, _ := channel.RoutingUpstreamModelNameForKey(i, name)
					if channel.keyModelUnavailable(i, upstream) {
						continue
					}
					if owner == userID && userID > 0 {
						available[name] = true
						continue
					}
					for _, group := range groups {
						if slices.Contains(channelGroups, group) && slices.Contains(filterGroupModels([]string{name}, groupModels[group]), name) {
							available[name] = true
							break
						}
					}
				}
			}
		}
		beforeID = channels[len(channels)-1].Id
		if len(channels) < channelKeyEntryProjectionChunk {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return available, nil
		}
	}
}

// MutateChannelKeyEntries serializes administrative commits and publications in
// the same order as configuration edits. Callers must not hold the polling lock.
// Account Tx calls may follow the sorted entry locks, never before.
func MutateChannelKeyEntries(ctx context.Context, channelID int, revision int64, mutate func(*gorm.DB, *Channel, []ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error)) (*Channel, error) {
	channelPublicationLock.Lock()
	defer channelPublicationLock.Unlock()
	pollingLock := GetChannelPollingLock(channelID)
	pollingLock.Lock()
	defer pollingLock.Unlock()
	updated, written, err := mutateChannelKeyEntries(ctx, channelID, revision, mutate)
	if err != nil {
		return nil, err
	}
	if written {
		BumpSyncTopic(SyncTopicChannels)
		publishChannelSnapshot(updated)
	}
	return updated, nil
}

// mutateChannelKeyEntries commits the allocation mutation without publishing a
// cache snapshot. Administrative edits reload configuration; delayed health
// results must instead publish only status against their source identity.
func mutateChannelKeyEntries(ctx context.Context, channelID int, revision int64, mutate func(*gorm.DB, *Channel, []ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error)) (*Channel, bool, error) {
	var updated Channel
	written := false
	err := ChannelBudgetTransaction(ctx, channelID, func(tx *gorm.DB) error {
		tx = tx.Session(&gorm.Session{Logger: logger.Discard})
		if err := tx.First(&updated, channelID).Error; err != nil {
			return err
		}
		if updated.ChannelInfo.KeyEntryRevision == 0 {
			if err := CreateChannelKeyEntries(tx, &updated); err != nil {
				return err
			}
		}
		if revision > 0 && revision != updated.ChannelInfo.KeyEntryRevision {
			return ErrChannelKeyEntryRevisionStale
		}
		var entries []ChannelKeyEntry
		if err := lockForUpdate(tx).Where("channel_id = ? AND retired_at = 0", channelID).Order("id").Find(&entries).Error; err != nil {
			return err
		}
		slices.SortFunc(entries, func(a, b ChannelKeyEntry) int {
			if a.Position < b.Position {
				return -1
			}
			if a.Position > b.Position {
				return 1
			}
			return 0
		})
		previous := updated
		next, retired, err := mutate(tx, &updated, entries)
		if err != nil {
			return err
		}
		if err := updated.ReconcileAuthorizationEpoch(&previous); err != nil {
			return err
		}
		if next == nil && retired == nil {
			return nil
		}
		if updated.ChannelInfo.IsMultiKey && len(next) == 0 {
			return errors.New("Cannot delete the last key")
		}
		if err := persistKeyEntries(tx, &updated, next, retired); err != nil {
			return err
		}
		if err := tx.Model(&Channel{}).Where("id = ?", channelID).Updates(map[string]any{"key": updated.Key, "channel_info": updated.ChannelInfo, "status": updated.Status, "models": updated.Models, "other_info": updated.OtherInfo}).Error; err != nil {
			return err
		}
		if err := updated.UpdateAbilities(tx); err != nil {
			return err
		}
		written = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return &updated, written, nil
}
func UpdateChannelKeyAllocations(channelID int, revision int64, mutate func([]ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error)) (*Channel, error) {
	return MutateChannelKeyEntries(context.Background(), channelID, revision, func(_ *gorm.DB, _ *Channel, entries []ChannelKeyEntry) ([]ChannelKeyEntry, []ChannelKeyEntry, error) {
		return mutate(entries)
	})
}
