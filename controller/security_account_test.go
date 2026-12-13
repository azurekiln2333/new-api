package controller

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Literal scopes keep the tests-only revision buildable before restore exists.
func TestAdminUserRestorePreservesHistoryAndRevokesOldCredentials(t *testing.T) {
	for _, sharedLogDB := range []bool{false, true} {
		name := "independent_log_database"
		if sharedLogDB {
			name = "shared_log_database"
		}
		t.Run(name, func(t *testing.T) {
			operator, identity, target := setupAdminUserTest(t)
			if sharedLogDB {
				model.LOG_DB = model.DB
			}
			require.NoError(t, model.DB.AutoMigrate(&model.Token{}))
			require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}, &model.AuditLog{}))
			server := miniredis.RunT(t)
			previousRedis, previousEnabled := common.RDB, common.RedisEnabled
			client := redis.NewClient(&redis.Options{Addr: server.Addr()})
			common.RDB, common.RedisEnabled = client, true
			t.Cleanup(func() {
				require.NoError(t, client.Close())
				common.RDB, common.RedisEnabled = previousRedis, previousEnabled
			})
			legacy := "r54-restore-legacy"
			require.NoError(t, model.DB.Model(target).Updates(map[string]any{"access_token": legacy, "display_name": "Retained profile", "remark": "Retained remark"}).Error)
			apiToken := &model.Token{UserId: target.Id, Key: "r54RestoreApiKey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
			require.NoError(t, apiToken.Insert())
			pat, grant := createScopedAccessToken(t, target.Id, 0, "profile:read")
			oldSession, err := service.CreateLoginSession(target.Id, "password", "127.0.0.1", "restore-old")
			require.NoError(t, err)
			rootToken, _, err := service.IssueAccessToken(identity)
			require.NoError(t, err)
			router := newAdminUserRestoreTestRouter()
			credentials := []struct{ path, token string }{
				{"/api/user/self", oldSession.AccessToken}, {"/api/user/self", pat}, {"/api/user/self", legacy},
				{"/v1/models", apiToken.Key}, {"/api/usage/token", apiToken.Key},
			}
			for _, credential := range credentials {
				response := accessTokenRequest(router, http.MethodGet, credential.path, credential.token, "", "")
				require.Less(t, response.Code, http.StatusBadRequest, response.Body.String())
			}
			var original model.User
			require.NoError(t, model.DB.First(&original, target.Id).Error)
			history := &model.Log{UserId: target.Id, Type: model.LogTypeSystem, Content: "Retained account history"}
			require.NoError(t, model.LOG_DB.Create(history).Error)
			require.NoError(t, model.LOG_DB.First(history, history.Id).Error)
			revoked, err := model.DeleteUserById(target.Id)
			require.NoError(t, err)
			assert.EqualValues(t, 1, revoked)
			var deleted model.User
			require.NoError(t, model.DB.Unscoped().First(&deleted, target.Id).Error)
			require.True(t, deleted.DeletedAt.Valid)
			assert.Equal(t, original.AuthVersion+1, deleted.AuthVersion)

			proofRequest := fmt.Sprintf(`{"scope":"admin.user.restore","method":"password","password":"enrollment-password","context":{"user_id":%d}}`, target.Id)
			response := accessTokenRequest(router, http.MethodPost, "/api/verify", rootToken, "", proofRequest)
			verified := decodeSecurityEnrollmentResponse(t, response)
			require.True(t, verified.Success, response.Body.String())
			var proof service.SecurityProof
			require.NoError(t, common.Unmarshal(verified.Data, &proof))
			require.NotEmpty(t, proof.ProofToken)
			body := fmt.Sprintf(`{"id":%d,"action":"restore"}`, target.Id)
			response = accessTokenRequest(router, http.MethodPost, "/api/user/manage", rootToken, proof.ProofToken, body)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.True(t, decodeSecurityEnrollmentResponse(t, response).Success, response.Body.String())
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
			var restored model.User
			require.NoError(t, model.DB.First(&restored, target.Id).Error)
			expected := original
			expected.AuthVersion = original.AuthVersion + 2
			expected.AccessToken, expected.AccessTokenCreatedAt = nil, nil
			assert.Equal(t, expected, restored, "only deletion and credential state changes")
			var retained model.Log
			require.NoError(t, model.LOG_DB.First(&retained, history.Id).Error)
			assert.Equal(t, *history, retained)
			var token model.Token
			require.NoError(t, model.DB.First(&token, apiToken.Id).Error)
			assert.Equal(t, common.TokenStatusDisabled, token.Status)
			assert.Equal(t, apiToken.Key, token.Key)
			_, err = model.GetUserAccessToken(target.Id, grant.Id)
			assert.ErrorIs(t, err, model.ErrAccessTokenNotFound)
			for _, credential := range credentials {
				response = accessTokenRequest(router, http.MethodGet, credential.path, credential.token, "", "")
				assert.GreaterOrEqual(t, response.Code, http.StatusBadRequest, response.Body.String())
			}
			_, _, err = service.RefreshLoginSession(oldSession.RefreshToken, oldSession.Session.SID, "127.0.0.1", "restore-old")
			assert.Error(t, err)
			legacyUser, err := model.ValidateAccessToken(legacy)
			require.NoError(t, err)
			assert.Nil(t, legacyUser)
			var event model.AuditEventOutbox
			require.NoError(t, model.DB.Where("action = ? AND actor_user_id = ?", "user.restore", operator.Id).First(&event).Error)
			assert.True(t, event.Success)
			assert.Equal(t, common.RoleRootUser, event.ActorRole)
			assert.Zero(t, event.DeliveredAt)
			var params map[string]any
			require.NoError(t, common.UnmarshalJsonStr(event.ParamsJson, &params))
			assert.EqualValues(t, target.Id, params["target_user_id"])
			assert.Equal(t, "password", params["verification_method"])
			drainControllerAuditOutbox(t)
			var audit model.AuditLog
			require.NoError(t, model.LOG_DB.Where("event_id = ?", event.EventId).First(&audit).Error)
			assert.Equal(t, operator.Id, audit.UserId)
			assert.Equal(t, common.RoleRootUser, audit.ActorRole)
			assert.True(t, audit.Success)
			require.NotNil(t, audit.Other.Op)
			targetID, err := common.Marshal(audit.Other.Op.Params["target_user_id"])
			require.NoError(t, err)
			assert.JSONEq(t, fmt.Sprint(target.Id), string(targetID))
			encoded, err := common.Marshal([]any{event, audit})
			require.NoError(t, err)
			for _, secret := range []string{proof.ProofToken, legacy, apiToken.Key, pat, oldSession.AccessToken, oldSession.RefreshToken, original.Password, "enrollment-password"} {
				assert.NotContains(t, string(encoded), secret)
			}
			response = accessTokenRequest(router, http.MethodPost, "/api/user/manage", rootToken, proof.ProofToken, body)
			assert.Equal(t, http.StatusForbidden, response.Code)
			assert.Equal(t, "SECURITY_PROOF_CONSUMED", decodeSecurityEnrollmentResponse(t, response).Code)
			previousPolicy := common.LoginVerificationRequiredEnabled
			common.LoginVerificationRequiredEnabled = false
			t.Cleanup(func() { common.LoginVerificationRequiredEnabled = previousPolicy })
			response = accessTokenRequest(router, http.MethodPost, "/api/user/login", "", "", fmt.Sprintf(`{"username":%q,"password":"managed-password"}`, target.Username))
			login := decodeSecurityEnrollmentResponse(t, response)
			require.True(t, login.Success, response.Body.String())
			var session struct {
				AccessToken string `json:"access_token"`
			}
			require.NoError(t, common.Unmarshal(login.Data, &session))
			require.NotEmpty(t, session.AccessToken)
			response = accessTokenRequest(router, http.MethodGet, "/api/user/self", session.AccessToken, "", "")
			assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
		})
	}
}

func newAdminUserRestoreTestRouter() *gin.Engine {
	router := newAccessTokenTestRouter()
	router.POST("/api/user/manage", middleware.AdminAuth(), ManageUser)
	router.POST("/api/user/login", Login)
	router.GET("/v1/models", middleware.TokenAuth(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	router.GET("/api/usage/token", middleware.TokenAuthReadOnly(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	return router
}

func TestAdminUserRestoreRejectsInvalidAuthorizationAndTargets(t *testing.T) {
	for _, scenario := range []string{"common_user", "administrator", "missing_proof", "wrong_target", "wrong_scope", "expired_proof", "consumed_proof", "active_target", "missing_target", "self", "root_target", "PAT", "legacy_bearer", "other_session", "password_disabled", "factor_added"} {
		t.Run(scenario, func(t *testing.T) {
			operator, identity, target := setupAdminUserTest(t)
			require.NoError(t, model.DB.AutoMigrate(&model.Token{}))
			rootToken, _, err := service.IssueAccessToken(identity)
			require.NoError(t, err)
			if scenario != "active_target" {
				_, err = model.DeleteUserById(target.Id)
				require.NoError(t, err)
			}
			operation := service.VerificationOperation{Scope: "admin.user.restore", Context: []byte(fmt.Sprintf(`{"user_id":%d}`, target.Id))}
			proof := ""
			if scenario != "missing_proof" && scenario != "common_user" && scenario != "administrator" {
				if scenario == "wrong_target" {
					operation.Context = []byte(`{"user_id":999999}`)
				}
				if scenario == "wrong_scope" {
					operation.Scope = service.VerificationScopeAdminUserDelete
				}
				proof = issueSecurityEnrollmentProof(t, identity, operation, service.VerificationMethodPassword)
			}
			id := target.Id
			switch scenario {
			case "common_user", "administrator":
				role := common.RoleCommonUser
				if scenario == "administrator" {
					role = common.RoleAdminUser
				}
				require.NoError(t, model.DB.Model(operator).Update("role", role).Error)
				require.NoError(t, model.PublishUserAuthCache(operator.Id))
			case "expired_proof":
				require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Update("expires_at", time.Now().Add(-time.Minute)).Error)
			case "consumed_proof":
				_, err = service.ConsumeOperationProof(proof, identity, operation)
				require.NoError(t, err)
			case "missing_target":
				id = 999999
				proof = issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: "admin.user.restore", Context: []byte(`{"user_id":999999}`)}, service.VerificationMethodPassword)
			case "self":
				id = operator.Id
				proof = issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: "admin.user.restore", Context: []byte(fmt.Sprintf(`{"user_id":%d}`, id))}, service.VerificationMethodPassword)
			case "root_target":
				require.NoError(t, model.DB.Unscoped().Model(&model.User{}).Where("id = ?", target.Id).Update("role", common.RoleRootUser).Error)
			case "other_session":
				bundle, err := service.CreateLoginSession(operator.Id, "password", "127.0.0.1", "other-root-session")
				require.NoError(t, err)
				rootToken = bundle.AccessToken
			case "password_disabled":
				previous := common.PasswordLoginEnabled
				common.PasswordLoginEnabled = false
				t.Cleanup(func() { common.PasswordLoginEnabled = previous })
			case "factor_added":
				require.NoError(t, model.DB.Create(&model.TwoFA{UserId: operator.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
			case "PAT":
				rootToken, _ = createScopedAccessToken(t, operator.Id, 0, "user:write")
			case "legacy_bearer":
				rootToken = "r54-root-legacy"
				require.NoError(t, model.DB.Model(operator).Update("access_token", rootToken).Error)
			}
			var before model.User
			require.NoError(t, model.DB.Unscoped().First(&before, target.Id).Error)
			response := accessTokenRequest(newAdminUserRestoreTestRouter(), http.MethodPost, "/api/user/manage", rootToken, proof, fmt.Sprintf(`{"id":%d,"action":"restore"}`, id))
			assert.False(t, decodeSecurityEnrollmentResponse(t, response).Success, response.Body.String())
			if scenario != "active_target" && scenario != "missing_target" {
				assert.GreaterOrEqual(t, response.Code, http.StatusBadRequest, response.Body.String())
			}
			if scenario == "common_user" || scenario == "administrator" || scenario == "PAT" || scenario == "legacy_bearer" {
				assert.NotContains(t, response.Body.String(), target.Username)
				response = accessTokenRequest(newAdminUserRestoreTestRouter(), http.MethodPost, "/api/verify", rootToken, "", fmt.Sprintf(`{"scope":"admin.user.restore","method":"password","password":"enrollment-password","context":{"user_id":%d}}`, target.Id))
				assert.False(t, decodeSecurityEnrollmentResponse(t, response).Success, response.Body.String())
			}
			if scenario == "active_target" {
				assert.Equal(t, http.StatusOK, response.Code)
				assert.Contains(t, response.Body.String(), `"message_key":"Invalid parameters"`)
			}
			if scenario == "missing_target" {
				assert.Equal(t, http.StatusOK, response.Code)
				assert.Contains(t, response.Body.String(), `"message_key":"User does not exist"`)
			}
			var after model.User
			require.NoError(t, model.DB.Unscoped().First(&after, target.Id).Error)
			assert.Equal(t, before, after)
			var successful int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ? AND success = ?", "user.restore", true).Count(&successful).Error)
			assert.Zero(t, successful)
		})
	}
}

func TestAdminUserRestoreRollsBackUserCredentialsAndOutbox(t *testing.T) {
	for _, stage := range []string{"user", "api_token", "PAT", "session", "outbox"} {
		t.Run(stage, func(t *testing.T) {
			operator, identity, target := setupAdminUserTest(t)
			require.NoError(t, model.DB.AutoMigrate(&model.Token{}))
			legacy := "r54-rollback-legacy"
			require.NoError(t, model.DB.Model(target).Update("access_token", legacy).Error)
			apiToken := &model.Token{UserId: target.Id, Key: "r54RollbackApiKey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
			require.NoError(t, apiToken.Insert())
			_, grant := createScopedAccessToken(t, target.Id, 0, "profile:read")
			bundle, err := service.CreateLoginSession(target.Id, "password", "127.0.0.1", "rollback")
			require.NoError(t, err)
			// Historical deletion with retained live credentials: restore cannot
			// rely on a previous revocation having completed.
			require.NoError(t, model.DB.Model(target).Update("deleted_at", time.Now()).Error)
			var before model.User
			require.NoError(t, model.DB.Unscoped().First(&before, target.Id).Error)
			var sessionBefore model.UserSession
			require.NoError(t, model.DB.First(&sessionBefore, "sid = ?", bundle.Session.SID).Error)
			operation := service.VerificationOperation{Scope: "admin.user.restore", Context: []byte(fmt.Sprintf(`{"user_id":%d}`, target.Id))}
			proof := issueSecurityEnrollmentProof(t, identity, operation, service.VerificationMethodPassword)
			const callback = "r54:restore-write-failure"
			injected := false
			fail := func(tx *gorm.DB) {
				table := map[string]string{"user": "users", "api_token": "tokens", "PAT": "user_access_tokens", "session": "user_sessions", "outbox": "audit_event_outbox"}[stage]
				if tx.Statement.Table == table {
					injected = true
					tx.AddError(errors.New("private synthetic restore failure"))
				}
			}
			require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, fail))
			require.NoError(t, model.DB.Callback().Delete().Before("gorm:delete").Register(callback, fail))
			require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, fail))
			t.Cleanup(func() {
				require.NoError(t, model.DB.Callback().Update().Remove(callback))
				require.NoError(t, model.DB.Callback().Delete().Remove(callback))
				require.NoError(t, model.DB.Callback().Create().Remove(callback))
			})
			rootToken, _, err := service.IssueAccessToken(identity)
			require.NoError(t, err)
			response := accessTokenRequest(newAdminUserRestoreTestRouter(), http.MethodPost, "/api/user/manage", rootToken, proof, fmt.Sprintf(`{"id":%d,"action":"restore"}`, target.Id))
			require.True(t, injected, "restore must reach the injected %s failure", stage)
			assert.False(t, decodeSecurityEnrollmentResponse(t, response).Success)
			assert.NotContains(t, response.Body.String(), "private synthetic")
			var after model.User
			require.NoError(t, model.DB.Unscoped().First(&after, target.Id).Error)
			assert.Equal(t, before, after)
			var token model.Token
			require.NoError(t, model.DB.First(&token, apiToken.Id).Error)
			assert.Equal(t, common.TokenStatusEnabled, token.Status)
			_, err = model.GetUserAccessToken(target.Id, grant.Id)
			assert.NoError(t, err)
			var sessionAfter model.UserSession
			require.NoError(t, model.DB.First(&sessionAfter, "sid = ?", bundle.Session.SID).Error)
			assert.Equal(t, sessionBefore, sessionAfter)
			var successful int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ? AND actor_user_id = ? AND success = ?", "user.restore", operator.Id, true).Count(&successful).Error)
			assert.Zero(t, successful)
			_, err = service.ConsumeOperationProof(proof, identity, operation)
			assert.ErrorIs(t, err, service.ErrProofConsumed, "a failed transaction never restores a spent proof")
		})
	}
}

func TestAdminUserRestoreRechecksActorInsideTransaction(t *testing.T) {
	for _, change := range []string{"role", "status", "auth_version", "session"} {
		t.Run(change, func(t *testing.T) {
			operator, identity, target := setupAdminUserTest(t)
			require.NoError(t, model.DB.AutoMigrate(&model.Token{}))
			_, err := model.DeleteUserById(target.Id)
			require.NoError(t, err)
			operation := service.VerificationOperation{Scope: "admin.user.restore", Context: []byte(fmt.Sprintf(`{"user_id":%d}`, target.Id))}
			proof := issueSecurityEnrollmentProof(t, identity, operation, service.VerificationMethodPassword)
			rootToken, _, err := service.IssueAccessToken(identity)
			require.NoError(t, err)
			const callback = "r54:actor-changed-after-proof-check"
			consuming, changed := false, false
			require.NoError(t, model.DB.Callback().Update().After("gorm:update").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table == "auth_flows" {
					consuming = true
				}
			}))
			// The final authoritative proof-session read already populated its
			// snapshot. Commit the change with consumption, then require the
			// separate restore transaction to reject that stale actor.
			require.NoError(t, model.DB.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
				if !consuming || changed || tx.Statement.Table != "user_sessions" {
					return
				}
				changed = true
				writer := tx.Session(&gorm.Session{NewDB: true})
				if change == "session" {
					tx.AddError(writer.Model(&model.UserSession{}).Where("sid = ?", identity.SessionID).Update("status", model.UserSessionStatusRevoked).Error)
					return
				}
				value := any(common.RoleAdminUser)
				if change == "status" {
					value = common.UserStatusDisabled
				}
				if change == "auth_version" {
					value = identity.UserAuthVersion + 1
				}
				tx.AddError(writer.Model(&model.User{}).Where("id = ?", operator.Id).Update(change, value).Error)
			}))
			t.Cleanup(func() {
				require.NoError(t, model.DB.Callback().Update().Remove(callback))
				require.NoError(t, model.DB.Callback().Query().Remove(callback))
			})
			response := accessTokenRequest(newAdminUserRestoreTestRouter(), http.MethodPost, "/api/user/manage", rootToken, proof, fmt.Sprintf(`{"id":%d,"action":"restore"}`, target.Id))
			require.True(t, changed)
			assert.False(t, decodeSecurityEnrollmentResponse(t, response).Success, response.Body.String())
			var targetAfter model.User
			require.NoError(t, model.DB.Unscoped().First(&targetAfter, target.Id).Error)
			assert.True(t, targetAfter.DeletedAt.Valid)
			assert.Equal(t, target.AuthVersion+1, targetAfter.AuthVersion)
			if change == "role" {
				var actorAfter model.User
				require.NoError(t, model.DB.First(&actorAfter, operator.Id).Error)
				assert.Equal(t, common.RoleAdminUser, actorAfter.Role)
			}
			var success int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ? AND success = ?", "user.restore", true).Count(&success).Error)
			assert.Zero(t, success)
		})
	}
}

func TestAdminUserRestoreHistoricalCredentialsStayRevokedAfterCacheExpiry(t *testing.T) {
	operator, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}))
	server := miniredis.RunT(t)
	previousRedis, previousEnabled := common.RDB, common.RedisEnabled
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() {
		require.NoError(t, client.Close())
		common.RDB, common.RedisEnabled = previousRedis, previousEnabled
	})
	legacy := "r54-historical-legacy"
	require.NoError(t, model.DB.Model(target).Update("access_token", legacy).Error)
	apiToken := &model.Token{UserId: target.Id, Key: "r54HistoricalApiKey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, apiToken.Insert())
	pat, _ := createScopedAccessToken(t, target.Id, 0, "profile:read")
	session, err := service.CreateLoginSession(target.Id, "password", "127.0.0.1", "historical")
	require.NoError(t, err)
	router := newAdminUserRestoreTestRouter()
	for _, credential := range []struct{ path, token string }{
		{"/v1/models", apiToken.Key}, {"/api/user/self", pat}, {"/api/user/self", session.AccessToken},
	} {
		response := accessTokenRequest(router, http.MethodGet, credential.path, credential.token, "", "")
		require.Less(t, response.Code, http.StatusBadRequest, response.Body.String())
	}
	require.NoError(t, model.DB.Model(target).Update("deleted_at", time.Now()).Error)
	// An old deletion kept live SQL and cached credentials. Current deletion
	// already revokes PATs; restore must independently close this older path.
	proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: "admin.user.restore", Context: []byte(fmt.Sprintf(`{"user_id":%d}`, target.Id))}, service.VerificationMethodPassword)
	rootToken, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	response := accessTokenRequest(router, http.MethodPost, "/api/user/manage", rootToken, proof, fmt.Sprintf(`{"id":%d,"action":"restore"}`, target.Id))
	require.True(t, decodeSecurityEnrollmentResponse(t, response).Success, response.Body.String())
	for _, expire := range []bool{false, true} {
		if expire {
			server.FastForward(time.Duration(max(common.RedisKeyCacheSeconds(), 60)*3) * time.Second)
		}
		for _, credential := range []struct{ path, token string }{
			{"/v1/models", apiToken.Key}, {"/api/usage/token", apiToken.Key}, {"/api/user/self", legacy}, {"/api/user/self", pat}, {"/api/user/self", session.AccessToken},
		} {
			response = accessTokenRequest(router, http.MethodGet, credential.path, credential.token, "", "")
			assert.GreaterOrEqual(t, response.Code, http.StatusBadRequest, response.Body.String())
		}
	}
	var revoked model.UserSession
	require.NoError(t, model.DB.First(&revoked, "sid = ?", session.Session.SID).Error)
	assert.Equal(t, model.UserSessionStatusRevoked, revoked.Status)
	var outbox model.AuditEventOutbox
	require.NoError(t, model.DB.Where("action = ? AND actor_user_id = ?", "user.restore", operator.Id).First(&outbox).Error)
	assert.True(t, outbox.Success)
}

func TestAdminUserRestoreFailsClosedWhenCredentialFenceFails(t *testing.T) {
	_, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}))
	server := miniredis.RunT(t)
	previousRedis, previousEnabled := common.RDB, common.RedisEnabled
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() {
		require.NoError(t, client.Close())
		common.RDB, common.RedisEnabled = previousRedis, previousEnabled
	})
	require.NoError(t, model.DB.Model(target).Update("access_token", "r54-fence-legacy").Error)
	apiToken := &model.Token{UserId: target.Id, Key: "r54FenceFailureApiKey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, apiToken.Insert())
	_, grant := createScopedAccessToken(t, target.Id, 0, "profile:read")
	bundle, err := service.CreateLoginSession(target.Id, "password", "127.0.0.1", "fence-failure")
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(target).Update("deleted_at", time.Now()).Error)
	var before model.User
	require.NoError(t, model.DB.Unscoped().First(&before, target.Id).Error)
	proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: "admin.user.restore", Context: []byte(fmt.Sprintf(`{"user_id":%d}`, target.Id))}, service.VerificationMethodPassword)
	const callback = "r54:credential-fence-unavailable"
	reached := false
	require.NoError(t, model.DB.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" {
			reached = true
			server.SetError("private credential cache unavailable")
		}
	}))
	t.Cleanup(func() { require.NoError(t, model.DB.Callback().Query().Remove(callback)) })
	rootToken, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	response := accessTokenRequest(newAdminUserRestoreTestRouter(), http.MethodPost, "/api/user/manage", rootToken, proof, fmt.Sprintf(`{"id":%d,"action":"restore"}`, target.Id))
	require.True(t, reached)
	assert.False(t, decodeSecurityEnrollmentResponse(t, response).Success, response.Body.String())
	assert.NotContains(t, response.Body.String(), "private credential")
	server.SetError("")
	require.NoError(t, model.DB.Callback().Query().Remove(callback))
	var after model.User
	require.NoError(t, model.DB.Unscoped().First(&after, target.Id).Error)
	assert.Equal(t, before, after)
	var token model.Token
	require.NoError(t, model.DB.First(&token, apiToken.Id).Error)
	assert.Equal(t, common.TokenStatusEnabled, token.Status)
	_, err = model.GetUserAccessToken(target.Id, grant.Id)
	assert.NoError(t, err)
	var session model.UserSession
	require.NoError(t, model.DB.First(&session, "sid = ?", bundle.Session.SID).Error)
	assert.Equal(t, model.UserSessionStatusActive, session.Status)
	var success int64
	require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ? AND success = ?", "user.restore", true).Count(&success).Error)
	assert.Zero(t, success)
}

func TestSecurityAccountDeletionRequiresScopedProof(t *testing.T) {
	for _, scenario := range []string{"missing", "wrong scope", "expired", "consumed", "other session", "other account", "password disabled", "factor added"} {
		t.Run(scenario, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			originalIdentity := identity
			operation := service.VerificationOperation{Scope: service.VerificationScopeAccountDelete}
			proof := ""
			if scenario != "missing" {
				proof = issueSecurityEnrollmentProof(t, identity, operation, service.VerificationMethodPassword)
			}
			if scenario == "wrong scope" {
				proof = issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopePasswordChange}, service.VerificationMethodPassword)
			}
			switch scenario {
			case "expired":
				require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Update("expires_at", time.Now().Add(-time.Minute)).Error)
			case "consumed":
				_, err := service.ConsumeOperationProof(proof, identity, operation)
				require.NoError(t, err)
			case "other session", "other account":
				userID := user.Id
				if scenario == "other account" {
					other := &model.User{Username: "other", AffCode: "other", Group: "default", Password: user.Password, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AuthVersion: 1}
					require.NoError(t, model.DB.Create(other).Error)
					userID = other.Id
				}
				bundle, err := service.CreateLoginSession(userID, "password", "127.0.0.1", scenario)
				require.NoError(t, err)
				identity, err = service.ParseAccessToken(bundle.AccessToken)
				require.NoError(t, err)
			case "password disabled":
				previous := common.PasswordLoginEnabled
				common.PasswordLoginEnabled = false
				t.Cleanup(func() { common.PasswordLoginEnabled = previous })
			case "factor added":
				require.NoError(t, model.DB.Create(&model.TwoFA{UserId: user.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
			}
			response := securityEnrollmentRequest("DELETE", "/api/user/self", "", proof, identity, DeleteSelf)
			assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
			stored, err := model.GetUserById(user.Id, false)
			require.NoError(t, err)
			assert.Equal(t, identity.UserAuthVersion, stored.AuthVersion)
			_, _, err = service.ValidateLoginSession(originalIdentity)
			assert.NoError(t, err)
			var audit model.AuditLog
			require.NoError(t, model.LOG_DB.Where("action = ?", "user.account_delete").Last(&audit).Error)
			assert.False(t, audit.Success)
			auditJSON, err := common.Marshal(audit)
			require.NoError(t, err)
			if proof != "" {
				assert.NotContains(t, string(auditJSON), proof)
			}
		})
	}
}

func TestSecurityAccountDeletionAcceptsEitherFactorAndRevokesSessions(t *testing.T) {
	for _, method := range []string{"password", "oauth", "2fa", "passkey"} {
		t.Run(method, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			if method == "oauth" {
				require.NoError(t, model.DB.Model(user).Updates(map[string]any{"password": "", "github_id": "linked-user"}).Error)
				oauth.Register("account-delete-oauth", &enrollmentOAuthProvider{externalID: "linked-user"})
				t.Cleanup(func() { oauth.Unregister("account-delete-oauth") })
			}
			if method == "2fa" || method == "passkey" {
				newSecurityLoginPasskey(t, user.Id)
				factor := &model.TwoFA{UserId: user.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}
				if method == "passkey" {
					locked := time.Now().Add(time.Minute)
					factor.LockedUntil = &locked
				} else {
					system_setting.GetPasskeySettings().Enabled = false
				}
				require.NoError(t, model.DB.Create(factor).Error)
			}
			requirements, err := service.GetVerificationRequirements(identity, service.VerificationScopeAccountDelete)
			require.NoError(t, err)
			_, err = service.RequireVerificationMethod(identity, service.VerificationScopeAccountDelete, method)
			require.NoError(t, err)
			if method == "2fa" || method == "passkey" {
				assert.Len(t, requirements.Methods, 2)
				_, err = service.RequireVerificationMethod(identity, service.VerificationScopeAccountDelete, "password")
				assert.ErrorIs(t, err, service.ErrProofMethod)
			}
			proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopeAccountDelete}, method)
			if method == "password" || method == "2fa" {
				input := service.VerificationInput{Scope: service.VerificationScopeAccountDelete, Method: method, Password: "enrollment-password"}
				if method == "2fa" {
					input.Code, err = totp.GenerateCode("JBSWY3DPEHPK3PXP", time.Now())
					require.NoError(t, err)
				}
				verified, err := service.VerifySecurityInput(identity, input)
				require.NoError(t, err)
				proof = verified.ProofToken
			}
			otherSession, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "second-session")
			require.NoError(t, err)
			require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("access_token", "account-delete-access-token").Error)
			response := securityEnrollmentRequest("DELETE", "/api/user/self", "", proof, identity, DeleteSelf)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			assert.Contains(t, response.Header().Get("Set-Cookie"), "Max-Age=0")
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
			var deleted model.User
			require.NoError(t, model.DB.Unscoped().First(&deleted, user.Id).Error)
			assert.True(t, deleted.DeletedAt.Valid)
			assert.Equal(t, user.AuthVersion+1, deleted.AuthVersion)
			_, _, err = service.ValidateLoginSession(identity)
			assert.Error(t, err)
			otherIdentity, err := service.ParseAccessToken(otherSession.AccessToken)
			require.NoError(t, err)
			_, _, err = service.ValidateLoginSession(otherIdentity)
			assert.Error(t, err)
			_, _, err = service.RefreshLoginSession(otherSession.RefreshToken, otherIdentity.SessionID, "127.0.0.1", "second-session")
			assert.Error(t, err)
			count, err := model.CountActiveUserSessions(user.Id, time.Now().Unix())
			require.NoError(t, err)
			assert.Zero(t, count)
			tokenUser, err := model.ValidateAccessToken("account-delete-access-token")
			require.NoError(t, err)
			assert.Nil(t, tokenUser)
			var audit model.AuditLog
			require.NoError(t, model.LOG_DB.Where("action = ?", "user.account_delete").Last(&audit).Error)
			assert.True(t, audit.Success)
		})
	}
}

func TestSecurityAccountDeletionRechecksTransactionAndConsumesFailedProof(t *testing.T) {
	for _, scenario := range []string{"revoked session", "auth version", "root", "write failure"} {
		t.Run(scenario, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			operation := service.VerificationOperation{Scope: service.VerificationScopeAccountDelete}
			proof := issueSecurityEnrollmentProof(t, identity, operation, "password")
			if scenario != "write failure" {
				_, err := service.ConsumeOperationProof(proof, identity, operation)
				require.NoError(t, err)
			}
			switch scenario {
			case "revoked session":
				_, err := model.RevokeAllUserSessions(user.Id, "test")
				require.NoError(t, err)
			case "auth version":
				require.NoError(t, model.DB.Model(user).Update("auth_version", user.AuthVersion+1).Error)
			case "root":
				require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
				_, err := service.GetVerificationRequirements(identity, service.VerificationScopeAccountDelete)
				assert.ErrorIs(t, err, service.ErrVerificationForbidden)
			case "write failure":
				require.NoError(t, model.DB.Callback().Delete().Before("gorm:delete").Register("account-delete-failure", func(tx *gorm.DB) {
					if tx.Statement.Table == "users" {
						_ = tx.AddError(errors.New("injected deletion failure"))
					}
				}))
				response := securityEnrollmentRequest("DELETE", "/api/user/self", "", proof, identity, DeleteSelf)
				assert.Contains(t, response.Body.String(), `"success":false`)
				require.NoError(t, model.DB.Callback().Delete().Remove("account-delete-failure"))
				response = securityEnrollmentRequest("DELETE", "/api/user/self", "", proof, identity, DeleteSelf)
				assert.Contains(t, response.Body.String(), "SECURITY_PROOF_CONSUMED")
			}
			if scenario != "write failure" {
				_, err := model.DeleteUserForSession(identity)
				assert.Error(t, err)
			}
			_, err := model.GetUserById(user.Id, false)
			require.NoError(t, err)
			if scenario == "write failure" {
				_, _, err = service.ValidateLoginSession(identity)
				assert.NoError(t, err, "failed deletion must roll back the account version and preserve sessions")
			}
		})
	}
}

func TestSecurityAccountDeletionConcurrentRequestsHaveOneWinner(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopeAccountDelete}, "password")
	start := make(chan struct{})
	responses := make(chan string, 2)
	for range 2 {
		go func() {
			<-start
			response := securityEnrollmentRequest("DELETE", "/api/user/self", "", proof, identity, DeleteSelf)
			responses <- response.Body.String()
		}()
	}
	close(start)
	succeeded := 0
	for range 2 {
		var response securityEnrollmentResponse
		require.NoError(t, common.UnmarshalJsonStr(<-responses, &response))
		if response.Success {
			succeeded++
		}
	}
	assert.Equal(t, 1, succeeded)
	var deleted model.User
	require.NoError(t, model.DB.Unscoped().First(&deleted, user.Id).Error)
	assert.True(t, deleted.DeletedAt.Valid)
	assert.Equal(t, identity.UserAuthVersion+1, deleted.AuthVersion)
	_, _, err := service.ValidateLoginSession(identity)
	assert.Error(t, err)
	count, err := model.CountActiveUserSessions(user.Id, time.Now().Unix())
	require.NoError(t, err)
	assert.Zero(t, count)
}

// R54 exercises deletion and retained storage against both log database
// topologies. The direct ORM recovery here remains a storage-only assertion;
// TestAdminUserRestore covers the separately authorized HTTP restore action.
func TestSecurityEnrollmentAccountDeletionRetainsHistoryAndRevokesWarmCredentials(t *testing.T) {
	for _, sharedLogDB := range []bool{false, true} {
		name := "independent log database"
		if sharedLogDB {
			name = "shared log database"
		}
		t.Run(name, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			if sharedLogDB {
				model.LOG_DB = model.DB
			}
			require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.TopUp{}, &model.SubscriptionOrder{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}))
			require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}, &model.AuditLog{}))
			server := miniredis.RunT(t)
			previousRedis, previousEnabled := common.RDB, common.RedisEnabled
			client := redis.NewClient(&redis.Options{Addr: server.Addr()})
			common.RDB, common.RedisEnabled = client, true
			t.Cleanup(func() {
				require.NoError(t, client.Close())
				common.RDB, common.RedisEnabled = previousRedis, previousEnabled
			})

			legacy := "r54-legacy-credential"
			require.NoError(t, model.DB.Model(user).Updates(map[string]any{
				"quota": 1200, "used_quota": 300, "request_count": 7, "access_token": legacy,
			}).Error)
			apiKey := "r54AccountDeletionApiKey"
			apiToken := model.Token{UserId: user.Id, Key: apiKey, Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 900, UsedQuota: 300}
			require.NoError(t, apiToken.Insert())
			pat, grant := createScopedAccessToken(t, user.Id, 0, "profile:read")
			browser, _, err := service.IssueAccessToken(identity)
			require.NoError(t, err)
			secondSession, err := service.CreateLoginSession(user.Id, "password", "192.0.2.8", "r54-second-browser")
			require.NoError(t, err)

			history := []struct {
				database      *gorm.DB
				before, after any
			}{
				{model.LOG_DB, &model.Log{UserId: user.Id, CreatedAt: 100, Type: model.LogTypeConsume, Content: "historical usage", Quota: 25, PromptTokens: 10, CompletionTokens: 5, Other: `{"billing":"retained"}`}, &model.Log{}},
				{model.LOG_DB, &model.AuditLog{EventId: "r54-prior-audit", UserId: user.Id, Username: user.Username, CreatedAt: 101, Category: model.AuditCategorySecurity, Action: "user.profile_update", Status: http.StatusOK, Success: true, Other: model.AuditOther{}}, &model.AuditLog{}},
				{model.DB, &model.TopUp{UserId: user.Id, Amount: 500, Money: 1.25, TradeNo: "r54-topup", PaymentMethod: model.PaymentMethodBalance, CreateTime: 102, CompleteTime: 103, Status: common.TopUpStatusSuccess}, &model.TopUp{}},
				{model.DB, &model.SubscriptionOrder{UserId: user.Id, PlanId: 1, Money: 1.25, TradeNo: "r54-subscription-order", PaymentMethod: model.PaymentMethodBalance, Status: common.TopUpStatusSuccess, ProviderPayload: `{"quota":500}`, CreateTime: 104, CompleteTime: 105}, &model.SubscriptionOrder{}},
				{model.DB, &model.UserSubscription{UserId: user.Id, PlanId: 1, AmountTotal: 500, AmountUsed: 125, StartTime: 106, EndTime: 1000000, Status: "active", Source: "order", AllowWalletOverflow: true}, &model.UserSubscription{}},
				{model.DB, &model.SubscriptionPreConsumeRecord{UserId: user.Id, UserSubscriptionId: 1, RequestId: "r54-preconsume", PreConsumed: 125, Status: "consumed"}, &model.SubscriptionPreConsumeRecord{}},
			}
			for _, row := range history {
				require.NoError(t, row.database.Create(row.before).Error)
				// Read back database normalization before comparing the full row.
				require.NoError(t, row.database.First(row.before).Error)
			}

			router := newAccessTokenTestRouter()
			router.DELETE("/api/user/self", middleware.UserAuth(), DeleteSelf)
			router.GET("/v1/models", middleware.TokenAuth(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
			router.GET("/api/usage/token", middleware.TokenAuthReadOnly(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
			router.POST("/api/user/auth/refresh", RefreshAuth)
			credentials := []struct {
				name, path, token string
				status            int
			}{
				{"current browser", "/api/user/self", browser, http.StatusOK},
				{"second browser", "/api/user/self", secondSession.AccessToken, http.StatusOK},
				{"PAT", "/api/user/self", pat, http.StatusOK},
				{"legacy management token", "/api/user/self", legacy, http.StatusOK},
				{"API relay token", "/v1/models", apiKey, http.StatusNoContent},
				{"API read-only token", "/api/usage/token", apiKey, http.StatusNoContent},
			}
			// Successful requests prove every credential worked and warm the real
			// user, token and session caches immediately before deletion.
			for _, credential := range credentials {
				response := accessTokenRequest(router, http.MethodGet, credential.path, credential.token, "", "")
				require.Equal(t, credential.status, response.Code, "%s: %s", credential.name, response.Body.String())
			}
			// Prove these were cache hits, rather than merely successful requests
			// that silently fell back to SQL after a failed Redis publication.
			const warmCacheCheck = "test:r54-warm-auth-cache"
			require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register(warmCacheCheck, func(tx *gorm.DB) {
				if tx.Statement.Table == "users" || tx.Statement.Table == "tokens" || tx.Statement.Table == "user_sessions" {
					tx.AddError(errors.New("R54 authentication cache unexpectedly missed"))
				}
			}))
			for _, path := range []string{"/v1/models", "/api/usage/token"} {
				response := accessTokenRequest(router, http.MethodGet, path, apiKey, "", "")
				assert.Equal(t, http.StatusNoContent, response.Code, response.Body.String())
			}
			for _, token := range []string{browser, secondSession.AccessToken, pat} {
				response := accessTokenRequest(router, http.MethodGet, "/api/user/self", token, "", "")
				assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
			}
			require.NoError(t, model.DB.Callback().Query().Remove(warmCacheCheck))
			var original model.User
			require.NoError(t, model.DB.First(&original, user.Id).Error)
			proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopeAccountDelete}, "password")
			response := accessTokenRequest(router, http.MethodDelete, "/api/user/self", browser, proof, "")
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			assert.Contains(t, response.Header().Get("Set-Cookie"), "Max-Age=0")

			var deleted model.User
			require.NoError(t, model.DB.Unscoped().First(&deleted, user.Id).Error)
			require.True(t, deleted.DeletedAt.Valid)
			assert.Equal(t, original.AuthVersion+1, deleted.AuthVersion)
			expected := original
			expected.DeletedAt, expected.AuthVersion = deleted.DeletedAt, deleted.AuthVersion
			assert.Equal(t, expected, deleted, "soft deletion preserves every non-revocation user field")
			_, err = model.GetUserById(user.Id, true)
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			for _, row := range history {
				require.NoError(t, row.database.Where("user_id = ?", user.Id).First(row.after).Error)
				assert.Equal(t, row.before, row.after, "historical %T row must be unchanged", row.before)
			}
			var retainedToken model.Token
			require.NoError(t, model.DB.First(&retainedToken, apiToken.Id).Error)
			assert.Equal(t, apiToken.Key, retainedToken.Key)
			assert.Equal(t, apiToken.RemainQuota, retainedToken.RemainQuota)
			assert.Equal(t, apiToken.UsedQuota, retainedToken.UsedQuota)
			_, err = model.GetUserAccessToken(user.Id, grant.Id)
			assert.ErrorIs(t, err, model.ErrAccessTokenNotFound)

			for _, credential := range credentials {
				t.Run(credential.name, func(t *testing.T) {
					response := accessTokenRequest(router, http.MethodGet, credential.path, credential.token, "", "")
					assert.GreaterOrEqual(t, response.Code, http.StatusBadRequest, response.Body.String())
				})
			}
			refreshRequest := httptest.NewRequest(http.MethodPost, "/api/user/auth/refresh", nil)
			refreshRequest.AddCookie(&http.Cookie{Name: service.RefreshCookieName, Value: secondSession.RefreshToken})
			refreshRequest.Header.Set("X-Auth-Session", secondSession.Session.SID)
			refreshResponse := httptest.NewRecorder()
			router.ServeHTTP(refreshResponse, refreshRequest)
			assert.Equal(t, http.StatusUnauthorized, refreshResponse.Code, refreshResponse.Body.String())
			var audit model.AuditLog
			require.NoError(t, model.LOG_DB.Where("action = ? AND user_id = ?", "user.account_delete", user.Id).Last(&audit).Error)
			assert.True(t, audit.Success)
			auditJSON, err := common.Marshal(audit)
			require.NoError(t, err)
			for _, secret := range []string{browser, secondSession.AccessToken, secondSession.RefreshToken, legacy, apiKey, pat, proof, original.Password} {
				assert.NotContains(t, string(auditJSON), secret)
			}

			// Verify only the storage fact: clearing DeletedAt through an
			// Unscoped write can reveal retained rows. This is not a root API.
			require.NoError(t, model.DB.Unscoped().Model(&model.User{}).Where("id = ?", user.Id).Update("deleted_at", nil).Error)
			var recovered model.User
			require.NoError(t, model.DB.First(&recovered, user.Id).Error)
			expected.DeletedAt = gorm.DeletedAt{}
			assert.Equal(t, expected, recovered)
			for _, row := range history {
				require.NoError(t, row.database.Where("user_id = ?", user.Id).First(row.after).Error)
				assert.Equal(t, row.before, row.after)
			}
			for _, token := range []string{browser, secondSession.AccessToken, pat} {
				response := accessTokenRequest(router, http.MethodGet, "/api/user/self", token, "", "")
				assert.Equal(t, http.StatusUnauthorized, response.Code, response.Body.String())
			}
			freshSession, err := service.CreateLoginSession(user.Id, "password", "192.0.2.8", "recovered-account")
			require.NoError(t, err)
			response = accessTokenRequest(router, http.MethodGet, "/api/user/self", freshSession.AccessToken, "", "")
			assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
		})
	}
}

type securityMailbox struct {
	mutex sync.Mutex
	mail  map[string][]string
}

// Use a real local SMTP boundary so delivery, failure and code handling are
// exercised without exporting test-only mail hooks from production packages.
func newSecurityMailbox(t *testing.T) *securityMailbox {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	mailbox := &securityMailbox{mail: map[string][]string{}}
	previousServer, previousPort := common.SMTPServer, common.SMTPPort
	previousAccount, previousFrom, previousToken := common.SMTPAccount, common.SMTPFrom, common.SMTPToken
	previousSSL, previousTLS := common.SMTPSSLEnabled, common.SMTPStartTLSEnabled
	common.SMTPServer, common.SMTPPort = "127.0.0.1", listener.Addr().(*net.TCPAddr).Port
	common.SMTPAccount, common.SMTPFrom, common.SMTPToken = "", "sender@example.com", ""
	common.SMTPSSLEnabled, common.SMTPStartTLSEnabled = false, false
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			mailbox.receive(connection)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
		common.SMTPServer, common.SMTPPort = previousServer, previousPort
		common.SMTPAccount, common.SMTPFrom, common.SMTPToken = previousAccount, previousFrom, previousToken
		common.SMTPSSLEnabled, common.SMTPStartTLSEnabled = previousSSL, previousTLS
	})
	return mailbox
}

func (mailbox *securityMailbox) receive(connection net.Conn) {
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
	client := textproto.NewConn(connection)
	if client.PrintfLine("220 localhost ESMTP") != nil {
		return
	}
	receiver := ""
	for {
		line, err := client.ReadLine()
		if err != nil {
			return
		}
		switch {
		case strings.HasPrefix(line, "RCPT TO:"):
			receiver = strings.TrimSuffix(strings.TrimPrefix(line, "RCPT TO:<"), ">")
		case line == "DATA":
			if client.PrintfLine("354 Send message") != nil {
				return
			}
			message, err := io.ReadAll(client.DotReader())
			if err != nil {
				return
			}
			mailbox.mutex.Lock()
			mailbox.mail[receiver] = append(mailbox.mail[receiver], string(message))
			mailbox.mutex.Unlock()
		case line == "QUIT":
			_ = client.PrintfLine("221 Goodbye")
			return
		}
		if client.PrintfLine("250 OK") != nil {
			return
		}
	}
}

func (mailbox *securityMailbox) code(t *testing.T, receiver string) string {
	t.Helper()
	mailbox.mutex.Lock()
	defer mailbox.mutex.Unlock()
	for index := len(mailbox.mail[receiver]) - 1; index >= 0; index-- {
		match := regexp.MustCompile(`<strong>([0-9]{6})</strong>`).FindStringSubmatch(mailbox.mail[receiver][index])
		if len(match) == 2 {
			return match[1]
		}
	}
	t.Fatalf("no verification email delivered to %s", receiver)
	return ""
}

func startSecurityEmailBinding(t *testing.T, identity service.AuthIdentity, email, method string) service.EmailBindingData {
	t.Helper()
	context, err := common.Marshal(service.AccountBindingContext{Provider: "email", Email: email})
	require.NoError(t, err)
	proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopeAccountBind, Context: context}, method)
	request, err := common.Marshal(map[string]string{"email": email})
	require.NoError(t, err)
	response := securityEnrollmentRequest("POST", "/api/oauth/email/bind/start", string(request), proof, identity, EmailBindStart)
	var body securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
	require.True(t, body.Success, response.Body.String())
	var flow service.EmailBindingData
	require.NoError(t, common.Unmarshal(body.Data, &flow))
	require.NotEmpty(t, flow.FlowToken)
	return flow
}

func TestSecurityAccountRequiresProofBeforeMutation(t *testing.T) {
	for _, test := range []struct {
		name, path, body string
		handler          gin.HandlerFunc
	}{
		{"password", "/api/user/self", `{"password":"account-password!42","original_password":"enrollment-password"}`, UpdateSelf},
		{"oauth binding", "/api/oauth/state", `{"provider":"security-account-test","intent":"bind"}`, GenerateOAuthCode},
	} {
		t.Run(test.name, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			oauth.Register("security-account-test", &authFlowTestOAuthProvider{})
			t.Cleanup(func() { oauth.Unregister("security-account-test") })
			response := securityEnrollmentRequest(http.MethodPost, test.path, test.body, "", identity, test.handler)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, http.StatusForbidden, response.Code)
			assert.Equal(t, "SECURITY_PROOF_REQUIRED", result.Code)
			stored, err := model.GetUserById(user.Id, true)
			require.NoError(t, err)
			assert.True(t, common.ValidatePasswordAndHash("enrollment-password", stored.Password))
			var flows int64
			require.NoError(t, model.DB.Model(&model.AuthFlow{}).Count(&flows).Error)
			assert.Zero(t, flows)
		})
	}
}

func TestSecurityAccountPasswordRequiresCurrentPassword(t *testing.T) {
	for _, test := range []struct {
		name, original string
		success        bool
	}{
		{"missing", "", false},
		{"wrong", "wrong-password", false},
		{"correct", "enrollment-password", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopePasswordChange}, service.VerificationMethodPassword)
			request, err := common.Marshal(map[string]string{"password": "password123", "original_password": test.original})
			require.NoError(t, err)
			response := securityEnrollmentRequest(http.MethodPut, "/api/user/self", string(request), proof, identity, UpdateSelf)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, test.success, result.Success, response.Body.String())
			stored, err := model.GetUserById(user.Id, true)
			require.NoError(t, err)
			if test.success {
				assert.True(t, common.ValidatePasswordAndHash("password123", stored.Password))
				assert.True(t, strings.HasPrefix(stored.Password, "$argon2id$"))
			} else {
				assert.Equal(t, "CURRENT_PASSWORD_INVALID", result.Code)
				assert.Equal(t, user.Password, stored.Password)
				repeated := securityEnrollmentRequest(http.MethodPut, "/api/user/self", string(request), proof, identity, UpdateSelf)
				require.NoError(t, common.Unmarshal(repeated.Body.Bytes(), &result))
				assert.Equal(t, "SECURITY_PROOF_CONSUMED", result.Code)
			}
		})
	}
}

func TestSecurityAccountProfileReadsPasswordStatusInOneQuery(t *testing.T) {
	for _, hasPassword := range []bool{true, false} {
		name := "password set"
		if !hasPassword {
			name = "password unset"
		}
		t.Run(name, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			updates := map[string]any{"access_token": "private-profile-token", "remark": "private-profile-remark"}
			if !hasPassword {
				updates["password"] = ""
			}
			require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Updates(updates).Error)
			queries := 0
			require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("profile_query_count", func(tx *gorm.DB) {
				queries++
			}))
			profile, err := model.GetSelfUserById(user.Id)
			require.NoError(t, err)
			assert.Equal(t, 1, queries)
			assert.Equal(t, hasPassword, profile.HasPassword)
			assert.Empty(t, profile.Password)
			assert.Nil(t, profile.AccessToken)
			assert.Empty(t, profile.Remark)
			assert.Equal(t, user.AuthVersion, profile.AuthVersion)
			assert.Equal(t, user.Group, profile.Group)
			require.NoError(t, model.DB.Callback().Query().Remove("profile_query_count"))

			response := securityEnrollmentRequest(http.MethodGet, "/api/user/self", "", "", identity, GetSelf)
			var result struct {
				Success bool           `json:"success"`
				Data    map[string]any `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			assert.Equal(t, hasPassword, result.Data["has_password"])
			assert.NotContains(t, result.Data, "password")
			assert.NotContains(t, result.Data, "access_token")
			assert.NotContains(t, result.Data, "remark")

			bundle, err := service.CreateLoginSession(user.Id, "profile-test", "127.0.0.1", "profile-test")
			require.NoError(t, err)
			_, refreshed, err := service.RefreshLoginSession(bundle.RefreshToken, "", "127.0.0.1", "profile-test")
			require.NoError(t, err)
			assert.Equal(t, hasPassword, refreshed.HasPassword)
			assert.Empty(t, refreshed.Password)
			assert.Nil(t, refreshed.AccessToken)
		})
	}
}

func TestSecurityAccountProfileUpdateDoesNotRequireProof(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	response := securityEnrollmentRequest(http.MethodPut, "/api/user/self", `{"display_name":"Updated"}`, "", identity, UpdateSelf)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	stored, err := model.GetUserById(user.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "Updated", stored.DisplayName)
	assert.Equal(t, user.Password, stored.Password)
}

func TestSecurityAccountLongUnicodePasswordAndSessionRotation(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	other, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "other-device")
	require.NoError(t, err)
	otherIdentity, err := service.ParseAccessToken(other.AccessToken)
	require.NoError(t, err)
	password := strings.Repeat("安全🔒 ", 24)
	proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopePasswordChange}, service.VerificationMethodPassword)
	body, err := common.Marshal(map[string]string{"password": password, "original_password": "enrollment-password"})
	require.NoError(t, err)
	response := securityEnrollmentRequest(http.MethodPut, "/api/user/self", string(body), proof, identity, UpdateSelf)
	var result struct {
		Success bool `json:"success"`
		Data    struct {
			AccessToken string `json:"access_token"`
			HasPassword bool   `json:"has_password"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	assert.True(t, result.Data.HasPassword)
	currentIdentity, err := service.ParseAccessToken(result.Data.AccessToken)
	require.NoError(t, err)
	_, _, err = service.ValidateLoginSession(currentIdentity)
	require.NoError(t, err)
	_, _, err = service.ValidateLoginSession(otherIdentity)
	require.Error(t, err)
	login := model.User{Username: user.Username, Password: password}
	require.NoError(t, login.ValidateAndFill())
	assert.False(t, common.ValidatePasswordAndHash(strings.TrimSpace(password), login.Password))
	assert.False(t, common.ValidatePasswordAndHash("enrollment-password", login.Password))
}

func TestSecurityAccountPasswordPolicyAndHashCompatibility(t *testing.T) {
	t.Setenv("ACCOUNT_PASSWORD_HASH_ALGORITHM", "argon2id")
	for _, test := range []struct {
		name, password string
		valid          bool
	}{
		{"common password accepted", "password123", true},
		{"short", "seven77", false},
		{"too long", strings.Repeat("界", 129), false},
		{"long Unicode", strings.Repeat("界🔒 ", 40), true},
		{"whitespace preserved", "    phrase with whitespace    ", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			hash, err := common.HashAccountPassword(test.password)
			if !test.valid {
				require.Error(t, err)
				assert.Empty(t, hash)
				return
			}
			require.NoError(t, err)
			assert.True(t, common.ValidatePasswordAndHash(test.password, hash))
			assert.False(t, common.ValidatePasswordAndHash(test.password+"x", hash))
		})
	}
	legacy, err := common.Password2Hash("123456")
	require.NoError(t, err)
	assert.True(t, common.ValidatePasswordAndHash("123456", legacy), "login preserves historical passwords without applying new policy")
	for _, invalid := range []string{"$argon2id$", "$argon2id$v=19$m=4294967295,t=2,p=1$bad$bad", "$argon2id$v=19$m=19456,t=2,p=1$bad$bad"} {
		assert.False(t, common.ValidatePasswordAndHash("example-password", invalid))
	}
}

func TestSecurityAccountEncryptedLongPasswordLogin(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	password := strings.Repeat("🔒", 128)
	hash, err := common.HashAccountPassword(password)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(user).Update("password", hash).Error)
	keyID, publicPEM := common.PasswordEncryptionPublicKey()
	if keyID == "" {
		privatePEM, err := common.GeneratePasswordEncryptionPrivateKey()
		require.NoError(t, err)
		require.NoError(t, common.LoadPasswordEncryptionPrivateKey(privatePEM))
		keyID, publicPEM = common.PasswordEncryptionPublicKey()
	}
	block, _ := pem.Decode([]byte(publicPEM))
	require.NotNil(t, block)
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	require.NoError(t, err)
	publicKey, ok := parsed.(*rsa.PublicKey)
	require.True(t, ok)
	key, nonce := make([]byte, 32), make([]byte, 12)
	_, err = rand.Read(key)
	require.NoError(t, err)
	_, err = rand.Read(nonce)
	require.NoError(t, err)
	wrappedKey, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, publicKey, key, []byte("password-v2"))
	require.NoError(t, err)
	aesBlock, err := aes.NewCipher(key)
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(aesBlock)
	require.NoError(t, err)
	ciphertext := gcm.Seal(nil, nonce, []byte(password), []byte("password-v2:"+keyID))
	parts := []string{"v2", base64.StdEncoding.EncodeToString(wrappedKey), base64.StdEncoding.EncodeToString(nonce), base64.StdEncoding.EncodeToString(ciphertext)}
	encrypted := strings.Join(parts, ".")
	common.PasswordLoginEncryptionEnabled = true
	request, err := common.Marshal(LoginRequest{Username: user.Username, PasswordEncrypted: encrypted, EncryptionKeyID: keyID})
	require.NoError(t, err)
	response := securityEnrollmentRequest("POST", "/api/user/login", string(request), "", identity, Login)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	assert.Contains(t, string(result.Data), `"has_password":true`)
	proof, err := service.VerifySecurityInput(identity, service.VerificationInput{Method: "password", Scope: service.VerificationScopePasswordChange, PasswordEncrypted: encrypted, EncryptionKeyID: keyID})
	require.NoError(t, err)
	assert.NotEmpty(t, proof.ProofToken)
	ciphertext[len(ciphertext)-1] ^= 1
	parts[3] = base64.StdEncoding.EncodeToString(ciphertext)
	for _, invalid := range []string{strings.Join(parts, "."), "v2.bad.bad.bad", "v2." + strings.Repeat("a", 4096)} {
		_, err := common.DecryptPassword(invalid, keyID)
		assert.ErrorIs(t, err, common.ErrPasswordEncryptionInvalid)
	}
	_, err = common.DecryptPassword(encrypted, "wrong-key-id")
	assert.ErrorIs(t, err, common.ErrPasswordEncryptionInvalid)
}

func TestSecurityAccountEmailConfirmationAndAudit(t *testing.T) {
	for _, scenario := range []string{"first email", "replace without mfa", "replace with mfa"} {
		t.Run(scenario, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			mailbox := newSecurityMailbox(t)
			method, previous := service.VerificationMethodPassword, ""
			if scenario != "first email" {
				previous = "previous@example.com"
				require.NoError(t, model.DB.Model(user).Update("email", previous).Error)
			}
			if scenario == "replace with mfa" {
				require.NoError(t, model.DB.Create(&model.TwoFA{UserId: user.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
				method = service.VerificationMethodTwoFA
			}
			flow := startSecurityEmailBinding(t, identity, "New@Example.com", method)
			assert.Equal(t, "new@example.com", flow.Email)
			assert.Equal(t, scenario == "replace without mfa", flow.OldEmailRequired)
			newCode, oldCode := mailbox.code(t, flow.Email), ""
			_, state, err := model.GetEmailBinding(identity, flow.FlowToken)
			require.NoError(t, err)
			assert.NotEqual(t, newCode, state.NewCodeHash)
			assert.True(t, common.ValidatePasswordAndHash(newCode, state.NewCodeHash))
			if flow.OldEmailRequired {
				oldCode = mailbox.code(t, previous)
				_, err := service.FinishEmailBinding(identity, flow.FlowToken, newCode, "")
				assert.ErrorIs(t, err, model.ErrEmailBindingCodeInvalid)
				stored, err := model.GetUserById(user.Id, false)
				require.NoError(t, err)
				assert.Equal(t, previous, stored.Email)
			}
			request, err := common.Marshal(map[string]string{"flow_token": flow.FlowToken, "new_code": newCode, "old_code": oldCode})
			require.NoError(t, err)
			response := securityEnrollmentRequest("POST", "/api/oauth/email/bind", string(request), "", identity, EmailBind)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			stored, err := model.GetUserById(user.Id, false)
			require.NoError(t, err)
			assert.Equal(t, flow.Email, stored.Email)
			_, err = service.FinishEmailBinding(identity, flow.FlowToken, newCode, oldCode)
			assert.ErrorIs(t, err, model.ErrAuthFlowConsumed)
			legacy := securityEnrollmentRequest("POST", "/api/oauth/email/bind", `{"email":"other@example.com","code":"123456"}`, "", identity, EmailBind)
			assert.Contains(t, legacy.Body.String(), `"success":false`)
			var audits []model.AuditLog
			require.NoError(t, model.LOG_DB.Where("event_id <> ?", model.AuditChainCheckpointEventId).Find(&audits).Error)
			require.NotEmpty(t, audits)
			assert.False(t, audits[len(audits)-1].Success, "a rejected legacy request must be recorded as failed")
			encoded, err := common.Marshal(audits)
			require.NoError(t, err)
			assert.Contains(t, string(encoded), "user.binding_bind")
			assert.NotContains(t, string(encoded), flow.FlowToken)
			// Audit event and request IDs are long runs of time digits that can
			// contain the six-digit code by chance; only the whole code is a leak.
			assert.NotRegexp(t, `(^|\D)`+newCode+`(\D|$)`, string(encoded))
		})
	}
}

func TestSecurityAccountEmailResendAndAttemptLimit(t *testing.T) {
	_, identity := setupSecurityEnrollmentTest(t)
	mailbox := newSecurityMailbox(t)
	flow := startSecurityEmailBinding(t, identity, "new@example.com", service.VerificationMethodPassword)
	_, err := service.ResendAccountEmailBinding(identity, flow.FlowToken, "")
	assert.ErrorIs(t, err, model.ErrEmailBindingResendWait)
	_, err = service.FinishEmailBinding(identity, flow.FlowToken, "invalid", "")
	assert.ErrorIs(t, err, model.ErrEmailBindingCodeInvalid)
	stored, state, err := model.GetEmailBinding(identity, flow.FlowToken)
	require.NoError(t, err)
	oldHash := state.NewCodeHash
	state.ResendAt = time.Now().Add(-time.Second).Unix()
	payload, err := common.Marshal(state)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(stored).Update("payload", string(payload)).Error)
	replacement, err := service.ResendAccountEmailBinding(identity, flow.FlowToken, "")
	require.NoError(t, err)
	assert.Equal(t, flow.ExpiresAt, replacement.ExpiresAt)
	_, state, err = model.GetEmailBinding(identity, flow.FlowToken)
	require.NoError(t, err)
	assert.Equal(t, 1, state.FailedAttempts)
	assert.NotEqual(t, oldHash, state.NewCodeHash)
	assert.True(t, common.ValidatePasswordAndHash(mailbox.code(t, flow.Email), state.NewCodeHash))
	for attempt := 2; attempt <= model.EmailBindingMaxAttempts; attempt++ {
		_, err = service.FinishEmailBinding(identity, flow.FlowToken, "invalid", "")
		if attempt < model.EmailBindingMaxAttempts {
			assert.ErrorIs(t, err, model.ErrEmailBindingCodeInvalid)
		} else {
			assert.ErrorIs(t, err, model.ErrEmailBindingLocked)
		}
	}
	_, err = service.FinishEmailBinding(identity, flow.FlowToken, mailbox.code(t, flow.Email), "")
	assert.ErrorIs(t, err, model.ErrEmailBindingLocked)
}

// Email binding codes and account security notices are written in the account
// owner's saved language, else in the language the request states, and quote
// provider names HTML-escaped.
func TestSecurityAccountMailsFollowTheOwnersLanguage(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	mailbox := newSecurityMailbox(t)
	mails := func(receiver string) string {
		mailbox.mutex.Lock()
		defer mailbox.mutex.Unlock()
		return strings.Join(mailbox.mail[receiver], "\n")
	}
	saveLanguage := func(language string) {
		setting, err := common.Marshal(dto.UserSetting{Language: language})
		require.NoError(t, err)
		require.NoError(t, model.DB.Model(user).Update("setting", string(setting)).Error)
	}

	saveLanguage("zhCN")
	require.NoError(t, model.DB.Model(user).Update("email", "previous@example.com").Error)
	flow := startSecurityEmailBinding(t, identity, "new@example.com", service.VerificationMethodPassword)
	request, err := common.Marshal(map[string]string{"flow_token": flow.FlowToken, "new_code": mailbox.code(t, flow.Email), "old_code": mailbox.code(t, "previous@example.com")})
	require.NoError(t, err)
	response := securityEnrollmentRequest("POST", "/api/oauth/email/bind", string(request), "", identity, EmailBind)
	require.Contains(t, response.Body.String(), `"success":true`)
	assert.Contains(t, mails("new@example.com"), "请确认将此邮箱地址绑定到您的账户。")
	assert.Contains(t, mails("new@example.com"), "您的账户安全设置有变动：邮箱地址已确认。")
	assert.Contains(t, mails("previous@example.com"), "您的账户正在申请更换邮箱地址，请确认替换当前邮箱。")
	assert.Contains(t, mails("previous@example.com"), "您的账户安全设置有变动：邮箱地址已更换。")

	for _, tc := range []struct {
		name, saved, acceptLanguage, receiver, want string
	}{
		{"request language when none is saved", "", "zh-TW", "tw@example.com", "您的帳戶安全設定有變動：已綁定登入帳號 &lt;b&gt;Corp&lt;/b&gt;。"},
		{"saved language over the request", "en", "zh-CN", "en@example.com", "Your account security settings have changed: Login account linked: &lt;b&gt;Corp&lt;/b&gt;."},
		{"default language when neither states one", "", "", "default@example.com", "Your account security settings have changed: Login account linked: &lt;b&gt;Corp&lt;/b&gt;."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveLanguage(tc.saved)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/api/oauth/github", nil)
			if tc.acceptLanguage != "" {
				c.Request.Header.Set("Accept-Language", tc.acceptLanguage)
			}
			lang := service.AccountMailLanguage(c, user.Id)
			require.NoError(t, service.NotifyAccountSecurityChange(lang, tc.receiver, i18n.MsgSecurityEventLoginLinked, map[string]any{"Provider": "<b>Corp</b>"}))
			assert.Contains(t, mails(tc.receiver), tc.want)
		})
	}
}

func TestSecurityAccountEmailConcurrentClaimsHaveOneOwner(t *testing.T) {
	user, firstIdentity := setupSecurityEnrollmentTest(t)
	mailbox := newSecurityMailbox(t)
	other := &model.User{Username: "other-user", AffCode: "other-account", Group: "default", Password: user.Password, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AuthVersion: 1}
	require.NoError(t, model.DB.Create(other).Error)
	require.NoError(t, model.PublishUserAuthCache(other.Id))
	bundle, err := service.CreateLoginSession(other.Id, "password", "127.0.0.1", "other-user")
	require.NoError(t, err)
	secondIdentity, err := service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	start, results := make(chan struct{}), make(chan error, 2)
	for _, identity := range []service.AuthIdentity{firstIdentity, secondIdentity} {
		flow := startSecurityEmailBinding(t, identity, "shared@example.com", service.VerificationMethodPassword)
		code := mailbox.code(t, flow.Email)
		go func(identity service.AuthIdentity, token, code string) {
			<-start
			_, err := service.FinishEmailBinding(identity, token, code, "")
			results <- err
		}(identity, flow.FlowToken, code)
	}
	close(start)
	first, second := <-results, <-results
	assert.NotEqual(t, first == nil, second == nil, "only one account may claim the address: %v / %v", first, second)
	var owners int64
	require.NoError(t, model.DB.Model(&model.User{}).Where("email = ?", "shared@example.com").Count(&owners).Error)
	assert.EqualValues(t, 1, owners)
}

func TestSecurityAccountEmailRejectsChangedAuthorization(t *testing.T) {
	for _, scenario := range []string{"other session", "expired", "email changed", "mfa enabled", "notification failure"} {
		t.Run(scenario, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			mailbox := newSecurityMailbox(t)
			flow := startSecurityEmailBinding(t, identity, "new@example.com", service.VerificationMethodPassword)
			code := mailbox.code(t, flow.Email)
			stored, _, err := model.GetEmailBinding(identity, flow.FlowToken)
			require.NoError(t, err)
			switch scenario {
			case "other session":
				identity.SessionID = "different-session"
			case "expired":
				require.NoError(t, model.DB.Model(stored).Update("expires_at", time.Now().Add(-time.Second)).Error)
			case "email changed":
				require.NoError(t, model.DB.Model(user).Update("email", "changed@example.com").Error)
			case "mfa enabled":
				require.NoError(t, model.DB.Create(&model.TwoFA{UserId: user.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
			case "notification failure":
				common.SMTPServer = ""
			}
			request, err := common.Marshal(map[string]string{"flow_token": flow.FlowToken, "new_code": code})
			require.NoError(t, err)
			response := securityEnrollmentRequest("POST", "/api/oauth/email/bind", string(request), "", identity, EmailBind)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, scenario == "notification failure", result.Success, response.Body.String())
			if scenario == "notification failure" {
				assert.Contains(t, string(result.Data), `"notification_warning":true`)
			}
			current, err := model.GetUserById(user.Id, false)
			require.NoError(t, err)
			assert.Equal(t, scenario == "notification failure", current.Email == flow.Email)
		})
	}
}

func TestSecurityAccountOAuthBindingRejectsInvalidFlow(t *testing.T) {
	for _, scenario := range []string{"success and replay", "other session", "wrong provider", "expired", "old flow", "mfa enabled"} {
		t.Run(scenario, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			oauth.Register("account-oauth", &enrollmentOAuthProvider{externalID: "new-binding"})
			oauth.Register("other-oauth", &enrollmentOAuthProvider{externalID: "wrong-binding"})
			t.Cleanup(func() { oauth.Unregister("account-oauth"); oauth.Unregister("other-oauth") })
			operation := service.VerificationOperation{Scope: service.VerificationScopeAccountBind, Context: []byte(`{"provider":"account-oauth"}`)}
			proof := issueSecurityEnrollmentProof(t, identity, operation, service.VerificationMethodPassword)
			response := securityEnrollmentRequest("POST", "/api/oauth/state", `{"provider":"account-oauth","intent":"bind"}`, proof, identity, GenerateOAuthCode)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			var started struct {
				FlowToken string `json:"flow_token"`
			}
			require.NoError(t, common.Unmarshal(result.Data, &started))
			flow, err := model.GetAuthFlow(started.FlowToken, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeOAuth})
			require.NoError(t, err)
			provider := "account-oauth"
			switch scenario {
			case "other session":
				identity.SessionID = "different-session"
			case "wrong provider":
				provider = "other-oauth"
			case "expired":
				require.NoError(t, model.DB.Model(flow).Update("expires_at", time.Now().Add(-time.Second)).Error)
			case "old flow":
				require.NoError(t, model.DB.Model(flow).Update("payload", "{}").Error)
			case "mfa enabled":
				require.NoError(t, model.DB.Create(&model.TwoFA{UserId: user.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
			}
			handler := func(c *gin.Context) { c.Params = gin.Params{{Key: "provider", Value: provider}}; HandleOAuth(c) }
			path := "/api/oauth/" + provider + "?state=" + started.FlowToken + "&code=provider-code"
			response = securityEnrollmentRequest("GET", path, "", "", identity, handler)
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, scenario == "success and replay", result.Success, response.Body.String())
			current, err := model.GetUserById(user.Id, false)
			require.NoError(t, err)
			assert.Equal(t, scenario == "success and replay", current.GitHubId == "new-binding")
			if result.Success {
				replay := securityEnrollmentRequest("GET", path, "", "", identity, handler)
				assert.Contains(t, replay.Body.String(), `"success":false`)
			}
		})
	}
}

func TestSecurityAccountFirstPasswordRace(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.Model(user).Update("password", "").Error)
	require.NoError(t, model.DB.Create(&model.PasskeyCredential{UserID: user.Id, CredentialID: "existing-key", PublicKey: "public-key"}).Error)
	proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopePasswordSet}, service.VerificationMethodPasskey)
	request := `{"password":"initial-account-password!42"}`
	response := securityEnrollmentRequest("PUT", "/api/user/self", request, proof, identity, UpdateSelf)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	user, identity = setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.Model(user).Update("password", "").Error)
	start, results := make(chan struct{}), make(chan error, 2)
	for _, password := range []string{"first-password!42", "second-password!42"} {
		go func(password string) {
			<-start
			results <- model.ChangeUserPassword(identity, &model.User{Id: user.Id, Password: password}, true)
		}(password)
	}
	close(start)
	first, second := <-results, <-results
	assert.NotEqual(t, first == nil, second == nil, "only one concurrent first password may succeed: %v / %v", first, second)
	stored, err := model.GetUserById(user.Id, true)
	require.NoError(t, err)
	assert.True(t, common.ValidatePasswordAndHash("first-password!42", stored.Password) || common.ValidatePasswordAndHash("second-password!42", stored.Password))
}

func TestSecurityAccountUnbindPreservesUsableLoginMethod(t *testing.T) {
	for _, scenario := range []string{"password", "passkey", "email only", "twofa only", "disabled password", "disabled passkey"} {
		t.Run(scenario, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			previousPasswordEnabled := common.PasswordLoginEnabled
			t.Cleanup(func() { common.PasswordLoginEnabled = previousPasswordEnabled })
			common.PasswordLoginEnabled = scenario != "disabled password"
			require.NoError(t, model.DB.Create(&model.UserOAuthBinding{UserId: user.Id, ProviderId: 31, ProviderUserId: "linked-subject"}).Error)
			if scenario != "password" && scenario != "disabled password" {
				require.NoError(t, model.DB.Model(user).Updates(map[string]any{"password": "", "email": "verified@example.com"}).Error)
			}
			if scenario == "passkey" || scenario == "disabled passkey" {
				require.NoError(t, model.DB.Create(&model.PasskeyCredential{UserID: user.Id, CredentialID: "existing-key", PublicKey: "public-key"}).Error)
				system_setting.GetPasskeySettings().Enabled = scenario == "passkey"
			}
			if scenario == "twofa only" {
				require.NoError(t, model.DB.Create(&model.TwoFA{UserId: user.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
			}
			err := service.UnbindAccountOAuth(identity, 31)
			if scenario == "password" || scenario == "passkey" {
				require.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, model.ErrLastLoginMethod)
				var binding model.UserOAuthBinding
				require.NoError(t, model.DB.Where("user_id = ? AND provider_id = ?", user.Id, 31).First(&binding).Error)
			}
		})
	}
}
