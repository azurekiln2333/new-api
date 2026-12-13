package model

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
)

const (
	// auditOutboxDrainBatch bounds how many candidate rows one pass considers.
	// Each row is leased individually, so a long pass cannot invalidate the lease
	// of a row it has not reached yet.
	auditOutboxDrainBatch = 50
	// AuditOutboxDrainIntervalSeconds is the cadence of the background drain.
	AuditOutboxDrainIntervalSeconds = 15
)

// DrainAuditOutbox delivers due outbox rows and returns how many were delivered.
//
// Each row is leased immediately before its own delivery attempt, so the lease
// always covers the attempt it guards. A row whose lease cannot be taken — because
// another master holds it, or because its backoff was pushed forward after the
// candidate list was read — is skipped instead of delivered.
//
// Delivery is at-least-once. A crash between the sink write and the delivery
// acknowledgement replays the row; the relational sink absorbs the replay through
// its unique event_id, while ClickHouse has no dedupe key and can show the event
// twice.
func DrainAuditOutbox(ctx context.Context) (delivered int) {
	// The candidate read runs on its own bounded context so the caller's lifetime
	// (a startup Background, for instance) never leaves the query unbounded.
	queryCtx, cancelQuery := context.WithTimeout(ctx, AuditOutboxOperationTimeout*time.Second)
	ids, err := AuditEventDueCandidates(queryCtx, auditOutboxDrainBatch, common.GetTimestamp())
	cancelQuery()
	if err != nil {
		logger.LogError(ctx, common.LogText("audit outbox candidate query failed: %s", ClassifyAuditDeliveryError(err)))
		return 0
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return delivered
		}
		claimCtx, cancelClaim := context.WithTimeout(ctx, AuditDeliveryTimeout)
		event, err := ClaimAuditEvent(claimCtx, id, common.GetTimestamp())
		cancelClaim()
		if err != nil {
			logger.LogError(ctx, common.LogText("audit outbox claim failed: %s", ClassifyAuditDeliveryError(err)))
			continue
		}
		if event == nil {
			continue // another master holds it, or it was rescheduled after the read
		}
		// Re-check the lease this worker just took before writing to the sink, so
		// a reclaimed row is not sunk by a worker that has lost ownership.
		if !auditLeaseCoversAttempt(event) {
			if err := releaseWithBoundedContext(ctx, event); err != nil {
				logger.LogError(ctx, common.LogText("audit outbox lease release failed: %s", ClassifyAuditDeliveryError(err)))
			}
			continue
		}
		attemptCtx, cancel := context.WithTimeout(ctx, AuditDeliveryTimeout)
		deliveryErr := deliverAuditEvent(attemptCtx, event)
		cancel()
		if deliveryErr == nil {
			if ackErr := acknowledgeWithBoundedContext(ctx, event); ackErr != nil {
				// The sink accepted the event; the row is replayed later and the
				// relational sink absorbs the duplicate.
				logger.LogError(ctx, common.LogText("audit outbox acknowledgement failed: %s", ClassifyAuditDeliveryError(ackErr)))
				continue
			}
			delivered++
			continue
		}
		// The row is never deleted: it is rescheduled with bounded backoff and
		// stays pending until a delivery succeeds.
		if errors.Is(deliveryErr, ErrAuditEventCleared) {
			// The clear owns this obligation. Retire it instead of retrying a
			// delivery the waterline will refuse forever, and do not count it as a
			// delivery: nothing was written to the sink. The retire keeps the
			// category, because a plain acknowledgement clears last_error and would
			// erase the only record of why the row never reached the sink.
			if retireErr := retireClearedWithBoundedContext(ctx, event); retireErr != nil {
				logger.LogError(ctx, common.LogText("audit outbox cleared ack failed: %s", ClassifyAuditDeliveryError(retireErr)))
			}
			continue
		}
		attempts := event.Attempts + 1
		next := common.GetTimestamp() + AuditOutboxBackoff(attempts)
		if rescheduleErr := rescheduleWithBoundedContext(ctx, event, attempts, next, ClassifyAuditDeliveryError(deliveryErr)); rescheduleErr != nil {
			logger.LogError(ctx, common.LogText("audit outbox reschedule failed: %s", ClassifyAuditDeliveryError(rescheduleErr)))
		}
	}
	return delivered
}

// The acknowledgement and reschedule writes must still land when the caller's
// context was canceled by the delivery attempt, so each runs on its own bounded
// context instead of inheriting a dead one.
func outboxWriteContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), AuditDeliveryTimeout)
}

func acknowledgeWithBoundedContext(ctx context.Context, event *AuditEventOutbox) error {
	writeCtx, cancel := outboxWriteContext()
	defer cancel()
	return MarkAuditEventDelivered(writeCtx, event.Id, event.LeaseToken, common.GetTimestamp())
}

func rescheduleWithBoundedContext(ctx context.Context, event *AuditEventOutbox, attempts int, nextAttemptAt int64, category string) error {
	writeCtx, cancel := outboxWriteContext()
	defer cancel()
	return RescheduleAuditEvent(writeCtx, event.Id, event.LeaseToken, attempts, nextAttemptAt, category)
}

func releaseWithBoundedContext(ctx context.Context, event *AuditEventOutbox) error {
	writeCtx, cancel := outboxWriteContext()
	defer cancel()
	return ReleaseAuditEventLease(writeCtx, event.Id, event.LeaseToken)
}

func retireClearedWithBoundedContext(ctx context.Context, event *AuditEventOutbox) error {
	writeCtx, cancel := outboxWriteContext()
	defer cancel()
	// Same lease guard as a normal acknowledgement, and the category replaces
	// the plain acknowledgement's empty last_error so the reason survives.
	return DB.WithContext(writeCtx).Model(&AuditEventOutbox{}).
		Where("id = ? AND delivered_at = 0 AND lease_token = ?", event.Id, event.LeaseToken).
		Updates(map[string]any{
			"delivered_at": common.GetTimestamp(), "last_error": SecurityAuditOutboxCleared,
			"lease_token": "", "lease_until": 0,
		}).Error
}

// auditLeaseCoversAttempt reports whether the current lease still extends far
// enough past now to cover one bounded delivery attempt.
func auditLeaseCoversAttempt(event *AuditEventOutbox) bool {
	if event.LeaseToken == "" {
		return false
	}
	return event.LeaseUntil >= common.GetTimestamp()+int64(AuditDeliveryTimeout.Seconds())
}

// deliverAuditEvent writes one outbox row to the log database. The EventId and the
// original mutation timestamp are preserved so the delivered row identifies the
// same event, at the moment it happened.
func deliverAuditEvent(ctx context.Context, event *AuditEventOutbox) error {
	if LOG_DB == nil {
		return errors.New("log database unavailable")
	}
	entry := AuditLog{
		EventId:          event.EventId,
		UserId:           event.ActorUserId,
		Username:         event.ActorUsername,
		ActorRole:        event.ActorRole,
		CreatedAt:        event.CreatedAt,
		Category:         event.Category,
		Action:           event.Action,
		TokenRef:         event.TokenRef,
		AuthMethod:       event.AuthMethod,
		Ip:               event.Ip,
		UserAgent:        event.UserAgent,
		Method:           event.Method,
		Route:            event.Route,
		Status:           event.Status,
		Success:          event.Success,
		RequestId:        event.RequestId,
		Content:          event.Content,
		ActorEmail:       event.ActorEmail,
		CredentialMasked: event.CredentialMasked,
		LatencyMs:        event.LatencyMs,
		Other:            AuditOther{},
	}
	var params AuditFields
	if event.ParamsJson != "" {
		// A row whose params are not decodable is delivered without operation
		// params instead of staying permanently undeliverable: the action, actor
		// and request columns still identify the event, and one malformed row must
		// not block the drain of every later audit event.
		var payload map[string]json.RawMessage
		if err := common.UnmarshalJsonStr(event.ParamsJson, &payload); err != nil {
			// The stored params are durable bytes and may themselves contain
			// credentials, so the decode cause is not a process-log field.
			logger.LogError(ctx, common.LogText("audit outbox %s parameters unreadable, delivering without them", event.EventId))
			payload = nil
		}
		if _, versioned := payload["_audit_outbox_format"]; versioned {
			var metadata auditOutboxMetadata
			if err := common.UnmarshalJsonStr(event.ParamsJson, &metadata); err != nil || metadata.Format != auditOutboxMetadataFormat || metadata.Other == nil {
				return errors.New("audit outbox metadata unavailable")
			}
			entry.Other = *metadata.Other
			// A prepared event carries its own request record. Fall back to the
			// row columns only when the producer omitted it, so legacy behaviour is
			// preserved without overwriting a richer prepared payload.
			if entry.Other.AuditInfo == nil {
				entry.Other.AuditInfo = auditRequestInfoFromEvent(event)
			}
			trustAuditSnapshotReference(&entry)
			return WriteAuditLogEntry(WithAuditOutboxId(ctx, event.Id), entry)
		}
		if err := common.UnmarshalJsonStr(event.ParamsJson, &params); err != nil {
			logger.LogError(ctx, common.LogText("audit outbox %s parameters unreadable, delivering without them", event.EventId))
			params = AuditFields{}
		}
	}
	entry.Other.Op = &AuditOperation{Action: event.Action, Params: params}
	if event.ActorUsername != "" {
		entry.Other.AdminInfo = &AuditAdminInfo{
			AdminID:       event.ActorUserId,
			AdminUsername: event.ActorUsername,
			AdminRole:     event.ActorRole,
			AuthMethod:    event.AuthMethod,
		}
	}
	entry.Other.AuditInfo = auditRequestInfoFromEvent(event)
	trustAuditSnapshotReference(&entry)
	return WriteAuditLogEntry(WithAuditOutboxId(ctx, event.Id), entry)
}

// auditRequestInfoFromEvent reconstructs the request record for a row enqueued
// with params-only JSON. Prepared events carry their own copy and do not use this.
func auditRequestInfoFromEvent(event *AuditEventOutbox) *AuditRequestInfo {
	return &AuditRequestInfo{
		Method:  event.Method,
		Route:   event.Route,
		Path:    event.Route,
		Status:  event.Status,
		Success: event.Success,
	}
}

// StartAuditOutboxDrain runs the delivery loop for as long as ctx is alive. It is
// started on every node; the per-row lease keeps concurrent drains from
// double-delivering their own claims.
func StartAuditOutboxDrain(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(AuditOutboxDrainIntervalSeconds * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				DrainAuditOutbox(ctx)
			}
		}
	}()
}
