package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setupAdminUserTest promotes the enrolled operator to root and creates a
// managed common user for the administrative endpoints to act on.
func setupAdminUserTest(t *testing.T) (*model.User, service.AuthIdentity, *model.User) {
	t.Helper()
	operator, identity := setupSecurityEnrollmentTest(t)
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	require.NoError(t, model.DB.AutoMigrate(&model.CasbinRule{}, &model.AuthzRole{}))
	require.NoError(t, authz.Init(model.DB))
	require.NoError(t, model.DB.Model(operator).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))
	password, err := common.Password2Hash("managed-password")
	require.NoError(t, err)
	target := &model.User{Username: "managed-user", Password: password, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "managed-aff", GitHubId: "managed-github"}
	require.NoError(t, model.DB.Create(target).Error)
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.UserSubscription{}))
	return operator, identity, target
}

// adminUserRequest drives an admin user-management handler with the operator
// context that AdminAuth would have populated for a dashboard session.
func adminUserRequest(method, path, body, proof string, identity service.AuthIdentity, role int, params gin.Params, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if proof != "" {
		c.Request.Header.Set("X-Security-Proof", proof)
	}
	c.Params = params
	c.Set("id", identity.UserID)
	c.Set("username", "enrollment-user")
	c.Set("role", role)
	c.Set("session_id", identity.SessionID)
	c.Set("auth_version", identity.UserAuthVersion)
	c.Set("session_version", identity.SessionVersion)
	handler(c)
	return response
}

func TestAdminUserRiskOperationsRequireProofBeforeMutation(t *testing.T) {
	for _, test := range []struct {
		name, method, path string
		body               func(target *model.User) string
		params             func(target *model.User) gin.Params
		handler            gin.HandlerFunc
		unchanged          func(t *testing.T, target *model.User)
	}{
		{
			name: "hard delete", method: http.MethodDelete, path: "/api/user/:id", handler: DeleteUser,
			params: func(target *model.User) gin.Params { return gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}} },
			unchanged: func(t *testing.T, target *model.User) {
				_, err := model.GetUserById(target.Id, false)
				assert.NoError(t, err)
			},
		},
		{
			name: "manage promote", method: http.MethodPost, path: "/api/user/manage", handler: ManageUser,
			body: func(target *model.User) string { return fmt.Sprintf(`{"id":%d,"action":"promote"}`, target.Id) },
			unchanged: func(t *testing.T, target *model.User) {
				stored, err := model.GetUserById(target.Id, false)
				require.NoError(t, err)
				assert.Equal(t, common.RoleCommonUser, stored.Role)
			},
		},
		{
			name: "manage demote", method: http.MethodPost, path: "/api/user/manage", handler: ManageUser,
			body: func(target *model.User) string {
				require.NoError(t, model.DB.Model(target).Update("role", common.RoleAdminUser).Error)
				return fmt.Sprintf(`{"id":%d,"action":"demote"}`, target.Id)
			},
			unchanged: func(t *testing.T, target *model.User) {
				stored, err := model.GetUserById(target.Id, false)
				require.NoError(t, err)
				assert.Equal(t, common.RoleAdminUser, stored.Role)
			},
		},
		{
			name: "manage delete", method: http.MethodPost, path: "/api/user/manage", handler: ManageUser,
			body: func(target *model.User) string { return fmt.Sprintf(`{"id":%d,"action":"delete"}`, target.Id) },
			unchanged: func(t *testing.T, target *model.User) {
				_, err := model.GetUserById(target.Id, false)
				assert.NoError(t, err)
			},
		},
		{
			name: "password reset", method: http.MethodPut, path: "/api/user/", handler: UpdateUser,
			body: func(target *model.User) string {
				return fmt.Sprintf(`{"id":%d,"username":"managed-user","display_name":"Managed","password":"replacement-pass"}`, target.Id)
			},
			unchanged: func(t *testing.T, target *model.User) {
				stored, err := model.GetUserById(target.Id, true)
				require.NoError(t, err)
				assert.True(t, common.ValidatePasswordAndHash("managed-password", stored.Password))
			},
		},
		{
			name: "admin permission matrix", method: http.MethodPut, path: "/api/user/", handler: UpdateUser,
			body: func(target *model.User) string {
				return fmt.Sprintf(`{"id":%d,"username":"managed-user","display_name":"Managed","admin_permissions":{}}`, target.Id)
			},
			unchanged: func(t *testing.T, target *model.User) {
				stored, err := model.GetUserById(target.Id, false)
				require.NoError(t, err)
				assert.Equal(t, "", stored.DisplayName)
			},
		},
		{
			name: "create administrator", method: http.MethodPost, path: "/api/user/", handler: CreateUser,
			body: func(*model.User) string { return `{"username":"new-admin","password":"admin-password-1","role":10}` },
			unchanged: func(t *testing.T, _ *model.User) {
				var count int64
				require.NoError(t, model.DB.Model(&model.User{}).Where("username = ?", "new-admin").Count(&count).Error)
				assert.Zero(t, count)
			},
		},
		{
			name: "passkey reset", method: http.MethodDelete, path: "/api/user/:id/reset_passkey", handler: AdminResetPasskey,
			params: func(target *model.User) gin.Params { return gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}} },
			unchanged: func(t *testing.T, target *model.User) {
				_, err := model.GetPasskeyByUserID(target.Id)
				assert.NoError(t, err)
			},
		},
		{
			name: "two-factor disable", method: http.MethodDelete, path: "/api/user/:id/2fa", handler: AdminDisable2FA,
			params: func(target *model.User) gin.Params { return gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}} },
			unchanged: func(t *testing.T, target *model.User) {
				twoFA, err := model.GetTwoFAByUserId(target.Id)
				require.NoError(t, err)
				assert.True(t, twoFA.IsEnabled)
			},
		},
		{
			name: "built-in binding clear", method: http.MethodDelete, path: "/api/user/:id/bindings/:binding_type", handler: AdminClearUserBinding,
			params: func(target *model.User) gin.Params {
				return gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}, {Key: "binding_type", Value: "github"}}
			},
			unchanged: func(t *testing.T, target *model.User) {
				stored, err := model.GetUserById(target.Id, false)
				require.NoError(t, err)
				assert.Equal(t, "managed-github", stored.GitHubId)
			},
		},
		{
			name: "custom oauth unbind", method: http.MethodDelete, path: "/api/user/:id/oauth/bindings/:provider_id", handler: UnbindCustomOAuthByAdmin,
			params: func(target *model.User) gin.Params {
				return gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}, {Key: "provider_id", Value: "7"}}
			},
			unchanged: func(t *testing.T, target *model.User) {
				bindings, err := model.GetUserOAuthBindingsByUserId(target.Id)
				require.NoError(t, err)
				assert.Len(t, bindings, 1)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, identity, target := setupAdminUserTest(t)
			require.NoError(t, model.DB.Create(&model.PasskeyCredential{UserID: target.Id, CredentialID: "managed-passkey", PublicKey: "public-key"}).Error)
			require.NoError(t, model.DB.Create(&model.TwoFA{UserId: target.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
			require.NoError(t, model.DB.Create(&model.UserOAuthBinding{UserId: target.Id, ProviderId: 7, ProviderUserId: "provider-user"}).Error)
			var body string
			if test.body != nil {
				body = test.body(target)
			}
			var params gin.Params
			if test.params != nil {
				params = test.params(target)
			}
			response := adminUserRequest(test.method, test.path, body, "", identity, common.RoleRootUser, params, test.handler)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, http.StatusForbidden, response.Code)
			assert.Equal(t, "SECURITY_PROOF_REQUIRED", result.Code)
			test.unchanged(t, target)
			var flows int64
			require.NoError(t, model.DB.Model(&model.AuthFlow{}).Count(&flows).Error)
			assert.Zero(t, flows)
		})
	}
}

// An administrator (not root) exercises the routine paths without touching the
// Casbin policy store, which the security fixture does not provision.
func TestAdminUserRoutineEditsDoNotRequireProof(t *testing.T) {
	_, identity, target := setupAdminUserTest(t)
	response := adminUserRequest(http.MethodPut, "/api/user/", fmt.Sprintf(`{"id":%d,"username":"managed-user","display_name":"Renamed","group":"default","remark":"Routine edit"}`, target.Id), "", identity, common.RoleAdminUser, nil, UpdateUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	stored, err := model.GetUserById(target.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "Renamed", stored.DisplayName)
	assert.Equal(t, "Routine edit", stored.Remark)
	assert.True(t, common.ValidatePasswordAndHash("managed-password", stored.Password))

	response = adminUserRequest(http.MethodPost, "/api/user/", `{"username":"new-member","password":"member-password-1","role":1}`, "", identity, common.RoleAdminUser, nil, CreateUser)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	var count int64
	require.NoError(t, model.DB.Model(&model.User{}).Where("username = ?", "new-member").Count(&count).Error)
	assert.EqualValues(t, 1, count)
	drainControllerAuditOutbox(t)
	var audits []model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action IN ?", []string{"user.update", "user.create"}).Order("id").Find(&audits).Error)
	require.Len(t, audits, 2)
	for _, audit := range audits {
		assert.True(t, audit.Success)
		assert.Equal(t, identity.UserID, audit.UserId)
		encoded, err := common.Marshal(audit)
		require.NoError(t, err)
		assert.NotContains(t, string(encoded), "member-password-1")
		assert.NotContains(t, string(encoded), "managed-password")
		assert.NotContains(t, string(encoded), "verification_method")
	}
}

func TestAdminUserRoutineStatusChangesKeepAuthenticationAndAudit(t *testing.T) {
	for _, role := range []int{common.RoleAdminUser, common.RoleRootUser} {
		t.Run(fmt.Sprint(role), func(t *testing.T) {
			operator, _, target := setupAdminUserTest(t)
			require.NoError(t, model.DB.Model(operator).Update("role", role).Error)
			require.NoError(t, model.PublishUserAuthCache(operator.Id))
			bundle, err := service.CreateLoginSession(operator.Id, "password", "127.0.0.1", "admin-status-test")
			require.NoError(t, err)
			targetBundle, err := service.CreateLoginSession(target.Id, "password", "127.0.0.1", "managed-status-test")
			require.NoError(t, err)
			targetIdentity, err := service.ParseAccessToken(targetBundle.AccessToken)
			require.NoError(t, err)
			router := newAdminUserRestoreTestRouter()
			for _, action := range []string{"disable", "enable"} {
				response := accessTokenRequest(router, http.MethodPost, "/api/user/manage", bundle.AccessToken, "", fmt.Sprintf(`{"id":%d,"action":%q}`, target.Id, action))
				result := decodeSecurityEnrollmentResponse(t, response)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.True(t, result.Success, response.Body.String())
				stored, err := model.GetUserById(target.Id, false)
				require.NoError(t, err)
				wantStatus := common.UserStatusDisabled
				if action == "enable" {
					wantStatus = common.UserStatusEnabled
				}
				assert.Equal(t, wantStatus, stored.Status)
				assert.Equal(t, common.RoleCommonUser, stored.Role)
				assert.Greater(t, stored.AuthVersion, target.AuthVersion)
				_, _, err = service.ValidateLoginSession(targetIdentity)
				assert.Error(t, err, "enabling an account must not revive its revoked session")

				drainControllerAuditOutbox(t)
				var audit model.AuditLog
				require.NoError(t, model.LOG_DB.Where("action = ?", "user.manage").Last(&audit).Error)
				assert.Equal(t, operator.Id, audit.UserId)
				assert.True(t, audit.Success)
				require.NotNil(t, audit.Other.Op)
				params, err := common.Marshal(audit.Other.Op.Params)
				require.NoError(t, err)
				assert.Contains(t, string(params), fmt.Sprintf(`"action":%q`, action))
				assert.Contains(t, string(params), fmt.Sprintf(`"target_user_id":%d`, target.Id))
				assert.NotContains(t, string(params), "verification_method")
			}
			var flows int64
			require.NoError(t, model.DB.Model(&model.AuthFlow{}).Count(&flows).Error)
			assert.Zero(t, flows, "routine writes must not create verification challenges")
		})
	}
}

func TestAdminUserRoutineStatusChangesRejectUnauthorizedRequests(t *testing.T) {
	for _, scenario := range []string{"anonymous", "common user", "revoked session", "equal role", "root target"} {
		t.Run(scenario, func(t *testing.T) {
			operator, _, target := setupAdminUserTest(t)
			role := common.RoleAdminUser
			if scenario == "common user" {
				role = common.RoleCommonUser
			}
			require.NoError(t, model.DB.Model(operator).Update("role", role).Error)
			require.NoError(t, model.PublishUserAuthCache(operator.Id))
			bundle, err := service.CreateLoginSession(operator.Id, "password", "127.0.0.1", "admin-status-denied")
			require.NoError(t, err)
			credential := bundle.AccessToken
			switch scenario {
			case "anonymous":
				credential = ""
			case "revoked session":
				_, err := model.RevokeAllUserSessions(operator.Id, "test_revocation")
				require.NoError(t, err)
			case "equal role":
				require.NoError(t, model.DB.Model(target).Update("role", common.RoleAdminUser).Error)
			case "root target":
				require.NoError(t, model.DB.Model(target).Update("role", common.RoleRootUser).Error)
			}
			response := accessTokenRequest(newAdminUserRestoreTestRouter(), http.MethodPost, "/api/user/manage", credential, "", fmt.Sprintf(`{"id":%d,"action":"disable"}`, target.Id))
			result := decodeSecurityEnrollmentResponse(t, response)
			assert.False(t, result.Success, response.Body.String())
			assert.NotEqual(t, "SECURITY_PROOF_REQUIRED", result.Code, "authorization must reject independently of step-up")
			stored, err := model.GetUserById(target.Id, false)
			require.NoError(t, err)
			assert.Equal(t, common.UserStatusEnabled, stored.Status)
			assert.Equal(t, target.AuthVersion, stored.AuthVersion)
		})
	}
}

func TestCreateUserRejectsNonStandardRole(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	for i, test := range []struct {
		name         string
		role         int
		operatorRole int
	}{
		{"between common and admin", 5, common.RoleAdminUser},
		{"negative", -1, common.RoleAdminUser},
		{"between admin and root", 99, common.RoleRootUser},
	} {
		t.Run(test.name, func(t *testing.T) {
			username := fmt.Sprintf("odd-role-%d", i)
			body := fmt.Sprintf(`{"username":%q,"password":"member-password-1","role":%d}`, username, test.role)
			response := adminUserRequest(http.MethodPost, "/api/user/", body, "", identity, test.operatorRole, nil, CreateUser)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, http.StatusOK, response.Code)
			assert.False(t, result.Success)
			assert.Empty(t, result.Code)
			var count int64
			require.NoError(t, model.DB.Model(&model.User{}).Where("username = ?", username).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestAdminUserProofIsBoundToTargetAndActionAndConsumedOnce(t *testing.T) {
	_, identity, target := setupAdminUserTest(t)
	other := &model.User{Username: "other-user", Password: target.Password, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "other-aff"}
	require.NoError(t, model.DB.Create(other).Error)
	promoteTarget := service.VerificationOperation{Scope: service.VerificationScopeAdminUserManage, Context: []byte(fmt.Sprintf(`{"user_id":%d,"action":"promote"}`, target.Id))}
	proof := issueSecurityEnrollmentProof(t, identity, promoteTarget, service.VerificationMethodPassword)

	for _, test := range []struct {
		name, body, code string
		params           gin.Params
		handler          gin.HandlerFunc
	}{
		{"different action", fmt.Sprintf(`{"id":%d,"action":"demote"}`, target.Id), "SECURITY_PROOF_CONTEXT_MISMATCH", nil, ManageUser},
		{"different user", fmt.Sprintf(`{"id":%d,"action":"promote"}`, other.Id), "SECURITY_PROOF_CONTEXT_MISMATCH", nil, ManageUser},
		{"different scope", "", "SECURITY_PROOF_SCOPE_MISMATCH", gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}}, DeleteUser},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.name == "different action" {
				require.NoError(t, model.DB.Model(target).Update("role", common.RoleAdminUser).Error)
				t.Cleanup(func() { require.NoError(t, model.DB.Model(target).Update("role", common.RoleCommonUser).Error) })
			}
			response := adminUserRequest(http.MethodPost, "/api/user/manage", test.body, proof, identity, common.RoleRootUser, test.params, test.handler)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, http.StatusForbidden, response.Code)
			assert.Equal(t, test.code, result.Code)
		})
	}
	for _, id := range []int{target.Id, other.Id} {
		stored, err := model.GetUserById(id, false)
		require.NoError(t, err)
		assert.Equal(t, common.UserStatusEnabled, stored.Status)
	}

	response := adminUserRequest(http.MethodPost, "/api/user/manage", fmt.Sprintf(`{"id":%d,"action":"promote"}`, target.Id), proof, identity, common.RoleRootUser, nil, ManageUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	stored, err := model.GetUserById(target.Id, false)
	require.NoError(t, err)
	assert.Equal(t, common.RoleAdminUser, stored.Role)
	drainControllerAuditOutbox(t)
	var audit model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", "user.manage").Last(&audit).Error)
	require.NotNil(t, audit.Other.Op)
	verificationMethod, err := common.Marshal(audit.Other.Op.Params["verification_method"])
	require.NoError(t, err)
	assert.JSONEq(t, `"password"`, string(verificationMethod))
	targetUserID, err := common.Marshal(audit.Other.Op.Params["target_user_id"])
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprint(target.Id), string(targetUserID))
	auditJSON, err := common.Marshal(audit)
	require.NoError(t, err)
	assert.NotContains(t, string(auditJSON), proof)

	require.NoError(t, model.DB.Model(target).Update("role", common.RoleCommonUser).Error)
	response = adminUserRequest(http.MethodPost, "/api/user/manage", fmt.Sprintf(`{"id":%d,"action":"promote"}`, target.Id), proof, identity, common.RoleRootUser, nil, ManageUser)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Equal(t, "SECURITY_PROOF_CONSUMED", result.Code)
}

func TestAdminUserBindingProofDistinguishesBuiltInAndCustomBindings(t *testing.T) {
	_, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.Create(&model.UserOAuthBinding{UserId: target.Id, ProviderId: 7, ProviderUserId: "provider-user"}).Error)
	custom := service.VerificationOperation{Scope: service.VerificationScopeAdminUserBindingClear, Context: []byte(fmt.Sprintf(`{"user_id":%d,"provider_id":7}`, target.Id))}
	proof := issueSecurityEnrollmentProof(t, identity, custom, service.VerificationMethodPassword)
	params := gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}, {Key: "binding_type", Value: "github"}}
	response := adminUserRequest(http.MethodDelete, "/api/user/:id/bindings/:binding_type", "", proof, identity, common.RoleRootUser, params, AdminClearUserBinding)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.Equal(t, "SECURITY_PROOF_CONTEXT_MISMATCH", result.Code)
	stored, err := model.GetUserById(target.Id, false)
	require.NoError(t, err)
	assert.Equal(t, "managed-github", stored.GitHubId)

	params = gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}, {Key: "provider_id", Value: "7"}}
	response = adminUserRequest(http.MethodDelete, "/api/user/:id/oauth/bindings/:provider_id", "", proof, identity, common.RoleRootUser, params, UnbindCustomOAuthByAdmin)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	bindings, err := model.GetUserOAuthBindingsByUserId(target.Id)
	require.NoError(t, err)
	assert.Empty(t, bindings)
	drainControllerAuditOutbox(t)
	var audit model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", "user.binding_clear").Last(&audit).Error)
	require.NotNil(t, audit.Other.Op)
	providerID, err := common.Marshal(audit.Other.Op.Params["provider_id"])
	require.NoError(t, err)
	assert.JSONEq(t, "7", string(providerID))
}

func TestAdminUserVerificationAuditIsDurableBeforeReturningProof(t *testing.T) {
	for _, stage := range []string{"log unavailable", "outbox unavailable", "both unavailable", "cancelled"} {
		t.Run(stage, func(t *testing.T) {
			operator, identity, target := setupAdminUserTest(t)
			logDB := model.LOG_DB
			var outboxAttempts, directAttempts int
			const callback = "r40:verification-audit"
			if stage == "outbox unavailable" || stage == "both unavailable" {
				require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table == "audit_event_outbox" {
						outboxAttempts++
						tx.AddError(errors.New("private audit outbox failure"))
					}
				}))
				t.Cleanup(func() { require.NoError(t, model.DB.Callback().Create().Remove(callback)) })
			}
			require.NoError(t, logDB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table == "audit_logs" {
					entry, ok := tx.Statement.Dest.(*model.AuditLog)
					if ok && entry.EventId != model.AuditChainCheckpointEventId {
						directAttempts++
					}
					// A sink outage still rejects checkpoint and business writes.
					if stage == "log unavailable" || stage == "both unavailable" {
						tx.AddError(errors.New("private audit sink failure"))
					}
				}
			}))
			t.Cleanup(func() { require.NoError(t, logDB.Callback().Create().Remove(callback)) })

			payload := fmt.Sprintf(`{"scope":"admin.user.manage","method":"password","password":"enrollment-password","context":{"user_id":%d,"action":"promote"}}`, target.Id)
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if stage == "cancelled" {
				cancel()
			}
			c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/verify", strings.NewReader(payload))
			c.Set("id", operator.Id)
			c.Set("username", operator.Username)
			c.Set("role", operator.Role)
			c.Set("session_id", identity.SessionID)
			c.Set("auth_version", identity.UserAuthVersion)
			c.Set("session_version", identity.SessionVersion)
			c.Set(common.RequestIdKey, "r40-verification-request")
			UniversalVerify(c)
			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			if stage == "both unavailable" || stage == "cancelled" {
				assert.Equal(t, http.StatusInternalServerError, response.Code)
				assert.False(t, result.Success)
				assert.NotContains(t, response.Body.String(), "proof_token")
				assert.NotContains(t, response.Body.String(), "private")
				return
			}
			require.True(t, result.Success, response.Body.String())
			var proof service.SecurityProof
			require.NoError(t, common.Unmarshal(result.Data, &proof))
			require.NotEmpty(t, proof.ProofToken)
			if stage == "log unavailable" {
				assert.Zero(t, directAttempts, "normal verification never waits for the remote audit sink")
				var event model.AuditEventOutbox
				require.NoError(t, model.DB.Where("action = ?", "user.security_verify").First(&event).Error)
				assert.Equal(t, model.AuditCategorySecurity, event.Category)
				assert.Equal(t, operator.Id, event.ActorUserId)
				assert.Equal(t, operator.Username, event.ActorUsername)
				assert.Equal(t, "r40-verification-request", event.RequestId)
				assert.Zero(t, event.DeliveredAt)
				encoded, err := common.Marshal(event)
				require.NoError(t, err)
				assert.NotContains(t, string(encoded), "enrollment-password")
				assert.NotContains(t, string(encoded), proof.ProofToken)
				require.NoError(t, logDB.Callback().Create().Remove(callback))
				drainControllerAuditOutbox(t)
			} else {
				assert.Equal(t, 1, outboxAttempts)
				assert.Equal(t, 1, directAttempts, "enqueue failure retains one bounded durable direct fallback")
			}
			var auditCount int64
			require.NoError(t, logDB.Model(&model.AuditLog{}).Where("action = ?", "user.security_verify").Count(&auditCount).Error)
			assert.EqualValues(t, 1, auditCount, "one verification stores one business event")
			var audit model.AuditLog
			require.NoError(t, logDB.Where("action = ?", "user.security_verify").First(&audit).Error)
			assert.Equal(t, model.AuditCategorySecurity, audit.Category)
			assert.Equal(t, operator.Id, audit.UserId)
			assert.Equal(t, "r40-verification-request", audit.RequestId)
			require.NotNil(t, audit.Other.Op)
			params, err := common.Marshal(audit.Other.Op.Params)
			require.NoError(t, err)
			assert.JSONEq(t, `{"method":"password","scope":"admin.user.manage"}`, string(params))
			stored, err := model.GetUserById(target.Id, false)
			require.NoError(t, err)
			assert.Equal(t, common.RoleCommonUser, stored.Role, "verification alone never promotes the target")
		})
	}
}

// An administrator (including root) reads and edits their own row from the
// user list. The hierarchy check must not block the self path, while the role
// stays locked to the stored value and credential changes still require the
// sensitive tier plus step-up verification.
func TestAdminUserSelfReadAndEditBypassHierarchyCheck(t *testing.T) {
	for _, operatorRole := range []int{common.RoleAdminUser, common.RoleRootUser} {
		t.Run(fmt.Sprint(operatorRole), func(t *testing.T) {
			operator, identity, _ := setupAdminUserTest(t)
			require.NoError(t, model.DB.Model(operator).Update("role", operatorRole).Error)
			require.NoError(t, model.PublishUserAuthCache(operator.Id))

			// Reading oneself succeeds for both tiers.
			response := adminUserRequest(http.MethodGet, "/api/user/:id", "", "", identity, operatorRole, gin.Params{{Key: "id", Value: fmt.Sprint(operator.Id)}}, GetUser)
			assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
			var readResult struct {
				Success bool `json:"success"`
				Data    struct {
					Id       int    `json:"id"`
					Username string `json:"username"`
					Role     int    `json:"role"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &readResult))
			require.True(t, readResult.Success, response.Body.String())
			assert.Equal(t, operator.Id, readResult.Data.Id)
			assert.Equal(t, operator.Username, readResult.Data.Username)

			// Editing one's own display name succeeds; the drawer does not submit
			// the role field, so the payload role stays at the guest sentinel.
			body := fmt.Sprintf(`{"id":%d,"username":%q,"display_name":"Self Renamed","group":"default"}`, operator.Id, operator.Username)
			response = adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, operatorRole, nil, UpdateUser)
			var writeResult securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &writeResult))
			require.True(t, writeResult.Success, response.Body.String())
			stored, err := model.GetUserById(operator.Id, false)
			require.NoError(t, err)
			assert.Equal(t, "Self Renamed", stored.DisplayName)
			assert.Equal(t, operatorRole, stored.Role)
			drainControllerAuditOutbox(t)
		})
	}
}

// The self path never relaxes checks against other users of the same tier:
// editing another administrator of equal or higher rank stays rejected.
func TestAdminUserSelfEditStillRejectsPeerTargets(t *testing.T) {
	operator, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.Model(operator).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.DB.Model(target).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))

	response := adminUserRequest(http.MethodGet, "/api/user/:id", "", "", identity, common.RoleAdminUser, gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}}, GetUser)
	var readDenied securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &readDenied))
	assert.False(t, readDenied.Success, response.Body.String())

	body := fmt.Sprintf(`{"id":%d,"username":%q,"display_name":"Peer Renamed"}`, target.Id, target.Username)
	response = adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleAdminUser, nil, UpdateUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.False(t, result.Success, response.Body.String())
	stored, err := model.GetUserById(target.Id, false)
	require.NoError(t, err)
	assert.NotEqual(t, "Peer Renamed", stored.DisplayName)

	// A plain administrator still cannot read or edit a root target.
	require.NoError(t, model.DB.Model(target).Update("role", common.RoleRootUser).Error)
	response = adminUserRequest(http.MethodGet, "/api/user/:id", "", "", identity, common.RoleAdminUser, gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}}, GetUser)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &readDenied))
	assert.False(t, readDenied.Success, response.Body.String())
	response = adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleAdminUser, nil, UpdateUser)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.False(t, result.Success, response.Body.String())
}

// A non-root administrator editing its own row cannot move the fields the
// drawer locks: a self update that forges role, status, quota, group or the
// admin remark leaves every stored value intact, a permission-matrix write
// still requires step-up verification, and a self password reset is rejected.
func TestAdminUserSelfEditIgnoresPrivilegedFields(t *testing.T) {
	operator, identity, _ := setupAdminUserTest(t)
	require.NoError(t, model.DB.Model(operator).Updates(map[string]any{"role": common.RoleAdminUser, "group": "vip", "quota": 12345, "remark": "manager note", "status": common.UserStatusEnabled}).Error)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))

	// A forged role is rejected by the role-change guard.
	body := fmt.Sprintf(`{"id":%d,"username":%q,"display_name":"Self Renamed","role":%d}`, operator.Id, operator.Username, common.RoleRootUser)
	response := adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleAdminUser, nil, UpdateUser)
	var rejected securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &rejected))
	assert.False(t, rejected.Success, response.Body.String())

	// A self password reset is rejected; the stored hash never moves.
	body = fmt.Sprintf(`{"id":%d,"username":%q,"display_name":"Self Renamed","password":"replacement-pass-123"}`, operator.Id, operator.Username)
	response = adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleAdminUser, nil, UpdateUser)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &rejected))
	assert.False(t, rejected.Success, response.Body.String())

	// A permission-matrix write still requires step-up verification.
	body = fmt.Sprintf(`{"id":%d,"username":%q,"display_name":"Self Renamed","admin_permissions":{"audit":{"read":true}}}`, operator.Id, operator.Username)
	response = adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleAdminUser, nil, UpdateUser)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &rejected))
	assert.False(t, rejected.Success, response.Body.String())

	// Forged status, quota, group and remark are ignored while the display
	// name applies.
	body = fmt.Sprintf(`{"id":%d,"username":%q,"display_name":"Self Renamed","status":%d,"quota":999999,"group":"forged-group","remark":"forged remark"}`, operator.Id, operator.Username, common.UserStatusDisabled)
	response = adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleAdminUser, nil, UpdateUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())

	stored, err := model.GetUserById(operator.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "Self Renamed", stored.DisplayName)
	assert.Equal(t, common.RoleAdminUser, stored.Role, "self update must not change the stored role")
	assert.Equal(t, common.UserStatusEnabled, stored.Status, "self update must not change the stored status")
	assert.EqualValues(t, 12345, stored.Quota, "self update must not change the stored quota")
	assert.Equal(t, "vip", stored.Group, "a non-root self update must keep the stored group")
	assert.Equal(t, "manager note", stored.Remark, "a non-root self update must keep the stored remark")
	assert.True(t, common.ValidatePasswordAndHash("enrollment-password", stored.Password), "a self password reset must not change the stored hash")
	drainControllerAuditOutbox(t)
}

// Root manages its own row like any other: group and remark writes apply,
// while a self password reset stays rejected.
func TestRootSelfEditManagesGroup(t *testing.T) {
	operator, identity, _ := setupAdminUserTest(t)
	require.NoError(t, model.DB.Model(operator).Updates(map[string]any{"role": common.RoleRootUser, "group": "default"}).Error)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))

	body := fmt.Sprintf(`{"id":%d,"username":%q,"display_name":"Root Renamed","group":"vip","remark":"root note"}`, operator.Id, operator.Username)
	response := adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleRootUser, nil, UpdateUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	stored, err := model.GetUserById(operator.Id, false)
	require.NoError(t, err)
	assert.Equal(t, "Root Renamed", stored.DisplayName)
	assert.Equal(t, "vip", stored.Group)
	assert.Equal(t, "root note", stored.Remark)

	body = fmt.Sprintf(`{"id":%d,"username":%q,"display_name":"Root Renamed","password":"replacement-pass-123"}`, operator.Id, operator.Username)
	response = adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleRootUser, nil, UpdateUser)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.False(t, result.Success, response.Body.String(), "a root self password reset must stay rejected")
	drainControllerAuditOutbox(t)
}

// A subscription grant, reset, cancellation or deletion follows the same
// hierarchy rule as quota and rate-limit writes: a non-root administrator
// must not touch its own row, a peer or a higher tier, while root keeps
// every target including itself.
func TestAdminSubscriptionHierarchyGuard(t *testing.T) {
	confirmPaymentComplianceForTest(t)
	seedSubscriptionGuardFixture := func(t *testing.T, target *model.User) (*model.SubscriptionPlan, *model.UserSubscription) {
		t.Helper()
		plan := &model.SubscriptionPlan{
			Title:         "Guarded plan",
			PriceAmount:   5,
			DurationUnit:  model.SubscriptionDurationMonth,
			DurationValue: 1,
			TotalAmount:   100,
			Enabled:       true,
		}
		require.NoError(t, model.DB.Create(plan).Error)
		model.InvalidateSubscriptionPlanCache(plan.Id)
		sub := &model.UserSubscription{
			UserId:      target.Id,
			PlanId:      plan.Id,
			AmountTotal: 100,
			AmountUsed:  40,
			StartTime:   common.GetTimestamp() - 60,
			EndTime:     common.GetTimestamp() + 86400,
			Status:      "active",
			Source:      "admin",
		}
		require.NoError(t, model.DB.Create(sub).Error)
		return plan, sub
	}

	for _, scenario := range []struct {
		name         string
		operatorRole int
		targetRole   int
		self         bool
		allowed      bool
	}{
		{name: "admin on self", operatorRole: common.RoleAdminUser, targetRole: common.RoleAdminUser, self: true},
		{name: "admin on peer", operatorRole: common.RoleAdminUser, targetRole: common.RoleAdminUser},
		{name: "admin on root", operatorRole: common.RoleAdminUser, targetRole: common.RoleRootUser},
		{name: "admin on common user", operatorRole: common.RoleAdminUser, targetRole: common.RoleCommonUser, allowed: true},
		{name: "root on self", operatorRole: common.RoleRootUser, targetRole: common.RoleRootUser, self: true, allowed: true},
		{name: "root on common user", operatorRole: common.RoleRootUser, targetRole: common.RoleCommonUser, allowed: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			operator, identity, target := setupAdminUserTest(t)
			require.NoError(t, model.DB.Model(operator).Update("role", scenario.operatorRole).Error)
			targetUser := target
			if scenario.self {
				targetUser = operator
			}
			require.NoError(t, model.DB.Model(targetUser).Update("role", scenario.targetRole).Error)
			require.NoError(t, model.PublishUserAuthCache(operator.Id))
			plan, sub := seedSubscriptionGuardFixture(t, targetUser)

			assertOutcome := func(t *testing.T, response *httptest.ResponseRecorder) {
				t.Helper()
				var result securityEnrollmentResponse
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
				if scenario.allowed {
					require.True(t, result.Success, response.Body.String())
				} else {
					assert.False(t, result.Success, response.Body.String())
					assert.Contains(t, result.Message, "No permission to access users of same or higher level", response.Body.String())
				}
			}
			unchanged := func(t *testing.T) {
				t.Helper()
				stored, err := model.GetUserById(targetUser.Id, false)
				require.NoError(t, err)
				assert.Equal(t, scenario.targetRole, stored.Role)
				var storedSub model.UserSubscription
				require.NoError(t, model.DB.Where("id = ?", sub.Id).First(&storedSub).Error)
				assert.Equal(t, "active", storedSub.Status)
				assert.EqualValues(t, 40, storedSub.AmountUsed)
			}

			t.Run("create user subscription", func(t *testing.T) {
				body := fmt.Sprintf(`{"plan_id":%d}`, plan.Id)
				response := adminUserRequest(http.MethodPost, "/api/subscription/admin/users/:id/subscriptions", body, "", identity, scenario.operatorRole, gin.Params{{Key: "id", Value: fmt.Sprint(targetUser.Id)}}, AdminCreateUserSubscription)
				assertOutcome(t, response)
				var count int64
				require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("user_id = ? AND id <> ?", targetUser.Id, sub.Id).Count(&count).Error)
				if !scenario.allowed {
					assert.Zero(t, count)
				} else {
					// Cleanup the granted subscription so later subtests start from the fixture state.
					require.NoError(t, model.DB.Where("user_id = ? AND id <> ?", targetUser.Id, sub.Id).Delete(&model.UserSubscription{}).Error)
				}
			})

			t.Run("bind", func(t *testing.T) {
				body := fmt.Sprintf(`{"user_id":%d,"plan_id":%d}`, targetUser.Id, plan.Id)
				response := adminUserRequest(http.MethodPost, "/api/subscription/admin/bind", body, "", identity, scenario.operatorRole, nil, AdminBindSubscription)
				assertOutcome(t, response)
				var count int64
				require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("user_id = ? AND id <> ?", targetUser.Id, sub.Id).Count(&count).Error)
				if !scenario.allowed {
					assert.Zero(t, count)
				} else {
					require.NoError(t, model.DB.Where("user_id = ? AND id <> ?", targetUser.Id, sub.Id).Delete(&model.UserSubscription{}).Error)
				}
			})

			t.Run("reset user subscriptions", func(t *testing.T) {
				body := fmt.Sprintf(`{"plan_id":%d,"advance_reset_time":true}`, plan.Id)
				response := adminUserRequest(http.MethodPost, "/api/subscription/admin/users/:id/subscriptions/reset", body, "", identity, scenario.operatorRole, gin.Params{{Key: "id", Value: fmt.Sprint(targetUser.Id)}}, AdminResetUserSubscriptionsByPlan)
				assertOutcome(t, response)
				if !scenario.allowed {
					unchanged(t)
					return
				}
				var storedSub model.UserSubscription
				require.NoError(t, model.DB.Where("id = ?", sub.Id).First(&storedSub).Error)
				assert.Zero(t, storedSub.AmountUsed, "an allowed reset clears the used quota")
				require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", 40).Error)
			})

			t.Run("invalidate", func(t *testing.T) {
				response := adminUserRequest(http.MethodPost, "/api/subscription/admin/user_subscriptions/:id/invalidate", "", "", identity, scenario.operatorRole, gin.Params{{Key: "id", Value: fmt.Sprint(sub.Id)}}, AdminInvalidateUserSubscription)
				assertOutcome(t, response)
				if !scenario.allowed {
					unchanged(t)
				} else {
					require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Updates(map[string]any{"status": "active", "amount_used": 40}).Error)
				}
			})

			t.Run("delete", func(t *testing.T) {
				response := adminUserRequest(http.MethodDelete, "/api/subscription/admin/user_subscriptions/:id", "", "", identity, scenario.operatorRole, gin.Params{{Key: "id", Value: fmt.Sprint(sub.Id)}}, AdminDeleteUserSubscription)
				assertOutcome(t, response)
				if !scenario.allowed {
					unchanged(t)
				} else {
					restored := *sub
					restored.Id = 0
					require.NoError(t, model.DB.Create(&restored).Error)
					sub.Id = restored.Id
				}
			})
		})
	}
}

// A free administrative grant is a privilege-impacting change: it must leave
// the same audit trail as the balance-charging path, naming the operator, the
// target user and the plan.
func TestAdminSubscriptionFreeGrantAudit(t *testing.T) {
	confirmPaymentComplianceForTest(t)
	_, identity, target := setupAdminUserTest(t)
	plan := &model.SubscriptionPlan{
		Title:         "Audit plan",
		PriceAmount:   5,
		DurationUnit:  model.SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   100,
		Enabled:       true,
	}
	require.NoError(t, model.DB.Create(plan).Error)
	model.InvalidateSubscriptionPlanCache(plan.Id)

	body := fmt.Sprintf(`{"plan_id":%d}`, plan.Id)
	response := adminUserRequest(http.MethodPost, "/api/subscription/admin/users/:id/subscriptions", body, "", identity, common.RoleRootUser, gin.Params{{Key: "id", Value: fmt.Sprint(target.Id)}}, AdminCreateUserSubscription)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	drainControllerAuditOutbox(t)
	var audit model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", "subscription.admin_grant").Last(&audit).Error)
	assert.Equal(t, identity.UserID, audit.UserId)
	assert.True(t, audit.Success)
	require.NotNil(t, audit.Other.Op)
	params, err := common.Marshal(audit.Other.Op.Params)
	require.NoError(t, err)
	assert.Contains(t, string(params), fmt.Sprintf(`"target_user_id":%d`, target.Id))
	assert.Contains(t, string(params), fmt.Sprintf(`"plan_id":%d`, plan.Id))
	assert.Contains(t, string(params), `"deduct_balance":false`)
}

func TestAdminSubscriptionHierarchyGuardKeepsDeletedOwnersManageable(t *testing.T) {
	confirmPaymentComplianceForTest(t)
	_, identity, target := setupAdminUserTest(t)
	plan := &model.SubscriptionPlan{
		Title:         "Deleted owner plan",
		PriceAmount:   5,
		DurationUnit:  model.SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   100,
		Enabled:       true,
	}
	require.NoError(t, model.DB.Create(plan).Error)
	model.InvalidateSubscriptionPlanCache(plan.Id)
	sub := &model.UserSubscription{
		UserId:      target.Id,
		PlanId:      plan.Id,
		AmountTotal: 100,
		AmountUsed:  10,
		StartTime:   common.GetTimestamp() - 60,
		EndTime:     common.GetTimestamp() + 86400,
		Status:      "active",
		Source:      "admin",
	}
	require.NoError(t, model.DB.Create(sub).Error)
	require.NoError(t, model.DB.Delete(target).Error, "soft-delete the subscription owner")

	t.Run("root still invalidates a deleted owner's subscription", func(t *testing.T) {
		response := adminUserRequest(http.MethodPost, "/api/subscription/admin/user_subscriptions/:id/invalidate", "", "", identity, common.RoleRootUser, gin.Params{{Key: "id", Value: fmt.Sprint(sub.Id)}}, AdminInvalidateUserSubscription)
		var result securityEnrollmentResponse
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		var stored model.UserSubscription
		require.NoError(t, model.DB.Where("id = ?", sub.Id).First(&stored).Error)
		assert.Equal(t, "cancelled", stored.Status)
	})

	t.Run("root still deletes a deleted owner's subscription", func(t *testing.T) {
		response := adminUserRequest(http.MethodDelete, "/api/subscription/admin/user_subscriptions/:id", "", "", identity, common.RoleRootUser, gin.Params{{Key: "id", Value: fmt.Sprint(sub.Id)}}, AdminDeleteUserSubscription)
		var result securityEnrollmentResponse
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		var count int64
		require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Count(&count).Error)
		assert.Zero(t, count)
	})
}

// Root edits only its own display name, resubmitting the stored group. A
// routine profile edit must not be treated as an authentication change, so the
// auth version stays put and the operator's own session is not revoked.
func TestRootSelfEditDisplayNameKeepsSession(t *testing.T) {
	operator, identity, _ := setupAdminUserTest(t)
	require.NoError(t, model.DB.Model(operator).Updates(map[string]any{"role": common.RoleRootUser, "group": "default"}).Error)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))
	bundle, err := service.CreateLoginSession(operator.Id, "password", "127.0.0.1", "root-self-edit")
	require.NoError(t, err)
	before, err := model.GetUserById(operator.Id, false)
	require.NoError(t, err)

	body := fmt.Sprintf(`{"id":%d,"username":%q,"display_name":"Root Renamed","group":"default"}`, operator.Id, operator.Username)
	response := adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleRootUser, nil, UpdateUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())

	stored, err := model.GetUserById(operator.Id, false)
	require.NoError(t, err)
	assert.Equal(t, "Root Renamed", stored.DisplayName)
	assert.Equal(t, "default", stored.Group)
	assert.Equal(t, before.AuthVersion, stored.AuthVersion, "a display-name-only self edit must not bump the auth version")
	sessionIdentity, err := service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	_, _, err = service.ValidateLoginSession(sessionIdentity)
	assert.NoError(t, err, "a routine self edit must not revoke the operator's session")
	drainControllerAuditOutbox(t)
}

// A self edit that omits the group and remark fields (the profile-restore call
// sends only id, username and display name) decodes them as absent. That must
// not be read as "clear them": the stored group and remark stay, and the auth
// version and session stay put.
func TestSelfEditWithoutGroupFieldKeepsSession(t *testing.T) {
	operator, identity, _ := setupAdminUserTest(t)
	require.NoError(t, model.DB.Model(operator).Updates(map[string]any{"role": common.RoleRootUser, "group": "vip", "remark": "keep me"}).Error)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))
	bundle, err := service.CreateLoginSession(operator.Id, "password", "127.0.0.1", "self-edit-no-group")
	require.NoError(t, err)
	before, err := model.GetUserById(operator.Id, false)
	require.NoError(t, err)

	body := fmt.Sprintf(`{"id":%d,"username":%q,"display_name":"Restored Name"}`, operator.Id, operator.Username)
	response := adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleRootUser, nil, UpdateUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())

	stored, err := model.GetUserById(operator.Id, false)
	require.NoError(t, err)
	assert.Equal(t, "Restored Name", stored.DisplayName)
	assert.Equal(t, "vip", stored.Group, "omitting the group field must keep the stored group")
	assert.Equal(t, "keep me", stored.Remark, "omitting the remark field must keep the stored remark")
	assert.Equal(t, before.AuthVersion, stored.AuthVersion, "omitting the group field must not bump the auth version")
	sessionIdentity, err := service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	_, _, err = service.ValidateLoginSession(sessionIdentity)
	assert.NoError(t, err, "omitting the group field must not revoke the operator's session")
	drainControllerAuditOutbox(t)
}

// An explicit empty remark or display name is a real clear, an explicit empty
// group is treated as unchanged, and only a real group change bumps the auth
// version and revokes the session. A non-root administrator editing its own row
// keeps both the stored group and the stored remark.
func TestSelfEditFieldSemantics(t *testing.T) {
	t.Run("explicit empty group and remark", func(t *testing.T) {
		operator, identity, _ := setupAdminUserTest(t)
		require.NoError(t, model.DB.Model(operator).Updates(map[string]any{"role": common.RoleRootUser, "group": "vip", "remark": "note"}).Error)
		require.NoError(t, model.PublishUserAuthCache(operator.Id))
		before, err := model.GetUserById(operator.Id, false)
		require.NoError(t, err)

		body := fmt.Sprintf(`{"id":%d,"username":%q,"group":"","remark":""}`, operator.Id, operator.Username)
		response := adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleRootUser, nil, UpdateUser)
		var result securityEnrollmentResponse
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		stored, err := model.GetUserById(operator.Id, false)
		require.NoError(t, err)
		assert.Equal(t, "vip", stored.Group, "an explicit empty group must not clear the stored group")
		assert.Equal(t, "", stored.Remark, "an explicit empty remark clears the stored remark")
		assert.Equal(t, before.AuthVersion, stored.AuthVersion, "an explicit empty group must not bump the auth version")
		drainControllerAuditOutbox(t)
	})

	t.Run("a real group change revokes the session", func(t *testing.T) {
		operator, identity, _ := setupAdminUserTest(t)
		require.NoError(t, model.DB.Model(operator).Updates(map[string]any{"role": common.RoleRootUser, "group": "default"}).Error)
		require.NoError(t, model.PublishUserAuthCache(operator.Id))
		bundle, err := service.CreateLoginSession(operator.Id, "password", "127.0.0.1", "self-edit-group-change")
		require.NoError(t, err)
		before, err := model.GetUserById(operator.Id, false)
		require.NoError(t, err)

		body := fmt.Sprintf(`{"id":%d,"username":%q,"group":"vip"}`, operator.Id, operator.Username)
		response := adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleRootUser, nil, UpdateUser)
		var result securityEnrollmentResponse
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		stored, err := model.GetUserById(operator.Id, false)
		require.NoError(t, err)
		assert.Equal(t, "vip", stored.Group)
		assert.Greater(t, stored.AuthVersion, before.AuthVersion, "a real group change must bump the auth version")
		sessionIdentity, err := service.ParseAccessToken(bundle.AccessToken)
		require.NoError(t, err)
		_, _, err = service.ValidateLoginSession(sessionIdentity)
		assert.Error(t, err, "a real group change must revoke the operator's session")
		drainControllerAuditOutbox(t)
	})

	t.Run("non-root self edit keeps stored group and remark", func(t *testing.T) {
		operator, identity, _ := setupAdminUserTest(t)
		require.NoError(t, model.DB.Model(operator).Updates(map[string]any{"role": common.RoleAdminUser, "group": "vip", "remark": "manager note"}).Error)
		require.NoError(t, model.PublishUserAuthCache(operator.Id))

		body := fmt.Sprintf(`{"id":%d,"username":%q,"display_name":"Self Renamed","group":"forged-group","remark":"forged remark"}`, operator.Id, operator.Username)
		response := adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleAdminUser, nil, UpdateUser)
		var result securityEnrollmentResponse
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		stored, err := model.GetUserById(operator.Id, false)
		require.NoError(t, err)
		assert.Equal(t, "Self Renamed", stored.DisplayName)
		assert.Equal(t, "vip", stored.Group, "a non-root self edit must keep the stored group")
		assert.Equal(t, "manager note", stored.Remark, "a non-root self edit must keep the stored remark")
		drainControllerAuditOutbox(t)
	})
}

func TestAdminUserVerificationPolicy(t *testing.T) {
	t.Run("requires an administrator", func(t *testing.T) {
		_, identity := setupSecurityEnrollmentTest(t)
		_, err := service.GetVerificationRequirements(identity, service.VerificationScopeAdminUserDelete)
		assert.ErrorIs(t, err, service.ErrVerificationForbidden)
	})
	t.Run("falls back to the password without a second factor", func(t *testing.T) {
		_, identity, _ := setupAdminUserTest(t)
		requirements, err := service.GetVerificationRequirements(identity, service.VerificationScopeAdminUserDelete)
		require.NoError(t, err)
		assert.Equal(t, []service.VerificationMethodOption{{Method: service.VerificationMethodPassword, Available: true}}, requirements.Methods)
	})
	t.Run("prefers an enrolled second factor", func(t *testing.T) {
		operator, identity, _ := setupAdminUserTest(t)
		require.NoError(t, model.DB.Create(&model.TwoFA{UserId: operator.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
		requirements, err := service.GetVerificationRequirements(identity, service.VerificationScopeAdminUserManage)
		require.NoError(t, err)
		assert.Equal(t, []service.VerificationMethodOption{{Method: service.VerificationMethodTwoFA, Available: true}}, requirements.Methods)
	})
	t.Run("a legacy token cannot present a proof", func(t *testing.T) {
		operator, identity, target := setupAdminUserTest(t)
		require.NoError(t, model.DB.Model(operator).Update("access_token", "legacy-admin-token").Error)
		proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopeAdminUserDelete, Context: []byte(fmt.Sprintf(`{"user_id":%d}`, target.Id))}, service.VerificationMethodPassword)
		response := accessTokenRequest(newAccessTokenTestRouter(), http.MethodDelete, fmt.Sprintf("/api/user/%d", target.Id), "legacy-admin-token", proof, "")
		assert.Equal(t, http.StatusForbidden, response.Code)
		assert.Equal(t, "SECURITY_PROOF_INVALID", decodeSecurityEnrollmentResponse(t, response).Code)
		_, err := model.GetUserById(target.Id, false)
		assert.NoError(t, err)
	})
	t.Run("a user:write token completes the deletion on its own proof", func(t *testing.T) {
		operator, _, target := setupAdminUserTest(t)
		require.NoError(t, model.DB.AutoMigrate(&model.ExternalIdentityClaim{}, &model.Token{}))
		raw, _ := createScopedAccessToken(t, operator.Id, 0, "user:write")
		router := newAccessTokenTestRouter()
		response := accessTokenRequest(router, http.MethodPost, "/api/verify", raw, "", fmt.Sprintf(`{"scope":"admin.user.delete","method":"password","password":"enrollment-password","context":{"user_id":%d}}`, target.Id))
		body := decodeSecurityEnrollmentResponse(t, response)
		require.True(t, body.Success, body.Message)
		var proof service.SecurityProof
		require.NoError(t, common.Unmarshal(body.Data, &proof))

		response = accessTokenRequest(router, http.MethodDelete, fmt.Sprintf("/api/user/%d", target.Id), raw, proof.ProofToken, "")
		body = decodeSecurityEnrollmentResponse(t, response)
		require.True(t, body.Success, body.Message)
		_, err := model.GetUserById(target.Id, true)
		assert.Error(t, err)
		drainControllerAuditOutbox(t)
		var audit model.AuditLog
		require.NoError(t, model.LOG_DB.Where("action = ?", "user.delete").Last(&audit).Error)
		assert.Equal(t, "access_token", audit.AuthMethod)
		auditJSON, err := common.Marshal(audit)
		require.NoError(t, err)
		for _, secret := range []string{raw, proof.ProofToken, "enrollment-password"} {
			assert.NotContains(t, string(auditJSON), secret)
		}
	})
	t.Run("a user:read token cannot obtain a proof", func(t *testing.T) {
		operator, _, target := setupAdminUserTest(t)
		raw, _ := createScopedAccessToken(t, operator.Id, 0, "user:read")
		response := accessTokenRequest(newAccessTokenTestRouter(), http.MethodPost, "/api/verify", raw, "", fmt.Sprintf(`{"scope":"admin.user.delete","method":"password","password":"enrollment-password","context":{"user_id":%d}}`, target.Id))
		assert.Equal(t, http.StatusForbidden, response.Code)
		assert.Equal(t, "SECURITY_ACTION_FORBIDDEN", decodeSecurityEnrollmentResponse(t, response).Code)
		var flows int64
		require.NoError(t, model.DB.Model(&model.AuthFlow{}).Count(&flows).Error)
		assert.Zero(t, flows)
	})
}
