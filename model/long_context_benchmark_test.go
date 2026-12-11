package model

// Keep every symbol in this file available at baseline 417b5e514. The hosted
// workflow copies this exact file into both checkouts. The pipeline benchmark
// includes the public durable read, so enqueueing alone cannot look like a
// completed write; it does not measure isolated request-path enqueue latency.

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
	benchmarkLongContextStores(t)
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			t.Logf("LONG_CONTEXT_FIXTURE bytes=%d prompt_tokens=%d model=%s", len(fixture.body), fixture.tokens, longContextBenchmarkModel)
			snapshot, c, err := captureLongContextBenchmarkBody(fixture.body)
			require.NoError(t, err)
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			require.NotNil(t, snapshot)
			require.Equal(t, common.RequestContentStatusRecorded, snapshot.Status)
			require.False(t, snapshot.Truncated)
			require.NotEmpty(t, snapshot.RequestID)
			require.Positive(t, snapshot.CapturedBytes)
			require.NoError(t, WithLogRequestDetail(t.Context(), snapshot, longContextBenchmarkWriteLog(snapshot)))
			detail, err := waitForLongContextDetail(t.Context(), snapshot)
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
			assert.Equal(t, snapshot.CapturedBytes, detail.CapturedBytes)
		})
	}
}

// Setup is outside the timed region. Use the real log migration, including its
// primary protection table, rather than hand-building a permissive fake schema.
func benchmarkLongContextStores(tb testing.TB) {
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
}

func captureLongContextBenchmarkBody(payload []byte) (*common.RequestContentSnapshot, *gin.Context, error) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	requestID := common.NewRequestId()
	ctx := context.WithValue(context.Background(), common.RequestIdKey, requestID)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload)).WithContext(ctx)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, requestID)
	c.Set("id", longContextBenchmarkUserID)
	c.Set("token_id", longContextBenchmarkTokenID)
	if !common.BeginRequestContentCapture(c) {
		return nil, c, errors.New("request capture was not started")
	}
	if _, err := common.GetRequestBody(c); err != nil {
		return nil, c, err
	}
	return common.RequestContent(c), c, nil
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
				snapshot, c, err := captureLongContextBenchmarkBody(fixture.body)
				if err != nil {
					common.CleanupBodyStorage(c)
					b.Fatal(err)
				}
				if snapshot == nil || snapshot.Status != common.RequestContentStatusRecorded || snapshot.Truncated || snapshot.CapturedBytes <= 0 {
					common.CleanupBodyStorage(c)
					b.Fatal("capture did not retain the complete fixture")
				}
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
			benchmarkLongContextStores(b)
			b.SetBytes(int64(len(fixture.body)))
			b.ReportAllocs()
			for b.Loop() {
				snapshot, c, err := captureLongContextBenchmarkBody(fixture.body)
				if err == nil && snapshot == nil {
					err = errors.New("request capture returned no snapshot")
				}
				if err == nil {
					err = WithLogRequestDetail(b.Context(), snapshot, longContextBenchmarkWriteLog(snapshot))
				}
				if err == nil {
					_, err = waitForLongContextDetail(b.Context(), snapshot)
				}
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
			benchmarkLongContextStores(b)
			snapshot, c, err := captureLongContextBenchmarkBody(fixture.body)
			require.NoError(b, err)
			require.NotNil(b, snapshot)
			b.Cleanup(func() { common.CleanupBodyStorage(c) })
			require.NoError(b, WithLogRequestDetail(b.Context(), snapshot, longContextBenchmarkWriteLog(snapshot)))
			_, err = waitForLongContextDetail(b.Context(), snapshot)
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

func waitForLongContextDetail(ctx context.Context, snapshot *common.RequestContentSnapshot) (*LogRequestDetail, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		detail, err := GetLogRequestDetail(ctx, snapshot.Ref)
		if err == nil {
			if detail == nil || detail.Ref != snapshot.Ref || detail.RequestID != snapshot.RequestID || detail.UserID != snapshot.UserID ||
				detail.Status != common.RequestContentStatusRecorded || detail.Truncated || len(detail.Payload) == 0 {
				return nil, errors.New("durable read returned incomplete content or the wrong identity")
			}
			return detail, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("request content did not become readable: %w", ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
}
