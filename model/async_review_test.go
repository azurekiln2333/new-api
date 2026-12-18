package model

import (
	"context"
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestAsyncReviewFindingStoreAcrossDatabases exercises the finding store on the
// shared SQLite/MySQL/PostgreSQL primary databases: table creation is idempotent
// and an operation stores exactly one finding regardless of retries or a changed
// verdict, with its evidence digest intact.
func TestAsyncReviewFindingStoreAcrossDatabases(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		require.NoError(t, MigrateAsyncReviewFindings())
		require.NoError(t, DB.AutoMigrate(&AuditEventOutbox{}))
		require.NoError(t, MigrateAsyncReviewFindings(), "migration must be idempotent")

		body := []byte(`{"messages":[{"role":"user","content":"exploit this"}]}`)
		draft := AsyncReviewFindingDraft{
			OperationID: "op-async-review-1", Consumer: "inst:policy", Instance: "inst", Name: "Filter",
			Plugin: "request-filter", Stage: "async_review", UserID: 7, TokenID: 11,
			SessionID: "session-async-1", RequestID: "req-async-1",
			Verdict: AsyncReviewVerdictViolates, Category: "malware",
			FromTurnSeq: 1, ToTurnSeq: 1, FromTurn: 1, ToTurn: 1, MessageCount: 2,
			Coverage: "turns 1; truncated", Truncated: true,
			Evidence: AsyncReviewEvidence{
				SessionID: "session-async-1", UserID: 7, TokenID: 11, FromTurnSeq: 1, ToTurnSeq: 1,
				RequestID: "req-async-1", ReviewText: "user: exploit this",
				RequestBodies: []AsyncReviewEvidenceBody{{TurnSeq: 1, Turn: 1, Ref: "ref-1", RequestID: "req-async-1",
					Body: body, SHA256: fmt.Sprintf("%x", sha256.Sum256(body))}},
			},
			CreatedAt: 2000,
		}
		created, eventID, err := SaveAsyncReviewFinding(context.Background(), draft)
		require.NoError(t, err)
		require.True(t, created)
		assert.NotEmpty(t, eventID)

		// A retry with a different verdict must not insert a second finding or flip
		// the first committed result.
		changed := draft
		changed.Verdict = AsyncReviewVerdictAllowed
		changed.Category = ""
		created, _, err = SaveAsyncReviewFinding(context.Background(), changed)
		require.NoError(t, err)
		assert.False(t, created, "an operation stores exactly one finding")

		var rows int64
		require.NoError(t, DB.Model(&AsyncReviewFinding{}).Where("operation_id = ?", draft.OperationID).Count(&rows).Error)
		assert.EqualValues(t, 1, rows)

		found, err := GetAsyncReviewFinding(context.Background(), draft.OperationID)
		require.NoError(t, err)
		assert.Equal(t, AsyncReviewVerdictViolates, found.Verdict)
		assert.Equal(t, InterceptionKindAsyncFlagged, found.Kind)
		assert.Equal(t, "malware", found.Category)
		assert.True(t, found.Truncated)
		assert.Equal(t, eventID, found.EventID)

		var evidence AsyncReviewEvidence
		require.NoError(t, common.Unmarshal(found.Evidence, &evidence))
		assert.Equal(t, "user: exploit this", evidence.ReviewText)
		require.Len(t, evidence.RequestBodies, 1)
		assert.Contains(t, string(evidence.RequestBodies[0].Body), "exploit this")

		// The finding survives clearing the usage logs and the raw request store:
		// its proof lives in the finding row itself.
		require.NoError(t, LOG_DB.WithContext(t.Context()).Where("1 = 1").Delete(&Log{}).Error)
		found, err = GetAsyncReviewFinding(context.Background(), draft.OperationID)
		require.NoError(t, err)
		assert.Equal(t, "user: exploit this", mustEvidence(t, found).ReviewText)

		// The audit-outbox obligation committed with the finding carries the same
		// operation identity.
		var outbox []AuditEventOutbox
		require.NoError(t, DB.WithContext(t.Context()).Where("event_id = ?", eventID).Find(&outbox).Error)
		require.Len(t, outbox, 1)
		event, err := ParseAsyncReviewFindingEvent(outbox[0].ParamsJson)
		require.NoError(t, err)
		assert.Equal(t, draft.OperationID, event.OperationID)
		assert.Equal(t, found.EvidenceSHA256, event.EvidenceSHA256)
	})
}

func mustEvidence(t *testing.T, finding *AsyncReviewFinding) AsyncReviewEvidence {
	t.Helper()
	var evidence AsyncReviewEvidence
	require.NoError(t, common.Unmarshal(finding.Evidence, &evidence))
	return evidence
}

// TestInterceptionLogShowsAsyncFindings proves the C5 interception list shows a
// durable async finding next to the usage-log-derived interceptions, with the
// same kind filter and counts, and that the entry survives when no usage log
// exists (the finding is its own store).
func TestInterceptionLogShowsAsyncFindings(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		require.NoError(t, MigrateAuditLogs())
		require.NoError(t, DB.AutoMigrate(&AuditEventOutbox{}))
		require.NoError(t, MigrateInterceptionStore())
		require.NoError(t, MigrateAsyncReviewFindings())
		require.NoError(t, LOG_DB.Where("1 = 1").Delete(&Log{}).Error)

		draft := AsyncReviewFindingDraft{
			OperationID: "op-c5-list", Consumer: "inst:policy", Instance: "inst-async", Name: "Async Filter",
			Plugin: "request-filter", Stage: "async_review", UserID: 7, TokenID: 11,
			SessionID: "session-c5", RequestID: "req-c5", Verdict: AsyncReviewVerdictViolates, Category: "intrusion",
			FromTurnSeq: 1, ToTurnSeq: 2, FromTurn: 1, ToTurn: 2,
			Evidence:  AsyncReviewEvidence{SessionID: "session-c5", UserID: 7, RequestID: "req-c5", ReviewText: "flagged text"},
			CreatedAt: 3000,
		}
		created, _, err := SaveAsyncReviewFinding(context.Background(), draft)
		require.NoError(t, err)
		require.True(t, created)

		page, err := QueryInterceptionLog(context.Background(), InterceptionQuery{
			ViewerRole: common.RoleAdminUser, Now: 4000, Kind: InterceptionKindAsyncFlagged,
			StartAt: 1, EndAt: 4000, Page: 1, PageSize: 10,
		})
		require.NoError(t, err)
		require.Len(t, page.Items, 1, "the async finding is listed even without any usage log")
		assert.Equal(t, "req-c5", page.Items[0].RequestID)
		assert.Equal(t, InterceptionKindAsyncFlagged, page.Items[0].Kind)
		assert.Equal(t, []string{"intrusion"}, page.Items[0].Categories)
		assert.EqualValues(t, 1, page.Counts[InterceptionKindAsyncFlagged])

		// A common user still gets nothing.
		page, err = QueryInterceptionLog(context.Background(), InterceptionQuery{ViewerRole: common.RoleCommonUser, Now: 4000, Page: 1, PageSize: 10})
		require.NoError(t, err)
		assert.Empty(t, page.Items)
	})
}

// TestAsyncReviewAllowedNotFoundAndDigestCheck proves an allowed verdict stores
// no interception finding, a missing operation is not found, and a tampered
// evidence column is refused rather than presented as proof.
func TestAsyncReviewAllowedNotFoundAndDigestCheck(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		require.NoError(t, MigrateAsyncReviewFindings())
		require.NoError(t, DB.AutoMigrate(&AuditEventOutbox{}))

		allowed := AsyncReviewFindingDraft{
			OperationID: "op-allowed", Consumer: "inst:policy", Instance: "inst", Plugin: "request-filter",
			Stage: "async_review", UserID: 7, TokenID: 11, SessionID: "session-allowed", RequestID: "req-a",
			Verdict: AsyncReviewVerdictAllowed, Evidence: AsyncReviewEvidence{SessionID: "session-allowed", UserID: 7, RequestID: "req-a"},
		}
		created, _, err := SaveAsyncReviewFinding(context.Background(), allowed)
		require.NoError(t, err)
		assert.False(t, created, "an allowed verdict is not an interception finding")

		_, err = GetAsyncReviewFinding(context.Background(), "missing-operation")
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)

		finding := allowed
		finding.OperationID = "op-tamper"
		finding.Verdict = AsyncReviewVerdictViolates
		finding.Category = "jailbreak"
		finding.Evidence = AsyncReviewEvidence{SessionID: "session-tamper", UserID: 7, RequestID: "req-t"}
		created, _, err = SaveAsyncReviewFinding(context.Background(), finding)
		require.NoError(t, err)
		require.True(t, created)
		require.NoError(t, DB.Model(&AsyncReviewFinding{}).Where("operation_id = ?", finding.OperationID).
			Update("evidence", []byte(`{"session_id":"session-tamper","review_text":"forged"}`)).Error)
		_, err = GetAsyncReviewFinding(context.Background(), finding.OperationID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "digest mismatch")
	})
}
