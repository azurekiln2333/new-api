package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// securityAuditTestRouter exercises the event handlers behind real administrator
// authentication and the audit:read permission. Production registration is
// covered separately by the router package.
func securityAuditTestRouter() *gin.Engine {
	router := gin.New()
	router.Use(middleware.RequestId())
	group := router.Group("/api/security-audit", middleware.AdminAuth(), middleware.RequirePermission(authz.AuditRead))
	group.GET("/overview", GetSecurityAuditOverview)
	group.GET("/authentication", GetSecurityAuditAuthentication)
	group.GET("/sensitive-changes", GetSecurityAuditSensitiveChanges)
	group.GET("/anomalies", GetSecurityAuditAnomalies)
	return router
}

type securityAuditResponse struct {
	Success bool           `json:"success"`
	Message string         `json:"message"`
	Data    map[string]any `json:"data"`
	Status  int            `json:"-"`
}

func securityAuditQuery(t *testing.T, router http.Handler, path, credential string) (securityAuditResponse, string) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("Authorization", "Bearer "+credential)
	request.RemoteAddr = "192.0.2.9:4567"
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	var payload securityAuditResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload), response.Body.String())
	payload.Status = response.Code
	return payload, response.Body.String()
}

// seedSecurityAuditLog writes one already-prepared audit row with an explicit
// timestamp and event identity, bypassing request metadata so the fixture is
// independent of the clock.
func seedSecurityAuditLog(t *testing.T, entry model.AuditLog) {
	t.Helper()
	if entry.CreatedAt == 0 {
		entry.CreatedAt = common.GetTimestamp()
	}
	require.NoError(t, model.WriteAuditLogEntry(context.Background(), entry))
}

func securityAuditFixture(t *testing.T, roles ...int) (*gin.Engine, *model.User, string) {
	t.Helper()
	user, _ := setupAccessTokenAudit(t)
	role := common.RoleRootUser
	if len(roles) > 0 {
		role = roles[0]
	}
	require.NoError(t, model.DB.Model(user).Update("role", role).Error)
	user.Role = role
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	_, credential := createAccessTokenTestSession(t, user.Id, "security-audit-events-session")
	previousSecret, previousStable := common.CryptoSecret, common.CryptoSecretStable
	common.CryptoSecret, common.CryptoSecretStable = "security-audit-events-secret", true
	t.Cleanup(func() {
		common.CryptoSecret, common.CryptoSecretStable = previousSecret, previousStable
	})
	connection, err := model.LOG_DB.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(1)
	require.NoError(t, model.MigrateRequestErrorMonitor(model.DB))
	require.NoError(t, authz.SetUserPermissions(user.Id, authz.PermissionsMap{authz.ResourceAudit: {authz.ActionRead: true}}))
	require.NoError(t, authz.ReloadPolicy())
	return securityAuditTestRouter(), user, credential
}

func TestSecurityAuditOverviewCountsAndCoverage(t *testing.T) {
	router, _, credential := securityAuditFixture(t)
	now := common.GetTimestamp()
	// Inside 24h: one successful login, one failed login, one channel update.
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-login-ok", UserId: 7, Username: "alice", ActorRole: common.RoleCommonUser, Category: model.AuditCategoryLogin, Action: "login", Ip: "203.0.113.5", Success: true, Status: http.StatusOK, CreatedAt: now - 3600})
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-login-fail", ActorRole: 0, Category: model.AuditCategoryLogin, Action: "auth.login.failure", Ip: "203.0.113.9", Success: false, Status: http.StatusUnauthorized, CreatedAt: now - 1800})
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-channel", UserId: 1, Username: "root", ActorRole: common.RoleRootUser, Category: model.AuditCategoryOperation, Action: "channel.update", Ip: "203.0.113.5", Success: true, Status: http.StatusOK, CreatedAt: now - 900})
	// Inside 7d but outside 24h.
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-old-security", UserId: 8, Username: "carol", ActorRole: common.RoleAdminUser, Category: model.AuditCategorySecurity, Action: "token.key_view", Ip: "198.51.100.4", Success: true, Status: http.StatusOK, CreatedAt: now - 3*24*3600})
	// Outside 7d: must not contribute.
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-too-old", UserId: 9, Username: "dave", ActorRole: common.RoleAdminUser, Category: model.AuditCategorySecurity, Action: "channel.key_view", Ip: "198.51.100.77", Success: true, CreatedAt: now - 9*24*3600})
	var checkpoints int64
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("event_id = ?", model.AuditChainCheckpointEventId).Count(&checkpoints).Error)
	require.EqualValues(t, 1, checkpoints, "the real writer created one internal checkpoint")
	payload, body := securityAuditQuery(t, router, "/api/security-audit/overview?range=24h", credential)
	require.True(t, payload.Success, body)
	data := payload.Data
	assert.EqualValues(t, "24h", data["range"])
	assert.EqualValues(t, 4, data["total"], "all retained rows in the 7d window, checkpoint excluded")
	last24h := data["last_24h"].(map[string]any)
	assert.EqualValues(t, 3, last24h["total"])
	assert.EqualValues(t, 2, last24h["success"])
	assert.EqualValues(t, 1, last24h["failure"])
	assert.EqualValues(t, 1, data["failed_logins"])
	assert.EqualValues(t, 1, data["high_risk"])
	assert.Equal(t, true, data["chain_ok"], "the overview uses the real stable-key verifier")
	assert.Equal(t, "verified", data["chain_status"])
	coverage := data["coverage"].(map[string]any)
	assert.EqualValues(t, "audit_logs", coverage["failed_logins_source"])
	assert.EqualValues(t, "request_error_monitor_occurrences", coverage["blocked_burst_source"])
	assert.EqualValues(t, "ip", coverage["country_source"])
	assert.EqualValues(t, int64(data["generated_at"].(float64))-7*24*3600, int64(coverage["audit_window_start"].(float64)))

	topIPs := data["top_ips"].([]any)
	require.NotEmpty(t, topIPs)
	first := topIPs[0].(map[string]any)
	assert.EqualValues(t, "203.0.113.5", first["ip"])
	assert.EqualValues(t, 2, first["count"])
	assert.EqualValues(t, 2, first["success_count"])
	assert.EqualValues(t, 0, first["failure_count"])

	categories := data["categories"].([]any)
	require.NotEmpty(t, categories)
	categoryCounts := map[string]int64{}
	for _, item := range categories {
		row := item.(map[string]any)
		categoryCounts[row["category"].(string)] = int64(row["count"].(float64))
	}
	assert.EqualValues(t, 2, categoryCounts[model.AuditCategoryLogin])
	assert.EqualValues(t, 1, categoryCounts[model.AuditCategoryOperation])
	assert.EqualValues(t, 1, categoryCounts[model.AuditCategorySecurity])
	assert.NotContains(t, categoryCounts, "internal")

	recent := data["recent_high_risk"].([]any)
	require.Len(t, recent, 1)
	assert.Equal(t, "evt-login-fail", recent[0].(map[string]any)["event_id"])

	payload, body = securityAuditQuery(t, router, "/api/security-audit/overview?range=7d", credential)
	require.True(t, payload.Success, body)
	assert.EqualValues(t, 1, payload.Data["failed_logins"])

	payload, body = securityAuditQuery(t, router, "/api/security-audit/overview?range=30d", credential)
	assert.False(t, payload.Success, "an unsupported range is rejected, not silently coerced: %s", body)
}

func TestSecurityAuditChainStatusNeverInferred(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ok    bool
		value string
	}{
		{"verified", true, "verified"},
		{"unstable secret", false, "unstable_secret"},
		{"secret changed", false, "secret_changed"},
		{"broken", false, "broken"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router, _, credential := securityAuditFixture(t)
			seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-chain-row", UserId: 1, Username: "root", ActorRole: common.RoleRootUser, Category: model.AuditCategorySecurity, Action: "channel.key_view", Success: true, Content: "original", CreatedAt: common.GetTimestamp() - 60})
			switch tc.name {
			case "unstable secret":
				common.CryptoSecretStable = false
			case "secret changed":
				common.CryptoSecret = "changed-security-audit-events-secret"
			case "broken":
				require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("event_id = ?", "evt-chain-row").Update("content", "tampered").Error)
			}
			verification, err := model.VerifyAuditChain(context.Background())
			require.NoError(t, err)
			require.True(t, verification.Supported)
			require.Equal(t, tc.ok, verification.Verifiable)
			if tc.name == "broken" {
				require.Positive(t, verification.FirstBrokenSeq)
			}
			payload, body := securityAuditQuery(t, router, "/api/security-audit/overview", credential)
			require.True(t, payload.Success, body)
			assert.Equal(t, tc.ok, payload.Data["chain_ok"], "chain_ok must follow the verifier, never the row count")
			assert.Equal(t, tc.value, payload.Data["chain_status"])
		})
	}
}

func TestSecurityAuditAuthenticationEventsAndBursts(t *testing.T) {
	router, _, credential := securityAuditFixture(t)
	now := common.GetTimestamp()
	for i := range 4 {
		seedSecurityAuditLog(t, model.AuditLog{
			EventId: fmt.Sprintf("evt-auth-fail-%d", i), ActorRole: 0,
			Category: model.AuditCategoryLogin, Action: "auth.login.failure", Ip: "198.51.100.20",
			Success: false, Status: http.StatusUnauthorized, CreatedAt: now - int64(600+i*60),
			Other: model.AuditOther{Op: &model.AuditOperation{Action: "auth.login.failure", Params: model.AuditFields{"method": "password", "username": "victim", "failure_reason": "invalid_credentials"}}},
		})
	}
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-auth-ok", UserId: 3, Username: "victim", ActorRole: common.RoleCommonUser, Category: model.AuditCategoryLogin, Action: "login", Ip: "203.0.113.44", Success: true, Status: http.StatusOK, CreatedAt: now - 300})
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-mfa-fail", UserId: 3, Username: "victim", ActorRole: common.RoleCommonUser, Category: model.AuditCategorySecurity, Action: "auth.mfa.failure", Ip: "198.51.100.20", Success: false, Status: http.StatusUnauthorized, CreatedAt: now - 240})

	payload, body := securityAuditQuery(t, router, "/api/security-audit/authentication?range=24h&page_size=50", credential)
	require.True(t, payload.Success, body)
	events := payload.Data["events"].([]any)
	assert.EqualValues(t, 6, payload.Data["total"])
	require.Len(t, events, 6)
	for _, item := range events {
		row := item.(map[string]any)
		assert.NotEmpty(t, row["event_id"], "business identity is the string event_id")
		assert.NotContains(t, row, "id")
		assert.NotEqual(t, model.AuditChainCheckpointEventId, row["event_id"])
	}
	var victimOutcome string
	for _, item := range events {
		row := item.(map[string]any)
		if row["event_id"] == "evt-auth-ok" {
			victimOutcome, _ = row["outcome"].(string)
		}
	}
	assert.Equal(t, "success", victimOutcome)
	bursts := payload.Data["bursts"].([]any)
	require.NotEmpty(t, bursts)
	byIP, byAccount := false, false
	for _, item := range bursts {
		burst := item.(map[string]any)
		require.GreaterOrEqual(t, burst["count"].(float64), float64(3))
		assert.LessOrEqual(t, burst["window_end"].(float64), float64(common.GetTimestamp()))
		assert.Less(t, burst["window_start"].(float64), burst["window_end"].(float64))
		ids := burst["event_ids"].([]any)
		require.GreaterOrEqual(t, len(ids), 3)
		for _, id := range ids {
			assert.IsType(t, "", id, "evidence ids are strings")
		}
		if burst["ip"] == "198.51.100.20" {
			byIP = true
			assert.EqualValues(t, 5, burst["count"])
		}
		if burst["username"] == "victim" {
			byAccount = true
			assert.GreaterOrEqual(t, burst["count"].(float64), float64(4))
		}
	}
	assert.True(t, byIP, "one IP with repeated failures must be aggregated: %s", body)
	assert.True(t, byAccount, "one account with repeated failures must be aggregated")

	payload, body = securityAuditQuery(t, router, "/api/security-audit/authentication?range=24h&outcome=failure&ip=198.51.100.20", credential)
	require.True(t, payload.Success, body)
	assert.EqualValues(t, 5, payload.Data["total"])
	require.Len(t, payload.Data["events"].([]any), 5)

	payload, body = securityAuditQuery(t, router, "/api/security-audit/authentication?range=24h&outcome=success&username=victim", credential)
	require.True(t, payload.Success, body)
	assert.EqualValues(t, 1, payload.Data["total"])

	payload, body = securityAuditQuery(t, router, "/api/security-audit/authentication?range=bogus", credential)
	assert.False(t, payload.Success, body)
}

func TestSecurityAuditSensitiveChangesKindsAndMasking(t *testing.T) {
	router, _, credential := securityAuditFixture(t)
	now := common.GetTimestamp()
	admin := model.AuditAdminInfo{AdminID: 1, AdminUsername: "root", AdminRole: common.RoleRootUser, AuthMethod: "session"}
	for _, tc := range []struct {
		eventID  string
		category string
		action   string
		params   model.AuditFields
		kind     string
		username string
	}{
		{"evt-role", model.AuditCategoryOperation, "user.update", model.AuditFields{"role": common.RoleAdminUser, "username": "promoted", "id": 12}, "role", "root"},
		{"evt-channel-create", model.AuditCategoryOperation, "channel.create", model.AuditFields{"name": "upstream-a", "type": 1}, "channel_key", "ops"},
		{"evt-token-create", model.AuditCategorySecurity, "token.create", model.AuditFields{"name": "ci-token"}, "api_token", "alice"},
		{"evt-key-view", model.AuditCategoryOperation, "channel.key_view", model.AuditFields{"name": "upstream-a", "id": 4}, "key_reveal", "root"},
		{"evt-oauth", model.AuditCategoryOperation, "custom_oauth.update", model.AuditFields{"provider": "corp"}, "oauth", "root"},
		{"evt-retention", model.AuditCategoryOperation, "option.update", model.AuditFields{"key": "audit_log_retention_days", "changed_fields": []string{"audit_log_retention_days"}}, "retention", "root"},
		{"evt-other", model.AuditCategoryOperation, "redemption.create", model.AuditFields{"count": 3}, "other", "root"},
	} {
		seedSecurityAuditLog(t, model.AuditLog{
			EventId: tc.eventID, UserId: 1, Username: tc.username, ActorRole: common.RoleRootUser,
			Category: tc.category, Action: tc.action, Success: true, Status: http.StatusOK, CreatedAt: now - int64(len(tc.eventID)*10),
			Other: model.AuditOther{Op: &model.AuditOperation{Action: tc.action, Params: tc.params}, AdminInfo: &admin},
		})
	}
	secretSettings := model.AuditFields{
		"key":            "oidc_connect",
		"changed_fields": []string{"oidc_connect_client_secret", "oidc_connect_issuer_url"},
		"before":         map[string]any{"oidc_connect_client_secret": "old-secret-value", "oidc_connect_issuer_url": "https://old.example"},
		"after":          map[string]any{"oidc_connect_client_secret": "new-secret-value", "oidc_connect_issuer_url": "https://new.example"},
	}
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-settings", UserId: 1, Username: "root", ActorRole: common.RoleRootUser, Category: model.AuditCategoryOperation, Action: "option.update", Success: true, CreatedAt: now - 5, Other: model.AuditOther{Op: &model.AuditOperation{Action: "option.update", Params: secretSettings}, AdminInfo: &admin}})

	payload, body := securityAuditQuery(t, router, "/api/security-audit/sensitive-changes?page_size=50", credential)
	require.True(t, payload.Success, body)
	changes := payload.Data["changes"].([]any)
	require.NotEmpty(t, changes)
	assert.EqualValues(t, 8, payload.Data["total"])
	assert.NotContains(t, body, "old-secret-value", "a secret value never reaches the projection")
	assert.NotContains(t, body, "new-secret-value")
	gotKinds := map[string]string{}
	settingsSecretFlags := map[string]bool{}
	for _, item := range changes {
		change := item.(map[string]any)
		eventID := change["event_id"].(string)
		gotKinds[eventID] = change["kind"].(string)
		if eventID == "evt-settings" {
			require.NotContains(t, body, "old-secret-value")
			settings, _ := change["changed_settings"].([]any)
			require.NotEmpty(t, settings)
			for _, entry := range settings {
				setting := entry.(map[string]any)
				key := setting["key"].(string)
				settingsSecretFlags[key] = setting["secret"].(bool)
				if key == "oidc_connect_client_secret" {
					assert.Nil(t, setting["before"])
					assert.Nil(t, setting["after"])
				}
				if key == "oidc_connect_issuer_url" {
					assert.Equal(t, "https://old.example", setting["before"])
					assert.Equal(t, "https://new.example", setting["after"])
				}
			}
		}
	}
	assert.Equal(t, "role", gotKinds["evt-role"])
	assert.Equal(t, "channel_key", gotKinds["evt-channel-create"])
	assert.Equal(t, "api_token", gotKinds["evt-token-create"])
	assert.Equal(t, "key_reveal", gotKinds["evt-key-view"])
	assert.Equal(t, "oauth", gotKinds["evt-oauth"])
	assert.Equal(t, "retention", gotKinds["evt-retention"])
	assert.Equal(t, "other", gotKinds["evt-other"])
	assert.True(t, settingsSecretFlags["oidc_connect_client_secret"], "secret settings are flagged, not disclosed")
	assert.False(t, settingsSecretFlags["oidc_connect_issuer_url"])

	for _, kind := range []string{"role", "channel_key", "api_token", "key_reveal", "oauth", "retention", "other"} {
		filtered, filterBody := securityAuditQuery(t, router, "/api/security-audit/sensitive-changes?kind="+kind, credential)
		require.True(t, filtered.Success, filterBody)
		items := filtered.Data["changes"].([]any)
		require.NotEmpty(t, items, "kind filter must retain its own rows: %s", kind)
		for _, item := range items {
			assert.Equal(t, kind, item.(map[string]any)["kind"])
		}
	}
	payload, body = securityAuditQuery(t, router, "/api/security-audit/sensitive-changes?kind=not-a-kind", credential)
	assert.False(t, payload.Success, body)

	payload, body = securityAuditQuery(t, router, "/api/security-audit/sensitive-changes?actor_username=alice", credential)
	require.True(t, payload.Success, body)
	assert.EqualValues(t, 1, payload.Data["total"])
}

func TestSecurityAuditAnomaliesLinkRealEvidence(t *testing.T) {
	router, _, credential := securityAuditFixture(t)
	now := common.GetTimestamp()
	// Admin account with an old login from one address, then a login from a new one.
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-old-ip", UserId: 5, Username: "erin", ActorRole: common.RoleAdminUser, Category: model.AuditCategoryLogin, Action: "login", Ip: "192.0.2.10", Success: true, CreatedAt: now - 20*24*3600})
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-new-ip", UserId: 5, Username: "erin", ActorRole: common.RoleAdminUser, Category: model.AuditCategoryLogin, Action: "login", Ip: "192.0.2.99", Success: true, CreatedAt: now - 3600})
	// Rejected dashboard credential from one IP.
	for i := range 5 {
		seedSecurityAuditLog(t, model.AuditLog{EventId: fmt.Sprintf("evt-403-%d", i), UserId: 6, Username: "frank", ActorRole: common.RoleCommonUser, Category: model.AuditCategoryAccessToken, Action: "generic", Ip: "198.51.100.66", Success: false, Status: http.StatusForbidden, TokenRef: strings.Repeat("a", 64), CreatedAt: now - int64(300+i*30)})
	}
	// A token used from an address never seen for it before.
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-token-old", UserId: 6, Username: "frank", ActorRole: common.RoleCommonUser, Category: model.AuditCategoryAccessToken, AuthMethod: "access_token", TokenRef: strings.Repeat("b", 64), Ip: "192.0.2.30", Success: true, CreatedAt: now - 10*24*3600})
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-token-new", UserId: 6, Username: "frank", ActorRole: common.RoleCommonUser, Category: model.AuditCategoryAccessToken, AuthMethod: "access_token", TokenRef: strings.Repeat("b", 64), Ip: "192.0.2.77", Success: true, CreatedAt: now - 600})
	// Blocked-word and rate-limit rejections live in the existing request error
	// monitor; the audit rows carrying the same request_id are the evidence link.
	blockedRequestIDs := make([]string, 0, 5)
	for i := range 5 {
		requestID := common.NewRequestId()
		blockedRequestIDs = append(blockedRequestIDs, requestID)
		seedSecurityAuditLog(t, model.AuditLog{EventId: fmt.Sprintf("evt-blocked-%d", i), UserId: 6, Username: "frank", ActorRole: common.RoleCommonUser, Category: model.AuditCategoryAccessToken, Action: "generic", Ip: "198.51.100.66", Success: false, Status: http.StatusForbidden, RequestId: requestID, CreatedAt: now - int64(200+i*20)})
		_, err := model.RecordRequestErrorMonitor(context.Background(), model.DB, model.RequestErrorMonitorInput{
			Correlation: fmt.Sprintf("mon-%032d", i+1), RequestID: requestID, Category: "invalid_request",
			StatusCode: http.StatusForbidden, Code: "sensitive_words_detected", Protocol: "openai", Phase: "ingress",
		})
		require.NoError(t, err)
	}
	for i := range 5 {
		requestID := common.NewRequestId()
		seedSecurityAuditLog(t, model.AuditLog{EventId: fmt.Sprintf("evt-rate-%d", i), UserId: 6, Username: "frank", ActorRole: common.RoleCommonUser, Category: model.AuditCategoryAccessToken, Action: "generic", Ip: "198.51.100.67", Success: false, Status: http.StatusTooManyRequests, RequestId: requestID, CreatedAt: now - int64(100+i*10)})
		_, err := model.RecordRequestErrorMonitor(context.Background(), model.DB, model.RequestErrorMonitorInput{
			Correlation: fmt.Sprintf("mon-%032d", i+101), RequestID: requestID, Category: "rate_limit",
			StatusCode: http.StatusTooManyRequests, Code: "rate_limit", Protocol: "openai", Phase: "ingress",
		})
		require.NoError(t, err)
	}

	payload, body := securityAuditQuery(t, router, "/api/security-audit/anomalies?range=30d", credential)
	require.True(t, payload.Success, body)
	require.NotNil(t, payload.Data["generated_at"])
	items := payload.Data["items"].([]any)
	require.NotEmpty(t, items, body)
	kinds := map[string]map[string]any{}
	var newIP map[string]any
	firstObservedIP := false
	for _, item := range items {
		anomaly := item.(map[string]any)
		kind := anomaly["kind"].(string)
		kinds[kind] = anomaly
		if kind == "new_ip_login" {
			for _, eventID := range anomaly["evidence_event_ids"].([]any) {
				if eventID == "evt-new-ip" {
					newIP = anomaly
				}
				if eventID == "evt-old-ip" {
					firstObservedIP = true
				}
			}
		}
		assert.Equal(t, "open", anomaly["status"])
		assert.Contains(t, []string{"low", "medium", "high", "critical"}, anomaly["severity"])
		assert.LessOrEqual(t, anomaly["last_seen"].(float64), payload.Data["generated_at"].(float64))
		assert.LessOrEqual(t, anomaly["first_seen"].(float64), anomaly["last_seen"].(float64))
		evidence := anomaly["evidence_event_ids"].([]any)
		require.NotEmpty(t, evidence, "every anomaly must link the rows it was derived from")
		for _, id := range evidence {
			assert.IsType(t, "", id)
			rows, total, err := model.QuerySecurityAuditRows(context.Background(), model.SecurityAuditEventQuery{EventID: id.(string), PageSize: 1})
			require.NoError(t, err, "every evidence id must resolve to a stored audit row")
			require.EqualValues(t, 1, total)
			require.Len(t, rows, 1)
		}
		assert.NotEmpty(t, anomaly["subject"])
		assert.NotEmpty(t, anomaly["summary"])
	}
	require.NotNil(t, newIP, "unseen-address admin login must be reported: %s", body)
	assert.True(t, firstObservedIP, "the first observed administrator address is unseen and is reported")
	assert.EqualValues(t, "erin", newIP["username"])
	assert.Contains(t, newIP["evidence_event_ids"], "evt-new-ip")
	assert.NotContains(t, newIP["evidence_event_ids"], "evt-old-ip")
	assert.Equal(t, "high", newIP["severity"])

	burst, ok := kinds["admin_403_burst"]
	require.True(t, ok, "repeated 401/403 from one address must be reported")
	assert.EqualValues(t, 10, burst["count"], "all 401/403 events from this IP contribute, including blocked requests")
	assert.Equal(t, "198.51.100.66", burst["ip"])

	tokenIP, ok := kinds["token_new_ip"]
	require.True(t, ok, "token first use from a new address must be reported")
	assert.Contains(t, tokenIP["evidence_event_ids"], "evt-token-new")

	blocked, ok := kinds["blocked_burst"]
	require.True(t, ok, "a blocked-word rejection burst must be reported")
	assert.GreaterOrEqual(t, blocked["count"].(float64), float64(5))
	linkedRequestIDs := map[string]bool{}
	for _, id := range blocked["request_ids"].([]any) {
		linkedRequestIDs[id.(string)] = true
	}
	for _, id := range blockedRequestIDs {
		assert.True(t, linkedRequestIDs[id], "underlying diagnostics are linked by request id")
	}
	blockedEvidence := map[string]bool{}
	for _, id := range blocked["evidence_event_ids"].([]any) {
		blockedEvidence[id.(string)] = true
	}
	assert.True(t, blockedEvidence["evt-blocked-0"])

	rate, ok := kinds["rate_limit_burst"]
	require.True(t, ok, "a rate-limit rejection burst must be reported")
	assert.Contains(t, rate["evidence_event_ids"], "evt-rate-0")
}

func TestSecurityAuditReadAuthorizationAndReadOnly(t *testing.T) {
	router, user, credential := securityAuditFixture(t, common.RoleAdminUser)
	now := common.GetTimestamp()
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-hidden-root", UserId: 1, Username: "root", ActorRole: common.RoleRootUser, Category: model.AuditCategorySecurity, Action: "channel.key_view", Success: true, CreatedAt: now - 60})
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-hidden-unknown", ActorRole: 0, Category: model.AuditCategoryLogin, Action: "auth.login.failure", Success: false, CreatedAt: now - 60})
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-visible-admin", UserId: user.Id, Username: user.Username, ActorRole: common.RoleAdminUser, Category: model.AuditCategorySecurity, Action: "channel.key_view", Success: true, CreatedAt: now - 60})
	seedSecurityAuditLog(t, model.AuditLog{EventId: "evt-visible-common", UserId: 9, Username: "common-user", ActorRole: common.RoleCommonUser, Category: model.AuditCategoryLogin, Action: "login", Success: true, CreatedAt: now - 60})
	before, _, err := model.QuerySecurityAuditRows(context.Background(), model.SecurityAuditEventQuery{PageSize: 100})
	require.NoError(t, err)

	for _, path := range []string{"/api/security-audit/overview", "/api/security-audit/authentication", "/api/security-audit/sensitive-changes", "/api/security-audit/anomalies"} {
		payload, body := securityAuditQuery(t, router, path, credential)
		require.True(t, payload.Success, body)
		assert.Equal(t, http.StatusOK, payload.Status, body)
		assert.NotContains(t, body, "evt-hidden-root", "audit:read does not expose root events to an administrator")
		assert.NotContains(t, body, "evt-hidden-unknown", "unknown-actor events remain root-only")
		if path == "/api/security-audit/overview" {
			assert.EqualValues(t, 2, payload.Data["total"], "aggregate counts follow the same actor-role visibility")
			assert.EqualValues(t, 0, payload.Data["failed_logins"])
		}
		if path == "/api/security-audit/authentication" {
			assert.EqualValues(t, 1, payload.Data["total"])
		}
	}
	after, _, err := model.QuerySecurityAuditRows(context.Background(), model.SecurityAuditEventQuery{PageSize: 100})
	require.NoError(t, err)
	require.Len(t, after, len(before), "these endpoints are read-only and must never create audit rows")

	require.NoError(t, authz.SetUserPermissions(user.Id, authz.PermissionsMap{authz.ResourceAudit: {authz.ActionRead: false}}))
	require.NoError(t, authz.ReloadPolicy())
	for _, path := range []string{"/api/security-audit/overview", "/api/security-audit/authentication", "/api/security-audit/sensitive-changes", "/api/security-audit/anomalies"} {
		payload, body := securityAuditQuery(t, router, path, credential)
		assert.False(t, payload.Success, "audit:read is required for %s: %s", path, body)
		assert.Equal(t, http.StatusForbidden, payload.Status, body)
	}
}

func TestSecurityAuditHistoricalProjectionAndAuthenticationChanges(t *testing.T) {
	for _, role := range []int{common.RoleAdminUser, common.RoleRootUser} {
		t.Run(fmt.Sprintf("role=%d", role), func(t *testing.T) {
			router, _, credential := securityAuditFixture(t, role)
			now := common.GetTimestamp()
			for _, action := range []string{"user.password_change", "user.2fa_enable", "user.passkey_register"} {
				entry := model.AuditLog{EventId: "legacy-" + action, UserId: 8, Username: "legacy-user", ActorRole: common.RoleCommonUser, Category: model.AuditCategorySecurity, Action: action, Success: false, CreatedAt: now - 60,
					Content: "password=legacy-password-canary", Other: model.AuditOther{Op: &model.AuditOperation{Action: action, Params: model.AuditFields{"password": "legacy-password-canary"}}, RootInfo: model.AuditFields{"internal_note": "root-only-canary"}}}
				// Direct creation represents rows predating write-time redaction.
				require.NoError(t, model.LOG_DB.Create(&entry).Error)
			}
			payload, body := securityAuditQuery(t, router, "/api/security-audit/authentication?range=24h", credential)
			require.True(t, payload.Success, body)
			assert.EqualValues(t, 3, payload.Data["total"])
			assert.NotContains(t, body, "legacy-password-canary")
			if role < common.RoleRootUser {
				assert.NotContains(t, body, "root-only-canary")
			}
			payload, body = securityAuditQuery(t, router, "/api/security-audit/overview", credential)
			require.True(t, payload.Success, body)
			assert.NotContains(t, body, "legacy-password-canary")
			if role < common.RoleRootUser {
				assert.NotContains(t, body, "root-only-canary")
			}
		})
	}

	t.Run("current and legacy settings diff", func(t *testing.T) {
		router, _, credential := securityAuditFixture(t)
		for _, tc := range []struct {
			eventID string
			params  model.AuditFields
		}{
			{"legacy-diff", model.AuditFields{"changed_fields": []string{"max_limit"}, "before": map[string]any{"max_limit": json.Number("9007199254740993")}, "after": map[string]any{"max_limit": json.Number("9007199254740995")}}},
			{"current-diff", model.AuditFields{"changed_settings": []map[string]any{{"key": "max_limit", "before": "9007199254740993", "after": "9007199254740995", "secret": false}, {"key": "proxy_key", "before": "old-secret-canary", "after": "new-secret-canary", "secret": true}}}},
		} {
			entry := model.AuditLog{EventId: tc.eventID, ActorRole: common.RoleAdminUser, Category: model.AuditCategoryOperation, Action: "option.update", Success: true, CreatedAt: common.GetTimestamp() - 60, Other: model.AuditOther{Op: &model.AuditOperation{Action: "option.update", Params: tc.params}}}
			require.NoError(t, model.LOG_DB.Create(&entry).Error)
		}
		payload, body := securityAuditQuery(t, router, "/api/security-audit/sensitive-changes", credential)
		require.True(t, payload.Success, body)
		assert.NotContains(t, body, "old-secret-canary")
		assert.NotContains(t, body, "new-secret-canary")
		items := payload.Data["changes"].([]any)
		require.Len(t, items, 2)
		for _, item := range items {
			changes := item.(map[string]any)["changed_settings"].([]any)
			var large map[string]any
			for _, change := range changes {
				value := change.(map[string]any)
				if value["key"] == "max_limit" {
					large = value
				}
				if value["key"] == "proxy_key" {
					assert.Nil(t, value["before"])
					assert.Nil(t, value["after"])
				}
			}
			require.NotNil(t, large)
			assert.Equal(t, "9007199254740993", large["before"])
			assert.Equal(t, "9007199254740995", large["after"])
		}
	})
}

func TestSecurityAuditDiagnosticBurstsRespectViewer(t *testing.T) {
	router, user, credential := securityAuditFixture(t, common.RoleAdminUser)
	for i := range 6 {
		requestID := common.NewRequestId()
		role := common.RoleRootUser
		if i == 0 {
			role = common.RoleAdminUser
		}
		seedSecurityAuditLog(t, model.AuditLog{EventId: fmt.Sprintf("diagnostic-%d", i), ActorRole: role, Category: model.AuditCategoryAccessToken, RequestId: requestID, CreatedAt: common.GetTimestamp() - 60})
		_, err := model.RecordRequestErrorMonitor(context.Background(), model.DB, model.RequestErrorMonitorInput{Correlation: fmt.Sprintf("mon-%032d", i+700), RequestID: requestID, Category: "rate_limit", Code: "rate_limit", StatusCode: http.StatusTooManyRequests, Protocol: "openai", Phase: "ingress"})
		require.NoError(t, err)
	}
	payload, body := securityAuditQuery(t, router, "/api/security-audit/anomalies", credential)
	require.True(t, payload.Success, body)
	assert.Empty(t, payload.Data["items"], "one visible request is below the burst threshold; hidden root requests cannot create a burst")
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	payload, body = securityAuditQuery(t, router, "/api/security-audit/anomalies", credential)
	require.True(t, payload.Success, body)
	require.Len(t, payload.Data["items"].([]any), 1)
	assert.EqualValues(t, 6, payload.Data["items"].([]any)[0].(map[string]any)["count"])
}

func TestSecurityAuditDatabaseMatrix(t *testing.T) {
	cases := []struct{ name, env string }{
		{"sqlite", ""}, {"mysql", "AUDIT_MYSQL_DSN"}, {"postgres", "AUDIT_POSTGRES_DSN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env + " is not configured")
			}
			previousDB, previousLogDB := model.DB, model.LOG_DB
			previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
			previousSecret, previousStable := common.CryptoSecret, common.CryptoSecretStable
			t.Cleanup(func() {
				model.DB, model.LOG_DB = previousDB, previousLogDB
				common.SetDatabaseTypes(previousMain, previousLog)
				common.CryptoSecret, common.CryptoSecretStable = previousSecret, previousStable
			})
			db, _ := newAuditTestDatabase(t, tc.name, dsn)
			model.DB, model.LOG_DB = db, db
			common.SetDatabaseTypes(securityAuditDatabaseType(tc.name), securityAuditDatabaseType(tc.name))
			common.CryptoSecret, common.CryptoSecretStable = "security-audit-events-matrix-secret", true
			require.NoError(t, model.MigrateAuditLogs())
			require.NoError(t, model.MigrateRequestErrorMonitor(db))
			now := common.GetTimestamp()
			seedSecurityAuditLog(t, model.AuditLog{EventId: "matrix-ok", UserId: 1, Username: "owner", ActorRole: common.RoleAdminUser, Category: model.AuditCategoryLogin, Action: "login", Ip: "203.0.113.7", Success: true, CreatedAt: now - 600})
			seedSecurityAuditLog(t, model.AuditLog{EventId: "matrix-fail", ActorRole: 0, Category: model.AuditCategoryLogin, Action: "auth.login.failure", Ip: "203.0.113.7", Success: false, CreatedAt: now - 300})
			seedSecurityAuditLog(t, model.AuditLog{EventId: "matrix-old", UserId: 1, Username: "owner", ActorRole: common.RoleAdminUser, Category: model.AuditCategorySecurity, Action: "channel.key_view", Success: true, CreatedAt: now - 10*24*3600})
			// Query behavior is this slice's contract. Fresh/released schema
			// upgrade verification belongs to the core migration matrix.
			for range 2 {
				require.NoError(t, model.MigrateAuditLogs())
				require.NoError(t, model.MigrateRequestErrorMonitor(db))
				overview, err := model.GetSecurityAuditOverview(context.Background(), now, model.SecurityAuditRange24h)
				require.NoError(t, err)
				assert.EqualValues(t, 2, overview.Total, "the 7d total excludes the older row and checkpoint")
				assert.EqualValues(t, 2, overview.Last24h.Total)
				assert.EqualValues(t, 1, overview.Last24h.Failure)
				assert.EqualValues(t, 1, overview.FailedLogins)
				require.NotEmpty(t, overview.TopIPs)
				assert.Equal(t, "203.0.113.7", overview.TopIPs[0].IP)
				assert.EqualValues(t, 2, overview.TopIPs[0].Count)
				rows, total, err := model.QuerySecurityAuditRows(context.Background(), model.SecurityAuditEventQuery{Category: model.AuditCategoryLogin, PageSize: 10})
				require.NoError(t, err)
				assert.EqualValues(t, 2, total)
				require.Len(t, rows, 2)
				assert.Equal(t, "matrix-fail", rows[0].EventId, "newest first")
			}
			var stored, checkpoints int64
			require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("event_id = ?", "matrix-ok").Count(&stored).Error)
			assert.EqualValues(t, 1, stored, "repeated migrations preserve business rows")
			require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("event_id = ?", model.AuditChainCheckpointEventId).Count(&checkpoints).Error)
			assert.EqualValues(t, 1, checkpoints)
		})
	}
}

func securityAuditDatabaseType(kind string) common.DatabaseType {
	switch kind {
	case "mysql":
		return common.DatabaseTypeMySQL
	case "postgres":
		return common.DatabaseTypePostgreSQL
	default:
		return common.DatabaseTypeSQLite
	}
}

// TestSecurityAuditAuthWritersCoverMissingEvents proves the B2 writers emit
// redacted rows for failed logins, failed MFA, failed passkey, session
// revocation and logout, and that a failed login does not reveal whether the
// account exists.
func TestSecurityAuditAuthWritersCoverMissingEvents(t *testing.T) {
	setupAccessTokenAudit(t)
	previousPasswordLogin, previousEncryption := common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled
	previousLoginPolicy := common.LoginVerificationRequiredEnabled
	previousPasskey := *system_setting.GetPasskeySettings()
	common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled = true, false
	common.LoginVerificationRequiredEnabled = true
	*system_setting.GetPasskeySettings() = system_setting.PasskeySettings{Enabled: true, RPID: "example.com", Origins: "https://example.com", RPDisplayName: "new-api"}
	t.Cleanup(func() {
		common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled = previousPasswordLogin, previousEncryption
		common.LoginVerificationRequiredEnabled = previousLoginPolicy
		*system_setting.GetPasskeySettings() = previousPasskey
	})
	require.NoError(t, model.MigrateRequestErrorMonitor(model.DB))
	hashed, err := common.Password2Hash("correct-password")
	require.NoError(t, err)
	user := &model.User{Username: "writer-target", Password: hashed, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "writer-aff"}
	require.NoError(t, model.DB.Create(user).Error)

	router := gin.New()
	router.Use(middleware.RequestId())
	router.POST("/api/user/login", Login)
	router.POST("/api/user/login/2fa", Verify2FALogin)
	router.POST("/api/user/login/passkey/finish", LoginPasskeyFinish)
	router.POST("/api/user/auth/logout", middleware.UserAuth(), AuthLogout)

	login := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/user/login", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.RemoteAddr = "198.51.100.31:5555"
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}
	failed := login(`{"username":"writer-target","password":"wrong-password-value"}`)
	require.Contains(t, failed.Body.String(), `"success":false`)
	drainControllerAuditOutbox(t)
	rows, total, err := model.QuerySecurityAuditRows(context.Background(), model.SecurityAuditEventQuery{Action: "auth.login.failure", PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 1, total, "one failed login must leave exactly one failure event")
	require.Len(t, rows, 1)
	assert.Equal(t, "198.51.100.31", rows[0].Ip)
	assert.False(t, rows[0].Success)
	assert.Equal(t, model.AuditCategoryLogin, rows[0].Category, "failed password sign-ins contribute to the login overview")
	assert.Equal(t, 0, rows[0].ActorRole, "an unauthenticated failure is never attributed the victim's role")
	encoded, err := common.Marshal(rows[0])
	require.NoError(t, err)
	for _, secret := range []string{"wrong-password-value", "correct-password", hashed} {
		assert.NotContains(t, string(encoded), secret)
	}

	// Unknown account: the response stays identical, so no account enumeration.
	unknown := login(`{"username":"no-such-account","password":"another-wrong-value"}`)
	require.Equal(t, failed.Body.String(), unknown.Body.String(), "failure responses must not reveal account existence")
	drainControllerAuditOutbox(t)
	_, total, err = model.QuerySecurityAuditRows(context.Background(), model.SecurityAuditEventQuery{Action: "auth.login.failure", PageSize: 10})
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)

	// A valid primary-authenticated flow reaches factor verification. The
	// deliberately invalid-length code can never coincide with a real TOTP.
	require.NoError(t, model.DB.Create(&model.TwoFA{UserId: user.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
	mfaChallenge, err := service.StartLoginVerification(user, "password", nil)
	require.NoError(t, err)
	mfaBody, err := common.Marshal(map[string]string{"flow_token": mfaChallenge.FlowToken, "code": "1234567"})
	require.NoError(t, err)
	mfaRequest := httptest.NewRequest(http.MethodPost, "/api/user/login/2fa", strings.NewReader(string(mfaBody)))
	mfaRequest.Header.Set("Content-Type", "application/json")
	mfaRequest.RemoteAddr = "198.51.100.32:5555"
	mfaResponse := httptest.NewRecorder()
	router.ServeHTTP(mfaResponse, mfaRequest)
	require.Contains(t, mfaResponse.Body.String(), `"success":false`)
	drainControllerAuditOutbox(t)
	mfaRows, mfaTotal, err := model.QuerySecurityAuditRows(context.Background(), model.SecurityAuditEventQuery{Action: "auth.mfa.failure", PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 1, mfaTotal)
	require.Len(t, mfaRows, 1)
	encoded, err = common.Marshal(mfaRows[0])
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "1234567")
	assert.NotContains(t, string(encoded), mfaChallenge.FlowToken)

	// A complete WebAuthn assertion with a different challenge reaches the
	// actual ceremony validation and fails without issuing a session.
	key := newSecurityLoginPasskey(t, user.Id)
	passkeyChallenge, err := service.StartLoginVerification(user, "password", nil)
	require.NoError(t, err)
	passkeyToken, challenge := beginSecurityLoginPasskey(t, passkeyChallenge.FlowToken)
	assertion := securityPasskeyResponse(t, key, challenge+"different", false, 0)
	passkeyBody, err := common.Marshal(map[string]any{"flow_token": passkeyChallenge.FlowToken, "passkey_flow_token": passkeyToken, "credential": assertion})
	require.NoError(t, err)
	passkeyRequest := httptest.NewRequest(http.MethodPost, "https://example.com/api/user/login/passkey/finish", strings.NewReader(string(passkeyBody)))
	passkeyRequest.Header.Set("Content-Type", "application/json")
	passkeyRequest.Header.Set("Origin", "https://example.com")
	passkeyRequest.RemoteAddr = "198.51.100.33:5555"
	passkeyResponse := httptest.NewRecorder()
	router.ServeHTTP(passkeyResponse, passkeyRequest)
	require.Contains(t, passkeyResponse.Body.String(), `"success":false`)
	assert.Empty(t, passkeyResponse.Header().Values("Set-Cookie"))
	drainControllerAuditOutbox(t)
	passkeyRows, passkeyTotal, err := model.QuerySecurityAuditRows(context.Background(), model.SecurityAuditEventQuery{Action: "auth.passkey.failure", PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 1, passkeyTotal)
	require.Len(t, passkeyRows, 1)
	encoded, err = common.Marshal(passkeyRows[0])
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), passkeyChallenge.FlowToken)
	assert.NotContains(t, string(encoded), passkeyToken)
	assert.NotContains(t, string(encoded), string(assertion))

	// Session logout by the account owner through a real browser session token.
	session := &model.UserSession{SID: "writer-session", UserID: user.Id, Version: 1, UserAuthVersion: 1, Status: model.UserSessionStatusActive, RefreshHash: "placeholder", LoginMethod: "password", LastActiveAt: common.GetTimestamp(), ExpiresAt: common.GetTimestamp() + 3600}
	require.NoError(t, model.CreateUserSession(session))
	accessToken, _, err := service.IssueAccessToken(service.AuthIdentity{UserID: user.Id, SessionID: session.SID, UserAuthVersion: 1, SessionVersion: 1})
	require.NoError(t, err)
	logout := httptest.NewRequest(http.MethodPost, "/api/user/auth/logout", nil)
	logout.Header.Set("Authorization", "Bearer "+accessToken)
	logout.Header.Set("X-Auth-Session", session.SID)
	logout.RemoteAddr = "198.51.100.34:5555"
	logoutResponse := httptest.NewRecorder()
	router.ServeHTTP(logoutResponse, logout)
	require.Contains(t, logoutResponse.Body.String(), `"success":true`, logoutResponse.Body.String())
	drainControllerAuditOutbox(t)
	_, revokeTotal, err := model.QuerySecurityAuditRows(context.Background(), model.SecurityAuditEventQuery{Action: "auth.session_logout", PageSize: 10})
	require.NoError(t, err)
	assert.EqualValues(t, 1, revokeTotal, "a session logout must be recorded as a security event")
}
