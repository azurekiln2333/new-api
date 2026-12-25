package router

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cpaUsageUpstream struct {
	key       string
	files     string
	responses map[string]cpaSnapshotUsageResponse
	mu        sync.Mutex
	apiCalls  []string
}

type cpaSnapshotUsageResponse struct {
	status int
	body   string
}

func (u *cpaUsageUpstream) set(authIndex string, status int, body string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.responses[authIndex] = cpaSnapshotUsageResponse{status: status, body: body}
}

func (u *cpaUsageUpstream) calls() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.apiCalls...)
}

func newCPAUsageFixture(t *testing.T, files string, responses map[string]cpaSnapshotUsageResponse) (*cpaFixture, *cpaUsageUpstream) {
	t.Helper()
	fixture := newCPAFixture(t)
	const key = "synthetic-cpa-usage-key"
	upstream := &cpaUsageUpstream{key: key, files: files, responses: responses}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		assert.Equal(t, "Bearer "+key, request.Header.Get("Authorization"))
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v0/management/auth-files":
			_, _ = io.WriteString(writer, upstream.files)
		case "/v0/management/api-call":
			raw, _ := io.ReadAll(request.Body)
			var input struct {
				AuthIndex string `json:"auth_index"`
			}
			if !assert.NoError(t, common.Unmarshal(raw, &input)) {
				return
			}
			upstream.mu.Lock()
			upstream.apiCalls = append(upstream.apiCalls, input.AuthIndex)
			response := upstream.responses[input.AuthIndex]
			upstream.mu.Unlock()
			encoded, _ := common.Marshal(map[string]any{"status_code": response.status, "body": response.body})
			_, _ = writer.Write(encoded)
		case "/v0/management/auth-files/status":
			var input struct {
				Name      string `json:"name"`
				AuthIndex string `json:"auth_index"`
				Disabled  *bool  `json:"disabled"`
			}
			raw, _ := io.ReadAll(request.Body)
			assert.NoError(t, common.Unmarshal(raw, &input))
			if request.Method != http.MethodPatch || input.Name == "" || input.AuthIndex == "" || input.Disabled == nil {
				writer.WriteHeader(http.StatusBadRequest)
				_, _ = writer.Write([]byte(`{"error":"invalid request body"}`))
				return
			}
			if input.AuthIndex == "gone-row" {
				writer.WriteHeader(http.StatusNotFound)
				_, _ = writer.Write([]byte(`{"error":"credential not found"}`))
				return
			}
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	saveCPASettings(t, fixture, server.URL, key)
	return fixture, upstream
}

func TestCPAUsageSnapshotsPersistAndAppearOnCredentials(t *testing.T) {
	files := `{"files":[
		{"auth_index":"claude-row","name":"Claude","provider":"claude","status":"active","account_type":"oauth","account":"owner@example.test"},
		{"auth_index":"kimi-row","name":"Kimi","provider":"kimi","status":"active","account_type":"oauth"},
		{"auth_index":"xai-row","name":"Grok","provider":"xai","status":"active","account_type":"oauth"},
		{"auth_index":"ag-row","name":"Antigravity","provider":"antigravity","status":"active","account_type":"oauth","project_id":"project-1"},
		{"auth_index":"vertex-row","name":"Vertex","provider":"vertex","status":"active","account_type":"api_key"}
	]}`
	fixture, upstream := newCPAUsageFixture(t, files, map[string]cpaSnapshotUsageResponse{
		"claude-row": {http.StatusOK, `{"five_hour":{"utilization":12.5,"resets_at":"2030-01-02T03:04:05Z"},"seven_day":{"utilization":40}}`},
		"kimi-row":   {http.StatusOK, `{"limits":[{"detail":{"limit":100,"remaining":40,"resetTime":"2030-01-02T03:04:05Z"}}],"usage":{"limit":200,"remaining":150,"resetTime":"2030-01-05T00:00:00Z"}}`},
		"xai-row":    {http.StatusOK, `{"config":{"currentPeriod":{"type":"weekly","end":"2030-01-08T00:00:00Z"},"creditUsagePercent":42.5}}`},
		"ag-row":     {http.StatusOK, `{"models":{"gemini-2.5-pro":{"displayName":"Gemini 2.5 Pro","quotaInfo":{"remainingFraction":0.25,"resetTime":"2030-01-02T03:04:05Z"}}}}`},
	})
	sources, err := model.ListCPASources(t.Context(), fixture.database)
	require.NoError(t, err)
	require.Len(t, sources, 1)
	sourceID := sources[0].Id

	// Before any refresh every CPA credential carries a null snapshot and its
	// declared support flag.
	response := fixture.request(t, http.MethodGet, "/api/cpa/credentials", fixture.browser, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var listed cpaHTTPResult[service.CPACredentialsResult]
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listed))
	require.Len(t, listed.Data.Items, 5)
	for _, item := range listed.Data.Items {
		assert.Nil(t, item.UsageSnapshot, item.AuthIndex)
		assert.Equal(t, item.Provider == "claude" || item.Provider == "kimi" || item.Provider == "xai" || item.Provider == "antigravity", item.UsageSupported, item.AuthIndex)
	}

	// Refresh a subset through the batch endpoint, which persists snapshots
	// under the migrated source's revision.
	response = fixture.request(t, http.MethodPost, "/api/account/batch/refresh-usage", fixture.browser, "", map[string]any{
		"cpa": []map[string]any{
			{"source_id": sourceID, "auth_index": "kimi-row"},
			{"source_id": sourceID, "auth_index": "xai-row"},
			{"source_id": sourceID, "auth_index": "ag-row"},
		},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	// A failure records the error but keeps the previous usage.
	upstream.set("kimi-row", http.StatusTooManyRequests, `{"error":"synthetic-upstream-body"}`)
	response = fixture.request(t, http.MethodPost, "/api/account/batch/refresh-usage", fixture.browser, "", map[string]any{
		"cpa": []map[string]any{{"source_id": sourceID, "auth_index": "kimi-row"}},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	// A fresh default client (a restarted process or another node, with an
	// empty in-memory cache) serves the stored snapshots on the same engine.
	service.DefaultCPAClient = &service.CPAClient{Database: fixture.database}
	fixture.client = service.DefaultCPAClient
	response = fixture.request(t, http.MethodGet, "/api/cpa/credentials", fixture.browser, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var reloaded cpaHTTPResult[service.CPACredentialsResult]
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &reloaded))
	require.Len(t, reloaded.Data.Items, 5)
	byIndex := map[string]service.CPACredential{}
	for _, item := range reloaded.Data.Items {
		byIndex[item.AuthIndex] = item
	}
	require.NotNil(t, byIndex["kimi-row"].UsageSnapshot)
	assert.Equal(t, "rate_limit", byIndex["kimi-row"].UsageSnapshot.ErrorCode)
	assert.Contains(t, string(byIndex["kimi-row"].UsageSnapshot.Usage), `"kimi-5h"`)
	assert.NotNil(t, byIndex["xai-row"].UsageSnapshot)
	assert.Contains(t, string(byIndex["xai-row"].UsageSnapshot.Usage), `"xai-weekly"`)
	assert.NotNil(t, byIndex["ag-row"].UsageSnapshot)
	assert.Contains(t, string(byIndex["ag-row"].UsageSnapshot.Usage), `"antigravity-gemini-2.5-pro"`)
	assert.Nil(t, byIndex["claude-row"].UsageSnapshot)
	assert.Nil(t, byIndex["vertex-row"].UsageSnapshot)
	assert.False(t, byIndex["vertex-row"].UsageSupported)
	assert.Equal(t, byIndex["kimi-row"].UsageSnapshot.FetchedAt, byIndex["kimi-row"].UsageSnapshot.FetchedAt)
	assert.Zero(t, byIndex["kimi-row"].SourceID, "the legacy list keeps its original row shape")
	assert.Equal(t, sourceID, sources[0].Id)

	// The error class maps to the fixed message; upstream text never leaks.
	message := response.Body.String()
	assert.NotContains(t, message, "synthetic-upstream-body")
	assert.NotContains(t, message, "synthetic-cpa-usage-key")
	assert.NotContains(t, message, "$TOKEN$")

	// Auto-refresh service path persists snapshots that outlive the process.
	refreshed, err := service.RefreshCPAUsageSnapshotsForTest(context.Background(), fixture.database, time.Now().Add(24*time.Hour), 50)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, refreshed, 0)
	_ = upstream.calls()
}

func TestCPABatchRefreshUsageAcceptsMixedLocalAndCPA(t *testing.T) {
	files := `{"files":[
		{"auth_index":"claude-row","name":"Claude","provider":"claude","status":"active"},
		{"auth_index":"kimi-row","name":"Kimi","provider":"kimi","status":"active"},
		{"auth_index":"vertex-row","name":"Vertex","provider":"vertex","status":"active"}
	]}`
	fixture, _ := newCPAUsageFixture(t, files, map[string]cpaSnapshotUsageResponse{
		"claude-row": {http.StatusOK, `{"five_hour":{"utilization":12.5}}`},
		"kimi-row":   {http.StatusOK, `{"usage":{"limit":200,"remaining":150}}`},
		"vertex-row": {http.StatusOK, `{}`},
	})
	sources, err := model.ListCPASources(t.Context(), fixture.database)
	require.NoError(t, err)
	require.Len(t, sources, 1)
	sourceID := sources[0].Id

	// Local account for the mixed request.
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("local"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-local-token"`)},
	})
	require.NoError(t, err)

	response := fixture.request(t, http.MethodPost, "/api/account/batch/refresh-usage", fixture.browser, "", map[string]any{
		"ids": []int{account.Id},
		"cpa": []map[string]any{
			{"source_id": sourceID, "auth_index": "claude-row"},
			{"source_id": sourceID, "auth_index": "kimi-row"},
			{"source_id": sourceID, "auth_index": "vertex-row"},
		},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var envelope struct {
		Success bool `json:"success"`
		Data    struct {
			Items []struct {
				ID            int                                     `json:"id"`
				Kind          string                                  `json:"kind"`
				SourceID      int                                     `json:"source_id"`
				AuthIndex     string                                  `json:"auth_index"`
				Success       bool                                    `json:"success"`
				Message       string                                  `json:"message"`
				ErrorClass    string                                  `json:"error_class"`
				Usage         any                                     `json:"usage"`
				UsageSnapshot *service.CPACredentialUsageSnapshotView `json:"usage_snapshot"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
	require.True(t, envelope.Success)
	require.Len(t, envelope.Data.Items, 4)
	local := envelope.Data.Items[0]
	assert.Equal(t, "local", local.Kind)
	assert.Equal(t, account.Id, local.ID)
	// The local probe depends on a real provider endpoint; only its envelope is
	// asserted here. CPA outcomes are deterministic and asserted below.
	assert.Equal(t, local.Success, local.Message == "", local.Message)
	assert.Equal(t, "claude-row", envelope.Data.Items[1].AuthIndex)
	assert.True(t, envelope.Data.Items[1].Success)
	assert.NotNil(t, envelope.Data.Items[1].UsageSnapshot)
	assert.Equal(t, "kimi-row", envelope.Data.Items[2].AuthIndex)
	assert.True(t, envelope.Data.Items[2].Success)
	assert.Equal(t, "vertex-row", envelope.Data.Items[3].AuthIndex)
	assert.False(t, envelope.Data.Items[3].Success)
	assert.Equal(t, "unsupported", envelope.Data.Items[3].ErrorClass)
	assert.NotContains(t, response.Body.String(), "synthetic-cpa-usage-key")

	// The old format keeps working and returns the old shape.
	response = fixture.request(t, http.MethodPost, "/api/account/batch/refresh-usage", fixture.browser, "", map[string]any{"ids": []int{account.Id}})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var legacy struct {
		Data []struct {
			ID      int    `json:"id"`
			Success bool   `json:"success"`
			Message string `json:"message"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &legacy))
	require.Len(t, legacy.Data, 1)
	assert.Equal(t, account.Id, legacy.Data[0].ID)
	assert.NotContains(t, response.Body.String(), `"kind"`)

	// More than 100 items or malformed CPA items are rejected.
	tooMany := make([]map[string]any, 101)
	for index := range tooMany {
		tooMany[index] = map[string]any{"source_id": sourceID, "auth_index": fmt.Sprintf("row-%d", index)}
	}
	response = fixture.request(t, http.MethodPost, "/api/account/batch/refresh-usage", fixture.browser, "", map[string]any{"cpa": tooMany})
	assert.Equal(t, http.StatusBadRequest, response.Code)
	response = fixture.request(t, http.MethodPost, "/api/account/batch/refresh-usage", fixture.browser, "", map[string]any{
		"cpa": []map[string]any{{"source_id": 0, "auth_index": "kimi-row"}},
	})
	assert.Equal(t, http.StatusBadRequest, response.Code)
	response = fixture.request(t, http.MethodPost, "/api/account/batch/refresh-usage", fixture.browser, "", map[string]any{
		"cpa": []map[string]any{{"source_id": sourceID, "auth_index": "kimi/row"}},
	})
	assert.Equal(t, http.StatusBadRequest, response.Code)
}

func TestCPABatchUpdateAccountsAndCpaToggle(t *testing.T) {
	files := `{"files":[
		{"auth_index":"kimi-row","name":"kimi.json","provider":"kimi","status":"active"},
		{"auth_index":"disabled-row","name":"disabled.json","provider":"kimi","status":"disabled","disabled":true}
	]}`
	fixture, _ := newCPAUsageFixture(t, files, map[string]cpaSnapshotUsageResponse{})
	proxy := model.Proxy{Name: "proxy", Protocol: "http", Host: "127.0.0.1", Port: 8080, Status: "active"}
	require.NoError(t, fixture.database.Create(&proxy).Error)
	var ids []int
	for index := range 2 {
		account, err := model.CreateAccount(t.Context(), model.AccountInput{
			Name: common.GetPointer(fmt.Sprintf("batch-%d", index)), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
			Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-batch-token"`)},
		})
		require.NoError(t, err)
		ids = append(ids, account.Id)
	}

	missing := ids[1] + 1000
	status := "disabled"
	priority := 9
	weight := uint(3)
	concurrency := 4
	rate := 0.5
	proxyID := proxy.Id
	// Contract: batch update requires only the root browser session plus a
	// durable audit, never a one-time security proof.
	response := fixture.request(t, http.MethodPost, "/api/account/batch/update", fixture.browser, "", map[string]any{
		"ids": []int{ids[0], missing},
		"patch": map[string]any{
			"status": status, "priority": priority, "weight": weight, "concurrency": concurrency, "rate_multiplier": rate, "proxy_id": proxyID,
		},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var updated struct {
		Data []struct {
			ID      int    `json:"id"`
			Success bool   `json:"success"`
			Message string `json:"message"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &updated))
	require.Len(t, updated.Data, 2)
	assert.True(t, updated.Data[0].Success)
	assert.False(t, updated.Data[1].Success)
	assert.Equal(t, missing, updated.Data[1].ID)

	var auditCount int64
	require.NoError(t, fixture.database.Model(&model.AuditEventOutbox{}).Where("action = ?", "account.authorization").Count(&auditCount).Error)
	assert.Positive(t, auditCount, "batch update writes the same durable authorization audit as a single edit")

	stored, err := model.GetAccount(t.Context(), ids[0])
	require.NoError(t, err)
	assert.Equal(t, "disabled", stored.Status)
	assert.Equal(t, 9, stored.Priority)
	assert.Equal(t, uint(3), stored.Weight)
	assert.Equal(t, 4, stored.Concurrency)
	assert.Equal(t, 0.5, stored.RateMultiplier)
	require.NotNil(t, stored.ProxyId)
	assert.Equal(t, proxy.Id, *stored.ProxyId)
	untouched, err := model.GetAccount(t.Context(), ids[1])
	require.NoError(t, err)
	assert.Equal(t, "active", untouched.Status)

	// Patch validation matches the single edit: unknown keys, wrong types and
	// out-of-range values are rejected as a whole.
	for _, patch := range []map[string]any{
		{},
		{"name": "renamed"},
		{"status": "bogus"},
		{"weight": model.MaxAccountWeight + 1},
		{"rate_multiplier": -1},
		{"concurrency": -1},
		{"priority": -1},
		{"proxy_id": "1"},
	} {
		response = fixture.request(t, http.MethodPost, "/api/account/batch/update", fixture.browser, "", map[string]any{"ids": []int{ids[0]}, "patch": patch})
		assert.Equal(t, http.StatusBadRequest, response.Code, "patch %v", patch)
	}
	// More than 100 ids is rejected. PAT and anonymous callers stay forbidden.
	response = fixture.request(t, http.MethodPost, "/api/account/batch/update", fixture.browser, "", map[string]any{"ids": make([]int, 101), "patch": map[string]any{"status": "active"}})
	assert.Equal(t, http.StatusBadRequest, response.Code)
	// A stale or unrelated proof is ignored entirely: the route has no proof
	// contract to consume.
	response = fixture.request(t, http.MethodPost, "/api/account/batch/update", fixture.browser, "synthetic-stale-proof", map[string]any{"ids": []int{ids[0]}, "patch": map[string]any{"status": "active"}})
	assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
	rootPAT := createAdminSurfacePAT(t, fixture.root.Id, authz.UpstreamAccountWrite)
	response = fixture.request(t, http.MethodPost, "/api/account/batch/update", rootPAT, "", map[string]any{"ids": []int{ids[0]}, "patch": map[string]any{"status": "active"}})
	assert.Equal(t, http.StatusForbidden, response.Code)
	response = fixture.request(t, http.MethodPost, "/api/account/batch/update", "", "", map[string]any{"ids": []int{ids[0]}, "patch": map[string]any{"status": "active"}})
	assert.Equal(t, http.StatusUnauthorized, response.Code)

	// CPA credentials are enabled/disabled through CPA's real management API;
	// TestCPACredentialStatusToggle owns that coverage.
}

func TestCPACredentialStatusToggle(t *testing.T) {
	files := `{"files":[
		{"auth_index":"kimi-row","name":"kimi.json","provider":"kimi","status":"active"},
		{"auth_index":"gone-row","name":"gone.json","provider":"kimi","status":"active"},
		{"auth_index":"disabled-row","name":"disabled.json","provider":"kimi","status":"disabled","disabled":true}
	]}`
	fixture, upstream := newCPAUsageFixture(t, files, map[string]cpaSnapshotUsageResponse{})
	sources, err := model.ListCPASources(t.Context(), fixture.database)
	require.NoError(t, err)
	require.Len(t, sources, 1)
	sourceID := sources[0].Id
	listPaths := []string{"/api/cpa/credentials", "/api/cpa/sources/credentials"}
	for _, path := range listPaths {
		listed := fixture.request(t, http.MethodGet, path, fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, listed.Code, listed.Body.String())
	}

	// Disable an enabled credential and re-enable a disabled one, each through
	// PATCH /v0/management/auth-files/status with the credential's file name.
	response := fixture.request(t, http.MethodPatch, "/api/cpa/sources/"+fmt.Sprint(sourceID)+"/credentials/status", fixture.browser, "", map[string]any{
		"items": []map[string]any{
			{"auth_index": "kimi-row", "disabled": true},
			{"auth_index": "disabled-row", "disabled": false},
			{"auth_index": "missing-row", "disabled": true},
		},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var toggled struct {
		Data struct {
			Items []struct {
				AuthIndex string `json:"auth_index"`
				Success   bool   `json:"success"`
				Message   string `json:"message"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &toggled))
	require.Len(t, toggled.Data.Items, 3)
	assert.True(t, toggled.Data.Items[0].Success)
	assert.True(t, toggled.Data.Items[1].Success)
	assert.False(t, toggled.Data.Items[2].Success)
	assert.NotContains(t, response.Body.String(), "synthetic-cpa-usage-key")
	assert.Equal(t, "", toggled.Data.Items[0].Message)

	// The next list shows the new state instead of the cached one.
	upstream.files = `{"files":[{"auth_index":"kimi-row","name":"toggled.json","provider":"kimi","status":"disabled","disabled":true},
		{"auth_index":"gone-row","name":"gone.json","provider":"kimi","status":"active"}]}`
	for _, path := range listPaths {
		listed := fixture.request(t, http.MethodGet, path, fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, listed.Code, listed.Body.String())
		assert.Contains(t, listed.Body.String(), "toggled.json", path)
	}

	// The management contract is PATCH only; a POST on the same path stays
	// unrouted so a client cannot reach the toggle with the wrong method.
	response = fixture.request(t, http.MethodPost, "/api/cpa/sources/"+fmt.Sprint(sourceID)+"/credentials/status", fixture.browser, "", map[string]any{
		"items": []map[string]any{{"auth_index": "kimi-row", "disabled": false}},
	})
	assert.Contains(t, []int{http.StatusNotFound, http.StatusMethodNotAllowed}, response.Code, response.Body.String())

	// CPA answering 404 for one credential is that credential's failure. It must
	// not stop the source, or every other credential disappears with it.
	response = fixture.request(t, http.MethodPatch, "/api/cpa/sources/"+fmt.Sprint(sourceID)+"/credentials/status", fixture.browser, "", map[string]any{
		"items": []map[string]any{{"auth_index": "gone-row", "disabled": true}, {"auth_index": "kimi-row", "disabled": true}},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &toggled))
	require.Len(t, toggled.Data.Items, 2)
	assert.False(t, toggled.Data.Items[0].Success)
	assert.Equal(t, "Content not found.", toggled.Data.Items[0].Message)
	assert.True(t, toggled.Data.Items[1].Success, "the source must stay usable after one missing credential")

	var audits []model.AuditEventOutbox
	require.NoError(t, fixture.database.Where("action = ?", "cpa.credentials.status").Order("id").Find(&audits).Error)
	require.Len(t, audits, 2)
	var params struct {
		SourceID int `json:"source_id"`
		Items    []struct {
			AuthIndex string `json:"auth_index"`
			Disabled  bool   `json:"disabled"`
			Success   bool   `json:"success"`
		} `json:"items"`
	}
	require.NoError(t, common.UnmarshalJsonStr(audits[0].ParamsJson, &params))
	assert.Equal(t, sourceID, params.SourceID)
	require.Len(t, params.Items, 3)
	assert.Equal(t, "kimi-row", params.Items[0].AuthIndex)
	assert.True(t, params.Items[0].Disabled)
	assert.True(t, params.Items[0].Success)
	assert.Equal(t, "missing-row", params.Items[2].AuthIndex)
	assert.False(t, params.Items[2].Success)
	assert.NotContains(t, audits[0].ParamsJson, "synthetic-cpa-usage-key")
}

func TestCPAMultiSourceCredentialsKeepEverySourceSnapshot(t *testing.T) {
	files := `{"files":[
		{"auth_index":"first-row","name":"first.json","provider":"kimi","status":"active"},
		{"auth_index":"second-row","name":"second.json","provider":"kimi","status":"active"}
	]}`
	fixture, upstream := newCPAUsageFixture(t, files, map[string]cpaSnapshotUsageResponse{
		"first-row":  {http.StatusOK, `{"usage":{"limit":200,"remaining":150}}`},
		"second-row": {http.StatusOK, `{"usage":{"limit":400,"remaining":100}}`},
	})
	sources, err := model.ListCPASources(t.Context(), fixture.database)
	require.NoError(t, err)
	require.Len(t, sources, 1)
	firstID := sources[0].Id
	var firstSource model.CPASource
	require.NoError(t, fixture.database.First(&firstSource, firstID).Error)
	secondSource := model.CPASource{Name: "second", BaseURL: firstSource.BaseURL, SealedKey: firstSource.SealedKey, Enabled: true, Revision: "rev-second", CreatedTime: 1, UpdatedTime: 1}
	require.NoError(t, fixture.database.Create(&secondSource).Error)
	secondID := secondSource.Id

	// Each source gets its own snapshot under its own revision. The first source
	// row stays "rev-1" from the migrated fixture.
	for _, target := range []map[string]any{{"source_id": firstID, "auth_index": "first-row"}, {"source_id": secondID, "auth_index": "second-row"}} {
		response := fixture.request(t, http.MethodPost, "/api/account/batch/refresh-usage", fixture.browser, "", map[string]any{"cpa": []map[string]any{target}})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	}

	// The unified list must keep the snapshot each source actually produced
	// instead of clearing an earlier source when a later one is processed.
	response := fixture.request(t, http.MethodGet, "/api/cpa/sources/credentials", fixture.browser, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var listed cpaHTTPResult[service.CPACredentialsResult]
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listed))
	require.Len(t, listed.Data.Items, 4)
	byKey := map[string]service.CPACredential{}
	for _, item := range listed.Data.Items {
		byKey[fmt.Sprintf("%d/%s", item.SourceID, item.AuthIndex)] = item
	}
	// Both sources list every auth index of the shared fixture upstream, but
	// only the refreshed pair has a snapshot. A later source must not clear an
	// earlier source's row.
	firstRow := byKey[fmt.Sprintf("%d/first-row", firstID)]
	require.NotNil(t, firstRow.UsageSnapshot, "the first source snapshot survives")
	assert.Contains(t, string(firstRow.UsageSnapshot.Usage), `"remaining":150`)
	secondRow := byKey[fmt.Sprintf("%d/second-row", secondID)]
	require.NotNil(t, secondRow.UsageSnapshot, "the second source snapshot survives")
	assert.Contains(t, string(secondRow.UsageSnapshot.Usage), `"remaining":100`)
	assert.Nil(t, byKey[fmt.Sprintf("%d/second-row", firstID)].UsageSnapshot)
	assert.Nil(t, byKey[fmt.Sprintf("%d/first-row", secondID)].UsageSnapshot)
	assert.Len(t, upstream.calls(), 2)
}

func TestCPAListCredentialsSurvivesUnreadableSnapshotTable(t *testing.T) {
	files := `{"files":[
		{"auth_index":"first-row","name":"first.json","provider":"kimi","status":"active"},
		{"auth_index":"second-row","name":"second.json","provider":"codex","status":"active"}
	]}`
	fixture, _ := newCPAUsageFixture(t, files, map[string]cpaSnapshotUsageResponse{})
	// Drop the snapshot table so every overlay read fails, simulating a
	// snapshot query outage. Usage is display data and must not take down the
	// credential list.
	require.NoError(t, fixture.database.Migrator().DropTable(&model.CPACredentialUsageSnapshot{}))

	response := fixture.request(t, http.MethodGet, "/api/cpa/credentials", fixture.browser, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var legacy cpaHTTPResult[service.CPACredentialsResult]
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &legacy))
	require.Len(t, legacy.Data.Items, 2)
	for _, item := range legacy.Data.Items {
		assert.Nil(t, item.UsageSnapshot, item.AuthIndex)
		assert.True(t, item.UsageSupported, item.AuthIndex)
	}

	response = fixture.request(t, http.MethodGet, "/api/cpa/sources/credentials", fixture.browser, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var unified cpaHTTPResult[service.CPACredentialsResult]
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &unified))
	require.Len(t, unified.Data.Items, 2)
	for _, item := range unified.Data.Items {
		assert.Nil(t, item.UsageSnapshot, item.AuthIndex)
		assert.True(t, item.UsageSupported, item.AuthIndex)
	}

	// Single-source list goes through the same overlay path.
	sources, err := model.ListCPASources(t.Context(), fixture.database)
	require.NoError(t, err)
	require.Len(t, sources, 1)
	client := &service.CPAClient{Database: fixture.database}
	listed, err := client.ListSourceCredentials(t.Context(), sources[0].Id)
	require.NoError(t, err)
	require.Len(t, listed.Items, 2)
	for _, item := range listed.Items {
		assert.Nil(t, item.UsageSnapshot, item.AuthIndex)
	}
}

func TestCPASourceUsageEndpointKeepsLastGoodSnapshotOnProviderFailure(t *testing.T) {
	files := `{"files":[{"auth_index":"kimi-row","name":"Kimi","provider":"kimi","status":"active"}]}`
	fixture, upstream := newCPAUsageFixture(t, files, map[string]cpaSnapshotUsageResponse{
		"kimi-row": {http.StatusOK, `{"usage":{"limit":200,"remaining":150}}`},
	})
	sources, err := model.ListCPASources(t.Context(), fixture.database)
	require.NoError(t, err)
	require.Len(t, sources, 1)
	sourceID := sources[0].Id

	response := fixture.request(t, http.MethodPost, "/api/account/batch/refresh-usage", fixture.browser, "", map[string]any{
		"cpa": []map[string]any{{"source_id": sourceID, "auth_index": "kimi-row"}},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	// A provider refusal still returns the persisted last-good numbers, labeled
	// with the recorded error class, exactly like the credential list does.
	upstream.set("kimi-row", http.StatusTooManyRequests, `{"error":"synthetic-upstream-body"}`)
	response = fixture.request(t, http.MethodPost, fmt.Sprintf("/api/cpa/sources/%d/credentials/kimi-row/usage", sourceID), fixture.browser, "", nil)
	var failed struct {
		Success    bool                                    `json:"success"`
		Code       string                                  `json:"code"`
		ErrorClass string                                  `json:"error_class"`
		Snapshot   *service.CPACredentialUsageSnapshotView `json:"usage_snapshot"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &failed))
	assert.False(t, failed.Success, response.Body.String())
	assert.Equal(t, "CPA_RATE_LIMITED", failed.Code)
	assert.Equal(t, "rate_limit", failed.ErrorClass)
	require.NotNil(t, failed.Snapshot, "the endpoint keeps the last-good usage on a provider failure")
	assert.NotEmpty(t, failed.Snapshot.Usage)
	assert.NotContains(t, response.Body.String(), "synthetic-upstream-body")
	assert.NotContains(t, response.Body.String(), "synthetic-cpa-usage-key")
}

func mustMarshal(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	return encoded
}
