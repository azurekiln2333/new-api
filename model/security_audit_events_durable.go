package model

// Durable-evidence writer for the security audit authentication and session
// events (PR #112 follow-on slice).
//
// The original writers call WriteAuditLogEntry on the log store directly. Two
// consequences make that wrong for security evidence:
//
//   - A client disconnect cancels the request context, so a failed sign-in or a
//     logout can be lost even though the mutation it describes already happened.
//   - The log store is configured separately from the primary database. When it
//     is unavailable the event is dropped; nothing retries it.
//
// Both writers therefore enqueue the same secret-free draft into the existing
// primary audit outbox, which the existing delivery worker retries until the log
// store accepts it. No second event store is introduced and no request content is
// copied: the delivered audit row keeps the same event identity, actor, request
// id, timestamp and operation parameters the direct write carried.
//
// Only the params-only draft shape is produced here. The prepared-event metadata
// shape is reserved for middleware snapshots that carry their own request record;
// these two writers have no such snapshot, so they must not claim one, and the
// delivery path reconstructs Other.Op from ParamsJson exactly as it does for
// every other controller audit draft.

// securityAuditDurableWrite records one authentication or session audit event
// through the primary outbox. It returns nil once the obligation is durable; a
// later delivery failure is reported and retried by the existing worker, never by
// dropping the row.
func securityAuditDurableWrite(ctx context.Context, entry AuditLog) error {
	params := AuditFields{}
	if entry.Other.Op != nil && entry.Other.Op.Params != nil {
		params = entry.Other.Op.Params
	}
	encodedParams, err := common.Marshal(params)
	if err != nil {
		return err
	}
	draft := AuditEventDraft{
		EventId:       entry.EventId,
		Category:      entry.Category,
		Action:        entry.Action,
		ActorUserId:   entry.UserId,
		ActorUsername: entry.Username,
		ActorRole:     entry.ActorRole,
		AuthMethod:    entry.AuthMethod,
		TokenRef:      entry.TokenRef,
		Ip:            entry.Ip,
		UserAgent:     entry.UserAgent,
		Method:        entry.Method,
		Route:         entry.Route,
		Status:        entry.Status,
		Success:       entry.Success,
		RequestId:     entry.RequestId,
		CreatedAt:     entry.CreatedAt,
		Content:       entry.Content,
		LatencyMs:     entry.LatencyMs,
		ParamsJson:    string(encodedParams),
	}
	if draft.CreatedAt <= 0 {
		draft.CreatedAt = common.GetTimestamp()
	}
	// RecordManagementAuditDurable redacts the draft and enqueues it on its own
	// bounded context, so a canceled client request cannot cancel the obligation.
	_, err = RecordManagementAuditDurable(ctx, draft)
	return err
}
