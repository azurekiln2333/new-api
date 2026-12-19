package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// runRequestSessionDatabaseMatrix shares the raw store's real engine/topology
// matrix. ClickHouse is a log store only; its primary lease store stays SQLite.
func runRequestSessionDatabaseMatrix(t *testing.T, fn func(*testing.T, bool)) {
	t.Helper()
	runRequestLogStorageMatrix(t, func(t *testing.T, logs *gorm.DB, upgrade bool) {
		legacy := Log{UserId: 7, RequestId: common.NewRequestId(), CreatedAt: 1000,
			Type: LogTypeConsume, Other: `{"admin_info":{"legacy":true}}`}
		if upgrade {
			if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
				require.NoError(t, logs.Exec(clickHouseLogCreateTableSQL(0)).Error)
			} else {
				require.NoError(t, logs.AutoMigrate(&Log{}))
			}
			require.NoError(t, logs.Create(&legacy).Error)
		}
		require.NoError(t, migrateLOGDB())
		require.NoError(t, migrateLOGDB(), "startup must remain idempotent")
		if upgrade {
			var retained Log
			require.NoError(t, logs.Where("request_id = ?", legacy.RequestId).Take(&retained).Error)
			assert.Equal(t, legacy.Other, retained.Other)
		}
		fn(t, upgrade)
	})
}

func newLinkedRequestSessionCapture(t *testing.T, body []byte, userID, tokenID int, createdAt int64, sessionKey string) *common.RequestContentSnapshot {
	t.Helper()
	scan, scanErr := common.GetRequestMessageScan(nil, body)
	raw := &common.RequestContentRaw{Ref: common.GetUUID(), RequestID: common.NewRequestId(),
		UserID: userID, TokenID: tokenID, CreatedAt: createdAt, TotalBytes: int64(len(body)),
		SHA256: sha256HexString(string(body)), Container: scan.Container, Kind: uint8(scan.ContainerKind), ExplicitSessionKey: sessionKey}
	for _, segment := range scan.Segments {
		raw.Segments = append(raw.Segments, common.RequestContentSegment{
			Index: segment.Index, Start: segment.Start, End: segment.End, Role: segment.Role,
			RawSHA256: hex.EncodeToString(segment.RawSHA256[:]), CanonSHA256: hex.EncodeToString(segment.CanonSHA256[:]), Canonical: segment.Canonical,
		})
	}
	snapshot := &common.RequestContentSnapshot{Ref: raw.Ref, RequestID: raw.RequestID, UserID: userID, TokenID: tokenID,
		CreatedAt: createdAt, Status: common.RequestContentStatusRecorded, Payload: body, CapturedBytes: len(body), Raw: raw}
	if scanErr != nil {
		snapshot.Status, snapshot.Payload, snapshot.CapturedBytes = common.RequestContentStatusInvalid, nil, 0
		raw.Segments = []common.RequestContentSegment{{Start: 0, End: len(body), RawSHA256: raw.SHA256, CanonSHA256: raw.SHA256}}
	}
	require.NoError(t, WithLogRequestDetail(t.Context(), snapshot, func(logDB *gorm.DB, detailErr error) error {
		if detailErr != nil {
			return detailErr
		}
		linkID, _ := logDB.Statement.Context.Value(requestContentLinkKey{}).(string)
		other := NewLogOther()
		other.SetAdmin("request_content", requestContentLogLink{
			RequestContentMetadata: common.RequestContentMetadata{Ref: raw.Ref, Status: snapshot.Status}, LinkID: linkID,
		})
		return logDB.Create(&Log{UserId: userID, TokenId: tokenID, RequestId: raw.RequestID, CreatedAt: createdAt,
			Type: LogTypeConsume, Other: other.JSONString()}).Error
	}))
	return snapshot
}

func writeRequestSessionTestTurn(t *testing.T, userID, tokenID int) *LogRequestManifest {
	t.Helper()
	body := []byte(`{"messages":[{"role":"user","content":"tenant history"}]}`)
	raw := &common.RequestContentRaw{Ref: common.GetUUID(), RequestID: common.NewRequestId(),
		UserID: userID, TokenID: tokenID, TotalBytes: int64(len(body)), SHA256: sha256HexString(string(body)),
		CreatedAt: 1000, ExplicitSessionKey: "tenant-history"}
	snapshot := &common.RequestContentSnapshot{Ref: raw.Ref, RequestID: raw.RequestID, UserID: userID, TokenID: tokenID,
		CreatedAt: raw.CreatedAt, Status: common.RequestContentStatusRecorded, Payload: body, CapturedBytes: len(body)}
	require.NoError(t, WithLogRequestDetail(t.Context(), snapshot, func(logDB *gorm.DB, detailErr error) error {
		if detailErr != nil {
			return detailErr
		}
		linkID, _ := logDB.Statement.Context.Value(requestContentLinkKey{}).(string)
		other := NewLogOther()
		other.SetAdmin("request_content", requestContentLogLink{
			RequestContentMetadata: common.RequestContentMetadata{Ref: raw.Ref, Status: snapshot.Status}, LinkID: linkID,
		})
		return logDB.Create(&Log{UserId: userID, TokenId: tokenID, RequestId: raw.RequestID, CreatedAt: 1001,
			Type: LogTypeConsume, Other: other.JSONString()}).Error
	}))
	require.NoError(t, storeRequestRaw(t.Context(), raw, bytes.NewReader(body)))
	manifest, err := loadRequestContentManifest(requestContentStore(LOG_DB, t.Context()), raw.Ref)
	require.NoError(t, err)
	return manifest
}

// TestRequestSessionTurnStartsAtOne proves the allocator's first turn is 1. A
// session whose first request was labelled turn 2 would shift every later turn
// and every review range that uses it.
func TestRequestSessionTurnStartsAtOne(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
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
		require.NoError(t, migrateRequestContentBinding())

		base := scopedRequestSessionID(7, 11, "key:conversation")
		assert.NotEqual(t, base, scopedRequestSessionID(8, 11, "key:conversation"), "user must scope the session")
		assert.NotEqual(t, base, scopedRequestSessionID(7, 12, "key:conversation"), "token must scope the session")
		assert.Equal(t, base, scopedRequestSessionID(7, 11, "key:conversation"), "the same scope must be stable")
		for _, tokenID := range []int{0, 11} {
			manifest := writeRequestSessionTestTurn(t, 7, tokenID)
			window, err := ReadRequestSession(t.Context(), manifest.SessionID, SessionReadOptions{UserID: 7, TokenID: tokenID})
			require.NoError(t, err)
			require.Len(t, window.Turns, 1)
			assert.Equal(t, manifest.Ref, window.Turns[0].Ref)
			detail, err := GetRequestTurn(t.Context(), manifest.SessionID, 1, 7, tokenID)
			require.NoError(t, err)
			assert.Equal(t, manifest.Ref, detail.Ref)
			claim := RequestReviewClaim{SessionID: manifest.SessionID, Consumer: "scope@1", UserID: 7, TokenID: tokenID,
				TurnSeq: 1, Turn: 1, MessageIndex: 0, MessageHash: sha256HexString("tenant history")}
			lease, claimed, err := ClaimRequestReview(t.Context(), claim)
			require.NoError(t, err)
			require.True(t, claimed)
			before, err := GetScopedRequestReviewCursor(t.Context(), manifest.SessionID, claim.Consumer, 7, tokenID)
			require.NoError(t, err)
			for _, denied := range []struct{ user, token int }{{0, tokenID}, {-1, tokenID}, {7, -1}, {8, tokenID}, {7, tokenID + 1}} {
				foreign, err := ReadRequestSession(t.Context(), manifest.SessionID, SessionReadOptions{UserID: denied.user, TokenID: denied.token})
				if denied.user <= 0 || denied.token < 0 {
					require.ErrorIs(t, err, gorm.ErrRecordNotFound)
				} else {
					require.NoError(t, err)
					assert.Empty(t, foreign.Turns)
				}
				_, err = GetRequestTurn(t.Context(), manifest.SessionID, 1, denied.user, denied.token)
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
				_, err = GetScopedRequestReviewCursor(t.Context(), manifest.SessionID, claim.Consumer, denied.user, denied.token)
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
				wrong := claim
				wrong.UserID, wrong.TokenID = denied.user, denied.token
				_, claimed, err := ClaimRequestReview(t.Context(), wrong)
				if denied.user <= 0 || denied.token < 0 {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				assert.False(t, claimed)
			}
			after, err := GetScopedRequestReviewCursor(t.Context(), manifest.SessionID, claim.Consumer, 7, tokenID)
			require.NoError(t, err)
			assert.Equal(t, before, after, "denied scopes cannot mutate the cursor")
			require.NoError(t, ReleaseRequestReview(t.Context(), lease))
		}

		for _, tc := range []struct {
			name     string
			tokenID  int
			recovery bool
			previous bool
			invalid  bool
		}{
			{name: "tokenless rejection", tokenID: 0},
			{name: "tokenless recovery after success", tokenID: 0, recovery: true, previous: true},
			{name: "token rejection after success", tokenID: 11, previous: true},
			{name: "token recovery", tokenID: 11, recovery: true},
			{name: "invalid tokenless rejection", tokenID: 0, invalid: true},
			{name: "invalid token recovery", tokenID: 11, recovery: true, invalid: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				body := []byte(`{"messages":[{"role":"user","content":"private dropped request text"}]}`)
				if tc.invalid {
					body = body[:len(body)-2]
				}
				sessionKey := "dropped-" + tc.name
				expectedSeq := int64(1)
				if tc.previous {
					previous := newLinkedRequestSessionCapture(t, body, 7, tc.tokenID, 1000, sessionKey)
					require.NoError(t, storeRequestRaw(t.Context(), previous.Raw, bytes.NewReader(body)))
					expectedSeq++
				}
				snapshot := newLinkedRequestSessionCapture(t, body, 7, tc.tokenID, 1001, sessionKey)
				var before LogRequestDetail
				require.NoError(t, requestContentStore(LOG_DB, t.Context()).Where("ref = ?", snapshot.Ref).Take(&before).Error)
				require.Empty(t, before.SessionID, "the real link path has not resolved a session yet")
				var pending LogRequestRawPending
				require.NoError(t, DB.Where("ref = ?", snapshot.Ref).Take(&pending).Error)
				assert.Equal(t, snapshot.RequestID, pending.RequestID)
				assert.Equal(t, tc.tokenID, pending.TokenID)
				if tc.recovery {
					require.NoError(t, DB.Model(&LogRequestRawPending{}).Where("ref = ?", snapshot.Ref).Update("available_at", 0).Error)
					require.NoError(t, RecoverPendingRequestRaw(t.Context(), 10))
				} else {
					require.NoError(t, markRequestRawDropped(t.Context(), snapshot.Raw))
				}
				manifest, err := loadRequestContentManifest(requestContentStore(LOG_DB, t.Context()), snapshot.Ref)
				require.NoError(t, err)
				require.NotEmpty(t, manifest.SessionID)
				scope, found, err := GetRequestSessionScope(t.Context(), manifest.SessionID)
				require.NoError(t, err)
				assert.True(t, found, "even a session containing only a dropped turn remains visible")
				assert.Equal(t, RequestSessionScope{SessionID: manifest.SessionID, UserID: 7, TokenID: tc.tokenID}, scope)
				window, err := ReadRequestSession(t.Context(), manifest.SessionID, SessionReadOptions{
					UserID: 7, TokenID: tc.tokenID, Direction: "forward", AfterTurnSeq: expectedSeq - 1,
				})
				require.NoError(t, err)
				require.Len(t, window.Turns, 1)
				turn := window.Turns[0]
				assert.Equal(t, snapshot.Ref, turn.Ref)
				assert.Equal(t, snapshot.RequestID, turn.RequestID)
				assert.Equal(t, expectedSeq, turn.TurnSeq)
				assert.Equal(t, int(expectedSeq), turn.Turn)
				assert.Equal(t, "dropped", turn.Status)
				assert.Equal(t, snapshot.Raw.TotalBytes, turn.TotalBytes)
				assert.Equal(t, snapshot.Raw.SHA256, turn.BodySHA256)
				assert.Empty(t, turn.Messages)
				encoded, err := common.Marshal(window)
				require.NoError(t, err)
				assert.NotContains(t, string(encoded), "private dropped request text")
				reader, _, _, err := OpenLogRequestRaw(t.Context(), snapshot.Ref)
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "a dropped capture has no raw response")
				if reader != nil {
					require.NoError(t, reader.Close())
				}
				legacy, err := GetLogRequestDetail(t.Context(), snapshot.Ref)
				if tc.invalid {
					assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "the legacy invalid projection remains unreadable")
				} else {
					require.NoError(t, err, "losing raw capture does not erase the already-recorded legacy projection")
					assert.Equal(t, before.Status, legacy.Status)
					assert.Equal(t, before.CapturedBytes, legacy.CapturedBytes)
					assert.Equal(t, before.Truncated, legacy.Truncated)
					assert.JSONEq(t, string(body), string(legacy.Payload))
				}
				for _, foreign := range []SessionReadOptions{{UserID: 8, TokenID: tc.tokenID}, {UserID: 7, TokenID: tc.tokenID + 1}} {
					denied, err := ReadRequestSession(t.Context(), manifest.SessionID, foreign)
					require.NoError(t, err)
					assert.Empty(t, denied.Turns)
					_, err = GetRequestSessionTurn(t.Context(), manifest.SessionID, int(expectedSeq), foreign.UserID, foreign.TokenID)
					assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
				}
				require.NoError(t, markRequestRawDropped(t.Context(), snapshot.Raw), "repeated recovery preserves the allocated sequence")
				var remaining int64
				require.NoError(t, DB.Model(&LogRequestRawPending{}).Where("ref = ?", snapshot.Ref).Count(&remaining).Error)
				assert.Zero(t, remaining)
				require.NoError(t, requestContentStore(LOG_DB, t.Context()).Model(&LogRequestManifest{}).Where("ref = ?", snapshot.Ref).Count(&remaining).Error)
				assert.EqualValues(t, 1, remaining)
			})
		}
	})
}

func TestRequestContentCaptureLimitDoesNotPersistOverCapRaw(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		t.Setenv("REQUEST_CONTENT_LOG_MAX_BYTES", "256")
		gin.SetMode(gin.TestMode)
		body := []byte(`{"messages":[{"role":"user","content":"` + strings.Repeat("x", 4096) + `"}]}`)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 7)
		c.Set("token_id", 11)
		require.True(t, common.BeginRequestContentCapture(c))
		t.Cleanup(func() { common.CleanupBodyStorage(c) })
		_, err := common.GetRequestBody(c)
		require.NoError(t, err)
		snapshot := common.RequestContent(c)
		require.NotNil(t, snapshot)
		require.Equal(t, common.RequestContentStatusTruncated, snapshot.Status)
		require.True(t, snapshot.Truncated)
		require.LessOrEqual(t, len(snapshot.Payload), 256)
		require.Nil(t, snapshot.Raw)

		other := NewLogOther()
		other.SetAdmin("request_content", requestContentLogLink{RequestContentMetadata: common.RequestContentMetadata{
			Ref: snapshot.Ref, Status: snapshot.Status, CapturedBytes: snapshot.CapturedBytes, Truncated: snapshot.Truncated,
		}})
		require.NoError(t, WithLogRequestDetail(t.Context(), snapshot, func(logDB *gorm.DB, detailErr error) error {
			if detailErr != nil {
				return detailErr
			}
			return logDB.Create(&Log{UserId: snapshot.UserID, TokenId: snapshot.TokenID, RequestId: snapshot.RequestID,
				CreatedAt: snapshot.CreatedAt + 1, Type: LogTypeConsume, Other: other.JSONString()}).Error
		}))

		detail, err := GetLogRequestDetail(t.Context(), snapshot.Ref)
		require.NoError(t, err)
		assert.Equal(t, common.RequestContentStatusTruncated, detail.Status)
		assert.True(t, detail.Truncated)
		assert.JSONEq(t, string(snapshot.Payload), string(detail.Payload))
		_, _, _, err = OpenLogRequestRaw(t.Context(), snapshot.Ref)
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "the body above the configured cap has no complete raw endpoint")
		var count int64
		require.NoError(t, requestContentStore(LOG_DB, t.Context()).Model(&LogRequestManifest{}).Where("ref = ?", snapshot.Ref).Count(&count).Error)
		assert.Zero(t, count, "the raw writer must not convert an over-cap legacy projection into a full-body manifest")
		require.NoError(t, DB.Model(&LogRequestRawPending{}).Where("ref = ?", snapshot.Ref).Count(&count).Error)
		assert.Zero(t, count)
	})
}

func TestRequestSessionRetryReusesAllocatedTurn(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		require.NoError(t, migrateRequestContentBinding())
		t.Run("bounded_raw_writes", testRequestRawWriteBatches)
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

		// A readable malformed JSON request has no legacy JSON-object projection,
		// but its protected raw link must reconstruct every original byte.
		body := []byte(" {\"messages\":[{\"role\":\"user\",\"content\":\"unfinished\"}  ")
		invalid := &common.RequestContentRaw{Ref: common.GetUUID(), RequestID: common.NewRequestId(), UserID: 7, TokenID: 0,
			CreatedAt: 1000, TotalBytes: int64(len(body)), SHA256: sha256HexString(string(body)), ExplicitSessionKey: "invalid-raw-only"}
		invalid.Segments = []common.RequestContentSegment{{Start: 0, End: len(body), RawSHA256: invalid.SHA256, CanonSHA256: invalid.SHA256}}
		snapshot := &common.RequestContentSnapshot{Ref: invalid.Ref, RequestID: invalid.RequestID, UserID: invalid.UserID, TokenID: invalid.TokenID,
			CreatedAt: invalid.CreatedAt, Status: common.RequestContentStatusInvalid, Raw: invalid}
		require.NoError(t, WithLogRequestDetail(t.Context(), snapshot, func(logDB *gorm.DB, detailErr error) error {
			if detailErr != nil {
				return detailErr
			}
			linkID, _ := logDB.Statement.Context.Value(requestContentLinkKey{}).(string)
			other := NewLogOther()
			other.SetAdmin("request_content", requestContentLogLink{
				RequestContentMetadata: common.RequestContentMetadata{Ref: invalid.Ref, Status: snapshot.Status}, LinkID: linkID,
			})
			return logDB.Create(&Log{UserId: invalid.UserID, TokenId: invalid.TokenID, RequestId: invalid.RequestID,
				CreatedAt: 1001, Type: LogTypeError, Other: other.JSONString()}).Error
		}))
		require.NoError(t, storeRequestRaw(t.Context(), invalid, bytes.NewReader(body)))
		var reconstructed bytes.Buffer
		written, digest, err := WriteLogRequestRaw(t.Context(), invalid.Ref, &reconstructed)
		require.NoError(t, err)
		assert.Equal(t, int64(len(body)), written)
		assert.Equal(t, invalid.SHA256, digest)
		assert.Equal(t, body, reconstructed.Bytes())
		detail, err := getAuthorizedRequestContentRun(t.Context(), invalid.Ref)
		require.NoError(t, err)
		assert.Equal(t, common.RequestContentStatusInvalid, detail.Status)
		assert.Equal(t, 2, detail.StorageVersion)
		assert.Empty(t, detail.Payload)
		_, err = GetLogRequestDetail(t.Context(), invalid.Ref)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound, "raw capture must not turn malformed JSON into a legacy object")
		var refs []LogRequestChunkRef
		require.NoError(t, requestContentStore(LOG_DB, t.Context()).Where("ref = ?", invalid.Ref).Order("seq").Find(&refs).Error)
		require.Len(t, refs, 1)
		assert.Zero(t, refs[0].Seq, "chunk zero must stay zero instead of using an auto increment")
		assert.Equal(t, invalid.SHA256, refs[0].Hash)
	})
}

// requestRawWriteBudget observes actual chunk-store statements, not their SQL
// spelling. Exact reconstruction assertions accompany every successful write.
type requestRawWriteBudget struct {
	reads, inserts, touches, refInserts int
	insertRows, maxRows, maxRefs        int
	maxHashes, maxPayload               int
	detailPayload                       int
}

func observeRequestRawWriteBudget(t *testing.T) *requestRawWriteBudget {
	t.Helper()
	budget := &requestRawWriteBudget{}
	callback := "test:request_raw_write_budget"
	require.NoError(t, LOG_DB.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Schema == nil {
			return
		}
		if detail, ok := tx.Statement.Dest.(*LogRequestDetail); ok {
			budget.detailPayload += len(detail.Payload)
		}
		if tx.Statement.Schema.Name != "LogRequestBlob" {
			return
		}
		budget.reads++
		hashes := 0
		for _, value := range tx.Statement.Vars {
			if value, ok := value.(string); ok && len(value) == 64 {
				hashes++
			}
		}
		budget.maxHashes = max(budget.maxHashes, hashes)
	}))
	require.NoError(t, LOG_DB.Callback().Create().After("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Schema == nil {
			return
		}
		rows := 1
		value := tx.Statement.ReflectValue
		if value.Kind() == reflect.Slice || value.Kind() == reflect.Array {
			rows = value.Len()
		}
		switch tx.Statement.Schema.Name {
		case "LogRequestBlob":
			budget.inserts++
			budget.insertRows += rows
			budget.maxRows = max(budget.maxRows, rows)
			payload := 0
			field := tx.Statement.Schema.LookUpField("Payload")
			for i := range rows {
				row := value
				if value.Kind() == reflect.Slice || value.Kind() == reflect.Array {
					row = value.Index(i)
				}
				stored, _ := field.ValueOf(tx.Statement.Context, row)
				payload += len(stored.(LogRequestPayload))
			}
			budget.maxPayload = max(budget.maxPayload, payload)
		case "LogRequestChunkRef":
			budget.refInserts++
			budget.maxRefs = max(budget.maxRefs, rows)
		}
	}))
	require.NoError(t, LOG_DB.Callback().Update().After("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "LogRequestBlob" {
			budget.touches++
		}
	}))
	require.NoError(t, LOG_DB.Callback().Raw().After("gorm:raw").Register(callback, func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "log_request_blobs UPDATE last_seen_at") {
			budget.touches++
		}
	}))
	t.Cleanup(func() {
		assert.NoError(t, LOG_DB.Callback().Query().Remove(callback))
		assert.NoError(t, LOG_DB.Callback().Create().Remove(callback))
		assert.NoError(t, LOG_DB.Callback().Update().Remove(callback))
		assert.NoError(t, LOG_DB.Callback().Raw().Remove(callback))
	})
	return budget
}

type requestRawBoundedReader struct {
	*bytes.Reader
	maxRead int
	reads   int
}

func (r *requestRawBoundedReader) Read(p []byte) (int, error) {
	r.maxRead = max(r.maxRead, len(p))
	r.reads++
	return r.Reader.Read(p)
}

// testRequestRawWriteBatches runs inside the existing CI-selected real-store
// suite, including independent logs, released upgrades and minimum MySQL.
func testRequestRawWriteBatches(t *testing.T) {
	store := requestContentStore(LOG_DB, t.Context())
	budget := observeRequestRawWriteBudget(t)
	messages := make([]string, 0, 132)
	for i := range 130 {
		messages = append(messages, fmt.Sprintf(`{ "role":"user", "content":"write-message-%03d with \\u0021" }`, i))
	}
	messages = append(messages, messages[0], messages[0])
	body := []byte(`{ "extra":true, "messages":[` + strings.Join(messages, ", ") + `],"tail":0 }`)
	var firstSession string
	for turn, tc := range []struct {
		name      string
		body      []byte
		newChunks int
	}{
		{"cold", body, 130},
		{"hot", body, 0},
		{"mixed", bytes.Replace(body, []byte("write-message-129"), []byte("write-message-new"), 1), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := newLinkedRequestSessionCapture(t, tc.body, 7, 11, 1000+int64(turn), "write-batches")
			*budget = requestRawWriteBudget{}
			reader := &requestRawBoundedReader{Reader: bytes.NewReader(tc.body)}
			require.NoError(t, storeRequestRaw(t.Context(), snapshot.Raw, reader))
			if tc.name == "hot" {
				assert.LessOrEqual(t, reader.reads, (len(tc.body)+(64<<10)-1)/(64<<10)+1,
					"known message spans share bounded owned-source reads instead of one read per item")
			}
			assert.Zero(t, budget.detailPayload, "raw publication reads detail identity/status without loading the pending legacy body again")
			assert.LessOrEqual(t, budget.reads, 2, "130 distinct hashes need at most two metadata probes")
			assert.LessOrEqual(t, budget.maxHashes, 128)
			assert.Equal(t, tc.newChunks, budget.insertRows, "hits and repeated hashes never insert another chunk")
			assert.LessOrEqual(t, budget.inserts, (tc.newChunks+127)/128)
			assert.Zero(t, budget.touches, "fresh hits need no timestamp writes")
			assert.Equal(t, 2, budget.refInserts)
			assert.LessOrEqual(t, budget.maxRows, 128)
			assert.LessOrEqual(t, budget.maxRefs, 128)
			var output bytes.Buffer
			written, digest, err := WriteLogRequestRaw(t.Context(), snapshot.Ref, &output)
			require.NoError(t, err)
			assert.Equal(t, tc.body, output.Bytes())
			assert.EqualValues(t, len(tc.body), written)
			assert.Equal(t, snapshot.Raw.SHA256, digest)
			manifest, err := loadRequestContentManifest(store, snapshot.Ref)
			require.NoError(t, err)
			assert.EqualValues(t, turn+1, manifest.TurnSeq)
			if firstSession == "" {
				firstSession = manifest.SessionID
			}
			assert.Equal(t, firstSession, manifest.SessionID)
			var refs []LogRequestChunkRef
			require.NoError(t, store.Where("ref = ?", snapshot.Ref).Order("seq").Find(&refs).Error)
			require.Len(t, refs, len(snapshot.Raw.Segments))
			for i, ref := range refs {
				assert.Equal(t, i, ref.Seq)
				assert.Equal(t, snapshot.Raw.Segments[i].RawSHA256, ref.Hash)
			}
			var physical int64
			require.NoError(t, store.Model(&LogRequestBlob{}).Count(&physical).Error)
			assert.EqualValues(t, 130+max(0, turn-1), physical)
		})
	}

	t.Run("payload_budget_and_verified_hits", func(t *testing.T) {
		largeMessages := make([]string, 5)
		for i := range largeMessages {
			var text strings.Builder
			for block := range 4096 {
				sum := sha256.Sum256([]byte(fmt.Sprintf("payload-batch-%d-%d", i, block)))
				encoded := hex.EncodeToString(sum[:])
				// Adjacent repeats guarantee compression; distinct blocks keep
				// the five encoded chunks larger than one payload batch.
				text.WriteString(encoded)
				text.WriteString(encoded)
			}
			largeMessages[i] = fmt.Sprintf(`{"role":"user","content":%q}`, text.String())
		}
		largeMessages = append(largeMessages, largeMessages[0])
		body := []byte(`{"messages":[` + strings.Join(largeMessages, ",") + `]}`)
		first := newLinkedRequestSessionCapture(t, body, 7, 11, 1100, "payload-budget")
		*budget = requestRawWriteBudget{}
		require.NoError(t, storeRequestRaw(t.Context(), first.Raw, bytes.NewReader(body)))
		assert.Equal(t, 5, budget.insertRows)
		assert.Greater(t, budget.inserts, 1, "encoded payload bytes, not only row count, bound an insert")
		assert.LessOrEqual(t, budget.maxPayload, 512<<10)
		var blob LogRequestBlob
		require.NoError(t, store.Where("hash = ?", first.Raw.Segments[0].RawSHA256).Take(&blob).Error)
		assert.Equal(t, requestBlobCodecZstd, blob.Codec)
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			// Physical duplicates are legal before ReplacingMergeTree compacts.
			duplicate := blob
			duplicate.LastSeenAt = common.GetTimestamp() - requestBlobOrphanGrace - 1
			// Separate partitions keep both physical rows present regardless of
			// background merges, without changing the fixture's table settings.
			duplicate.CreatedAt += 32 * 86400
			require.NoError(t, store.Create(&duplicate).Error)
		}
		second := newLinkedRequestSessionCapture(t, body, 7, 11, 1101, "payload-budget")
		reader := &requestRawBoundedReader{Reader: bytes.NewReader(body)}
		token, err := acquireRequestBlobGate(t.Context(), false)
		require.NoError(t, err)
		manifest, chunks, hashes, _, buildErr := buildRequestContentManifest(t.Context(), second.Raw, reader)
		releaseRequestBlobGate(token, false)
		require.NoError(t, buildErr)
		assert.Equal(t, second.Raw.SHA256, manifest.BodySHA256)
		assert.Len(t, hashes, 6, "ordered repeats are retained")
		assert.Len(t, chunks, 5, "builder output contains each physical hash only once")
		for _, chunk := range chunks {
			assert.Empty(t, chunk.Payload, "a known chunk does not need re-encoding")
		}
		assert.LessOrEqual(t, reader.maxRead, 64<<10, "hits verify through bounded scratch, never a full-chunk allocation")
		assert.LessOrEqual(t, reader.reads, (len(body)+(64<<10)-1)/(64<<10)+1,
			"large known chunks read their owned source once per bounded window")
		assert.Zero(t, reader.Len(), "all source bytes, including repeated hits, are verified")
		*budget = requestRawWriteBudget{}
		require.NoError(t, storeRequestRaw(t.Context(), second.Raw, bytes.NewReader(body)))
		assert.Zero(t, budget.inserts)
		expectedTouches := 0
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			expectedTouches = 1
		}
		assert.Equal(t, expectedTouches, budget.touches, "an old physical duplicate must refresh even when another row is hot")
		var output bytes.Buffer
		_, digest, err := WriteLogRequestRaw(t.Context(), second.Ref, &output)
		require.NoError(t, err)
		assert.Equal(t, body, output.Bytes())
		assert.Equal(t, second.Raw.SHA256, digest)
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			var rows []LogRequestBlob
			require.NoError(t, store.Where("hash = ?", blob.Hash).Find(&rows).Error)
			require.Len(t, rows, 2, "both partitions retain a physical duplicate")
			for _, row := range rows {
				assert.Greater(t, row.LastSeenAt, common.GetTimestamp()-600)
			}
			for _, snapshot := range []*common.RequestContentSnapshot{first, second} {
				require.NoError(t, deleteRequestContentDetail(store, snapshot.Ref))
			}
			require.NoError(t, CollectOrphanRequestContentBlobs(t.Context(), common.GetTimestamp(), 10))
			var retained int64
			require.NoError(t, store.Model(&LogRequestBlob{}).Where("hash = ?", blob.Hash).Count(&retained).Error)
			assert.EqualValues(t, 2, retained, "deleting the last refs does not bypass the recent-hit orphan grace")
		}
	})

	t.Run("whole_body_and_source_mutation", func(t *testing.T) {
		body := []byte(`{"padding":"` + strings.Repeat("p", (256<<10)+1) + `","messages":[{"role":"user","content":"whole-body-message"}]}`)
		first := newLinkedRequestSessionCapture(t, body, 7, 11, 1200, "whole-body")
		require.NoError(t, storeRequestRaw(t.Context(), first.Raw, bytes.NewReader(body)))
		second := newLinkedRequestSessionCapture(t, body, 7, 11, 1201, "whole-body")
		reader := &requestRawBoundedReader{Reader: bytes.NewReader(body)}
		*budget = requestRawWriteBudget{}
		require.NoError(t, storeRequestRaw(t.Context(), second.Raw, reader))
		assert.Zero(t, budget.inserts)
		assert.Zero(t, budget.touches)
		assert.LessOrEqual(t, reader.maxRead, 64<<10)
		var output bytes.Buffer
		_, digest, err := WriteLogRequestRaw(t.Context(), second.Ref, &output)
		require.NoError(t, err)
		assert.Equal(t, body, output.Bytes())
		assert.Equal(t, second.Raw.SHA256, digest)
		for _, tc := range []struct {
			name   string
			mutate func(*common.RequestContentRaw, []byte) []byte
		}{
			{"empty_segment_hash", func(raw *common.RequestContentRaw, data []byte) []byte {
				raw.Segments[0].RawSHA256 = ""
				return data
			}},
			{"segment_hash_even_in_fallback", func(raw *common.RequestContentRaw, data []byte) []byte {
				raw.Segments[0].RawSHA256 = sha256HexString("not-this-segment")
				return data
			}},
			{"changed_hit", func(raw *common.RequestContentRaw, data []byte) []byte {
				data[raw.Segments[0].Start+2] ^= 1
				return data
			}},
			{"changed_literal", func(_ *common.RequestContentRaw, data []byte) []byte { data[20] ^= 1; return data }},
			{"truncated", func(_ *common.RequestContentRaw, data []byte) []byte { return data[:len(data)-1] }},
			{"extra_bytes", func(_ *common.RequestContentRaw, data []byte) []byte { return append(data, 'x') }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				snapshot := newLinkedRequestSessionCapture(t, body, 7, 11, 1202, "whole-body")
				input := tc.mutate(snapshot.Raw, bytes.Clone(body))
				require.ErrorIs(t, storeRequestRaw(t.Context(), snapshot.Raw, bytes.NewReader(input)), errRequestContentStorage)
				var count int64
				require.NoError(t, store.Model(&LogRequestManifest{}).Where("ref = ?", snapshot.Ref).Count(&count).Error)
				assert.Zero(t, count, "a changed source cannot publish a manifest even on a known hit")
			})
		}
	})

	t.Run("large_interstitial_preserves_inferred_message_prefix", func(t *testing.T) {
		bodyA := []byte(`{"messages":[{"role":"user","content":"prefix-u1"},{"role":"assistant","content":"prefix-a1"}]}`)
		bodyB := []byte(`{"messages":[{"role":"user","content":"prefix-u1"},{"role":"assistant","content":"prefix-a1"},{"role":"user","content":"prefix-u2"}]}`)
		bodyC := []byte(strings.TrimSuffix(string(bodyB), "}") + `,"padding":"` + strings.Repeat("p", (256<<10)+1) + `"}`)
		bodyD := []byte(strings.TrimSuffix(string(bodyB), `]}`) + `,{"role":"user","content":"prefix-u3"}],"padding":"` + strings.Repeat("p", (256<<10)+1) + `"}`)
		bodies := [][]byte{bodyA, bodyB, bodyC, bodyD}
		manifests := make([]*LogRequestManifest, len(bodies))
		captures := make([]*common.RequestContentSnapshot, len(bodies))
		for index, body := range bodies {
			captures[index] = newLinkedRequestSessionCapture(t, body, 7, 11, 1250+int64(index), "")
			require.NoError(t, storeRequestRaw(t.Context(), captures[index].Raw, bytes.NewReader(body)))
			manifests[index], _ = loadRequestContentManifest(requestContentStore(LOG_DB, t.Context()), captures[index].Ref)
			require.NotNil(t, manifests[index])
			assert.Equal(t, int64(index+1), manifests[index].TurnSeq)
		}
		assert.Equal(t, manifests[0].SessionID, manifests[1].SessionID)
		assert.Equal(t, manifests[1].SessionID, manifests[2].SessionID,
			"large top-level literal bytes must not replace the request's ordered message hashes for session inference")
		for index := 2; index < len(manifests); index++ {
			assert.Equal(t, manifests[index-1].SessionID, manifests[index].SessionID,
				"subsequent large-literal turns must infer from messages, not interstitial chunk refs")
			assert.EqualValues(t, index+1, manifests[index].TurnSeq)
			var refs []LogRequestChunkRef
			require.NoError(t, requestContentStore(LOG_DB, t.Context()).Where("ref = ?", captures[index].Ref).Order("seq").Find(&refs).Error)
			refHashes := make([]string, 0, len(refs))
			for _, ref := range refs {
				refHashes = append(refHashes, ref.Hash)
			}
			for _, segment := range captures[index].Raw.Segments {
				assert.Contains(t, refHashes, segment.RawSHA256, "raw manifests must keep message chunks addressable for reuse")
			}

			var reconstructed bytes.Buffer
			written, digest, err := WriteLogRequestRaw(t.Context(), manifests[index].Ref, &reconstructed)
			require.NoError(t, err)
			assert.Equal(t, bodies[index], reconstructed.Bytes(), "chunked literal storage must remain byte-exact")
			assert.Equal(t, int64(len(bodies[index])), written)
			assert.Equal(t, manifests[index].BodySHA256, digest)

			window, err := ReadRequestSession(t.Context(), manifests[index].SessionID, SessionReadOptions{
				UserID: 7, TokenID: 11, Direction: "forward", AfterTurnSeq: int64(index), BeforeTurnSeq: int64(index + 2),
			})
			require.NoError(t, err)
			require.Len(t, window.Turns, 1)
			require.Len(t, window.Turns[0].Messages, index+1)
			for messageIndex, message := range window.Turns[0].Messages {
				assert.Equal(t, messageIndex < len(captures[index-1].Raw.Segments), message.Reused,
					"only messages from an earlier turn are marked reused")
			}
		}
	})

	t.Run("lazy_touch", func(t *testing.T) {
		body := []byte(`{"messages":[{"role":"user","content":"aged-shared-chunk"}]}`)
		first := newLinkedRequestSessionCapture(t, body, 7, 11, 1300, "lazy-touch")
		require.NoError(t, storeRequestRaw(t.Context(), first.Raw, bytes.NewReader(body)))
		hash := first.Raw.Segments[0].RawSHA256
		old := common.GetTimestamp() - 601
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			require.NoError(t, store.Exec("ALTER TABLE log_request_blobs UPDATE last_seen_at = ? WHERE hash = ? SETTINGS mutations_sync = 1", old, hash).Error)
		} else {
			require.NoError(t, store.Model(&LogRequestBlob{}).Where("hash = ?", hash).Update("last_seen_at", old).Error)
		}
		second := newLinkedRequestSessionCapture(t, body, 7, 11, 1301, "lazy-touch")
		*budget = requestRawWriteBudget{}
		require.NoError(t, storeRequestRaw(t.Context(), second.Raw, bytes.NewReader(body)))
		assert.Zero(t, budget.inserts)
		assert.Equal(t, 1, budget.touches)
		var refreshed LogRequestBlob
		require.NoError(t, store.Where("hash = ?", hash).Take(&refreshed).Error)
		assert.Greater(t, refreshed.LastSeenAt, old)
	})

	t.Run("lookup_and_publication_failures", func(t *testing.T) {
		for _, failure := range []string{"lookup", "blob", "refs", "manifest", "detail", "touch"} {
			t.Run(failure, func(t *testing.T) {
				body := []byte(fmt.Sprintf(`{"messages":[{"role":"user","content":"failure-%s"}]}`, failure))
				if failure == "touch" {
					first := newLinkedRequestSessionCapture(t, body, 7, 11, 1400, "failure-touch")
					require.NoError(t, storeRequestRaw(t.Context(), first.Raw, bytes.NewReader(body)))
					hash := first.Raw.Segments[0].RawSHA256
					old := common.GetTimestamp() - 601
					if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
						require.NoError(t, store.Exec("ALTER TABLE log_request_blobs UPDATE last_seen_at = ? WHERE hash = ? SETTINGS mutations_sync = 1", old, hash).Error)
					} else {
						require.NoError(t, store.Model(&LogRequestBlob{}).Where("hash = ?", hash).Update("last_seen_at", old).Error)
					}
				}
				snapshot := newLinkedRequestSessionCapture(t, body, 7, 11, 1401, "failure-"+failure)
				callback := "test:request_raw_write_failure"
				injected := errors.New("injected raw storage failure")
				hits := 0
				check := func(tx *gorm.DB) {
					name := ""
					if tx.Statement.Schema != nil {
						name = tx.Statement.Schema.Name
					}
					if failure == "lookup" && name == "LogRequestBlob" || failure == "blob" && name == "LogRequestBlob" ||
						failure == "refs" && name == "LogRequestChunkRef" || failure == "manifest" && name == "LogRequestManifest" ||
						failure == "detail" && name == "LogRequestDetail" || failure == "touch" && name == "LogRequestBlob" ||
						failure == "detail" && strings.Contains(tx.Statement.SQL.String(), "log_request_details UPDATE") ||
						failure == "touch" && strings.Contains(tx.Statement.SQL.String(), "log_request_blobs UPDATE") {
						hits++
						tx.AddError(injected)
					}
				}
				switch failure {
				case "lookup":
					require.NoError(t, LOG_DB.Callback().Query().Before("gorm:query").Register(callback, check))
				case "blob", "refs", "manifest":
					require.NoError(t, LOG_DB.Callback().Create().Before("gorm:create").Register(callback, check))
				default:
					require.NoError(t, LOG_DB.Callback().Update().Before("gorm:update").Register(callback, check))
					require.NoError(t, LOG_DB.Callback().Raw().Before("gorm:raw").Register(callback, check))
				}
				err := storeRequestRaw(t.Context(), snapshot.Raw, bytes.NewReader(body))
				require.NoError(t, LOG_DB.Callback().Query().Remove(callback))
				require.NoError(t, LOG_DB.Callback().Create().Remove(callback))
				require.NoError(t, LOG_DB.Callback().Update().Remove(callback))
				require.NoError(t, LOG_DB.Callback().Raw().Remove(callback))
				require.Error(t, err)
				assert.Greater(t, hits, 0, "the intended storage failure was exercised")
				var pending int64
				require.NoError(t, DB.Model(&LogRequestRawPending{}).Where("ref = ?", snapshot.Ref).Count(&pending).Error)
				assert.EqualValues(t, 1, pending, "unknown/failed publication retains its durable pending marker")
				var detail LogRequestDetail
				require.NoError(t, store.Where("ref = ?", snapshot.Ref).Take(&detail).Error)
				assert.Equal(t, 3, detail.StorageVersion)
				if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
					var count int64
					require.NoError(t, store.Model(&LogRequestManifest{}).Where("ref = ?", snapshot.Ref).Count(&count).Error)
					assert.Zero(t, count)
					require.NoError(t, store.Model(&LogRequestChunkRef{}).Where("ref = ?", snapshot.Ref).Count(&count).Error)
					assert.Zero(t, count, "refs and manifest roll back with failed publication")
				}
				var writers int64
				require.NoError(t, DB.Model(&LogRequestBlobWriter{}).Count(&writers).Error)
				assert.Zero(t, writers, "failure releases writer exclusion")
				legacy, err := GetLogRequestDetail(t.Context(), snapshot.Ref)
				if failure != "detail" || !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
					require.NoError(t, err)
					assert.NotEmpty(t, legacy.Payload, "the committed legacy projection remains readable")
				}
			})
		}
	})
}

func TestRequestReviewFenceBindsOperationTenantAndTarget(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		require.NoError(t, migrateRequestContentBinding())
		claim := RequestReviewClaim{SessionID: "review-session", Consumer: "plugin@1", UserID: 7, TokenID: 11,
			TurnSeq: 3, Turn: 3, MessageIndex: 2, MessageHash: sha256HexString("message"), FromTurnSeq: 0}
		require.NoError(t, DB.Create(&LogRequestSession{SessionID: claim.SessionID, UserID: claim.UserID, TokenID: claim.TokenID, TurnSeq: 4}).Error)
		lease, claimed, err := ClaimRequestReview(t.Context(), claim)
		require.NoError(t, err)
		require.True(t, claimed)
		assert.True(t, lease.ExpiresAt > 0)
		position := RequestReviewPosition{TurnSeq: claim.TurnSeq, Turn: claim.Turn, MessageIndex: claim.MessageIndex, MessageHash: claim.MessageHash}
		cursor, err := GetScopedRequestReviewCursor(t.Context(), claim.SessionID, claim.Consumer, claim.UserID, claim.TokenID)
		require.NoError(t, err)
		assert.Zero(t, cursor.TurnSeq, "a claim must not commit its target")
		_, competing, err := ClaimRequestReview(t.Context(), claim)
		require.NoError(t, err)
		assert.False(t, competing, "only one live owner can claim a review range")

		// A genuine claim token cannot authorize a caller-mutated target, even when
		// both the fence and the requested next position are changed together.
		for _, mutate := range []func(*RequestReviewFence){
			func(f *RequestReviewFence) { f.TurnSeq++ },
			func(f *RequestReviewFence) { f.Turn++ },
			func(f *RequestReviewFence) { f.MessageIndex++ },
			func(f *RequestReviewFence) { f.MessageHash = sha256HexString("unreviewed") },
			func(f *RequestReviewFence) { f.TokenID++ },
			func(f *RequestReviewFence) { f.Token = common.GetUUID() },
			func(f *RequestReviewFence) { f.SessionID = "foreign-session" },
			func(f *RequestReviewFence) { f.Consumer = "other-plugin@1" },
		} {
			wrong := lease.Fence()
			mutate(&wrong)
			err := DB.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
				advanced, err := AdvanceRequestReviewTx(tx, wrong, RequestReviewPosition{TurnSeq: wrong.TurnSeq,
					Turn: wrong.Turn, MessageIndex: wrong.MessageIndex, MessageHash: wrong.MessageHash})
				require.NoError(t, err)
				assert.False(t, advanced, "persisted grant must reject mutated target or identity: %+v", wrong)
				return nil
			})
			require.NoError(t, err)
		}
		unchanged, err := GetScopedRequestReviewCursor(t.Context(), claim.SessionID, claim.Consumer, claim.UserID, claim.TokenID)
		require.NoError(t, err)
		assert.Equal(t, cursor, unchanged)

		// The fixture permits one primary connection. Tx primitives must use it,
		// and an application result plus cursor advance must roll back together.
		rollback := errors.New("rollback review result")
		markerID := "review-result-rollback"
		err = DB.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
			advanced, err := AdvanceRequestReviewTx(tx, lease.Fence(), position)
			require.NoError(t, err)
			require.True(t, advanced)
			require.NoError(t, tx.Create(&LogRequestSession{SessionID: markerID, UserID: 7, TokenID: 11}).Error)
			return rollback
		})
		require.ErrorIs(t, err, rollback)
		var markers int64
		require.NoError(t, DB.Model(&LogRequestSession{}).Where("session_id = ?", markerID).Count(&markers).Error)
		assert.Zero(t, markers)
		unchanged, err = GetScopedRequestReviewCursor(t.Context(), claim.SessionID, claim.Consumer, claim.UserID, claim.TokenID)
		require.NoError(t, err)
		assert.Equal(t, cursor, unchanged, "result rollback also preserves live lease and old progress")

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
			advanced, err = AdvanceRequestReviewTx(tx, lease.Fence(), position)
			require.NoError(t, err)
			assert.True(t, advanced)
			require.NoError(t, tx.Create(&LogRequestSession{SessionID: markerID, UserID: 7, TokenID: 11}).Error)
			return nil
		})
		require.NoError(t, err)
		advanced, err := AdvanceRequestReview(t.Context(), lease, RequestReviewPosition{TurnSeq: 3, Turn: 3, MessageIndex: 2, MessageHash: claim.MessageHash})
		require.NoError(t, err)
		assert.False(t, advanced, "a consumed or expired claim cannot advance twice")
		claim.FromTurnSeq, claim.TurnSeq, claim.Turn, claim.MessageIndex = 3, 4, 4, 0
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
		position = RequestReviewPosition{TurnSeq: claim.TurnSeq, Turn: claim.Turn, MessageIndex: claim.MessageIndex, MessageHash: claim.MessageHash}
		advanced, err = AdvanceRequestReview(t.Context(), lease, position)
		require.NoError(t, err)
		assert.False(t, advanced, "an expired token cannot advance")
		replacement, claimed, err := ClaimRequestReview(t.Context(), claim)
		require.NoError(t, err)
		require.True(t, claimed)
		assert.NotEqual(t, lease.Token, replacement.Token)
		assert.Equal(t, lease.OperationID, replacement.OperationID, "recovery retains the operation identity")
		renewed, err = RenewRequestReview(t.Context(), lease)
		require.NoError(t, err)
		assert.False(t, renewed)
		advanced, err = AdvanceRequestReview(t.Context(), lease, position)
		require.NoError(t, err)
		assert.False(t, advanced)
		require.NoError(t, ReleaseRequestReview(t.Context(), lease))
		cursor, err = GetScopedRequestReviewCursor(t.Context(), claim.SessionID, claim.Consumer, claim.UserID, claim.TokenID)
		require.NoError(t, err)
		assert.Equal(t, replacement.Token, cursor.ClaimToken, "stale release cannot clear replacement owner")
		assert.EqualValues(t, 3, cursor.TurnSeq)

		now, err = requestContentDBTime(t.Context())
		require.NoError(t, err)
		require.NoError(t, DB.Model(&LogRequestReviewCursor{}).Where("session_id = ? AND consumer = ?", claim.SessionID, claim.Consumer).
			Update("claim_until", now+10).Error)
		renewed, err = RenewRequestReview(t.Context(), replacement)
		require.NoError(t, err)
		require.True(t, renewed)
		cursor, err = GetScopedRequestReviewCursor(t.Context(), claim.SessionID, claim.Consumer, claim.UserID, claim.TokenID)
		require.NoError(t, err)
		assert.Greater(t, cursor.ClaimUntil, now+10)
		assert.EqualValues(t, 3, cursor.TurnSeq)
		require.NoError(t, ReleaseRequestReview(t.Context(), replacement))
		cursor, err = GetScopedRequestReviewCursor(t.Context(), claim.SessionID, claim.Consumer, claim.UserID, claim.TokenID)
		require.NoError(t, err)
		assert.Empty(t, cursor.ClaimToken)
		assert.EqualValues(t, 3, cursor.TurnSeq, "release never moves committed progress")

		// Claim and renew also compose with the caller's rollback. No nested
		// transaction or global DB call can use the fixture's sole connection.
		claim.Consumer = "transactional-plugin@1"
		claim.FromTurnSeq = 0
		err = DB.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
			rolledBack, claimed, err := ClaimRequestReviewTx(tx, claim)
			require.NoError(t, err)
			require.True(t, claimed)
			renewed, err := RenewRequestReviewTx(tx, rolledBack.Fence())
			require.NoError(t, err)
			require.True(t, renewed)
			return rollback
		})
		require.ErrorIs(t, err, rollback)
		_, err = GetScopedRequestReviewCursor(t.Context(), claim.SessionID, claim.Consumer, claim.UserID, claim.TokenID)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		err = DB.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
			committed, claimed, err := ClaimRequestReviewTx(tx, claim)
			require.NoError(t, err)
			require.True(t, claimed)
			renewed, err := RenewRequestReviewTx(tx, committed.Fence())
			require.NoError(t, err)
			require.True(t, renewed)
			advanced, err := AdvanceRequestReviewTx(tx, committed.Fence(), position)
			require.NoError(t, err)
			require.True(t, advanced)
			return nil
		})
		require.NoError(t, err)
	})
}

// TestMultiSessionInterleavingKeepsTurnsSeparate proves two conversations of the
// same tenant interleaved turn by turn never share a sequence and never bind a
// response id to the other session.
func TestMultiSessionInterleavingKeepsTurnsSeparate(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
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
				require.NoError(t, requestContentStore(LOG_DB, ctx).Create(&manifest).Error)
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
		require.NoError(t, MigrateLogRequestDetails())

		ctx := t.Context()
		shared := sha256HexString("shared-chunk")
		orphan := sha256HexString("orphan-chunk")
		now := common.GetTimestamp()
		for _, hash := range []string{shared, orphan} {
			require.NoError(t, requestContentStore(LOG_DB, ctx).Create(&LogRequestBlob{
				Hash: hash, Codec: requestBlobCodecRaw, RawBytes: 4, StoredBytes: 8,
				CreatedAt: now, LastSeenAt: now - requestBlobOrphanGrace - 60,
				Payload: LogRequestPayload("AAAA"),
			}).Error)
		}
		require.NoError(t, requestContentStore(LOG_DB, ctx).Create(&LogRequestChunkRef{
			Ref: "live-manifest", Hash: shared, Seq: 0,
		}).Error)

		require.NoError(t, CollectOrphanRequestContentBlobs(ctx, now, 10))

		var remaining []string
		require.NoError(t, requestContentStore(LOG_DB, ctx).Model(&LogRequestBlob{}).Order("hash").Pluck("hash", &remaining).Error)
		assert.Equal(t, []string{shared}, remaining, "a referenced chunk must survive and the real orphan must be collected")
	})
}

// TestCapacityCountsChunksAndGrace proves capacity includes the deduplicated
// chunk bytes, not only the small manifest splice metadata. Reporting only
// manifests would let the store grow far past its configured ceiling.
func TestCapacityCountsChunksAndGrace(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		require.NoError(t, MigrateLogRequestDetails())
		require.NoError(t, DB.AutoMigrate(&Task{}))

		t.Run("recent capacity eviction preserves the newest shared history", func(t *testing.T) {
			now := common.GetTimestamp()
			contents := make([]string, 3)
			for index, label := range []string{"shared", "old-only", "new-only"} {
				var content strings.Builder
				for block := range 128 {
					digest := sha256.Sum256([]byte(fmt.Sprintf("%s-%d", label, block)))
					content.WriteString(hex.EncodeToString(digest[:]))
				}
				contents[index] = content.String()
			}
			oldBody := []byte(fmt.Sprintf(" {\"messages\":[{\"role\":\"user\",\"content\":%q},{\"role\":\"assistant\",\"content\":%q}]}\n", contents[0], contents[1]))
			newBody := []byte(fmt.Sprintf(" {\"messages\":[{\"role\":\"user\",\"content\":%q},{\"role\":\"assistant\",\"content\":%q}]}\n", contents[0], contents[2]))
			old := newLinkedRequestSessionCapture(t, oldBody, 7, 11, now-2, "recent-capacity")
			require.NoError(t, storeRequestRaw(t.Context(), old.Raw, bytes.NewReader(oldBody)))
			latest := newLinkedRequestSessionCapture(t, newBody, 7, 11, now-1, "recent-capacity")
			require.NoError(t, storeRequestRaw(t.Context(), latest.Raw, bytes.NewReader(newBody)))
			require.Len(t, old.Raw.Segments, 2)
			require.Len(t, latest.Raw.Segments, 2)
			require.Equal(t, old.Raw.Segments[0].RawSHA256, latest.Raw.Segments[0].RawSHA256)
			require.NotEqual(t, old.Raw.Segments[1].RawSHA256, latest.Raw.Segments[1].RawSHA256)
			var chunks []LogRequestBlob
			require.NoError(t, requestContentStore(LOG_DB, t.Context()).Select("hash", "last_seen_at", "stored_bytes").Find(&chunks).Error)
			require.Len(t, chunks, 3)
			var newestChunkBytes int64
			for _, chunk := range chunks {
				assert.GreaterOrEqual(t, chunk.LastSeenAt, now, "no chunk is aged past the orphan grace")
				if chunk.Hash != old.Raw.Segments[1].RawSHA256 {
					newestChunkBytes += chunk.StoredBytes
				}
			}
			manifest, err := loadRequestContentManifest(requestContentStore(LOG_DB, t.Context()), latest.Ref)
			require.NoError(t, err)
			maxBytes := manifest.StoredBytes + newestChunkBytes
			used, err := requestContentPhysicalUsage(t.Context())
			require.NoError(t, err)
			require.Greater(t, used, maxBytes, "both complete requests exceed a ceiling that fits the newest one")

			writerToken, err := acquireRequestBlobGate(t.Context(), false)
			require.NoError(t, err)
			t.Cleanup(func() { releaseRequestBlobGate(writerToken, false) })
			require.NoError(t, MaintainLogRequestCapacity(t.Context(), common.GetTimestamp(), maxBytes, 10))
			for _, snapshot := range []*common.RequestContentSnapshot{old, latest} {
				_, err := GetLogRequestDetail(t.Context(), snapshot.Ref)
				require.NoError(t, err, "a live raw writer defers eviction, not just orphan collection")
			}
			unchanged, err := requestContentPhysicalUsage(t.Context())
			require.NoError(t, err)
			assert.Equal(t, used, unchanged)
			releaseRequestBlobGate(writerToken, false)

			require.NoError(t, MaintainLogRequestCapacity(t.Context(), common.GetTimestamp(), maxBytes, 10))
			_, err = GetLogRequestDetail(t.Context(), old.Ref)
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "only the oldest ref should be evicted")
			var reconstructed bytes.Buffer
			written, digest, err := WriteLogRequestRaw(t.Context(), latest.Ref, &reconstructed)
			require.NoError(t, err, "recent orphan chunks must be reclaimed before evicting the newest request")
			assert.Equal(t, newBody, reconstructed.Bytes())
			assert.EqualValues(t, len(newBody), written)
			assert.Equal(t, latest.Raw.SHA256, digest)
			used, err = requestContentPhysicalUsage(t.Context())
			require.NoError(t, err)
			assert.LessOrEqual(t, used, maxBytes)
			status := GetLogRequestCapacityStatus()
			require.NotNil(t, status.UsedBytes)
			assert.Equal(t, used, *status.UsedBytes)
			var retained []string
			require.NoError(t, requestContentStore(LOG_DB, t.Context()).Model(&LogRequestBlob{}).Order("hash").Pluck("hash", &retained).Error)
			assert.Len(t, retained, 2)
			assert.Contains(t, retained, old.Raw.Segments[0].RawSHA256, "the newer manifest still owns the shared chunk")
			assert.NotContains(t, retained, old.Raw.Segments[1].RawSHA256, "the recent old-only chunk is reclaimed in this pass")
			require.NoError(t, MaintainLogRequestCapacity(t.Context(), common.GetTimestamp(), maxBytes, 10), "a repeated pass preserves the surviving request")
			reconstructed.Reset()
			_, _, err = WriteLogRequestRaw(t.Context(), latest.Ref, &reconstructed)
			require.NoError(t, err)
			assert.Equal(t, newBody, reconstructed.Bytes())
			// Clear this subtest through the same API before the accounting cases.
			require.NoError(t, MaintainLogRequestCapacity(t.Context(), common.GetTimestamp(), 1, 10))
			used, err = requestContentPhysicalUsage(t.Context())
			require.NoError(t, err)
			assert.Zero(t, used)
		})

		ctx := t.Context()
		now := common.GetTimestamp()
		require.NoError(t, requestContentStore(LOG_DB, ctx).Create(&LogRequestBlob{
			Hash: sha256HexString("payload"), Codec: requestBlobCodecZstd, RawBytes: 1000, StoredBytes: 400,
			CreatedAt: now, LastSeenAt: now - requestBlobOrphanGrace - 60, Payload: LogRequestPayload("AAAA"),
		}).Error)
		require.NoError(t, requestContentStore(LOG_DB, ctx).Create(&LogRequestManifest{
			Ref: common.GetUUID(), RequestID: common.GetUUID(), UserID: 7, TokenID: 11,
			BodySHA256: sha256HexString("body"), TotalBytes: 1000, StoredBytes: 60,
			Status: common.RequestContentStatusRecorded, CreatedAt: now,
		}).Error)

		usage, err := requestContentPhysicalUsage(ctx)
		require.NoError(t, err)
		assert.Equal(t, int64(460), usage, "capacity must charge chunk bytes plus manifest bytes, including a chunk in its grace window")
		if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			// Released detail rows receive NULL when the additive nullable version
			// column is introduced; those legacy payload bytes still occupy capacity.
			require.NoError(t, requestContentStore(LOG_DB, ctx).Model(&LogRequestDetail{}).Create(map[string]any{
				"ref": common.GetUUID(), "request_id": common.NewRequestId(), "user_id": 7,
				"created_at": now, "status": common.RequestContentStatusRecorded, "captured_bytes": 27,
				"payload": `{"messages":[]}`, "storage_version": nil,
			}).Error)
			usage, err = requestContentPhysicalUsage(ctx)
			require.NoError(t, err)
			assert.Equal(t, int64(487), usage, "migrated NULL legacy rows must remain charged")
		}
	})
}

// TestRequestSessionPrefixSurvivesWholeBodyCapture covers a request whose
// bytes outside its messages exceed the inline literal bound. The prefix comparison must
// still see the message sequence of that earlier turn: a session must continue
// across such a capture instead of restarting at turn one. The case exercises
// only observable behaviour of the session view, so it fails on a hash-domain
// mix-up rather than on any storage detail.
func TestRequestSessionPrefixSurvivesWholeBodyCapture(t *testing.T) {
	runRequestSessionDatabaseMatrix(t, func(t *testing.T, _ bool) {
		require.NoError(t, migrateRequestContentBinding())
		prefix := `"payload":"` + strings.Repeat("p", 300<<10) + `"}`
		bodies := [][]byte{
			// Turn one exceeds the inline literal budget before any smaller turn exists.
			[]byte(`{"messages":[{"role":"user","content":"session open"}],` + prefix),
			// Turn two repeats that message and appends one: exactly the shape whose
			// session identity depends on the earlier turn's messages.
			[]byte(`{"messages":[{"role":"user","content":"session open"},{"role":"assistant","content":"session reply"}],` + prefix),
		}
		manifests := make([]*LogRequestManifest, len(bodies))
		for index, body := range bodies {
			snapshot := newLinkedRequestSessionCapture(t, body, 7, 11, 1000+int64(index), "")
			require.NoError(t, storeRequestRaw(t.Context(), snapshot.Raw, bytes.NewReader(body)))
			manifest, err := loadRequestContentManifest(requestContentStore(LOG_DB, t.Context()), snapshot.Ref)
			require.NoError(t, err)
			manifests[index] = manifest
		}
		assert.Equal(t, int64(1), manifests[0].TurnSeq, "the first capture opens the session")
		assert.Equal(t, manifests[0].SessionID, manifests[1].SessionID,
			"a larger request continues the session opened by an over-literal capture")
		assert.Equal(t, int64(2), manifests[1].TurnSeq, "the continued session must advance one turn")

		window, err := ReadRequestSession(t.Context(), manifests[0].SessionID, SessionReadOptions{
			UserID: 7, TokenID: 11, Direction: "forward",
		})
		require.NoError(t, err)
		require.Len(t, window.Turns, 2, "both requests must resolve to one ordered session")
		assert.Equal(t, int64(1), window.Turns[0].TurnSeq)
		assert.Equal(t, int64(2), window.Turns[1].TurnSeq)
	})
}

func TestRequestRawDropMarkerRecoversAfterFailure(t *testing.T) {
	main, logs := openRequestLogSQLite(t), openRequestLogSQLite(t)
	useRequestLogTestStores(t, main, logs, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, migrateLOGDB())

	body := []byte(`{"messages":[{"role":"user","content":"drop marker retry"}]}`)
	snapshot := newLinkedRequestSessionCapture(t, body, 7, 11, 1000, "drop-marker-retry")
	var failing sync.Mutex
	fail := true
	callback := "test:drop_marker_fail_once"
	require.NoError(t, main.Callback().Delete().Before("gorm:delete").Register(callback, func(tx *gorm.DB) {
		failing.Lock()
		defer failing.Unlock()
		if fail && tx.Statement.Schema != nil && tx.Statement.Schema.Name == "LogRequestRawPending" {
			tx.AddError(errRequestContentStorage)
		}
	}))
	t.Cleanup(func() { assert.NoError(t, main.Callback().Delete().Remove(callback)) })

	raw := *snapshot.Raw
	raw.Source = nil
	raw.Segments = nil
	err := markRequestRawDropped(t.Context(), &raw)
	require.ErrorIs(t, err, errRequestContentStorage, "a failing marker write returns its error")

	failing.Lock()
	fail = false
	failing.Unlock()
	require.NoError(t, DB.Model(&LogRequestRawPending{}).Where("ref = ?", snapshot.Ref).Update("available_at", 0).Error)
	require.NoError(t, RecoverPendingRequestRaw(context.Background(), 10))
	var manifest LogRequestManifest
	require.NoError(t, logs.Where("ref = ?", snapshot.Ref).Take(&manifest).Error)
	assert.Equal(t, "dropped", manifest.Status)
	var pending int64
	require.NoError(t, DB.Model(&LogRequestRawPending{}).Where("ref = ?", snapshot.Ref).Count(&pending).Error)
	assert.Zero(t, pending)
}

func TestRequestRawQueueBudgetFollowsCaptureLimit(t *testing.T) {
	settings := operation_setting.GetLogSetting()
	old := *settings
	t.Cleanup(func() { *settings = old })

	common.OptionMapRWMutex.Lock()
	settings.RequestContentMaxBytes = 100 << 20
	common.OptionMapRWMutex.Unlock()
	assert.Equal(t, int64(100<<20), requestRawQueueBudget())

	common.OptionMapRWMutex.Lock()
	settings.RequestContentMaxBytes = common.RequestContentDefaultMaxBytes
	common.OptionMapRWMutex.Unlock()
	assert.Equal(t, int64(requestRawQueueBytes), requestRawQueueBudget())
}
