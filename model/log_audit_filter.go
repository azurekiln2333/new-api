package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// LogAuditFilter selects administrator usage logs by the security audit
// outcome recorded in their request-filter steps
// (other.admin_info.request_plugins):
//
//   - word_blocked: a request-filter keyword hit that stopped the request, the
//     pre-hash flagged list, a masked/stopped reply check, or a legacy
//     request-filter reject step; never a rewrite, redaction or another
//     plugin's rejection.
//   - word_observed: a request-filter keyword hit that was let through, with
//     or without an in-site review: an unreviewed observe hit, a review that
//     failed and was released, a review that allowed the hit, or a confirmed
//     violation released by policy. It is the R83 suspicion dimension and is
//     independent of the review verdict: the same step also shows its review
//     outcome.
//   - review_rejected: the in-site review returned "violates" ("confirmed").
//   - review_allowed: the in-site review returned "allowed" ("review_passed").
//   - review_failed: the review failed (timeout, transport, quota, ...) or
//     returned no valid verdict ("invalid_verdict").
//
// A step is judged by its own plugin and audit fields only; a log matches an
// outcome when any step shows it, and each log is counted once per query. The
// stored release flag is shown in the log and never moves a verdict. It is an
// administrator-only filter; self log endpoints never accept it.
type LogAuditFilter string

const (
	LogAuditFilterNone           LogAuditFilter = ""
	LogAuditFilterWordBlocked    LogAuditFilter = "word_blocked"
	LogAuditFilterWordObserved   LogAuditFilter = "word_observed"
	LogAuditFilterReviewRejected LogAuditFilter = "review_rejected"
	LogAuditFilterReviewAllowed  LogAuditFilter = "review_allowed"
	LogAuditFilterReviewFailed   LogAuditFilter = "review_failed"
)

// ValidLogAuditFilter reports whether value is an accepted audit filter.
func ValidLogAuditFilter(value string) bool {
	switch LogAuditFilter(value) {
	case LogAuditFilterNone, LogAuditFilterWordBlocked, LogAuditFilterWordObserved,
		LogAuditFilterReviewRejected, LogAuditFilterReviewAllowed, LogAuditFilterReviewFailed:
		return true
	}
	return false
}

var errInvalidLogAuditFilter = common.NewMessage("Invalid parameters")

// auditLogStep is the administrator step of one request plugin instance.
// Only the fields the audit filter reads are decoded.
type auditLogStep struct {
	Plugin    string `json:"plugin"`
	Stage     string `json:"stage"`
	Action    string `json:"action"`
	Judgment  string `json:"judgment"`
	HitAction string `json:"hit_action"`
	Released  *bool  `json:"released"`
	RuleID    string `json:"rule"`
	Findings  []struct {
		Rule string `json:"rule"`
	} `json:"findings"`
	Review *struct {
		Verdict string `json:"verdict"`
		Failure string `json:"failure"`
	} `json:"review"`
}

// stepOutcome is one audit outcome a single stored step shows.
type stepOutcome int

const (
	stepOutcomeNone stepOutcome = iota
	stepOutcomeReviewFailed
	stepOutcomeReviewRejected
	stepOutcomeReviewAllowed
	stepOutcomeWordBlocked
	stepOutcomeWordObserved
)

// classify maps one stored administrator step to the audit outcomes it
// shows. Only request-filter steps count: another plugin's steps never match,
// even when they carry a review record or a hit action. The keyword dimension
// and the review verdict are judged independently on the same step, so a
// keyword hit released after a failed or allowed review shows both its
// suspicion and the review outcome, and a confirmed violation that blocked
// the request shows both the block and the violation. The stored judgment
// field is the host's verdict on the step (confirmed, review_passed,
// review_failed, invalid_verdict); older steps without it fall back to the
// review record, and older records without either to the hit action.
func (s auditLogStep) classify() []stepOutcome {
	if s.Plugin != "request-filter" {
		return nil
	}
	var outcomes []stepOutcome
	add := func(outcome stepOutcome) {
		for _, existing := range outcomes {
			if existing == outcome {
				return
			}
		}
		outcomes = append(outcomes, outcome)
	}

	reviewed := false
	switch s.Judgment {
	case "confirmed":
		add(stepOutcomeReviewRejected)
		reviewed = true
	case "review_passed":
		add(stepOutcomeReviewAllowed)
		reviewed = true
	case "review_failed", "invalid_verdict":
		add(stepOutcomeReviewFailed)
		reviewed = true
	}
	if !reviewed && s.Review != nil {
		reviewed = true
		switch {
		case s.Review.Failure != "":
			add(stepOutcomeReviewFailed)
		case s.Review.Verdict == "violates":
			add(stepOutcomeReviewRejected)
		case s.Review.Verdict == "allowed":
			add(stepOutcomeReviewAllowed)
		default:
			add(stepOutcomeReviewFailed)
		}
	}

	if s.Stage == "reply" {
		if s.Action == "stop" {
			add(stepOutcomeWordBlocked)
		}
		return outcomes
	}
	if s.Action == "fail" {
		// A failed request-filter step carries no keyword outcome; its review
		// outcome, if any, is already recorded above.
		return outcomes
	}
	hit := s.HitAction
	if hit == "" && s.Action == "reject" {
		// Steps recorded before hit_action existed: a request-filter reject
		// was a keyword block unless the step was a review verdict.
		hit = "reject"
	}
	switch hit {
	case "reject":
		add(stepOutcomeWordBlocked)
	case "observe":
		if s.Action != "reject" {
			add(stepOutcomeWordObserved)
		}
	}
	if len(outcomes) == 0 && s.hasKeywordFinding() {
		// A request-filter keyword hit recorded without a hit action.
		if s.Action == "reject" {
			add(stepOutcomeWordBlocked)
		} else {
			add(stepOutcomeWordObserved)
		}
	}
	return outcomes
}

func (s auditLogStep) hasKeywordFinding() bool {
	if s.RuleID == "keywords" {
		return true
	}
	for _, finding := range s.Findings {
		if finding.Rule == "keywords" {
			return true
		}
	}
	return false
}

func auditOutcomeFilter(outcome stepOutcome) LogAuditFilter {
	switch outcome {
	case stepOutcomeReviewFailed:
		return LogAuditFilterReviewFailed
	case stepOutcomeReviewRejected:
		return LogAuditFilterReviewRejected
	case stepOutcomeReviewAllowed:
		return LogAuditFilterReviewAllowed
	case stepOutcomeWordBlocked:
		return LogAuditFilterWordBlocked
	case stepOutcomeWordObserved:
		return LogAuditFilterWordObserved
	}
	return LogAuditFilterNone
}

// MatchesAuditFilter reports whether the log's administrator request-plugin
// steps show the selected outcome. It reads only other.admin_info, which a
// regular user's log payload never carries. A malformed row matches nothing
// and never fails the query.
func (log *Log) MatchesAuditFilter(filter LogAuditFilter) bool {
	if filter == LogAuditFilterNone {
		return true
	}
	if log == nil || log.Other == "" {
		return false
	}
	if !strings.Contains(log.Other, logOtherAdminInfoKey) || !strings.Contains(log.Other, "request_plugins") {
		return false
	}
	var other struct {
		AdminInfo *struct {
			RequestPlugins []auditLogStep `json:"request_plugins"`
		} `json:"admin_info"`
	}
	if err := common.UnmarshalJsonStr(log.Other, &other); err != nil || other.AdminInfo == nil {
		return false
	}
	for _, step := range other.AdminInfo.RequestPlugins {
		for _, outcome := range step.classify() {
			if auditOutcomeFilter(outcome) == filter {
				return true
			}
		}
	}
	return false
}

// auditPrecheck narrows an audit-filtered query without letting a bad row
// break it and without dropping a row the Go check would accept. It only uses
// a plain text LIKE on other (same escaping on SQLite, MySQL and PostgreSQL),
// which never parses JSON and therefore never errors on a malformed row, and
// is independent of how a database prints JSON whitespace. Every row that
// could hold an administrator step names the administrator record and the
// request-plugin key somewhere in its text; the exact outcome is decided in
// Go from the stored steps.
func auditPrecheck() (string, []any) {
	admin, adminPattern := buildLogContainsCondition("logs.other", "admin_info")
	plugins, pluginsPattern := buildLogContainsCondition("logs.other", "request_plugins")
	return "(" + admin + ") AND (" + plugins + ")", []any{adminPattern, pluginsPattern}
}

// applyAuditFilter narrows the query to rows whose stored administrator
// audit record may show the selected outcome. A filter without the
// administrator handler marker is refused so a self query can never use it.
func (f LogFilter) applyAuditFilter(tx *gorm.DB) (*gorm.DB, error) {
	if !ValidLogAuditFilter(string(f.AuditFilter)) || !f.AuditVisible {
		return nil, errInvalidLogAuditFilter
	}
	condition, args := auditPrecheck()
	return tx.Where(condition, args...), nil
}
