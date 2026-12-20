package model

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

// Security audit API: list, detail, clear, retention and export over the
// existing audit_logs table. This file adds no storage. The chain checkpoint,
// the chain columns and the masking primitives belong to the core slice; this
// file reads them and excludes the internal checkpoint row from every business
// projection by its reserved event id.

const (
	SecurityAuditActionClear        = "audit.clear"
	SecurityAuditActionStartSegment = "audit.segment.start"
	SecurityAuditActionExport       = "audit.export"
	SecurityAuditActionRetention    = "audit.retention"

	// SecurityAuditRetentionMaxDays mirrors the existing log retention bound.
	SecurityAuditRetentionMaxDays = 36500
	// SecurityAuditDefaultPageSize bounds an unfiltered request from the console.
	SecurityAuditDefaultPageSize = 20
	SecurityAuditMaxPageSize     = 200
	// SecurityAuditSettingMaxValueLength bounds one before/after value in the
	// stored settings diff. Long forms are truncated, never stored whole.
	SecurityAuditSettingMaxValueLength = 2000
)

var (
	ErrSecurityAuditFilterInvalid    = errors.New("Invalid audit filters")
	ErrAuditSegmentUnavailable       = errors.New("audit segment recovery unavailable")
	ErrSecurityAuditRowNotFound      = errors.New("Audit record not found")
	ErrSecurityAuditRetentionInvalid = errors.New("Retention must be a whole number of days between 0 and 36500")
	ErrSecurityAuditExportFormat     = errors.New("Export format must be csv or json")
	ErrSecurityAuditChainUnsupported = errors.New("Audit chain verification is not supported on this log store")
	ErrSecurityAuditRawForbidden     = errors.New("Raw request access requires the log read permission")
)

// SecurityAuditQuery is the server-side filter of the security audit list.
// Contains-style fields are case-insensitive with literal wildcards; identity
// fields are exact matches. Every field is combined with AND.
type SecurityAuditQuery struct {
	ActorUserId    int
	ActorEmail     string // contains, case-insensitive
	Username       string // exact
	Query          string // contains over action, content and route
	Action         string // contains, case-insensitive
	Method         string // exact, upper case
	AuthMethod     string // exact
	ClientIP       string // exact
	Category       string // exact
	TokenRef       string // exact fingerprint
	RequestId      string // exact
	Success        *bool
	StartTimestamp int64 // inclusive
	EndTimestamp   int64 // inclusive
}

// SecurityAuditRow is the list projection. It never carries a request body.
type SecurityAuditRow struct {
	Id               int              `json:"id"`
	EventId          string           `json:"event_id"`
	CreatedAt        int64            `json:"created_at"`
	UserId           int              `json:"user_id"`
	Username         string           `json:"username"`
	ActorEmail       string           `json:"actor_email"`
	ActorRole        int              `json:"actor_role"`
	AuthMethod       string           `json:"auth_method"`
	CredentialMasked string           `json:"credential_masked"`
	Action           string           `json:"action"`
	Method           string           `json:"method"`
	Route            string           `json:"route"`
	RequestId        string           `json:"request_id"`
	Ip               string           `json:"ip"`
	ClientIP         string           `json:"client_ip"`
	UserAgent        string           `json:"user_agent"`
	Status           int              `json:"status"`
	Success          bool             `json:"success"`
	LatencyMs        int64            `json:"latency_ms"`
	Category         string           `json:"category"`
	Content          string           `json:"content"`
	Other            AuditOther       `json:"other"`
	RawRequest       *SecurityRawLink `json:"raw_request,omitempty"`
}

// SecurityRawLink points at the raw request snapshot the relay already stored
// for this request id. The body is never copied into the audit store.
type SecurityRawLink struct {
	Ref           string            `json:"ref"`
	Status        string            `json:"status"`
	CapturedBytes int               `json:"captured_bytes"`
	Truncated     bool              `json:"truncated"`
	CreatedAt     int64             `json:"created_at"`
	Payload       common.RawMessage `json:"payload,omitempty"`
}

// SecurityAuditPage is the paginated list response.
type SecurityAuditPage struct {
	Items    []*SecurityAuditRow `json:"items"`
	Total    int64               `json:"total"`
	Page     int                 `json:"page"`
	PageSize int                 `json:"page_size"`
}

// SecurityAuditDetail is one record with its settings diff and linked raw
// request metadata, plus the payload only when explicitly requested.
type SecurityAuditDetail struct {
	SecurityAuditRow
	ChangedSettings []SecurityAuditSettingChange `json:"changed_settings,omitempty"`
}

// SecurityAuditSettingChange records one changed system setting. A secret key
// keeps neither its value nor any digest: only the fact that it changed.
type SecurityAuditSettingChange struct {
	Key    string  `json:"key"`
	Before *string `json:"before"`
	After  *string `json:"after"`
	Secret bool    `json:"secret"`
}

// SecurityAuditExportRow is the flat shape used by the CSV/JSON export.
type SecurityAuditExportRow struct {
	EventId          string `json:"event_id"`
	CreatedAt        int64  `json:"created_at"`
	Category         string `json:"category"`
	Action           string `json:"action"`
	UserId           int    `json:"user_id"`
	Username         string `json:"username"`
	ActorEmail       string `json:"actor_email"`
	ActorRole        int    `json:"actor_role"`
	AuthMethod       string `json:"auth_method"`
	CredentialMasked string `json:"credential_masked"`
	Method           string `json:"method"`
	Route            string `json:"route"`
	RequestId        string `json:"request_id"`
	Ip               string `json:"ip"`
	UserAgent        string `json:"user_agent"`
	Status           int    `json:"status"`
	Success          bool   `json:"success"`
	LatencyMs        int64  `json:"latency_ms"`
	Content          string `json:"content"`
}

// SecurityAuditActor names the operator of a clear or retention run.
type SecurityAuditActor struct {
	UserId     int
	Username   string
	Role       int
	Ip         string
	AuthMethod string
	RequestId  string
	UserAgent  string
}

// SecurityAuditClearRequest is the server-side input of a full clear. It has no
// filter on purpose: removing an arbitrary subset would break the middle of the
// chain without a verifiable boundary.
type SecurityAuditClearRequest struct {
	Actor SecurityAuditActor
}

// SecurityAuditClearResult reports the cleared business row count and the event
// id of the tombstone that survives the clear.
type SecurityAuditClearResult struct {
	Deleted          int64  `json:"deleted"`
	TombstoneEventId string `json:"tombstone_event_id"`
}

// SecurityAuditOutboxCleared is the safe delivery category of a pending outbox
// event a clear retired. It never carries a driver error or payload text.
const SecurityAuditOutboxCleared = "cleared"

// SecurityAuditChainState is the chain report served to the console. Partial is
// the same fact as Truncated: the scan stopped at its cap, so the result is not
// an end-to-end verification.
type SecurityAuditChainState struct {
	Supported       bool   `json:"supported"`
	Verifiable      bool   `json:"verifiable"`
	Partial         bool   `json:"partial"`
	Truncated       bool   `json:"truncated"`
	Reason          string `json:"reason,omitempty"`
	VerifiedRows    int64  `json:"verified_rows"`
	TotalRows       int64  `json:"total_rows"`
	LegacyRows      int64  `json:"legacy_rows,omitempty"`
	PreviousKeyRows int64  `json:"previous_key_rows,omitempty"`
	BrokenAtEventId string `json:"broken_at_event_id,omitempty"`
	FirstBrokenSeq  int64  `json:"first_broken_seq,omitempty"`
	MissingToSeq    int64  `json:"missing_to_seq,omitempty"`
	RetainedFromSeq int64  `json:"retained_from_seq,omitempty"`
	RetainedToSeq   int64  `json:"retained_to_seq,omitempty"`
	AnchorSeq       int64  `json:"anchor_seq,omitempty"`
	Generation      int64  `json:"generation"`
}

// SecurityAuditSettings is the retention and chain snapshot. RecordIPEnabled is
// a read-only projection of the same log_setting value the option list exposes,
// so the console reads one effective configuration instead of a second copy.
type SecurityAuditSettings struct {
	RetentionDays    int                     `json:"retention_days"`
	RetentionMinDays int                     `json:"retention_min_days"`
	RetentionMaxDays int                     `json:"retention_max_days"`
	RecordIPEnabled  bool                    `json:"record_ip_enabled"`
	Chain            SecurityAuditChainState `json:"chain"`
}

// SecurityAuditSummary powers the page badge.
type SecurityAuditSummary struct {
	Total         int64                   `json:"total"`
	Last24h       int64                   `json:"last_24h"`
	RetentionDays int                     `json:"retention_days"`
	Chain         SecurityAuditChainState `json:"chain"`
}

// SecurityAuditExcludeInternal drops the reserved chain checkpoint row. The
// decision uses the constant event id only: category and action are business
// writable fields a foreign writer could otherwise spoof.
func SecurityAuditExcludeInternal(query *gorm.DB) *gorm.DB {
	return query.Where("event_id <> ?", AuditChainCheckpointEventId)
}

// securityAuditLikeEscape is the LIKE escape character. It is deliberately not
// a backslash: MySQL treats a trailing backslash inside the literal as a quote
// escape, so ESCAPE '\' does not parse there. The repository already uses '!'
// for the same reason in model/token.go and model/log.go.
const securityAuditLikeEscape = "!"

// securityAuditLikePattern turns a user substring into a LIKE pattern where %,
// _ and the escape character match themselves. The escape character is escaped
// first so the later substitutions cannot create a new escape sequence.
func securityAuditLikePattern(value string) string {
	escaped := strings.NewReplacer(
		securityAuditLikeEscape, securityAuditLikeEscape+securityAuditLikeEscape,
		`%`, securityAuditLikeEscape+`%`,
		`_`, securityAuditLikeEscape+`_`,
	).Replace(value)
	return "%" + escaped + "%"
}

// securityAuditContains applies a case-insensitive contains match. The ESCAPE
// clause is portable across SQLite, MySQL and PostgreSQL.
func securityAuditContains(query *gorm.DB, column, value string) *gorm.DB {
	return query.Where("LOWER("+column+") LIKE LOWER(?) ESCAPE '"+securityAuditLikeEscape+"'",
		securityAuditLikePattern(strings.TrimSpace(value)))
}

func (filter SecurityAuditQuery) apply(query *gorm.DB) *gorm.DB {
	if filter.ActorUserId > 0 {
		query = query.Where("user_id = ?", filter.ActorUserId)
	}
	if value := strings.TrimSpace(filter.ActorEmail); value != "" {
		query = securityAuditContains(query, "actor_email", value)
	}
	if value := strings.TrimSpace(filter.Username); value != "" {
		query = query.Where("username = ?", value)
	}
	if value := strings.TrimSpace(filter.Query); value != "" {
		pattern := securityAuditLikePattern(value)
		clause := "LOWER(%s) LIKE LOWER(?) ESCAPE '" + securityAuditLikeEscape + "'"
		query = query.Where(
			"("+fmt.Sprintf(clause, "action")+" OR "+fmt.Sprintf(clause, "content")+" OR "+fmt.Sprintf(clause, "route")+")",
			pattern, pattern, pattern)
	}
	if value := strings.TrimSpace(filter.Action); value != "" {
		query = securityAuditContains(query, "action", value)
	}
	if value := strings.TrimSpace(filter.Method); value != "" {
		query = query.Where("UPPER(method) = ?", strings.ToUpper(value))
	}
	if value := strings.TrimSpace(filter.AuthMethod); value != "" {
		query = query.Where("auth_method = ?", value)
	}
	if value := strings.TrimSpace(filter.ClientIP); value != "" {
		query = query.Where("ip = ?", value)
	}
	if value := strings.TrimSpace(filter.Category); value != "" {
		query = query.Where("category = ?", value)
	}
	if value := strings.TrimSpace(filter.TokenRef); value != "" {
		query = query.Where("token_ref = ?", value)
	}
	if value := strings.TrimSpace(filter.RequestId); value != "" {
		query = query.Where("request_id = ?", value)
	}
	if filter.Success != nil {
		query = query.Where("success = ?", *filter.Success)
	}
	if filter.StartTimestamp > 0 {
		query = query.Where("created_at >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp > 0 {
		query = query.Where("created_at <= ?", filter.EndTimestamp)
	}
	return query
}

// Validate rejects malformed filter values instead of silently widening them.
func (filter SecurityAuditQuery) Validate() error {
	if filter.StartTimestamp < 0 || filter.EndTimestamp < 0 {
		return ErrSecurityAuditFilterInvalid
	}
	if filter.EndTimestamp > 0 && filter.EndTimestamp < filter.StartTimestamp {
		return ErrSecurityAuditFilterInvalid
	}
	if !ValidAuditCategory(filter.Category) {
		return ErrSecurityAuditFilterInvalid
	}
	if !ValidTokenFingerprint(filter.TokenRef) {
		return ErrSecurityAuditFilterInvalid
	}
	return nil
}

// NormalizeSecurityAuditPage bounds the page request before it reaches SQL.
func NormalizeSecurityAuditPage(page, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = SecurityAuditDefaultPageSize
	}
	return page, min(pageSize, SecurityAuditMaxPageSize)
}

// securityAuditSelectColumns is the list projection: it deliberately omits
// token_ref and never touches the raw request store.
const securityAuditSelectColumns = "id, event_id, user_id, username, actor_email, actor_role, created_at, " +
	"category, action, auth_method, ip, user_agent, method, route, status, success, request_id, " +
	"content, other, latency_ms, credential_masked"

// securityAuditViewerRole is the role an audit read is projected for. Root sees
// every actor and the privileged metadata; an admin holding only audit:read sees
// the same rows the existing /api/audit endpoint exposes, which is how that
// endpoint already protects root-actor history.
type securityAuditViewerRole int

const (
	securityAuditViewerRoleAdmin securityAuditViewerRole = iota
	securityAuditViewerRoleRoot
)

// NewSecurityAuditViewerRole clamps a viewer role to the two projections this
// API serves, so an unexpected value can never widen visibility.
func NewSecurityAuditViewerRole(role int) securityAuditViewerRole {
	if common.NormalizeRole(role) >= common.RoleRootUser {
		return securityAuditViewerRoleRoot
	}
	return securityAuditViewerRoleAdmin
}

// securityAuditApplyViewer applies the same actor_role filter and metadata
// projection as GetAuditLogs, so the new read path cannot become a wider view of
// root-actor records than the endpoint /api/audit already serves.
func securityAuditApplyViewer(query *gorm.DB, viewer securityAuditViewerRole) *gorm.DB {
	if viewer == securityAuditViewerRoleRoot {
		return query
	}
	return query.Where("actor_role IN ?", common.NonRootAuditActorRoles())
}

// securityAuditProjectOther strips the privileged metadata a non-root viewer
// must never receive. Rows keep AdminInfo and AuditInfo, matching the existing
// admin projection.
func securityAuditProjectOther(other *AuditOther, viewer securityAuditViewerRole) {
	if other == nil || viewer == securityAuditViewerRoleRoot {
		return
	}
	other.RootInfo = nil
}

// SecurityAuditRowFromLog projects one stored row into the list shape and
// redacts it again, so rows written before the masking rules existed never
// surface a credential.
func SecurityAuditRowFromLog(entry *AuditLog) *SecurityAuditRow {
	return SecurityAuditRowForViewer(entry, securityAuditViewerRoleRoot)
}

// SecurityAuditRowForViewer projects one stored row for a specific viewer role.
func SecurityAuditRowForViewer(entry *AuditLog, viewer securityAuditViewerRole) *SecurityAuditRow {
	if entry == nil {
		return nil
	}
	// Redact before projecting: the metadata pointers are shared, so a later
	// in-place redaction would otherwise be observed inconsistently.
	RedactAuditSecrets(entry)
	securityAuditProjectOther(&entry.Other, viewer)
	entry.Route = securityAuditRedactText(entry.Route)
	entry.Content = securityAuditRedactText(entry.Content)
	entry.UserAgent = securityAuditRedactText(entry.UserAgent)
	return &SecurityAuditRow{
		Id: entry.Id, EventId: entry.EventId, CreatedAt: entry.CreatedAt,
		UserId: entry.UserId, Username: entry.Username, ActorEmail: entry.ActorEmail,
		ActorRole: entry.ActorRole, AuthMethod: entry.AuthMethod,
		CredentialMasked: common.MaskCredential(entry.CredentialMasked),
		Action:           entry.Action, Method: entry.Method, Route: entry.Route, RequestId: entry.RequestId,
		Ip: entry.Ip, ClientIP: entry.Ip, UserAgent: entry.UserAgent,
		Status: entry.Status, Success: entry.Success, LatencyMs: entry.LatencyMs,
		Category: entry.Category, Content: entry.Content, Other: entry.Other,
	}
}

// securityAuditReadContext enables the JSON decoding options the existing audit
// reader uses on ClickHouse, so metadata keeps its structure there too.
func securityAuditReadContext(query *gorm.DB) *gorm.DB {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return query
	}
	return query.WithContext(clickhouse.Context(query.Statement.Context, clickhouse.WithSettings(clickhouse.Settings{
		"output_format_native_write_json_as_string": 1,
		"output_format_json_quote_64bit_integers":   0,
	})))
}

// QuerySecurityAuditLogs returns one page and the total of the full filter set.
// viewerRole selects the same actor_role filter and metadata projection as the
// existing /api/audit reader, so an admin holding only audit:read cannot list
// root-actor records through this endpoint.
func QuerySecurityAuditLogs(ctx context.Context, filter SecurityAuditQuery, page, pageSize, viewerRole int) (SecurityAuditPage, error) {
	result := SecurityAuditPage{Items: make([]*SecurityAuditRow, 0), Page: page, PageSize: pageSize}
	if err := filter.Validate(); err != nil {
		return result, err
	}
	if LOG_DB == nil {
		return result, errors.New("log database unavailable")
	}
	viewer := NewSecurityAuditViewerRole(viewerRole)
	page, result.PageSize = NormalizeSecurityAuditPage(page, pageSize)
	result.Page = page
	query := securityAuditApplyViewer(SecurityAuditExcludeInternal(LOG_DB.WithContext(ctx).Model(&AuditLog{})), viewer)
	query = filter.apply(query)
	if err := query.Count(&result.Total).Error; err != nil {
		return result, err
	}
	entries := make([]*AuditLog, 0)
	if err := securityAuditReadContext(query).Select(securityAuditSelectColumns).
		Order("created_at DESC").Order("id DESC").
		Offset((page - 1) * result.PageSize).Limit(result.PageSize).
		Find(&entries).Error; err != nil {
		return result, err
	}
	for _, entry := range entries {
		result.Items = append(result.Items, SecurityAuditRowForViewer(entry, viewer))
	}
	return result, nil
}

// StreamSecurityAuditLogs walks the filtered rows newest first for an export.
// It re-applies the same viewer filter, projection and redaction as the list.
func StreamSecurityAuditLogs(ctx context.Context, filter SecurityAuditQuery, viewerRole int, visit func(*SecurityAuditExportRow) error) (int, error) {
	if err := filter.Validate(); err != nil {
		return 0, err
	}
	if LOG_DB == nil {
		return 0, errors.New("log database unavailable")
	}
	viewer := NewSecurityAuditViewerRole(viewerRole)
	query := securityAuditReadContext(securityAuditApplyViewer(SecurityAuditExcludeInternal(LOG_DB.WithContext(ctx).Model(&AuditLog{})), viewer))
	query = filter.apply(query)
	rows, err := query.Select(securityAuditSelectColumns).Order("created_at DESC").Order("id DESC").Rows()
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var entry AuditLog
		if err := LOG_DB.ScanRows(rows, &entry); err != nil {
			return count, err
		}
		RedactAuditSecrets(&entry)
		securityAuditProjectOther(&entry.Other, viewer)
		row := &SecurityAuditExportRow{
			EventId: entry.EventId, CreatedAt: entry.CreatedAt, Category: entry.Category, Action: entry.Action,
			UserId: entry.UserId, Username: entry.Username, ActorEmail: entry.ActorEmail, ActorRole: entry.ActorRole,
			AuthMethod: entry.AuthMethod, CredentialMasked: common.MaskCredential(entry.CredentialMasked),
			Method: entry.Method, Route: securityAuditRedactText(entry.Route), RequestId: entry.RequestId, Ip: entry.Ip,
			UserAgent: securityAuditRedactText(entry.UserAgent), Status: entry.Status, Success: entry.Success,
			LatencyMs: entry.LatencyMs, Content: securityAuditRedactText(entry.Content),
		}
		if err := visit(row); err != nil {
			return count, err
		}
		count++
	}
	return count, rows.Err()
}

// GetSecurityAuditDetail returns one business audit record by event id for a
// viewer role. A non-root viewer receives only the rows and metadata the
// existing audit endpoint exposes.
func GetSecurityAuditDetail(ctx context.Context, eventId string, includeRaw bool, viewerRole int) (*SecurityAuditDetail, error) {
	eventId = strings.TrimSpace(eventId)
	if eventId == "" || len(eventId) > 64 || eventId == AuditChainCheckpointEventId {
		return nil, ErrSecurityAuditRowNotFound
	}
	if LOG_DB == nil {
		return nil, errors.New("log database unavailable")
	}
	viewer := NewSecurityAuditViewerRole(viewerRole)
	query := securityAuditApplyViewer(securityAuditReadContext(SecurityAuditExcludeInternal(LOG_DB.WithContext(ctx).Model(&AuditLog{}))), viewer)
	var entry AuditLog
	if err := query.Where("event_id = ?", eventId).Take(&entry).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSecurityAuditRowNotFound
		}
		return nil, err
	}
	detail := &SecurityAuditDetail{SecurityAuditRow: *SecurityAuditRowForViewer(&entry, viewer)}
	detail.ChangedSettings = securityAuditChangedSettings(entry.Other)
	detail.RawRequest = lookupSecurityRawRequest(ctx, entry.RequestId, includeRaw)
	return detail, nil
}

// securityAuditChangedSettings reads the structured settings diff from the
// existing option.update audit row and redacts the values again, so a value that
// became sensitive after the fact is not shown either.
func securityAuditChangedSettings(other AuditOther) []SecurityAuditSettingChange {
	if other.Op == nil || len(other.Op.Params) == 0 {
		return nil
	}
	raw, exists := other.Op.Params["changed_settings"]
	if !exists {
		return nil
	}
	encoded, err := common.Marshal(raw)
	if err != nil {
		return nil
	}
	var changes []SecurityAuditSettingChange
	if common.Unmarshal(encoded, &changes) != nil {
		return nil
	}
	for i := range changes {
		change := &changes[i]
		if change.Secret || SecurityAuditSensitiveKey(change.Key) {
			change.Secret, change.Before, change.After = true, nil, nil
			continue
		}
		if change.Before != nil {
			value := securityAuditRedactText(truncateRunes(*change.Before, SecurityAuditSettingMaxValueLength))
			change.Before = &value
		}
		if change.After != nil {
			value := securityAuditRedactText(truncateRunes(*change.After, SecurityAuditSettingMaxValueLength))
			change.After = &value
		}
	}
	return changes
}

// lookupSecurityRawRequest resolves the raw snapshot by request id. The existing
// request-content path enforces the surviving usage-log link and the retirement
// phase checks; a missing or retired snapshot leaves the link null instead of
// failing the audit detail.
func lookupSecurityRawRequest(ctx context.Context, requestId string, includePayload bool) *SecurityRawLink {
	if requestId == "" || LOG_DB == nil {
		return nil
	}
	var detail LogRequestDetail
	if err := LOG_DB.WithContext(ctx).Model(&LogRequestDetail{}).
		Select("ref").Where("request_id = ?", requestId).Order("created_at DESC").Take(&detail).Error; err != nil {
		return nil
	}
	if !ValidLogRequestContentRef(detail.Ref) {
		return nil
	}
	resolved, err := GetLogRequestDetail(ctx, detail.Ref)
	if err != nil || resolved == nil {
		return nil
	}
	link := &SecurityRawLink{
		Ref: resolved.Ref, Status: resolved.Status, CapturedBytes: resolved.CapturedBytes,
		Truncated: resolved.Truncated, CreatedAt: resolved.CreatedAt,
	}
	if includePayload {
		if payload, err := securityAuditRedactRawPayload(resolved.Payload); err == nil {
			link.Payload = payload
		}
	}
	return link
}

// securityAuditRedactRawPayload decodes a stored snapshot, redacts it with the
// same key rules the body-capture path uses, and re-encodes it. Any decode
// failure keeps the body hidden instead of returning it unredacted.
func securityAuditRedactRawPayload(payload LogRequestPayload) (common.RawMessage, error) {
	if len(payload) == 0 {
		return nil, nil
	}
	var value any
	if err := common.Unmarshal([]byte(payload), &value); err != nil {
		return nil, err
	}
	encoded, err := common.Marshal(securityRedactValue(value, 0))
	if err != nil {
		return nil, err
	}
	return common.RawMessage(encoded), nil
}

const (
	securityRedactedPlaceholder = "***"
	securityRedactMaxDepth      = 24
)

func securityRedactValue(value any, depth int) any {
	if depth > securityRedactMaxDepth {
		return securityRedactedPlaceholder
	}
	switch typed := value.(type) {
	case AuditFields:
		out := make(AuditFields, len(typed))
		for key, item := range typed {
			if SecurityAuditSensitiveKey(key) {
				out[key] = securityRedactedPlaceholder
				continue
			}
			out[key] = securityRedactValue(item, depth+1)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if SecurityAuditSensitiveKey(key) {
				out[key] = securityRedactedPlaceholder
				continue
			}
			out[key] = securityRedactValue(item, depth+1)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i := range typed {
			out[i] = securityRedactValue(typed[i], depth+1)
		}
		return out
	default:
		return typed
	}
}

// normalizeAuditKey lower-cases a key and drops separators, so private_key,
// privateKey and API-V3-Key share one judgement.
func normalizeAuditKey(key string) string {
	var builder strings.Builder
	builder.Grow(len(key))
	for _, r := range strings.ToLower(strings.TrimSpace(key)) {
		switch r {
		case '_', '-', '.', ' ':
			continue
		default:
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

var securityAuditSensitiveExactKeys = func() map[string]struct{} {
	keys := []string{
		"code", "codes", "pin", "cvv", "authorization", "proxyauthorization", "cookie", "setcookie",
		"xapikey", "apikey", "key", "customkey", "proxykey", "session", "sessionid", "sessionkey",
		"serviceaccount", "privatekey", "apiv3key", "password", "passwd", "secret", "token",
		"accesstoken", "refreshtoken", "idtoken", "clientsecret", "secretkey", "signingkey",
		"credential", "otp", "totp", "backupcode",
	}
	set := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		set[normalizeAuditKey(key)] = struct{}{}
	}
	return set
}()

var securityAuditSensitiveSubstrings = []string{
	"password", "passwd", "secret", "token", "apikey", "accesskey", "privatekey",
	"credential", "otp", "sessionkey", "serviceaccount",
}

// SecurityAuditSensitiveKey reports whether one key names a credential.
func SecurityAuditSensitiveKey(key string) bool {
	normalized := normalizeAuditKey(key)
	if _, ok := securityAuditSensitiveExactKeys[normalized]; ok {
		return true
	}
	for _, substring := range securityAuditSensitiveSubstrings {
		if strings.Contains(normalized, substring) {
			return true
		}
	}
	return false
}

// securityAuditRedactText removes inline credential values from free text such
// as content and routes: "password=value", "authorization: Bearer value" or any
// "<sensitive key><separator><value>" pair. Over-redaction is safe; a leaked
// value is not.
func securityAuditRedactText(text string) string {
	if text == "" {
		return text
	}
	lower := strings.ToLower(text)
	replacements := 0
	var builder strings.Builder
	builder.Grow(len(text))
	for index := 0; index < len(text); {
		consumed := 0
		for _, marker := range securityAuditSensitiveSubstrings {
			if !strings.HasPrefix(lower[index:], marker) {
				continue
			}
			// The marker must start a token, not sit inside a longer word.
			if index > 0 && isSecurityAuditWordByte(lower[index-1]) {
				continue
			}
			end := index + len(marker)
			for end < len(text) && isSecurityAuditWordByte(lower[end]) {
				end++
			}
			separator := end
			for separator < len(text) && (text[separator] == '=' || text[separator] == ':' || text[separator] == ' ' || text[separator] == '\t') {
				separator++
			}
			if separator == end {
				continue
			}
			valueEnd := separator
			for valueEnd < len(text) && !strings.ContainsRune(" \t,;&\"'\n\r", rune(text[valueEnd])) {
				valueEnd++
			}
			if valueEnd == separator {
				continue
			}
			builder.WriteString(text[index:end])
			builder.WriteString(text[end:separator])
			builder.WriteString(securityRedactedPlaceholder)
			index = valueEnd
			consumed = valueEnd
			replacements++
			break
		}
		if consumed > 0 {
			continue
		}
		builder.WriteByte(text[index])
		index++
	}
	if replacements == 0 {
		return text
	}
	return builder.String()
}

func isSecurityAuditWordByte(char byte) bool {
	return char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '_' || char == '-'
}

// RedactSecurityAuditFields returns a redacted shallow copy of one params map.
// The stored value is never modified, so a wrong rule cannot corrupt history.
func RedactSecurityAuditFields(fields AuditFields) AuditFields {
	if len(fields) == 0 {
		return fields
	}
	out := make(AuditFields, len(fields))
	for key, value := range fields {
		if SecurityAuditSensitiveKey(key) {
			out[key] = securityRedactedPlaceholder
			continue
		}
		out[key] = securityRedactValue(value, 0)
	}
	return out
}

// SecurityAuditSettingsDiff computes the before/after change set of one settings
// save. Only changed keys are recorded; a submitted secret is recorded as
// changed without any value or digest.
func SecurityAuditSettingsDiff(before, submitted map[string]string) []SecurityAuditSettingChange {
	changes := make([]SecurityAuditSettingChange, 0, len(submitted))
	for key, after := range submitted {
		previous, existed := before[key]
		if existed && previous == after {
			continue
		}
		if SecurityAuditSensitiveKey(key) {
			changes = append(changes, SecurityAuditSettingChange{Key: key, Secret: true})
			continue
		}
		change := SecurityAuditSettingChange{Key: key}
		value := securityAuditBoundSettingValue(previous)
		change.Before = &value
		afterValue := securityAuditBoundSettingValue(after)
		change.After = &afterValue
		changes = append(changes, change)
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Key < changes[j].Key })
	return changes
}

func securityAuditBoundSettingValue(value string) string {
	return securityAuditRedactText(truncateRunes(value, SecurityAuditSettingMaxValueLength))
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

// SecurityAuditRetentionCutoff converts a day setting into the timestamp before
// which rows may be trimmed. Zero keeps every row.
func SecurityAuditRetentionCutoff(days int, now time.Time) int64 {
	days = max(0, min(days, SecurityAuditRetentionMaxDays))
	if days == 0 {
		return 0
	}
	return now.Unix() - int64(days)*86400
}

type SecurityAuditSegmentResult struct {
	Generation int64  `json:"generation"`
	EventID    string `json:"event_id"`
}

// StartSecurityAuditSegment retains all old rows and the delivery fence. The
// operator event is the first signed row or the entire transition rolls back.
func StartSecurityAuditSegment(ctx context.Context, actor SecurityAuditActor, generation int64, identity AuthSessionIdentity) (SecurityAuditSegmentResult, error) {
	var result SecurityAuditSegmentResult
	if actor.UserId != identity.UserID || strings.HasPrefix(identity.SessionID, AccessTokenSessionPrefix) {
		return result, ErrUserSessionInactive
	}
	// Hold the authoritative user and session locks until the log transaction
	// finishes. When both stores share a database, reuse the same transaction.
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		var current User
		if err := tx.Select("id", "role", "username").First(&current, identity.UserID).Error; err != nil {
			return err
		}
		if current.Role != common.RoleRootUser {
			return ErrUserSessionInactive
		}
		actor.Username = current.Username
		logDB := LOG_DB
		if logDB == DB {
			logDB = tx
		}
		var err error
		result, err = startSecurityAuditSegment(ctx, logDB, actor, generation)
		return err
	})
	if err != nil {
		return SecurityAuditSegmentResult{}, err
	}
	return result, nil
}

func startSecurityAuditSegment(ctx context.Context, logDB *gorm.DB, actor SecurityAuditActor, generation int64) (SecurityAuditSegmentResult, error) {
	var result SecurityAuditSegmentResult
	if actor.Role != common.RoleRootUser || actor.UserId <= 0 || generation <= 0 || !common.CryptoSecretStable || common.CryptoSecret == "" ||
		logDB == nil || common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return result, ErrAuditSegmentUnavailable
	}
	err := logDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		head, err := loadAuditChainHead(tx, true)
		if err != nil {
			return err
		}
		if head == nil || head.Generation != generation || head.Seq <= 0 || auditChainCheckpointFault(head) != "" ||
			(!head.KeyChanged && head.SecretFingerprint == AuditChainSecretFingerprint() && head.MACFingerprint == AuditChainSecretFingerprint()) {
			return ErrAuditSegmentUnavailable
		}
		if reason, err := auditChainForeignGeneration(tx, head); err != nil {
			return err
		} else if reason != "" {
			return ErrAuditSegmentUnavailable
		}
		var extent struct{ FirstSeq, LastSeq, RowCount int64 }
		if err := tx.Model(&AuditLog{}).Where("chain_generation = ? AND event_id <> ?", generation, AuditChainCheckpointEventId).
			Select("COALESCE(MIN(chain_seq), 0) AS first_seq, COALESCE(MAX(chain_seq), 0) AS last_seq, COUNT(*) AS row_count").Scan(&extent).Error; err != nil {
			return err
		}
		if extent.FirstSeq <= 0 || extent.LastSeq != head.Seq || extent.LastSeq-extent.FirstSeq+1 != extent.RowCount {
			return ErrAuditSegmentUnavailable
		}
		var tail AuditLog
		if err := tx.Select("chain_hash").Where("chain_generation = ? AND chain_seq = ? AND event_id <> ?", generation, head.Seq, AuditChainCheckpointEventId).Limit(1).Find(&tail).Error; err != nil {
			return err
		}
		if tail.ChainHash != head.Hash {
			return ErrAuditSegmentUnavailable
		}
		head.PreviousSegments = append(head.PreviousSegments, AuditSealedSegment{Generation: generation, Rows: extent.RowCount, Seq: head.Seq, Hash: head.Hash})
		if err := SealAuditChainGeneration(tx, head, SecurityAuditActionStartSegment); err != nil {
			return err
		}
		entry := AuditLog{
			EventId: common.NewRequestId(), UserId: actor.UserId, Username: actor.Username, ActorRole: actor.Role,
			CreatedAt: common.GetTimestamp(), Category: AuditCategorySecurity, Action: SecurityAuditActionStartSegment,
			AuthMethod: actor.AuthMethod, Ip: actor.Ip, UserAgent: truncateRunes(actor.UserAgent, 512),
			Method: "POST", Route: "/api/security-audit/chain/segment", Status: 200, Success: true, RequestId: actor.RequestId,
			Content: fmt.Sprintf("Started audit segment %d after a signing key change. Segment %d retains %d unverified rows.", head.Generation, generation, extent.RowCount),
			Other: AuditOther{Op: &AuditOperation{Action: SecurityAuditActionStartSegment, Params: AuditFields{
				"previous_generation": generation, "generation": head.Generation, "retained_rows": extent.RowCount,
			}}},
		}
		inserted, err := AppendAuditChainEntry(tx, &entry)
		if err != nil {
			return err
		}
		if !inserted || entry.ChainSeq != 1 || entry.ChainGeneration != head.Generation {
			return ErrAuditSegmentUnavailable
		}
		result = SecurityAuditSegmentResult{Generation: head.Generation, EventID: entry.EventId}
		return nil
	})
	if err != nil {
		return SecurityAuditSegmentResult{}, err
	}
	return result, nil
}

// ClearSecurityAuditLogs deletes every business audit row in one transaction.
// The order is fixed by the core contract: lock the chain, capture count and
// range, delete business rows while keeping the checkpoint, seal the
// generation, then write the tombstone as the first row of the new generation.
// A tombstone therefore always survives a clear, and no history is re-signed.
func ClearSecurityAuditLogs(ctx context.Context, request SecurityAuditClearRequest) (SecurityAuditClearResult, error) {
	result := SecurityAuditClearResult{}
	if LOG_DB == nil {
		return result, errors.New("log database unavailable")
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return result, ErrSecurityAuditChainUnsupported
	}
	actor := request.Actor
	var fenceSeq int64
	err := LOG_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock the checkpoint once and reuse the same head for both the fence
		// raise and the seal. A second LockAuditChain would return a different
		// head, and sealing the first head would overwrite the fence the raise
		// just committed. The boundary read must also happen under this lock, so
		// an obligation enqueued (and already delivered) while this clear waited
		// is covered instead of being deleted and left unfenced for a retry.
		head, err := LockAuditChain(tx)
		if err != nil {
			return err
		}
		boundary, err := auditOutboxBoundaryLocked(tx)
		if err != nil {
			return err
		}
		fenceSeq = boundary
		if err := SecurityAuditExcludeInternal(tx.Model(&AuditLog{})).Count(&result.Deleted).Error; err != nil {
			return err
		}
		rangeParams := AuditFields{}
		var bounds []struct {
			CreatedAt int64
		}
		if err := SecurityAuditExcludeInternal(tx.Model(&AuditLog{})).
			Select("MIN(created_at) AS created_at").Scan(&bounds).Error; err != nil {
			return err
		}
		if len(bounds) > 0 && bounds[0].CreatedAt > 0 {
			rangeParams["start_timestamp"] = bounds[0].CreatedAt
		}
		bounds = nil
		if err := SecurityAuditExcludeInternal(tx.Model(&AuditLog{})).
			Select("MAX(created_at) AS created_at").Scan(&bounds).Error; err != nil {
			return err
		}
		if len(bounds) > 0 && bounds[0].CreatedAt > 0 {
			rangeParams["end_timestamp"] = bounds[0].CreatedAt
		}

		if err := SecurityAuditExcludeInternal(tx.Session(&gorm.Session{AllowGlobalUpdate: true})).
			Delete(&AuditLog{}).Error; err != nil {
			return err
		}
		// Raise the fence on the same head that was locked above and seal that
		// same head. raiseAuditClearWatermark would re-lock and return a second
		// head, so the seal that follows would write a metadata struct built from
		// the stale head and erase the fence value in the same transaction.
		if err := RaiseAuditChainOutboxFence(tx, head, fenceSeq); err != nil {
			return err
		}
		if err := SealAuditChainGeneration(tx, head, "clear"); err != nil {
			return err
		}

		params := AuditFields{"deleted": result.Deleted}
		for key, value := range rangeParams {
			params[key] = value
		}
		entry := AuditLog{
			EventId:    common.NewRequestId(),
			UserId:     actor.UserId,
			Username:   actor.Username,
			ActorRole:  actor.Role,
			CreatedAt:  common.GetTimestamp(),
			Category:   AuditCategorySecurity,
			Action:     SecurityAuditActionClear,
			AuthMethod: actor.AuthMethod,
			Ip:         actor.Ip,
			UserAgent:  truncateRunes(actor.UserAgent, 512),
			Method:     "POST",
			Route:      "/api/security-audit/clear",
			Status:     200,
			Success:    true,
			RequestId:  actor.RequestId,
			Content:    fmt.Sprintf("Audit cleared by %s: %d rows, %s", actor.Username, result.Deleted, securityAuditRangeText(params)),
			Other:      AuditOther{Op: &AuditOperation{Action: SecurityAuditActionClear, Params: params}},
		}
		if _, err := AppendAuditChainEntry(tx, &entry); err != nil {
			return err
		}
		result.TombstoneEventId = entry.EventId
		return nil
	})
	if err != nil {
		logger.LogError(ctx, common.LogText("audit clear failed"))
		return SecurityAuditClearResult{}, err
	}
	// The boundary is committed. Retiring its rows is bookkeeping: a failure here
	// leaves them pending, and the sink still refuses them by the waterline.
	if retired, retireErr := RetireAuditOutboxUpToFence(ctx, fenceSeq); retireErr != nil {
		// The boundary is committed and stays committed; a failure here only
		// leaves the fenced rows for the lazy path. The driver cause can carry
		// SQL and bound values, so the process log names the failed operation
		// instead of republishing it.
		logger.LogError(ctx, common.LogText("audit clear could not retire pending events"))
	} else if retired > 0 {
		logger.LogInfo(ctx, common.LogText("audit clear retired %d pending audit events", retired))
	}
	return result, nil
}

func securityAuditRangeText(params AuditFields) string {
	start, startOK := params["start_timestamp"]
	end, endOK := params["end_timestamp"]
	switch {
	case startOK && endOK:
		return fmt.Sprintf("%v to %v", start, end)
	case startOK:
		return fmt.Sprintf("from %v", start)
	case endOK:
		return fmt.Sprintf("to %v", end)
	default:
		return "no rows"
	}
}

// TrimSecurityAuditRetention removes the oldest rows across recovered segments.
// The chain is ordered by sequence, not by time: a row can be appended after an
// older one, so MAX(seq) of expired rows would delete a newer row that happens
// to sit at a lower sequence. The boundary is therefore the contiguous expired
// prefix counted from the smallest retained sequence, and the first retained row
// stops it. Rows after that boundary keep their original hashes and links, so
// nothing is re-signed. A cutoff of zero trims nothing.
func TrimSecurityAuditRetention(ctx context.Context, retentionDays int, actor SecurityAuditActor) (int64, error) {
	if retentionDays <= 0 {
		return 0, nil
	}
	if LOG_DB == nil {
		return 0, errors.New("log database unavailable")
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return 0, ErrSecurityAuditChainUnsupported
	}
	cutoffTimestamp := SecurityAuditRetentionCutoff(retentionDays, time.Now())
	var deleted int64
	err := LOG_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		head, err := LockAuditChain(tx)
		if err != nil {
			return err
		}
		if head.Generation == 0 {
			// Only rows written before the chain existed: there is no verifiable
			// boundary to trim against, so retention leaves them to a clear.
			return nil
		}
		if len(head.PreviousSegments) > 0 {
			if reason, err := auditChainForeignGeneration(tx, head); err != nil {
				return err
			} else if reason != "" {
				return fmt.Errorf("audit retention cannot verify sealed ranges: %s", reason)
			}
			for len(head.PreviousSegments) > 0 {
				oldest := &head.PreviousSegments[0]
				removed, err := trimSecurityAuditGeneration(tx, oldest.Generation, cutoffTimestamp)
				if err != nil {
					return err
				}
				deleted += removed
				oldest.Rows -= removed
				if oldest.Rows > 0 {
					break
				}
				head.PreviousSegments = head.PreviousSegments[1:]
			}
			// Append reloads the checkpoint. Persist its signed ranges first,
			// in the same transaction as the deletion and the retention event.
			if deleted > 0 {
				if err := AdvanceAuditChainHead(tx, head, head.Seq, head.Hash); err != nil {
					return err
				}
			}
		}
		if len(head.PreviousSegments) == 0 {
			removed, err := trimSecurityAuditGeneration(tx, head.Generation, cutoffTimestamp)
			if err != nil {
				return err
			}
			deleted += removed
		}
		if deleted == 0 {
			return nil
		}
		// Retention records what it removed. The core append refuses an entry
		// without an event id, and the append shares this transaction with the
		// delete, so a missing id would roll the whole trim back. A fresh id per
		// run is therefore required; the chain's own duplicate probe still keeps a
		// retried append from advancing the head twice.
		retentionEntry := AuditLog{
			EventId:  common.NewRequestId(),
			Category: AuditCategorySecurity, Action: SecurityAuditActionRetention, Status: 200, Success: true,
			CreatedAt: common.GetTimestamp(),
			UserId:    actor.UserId, Username: actor.Username, ActorRole: actor.Role, Ip: actor.Ip,
			AuthMethod: actor.AuthMethod, RequestId: actor.RequestId,
			Content: fmt.Sprintf("Audit retention trimmed %d rows older than %d days", deleted, retentionDays),
			Other: AuditOther{Op: &AuditOperation{Action: SecurityAuditActionRetention, Params: AuditFields{
				"deleted": deleted, "retention_days": retentionDays, "cutoff": cutoffTimestamp,
			}}},
		}
		if _, err := AppendAuditChainEntry(tx, &retentionEntry); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		logger.LogError(ctx, common.LogText("audit retention failed"))
		return 0, err
	}
	return deleted, nil
}

func trimSecurityAuditGeneration(tx *gorm.DB, generation, cutoffTimestamp int64) (int64, error) {
	boundary, found, err := securityAuditRetentionPrefix(tx, generation, cutoffTimestamp)
	if err != nil || !found {
		return 0, err
	}
	result := SecurityAuditExcludeInternal(tx.Model(&AuditLog{})).
		Where("chain_generation = ? AND chain_seq > 0 AND chain_seq <= ?", generation, boundary).
		Delete(&AuditLog{})
	return result.RowsAffected, result.Error
}

// securityAuditRetentionPrefix finds the last sequence of the contiguous expired
// prefix of one generation. The prefix ends right before the smallest sequence
// that is still retained, so a row appended later with an older timestamp can
// never pull a newer row into the trim. Two portable aggregates are enough; the
// chain is ordered by sequence, not by time.
func securityAuditRetentionPrefix(tx *gorm.DB, generation, cutoffTimestamp int64) (int64, bool, error) {
	retained := SecurityAuditExcludeInternal(tx.Model(&AuditLog{})).
		Where("chain_generation = ? AND chain_seq > 0", generation)
	var firstRetained []int64
	if err := retained.Session(&gorm.Session{}).
		Where("created_at >= ?", cutoffTimestamp).
		Select("COALESCE(MIN(chain_seq), 0)").Scan(&firstRetained).Error; err != nil {
		return 0, false, err
	}
	if len(firstRetained) > 0 && firstRetained[0] > 0 {
		return firstRetained[0] - 1, firstRetained[0] > 1, nil
	}
	// Nothing is retained: the whole generation is expired.
	var lastSeq []int64
	if err := retained.Session(&gorm.Session{}).
		Select("COALESCE(MAX(chain_seq), 0)").Scan(&lastSeq).Error; err != nil {
		return 0, false, err
	}
	if len(lastSeq) == 0 || lastSeq[0] <= 0 {
		return 0, false, nil
	}
	return lastSeq[0], true, nil
}

// GetSecurityAuditChainState verifies the retained chain and reports the real
// retained interval. A partial scan is never reported as verified.
func GetSecurityAuditChainState(ctx context.Context) SecurityAuditChainState {
	state := SecurityAuditChainState{}
	if LOG_DB == nil {
		return state
	}
	verification, err := VerifyAuditChain(ctx)
	if err != nil {
		// A read failure is reported as an unavailable chain, never as a
		// verified one. The storage cause stays with the caller; the process
		// log keeps only the failed operation.
		logger.LogError(ctx, common.LogText("audit chain verification failed"))
		return state
	}
	state.Supported = verification.Supported
	state.Verifiable = verification.Verifiable
	state.Partial = verification.Partial
	state.Truncated = verification.Partial
	state.Reason = verification.Reason
	state.VerifiedRows = verification.VerifiedRows
	state.LegacyRows = verification.LegacyRows
	state.PreviousKeyRows = verification.PreviousKeyRows
	// TotalRows is every retained business row, signed and legacy alike. Never
	// rebuild it from the per-pass counters: a partial scan would understate it.
	state.TotalRows = verification.TotalRows
	state.FirstBrokenSeq = verification.FirstBrokenSeq
	state.MissingToSeq = verification.MissingToSeq
	state.RetainedFromSeq = verification.RetainedFromSeq
	state.RetainedToSeq = verification.RetainedToSeq
	state.AnchorSeq = verification.AnchorSeq
	state.Generation = verification.Generation
	if !verification.Supported {
		// An unsupported sink (ClickHouse) still has rows worth showing.
		var total int64
		if err := SecurityAuditExcludeInternal(LOG_DB.WithContext(ctx).Model(&AuditLog{})).
			Count(&total).Error; err == nil {
			state.TotalRows = total
		}
	}
	if verification.FirstBrokenSeq > 0 {
		state.BrokenAtEventId = securityAuditEventAtSeq(ctx, verification.Generation, verification.FirstBrokenSeq)
	}
	return state
}

// securityAuditEventAtSeq resolves the event id of one chain position, so a
// break links straight to the row an investigator needs.
func securityAuditEventAtSeq(ctx context.Context, generation, seq int64) string {
	if LOG_DB == nil || seq <= 0 {
		return ""
	}
	var entry AuditLog
	if err := LOG_DB.WithContext(ctx).Select("event_id").
		Where("chain_generation = ? AND chain_seq = ?", generation, seq).Take(&entry).Error; err != nil {
		return ""
	}
	return entry.EventId
}

// GetSecurityAuditSettings returns the retention setting and the chain state.
func GetSecurityAuditSettings(ctx context.Context) SecurityAuditSettings {
	return SecurityAuditSettings{
		RetentionDays:    operation_setting.AuditRetentionDays(),
		RetentionMinDays: 0,
		RetentionMaxDays: SecurityAuditRetentionMaxDays,
		RecordIPEnabled:  operation_setting.RecordIPEnabled(),
		Chain:            GetSecurityAuditChainState(ctx),
	}
}

// GetSecurityAuditSummary returns the badge counts over authorized business
// rows, with the same root-actor visibility as the list and detail.
func GetSecurityAuditSummary(ctx context.Context, viewerRole int) (SecurityAuditSummary, error) {
	summary := SecurityAuditSummary{RetentionDays: operation_setting.AuditRetentionDays()}
	if LOG_DB == nil {
		return summary, errors.New("log database unavailable")
	}
	// Both counts read the same authorized scan, so one aggregate row carries
	// them instead of scanning the audit table twice. The threshold binds as a
	// Go value and the 24h window uses the same inclusive boundary as before.
	var counts struct {
		Total   int64
		Last24h int64
	}
	if err := securityAuditApplyViewer(SecurityAuditExcludeInternal(LOG_DB.WithContext(ctx).Model(&AuditLog{})), NewSecurityAuditViewerRole(viewerRole)).
		Select("COUNT(*) AS total, COALESCE(SUM(CASE WHEN created_at >= ? THEN 1 ELSE 0 END), 0) AS last24h", common.GetTimestamp()-86400).
		Scan(&counts).Error; err != nil {
		return summary, err
	}
	summary.Total, summary.Last24h = counts.Total, counts.Last24h
	summary.Chain = GetSecurityAuditChainState(ctx)
	return summary, nil
}

// WriteSecurityAuditCSV writes the header and one row per record. Cells that a
// spreadsheet would evaluate are prefixed with a single quote after RFC 4180
// quoting, and control characters are removed. The streaming header/row split
// lets an export write rows as they are read without buffering the full result.
func WriteSecurityAuditCSV(rows []SecurityAuditExportRow, write func([]byte) error) error {
	if err := WriteSecurityAuditCSVHeader(write); err != nil {
		return err
	}
	for _, row := range rows {
		if err := WriteSecurityAuditCSVRow(row, write); err != nil {
			return err
		}
	}
	return nil
}

// WriteSecurityAuditCSVHeader writes the fixed column header line.
func WriteSecurityAuditCSVHeader(write func([]byte) error) error {
	return writeSecurityAuditCSVLine(write, []string{
		"event_id", "created_at", "category", "action", "user_id", "username", "actor_email", "actor_role",
		"auth_method", "credential_masked", "method", "route", "request_id", "ip", "user_agent",
		"status", "success", "latency_ms", "content",
	})
}

// WriteSecurityAuditCSVRow writes one RFC 4180 data line.
func WriteSecurityAuditCSVRow(row SecurityAuditExportRow, write func([]byte) error) error {
	return writeSecurityAuditCSVLine(write, []string{
		row.EventId, strconv.FormatInt(row.CreatedAt, 10), row.Category, row.Action,
		strconv.Itoa(row.UserId), row.Username, row.ActorEmail, strconv.Itoa(row.ActorRole),
		row.AuthMethod, row.CredentialMasked, row.Method, row.Route, row.RequestId, row.Ip, row.UserAgent,
		strconv.Itoa(row.Status), strconv.FormatBool(row.Success), strconv.FormatInt(row.LatencyMs, 10), row.Content,
	})
}

func writeSecurityAuditCSVLine(write func([]byte) error, fields []string) error {
	var builder strings.Builder
	for i, field := range fields {
		if i > 0 {
			builder.WriteByte(',')
		}
		builder.WriteByte('"')
		builder.WriteString(strings.ReplaceAll(securityAuditCSVSafe(field), `"`, `""`))
		builder.WriteByte('"')
	}
	builder.WriteString("\r\n")
	return write([]byte(builder.String()))
}

// securityAuditCSVSafe removes control characters that would break the record
// layout and neutralizes the spreadsheet formula prefixes. The guard is judged
// on the first surviving character, so a stripped leading control byte cannot
// smuggle a formula prefix past it while a control byte in the middle is only
// removed.
func securityAuditCSVSafe(value string) string {
	value = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return r
		}
		if r == 0 || unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
	if value == "" {
		return value
	}
	switch value[0] {
	case '=', '+', '-', '@', '\t', '\r', '\n':
		return "'" + value
	}
	return value
}
