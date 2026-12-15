package model

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	SecurityAuditRange1h  = "1h"
	SecurityAuditRange24h = "24h"
	SecurityAuditRange7d  = "7d"
	SecurityAuditRange30d = "30d"

	SecurityAuditSensitiveKindRole       = "role"
	SecurityAuditSensitiveKindChannelKey = "channel_key"
	SecurityAuditSensitiveKindAPIToken   = "api_token"
	SecurityAuditSensitiveKindKeyReveal  = "key_reveal"
	SecurityAuditSensitiveKindOAuth      = "oauth"
	SecurityAuditSensitiveKindRetention  = "retention"
	SecurityAuditSensitiveKindOther      = "other"

	SecurityAuditAnomalyWindowSeconds  int64 = 30 * 24 * 60 * 60
	SecurityAuditOverviewWindowSeconds int64 = 7 * 24 * 60 * 60
	SecurityAuditEventMaxPageSize            = 100

	securityAuditEventScanLimit = 5000
	securityAuditBurstMinimum   = 3
	securityAuditEvidenceLimit  = 20
	securityAuditTopIPLimit     = 10
)

// SecurityAuditReservedCheckpointEventID is the reserved chain checkpoint row of
// the audit core slice. It is internal bookkeeping, never a business event, and
// is excluded from every projection by this identity alone: action and category
// are writable by business code, so neither may serve as the marker.
const SecurityAuditReservedCheckpointEventID = AuditChainCheckpointEventId

var ErrSecurityAuditQuery = errors.New("invalid security audit query")

// SecurityAuditRangeSeconds resolves a supported window name.
func SecurityAuditRangeSeconds(name string) (int64, bool) {
	switch name {
	case SecurityAuditRange1h:
		return 3600, true
	case SecurityAuditRange24h:
		return 24 * 60 * 60, true
	case SecurityAuditRange7d:
		return 7 * 24 * 60 * 60, true
	case SecurityAuditRange30d:
		return SecurityAuditAnomalyWindowSeconds, true
	default:
		return 0, false
	}
}

// SecurityAuditEventView is the API projection of one audit row. The business
// identity is the string event_id; the numeric row id never leaves the store.
type SecurityAuditEventView struct {
	EventID    string     `json:"event_id"`
	UserID     int        `json:"user_id"`
	Username   string     `json:"username"`
	ActorRole  int        `json:"actor_role"`
	CreatedAt  int64      `json:"created_at"`
	Category   string     `json:"category"`
	Action     string     `json:"action"`
	AuthMethod string     `json:"auth_method"`
	IP         string     `json:"ip"`
	Status     int        `json:"status"`
	Success    bool       `json:"success"`
	Outcome    string     `json:"outcome"`
	RequestID  string     `json:"request_id"`
	Content    string     `json:"content"`
	Other      AuditOther `json:"other"`
}

func securityAuditEventView(entry *AuditLog, viewerRole int) SecurityAuditEventView {
	projected := *entry
	RedactAuditSecrets(&projected)
	if viewerRole > 0 && viewerRole < common.RoleRootUser {
		projected.Other.RootInfo = nil
	}
	entry = &projected
	outcome := "failure"
	if entry.Success {
		outcome = "success"
	}
	return SecurityAuditEventView{
		EventID: entry.EventId, UserID: entry.UserId, Username: entry.Username, ActorRole: entry.ActorRole,
		CreatedAt: entry.CreatedAt, Category: entry.Category, Action: entry.Action,
		AuthMethod: entry.AuthMethod, IP: entry.Ip, Status: entry.Status, Success: entry.Success,
		Outcome: outcome, RequestID: entry.RequestId, Content: entry.Content, Other: entry.Other,
	}
}

// SecurityAuditEventQuery selects business audit rows. ViewerRole applies the
// actor visibility of the existing audit listing: below root, events of root and
// unknown actors stay hidden. Zero disables that filter, which is only correct
// for internal evidence resolution that re-applies it separately.
type SecurityAuditEventQuery struct {
	ViewerRole     int
	EventID        string
	Username       string
	Category       string
	Action         string
	IP             string
	RequestID      string
	StartTimestamp int64
	EndTimestamp   int64
	Success        *bool
	Page           int
	PageSize       int
}

func (query SecurityAuditEventQuery) normalized() (SecurityAuditEventQuery, error) {
	if query.Page < 0 || query.PageSize < 0 || query.StartTimestamp < 0 || query.EndTimestamp < 0 {
		return query, ErrSecurityAuditQuery
	}
	if query.EndTimestamp > 0 && query.EndTimestamp < query.StartTimestamp {
		return query, ErrSecurityAuditQuery
	}
	if query.Page == 0 {
		query.Page = 1
	}
	if query.PageSize == 0 {
		query.PageSize = 20
	}
	if query.PageSize > SecurityAuditEventMaxPageSize {
		query.PageSize = SecurityAuditEventMaxPageSize
	}
	return query, nil
}

// securityAuditBusinessQuery is the single decision point for "is this row a
// business audit event", and it also applies actor visibility.
func securityAuditBusinessQuery(ctx context.Context, viewerRole int) *gorm.DB {
	query := LOG_DB.WithContext(ctx).Model(&AuditLog{}).
		Where("event_id <> ?", SecurityAuditReservedCheckpointEventID)
	if viewerRole > 0 && viewerRole < common.RoleRootUser {
		query = query.Where("actor_role IN ?", []int{common.RoleCommonUser, common.RoleAdminUser})
	}
	return query
}

func securityAuditApplyFilters(query *gorm.DB, filter SecurityAuditEventQuery) *gorm.DB {
	if filter.EventID != "" {
		query = query.Where("event_id = ?", filter.EventID)
	}
	if filter.Username != "" {
		query = query.Where("username = ?", filter.Username)
	}
	if filter.Category != "" {
		query = query.Where("category = ?", filter.Category)
	}
	if filter.Action != "" {
		query = query.Where("action = ?", filter.Action)
	}
	if filter.IP != "" {
		query = query.Where("ip = ?", filter.IP)
	}
	if filter.RequestID != "" {
		query = query.Where("request_id = ?", filter.RequestID)
	}
	if filter.StartTimestamp > 0 {
		query = query.Where("created_at >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp > 0 {
		query = query.Where("created_at <= ?", filter.EndTimestamp)
	}
	if filter.Success != nil {
		query = query.Where("success = ?", *filter.Success)
	}
	return query
}

// QuerySecurityAuditRows returns one page of business audit rows, newest first.
func QuerySecurityAuditRows(ctx context.Context, filter SecurityAuditEventQuery) ([]*AuditLog, int64, error) {
	filter, err := filter.normalized()
	if err != nil {
		return nil, 0, err
	}
	if LOG_DB == nil {
		return nil, 0, ErrSecurityAuditQuery
	}
	build := func() *gorm.DB {
		return securityAuditApplyFilters(securityAuditBusinessQuery(ctx, filter.ViewerRole), filter)
	}
	var total int64
	if err := build().Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]*AuditLog, 0)
	if err := build().Order("created_at DESC").Order("event_id DESC").
		Offset((filter.Page - 1) * filter.PageSize).Limit(filter.PageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// securityAuditRowsByRequestIDs resolves the audit events that carry any of the
// given request ids. This links request diagnostics back to audit rows without
// copying anything from the diagnostics into the audit store.
func securityAuditRowsByRequestIDs(ctx context.Context, viewerRole int, requestIDs []string) (map[string][]string, error) {
	linked := make(map[string][]string, len(requestIDs))
	if len(requestIDs) == 0 || LOG_DB == nil {
		return linked, nil
	}
	type row struct {
		EventId   string
		RequestId string
	}
	var rows []row
	if err := securityAuditBusinessQuery(ctx, viewerRole).
		Where("request_id IN ?", requestIDs).
		Select("event_id", "request_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, entry := range rows {
		linked[entry.RequestId] = append(linked[entry.RequestId], entry.EventId)
	}
	return linked, nil
}

type SecurityAuditOutcomeCounts struct {
	Total   int64 `json:"total"`
	Success int64 `json:"success"`
	Failure int64 `json:"failure"`
}

type SecurityAuditCategoryCount struct {
	Category     string `json:"category"`
	Count        int64  `json:"count"`
	SuccessCount int64  `json:"success_count"`
	FailureCount int64  `json:"failure_count"`
}

type SecurityAuditIPCount struct {
	IP           string `json:"ip"`
	Count        int64  `json:"count"`
	SuccessCount int64  `json:"success_count"`
	FailureCount int64  `json:"failure_count"`
}

// SecurityAuditCoverage states what the numbers cover. The stored data has no
// country source, so source addresses are reported as IP only.
type SecurityAuditCoverage struct {
	AuditWindowStart   int64  `json:"audit_window_start"`
	AuditWindowEnd     int64  `json:"audit_window_end"`
	FailedLoginsSource string `json:"failed_logins_source"`
	BlockedBurstSource string `json:"blocked_burst_source"`
	CountrySource      string `json:"country_source"`
	CoverageStartedAt  int64  `json:"coverage_started_at"`
}

type SecurityAuditOverview struct {
	Range          string                       `json:"range"`
	GeneratedAt    int64                        `json:"generated_at"`
	Total          int64                        `json:"total"`
	Last24h        SecurityAuditOutcomeCounts   `json:"last_24h"`
	HighRisk       int64                        `json:"high_risk"`
	ChainOK        bool                         `json:"chain_ok"`
	ChainStatus    string                       `json:"chain_status"`
	Categories     []SecurityAuditCategoryCount `json:"categories"`
	FailedLogins   int64                        `json:"failed_logins"`
	TopIPs         []SecurityAuditIPCount       `json:"top_ips"`
	RecentHighRisk []SecurityAuditEventView     `json:"recent_high_risk"`
	Coverage       SecurityAuditCoverage        `json:"coverage"`
}

func securityAuditHighRisk(query *gorm.DB) *gorm.DB {
	return query.Where("success = ?", false).Where("category IN ?", []string{AuditCategoryLogin, AuditCategorySecurity})
}

// GetSecurityAuditOverview reports every retained business event. It is the
// root-visible view.
func GetSecurityAuditOverview(ctx context.Context, now int64, rangeName string) (SecurityAuditOverview, error) {
	return GetSecurityAuditOverviewFor(ctx, common.RoleRootUser, now, rangeName)
}

// GetSecurityAuditOverviewFor reports the retained window for one viewer. The
// window is the fixed 7-day retention view, so the requested range selects
// nothing else and a client cannot widen the query.
func GetSecurityAuditOverviewFor(ctx context.Context, viewerRole int, now int64, rangeName string) (SecurityAuditOverview, error) {
	overview := SecurityAuditOverview{
		Range: rangeName, GeneratedAt: now,
		Categories: []SecurityAuditCategoryCount{}, TopIPs: []SecurityAuditIPCount{}, RecentHighRisk: []SecurityAuditEventView{},
	}
	if rangeName != SecurityAuditRange24h && rangeName != SecurityAuditRange7d {
		return overview, ErrSecurityAuditQuery
	}
	if LOG_DB == nil {
		return overview, ErrSecurityAuditQuery
	}
	windowStart := now - SecurityAuditOverviewWindowSeconds
	window := func(start int64) *gorm.DB {
		return securityAuditBusinessQuery(ctx, viewerRole).Where("created_at >= ?", start).Where("created_at <= ?", now)
	}
	outcomes := func(start int64) (SecurityAuditOutcomeCounts, error) {
		counts := SecurityAuditOutcomeCounts{}
		if err := window(start).Count(&counts.Total).Error; err != nil {
			return counts, err
		}
		if err := window(start).Where("success = ?", true).Count(&counts.Success).Error; err != nil {
			return counts, err
		}
		counts.Failure = counts.Total - counts.Success
		return counts, nil
	}
	var err error
	if overview.Last24h, err = outcomes(now - 24*60*60); err != nil {
		return overview, err
	}
	windowCounts, err := outcomes(windowStart)
	if err != nil {
		return overview, err
	}
	overview.Total = windowCounts.Total
	for _, category := range []string{AuditCategoryLogin, AuditCategorySecurity, AuditCategoryOperation, AuditCategoryAccessToken} {
		entry := SecurityAuditCategoryCount{Category: category}
		if err := window(windowStart).Where("category = ?", category).Count(&entry.Count).Error; err != nil {
			return overview, err
		}
		if entry.Count == 0 {
			continue
		}
		if err := window(windowStart).Where("category = ? AND success = ?", category, true).Count(&entry.SuccessCount).Error; err != nil {
			return overview, err
		}
		entry.FailureCount = entry.Count - entry.SuccessCount
		overview.Categories = append(overview.Categories, entry)
	}
	if err := window(windowStart).Where("category = ? AND success = ?", AuditCategoryLogin, false).Count(&overview.FailedLogins).Error; err != nil {
		return overview, err
	}
	if err := securityAuditHighRisk(window(windowStart)).Count(&overview.HighRisk).Error; err != nil {
		return overview, err
	}
	type ipTotal struct {
		IP    string
		Count int64
	}
	var totals []ipTotal
	if err := window(windowStart).Where("ip <> ?", "").Select("ip, COUNT(*) AS count").
		Group("ip").Order("count DESC").Order("ip ASC").Limit(securityAuditTopIPLimit).Scan(&totals).Error; err != nil {
		return overview, err
	}
	if len(totals) > 0 {
		ips := make([]string, 0, len(totals))
		for _, entry := range totals {
			ips = append(ips, entry.IP)
		}
		type ipFailures struct {
			IP           string
			FailureCount int64
		}
		var failures []ipFailures
		if err := window(windowStart).Where("ip IN ? AND success = ?", ips, false).
			Select("ip, COUNT(*) AS failure_count").Group("ip").Scan(&failures).Error; err != nil {
			return overview, err
		}
		failureByIP := make(map[string]int64, len(failures))
		for _, entry := range failures {
			failureByIP[entry.IP] = entry.FailureCount
		}
		for _, entry := range totals {
			failure := failureByIP[entry.IP]
			overview.TopIPs = append(overview.TopIPs, SecurityAuditIPCount{
				IP: entry.IP, Count: entry.Count, FailureCount: failure, SuccessCount: entry.Count - failure,
			})
		}
	}
	var recent []*AuditLog
	if err := securityAuditHighRisk(window(windowStart)).Order("created_at DESC").Order("event_id DESC").
		Limit(securityAuditTopIPLimit).Find(&recent).Error; err != nil {
		return overview, err
	}
	for _, entry := range recent {
		overview.RecentHighRisk = append(overview.RecentHighRisk, securityAuditEventView(entry, viewerRole))
	}
	overview.ChainOK, overview.ChainStatus = securityAuditChainState(ctx)
	overview.Coverage = SecurityAuditCoverage{
		AuditWindowStart: windowStart, AuditWindowEnd: now,
		FailedLoginsSource: "audit_logs", BlockedBurstSource: "request_error_monitor_occurrences", CountrySource: "ip",
	}
	var earliest struct{ CreatedAt *int64 }
	if err := securityAuditBusinessQuery(ctx, viewerRole).Select("MIN(created_at) AS created_at").Scan(&earliest).Error; err != nil {
		return overview, err
	}
	if earliest.CreatedAt != nil {
		overview.Coverage.CoverageStartedAt = *earliest.CreatedAt
	}
	return overview, nil
}

type SecurityAuditAuthenticationFilter struct {
	ViewerRole int
	Range      string
	Outcome    string
	IP         string
	Username   string
	Page       int
	PageSize   int
}

type SecurityAuditBurst struct {
	ActorUserID *int     `json:"actor_user_id,omitempty"`
	Username    string   `json:"username,omitempty"`
	IP          string   `json:"ip,omitempty"`
	Count       int64    `json:"count"`
	WindowStart int64    `json:"window_start"`
	WindowEnd   int64    `json:"window_end"`
	EventIDs    []string `json:"event_ids"`
}

type SecurityAuditAuthenticationPage struct {
	Events   []SecurityAuditEventView `json:"events"`
	Total    int64                    `json:"total"`
	Page     int                      `json:"page"`
	PageSize int                      `json:"page_size"`
	Bursts   []SecurityAuditBurst     `json:"bursts"`
}

// securityAuditAuthenticationQuery selects the rows written by the login, MFA,
// passkey and session flows: login events carry the login category, while the
// auth.* actions are written by the flows themselves.
func securityAuditAuthenticationQuery(ctx context.Context, viewerRole int, start, end int64) *gorm.DB {
	return securityAuditBusinessQuery(ctx, viewerRole).
		Where("(category = ? OR action LIKE ? OR action LIKE ? OR action LIKE ? OR action IN ?)",
			AuditCategoryLogin, "auth.%", "user.2fa_%", "user.passkey_%",
			[]string{"user.password_change", "user.password_set", "user.password_reset", "user.login_verification_update"}).
		Where("created_at >= ?", start).Where("created_at <= ?", end)
}

func GetSecurityAuditAuthentication(ctx context.Context, now int64, filter SecurityAuditAuthenticationFilter) (SecurityAuditAuthenticationPage, error) {
	result := SecurityAuditAuthenticationPage{Events: []SecurityAuditEventView{}, Bursts: []SecurityAuditBurst{}}
	seconds, ok := SecurityAuditRangeSeconds(filter.Range)
	if !ok || LOG_DB == nil {
		return result, ErrSecurityAuditQuery
	}
	if filter.Outcome != "" && filter.Outcome != "success" && filter.Outcome != "failure" {
		return result, ErrSecurityAuditQuery
	}
	if filter.Page < 0 || filter.PageSize < 0 {
		return result, ErrSecurityAuditQuery
	}
	if filter.Page == 0 {
		filter.Page = 1
	}
	if filter.PageSize == 0 {
		filter.PageSize = 20
	}
	if filter.PageSize > SecurityAuditEventMaxPageSize {
		filter.PageSize = SecurityAuditEventMaxPageSize
	}
	start, end := now-seconds, now
	result.Page, result.PageSize = filter.Page, filter.PageSize
	build := func() *gorm.DB {
		query := securityAuditAuthenticationQuery(ctx, filter.ViewerRole, start, end)
		if filter.Outcome != "" {
			query = query.Where("success = ?", filter.Outcome == "success")
		}
		if filter.IP != "" {
			query = query.Where("ip = ?", filter.IP)
		}
		if filter.Username != "" {
			query = query.Where("username = ?", filter.Username)
		}
		return query
	}
	if err := build().Count(&result.Total).Error; err != nil {
		return result, err
	}
	var rows []*AuditLog
	if err := build().Order("created_at DESC").Order("event_id DESC").
		Offset((filter.Page - 1) * filter.PageSize).Limit(filter.PageSize).Find(&rows).Error; err != nil {
		return result, err
	}
	for _, entry := range rows {
		result.Events = append(result.Events, securityAuditEventView(entry, filter.ViewerRole))
	}
	// Aggregate every retained failure of the window, not the first page of them.
	// A single bounded query silently dropped a later burst behind an earlier page
	// of failures, which made a real burst invisible while the response still
	// looked complete. The scan is keyset-paged on the same ordering it already
	// used, so later pages cannot skip or repeat rows and a page boundary cannot
	// split a burst.
	bursts, err := securityAuditAuthenticationBurstsPaged(ctx, filter.ViewerRole, start, end)
	if err != nil {
		return result, err
	}
	result.Bursts = bursts
	return result, nil
}

// securityAuditAuthenticationBurstsPaged walks every retained failure of the
// window in (created_at, event_id) order and aggregates them into bursts. It
// reads through the same visible-row query as the event list, so a burst never
// mixes in an event the caller cannot open.
//
// The cursor is the exact (created_at, event_id) of the last row of the
// previous page. Both halves are required: created_at alone repeats or skips
// every row that shares a second with a page boundary, which is exactly what a
// burst of simultaneous failures looks like.
func securityAuditAuthenticationBurstsPaged(ctx context.Context, viewerRole int, start, end int64) ([]SecurityAuditBurst, error) {
	failures := make([]*AuditLog, 0, 256)
	cursorTime, cursorID := int64(0), ""
	firstPage := true
	for {
		page := make([]*AuditLog, 0, securityAuditEventScanLimit)
		query := securityAuditAuthenticationQuery(ctx, viewerRole, start, end).Where("success = ?", false)
		if !firstPage {
			query = query.Where("(created_at > ? OR (created_at = ? AND event_id > ?))", cursorTime, cursorTime, cursorID)
		}
		if err := query.Order("created_at ASC").Order("event_id ASC").Limit(securityAuditEventScanLimit).
			Find(&page).Error; err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		failures = append(failures, page...)
		last := page[len(page)-1]
		cursorTime, cursorID = last.CreatedAt, last.EventId
		firstPage = false
		if len(page) < securityAuditEventScanLimit {
			break
		}
	}
	return securityAuditAuthenticationBursts(failures), nil
}

// securityAuditAuthenticationBursts aggregates failures per source address and
// per account. Both views come from the same visible rows, so a burst can never
// mix in an event the caller cannot open.
func securityAuditAuthenticationBursts(failures []*AuditLog) []SecurityAuditBurst {
	type bucket struct {
		burst SecurityAuditBurst
		ids   []string
	}
	byIP := map[string]*bucket{}
	byAccount := map[string]*bucket{}
	ipOrder := make([]string, 0)
	accountOrder := make([]string, 0)
	record := func(target map[string]*bucket, order *[]string, key string, entry *AuditLog, fill func(*SecurityAuditBurst)) {
		if key == "" {
			return
		}
		item, ok := target[key]
		if !ok {
			item = &bucket{burst: SecurityAuditBurst{WindowStart: entry.CreatedAt, WindowEnd: entry.CreatedAt}}
			fill(&item.burst)
			target[key] = item
			*order = append(*order, key)
		}
		item.burst.Count++
		item.burst.WindowStart = min(item.burst.WindowStart, entry.CreatedAt)
		item.burst.WindowEnd = max(item.burst.WindowEnd, entry.CreatedAt)
		if len(item.ids) < securityAuditEvidenceLimit {
			item.ids = append(item.ids, entry.EventId)
		}
	}
	accountOf := func(entry *AuditLog) string {
		if entry.Username != "" {
			return entry.Username
		}
		if entry.Other.Op != nil {
			return securityAuditParamString(entry.Other.Op.Params["username"])
		}
		return ""
	}
	for _, entry := range failures {
		record(byIP, &ipOrder, entry.Ip, entry, func(burst *SecurityAuditBurst) { burst.IP = entry.Ip })
		username := accountOf(entry)
		record(byAccount, &accountOrder, username, entry, func(burst *SecurityAuditBurst) {
			burst.Username = username
			if entry.UserId > 0 {
				userID := entry.UserId
				burst.ActorUserID = &userID
			}
			burst.IP = entry.Ip
		})
	}
	bursts := make([]SecurityAuditBurst, 0, len(ipOrder)+len(accountOrder))
	for _, key := range ipOrder {
		item := byIP[key]
		if item.burst.Count < securityAuditBurstMinimum {
			continue
		}
		item.burst.EventIDs = item.ids
		bursts = append(bursts, item.burst)
	}
	for _, key := range accountOrder {
		item := byAccount[key]
		if item.burst.Count < securityAuditBurstMinimum {
			continue
		}
		item.burst.EventIDs = item.ids
		bursts = append(bursts, item.burst)
	}
	return bursts
}

type SecurityAuditChangedSetting struct {
	Key    string  `json:"key"`
	Before *string `json:"before"`
	After  *string `json:"after"`
	Secret bool    `json:"secret"`
}

type SecurityAuditSensitiveChange struct {
	EventID         string                        `json:"event_id"`
	CreatedAt       int64                         `json:"created_at"`
	Username        string                        `json:"username"`
	ActorRole       int                           `json:"actor_role"`
	Category        string                        `json:"category"`
	Action          string                        `json:"action"`
	Kind            string                        `json:"kind"`
	Summary         string                        `json:"summary"`
	RequestID       string                        `json:"request_id"`
	ChangedSettings []SecurityAuditChangedSetting `json:"changed_settings,omitempty"`
}

type SecurityAuditSensitiveFilter struct {
	ViewerRole     int
	Kind           string
	ActorUsername  string
	StartTimestamp int64
	EndTimestamp   int64
	Page           int
	PageSize       int
}

type SecurityAuditSensitivePage struct {
	Changes  []SecurityAuditSensitiveChange `json:"changes"`
	Total    int64                          `json:"total"`
	Page     int                            `json:"page"`
	PageSize int                            `json:"page_size"`
}

func ValidSecurityAuditSensitiveKind(kind string) bool {
	switch kind {
	case "", SecurityAuditSensitiveKindRole, SecurityAuditSensitiveKindChannelKey, SecurityAuditSensitiveKindAPIToken,
		SecurityAuditSensitiveKindKeyReveal, SecurityAuditSensitiveKindOAuth, SecurityAuditSensitiveKindRetention,
		SecurityAuditSensitiveKindOther:
		return true
	default:
		return false
	}
}

// SecurityAuditSensitiveKindOf classifies a stored action. Order matters: a
// credential reveal is reported as such before its owning resource, and an audit
// retention change before the generic option write.
func SecurityAuditSensitiveKindOf(action string, params AuditFields) string {
	switch {
	case strings.Contains(action, "key_view"), strings.Contains(action, "key_reveal"):
		return SecurityAuditSensitiveKindKeyReveal
	case strings.HasPrefix(action, "channel."):
		return SecurityAuditSensitiveKindChannelKey
	case strings.HasPrefix(action, "token."), strings.HasPrefix(action, "access_token."), strings.Contains(action, "api_token"):
		return SecurityAuditSensitiveKindAPIToken
	case strings.Contains(action, "oauth"), action == "option.update" && securityAuditOAuthChange(params):
		return SecurityAuditSensitiveKindOAuth
	case strings.HasPrefix(action, "audit.retention"), action == "log.cleanup_start", action == "option.update" && securityAuditRetentionChange(params):
		return SecurityAuditSensitiveKindRetention
	case action == "user.update", action == "user.create", action == "user.manage", action == "user.delete":
		return SecurityAuditSensitiveKindRole
	default:
		return SecurityAuditSensitiveKindOther
	}
}

func securityAuditParamString(value any) string {
	encoded, err := common.Marshal(value)
	if err != nil {
		return ""
	}
	var decoded string
	if common.Unmarshal(encoded, &decoded) != nil {
		return ""
	}
	return decoded
}

func securityAuditOAuthChange(params AuditFields) bool {
	for key := range securityAuditChangedKeys(params) {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "oauth") || strings.Contains(lower, "oidc") || strings.Contains(lower, "sso") {
			return true
		}
	}
	return false
}

func securityAuditRetentionChange(params AuditFields) bool {
	for key := range securityAuditChangedKeys(params) {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "retention") || strings.Contains(lower, "audit_log") || strings.Contains(lower, "log_keep") {
			return true
		}
	}
	return false
}

func securityAuditChangedKeys(params AuditFields) map[string]struct{} {
	keys := map[string]struct{}{}
	if params == nil {
		return keys
	}
	encoded, err := common.Marshal(params["changed_fields"])
	var fields []string
	if err == nil && common.Unmarshal(encoded, &fields) == nil {
		for _, key := range fields {
			keys[key] = struct{}{}
		}
	}
	if key := securityAuditParamString(params["key"]); key != "" {
		keys[key] = struct{}{}
	}
	for _, change := range securityAuditCurrentSettingChanges(params) {
		keys[change.Key] = struct{}{}
	}
	return keys
}

func securityAuditSecretSetting(key string) bool {
	return isAuditSecretKey(key)
}

func securityAuditCurrentSettingChanges(params AuditFields) []SecurityAuditChangedSetting {
	encoded, err := common.Marshal(params["changed_settings"])
	if err != nil {
		return nil
	}
	var changes []SecurityAuditChangedSetting
	if common.Unmarshal(encoded, &changes) != nil {
		return nil
	}
	return changes
}

func securityAuditEventChangedSettings(params AuditFields) []SecurityAuditChangedSetting {
	if changes := securityAuditCurrentSettingChanges(params); len(changes) > 0 {
		for i := range changes {
			change := &changes[i]
			if change.Secret || securityAuditSecretSetting(change.Key) {
				change.Secret, change.Before, change.After = true, nil, nil
				continue
			}
			if change.Before != nil {
				value := maskAuditInlineText(*change.Before)
				change.Before = &value
			}
			if change.After != nil {
				value := maskAuditInlineText(*change.After)
				change.After = &value
			}
		}
		return changes
	}
	keys := securityAuditChangedKeys(params)
	if len(keys) == 0 {
		return nil
	}
	before, after := AuditFields{}, AuditFields{}
	if encoded, err := common.Marshal(params["before"]); err == nil {
		_ = common.Unmarshal(encoded, &before)
	}
	if encoded, err := common.Marshal(params["after"]); err == nil {
		_ = common.Unmarshal(encoded, &after)
	}
	names := make([]string, 0, len(keys))
	for key := range keys {
		names = append(names, key)
	}
	slices.Sort(names)
	settings := make([]SecurityAuditChangedSetting, 0, len(names))
	for _, key := range names {
		setting := SecurityAuditChangedSetting{Key: key, Secret: securityAuditSecretSetting(key)}
		if !setting.Secret {
			if value, ok := securityAuditSettingValue(before, key); ok {
				setting.Before = &value
			}
			if value, ok := securityAuditSettingValue(after, key); ok {
				setting.After = &value
			}
		}
		settings = append(settings, setting)
	}
	return settings
}

func securityAuditSettingValue(values AuditFields, key string) (string, bool) {
	raw, ok := values[key]
	if !ok || raw == nil {
		return "", false
	}
	switch value := raw.(type) {
	case json.RawMessage:
		decoded, err := decodeAuditRaw(value)
		if err != nil {
			return "", false
		}
		return securityAuditSettingValue(AuditFields{key: decoded}, key)
	case json.Number:
		return value.String(), true
	case string:
		return maskAuditInlineText(value), true
	case bool:
		return strconv.FormatBool(value), true
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64), true
	case int:
		return strconv.Itoa(value), true
	case int64:
		return strconv.FormatInt(value, 10), true
	default:
		return "", false
	}
}

// GetSecurityAuditSensitiveChanges classifies stored writes. A secret setting
// value is never projected: only the fact that it changed is returned.
func GetSecurityAuditSensitiveChanges(ctx context.Context, filter SecurityAuditSensitiveFilter) (SecurityAuditSensitivePage, error) {
	result := SecurityAuditSensitivePage{Changes: []SecurityAuditSensitiveChange{}, Page: 1, PageSize: 20}
	if LOG_DB == nil || !ValidSecurityAuditSensitiveKind(filter.Kind) {
		return result, ErrSecurityAuditQuery
	}
	if filter.Page < 0 || filter.PageSize < 0 || filter.StartTimestamp < 0 || filter.EndTimestamp < 0 {
		return result, ErrSecurityAuditQuery
	}
	if filter.EndTimestamp > 0 && filter.EndTimestamp < filter.StartTimestamp {
		return result, ErrSecurityAuditQuery
	}
	if filter.Page == 0 {
		filter.Page = 1
	}
	if filter.PageSize == 0 {
		filter.PageSize = 20
	}
	if filter.PageSize > SecurityAuditEventMaxPageSize {
		filter.PageSize = SecurityAuditEventMaxPageSize
	}
	result.Page, result.PageSize = filter.Page, filter.PageSize
	query := securityAuditBusinessQuery(ctx, filter.ViewerRole).
		Where("category IN ?", []string{AuditCategoryOperation, AuditCategorySecurity})
	if filter.ActorUsername != "" {
		query = query.Where("username = ?", filter.ActorUsername)
	}
	if filter.StartTimestamp > 0 {
		query = query.Where("created_at >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp > 0 {
		query = query.Where("created_at <= ?", filter.EndTimestamp)
	}
	offset := int64(filter.Page-1) * int64(filter.PageSize)
	var cursorTime int64
	cursorID := ""
	for {
		pageQuery := query.Session(&gorm.Session{})
		if cursorID != "" {
			pageQuery = pageQuery.Where("(created_at < ? OR (created_at = ? AND event_id < ?))", cursorTime, cursorTime, cursorID)
		}
		var rows []*AuditLog
		if err := pageQuery.Order("created_at DESC").Order("event_id DESC").Limit(500).Find(&rows).Error; err != nil {
			return result, err
		}
		if len(rows) == 0 {
			break
		}
		for _, entry := range rows {
			var params AuditFields
			if entry.Other.Op != nil {
				params = entry.Other.Op.Params
			}
			kind := SecurityAuditSensitiveKindOf(entry.Action, params)
			if filter.Kind != "" && kind != filter.Kind {
				continue
			}
			result.Total++
			if result.Total <= offset || len(result.Changes) >= filter.PageSize {
				continue
			}
			projected := securityAuditEventView(entry, filter.ViewerRole)
			result.Changes = append(result.Changes, SecurityAuditSensitiveChange{
				EventID: entry.EventId, CreatedAt: entry.CreatedAt, Username: entry.Username, ActorRole: entry.ActorRole,
				Category: entry.Category, Action: entry.Action, Kind: kind, Summary: projected.Content,
				RequestID: entry.RequestId, ChangedSettings: securityAuditEventChangedSettings(params),
			})
		}
		last := rows[len(rows)-1]
		cursorTime, cursorID = last.CreatedAt, last.EventId
	}
	return result, nil
}

// SecurityAuditAuthFailureInput is the secret-free description of a failed
// authentication attempt. The submitted credential, code, token or cookie never
// enters this struct.
type SecurityAuditAuthFailureInput struct {
	Action    string
	Method    string
	Username  string
	UserID    int
	IP        string
	UserAgent string
	RequestID string
	Reason    string
	Status    int
}

// WriteSecurityAuditAuthFailure persists one failed authentication attempt. The
// actor role stays unknown because the caller is unauthenticated, so the row is
// visible only to root, like every other unknown-actor event.
func WriteSecurityAuditAuthFailure(ctx context.Context, input SecurityAuditAuthFailureInput) error {
	if input.Action == "" {
		return ErrSecurityAuditQuery
	}
	if input.Status == 0 {
		input.Status = 401
	}
	params := AuditFields{"method": input.Method}
	if input.Reason != "" {
		params["failure_reason"] = input.Reason
	}
	if input.Username != "" {
		params["username"] = input.Username
	}
	category := AuditCategorySecurity
	if input.Action == "auth.login.failure" {
		category = AuditCategoryLogin
	}
	if username := []rune(input.Username); len(username) > 64 {
		input.Username = string(username[:64])
		params["username"] = input.Username
	}
	if agent := []rune(input.UserAgent); len(agent) > 512 {
		input.UserAgent = string(agent[:512])
	}
	// A failed sign-in is security evidence: a canceled request or an
	// unavailable log store must not delete it, so it goes through the primary
	// outbox and is retried until the log store accepts it.
	return securityAuditDurableWrite(ctx, AuditLog{
		EventId: common.NewRequestId(), UserId: input.UserID, Username: input.Username,
		ActorRole: 0, Category: category, Action: input.Action, CreatedAt: common.GetTimestamp(),
		Ip: input.IP, UserAgent: input.UserAgent, RequestId: input.RequestID,
		Status: input.Status, Success: false,
		Content: strings.ReplaceAll(input.Action, ".", " "),
		Other:   AuditOther{Op: &AuditOperation{Action: input.Action, Params: params}},
	})
}

// SecurityAuditSessionEventInput describes a session lifecycle change made by the
// account owner.
type SecurityAuditSessionEventInput struct {
	Action      string
	UserID      int
	Username    string
	ActorRole   int
	IP          string
	UserAgent   string
	RequestID   string
	Count       int
	Reason      string
	SelfSession bool
}

// WriteSecurityAuditSessionEvent records a logout or session revocation. The
// revoked session id and refresh token are credentials and stay out of the store.
func WriteSecurityAuditSessionEvent(ctx context.Context, input SecurityAuditSessionEventInput) error {
	if input.Action == "" || input.UserID <= 0 {
		return ErrSecurityAuditQuery
	}
	params := AuditFields{}
	if input.Count > 0 {
		params["revoked_count"] = input.Count
	}
	if input.Reason != "" {
		params["reason"] = input.Reason
	}
	if input.SelfSession {
		params["self"] = true
	}
	role := input.ActorRole
	switch role {
	case common.RoleCommonUser, common.RoleAdminUser, common.RoleRootUser:
	default:
		role = 0
	}
	// Logout and revocation evidence follows the same durable path for the same
	// reason: the mutation committed, so its evidence cannot depend on the
	// request context or the log store being reachable right now.
	return securityAuditDurableWrite(ctx, AuditLog{
		EventId: common.NewRequestId(), UserId: input.UserID, Username: input.Username,
		ActorRole: role, Category: AuditCategorySecurity, Action: input.Action, CreatedAt: common.GetTimestamp(),
		Ip: input.IP, UserAgent: input.UserAgent, RequestId: input.RequestID, Status: 200, Success: true,
		Content: strings.ReplaceAll(input.Action, ".", " "),
		Other:   AuditOther{Op: &AuditOperation{Action: input.Action, Params: params}},
	})
}
