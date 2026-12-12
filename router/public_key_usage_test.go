package router

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const publicUsagePath = "/api/key-usage/lookup"
const publicUsageOption = "token_setting.public_usage_enabled"

func publicUsageFixture(t *testing.T) (*cpaFixture, *model.Token) {
	t.Helper()
	fixture := newCPAFixture(t)
	require.NoError(t, fixture.database.AutoMigrate(&model.Token{}, &model.Log{}))
	require.NoError(t, model.MigrateUsageStatistics(fixture.database))
	require.NoError(t, model.MigrateUsageEventBackfill(fixture.database))
	previousChallenge, previousCrypto := common.TurnstileCheckEnabled, common.CryptoSecret
	common.TurnstileCheckEnabled = false
	common.CryptoSecret = "synthetic-public-usage-subject/" + t.Name()
	t.Cleanup(func() { common.TurnstileCheckEnabled, common.CryptoSecret = previousChallenge, previousCrypto })
	response := fixture.request(t, http.MethodPut, "/api/option/", fixture.browser, "", map[string]any{"key": publicUsageOption, "value": "true"})
	require.Contains(t, response.Body.String(), `"success":true`)
	token := &model.Token{UserId: fixture.root.Id, Key: "syntheticPublicUsageCredentialA1B2C3", Status: common.TokenStatusEnabled,
		Name: "private-token-name", RemainQuota: 321, UsedQuota: 77, ExpiredTime: -1, AllowUserQuotaQuery: true}
	require.NoError(t, token.Insert())
	return fixture, token
}

func publicUsageRequest(t *testing.T, fixture *cpaFixture, ip, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, publicUsagePath, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = ip + ":12345"
	response := httptest.NewRecorder()
	fixture.engine.ServeHTTP(response, request)
	return response
}

func TestPublicKeyUsageLookupUniformFailuresAndCurrentAuthorization(t *testing.T) {
	fixture, token := publicUsageFixture(t)
	for index, input := range []string{`{}`, `{"api_key":"missingCredential123"}`, `{"api_key":""}`, `{"api_key":null}`, `{"api_key":"a-b"}`, `{"api_key":"x"} {}`, `{"api_key":"x","unexpected":true}`} {
		response := publicUsageRequest(t, fixture, fmt.Sprintf("198.18.1.%d", index+1), input)
		assert.Equal(t, http.StatusUnauthorized, response.Code, response.Body.String())
		assert.JSONEq(t, `{"success":false,"code":"KEY_USAGE_UNAVAILABLE","message":"Invalid parameters","message_key":"Invalid parameters"}`, response.Body.String())
		assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
		assert.Empty(t, response.Header().Values("Set-Cookie"))
	}
	for index, update := range []map[string]any{
		{"status": common.TokenStatusExpired, "expired_time": time.Now().Add(-time.Hour).Unix()},
		{"status": common.TokenStatusDisabled, "expired_time": int64(-1)},
		{"status": common.TokenStatusEnabled, "allow_ips": "203.0.113.0/24"},
	} {
		require.NoError(t, fixture.database.Session(&gorm.Session{Logger: logger.Discard}).Model(token).Updates(update).Error)
		response := publicUsageRequest(t, fixture, fmt.Sprintf("198.18.2.%d", index+1), `{"api_key":"`+token.Key+`"}`)
		assert.Equal(t, http.StatusUnauthorized, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), `"code":"KEY_USAGE_UNAVAILABLE"`)
		assert.NotContains(t, response.Body.String(), token.Key)
	}
	require.NoError(t, fixture.database.Session(&gorm.Session{Logger: logger.Discard}).Model(token).Updates(map[string]any{"status": common.TokenStatusEnabled, "allow_ips": ""}).Error)
	require.NoError(t, fixture.database.Model(fixture.root).Update("status", common.UserStatusDisabled).Error)
	response := publicUsageRequest(t, fixture, "198.18.3.1", `{"api_key":"`+token.Key+`"}`)
	assert.Equal(t, http.StatusUnauthorized, response.Code, response.Body.String())
	assert.NotContains(t, fixture.logs.String()+fixture.appLogs.String(), token.Key)
}

func TestPublicKeyUsageLookupProjectsOnlyItsDurableFactsAndSafeRecentRows(t *testing.T) {
	fixture, token := publicUsageFixture(t)
	now := time.Now().Unix()
	for index, fact := range []struct {
		tokenID int
		at      int64
		kind    model.UsageEventKind
		quota   int64
	}{
		{token.Id, now - 60, model.UsageEventKindConsume, 12},
		{token.Id, now - 2*86400, model.UsageEventKindConsume, 30},
		{token.Id, now - 30, model.UsageEventKindRefund, 3},
		{token.Id + 100, now - 60, model.UsageEventKindConsume, 999},
	} {
		uid := fmt.Sprintf("%032x", index+1)
		_, err := model.PrepareUsageEvent(t.Context(), model.UsageEventInput{
			Identity:        model.UsageEventIdentity{SourceNamespace: model.UsageLiveSourceNamespace(), SourceKind: model.UsageEventSourceRelay, OccurrenceUID: uid},
			CollectionEpoch: model.UsageLiveCollectionEpoch(), Kind: fact.kind, OccurredAt: fact.at,
			UserID: int64(token.UserId), TokenID: int64(fact.tokenID), QuotaMagnitude: fact.quota, PromptTokens: 2, CompletionTokens: 3,
			KnownMask: model.UsageEventKnownUserID | model.UsageEventKnownTokenID | model.UsageEventKnownQuota | model.UsageEventKnownPromptTokens | model.UsageEventKnownCompletionTokens,
		}, model.UsageEventSourceReady)
		require.NoError(t, err)
	}
	for index := range 23 {
		require.NoError(t, fixture.database.Create(&model.Log{UserId: token.UserId, TokenId: token.Id, CreatedAt: now - int64(index), Type: model.LogTypeConsume,
			Quota: 12, PromptTokens: 2, CompletionTokens: 3, Username: "private-owner", ChannelId: 97, ModelName: "private-model",
			Content: "https://private-upstream.invalid synthetic-private-content", Other: `{"admin_info":{"key":"synthetic-private-key"}}`, Ip: "203.0.113.9"}).Error)
	}
	response := publicUsageRequest(t, fixture, "198.18.4.1", `{"api_key":"sk-`+token.Key+`"}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result struct {
		Success bool `json:"success"`
		Data    struct {
			Remaining int    `json:"remaining_quota"`
			Used      int    `json:"used_quota"`
			Unlimited bool   `json:"unlimited"`
			Expires   *int64 `json:"expires_at"`
			Status    string `json:"status"`
			Usage     map[string]struct {
				ConsumeCount int64 `json:"consume_count"`
				Quota        int64 `json:"quota"`
				RefundQuota  int64 `json:"refund_quota"`
				Coverage     struct {
					Complete bool `json:"complete"`
				} `json:"coverage"`
			} `json:"usage"`
			Recent []map[string]common.RawMessage `json:"recent_logs"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success)
	assert.Equal(t, 321, result.Data.Remaining)
	assert.Equal(t, 77, result.Data.Used)
	assert.Nil(t, result.Data.Expires)
	assert.Equal(t, "enabled", result.Data.Status)
	assert.EqualValues(t, 1, result.Data.Usage["24h"].ConsumeCount)
	assert.EqualValues(t, 12, result.Data.Usage["24h"].Quota)
	assert.EqualValues(t, 3, result.Data.Usage["24h"].RefundQuota)
	assert.EqualValues(t, 2, result.Data.Usage["7d"].ConsumeCount)
	assert.EqualValues(t, 42, result.Data.Usage["7d"].Quota)
	assert.False(t, result.Data.Usage["7d"].Coverage.Complete)
	require.Len(t, result.Data.Recent, 20)
	for _, row := range result.Data.Recent {
		assert.Len(t, row, 7)
		for key := range row {
			assert.Contains(t, []string{"created_at", "type", "quota", "prompt_tokens", "completion_tokens", "use_time", "is_stream"}, key)
		}
	}
	for _, secret := range []string{token.Key, "private-owner", "private-token-name", "private-upstream", "private-model", "private-content", "synthetic-private-key", "channel", "user_id", "token_id", "request_id"} {
		assert.NotContains(t, response.Body.String(), secret)
	}
	require.NoError(t, fixture.database.Where("token_id = ?", token.Id).Delete(&model.Log{}).Error)
	response = publicUsageRequest(t, fixture, "198.18.4.2", `{"api_key":"`+token.Key+`"}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.EqualValues(t, 42, result.Data.Usage["7d"].Quota, "diagnostic retention never changes the durable subtotal")
	assert.Empty(t, result.Data.Recent)
}

func TestPublicKeyUsageLookupLimitsKeysAndIPsAndFailsClosedOnRedisError(t *testing.T) {
	fixture, _ := publicUsageFixture(t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	previous, previousEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	closed := false
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = previous, previousEnabled
		if !closed {
			assert.NoError(t, client.Close())
		}
	})
	for index := range 5 {
		response := publicUsageRequest(t, fixture, fmt.Sprintf("198.18.5.%d", index+1), `{"api_key":"sameMissingCredential012345"}`)
		assert.Equal(t, http.StatusUnauthorized, response.Code)
	}
	limited := publicUsageRequest(t, fixture, "198.18.5.99", `{"api_key":"sk-sameMissingCredential012345"}`)
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
	assert.NotEmpty(t, limited.Header().Get("Retry-After"))
	for index := range 20 {
		response := publicUsageRequest(t, fixture, "198.18.6.1", fmt.Sprintf(`{"api_key":"differentMissingCredential%d"}`, index))
		assert.Equal(t, http.StatusUnauthorized, response.Code)
	}
	limited = publicUsageRequest(t, fixture, "198.18.6.1", `{"api_key":"anotherMissingCredential"}`)
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
	for _, key := range server.Keys() {
		assert.NotContains(t, key, "Credential")
	}
	require.NoError(t, client.Close())
	closed = true
	failed := publicUsageRequest(t, fixture, "198.18.6.2", `{"api_key":"missingWhileRedisIsDown"}`)
	assert.Equal(t, http.StatusServiceUnavailable, failed.Code, "a configured coordinator failure never falls back to local allowance")
	assert.NotContains(t, failed.Body.String()+fixture.logs.String(), "missingWhileRedisIsDown")
}

func TestPublicKeyUsageLookupOptInAndChallengeStayServerEnforced(t *testing.T) {
	fixture, token := publicUsageFixture(t)
	admin := &model.User{Username: "public-usage-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "public-usage-admin"}
	require.NoError(t, fixture.database.Create(admin).Error)
	pat := createAdminSurfacePAT(t, admin.Id, authz.Permission{Resource: "option", Action: authz.ActionWrite})
	denied := fixture.request(t, http.MethodPut, "/api/option/", pat, "", map[string]any{"key": publicUsageOption, "value": "false"})
	assert.Equal(t, http.StatusForbidden, denied.Code)
	for _, invalid := range []string{"1", "TRUE", "", "false ", "null"} {
		require.Error(t, model.UpdateOption(publicUsageOption, invalid))
	}
	require.NoError(t, fixture.database.Model(&model.Option{}).Where(map[string]any{"key": publicUsageOption}).Update("value", "false").Error)
	response := publicUsageRequest(t, fixture, "198.18.7.1", `{"api_key":"`+token.Key+`"}`)
	assert.Equal(t, http.StatusNotFound, response.Code, "the gate reads committed SQL rather than a stale runtime true")
	require.NoError(t, fixture.database.Model(&model.Option{}).Where(map[string]any{"key": publicUsageOption}).Update("value", "true").Error)
	common.TurnstileCheckEnabled = true
	response = publicUsageRequest(t, fixture, "198.18.7.2", `{"api_key":"`+token.Key+`"}`)
	assert.Equal(t, http.StatusUnauthorized, response.Code, "server-side challenge policy rejects a missing proof")
	assert.JSONEq(t, `{"success":false,"code":"KEY_USAGE_UNAVAILABLE","message":"Invalid parameters","message_key":"Invalid parameters"}`, response.Body.String())
	assert.NotContains(t, response.Body.String()+fixture.appLogs.String(), token.Key)
}

func TestPublicKeyUsageLookupRequiresKnownTokenAttributionAndMeasures(t *testing.T) {
	for index, missing := range []model.UsageEventKnownMask{model.UsageEventKnownTokenID, model.UsageEventKnownUserID, model.UsageEventKnownQuota} {
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			fixture, token := publicUsageFixture(t)
			input := model.UsageEventInput{
				Identity:        model.UsageEventIdentity{SourceNamespace: model.UsageLiveSourceNamespace(), SourceKind: model.UsageEventSourceRelay, OccurrenceUID: "00000000000000000000000000000099"},
				CollectionEpoch: model.UsageLiveCollectionEpoch(), Kind: model.UsageEventKindConsume, OccurredAt: time.Now().Add(-time.Minute).Unix(),
				UserID: int64(token.UserId), TokenID: int64(token.Id), QuotaMagnitude: 17, PromptTokens: 2, CompletionTokens: 3,
				KnownMask: model.UsageEventKnownUserID | model.UsageEventKnownTokenID | model.UsageEventKnownQuota | model.UsageEventKnownPromptTokens | model.UsageEventKnownCompletionTokens,
			}
			input.KnownMask &^= missing
			switch missing {
			case model.UsageEventKnownUserID:
				input.UserID = 0
			case model.UsageEventKnownTokenID:
				input.TokenID = 0
			case model.UsageEventKnownQuota:
				input.QuotaMagnitude = 0
			}
			_, err := model.PrepareUsageEvent(t.Context(), input, model.UsageEventSourceReady)
			require.NoError(t, err)
			response := publicUsageRequest(t, fixture, "198.18.8.1", `{"api_key":"`+token.Key+`"}`)
			assert.Equal(t, http.StatusServiceUnavailable, response.Code, "unknown ownership/measures cannot become a successful zero subtotal")
			assert.NotContains(t, response.Body.String(), `"usage"`)
		})
	}
}

func TestPublicKeyUsageLookupUsesVerifiedRedisQuotaAndRejectsRevokedDatabaseIdentity(t *testing.T) {
	fixture, token := publicUsageFixture(t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	previous, previousEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = previous, previousEnabled; assert.NoError(t, client.Close()) })
	_, err := model.GetTokenByKey(token.Key, true)
	require.NoError(t, err, "prime through the real signed-cache writer")
	cacheKey := "token:" + common.GenerateHMAC(token.Key)
	require.NoError(t, client.HSet(t.Context(), cacheKey, "RemainQuota", 111, "UsedQuota", 287).Err())
	response := publicUsageRequest(t, fixture, "198.18.8.2", `{"api_key":"`+token.Key+`"}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result struct {
		Data struct {
			Remaining int    `json:"remaining_quota"`
			Used      int    `json:"used_quota"`
			Source    string `json:"quota_source"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.Equal(t, 111, result.Data.Remaining)
	assert.Equal(t, 287, result.Data.Used)
	assert.Equal(t, "redis", result.Data.Source)
	// The cache intentionally remains signed and live. SQL revocation wins.
	require.NoError(t, fixture.database.Session(&gorm.Session{Logger: logger.Discard}).Model(token).Update("status", common.TokenStatusDisabled).Error)
	response = publicUsageRequest(t, fixture, "198.18.8.3", `{"api_key":"`+token.Key+`"}`)
	assert.Equal(t, http.StatusUnauthorized, response.Code)
	assert.NotContains(t, response.Body.String(), `"remaining_quota"`)
	assert.NotContains(t, fixture.logs.String()+fixture.appLogs.String(), token.Key)
}

func TestPublicKeyUsageLookupNeverPassesBearerThroughDashboardAudit(t *testing.T) {
	fixture, token := publicUsageFixture(t)
	request := httptest.NewRequest(http.MethodPost, publicUsagePath, strings.NewReader(`{"api_key":"`+token.Key+`"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token.Key)
	request.RemoteAddr = "198.18.8.4:12345"
	response := httptest.NewRecorder()
	fixture.engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.NotContains(t, fixture.logs.String(), "access_token =", "the public body credential never probes legacy dashboard credentials")
	assert.NotContains(t, fixture.logs.String()+fixture.appLogs.String(), token.Key)
}

func TestPublicKeyUsageLookupRejectsIncompleteRedisQuotaWithoutInventingZero(t *testing.T) {
	for _, field := range []string{"RemainQuota", "UsedQuota", "Id", "CacheMAC"} {
		t.Run(field, func(t *testing.T) {
			fixture, token := publicUsageFixture(t)
			server := miniredis.RunT(t)
			client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
			previous, previousEnabled := common.RDB, common.RedisEnabled
			common.RDB, common.RedisEnabled = client, true
			t.Cleanup(func() {
				common.RDB, common.RedisEnabled = previous, previousEnabled
				assert.NoError(t, client.Close())
			})
			_, err := model.GetTokenByKey(token.Key, true)
			require.NoError(t, err)
			cacheKey := "token:" + common.GenerateHMAC(token.Key)
			require.NoError(t, client.HDel(t.Context(), cacheKey, field).Err())
			response := publicUsageRequest(t, fixture, "198.18.10.1", `{"api_key":"`+token.Key+`"}`)
			assert.Equal(t, http.StatusServiceUnavailable, response.Code, response.Body.String())
			assert.NotContains(t, response.Body.String(), `"remaining_quota"`)
			assert.NotContains(t, response.Body.String()+fixture.logs.String()+fixture.appLogs.String(), token.Key)
			assert.False(t, client.HExists(t.Context(), cacheKey, field).Val(), "lookup cannot repair a signed cache from lagging SQL")
		})
	}
}

func TestPublicKeyUsageLookupBoundsSlowBodyAtRealHTTPRoute(t *testing.T) {
	fixture, _ := publicUsageFixture(t)
	server := httptest.NewServer(fixture.engine)
	t.Cleanup(server.Close)
	connection, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "tcp", strings.TrimPrefix(server.URL, "http://"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, connection.SetDeadline(time.Now().Add(8*time.Second)))
	_, err = io.WriteString(connection, "POST "+publicUsagePath+" HTTP/1.1\r\nHost: example.com\r\nContent-Type: application/json\r\nContent-Length: 1024\r\nConnection: close\r\n\r\n{\"api_key\":\"")
	require.NoError(t, err)
	response, err := http.ReadResponse(bufio.NewReader(connection), &http.Request{Method: http.MethodPost})
	require.NoError(t, err, "the route must interrupt a held-open secret body rather than wait for client EOF")
	defer response.Body.Close()
	assert.Equal(t, http.StatusServiceUnavailable, response.StatusCode)
	assert.Contains(t, response.Header.Get("Cache-Control"), "no-store")
}

type publicUsageObservedBody struct {
	reader io.Reader
	reads  int
}

func (body *publicUsageObservedBody) Read(value []byte) (int, error) {
	body.reads++
	return body.reader.Read(value)
}

func (body *publicUsageObservedBody) Close() error { return nil }

func TestPublicKeyUsageLookupCancelsBeforeReadingAndRejectsURLCredentials(t *testing.T) {
	fixture, token := publicUsageFixture(t)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, publicUsagePath+"?api_key="+token.Key, bytes.NewReader([]byte(`{}`)))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	fixture.engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusUnauthorized, response.Code)
	assert.NotContains(t, response.Body.String(), token.Key)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	body := &publicUsageObservedBody{reader: strings.NewReader(`{"api_key":"` + token.Key + `"}`)}
	request = httptest.NewRequestWithContext(ctx, http.MethodPost, publicUsagePath, nil)
	request.Body = body
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	fixture.engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Zero(t, body.reads, "cancellation is terminal before secret-bearing body reads")
}
