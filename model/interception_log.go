package model

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Interception log (C5) and observe hits (D9).
//
// One source only: the administrator request-plugin record that
// service/log_info_generate.go already stores at admin_info.request_plugins.
// Nothing here reads, copies or extends the capped public request-plugin record,
// and nothing here stores a second record of the interception: the usage log is
// the record.
//
// D9 frozen contract: a hit step carries hit_action "reject" or "observe". An
// observe hit lets the request through (action "continue") and keeps its
// findings, so the difference between a hard block and an observation is the hit
// action, not a second entry type.
const (
	InterceptionKindKeywordBlocked  = "keyword_blocked"
	InterceptionKindKeywordObserved = "keyword_observed"
	InterceptionKindReviewRejected  = "review_rejected"
	InterceptionKindPrehashBlocked  = "prehash_blocked"
	InterceptionKindAsyncFlagged    = "async_flagged"
	InterceptionKindAutoBanned      = "auto_banned"
	InterceptionKindReviewError     = "review_error"

	InterceptionOutcomeBlocked  = "blocked"
	InterceptionOutcomeObserved = "observed"
	InterceptionOutcomeError    = "error"

	InterceptionHitReject  = "reject"
	InterceptionHitObserve = "observe"

	// The pre-hash rule id a request-filter step reports when the synchronous
	// flagged-message list stopped the request before any review call.
	interceptionPrehashRule = "prehash"
	interceptionPageSizeMax = 100
	// interceptionAggregateScanLimit bounds the pass that counts the whole filtered
	// set. Past it the result is reported as truncated instead of pretending the
	// tail has no hits.
	interceptionAggregateScanLimit = 5000
)

// interceptionKinds is the closed set of C5 categories a caller may filter on.
var interceptionKinds = []string{
	InterceptionKindKeywordBlocked,
	InterceptionKindKeywordObserved,
	InterceptionKindReviewRejected,
	InterceptionKindPrehashBlocked,
	InterceptionKindAsyncFlagged,
	InterceptionKindAutoBanned,
	InterceptionKindReviewError,
}

// ValidInterceptionKind reports whether kind names one C5 category. An empty
// kind is valid and means no filter.
func ValidInterceptionKind(kind string) bool {
	return kind == "" || slices.Contains(interceptionKinds, kind)
}

// InterceptionQuery selects one page of interceptions. ViewerRole gates both the
// rows (a common user gets nothing) and the matched-word projection.
type InterceptionQuery struct {
	ViewerRole int
	Now        int64
	Kind       string
	// Category exactly matches one request-plugin finding category.
	Category string
	// Source is a case-insensitive substring of the stored instance, plugin or
	// stage identity. No request content or invented source label is searched.
	Source    string
	Username  string
	ModelName string
	RequestID string
	StartAt   int64
	EndAt     int64
	Page      int
	PageSize  int
}

// InterceptionEntry is one intercepted request. MatchCount and Categories come
// from the administrator findings. Categories lists the configured category that
// matched; it reaches only a caller on the administrator surface.
type InterceptionEntry struct {
	RequestID  string   `json:"request_id"`
	Kind       string   `json:"kind"`
	Outcome    string   `json:"outcome"`
	Instance   string   `json:"instance"`
	Name       string   `json:"name,omitempty"`
	Plugin     string   `json:"plugin"`
	Stage      string   `json:"stage"`
	Username   string   `json:"username,omitempty"`
	ModelName  string   `json:"model_name,omitempty"`
	CreatedAt  int64    `json:"created_at"`
	MatchCount int      `json:"match_count"`
	Categories []string `json:"categories,omitempty"`
	ErrorClass string   `json:"error_class,omitempty"`
}

type InterceptionPage struct {
	Items  []InterceptionEntry `json:"items"`
	Counts map[string]int64    `json:"counts"`
	// Total is the number of interception entries the filters matched across the
	// whole scan window, not the number on this page.
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
	// ScannedLogs counts the usage logs the filters selected, before per-step hit
	// extraction. One log can hold hits at several stages or retries.
	ScannedLogs int64 `json:"scanned_logs"`
	// Truncated is true when the log scan hit its ceiling, so Total and Counts
	// describe that bounded set rather than every stored row.
	Truncated bool `json:"truncated"`
}

// interceptionStep is the administrator step shape this projection reads. Only
// the fields C5 needs are decoded.
type interceptionStep struct {
	Instance  string `json:"instance"`
	Name      string `json:"name"`
	Plugin    string `json:"plugin"`
	Stage     string `json:"stage"`
	Action    string `json:"action"`
	HitAction string `json:"hit_action"`
	RuleID    string `json:"rule"`
	Findings  []struct {
		Rule     string `json:"rule"`
		Category string `json:"category"`
		Count    int    `json:"count"`
	} `json:"findings"`
	Error string `json:"error_class"`
}

// QueryInterceptionLog projects the stored usage logs. It is read-only.
func QueryInterceptionLog(ctx context.Context, query InterceptionQuery) (InterceptionPage, error) {
	page := InterceptionPage{Items: []InterceptionEntry{}, Counts: map[string]int64{},
		Page: max(query.Page, 1), PageSize: query.PageSize}
	if query.ViewerRole < common.RoleAdminUser {
		// The interception log is an administrator surface; a common user's own
		// usage logs must never reveal which filter matched.
		return page, nil
	}
	if LOG_DB == nil {
		return page, ErrSecurityAuditQuery
	}
	if page.PageSize <= 0 || page.PageSize > interceptionPageSizeMax {
		page.PageSize = 50
	}
	if query.Now <= 0 {
		query.Now = common.GetTimestamp()
	}
	// Only logs that recorded an administrator plugin step can be interceptions.
	// The steps live in an unindexed text column, so a bounded window is always
	// applied: the newest 7 days unless the caller asks for less.
	startAt := query.StartAt
	if startAt <= 0 {
		startAt = query.Now - 7*24*60*60
	}
	db := LOG_DB.WithContext(ctx).Model(&Log{}).
		Where("created_at >= ?", startAt).
		Where("other LIKE ?", "%request_plugins%")
	if query.EndAt > 0 {
		db = db.Where("created_at <= ?", query.EndAt)
	}
	if query.Username != "" {
		db = db.Where("username = ?", query.Username)
	}
	if query.ModelName != "" {
		db = db.Where("model_name = ?", query.ModelName)
	}
	if query.RequestID != "" {
		db = db.Where("request_id = ?", query.RequestID)
	}
	// Steps live in a text column, so SQL cannot page interception entries. Read
	// one bounded window of candidate logs, then apply the kind filter and page
	// the extracted entries. This keeps clean logs and multi-step logs from
	// producing short or overfull pages.
	rows := make([]Log, 0, min(interceptionAggregateScanLimit+1, 256))
	if err := db.Select("id", "request_id", "username", "model_name", "created_at", "other").
		Order("created_at DESC").Order("id DESC").Limit(interceptionAggregateScanLimit + 1).Find(&rows).Error; err != nil {
		return page, err
	}
	if len(rows) > interceptionAggregateScanLimit {
		rows = rows[:interceptionAggregateScanLimit]
		page.Truncated = true
	}
	source := strings.ToLower(strings.TrimSpace(query.Source))
	entries := make([]InterceptionEntry, 0)
	for i := range rows {
		page.ScannedLogs++
		for _, entry := range interceptionEntriesOf(&rows[i]) {
			if query.Kind != "" && entry.Kind != query.Kind {
				continue
			}
			if query.Category != "" && !slices.Contains(entry.Categories, query.Category) {
				continue
			}
			if source != "" && !strings.Contains(strings.ToLower(entry.Instance), source) &&
				!strings.Contains(strings.ToLower(entry.Plugin), source) && !strings.Contains(strings.ToLower(entry.Stage), source) {
				continue
			}
			entries = append(entries, entry)
			page.Total++
			page.Counts[entry.Kind]++
		}
	}
	// Durable async-review findings live in their own store; add them to the same
	// list and counts so one interception log shows both on-path and background
	// results.
	asyncEntries, asyncErr := queryAsyncInterceptionEntries(ctx, query)
	if asyncErr != nil {
		return page, asyncErr
	}
	for _, entry := range asyncEntries {
		entries = append(entries, entry)
		page.Total++
		page.Counts[entry.Kind]++
	}
	slices.SortStableFunc(entries, func(a, b InterceptionEntry) int {
		switch {
		case a.CreatedAt > b.CreatedAt:
			return -1
		case a.CreatedAt < b.CreatedAt:
			return 1
		default:
			return 0
		}
	})
	start := len(entries)
	if page.Page-1 <= len(entries)/page.PageSize {
		start = (page.Page - 1) * page.PageSize
	}
	end := min(start+page.PageSize, len(entries))
	page.Items = entries[start:end]
	return page, nil
}

// queryAsyncInterceptionEntries projects durable async-review findings into the
// same C5 list. The findings are their own store (the source usage log is
// retention-managed and may already be gone), so the projection reads the row
// columns only, never a joined request store.
func queryAsyncInterceptionEntries(ctx context.Context, query InterceptionQuery) ([]InterceptionEntry, error) {
	if DB == nil {
		return nil, nil
	}
	db := DB.WithContext(ctx).Model(&AsyncReviewFinding{}).
		Where("kind IN ?", []string{InterceptionKindAsyncFlagged, InterceptionKindReviewError})
	if query.StartAt > 0 {
		db = db.Where("created_at >= ?", query.StartAt)
	}
	if query.EndAt > 0 {
		db = db.Where("created_at <= ?", query.EndAt)
	}
	if query.RequestID != "" {
		db = db.Where("request_id = ?", query.RequestID)
	}
	if query.ModelName != "" {
		db = db.Where("model = ?", query.ModelName)
	}
	var rows []AsyncReviewFinding
	if err := db.Order("created_at DESC").Order("id DESC").Limit(interceptionAggregateScanLimit).Find(&rows).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		// A deployment that predates the finding table (or a test fixture with a
		// usage-log-only store) has no async findings yet; the ordinary log list
		// must still work.
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "no such table") || strings.Contains(lower, "doesn't exist") || strings.Contains(lower, "does not exist") {
			return nil, nil
		}
		return nil, err
	}
	entries := make([]InterceptionEntry, 0, len(rows))
	for index := range rows {
		row := &rows[index]
		if query.Kind != "" && row.Kind != query.Kind {
			continue
		}
		if query.Category != "" && row.Category != query.Category {
			continue
		}
		if query.Username != "" && row.Username != query.Username {
			continue
		}
		if query.Source != "" && !strings.Contains(strings.ToLower(row.Instance), strings.ToLower(strings.TrimSpace(query.Source))) &&
			!strings.Contains(strings.ToLower(row.Plugin), strings.ToLower(strings.TrimSpace(query.Source))) {
			continue
		}
		entry := InterceptionEntry{
			RequestID: row.RequestID, Kind: row.Kind, Outcome: row.Outcome,
			Instance: row.Instance, Name: row.Name, Plugin: row.Plugin, Stage: row.Stage,
			Username: row.Username, ModelName: row.Model, CreatedAt: row.CreatedAt,
			MatchCount: 1, ErrorClass: row.Failure,
		}
		if row.Category != "" {
			entry.Categories = []string{row.Category}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// interceptionEntriesOf derives the interception entries of one usage log. A log
// may hold several hits across retries and stages; each becomes its own entry so
// the operator can tell a keyword reject from a later review reject.
func interceptionEntriesOf(entry *Log) []InterceptionEntry {
	if entry == nil || entry.Other == "" {
		return nil
	}
	var other struct {
		AdminInfo struct {
			RequestPlugins []interceptionStep `json:"request_plugins"`
		} `json:"admin_info"`
	}
	if err := common.UnmarshalJsonStr(entry.Other, &other); err != nil {
		return nil
	}
	results := make([]InterceptionEntry, 0, len(other.AdminInfo.RequestPlugins))
	for i := range other.AdminInfo.RequestPlugins {
		step := &other.AdminInfo.RequestPlugins[i]
		kind, outcome := interceptionKindOf(step)
		if kind == "" {
			continue
		}
		item := InterceptionEntry{
			RequestID: entry.RequestId, Kind: kind, Outcome: outcome,
			Instance: step.Instance, Name: step.Name, Plugin: step.Plugin, Stage: step.Stage,
			Username: entry.Username, ModelName: entry.ModelName, CreatedAt: entry.CreatedAt,
			ErrorClass: step.Error,
		}
		categories := make([]string, 0, len(step.Findings))
		for _, finding := range step.Findings {
			item.MatchCount += finding.Count
			if finding.Category != "" && !slices.Contains(categories, finding.Category) {
				categories = append(categories, finding.Category)
			}
		}
		// The caller already limited this query to the administrator surface, so
		// the matched rule and configured words are projected as they appear in
		// the existing usage-log detail. A common user never reaches this code.
		slices.Sort(categories)
		item.Categories = categories
		results = append(results, item)
	}
	return results
}

// interceptionKindOf maps one administrator step to the C5 category. An empty
// kind means the step is not an interception: a plain continue, or a change a
// plugin made without finding anything.
func interceptionKindOf(step *interceptionStep) (string, string) {
	if step.Action == "fail" && step.Error != "" {
		return InterceptionKindReviewError, InterceptionOutcomeError
	}
	hit := step.HitAction
	if hit == "" && step.Action == "reject" {
		// A rejection recorded before the hit-action field existed is still a
		// hard block of whatever the instance was configured to do.
		hit = InterceptionHitReject
	}
	switch hit {
	case InterceptionHitObserve:
		if step.Plugin == "request-filter" {
			return InterceptionKindKeywordObserved, InterceptionOutcomeObserved
		}
		// Other plugins have no released background-review origin contract. An
		// observe marker by itself is not evidence of an asynchronous finding.
		return "", ""
	case InterceptionHitReject:
		if step.RuleID == interceptionPrehashRule {
			return InterceptionKindPrehashBlocked, InterceptionOutcomeBlocked
		}
		if step.Plugin == "request-filter" {
			return InterceptionKindKeywordBlocked, InterceptionOutcomeBlocked
		}
		return InterceptionKindReviewRejected, InterceptionOutcomeBlocked
	default:
		return "", ""
	}
}
