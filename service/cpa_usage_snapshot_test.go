package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type cpaSnapshotUpstream struct {
	mu        sync.Mutex
	key       string
	files     string
	usage     map[string]string
	apiCalls  []map[string]any
	responses map[string]cpaSnapshotResponse
	server    *httptest.Server
}

type cpaSnapshotResponse struct {
	status int
	body   string
}

func newCPASnapshotUpstream(t *testing.T, key, files string, usage map[string]string) *cpaSnapshotUpstream {
	t.Helper()
	upstream := &cpaSnapshotUpstream{key: key, files: files, usage: usage, responses: map[string]cpaSnapshotResponse{}}
	for authIndex, body := range usage {
		upstream.responses[authIndex] = cpaSnapshotResponse{status: http.StatusOK, body: body}
	}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		assert.Equal(t, "Bearer "+upstream.key, request.Header.Get("Authorization"))
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v0/management/auth-files":
			_, _ = io.WriteString(writer, upstream.files)
		case "/v0/management/api-call":
			raw, _ := io.ReadAll(request.Body)
			var input map[string]any
			if !assert.NoError(t, common.Unmarshal(raw, &input)) {
				return
			}
			upstream.mu.Lock()
			upstream.apiCalls = append(upstream.apiCalls, input)
			response := upstream.responses[input["auth_index"].(string)]
			upstream.mu.Unlock()
			encoded, _ := common.Marshal(map[string]any{"status_code": response.status, "body": response.body})
			_, _ = writer.Write(encoded)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

func (upstream *cpaSnapshotUpstream) setUsage(authIndex string, response cpaSnapshotResponse) {
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	upstream.responses[authIndex] = response
}

func (upstream *cpaSnapshotUpstream) calls() []map[string]any {
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	copied := make([]map[string]any, len(upstream.apiCalls))
	copy(copied, upstream.apiCalls)
	return copied
}

func newCPAUsageStore(t *testing.T) *gorm.DB {
	t.Helper()
	t.Setenv("CRYPTO_SECRET", "synthetic-cpa-usage-storage-key")
	t.Setenv("SESSION_SECRET", "synthetic-cpa-usage-session-key")
	path := t.TempDir() + "/cpa_usage.db?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)"
	database, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	previous := model.DB
	model.DB = database
	t.Cleanup(func() { model.DB = previous })
	require.NoError(t, database.AutoMigrate(&model.Option{}, &model.CPASource{}, &model.CPACredentialUsageSnapshot{}))
	t.Cleanup(func() {
		if sqlDB, dbErr := database.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	return database
}

func sealCPAUsageTestKey(t *testing.T, key string) string {
	t.Helper()
	sealed, err := common.SealSecret([]byte(key), "cpa_sources/management_key")
	require.NoError(t, err)
	return sealed
}

func TestCPAUsageSnapshotSurvivesRestartAndKeepsLastGood(t *testing.T) {
	database := newCPAUsageStore(t)
	const key = "synthetic-cpa-usage-key"
	files := `{"files":[
		{"auth_index":"kimi-row","name":"Kimi","provider":"kimi","status":"active"},
		{"auth_index":"xai-row","name":"Grok","provider":"xai","status":"active"},
		{"auth_index":"ag-row","name":"Antigravity","provider":"antigravity","status":"active","project_id":"project-1"},
		{"auth_index":"vertex-row","name":"Vertex","provider":"vertex","status":"active"},
		{"auth_index":"disabled-row","name":"Disabled","provider":"kimi","status":"disabled","disabled":true}
	]}`
	upstream := newCPASnapshotUpstream(t, key, files, map[string]string{
		"kimi-row": `{"limits":[{"detail":{"limit":100,"remaining":40,"resetTime":"2030-01-02T03:04:05Z"}}],"usage":{"limit":200,"remaining":150,"resetTime":"2030-01-05T00:00:00Z"}}`,
		"xai-row":  `{"config":{"currentPeriod":{"type":"weekly","end":"2030-01-08T00:00:00Z"},"creditUsagePercent":42.5}}`,
		"ag-row":   `{"models":{"gemini-2.5-pro":{"displayName":"Gemini 2.5 Pro","quotaInfo":{"remainingFraction":0.25,"resetTime":"2030-01-02T03:04:05Z"}}}}`,
	})
	source := model.CPASource{Name: "source", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-1", CreatedTime: 1, UpdatedTime: 1}
	require.NoError(t, database.Create(&source).Error)

	client := &CPAClient{Database: database}
	for _, authIndex := range []string{"kimi-row", "xai-row", "ag-row"} {
		snapshot, err := client.RefreshCredentialUsageWithSnapshot(context.Background(), source.Id, source.Revision, authIndex, true)
		require.NoError(t, err, authIndex)
		require.NotNil(t, snapshot, authIndex)
		require.NotEmpty(t, snapshot.Usage, authIndex)
		assert.Empty(t, snapshot.ErrorCode, authIndex)
	}
	calls := upstream.calls()
	require.Len(t, calls, 3)
	kimiCall, xaiCall, agCall := calls[0], calls[1], calls[2]
	assert.Equal(t, "GET", kimiCall["method"])
	assert.Equal(t, "https://api.kimi.com/coding/v1/usages", kimiCall["url"])
	assert.Equal(t, "Bearer $TOKEN$", kimiCall["header"].(map[string]any)["Authorization"])
	assert.Equal(t, "GET", xaiCall["method"])
	assert.Equal(t, "https://cli-chat-proxy.grok.com/v1/billing?format=credits", xaiCall["url"])
	xaiHeaders := xaiCall["header"].(map[string]any)
	assert.Equal(t, map[string]any{
		"Authorization":         "Bearer $TOKEN$",
		"Accept":                "application/json",
		"Content-Type":          "application/json",
		"x-xai-token-auth":      "xai-grok-cli",
		"x-grok-client-version": "1.0.46",
		"User-Agent":            cpaXaiCLIUserAgent(),
		"x-grok-client-mode":    "interactive",
	}, xaiHeaders)
	// The UA must look like the reference CLI identity, not a bare product name.
	assert.Regexp(t, `^grok-pager/1\.0\.46 grok-shell/1\.0\.46 \([^;]+; [^)]+\)$`, xaiHeaders["User-Agent"])
	assert.Equal(t, "POST", agCall["method"])
	assert.Equal(t, "https://cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", agCall["url"])
	assert.Equal(t, `{"project":"project-1"}`, agCall["data"])

	// Simulate a process restart or another node: a new client with no memory
	// cache still reads the persisted snapshot from the database.
	restarted := &CPAClient{Database: database}
	snapshots, err := restarted.UsageSnapshots(context.Background(), source.Id, "rev-1")
	require.NoError(t, err)
	require.Len(t, snapshots, 3)
	require.NotNil(t, snapshots["kimi-row"])
	assert.Contains(t, string(snapshots["kimi-row"].Usage), `"kimi-5h"`)
	assert.False(t, restarted.usageCacheWarm(source.Id, "kimi-row"), "the persisted value is not held in the memory cache")

	// A failed refresh keeps the last good usage and records the error code.
	upstream.setUsage("kimi-row", cpaSnapshotResponse{status: http.StatusTooManyRequests, body: `{"error":"slow down"}`})
	snapshot, err := restarted.RefreshCredentialUsageWithSnapshot(context.Background(), source.Id, source.Revision, "kimi-row", true)
	require.NoError(t, err)
	require.NotNil(t, snapshot)
	assert.Equal(t, "rate_limit", snapshot.ErrorCode)
	assert.NotEmpty(t, snapshot.Usage, "the last successful usage survives a failure")
	stored, err := model.GetCPAUsageSnapshots(context.Background(), database, source.Id, "rev-1")
	require.NoError(t, err)
	require.NotNil(t, stored["kimi-row"])
	assert.Equal(t, "rate_limit", stored["kimi-row"].ErrorCode)
	assert.Contains(t, stored["kimi-row"].UsageJSON, `"kimi-5h"`)

	// Authentication failure is recorded as its own class and also keeps the usage.
	upstream.setUsage("xai-row", cpaSnapshotResponse{status: http.StatusUnauthorized, body: `{"error":"invalid"}`})
	snapshot, err = restarted.RefreshCredentialUsageWithSnapshot(context.Background(), source.Id, source.Revision, "xai-row", true)
	require.NoError(t, err)
	assert.Equal(t, "auth", snapshot.ErrorCode)
	assert.NotEmpty(t, snapshot.Usage)

	// Unsupported providers are reported but never probed.
	snapshot, err = restarted.RefreshCredentialUsageWithSnapshot(context.Background(), source.Id, source.Revision, "vertex-row", true)
	require.ErrorIs(t, err, ErrCPAUsageUnsupported)
	assert.Nil(t, snapshot)
	assert.False(t, CPAUsageSupported("vertex"))

	// Disabled credentials never reach the provider.
	snapshot, err = restarted.RefreshCredentialUsageWithSnapshot(context.Background(), source.Id, source.Revision, "disabled-row", true)
	require.ErrorIs(t, err, ErrCPACredentialNotFound)
	assert.Nil(t, snapshot)
	assert.Len(t, upstream.calls(), 5, "three initial refreshes and two failures; disabled and unsupported were skipped")

	// Response and stored snapshot must never carry the management key or the
	// synthetic provider tokens.
	encoded, err := common.Marshal(snapshots)
	require.NoError(t, err)
	for _, secret := range []string{key, "synthetic-provider-token", "$TOKEN$"} {
		assert.NotContains(t, string(encoded), secret)
	}
	var rows []model.CPACredentialUsageSnapshot
	require.NoError(t, database.Find(&rows).Error)
	for _, row := range rows {
		assert.NotContains(t, row.UsageJSON, key)
		assert.NotContains(t, row.UsageJSON, "$TOKEN$")
		assert.NotContains(t, row.UsageJSON, "Authorization")
	}
}

func TestCPAUsageStaleRevisionCannotOverwrite(t *testing.T) {
	database := newCPAUsageStore(t)
	const key = "synthetic-cpa-usage-key"
	files := `{"files":[{"auth_index":"kimi-row","name":"Kimi","provider":"kimi","status":"active"}]}`
	upstream := newCPASnapshotUpstream(t, key, files, map[string]string{
		"kimi-row": `{"usage":{"limit":200,"remaining":150}}`,
	})
	source := model.CPASource{Name: "source", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-1", CreatedTime: 1, UpdatedTime: 1}
	require.NoError(t, database.Create(&source).Error)
	client := &CPAClient{Database: database}
	_, err := client.RefreshCredentialUsageWithSnapshot(context.Background(), source.Id, "rev-1", "kimi-row", true)
	require.NoError(t, err)

	// The source changes revision while the previous refresh is in flight; a
	// writer carrying the superseded revision must not overwrite rev-2.
	require.NoError(t, database.Model(&model.CPASource{}).Where("id = ?", source.Id).Update("revision", "rev-2").Error)
	_, err = client.RefreshCredentialUsageWithSnapshot(context.Background(), source.Id, "rev-1", "kimi-row", true)
	require.ErrorIs(t, err, model.ErrCPASettingsChanged)
	written, err := model.SaveCPAUsageSnapshot(context.Background(), database, model.CPAUsageSnapshotWrite{
		SourceID: source.Id, AuthIndex: "kimi-row", Provider: "kimi", Revision: "rev-1", UsageJSON: `{"stale":true}`, FetchedAt: time.Now().Unix(),
	})
	require.NoError(t, err)
	assert.False(t, written)
	stored, err := model.GetCPAUsageSnapshots(context.Background(), database, source.Id, "rev-2")
	require.NoError(t, err)
	assert.Empty(t, stored, "the superseded snapshot is not served under the new revision")
}

func TestCPAUsageAutoRefreshSkipsDisabledAndBacksOff(t *testing.T) {
	database := newCPAUsageStore(t)
	const key = "synthetic-cpa-usage-key"
	files := `{"files":[
		{"auth_index":"kimi-row","name":"Kimi","provider":"kimi","status":"active"},
		{"auth_index":"disabled-row","name":"Disabled","provider":"kimi","status":"disabled","disabled":true}
	]}`
	upstream := newCPASnapshotUpstream(t, key, files, map[string]string{
		"kimi-row": `{"usage":{"limit":200,"remaining":150}}`,
	})
	source := model.CPASource{Name: "source", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-1", CreatedTime: 1, UpdatedTime: 1}
	require.NoError(t, database.Create(&source).Error)
	now := time.Now().Unix()
	require.NoError(t, database.Create(&model.CPACredentialUsageSnapshot{
		SourceID: source.Id, AuthIndex: "kimi-row", AuthIndexHash: model.CPAUsageAuthIndexHash("kimi-row"),
		Provider: "kimi", UsageJSON: `{"stale":true}`, FetchedAt: now - 7200, UpdatedAt: now - 7200, SourceRevision: "rev-1",
	}).Error)
	require.NoError(t, database.Create(&model.CPACredentialUsageSnapshot{
		SourceID: source.Id, AuthIndex: "disabled-row", AuthIndexHash: model.CPAUsageAuthIndexHash("disabled-row"),
		Provider: "kimi", UsageJSON: `{"old":true}`, FetchedAt: now - 7200, UpdatedAt: now - 7200, SourceRevision: "rev-1",
	}).Error)

	refreshed, _, skipped, err := refreshCPAUsageSnapshots(context.Background(), &CPAClient{Database: database}, time.Now().Add(-30*time.Minute), 50)
	require.NoError(t, err)
	assert.Equal(t, 1, refreshed)
	assert.GreaterOrEqual(t, skipped, 1)
	assert.Len(t, upstream.calls(), 1, "only the enabled stale credential is refreshed")
	stored, err := model.GetCPAUsageSnapshots(context.Background(), database, source.Id, "rev-1")
	require.NoError(t, err)
	assert.Contains(t, stored["kimi-row"].UsageJSON, `"kimi-weekly"`)
	require.NotNil(t, stored["disabled-row"])
	assert.Contains(t, stored["disabled-row"].UsageJSON, `"old":true`, "a disabled credential keeps its snapshot untouched")

	// A rate-limit failure is recorded and keeps the previous usage.
	upstream.setUsage("kimi-row", cpaSnapshotResponse{status: http.StatusTooManyRequests})
	require.NoError(t, database.Model(&model.CPACredentialUsageSnapshot{}).
		Where("source_id = ? AND auth_index_hash = ?", source.Id, model.CPAUsageAuthIndexHash("kimi-row")).
		Updates(map[string]any{"fetched_at": now - 7200, "updated_at": now - 7200}).Error)
	refreshed, _, _, err = refreshCPAUsageSnapshots(context.Background(), &CPAClient{Database: database}, time.Now().Add(-30*time.Minute), 50)
	require.NoError(t, err)
	assert.Equal(t, 1, refreshed, "a failed refresh still counts as processed")
	stored, err = model.GetCPAUsageSnapshots(context.Background(), database, source.Id, "rev-1")
	require.NoError(t, err)
	assert.Equal(t, "rate_limit", stored["kimi-row"].ErrorCode)
	assert.Contains(t, stored["kimi-row"].UsageJSON, `"kimi-weekly"`, "the previous usage stays after a failed refresh")

	// The next cycle backs off instead of hammering the provider.
	callsBefore := len(upstream.calls())
	refreshed, _, skipped, err = refreshCPAUsageSnapshots(context.Background(), &CPAClient{Database: database}, time.Now().Add(-30*time.Minute), 50)
	require.NoError(t, err)
	assert.Zero(t, refreshed)
	assert.GreaterOrEqual(t, skipped, 1)
	assert.Len(t, upstream.calls(), callsBefore, "rate-limited credentials wait for their backoff")
}

func TestCPAUsageRefreshProviderFailures(t *testing.T) {
	for _, scenario := range []struct {
		status int
		class  string
	}{
		{http.StatusUnauthorized, "auth"},
		{http.StatusTooManyRequests, "rate_limit"},
		{http.StatusInternalServerError, "response"},
	} {
		database := newCPAUsageStore(t)
		const key = "synthetic-cpa-usage-key"
		files := `{"files":[{"auth_index":"kimi-row","name":"Kimi","provider":"kimi","status":"active"}]}`
		upstream := newCPASnapshotUpstream(t, key, files, map[string]string{"kimi-row": `{"usage":{"limit":200,"remaining":150}}`})
		source := model.CPASource{Name: "source", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-1", CreatedTime: 1, UpdatedTime: 1}
		require.NoError(t, database.Create(&source).Error)
		client := &CPAClient{Database: database}
		_, err := client.RefreshCredentialUsageWithSnapshot(context.Background(), source.Id, "rev-1", "kimi-row", true)
		require.NoError(t, err)
		upstream.setUsage("kimi-row", cpaSnapshotResponse{status: scenario.status, body: `{"error":"synthetic-upstream-body"}`})
		snapshot, err := client.RefreshCredentialUsageWithSnapshot(context.Background(), source.Id, "rev-1", "kimi-row", true)
		require.NoError(t, err)
		require.NotNil(t, snapshot)
		assert.Equal(t, scenario.class, snapshot.ErrorCode)
		assert.NotContains(t, string(snapshot.Usage), "synthetic-upstream-body")
		assert.Contains(t, string(snapshot.Usage), `"kimi-weekly"`, "previous usage is retained")
		encoded, err := common.Marshal(snapshot)
		require.NoError(t, err)
		assert.NotContains(t, string(encoded), "synthetic-upstream-body")
	}
}

func TestCPAUsageRefreshSeparatesManagementFailuresFromProcessing(t *testing.T) {
	database := newCPAUsageStore(t)
	const key = "synthetic-cpa-usage-key"
	files := `{"files":[{"auth_index":"kimi-row","name":"Kimi","provider":"kimi","status":"active"}]}`
	upstream := newCPASnapshotUpstream(t, key, files, map[string]string{
		"kimi-row": `{"usage":{"limit":200,"remaining":150}}`,
	})
	source := model.CPASource{Name: "source", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-1", CreatedTime: 1, UpdatedTime: 1}
	require.NoError(t, database.Create(&source).Error)
	now := time.Now().Unix()
	require.NoError(t, database.Create(&model.CPACredentialUsageSnapshot{
		SourceID: source.Id, AuthIndex: "kimi-row", AuthIndexHash: model.CPAUsageAuthIndexHash("kimi-row"),
		Provider: "kimi", UsageJSON: `{"stale":true}`, FetchedAt: now - 7200, UpdatedAt: now - 7200, SourceRevision: "rev-1",
	}).Error)

	// The management endpoint is unreachable: no provider probe happens and the
	// cycle must not report the credential as refreshed.
	client := &CPAClient{Database: database, HTTPClient: &http.Client{Transport: &cpaUsageFailingTransport{}}}
	refreshed, failed, skipped, err := refreshCPAUsageSnapshots(context.Background(), client, time.Now().Add(-30*time.Minute), 50)
	require.NoError(t, err)
	assert.Zero(t, refreshed, "a management failure is not a refreshed credential")
	assert.Equal(t, 1, failed, "a management or transport failure is counted as failed")
	assert.Zero(t, skipped)
}

// cpaUsageFailingTransport makes every management call fail as a transport error.
type cpaUsageFailingTransport struct{}

func (cpaUsageFailingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("synthetic transport failure")
}

func TestCPAUsageAutoRefreshRotatesPastSkippedSource(t *testing.T) {
	database := newCPAUsageStore(t)
	const key = "synthetic-cpa-usage-key"
	// 201 credentials of one source are unsupported, so every cycle skips them
	// without any provider request. The second source has one supported row.
	files := `{"files":[`
	for index := range 201 {
		if index > 0 {
			files += ","
		}
		files += fmt.Sprintf(`{"auth_index":"stuck-%03d","name":"stuck-%03d","provider":"vertex","status":"active"}`, index, index)
	}
	files += `]}`
	upstream := newCPASnapshotUpstream(t, key, files, map[string]string{})
	stuck := model.CPASource{Name: "stuck", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-stuck", CreatedTime: 1, UpdatedTime: 1}
	require.NoError(t, database.Create(&stuck).Error)

	other := model.CPASource{Name: "other", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-other", CreatedTime: 1, UpdatedTime: 1}
	require.NoError(t, database.Create(&other).Error)
	otherUpstream := newCPASnapshotUpstream(t, key, `{"files":[{"auth_index":"waiting","name":"waiting","provider":"kimi","status":"active"}]}`,
		map[string]string{"waiting": `{"usage":{"limit":200,"remaining":150}}`})
	require.NoError(t, database.Model(&model.CPASource{}).Where("id = ?", other.Id).Update("base_url", otherUpstream.server.URL).Error)

	now := time.Now().Unix()
	rows := make([]model.CPACredentialUsageSnapshot, 0, 201)
	for index := range 201 {
		authIndex := fmt.Sprintf("stuck-%03d", index)
		rows = append(rows, model.CPACredentialUsageSnapshot{
			SourceID: stuck.Id, AuthIndex: authIndex, AuthIndexHash: model.CPAUsageAuthIndexHash(authIndex),
			SourceRevision: "rev-stuck", Provider: "vertex", FetchedAt: now - 7200, UpdatedAt: now - 7200,
		})
	}
	require.NoError(t, database.CreateInBatches(&rows, 50).Error)
	require.NoError(t, database.Create(&model.CPACredentialUsageSnapshot{
		SourceID: other.Id, AuthIndex: "waiting", AuthIndexHash: model.CPAUsageAuthIndexHash("waiting"),
		SourceRevision: "rev-other", Provider: "kimi", FetchedAt: now - 7200, UpdatedAt: now - 7200,
	}).Error)

	client := &CPAClient{Database: database}
	cutoff := time.Now().Add(-30 * time.Minute)
	// The first cycle only sees the stuck source's head and skips every row.
	refreshed, _, skipped, err := refreshCPAUsageSnapshots(context.Background(), client, cutoff, 200)
	require.NoError(t, err)
	assert.Zero(t, refreshed)
	assert.Equal(t, 200, skipped)
	assert.Empty(t, otherUpstream.calls(), "the batch head is still the stuck source")

	// The next cycle must reach the other source instead of repeating the
	// same skipped rows forever.
	refreshed, _, _, err = refreshCPAUsageSnapshots(context.Background(), client, cutoff, 200)
	require.NoError(t, err)
	assert.Equal(t, 1, refreshed, "the rotated cycle reaches the supported credential")
	require.Len(t, otherUpstream.calls(), 1)
	stored, err := model.GetCPAUsageSnapshots(context.Background(), database, other.Id, "rev-other")
	require.NoError(t, err)
	require.NotNil(t, stored["waiting"])
	assert.Contains(t, stored["waiting"].UsageJSON, `"kimi-weekly"`)
}

func TestCPAUsageScheduledHandlerInterval(t *testing.T) {
	handler := cpaUsageRefreshHandler{}
	assert.Equal(t, cpaUsageRefreshTaskType, handler.Type())
	assert.Equal(t, 30*time.Minute, handler.Interval())
	_, scheduled := any(handler).(ScheduledSystemTaskHandler)
	assert.True(t, scheduled)
}
