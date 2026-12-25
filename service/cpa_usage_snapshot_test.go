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
	// failCalls makes /api-call answer 502 so the probe transport fails while
	// the auth-files list still works.
	failCalls bool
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
			upstream.mu.Lock()
			fail := upstream.failCalls
			upstream.mu.Unlock()
			if fail {
				writer.WriteHeader(http.StatusBadGateway)
				_, _ = writer.Write([]byte(`{"error":"synthetic"}`))
				return
			}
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

// TestCPAMultiSourceLegacySnapshotIsNotEmpty covers the legacy single-source
// list endpoint with two sources configured: settings.Revision no longer equals
// either source's revision, so the legacy overlay must fall back to the per-
// source rows instead of returning nil snapshots for every credential.
func TestCPAMultiSourceLegacySnapshotIsNotEmpty(t *testing.T) {
	database := newCPAUsageStore(t)
	const key = "synthetic-cpa-usage-key"
	files := `{"files":[{"auth_index":"kimi-row","name":"Kimi","provider":"kimi","status":"active"}]}`
	upstream := newCPASnapshotUpstream(t, key, files, map[string]string{"kimi-row": `{"usage":{"limit":200,"remaining":150}}`})
	first := model.CPASource{Name: "first", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-first", CreatedTime: 1, UpdatedTime: 1}
	second := model.CPASource{Name: "second", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-second", CreatedTime: 1, UpdatedTime: 1}
	require.NoError(t, database.Create(&first).Error)
	require.NoError(t, database.Create(&second).Error)
	legacyKey, err := common.SealSecret([]byte(key), "options/cpa.management_key")
	require.NoError(t, err)
	require.NoError(t, database.Create(&[]model.Option{
		{Key: "cpa.base_url", Value: upstream.server.URL},
		{Key: "cpa.management_key", Value: legacyKey},
		{Key: "cpa.dispatch_state", Value: `{"revision":"rev-legacy"}`},
	}).Error)

	client := &CPAClient{Database: database}
	_, err = client.RefreshCredentialUsageWithSnapshot(context.Background(), first.Id, first.Revision, "kimi-row", true)
	require.NoError(t, err)

	listed, err := client.ListCredentials(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, listed.Items)
	seen := false
	for _, item := range listed.Items {
		if item.UsageSnapshot != nil {
			seen = true
		}
	}
	assert.True(t, seen, "legacy ListCredentials must still serve persisted snapshots when multiple sources exist")
}

func TestCPAUsageScheduledHandlerInterval(t *testing.T) {
	handler := cpaUsageRefreshHandler{}
	assert.Equal(t, cpaUsageRefreshTaskType, handler.Type())
	assert.Equal(t, 30*time.Minute, handler.Interval())
	assert.Less(t, cpaUsageRefreshCutoff, handler.Interval(), "rows fetched by one run must be due again on the next run")
	_, scheduled := any(handler).(ScheduledSystemTaskHandler)
	assert.True(t, scheduled)
}

func (upstream *cpaSnapshotUpstream) setFailCalls(fail bool) {
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	upstream.failCalls = fail
}

// A cycle that ran out of time must leave the rows it never reached at the head
// of the queue for the next one.
func TestCPAUsageRefreshContinuesAfterDeadline(t *testing.T) {
	database := newCPAUsageStore(t)
	const key = "synthetic-cpa-usage-key"
	files := `{"files":[`
	for index := range 4 {
		if index > 0 {
			files += ","
		}
		files += fmt.Sprintf(`{"auth_index":"row-%d","name":"row-%d","provider":"kimi","status":"active"}`, index, index)
	}
	files += `]}`
	usage := map[string]string{}
	for index := range 4 {
		usage[fmt.Sprintf("row-%d", index)] = `{"usage":{"limit":200,"remaining":150}}`
	}
	upstream := newCPASnapshotUpstream(t, key, files, usage)
	source := model.CPASource{Name: "source", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-1", CreatedTime: 1, UpdatedTime: 1}
	require.NoError(t, database.Create(&source).Error)
	now := time.Now().Unix()
	for index := range 4 {
		authIndex := fmt.Sprintf("row-%d", index)
		require.NoError(t, database.Create(&model.CPACredentialUsageSnapshot{
			SourceID: source.Id, AuthIndex: authIndex, AuthIndexHash: model.CPAUsageAuthIndexHash(authIndex),
			Provider: "kimi", UsageJSON: `{"stale":true}`, FetchedAt: now - 7200, UpdatedAt: now - 7200, SourceRevision: "rev-1",
		}).Error)
	}
	client := &CPAClient{Database: database}
	cutoff := time.Now().Add(-30 * time.Minute)

	// Cycle one runs out of time right after the first credential: the cycle is
	// cut short before the rest of the batch is examined.
	ctx, cancel := context.WithCancel(context.Background())
	refreshed, _, _, err := refreshCPAUsageSnapshotsWithHook(ctx, client, cutoff, 4, func(authIndex string) {
		if authIndex == "row-0" {
			cancel()
		}
	})
	cancel()
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, refreshed)
	stored, err := model.GetCPAUsageSnapshots(context.Background(), database, source.Id, "rev-1")
	require.NoError(t, err)
	assert.Contains(t, stored["row-0"].UsageJSON, `"kimi-weekly"`, "the first row is refreshed")
	for _, authIndex := range []string{"row-1", "row-2", "row-3"} {
		assert.Contains(t, stored[authIndex].UsageJSON, `"stale":true`, authIndex+" is not refreshed yet")
	}
	// Cycle two picks up where cycle one stopped, so the next batch starts
	// after row-0; the cancelled cycle must not have rotated the untouched
	// rows to the back of the queue.
	callsBefore := len(upstream.calls())
	refreshed, _, _, err = refreshCPAUsageSnapshots(context.Background(), client, cutoff, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, refreshed)
	callsAfter := upstream.calls()[callsBefore:]
	require.Len(t, callsAfter, 1)
	assert.Equal(t, "row-1", callsAfter[0]["auth_index"])
	stored, err = model.GetCPAUsageSnapshots(context.Background(), database, source.Id, "rev-1")
	require.NoError(t, err)
	assert.Contains(t, stored["row-1"].UsageJSON, `"kimi-weekly"`)
	assert.Contains(t, stored["row-2"].UsageJSON, `"stale":true`)

	// Cycles three and four reach the two remaining stale rows in order.
	refreshed, _, _, err = refreshCPAUsageSnapshots(context.Background(), client, cutoff, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, refreshed)
	callsAfter = upstream.calls()[callsBefore+1:]
	require.Len(t, callsAfter, 1)
	assert.Equal(t, "row-2", callsAfter[0]["auth_index"])
	refreshed, _, _, err = refreshCPAUsageSnapshots(context.Background(), client, cutoff, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, refreshed)
	callsAfter = upstream.calls()[callsBefore+2:]
	require.Len(t, callsAfter, 1)
	assert.Equal(t, "row-3", callsAfter[0]["auth_index"])
}

// TestCPAUsageRefreshPersistsManagementFailureAndBacksOff covers a transport
// failure on the provider probe: the credential must be remembered as failed so
// the next cycle waits for the backoff instead of probing it again, and the
// last good usage must survive.
func TestCPAUsageRefreshPersistsManagementFailureAndBacksOff(t *testing.T) {
	database := newCPAUsageStore(t)
	const key = "synthetic-cpa-usage-key"
	files := `{"files":[{"auth_index":"kimi-row","name":"Kimi","provider":"kimi","status":"active"}]}`
	upstream := newCPASnapshotUpstream(t, key, files, map[string]string{"kimi-row": `{"usage":{"limit":200,"remaining":150}}`})
	source := model.CPASource{Name: "source", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-1", CreatedTime: 1, UpdatedTime: 1}
	require.NoError(t, database.Create(&source).Error)
	client := &CPAClient{Database: database}
	_, err := client.RefreshCredentialUsageWithSnapshot(context.Background(), source.Id, "rev-1", "kimi-row", true)
	require.NoError(t, err)
	upstream.mu.Lock()
	upstream.apiCalls = nil
	upstream.mu.Unlock()
	// Force the row stale so it is a candidate again.
	require.NoError(t, database.Model(&model.CPACredentialUsageSnapshot{}).
		Where("source_id = ? AND auth_index = ?", source.Id, "kimi-row").
		UpdateColumn("fetched_at", time.Now().Add(-2*time.Hour).Unix()).Error)

	// Fail only after the list is cached: the probe transport dies, the
	// management list still answers from the one-minute cache.
	upstream.setFailCalls(true)
	refreshed, failed, skipped, err := refreshCPAUsageSnapshots(context.Background(), client, time.Now().Add(-30*time.Minute), 50)
	require.NoError(t, err)
	assert.Zero(t, refreshed)
	assert.Equal(t, 1, failed)
	assert.Zero(t, skipped)
	stored, err := model.GetCPAUsageSnapshots(context.Background(), database, source.Id, "rev-1")
	require.NoError(t, err)
	require.NotNil(t, stored["kimi-row"])
	assert.NotEmpty(t, stored["kimi-row"].ErrorCode, "a transport failure is persisted on the snapshot")
	assert.Greater(t, stored["kimi-row"].ErrorAt, int64(0))
	assert.Contains(t, stored["kimi-row"].UsageJSON, `"kimi-weekly"`, "last good usage survives")

	// The next cycle skips the row inside its backoff: no provider probe.
	// The failure is persisted on the snapshot, so the row carries its backoff.
	callsBefore := len(upstream.calls())
	refreshed, failed, skipped, err = refreshCPAUsageSnapshots(context.Background(), client, time.Now().Add(-30*time.Minute), 50)
	require.NoError(t, err)
	assert.Zero(t, refreshed)
	assert.Zero(t, failed, "the failed row is skipped inside its backoff")
	assert.Equal(t, 1, skipped, "the failed row is skipped inside its backoff")
	assert.Len(t, upstream.calls(), callsBefore, "backed-off row is not probed again")
	candidates, err := model.ListCPAUsageRefreshCandidates(context.Background(), database, time.Now().Add(-30*time.Minute).Unix(), 50)
	require.NoError(t, err)
	inBackoff := false
	for _, candidate := range candidates {
		if candidate.AuthIndex == "kimi-row" && cpaUsageInBackoff(candidate, time.Now()) {
			inBackoff = true
		}
	}
	assert.True(t, inBackoff, "the failed row is in backoff")
	stored, err = model.GetCPAUsageSnapshots(context.Background(), database, source.Id, "rev-1")
	require.NoError(t, err)
	assert.Equal(t, 1, len(stored))
	assert.NotEmpty(t, stored["kimi-row"].ErrorCode)
	assert.Contains(t, []string{"network", "uncertain", "auth", "timeout", "cancelled", "response"}, stored["kimi-row"].ErrorCode)
}

// A source that was configured before usage snapshots existed, or a credential
// added to CPA later, has no row yet. The schedule must pull it on its own.
func TestCPAUsageRefreshPullsCredentialsWithoutSnapshot(t *testing.T) {
	database := newCPAUsageStore(t)
	const key = "synthetic-cpa-usage-key"
	files := `{"files":[
		{"auth_index":"new-a","name":"A","provider":"kimi","status":"active"},
		{"auth_index":"new-b","name":"B","provider":"kimi","status":"active"},
		{"auth_index":"off","name":"Off","provider":"kimi","status":"disabled","disabled":true},
		{"auth_index":"unsupported","name":"Vertex","provider":"vertex","status":"active"}
	]}`
	usage := `{"usage":{"limit":200,"remaining":150}}`
	upstream := newCPASnapshotUpstream(t, key, files, map[string]string{"new-a": usage, "new-b": usage})
	source := model.CPASource{Name: "source", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-1", CreatedTime: 1, UpdatedTime: 1}
	require.NoError(t, database.Create(&source).Error)
	paused := model.CPASource{Name: "paused", BaseURL: upstream.server.URL, SealedKey: sealCPAUsageTestKey(t, key), Enabled: true, Revision: "rev-2", CreatedTime: 1, UpdatedTime: 1}
	require.NoError(t, database.Create(&paused).Error)
	require.NoError(t, database.Model(&paused).UpdateColumn("enabled", false).Error)
	client := &CPAClient{Database: database}
	cutoff := time.Now().Add(-cpaUsageRefreshCutoff)

	// The batch limit also bounds first-time pulls.
	refreshed, failed, _, err := refreshCPAUsageSnapshots(context.Background(), client, cutoff, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, refreshed)
	assert.Zero(t, failed)
	refreshed, _, _, err = refreshCPAUsageSnapshots(context.Background(), client, cutoff, 50)
	require.NoError(t, err)
	assert.Equal(t, 1, refreshed)

	stored, err := model.GetCPAUsageSnapshots(context.Background(), database, source.Id, "rev-1")
	require.NoError(t, err)
	require.Len(t, stored, 2, "disabled and unsupported credentials get no row")
	assert.Contains(t, stored["new-a"].UsageJSON, `"kimi-weekly"`)
	assert.Contains(t, stored["new-b"].UsageJSON, `"kimi-weekly"`)
	other, err := model.GetCPAUsageSnapshots(context.Background(), database, paused.Id, "rev-2")
	require.NoError(t, err)
	assert.Empty(t, other, "a disabled source is never probed")

	refreshed, _, _, err = refreshCPAUsageSnapshots(context.Background(), client, cutoff, 50)
	require.NoError(t, err)
	assert.Zero(t, refreshed, "fresh rows are not pulled again")
	assert.Len(t, upstream.calls(), 2)
}

func TestRequestCPAUsageRefreshJoinsTheQueuedRun(t *testing.T) {
	database := newCPAUsageStore(t)
	require.NoError(t, database.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))
	RequestCPAUsageRefresh(context.Background())
	RequestCPAUsageRefresh(context.Background())
	var count int64
	require.NoError(t, database.Model(&model.SystemTask{}).Where("type = ?", cpaUsageRefreshTaskType).Count(&count).Error)
	assert.EqualValues(t, 1, count, "saving two sources in a row queues one run")
}
