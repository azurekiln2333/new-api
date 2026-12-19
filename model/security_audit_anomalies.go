package model

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	SecurityAuditAnomalyNewIPLogin       = "new_ip_login"
	SecurityAuditAnomalyAdminForbidden   = "admin_403_burst"
	SecurityAuditAnomalyTokenNewIP       = "token_new_ip"
	SecurityAuditAnomalyBlockedBurst     = "blocked_burst"
	SecurityAuditAnomalyRateLimitBurst   = "rate_limit_burst"
	SecurityAuditAnomalySeverityLow      = "low"
	SecurityAuditAnomalySeverityMedium   = "medium"
	SecurityAuditAnomalySeverityHigh     = "high"
	SecurityAuditAnomalySeverityCritical = "critical"
	// SecurityAuditAnomalyStatusOpen is the only status this read-only view can
	// report: acknowledging or resolving an anomaly needs its own storage, which
	// the single-source rule forbids.
	SecurityAuditAnomalyStatusOpen = "open"

	securityAuditAnomalyBurstMinimum = 5
)

type SecurityAuditAnomaly struct {
	ID               string   `json:"id"`
	Kind             string   `json:"kind"`
	Severity         string   `json:"severity"`
	FirstSeen        int64    `json:"first_seen"`
	LastSeen         int64    `json:"last_seen"`
	Count            int64    `json:"count"`
	Subject          string   `json:"subject"`
	Username         string   `json:"username,omitempty"`
	ActorUserID      *int     `json:"actor_user_id,omitempty"`
	IP               string   `json:"ip,omitempty"`
	Summary          string   `json:"summary"`
	Status           string   `json:"status"`
	EvidenceEventIDs []string `json:"evidence_event_ids"`
	RequestIDs       []string `json:"request_ids,omitempty"`
}

type SecurityAuditAnomalies struct {
	GeneratedAt int64                  `json:"generated_at"`
	Items       []SecurityAuditAnomaly `json:"items"`
}

// SecurityAuditAnomalyOptions carries the caller's viewing role so a non-root
// operator only sees anomalies derived from rows they may open.
type SecurityAuditAnomalyOptions struct {
	ViewerRole int
	Now        int64
}

// GetSecurityAuditAnomalies derives B4 from stored audit rows and the existing
// request error monitor. Nothing is written; every item is reproducible from the
// evidence it links.
func GetSecurityAuditAnomalies(ctx context.Context, options SecurityAuditAnomalyOptions) (SecurityAuditAnomalies, error) {
	result := SecurityAuditAnomalies{GeneratedAt: options.Now, Items: []SecurityAuditAnomaly{}}
	if LOG_DB == nil {
		return result, ErrSecurityAuditQuery
	}
	start := options.Now - SecurityAuditAnomalyWindowSeconds
	visible := func() *gorm.DB {
		return securityAuditBusinessQuery(ctx, options.ViewerRole)
	}
	loginAnomalies, err := securityAuditNewIPLogins(ctx, visible, start)
	if err != nil {
		return result, err
	}
	result.Items = append(result.Items, loginAnomalies...)
	tokenAnomalies, err := securityAuditTokenNewIPs(ctx, visible, start)
	if err != nil {
		return result, err
	}
	result.Items = append(result.Items, tokenAnomalies...)
	forbidden, err := securityAuditForbiddenBursts(ctx, visible, start)
	if err != nil {
		return result, err
	}
	result.Items = append(result.Items, forbidden...)
	rejected, err := securityAuditRequestErrorBursts(ctx, options.ViewerRole, start, options.Now)
	if err != nil {
		return result, err
	}
	result.Items = append(result.Items, rejected...)
	slices.SortFunc(result.Items, func(a, b SecurityAuditAnomaly) int {
		if a.LastSeen != b.LastSeen {
			return int(b.LastSeen - a.LastSeen)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return result, nil
}

// securityAuditNewIPLogins compares each administrator sign-in with that
// account's preceding 30 days. No matching history is an unseen address.
func securityAuditNewIPLogins(ctx context.Context, visible func() *gorm.DB, start int64) ([]SecurityAuditAnomaly, error) {
	var recent []*AuditLog
	if err := visible().
		Where("category = ? AND success = ? AND ip <> ? AND user_id > 0 AND actor_role IN ?", AuditCategoryLogin, true, "", []int{common.RoleLegacyAdminUser, common.RoleAuditor, common.RoleSupport, common.RoleChannelOperator, common.RoleAdminUser, common.RoleRootUser}).
		Where("created_at >= ?", start).
		Order("created_at ASC").Order("event_id ASC").Limit(securityAuditEventScanLimit).
		Find(&recent).Error; err != nil {
		return nil, err
	}
	items := make([]SecurityAuditAnomaly, 0)
	for _, entry := range recent {
		var seenBefore int64
		if err := visible().
			Where("category = ? AND success = ? AND user_id = ? AND ip = ? AND created_at >= ?", AuditCategoryLogin, true, entry.UserId, entry.Ip, entry.CreatedAt-SecurityAuditAnomalyWindowSeconds).
			Where("(created_at < ? OR (created_at = ? AND event_id < ?))", entry.CreatedAt, entry.CreatedAt, entry.EventId).
			Count(&seenBefore).Error; err != nil {
			return nil, err
		}
		if seenBefore > 0 {
			continue
		}
		severity := SecurityAuditAnomalySeverityMedium
		if common.IsAdminRole(entry.ActorRole) {
			severity = SecurityAuditAnomalySeverityHigh
		}
		userID := entry.UserId
		items = append(items, SecurityAuditAnomaly{
			ID:   "new_ip_login:" + entry.EventId,
			Kind: SecurityAuditAnomalyNewIPLogin, Severity: severity,
			FirstSeen: entry.CreatedAt, LastSeen: entry.CreatedAt, Count: 1,
			Subject: "user:" + entry.Username, Username: entry.Username, ActorUserID: &userID, IP: entry.Ip,
			Summary: "Sign-in from an address this account never used in the previous 30 days",
			Status:  SecurityAuditAnomalyStatusOpen, EvidenceEventIDs: []string{entry.EventId},
		})
	}
	return items, nil
}

// securityAuditTokenNewIPs reports a credential used from an address that
// generation was never seen on before.
func securityAuditTokenNewIPs(ctx context.Context, visible func() *gorm.DB, start int64) ([]SecurityAuditAnomaly, error) {
	var recent []*AuditLog
	if err := visible().
		Where("auth_method = ? AND success = ? AND token_ref <> ? AND ip <> ?", "access_token", true, "", "").
		Where("created_at >= ?", start).
		Order("created_at ASC").Order("event_id ASC").Limit(securityAuditEventScanLimit).
		Find(&recent).Error; err != nil {
		return nil, err
	}
	items := make([]SecurityAuditAnomaly, 0)
	for _, entry := range recent {
		var seenBefore int64
		if err := visible().
			Where("token_ref = ? AND ip = ? AND created_at < ?", entry.TokenRef, entry.Ip, entry.CreatedAt).
			Count(&seenBefore).Error; err != nil {
			return nil, err
		}
		if seenBefore > 0 {
			continue
		}
		// A generation's very first use is not a new address: there is no prior
		// behaviour to compare against.
		var prior int64
		if err := visible().Where("token_ref = ? AND created_at < ?", entry.TokenRef, entry.CreatedAt).
			Count(&prior).Error; err != nil {
			return nil, err
		}
		if prior == 0 {
			continue
		}
		var reported int64
		if err := visible().
			Where("token_ref = ? AND ip = ? AND created_at >= ? AND created_at < ?", entry.TokenRef, entry.Ip, start, entry.CreatedAt).
			Count(&reported).Error; err != nil {
			return nil, err
		}
		if reported > 0 {
			continue
		}
		userID := entry.UserId
		items = append(items, SecurityAuditAnomaly{
			ID:   "token_new_ip:" + entry.EventId,
			Kind: SecurityAuditAnomalyTokenNewIP, Severity: SecurityAuditAnomalySeverityMedium,
			FirstSeen: entry.CreatedAt, LastSeen: entry.CreatedAt, Count: 1,
			Subject: "token:" + entry.TokenRef[:min(12, len(entry.TokenRef))], Username: entry.Username,
			ActorUserID: &userID, IP: entry.Ip,
			Summary: "API credential used from an address it never used before",
			Status:  SecurityAuditAnomalyStatusOpen, EvidenceEventIDs: []string{entry.EventId},
		})
	}
	return items, nil
}

// securityAuditForbiddenBursts reports repeated rejected credentials or
// permissions from one address. Every rejected row from that address counts,
// whatever its code, because a burst is a property of the source address.
func securityAuditForbiddenBursts(ctx context.Context, visible func() *gorm.DB, start int64) ([]SecurityAuditAnomaly, error) {
	var rows []*AuditLog
	if err := visible().
		Where("success = ? AND status IN ? AND ip <> ?", false, []int{401, 403}, "").
		Where("created_at >= ?", start).
		Order("created_at ASC").Order("event_id ASC").Limit(securityAuditEventScanLimit).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]SecurityAuditAnomaly, 0)
	for _, burst := range securityAuditBurstsByIP(rows) {
		if burst.Count < securityAuditAnomalyBurstMinimum {
			continue
		}
		items = append(items, SecurityAuditAnomaly{
			ID:   "admin_403_burst:" + burst.IP + ":" + strconv.FormatInt(burst.WindowStart, 10),
			Kind: SecurityAuditAnomalyAdminForbidden, Severity: SecurityAuditAnomalySeverityHigh,
			FirstSeen: burst.WindowStart, LastSeen: burst.WindowEnd, Count: burst.Count,
			Subject: "ip:" + burst.IP, IP: burst.IP,
			Summary: "Repeated rejected credentials or permissions from one address",
			Status:  SecurityAuditAnomalyStatusOpen, EvidenceEventIDs: burst.EventIDs,
		})
	}
	return items, nil
}

func securityAuditBurstsByIP(rows []*AuditLog) []SecurityAuditBurst {
	type bucket struct {
		burst SecurityAuditBurst
		ids   []string
	}
	byIP := map[string]*bucket{}
	order := make([]string, 0)
	for _, entry := range rows {
		if entry.Ip == "" {
			continue
		}
		item, ok := byIP[entry.Ip]
		if !ok {
			item = &bucket{burst: SecurityAuditBurst{IP: entry.Ip, WindowStart: entry.CreatedAt, WindowEnd: entry.CreatedAt}}
			byIP[entry.Ip] = item
			order = append(order, entry.Ip)
		}
		item.burst.Count++
		item.burst.WindowStart = min(item.burst.WindowStart, entry.CreatedAt)
		item.burst.WindowEnd = max(item.burst.WindowEnd, entry.CreatedAt)
		if len(item.ids) < securityAuditEvidenceLimit {
			item.ids = append(item.ids, entry.EventId)
		}
	}
	bursts := make([]SecurityAuditBurst, 0, len(order))
	for _, key := range order {
		item := byIP[key]
		item.burst.EventIDs = item.ids
		bursts = append(bursts, item.burst)
	}
	return bursts
}

// securityAuditRequestErrorBursts reads the existing request error monitor. The
// monitor stores no audit identity, so the link back to audit rows is the shared
// request id. Authorization is applied before counting or selecting evidence;
// filtering only event ids after aggregation would still expose hidden request
// identities, timing and counts to a non-root viewer.
func securityAuditRequestErrorBursts(ctx context.Context, viewerRole int, start, end int64) ([]SecurityAuditAnomaly, error) {
	if DB == nil {
		return nil, nil
	}
	type group struct {
		Code       string
		Category   string
		Count      int64
		FirstSeen  int64
		LastSeen   int64
		EventIDs   []string
		RequestIDs []string
	}
	groups := map[string]*group{}
	var afterID int64
	for {
		var occurrences []RequestErrorMonitorOccurrence
		if err := DB.WithContext(ctx).
			Where("id > ? AND occurred_at >= ? AND occurred_at <= ? AND request_id <> ?", afterID, start, end, "").
			Where("(code IN ? OR category = ?)", []string{"sensitive_words_detected", "prompt_blocked", "request_rejected", "response_rejected"}, "rate_limit").
			Order("id ASC").Limit(500).Find(&occurrences).Error; err != nil {
			return nil, err
		}
		if len(occurrences) == 0 {
			break
		}
		requestIDs := make([]string, 0, len(occurrences))
		for _, occurrence := range occurrences {
			requestIDs = append(requestIDs, occurrence.RequestID)
		}
		linked, err := securityAuditRowsByRequestIDs(ctx, viewerRole, requestIDs)
		if err != nil {
			return nil, err
		}
		for _, occurrence := range occurrences {
			afterID = occurrence.ID
			ids := linked[occurrence.RequestID]
			if viewerRole > 0 && viewerRole < common.RoleRootUser && len(ids) == 0 {
				continue
			}
			key := occurrence.Category + "\x00" + occurrence.Code
			entry := groups[key]
			if entry == nil {
				entry = &group{Code: occurrence.Code, Category: occurrence.Category, FirstSeen: occurrence.OccurredAt, LastSeen: occurrence.OccurredAt, EventIDs: []string{}, RequestIDs: []string{}}
				groups[key] = entry
			}
			entry.Count++
			entry.FirstSeen = min(entry.FirstSeen, occurrence.OccurredAt)
			entry.LastSeen = max(entry.LastSeen, occurrence.OccurredAt)
			if len(entry.RequestIDs) < securityAuditEvidenceLimit && !slices.Contains(entry.RequestIDs, occurrence.RequestID) {
				entry.RequestIDs = append(entry.RequestIDs, occurrence.RequestID)
			}
			slices.Sort(ids)
			for _, id := range ids {
				if len(entry.EventIDs) < securityAuditEvidenceLimit && !slices.Contains(entry.EventIDs, id) {
					entry.EventIDs = append(entry.EventIDs, id)
				}
			}
		}
	}
	items := make([]SecurityAuditAnomaly, 0, len(groups))
	for _, entry := range groups {
		if entry.Count < securityAuditAnomalyBurstMinimum {
			continue
		}
		slices.Sort(entry.EventIDs)
		kind := SecurityAuditAnomalyBlockedBurst
		summary := "Requests rejected by content policy"
		severity := SecurityAuditAnomalySeverityMedium
		if entry.Category == "rate_limit" {
			kind = SecurityAuditAnomalyRateLimitBurst
			summary = "Requests rejected by rate limiting"
			severity = SecurityAuditAnomalySeverityLow
		}
		items = append(items, SecurityAuditAnomaly{
			ID: kind + ":" + entry.Code, Kind: kind, Severity: severity,
			FirstSeen: entry.FirstSeen, LastSeen: entry.LastSeen, Count: entry.Count,
			Subject: "code:" + entry.Code, Summary: summary, Status: SecurityAuditAnomalyStatusOpen,
			EvidenceEventIDs: entry.EventIDs, RequestIDs: entry.RequestIDs,
		})
	}
	return items, nil
}
