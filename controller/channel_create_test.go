package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelCreateTest(t *testing.T) int {
	t.Helper()
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster, previousCache, previousRedis, previousSQLite := common.IsMasterNode, common.MemoryCacheEnabled, common.RedisEnabled, common.SQLitePath
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousType, previousLogType)
		common.IsMasterNode, common.MemoryCacheEnabled, common.RedisEnabled, common.SQLitePath = previousMaster, previousCache, previousRedis, previousSQLite
	})
	t.Setenv("SQL_DSN", os.Getenv("TEST_CHANNEL_SQL_DSN"))
	t.Setenv("LOG_SQL_DSN", "")
	common.IsMasterNode, common.MemoryCacheEnabled, common.RedisEnabled = false, false, false
	common.SQLitePath = common.SQLiteDSN(filepath.Join(t.TempDir(), "channel.db"))
	// A follower requires the activation marker table to exist, even when
	// enforcement is disabled. Initialize that production startup prerequisite.
	var seed *gorm.DB
	if dsn := os.Getenv("TEST_CHANNEL_SQL_DSN"); dsn != "" {
		kind := "mysql"
		if strings.HasPrefix(dsn, "postgres") {
			kind = "postgres"
		}
		// Listing totals and atomic-write assertions require an empty database,
		// not the service database used by earlier focused cases and CI steps.
		var isolatedDSN string
		seed, isolatedDSN = newAuditTestDatabase(t, kind, dsn)
		t.Setenv("SQL_DSN", isolatedDSN)
	} else {
		var err error
		seed, err = gorm.Open(sqlite.Open(common.SQLitePath), &gorm.Config{})
		require.NoError(t, err)
	}
	seedSQL, err := seed.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, seedSQL.Close()) })
	require.NoError(t, seed.AutoMigrate(&model.Option{}))
	testutil.MigrateUsageStatisticsForTestDatabase(t, seed)
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	require.NoError(t, seed.Where(map[string]any{"key": "internal.channel_budget.active_v1"}).Delete(&model.Option{}).Error)
	require.NoError(t, seedSQL.Close())
	t.Cleanup(func() {
		if model.DB != nil && model.DB != previousDB && model.DB != previousLogDB {
			assert.NoError(t, service.FlushChannelCapacityDrains(context.Background()))
			pool, err := model.DB.DB()
			if assert.NoError(t, err) {
				assert.NoError(t, pool.Close())
			}
		}
	})
	require.NoError(t, model.InitDB())
	database := model.DB
	model.LOG_DB = database
	common.SetLogDatabaseType(common.MainDatabaseType())
	require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.ModelChannelPriority{}, &model.ModelKeyRoute{}, &model.Ability{}, &model.User{}, &model.UserSession{}, &model.SessionSigningKeyEpoch{}, &model.Log{}, &model.QuotaData{}, &model.AuditLog{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.AuditEventOutbox{}, &model.ChannelBudgetAccount{}, &model.ChannelBudgetReservation{}, &model.ChannelBudgetReservationItem{}, &model.ChannelBudgetOperation{}, &model.Task{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.ChannelModelFingerprint{}, &model.EgressEndpoint{}, &model.EgressGroup{}, &model.EgressGroupMember{}))
	root := &model.User{Username: "channel-create-review-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, database.Create(root).Error)
	t.Cleanup(func() { require.NoError(t, database.Unscoped().Delete(root).Error) })
	versionQuery := "SELECT VERSION()"
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		versionQuery = "SELECT sqlite_version()"
	}
	var version string
	require.NoError(t, database.Raw(versionQuery).Scan(&version).Error)
	t.Logf("database=%s version=%s", common.MainDatabaseType(), version)
	return root.Id
}

func setupChannelPoolRootSession(t *testing.T, rootID int) string {
	t.Helper()
	previousSecret := common.SessionSecret
	common.SessionSecret = "channel-pool-session-test-secret"
	t.Setenv("SESSION_SECRET", common.SessionSecret)
	t.Setenv("CRYPTO_SECRET", "channel-pool-crypto-test-secret")
	t.Cleanup(func() { common.SessionSecret = previousSecret })
	require.NoError(t, model.DB.AutoMigrate(&model.Account{}, &model.UserSession{}, &model.SessionSigningKeyEpoch{}, &model.SystemInstance{}, &model.UserAccessToken{}))
	testutil.PrepareSessionSigningKey(t, model.DB)
	bundle, err := service.CreateLoginSession(rootID, "password", "192.0.2.10", "channel-account-pool-test")
	require.NoError(t, err)
	return bundle.AccessToken
}

const channelPoolTestPath = "/api/channel/account-pool-test/"

func channelWriteRequestWithSession(t *testing.T, method, body, accessToken string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	path := channelPoolTestPath
	permission := authz.ChannelSensitiveWrite
	if method == http.MethodPut {
		permission = authz.ChannelWrite
	}
	router := gin.New()
	if method == http.MethodPost {
		router.POST(path, middleware.AdminAuth(), middleware.RequirePermission(permission), AddChannel)
	} else {
		router.PUT(path, middleware.AdminAuth(), middleware.RequirePermission(permission), UpdateChannel)
	}
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if accessToken != "" {
		request.Header.Set("Authorization", "Bearer "+accessToken)
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

func TestChannelAccountPoolWritesRequireRootSessionAndPreserveLockedSetting(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	middleware.DeclareAccessTokenPermissionRoute(http.MethodPost, channelPoolTestPath, authz.ChannelSensitiveWrite)
	middleware.DeclareAccessTokenPermissionRoute(http.MethodPut, channelPoolTestPath, authz.ChannelWrite)
	rootToken := setupChannelPoolRootSession(t, rootID)
	rootPAT, _ := createScopedAccessToken(t, rootID, 0,
		service.AccessTokenScopeOf(authz.ChannelWrite), service.AccessTokenScopeOf(authz.ChannelSensitiveWrite))
	credentials := map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-pool-access-token"`)}
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("pool-session-account"), Platform: common.GetPointer("anthropic"),
		Type: common.GetPointer("oauth"), Credentials: credentials,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(account).Error) })
	makeSetting := func(pool string) string { return `{"account_pool":` + pool + `}` }
	initialPool := fmt.Sprintf(`{"platform":"anthropic","account_ids":[%d]}`, account.Id)
	initialSetting := makeSetting(initialPool)
	createRequest, err := common.Marshal(AddChannelRequest{Mode: "single", Channel: &model.Channel{
		Name: "account-pool-root-session-create", Type: constant.ChannelTypeOpenAI, Key: "sk-account-pool-create",
		Models: "pool-model", Group: "default", Setting: common.GetPointer(initialSetting),
	}})
	require.NoError(t, err)
	deniedCreate := channelWriteRequestWithSession(t, http.MethodPost, string(createRequest), rootPAT)
	assert.Equal(t, http.StatusForbidden, deniedCreate.Code, deniedCreate.Body.String())

	created := channelWriteRequestWithSession(t, http.MethodPost, string(createRequest), rootToken)
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())
	var createResult struct {
		Success bool `json:"success"`
		Data    struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(created.Body.Bytes(), &createResult))
	require.True(t, createResult.Success, created.Body.String())
	channelID := createResult.Data.ID
	require.Positive(t, channelID)
	t.Cleanup(func() {
		_, err := model.BatchDeleteChannels([]int{channelID})
		require.NoError(t, err)
	})

	// A Root role without a browser session, and a Root PAT with channel scopes,
	// cannot change the pool.
	changedPool := makeSetting(fmt.Sprintf(`{"platform":"anthropic","bindings":[{"account_id":%d,"priority":5}]}`, account.Id))
	patch, err := common.Marshal(map[string]any{"id": channelID, "setting": changedPool})
	require.NoError(t, err)
	deniedUpdate := channelWriteRequestWithSession(t, http.MethodPut, string(patch), rootPAT)
	assert.Equal(t, http.StatusForbidden, deniedUpdate.Code, deniedUpdate.Body.String())
	stored, err := model.GetChannelById(channelID, true)
	require.NoError(t, err)
	require.Equal(t, common.GetPointer(initialSetting), stored.Setting)

	// The root session can change the binding, and invalid account references
	// are rejected inside the write transaction without replacing it.
	validUpdate := channelWriteRequestWithSession(t, http.MethodPut, string(patch), rootToken)
	require.Equal(t, http.StatusOK, validUpdate.Code, validUpdate.Body.String())
	stored, err = model.GetChannelById(channelID, true)
	require.NoError(t, err)
	require.Equal(t, common.GetPointer(changedPool), stored.Setting)
	invalidSetting := makeSetting(`{"platform":"anthropic","account_ids":[999999]}`)
	invalidPatch, err := common.Marshal(map[string]any{"id": channelID, "setting": invalidSetting})
	require.NoError(t, err)
	invalidUpdate := channelWriteRequestWithSession(t, http.MethodPut, string(invalidPatch), rootToken)
	assert.Equal(t, http.StatusBadRequest, invalidUpdate.Code, invalidUpdate.Body.String())
	stored, err = model.GetChannelById(channelID, true)
	require.NoError(t, err)
	assert.Equal(t, common.GetPointer(changedPool), stored.Setting)

	// A settings replacement that omits account_pool inherits the locked value,
	// without requiring root-session pool authorization for an unchanged pool.
	proxyOnlyPatch, err := common.Marshal(map[string]any{"id": channelID, "setting": `{"proxy":""}`})
	require.NoError(t, err)
	proxyOnlyEdit := channelWriteRequestWithSession(t, http.MethodPut, string(proxyOnlyPatch), rootToken)
	require.Equal(t, http.StatusOK, proxyOnlyEdit.Code, proxyOnlyEdit.Body.String())
	stored, err = model.GetChannelById(channelID, true)
	require.NoError(t, err)
	poolAfterProxyEdit, err := accountPoolSettings(stored.Setting)
	require.NoError(t, err)
	require.True(t, poolAfterProxyEdit.Configured)
	require.Len(t, poolAfterProxyEdit.Bindings, 1)
	assert.Equal(t, account.Id, poolAfterProxyEdit.Bindings[0].AccountID)

	// A concurrent pool save after the handler's pre-read must survive an older
	// note-only edit that omits setting entirely.
	latestSetting := makeSetting(fmt.Sprintf(`{"platform":"anthropic","bindings":[{"account_id":%d,"priority":9}]}`, account.Id))
	injected := false
	const callback = "test:channel-account-pool-concurrent-setting"
	require.NoError(t, model.DB.Callback().Query().After("gorm:after_query").Register(callback, func(tx *gorm.DB) {
		channel, ok := tx.Statement.Dest.(*model.Channel)
		if tx.Error != nil || !ok || channel.Id != channelID || injected {
			return
		}
		injected = true
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelID).Update("setting", latestSetting).Error)
	}))
	concurrentPatch, err := common.Marshal(map[string]any{"id": channelID, "name": "note-only edit"})
	require.NoError(t, err)
	concurrentEdit := channelWriteRequestWithSession(t, http.MethodPut, string(concurrentPatch), rootToken)
	require.NoError(t, model.DB.Callback().Query().Remove(callback))
	require.True(t, injected, "the concurrent pool save must land after the pre-read")
	require.Equal(t, http.StatusOK, concurrentEdit.Code, concurrentEdit.Body.String())
	stored, err = model.GetChannelById(channelID, true)
	require.NoError(t, err)
	assert.Equal(t, common.GetPointer(latestSetting), stored.Setting)

	// bindings:null inherits legacy IDs. An explicit empty bindings array clears
	// those IDs and is a Root-only pool change.
	legacySetting := makeSetting(fmt.Sprintf(`{"platform":"anthropic","account_ids":[%d]}`, account.Id))
	legacyPatch, err := common.Marshal(map[string]any{"id": channelID, "setting": legacySetting})
	require.NoError(t, err)
	legacyUpdate := channelWriteRequestWithSession(t, http.MethodPut, string(legacyPatch), rootToken)
	require.Equal(t, http.StatusOK, legacyUpdate.Code, legacyUpdate.Body.String())
	nullBindingsSetting := makeSetting(fmt.Sprintf(`{"platform":"anthropic","account_ids":[%d],"bindings":null}`, account.Id))
	nullBindingsPatch, err := common.Marshal(map[string]any{"id": channelID, "setting": nullBindingsSetting})
	require.NoError(t, err)
	nullBindingsUpdate := channelWriteRequestWithSession(t, http.MethodPut, string(nullBindingsPatch), rootPAT)
	require.Equal(t, http.StatusForbidden, nullBindingsUpdate.Code, nullBindingsUpdate.Body.String())
	nullBindingsUpdate = channelWriteRequestWithSession(t, http.MethodPut, string(nullBindingsPatch), rootToken)
	require.Equal(t, http.StatusOK, nullBindingsUpdate.Code, nullBindingsUpdate.Body.String())
	stored, err = model.GetChannelById(channelID, true)
	require.NoError(t, err)
	assert.Equal(t, common.GetPointer(nullBindingsSetting), stored.Setting)
	clearedSetting := makeSetting(fmt.Sprintf(`{"platform":"anthropic","account_ids":[%d],"bindings":[]}`, account.Id))
	clearPatch, err := common.Marshal(map[string]any{"id": channelID, "setting": clearedSetting})
	require.NoError(t, err)
	deniedClear := channelWriteRequestWithSession(t, http.MethodPut, string(clearPatch), rootPAT)
	assert.Equal(t, http.StatusForbidden, deniedClear.Code, deniedClear.Body.String())
	cleared := channelWriteRequestWithSession(t, http.MethodPut, string(clearPatch), rootToken)
	require.Equal(t, http.StatusOK, cleared.Code, cleared.Body.String())
	stored, err = model.GetChannelById(channelID, true)
	require.NoError(t, err)
	assert.Equal(t, common.GetPointer(clearedSetting), stored.Setting)

	// account_pool:null is an explicit clear, unlike omission, and is Root-only.
	nullPoolSetting := makeSetting("null")
	nullPoolPatch, err := common.Marshal(map[string]any{"id": channelID, "setting": nullPoolSetting})
	require.NoError(t, err)
	deniedNull := channelWriteRequestWithSession(t, http.MethodPut, string(nullPoolPatch), rootPAT)
	assert.Equal(t, http.StatusForbidden, deniedNull.Code, deniedNull.Body.String())
	nullClear := channelWriteRequestWithSession(t, http.MethodPut, string(nullPoolPatch), rootToken)
	require.Equal(t, http.StatusOK, nullClear.Code, nullClear.Body.String())
	stored, err = model.GetChannelById(channelID, true)
	require.NoError(t, err)
	assert.Equal(t, common.GetPointer(nullPoolSetting), stored.Setting)
}

func newChannelBrowserIdentity(t *testing.T, userID int) service.AuthIdentity {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.First(&user, userID).Error)
	require.Positive(t, user.AuthVersion)
	now := common.GetTimestamp()
	session := &model.UserSession{
		SID:             fmt.Sprintf("channel-egress-session-%d", userID),
		UserID:          userID,
		Version:         1,
		UserAuthVersion: user.AuthVersion,
		Status:          model.UserSessionStatusActive,
		RefreshHash:     "test-refresh-hash",
		LoginMethod:     "test",
		CreatedAt:       now,
		LastActiveAt:    now,
		ExpiresAt:       now + 3600,
	}
	require.NoError(t, model.DB.Create(session).Error)
	return service.AuthIdentity{UserID: userID, SessionID: session.SID, UserAuthVersion: session.UserAuthVersion, SessionVersion: session.Version}
}

func channelRequestContext(t *testing.T, method, path, body string, userID, role int, identity *service.AuthIdentity, useAccessToken bool) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set("id", userID)
	c.Set("role", role)
	c.Set("use_access_token", useAccessToken)
	if identity != nil {
		c.Set("session_id", identity.SessionID)
		c.Set("auth_version", identity.UserAuthVersion)
		c.Set("session_version", identity.SessionVersion)
	}
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	return c, recorder
}

func postAddChannelWithIdentity(t *testing.T, userID, role int, identity *service.AuthIdentity, useAccessToken bool, body string) *httptest.ResponseRecorder {
	t.Helper()
	c, recorder := channelRequestContext(t, http.MethodPost, "/api/channel", body, userID, role, identity, useAccessToken)
	AddChannel(c)
	return recorder
}

func putUpdateChannelWithIdentity(t *testing.T, userID, role int, identity *service.AuthIdentity, useAccessToken bool, body string) *httptest.ResponseRecorder {
	t.Helper()
	c, recorder := channelRequestContext(t, http.MethodPut, "/api/channel", body, userID, role, identity, useAccessToken)
	UpdateChannel(c)
	return recorder
}

func copyChannelWithIdentity(t *testing.T, userID, role int, identity *service.AuthIdentity, useAccessToken bool, channelID int, suffix string) *httptest.ResponseRecorder {
	t.Helper()
	c, recorder := channelRequestContext(t, http.MethodPost, fmt.Sprintf("/api/channel/copy/%d?suffix=%s", channelID, suffix), "", userID, role, identity, useAccessToken)
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channelID)}}
	CopyChannel(c)
	return recorder
}

func TestChannelEgressPolicyRequiresRootBrowserSessionAndCurrentReferences(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	identity := newChannelBrowserIdentity(t, rootID)
	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "channel-egress-root")
	require.NoError(t, err)
	memberRef := fmt.Sprintf("member:%d", endpoint.Id)

	createPayload, err := common.Marshal(map[string]any{
		"mode": "single",
		"channel": map[string]any{
			"name":    "restricted-channel",
			"type":    constant.ChannelTypeOpenAI,
			"key":     "sk-restricted-channel",
			"models":  "restricted-model",
			"group":   "default",
			"setting": fmt.Sprintf(`{"egress_node_mode":"include","egress_node_refs":[%q]}`, memberRef),
		},
	})
	require.NoError(t, err)
	createdResponse := postAddChannelWithIdentity(t, rootID, common.RoleRootUser, &identity, false, string(createPayload))
	var created struct {
		Success bool `json:"success"`
		Data    struct {
			IDs []int `json:"ids"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(createdResponse.Body.Bytes(), &created))
	require.True(t, created.Success, createdResponse.Body.String())
	require.Len(t, created.Data.IDs, 1)
	channelID := created.Data.IDs[0]
	t.Cleanup(func() {
		_, deleteErr := model.BatchDeleteChannels([]int{channelID})
		require.NoError(t, deleteErr)
		model.CacheRemoveChannel(channelID)
	})

	stored, err := model.GetChannelById(channelID, true)
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"egress_node_mode":"include","egress_node_refs":[%q]}`, memberRef), *stored.Setting)

	updateSetting, err := common.Marshal(map[string]any{"egress_node_mode": "exclude", "egress_node_refs": []string{memberRef}})
	require.NoError(t, err)
	updatePayloadBytes, err := common.Marshal(map[string]any{"id": channelID, "name": "restricted-channel-updated", "setting": string(updateSetting)})
	require.NoError(t, err)
	updatedResponse := putUpdateChannelWithIdentity(t, rootID, common.RoleRootUser, &identity, false, string(updatePayloadBytes))
	var updated struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(updatedResponse.Body.Bytes(), &updated))
	require.True(t, updated.Success, updatedResponse.Body.String())
	stored, err = model.GetChannelById(channelID, true)
	require.NoError(t, err)
	assert.Equal(t, "restricted-channel-updated", stored.Name)
	assert.JSONEq(t, fmt.Sprintf(`{"egress_node_mode":"exclude","egress_node_refs":[%q]}`, memberRef), *stored.Setting)

	invalidReferencePayload := fmt.Sprintf(`{"id":%d,"name":"must-not-save-invalid-reference","setting":"{\"egress_node_mode\":\"include\",\"egress_node_refs\":[\"member:999999\"]}"}`, channelID)
	invalidResponse := putUpdateChannelWithIdentity(t, rootID, common.RoleRootUser, &identity, false, invalidReferencePayload)
	var invalidResult struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(invalidResponse.Body.Bytes(), &invalidResult))
	assert.False(t, invalidResult.Success, invalidResponse.Body.String())
	stored, err = model.GetChannelById(channelID, true)
	require.NoError(t, err)
	assert.Equal(t, "restricted-channel-updated", stored.Name)
	assert.JSONEq(t, fmt.Sprintf(`{"egress_node_mode":"exclude","egress_node_refs":[%q]}`, memberRef), *stored.Setting)

	noSessionResponse := putUpdateChannelWithIdentity(t, rootID, common.RoleRootUser, nil, false, fmt.Sprintf(`{"id":%d,"name":"must-not-save-without-session","setting":"{\"egress_node_mode\":\"include\",\"egress_node_refs\":[%q]}"}`, channelID, memberRef))
	var noSessionResult struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(noSessionResponse.Body.Bytes(), &noSessionResult))
	assert.False(t, noSessionResult.Success, noSessionResponse.Body.String())
	stored, err = model.GetChannelById(channelID, true)
	require.NoError(t, err)
	assert.Equal(t, "restricted-channel-updated", stored.Name)
	assert.JSONEq(t, fmt.Sprintf(`{"egress_node_mode":"exclude","egress_node_refs":[%q]}`, memberRef), *stored.Setting)

	invalidCreatePayload, err := common.Marshal(map[string]any{
		"mode": "single",
		"channel": map[string]any{
			"name":    "invalid-restricted-channel",
			"type":    constant.ChannelTypeOpenAI,
			"key":     "sk-invalid-restricted-channel",
			"models":  "restricted-model",
			"group":   "default",
			"setting": `{"egress_node_mode":"include","egress_node_refs":["member:999999"]}`,
		},
	})
	require.NoError(t, err)
	invalidCreateResponse := postAddChannelWithIdentity(t, rootID, common.RoleRootUser, &identity, false, string(invalidCreatePayload))
	var invalidCreate struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(invalidCreateResponse.Body.Bytes(), &invalidCreate))
	assert.False(t, invalidCreate.Success, invalidCreateResponse.Body.String())
	var invalidCount int64
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "invalid-restricted-channel").Count(&invalidCount).Error)
	assert.Zero(t, invalidCount)

	noSessionCreatePayload, err := common.Marshal(map[string]any{
		"mode": "single",
		"channel": map[string]any{
			"name":    "no-session-restricted-channel",
			"type":    constant.ChannelTypeOpenAI,
			"key":     "sk-no-session-restricted-channel",
			"models":  "restricted-model",
			"group":   "default",
			"setting": fmt.Sprintf(`{"egress_node_mode":"include","egress_node_refs":[%q]}`, memberRef),
		},
	})
	require.NoError(t, err)
	noSessionCreateResponse := postAddChannelWithIdentity(t, rootID, common.RoleRootUser, nil, false, string(noSessionCreatePayload))
	var noSessionCreate struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(noSessionCreateResponse.Body.Bytes(), &noSessionCreate))
	assert.False(t, noSessionCreate.Success, noSessionCreateResponse.Body.String())
	var noSessionCount int64
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "no-session-restricted-channel").Count(&noSessionCount).Error)
	assert.Zero(t, noSessionCount)
}

func TestChannelEgressPolicyCopyUsesRootBrowserIdentity(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	identity := newChannelBrowserIdentity(t, rootID)
	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "channel-egress-copy")
	require.NoError(t, err)
	setting := fmt.Sprintf(`{"egress_node_mode":"include","egress_node_refs":["member:%d"]}`, endpoint.Id)
	channel := &model.Channel{
		Name:    "restricted-copy-source",
		Type:    constant.ChannelTypeOpenAI,
		Key:     "sk-restricted-copy-source",
		Models:  "restricted-copy-model",
		Group:   "default",
		Setting: common.GetPointer(setting),
	}
	require.NoError(t, channel.InsertWithEgressIdentity(&identity))
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })

	denied := copyChannelWithIdentity(t, rootID, common.RoleRootUser, nil, false, channel.Id, "_denied")
	var deniedResult struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(denied.Body.Bytes(), &deniedResult))
	assert.False(t, deniedResult.Success, denied.Body.String())
	var deniedCount int64
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "restricted-copy-source_denied").Count(&deniedCount).Error)
	assert.Zero(t, deniedCount)

	allowed := copyChannelWithIdentity(t, rootID, common.RoleRootUser, &identity, false, channel.Id, "_allowed")
	var allowedResult struct {
		Success bool `json:"success"`
		Data    struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(allowed.Body.Bytes(), &allowedResult))
	require.True(t, allowedResult.Success, allowed.Body.String())
	require.Positive(t, allowedResult.Data.ID)
	t.Cleanup(func() { require.NoError(t, (&model.Channel{Id: allowedResult.Data.ID}).Delete()) })
	copied, err := model.GetChannelById(allowedResult.Data.ID, true)
	require.NoError(t, err)
	assert.JSONEq(t, setting, *copied.Setting)
}

func TestChannelUpdateCheckinSiteType(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.ChannelCheckinState{}))
	common.MemoryCacheEnabled = true
	channel := &model.Channel{
		Name: t.Name(), Type: constant.ChannelTypeOpenAI, Models: "checkin-test", Key: "test-channel-key",
		Group: "default", Status: common.ChannelStatusEnabled, BaseURL: common.GetPointer("https://site.example"),
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { assert.NoError(t, channel.Delete()); model.CacheRemoveChannel(channel.Id) })
	require.NoError(t, model.ReloadChannelCache(t.Context()))

	for _, tc := range []struct {
		name, input, want string
		invalid           bool
	}{
		{name: "select Sub2API", input: "sub2api", want: "sub2api"},
		{name: "legacy editor omits site type", want: "sub2api"},
		{name: "unknown type rejects the whole edit", input: "unknown", want: "sub2api", invalid: true},
		{name: "switch to New API", input: "newapi", want: "newapi"},
		{name: "disable check-in", input: "none", want: "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			patch := gin.H{"id": channel.Id, "name": tc.name}
			if tc.input != "" {
				patch["site_type"] = tc.input
			}
			body, err := common.Marshal(patch)
			require.NoError(t, err)
			response := putUpdateChannel(t, rootID, common.RoleRootUser, string(body))
			var result struct {
				Success bool `json:"success"`
				Data    struct {
					SiteType string `json:"site_type"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, !tc.invalid, result.Success)
			if !tc.invalid {
				assert.Equal(t, tc.want, result.Data.SiteType)
			}
			assert.NotContains(t, response.Body.String(), channel.Key)
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			for _, current := range []*model.Channel{stored, cached} {
				data, err := common.Marshal(current)
				require.NoError(t, err)
				var projection struct {
					SiteType string `json:"site_type"`
				}
				require.NoError(t, common.Unmarshal(data, &projection))
				assert.Equal(t, tc.want, projection.SiteType)
				if tc.invalid {
					assert.NotEqual(t, tc.name, current.Name)
				}
			}
		})
	}
}

func TestChannelUpdateCheckinBindingLifecycle(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.ChannelCheckinState{}, &model.ChannelCheckinAttempt{}))
	const site = "https://site.example/path"
	var bindings []model.ChannelCheckinState
	for i := range 2 {
		channel := &model.Channel{
			Name: fmt.Sprintf("checkin-%d", i), Type: constant.ChannelTypeOpenAI, Models: "checkin-test",
			Key: "test-key", Group: "default", Status: common.ChannelStatusEnabled,
			BaseURL: common.GetPointer(site), SiteType: common.GetPointer("newapi"),
		}
		require.NoError(t, channel.Insert())
		state := model.ChannelCheckinState{ChannelID: channel.Id, AccountID: 17, SiteURL: site,
			BindingID: common.GetUUID(), PendingAction: "checkin", NextRunAt: 1797200000}
		require.NoError(t, db.Create(&state).Error)
		bindings = append(bindings, state)
	}
	type reservation struct {
		won bool
		err error
	}
	results := make(chan reservation, len(bindings))
	start := make(chan struct{})
	for _, binding := range bindings {
		go func() {
			<-start
			var won bool
			err := db.Transaction(func(tx *gorm.DB) error {
				var err error
				won, err = binding.ReserveAttemptTx(tx, "2026-12-14", 1797200000)
				return err
			})
			results <- reservation{won, err}
		}()
	}
	close(start)
	winners := 0
	for range bindings {
		result := <-results
		assert.NoError(t, result.err)
		if result.won {
			winners++
		}
	}
	require.Equal(t, 1, winners)
	// Repeated migration must preserve both the queued work and the original intent.
	require.NoError(t, db.AutoMigrate(&model.ChannelCheckinState{}, &model.ChannelCheckinAttempt{}))
	for _, tc := range []struct {
		patch    gin.H
		retained bool
	}{
		{gin.H{"name": "renamed"}, true},
		{gin.H{"base_url": "https://new.example"}, false},
	} {
		tc.patch["id"] = bindings[0].ChannelID
		body, err := common.Marshal(tc.patch)
		require.NoError(t, err)
		response := putUpdateChannel(t, rootID, common.RoleRootUser, string(body))
		var result struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		var state model.ChannelCheckinState
		err = db.First(&state, bindings[0].ChannelID).Error
		if tc.retained {
			require.NoError(t, err)
			assert.Equal(t, bindings[0], state)
		} else {
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
		}
	}
	for _, period := range []string{"2026-12-14", "2026-12-15"} {
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			won, err := bindings[1].ReserveAttemptTx(tx, period, 1797200100)
			assert.Equal(t, period == "2026-12-15", won)
			return err
		}))
	}
	deleted, err := model.BatchDeleteChannels([]int{bindings[0].ChannelID, bindings[1].ChannelID})
	require.NoError(t, err)
	assert.Equal(t, int64(2), deleted)
	var count int64
	require.NoError(t, db.Model(&model.ChannelCheckinState{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, db.Model(&model.ChannelCheckinAttempt{}).Count(&count).Error)
	assert.Equal(t, int64(2), count)
}

func TestChannelCheckinEndpointsQueueAndAuthorize(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-controller-checkin-key")
	rootID := setupChannelCreateTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Account{}, &model.ChannelCheckinState{}, &model.ChannelCheckinAttempt{}, &model.AuditEventOutbox{}))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", rootID).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(rootID))
	const site = "https://site.example/path"
	channel := &model.Channel{
		Name: "checkin-api", Type: constant.ChannelTypeOpenAI, Models: "checkin-test", Key: "checkin-key",
		Group: "default", Status: common.ChannelStatusEnabled, BaseURL: common.GetPointer(site), SiteType: common.GetPointer("newapi"),
	}
	require.NoError(t, model.DB.Create(channel).Error)

	var accounts []*model.Account
	for i := range 3 {
		account, createErr := model.CreateAccount(t.Context(), model.AccountInput{
			Name: common.GetPointer("checkin-account-" + strconv.Itoa(i)), Platform: common.GetPointer("newapi"), Type: common.GetPointer("upstream"),
			Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-checkin-token"`), "user_id": common.RawMessage(`"42"`)},
		})
		require.NoError(t, createErr)
		accounts = append(accounts, account)
	}

	// First-time binding is a sensitive operation: an ordinary operator can
	// queue actions only for a binding an administrator already saved. Without
	// a binding (no rows, or a row naming another site) nothing is persisted.
	for _, tc := range []struct {
		name string
		role int
	}{
		{"operator-no-binding", common.RoleAdminUser},
		{"operator-stale-binding", common.RoleAdminUser},
	} {
		t.Run("first-binding-rejected-"+tc.name, func(t *testing.T) {
			channelToBind := &model.Channel{
				Name: "checkin-api-denied-" + tc.name, Type: constant.ChannelTypeOpenAI, Models: "checkin-test", Key: "checkin-denied-" + tc.name,
				Group: "default", Status: common.ChannelStatusEnabled, BaseURL: common.GetPointer(site), SiteType: common.GetPointer("newapi"),
			}
			require.NoError(t, model.DB.Create(channelToBind).Error)
			if tc.name == "operator-stale-binding" {
				stale := model.ChannelCheckinState{ChannelID: channelToBind.Id, AccountID: accounts[0].Id, BindingID: "stale-binding", SiteURL: "https://other.example/path", TimeZone: "UTC", DailyTime: "08:00", PlanVersion: 1}
				require.NoError(t, model.DB.Create(&stale).Error)
			}
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			body := `{"account_id":` + strconv.Itoa(accounts[0].Id) + `}`
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/"+strconv.Itoa(channelToBind.Id)+"/checkin", strings.NewReader(body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channelToBind.Id)}}
			ctx.Set("id", rootID)
			ctx.Set("role", tc.role)
			RequestChannelCheckin(ctx)
			assert.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
			var stored []model.ChannelCheckinState
			require.NoError(t, model.DB.Where("channel_id = ?", channelToBind.Id).Find(&stored).Error)
			if tc.name == "operator-stale-binding" {
				require.Len(t, stored, 1)
				assert.Equal(t, "stale-binding", stored[0].BindingID)
				assert.Empty(t, stored[0].PendingAction)
				return
			}
			assert.Empty(t, stored, "a rejected binding must persist nothing")
		})
	}

	state := model.ChannelCheckinState{ChannelID: channel.Id, AccountID: accounts[2].Id, BindingID: common.GetUUID(), SiteURL: site, TimeZone: "UTC", DailyTime: "08:00", PlanVersion: 1}
	require.NoError(t, model.DB.Create(&state).Error)

	// Once an administrator has authorized a binding, ordinary channel
	// operators may queue status checks and check-ins against it.
	for _, action := range []struct {
		name    string
		handler func(*gin.Context)
	}{
		{"status", RequestChannelCheckinStatus},
		{"checkin", RequestChannelCheckin},
	} {
		t.Run(action.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/"+strconv.Itoa(channel.Id)+"/checkin", nil)
			ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
			ctx.Set("id", rootID)
			ctx.Set("role", common.RoleAdminUser)
			action.handler(ctx)
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			var result struct {
				Success bool `json:"success"`
				Data    struct {
					RequestID string `json:"request_id"`
					Pending   bool   `json:"pending"`
					Summary   struct {
						ChannelID int `json:"channel_id"`
					} `json:"summary"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
			assert.True(t, result.Success)
			assert.NotEmpty(t, result.Data.RequestID)
			assert.True(t, result.Data.Pending)
			assert.Equal(t, channel.Id, result.Data.Summary.ChannelID)
		})
	}
	var queued model.ChannelCheckinState
	require.NoError(t, model.DB.First(&queued, channel.Id).Error)
	assert.NotEmpty(t, queued.PendingAction)
	assert.NotEmpty(t, queued.RequestID)
	// Manual requests are due immediately in their own field; the daily plan
	// keeps its own next_run_at for the automatic slot.
	assert.GreaterOrEqual(t, queued.PendingNextRunAt, int64(0))
	assert.LessOrEqual(t, queued.PendingNextRunAt, time.Now().Unix(), "manual request must be due immediately")

	// A second identical action while pending keeps the same request ID and
	// does not create a second request.
	require.NoError(t, model.DB.First(&queued, channel.Id).Error)
	repeatedRecorder := httptest.NewRecorder()

	repeatedCtx, _ := gin.CreateTestContext(repeatedRecorder)
	repeatedCtx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/"+strconv.Itoa(channel.Id)+"/checkin/status", nil)
	repeatedCtx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
	repeatedCtx.Set("id", rootID)
	repeatedCtx.Set("role", common.RoleAdminUser)
	RequestChannelCheckin(repeatedCtx)
	require.Equal(t, http.StatusOK, repeatedRecorder.Code, repeatedRecorder.Body.String())
	var repeated struct {
		Data struct {
			RequestID string `json:"request_id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(repeatedRecorder.Body.Bytes(), &repeated))
	assert.NotEmpty(t, repeated.Data.RequestID)
	var after model.ChannelCheckinState
	require.NoError(t, model.DB.First(&after, channel.Id).Error)
	assert.Equal(t, queued.RequestID, after.RequestID)
	assert.Equal(t, string(service.ChannelCheckinActionSubmit), after.PendingAction)
}

func TestChannelUpdate429AvoidSettingsAndDisabledStatePublication(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	channel := &model.Channel{
		Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "r33-settings-private-key", Models: "r33-settings-model",
		Group: "default", Status: common.ChannelStatusEnabled, Priority: common.GetPointer(int64(100)),
		Setting: common.GetPointer(`{ "proxy":"", "old_marker":true }`),
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { assert.NoError(t, channel.Delete()); model.CacheRemoveChannel(channel.Id) })
	second := &model.Channel{Name: t.Name() + "-alternate", Type: constant.ChannelTypeOpenAI, Key: "r33-settings-alternate-key", Models: channel.Models,
		Group: "default", Status: common.ChannelStatusEnabled, Priority: common.GetPointer(int64(10))}
	require.NoError(t, second.Insert())
	t.Cleanup(func() { assert.NoError(t, second.Delete()); model.CacheRemoveChannel(second.Id) })
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	for _, tc := range []struct {
		name, setting, want string
		omit, invalid       bool
	}{
		{name: "omission preserves old raw JSON", omit: true, want: `{ "proxy":"", "old_marker":true }`},
		{name: "default-on values remain optional", setting: `{"avoid_after_429_enabled":true}`, want: `{"avoid_after_429_enabled":true}`},
		{name: "threshold two and max duration", setting: `{"avoid_after_429_enabled":true,"avoid_after_429_threshold":2,"avoid_after_429_cooldown_seconds":86400}`, want: `{"avoid_after_429_enabled":true,"avoid_after_429_threshold":2,"avoid_after_429_cooldown_seconds":86400}`},
		{name: "zero rejected atomically", setting: `{"avoid_after_429_enabled":true,"avoid_after_429_threshold":0}`, invalid: true},
		{name: "fraction rejected atomically", setting: `{"avoid_after_429_enabled":true,"avoid_after_429_cooldown_seconds":1.5}`, invalid: true},
		{name: "explicit off", setting: `{"avoid_after_429_enabled":false}`, want: `{"avoid_after_429_enabled":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			patch := map[string]any{"id": channel.Id, "name": tc.name}
			if !tc.omit {
				patch["setting"] = tc.setting
			}
			encoded, err := common.Marshal(patch)
			require.NoError(t, err)
			response := putUpdateChannel(t, rootID, common.RoleRootUser, string(encoded))
			var result struct{ Success bool }
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, !tc.invalid, result.Success, response.Body.String())
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			if tc.invalid {
				assert.Equal(t, before.Setting, stored.Setting)
				assert.Equal(t, before.Name, stored.Name)
			} else {
				require.NotNil(t, stored.Setting)
				assert.Equal(t, tc.want, *stored.Setting, "untouched raw settings and omitted defaults must not be rewritten")
			}
			assert.Equal(t, stored.Setting, cached.Setting)
			assert.Equal(t, channel.Key, stored.Key)
			assert.Equal(t, channel.KeyEntryIDs, stored.KeyEntryIDs)
			assert.Equal(t, common.ChannelStatusEnabled, stored.Status)
		})
	}
	// Disable and re-enable through the real save, not a test-only state clear.
	previousErrorLogs := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = false
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLogs })
	for step, enabled := range []bool{true, false, true} {
		setting := fmt.Sprintf(`{"avoid_after_429_enabled":%t,"avoid_after_429_threshold":1,"avoid_after_429_cooldown_seconds":60}`, enabled)
		patch, err := common.Marshal(map[string]any{"id": channel.Id, "setting": setting})
		require.NoError(t, err)
		response := putUpdateChannel(t, rootID, common.RoleRootUser, string(patch))
		var saved struct{ Success bool }
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
		require.True(t, saved.Success, response.Body.String())
		current, err := model.CacheGetChannel(channel.Id)
		require.NoError(t, err)
		if step == 0 {
			attempt, _ := gin.CreateTestContext(httptest.NewRecorder())
			attempt.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			common.SetContextKey(attempt, constant.ContextKeyChannelId, channel.Id)
			common.SetContextKey(attempt, constant.ContextKeyChannelSetting, current.GetSetting())
			service.RequestPolicy(attempt).BeginAttempt(current, "default")
			apiErr := service.RelayErrorHandler(t.Context(), &http.Response{StatusCode: http.StatusTooManyRequests,
				Body: io.NopCloser(strings.NewReader(`{"error":{"code":"rate_limit_exceeded","message":"private provider detail"}}`))}, false)
			service.ProcessChannelError(attempt, *types.NewChannelError(channel.Id, channel.Type, channel.Name, false, channel.Key, false), apiErr,
				&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: channel.Id, ChannelSetting: current.GetSetting()}})
		}
		request, _ := gin.CreateTestContext(httptest.NewRecorder())
		request.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		common.SetContextKey(request, constant.ContextKeyUsingGroup, "default")
		selected, _, selectionErr := service.SelectChannelForRequest(request, channel.Models,
			&service.RetryParam{Ctx: request, TokenGroup: "default", ModelName: channel.Models})
		require.Nil(t, selectionErr)
		require.NotNil(t, selected)
		want := channel.Id
		if step == 0 {
			want = second.Id
		}
		assert.Equal(t, want, selected.Id, "disable ignores and clears live state; re-enable starts cleanly")
	}
}

func TestChannelModelIDCasePolicy(t *testing.T) {
	setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	settings := model_setting.GetGlobalSettings()
	previous := settings.ModelIDCaseInsensitive
	t.Cleanup(func() { settings.ModelIDCaseInsensitive = previous })
	settings.ModelIDCaseInsensitive = false
	for _, tc := range []struct {
		name, models, request, override, other, want, catalog, wantError string
		global, priced                                                   bool
		userID                                                           int
		info                                                             model.ChannelInfo
	}{
		{name: "default off retains exact", models: "Case-Policy-Model", request: "Case-Policy-Model", want: "Case-Policy-Model", catalog: "Case-Policy-Model"},
		{name: "default off rejects variant", models: "Case-Policy-Model", request: "case-policy-model", wantError: "disabled"},
		{name: "global inherited", models: "Case-Policy-Model", request: "case-policy-model", global: true, want: "Case-Policy-Model", catalog: "Case-Policy-Model"},
		{name: "explicit enabled", models: "Case-Policy-Model", request: "case-policy-model", override: `{"model_id_case_insensitive":true}`, want: "Case-Policy-Model", catalog: "Case-Policy-Model"},
		{name: "explicit disabled overrides global", models: "Case-Policy-Model", request: "case-policy-model", global: true, override: `{"model_id_case_insensitive":false}`, wantError: "disabled"},
		{name: "null inherits", models: "Case-Policy-Model", request: "case-policy-model", global: true, override: `{"model_id_case_insensitive":null}`, want: "Case-Policy-Model", catalog: "Case-Policy-Model"},
		{name: "separate price cannot be substituted", models: "Case-Policy-Model", request: "case-policy-model", global: true, priced: true, wantError: "separate pricing"},
		{name: "exact collision wins", models: "Case-Policy-Model,case-policy-model", request: "case-policy-model", global: true, want: "case-policy-model", catalog: "case-policy-model"},
		{name: "folded collision rejects", models: "Case-Policy-Model,case-policy-model", request: "CASE-POLICY-MODEL", global: true, wantError: "ambiguous"},
		{name: "group scope remains exact", models: "Case-Policy-Model,case-policy-model", request: "CASE-POLICY-MODEL", global: true, other: `{"group_models":{"default":["Case-Policy-Model"]}}`, want: "Case-Policy-Model", catalog: "Case-Policy-Model"},
		{name: "group cannot borrow spelling", models: "Case-Policy-Model", request: "case-policy-model", global: true, other: `{"group_models":{"default":["case-policy-model"]}}`, want: "case-policy-model"},
		{name: "legacy alias retained", models: "claude-3-7-sonnet", request: "claude-3-7-sonnet-thinking", want: "claude-3-7-sonnet-thinking", catalog: "claude-3-7-sonnet"},
		{name: "unlisted remains unavailable", models: "Case-Policy-Model", request: "other-model", global: true, want: "other-model"},
		{name: "non ASCII is not folded", models: "Ä-model", request: "ä-model", global: true, want: "ä-model"},
		{name: "own bound scope", models: "Case-Policy-Model", request: "case-policy-model", global: true, userID: 7, want: "Case-Policy-Model", catalog: "Case-Policy-Model", info: model.ChannelInfo{IsMultiKey: true, MultiKeyUsers: map[int]int{0: 7}, MultiKeyScopeModes: map[int]string{0: "allowlist"}, MultiKeyModels: map[int][]string{0: {"Case-Policy-Model"}}}},
		{name: "other bound scope is not a grant", models: "Case-Policy-Model", request: "case-policy-model", global: true, userID: 8, want: "case-policy-model", info: model.ChannelInfo{IsMultiKey: true, MultiKeyUsers: map[int]int{0: 7}}},
		{name: "empty allowlist is deny all", models: "Case-Policy-Model", request: "case-policy-model", global: true, want: "case-policy-model", info: model.ChannelInfo{IsMultiKey: true, MultiKeyScopeModes: map[int]string{0: "allowlist"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings.ModelIDCaseInsensitive = tc.global
			if tc.priced {
				previousPrices := ratio_setting.ModelPrice2JSONString()
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"case-policy-model":0.01}`))
				t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices)) })
			}
			channel := model.Channel{Name: tc.name, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
				Key: "case-policy-test-key", Models: tc.models, Group: "default", OtherSettings: tc.other, ChannelInfo: tc.info}
			if tc.override != "" {
				channel.Setting = &tc.override
			}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() {
				_, err := model.BatchDeleteChannels([]int{channel.Id})
				require.NoError(t, err)
			})
			model.InitChannelCache()
			for _, cache := range []bool{false, true} {
				common.MemoryCacheEnabled = cache
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				c.Set("id", tc.userID)
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				canonical, err := service.ResolveRequestModelIdentity(c, tc.request)
				if tc.wantError != "" {
					require.ErrorContains(t, err, tc.wantError)
					continue
				}
				require.NoError(t, err)
				assert.Equal(t, tc.want, canonical)
				assert.Equal(t, tc.request, common.GetContextKeyString(c, constant.ContextKeyRequestedModel))
				assert.Equal(t, tc.catalog, common.GetContextKeyString(c, constant.ContextKeyCatalogModel))
				if tc.catalog != "" {
					assert.True(t, middleware.TokenModelLimitAllows(map[string]bool{canonical: true}, canonical, tc.catalog))
					assert.False(t, middleware.TokenModelLimitAllows(map[string]bool{"unrelated": true}, canonical, tc.catalog))
					request := &dto.OpenAIResponsesRequest{Model: tc.request}
					info := relaycommon.GenRelayInfoResponses(c, request)
					assert.Equal(t, canonical, request.Model, "request pricing and routing use the same identity")
					assert.Equal(t, tc.request, info.RequestedModelName)
				}
				allowed, _ := model.ChannelSatisfiesFilters(&channel, canonical, service.GetChannelConstraints(c).Filters, tc.userID)
				assert.Equal(t, tc.catalog != "", allowed)
			}
			common.MemoryCacheEnabled = true
		})
	}
}

func TestChannelModelIDCatalogFenceAndPassthroughAdmission(t *testing.T) {
	setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	settings := model_setting.GetGlobalSettings()
	previous := *settings
	t.Cleanup(func() { *settings = previous })
	settings.ModelIDCaseInsensitive = true
	settings.PassThroughRequestEnabled = true
	channels := []model.Channel{
		{Name: "exact", Models: "claude-3-7-sonnet-thinking"},
		{Name: "legacy fallback", Models: "claude-3-7-sonnet"},
		{Name: "case folded", Models: "Case-Policy-Model"},
	}
	for index := range channels {
		channel := &channels[index]
		channel.Type, channel.Status, channel.Group, channel.Key = constant.ChannelTypeOpenAI, common.ChannelStatusEnabled, "default", "case-policy-test-key"
		require.NoError(t, channel.Insert())
		t.Cleanup(func() {
			_, err := model.BatchDeleteChannels([]int{channel.Id})
			require.NoError(t, err)
		})
	}
	model.InitChannelCache()
	for _, cache := range []bool{false, true} {
		common.MemoryCacheEnabled = cache
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		canonical, err := service.ResolveRequestModelIdentity(c, "claude-3-7-sonnet-thinking")
		require.NoError(t, err)
		filters := service.GetChannelConstraints(c).Filters
		assert.False(t, middleware.TokenModelLimitAllows(map[string]bool{"claude-3-7-sonnet": true}, canonical, common.GetContextKeyString(c, constant.ContextKeyCatalogModel)), "a concrete exact model does not inherit a base model's token grant")
		allowed, _ := model.ChannelSatisfiesFilters(&channels[1], canonical, filters)
		assert.False(t, allowed, "an exact catalog identity cannot use another channel's legacy fallback")
		selected, err := model.GetUntriedSatisfiedChannel("default", canonical, []int{channels[0].Id}, filters)
		require.NoError(t, err)
		assert.Nil(t, selected, "retry cannot discard the catalog fence")
		service.GetChannelConstraints(c).AddPin(appdto.ChannelPin{ChannelId: channels[1].Id, Source: appdto.PinSourceToken})
		_, _, selectErr := service.SelectChannelForRequest(c, canonical, &service.RetryParam{Ctx: c, ModelName: canonical, TokenGroup: "default"})
		require.NotNil(t, selectErr, "a pin is not a different model grant")
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	const raw = `{"model":"case-policy-model","input":"hello","vendor_extension":{"seed":0}}`
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	canonical, err := service.ResolveRequestModelIdentity(c, "case-policy-model")
	require.NoError(t, err)
	require.Equal(t, "Case-Policy-Model", canonical)
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channels[2], canonical))
	request := &dto.OpenAIResponsesRequest{Model: "case-policy-model", Input: []byte(`"hello"`)}
	info := relaycommon.GenRelayInfoResponses(c, request)
	info.InitChannelMeta(c)
	require.Nil(t, service.ReserveAttemptChannelBudget(c, info), "passthrough admits canonical models with the ledger off")
	_, body, closer, apiErr := relay.PrepareResponsesRequest(c, info, request)
	require.Nil(t, apiErr)
	defer closer.Close()
	wire, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"Case-Policy-Model","input":"hello","vendor_extension":{"seed":0}}`, string(wire))
	storedBody, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	original, err := storedBody.Bytes()
	require.NoError(t, err)
	assert.Equal(t, raw, string(original), "retry retains the immutable client body")
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channels[2].Id).Update("setting", `{"model_id_case_insensitive":false}`).Error)
	require.NotNil(t, service.ReserveAttemptChannelBudget(c, info), "live policy revocation rejects before dispatch")
}

func TestChannelUpdateCasePolicyPersistsAndKeepsReplacementSemantics(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	settings := model_setting.GetGlobalSettings()
	previous := settings.ModelIDCaseInsensitive
	previousOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	settings.ModelIDCaseInsensitive = false
	t.Cleanup(func() {
		settings.ModelIDCaseInsensitive = previous
		common.OptionMap = previousOptions
	})
	require.NoError(t, model.UpdateOption("global.model_id_case_insensitive", "true"))
	settings.ModelIDCaseInsensitive = false
	require.NoError(t, model.LoadOptionsFromDatabase())
	require.True(t, settings.ModelIDCaseInsensitive, "the saved global override survives reload")
	require.Error(t, model.UpdateOption("global.model_id_case_insensitive", "not-a-bool"))
	require.True(t, settings.ModelIDCaseInsensitive, "invalid saves cannot change the live policy")
	channel := model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
		Key: "case-policy-test-key", Models: "Case-Policy-Model", Group: "default", Setting: common.GetPointer(`{"model_id_case_insensitive":false,"old_marker":true}`)}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() {
		_, err := model.BatchDeleteChannels([]int{channel.Id})
		require.NoError(t, err)
	})
	model.InitChannelCache()
	for _, tc := range []struct {
		name, setting, expected string
		omit, wantEnabled       bool
	}{
		{name: "omitted setting", omit: true, expected: `{"model_id_case_insensitive":false,"old_marker":true}`},
		{name: "enabled", setting: `{"model_id_case_insensitive":true,"marker":true}`, expected: `{"model_id_case_insensitive":true,"marker":true}`, wantEnabled: true},
		{name: "older client retains only case override", setting: `{"proxy":""}`, expected: `{"proxy":"","model_id_case_insensitive":true}`, wantEnabled: true},
		{name: "explicit false", setting: `{"model_id_case_insensitive":false}`, expected: `{"model_id_case_insensitive":false}`},
		{name: "explicit null inherits", setting: `{"model_id_case_insensitive":null}`, expected: `{"model_id_case_insensitive":null}`, wantEnabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			patch := map[string]any{"id": channel.Id, "name": tc.name}
			if !tc.omit {
				patch["setting"] = tc.setting
			}
			payload, err := common.Marshal(patch)
			require.NoError(t, err)
			response := putUpdateChannel(t, rootID, common.RoleRootUser, string(payload))
			require.Equal(t, http.StatusOK, response.Code)
			var result struct{ Success bool }
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			require.NotNil(t, stored.Setting)
			assert.JSONEq(t, tc.expected, *stored.Setting)
			assert.Equal(t, tc.wantEnabled, stored.ModelIDCaseInsensitive())
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, stored.Setting, cached.Setting)
		})
	}
}

func TestChannelCreateOptionalModelsPublishesEmptyCatalog(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	for _, tc := range []struct {
		name   string
		omit   bool
		models string
	}{
		{name: "omitted models", omit: true},
		{name: "explicit empty models"},
		{name: "configured models", models: "optional-model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := map[string]any{
				"name": t.Name(), "type": constant.ChannelTypeOpenAI, "key": "sk-optional-create-secret",
				"group": "default", "model_mapping": `{"optional-model":"Optional-Upstream"}`,
			}
			if !tc.omit {
				channel["models"] = tc.models
			}
			payload, err := common.Marshal(map[string]any{"mode": "single", "channel": channel})
			require.NoError(t, err)
			response := postAddChannel(t, rootID, common.RoleRootUser, string(payload))
			require.Equal(t, http.StatusOK, response.Code)
			var created struct {
				Success bool `json:"success"`
				Data    struct {
					IDs []int `json:"ids"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &created))
			require.True(t, created.Success, response.Body.String())
			require.Len(t, created.Data.IDs, 1)
			id := created.Data.IDs[0]
			t.Cleanup(func() {
				_, err := model.BatchDeleteChannels([]int{id})
				require.NoError(t, err)
				model.CacheRemoveChannel(id)
			})
			stored, err := model.GetChannelById(id, true)
			require.NoError(t, err)
			assert.Equal(t, tc.models, stored.Models)
			assert.Equal(t, `{"optional-model":"Optional-Upstream"}`, stored.GetModelMapping())
			require.Len(t, stored.KeyEntryIDs, 1)
			cached, err := model.CacheGetChannel(id)
			require.NoError(t, err)
			assert.Equal(t, stored.Models, cached.Models, "creation publishes the saved catalog before returning")
			var abilities []model.Ability
			require.NoError(t, model.DB.Where("channel_id = ?", id).Find(&abilities).Error)
			if tc.models == "" {
				assert.Equal(t, []string{}, stored.GetModels())
				assert.Empty(t, stored.PublicModels())
				assert.Empty(t, abilities)
			} else {
				assert.Equal(t, []string{"optional-model"}, stored.PublicModels())
				require.Len(t, abilities, 1)
				assert.Equal(t, "optional-model", abilities[0].Model)
			}
			for _, cache := range []bool{true, false} {
				common.MemoryCacheEnabled = cache
				for _, name := range []string{"optional-model", "Optional-Upstream", "unconfigured-model", "*"} {
					selected, err := model.GetRandomSatisfiedChannel("default", name, 0, nil)
					require.NoError(t, err)
					if tc.models != "" && name == "optional-model" {
						require.NotNil(t, selected)
						assert.Equal(t, id, selected.Id)
					} else {
						assert.Nil(t, selected, "cache=%t model=%s: empty models and mapping alone grant no route", cache, name)
					}
				}
			}
			common.MemoryCacheEnabled = true
		})
	}
}

func TestChannelUpdateOptionalModelsPersistsAndPublishesRouting(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	const originalModels = "optional-model-b,optional-model-a"
	for _, tc := range []struct {
		name       string
		omit       bool
		concurrent bool
		models     any
		want       string
		wantModels []string
		changed    bool
	}{
		{name: "explicit empty clears", models: "", changed: true},
		{name: "omitted preserves", omit: true, want: originalModels, wantModels: []string{"optional-model-b", "optional-model-a"}},
		{name: "omitted preserves concurrent models", omit: true, concurrent: true, want: "optional-model-a", wantModels: []string{"optional-model-a"}},
		{name: "null preserves", want: originalModels, wantModels: []string{"optional-model-b", "optional-model-a"}},
		{name: "replacement saves", models: "optional-model-a", want: "optional-model-a", wantModels: []string{"optional-model-a"}, changed: true},
		{name: "unchanged saves", models: originalModels, want: originalModels, wantModels: []string{"optional-model-b", "optional-model-a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := &model.Channel{
				Name: t.Name(), Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
				Key: "sk-optional-public\nsk-optional-bound\nsk-optional-denied", Models: originalModels, Group: "default",
				ModelMapping:  common.GetPointer(`{"optional-model-b":"Optional-Upstream"}`),
				OtherSettings: `{"group_models":{"default":["optional-model-a","optional-model-b"]}}`,
				ChannelInfo: model.ChannelInfo{
					IsMultiKey: true, MultiKeySize: 3,
					MultiKeyModels:        map[int][]string{1: {"Key-Optional-Upstream"}},
					MultiKeyScopeModes:    map[int]string{1: "allowlist", 2: "allowlist"},
					MultiKeyUsers:         map[int]int{1: rootID},
					MultiKeyModelMappings: map[int]string{1: `{"optional-model-b":"Key-Optional-Upstream"}`},
				},
			}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() {
				require.NoError(t, channel.Delete())
				model.CacheRemoveChannel(channel.Id)
			})
			initial, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			var entriesBefore []model.ChannelKeyEntry
			require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Order("id").Find(&entriesBefore).Error)
			require.NoError(t, model.ReloadChannelCache(t.Context()))
			require.True(t, model.IsChannelEnabledForGroupModel("default", "optional-model-b", channel.Id))
			require.NotNil(t, model.GetUserBoundChannel(rootID, "optional-model-b"))
			var auditsBefore int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ?", "channel.update").Count(&auditsBefore).Error)
			injected := false
			if tc.concurrent {
				const callback = "test:optional-models-concurrent-edit"
				require.NoError(t, model.DB.Callback().Query().After("gorm:after_query").Register(callback, func(tx *gorm.DB) {
					editing, ok := tx.Statement.Dest.(*model.Channel)
					if tx.Error != nil || !ok || editing.Id != channel.Id || injected {
						return
					}
					injected = true
					response := putUpdateChannel(t, rootID, common.RoleRootUser, fmt.Sprintf(`{"id":%d,"models":"optional-model-a"}`, channel.Id))
					var result struct {
						Success bool `json:"success"`
					}
					require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
					require.True(t, result.Success, response.Body.String())
				}))
				t.Cleanup(func() { require.NoError(t, model.DB.Callback().Query().Remove(callback)) })
			}
			patch := map[string]any{"id": channel.Id, "name": "optional-models-saved"}
			if !tc.omit {
				patch["models"] = tc.models
			}
			payload, err := common.Marshal(patch)
			require.NoError(t, err)
			response := putUpdateChannel(t, rootID, common.RoleRootUser, string(payload))
			require.Equal(t, http.StatusOK, response.Code)
			var result struct {
				Success bool          `json:"success"`
				Data    model.Channel `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			assert.Equal(t, tc.concurrent, injected)
			assert.Equal(t, tc.want, result.Data.Models)
			assert.Empty(t, result.Data.Key)
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, tc.want, stored.Models, "an explicit empty string must reach SQL, not just the merge callback")
			assert.Equal(t, "optional-models-saved", stored.Name)
			assert.Equal(t, initial.Key, stored.Key)
			assert.Equal(t, initial.Group, stored.Group)
			assert.Equal(t, initial.ModelMapping, stored.ModelMapping)
			assert.Equal(t, initial.OtherSettings, stored.OtherSettings)
			expectedInfo := initial.ChannelInfo
			if tc.changed || tc.concurrent {
				// A real catalog change advances the channel authorization epoch so
				// an old model failure or WebSocket pin cannot survive the edit.
				expectedInfo.AuthorizationEpoch++
			}
			assert.Equal(t, expectedInfo, stored.ChannelInfo, "catalog changes invalidate pins but preserve Key scopes, bindings and mapping")
			var entriesAfter []model.ChannelKeyEntry
			require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Order("id").Find(&entriesAfter).Error)
			assert.Equal(t, entriesBefore, entriesAfter)
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, tc.want, cached.Models, "the committed catalog publishes without waiting for a full reload")
			var abilityModels []string
			require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", channel.Id).Pluck("model", &abilityModels).Error)
			assert.ElementsMatch(t, tc.wantModels, abilityModels)
			for _, cache := range []bool{true, false} {
				common.MemoryCacheEnabled = cache
				for _, name := range []string{"optional-model-b", "optional-model-a", "Optional-Upstream", "Key-Optional-Upstream", "unconfigured-model", "*"} {
					wantRoute := slices.Contains(tc.wantModels, name)
					assert.Equal(t, wantRoute, model.IsChannelEnabledForGroupModel("default", name, channel.Id), "cache=%t model=%s", cache, name)
					selected, err := model.GetRandomSatisfiedChannel("default", name, 0, nil)
					require.NoError(t, err)
					if wantRoute {
						require.NotNil(t, selected)
						assert.Equal(t, channel.Id, selected.Id)
					} else {
						assert.Nil(t, selected, "cache=%t model=%s: no stale or wildcard route", cache, name)
					}
				}
				bound := model.GetUserBoundChannel(rootID, "optional-model-b")
				if slices.Contains(tc.wantModels, "optional-model-b") {
					require.NotNil(t, bound)
					assert.Equal(t, channel.Id, bound.Id)
				} else {
					assert.Nil(t, bound, "a retained bound-Key scope cannot restore a cleared channel model")
				}
			}
			common.MemoryCacheEnabled = true
			var auditsAfter int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ?", "channel.update").Count(&auditsAfter).Error)
			wantAudits := auditsBefore + 1
			if tc.concurrent {
				wantAudits++
			}
			assert.Equal(t, wantAudits, auditsAfter)
			var audit model.AuditEventOutbox
			require.NoError(t, model.DB.Where("action = ?", "channel.update").Order("id DESC").First(&audit).Error)
			fields := []string{}
			if tc.changed {
				fields = append(fields, "models")
			}
			expectedAudit, err := common.Marshal(map[string]any{"id": channel.Id, "name": stored.Name, "changed_fields": fields})
			require.NoError(t, err)
			assert.JSONEq(t, string(expectedAudit), audit.ParamsJson)
			assert.NotContains(t, audit.ParamsJson, "sk-optional-")
			assert.NotContains(t, audit.ParamsJson, "Key-Optional-Upstream")
			assert.True(t, audit.Success)

			// Reopening uses the real GET projection rather than the PUT payload.
			reopened := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(reopened)
			c.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/channel/%d", channel.Id), nil)
			c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
			GetChannel(c)
			result = struct {
				Success bool          `json:"success"`
				Data    model.Channel `json:"data"`
			}{}
			require.NoError(t, common.Unmarshal(reopened.Body.Bytes(), &result))
			require.True(t, result.Success, reopened.Body.String())
			assert.Equal(t, tc.want, result.Data.Models)
			require.NoError(t, model.ReloadChannelCache(t.Context()))
			cached, err = model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, tc.want, cached.Models, "a full reload cannot bring a cleared list back")
		})
	}
}

func TestChannelUpdateOptionalModelsRollsBackOnRejectedSave(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	for _, tc := range []struct {
		name    string
		failure string
		setting string
		models  any
	}{
		{name: "audit failure", failure: "audit_event_outbox", models: ""},
		{name: "ability removal failure", failure: "abilities", models: ""},
		{name: "invalid settings", setting: `{"proxy":"invalid-proxy"}`, models: ""},
		{name: "invalid models type", models: []string{"keep-model"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
				Key: "sk-optional-rollback-secret", Models: "keep-model", Group: "default"}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() {
				require.NoError(t, channel.Delete())
				model.CacheRemoveChannel(channel.Id)
			})
			require.NoError(t, model.ReloadChannelCache(t.Context()))
			initial, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			injected := false
			if tc.failure != "" {
				const callback = "test:optional-models-rollback"
				fail := func(tx *gorm.DB) {
					if tx.Statement.Table == tc.failure {
						injected = true
						_ = tx.AddError(gorm.ErrInvalidDB)
					}
				}
				require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, fail))
				require.NoError(t, model.DB.Callback().Delete().Before("gorm:delete").Register(callback, fail))
				t.Cleanup(func() {
					require.NoError(t, model.DB.Callback().Create().Remove(callback))
					require.NoError(t, model.DB.Callback().Delete().Remove(callback))
				})
			}
			patch := map[string]any{"id": channel.Id, "name": "must-not-save", "models": tc.models}
			if tc.setting != "" {
				patch["setting"] = tc.setting
			}
			payload, err := common.Marshal(patch)
			require.NoError(t, err)
			response := putUpdateChannel(t, rootID, common.RoleRootUser, string(payload))
			var result struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.False(t, result.Success, response.Body.String())
			assert.Equal(t, tc.failure != "", injected)
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, initial, stored, "a rejected clear preserves the full stored configuration")
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, "keep-model", cached.Models)
			assert.True(t, model.IsChannelEnabledForGroupModel("default", "keep-model", channel.Id))
			var abilities []model.Ability
			require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
			require.Len(t, abilities, 1)
			assert.Equal(t, "keep-model", abilities[0].Model)
			var audits int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ? AND success = ?", "channel.update", true).Count(&audits).Error)
			assert.Zero(t, audits)
		})
	}
}

func TestChannelUpdateOptionalModelsAuthorization(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}))
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
		Key: "sk-optional-permission-secret", Models: "keep-model", Group: "default"}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	ordinary := &model.User{Username: "optional-model-user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "optional-model-user"}
	require.NoError(t, model.DB.Create(ordinary).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Unscoped().Delete(ordinary).Error) })
	readOnly, _ := createScopedAccessToken(t, rootID, 0, service.AccessTokenScopeOf(authz.ChannelRead))
	ordinaryWrite, _ := createScopedAccessToken(t, ordinary.Id, 0, service.AccessTokenScopeOf(authz.ChannelWrite))
	writeOnly, _ := createScopedAccessToken(t, rootID, 0, service.AccessTokenScopeOf(authz.ChannelWrite))
	sensitive, _ := createScopedAccessToken(t, rootID, 0, service.AccessTokenScopeOf(authz.ChannelSensitiveWrite))
	const path = "/api/channel/optional-models/"
	middleware.DeclareAccessTokenPermissionRoute(http.MethodPut, path, authz.ChannelWrite)
	middleware.DeclareAccessTokenPermissionRoute(http.MethodPost, path, authz.ChannelSensitiveWrite)
	router := gin.New()
	router.Use(middleware.AccessTokenAudit())
	router.PUT(path, middleware.AdminAuth(), middleware.RequirePermission(authz.ChannelWrite), UpdateChannel)
	router.POST(path, middleware.AdminAuth(), middleware.RequirePermission(authz.ChannelSensitiveWrite), AddChannel)
	clearPayload := fmt.Sprintf(`{"id":%d,"models":""}`, channel.Id)
	for _, tc := range []struct {
		name, credential string
		status           int
	}{
		{name: "anonymous", status: http.StatusUnauthorized},
		{name: "ordinary role even with write scope", credential: ordinaryWrite, status: http.StatusForbidden},
		{name: "read-only scope", credential: readOnly, status: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := accessTokenRequest(router, http.MethodPut, path, tc.credential, "", clearPayload)
			assert.Equal(t, tc.status, response.Code, response.Body.String())
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, "keep-model", stored.Models)
		})
	}
	createPayload := `{"mode":"single","channel":{"name":"optional-authorized-create","type":1,"key":"sk-optional-create-permission-secret","models":"","group":"default"}}`
	denied := accessTokenRequest(router, http.MethodPost, path, writeOnly, "", createPayload)
	assert.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())
	var successfulUpdates int64
	require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ? AND success = ?", "channel.update", true).Count(&successfulUpdates).Error)
	assert.Zero(t, successfulUpdates, "rejected requests never enqueue a successful clear")
	allowed := accessTokenRequest(router, http.MethodPut, path, writeOnly, "", clearPayload)
	require.Equal(t, http.StatusOK, allowed.Code, allowed.Body.String())
	var updated struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(allowed.Body.Bytes(), &updated))
	require.True(t, updated.Success, allowed.Body.String())
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Empty(t, stored.Models, "models remain editable with ChannelWrite, without broadening sensitive permissions")
	created := accessTokenRequest(router, http.MethodPost, path, sensitive, "", createPayload)
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())
	var result struct {
		Success bool `json:"success"`
		Data    struct {
			IDs []int `json:"ids"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(created.Body.Bytes(), &result))
	require.True(t, result.Success, created.Body.String())
	require.Len(t, result.Data.IDs, 1)
	t.Cleanup(func() {
		_, err := model.BatchDeleteChannels(result.Data.IDs)
		require.NoError(t, err)
	})
}

func TestChannelUpdatePersistsModelMappingAndPublishesCache(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	const clientModel = "deepseek-r1"
	payload, err := common.Marshal(AddChannelRequest{Mode: "single", Channel: &model.Channel{
		Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "sk-mapping-save-fixture",
		Models: clientModel, Group: "default",
	}})
	require.NoError(t, err)
	response := postAddChannel(t, rootID, common.RoleRootUser, string(payload))
	require.Equal(t, http.StatusOK, response.Code)
	var created struct {
		Success bool `json:"success"`
		Data    struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &created))
	require.True(t, created.Success, response.Body.String())
	require.Positive(t, created.Data.ID)
	t.Cleanup(func() {
		_, err := model.BatchDeleteChannels([]int{created.Data.ID})
		require.NoError(t, err)
	})
	initial, err := model.GetChannelById(created.Data.ID, true)
	require.NoError(t, err)
	require.NotEmpty(t, initial.KeyEntryIDs)
	model.InitChannelCache()

	const firstMapping = `{"deepseek-r1":"DeepSeek-R1"}`
	const updatedMapping = `{"deepseek-r1":"DeepSeek-R1-Updated"}`
	for step, tc := range []struct {
		name        string
		mapping     *string
		omit        bool
		wantMapping string
		wantModel   string
		changed     bool
	}{
		{name: "add case-sensitive target", mapping: common.GetPointer(firstMapping), wantMapping: firstMapping, wantModel: "DeepSeek-R1", changed: true},
		{name: "edit existing mapping", mapping: common.GetPointer(updatedMapping), wantMapping: updatedMapping, wantModel: "DeepSeek-R1-Updated", changed: true},
		{name: "omitted mapping preserves value", omit: true, wantMapping: updatedMapping, wantModel: "DeepSeek-R1-Updated"},
		{name: "null mapping preserves value", wantMapping: updatedMapping, wantModel: "DeepSeek-R1-Updated"},
		{name: "empty object clears redirect", mapping: common.GetPointer(`{}`), wantMapping: `{}`, wantModel: clientModel, changed: true},
		{name: "restore redirect", mapping: common.GetPointer(firstMapping), wantMapping: firstMapping, wantModel: "DeepSeek-R1", changed: true},
		{name: "empty string clears redirect", mapping: common.GetPointer(""), wantModel: clientModel, changed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			patch := map[string]any{"id": initial.Id, "name": tc.name}
			if !tc.omit {
				patch["model_mapping"] = tc.mapping
			}
			payload, err := common.Marshal(patch)
			require.NoError(t, err)
			response := putUpdateChannel(t, rootID, common.RoleRootUser, string(payload))
			require.Equal(t, http.StatusOK, response.Code)
			var result struct {
				Success bool          `json:"success"`
				Data    model.Channel `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			assert.Equal(t, tc.wantMapping, result.Data.GetModelMapping())
			assert.Equal(t, tc.name, result.Data.Name)
			assert.NotContains(t, response.Body.String(), initial.Key)

			stored, err := model.GetChannelById(initial.Id, true)
			require.NoError(t, err)
			assert.Equal(t, tc.wantMapping, stored.GetModelMapping())
			assert.Equal(t, tc.name, stored.Name)
			assert.Equal(t, initial.Models, stored.Models)
			assert.Equal(t, initial.Key, stored.Key)
			assert.Equal(t, initial.KeyEntryIDs, stored.KeyEntryIDs)
			assert.Equal(t, initial.KeyEntryRevisions, stored.KeyEntryRevisions)
			cached, err := model.CacheGetChannel(initial.Id)
			require.NoError(t, err)
			assert.Equal(t, tc.wantMapping, cached.GetModelMapping(), "the edit must publish before returning success")

			// Use the published mapping through the relay's real mapping helper.
			// The client spelling stays intact while the outgoing DTO uses the
			// administrator's exact upstream spelling, including case-only changes.
			context, _ := gin.CreateTestContext(httptest.NewRecorder())
			context.Set("model_mapping", cached.GetModelMapping())
			request := &dto.GeneralOpenAIRequest{Model: clientModel}
			info := &relaycommon.RelayInfo{
				OriginModelName: clientModel,
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: clientModel},
			}
			require.NoError(t, helper.ModelMappedHelper(context, info, request))
			assert.Equal(t, clientModel, info.OriginModelName)
			assert.Equal(t, tc.wantModel != clientModel, info.IsModelMapped)
			assert.Equal(t, tc.wantModel, info.UpstreamModelName)
			encoded, err := common.Marshal(request)
			require.NoError(t, err)
			var outgoing struct {
				Model string `json:"model"`
			}
			require.NoError(t, common.Unmarshal(encoded, &outgoing))
			assert.Equal(t, tc.wantModel, outgoing.Model)

			var audits []model.AuditEventOutbox
			require.NoError(t, model.DB.Where("action = ?", "channel.update").Order("id").Find(&audits).Error)
			require.Len(t, audits, step+1, "each PUT must enqueue exactly one durable audit")
			changedFields := []string{}
			if tc.changed {
				changedFields = append(changedFields, "model_mapping")
			}
			expectedAudit, err := common.Marshal(map[string]any{
				"id": initial.Id, "name": tc.name, "changed_fields": changedFields,
			})
			require.NoError(t, err)
			assert.JSONEq(t, string(expectedAudit), audits[step].ParamsJson, "audit records field names, not mapping contents or credentials")
		})
	}
}

func TestChannelUpdatePersistsOverridesAndPublishesCache(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	channel := &model.Channel{
		Name: t.Name(), Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
		Key: "sk-override-save-fixture", Models: "override-model", Group: "default",
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() {
		_, err := model.BatchDeleteChannels([]int{channel.Id})
		require.NoError(t, err)
	})
	initial, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	model.InitChannelCache()

	const firstHeader = `{"X-Override":"override-header-first-secret","*":""}`
	const updatedHeader = `{"X-Override":"override-header-updated-secret","*":""}`
	const firstParam = `{"metadata":{"source":"override-param-first-secret"}}`
	const updatedParam = `{"metadata":{"source":"override-param-updated-secret"}}`
	for step, tc := range []struct {
		name, header, param string
		omit, null          bool
		wantHeader          string
		wantParam           string
		changed             bool
	}{
		{name: "set overrides", header: firstHeader, param: firstParam, wantHeader: firstHeader, wantParam: firstParam, changed: true},
		{name: "replace overrides", header: updatedHeader, param: updatedParam, wantHeader: updatedHeader, wantParam: updatedParam, changed: true},
		{name: "omitted overrides preserve values", omit: true, wantHeader: updatedHeader, wantParam: updatedParam},
		{name: "null overrides preserve values", null: true, wantHeader: updatedHeader, wantParam: updatedParam},
		{name: "unchanged overrides preserve values", header: updatedHeader, param: updatedParam, wantHeader: updatedHeader, wantParam: updatedParam},
		{name: "empty strings clear overrides", changed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			patch := map[string]any{"id": channel.Id, "name": tc.name}
			if tc.null {
				patch["header_override"], patch["param_override"] = nil, nil
			} else if !tc.omit {
				patch["header_override"], patch["param_override"] = tc.header, tc.param
			}
			payload, err := common.Marshal(patch)
			require.NoError(t, err)
			response := putUpdateChannel(t, rootID, common.RoleRootUser, string(payload))
			require.Equal(t, http.StatusOK, response.Code)
			var result struct {
				Success bool          `json:"success"`
				Data    model.Channel `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			assert.Equal(t, common.GetPointer(tc.wantHeader), result.Data.HeaderOverride)
			assert.Equal(t, common.GetPointer(tc.wantParam), result.Data.ParamOverride)
			assert.NotContains(t, response.Body.String(), channel.Key)

			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, common.GetPointer(tc.wantHeader), stored.HeaderOverride)
			assert.Equal(t, common.GetPointer(tc.wantParam), stored.ParamOverride)
			assert.Equal(t, initial.Key, stored.Key)
			assert.Equal(t, initial.KeyEntryIDs, stored.KeyEntryIDs)
			assert.Equal(t, initial.KeyEntryRevisions, stored.KeyEntryRevisions)
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, common.GetPointer(tc.wantHeader), cached.HeaderOverride, "the edit must publish before returning success")
			assert.Equal(t, common.GetPointer(tc.wantParam), cached.ParamOverride, "the edit must publish before returning success")

			var audits []model.AuditEventOutbox
			require.NoError(t, model.DB.Where("action = ?", "channel.update").Order("id").Find(&audits).Error)
			require.Len(t, audits, step+1, "each PUT must enqueue exactly one durable audit")
			changedFields := []string{}
			if tc.changed {
				changedFields = append(changedFields, "param_override", "header_override")
			}
			expectedAudit, err := common.Marshal(map[string]any{
				"id": channel.Id, "name": tc.name, "changed_fields": changedFields,
			})
			require.NoError(t, err)
			assert.JSONEq(t, string(expectedAudit), audits[step].ParamsJson, "audit records only the override field names that changed")
			for _, secret := range []string{channel.Key, "override-header-first-secret", "override-header-updated-secret", "override-param-first-secret", "override-param-updated-secret"} {
				assert.NotContains(t, audits[step].ParamsJson, secret, "audit must not contain override values or credentials")
			}
		})
	}

	t.Run("sensitive permission is required", func(t *testing.T) {
		user := &model.User{Username: "override-denied", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "override-denied"}
		require.NoError(t, model.DB.Create(user).Error)
		t.Cleanup(func() { require.NoError(t, model.DB.Unscoped().Delete(user).Error) })
		payload, err := common.Marshal(map[string]any{"id": channel.Id, "header_override": firstHeader, "param_override": firstParam})
		require.NoError(t, err)
		response := putUpdateChannel(t, user.Id, user.Role, string(payload))
		var result struct{ Success bool }
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.False(t, result.Success, response.Body.String())
		stored, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.Equal(t, common.GetPointer(""), stored.HeaderOverride)
		assert.Equal(t, common.GetPointer(""), stored.ParamOverride)
		cached, err := model.CacheGetChannel(channel.Id)
		require.NoError(t, err)
		assert.Equal(t, stored.HeaderOverride, cached.HeaderOverride)
		assert.Equal(t, stored.ParamOverride, cached.ParamOverride)
		var auditCount int64
		require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ?", "channel.update").Count(&auditCount).Error)
		assert.EqualValues(t, 6, auditCount, "a denied edit must not enqueue a successful audit")
	})

	t.Run("unchanged overrides preserve a concurrent sensitive edit", func(t *testing.T) {
		// A scoped root PAT exercises the real route and sensitive-write gate
		// without replacing the global authorization enforcer for this fixture.
		require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}))
		credential, token := createScopedAccessToken(t, rootID, 0, service.AccessTokenScopeOf(authz.ChannelWrite))
		t.Cleanup(func() { require.NoError(t, model.DB.Delete(token).Error) })
		const updatePath = "/api/channel/"
		middleware.DeclareAccessTokenPermissionRoute(http.MethodPut, updatePath, authz.ChannelWrite)
		router := gin.New()
		router.Use(middleware.AccessTokenAudit())
		router.PUT(updatePath, middleware.AdminAuth(), middleware.RequirePermission(authz.ChannelWrite), UpdateChannel)

		concurrentPayload, err := common.Marshal(map[string]any{
			"id": channel.Id, "header_override": updatedHeader, "param_override": updatedParam,
		})
		require.NoError(t, err)
		denied := accessTokenRequest(router, http.MethodPut, updatePath, credential, "", string(concurrentPayload))
		require.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())
		assert.Contains(t, denied.Body.String(), "ACCESS_TOKEN_SCOPE_DENIED")
		before, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		require.Equal(t, common.GetPointer(""), before.HeaderOverride)
		require.Equal(t, common.GetPointer(""), before.ParamOverride)
		payload, err := common.Marshal(map[string]any{
			"id": channel.Id, "name": "override-concurrent-rename",
			"header_override": before.HeaderOverride, "param_override": before.ParamOverride,
		})
		require.NoError(t, err)

		// Commit the authorized PUT after the first request reads its origin,
		// before that request acquires the configuration transaction's locks.
		const callback = "test:channel-edit-current-overrides"
		injected := false
		var concurrentResponse *httptest.ResponseRecorder
		require.NoError(t, model.DB.Callback().Query().After("gorm:after_query").Register(callback, func(tx *gorm.DB) {
			editing, ok := tx.Statement.Dest.(*model.Channel)
			if tx.Error != nil || !ok || editing.Id != channel.Id || injected {
				return
			}
			injected = true
			concurrentResponse = putUpdateChannel(t, rootID, common.RoleRootUser, string(concurrentPayload))
		}))
		t.Cleanup(func() { require.NoError(t, model.DB.Callback().Query().Remove(callback)) })
		response := accessTokenRequest(router, http.MethodPut, updatePath, credential, "", string(payload))
		require.True(t, injected, "the authorized writer must commit after the original snapshot is read")
		require.NotNil(t, concurrentResponse)
		require.Equal(t, http.StatusOK, concurrentResponse.Code, concurrentResponse.Body.String())
		var concurrentResult struct{ Success bool }
		require.NoError(t, common.Unmarshal(concurrentResponse.Body.Bytes(), &concurrentResult))
		require.True(t, concurrentResult.Success, concurrentResponse.Body.String())
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var result struct {
			Success bool          `json:"success"`
			Data    model.Channel `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, response.Body.String())
		assert.Equal(t, "override-concurrent-rename", result.Data.Name)
		assert.Equal(t, common.GetPointer(updatedHeader), result.Data.HeaderOverride)
		assert.Equal(t, common.GetPointer(updatedParam), result.Data.ParamOverride)
		stored, err := model.GetChannelById(channel.Id, true)
		require.NoError(t, err)
		assert.Equal(t, result.Data.Name, stored.Name)
		assert.Equal(t, result.Data.HeaderOverride, stored.HeaderOverride)
		assert.Equal(t, result.Data.ParamOverride, stored.ParamOverride)
		cached, err := model.CacheGetChannel(channel.Id)
		require.NoError(t, err)
		assert.Equal(t, stored.HeaderOverride, cached.HeaderOverride)
		assert.Equal(t, stored.ParamOverride, cached.ParamOverride)
		var audit model.AuditEventOutbox
		require.NoError(t, model.DB.Where("action = ? AND success = ?", "channel.update", true).Order("id DESC").First(&audit).Error)
		expectedAudit, err := common.Marshal(map[string]any{
			"id": channel.Id, "name": result.Data.Name, "changed_fields": []string{},
		})
		require.NoError(t, err)
		assert.JSONEq(t, string(expectedAudit), audit.ParamsJson, "the stale request must not claim the concurrent override changes")
	})
}

func TestChannelTestEndpointHonorsExplicitChatModel(t *testing.T) {
	channel := &model.Channel{Type: constant.ChannelTypeOpenAI}
	channel.SetSetting(dto.ChannelSettings{SupportedEndpoints: []string{"chat", "responses"}, ModelEndpoints: map[string]string{"codex-chat": "chat"}})
	assert.Equal(t, constant.EndpointTypeOpenAI, autoChannelTestEndpoint(channel, "codex-chat"))
	assert.Equal(t, constant.EndpointTypeOpenAIResponse, autoChannelTestEndpoint(channel, "codex-default"))
}

func TestChannelSupportedEndpointsPersistThroughCreateAndUpdate(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	for _, tc := range []struct {
		name          string
		initial       string
		initialType   int
		update        string
		updateType    int
		omitType      bool
		createError   string
		updateError   string
		wantEndpoints []string
	}{
		{name: "responses to chat", initial: `{"supported_endpoints":["responses"]}`, update: `{"supported_endpoints":["chat"]}`, wantEndpoints: []string{"chat"}},
		{name: "chat to both", initial: `{"supported_endpoints":["chat"]}`, update: `{"supported_endpoints":["chat","responses"]}`, wantEndpoints: []string{"chat", "responses"}},
		{name: "both to inherited", initial: `{"supported_endpoints":["chat","responses"]}`, update: `{}`},
		{name: "clear with null", initial: `{"supported_endpoints":["responses"]}`, update: `{"supported_endpoints":null}`},
		{name: "clear with empty", initial: `{"supported_endpoints":["responses"]}`, update: `{"supported_endpoints":[]}`, wantEndpoints: []string{}},
		{name: "legacy to responses", initial: `{}`, update: `{"supported_endpoints":["responses"]}`, wantEndpoints: []string{"responses"}},
		{name: "messages to all", initial: `{"supported_endpoints":["messages"]}`, update: `{"supported_endpoints":["messages","chat","responses"]}`, wantEndpoints: []string{"messages", "chat", "responses"}},
		{name: "all to messages", initial: `{"supported_endpoints":["chat","responses","messages"]}`, update: `{"supported_endpoints":["messages"]}`, wantEndpoints: []string{"messages"}},
		{name: "chat messages to responses messages", initial: `{"supported_endpoints":["chat","messages"]}`, update: `{"supported_endpoints":["responses","messages"]}`, wantEndpoints: []string{"responses", "messages"}},
		{name: "partial update to messages", initial: `{"supported_endpoints":["chat"]}`, update: `{"supported_endpoints":["messages"]}`, omitType: true, wantEndpoints: []string{"messages"}},
		{name: "gemini to all four", initial: `{"supported_endpoints":["gemini"]}`, update: `{"supported_endpoints":["gemini","messages","chat","responses"]}`, wantEndpoints: []string{"gemini", "messages", "chat", "responses"}},
		{name: "gemini with bearer auth and model pin", initial: `{"supported_endpoints":["chat","responses","messages","gemini"]}`, update: `{"supported_endpoints":["gemini"],"gemini_upstream_auth":"bearer","model_endpoints":{"test-model":"gemini"}}`, wantEndpoints: []string{"gemini"}},
		{name: "invalid gemini auth", initial: `{"supported_endpoints":["gemini"],"gemini_upstream_auth":"query"}`, createError: "gemini_upstream_auth must be x-goog-api-key or bearer"},
		{name: "invalid model endpoint pin", initial: `{"model_endpoints":{"test-model":"realtime"}}`, createError: "model_endpoints must contain only chat, responses, messages or gemini"},
		{name: "model endpoint pin persists without channel list", initial: `{"model_endpoints":{"gemini-3-pro":"gemini","gpt-5.2":"responses"}}`, update: `{"model_endpoints":{"gemini-3-pro":"gemini","gpt-5.2":"responses"}}`, wantEndpoints: nil},
		{name: "invalid create", initial: `{"supported_endpoints":["realtime"]}`, createError: "supported_endpoints must contain only chat, responses, messages or gemini"},
		{name: "messages create rejects azure", initial: `{"supported_endpoints":["messages"]}`, initialType: constant.ChannelTypeAzure, createError: "supported_endpoints messages is only supported for the OpenAI channel type"},
		{name: "messages update rejects azure", initial: `{"supported_endpoints":["responses"]}`, update: `{"supported_endpoints":["messages"]}`, updateType: constant.ChannelTypeAzure, updateError: "supported_endpoints messages is only supported for the OpenAI channel type", wantEndpoints: []string{"responses"}},
		{name: "messages update rejects openai max", initial: `{"supported_endpoints":["responses"]}`, update: `{"supported_endpoints":["messages"]}`, updateType: constant.ChannelTypeOpenAIMax, updateError: "supported_endpoints messages is only supported for the OpenAI channel type", wantEndpoints: []string{"responses"}},
		{name: "messages update rejects openrouter", initial: `{"supported_endpoints":["responses"]}`, update: `{"supported_endpoints":["messages"]}`, updateType: constant.ChannelTypeOpenRouter, updateError: "supported_endpoints messages is only supported for the OpenAI channel type", wantEndpoints: []string{"responses"}},
		{name: "messages update rejects xinference", initial: `{"supported_endpoints":["responses"]}`, update: `{"supported_endpoints":["messages"]}`, updateType: constant.ChannelTypeXinference, updateError: "supported_endpoints messages is only supported for the OpenAI channel type", wantEndpoints: []string{"responses"}},
		{name: "partial messages rejects stored azure", initial: `{"supported_endpoints":["responses"]}`, initialType: constant.ChannelTypeAzure, update: `{"supported_endpoints":["messages"]}`, omitType: true, updateError: "supported_endpoints messages is only supported for the OpenAI channel type", wantEndpoints: []string{"responses"}},
		{name: "invalid update duplicate", initial: `{"supported_endpoints":["responses"]}`, update: `{"supported_endpoints":["chat","chat"]}`, updateError: "supported_endpoints must not contain duplicates", wantEndpoints: []string{"responses"}},
		{name: "invalid update passthrough", initial: `{"supported_endpoints":["responses"]}`, update: `{"supported_endpoints":["responses"],"pass_through_body_enabled":true}`, updateError: "supported_endpoints cannot be combined with pass_through_body_enabled", wantEndpoints: []string{"responses"}},
		{name: "invalid update provider", initial: `{"supported_endpoints":["responses"]}`, update: `{"supported_endpoints":["responses"]}`, updateType: constant.ChannelTypeAnthropic, updateError: "supported_endpoints is not supported for this channel type", wantEndpoints: []string{"responses"}},
		{name: "partial update uses stored provider", initial: `{"supported_endpoints":["chat"]}`, update: `{"supported_endpoints":["responses"]}`, omitType: true, wantEndpoints: []string{"responses"}},
		{name: "partial update rejects unsupported stored provider", initial: `{}`, initialType: constant.ChannelTypeAnthropic, update: `{"supported_endpoints":["responses"]}`, omitType: true, updateError: "supported_endpoints is not supported for this channel type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := "endpoint-persistence-" + tc.name
			t.Cleanup(func() {
				var ids []int
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("name IN ?", []string{name, "updated-" + name}).Pluck("id", &ids).Error)
				_, err := model.BatchDeleteChannels(ids)
				require.NoError(t, err)
			})
			initialType := tc.initialType
			if initialType == 0 {
				initialType = constant.ChannelTypeOpenAI
			}
			request, err := common.Marshal(AddChannelRequest{Mode: "single", Channel: &model.Channel{
				Name: name, Type: initialType, Key: "sk-endpoint-persistence-fixture", Models: "test-model", Group: "default", Setting: &tc.initial,
			}})
			require.NoError(t, err)
			response := postAddChannel(t, rootID, common.RoleRootUser, string(request))
			require.Equal(t, http.StatusOK, response.Code)
			var result struct {
				Success bool `json:"success"`
				Data    struct {
					ID int `json:"id"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			if tc.createError != "" {
				assert.False(t, result.Success)
				assert.Contains(t, response.Body.String(), tc.createError)
				var count int64
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", name).Count(&count).Error)
				assert.Zero(t, count, "invalid settings must not create a channel")
				return
			}
			require.True(t, result.Success, response.Body.String())
			require.Positive(t, result.Data.ID)
			created, err := model.GetChannelById(result.Data.ID, true)
			require.NoError(t, err)
			require.NotNil(t, created.Setting)
			assert.JSONEq(t, tc.initial, *created.Setting)

			channelType := tc.updateType
			if channelType == 0 {
				channelType = constant.ChannelTypeOpenAI
			}
			patch := map[string]any{
				"id": created.Id, "name": "updated-" + name,
				"models": "test-model", "group": "default", "setting": tc.update,
			}
			if !tc.omitType {
				patch["type"] = channelType
			}
			request, err = common.Marshal(patch)
			require.NoError(t, err)
			response = putUpdateChannel(t, rootID, common.RoleRootUser, string(request))
			require.Equal(t, http.StatusOK, response.Code)
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.Equal(t, tc.updateError == "", result.Success, response.Body.String())
			stored, err := model.GetChannelById(created.Id, true)
			require.NoError(t, err)
			require.NotNil(t, stored.Setting)
			if tc.updateError != "" {
				assert.Contains(t, response.Body.String(), tc.updateError)
				assert.JSONEq(t, tc.initial, *stored.Setting)
				assert.Equal(t, name, stored.Name, "rejected updates must not modify other fields")
				assert.Equal(t, initialType, stored.Type)
			} else {
				assert.JSONEq(t, tc.update, *stored.Setting)
				assert.Equal(t, "updated-"+name, stored.Name)
				assert.Equal(t, channelType, stored.Type)
			}
			assert.Equal(t, tc.wantEndpoints, stored.GetSetting().SupportedEndpoints)
			assert.Equal(t, created.Key, stored.Key)
		})
	}
}

func TestChannelUpstreamURLsPersistAndPreserveLegacySaves(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeAnthropic} {
		t.Run(fmt.Sprintf("type=%d", channelType), func(t *testing.T) {
			previousCache := common.MemoryCacheEnabled
			common.MemoryCacheEnabled = true
			t.Cleanup(func() { common.MemoryCacheEnabled = previousCache })
			const scalar = "https://legacy.example.test/prefix"
			setting := `{"base_urls":[" https://first.example.test/api/v1 ","http://second.example.test/prefix"],"homepage_url":" https://home.example.test/docs?q=guide#start ","future_option":{"keep":true},"proxy":""}`
			payload, err := common.Marshal(AddChannelRequest{Mode: "single", Channel: &model.Channel{
				Name: t.Name(), Type: channelType, Key: "upstream-url-fixture-secret", Models: "test-model", Group: "default", BaseURL: common.GetPointer(scalar), Setting: &setting,
				ChannelInfo: model.ChannelInfo{MultiKeyUpstreamProtocols: map[int]string{0: "responses"}},
			}})
			require.NoError(t, err)
			response := postAddChannel(t, rootID, common.RoleRootUser, string(payload))
			var result struct {
				Success bool `json:"success"`
				Data    struct {
					ID int `json:"id"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			created, err := model.GetChannelById(result.Data.ID, true)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, created.Delete()) })
			assert.Equal(t, "inherit", created.KeyUpstreamProtocol(0), "creation cannot assign the read-only allocation projection")
			assert.Equal(t, scalar, created.GetBaseURL(), "the runtime scalar getter is unchanged")
			assert.Equal(t, []string{"https://first.example.test/api/v1", "http://second.example.test/prefix"}, created.GetBaseURLs())
			assert.Equal(t, "https://home.example.test/docs?q=guide#start", created.GetHomepageURL())
			assert.Contains(t, *created.Setting, `"future_option":{"keep":true}`)
			poolCopy := created.GetBaseURLs()
			poolCopy[0] = "https://caller.example.test"
			assert.Equal(t, "https://first.example.test/api/v1", created.GetBaseURLs()[0])
			model.InitChannelCache()
			response = putUpdateChannel(t, rootID, common.RoleRootUser, fmt.Sprintf(`{"id":%d,"type":%d}`, created.Id, constant.ChannelTypeAzure))
			var rejected struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &rejected))
			assert.False(t, rejected.Success, "an omitted setting must not bypass the pool provider guard")
			unchanged, err := model.GetChannelById(created.Id, true)
			require.NoError(t, err)
			assert.Equal(t, channelType, unchanged.Type)
			assert.Equal(t, created.Setting, unchanged.Setting)
			// The typed channel helper uses the freshly locked row, not the
			// controller's pre-transaction read, for omitted additive properties.
			newer, err := model.UpdateChannelConfigAtomic(created.Id, model.ChannelConfigEdit{Apply: func(_ *model.Channel, stored *model.Channel) error {
				stored.Setting = common.GetPointer(`{"base_urls":["https://concurrent.example.test/v1"],"homepage_url":"https://concurrent.example.test/home","future_option":{"keep":true}}`)
				return nil
			}})
			require.NoError(t, err)
			legacy, err := model.UpdateChannelConfigAtomic(created.Id, model.ChannelConfigEdit{Apply: func(_ *model.Channel, stored *model.Channel) error {
				stored.Setting = common.GetPointer(`{"proxy":"","future_option":{"keep":true}}`)
				return nil
			}})
			require.NoError(t, err)
			assert.Equal(t, newer.GetBaseURLs(), legacy.GetBaseURLs())
			assert.Equal(t, newer.GetHomepageURL(), legacy.GetHomepageURL())
			_, err = model.UpdateChannelConfigAtomic(created.Id, model.ChannelConfigEdit{Apply: func(_ *model.Channel, stored *model.Channel) error {
				stored.Setting = created.Setting
				return nil
			}})
			require.NoError(t, err)

			for _, tc := range []struct {
				name     string
				setting  *string
				wantPool []string
				wantHome string
			}{
				{name: "omitted setting", wantPool: []string{"https://first.example.test/api/v1", "http://second.example.test/prefix"}, wantHome: "https://home.example.test/docs?q=guide#start"},
				{name: "old editor", setting: common.GetPointer(`{"proxy":"","future_option":{"keep":true}}`), wantPool: []string{"https://first.example.test/api/v1", "http://second.example.test/prefix"}, wantHome: "https://home.example.test/docs?q=guide#start"},
				{name: "null homepage", setting: common.GetPointer(`{"homepage_url":null,"future_option":{"keep":true}}`), wantPool: []string{"https://first.example.test/api/v1", "http://second.example.test/prefix"}, wantHome: "https://first.example.test/api/v1"},
				{name: "empty pool", setting: common.GetPointer(`{"base_urls":[],"homepage_url":"","future_option":{"keep":true}}`), wantPool: []string{scalar}, wantHome: scalar},
				{name: "replace pool", setting: common.GetPointer(`{"base_urls":[" https://new.example.test/path "],"future_option":{"keep":true}}`), wantPool: []string{"https://new.example.test/path"}, wantHome: "https://new.example.test/path"},
				{name: "null pool", setting: common.GetPointer(`{"base_urls":null,"future_option":{"keep":true}}`), wantPool: []string{scalar}, wantHome: scalar},
			} {
				t.Run(tc.name, func(t *testing.T) {
					patch := map[string]any{"id": created.Id, "name": tc.name}
					if tc.setting != nil {
						patch["setting"] = *tc.setting
					}
					payload, err := common.Marshal(patch)
					require.NoError(t, err)
					response := putUpdateChannel(t, rootID, common.RoleRootUser, string(payload))
					var saved struct {
						Success bool `json:"success"`
					}
					require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
					require.True(t, saved.Success, response.Body.String())
					stored, err := model.GetChannelById(created.Id, true)
					require.NoError(t, err)
					assert.Equal(t, tc.wantPool, stored.GetBaseURLs())
					assert.Equal(t, tc.wantHome, stored.GetHomepageURL())
					assert.Equal(t, scalar, stored.GetBaseURL())
					assert.Contains(t, *stored.Setting, `"future_option":{"keep":true}`)
					assert.Equal(t, created.Key, stored.Key)
					cached, err := model.CacheGetChannel(created.Id)
					require.NoError(t, err)
					assert.Equal(t, stored.Setting, cached.Setting, "the committed settings publish immediately")
					assert.NotContains(t, response.Body.String(), created.Key)
				})
			}
		})
	}
	maxPool := make([]string, 16)
	for i := range maxPool {
		maxPool[i] = fmt.Sprintf("https://boundary-%d.example.test/v1", i)
	}
	prefix := "https://length.example.test/"
	maxPool[0] = prefix + strings.Repeat("x", 2048-len(prefix))
	encoded, err := common.Marshal(map[string]any{"base_urls": maxPool})
	require.NoError(t, err)
	boundary := &model.Channel{Type: constant.ChannelTypeOpenAI, Setting: common.GetPointer(string(encoded))}
	require.NoError(t, boundary.NormalizeUpstreamSettings())
	assert.Equal(t, maxPool, boundary.GetBaseURLs(), "both inclusive URL bounds are accepted")
	fallback := &model.Channel{Type: constant.ChannelTypeOpenAI}
	assert.Equal(t, []string{constant.GetChannelBaseURL(fallback.Type)}, fallback.GetBaseURLs())
	assert.Equal(t, constant.GetChannelBaseURL(fallback.Type), fallback.GetHomepageURL())
}

func TestChannelUpstreamURLsRejectUnsafeConfiguration(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	tooMany := make([]string, 17)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("https://pool-%d.example.test/path", i)
	}
	for _, tc := range []struct {
		name        string
		channelType int
		settings    map[string]any
	}{
		{name: "too many", settings: map[string]any{"base_urls": tooMany}},
		{name: "duplicate trimmed", settings: map[string]any{"base_urls": []string{"https://a.example.test", " https://a.example.test "}}},
		{name: "empty member", settings: map[string]any{"base_urls": []string{" "}}},
		{name: "relative", settings: map[string]any{"base_urls": []string{"/v1"}}},
		{name: "scheme", settings: map[string]any{"base_urls": []string{"file:///tmp/key"}}},
		{name: "userinfo", settings: map[string]any{"base_urls": []string{"https://user:password@example.test"}}},
		{name: "query", settings: map[string]any{"base_urls": []string{"https://example.test/v1?key=secret"}}},
		{name: "fragment", settings: map[string]any{"base_urls": []string{"https://example.test/v1#section"}}},
		{name: "backslash", settings: map[string]any{"base_urls": []string{`https://example.test\path`}}},
		{name: "control", settings: map[string]any{"base_urls": []string{"https://example.test/path\n"}}},
		{name: "escaped control", settings: map[string]any{"base_urls": []string{"https://example.test/%0a"}}},
		{name: "escaped backslash", settings: map[string]any{"base_urls": []string{"https://example.test/%5cpath"}}},
		{name: "oversized", settings: map[string]any{"base_urls": []string{"https://example.test/" + strings.Repeat("x", 2048)}}},
		{name: "homepage credentials", settings: map[string]any{"homepage_url": "https://user:password@example.test/docs"}},
		{name: "homepage scheme", settings: map[string]any{"homepage_url": "javascript:alert(1)"}},
		{name: "homepage control", settings: map[string]any{"homepage_url": "https://example.test/docs?x=%0d"}},
		{name: "unsupported pool", channelType: constant.ChannelTypeAzure, settings: map[string]any{"base_urls": []string{"https://example.test"}}},
		{name: "unsupported homepage", channelType: constant.ChannelTypeAzure, settings: map[string]any{"homepage_url": "https://example.test/docs"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channelType := tc.channelType
			if channelType == 0 {
				channelType = constant.ChannelTypeOpenAI
			}
			encoded, err := common.Marshal(tc.settings)
			require.NoError(t, err)
			payload, err := common.Marshal(AddChannelRequest{Mode: "single", Channel: &model.Channel{Name: t.Name(), Type: channelType, Key: "unsafe-url-fixture-secret", Models: "m", Group: "default", Setting: common.GetPointer(string(encoded))}})
			require.NoError(t, err)
			response := postAddChannel(t, rootID, common.RoleRootUser, string(payload))
			var result struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.False(t, result.Success, response.Body.String())
			assert.NotContains(t, response.Body.String(), "password")
			assert.NotContains(t, response.Body.String(), "unsafe-url-fixture-secret")
			var count int64
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", t.Name()).Count(&count).Error)
			assert.Zero(t, count)
			channel := &model.Channel{Name: t.Name(), Type: channelType, Key: "unsafe-url-fixture-secret", Models: "m", Group: "default", Setting: common.GetPointer(`{"future_option":true}`)}
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			payload, err = common.Marshal(map[string]any{"id": channel.Id, "name": "must-not-save", "setting": string(encoded)})
			require.NoError(t, err)
			response = putUpdateChannel(t, rootID, common.RoleRootUser, string(payload))
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.False(t, result.Success, response.Body.String())
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, channel.Name, stored.Name)
			assert.Equal(t, channel.Setting, stored.Setting)
		})
	}
}

func TestAddChannelReturnsCreatedIDs(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	const firstKey, secondKey = "sk-create-id-first", "sk-create-id-second"
	const vertexArray = `["", {"project_id":"one"}, " \n ", " {\"project_id\":\"two\"} ", {"project_id":"one"}, null, 42]`
	vertexKeys := []string{`{"project_id":"one"}`, `{"project_id":"two"}`, `{"project_id":"one"}`, "null", "42"}
	const vertexSingle = `{
  "project_id": "single",
  "type": "service_account"
}`
	batchKeys := make([]string, 51)
	batchIndices := make([]int, len(batchKeys))
	for i := range batchKeys {
		batchKeys[i] = fmt.Sprintf("sk-create-id-%02d", i)
		batchIndices[i] = i + 1
	}
	for _, tc := range []struct {
		name             string
		mode             string
		key              string
		channelType      int
		settings         string
		wantKeys         []string
		wantInputIndices []int
	}{
		{name: "single", mode: "single", key: firstKey, wantKeys: []string{firstKey}, wantInputIndices: []int{0}},
		{name: "batch duplicate keys", mode: "batch", key: "\n" + firstKey + "\n\n" + firstKey + "\n" + secondKey, wantKeys: []string{firstKey, firstKey, secondKey}, wantInputIndices: []int{1, 3, 4}},
		{name: "batch one channel", mode: "batch", key: firstKey + "\n", wantKeys: []string{firstKey}, wantInputIndices: []int{0}},
		{name: "batch preserves whitespace", mode: "batch", key: "\n \n" + firstKey, wantKeys: []string{" ", firstKey}, wantInputIndices: []int{1, 2}},
		{name: "multi to single", mode: "multi_to_single", key: "\n " + firstKey + " \n\n" + secondKey + "\n", wantKeys: []string{firstKey + "\n" + secondKey}, wantInputIndices: []int{1, 3}},
		{name: "multi preserves trimmed blank", mode: "multi_to_single", key: firstKey + "\n \n" + secondKey, wantKeys: []string{firstKey + "\n\n" + secondKey}, wantInputIndices: []int{0, 1, 2}},
		{name: "multi whitespace only", mode: "multi_to_single", key: " ", wantKeys: []string{}, wantInputIndices: []int{}},
		{name: "multiple chunks", mode: "batch", key: "\n" + strings.Join(batchKeys, "\n"), wantKeys: batchKeys, wantInputIndices: batchIndices},
		{name: "empty batch", mode: "batch", key: "\n", wantKeys: []string{}, wantInputIndices: []int{}},
		{name: "vertex array", mode: "batch", key: vertexArray, channelType: constant.ChannelTypeVertexAi, wantKeys: vertexKeys, wantInputIndices: []int{1, 3, 4, 5, 6}},
		{name: "vertex multi", mode: "multi_to_single", key: vertexArray, channelType: constant.ChannelTypeVertexAi, wantKeys: []string{strings.Join(vertexKeys, "\n")}, wantInputIndices: []int{1, 3, 4, 5, 6}},
		{name: "single multiline json", mode: "single", key: vertexSingle, channelType: constant.ChannelTypeVertexAi, wantKeys: []string{vertexSingle}, wantInputIndices: []int{0}},
		{name: "vertex api key batch", mode: "batch", key: "\n" + firstKey + "\n\n" + secondKey, channelType: constant.ChannelTypeVertexAi, settings: `{"vertex_key_type":"api_key"}`, wantKeys: []string{firstKey, secondKey}, wantInputIndices: []int{1, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := "created-id-" + tc.name
			existing := &model.Channel{Name: name, Type: 1, Key: firstKey, Models: "test-model", Group: "default"}
			require.NoError(t, existing.Insert())
			t.Cleanup(func() {
				var ids []int
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", name).Pluck("id", &ids).Error)
				_, err := model.BatchDeleteChannels(ids)
				require.NoError(t, err)
			})
			channel := &model.Channel{Name: name, Type: tc.channelType, Key: tc.key, Models: "test-model", Group: "default", OtherSettings: tc.settings}
			if channel.Type == 0 {
				channel.Type = constant.ChannelTypeOpenAI
			}
			if channel.Type == constant.ChannelTypeVertexAi {
				channel.Other = `{"default":"us-central1"}`
			}
			request, err := common.Marshal(AddChannelRequest{Mode: tc.mode, Channel: channel})
			require.NoError(t, err)
			response := postAddChannel(t, rootID, common.RoleRootUser, string(request))
			require.Equal(t, http.StatusOK, response.Code)
			var result struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
				Data    struct {
					ID      *int  `json:"id"`
					IDs     []int `json:"ids"`
					Results []struct {
						InputIndex int `json:"input_index"`
						ChannelID  int `json:"channel_id"`
					} `json:"results"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			assert.Empty(t, result.Message)
			require.NotNil(t, result.Data.IDs, "empty creations must return an array, not null")
			require.Len(t, result.Data.IDs, len(tc.wantKeys))
			assert.NotContains(t, result.Data.IDs, existing.Id)
			var created []model.Channel
			require.NoError(t, model.DB.Where("name = ? AND id <> ?", name, existing.Id).Order("id").Find(&created).Error)
			require.Len(t, created, len(tc.wantKeys))
			for i, channel := range created {
				assert.Positive(t, result.Data.IDs[i])
				assert.Equal(t, channel.Id, result.Data.IDs[i])
				assert.Equal(t, tc.wantKeys[i], channel.Key)
				assert.Equal(t, tc.mode == "multi_to_single", channel.ChannelInfo.IsMultiKey)
			}
			require.NotNil(t, result.Data.Results, "empty creations must return an empty results array")
			require.Len(t, result.Data.Results, len(tc.wantInputIndices))
			results := make([]map[string]int, 0, len(tc.wantInputIndices))
			for i, inputIndex := range tc.wantInputIndices {
				channelIndex := i
				if tc.mode == "multi_to_single" {
					channelIndex = 0
				}
				assert.Equal(t, inputIndex, result.Data.Results[i].InputIndex)
				assert.Equal(t, created[channelIndex].Id, result.Data.Results[i].ChannelID)
				results = append(results, map[string]int{"input_index": inputIndex, "channel_id": created[channelIndex].Id})
			}
			if tc.mode == "multi_to_single" && len(created) == 1 {
				assert.Equal(t, len(tc.wantInputIndices), created[0].ChannelInfo.MultiKeySize)
			}
			data := map[string]any{"ids": result.Data.IDs, "results": results}
			if len(created) == 1 {
				require.NotNil(t, result.Data.ID)
				assert.Equal(t, created[0].Id, *result.Data.ID)
				data["id"] = created[0].Id
			} else {
				assert.Nil(t, result.Data.ID)
			}
			expected, err := common.Marshal(map[string]any{"success": true, "message": "", "data": data})
			require.NoError(t, err)
			assert.JSONEq(t, string(expected), response.Body.String(), "the response must contain only IDs, not channel credentials")
		})
	}
}

func TestAddChannelInvalidVertexBatchDoesNotReturnResults(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	for _, mode := range []string{"batch", "multi_to_single"} {
		for _, key := range []string{"[]", `["", "  "]`, "[{"} {
			t.Run(mode+"/"+key, func(t *testing.T) {
				request, err := common.Marshal(AddChannelRequest{Mode: mode, Channel: &model.Channel{
					Name: "invalid-vertex-array", Type: constant.ChannelTypeVertexAi, Key: key,
					Models: "test-model", Group: "default", Other: `{"default":"us-central1"}`,
				}})
				require.NoError(t, err)
				response := postAddChannel(t, rootID, common.RoleRootUser, string(request))
				assert.Equal(t, http.StatusOK, response.Code)
				var result map[string]any
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
				assert.Equal(t, false, result["success"])
				assert.NotEmpty(t, result["message"])
				assert.NotContains(t, result, "data")
				var count int64
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "invalid-vertex-array").Count(&count).Error)
				assert.Zero(t, count)
			})
		}
	}
}

func TestAddChannelRollbackDoesNotReturnIDs(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	// Force a real database error in the second chunk, after the first 50 rows
	// received IDs. This constraint exists only in the isolated test database.
	column := `"key"`
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		column = "`key`(191)"
	}
	const indexName = "channel_create_test_unique_key"
	require.NoError(t, model.DB.Exec("CREATE UNIQUE INDEX "+indexName+" ON channels ("+column+")").Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Migrator().DropIndex(&model.Channel{}, indexName)) })
	keys := make([]string, 51)
	for i := range keys[:50] {
		keys[i] = fmt.Sprintf("sk-create-rollback-%02d", i)
	}
	keys[50] = keys[0]
	request, err := common.Marshal(AddChannelRequest{Mode: "batch", Channel: &model.Channel{
		Name: "created-id-rollback", Type: 1, Key: strings.Join(keys, "\n"), Models: "test-model", Group: "default",
	}})
	require.NoError(t, err)
	response := postAddChannel(t, rootID, common.RoleRootUser, string(request))
	assert.Equal(t, http.StatusOK, response.Code)
	var result map[string]any
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.Equal(t, false, result["success"])
	assert.NotEmpty(t, result["message"])
	assert.NotContains(t, result, "data")
	var channels, abilities int64
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "created-id-rollback").Count(&channels).Error)
	require.NoError(t, model.DB.Model(&model.Ability{}).Count(&abilities).Error)
	assert.Zero(t, channels)
	assert.Zero(t, abilities)
}

func TestAddChannelPanicRollsBackWithoutSuccess(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	database := model.DB
	channelCreates := 0
	const callback = "test:channel-create-panic"
	require.NoError(t, database.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "channels" {
			channelCreates++
			if channelCreates == 2 {
				panic("second channel chunk failed")
			}
		}
	}))
	t.Cleanup(func() { require.NoError(t, database.Callback().Create().Remove(callback)) })
	keys := make([]string, 51)
	for i := range keys {
		keys[i] = fmt.Sprintf("sk-create-panic-%02d", i)
	}
	request, err := common.Marshal(AddChannelRequest{Mode: "batch", Channel: &model.Channel{
		Name: "created-id-panic", Type: 1, Key: strings.Join(keys, "\n"), Models: "test-model", Group: "default",
	}})
	require.NoError(t, err)
	require.PanicsWithValue(t, "second channel chunk failed", func() {
		postAddChannel(t, rootID, common.RoleRootUser, string(request))
	}, "a rolled-back transaction must not reach the success response")
	assert.Equal(t, 2, channelCreates)
	var channels, abilities int64
	require.NoError(t, database.Model(&model.Channel{}).Where("name = ?", "created-id-panic").Count(&channels).Error)
	require.NoError(t, database.Model(&model.Ability{}).Count(&abilities).Error)
	assert.Zero(t, channels)
	assert.Zero(t, abilities)
}
