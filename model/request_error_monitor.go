package model

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RequestErrorMonitorRetentionSeconds int64 = 7 * 24 * 60 * 60
	RequestErrorMonitorCapacity               = 50000
	RequestErrorMonitorMaxPageSize            = 100
	RequestErrorMonitorMaxSamples             = 20
	RequestErrorMonitorMaxDimensions          = 20
	requestErrorMonitorMaxCounter       int64 = 1<<53 - 1
	requestErrorMonitorQueryTimeout           = 5 * time.Second
)

var ErrRequestErrorMonitorInput = errors.New("invalid request error monitor input")
var ErrRequestErrorMonitorState = errors.New("request error monitor state unavailable")

// RequestErrorMonitorOccurrence contains only compact operational metadata.
// It has no diagnostic-log foreign key, request content, user or credential.
// Deduplication ends when this row is evicted or expires.
type RequestErrorMonitorOccurrence struct {
	ID              int64  `json:"-" gorm:"primaryKey"`
	OccurrenceKey   string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex"`
	Fingerprint     string `json:"fingerprint" gorm:"type:varchar(64);not null;index:,composite:fingerprint_time,priority:1"`
	OccurredAt      int64  `json:"occurred_at" gorm:"not null;index;index:,composite:fingerprint_time,priority:2;autoCreateTime:false"`
	Category        string `json:"category" gorm:"type:varchar(32);not null"`
	StatusCode      int    `json:"status_code" gorm:"not null"`
	Code            string `json:"code" gorm:"type:varchar(64);not null"`
	Protocol        string `json:"protocol" gorm:"type:varchar(32);not null"`
	Phase           string `json:"phase" gorm:"type:varchar(16);not null"`
	RequestID       string `json:"request_id" gorm:"type:varchar(64);not null"`
	ChannelID       int    `json:"channel_id" gorm:"not null"`
	ModelName       string `json:"model_name" gorm:"type:varchar(128);not null"`
	RetryIndex      int    `json:"retry_index" gorm:"not null"`
	AttemptSequence int    `json:"attempt_sequence" gorm:"not null"`
}

// The permanent singleton serializes every writer across nodes. Counters describe
// physical compact rows, not billing facts or the number of all gateway failures.
type RequestErrorMonitorState struct {
	ID                      int   `gorm:"primaryKey;autoIncrement:false"`
	RetainedCount           int64 `gorm:"not null"`
	DiscardedTotal          int64 `gorm:"not null"`
	DiscardedTotalSaturated bool  `gorm:"not null"`
	TruncatedUntil          int64 `gorm:"not null"`
	CoverageStartedAt       int64 `gorm:"not null"`
}

func MigrateRequestErrorMonitor(db *gorm.DB) error {
	if db == nil {
		return ErrRequestErrorMonitorState
	}
	if err := db.AutoMigrate(&RequestErrorMonitorOccurrence{}, &RequestErrorMonitorState{}); err != nil {
		return err
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&RequestErrorMonitorState{
		ID: 1, CoverageStartedAt: time.Now().Unix(),
	}).Error
}

// RequestErrorMonitorInput deliberately has no field that can carry error prose.
// Correlation must be a server-issued request ID or a request-scoped mon-* ID.
type RequestErrorMonitorInput struct {
	Correlation     string
	RequestID       string
	ChannelID       int
	ModelName       string
	RetryIndex      int
	AttemptSequence int
	Category        string
	StatusCode      int
	Code            string
	Protocol        string
	Phase           string
}

func ValidRequestErrorMonitorRequestID(value string) bool {
	if suffix, ok := strings.CutPrefix(value, "mon-"); ok {
		if len(suffix) != 32 {
			return false
		}
		_, err := hex.DecodeString(suffix)
		return err == nil
	}
	base, suffix, websocket := strings.Cut(value, "-ws-")
	if len(base) != 39 {
		return false
	}
	for i, char := range base {
		if i < 23 {
			if char < '0' || char > '9' {
				return false
			}
		} else if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9') {
			return false
		}
	}
	if !websocket {
		return true
	}
	if len(suffix) == 0 || len(suffix) > 16 {
		return false
	}
	for _, char := range suffix {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func ValidRequestErrorMonitorFingerprint(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, char := range value {
		if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'f') {
			return false
		}
	}
	return true
}

// Only bounded catalog identifiers are accepted. Capture additionally verifies
// membership in the saved channel catalog; untrusted rejected model text is not
// evidence of a configured model. Empty means unavailable, not a fabricated name.
func ValidRequestErrorMonitorModel(value string) bool {
	if len(value) == 0 || len(value) > 128 || strings.Contains(value, "//") {
		return false
	}
	lower := strings.ToLower(value)
	if strings.Contains(lower, "sk-") || strings.Contains(lower, "bearer") || strings.Contains(lower, "api_key") {
		return false
	}
	for _, char := range value {
		if !(unicode.IsLetter(char) || unicode.IsDigit(char) || strings.ContainsRune("-_.:/", char)) {
			return false
		}
	}
	if strings.Contains(value, ":") {
		// Model version suffixes are allowed; URLs, ports and IPv6 are not.
		prefix, suffix, _ := strings.Cut(value, ":")
		if prefix == "http" || prefix == "https" || suffix == "" || strings.Contains(suffix, ":") {
			return false
		}
	}
	for part := range strings.SplitSeq(value, "/") {
		host, _, _ := strings.Cut(part, ":")
		if net.ParseIP(host) != nil {
			return false
		}
	}
	return true
}

func ValidRequestErrorMonitorCategory(value string) bool {
	switch value {
	case "authentication", "permission", "rate_limit", "quota", "timeout", "transport", "model_unavailable", "invalid_request", "capacity", "upstream", "internal", "unknown":
		return true
	default:
		return false
	}
}

func requestErrorMonitorProtocol(value string) string {
	switch value {
	case "openai", "claude", "gemini", "openai_responses", "openai_responses_compaction", "openai_alpha_search", "deepseek_tools", "openai_audio", "openai_image", "openai_realtime", "rerank", "embedding", "task", "mj_proxy":
		return value
	default:
		return "unknown"
	}
}

func requestErrorMonitorCode(value string) string {
	switch value {
	case "invalid_request", "sensitive_words_detected", "request_rejected", "request_plugin_failed", "response_rejected", "count_token_failed", "model_price_error", "invalid_api_type", "json_marshal_failed", "do_request_failed", "get_channel_failed", "gen_relay_info_failed", "channel:no_available_key", "channel_key_scope_unsatisfied", "channel_capacity_saturated", "channel_capacity_unavailable", "channel_capacity_queue_full", "channel_capacity_wait_timeout", "upstream_first_byte_timeout", "channel:param_override_invalid", "channel:header_override_invalid", "channel:model_mapped_error", "channel:aws_client_error", "channel:invalid_key", "channel:response_time_exceeded", "read_request_body_failed", "convert_request_failed", "access_denied", "bad_request_body", "read_response_body_failed", "bad_response_status_code", "bad_response", "bad_response_body", "empty_response", "aws_invoke_error", "model_not_found", "prompt_blocked", "query_data_error", "update_data_error", "insufficient_user_quota", "pre_consume_token_quota_failed", "authentication", "permission", "rate_limit", "quota", "timeout", "transport", "model_unavailable", "capacity", "upstream", "internal":
		return value
	default:
		return "unknown"
	}
}

func requestErrorMonitorPhase(value string) string {
	switch value {
	case "ingress", "attempt", "stream", "task":
		return value
	default:
		return "attempt"
	}
}

func lockRequestErrorMonitor(tx *gorm.DB) (*RequestErrorMonitorState, error) {
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		// Take SQLite writer ownership BEFORE establishing a read snapshot,
		// including when the configured connection uses deferred transactions.
		if err := tx.Model(&RequestErrorMonitorState{}).Where("id = ?", 1).
			UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
			return nil, err
		}
	}
	var state RequestErrorMonitorState
	if err := lockForUpdate(tx).First(&state, 1).Error; err != nil {
		return nil, err
	}
	if state.RetainedCount < 0 || state.RetainedCount > RequestErrorMonitorCapacity || state.DiscardedTotal < 0 || state.DiscardedTotal > requestErrorMonitorMaxCounter {
		return nil, ErrRequestErrorMonitorState
	}
	return &state, nil
}

func expireRequestErrorMonitor(tx *gorm.DB, state *RequestErrorMonitorState, now int64, limit int) (int64, error) {
	var ids []int64
	if err := tx.Model(&RequestErrorMonitorOccurrence{}).Where("occurred_at < ?", now-RequestErrorMonitorRetentionSeconds).
		Order("occurred_at ASC").Order("id ASC").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	result := tx.Where("id IN ?", ids).Delete(&RequestErrorMonitorOccurrence{})
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected != int64(len(ids)) || result.RowsAffected > state.RetainedCount {
		return 0, ErrRequestErrorMonitorState
	}
	state.RetainedCount -= result.RowsAffected
	return result.RowsAffected, nil
}

// RecordRequestErrorMonitor serializes expiry, retained dedup, oldest eviction
// and insertion in ONE primary transaction. Eviction precedes insertion, so even
// inside the transaction the physical occurrence count never exceeds capacity.
func RecordRequestErrorMonitor(ctx context.Context, db *gorm.DB, input RequestErrorMonitorInput) (bool, error) {
	if !ValidRequestErrorMonitorRequestID(input.Correlation) || input.ChannelID < 0 || input.RetryIndex < 0 || input.AttemptSequence < 0 || input.RetryIndex > 1000000 || input.AttemptSequence > 1000000 {
		return false, ErrRequestErrorMonitorInput
	}
	if db == nil {
		return false, ErrRequestErrorMonitorState
	}
	ctx, cancel := context.WithTimeout(ctx, requestErrorMonitorQueryTimeout)
	defer cancel()
	phase := requestErrorMonitorPhase(input.Phase)
	identity := fmt.Sprintf("request-error-attempt-v1\x00%s\x00%d\x00%d\x00%d\x00%s", input.Correlation, input.ChannelID, input.RetryIndex, input.AttemptSequence, phase)
	key := sha256.Sum256([]byte(identity))
	category := input.Category
	if !ValidRequestErrorMonitorCategory(category) {
		category = "unknown"
	}
	status := input.StatusCode
	if status < 100 || status > 599 {
		status = 0
	}
	code, protocol := requestErrorMonitorCode(input.Code), requestErrorMonitorProtocol(input.Protocol)
	groupKey := sha256.Sum256([]byte("request-error-group-v1\x00" + category + "\x00" + strconv.Itoa(status) + "\x00" + code + "\x00" + protocol + "\x00" + phase))
	requestID, modelName := input.RequestID, input.ModelName
	if !ValidRequestErrorMonitorRequestID(requestID) {
		requestID = ""
	}
	if !ValidRequestErrorMonitorModel(modelName) {
		modelName = ""
	}
	inserted := false
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		state, err := lockRequestErrorMonitor(tx)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		if _, err := expireRequestErrorMonitor(tx, state, now, 500); err != nil {
			return err
		}
		occurrenceKey := hex.EncodeToString(key[:])
		var existing RequestErrorMonitorOccurrence
		err = tx.Select("id", "occurred_at").Where("occurrence_key = ?", occurrenceKey).Take(&existing).Error
		if err == nil && existing.OccurredAt >= now-RequestErrorMonitorRetentionSeconds {
			return tx.Save(state).Error
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			// A bounded expiry pass may not have reached this old identity.
			// Expired evidence cannot suppress a fresh retained occurrence.
			deleted := tx.Delete(&existing)
			if deleted.Error != nil {
				return deleted.Error
			}
			if deleted.RowsAffected != 1 || state.RetainedCount == 0 {
				return ErrRequestErrorMonitorState
			}
			state.RetainedCount--
		}
		if state.RetainedCount == RequestErrorMonitorCapacity {
			var oldest RequestErrorMonitorOccurrence
			if err := tx.Order("occurred_at ASC").Order("id ASC").First(&oldest).Error; err != nil {
				return err
			}
			result := tx.Delete(&oldest)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrRequestErrorMonitorState
			}
			state.RetainedCount--
			if oldest.OccurredAt >= now-RequestErrorMonitorRetentionSeconds {
				state.TruncatedUntil = max(state.TruncatedUntil, oldest.OccurredAt+RequestErrorMonitorRetentionSeconds+1)
				if state.DiscardedTotal < requestErrorMonitorMaxCounter {
					state.DiscardedTotal++
				} else {
					state.DiscardedTotalSaturated = true
				}
			}
		}
		row := RequestErrorMonitorOccurrence{
			OccurrenceKey: occurrenceKey, Fingerprint: hex.EncodeToString(groupKey[:]), OccurredAt: now,
			Category: category, StatusCode: status, Code: code, Protocol: protocol, Phase: phase,
			RequestID: requestID, ChannelID: input.ChannelID, ModelName: modelName,
			RetryIndex: input.RetryIndex, AttemptSequence: input.AttemptSequence,
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		state.RetainedCount++
		if state.RetainedCount > RequestErrorMonitorCapacity {
			return ErrRequestErrorMonitorState
		}
		if err := tx.Save(state).Error; err != nil {
			return err
		}
		inserted = true
		return nil
	})
	return inserted && err == nil, err
}

func ExpireRequestErrorMonitor(ctx context.Context, db *gorm.DB, limit int) (int64, error) {
	if limit <= 0 || limit > 500 {
		return 0, ErrRequestErrorMonitorInput
	}
	if db == nil {
		return 0, ErrRequestErrorMonitorState
	}
	ctx, cancel := context.WithTimeout(ctx, requestErrorMonitorQueryTimeout)
	defer cancel()
	var deleted int64
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		state, err := lockRequestErrorMonitor(tx)
		if err != nil {
			return err
		}
		deleted, err = expireRequestErrorMonitor(tx, state, time.Now().Unix(), limit)
		if err != nil {
			return err
		}
		return tx.Save(state).Error
	})
	return deleted, err
}

// Zero timestamps/page values mean defaults only for internal callers. The HTTP
// boundary rejects explicitly supplied zero/negative values and duplicate keys.
type RequestErrorMonitorFilter struct {
	StartTimestamp int64
	EndTimestamp   int64
	Category       string
	StatusCode     int
	ChannelID      *int
	ModelName      string
	Page           int
	PageSize       int
}

func (filter RequestErrorMonitorFilter) Validate(now int64, samples bool) (RequestErrorMonitorFilter, error) {
	if filter.EndTimestamp == 0 {
		filter.EndTimestamp = now
	}
	if filter.StartTimestamp == 0 {
		filter.StartTimestamp = max(now-RequestErrorMonitorRetentionSeconds, 1)
	}
	if filter.Page == 0 {
		filter.Page = 1
	}
	if filter.PageSize == 0 {
		filter.PageSize = 20
	}
	pageSizeLimit := RequestErrorMonitorMaxPageSize
	if samples {
		pageSizeLimit = RequestErrorMonitorMaxSamples
	}
	if filter.StartTimestamp <= 0 || filter.StartTimestamp < now-RequestErrorMonitorRetentionSeconds || filter.EndTimestamp > now || filter.EndTimestamp < filter.StartTimestamp || filter.EndTimestamp-filter.StartTimestamp > RequestErrorMonitorRetentionSeconds {
		return filter, ErrRequestErrorMonitorInput
	}
	if filter.Page <= 0 || filter.Page > RequestErrorMonitorCapacity || filter.PageSize <= 0 || filter.PageSize > pageSizeLimit {
		return filter, ErrRequestErrorMonitorInput
	}
	if filter.StatusCode != 0 && (filter.StatusCode < 100 || filter.StatusCode > 599) || filter.ChannelID != nil && *filter.ChannelID <= 0 {
		return filter, ErrRequestErrorMonitorInput
	}
	if filter.Category != "" && !ValidRequestErrorMonitorCategory(filter.Category) || filter.ModelName != "" && !ValidRequestErrorMonitorModel(filter.ModelName) {
		return filter, ErrRequestErrorMonitorInput
	}
	return filter, nil
}

func requestErrorMonitorQuery(tx *gorm.DB, filter RequestErrorMonitorFilter) *gorm.DB {
	query := tx.Model(&RequestErrorMonitorOccurrence{}).Where("occurred_at >= ? AND occurred_at <= ?", filter.StartTimestamp, filter.EndTimestamp)
	if filter.Category != "" {
		query = query.Where("category = ?", filter.Category)
	}
	if filter.StatusCode != 0 {
		query = query.Where("status_code = ?", filter.StatusCode)
	}
	if filter.ChannelID != nil {
		query = query.Where("channel_id = ?", *filter.ChannelID)
	}
	if filter.ModelName != "" {
		// MySQL's default text collation is case-insensitive. Retain exact model
		// identity on every supported engine without interpolating input.
		switch common.MainDatabaseType() {
		case common.DatabaseTypeMySQL:
			query = query.Where("BINARY model_name = BINARY ?", filter.ModelName)
		case common.DatabaseTypePostgreSQL:
			query = query.Where(`model_name COLLATE "C" = ?`, filter.ModelName)
		default:
			query = query.Where("model_name COLLATE BINARY = ?", filter.ModelName)
		}
	}
	return query
}

type RequestErrorMonitorMetadata struct {
	CaptureEnabled            bool  `json:"capture_enabled"`
	RetentionSeconds          int64 `json:"retention_seconds"`
	Capacity                  int   `json:"capacity"`
	WindowTruncated           bool  `json:"window_truncated"`
	Incomplete                bool  `json:"incomplete"`
	CaptureContinuityVerified bool  `json:"capture_continuity_verified"`
	DiscardedTotal            int64 `json:"discarded_total"`
	DiscardedTotalSaturated   bool  `json:"discarded_total_saturated"`
	TruncatedUntil            int64 `json:"truncated_until"`
	ObservedAt                int64 `json:"observed_at"`
	CoverageStartedAt         int64 `json:"coverage_started_at"`
}

func requestErrorMonitorMetadata(state *RequestErrorMonitorState, now int64) RequestErrorMonitorMetadata {
	return RequestErrorMonitorMetadata{
		// The optional legacy capture policy has no durable switch/write-gap
		// history. Exact retained counts do not establish complete coverage.
		Incomplete: true, CaptureContinuityVerified: false,
		RetentionSeconds: RequestErrorMonitorRetentionSeconds, Capacity: RequestErrorMonitorCapacity,
		WindowTruncated: state.TruncatedUntil > now, DiscardedTotal: state.DiscardedTotal,
		DiscardedTotalSaturated: state.DiscardedTotalSaturated, TruncatedUntil: state.TruncatedUntil,
		ObservedAt: now, CoverageStartedAt: state.CoverageStartedAt,
	}
}

type RequestErrorMonitorGroup struct {
	Fingerprint         string   `json:"fingerprint"`
	Category            string   `json:"category"`
	StatusCode          int      `json:"status_code"`
	Code                string   `json:"code"`
	Protocol            string   `json:"protocol"`
	Phase               string   `json:"phase"`
	Count               int64    `json:"count"`
	FirstSeen           int64    `json:"first_seen"`
	LatestSeen          int64    `json:"latest_seen"`
	ChannelIDs          []int    `json:"channel_ids" gorm:"-"`
	ChannelIDsTruncated bool     `json:"channel_ids_truncated" gorm:"-"`
	ModelNames          []string `json:"model_names" gorm:"-"`
	ModelNamesTruncated bool     `json:"model_names_truncated" gorm:"-"`
}

type RequestErrorMonitorGroups struct {
	RequestErrorMonitorMetadata
	Items    []RequestErrorMonitorGroup `json:"items"`
	Total    int64                      `json:"total"`
	Page     int                        `json:"page"`
	PageSize int                        `json:"page_size"`
}

// firstObservedValues selects at most limit distinct values by their first
// retained occurrence id, independent of cursor order, and reports truncation.
// Different values of one dimension have different first occurrence ids.
func firstObservedValues[T int | string](firstID map[T]int64, limit int) ([]T, bool) {
	values := make([]T, 0, len(firstID))
	for value := range firstID {
		values = append(values, value)
	}
	slices.SortFunc(values, func(a, b T) int {
		return cmp.Compare(firstID[a], firstID[b])
	})
	if len(values) <= limit {
		return values, false
	}
	return values[:limit], true
}

func GetRequestErrorMonitorGroups(ctx context.Context, db *gorm.DB, filter RequestErrorMonitorFilter) (RequestErrorMonitorGroups, error) {
	result := RequestErrorMonitorGroups{Items: []RequestErrorMonitorGroup{}}
	now := time.Now().Unix()
	filter, err := filter.Validate(now, false)
	if err != nil {
		return result, ErrRequestErrorMonitorInput
	}
	if db == nil {
		return result, ErrRequestErrorMonitorState
	}
	ctx, cancel := context.WithTimeout(ctx, requestErrorMonitorQueryTimeout)
	defer cancel()
	result.Page, result.PageSize = filter.Page, filter.PageSize
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		state, err := lockRequestErrorMonitor(tx)
		if err != nil {
			return fmt.Errorf("request error monitor group lock: %w", err)
		}
		result.RequestErrorMonitorMetadata = requestErrorMonitorMetadata(state, now)
		modelColumn := "model_name COLLATE BINARY"
		switch common.MainDatabaseType() {
		case common.DatabaseTypeMySQL:
			modelColumn = "BINARY model_name"
		case common.DatabaseTypePostgreSQL:
			modelColumn = `model_name COLLATE "C"`
		}
		type groupSummary struct {
			RequestErrorMonitorGroup
			representativeID int64
			channelFirstID   map[int]int64
			modelFirstID     map[string]int64
		}
		groups := make([]*groupSummary, 0)
		byKey := make(map[string]*groupSummary)
		isSQLite := common.UsingMainDatabase(common.DatabaseTypeSQLite)
		query := requestErrorMonitorQuery(tx, filter)
		if isSQLite {
			// The compact table holds at most 50,000 occurrences. Read matched rows
			// without GROUP BY or ORDER BY so SQLite builds no temporary B-tree, and
			// aggregate below; every retained fact is order-independent.
			query = query.Select("fingerprint, channel_id, model_name, occurred_at, id")
		} else {
			// MIN(id) preserves first-observed dimensions and the canonical label
			// row without sorting tuples in SQL; binary model grouping preserves
			// exact identity on each dialect.
			query = query.
				Select("fingerprint, channel_id, " + modelColumn + " AS model_name, COUNT(*) AS count, MIN(occurred_at) AS first_seen, MAX(occurred_at) AS latest_seen, MIN(id) AS representative_id").
				Group("fingerprint, channel_id, " + modelColumn).
				Limit(RequestErrorMonitorCapacity)
		}
		// collect folds one query row into its fingerprint summary. SQLite supplies
		// single occurrences and the aggregate supplies whole dimension tuples, so
		// count, timestamp extrema and the lowest id stay exact either way.
		collect := func(fingerprint, modelName string, channelID int, count, firstSeen, latestSeen, firstID int64) {
			group, ok := byKey[fingerprint]
			if !ok {
				group = &groupSummary{
					RequestErrorMonitorGroup: RequestErrorMonitorGroup{
						Fingerprint: fingerprint, FirstSeen: firstSeen, LatestSeen: latestSeen,
						ChannelIDs: []int{}, ModelNames: []string{},
					},
					representativeID: firstID,
					channelFirstID:   make(map[int]int64),
					modelFirstID:     make(map[string]int64),
				}
				byKey[fingerprint] = group
				groups = append(groups, group)
			}
			group.Count += count
			group.FirstSeen = min(group.FirstSeen, firstSeen)
			group.LatestSeen = max(group.LatestSeen, latestSeen)
			group.representativeID = min(group.representativeID, firstID)
			if channelID > 0 {
				if known, seen := group.channelFirstID[channelID]; !seen || firstID < known {
					group.channelFirstID[channelID] = firstID
				}
			}
			if modelName != "" {
				if known, seen := group.modelFirstID[modelName]; !seen || firstID < known {
					group.modelFirstID[modelName] = firstID
				}
			}
		}
		// Track each distinct value's first id so dimension bounds and canonical
		// labels do not depend on the order rows arrive in.
		cursor, err := query.Rows()
		if err != nil {
			return fmt.Errorf("request error monitor group dimensions open: %w", err)
		}
		defer cursor.Close()
		// Reuse scan destinations across the full-capacity cursor instead of
		// allocating escaping destinations for every occurrence or tuple.
		var fingerprint, modelName string
		var channelID int
		var count, firstSeen, latestSeen, representativeID int64
		for cursor.Next() {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("request error monitor group dimensions context: %w", err)
			}
			var scanErr error
			if isSQLite {
				scanErr = cursor.Scan(&fingerprint, &channelID, &modelName, &firstSeen, &representativeID)
				count, latestSeen = 1, firstSeen
			} else {
				scanErr = cursor.Scan(&fingerprint, &channelID, &modelName, &count, &firstSeen, &latestSeen, &representativeID)
			}
			if scanErr != nil {
				return fmt.Errorf("request error monitor group dimensions scan: %w", scanErr)
			}
			collect(fingerprint, modelName, channelID, count, firstSeen, latestSeen, representativeID)
		}
		if err := cursor.Err(); err != nil {
			return fmt.Errorf("request error monitor group dimensions rows: %w", err)
		}
		if err := cursor.Close(); err != nil {
			return fmt.Errorf("request error monitor group dimensions close: %w", err)
		}
		result.Total = int64(len(groups))
		for _, group := range groups {
			group.ChannelIDs, group.ChannelIDsTruncated = firstObservedValues(group.channelFirstID, RequestErrorMonitorMaxDimensions)
			group.ModelNames, group.ModelNamesTruncated = firstObservedValues(group.modelFirstID, RequestErrorMonitorMaxDimensions)
			group.channelFirstID, group.modelFirstID = nil, nil
		}
		slices.SortFunc(groups, func(a, b *groupSummary) int {
			if a.LatestSeen != b.LatestSeen {
				return cmp.Compare(b.LatestSeen, a.LatestSeen)
			}
			if a.Fingerprint != b.Fingerprint {
				return strings.Compare(a.Fingerprint, b.Fingerprint)
			}
			return cmp.Compare(a.representativeID, b.representativeID)
		})
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("request error monitor group completion: %w", err)
		}
		offset := (filter.Page - 1) * filter.PageSize
		if offset >= len(groups) {
			return nil
		}
		page := groups[offset:min(offset+filter.PageSize, len(groups))]
		representativeIDs := make([]int64, len(page))
		for i := range page {
			representativeIDs[i] = page[i].representativeID
		}
		var labels []RequestErrorMonitorOccurrence
		if err := tx.Model(&RequestErrorMonitorOccurrence{}).
			Select("id, fingerprint, category, status_code, code, protocol, phase").
			Where("id IN ?", representativeIDs).Find(&labels).Error; err != nil {
			return fmt.Errorf("request error monitor group labels: %w", err)
		}
		labelsByID := make(map[int64]RequestErrorMonitorOccurrence, len(labels))
		for _, label := range labels {
			labelsByID[label.ID] = label
		}
		result.Items = make([]RequestErrorMonitorGroup, len(page))
		for i, group := range page {
			label, ok := labelsByID[group.representativeID]
			if !ok || label.Fingerprint != group.Fingerprint {
				return fmt.Errorf("request error monitor group labels: %w", ErrRequestErrorMonitorState)
			}
			group.Category, group.StatusCode, group.Code = label.Category, label.StatusCode, label.Code
			group.Protocol, group.Phase = label.Protocol, label.Phase
			slices.Sort(group.ChannelIDs)
			slices.Sort(group.ModelNames)
			result.Items[i] = group.RequestErrorMonitorGroup
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("request error monitor group completion: %w", err)
		}
		return nil
	})
	if err != nil {
		return result, fmt.Errorf("request error monitor groups transaction: %w", err)
	}
	return result, nil
}

type RequestErrorMonitorSample struct {
	OccurredAt      int64  `json:"occurred_at"`
	RequestID       string `json:"request_id"`
	ChannelID       int    `json:"channel_id"`
	ModelName       string `json:"model_name"`
	RetryIndex      int    `json:"retry_index"`
	AttemptSequence int    `json:"attempt_sequence"`
	Phase           string `json:"phase"`
	Category        string `json:"category"`
	StatusCode      int    `json:"status_code"`
	Code            string `json:"code"`
	Protocol        string `json:"protocol"`
}

type RequestErrorMonitorSamples struct {
	RequestErrorMonitorMetadata
	Items    []RequestErrorMonitorSample `json:"items"`
	Total    int64                       `json:"total"`
	Page     int                         `json:"page"`
	PageSize int                         `json:"page_size"`
}

func GetRequestErrorMonitorSamples(ctx context.Context, db *gorm.DB, fingerprint string, filter RequestErrorMonitorFilter) (RequestErrorMonitorSamples, error) {
	result := RequestErrorMonitorSamples{Items: []RequestErrorMonitorSample{}}
	now := time.Now().Unix()
	filter, err := filter.Validate(now, true)
	if err != nil || !ValidRequestErrorMonitorFingerprint(fingerprint) {
		return result, ErrRequestErrorMonitorInput
	}
	if db == nil {
		return result, ErrRequestErrorMonitorState
	}
	ctx, cancel := context.WithTimeout(ctx, requestErrorMonitorQueryTimeout)
	defer cancel()
	result.Page, result.PageSize = filter.Page, filter.PageSize
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		state, err := lockRequestErrorMonitor(tx)
		if err != nil {
			return err
		}
		result.RequestErrorMonitorMetadata = requestErrorMonitorMetadata(state, now)
		if err := requestErrorMonitorQuery(tx, filter).Where("fingerprint = ?", fingerprint).Count(&result.Total).Error; err != nil {
			return err
		}
		return requestErrorMonitorQuery(tx, filter).Where("fingerprint = ?", fingerprint).
			Select("occurred_at, request_id, channel_id, model_name, retry_index, attempt_sequence, phase, category, status_code, code, protocol").
			Order("occurred_at DESC").Order("id DESC").Offset((filter.Page - 1) * filter.PageSize).Limit(filter.PageSize).Scan(&result.Items).Error
	})
	return result, err
}
