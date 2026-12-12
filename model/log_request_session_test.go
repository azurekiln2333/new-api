package model

import (
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// runRequestSessionDatabaseMatrix executes every session/lease/GC invariant on
// real SQLite, MySQL and PostgreSQL stores. Missing hosted DSNs are skipped by
// the same convention as the raw-log matrix; no test silently treats SQLite as
// a substitute for the other engines.
func runRequestSessionDatabaseMatrix(t *testing.T, fn func(*testing.T, bool)) {
	t.Helper()
	for _, engine := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(engine.kind, func(t *testing.T) {
			dsn := os.Getenv(engine.env)
			if engine.env != "" && dsn == "" { t.Skip("set " + engine.env + " to run this database") }
			for _, upgrade := range []bool{false, true} {
				label := "fresh"
				if upgrade { label = "released_upgrade" }
				t.Run(label, func(t *testing.T) {
					logs := openRequestLogStore(t, engine.kind, dsn)
					main := logs
					mainType := common.DatabaseType(engine.kind)
					useRequestLogTestStores(t, main, logs, mainType, common.DatabaseType(engine.kind))
					require.NoError(t, MigrateLogRequestDetails())
					require.NoError(t, MigrateLogRequestDetails())
					fn(t, upgrade)
				})
			}
		})
	}
}

// requestSessionTestPayload builds an agent-style history of turns messages.
func requestSessionTestPayload(turns int, marker string) []byte {
	var builder strings.Builder
	builder.WriteString(`{"model":"gpt-4o","messages":[`)
	for index := range turns {
		if index > 0 {
			builder.WriteByte(',')
		}
		role := "user"
		if index%2 == 1 {
			role = "assistant"
		}
		builder.WriteString(`{"role":"` + role + `","content":"` + marker + ` turn `)
		builder.WriteString(strings.Repeat("x", 32))
		builder.WriteString(`"}`)
	}
	builder.WriteString(`]}`)
	return []byte(builder.String())
}

// TestRequestSessionTurnStartsAtOne proves the allocator's first turn is 1. A
// session whose first request was labelled turn 2 would shift every later turn
// and every review range that uses it.
func TestRequestSessionTurnStartsAtOne(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		logs := LOG_DB
		require.NoError(t, migrateRequestContentBinding())

	ctx := t.Context()
	first, err := allocateRequestSessionTurn(ctx, 7, 11, "session-first")
	require.NoError(t, err)
	assert.Equal(t, int64(1), first, "the first allocated turn must be 1")

	second, err := allocateRequestSessionTurn(ctx, 7, 11, "session-first")
	require.NoError(t, err)
	assert.Equal(t, int64(2), second, "each allocation must advance by exactly one")

	// A different session allocates independently.
	other, err := allocateRequestSessionTurn(ctx, 7, 11, "session-other")
	require.NoError(t, err)
	assert.Equal(t, int64(1), other)
	playground, err := allocateRequestSessionTurn(ctx, 7, 0, "session-playground")
	require.NoError(t, err)
	assert.Equal(t, int64(1), playground, "token 0 is the legitimate tokenless playground scope")
	})
}

// TestRequestSessionScopingSeparatesTenants proves the same explicit key under
// different users or tokens yields different sessions, so one tenant can never
// chain onto another tenant's turn sequence.
func TestRequestSessionScopingSeparatesTenants(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		logs := LOG_DB
		require.NoError(t, migrateRequestContentBinding())

	base := scopedRequestSessionID(7, 11, "key:conversation")
	assert.NotEqual(t, base, scopedRequestSessionID(8, 11, "key:conversation"), "user must scope the session")
	assert.NotEqual(t, base, scopedRequestSessionID(7, 12, "key:conversation"), "token must scope the session")
	assert.Equal(t, base, scopedRequestSessionID(7, 11, "key:conversation"), "the same scope must be stable")
	})
}

func TestRequestSessionRetryReusesAllocatedTurn(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		logs := LOG_DB
		require.NoError(t, migrateRequestContentBinding())
	raw := &common.RequestContentRaw{RequestID: "req-retry-exact", UserID: 7, TokenID: 11, ExplicitSessionKey: "chat-a"}
	first, err := resolveRequestSession(t.Context(), raw, nil)
	require.NoError(t, err)
	second, err := resolveRequestSession(t.Context(), raw, nil)
	require.NoError(t, err)
	assert.Equal(t, first.SessionID, second.SessionID)
	assert.Equal(t, first.TurnSeq, second.TurnSeq, "a retry must retain its first sequence")
	other := *raw
	other.RequestID = "REQ-retry-exact"
	third, err := resolveRequestSession(t.Context(), &other, nil)
	require.NoError(t, err)
	assert.NotEqual(t, first.TurnSeq, third.TurnSeq, "request ids retain exact case-sensitive identity")
	assert.Equal(t, int64(2), third.TurnSeq)
	})
}

func TestRequestReviewFenceBindsOperationTenantAndTarget(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		logs := LOG_DB
		require.NoError(t, migrateRequestContentBinding())
	claim := RequestReviewClaim{SessionID: "review-session", Consumer: "plugin@1", UserID: 7, TokenID: 11,
		TurnSeq: 3, Turn: 3, MessageIndex: 2, MessageHash: sha256HexString("message"), FromTurnSeq: 2}
	lease, claimed, err := ClaimRequestReview(t.Context(), claim)
	require.NoError(t, err)
	require.True(t, claimed)
	assert.True(t, lease.ExpiresAt > 0)

	err = DB.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		wrong := lease.Fence()
		wrong.UserID++
		advanced, err := AdvanceRequestReviewTx(tx, wrong, RequestReviewPosition{TurnSeq: 3, Turn: 3, MessageIndex: 2, MessageHash: claim.MessageHash})
		require.NoError(t, err)
		assert.False(t, advanced, "another tenant cannot use a valid token")
		wrong = lease.Fence()
		wrong.OperationID = "other-operation"
		renewed, err := RenewRequestReviewTx(tx, wrong)
		require.NoError(t, err)
		assert.False(t, renewed, "operation identity is part of the fence")
		advanced, err = AdvanceRequestReviewTx(tx, lease.Fence(), RequestReviewPosition{TurnSeq: 3, Turn: 3, MessageIndex: 2, MessageHash: claim.MessageHash})
		require.NoError(t, err)
		assert.True(t, advanced)
		return nil
	})
	require.NoError(t, err)
	advanced, err := AdvanceRequestReview(t.Context(), lease, RequestReviewPosition{TurnSeq: 3, Turn: 3, MessageIndex: 2, MessageHash: claim.MessageHash})
	require.NoError(t, err)
	assert.False(t, advanced, "a consumed or expired claim cannot advance twice")
	claim.TurnSeq, claim.Turn, claim.MessageIndex = 4, 4, 0
	claim.MessageHash = sha256HexString("next-message")
	lease, claimed, err = ClaimRequestReview(t.Context(), claim)
	require.NoError(t, err)
	require.True(t, claimed)
	now, err := requestContentDBTime(t.Context())
	require.NoError(t, err)
	require.NoError(t, DB.WithContext(t.Context()).Model(&LogRequestReviewCursor{}).
		Where("session_id = ? AND consumer = ?", claim.SessionID, claim.Consumer).
		Update("claim_until", now-1).Error)
	renewed, err := RenewRequestReview(t.Context(), lease)
	require.NoError(t, err)
	assert.False(t, renewed, "an expired token cannot be renewed")
	})
}

// TestMultiSessionInterleavingKeepsTurnsSeparate proves two conversations of the
// same tenant interleaved turn by turn never share a sequence and never bind a
// response id to the other session.
func TestMultiSessionInterleavingKeepsTurnsSeparate(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		logs := LOG_DB
		require.NoError(t, MigrateLogRequestDetails())

	ctx := t.Context()
	for round := range 3 {
		for _, sessionID := range []string{"session-alpha", "session-beta"} {
			turn, err := allocateRequestSessionTurn(ctx, 7, 11, sessionID)
			require.NoError(t, err)
			assert.Equal(t, int64(round+1), turn, "each session must advance only its own counter")

			manifest := LogRequestManifest{
				Ref: common.GetUUID(), RequestID: "req-" + sessionID + "-" + string(rune('a'+round)),
				UserID: 7, TokenID: 11, SessionID: sessionID, Turn: int(turn), TurnSeq: turn,
				BodySHA256: sha256HexString(common.GetUUID()), TotalBytes: 8,
				Status: common.RequestContentStatusRecorded, CreatedAt: common.GetTimestamp(),
			}
			require.NoError(t, requestContentStore(logs, ctx).Create(&manifest).Error)
			require.NoError(t, linkRequestResponseID(ctx, &manifest, "resp-"+sessionID+"-"+string(rune('a'+round))))
		}
	}

	var references []LogRequestResponseRef
	require.NoError(t, DB.WithContext(ctx).Order("session_id, turn_seq").Find(&references).Error)
	require.Len(t, references, 6)
	alpha, beta := 0, 0
	for _, reference := range references {
		if reference.SessionID == "session-alpha" {
			alpha++
			assert.Equal(t, "resp-session-alpha-"+string(rune('a'+reference.Turn-1)), reference.ResponseID)
		} else {
			beta++
			assert.Equal(t, "resp-session-beta-"+string(rune('a'+reference.Turn-1)), reference.ResponseID)
		}
		assert.Equal(t, int(reference.TurnSeq), reference.Turn, "turn and turn sequence must agree")
	}
	assert.Equal(t, 3, alpha)
	assert.Equal(t, 3, beta)

	// Each response resolves to its own session and never the other one.
	for _, reference := range references {
		if reference.SessionID == "session-alpha" {
			assert.NotContains(t, reference.ResponseID, "beta")
		}
	}
	})
}

// TestOrphanChunkGraceKeepsSharedPayload proves the chunk collector never deletes
// a chunk a surviving manifest still references, and that a real orphan is
// collected once the grace window has passed.
func TestOrphanChunkGraceKeepsSharedPayload(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		logs := LOG_DB
		require.NoError(t, MigrateLogRequestDetails())

	ctx := t.Context()
	shared := sha256HexString("shared-chunk")
	orphan := sha256HexString("orphan-chunk")
	now := common.GetTimestamp()
	for _, hash := range []string{shared, orphan} {
		require.NoError(t, requestContentStore(logs, ctx).Create(&LogRequestBlob{
			Hash: hash, Codec: requestBlobCodecRaw, RawBytes: 4, StoredBytes: 8,
			CreatedAt: now, LastSeenAt: now - requestBlobOrphanGrace - 60,
			Payload: LogRequestPayload("AAAA"),
		}).Error)
	}
	require.NoError(t, requestContentStore(logs, ctx).Create(&LogRequestChunkRef{
		Ref: "live-manifest", Hash: shared, Seq: 0,
	}).Error)

	require.NoError(t, CollectOrphanRequestContentBlobs(ctx, now, 10))

	var remaining []string
	require.NoError(t, requestContentStore(logs, ctx).Model(&LogRequestBlob{}).Order("hash").Pluck("hash", &remaining).Error)
	assert.Equal(t, []string{shared}, remaining, "a referenced chunk must survive and the real orphan must be collected")
	})
}

// TestCapacityCountsChunksAndGrace proves capacity includes the deduplicated
// chunk bytes, not only the small manifest splice metadata. Reporting only
// manifests would let the store grow far past its configured ceiling.
func TestCapacityCountsChunksAndGrace(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		logs := LOG_DB
		require.NoError(t, MigrateLogRequestDetails())

	ctx := t.Context()
	now := common.GetTimestamp()
	require.NoError(t, requestContentStore(logs, ctx).Create(&LogRequestBlob{
		Hash: sha256HexString("payload"), Codec: requestBlobCodecZstd, RawBytes: 1000, StoredBytes: 400,
		CreatedAt: now, LastSeenAt: now - requestBlobOrphanGrace - 60, Payload: LogRequestPayload("AAAA"),
	}).Error)
	require.NoError(t, requestContentStore(logs, ctx).Create(&LogRequestManifest{
		Ref: common.GetUUID(), RequestID: common.GetUUID(), UserID: 7, TokenID: 11,
		BodySHA256: sha256HexString("body"), TotalBytes: 1000, StoredBytes: 60,
		Status: common.RequestContentStatusRecorded, CreatedAt: now,
	}).Error)

	usage, err := requestContentPhysicalUsage(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(460), usage, "capacity must charge chunk bytes plus manifest bytes, including a chunk in its grace window")
	})
}
