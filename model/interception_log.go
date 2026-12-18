package model

import (
	"context"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	InterceptionKindKeywordBlocked  = "keyword_blocked"
	InterceptionKindKeywordObserved = "keyword_observed"
	InterceptionKindReviewRejected  = "review_rejected"
	InterceptionKindPrehashBlocked  = "prehash_blocked"
	InterceptionKindAsyncFlagged    = "async_flagged"
	InterceptionKindAutoBanned      = "auto_banned"
	InterceptionKindReviewError     = "review_error"
	InterceptionKindProcessed       = "plugin_processed"

	InterceptionOutcomeBlocked  = "blocked"
	InterceptionOutcomeObserved = "observed"
	InterceptionOutcomeError    = "error"

	InterceptionHitReject  = "reject"
	InterceptionHitObserve = "observe"

	// The pre-hash rule id a request-filter step reports when the synchronous
	// flagged-message list stopped the request before any review call.
	interceptionPrehashRule = "prehash"
	interceptionPageSizeMax = 100
)

// interceptionKinds is the closed set of C5 categories a caller may filter on.
var interceptionKinds = []string{
	InterceptionKindKeywordBlocked,
	InterceptionKindKeywordObserved,
	InterceptionKindReviewRejected,
	InterceptionKindPrehashBlocked,
	InterceptionKindAsyncFlagged,
	InterceptionKindAutoBanned,
	InterceptionKindProcessed,
	InterceptionKindReviewError, "review_passed", "review_failed_allowed", "review_invalid_allowed", "review_unreviewed",
}

// ValidInterceptionKind reports whether kind names one C5 category. An empty
// kind is valid and means no filter.
func ValidInterceptionKind(kind string) bool {
	return kind == "" || slices.Contains(interceptionKinds, kind)
}

// InterceptionQuery selects one page of interceptions. ViewerRole gates both the
// rows (a common user gets nothing) and the matched-word projection.
type InterceptionQuery struct {
	TokenName  string
	Group      string
	IP         string
	ChannelID  int
	LogType    int
	UserID     int
	Judgment   string
	Released   *bool
	Review     string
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
	ID              int64               `json:"id" gorm:"primaryKey;index:idx_interception_time,priority:2"`
	Action          string              `json:"action" gorm:"size:32"`
	DurationMS      int64               `json:"duration_ms"`
	NotForwarded    bool                `json:"not_forwarded"`
	ReviewVerdict   string              `json:"review_verdict,omitempty" gorm:"size:32"`
	ReviewReused    bool                `json:"review_reused,omitempty"`
	Review          *InterceptionReview `json:"review,omitempty" gorm:"-"`
	Log             *Log                `json:"log,omitempty" gorm:"-"`
	Judgment        string              `json:"judgment" gorm:"size:24;index:idx_interception_decision,priority:1"`
	Released        bool                `json:"released" gorm:"index:idx_interception_decision,priority:2"`
	ReviewFailure   string              `json:"review_failure,omitempty" gorm:"size:64"`
	ReviewTruncated bool                `json:"review_truncated,omitempty"`
	Rule            string              `json:"rule,omitempty" gorm:"type:text"`
	ReviewModel     string              `json:"review_model,omitempty" gorm:"type:text"`
	ReviewCategory  string              `json:"review_category,omitempty" gorm:"type:text"`
	RequestID       string              `json:"request_id" gorm:"size:64;index"`
	Kind            string              `json:"kind" gorm:"size:40;index"`
	Outcome         string              `json:"outcome"`
	Instance        string              `json:"instance"`
	Name            string              `json:"name,omitempty"`
	Plugin          string              `json:"plugin"`
	Stage           string              `json:"stage"`
	Username        string              `json:"username,omitempty" gorm:"size:191;index"`
	ModelName       string              `json:"model_name,omitempty" gorm:"type:text;index:,length:191"`
	CreatedAt       int64               `json:"created_at" gorm:"index:idx_interception_time,priority:1;autoCreateTime:false"`
	MatchCount      int                 `json:"match_count"`
	Categories      []string            `json:"categories,omitempty" gorm:"serializer:json;type:text"`
	ErrorClass      string              `json:"error_class,omitempty"`
}

type InterceptionPage struct {
	Items  []InterceptionEntry `json:"items"`
	Counts map[string]int64    `json:"counts"`
	// Total is the number of interception entries the filters matched across the
	// whole scan window, not the number on this page.
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
	// Kept for existing clients. Indexed pages never scan usage logs or truncate totals.
	ScannedLogs int64 `json:"scanned_logs"`
	Truncated   bool  `json:"truncated"`
}

// interceptionStep is the administrator step shape this projection reads. Only
// the fields C5 needs are decoded.
type InterceptionReview struct {
	Model            string `json:"model"`
	Verdict          string `json:"verdict"`
	Category         string `json:"category"`
	Failure          string `json:"failure"`
	Truncated        bool   `json:"truncated"`
	Reused           bool   `json:"reused"`
	Policy           string `json:"policy"`
	RawOutput        string `json:"raw_output"`
	Text             string `json:"text"`
	DurationMS       int64  `json:"duration_ms"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	Quota            int    `json:"quota"`
}

type interceptionStep struct {
	Review     *InterceptionReview `json:"review"`
	Effects    int                 `json:"effects"`
	DurationMS int64               `json:"duration_ms"`
	Instance   string              `json:"instance"`
	Name       string              `json:"name"`
	Plugin     string              `json:"plugin"`
	Stage      string              `json:"stage"`
	Action     string              `json:"action"`
	HitAction  string              `json:"hit_action"`
	RuleID     string              `json:"rule"`
	Findings   []struct {
		Rule     string `json:"rule"`
		Category string `json:"category"`
		Count    int    `json:"count"`
	} `json:"findings"`
	Error string `json:"error_class"`
}

type InterceptionRecord struct {
	InterceptionEntry  `gorm:"embedded"`
	RequestSnapshot    LongText
	CompletionSnapshot *LongText
	ReviewSnapshot     LongText
	Summary            LongText
	LogType            int
	UserGroup          string `gorm:"size:191"`
	UserID             int    `gorm:"index"`
	TokenID            int
	TokenName          string `gorm:"type:text"`
	ChannelID          int
	IP                 string `gorm:"size:64"`
	SourceKey          string `gorm:"size:64;uniqueIndex"`
}

type InterceptionCategory struct {
	RecordID int64  `gorm:"primaryKey;autoIncrement:false"`
	Digest   string `gorm:"size:64;primaryKey;index"`
}

func QueryInterceptionLog(ctx context.Context, query InterceptionQuery) (InterceptionPage, error) {
	page := InterceptionPage{Items: []InterceptionEntry{}, Counts: map[string]int64{},
		Page: max(query.Page, 1), PageSize: query.PageSize}
	if !common.IsAdminRole(query.ViewerRole) {
		// The interception log is an administrator surface; a common user's own
		// usage logs must never reveal which filter matched.
		return page, nil
	}
	if DB == nil || !ValidInterceptionKind(query.Kind) {
		return page, ErrSecurityAuditFilterInvalid
	}
	if page.PageSize <= 0 || page.PageSize > interceptionPageSizeMax {
		page.PageSize = 50
	}
	db := DB.WithContext(ctx).Model(&InterceptionRecord{})
	if query.StartAt > 0 {
		db = db.Where("created_at >= ?", query.StartAt)
	}
	if query.EndAt > 0 {
		db = db.Where("created_at <= ?", query.EndAt)
	}
	for name, value := range map[string]string{"username": query.Username, "model_name": query.ModelName, "request_id": query.RequestID, "kind": query.Kind, "judgment": query.Judgment, "user_group": query.Group, "token_name": query.TokenName, "ip": query.IP} {
		if value != "" {
			db = db.Where(name+" = ?", value)
		}
	}
	for name, value := range map[string]int{"channel_id": query.ChannelID, "log_type": query.LogType, "user_id": query.UserID} {
		if value > 0 {
			db = db.Where(name+" = ?", value)
		}
	}
	if query.Released != nil {
		db = db.Where("released = ?", *query.Released)
	}
	if query.Review == "reviewed" {
		db = db.Where("judgment NOT IN ?", []string{"", "unreviewed"})
	}
	if query.Review == "flagged" {
		db = db.Where("judgment = ?", "confirmed")
	}
	if query.Category != "" {
		db = db.Where("id IN (?)", DB.WithContext(ctx).Model(&InterceptionCategory{}).Select("record_id").Where("digest = ?", sha256HexString(query.Category)))
	}
	if source := strings.TrimSpace(query.Source); source != "" {
		pattern := securityAuditLikePattern(source)
		db = db.Where("(LOWER(instance) LIKE LOWER(?) ESCAPE '!' OR LOWER(plugin) LIKE LOWER(?) ESCAPE '!' OR LOWER(stage) LIKE LOWER(?) ESCAPE '!')", pattern, pattern, pattern)
	}
	var counts []struct {
		Kind   string
		Amount int64
	}
	if err := db.Session(&gorm.Session{}).Select("kind, count(*) AS amount").Group("kind").Scan(&counts).Error; err != nil {
		return page, err
	}
	for _, count := range counts {
		page.Total += count.Amount
		page.Counts[count.Kind] = count.Amount
	}
	if int64(page.Page-1) > page.Total/int64(page.PageSize) {
		return page, nil
	}
	var records []InterceptionRecord
	if err := db.Omit("RequestSnapshot", "ReviewSnapshot", "CompletionSnapshot").Order("created_at DESC").Order("id ASC").Limit(page.PageSize).Offset((page.Page - 1) * page.PageSize).Find(&records).Error; err != nil {
		return page, err
	}
	for i := range records {
		if records[i].Summary != "" {
			if err := common.UnmarshalJsonStr(string(records[i].Summary), &records[i].Log); err != nil {
				return page, err
			}
		}
		page.Items = append(page.Items, records[i].InterceptionEntry)
	}
	return page, nil
}

func InterceptionCounts(ctx context.Context) (map[string]int64, error) {
	var rows []struct {
		Judgment string
		Released bool
		Amount   int64
	}
	if err := DB.WithContext(ctx).Model(&InterceptionRecord{}).Where("judgment <> ?", "").Select("judgment, released, count(*) AS amount").Group("judgment, released").Scan(&rows).Error; err != nil {
		return nil, err
	}
	totals := map[string]int64{}
	for _, row := range rows {
		totals[row.Judgment] += row.Amount
		if row.Released {
			totals["released"] += row.Amount
			if row.Judgment != "confirmed" {
				totals["released_suspect"] += row.Amount
			}
		} else {
			totals["blocked"] += row.Amount
		}
	}
	return totals, nil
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
			Action: step.Action, DurationMS: step.DurationMS, NotForwarded: (step.Action == "reject" || step.Action == "fail") && step.Stage != "reply",
			RequestID: entry.RequestId, Kind: kind, Outcome: outcome,
			Instance: step.Instance, Name: step.Name, Plugin: step.Plugin, Stage: step.Stage,
			Username: entry.Username, ModelName: entry.ModelName, CreatedAt: entry.CreatedAt,
			ErrorClass: step.Error, Rule: step.RuleID, Released: step.Action == "continue", Judgment: "unreviewed",
		}
		if review := step.Review; review != nil {
			item.Review = review
			item.ReviewReused = review.Reused
			item.ReviewVerdict = review.Verdict
			item.ReviewFailure = review.Failure
			item.ReviewTruncated = review.Truncated
			item.ReviewModel = review.Model
			item.ReviewCategory = review.Category
			switch {
			case review.Failure == "invalid_verdict":
				item.Judgment = "invalid_verdict"
			case review.Failure != "":
				item.Judgment = "review_failed"
			case review.Verdict == "violates":
				item.Judgment = "confirmed"
			case review.Verdict == "allowed":
				item.Judgment = "review_passed"
			default:
				item.Judgment = "invalid_verdict"
			}
		} else if kind == InterceptionKindProcessed || kind == InterceptionKindReviewError {
			item.Judgment = ""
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

// Only a no-op is omitted. A rewrite is not a suspected policy violation.
func interceptionKindOf(step *interceptionStep) (string, string) {
	if step.Action == "fail" {
		return InterceptionKindReviewError, InterceptionOutcomeError
	}
	if step.Plugin == "request-filter" && step.Action == "continue" {
		if step.Review != nil {
			switch {
			case step.Review.Failure == "invalid_verdict":
				return "review_invalid_allowed", "passed"
			case step.Review.Failure != "":
				return "review_failed_allowed", "passed"
			case step.Review.Verdict == "allowed":
				return "review_passed", "passed"
			default:
				return InterceptionKindReviewError, "passed"
			}
		}
		if len(step.Findings) > 0 && step.HitAction != "observe" {
			return "review_unreviewed", "passed"
		}
	}
	if step.Review != nil && step.Review.Verdict == "violates" && step.Action == "reject" {
		return InterceptionKindReviewRejected, InterceptionOutcomeBlocked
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
		return InterceptionKindProcessed, InterceptionOutcomeObserved
	case InterceptionHitReject:
		if step.RuleID == interceptionPrehashRule {
			return InterceptionKindPrehashBlocked, InterceptionOutcomeBlocked
		}
		if step.Plugin == "request-filter" {
			return InterceptionKindKeywordBlocked, InterceptionOutcomeBlocked
		}
		return InterceptionKindReviewRejected, InterceptionOutcomeBlocked
	default:
		if step.Effects > 0 || len(step.Findings) > 0 || step.Review != nil || step.Action == "unchecked" {
			return InterceptionKindProcessed, "passed"
		}
		return "", ""
	}
}
