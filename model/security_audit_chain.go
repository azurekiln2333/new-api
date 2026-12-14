package model

import "context"

// SecurityAuditChainStatus projects the tamper-evidence (B7) state of the audit
// store. Row counts never stand in for verification: the chain is only "verified"
// when its stored hashes were walked and no break was found.
type SecurityAuditChainStatus struct {
	Verifiable        bool   `json:"verifiable"`
	Status            string `json:"status"`
	VerifiedRows      int64  `json:"verified_rows"`
	TotalRows         int64  `json:"total_rows"`
	PreviousKeyRows   int64  `json:"previous_key_rows,omitempty"`
	BrokenAtEventID   string `json:"broken_at_event_id,omitempty"`
	CoverageStartedAt int64  `json:"coverage_started_at"`
}

// securityAuditChainState reports whether B7 verification succeeded.
func securityAuditChainState(ctx context.Context) (bool, string) {
	status := securityAuditChainStatus(ctx)
	return status.Verifiable, status.Status
}

// securityAuditChainStatus delegates to VerifyAuditChain, the verifier of the
// audit core slice. This view owns no chain rules: it cannot invent a
// verification, and it cannot soften a break. Damage outranks cause, so a
// reported break is "broken" whatever reason the verifier names, and a detected
// hash or link mismatch can never surface as a benign state.
func securityAuditChainStatus(ctx context.Context) SecurityAuditChainStatus {
	if LOG_DB == nil {
		return SecurityAuditChainStatus{Status: "unavailable"}
	}
	verification, err := VerifyAuditChain(ctx)
	if err != nil {
		return SecurityAuditChainStatus{Status: "unavailable"}
	}
	status := SecurityAuditChainStatus{
		VerifiedRows:    verification.VerifiedRows,
		TotalRows:       verification.TotalRows,
		PreviousKeyRows: verification.PreviousKeyRows,
	}
	switch {
	case !verification.Supported:
		status.Status = "unsupported"
	case verification.FirstBrokenSeq != 0:
		status.Status = "broken"
		status.BrokenAtEventID = securityAuditEventIDAtChainSeq(ctx, verification.Generation, verification.FirstBrokenSeq)
	case verification.MissingToSeq != 0:
		status.Status = "broken"
		status.BrokenAtEventID = securityAuditEventIDAtChainSeq(ctx, verification.Generation, verification.MissingToSeq)
	case verification.Partial:
		status.Status = "partial"
	case !verification.Verifiable:
		status.Status = securityAuditChainReason(verification.Reason)
		if status.Status == "verified" {
			status.Status = "broken"
		}
	default:
		status.Status = "verified"
		status.Verifiable = true
	}
	return status
}

// securityAuditChainReason maps a verifier reason to the reported state. A reason
// describing damaged rows is reported as broken.
func securityAuditChainReason(reason string) string {
	switch reason {
	case "", "ok":
		return "verified"
	case "hash_mismatch", "link_mismatch", "missing_row", "broken":
		return "broken"
	default:
		return reason
	}
}

// securityAuditEventIDAtChainSeq names the row a break was detected at, so the
// console can open it instead of reporting an anonymous sequence number.
func securityAuditEventIDAtChainSeq(ctx context.Context, generation, seq int64) string {
	if seq <= 0 || LOG_DB == nil {
		return ""
	}
	if !LOG_DB.Migrator().HasColumn(&AuditLog{}, "chain_seq") {
		return ""
	}
	var eventID string
	if err := LOG_DB.WithContext(ctx).Model(&AuditLog{}).Where("chain_generation = ? AND chain_seq = ? AND event_id <> ?", generation, seq, AuditChainCheckpointEventId).
		Order("created_at ASC").Limit(1).Pluck("event_id", &eventID).Error; err != nil {
		return ""
	}
	return eventID
}
