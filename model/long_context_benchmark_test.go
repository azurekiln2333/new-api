package model

// Keep every symbol in this file available at baseline 417b5e514. The hosted
// workflow copies this exact file into both checkouts. The pipeline runs the
// same ingress writer lifecycle and authorized reader on both revisions, and
// waits for the raw commit on versions that store content asynchronously. It
// does not measure isolated request-path enqueue latency.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

const (
	longContextBenchmarkUserID      = 7
	longContextBenchmarkTokenID     = 11
	longContextBenchmarkModel       = "gpt-4o"
	longContextBenchmarkTargetBytes = 2_500_000
	longContextBenchmarkMessages    = 240
)

type longContextLogFixture struct {
	name   string
	body   []byte
	tokens int
}

// Fixed message counts and lengths bound fixture construction. Token counting
// verifies the text's actual density; it never grows a body until a target is met.
var longContextLogFixtures = sync.OnceValue(func() []longContextLogFixture {
	const shortPrefix = `{"model":"gpt-4o","messages":[{"role":"user","content":"`
	const shortSuffix = `"}]}`
	shortText := strings.Repeat("summarize the failing test ", 32)[:512-len(shortPrefix)-len(shortSuffix)]
	short := longContextLogFixture{
		name: "short", body: []byte(shortPrefix + shortText + shortSuffix),
		tokens: tokenkit.Count(longContextBenchmarkModel, shortText),
	}
	var body, text strings.Builder
	body.Grow(longContextBenchmarkTargetBytes + 20_000)
	text.Grow(longContextBenchmarkTargetBytes + 240)
	body.WriteString(`{"model":"gpt-4o","messages":[`)
	perMessage := longContextBenchmarkTargetBytes/longContextBenchmarkMessages + 1
	for index := range longContextBenchmarkMessages {
		if index > 0 {
			body.WriteByte(',')
		}
		role := "assistant"
		if index%2 == 1 {
			role = "user"
		}
		turn := "turn " + strconv.Itoa(index) + ": read the request path and confirm the answer. "
		content := strings.Repeat(turn, perMessage/len(turn)+1)[:perMessage]
		body.WriteString(`{"role":"` + role + `","content":"`)
		body.WriteString(content)
		body.WriteString(`"}`)
		text.WriteString(content)
		text.WriteByte(10)
	}
	body.WriteString(`]}`)
	return []longContextLogFixture{short, {
		name: "2_5mb_600k", body: []byte(body.String()),
		tokens: tokenkit.Count(longContextBenchmarkModel, text.String()),
	}}
})

func TestLongContextBenchmarkDurableFixture(t *testing.T) {
	fixtures := longContextLogFixtures()
	require.Len(t, fixtures[0].body, 512)
	assert.InDelta(t, longContextBenchmarkTargetBytes, len(fixtures[1].body), longContextBenchmarkTargetBytes/10)
	assert.GreaterOrEqual(t, fixtures[1].tokens, 500_000)
	assert.LessOrEqual(t, fixtures[1].tokens, 800_000)
	rawStore := benchmarkLongContextStores(t)
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			t.Logf("LONG_CONTEXT_FIXTURE bytes=%d prompt_tokens=%d model=%s", len(fixture.body), fixture.tokens, longContextBenchmarkModel)
			snapshot, c, finish, err := captureLongContextBenchmarkBody(fixture.body, true)
			t.Cleanup(func() {
				// If an assertion aborts before finish, release the unsubmitted
				// body before closing the writer instead of enqueueing broken work.
				common.CleanupBodyStorage(c)
				finish()
			})
			require.NoError(t, err)
			require.NotNil(t, snapshot)
			require.Equal(t, common.RequestContentStatusRecorded, snapshot.Status)
			require.False(t, snapshot.Truncated)
			require.NotEmpty(t, snapshot.RequestID)
			require.Positive(t, snapshot.CapturedBytes)
			require.NoError(t, WithLogRequestDetail(c.Request.Context(), snapshot, longContextBenchmarkWriteLog(snapshot)))
			finish()
			detail, err := waitForLongContextDetail(t.Context(), snapshot, rawStore)
			require.NoError(t, err)
			var original, restored struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			require.NoError(t, common.Unmarshal(fixture.body, &original))
			require.NoError(t, common.Unmarshal([]byte(detail.Payload), &restored))
			require.Equal(t, original, restored, "the authorized durable read must preserve every captured message")
			assert.Equal(t, len(detail.Payload), detail.CapturedBytes, "the reader's byte count describes its committed payload")
			if rawStore {
				assert.Equal(t, fixture.body, []byte(detail.Payload), "the candidate must round-trip the exact request bytes")
			}
		})
	}
}

// Setup is outside the timed region. Use the real log migration, including its
// primary protection table, rather than hand-building a permissive fake schema.
func benchmarkLongContextStores(tb testing.TB) bool {
	tb.Helper()
	previousDB, previousLogDB := DB, LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousGinMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	database, err := gorm.Open(sqlite.Open(filepath.Join(tb.TempDir(), "request-logs.db")), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	require.NoError(tb, err)
	pool, err := database.DB()
	require.NoError(tb, err)
	pool.SetMaxOpenConns(1)
	DB, LOG_DB = database, database
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	initCol()
	tb.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMainType, previousLogType)
		initCol()
		gin.SetMode(previousGinMode)
		require.NoError(tb, pool.Close())
	})
	tb.Setenv("REQUEST_CONTENT_LOG_ENABLED", "true")
	tb.Setenv("REQUEST_CONTENT_LOG_MAX_BYTES", "8388608")
	tb.Setenv("REQUEST_CONTENT_LOG_COMPRESSION_ENABLED", "true")
	require.NoError(tb, migrateLOGDB())
	require.NoError(tb, migrateLOGDB())
	// Detect the schema once, outside benchmark timing. The same source must
	// compile on the baseline, whose Go detail type has no StorageVersion.
	return database.Migrator().HasColumn(&LogRequestDetail{}, "storage_version")
}

// Capture-only measurements deliberately omit the request-log writer. The
// durable fixture, pipeline and read setup all install the real writer before
// capture, then call its finish callback before waiting for committed content.
func captureLongContextBenchmarkBody(payload []byte, trackWrites bool) (*common.RequestContentSnapshot, *gin.Context, func(), error) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	requestID := common.NewRequestId()
	ctx := context.WithValue(context.Background(), common.RequestIdKey, requestID)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload)).WithContext(ctx)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, requestID)
	c.Set("id", longContextBenchmarkUserID)
	c.Set("token_id", longContextBenchmarkTokenID)
	if !common.BeginRequestContentCapture(c) {
		return nil, c, func() {}, errors.New("request capture was not started")
	}
	finish := func() {}
	if trackWrites {
		finish = sync.OnceFunc(TrackRequestContentWrites(c))
	}
	if _, err := common.GetRequestBody(c); err != nil {
		finish()
		return nil, c, func() {}, err
	}
	return common.RequestContent(c), c, finish, nil
}

func BenchmarkLongContextCapture(b *testing.B) {
	for _, fixture := range longContextLogFixtures() {
		b.Run(fixture.name, func(b *testing.B) {
			if testing.Short() && fixture.name != "short" {
				b.Skip("long fixture")
			}
			previousMode := gin.Mode()
			gin.SetMode(gin.TestMode)
			b.Cleanup(func() { gin.SetMode(previousMode) })
			b.Setenv("REQUEST_CONTENT_LOG_ENABLED", "true")
			b.Setenv("REQUEST_CONTENT_LOG_MAX_BYTES", "8388608")
			b.SetBytes(int64(len(fixture.body)))
			b.ReportAllocs()
			for b.Loop() {
				snapshot, c, finish, err := captureLongContextBenchmarkBody(fixture.body, false)
				if err != nil {
					finish()
					common.CleanupBodyStorage(c)
					b.Fatal(err)
				}
				if snapshot == nil || snapshot.Status != common.RequestContentStatusRecorded || snapshot.Truncated || snapshot.CapturedBytes <= 0 {
					finish()
					common.CleanupBodyStorage(c)
					b.Fatal("capture did not retain the complete fixture")
				}
				finish()
				common.CleanupBodyStorage(c)
			}
			b.ReportMetric(float64(fixture.tokens), "tokens")
		})
	}
}

func BenchmarkLongContextPipeline(b *testing.B) {
	for _, fixture := range longContextLogFixtures() {
		b.Run(fixture.name, func(b *testing.B) {
			if testing.Short() && fixture.name != "short" {
				b.Skip("long fixture")
			}
			rawStore := benchmarkLongContextStores(b)
			b.SetBytes(int64(len(fixture.body)))
			b.ReportAllocs()
			for b.Loop() {
				snapshot, c, finish, err := captureLongContextBenchmarkBody(fixture.body, true)
				if err == nil && snapshot == nil {
					err = errors.New("request capture returned no snapshot")
				}
				if err == nil {
					err = WithLogRequestDetail(c.Request.Context(), snapshot, longContextBenchmarkWriteLog(snapshot))
				}
				if err != nil {
					common.CleanupBodyStorage(c)
					finish()
					b.Fatal(err)
				}
				finish()
				_, err = waitForLongContextDetail(b.Context(), snapshot, rawStore)
				common.CleanupBodyStorage(c)
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(fixture.tokens), "tokens")
		})
	}
}

func BenchmarkLongContextRead(b *testing.B) {
	for _, fixture := range longContextLogFixtures() {
		b.Run(fixture.name, func(b *testing.B) {
			if testing.Short() && fixture.name != "short" {
				b.Skip("long fixture")
			}
			rawStore := benchmarkLongContextStores(b)
			snapshot, c, finish, err := captureLongContextBenchmarkBody(fixture.body, true)
			b.Cleanup(func() {
				common.CleanupBodyStorage(c)
				finish()
			})
			require.NoError(b, err)
			require.NotNil(b, snapshot)
			require.NoError(b, WithLogRequestDetail(c.Request.Context(), snapshot, longContextBenchmarkWriteLog(snapshot)))
			finish()
			_, err = waitForLongContextDetail(b.Context(), snapshot, rawStore)
			require.NoError(b, err)
			b.SetBytes(int64(len(fixture.body)))
			b.ReportAllocs()
			for b.Loop() {
				detail, err := GetLogRequestDetail(b.Context(), snapshot.Ref)
				if err != nil {
					b.Fatal(err)
				}
				if detail == nil || detail.RequestID != snapshot.RequestID || len(detail.Payload) == 0 {
					b.Fatal("durable read returned no payload or a different request")
				}
			}
			b.ReportMetric(float64(fixture.tokens), "tokens")
		})
	}
}

// The same surviving log link used by production reads is committed through
// WithLogRequestDetail, including its independent-store operation marker.
func longContextBenchmarkWriteLog(snapshot *common.RequestContentSnapshot) func(*gorm.DB, error) error {
	return func(logDB *gorm.DB, detailErr error) error {
		if detailErr != nil {
			return detailErr
		}
		linkID, _ := logDB.Statement.Context.Value(requestContentLinkKey{}).(string)
		other := NewLogOther()
		other.SetAdmin("request_content", requestContentLogLink{
			RequestContentMetadata: common.RequestContentMetadata{
				Ref: snapshot.Ref, Status: snapshot.Status, CapturedBytes: snapshot.CapturedBytes,
			},
			LinkID: linkID,
		})
		return logDB.Create(&Log{
			UserId: snapshot.UserID, RequestId: snapshot.RequestID,
			TokenId: longContextBenchmarkTokenID, CreatedAt: common.GetTimestamp(),
			Type: LogTypeError, Other: other.JSONString(),
		}).Error
	}
}

// A legacy projection can already be readable while the raw writer has not
// even been enqueued. Inspect the committed storage state before using the
// common reader: version 2 is complete; version 3 is pending or dropped. The
// baseline selects a constant because its schema has no version column; neither
// side reads the full legacy projection just to check completion.
func waitForLongContextDetail(ctx context.Context, snapshot *common.RequestContentSnapshot, rawStore bool) (*LogRequestDetail, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	versionColumn := "0 AS storage_version"
	if rawStore {
		versionColumn = "storage_version"
	}
	for {
		var committed struct{ StorageVersion int }
		err := LOG_DB.WithContext(ctx).Table("log_request_details").Select(versionColumn).Where("ref = ?", snapshot.Ref).Take(&committed).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		ready := err == nil && (!rawStore || committed.StorageVersion == 2)
		if ready && rawStore {
			// The detail transaction commits before the worker's pending-marker
			// cleanup and final writer-gate release. Fence that database work as
			// well, so the next fixture never replaces globals under this job.
			var pending, writers int64
			if err := DB.WithContext(ctx).Table("log_request_raw_pendings").Where("ref = ?", snapshot.Ref).Count(&pending).Error; err != nil {
				return nil, err
			}
			if err := DB.WithContext(ctx).Table("log_request_blob_writers").Count(&writers).Error; err != nil {
				return nil, err
			}
			ready = pending == 0 && writers == 0
		}
		if ready {
			detail, err := GetLogRequestDetail(ctx, snapshot.Ref)
			if err != nil {
				return nil, err
			}
			if detail == nil || detail.Ref != snapshot.Ref || detail.RequestID != snapshot.RequestID || detail.UserID != snapshot.UserID ||
				detail.Status != common.RequestContentStatusRecorded || detail.Truncated || len(detail.Payload) == 0 || detail.CapturedBytes != len(detail.Payload) {
				return nil, errors.New("durable read returned incomplete content or the wrong identity")
			}
			return detail, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("request content did not become durable: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}
