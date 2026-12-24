package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fingerprintBankTestRouter mounts the bank endpoints with the caller identity
// fixed in the middleware stack, so the handler reads the same context keys the
// real authentication middleware sets.
func fingerprintBankTestRouter(actorID int, username string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", actorID)
		c.Set("username", username)
		c.Set("role", common.RoleAdminUser)
		c.Next()
	})
	option := router.Group("/api/option")
	option.GET("/fingerprint_bank", GetFingerprintBankStatus)
	option.GET("/fingerprint_bank/update", GetFingerprintBankUpdateTask)
	option.POST("/fingerprint_bank/update", UpdateFingerprintBank)
	return router
}

func setupFingerprintBankController(t *testing.T) {
	t.Helper()
	setupAccessTokenAudit(t)
	tables := []any{&model.FingerprintBank{}, &model.FingerprintBankChunk{}, &model.SystemTask{}, &model.SystemTaskLock{}}
	require.NoError(t, model.DB.AutoMigrate(tables...))
	t.Cleanup(func() {
		require.NoError(t, model.DB.Migrator().DropTable(tables...))
	})
}

type fingerprintBankTaskResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    struct {
		TaskID string `json:"task_id"`
		Status string `json:"status"`
		Active bool   `json:"active"`
		Error  string `json:"error"`
	} `json:"data"`
}

// TestFingerprintBankUpdateReturnsBeforeTheDownloadFinishes is the HTTP
// contract: the confirmed release is verified, the task is queued and the
// request returns at once with the task identity. A second click returns the
// same task instead of queueing another one, and the status endpoint reports
// that running task to a fresh page load.
func TestFingerprintBankUpdateReturnsBeforeTheDownloadFinishes(t *testing.T) {
	setupFingerprintBankController(t)
	// The production fetcher would reach the two official hosts; this stub never
	// answers any download. Only the bundle check the request performs itself
	// is served, from an in-test file-style handler.
	server := startFingerprintBankBundleServer(t)
	restore := service.StubFingerprintBankUpdateFetcher([]string{server + "/data/"})
	t.Cleanup(restore)
	router := fingerprintBankTestRouter(7, "operator")

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/option/fingerprint_bank/update", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var response fingerprintBankTaskResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success, response.Message)
	assert.NotEmpty(t, response.Data.TaskID)
	assert.True(t, response.Data.Active)

	// A second click while the first is queued returns the same task.
	second := httptest.NewRecorder()
	router.ServeHTTP(second, httptest.NewRequest(http.MethodPost, "/api/option/fingerprint_bank/update", strings.NewReader(`{}`)))
	require.Equal(t, http.StatusOK, second.Code, second.Body.String())
	var repeated fingerprintBankTaskResponse
	require.NoError(t, json.Unmarshal(second.Body.Bytes(), &repeated))
	assert.Equal(t, response.Data.TaskID, repeated.Data.TaskID)

	// A fresh page load reads the same running task from the status endpoint.
	status := httptest.NewRecorder()
	router.ServeHTTP(status, httptest.NewRequest(http.MethodGet, "/api/option/fingerprint_bank/update", nil))
	require.Equal(t, http.StatusOK, status.Code, status.Body.String())
	var running fingerprintBankTaskResponse
	require.NoError(t, json.Unmarshal(status.Body.Bytes(), &running))
	require.True(t, running.Success, running.Message)
	assert.Equal(t, response.Data.TaskID, running.Data.TaskID)
	assert.True(t, running.Data.Active)
}

// TestFingerprintBankUpdateSurvivesRequestCancel proves the queued task does not
// inherit the request context: the request is cancelled right after the
// response, the way a closed browser cancels it, and the task row is still
// pending for the runner.
func TestFingerprintBankUpdateSurvivesRequestCancel(t *testing.T) {
	setupFingerprintBankController(t)
	server := startFingerprintBankBundleServer(t)
	restore := service.StubFingerprintBankUpdateFetcher([]string{server + "/data/"})
	t.Cleanup(restore)
	router := fingerprintBankTestRouter(7, "operator")

	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodPost, "/api/option/fingerprint_bank/update", strings.NewReader(`{}`)).WithContext(ctx)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	cancel()
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var response fingerprintBankTaskResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	task, err := model.GetSystemTaskByTaskID(response.Data.TaskID)
	require.NoError(t, err)
	require.NotNil(t, task)
	assert.Equal(t, model.SystemTaskStatusPending, task.Status)
	assert.Equal(t, model.SystemTaskTypeFingerprintBankUpdate, task.Type)
}

// TestFingerprintBankUpdateRejectsInvalidInput keeps the parameter contract of
// the endpoint: a malformed body is refused before any work is queued.
func TestFingerprintBankUpdateRejectsInvalidInput(t *testing.T) {
	setupFingerprintBankController(t)
	restore := service.StubFingerprintBankUpdateFetcher([]string{"http://127.0.0.1:1/"})
	t.Cleanup(restore)
	router := fingerprintBankTestRouter(7, "operator")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/option/fingerprint_bank/update", bytes.NewReader([]byte(`{bad`))))
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	var count int64
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Where("type = ?", model.SystemTaskTypeFingerprintBankUpdate).Count(&count).Error)
	assert.Zero(t, count, "invalid input must not start an update")
}

// startFingerprintBankBundleServer serves a minimal bundle.json so the request's
// own compatibility check passes while every download stays blocked.
func startFingerprintBankBundleServer(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "bundle.json") {
			_, _ = w.Write([]byte(`{"schema":"lmfpd-data-v1","detector_schema":"shared-detector-v2","built_at":"2026-12-23T00:00:00Z","models":[],"files":{"shared_detector.bin":{"parts":["p.0.zst"],"bytes":1,"sha256":"` + strings.Repeat("a", 64) + `"}}}`))
			return
		}
		select {
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}
