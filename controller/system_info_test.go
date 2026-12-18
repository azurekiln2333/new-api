package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGetSecretBoxStatusReturnsOnlyLiveNodeNames(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = previousDB
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.SystemInstance{}))

	t.Setenv("CRYPTO_SECRET", "synthetic-system-info-current")
	t.Setenv("SESSION_SECRET", "")
	t.Setenv("CRYPTO_SECRET_PREVIOUS", "synthetic-system-info-previous")
	keys, err := common.SecretBoxKeyFingerprints()
	require.NoError(t, err)
	now := common.GetTimestamp()
	require.NoError(t, model.UpsertSystemInstance("node-mismatch", map[string]string{
		"secret_box_fingerprint": keys.Previous[0],
	}, now-10, now))
	require.NoError(t, model.UpsertSystemInstance("node-unreported", map[string]int{"schema_version": 1}, now-10, now))
	require.NoError(t, model.UpsertSystemInstance("node-stale", map[string]string{
		"secret_box_fingerprint": keys.Previous[0],
	}, now-200, now-model.SystemInstanceStaleAfterSeconds-1))

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/system-info/secret-box/status", nil)
	GetSecretBoxStatus(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
	var response struct {
		Success bool                    `json:"success"`
		Data    SecretBoxStatusResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.True(t, response.Success)
	assert.True(t, response.Data.Configured)
	assert.Equal(t, []string{"node-mismatch"}, response.Data.Mismatched)
	assert.Equal(t, []string{"node-unreported"}, response.Data.Unreported)
	assert.NotContains(t, recorder.Body.String(), keys.Current)
	assert.NotContains(t, recorder.Body.String(), keys.Previous[0])
	assert.NotContains(t, recorder.Body.String(), "synthetic-system-info")
}

func TestGetSecretBoxStatusWhenUnconfigured(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "")
	t.Setenv("SESSION_SECRET", "")
	t.Setenv("CRYPTO_SECRET_PREVIOUS", "")
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/system-info/secret-box/status", nil)
	GetSecretBoxStatus(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
	var response struct {
		Success bool                    `json:"success"`
		Data    SecretBoxStatusResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.True(t, response.Success)
	assert.False(t, response.Data.Configured)
	assert.Empty(t, response.Data.Mismatched)
	assert.Empty(t, response.Data.Unreported)
}
