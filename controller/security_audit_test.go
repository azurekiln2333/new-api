package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// newSecurityAuditRouter mounts the security audit endpoints on the production
// paths and auth stack, so authorization and proof contracts are exercised the
// way the console reaches them.
func newSecurityAuditRouter(extraMiddleware ...gin.HandlerFunc) *gin.Engine {
	router := gin.New()
	middlewareStack := []gin.HandlerFunc{middleware.RequestId(), middleware.AccessTokenAudit()}
	middlewareStack = append(middlewareStack, extraMiddleware...)
	router.Use(middlewareStack...)
	router.POST("/api/verify", middleware.UserAuth(), UniversalVerify)
	api := router.Group("/api/security-audit", middleware.DisableCache(), middleware.AdminAuth())
	api.GET("/logs", middleware.RequirePermission(authz.AuditRead), ListSecurityAuditLogs)
	api.GET("/logs/:event_id", middleware.RequirePermission(authz.AuditRead), GetSecurityAuditLogDetail)
	api.GET("/settings", middleware.RequirePermission(authz.AuditRead), GetSecurityAuditSettingsState)
	api.GET("/chain", middleware.RequirePermission(authz.AuditRead), GetSecurityAuditChainStateHandler)
	api.GET("/summary", middleware.RequirePermission(authz.AuditRead), GetSecurityAuditSummaryState)
	api.POST("/export", middleware.RequirePermission(authz.AuditRead), ExportSecurityAuditLogs)
	api.POST("/clear", middleware.RequirePermission(authz.AuditRead), ClearSecurityAuditLogsHandler)
	api.POST("/chain/segment", middleware.RequirePermission(authz.AuditRead), StartSecurityAuditSegment)
	api.PUT("/settings/retention", middleware.RequirePermission(authz.AuditRead), UpdateSecurityAuditRetention)
	return router
}

func securityAuditCall(router http.Handler, method, path, credential, proof, body string) *httptest.ResponseRecorder {
	return securityAuditCallWithContext(context.Background(), router, method, path, credential, proof, body)
}

func securityAuditCallWithContext(ctx context.Context, router http.Handler, method, path, credential, proof, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+credential)
	request.Header.Set("Content-Type", "application/json")
	if proof != "" {
		request.Header.Set("X-Security-Proof", proof)
	}
	request.RemoteAddr = "192.0.2.42:4567"
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

type securityAuditEnvelope struct {
	Success bool           `json:"success"`
	Message string         `json:"message"`
	Data    map[string]any `json:"data"`
}

func decodeSecurityAuditEnvelope(t *testing.T, response *httptest.ResponseRecorder) securityAuditEnvelope {
	t.Helper()
	var envelope securityAuditEnvelope
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope), response.Body.String())
	return envelope
}

// securityAuditReportProof issues a real single-use proof through the public
// verification endpoint, which is the only way the console can obtain one.
func securityAuditReportProof(t *testing.T, router http.Handler, browserJWT string, operation service.VerificationOperation) string {
	t.Helper()
	context := operation.Context
	if len(context) == 0 {
		// The verification endpoint requires an object context; an empty
		// operation sends the empty object so the binding stays well-formed.
		context = []byte("{}")
	}
	encoded, err := common.Marshal(service.VerificationInput{
		Method: service.VerificationMethodPassword, Scope: operation.Scope,
		Context: context, Password: securityAuditProofPassword,
	})
	require.NoError(t, err)
	response := securityAuditCall(router, http.MethodPost, "/api/verify", browserJWT, "", string(encoded))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	envelope := decodeSecurityAuditEnvelope(t, response)
	require.True(t, envelope.Success, response.Body.String())
	proof, _ := envelope.Data["proof_token"].(string)
	require.NotEmpty(t, proof, "the verification endpoint must return a usable proof")
	return proof
}

const securityAuditProofPassword = "security-audit-password-123"

// grantSecurityAuditRead gives an admin the audit read permission through the
// real policy store instead of bypassing RequirePermission.
func grantSecurityAuditRead(t *testing.T, userID int, granted bool) {
	t.Helper()
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		return authz.SetUserPermissionsInTx(tx, userID, authz.PermissionsMap{authz.ResourceAudit: {authz.ActionRead: granted}})
	}))
	require.NoError(t, authz.ReloadPolicy())
}

// promoteSecurityAuditRoot makes the operator a root account so the root-only
// clear and retention paths are reachable.
func promoteSecurityAuditRoot(t *testing.T, userID int) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", userID).Update("role", common.RoleRootUser).Error)
}

func seedSecurityAuditRows(t *testing.T) int64 {
	t.Helper()
	start := common.GetTimestamp() - 600
	for i := range 6 {
		entry := model.AuditLog{
			EventId: fmt.Sprintf("api-evt-%d", i), UserId: 20 + i, Username: fmt.Sprintf("user%d", i),
			ActorEmail: fmt.Sprintf("user%d@example.com", i), ActorRole: common.RoleAdminUser,
			CreatedAt: start + int64(i)*10, Category: model.AuditCategoryOperation,
			Action: "channel.update", Method: "PUT", Route: "/api/channel/", AuthMethod: "session",
			Ip: "198.51.100.7", Success: i%2 == 0, Status: 200, Content: fmt.Sprintf("Updated channel %d", i),
		}
		require.NoError(t, model.LOG_DB.Transaction(func(tx *gorm.DB) error {
			_, err := model.AppendAuditChainEntry(tx, &entry)
			return err
		}))
	}
	return start
}

// setupSecurityAuditOperator reuses the security suite's real dialect selection,
// isolated primary/log stores and browser authentication fixture.
func setupSecurityAuditOperator(t *testing.T) *model.User {
	t.Helper()
	user, _ := setupSecurityEnrollmentTest(t)
	previousMaster := common.IsMasterNode
	previousSecret, previousStable := common.CryptoSecret, common.CryptoSecretStable
	common.IsMasterNode = true
	common.CryptoSecret, common.CryptoSecretStable = "security-audit-controller-secret", true
	t.Cleanup(func() {
		common.IsMasterNode = previousMaster
		common.CryptoSecret, common.CryptoSecretStable = previousSecret, previousStable
	})
	require.NoError(t, model.DB.AutoMigrate(&model.CasbinRule{}, &model.AuthzRole{}))
	require.NoError(t, authz.Init(model.DB))
	require.NoError(t, model.MigrateAuditLogs())
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	require.NoError(t, model.DB.Model(user).Updates(map[string]any{
		"role": common.RoleAdminUser, "password": mustSecurityAuditPassword(t),
	}).Error)
	user.Role = common.RoleAdminUser
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	return user
}

// setupSecurityAuditController prepares the access token audit fixture and a
// root operator with a browser session and the audit read permission.
func setupSecurityAuditController(t *testing.T) (string, service.AuthIdentity) {
	t.Helper()
	logSettings := operation_setting.GetLogSetting()
	common.OptionMapRWMutex.Lock()
	previousOptionMap := common.OptionMap
	previousRetention := logSettings.AuditRetentionDays
	common.OptionMap = make(map[string]string)
	logSettings.AuditRetentionDays = 0
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptionMap
		logSettings.AuditRetentionDays = previousRetention
		common.OptionMapRWMutex.Unlock()
	})
	user := setupSecurityAuditOperator(t)
	promoteSecurityAuditRoot(t, user.Id)
	grantSecurityAuditRead(t, user.Id, true)
	identity, jwt := createAccessTokenTestSession(t, user.Id, "security-audit-session")
	return jwt, identity
}

func mustSecurityAuditPassword(t *testing.T) string {
	t.Helper()
	hash, err := common.Password2Hash(securityAuditProofPassword)
	require.NoError(t, err)
	return hash
}

func TestSecurityAuditListRequiresAuditRead(t *testing.T) {
	user := setupSecurityAuditOperator(t)
	seedSecurityAuditRows(t)
	router := newSecurityAuditRouter()
	_, browserJWT := createAccessTokenTestSession(t, user.Id, "audit-read-session")

	response := securityAuditCall(router, http.MethodGet, "/api/security-audit/logs", browserJWT, "", "")
	require.Equal(t, http.StatusOK, response.Code, "the senior-admin preset reads audit logs by default")

	grantSecurityAuditRead(t, user.Id, false)
	response = securityAuditCall(router, http.MethodGet, "/api/security-audit/logs", browserJWT, "", "")
	require.Equal(t, http.StatusForbidden, response.Code, "revoking AuditRead takes effect without a restart")

	grantSecurityAuditRead(t, user.Id, true)
	response = securityAuditCall(router, http.MethodGet, "/api/security-audit/logs?page_size=3", browserJWT, "", "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	envelope := decodeSecurityAuditEnvelope(t, response)
	require.True(t, envelope.Success)
	assert.EqualValues(t, 6, envelope.Data["total"])
	items, ok := envelope.Data["items"].([]any)
	require.True(t, ok)
	assert.Len(t, items, 3)
	first, ok := items[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "api-evt-5", first["event_id"])
	assert.Nil(t, first["raw_request"], "the list never resolves raw request bodies")

	grantSecurityAuditRead(t, user.Id, false)
	response = securityAuditCall(router, http.MethodGet, "/api/security-audit/logs", browserJWT, "", "")
	require.Equal(t, http.StatusForbidden, response.Code, "the override is still in force after the list read")
}

func TestSecurityAuditListRejectsInvalidFilters(t *testing.T) {
	browserJWT, _ := setupSecurityAuditController(t)
	router := newSecurityAuditRouter()
	for _, query := range []string{
		"?actor_user_id=abc", "?actor_user_id=0", "?actor_user_id=-1", "?success=yes", "?start_timestamp=-5",
		"?start_timestamp=200&end_timestamp=100", "?category=unknown", "?include_raw=maybe",
	} {
		response := securityAuditCall(router, http.MethodGet, "/api/security-audit/logs"+query, browserJWT, "", "")
		require.Equal(t, http.StatusBadRequest, response.Code, query)
		assert.False(t, decodeSecurityAuditEnvelope(t, response).Success, query)
	}
}

func TestSecurityAuditDetailNotFoundAndRawLink(t *testing.T) {
	browserJWT, _ := setupSecurityAuditController(t)
	seedSecurityAuditRows(t)
	router := newSecurityAuditRouter()

	response := securityAuditCall(router, http.MethodGet, "/api/security-audit/logs/unknown-event", browserJWT, "", "")
	require.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
	assert.Equal(t, "AUDIT_ROW_NOT_FOUND", errorCodeOf(t, response))

	response = securityAuditCall(router, http.MethodGet, "/api/security-audit/logs/api-evt-1", browserJWT, "", "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	envelope := decodeSecurityAuditEnvelope(t, response)
	require.True(t, envelope.Success)
	assert.Equal(t, "api-evt-1", envelope.Data["event_id"])
	assert.Nil(t, envelope.Data["raw_request"], "no raw log exists for a synthetic audit row")
}

// The raw snapshot is the same request body the existing log viewer serves only
// to log:read holders. audit:read alone must not become a way to read request
// bodies, so include_raw needs the second capability while the metadata link
// stays available without it.
func TestSecurityAuditRawDetailRequiresLogRead(t *testing.T) {
	user := setupSecurityAuditOperator(t)
	grantSecurityAuditRead(t, user.Id, true)
	identity, browserJWT := createAccessTokenTestSession(t, user.Id, "raw-detail-admin")
	seedSecurityAuditRows(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Log{}))
	require.NoError(t, model.MigrateLogRequestDetails())
	insertSecurityAuditRawRequestForController(t, "api-raw-1", identity.UserID)
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("event_id = ?", "api-evt-1").
		Update("request_id", "api-raw-1").Error)
	router := newSecurityAuditRouter()
	detailPath := "/api/security-audit/logs/api-evt-1"

	// With audit:read only, the metadata link is served but the body is refused.
	setSecurityAuditControllerPermission(t, identity.UserID, authz.LogRead, false)
	response := securityAuditCall(router, http.MethodGet, detailPath+"?include_raw=true", browserJWT, "", "")
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Equal(t, "AUDIT_RAW_FORBIDDEN", errorCodeOf(t, response))

	response = securityAuditCall(router, http.MethodGet, detailPath, browserJWT, "", "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	envelope := decodeSecurityAuditEnvelope(t, response)
	rawRequest, _ := envelope.Data["raw_request"].(map[string]any)
	require.NotNil(t, rawRequest, "the metadata link does not need log:read")
	assert.Nil(t, rawRequest["payload"], "the default detail path never ships the body")

	// With log:read the same request returns the body, still redacted.
	setSecurityAuditControllerPermission(t, identity.UserID, authz.LogRead, true)
	response = securityAuditCall(router, http.MethodGet, detailPath+"?include_raw=true", browserJWT, "", "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	envelope = decodeSecurityAuditEnvelope(t, response)
	rawRequest, _ = envelope.Data["raw_request"].(map[string]any)
	require.NotNil(t, rawRequest)
	payload, _ := rawRequest["payload"].(map[string]any)
	require.NotNil(t, payload, "log:read holder receives the redacted snapshot")
	encoded, err := common.Marshal(payload)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "sk-hidden", "the raw payload is redacted again on read")
	assert.Contains(t, string(encoded), "hello")
}

func TestSecurityAuditRawDetailRequiresLogReadForRootScopedToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("role", common.RoleRootUser)
		c.Set("access_token_id", 9)
		c.Set("access_token_scopes", []string{service.AccessTokenScopeOf(authz.AuditRead)})
		c.Next()
	})
	router.GET("/api/security-audit/logs/:event_id", GetSecurityAuditLogDetail)
	request := httptest.NewRequest(http.MethodGet, "/api/security-audit/logs/api-evt-1?include_raw=true", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Equal(t, "ACCESS_TOKEN_SCOPE_DENIED", errorCodeOf(t, response))
}

func setSecurityAuditControllerPermission(t *testing.T, userID int, permission authz.Permission, granted bool) {
	t.Helper()
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		return authz.SetUserPermissionsInTx(tx, userID, authz.PermissionsMap{
			permission.Resource: {permission.Action: granted},
		})
	}))
	require.NoError(t, authz.ReloadPolicy())
}

// insertSecurityAuditRawRequestForController stores one raw snapshot and the
// surviving usage-log link that authorizes reading it, using the same three
// tables the real capture path writes.
func insertSecurityAuditRawRequestForController(t *testing.T, requestId string, ownerId int) {
	t.Helper()
	payload := `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"authorization":"Bearer sk-hidden"}`
	ref := strings.Repeat("c", 32)
	require.NoError(t, model.DB.AutoMigrate(&model.LogRequestContentProtection{}))
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.LogRequestDetail{}))
	// The protection row must be in the ready phase (the stored literal) for the
	// reader to resolve the ref; that constant is unexported in model, so the
	// controller fixture writes the same stored value directly.
	require.NoError(t, model.DB.Create(&model.LogRequestContentProtection{
		Ref: ref, RequestID: requestId, UserID: ownerId, CreatedAt: common.GetTimestamp(),
		Phase: "ready",
	}).Error)
	require.NoError(t, model.LOG_DB.Create(&model.LogRequestDetail{
		Ref: ref, RequestID: requestId, UserID: ownerId, CreatedAt: common.GetTimestamp(),
		Status: common.RequestContentStatusRecorded, CapturedBytes: len(payload),
		Payload: model.LogRequestPayload(payload),
	}).Error)
	other, err := common.Marshal(map[string]any{
		"admin_info": map[string]any{"request_content": map[string]any{
			"ref": ref, "status": common.RequestContentStatusRecorded, "captured_bytes": len(payload),
		}},
	})
	require.NoError(t, err)
	require.NoError(t, model.LOG_DB.Create(&model.Log{
		UserId: ownerId, CreatedAt: common.GetTimestamp(), Type: model.LogTypeConsume,
		RequestId: requestId, Other: string(other),
	}).Error)
}

func errorCodeOf(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var envelope struct {
		Code string `json:"code"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope), response.Body.String())
	return envelope.Code
}

func TestSecurityAuditSegmentRechecksRootAndSession(t *testing.T) {
	_, identity := setupSecurityAuditController(t)
	seedSecurityAuditRows(t)
	common.CryptoSecret = "synthetic-controller-next-key"
	actor := model.SecurityAuditActor{UserId: identity.UserID, Role: common.RoleRootUser}
	before := model.GetSecurityAuditChainState(t.Context())
	require.Equal(t, model.AuditChainStatusSecretChanged, before.Reason)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", identity.UserID).Update("role", common.RoleAdminUser).Error)
	_, err := model.StartSecurityAuditSegment(t.Context(), actor, before.Generation, identity)
	require.ErrorIs(t, err, model.ErrUserSessionInactive)
	assert.Equal(t, before, model.GetSecurityAuditChainState(t.Context()))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", identity.UserID).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.DB.Model(&model.UserSession{}).Where("sid = ?", identity.SessionID).Update("revoked_at", time.Now().Unix()).Error)
	_, err = model.StartSecurityAuditSegment(t.Context(), actor, before.Generation, identity)
	require.ErrorIs(t, err, model.ErrUserSessionInactive)
	assert.Equal(t, before, model.GetSecurityAuditChainState(t.Context()))
}

func TestSecurityAuditSegmentRequiresBoundProof(t *testing.T) {
	browserJWT, identity := setupSecurityAuditController(t)
	seedSecurityAuditRows(t)
	common.CryptoSecret = "synthetic-controller-next-key"
	router := newSecurityAuditRouter()
	const path = "/api/security-audit/chain/segment"
	const body = `{"generation":1}`
	operation := service.VerificationOperation{Scope: "audit.segment.start", Context: []byte(body)}
	expired := securityAuditReportProof(t, router, browserJWT, operation)
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	expiredResponse := securityAuditCall(router, http.MethodPost, path, browserJWT, expired, body)
	require.Equal(t, http.StatusForbidden, expiredResponse.Code)
	assert.EqualValues(t, 1, model.GetSecurityAuditChainState(t.Context()).Generation)
	response := securityAuditCall(router, http.MethodPost, path, browserJWT, "", body)
	require.Equal(t, http.StatusForbidden, response.Code)
	assert.Equal(t, "SECURITY_PROOF_REQUIRED", errorCodeOf(t, response))
	wrong := securityAuditReportProof(t, router, browserJWT, operation)
	response = securityAuditCall(router, http.MethodPost, path, browserJWT, wrong, `{"generation":2}`)
	require.Equal(t, http.StatusForbidden, response.Code)
	proof := securityAuditReportProof(t, router, browserJWT, operation)
	response = securityAuditCall(router, http.MethodPost, path, browserJWT, proof, body)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	result := decodeSecurityAuditEnvelope(t, response)
	require.True(t, result.Success)
	assert.EqualValues(t, 2, result.Data["generation"])
	var event model.AuditLog
	require.NoError(t, model.LOG_DB.Where("event_id = ?", result.Data["event_id"]).Take(&event).Error)
	assert.Equal(t, identity.UserID, event.UserId)
	assert.Equal(t, "audit.segment.start", event.Action)
	assert.True(t, model.GetSecurityAuditChainState(t.Context()).Verifiable)
	response = securityAuditCall(router, http.MethodPost, path, browserJWT, proof, body)
	require.Equal(t, http.StatusForbidden, response.Code)
	assert.Equal(t, "SECURITY_PROOF_CONSUMED", errorCodeOf(t, response))
	stale := securityAuditReportProof(t, router, browserJWT, operation)
	response = securityAuditCall(router, http.MethodPost, path, browserJWT, stale, body)
	require.Equal(t, http.StatusConflict, response.Code)
	assert.Contains(t, response.Body.String(), "AUDIT_SEGMENT_UNAVAILABLE")
}

func TestSecurityAuditClearRequiresRootAndFreshProof(t *testing.T) {
	browserJWT, identity := setupSecurityAuditController(t)
	seedSecurityAuditRows(t)
	router := newSecurityAuditRouter()
	clearPath := "/api/security-audit/clear"

	// A missing proof is rejected before anything is deleted.
	response := securityAuditCall(router, http.MethodPost, clearPath, browserJWT, "", "")
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Equal(t, "SECURITY_PROOF_REQUIRED", errorCodeOf(t, response))
	var survivors int64
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("event_id LIKE 'api-evt-%'").Count(&survivors).Error)
	assert.EqualValues(t, 6, survivors, "an unproven attempt deletes nothing")

	// A proof issued for another scope must not authorize the clear.
	foreignProof := securityAuditReportProof(t, router, browserJWT, service.VerificationOperation{
		Scope: service.VerificationScopeAccessTokenRevoke, Context: []byte(`{"token_id":1}`),
	})
	response = securityAuditCall(router, http.MethodPost, clearPath, browserJWT, foreignProof, "")
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Equal(t, "SECURITY_PROOF_SCOPE_MISMATCH", errorCodeOf(t, response))
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("event_id LIKE 'api-evt-%'").Count(&survivors).Error)
	assert.EqualValues(t, 6, survivors, "a wrong-scope proof deletes nothing")

	// A proof for the clear scope is single use: the replay is refused.
	proof := securityAuditReportProof(t, router, browserJWT, service.VerificationOperation{Scope: service.VerificationScopeAuditClear})
	response = securityAuditCall(router, http.MethodPost, clearPath, browserJWT, proof, "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	envelope := decodeSecurityAuditEnvelope(t, response)
	require.True(t, envelope.Success, response.Body.String())
	assert.EqualValues(t, 6, envelope.Data["deleted"])
	assert.NotEmpty(t, envelope.Data["tombstone_event_id"])

	response = securityAuditCall(router, http.MethodPost, clearPath, browserJWT, proof, "")
	require.Equal(t, http.StatusForbidden, response.Code)
	assert.Equal(t, "SECURITY_PROOF_CONSUMED", errorCodeOf(t, response))

	// The tombstone survives and belongs to the operator.
	var tombstone model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", model.SecurityAuditActionClear).Take(&tombstone).Error)
	assert.Equal(t, identity.UserID, tombstone.UserId)
}

func TestSecurityAuditClearIsRootOnly(t *testing.T) {
	user := setupSecurityAuditOperator(t)
	grantSecurityAuditRead(t, user.Id, true)
	seedSecurityAuditRows(t)
	router := newSecurityAuditRouter()
	_, adminJWT := createAccessTokenTestSession(t, user.Id, "security-audit-admin-session")

	// The server refuses to issue the clear proof to a non-root operator: the
	// scope itself is root-only, so the action can never be pre-authorized.
	verifyBody := fmt.Sprintf(`{"method":%q,"scope":%q,"context":{},"password":"%s"}`,
		service.VerificationMethodPassword, service.VerificationScopeAuditClear, securityAuditProofPassword)
	verify := securityAuditCall(router, http.MethodPost, "/api/verify", adminJWT, "", verifyBody)
	require.Equal(t, http.StatusForbidden, verify.Code, "clear must not be proofable by a non-root operator")
	assert.Equal(t, "SECURITY_ACTION_FORBIDDEN", errorCodeOf(t, verify))

	// A root-issued proof does not survive a demotion: the operator check runs
	// again when the proof is consumed, so the clear is refused as forbidden.
	promoteSecurityAuditRoot(t, user.Id)
	proof := securityAuditReportProof(t, router, adminJWT, service.VerificationOperation{Scope: service.VerificationScopeAuditClear})
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("role", common.RoleAdminUser).Error)
	response := securityAuditCall(router, http.MethodPost, "/api/security-audit/clear", adminJWT, proof, "")
	require.NotEqual(t, http.StatusOK, response.Code, "clear is root only")
	assert.Equal(t, "AUTH_INSUFFICIENT_PRIVILEGE", errorCodeOf(t, response))
	var survivors int64
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("event_id LIKE 'api-evt-%'").Count(&survivors).Error)
	assert.EqualValues(t, 6, survivors, "a non-root operator deletes nothing")
}

func TestSecurityAuditCSVExportNeutralizesFormulaCells(t *testing.T) {
	browserJWT, _ := setupSecurityAuditController(t)
	seedSecurityAuditRows(t)
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("event_id = ?", "api-evt-0").
		Updates(map[string]any{"username": "=cmd|'/C calc'!A0", "content": "+1+1"}).Error)
	router := newSecurityAuditRouter()
	proof := securityAuditReportProof(t, router, browserJWT, service.VerificationOperation{Scope: service.VerificationScopeAuditExport})

	response := securityAuditCall(router, http.MethodPost, "/api/security-audit/export", browserJWT, proof, `{"format":"csv"}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Header().Get("Content-Type"), "text/csv")
	assert.Contains(t, response.Header().Get("Content-Disposition"), "attachment")
	assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))

	records, err := csv.NewReader(strings.NewReader(response.Body.String())).ReadAll()
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(records), 2)
	header := records[0]
	index := map[string]int{}
	for i, name := range header {
		index[name] = i
	}
	var exported []string
	for _, record := range records[1:] {
		if record[index["event_id"]] == "api-evt-0" {
			exported = record
		}
	}
	require.NotNil(t, exported, "the exported row must be present")
	assert.Equal(t, "'=cmd|'/C calc'!A0", exported[index["username"]])
	assert.Equal(t, "'+1+1", exported[index["content"]])

	// The export survives in the primary outbox before the file is returned;
	// delivery to the existing audit store uses the normal drain worker.
	drainControllerAuditOutbox(t)
	var exportedAudit model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", model.SecurityAuditActionExport).Take(&exportedAudit).Error)
	assert.Equal(t, common.RoleRootUser, exportedAudit.ActorRole)
	assert.NotZero(t, exportedAudit.UserId)
}

// Wrap the real SQL pool, following the existing commit-outcome fixtures. Only
// the transaction containing the successful export outbox INSERT is armed; proof
// consumption and unrelated transactions still commit normally.
type securityAuditCommitFailurePool struct {
	*sql.DB
	armed          atomic.Bool
	commitFailures atomic.Int32
	failure        error
}

type securityAuditCommitFailureTx struct {
	*sql.Tx
	pool *securityAuditCommitFailurePool
}

func (pool *securityAuditCommitFailurePool) BeginTx(ctx context.Context, options *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := pool.DB.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	return &securityAuditCommitFailureTx{Tx: tx, pool: pool}, nil
}

func (tx *securityAuditCommitFailureTx) Commit() error {
	if !tx.pool.armed.CompareAndSwap(true, false) {
		return tx.Tx.Commit()
	}
	// Reject at the actual TxCommitter boundary, rolling back the real INSERT
	// before returning the database error. A create callback error alone would
	// make GORM skip Commit entirely and would not cover this path.
	if err := tx.Tx.Rollback(); err != nil {
		return err
	}
	tx.pool.commitFailures.Add(1)
	return tx.pool.failure
}

func TestSecurityAuditExportRequiresDurableActorEvidence(t *testing.T) {
	for _, failure := range []string{"none", "log sink", "outbox insert", "outbox after insert", "outbox commit"} {
		t.Run(failure, func(t *testing.T) {
			browserJWT, identity := setupSecurityAuditController(t)
			seedSecurityAuditRows(t)
			router := newSecurityAuditRouter()
			proof := securityAuditReportProof(t, router, browserJWT, service.VerificationOperation{Scope: service.VerificationScopeAuditExport})
			const callback = "security-audit:export-storage-failure"
			privateFailure := errors.New("private export database failure with secret-storage-value")
			var failureHits atomic.Int32
			var commitPool *securityAuditCommitFailurePool
			originalDB := model.DB
			switch failure {
			case "log sink":
				require.NoError(t, model.LOG_DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table == "audit_logs" {
						failureHits.Add(1)
						tx.AddError(privateFailure)
					}
				}))
				t.Cleanup(func() { require.NoError(t, model.LOG_DB.Callback().Create().Remove(callback)) })
			case "outbox insert":
				require.NoError(t, originalDB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
					if event, ok := tx.Statement.Dest.(*model.AuditEventOutbox); ok && event.Action == model.SecurityAuditActionExport {
						failureHits.Add(1)
						tx.AddError(privateFailure)
					}
				}))
				t.Cleanup(func() { require.NoError(t, originalDB.Callback().Create().Remove(callback)) })
			case "outbox after insert", "outbox commit":
				if failure == "outbox commit" {
					pool, err := originalDB.DB()
					require.NoError(t, err)
					commitPool = &securityAuditCommitFailurePool{DB: pool, failure: privateFailure}
					wrapped := originalDB.Session(&gorm.Session{NewDB: true, Initialized: true})
					wrapped.ConnPool, wrapped.Statement.ConnPool = commitPool, commitPool
					model.DB = wrapped.Session(&gorm.Session{NewDB: true})
					t.Cleanup(func() { model.DB = originalDB })
				}
				require.NoError(t, originalDB.Callback().Create().After("gorm:create").Register(callback, func(tx *gorm.DB) {
					event, ok := tx.Statement.Dest.(*model.AuditEventOutbox)
					if !ok || event.Action != model.SecurityAuditActionExport {
						return
					}
					require.NoError(t, tx.Error)
					require.EqualValues(t, 1, tx.RowsAffected, "the actual outbox INSERT must succeed before the injected failure")
					failureHits.Add(1)
					if commitPool != nil {
						commitPool.armed.Store(true)
						return
					}
					// This error makes the enclosing transaction roll back after
					// INSERT. It is deliberately not called a commit failure.
					tx.AddError(privateFailure)
				}))
				t.Cleanup(func() { require.NoError(t, originalDB.Callback().Create().Remove(callback)) })
			}

			response := securityAuditCall(router, http.MethodPost, "/api/security-audit/export", browserJWT, proof, `{"format":"json"}`)
			if strings.HasPrefix(failure, "outbox") {
				require.EqualValues(t, 1, failureHits.Load(), "the export must reach its intended outbox failure boundary")
				if commitPool != nil {
					require.EqualValues(t, 1, commitPool.commitFailures.Load(), "the underlying transaction Commit must return the injected error")
					assert.False(t, commitPool.armed.Load(), "Commit consumed the armed failure")
				}
				assert.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				assert.False(t, decodeSecurityAuditEnvelope(t, response).Success)
				assert.Empty(t, response.Header().Get("Content-Disposition"))
				for _, forbidden := range []string{"api-evt-", "private export", "secret-storage-value", `"success":true`} {
					assert.NotContains(t, response.Body.String(), forbidden)
				}
				var eventCount int64
				require.NoError(t, originalDB.Model(&model.AuditEventOutbox{}).Where("action = ?", model.SecurityAuditActionExport).Count(&eventCount).Error)
				assert.Zero(t, eventCount, "a rejected outbox transaction leaves no accepted export")
				replay := securityAuditCall(router, http.MethodPost, "/api/security-audit/export", browserJWT, proof, `{"format":"json"}`)
				assert.Equal(t, http.StatusForbidden, replay.Code)
				assert.Equal(t, "SECURITY_PROOF_CONSUMED", errorCodeOf(t, replay), "a storage failure never restores the consumed proof")
				assert.NotContains(t, replay.Body.String(), "api-evt-")
				return
			}
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.Contains(t, response.Body.String(), "api-evt-5")
			var events []model.AuditEventOutbox
			require.NoError(t, model.DB.Where("action = ?", model.SecurityAuditActionExport).Find(&events).Error)
			require.Len(t, events, 1, "one prepared export is committed before any attachment is returned")
			event := events[0]
			assert.Equal(t, identity.UserID, event.ActorUserId)
			assert.Equal(t, common.RoleRootUser, event.ActorRole)
			assert.Equal(t, "session", event.AuthMethod)
			assert.Equal(t, "192.0.2.42", event.Ip)
			assert.Equal(t, http.MethodPost, event.Method)
			assert.Equal(t, "/api/security-audit/export", event.Route)
			assert.NotEmpty(t, event.RequestId)
			assert.True(t, event.Success)
			assert.Contains(t, event.ParamsJson, `"count":6`)
			assert.Contains(t, event.ParamsJson, `"outcome":"prepared"`)
			encoded, err := common.Marshal(event)
			require.NoError(t, err)
			for _, secret := range []string{browserJWT, proof, securityAuditProofPassword} {
				assert.NotContains(t, string(encoded), secret)
			}
			if failure == "log sink" {
				drainControllerAuditOutbox(t)
				require.Positive(t, failureHits.Load(), "the real outbox drain must encounter the unavailable log sink")
				require.NoError(t, model.DB.First(&event, event.Id).Error)
				assert.Zero(t, event.DeliveredAt, "the durable export evidence remains pending for retry")
				assert.Positive(t, event.Attempts)
				assert.Equal(t, "delivery_failed", event.LastError)
			}
			if failure == "none" {
				replay := securityAuditCall(router, http.MethodPost, "/api/security-audit/export", browserJWT, proof, `{"format":"json"}`)
				assert.Equal(t, http.StatusForbidden, replay.Code)
				assert.Equal(t, "SECURITY_PROOF_CONSUMED", errorCodeOf(t, replay))
				assert.NotContains(t, replay.Body.String(), "api-evt-", "replay returns no exported rows")
				var replayEvents int64
				require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).
					Where("action = ?", model.SecurityAuditActionExport).Count(&replayEvents).Error)
				assert.EqualValues(t, 1, replayEvents, "replay creates no second export audit")
			}
		})
	}
}

type securityAuditWriteFailure struct {
	gin.ResponseWriter
}

func (writer *securityAuditWriteFailure) Write([]byte) (int, error) {
	writer.ResponseWriter.WriteHeaderNow()
	return 0, errors.New("private simulated client disconnect")
}

func TestSecurityAuditExportRecordsSourceCancelAndDeliveryFailures(t *testing.T) {
	for _, failure := range []string{"source", "cancelled", "delivery"} {
		t.Run(failure, func(t *testing.T) {
			browserJWT, identity := setupSecurityAuditController(t)
			seedSecurityAuditRows(t)
			var router *gin.Engine
			if failure == "delivery" {
				router = newSecurityAuditRouter(func(c *gin.Context) {
					if c.Request.URL.Path == "/api/security-audit/export" {
						c.Writer = &securityAuditWriteFailure{ResponseWriter: c.Writer}
					}
					c.Next()
				})
			} else {
				router = newSecurityAuditRouter()
			}
			proof := securityAuditReportProof(t, router, browserJWT, service.VerificationOperation{Scope: service.VerificationScopeAuditExport})
			const callback = "security-audit:export-source-failure"
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var sourceHits, cancelHits atomic.Int32
			if failure == "source" || failure == "cancelled" {
				if failure == "cancelled" {
					ctx = context.WithValue(ctx, securityAuditCancelExportKey{}, cancel)
				}
				// GORM v1.25.12 parses Model(&AuditLog{}) before Row callbacks;
				// Rows() uses this processor, not the Query processor.
				require.NoError(t, model.LOG_DB.Callback().Row().Before("gorm:row").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table != "audit_logs" {
						return
					}
					require.NoError(t, tx.Error)
					sourceHits.Add(1)
					if failure == "source" {
						tx.AddError(errors.New("private simulated source query failure"))
						return
					}
					cancelExport, ok := tx.Statement.Context.Value(securityAuditCancelExportKey{}).(context.CancelFunc)
					require.True(t, ok, "the export row query must retain its cancellation injection")
					cancelHits.Add(1)
					cancelExport()
				}))
				t.Cleanup(func() { require.NoError(t, model.LOG_DB.Callback().Row().Remove(callback)) })
			}
			response := securityAuditCallWithContext(ctx, router, http.MethodPost, "/api/security-audit/export", browserJWT, proof, `{"format":"json"}`)
			switch failure {
			case "source":
				require.EqualValues(t, 1, sourceHits.Load(), "the export source query must actually receive the injected database error")
				assert.Zero(t, cancelHits.Load())
				assert.NoError(t, ctx.Err(), "source failure is not request cancellation")
			case "cancelled":
				require.EqualValues(t, 1, sourceHits.Load(), "cancellation must occur at the export source query, after authorization")
				require.EqualValues(t, 1, cancelHits.Load(), "the intended request cancel function must actually run")
				assert.ErrorIs(t, ctx.Err(), context.Canceled)
			}
			assert.NotContains(t, response.Body.String(), "private simulated")
			var events []model.AuditEventOutbox
			require.NoError(t, model.DB.Where("action = ?", model.SecurityAuditActionExport).Order("id").Find(&events).Error)
			if failure == "delivery" {
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				assert.Equal(t, `attachment; filename="security-audit.ndjson"`, response.Header().Get("Content-Disposition"))
				require.Len(t, events, 2, "preparation and failed delivery each have durable actor evidence")
				assert.Contains(t, events[0].ParamsJson, `"outcome":"prepared"`)
				assert.Contains(t, events[1].ParamsJson, `"outcome":"delivery_failed"`)
				assert.True(t, events[0].Success)
				assert.False(t, events[1].Success)
			} else {
				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				assert.Empty(t, response.Header().Get("Content-Disposition"))
				assert.NotContains(t, response.Body.String(), "api-evt-")
				require.Len(t, events, 1, "an incomplete source scan records failure but exposes no partial export")
				assert.Contains(t, events[0].ParamsJson, `"outcome":"preparation_failed"`)
				assert.False(t, events[0].Success)
			}
			for _, event := range events {
				assert.Equal(t, identity.UserID, event.ActorUserId)
				assert.Equal(t, common.RoleRootUser, event.ActorRole)
				assert.Equal(t, "session", event.AuthMethod)
				assert.NotEmpty(t, event.RequestId)
				assert.NotContains(t, event.ParamsJson+event.Content, "private simulated")
			}
		})
	}
}

type securityAuditCancelExportKey struct{}

func TestSecurityAuditProtectedActionsCommitErrorsStayPrivate(t *testing.T) {
	var output bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &output
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previousWriter
		common.LogWriterMu.Unlock()
	})
	privateFailure := errors.New("private protected-action commit error: private-db-host SELECT secret_column secret-storage-value")
	for _, action := range []struct {
		name, method, path, body string
		operation                service.VerificationOperation
	}{
		{"clear", http.MethodPost, "/api/security-audit/clear", "", service.VerificationOperation{Scope: service.VerificationScopeAuditClear}},
		{"retention", http.MethodPut, "/api/security-audit/settings/retention", `{"retention_days":60}`, service.VerificationOperation{Scope: service.VerificationScopeAuditRetention, Context: []byte(`{"retention_days":60}`)}},
	} {
		t.Run(action.name, func(t *testing.T) {
			browserJWT, _ := setupSecurityAuditController(t)
			seedSecurityAuditRows(t)
			router := newSecurityAuditRouter()
			const retentionKey = operation_setting.AuditRetentionDaysOptionKey
			require.NoError(t, model.DB.Create(&model.Option{Key: retentionKey, Value: "30"}).Error)
			common.OptionMapRWMutex.Lock()
			common.OptionMap[retentionKey] = "30"
			operation_setting.GetLogSetting().AuditRetentionDays = 30
			common.OptionMapRWMutex.Unlock()
			proof := securityAuditReportProof(t, router, browserJWT, action.operation)
			originalDB, originalLogDB := model.DB, model.LOG_DB
			var before []model.AuditLog
			require.NoError(t, originalLogDB.Order("id").Find(&before).Error)
			watermarkBefore, err := model.AuditClearWatermark(t.Context())
			require.NoError(t, err)

			target := originalDB
			if action.name == "clear" {
				target = originalLogDB
			}
			pool, err := target.DB()
			require.NoError(t, err)
			commitPool := &securityAuditCommitFailurePool{DB: pool, failure: privateFailure}
			wrapped := target.Session(&gorm.Session{NewDB: true, Initialized: true})
			wrapped.ConnPool, wrapped.Statement.ConnPool = commitPool, commitPool
			wrapped = wrapped.Session(&gorm.Session{NewDB: true})
			if action.name == "clear" {
				model.LOG_DB = wrapped
			} else {
				model.DB = wrapped
			}
			t.Cleanup(func() { model.DB, model.LOG_DB = originalDB, originalLogDB })
			const callback = "security-audit:protected-action-commit-failure"
			var insertHits atomic.Int32
			require.NoError(t, target.Callback().Create().After("gorm:create").Register(callback, func(tx *gorm.DB) {
				matched := false
				switch row := tx.Statement.Dest.(type) {
				case *model.AuditLog:
					matched = action.name == "clear" && row.Action == model.SecurityAuditActionClear
				case *model.AuditEventOutbox:
					matched = action.name == "retention" && row.Action == "option.update" && row.Route == action.path
				}
				if !matched {
					return
				}
				require.NoError(t, tx.Error)
				require.EqualValues(t, 1, tx.RowsAffected, "the protected mutation's audit INSERT must succeed before Commit is rejected")
				_, wrappedTransaction := tx.Statement.ConnPool.(*securityAuditCommitFailureTx)
				require.True(t, wrappedTransaction, "the mutation must use the injected real SQL transaction")
				insertHits.Add(1)
				commitPool.armed.Store(true)
			}))
			t.Cleanup(func() { require.NoError(t, target.Callback().Create().Remove(callback)) })

			common.LogWriterMu.Lock()
			output.Reset()
			common.LogWriterMu.Unlock()
			response := securityAuditCall(router, action.method, action.path, browserJWT, proof, action.body)
			model.DB, model.LOG_DB = originalDB, originalLogDB
			common.LogWriterMu.Lock()
			logOutput := output.String()
			common.LogWriterMu.Unlock()
			require.EqualValues(t, 1, insertHits.Load(), "the intended mutation must reach its post-INSERT boundary")
			require.EqualValues(t, 1, commitPool.commitFailures.Load(), "the underlying transaction Commit must actually return an error")
			assert.False(t, commitPool.armed.Load())
			require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
			envelope := decodeSecurityAuditEnvelope(t, response)
			assert.False(t, envelope.Success)
			assert.Equal(t, "Please try again later.", envelope.Message)
			assert.Nil(t, envelope.Data)
			assert.Empty(t, response.Header().Get("Content-Disposition"))
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
			if action.name == "clear" {
				assert.Contains(t, logOutput, common.LogText("audit clear failed"), "sanitization retains the failed operation diagnostic")
				assert.Contains(t, logOutput, "[ERR]")
			}
			for _, secret := range []string{"private protected-action", "private-db-host", "SELECT", "secret_column", "secret-storage-value", proof, browserJWT} {
				assert.NotContains(t, response.Body.String(), secret)
				assert.NotContains(t, logOutput, secret, "application logs must not expose the private Commit error either")
			}

			var after []model.AuditLog
			require.NoError(t, originalLogDB.Order("id").Find(&after).Error)
			assert.Equal(t, before, after, "failed Commit preserves all rows and the checkpoint, not only the business-row count")
			watermarkAfter, err := model.AuditClearWatermark(t.Context())
			require.NoError(t, err)
			assert.Equal(t, watermarkBefore, watermarkAfter)
			var stored model.Option
			require.NoError(t, originalDB.Where(&model.Option{Key: retentionKey}).Take(&stored).Error)
			assert.Equal(t, "30", stored.Value)
			assert.Equal(t, 30, operation_setting.AuditRetentionDays(), "a failed Commit cannot publish the rejected retention value")
			common.OptionMapRWMutex.RLock()
			published := common.OptionMap[retentionKey]
			common.OptionMapRWMutex.RUnlock()
			assert.Equal(t, "30", published)
			var accepted int64
			require.NoError(t, originalDB.Model(&model.AuditEventOutbox{}).
				Where("action = ? AND route = ?", "option.update", action.path).Count(&accepted).Error)
			assert.Zero(t, accepted, "a failed mutation leaves no accepted settings event")

			replay := securityAuditCall(router, action.method, action.path, browserJWT, proof, action.body)
			require.Equal(t, http.StatusForbidden, replay.Code, replay.Body.String())
			assert.Equal(t, "SECURITY_PROOF_CONSUMED", errorCodeOf(t, replay), "Commit failure never restores the consumed proof")
			assert.EqualValues(t, 1, insertHits.Load(), "replay never re-enters the mutation")
			assert.EqualValues(t, 1, commitPool.commitFailures.Load())
		})
	}

	t.Run("retention trim", func(t *testing.T) {
		_, identity := setupSecurityAuditController(t)
		originalLogDB := model.LOG_DB
		old := model.AuditLog{
			EventId: "retention-commit-log-old", UserId: identity.UserID, Username: "retention-root",
			ActorRole: common.RoleRootUser, CreatedAt: common.GetTimestamp() - 31*86400,
			Category: model.AuditCategoryOperation, Action: "channel.update", Success: true,
		}
		require.NoError(t, originalLogDB.Transaction(func(tx *gorm.DB) error {
			_, err := model.AppendAuditChainEntry(tx, &old)
			return err
		}))
		seedSecurityAuditRows(t)
		var before []model.AuditLog
		require.NoError(t, originalLogDB.Order("id").Find(&before).Error)
		watermarkBefore, err := model.AuditClearWatermark(t.Context())
		require.NoError(t, err)
		pool, err := originalLogDB.DB()
		require.NoError(t, err)
		commitPool := &securityAuditCommitFailurePool{DB: pool, failure: privateFailure}
		wrapped := originalLogDB.Session(&gorm.Session{NewDB: true, Initialized: true})
		wrapped.ConnPool, wrapped.Statement.ConnPool = commitPool, commitPool
		model.LOG_DB = wrapped.Session(&gorm.Session{NewDB: true})
		t.Cleanup(func() { model.LOG_DB = originalLogDB })
		const callback = "security-audit:retention-trim-commit-failure"
		var insertHits atomic.Int32
		require.NoError(t, originalLogDB.Callback().Create().After("gorm:create").Register(callback, func(tx *gorm.DB) {
			entry, ok := tx.Statement.Dest.(*model.AuditLog)
			if !ok || entry.Action != model.SecurityAuditActionRetention {
				return
			}
			require.NoError(t, tx.Error)
			require.EqualValues(t, 1, tx.RowsAffected)
			_, wrappedTransaction := tx.Statement.ConnPool.(*securityAuditCommitFailureTx)
			require.True(t, wrappedTransaction, "retention must use the injected real SQL transaction")
			insertHits.Add(1)
			commitPool.armed.Store(true)
		}))
		t.Cleanup(func() { require.NoError(t, originalLogDB.Callback().Create().Remove(callback)) })
		common.LogWriterMu.Lock()
		output.Reset()
		common.LogWriterMu.Unlock()
		const requestID = "audit-retention-commit-log"
		ctx := context.WithValue(t.Context(), common.RequestIdKey, requestID)
		deleted, err := model.TrimSecurityAuditRetention(ctx, 30, model.SecurityAuditActor{
			UserId: identity.UserID, Username: "retention-root", Role: common.RoleRootUser, RequestId: requestID,
		})
		model.LOG_DB = originalLogDB
		require.ErrorIs(t, err, privateFailure, "sanitizing process logs must not replace the internal storage error")
		require.EqualValues(t, 1, insertHits.Load(), "the retention tombstone INSERT must succeed before Commit is rejected")
		require.EqualValues(t, 1, commitPool.commitFailures.Load(), "retention must reach the actual Commit error boundary")
		assert.Zero(t, deleted)
		assert.False(t, commitPool.armed.Load())
		common.LogWriterMu.Lock()
		logOutput := output.String()
		common.LogWriterMu.Unlock()
		assert.Contains(t, logOutput, common.LogText("audit retention failed"), "sanitization retains the failed operation diagnostic")
		assert.Contains(t, logOutput, "[ERR]")
		assert.Contains(t, logOutput, requestID, "the existing logger retains request correlation")
		for _, secret := range []string{"private protected-action", "private-db-host", "SELECT", "secret_column", "secret-storage-value"} {
			assert.NotContains(t, logOutput, secret)
		}
		var after []model.AuditLog
		require.NoError(t, originalLogDB.Order("id").Find(&after).Error)
		assert.Equal(t, before, after, "a failed retention Commit rolls back the deletion, tombstone and checkpoint together")
		watermarkAfter, err := model.AuditClearWatermark(t.Context())
		require.NoError(t, err)
		assert.Equal(t, watermarkBefore, watermarkAfter)
	})
}

func TestSecurityAuditClearUnsupportedStoreKeepsExistingResponse(t *testing.T) {
	browserJWT, _ := setupSecurityAuditController(t)
	seedSecurityAuditRows(t)
	router := newSecurityAuditRouter()
	proof := securityAuditReportProof(t, router, browserJWT, service.VerificationOperation{Scope: service.VerificationScopeAuditClear})
	var before []model.AuditLog
	require.NoError(t, model.LOG_DB.Order("id").Find(&before).Error)
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	// Exercise the existing unsupported-sink response gate without claiming a
	// ClickHouse integration run. The real SQL stores must remain untouched.
	common.SetDatabaseTypes(previousMain, common.DatabaseTypeClickHouse)
	t.Cleanup(func() { common.SetDatabaseTypes(previousMain, previousLog) })
	response := securityAuditCall(router, http.MethodPost, "/api/security-audit/clear", browserJWT, proof, "")
	common.SetDatabaseTypes(previousMain, previousLog)
	require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	assert.Equal(t, "AUDIT_CLEAR_UNSUPPORTED", errorCodeOf(t, response))
	envelope := decodeSecurityAuditEnvelope(t, response)
	assert.False(t, envelope.Success)
	assert.Equal(t, model.ErrSecurityAuditChainUnsupported.Error(), envelope.Message)
	var after []model.AuditLog
	require.NoError(t, model.LOG_DB.Order("id").Find(&after).Error)
	assert.Equal(t, before, after)
	replay := securityAuditCall(router, http.MethodPost, "/api/security-audit/clear", browserJWT, proof, "")
	assert.Equal(t, http.StatusForbidden, replay.Code)
	assert.Equal(t, "SECURITY_PROOF_CONSUMED", errorCodeOf(t, replay))
}

func TestSecurityAuditProtectedActionsRejectInvalidProofs(t *testing.T) {
	for _, action := range []struct {
		name, method, path, body string
		operation                service.VerificationOperation
	}{
		{"clear", http.MethodPost, "/api/security-audit/clear", "", service.VerificationOperation{Scope: service.VerificationScopeAuditClear}},
		{"export", http.MethodPost, "/api/security-audit/export", `{"format":"json"}`, service.VerificationOperation{Scope: service.VerificationScopeAuditExport}},
		{"retention", http.MethodPut, "/api/security-audit/settings/retention", `{"retention_days":30}`, service.VerificationOperation{Scope: service.VerificationScopeAuditRetention, Context: []byte(`{"retention_days":30}`)}},
	} {
		t.Run(action.name, func(t *testing.T) {
			browserJWT, identity := setupSecurityAuditController(t)
			seedSecurityAuditRows(t)
			router := newSecurityAuditRouter()
			_, otherJWT := createAccessTokenTestSession(t, identity.UserID, "other-security-audit-session")
			for _, failure := range []string{"other session", "expired"} {
				proof := securityAuditReportProof(t, router, browserJWT, action.operation)
				credential, wantCode := otherJWT, "SECURITY_PROOF_INVALID"
				if failure == "expired" {
					credential, wantCode = browserJWT, "SECURITY_PROOF_EXPIRED"
					require.NoError(t, model.DB.Model(&model.AuthFlow{}).
						Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Update("expires_at", time.Now().Add(-time.Minute)).Error)
				}
				response := securityAuditCall(router, action.method, action.path, credential, proof, action.body)
				assert.Equal(t, http.StatusForbidden, response.Code, failure+": "+response.Body.String())
				assert.Equal(t, wantCode, errorCodeOf(t, response), failure)
				assert.Empty(t, response.Header().Get("Content-Disposition"), "a rejected proof exposes no export")
				var survivors, mutations int64
				require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("event_id LIKE 'api-evt-%'").Count(&survivors).Error)
				assert.EqualValues(t, 6, survivors)
				require.NoError(t, model.DB.Model(&model.Option{}).
					Where(&model.Option{Key: operation_setting.AuditRetentionDaysOptionKey}).Count(&mutations).Error)
				assert.Zero(t, mutations, "a rejected proof cannot persist retention")
				require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).
					Where("action = ?", model.SecurityAuditActionExport).Count(&mutations).Error)
				assert.Zero(t, mutations, "a rejected proof cannot prepare an export")
			}
		})
	}
}

func TestSecurityAuditExportRejectsUnsupportedFormat(t *testing.T) {
	browserJWT, _ := setupSecurityAuditController(t)
	router := newSecurityAuditRouter()
	proof := securityAuditReportProof(t, router, browserJWT, service.VerificationOperation{Scope: service.VerificationScopeAuditExport})

	response := securityAuditCall(router, http.MethodPost, "/api/security-audit/export", browserJWT, proof, `{"format":"pdf"}`)
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	assert.False(t, decodeSecurityAuditEnvelope(t, response).Success)

	response = securityAuditCall(router, http.MethodPost, "/api/security-audit/export", browserJWT, "", `{"format":"csv"}`)
	require.Equal(t, http.StatusForbidden, response.Code, "the export needs its own proof")
	assert.Equal(t, "SECURITY_PROOF_REQUIRED", errorCodeOf(t, response))
}

func TestSecurityAuditInstanceDNSSettingsRequireBoundProof(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "test-only")
	jwt, _ := setupSecurityAuditController(t)
	require.NoError(t, model.DB.AutoMigrate(&model.InstanceDNSSettings{}, &model.InstanceDNSState{}, &model.AuditEventOutbox{}))
	router := newSecurityAuditRouter()
	const path = "/api/system-info/cloudflare"
	router.GET(path, middleware.RootAuth(), middleware.DisableCache(), GetInstanceDNS)
	router.PUT(path, middleware.RootAuth(), middleware.DisableCache(), UpdateInstanceDNS)
	const body = `{"enabled":false,"zone_id":"0123456789abcdef0123456789abcdef","record_name":"api.example.org","token":"test-only-token"}`
	operation := service.VerificationOperation{Scope: service.VerificationScopeInstanceDNSUpdate, Context: []byte(fmt.Sprintf(`{"digest":"%x"}`, sha256.Sum256([]byte(body))))}
	response := securityAuditCall(router, http.MethodPut, path, jwt, "", body)
	require.Equal(t, http.StatusForbidden, response.Code)
	wrong := securityAuditReportProof(t, router, jwt, operation)
	response = securityAuditCall(router, http.MethodPut, path, jwt, wrong, strings.Replace(body, "api.example.org", "other.example.org", 1))
	require.Equal(t, http.StatusForbidden, response.Code)
	proof := securityAuditReportProof(t, router, jwt, operation)
	response = securityAuditCall(router, http.MethodPut, path, jwt, proof, body)
	envelope := decodeSecurityAuditEnvelope(t, response)
	require.True(t, envelope.Success, response.Body.String())
	require.NotEmpty(t, envelope.Data["revision"])
	assert.Equal(t, true, envelope.Data["token_configured"])
	assert.NotContains(t, response.Body.String(), "test-only-token")
	stored, err := model.ReadInstanceDNS(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, stored.SealedToken)
	assert.NotContains(t, stored.SealedToken, "test-only-token")
	response = securityAuditCall(router, http.MethodGet, path, jwt, "", "")
	assert.Equal(t, envelope.Data, decodeSecurityAuditEnvelope(t, response).Data)
	assert.NotContains(t, response.Body.String(), stored.SealedToken)
	assert.NotContains(t, response.Body.String(), "test-only-token")
	response = securityAuditCall(router, http.MethodPut, path, jwt, proof, body)
	assert.Equal(t, http.StatusForbidden, response.Code)
	require.NoError(t, model.DB.Delete(&stored).Error)
	var events []model.AuditEventOutbox
	require.NoError(t, model.DB.Where("action = ?", operation.Scope).Find(&events).Error)
	require.Len(t, events, 1)
	assert.NotContains(t, events[0].ParamsJson, "test-only-token")
	assert.NotContains(t, events[0].ParamsJson, stored.SealedToken)
	assert.Contains(t, events[0].ParamsJson, stored.ZoneID)
	assert.Contains(t, events[0].ParamsJson, stored.RecordName)
	assert.Contains(t, events[0].ParamsJson, stored.ProbeMode)
}

func TestSecurityAuditInstanceDNSUnbindPreservesManagedRecords(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "test-only")
	jwt, _ := setupSecurityAuditController(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.InstanceDNSSettings{}, &model.InstanceDNSState{}, &model.AuditEventOutbox{}))
	const path = "/api/system-info/cloudflare"
	router := newSecurityAuditRouter()
	router.PUT(path, middleware.RootAuth(), middleware.DisableCache(), UpdateInstanceDNS)
	save := func(body string) securityAuditEnvelope {
		t.Helper()
		op := service.VerificationOperation{Scope: service.VerificationScopeInstanceDNSUpdate, Context: []byte(fmt.Sprintf(`{"digest":"%x"}`, sha256.Sum256([]byte(body))))}
		proof := securityAuditReportProof(t, router, jwt, op)
		return decodeSecurityAuditEnvelope(t, securityAuditCall(router, http.MethodPut, path, jwt, proof, body))
	}
	settings := model.InstanceDNSSettings{ID: 1, ZoneID: strings.Repeat("e", 32), RecordName: "api.example.org", BindingID: "binding", Revision: "old", SealedToken: "old-token"}
	require.NoError(t, db.Create(&settings).Error)
	rows := []model.InstanceDNSState{
		{NodeName: "active", BindingID: settings.BindingID, RecordID: "record", ManagedIP: "8.8.8.8", Marker: "owned"},
		{NodeName: "retiring", BindingID: settings.BindingID, RetiredID: "old-record", RetiredIP: "8.8.4.4", RetiredMarker: "old-owned"},
	}
	require.NoError(t, db.Create(&rows).Error)
	result := save(`{"unbind":true,"revision":"old"}`)
	require.True(t, result.Success, result.Message)
	unbound, states, err := model.InstanceDNSOverview(t.Context())
	require.NoError(t, err)
	assert.False(t, unbound.Enabled)
	assert.Empty(t, unbound.SealedToken)
	assert.False(t, unbound.TokenConfigured)
	require.Len(t, states, 2)
	rebind := fmt.Sprintf(`{"zone_id":%q,"record_name":%q,"revision":%q,"token":"new-test-token"}`, settings.ZoneID, settings.RecordName, unbound.Revision)
	require.False(t, save(strings.Replace(rebind, settings.RecordName, "other.example.org", 1)).Success)
	result = save(rebind)
	require.True(t, result.Success, result.Message)
	rebound, states, err := model.InstanceDNSOverview(t.Context())
	require.NoError(t, err)
	assert.True(t, rebound.TokenConfigured)
	assert.Equal(t, settings.BindingID, rebound.BindingID)
	for _, row := range rows {
		assert.Equal(t, row, states[row.NodeName])
	}
}

func TestInstanceDNSRestoreRequiresHealthyProbe(t *testing.T) {
	jwt, _ := setupSecurityAuditController(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.InstanceDNSSettings{}, &model.InstanceDNSState{}, &model.SystemInstance{}, &model.AuditEventOutbox{}, &model.SystemTask{}))
	const node = "worker-1"
	const path = "/api/system-info/instances/" + node + "/rotation"
	router := newSecurityAuditRouter()
	router.POST("/api/system-info/instances/:node_name/rotation", middleware.RootAuth(), middleware.DisableCache(), SetInstanceRotation)
	now := common.GetTimestamp()
	require.NoError(t, model.UpsertSystemInstance(node, nil, now-10, now))
	require.NoError(t, db.Create(&model.InstanceDNSSettings{ID: 1, Enabled: true, BindingID: "binding", Revision: "revision"}).Error)
	row := model.InstanceDNSState{NodeName: node, BindingID: "binding", Version: 1, ManualOut: true, Health: "unhealthy", LastCheck: now}
	require.NoError(t, db.Create(&row).Error)
	const body = `{"manual_out":false,"version":1,"revision":"revision"}`
	op := service.VerificationOperation{Scope: service.VerificationScopeInstanceDNSRotation, Context: []byte(fmt.Sprintf(`{"digest":"%x"}`, sha256.Sum256([]byte(node+"\n"+body))))}
	restore := func() securityAuditEnvelope {
		proof := securityAuditReportProof(t, router, jwt, op)
		return decodeSecurityAuditEnvelope(t, securityAuditCall(router, http.MethodPost, path, jwt, proof, body))
	}
	require.False(t, restore().Success)
	require.NoError(t, db.First(&row, "node_name = ?", node).Error)
	assert.True(t, row.ManualOut)
	assert.Equal(t, int64(1), row.Version)
	require.NoError(t, db.Model(&row).Updates(map[string]any{"health": "healthy", "successes": 2, "last_check": now - model.SystemInstanceStaleAfterSeconds - 1}).Error)
	require.False(t, restore().Success)
	require.NoError(t, db.Model(&row).Update("last_check", now).Error)
	result := restore()
	require.True(t, result.Success, result.Message)
	assert.Equal(t, false, result.Data["manual_out"])
	assert.Equal(t, "pending", result.Data["dns"])
	require.NoError(t, db.First(&row, "node_name = ?", node).Error)
	assert.Zero(t, row.Successes)
}

func TestSecurityAuditRetentionValidatesAndRequiresProof(t *testing.T) {
	browserJWT, _ := setupSecurityAuditController(t)
	router := newSecurityAuditRouter()
	path := "/api/security-audit/settings/retention"

	response := securityAuditCall(router, http.MethodPut, path, browserJWT, "", `{"retention_days":30}`)
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Equal(t, "SECURITY_PROOF_REQUIRED", errorCodeOf(t, response))

	for _, body := range []string{`{"retention_days":-1}`, `{"retention_days":40000}`, `{"retention_days":"x"}`} {
		verifyBody := fmt.Sprintf(`{"method":%q,"scope":%q,"context":%s,"password":%q}`,
			service.VerificationMethodPassword, service.VerificationScopeAuditRetention, body, securityAuditProofPassword)
		verify := securityAuditCall(router, http.MethodPost, "/api/verify", browserJWT, "", verifyBody)
		require.Equal(t, http.StatusBadRequest, verify.Code, verify.Body.String())
		assert.Equal(t, "SECURITY_CONTEXT_INVALID", errorCodeOf(t, verify))

		proof := securityAuditReportProof(t, router, browserJWT, service.VerificationOperation{
			Scope: service.VerificationScopeAuditRetention, Context: []byte(`{"retention_days":30}`),
		})
		response := securityAuditCall(router, http.MethodPut, path, browserJWT, proof, body)
		require.Equal(t, http.StatusBadRequest, response.Code, body)
		assert.Equal(t, "AUDIT_RETENTION_INVALID", errorCodeOf(t, response), body)
	}

	proof := securityAuditReportProof(t, router, browserJWT, service.VerificationOperation{
		Scope: service.VerificationScopeAuditRetention, Context: []byte(`{"retention_days":30}`),
	})
	response = securityAuditCall(router, http.MethodPut, path, browserJWT, proof, `{"retention_days":30}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	envelope := decodeSecurityAuditEnvelope(t, response)
	require.True(t, envelope.Success)
	assert.EqualValues(t, 30, envelope.Data["retention_days"])
}

func TestSecurityAuditRetentionCannotBypassProofThroughOptions(t *testing.T) {
	browserJWT, identity := setupSecurityAuditController(t)
	settings := operation_setting.GetLogSetting()
	common.OptionMapRWMutex.Lock()
	previousDays := settings.AuditRetentionDays
	settings.AuditRetentionDays = 0
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		settings.AuditRetentionDays = previousDays
		common.OptionMapRWMutex.Unlock()
	})
	router := newSecurityAuditRouter()
	router.PUT("/api/option/", middleware.RootAuth(), UpdateOption)
	router.PUT("/api/option/batch", middleware.RootAuth(), UpdateOptionsBatch)
	optionPAT, _ := createScopedAccessToken(t, identity.UserID, 0, "option:write")
	for _, route := range []struct {
		path string
		body string
	}{
		{"/api/option/", `{"key":"log_setting.audit_retention_days","value":"30"}`},
		{"/api/option/", `{"key":"LOG_SETTING.AUDIT_RETENTION_DAYS","value":"30"}`},
		{"/api/option/batch", `{"options":[{"key":"AuditRetentionBypassSentinel","value":"unchanged"},{"key":"log_setting.audit_retention_days","value":"30"}]}`},
		{"/api/option/batch", `{"options":[{"key":"AuditRetentionBypassSentinel","value":"unchanged"},{"key":"LOG_SETTING.AUDIT_RETENTION_DAYS","value":"30"}]}`},
	} {
		for _, credential := range []string{browserJWT, optionPAT} {
			response := securityAuditCall(router, http.MethodPut, route.path, credential, "", route.body)
			envelope := decodeSecurityAuditEnvelope(t, response)
			assert.False(t, envelope.Success, "%s must not bypass the dedicated proof-guarded API: %s", route.path, response.Body.String())
			assert.Equal(t, "This setting must be saved through its dedicated settings API", envelope.Message)
			var stored int64
			require.NoError(t, model.DB.Model(&model.Option{}).
				Where(&model.Option{Key: operation_setting.AuditRetentionDaysOptionKey}).Count(&stored).Error)
			assert.Zero(t, stored, "a rejected request does not persist audit retention")
			require.NoError(t, model.DB.Model(&model.Option{}).
				Where(&model.Option{Key: "AuditRetentionBypassSentinel"}).Count(&stored).Error)
			assert.Zero(t, stored, "the rejected batch cannot commit another option")
			assert.Zero(t, operation_setting.AuditRetentionDays(), "a rejected request does not publish audit retention")
		}
	}
}

func TestAuditChangedSettingsKeepsOrdinaryChangesWithAnnouncement(t *testing.T) {
	user, _ := setupSecurityEnrollmentTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))
	const announcementKey = "console_setting.announcements"
	const ordinaryKey = "AuditAnnouncementSiblingSetting"
	const oldAnnouncement = `[{"content":"private old announcement","publishDate":"2026-12-12T00:00:00Z","type":"default"}]`
	const newAnnouncement = `[{"content":"private new announcement","publishDate":"2026-12-12T00:00:00Z","type":"default"}]`
	const oldOrdinary = "old setting"
	const newOrdinary = "new setting"
	require.NoError(t, db.Create(&[]model.Option{
		{Key: announcementKey, Value: oldAnnouncement},
		{Key: ordinaryKey, Value: oldOrdinary},
	}).Error)
	previousMap := common.OptionMap
	settings := console_setting.GetConsoleSetting()
	previousAnnouncements := settings.Announcements
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{announcementKey: oldAnnouncement, ordinaryKey: oldOrdinary}
	settings.Announcements = oldAnnouncement
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousMap
		settings.Announcements = previousAnnouncements
		common.OptionMapRWMutex.Unlock()
	})
	updates := []OptionUpdateRequest{
		{Key: announcementKey, Value: newAnnouncement},
		{Key: ordinaryKey, Value: newOrdinary},
	}
	body, err := common.Marshal(struct {
		Options []OptionUpdateRequest `json:"options"`
	}{Options: updates})
	require.NoError(t, err)
	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/batch", strings.NewReader(string(body)))
	c.Set("id", user.Id)
	c.Set("username", user.Username)
	c.Set("role", common.RoleRootUser)
	c.Set(common.RequestIdKey, "announcement-batch")
	UpdateOptionsBatch(c)
	assert.JSONEq(t, `{"success":true,"message":"","data":null}`, response.Body.String())
	var event model.AuditEventOutbox
	require.NoError(t, db.Where("action = ?", "option.update").Take(&event).Error)
	assert.Equal(t, user.Id, event.ActorUserId)
	assert.Equal(t, "announcement-batch", event.RequestId)
	var audited struct {
		ChangedSettings []model.SecurityAuditSettingChange `json:"changed_settings"`
	}
	require.NoError(t, common.Unmarshal([]byte(event.ParamsJson), &audited))
	require.Len(t, audited.ChangedSettings, 2)
	byKey := make(map[string]model.SecurityAuditSettingChange, len(audited.ChangedSettings))
	for _, change := range audited.ChangedSettings {
		byKey[change.Key] = change
	}
	announcement := byKey[announcementKey]
	assert.True(t, announcement.Secret)
	assert.Nil(t, announcement.Before)
	assert.Nil(t, announcement.After)
	ordinary := byKey[ordinaryKey]
	require.NotNil(t, ordinary.Before)
	require.NotNil(t, ordinary.After)
	assert.Equal(t, oldOrdinary, *ordinary.Before)
	assert.Equal(t, newOrdinary, *ordinary.After)
	serialized, err := common.Marshal(event)
	require.NoError(t, err)
	assert.NotContains(t, string(serialized), "private old announcement")
	assert.NotContains(t, string(serialized), "private new announcement")
}

func TestSecurityAuditSettingsAreReadableWithoutProof(t *testing.T) {
	browserJWT, _ := setupSecurityAuditController(t)
	router := newSecurityAuditRouter()

	response := securityAuditCall(router, http.MethodGet, "/api/security-audit/settings", browserJWT, "", "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	envelope := decodeSecurityAuditEnvelope(t, response)
	require.True(t, envelope.Success)
	assert.Contains(t, envelope.Data, "retention_days")
	assert.Contains(t, envelope.Data, "chain")
	chain, ok := envelope.Data["chain"].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, chain, "verified_rows")
	assert.Contains(t, chain, "total_rows")
	assert.Contains(t, chain, "partial")

	response = securityAuditCall(router, http.MethodGet, "/api/security-audit/chain", browserJWT, "", "")
	require.Equal(t, http.StatusOK, response.Code, "the chain alias stays available")
	assert.True(t, decodeSecurityAuditEnvelope(t, response).Success)

	response = securityAuditCall(router, http.MethodGet, "/api/security-audit/summary", browserJWT, "", "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	summary := decodeSecurityAuditEnvelope(t, response)
	require.True(t, summary.Success)
	assert.Contains(t, summary.Data, "last_24h")
}

func TestSecurityAuditExportWritesRedactedNDJSON(t *testing.T) {
	browserJWT, _ := setupSecurityAuditController(t)
	seedSecurityAuditRows(t)
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("event_id = ?", "api-evt-2").
		Updates(map[string]any{"content": "changed password=hunter2"}).Error)
	router := newSecurityAuditRouter()
	proof := securityAuditReportProof(t, router, browserJWT, service.VerificationOperation{Scope: service.VerificationScopeAuditExport})

	response := securityAuditCall(router, http.MethodPost, "/api/security-audit/export", browserJWT, proof, `{"format":"json"}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	lines := strings.Split(strings.TrimSpace(response.Body.String()), "\n")
	require.GreaterOrEqual(t, len(lines), 2)
	assert.NotContains(t, response.Body.String(), "hunter2", "the export re-redacts stored content")
	last := len(lines) - 1
	var tail struct {
		Success bool `json:"success"`
		Data    struct {
			Count int `json:"count"`
		} `json:"data"`
	}
	require.NoError(t, common.UnmarshalJsonStr(lines[last], &tail))
	assert.True(t, tail.Success)
	assert.Equal(t, 6, tail.Data.Count)
	for _, line := range lines[:last] {
		var row map[string]any
		require.NoError(t, common.UnmarshalJsonStr(line, &row), line)
		_, hasEvent := row["event_id"]
		assert.True(t, hasEvent, line)
	}
}

// Storage failures reach three more process-log boundaries than the protected
// action handlers: the post-commit outbox retirement of a committed clear, the
// chain verification read, and the direct audit writer. Each keeps its existing
// return value and durable state, and each must describe the failed operation
// without republishing the private driver error.
func TestSecurityAuditStorageErrorPropagationKeepsLogsPrivate(t *testing.T) {
	for _, failure := range []string{"clear retirement", "chain verification", "direct audit writer"} {
		t.Run(failure, func(t *testing.T) {
			browserJWT, identity := setupSecurityAuditController(t)
			seedSecurityAuditRows(t)
			router := newSecurityAuditRouter()
			originalDB, originalLogDB := model.DB, model.LOG_DB
			privateFailure := errors.New("private audit storage error SELECT secret_column private-db-host secret-storage-value")
			const callback = "security-audit:storage-error-propagation"
			var failureHits atomic.Int32
			var proof string
			var before []model.AuditLog
			require.NoError(t, originalLogDB.Order("id").Find(&before).Error)
			switch failure {
			case "clear retirement":
				proof = securityAuditReportProof(t, router, browserJWT, service.VerificationOperation{Scope: service.VerificationScopeAuditClear})
				require.NoError(t, originalDB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table != "audit_event_outbox" {
						return
					}
					updates, ok := tx.Statement.Dest.(map[string]any)
					if ok && updates["last_error"] == model.SecurityAuditOutboxCleared {
						failureHits.Add(1)
						tx.AddError(privateFailure)
					}
				}))
				t.Cleanup(func() { require.NoError(t, originalDB.Callback().Update().Remove(callback)) })
			case "chain verification":
				require.NoError(t, originalLogDB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
					// The checkpoint snapshot is the bounded read this case
					// targets; the schema probe runs without a WHERE clause and
					// must stay unaffected so the real verification path runs.
					if tx.Statement.Table != "audit_logs" {
						return
					}
					if _, bounded := tx.Statement.Clauses["WHERE"]; !bounded {
						return
					}
					failureHits.Add(1)
					tx.AddError(privateFailure)
				}))
				t.Cleanup(func() { require.NoError(t, originalLogDB.Callback().Query().Remove(callback)) })
			case "direct audit writer":
				require.NoError(t, originalLogDB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
					entry, ok := tx.Statement.Dest.(*model.AuditLog)
					if ok && entry.EventId == "direct-audit-private-error" {
						failureHits.Add(1)
						tx.AddError(privateFailure)
					}
				}))
				t.Cleanup(func() { require.NoError(t, originalLogDB.Callback().Create().Remove(callback)) })
			}
			var output bytes.Buffer
			common.LogWriterMu.Lock()
			previousWriter := gin.DefaultErrorWriter
			gin.DefaultErrorWriter = &output
			common.LogWriterMu.Unlock()
			t.Cleanup(func() {
				common.LogWriterMu.Lock()
				gin.DefaultErrorWriter = previousWriter
				common.LogWriterMu.Unlock()
			})
			var diagnostic string
			switch failure {
			case "clear retirement":
				response := securityAuditCall(router, http.MethodPost, "/api/security-audit/clear", browserJWT, proof, "")
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				envelope := decodeSecurityAuditEnvelope(t, response)
				require.True(t, envelope.Success)
				assert.EqualValues(t, 6, envelope.Data["deleted"], "post-commit bookkeeping failure does not turn a committed clear into rollback")
				require.EqualValues(t, 1, failureHits.Load(), "the real post-commit retirement update must receive the storage error")
				var checkpoint model.AuditLog
				require.NoError(t, originalLogDB.Where("event_id = ?", model.AuditChainCheckpointEventId).Take(&checkpoint).Error)
				require.NotNil(t, checkpoint.Other.Chain)
				assert.Positive(t, checkpoint.Other.Chain.OutboxFenceSeq)
				var rows []model.AuditLog
				require.NoError(t, originalLogDB.Where("event_id <> ?", model.AuditChainCheckpointEventId).Find(&rows).Error)
				require.Len(t, rows, 1)
				assert.Equal(t, model.SecurityAuditActionClear, rows[0].Action)
				assert.Equal(t, envelope.Data["tombstone_event_id"], rows[0].EventId)
				verification, err := model.VerifyAuditChain(t.Context())
				require.NoError(t, err)
				assert.True(t, verification.Verifiable)
				var pending int64
				require.NoError(t, originalDB.Model(&model.AuditEventOutbox{}).
					Where("id <= ? AND delivered_at = 0", checkpoint.Other.Chain.OutboxFenceSeq).Count(&pending).Error)
				assert.Positive(t, pending, "failed bookkeeping leaves the signed fence authoritative for pending delivery")
				replay := securityAuditCall(router, http.MethodPost, "/api/security-audit/clear", browserJWT, proof, "")
				assert.Equal(t, http.StatusForbidden, replay.Code)
				assert.Equal(t, "SECURITY_PROOF_CONSUMED", errorCodeOf(t, replay))
				diagnostic = common.LogText("audit clear could not retire pending events")
			case "chain verification":
				response := securityAuditCall(router, http.MethodGet, "/api/security-audit/chain", browserJWT, "", "")
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				envelope := decodeSecurityAuditEnvelope(t, response)
				assert.True(t, envelope.Success)
				assert.Equal(t, false, envelope.Data["verifiable"], "storage failure never invents a verified chain")
				assert.EqualValues(t, 0, envelope.Data["verified_rows"])
				require.EqualValues(t, 1, failureHits.Load(), "the actual chain snapshot query must receive the private storage error")
				require.NoError(t, originalLogDB.Callback().Query().Remove(callback))
				var after []model.AuditLog
				require.NoError(t, originalLogDB.Order("id").Find(&after).Error)
				assert.Equal(t, before, after)
				diagnostic = common.LogText("audit chain verification failed")
			case "direct audit writer":
				model.RecordAuditLog(nil, model.AuditLog{
					EventId: "direct-audit-private-error", RequestId: "direct-audit-correlation",
					UserId: identity.UserID, Username: "audit-root", ActorRole: common.RoleRootUser,
					Category: model.AuditCategorySecurity, Action: "audit.write", Content: "safe audit event",
				})
				require.EqualValues(t, 1, failureHits.Load())
				var after []model.AuditLog
				require.NoError(t, originalLogDB.Order("id").Find(&after).Error)
				assert.Equal(t, before, after, "failed direct append leaves the existing chain intact")
				diagnostic = common.LogText("audit log write failed (request_id=%s): %v", "direct-audit-correlation", "delivery_failed")
			}
			common.LogWriterMu.Lock()
			logOutput := output.String()
			common.LogWriterMu.Unlock()
			assert.Contains(t, logOutput, diagnostic, "sanitization must retain the failed operation and its existing correlation")
			assert.Contains(t, logOutput, "[ERR]")
			for _, secret := range []string{"private audit storage", "SELECT", "secret_column", "private-db-host", "secret-storage-value", browserJWT} {
				assert.NotContains(t, logOutput, secret)
			}
			if proof != "" {
				assert.NotContains(t, logOutput, proof)
			}
		})
	}
}
