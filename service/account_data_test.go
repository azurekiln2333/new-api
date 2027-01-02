package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// importAccountDataForTest supplies the live root browser session the account
// import handler always passes; proxy writes additionally need the audit
// obligation the handler builds for the proxy.import event.
func importAccountDataForTest(t *testing.T, payload AccountDataPayload) (AccountDataImportResult, error) {
	t.Helper()
	return ImportAccountData(t.Context(), payload, accountDataImportAuthority(t))
}

// accountDataImportAuthority returns the account import authority of a live
// root dashboard session in the current test database.
func accountDataImportAuthority(t *testing.T) AccountDataImportAuthority {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.UserSession{}))
	var user model.User
	if model.DB.Where("username = ?", "data-import-root").First(&user).Error != nil {
		user = model.User{Username: "data-import-root", Password: "unused-password-hash", Role: common.RoleRootUser,
			Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
		require.NoError(t, model.DB.Create(&user).Error)
	}
	var session model.UserSession
	if model.DB.Where("sid = ?", "data-import-root-session").First(&session).Error != nil {
		session = model.UserSession{SID: "data-import-root-session", UserID: user.Id, Version: 1, UserAuthVersion: 1,
			Status: model.UserSessionStatusActive, RefreshHash: strings.Repeat("s", 64), ExpiresAt: time.Now().Add(time.Hour).Unix()}
		require.NoError(t, model.DB.Create(&session).Error)
	}
	identity := model.AuthSessionIdentity{UserID: user.Id, SessionID: session.SID, UserAuthVersion: user.AuthVersion, SessionVersion: session.Version}
	return AccountDataImportAuthority{
		Identity: identity,
		Audit: model.AuditEventDraft{EventId: common.NewRequestId(), Action: "proxy.import", ActorUserId: identity.UserID,
			ActorRole: common.RoleRootUser, Success: true},
	}
}

func accountStoreFixture(t *testing.T) *gorm.DB {
	t.Helper()
	t.Setenv("CRYPTO_SECRET", "synthetic-service-account-key")
	dialect := os.Getenv("TEST_TASK_DB_DIALECT")
	if dialect == "" {
		dialect = os.Getenv("TEST_ACCOUNT_DIALECT")
	}
	if dialect != "" && dialect != "sqlite" {
		t.Setenv("TEST_TASK_DB_DIALECT", dialect)
		db := useProviderPluginDatabase(t)
		db.Logger = logger.Discard
		require.NoError(t, db.AutoMigrate(&model.Account{}, &model.AccountCNB{}, &model.AccountProxyEscrow{}, &model.Proxy{},
			&model.ProxySubscription{}, &model.ProxyNode{}, &model.AuditEventOutbox{}, &model.User{}, &model.UserSession{}))
		return db
	}
	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/accounts.db"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Account{}, &model.AccountCNB{}, &model.AccountProxyEscrow{}, &model.Proxy{},
		&model.ProxySubscription{}, &model.ProxyNode{}, &model.AuditEventOutbox{}, &model.User{}, &model.UserSession{}))
	previous, previousType := model.DB, common.MainDatabaseType()
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = previous
		common.SetMainDatabaseType(previousType)
		connection, err := db.DB()
		require.NoError(t, err)
		assert.NoError(t, connection.Close())
	})
	return db
}

func TestAccountQuotaBucketsPreserveExplicitZeroAndUnknownStates(t *testing.T) {
	zero, credits, used, remaining, resetAt := 0.0, 12.5, 3.5, 9.0, int64(1900000000)
	snapshot := AccountUsageSnapshot{
		FetchedAt: 100,
		QuotaBuckets: []model.AccountQuotaBucket{
			{ID: "cnb.credits", Kind: "credits", Label: "CNB credits", Unit: "credits", State: "known", Total: &credits, Used: &zero, Remaining: &credits, Frozen: &zero, Utilization: &zero, ResetAt: resetAt},
			{ID: "cnb.dev-core-hours", Kind: "core_hours", Label: "Development core hours", Unit: "core_hours", State: "partial", Used: &used, Remaining: &remaining},
			{ID: "cnb.ci-core-hours", Kind: "core_hours", Label: "CI core hours", Unit: "core_hours", State: "unknown"},
			{ID: "codebuddy.enterprise-credits", Kind: "credits", Label: "Enterprise credit balance", Unit: "credits", State: "unlimited"},
		},
	}
	encoded, err := common.Marshal(snapshot)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"used":0`)
	assert.Contains(t, string(encoded), `"frozen":0`)
	assert.Contains(t, string(encoded), `"reset_at":1900000000`)
	assert.Contains(t, string(encoded), `"state":"partial"`)
	assert.Contains(t, string(encoded), `"state":"unknown"`)
	assert.Contains(t, string(encoded), `"state":"unlimited"`)
	var decoded AccountUsageSnapshot
	require.NoError(t, common.Unmarshal(encoded, &decoded))
	require.Len(t, decoded.QuotaBuckets, 4)
	assert.Equal(t, 0.0, *decoded.QuotaBuckets[0].Used, "known zero differs from omitted usage")
	assert.Equal(t, 0.0, *decoded.QuotaBuckets[0].Frozen)
	assert.Nil(t, decoded.QuotaBuckets[2].Total)
	assert.Nil(t, decoded.QuotaBuckets[3].Remaining)
	assert.Equal(t, resetAt, decoded.QuotaBuckets[0].ResetAt)
}

func TestAccountUsageUnsupportedSnapshotOmitsQuotaBuckets(t *testing.T) {
	snapshot := AccountUsageSnapshot{ErrorClass: "unsupported", Message: "Plan usage is not supported for this account", FetchedAt: 100}
	encoded, err := common.Marshal(snapshot)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "quota_buckets")
	var decoded AccountUsageSnapshot
	require.NoError(t, common.Unmarshal(encoded, &decoded))
	assert.Equal(t, "unsupported", decoded.ErrorClass)
	assert.Empty(t, decoded.QuotaBuckets)
}
func TestAccountCredentialSourceImportsPreserveProviderDocuments(t *testing.T) {
	accountStoreFixture(t)
	for _, scenario := range []struct {
		source, name, body, platform string
	}{
		{"native-account-json", "native.json", `{"name":"native input","platform":"anthropic","type":"oauth","credentials":{"access_token":"synthetic-native-access","large":9007199254740993},"priority":0,"schedulable":false}`, "anthropic"},
		{"cliproxy-auth-files", "codex.json", `{"type":"codex","access_token":"synthetic-cpa-access","refresh_token":"synthetic-cpa-refresh","account_id":"synthetic-cpa-id","unknown":{"large":9007199254740993,"enabled":false}}`, "openai"},
		{"cliproxy-auth-files", "antigravity.json", `{"type":"antigravity","access_token":"synthetic-antigravity-access","unknown":{"large":9007199254740993}}`, "antigravity"},
		{"cnb2api-panel", "cnb.json", `{"id":"synthetic-org-id","name":"organization","org":"synthetic-org","repo":"synthetic-org/repo","endpoint":"https://synthetic-workspace-9001.cnb.run","secrets":{"proxyKey":"synthetic-workspace-key","pat":"synthetic-personal-key","registrationToken":"synthetic-registration-key"},"upstreamMode":"inherit","enabled":false}`, "cnb"},
		{"codearts2api", "codearts-synthetic.json", `{"user_id":"synthetic-user","cloud_dragon_token":"synthetic-sts-token","access_key_id":"synthetic-ak","secret_access_key":"synthetic-sk","refresh_token":"synthetic-codearts-refresh","client_id":"bound-client","code_verifier":"bound-verifier","dpop_private_key":{"kty":"EC","crv":"P-256","d":"synthetic-private-key","x":"synthetic-x","y":"synthetic-y"},"unknown":9007199254740993}`, "codearts"},
		{"codebuddy2api", "cn-cli.info", `{"account":{"uid":"synthetic-buddy-id"},"auth":{"accessToken":"synthetic-buddy-access","refreshToken":"synthetic-buddy-refresh","domain":"www.codebuddy.cn"},"allAccounts":[{"uid":"other"}],"unknown":9007199254740993}`, "codebuddy"},
		{"codebuddy2api", "cn-work.info", `{"account":{"uid":"synthetic-work-id"},"auth":{"accessToken":"synthetic-work-access","domain":"www.workbuddy.cn"}}`, "workbuddy"},
		{"codebuddy2api", "intl-cli.info", `{"account":{"uid":"synthetic-intl-buddy-id"},"auth":{"access_token":"synthetic-intl-buddy-access","domain":"www.codebuddy.ai"}}`, "codebuddy"},
		{"codebuddy2api", "intl-work.info", `{"account":{"uid":"synthetic-intl-work-id"},"auth":{"token":"synthetic-intl-work-access","domain":"www.workbuddy.ai"}}`, "workbuddy"},
		{"zcode2api", "accounts.json", `[{"jwt":"synthetic-zcode-jwt","realm":"cn","oauthProvider":"bigmodel","bigmodelAccessToken":"synthetic-bigmodel-access","codingPlanCredential":{"provider":"bigmodel","owner":"synthetic-owner","apiKey":"synthetic-coding-key"},"deviceId":"synthetic-device","weight":0,"disabled":false,"unknown":9007199254740993}]`, "zcode"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			result, err := ImportAccountCredentialFiles(t.Context(), scenario.source, []AccountCredentialFile{{Name: scenario.name, Data: []byte(scenario.body)}})
			require.NoError(t, err)
			require.Equal(t, 1, result.Created)
			require.Len(t, result.Items, 1)
			row, err := model.GetAccount(t.Context(), result.Items[0].AccountID)
			require.NoError(t, err)
			assert.Equal(t, scenario.platform, row.Platform)
			assert.True(t, strings.HasPrefix(row.Credentials, "v2:"))
			view, err := AccountManagementView(row)
			require.NoError(t, err)
			assert.Equal(t, scenario.platform, view.Platform, "a non-secret source discriminator remains visible in the ordinary account view")
			masked, err := common.Marshal(view)
			require.NoError(t, err)
			for _, secret := range []string{"synthetic-cpa-access", "synthetic-native-access", "synthetic-antigravity-access", "synthetic-workspace-key", "synthetic-personal-key", "synthetic-registration-key", "synthetic-sts-token", "synthetic-private-key", "synthetic-buddy-access", "synthetic-bigmodel-access", "synthetic-coding-key"} {
				assert.NotContains(t, string(masked), secret)
				assert.NotContains(t, row.ImportData+row.Extra, secret)
			}
			exported, err := ExportAccountCredentialFiles(t.Context(), scenario.source, []int{row.Id})
			require.NoError(t, err)
			require.Len(t, exported, 1)
			if scenario.source == "cnb2api-panel" || scenario.source == "zcode2api" {
				var exportedRecords []common.RawMessage
				require.NoError(t, common.Unmarshal(exported[0].Data, &exportedRecords))
				require.Len(t, exportedRecords, 1)
				if scenario.source == "cnb2api-panel" {
					var record map[string]common.RawMessage
					require.NoError(t, common.Unmarshal(exportedRecords[0], &record))
					var secrets map[string]common.RawMessage
					require.NoError(t, common.Unmarshal(record["secrets"], &secrets))
					assert.Equal(t, `"synthetic-workspace-key"`, string(secrets["proxyKey"]))
					assert.Equal(t, `"synthetic-personal-key"`, string(secrets["pat"]))
					assert.NotContains(t, secrets, "registrationToken", "registration credentials are write-once and only returned by explicit rotation")
					assert.Contains(t, string(exportedRecords[0]), `"proxyKey"`)
				} else {
					assert.Contains(t, string(exportedRecords[0]), `"unknown":9007199254740993`)
				}
			} else if scenario.source != "native-account-json" {
				var exportedObject map[string]common.RawMessage
				require.NoError(t, common.Unmarshal(exported[0].Data, &exportedObject))
				if scenario.source == "cliproxy-auth-files" {
					assert.Equal(t, `"`+strings.TrimSuffix(scenario.name, ".json")+`"`, string(exportedObject["type"]))
					assert.Contains(t, string(exported[0].Data), `9007199254740993`)
				}
				if (scenario.source == "codearts2api" || scenario.source == "codebuddy2api") && strings.Contains(scenario.body, "9007199254740993") {
					assert.Contains(t, string(exported[0].Data), `9007199254740993`)
				}
			}
			if scenario.source != "native-account-json" {
				want := scenario.body
				if scenario.source == "cnb2api-panel" {
					var record map[string]any
					require.NoError(t, common.UnmarshalJsonStr(want, &record))
					secrets, _ := record["secrets"].(map[string]any)
					delete(secrets, "registrationToken")
					encoded, err := common.Marshal(record)
					require.NoError(t, err)
					want = "[" + string(encoded) + "]"
				}
				assert.JSONEq(t, want, string(exported[0].Data), "source structure and unknown members survive alongside the exact-number assertions")
			}
			if scenario.source == "native-account-json" {
				assert.Zero(t, row.Priority)
				assert.False(t, row.Schedulable)
				assert.Contains(t, string(exported[0].Data), `"priority":0`)
				assert.Contains(t, string(exported[0].Data), `"schedulable":false`)
				assert.Contains(t, string(exported[0].Data), `9007199254740993`)
			}
		})
	}
}

func TestAccountCredentialCodeBuddyProfilesRejectConflictingIssuerHints(t *testing.T) {
	for _, scenario := range []struct {
		name, domain, issuer, want string
		padding                    int
	}{
		{"domestic cli issuer only", "", "https://www.codebuddy.cn/issuer", "cn-cli", 0},
		{"domestic work shared issuer", "www.workbuddy.cn", "https://copilot.tencent.com/issuer", "cn-work", 0},
		{"international cli", "www.codebuddy.ai", "https://www.codebuddy.ai/issuer", "intl-cli", 0},
		{"international work", "www.workbuddy.ai", "https://www.workbuddy.ai/issuer", "intl-work", 0},
		{"cross region", "www.codebuddy.cn", "https://www.workbuddy.ai/issuer", "", 0},
		{"cross product", "www.codebuddy.cn", "https://www.workbuddy.cn/issuer", "", 0},
		{"oversized issuer claims are not skipped", "www.codebuddy.cn", "https://www.workbuddy.ai/issuer", "", 12500},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			claims, err := common.Marshal(map[string]any{"iss": scenario.issuer, "padding": strings.Repeat("p", scenario.padding)})
			require.NoError(t, err)
			token := "header." + base64.RawURLEncoding.EncodeToString(claims) + ".signature"
			auth, err := common.Marshal(map[string]any{"accessToken": token, "domain": scenario.domain})
			require.NoError(t, err)
			var fields map[string]common.RawMessage
			require.NoError(t, common.Unmarshal(auth, &fields))
			profile, err := AccountCodeBuddyProfile(fields)
			if scenario.want == "" {
				assert.ErrorIs(t, err, ErrAccountCredentialFileInvalid)
				assert.Empty(t, profile)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, scenario.want, profile)
		})
	}
}

func TestAccountCredentialSourceRejectsBadItemsWithoutReplacingAccounts(t *testing.T) {
	db := accountStoreFixture(t)
	files := []AccountCredentialFile{
		{Name: "valid.json", Data: []byte(`{"type":"claude","access_token":"synthetic-valid-access","extra":9007199254740993}`)},
		{Name: "invalid.json", Data: []byte(`{"type":"claude","access_token":{}}`)},
		{Name: "trailing.json", Data: []byte(`{"type":"claude","access_token":"synthetic-private-error"} {}`)},
	}
	result, err := ImportAccountCredentialFiles(t.Context(), "cliproxy-auth-files", files)
	require.NoError(t, err)
	assert.Equal(t, 1, result.Created)
	assert.Equal(t, 2, result.Failed)
	require.Len(t, result.Items, 3)
	assert.Equal(t, 0, result.Items[0].Index)
	assert.Equal(t, 1, result.Items[1].Index)
	assert.Equal(t, "Invalid credential file", result.Items[1].Message)
	encoded, err := common.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "synthetic-private-error")
	assert.NotContains(t, string(encoded), "invalid.json")
	_, err = ImportAccountCredentialFiles(t.Context(), "platform2api-snapshot", files[:1])
	assert.ErrorIs(t, err, ErrAccountCredentialSourceUnsupported)
	for _, file := range []AccountCredentialFile{
		{Name: "../unsafe.json", Data: files[0].Data},
		{Name: "large.json", Data: bytes.Repeat([]byte(" "), (1<<20)+1)},
	} {
		_, err := ImportAccountCredentialFiles(t.Context(), "cliproxy-auth-files", []AccountCredentialFile{file})
		assert.ErrorIs(t, err, ErrAccountCredentialFileInvalid)
	}
	for _, scenario := range []struct{ source, name, body string }{
		{"cnb2api-panel", "conflict.json", `{"name":"conflict","org":"org","apiKey":"one","secrets":{"proxyKey":"two"}}`},
		{"cnb2api-panel", "empty-outer.json", `{"org":"org","apiKey":"","secrets":{"proxyKey":"synthetic-workspace"}}`},
		{"cnb2api-panel", "numeric-outer.json", `{"org":"org","apiKey":123,"secrets":{"proxyKey":"synthetic-workspace"}}`},
		{"cnb2api-panel", "empty-inner.json", `{"org":"org","apiKey":"synthetic-workspace","secrets":{"proxyKey":""}}`},
		{"cnb2api-panel", "null-inner.json", `{"org":"org","apiKey":"synthetic-workspace","secrets":{"proxyKey":null}}`},
		{"cnb2api-panel", "pat-conflict.json", `{"org":"org","apiKey":"synthetic-workspace","cnbToken":"","secrets":{"pat":"synthetic-pat"}}`},
		{"cnb2api-panel", "registration-conflict.json", `{"org":"org","apiKey":"synthetic-workspace","registrationToken":false,"secrets":{"registrationToken":"synthetic-registration"}}`},
		{"codebuddy2api", "bad.info", `{"account":{"uid":"uid"},"auth":{"accessToken":"synthetic-token","domain":"https://attacker.invalid"}}`},
		{"codebuddy2api", "uin.info", `{"account":{"uin":"only-uin"},"auth":{"accessToken":"synthetic-token","domain":"www.codebuddy.cn"}}`},
		{"codebuddy2api", "placeholder.info", `{"account":{"email":"unknown"},"auth":{"accessToken":"synthetic-token","domain":"www.codebuddy.cn"}}`},
		{"codearts2api", "codearts-empty.json", `{"user_id":"user","cloud_dragon_token":null}`},
		{"zcode2api", "accounts.json", `{"accounts":[{"jwt":"synthetic-token"}]}`},
	} {
		result, err := ImportAccountCredentialFiles(t.Context(), scenario.source, []AccountCredentialFile{{Name: scenario.name, Data: []byte(scenario.body)}})
		require.NoError(t, err)
		assert.Zero(t, result.Created)
		assert.Equal(t, 1, result.Failed)
	}
	var count int64
	require.NoError(t, db.Model(&model.Account{}).Count(&count).Error)
	assert.EqualValues(t, 1, count, "all invalid inputs leave the existing user's credential intact")
}

func TestAccountCredentialSourcePreflightsAggregateRecordLimitBeforeWrites(t *testing.T) {
	db := accountStoreFixture(t)
	record, err := common.Marshal(map[string]any{"jwt": "synthetic-zcode-jwt", "unknown": 9007199254740993})
	require.NoError(t, err)
	records := make([]common.RawMessage, 1001)
	for i := range records {
		records[i] = record
	}
	encoded, err := common.Marshal(records)
	require.NoError(t, err)
	result, err := ImportAccountCredentialFiles(t.Context(), "zcode2api", []AccountCredentialFile{{Name: "accounts.json", Data: encoded}})
	assert.ErrorIs(t, err, ErrAccountCredentialFileInvalid)
	assert.Empty(t, result.Items)
	var count int64
	require.NoError(t, db.Model(&model.Account{}).Count(&count).Error)
	assert.Zero(t, count, "the aggregate-record transport limit is checked before any account is written")
}

func TestCodeBuddyCredentialNumericUIDUsesExactRawInteger(t *testing.T) {
	accountStoreFixture(t)
	const body = `{"account":{"uid":18446744073709551617},"auth":{"accessToken":"synthetic-buddy-access","domain":"www.codebuddy.cn"}}`
	result, err := ImportAccountCredentialFiles(t.Context(), "codebuddy2api", []AccountCredentialFile{{Name: "large-uid.info", Data: []byte(body)}})
	require.NoError(t, err)
	require.Equal(t, 1, result.Created)
	exported, err := ExportAccountCredentialFiles(t.Context(), "codebuddy2api", []int{result.Items[0].AccountID})
	require.NoError(t, err)
	assert.Contains(t, string(exported[0].Data), `"uid":18446744073709551617`)
}

func TestAccountCredentialNativeAndNestedExportsUseCurrentValues(t *testing.T) {
	accountStoreFixture(t)
	native, err := ImportAccountCredentialFiles(t.Context(), "native-account-json", []AccountCredentialFile{{Name: "native.json", Data: []byte(`{"name":"native current","platform":"anthropic","type":"oauth","credentials":{"access_token":"synthetic-native-access","opaque":9007199254740993},"priority":5,"status":"active","schedulable":true,"expires_at":1800000000}`)}})
	require.NoError(t, err)
	require.Equal(t, 1, native.Created)
	nativeID := native.Items[0].AccountID
	status, schedulable, priority, expiry := "disabled", false, 0, int64(1900000000)
	_, err = model.UpdateAccount(t.Context(), nativeID, model.AccountInput{Status: &status, Schedulable: &schedulable, Priority: &priority, ExpiresAt: &expiry})
	require.NoError(t, err)
	exported, err := ExportAccountCredentialFiles(t.Context(), "native-account-json", []int{nativeID})
	require.NoError(t, err)
	var current map[string]common.RawMessage
	require.NoError(t, common.Unmarshal(exported[0].Data, &current))
	assert.Equal(t, `"disabled"`, string(current["status"]))
	assert.Equal(t, `false`, string(current["schedulable"]))
	assert.Equal(t, `0`, string(current["priority"]))
	assert.Equal(t, `1900000000`, string(current["expires_at"]))
	assert.Contains(t, string(exported[0].Data), `9007199254740993`)

	buddy, err := ImportAccountCredentialFiles(t.Context(), "codebuddy2api", []AccountCredentialFile{{Name: "cn-cli.info", Data: []byte(`{"account":{"uid":"synthetic-current-uid"},"auth":{"accessToken":"synthetic-old-nested-access","refreshToken":"synthetic-old-nested-refresh","domain":"www.codebuddy.cn"},"unknown":9007199254740993}`)}})
	require.NoError(t, err)
	require.Equal(t, 1, buddy.Created)
	id := buddy.Items[0].AccountID
	credentials, err := model.GetAccount(t.Context(), id)
	require.NoError(t, err)
	values, err := credentials.OpenCredentials()
	require.NoError(t, err)
	values["auth"] = common.RawMessage(`{"accessToken":"synthetic-new-nested-access","refreshToken":"synthetic-new-nested-refresh","domain":"www.codebuddy.cn"}`)
	_, err = model.UpdateAccount(t.Context(), id, model.AccountInput{Credentials: values})
	require.NoError(t, err)
	exported, err = ExportAccountCredentialFiles(t.Context(), "codebuddy2api", []int{id})
	require.NoError(t, err)
	assert.Contains(t, string(exported[0].Data), "synthetic-new-nested-access")
	assert.NotContains(t, string(exported[0].Data), "synthetic-old-nested-access")
	assert.Contains(t, string(exported[0].Data), `"unknown":9007199254740993`)
}

func TestAccountCredentialCNBArrayAndWrapperAreDistinctFromZCodeWrapper(t *testing.T) {
	accountStoreFixture(t)
	for _, scenario := range []struct{ name, body string }{
		{"array", `[{"id":"one","name":"one","org":"synthetic-one","repo":"synthetic-one/repo","secrets":{"proxyKey":"synthetic-one-key"}},{"id":"two","name":"two","org":"synthetic-two","repo":"synthetic-two/repo","secrets":{"proxyKey":"synthetic-two-key"}}]`},
		{"wrapper", `{"accounts":[{"id":"wrapped","name":"wrapped","org":"synthetic-wrapped","repo":"synthetic-wrapped/repo","secrets":{"proxyKey":"synthetic-wrapped-key"}}]}`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			result, err := ImportAccountCredentialFiles(t.Context(), "cnb2api-panel", []AccountCredentialFile{{Name: "accounts.json", Data: []byte(scenario.body)}})
			require.NoError(t, err)
			wantCreated := 2
			if scenario.name == "wrapper" {
				wantCreated = 1
			}
			assert.Equal(t, wantCreated, result.Created)
			ids := make([]int, 0, len(result.Items))
			for _, item := range result.Items {
				if item.Success {
					ids = append(ids, item.AccountID)
				}
			}
			require.NotEmpty(t, ids)
			exported, err := ExportAccountCredentialFiles(t.Context(), "cnb2api-panel", ids[:1])
			require.NoError(t, err)
			var records []common.RawMessage
			require.NoError(t, common.Unmarshal(exported[0].Data, &records))
			require.Len(t, records, 1, "CNB export is a one-record source array even for one selected account")
		})
	}
	result, err := ImportAccountCredentialFiles(t.Context(), "zcode2api", []AccountCredentialFile{{Name: "accounts.json", Data: []byte(`{"accounts":[{"jwt":"synthetic-wrapper-jwt"}]}`)}})
	require.NoError(t, err)
	assert.Zero(t, result.Created)
	assert.Equal(t, 1, result.Failed, "ZCode does not accept the CNB wrapper shape")
}

func TestAccountCredentialCNBAggregateExportRejectsNonReimportablePayload(t *testing.T) {
	accountStoreFixture(t)
	files := make([]AccountCredentialFile, 46)
	for i := range files {
		body, err := common.Marshal(map[string]any{
			"id": fmt.Sprintf("synthetic-%02d", i), "name": "synthetic cnb", "org": "synthetic-org", "repo": "synthetic-org/repo",
			"secrets": map[string]any{"proxyKey": "synthetic-workspace-key", "pat": strings.Repeat("p", 23000)},
		})
		require.NoError(t, err)
		require.LessOrEqual(t, len(body), 24000, "each source credential fits the public account limit")
		require.LessOrEqual(t, len(body), 1<<20, "each source file fits the import file limit")
		files[i] = AccountCredentialFile{Name: fmt.Sprintf("account-%02d.json", i), Data: body}
	}
	var aggregateBytes int
	for _, file := range files {
		aggregateBytes += len(file.Data)
	}
	require.Greater(t, aggregateBytes, 1<<20)
	result, err := ImportAccountCredentialFiles(t.Context(), "cnb2api-panel", files)
	require.NoError(t, err)
	require.Equal(t, len(files), result.Created)
	ids := make([]int, 0, len(result.Items))
	for _, item := range result.Items {
		ids = append(ids, item.AccountID)
	}
	files, err = ExportAccountCredentialFiles(t.Context(), "cnb2api-panel", ids)
	assert.ErrorIs(t, err, ErrAccountCredentialFileInvalid)
	assert.Nil(t, files, "an oversized aggregate must fail before emitting a non-reimportable attachment")
}

func TestAccountCredentialSourceCardinalityAndArchivePreflight(t *testing.T) {
	db := accountStoreFixture(t)
	for _, source := range []string{"native-account-json", "cnb2api-panel", "zcode2api"} {
		t.Run(source, func(t *testing.T) {
			body := []byte(`{"name":"native","platform":"anthropic","type":"oauth","credentials":{"access_token":"synthetic-source-secret"}}`)
			if source == "cnb2api-panel" {
				body = []byte(`{"org":"org","apiKey":"synthetic-source-secret"}`)
			}
			if source == "zcode2api" {
				body = []byte(`{"jwt":"synthetic-source-secret"}`)
			}
			var archive bytes.Buffer
			writer := zip.NewWriter(&archive)
			member, err := writer.Create("one.json")
			require.NoError(t, err)
			_, err = member.Write(body)
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			_, err = ImportAccountCredentialFiles(t.Context(), source, []AccountCredentialFile{{Name: "credentials.zip", Data: archive.Bytes()}})
			assert.ErrorIs(t, err, ErrAccountCredentialFileInvalid)
			if source == "native-account-json" {
				_, err = ImportAccountCredentialFiles(t.Context(), source, []AccountCredentialFile{{Name: "one.json", Data: body}, {Name: "two.json", Data: body}})
				assert.ErrorIs(t, err, ErrAccountCredentialFileInvalid)
			}
			var count int64
			require.NoError(t, db.Model(&model.Account{}).Count(&count).Error)
			assert.Zero(t, count, "format preflight rejects the complete request before persistence")
		})
	}
}

func TestAccountCredentialArchivesRejectTraversalSymlinksAndDuplicateMembers(t *testing.T) {
	for _, scenario := range []string{"valid", "traversal", "symlink", "duplicate", "oversize"} {
		t.Run(scenario, func(t *testing.T) {
			var archive bytes.Buffer
			writer := zip.NewWriter(&archive)
			header := &zip.FileHeader{Name: "codearts-one.json", Method: zip.Store}
			if scenario == "traversal" {
				header.Name = "../codearts-one.json"
			}
			if scenario == "symlink" {
				header.SetMode(os.ModeSymlink | 0600)
			}
			item, err := writer.CreateHeader(header)
			require.NoError(t, err)
			data := []byte(`{"cloud_dragon_token":"synthetic-archive-token"}`)
			if scenario == "oversize" {
				data = bytes.Repeat([]byte(" "), (1<<20)+1)
			}
			_, err = item.Write(data)
			require.NoError(t, err)
			if scenario == "duplicate" {
				duplicateHeader := *header
				item, err = writer.CreateHeader(&duplicateHeader)
				require.NoError(t, err)
				_, err = item.Write(data)
				require.NoError(t, err)
			}
			require.NoError(t, writer.Close())
			files, err := ExpandAccountCredentialFiles("codearts2api", []AccountCredentialFile{{Name: "credentials.zip", Data: archive.Bytes()}})
			if scenario != "valid" {
				assert.ErrorIs(t, err, ErrAccountCredentialFileInvalid)
				assert.Nil(t, files)
				return
			}
			require.NoError(t, err)
			require.Len(t, files, 1)
			assert.Equal(t, "codearts-one.json", files[0].Name)
			assert.Equal(t, data, files[0].Data)
		})
	}
}

func TestAccountDataImportExportPreservesSub2APIPayload(t *testing.T) {
	db := accountStoreFixture(t)
	const fixture = `{"type":"sub2api-data","version":1,"exported_at":"2026-01-02T03:04:05Z","proxies":[{"proxy_key":"http|first.invalid|8080|synthetic-user|synthetic-proxy-password","name":"first","protocol":"http","host":"first.invalid","port":8080,"username":"synthetic-user","password":"synthetic-proxy-password","status":"active","expires_at":1900000000,"fallback_mode":"proxy","backup_proxy_name":"second","expiry_warn_days":7},{"proxy_key":"socks5|second.invalid|1080||","name":"second","protocol":"socks5","host":"second.invalid","port":1080,"status":"inactive","fallback_mode":"direct","expiry_warn_days":3}],"accounts":[{"name":"Claude synthetic","notes":"","platform":"anthropic","type":"oauth","credentials":{"access_token":"synthetic-import-access","refresh_token":"synthetic-import-refresh","nested":{"large":9007199254740993,"enabled":false}},"extra":{"custom":[1,false,"kept"]},"proxy_key":"http|first.invalid|8080|synthetic-user|synthetic-proxy-password","concurrency":0,"priority":0,"rate_multiplier":0,"expires_at":1900000001,"auto_pause_on_expired":false},{"name":"unknown proxy","platform":"openai","type":"oauth","credentials":{"access_token":"synthetic-unknown"},"proxy_key":"unknown-secret-key","concurrency":1,"priority":1},{"name":"invalid","platform":"anthropic","type":"oauth","credentials":{},"concurrency":1,"priority":1}]}`
	var payload AccountDataPayload
	require.NoError(t, common.UnmarshalJsonStr(fixture, &payload))
	result, err := importAccountDataForTest(t, payload)
	require.NoError(t, err)
	assert.Equal(t, 2, result.ProxyCreated)
	assert.Equal(t, 1, result.AccountCreated)
	assert.Equal(t, 2, result.AccountFailed)
	require.Len(t, result.Errors, 2)
	encodedResult, err := common.Marshal(result)
	require.NoError(t, err)
	for _, secret := range []string{"synthetic-import-access", "synthetic-proxy-password", "unknown-secret-key"} {
		assert.NotContains(t, string(encodedResult), secret)
	}
	var stored model.Account
	require.NoError(t, db.First(&stored).Error)
	assert.NotContains(t, stored.Extra, "synthetic-proxy-password")
	assert.NotContains(t, stored.ImportData, "synthetic-proxy-password")
	assert.True(t, strings.HasPrefix(stored.ImportData, "v2:"))
	// The imported account is bound to the live proxy row and its backup edge.
	require.NotNil(t, stored.ProxyId)
	bound, err := model.GetProxy(t.Context(), *stored.ProxyId)
	require.NoError(t, err)
	assert.Equal(t, "first", bound.Name)
	require.NotNil(t, bound.BackupProxyId)
	backupRow, err := model.GetProxy(t.Context(), *bound.BackupProxyId)
	require.NoError(t, err)
	assert.Equal(t, "second", backupRow.Name)
	assert.Equal(t, "disabled", backupRow.Status, "inactive maps to the management status")
	exported, err := ExportAccountData(t.Context(), []int{stored.Id})
	require.NoError(t, err)
	assert.Equal(t, "sub2api-data", exported.Type)
	assert.Equal(t, 1, exported.Version)
	require.Len(t, exported.Proxies, 2)
	assert.Equal(t, "first", exported.Proxies[0].Name)
	assert.Equal(t, "proxy", exported.Proxies[0].FallbackMode)
	assert.Equal(t, "second", exported.Proxies[0].BackupProxyName)
	assert.Equal(t, "second", exported.Proxies[1].Name)
	assert.Equal(t, "disabled", exported.Proxies[1].Status)
	require.Len(t, exported.Accounts, 1)
	require.NotNil(t, exported.Accounts[0].ProxyKey)
	assert.Equal(t, exported.Proxies[0].ProxyKey, *exported.Accounts[0].ProxyKey)
	// The account JSON is preserved verbatim: optional fields, nested values and
	// explicit zeros keep their presence and type, and the proxy reference is
	// the live proxy's credential identity.
	want, err := common.Marshal(payload.Accounts[0])
	require.NoError(t, err)
	actual, err := common.Marshal(exported.Accounts[0])
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(actual))
	exported.Type = "sub2api-bundle"
	reimported, err := importAccountDataForTest(t, *exported)
	require.NoError(t, err)
	assert.Equal(t, 1, reimported.AccountCreated)
	assert.Equal(t, 2, reimported.ProxyReused)
	rows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{Keyword: "Claude synthetic"}, 0, 10)
	require.NoError(t, err)
	again, err := ExportAccountData(t.Context(), []int{rows[1].Id})
	require.NoError(t, err)
	assert.Len(t, again.Proxies, 2)
	againJSON, err := common.Marshal(again.Accounts[0])
	require.NoError(t, err)
	assert.Contains(t, string(againJSON), "synthetic-import-access", "the export attachment is the one surface carrying clear credentials")
	assert.Contains(t, string(againJSON), "http|first.invalid|8080|synthetic-user|synthetic-proxy-password")
	assert.JSONEq(t, string(want), string(againJSON), "a clean re-import round-trips the account record unchanged")
}

func TestAccountUsagePureParsersKeepOnlyValidProviderWindows(t *testing.T) {
	for _, scenario := range []struct {
		name  string
		parse func([]byte, int64) (*AccountUsageSnapshot, error)
		body  string
		want  string
	}{
		{
			name:  "Claude drops null utilization and unknown fields",
			parse: ParseClaudeAccountUsage,
			body:  `{"five_hour":{"utilization":0,"resets_at":"2030-01-02T03:04:05Z"},"seven_day":{"utilization":null,"resets_at":"synthetic-reflected-secret"},"seven_day_opus":{"resets_at":"synthetic-reflected-secret"},"rate_limit":{"primary_window":{"used_percent":77}},"error_class":"synthetic-reflected-secret","message":"synthetic-reflected-secret","fetched_at":999}`,
			want:  `{"five_hour":{"utilization":0,"resets_at":"2030-01-02T03:04:05Z"},"fetched_at":100}`,
		},
		{
			name:  "Claude retains valid siblings and clears invalid reset text",
			parse: ParseClaudeAccountUsage,
			body:  `{"five_hour":{"utilization":-1},"seven_day":{"utilization":77.5,"resets_at":"synthetic-reflected-secret"},"seven_day_opus":null}`,
			want:  `{"seven_day":{"utilization":77.5},"fetched_at":100}`,
		},
		{
			name:  "Codex drops null percent and foreign provider data",
			parse: ParseCodexAccountUsage,
			body:  `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_at":1900000000},"secondary_window":{"used_percent":null,"limit_window_seconds":-1,"reset_at":-1}},"five_hour":{"utilization":55},"message":"synthetic-reflected-secret","fetched_at":999}`,
			want:  `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_at":1900000000}},"fetched_at":100}`,
		},
		{
			name:  "Codex retains valid secondary when primary metadata is invalid",
			parse: ParseCodexAccountUsage,
			body:  `{"rate_limit":{"primary_window":{"used_percent":5,"limit_window_seconds":-1},"secondary_window":{"used_percent":12.5,"limit_window_seconds":604800,"reset_at":1900000000}}}`,
			want:  `{"rate_limit":{"secondary_window":{"used_percent":12.5,"limit_window_seconds":604800,"reset_at":1900000000}},"fetched_at":100}`,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			snapshot, err := scenario.parse([]byte(scenario.body), 100)
			require.NoError(t, err)
			encoded, err := common.Marshal(snapshot)
			require.NoError(t, err)
			assert.JSONEq(t, scenario.want, string(encoded))
			assert.NotContains(t, string(encoded), "synthetic-reflected-secret")
		})
	}
	for _, parse := range []func([]byte, int64) (*AccountUsageSnapshot, error){ParseClaudeAccountUsage, ParseCodexAccountUsage} {
		for _, body := range []string{`null`, `{}`, `{"five_hour":{"utilization":null}}`, `{"rate_limit":{"primary_window":{"used_percent":null}}}`, `{"five_hour":{"utilization":-1}}`, `{"rate_limit":{"primary_window":{"used_percent":-1}}}`, `{"five_hour":{"utilization":1e9999}}`, `{"five_hour":`, strings.Repeat(" ", (1<<20)+1)} {
			snapshot, err := parse([]byte(body), 100)
			assert.ErrorIs(t, err, ErrAccountUsageResponse)
			assert.Nil(t, snapshot)
		}
	}
}

func TestAccountDataEscrowKeepsReferencedBackupChainOnReuse(t *testing.T) {
	accountStoreFixture(t)
	primary := AccountDataProxy{ProxyKey: "synthetic-primary-key", Name: "primary", Protocol: "http", Host: "primary.invalid", Port: 8080, Password: "synthetic-primary-password", Status: "active", FallbackMode: "proxy", BackupProxyName: "backup"}
	backup := AccountDataProxy{ProxyKey: "synthetic-backup-key", Name: "backup", Protocol: "socks5", Host: "backup.invalid", Port: 1080, Password: "synthetic-backup-password", Status: "active", FallbackMode: "direct"}
	account := AccountDataAccount{Name: "seed", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-escrow-access"`)}, ProxyKey: &primary.ProxyKey, Concurrency: 3, Priority: 50}
	result, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{primary, backup}, Accounts: []AccountDataAccount{account}})
	require.NoError(t, err)
	require.Equal(t, 1, result.AccountCreated)
	account.Name = "reuse only primary"
	result, err = importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{account}})
	require.NoError(t, err)
	require.Equal(t, 1, result.AccountCreated)
	rows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{Keyword: account.Name}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	exported, err := ExportAccountData(t.Context(), []int{rows[0].Id})
	require.NoError(t, err)
	require.Len(t, exported.Proxies, 2)
	assert.Equal(t, "primary", exported.Proxies[0].Name)
	assert.Equal(t, "backup", exported.Proxies[0].BackupProxyName)
	assert.Equal(t, "backup", exported.Proxies[1].Name)
	require.NotNil(t, rows[0].ProxyId, "a reused proxy is still a live binding on the new account")
}

func TestAccountDataEscrowDoesNotCopyUnrelatedProxyBundlePerAccount(t *testing.T) {
	accountStoreFixture(t)
	primary := AccountDataProxy{ProxyKey: "synthetic-small-key", Name: "selected", Protocol: "http", Host: "selected.invalid", Port: 8080, Status: "active"}
	unrelated := AccountDataProxy{ProxyKey: "synthetic-unrelated-key", Name: "unrelated", Protocol: "http", Host: "unrelated.invalid", Port: 8081, Password: strings.Repeat("x", 41000), Status: "active"}
	account := AccountDataAccount{Name: "bounded escrow", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-small-access"`)}, ProxyKey: &primary.ProxyKey, Concurrency: 3, Priority: 50}
	result, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{primary, unrelated}, Accounts: []AccountDataAccount{account}})
	require.NoError(t, err)
	require.Equal(t, 1, result.AccountCreated, "the unrelated bundle is larger than the per-account escrow limit")
	rows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	raw, err := rows[0].OpenImportData()
	require.NoError(t, err)
	defer clear(raw)
	var state AccountImportState
	require.NoError(t, common.Unmarshal(raw, &state))
	assert.Equal(t, []AccountDataProxy{primary}, state.Proxies)
	assert.NotContains(t, string(raw), "unrelated.invalid")
}

func TestAccountDataUnreferencedProxiesSurviveAccountDeletionAndLaterReuse(t *testing.T) {
	db := accountStoreFixture(t)
	proxy := AccountDataProxy{ProxyKey: "synthetic-unassigned-key", Name: "unassigned", Protocol: "http", Host: "unassigned.invalid", Port: 8080, Password: "synthetic-unassigned-password", Status: "active"}
	account := AccountDataAccount{Name: "no proxy seed", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-unassigned-access"`)}, Concurrency: 3, Priority: 50}
	result, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{proxy}, Accounts: []AccountDataAccount{account}})
	require.NoError(t, err)
	assert.Equal(t, 1, result.ProxyCreated)
	rows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	_, err = model.DeleteAccounts(t.Context(), []int{rows[0].Id})
	require.NoError(t, err)
	var escrows []model.AccountProxyEscrow
	require.NoError(t, db.Find(&escrows).Error)
	require.Len(t, escrows, 1, "a successful proxy import must not depend on a surviving account")
	assert.NotContains(t, escrows[0].Payload, proxy.Password)
	account.Name, account.ProxyKey = "later proxy assignment", &proxy.ProxyKey
	result, err = importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{account}})
	require.NoError(t, err)
	require.Equal(t, 1, result.AccountCreated)
	rows, _, err = model.ListAccounts(t.Context(), model.AccountFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	exported, err := ExportAccountData(t.Context(), []int{rows[0].Id})
	require.NoError(t, err)
	require.Len(t, exported.Proxies, 1)
	assert.Equal(t, proxy.Name, exported.Proxies[0].Name)
	assert.Equal(t, "none", exported.Proxies[0].FallbackMode, "live binding normalizes the absent fallback mode")
	assert.Equal(t, 7, exported.Proxies[0].ExpiryWarnDays)
	assert.Equal(t, "http|unassigned.invalid|8080||synthetic-unassigned-password", exported.Proxies[0].ProxyKey, "export names the proxy by its credential identity")
	result, err = importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{proxy}, Accounts: []AccountDataAccount{}})
	require.NoError(t, err, "a proxy-only sub2api bundle retains the independent inventory")
	assert.Equal(t, 1, result.ProxyReused)
	require.NoError(t, db.Find(&escrows).Error)
	assert.Len(t, escrows, 1, "identical imports reuse the durable escrow")
}

func TestAccountDataProxyRetentionFailureIsNotReportedAsCreated(t *testing.T) {
	db := accountStoreFixture(t)
	proxy := AccountDataProxy{ProxyKey: "synthetic-failed-proxy", Protocol: "http", Host: "failed.invalid", Port: 8080, Password: "synthetic-failed-password"}
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("account-proxy-retention-failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "account_proxy_escrows" {
			_ = tx.AddError(fmt.Errorf("synthetic-failed-password"))
		}
	}))
	t.Cleanup(func() { assert.NoError(t, db.Callback().Create().Remove("account-proxy-retention-failure")) })
	account := AccountDataAccount{Name: "unretained reference", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-failed-access"`)}, ProxyKey: &proxy.ProxyKey}
	result, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{proxy}, Accounts: []AccountDataAccount{account}})
	require.NoError(t, err)
	assert.Zero(t, result.ProxyCreated)
	assert.Zero(t, result.ProxyReused)
	assert.Equal(t, 1, result.ProxyFailed)
	assert.Equal(t, 1, result.AccountFailed)
	assert.Zero(t, result.AccountCreated)
	raw, err := common.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), proxy.Password)
	assert.NotContains(t, string(raw), proxy.ProxyKey)
}

func TestAccountDataRejectsAmbiguousBackupNamesWithoutChoosingCredentials(t *testing.T) {
	for _, scenario := range []string{"stored and incoming share a name", "legacy escrow and incoming share a name", "two incoming proxies share a name", "same key reused is unambiguous"} {
		t.Run(scenario, func(t *testing.T) {
			accountStoreFixture(t)
			primary := AccountDataProxy{ProxyKey: "synthetic-ambiguous-primary", Name: "primary", Protocol: "http", Host: "primary.invalid", Port: 8080, BackupProxyName: "backup", FallbackMode: "proxy"}
			backup := AccountDataProxy{ProxyKey: "synthetic-backup-one", Name: "backup", Protocol: "http", Host: "backup-one.invalid", Port: 8081, Password: "synthetic-backup-one-password"}
			replacement := backup
			replacement.ProxyKey, replacement.Host, replacement.Password = "synthetic-backup-two", "backup-two.invalid", "synthetic-backup-two-password"
			proxies := []AccountDataProxy{primary, backup, replacement}
			if scenario != "two incoming proxies share a name" {
				if scenario == "legacy escrow and incoming share a name" {
					state, err := common.Marshal(AccountImportState{Proxies: []AccountDataProxy{backup}})
					require.NoError(t, err)
					_, err = model.CreateAccount(t.Context(), model.AccountInput{
						Name: common.GetPointer("legacy proxy escrow"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
						Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-legacy-access"`)}, ImportData: state,
					})
					clear(state)
					require.NoError(t, err)
				} else {
					result, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{backup}, Accounts: []AccountDataAccount{}})
					require.NoError(t, err)
					require.Equal(t, 1, result.ProxyCreated)
				}
				proxies = []AccountDataProxy{primary, replacement}
			}
			if scenario == "same key reused is unambiguous" {
				proxies = []AccountDataProxy{primary, backup}
			}
			account := AccountDataAccount{Name: "ambiguous backup", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-ambiguity-access"`)}, ProxyKey: &primary.ProxyKey}
			result, err := importAccountDataForTest(t, AccountDataPayload{Proxies: proxies, Accounts: []AccountDataAccount{account}})
			require.NoError(t, err)
			if scenario == "same key reused is unambiguous" {
				require.Equal(t, 1, result.AccountCreated)
				rows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{}, 0, 10)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				require.NotNil(t, rows[0].ProxyId)
				exported, err := ExportAccountData(t.Context(), []int{rows[0].Id})
				require.NoError(t, err)
				require.Len(t, exported.Proxies, 2)
				assert.Equal(t, "primary", exported.Proxies[0].Name)
				assert.Equal(t, "backup", exported.Proxies[0].BackupProxyName)
				assert.Equal(t, "backup", exported.Proxies[1].Name)
				assert.Equal(t, "proxy", exported.Proxies[0].FallbackMode)
				return
			}
			assert.Zero(t, result.AccountCreated)
			assert.Equal(t, 1, result.AccountFailed)
			require.Len(t, result.Errors, 1)
			assert.Equal(t, "Invalid proxy data", result.Errors[0].Message)
			raw, err := common.Marshal(result)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), backup.Password)
			assert.NotContains(t, string(raw), replacement.Password)
		})
	}
}

func TestAccountManagementViewDropsUnsafeCachedUsageAndMasksMetadata(t *testing.T) {
	accountStoreFixture(t)
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("view"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-view-secret"`)},
		Extra:       map[string]common.RawMessage{"nested": common.RawMessage(`{"client_secret":"synthetic-extra-secret","echo":"synthetic-view-secret","large":9007199254740993}`)},
	})
	require.NoError(t, err)
	account.UsageSnapshot = `{"five_hour":{"utilization":2},"seven_day":{"utilization":null,"resets_at":"synthetic-view-secret"},"error_class":"response","message":"synthetic-extra-secret","fetched_at":123}`
	view, err := AccountManagementView(account)
	require.NoError(t, err)
	raw, err := common.Marshal(view)
	require.NoError(t, err)
	for _, secret := range []string{"synthetic-view-secret", "synthetic-extra-secret", account.Credentials} {
		assert.NotContains(t, string(raw), secret)
	}
	assert.NotContains(t, string(raw), `"seven_day"`)
	assert.Contains(t, string(raw), `9007199254740993`)
	account.UsageSnapshot = `{"error_class":"auth","message":"synthetic-extra-secret","fetched_at":124}`
	view, err = AccountManagementView(account)
	require.NoError(t, err)
	require.NotNil(t, view.UsageSnapshot)
	assert.Equal(t, "Access token expired", view.UsageSnapshot.Message)
	for _, cached := range []string{
		`{"five_hour":{"utilization":2,"resets_at":"synthetic-view-secret"},"rate_limit":{"primary_window":{"used_percent":9}},"message":"synthetic-extra-secret","fetched_at":999}`,
		`{"error_class":"synthetic-view-secret","message":"synthetic-extra-secret","fetched_at":999}`,
		`{"message":"synthetic-extra-secret"}`,
		strings.Repeat(" ", (1<<20)+1),
	} {
		account.UsageSnapshot, account.UsageFetchedAt = cached, 125
		view, err := AccountManagementView(account)
		require.NoError(t, err)
		require.NotNil(t, view.UsageSnapshot)
		assert.EqualValues(t, 125, view.UsageSnapshot.FetchedAt)
		assert.Nil(t, view.UsageSnapshot.RateLimit, "Claude cached usage cannot project another provider's fields")
		raw, err := common.Marshal(view)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "synthetic-view-secret")
		assert.NotContains(t, string(raw), "synthetic-extra-secret")
	}
}

func TestAccountManagementViewRedactsCredentialEchoesInEveryMetadataPosition(t *testing.T) {
	accountStoreFixture(t)
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("synthetic-echo-secret 8642097531"), Notes: common.GetPointer("5928374601 4892763150 9007199254740995"),
		Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{
			"access_token": common.RawMessage(`"synthetic-echo-secret"`),
			"pin":          common.RawMessage(`7319462058`),
			"nested":       common.RawMessage(`{"pin":8642097531,"values":[9007199254740995]}`),
			"array":        common.RawMessage(`[5928374601,{"pin":4892763150}]`),
		},
		Extra: map[string]common.RawMessage{
			"synthetic-echo-secret": common.RawMessage(`{"synthetic-echo-secret":"synthetic-echo-secret","number":7319462058,"large":9007199254740993}`),
			"8642097531":            common.RawMessage(`{"5928374601":"echo 4892763150","number":8642097531,"values":[5928374601,4892763150,9007199254740995],"large":9007199254740993}`),
		},
	})
	require.NoError(t, err)
	view, err := AccountManagementView(account)
	require.NoError(t, err)
	raw, err := common.Marshal(view)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "synthetic-echo-secret")
	assert.NotContains(t, string(raw), "7319462058")
	for _, secret := range []string{"8642097531", "5928374601", "4892763150", "9007199254740995"} {
		assert.NotContains(t, string(raw), secret, "nested numeric credentials stay write-only in keys, text and numbers")
	}
	assert.Contains(t, string(raw), "9007199254740993")
	assert.Contains(t, view.ExtraJSON, "9007199254740993", "metadata editing must not round through JavaScript numbers")
}

// An imported account is named after its file, which carries the e-mail address
// and the provider. Both only say whose account it is and stay readable.
func TestAccountManagementViewShowsWhoseAccountItIs(t *testing.T) {
	accountStoreFixture(t)
	for _, scenario := range []struct{ file, body, plan string }{
		{"codex-owner@example.invalid-plus.json", `{"type":"codex","email":"owner@example.invalid","plan_type":"plus","access_token":"synthetic-owner-access"}`, "plus"},
		{"claude-owner@example.invalid.json", `{"type":"claude","email_address":"owner@example.invalid","access_token":"synthetic-owner-access"}`, ""},
		{"gemini-owner@example.invalid-synthetic-project.json", `{"type":"gemini","email":"owner@example.invalid","project_id":"synthetic-project","access_token":"synthetic-owner-access"}`, ""},
	} {
		t.Run(scenario.file, func(t *testing.T) {
			result, err := ImportAccountCredentialFiles(t.Context(), "cliproxy-auth-files", []AccountCredentialFile{{Name: scenario.file, Data: []byte(scenario.body)}})
			require.NoError(t, err)
			require.Equal(t, 1, result.Created)
			// Replacing the token must not rewrite the name either.
			account, err := model.UpdateAccount(t.Context(), result.Items[0].AccountID, model.AccountInput{
				Notes: common.GetPointer("was synthetic-owner-access"), Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-owner-renewed"`), "email": common.RawMessage(`"renamed@example.invalid"`)},
			})
			require.NoError(t, err)
			view, err := AccountManagementView(account)
			require.NoError(t, err)
			assert.Equal(t, strings.TrimSuffix(scenario.file, ".json"), view.Name)
			assert.Equal(t, "renamed@example.invalid", view.Email)
			assert.Equal(t, scenario.plan, view.PlanType)
			assert.Equal(t, "was [redacted]", view.Notes)
			encoded, err := common.Marshal(view)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), "synthetic-owner-access")
			assert.NotContains(t, string(encoded), "synthetic-owner-renewed")
		})
	}
}

func TestAccountUsageFetchAndStoredFailures(t *testing.T) {
	accountStoreFixture(t)
	for _, scenario := range []struct {
		name, platform, body string
		status               int
		wantClass            string
	}{
		{"Claude windows", "anthropic", `{"five_hour":{"utilization":0,"resets_at":"2030-01-02T03:04:05Z"},"seven_day":{"utilization":77.5},"seven_day_opus":{"utilization":99},"access_token":"synthetic-usage-access"}`, 200, ""},
		{"Codex windows", "openai", `{"rate_limit":{"primary_window":{"used_percent":12,"limit_window_seconds":18000,"reset_at":1900000000},"secondary_window":{"used_percent":45,"limit_window_seconds":604800}}}`, 200, ""},
		{"unauthorized", "anthropic", `{"error":"synthetic-usage-access"}`, 401, "auth"},
		{"bad JSON", "anthropic", `{"five_hour":`, 200, "response"},
		{"empty response", "openai", `{}`, 200, "response"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "Bearer synthetic-usage-access", r.Header.Get("Authorization"))
				if scenario.platform == "anthropic" {
					assert.Equal(t, "/api/oauth/usage", r.URL.Path)
					assert.Equal(t, "oauth-2025-04-20", r.Header.Get("anthropic-beta"))
				} else {
					assert.Equal(t, "/backend-api/wham/usage", r.URL.Path)
					assert.Equal(t, "synthetic-account-id", r.Header.Get("ChatGPT-Account-Id"))
					assert.Equal(t, "codex_cli_rs", r.Header.Get("originator"))
				}
				w.WriteHeader(scenario.status)
				_, _ = w.Write([]byte(scenario.body))
			}))
			defer upstream.Close()
			account, err := model.CreateAccount(t.Context(), model.AccountInput{
				Name: common.GetPointer(scenario.name), Platform: &scenario.platform, Type: common.GetPointer("oauth"),
				Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-usage-access"`), "chatgpt_account_id": common.RawMessage(`"synthetic-account-id"`)},
			})
			require.NoError(t, err)
			fetcher := AccountUsageFetcher{Client: upstream.Client(), ClaudeBaseURL: upstream.URL, CodexBaseURL: upstream.URL}
			snapshot, err := fetcher.Refresh(t.Context(), account.Id)
			require.NoError(t, err)
			assert.Equal(t, scenario.wantClass, snapshot.ErrorClass)
			stored, err := model.GetAccount(t.Context(), account.Id)
			require.NoError(t, err)
			assert.Positive(t, stored.UsageFetchedAt)
			assert.NotContains(t, stored.UsageSnapshot, "synthetic-usage-access")
			if scenario.name == "Claude windows" {
				require.NotNil(t, snapshot.FiveHour)
				require.NotNil(t, snapshot.FiveHour.Utilization)
				assert.Zero(t, *snapshot.FiveHour.Utilization)
				assert.Equal(t, 77.5, *snapshot.SevenDay.Utilization)
			}
		})
	}
}

// A failed refresh must keep the last successful windows so the page still
// shows the previous quota next to the short warning.
func TestAccountUsageFailureKeepsLastWindows(t *testing.T) {
	accountStoreFixture(t)
	for _, tc := range []struct {
		name, platform, stored string
		status                 int
		body                   string
		wantClass              string
	}{
		{"claude 429", "anthropic", `{"five_hour":{"utilization":42},"seven_day":{"utilization":10},"fetched_at":100}`, http.StatusTooManyRequests, `{"error":{"type":"rate_limit_error","message":"Account usage is rate limited"}}`, "rate_limit"},
		{"claude 502", "anthropic", `{"five_hour":{"utilization":42},"fetched_at":100}`, http.StatusBadGateway, `upstream down`, "upstream"},
		{"claude 401", "anthropic", `{"five_hour":{"utilization":42},"fetched_at":100}`, http.StatusUnauthorized, `{}`, "auth"},
		{"codex 429", "openai", `{"rate_limit":{"primary_window":{"used_percent":12,"limit_window_seconds":18000,"reset_at":1900000000}},"fetched_at":100}`, http.StatusTooManyRequests, `{"error":{"code":429}}`, "rate_limit"},
		{"codex malformed", "openai", `{"rate_limit":{"primary_window":{"used_percent":12}},"fetched_at":100}`, 200, `{"rate_limit":`, "response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer upstream.Close()
			credentials := map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-usage-access"`)}
			if tc.platform == "openai" {
				credentials["chatgpt_account_id"] = common.RawMessage(`"synthetic-account-id"`)
			}
			account, err := model.CreateAccount(t.Context(), model.AccountInput{
				Name: common.GetPointer(tc.name), Platform: &tc.platform, Type: common.GetPointer("oauth"), Credentials: credentials,
			})
			require.NoError(t, err)
			require.NoError(t, model.StoreAccountUsage(t.Context(), account, tc.stored, 100))
			account, err = model.GetAccount(t.Context(), account.Id)
			require.NoError(t, err)
			fetcher := AccountUsageFetcher{Client: upstream.Client(), ClaudeBaseURL: upstream.URL, CodexBaseURL: upstream.URL}
			snapshot, err := fetcher.Refresh(t.Context(), account.Id)
			require.NoError(t, err)
			assert.Equal(t, tc.wantClass, snapshot.ErrorClass)
			assert.NotEmpty(t, snapshot.Message)
			assert.EqualValues(t, 100, snapshot.FetchedAt, "the last successful time is preserved")
			if tc.platform == "anthropic" {
				require.NotNil(t, snapshot.FiveHour)
				assert.Equal(t, 42.0, *snapshot.FiveHour.Utilization)
			} else {
				require.NotNil(t, snapshot.RateLimit)
				assert.Equal(t, 12.0, *snapshot.RateLimit.PrimaryWindow.UsedPercent)
			}
			stored, err := model.GetAccount(t.Context(), account.Id)
			require.NoError(t, err)
			view, err := AccountManagementView(stored)
			require.NoError(t, err)
			require.NotNil(t, view.UsageSnapshot)
			assert.Equal(t, tc.wantClass, view.UsageSnapshot.ErrorClass)
			assert.NotEmpty(t, view.UsageSnapshot.Message)
			assert.EqualValues(t, 100, view.UsageSnapshot.FetchedAt)
			if tc.platform == "anthropic" {
				require.NotNil(t, view.UsageSnapshot.FiveHour)
				assert.Equal(t, 42.0, *view.UsageSnapshot.FiveHour.Utilization)
			}
		})
	}
	previousClient := cnbHTTPClient
	t.Cleanup(func() { cnbHTTPClient = previousClient })
	cnbHTTPClient = func() *http.Client {
		return &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("upstream down")), Request: request}, nil
		})}
	}
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("cnb 502"), Platform: common.GetPointer("cnb"), Type: common.GetPointer("apikey"), ExtraJSON: common.GetPointer(`{"org":"synthetic-org"}`),
		Credentials: map[string]common.RawMessage{"apiKey": common.RawMessage(`"synthetic-workspace-key"`), "cnbToken": common.RawMessage(`"synthetic-personal-key"`)},
	})
	require.NoError(t, err)
	quota, err := ParseCNBChargeQuota([]byte(`{"credit_in_milli":{"total":9000}}`), []byte(`{"credit_in_milli":2000}`), 100)
	require.NoError(t, err)
	encoded, err := common.Marshal(quota)
	require.NoError(t, err)
	require.NoError(t, model.StoreAccountUsage(t.Context(), account, string(encoded), 100))
	for range 2 {
		_, err = (AccountUsageFetcher{}).Refresh(t.Context(), account.Id)
		require.NoError(t, err)
	}
	account, err = model.GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	view, err := AccountManagementView(account)
	require.NoError(t, err)
	assert.Equal(t, "upstream", view.UsageSnapshot.ErrorClass)
	assert.EqualValues(t, 100, view.UsageSnapshot.FetchedAt)
	require.Len(t, view.UsageSnapshot.QuotaBuckets, 3, "the last numbers survive one failure after another")
	assert.Equal(t, 7.0, *view.UsageSnapshot.QuotaBuckets[0].Remaining)
}

func TestAccountUsageTimeoutAndRedirectDoNotLeakCredentials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		accountStoreFixture(t)
		account, err := model.CreateAccount(t.Context(), model.AccountInput{
			Name: common.GetPointer("timeout"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
			Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-timeout-access"`)},
		})
		require.NoError(t, err)
		fetcher := AccountUsageFetcher{Client: &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
			<-request.Context().Done()
			return nil, request.Context().Err()
		})}}
		started := time.Now()
		snapshot, err := fetcher.Refresh(t.Context(), account.Id)
		require.NoError(t, err)
		assert.Equal(t, "timeout", snapshot.ErrorClass)
		assert.Equal(t, 15*time.Second, time.Since(started), "virtual time proves the configured whole-request deadline")
		assert.NotContains(t, snapshot.Message, "synthetic-timeout-access")
	})
	accountStoreFixture(t)
	calls := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) { calls++ }))
	defer target.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Location", target.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer upstream.Close()
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("redirect"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-redirect-access"`)},
	})
	require.NoError(t, err)
	snapshot, err := (AccountUsageFetcher{Client: upstream.Client(), ClaudeBaseURL: upstream.URL}).Refresh(t.Context(), account.Id)
	require.NoError(t, err)
	assert.Equal(t, "upstream", snapshot.ErrorClass)
	assert.Zero(t, calls, "quota requests cannot redirect a bearer credential")
}

func TestAccountUsageTimeoutExpiryAndObsoleteResponse(t *testing.T) {
	accountStoreFixture(t)
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("expired"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-access"`), "expires_at": common.RawMessage(`"1"`)},
	})
	require.NoError(t, err)
	fetcher := AccountUsageFetcher{}
	snapshot, err := fetcher.Refresh(t.Context(), account.Id)
	require.NoError(t, err)
	assert.Equal(t, "auth", snapshot.ErrorClass)
	_, err = model.UpdateAccount(t.Context(), account.Id, model.AccountInput{ClearCredentials: []string{"expires_at"}})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = fetcher.Refresh(ctx, account.Id)
	assert.Error(t, err)
	account, err = model.GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	_, err = model.UpdateAccount(t.Context(), account.Id, model.AccountInput{Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"replacement"`)}})
	require.NoError(t, err)
	assert.Error(t, model.StoreAccountUsage(t.Context(), account, `{"five_hour":{"utilization":8}}`, 100))
	current, err := model.GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.Empty(t, current.UsageSnapshot)
}

func TestGatewayCheckinExportImportUpdatesBySiteAndAccountAndBindsChannels(t *testing.T) {
	db := accountStoreFixture(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.ChannelCheckinState{}, &model.ChannelCheckinAttempt{}))
	if common.MainDatabaseType() != common.DatabaseTypeSQLite {
		t.Skip("SQLite-only synthetic binding fixture")
	}
	subSite, newSite, mixedSite := "https://chatflows.example.invalid", "https://newapi.example.invalid", "https://mixed.example.invalid"
	newBase, subBase, none := newSite+"/api", subSite+"/", ""
	// One channel per platform on its own site; a second sub2api account on the
	// first site makes that channel ambiguous; the mixed site already has a
	// newapi channel and its accounts span both platforms.
	subType, newType := "sub2api", "newapi"
	mkBase := func(value string) *string { return &value }
	channels := []model.Channel{
		{Name: "ch-sub", Type: 1, Models: "m", Key: "k", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: mkBase(subBase), SiteType: &subType},
		{Name: "ch-new-unset", Type: 1, Models: "m", Key: "k", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: mkBase(newBase), SiteType: &none},
		{Name: "ch-mixed", Type: 1, Models: "m", Key: "k", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: mkBase(mixedSite), SiteType: &newType},
		{Name: "ch-other", Type: 1, Models: "m", Key: "k", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &none},
	}
	for i := range channels {
		require.NoError(t, db.Create(&channels[i]).Error)
	}
	document := func(accounts string) []byte {
		return []byte(`{"format":"gateway-checkin-accounts","version":2,"exportedAt":"2026-12-24T00:00:00.000Z","accounts":[` + accounts + `]}`)
	}
	first := document(`
{"provider":"chatflows","site":"https://chatflows.example.invalid/","id":"1001","name":"Chat 1","email":"one@example.invalid","username":"one@example.invalid","password":"synthetic-sub-password","auth_mode":"password","totp":"jbsw y3dp ehpk 3pxp"},
{"provider":"newapi","site":"https://newapi.example.invalid/api","id":"2002","user_id":"42","email":"two@example.invalid","token":"synthetic-new-token","refresh_token":"synthetic-new-refresh","auth_mode":"token"},
{"provider":"chatflows","id":"3003","email":"three@example.invalid","password":"synthetic-three-password","auth_mode":"password"},
{"provider":"newapi","site":"https://mixed.example.invalid","id":"4004","user_id":"77","token":"synthetic-mixed-new"},
{"provider":"chatflows","site":"https://mixed.example.invalid","id":"5005","email":"five@example.invalid","password":"synthetic-mixed-sub","auth_mode":"password"},
{"provider":"chatflows","site":"https://chatflows.example.invalid","id":"6006","name":"Chat 2","email":"one@example.invalid","username":"second@example.invalid","password":"synthetic-sub-password-2","auth_mode":"password"},
{"provider":"newapi","site":"https://plain.example.invalid","id":"7007","token":"synthetic-plain","user_id":"9"}`)
	result, err := ImportAccountGatewayCheckin(t.Context(), first)
	require.NoError(t, err)
	assert.Equal(t, 7, result.Created, "all accounts of a valid document are stored")
	require.Empty(t, result.Errors)

	// Site + account identity updates the existing rows instead of duplicating.
	second := document(`
{"provider":"chatflows","site":"https://chatflows.example.invalid","id":"1001","username":"one@example.invalid","password":"synthetic-sub-password-2","auth_mode":"password"},
{"provider":"newapi","site":"https://newapi.example.invalid","id":"2002","user_id":"42","token":"synthetic-new-token-2","auth_mode":"token"}`)
	updated, err := ImportAccountGatewayCheckin(t.Context(), second)
	require.NoError(t, err)
	assert.Equal(t, 0, updated.Created)
	assert.Equal(t, 2, updated.Updated)

	var rows []model.Account
	require.NoError(t, db.Order("id").Find(&rows).Error)
	require.Len(t, rows, 7)
	credentials, err := rows[0].OpenCredentials()
	require.NoError(t, err)
	assert.Equal(t, `"synthetic-sub-password-2"`, string(credentials[AccountCredentialPassword]))
	assert.Equal(t, `"JBSWY3DPEHPK3PXP"`, string(credentials[AccountCredentialTOTP]))
	assert.Equal(t, `"https://chatflows.example.invalid"`, string(credentials[AccountCredentialSiteURL]))
	newCredentials, err := rows[1].OpenCredentials()
	require.NoError(t, err)
	assert.Equal(t, `"synthetic-new-token-2"`, string(newCredentials[AccountCredentialAccessToken]))
	assert.Equal(t, `"synthetic-new-refresh"`, string(newCredentials[AccountCredentialRefreshToken]))
	assert.Equal(t, `"42"`, string(newCredentials[AccountCredentialUserID]))
	assert.Equal(t, `"https://newapi.example.invalid"`, string(newCredentials[AccountCredentialSiteURL]))
	assert.Equal(t, "newapi", rows[1].Platform)
	assert.Equal(t, "sub2api", rows[0].Platform)

	// The unset channel got the unique platform of its site and was bound to its
	// only account; the sub2api site has two accounts and stayed unbound.
	require.NoError(t, db.Where("id = ?", channels[1].Id).Take(&channels[1]).Error)
	assert.Equal(t, "newapi", channels[1].SiteTypeValue())
	var bound model.ChannelCheckinState
	require.NoError(t, db.Where("channel_id = ?", channels[1].Id).Take(&bound).Error)
	assert.Equal(t, rows[1].Id, bound.AccountID)
	var count int64
	require.NoError(t, db.Model(&model.ChannelCheckinState{}).Where("channel_id IN ?", []int{channels[0].Id, channels[3].Id}).Count(&count).Error)
	assert.Zero(t, count, "channels with several candidates or no matches stay unbound")
	// The mixed site has one account per platform; the channel's picked site
	// type leaves exactly one candidate.
	var mixed model.ChannelCheckinState
	require.NoError(t, db.Where("channel_id = ?", channels[2].Id).Take(&mixed).Error)
	assert.Equal(t, rows[3].Id, mixed.AccountID)
	assert.Equal(t, 2, result.Bound+updated.Bound)
	assert.Equal(t, 1, result.Ambiguous)

	// A later export that carries only a token must not clear the stored
	// password, refresh token or TOTP of an existing account.
	partial := document(`{"provider":"chatflows","site":"https://chatflows.example.invalid","id":"1001","username":"one@example.invalid","token":"synthetic-sub-access","auth_mode":"token"}`)
	partialResult, err := ImportAccountGatewayCheckin(t.Context(), partial)
	require.NoError(t, err)
	assert.Equal(t, 1, partialResult.Updated)
	partialCredentials, err := model.GetAccount(t.Context(), rows[0].Id)
	require.NoError(t, err)
	partialValues, err := partialCredentials.OpenCredentials()
	require.NoError(t, err)
	assert.Equal(t, `"synthetic-sub-access"`, string(partialValues[AccountCredentialAccessToken]))
	assert.Equal(t, `"synthetic-sub-password-2"`, string(partialValues[AccountCredentialPassword]))
	assert.Equal(t, `"JBSWY3DPEHPK3PXP"`, string(partialValues[AccountCredentialTOTP]))
	newPartialAccount, err := model.GetAccount(t.Context(), rows[1].Id)
	require.NoError(t, err)
	newPartialValues, err := newPartialAccount.OpenCredentials()
	require.NoError(t, err)
	assert.Equal(t, `"synthetic-new-refresh"`, string(newPartialValues[AccountCredentialRefreshToken]))
}

func TestGatewayCheckinExportValidationRejectsWholeFilesBeforeWrites(t *testing.T) {
	db := accountStoreFixture(t)
	valid := `{"provider":"newapi","site":"https://site.example.invalid","id":"1","user_id":"7","token":"synthetic-token","auth_mode":"token"}`
	for name, body := range map[string]string{
		"wrong format":   `{"format":"other","version":2,"accounts":[]}`,
		"wrong version":  `{"format":"gateway-checkin-accounts","version":1,"accounts":[]}`,
		"missing array":  `{"format":"gateway-checkin-accounts","version":2}`,
		"telegram auth":  `{"format":"gateway-checkin-accounts","version":2,"accounts":[` + valid + `,{"provider":"newapi","site":"https://site.example.invalid","id":"2","token":"t","user_id":"8","telegram_auth":{}}]}`,
		"bad provider":   `{"format":"gateway-checkin-accounts","version":2,"accounts":[` + valid + `,{"provider":"other","id":"3","token":"t"}]}`,
		"missing site":   `{"format":"gateway-checkin-accounts","version":2,"accounts":[` + valid + `,{"provider":"newapi","id":"4","token":"t","user_id":"9"}]}`,
		"bad totp":       `{"format":"gateway-checkin-accounts","version":2,"accounts":[` + valid + `,{"provider":"chatflows","id":"5","password":"p","username":"u","totp":"short"}]}`,
		"missing secret": `{"format":"gateway-checkin-accounts","version":2,"accounts":[` + valid + `,{"provider":"newapi","id":"6","user_id":"10","auth_mode":"token"}]}`,
		"duplicate":      `{"format":"gateway-checkin-accounts","version":2,"accounts":[` + valid + `,` + valid + `]}`,
		"not json":       `{"format":"gateway-checkin-accounts","version":2,"accounts":[`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ImportAccountGatewayCheckin(t.Context(), []byte(body))
			assert.ErrorIs(t, err, ErrAccountGatewayCheckinInvalid)
			var count int64
			require.NoError(t, db.Model(&model.Account{}).Count(&count).Error)
			assert.Zero(t, count, "nothing is written when the document fails validation")
		})
	}
}

func TestPreflightAccountCheckinCredentialsKeepsOlderAccountsEditable(t *testing.T) {
	accountStoreFixture(t)
	older, err := model.CreateAccount(t.Context(), model.AccountInput{Name: common.GetPointer("older"), Platform: common.GetPointer("newapi"), Type: common.GetPointer("apikey"),
		Credentials: map[string]common.RawMessage{"api_key": common.RawMessage(`"synthetic-token"`), AccountCredentialUserID: common.RawMessage(`"73"`)}})
	require.NoError(t, err)

	rename := &model.AccountInput{Name: common.GetPointer("renamed"), Status: common.GetPointer("disabled"), Type: common.GetPointer("apikey")}
	require.NoError(t, PreflightAccountCheckinCredentials(t.Context(), rename, older.Id), "an edit without credentials needs no site address")
	assert.Empty(t, rename.Credentials, "the stored credentials are not rewritten")

	addSite := &model.AccountInput{Credentials: map[string]common.RawMessage{AccountCredentialSiteURL: common.RawMessage(`"https://site.example.invalid"`)}}
	require.NoError(t, PreflightAccountCheckinCredentials(t.Context(), addSite, older.Id), "the stored api_key still signs in")
	assert.Equal(t, `"synthetic-token"`, string(addSite.Credentials["api_key"]))
	assert.Equal(t, `"token"`, string(addSite.Credentials[AccountCredentialAuthMode]))

	require.ErrorIs(t, PreflightAccountCheckinCredentials(t.Context(), &model.AccountInput{ClearCredentials: []string{"api_key"}}, older.Id), model.ErrAccountInvalid)
}

func TestPreflightAccountCheckinCredentialsAcceptsPasswordOrTokenAndKeepsStoredSecrets(t *testing.T) {
	accountStoreFixture(t)
	platform, kind := "sub2api", "upstream"
	create := func(credentials map[string]string) *model.AccountInput {
		values := map[string]common.RawMessage{}
		for key, value := range credentials {
			if key == AccountCredentialUsername || key == AccountCredentialEmail || key == AccountCredentialUserID {
				continue
			}
			raw, err := common.Marshal(value)
			require.NoError(t, err)
			values[key] = raw
		}
		for key, value := range credentials {
			if key != AccountCredentialUsername && key != AccountCredentialEmail && key != AccountCredentialUserID {
				continue
			}
			raw, err := common.Marshal(value)
			require.NoError(t, err)
			values[key] = raw
		}
		return &model.AccountInput{Platform: &platform, Type: &kind, Credentials: values}
	}
	require.ErrorIs(t, PreflightAccountCheckinCredentials(t.Context(), create(map[string]string{AccountCredentialSiteURL: "https://site.example.invalid"}), 0), model.ErrAccountInvalid, "site without any credential")
	require.ErrorIs(t, PreflightAccountCheckinCredentials(t.Context(), create(map[string]string{AccountCredentialSiteURL: "http://site.example.invalid", AccountCredentialUsername: "u", AccountCredentialPassword: "p", AccountCredentialAuthMode: "password"}), 0), model.ErrAccountInvalid)
	passwordType := "upstream"
	input := create(map[string]string{AccountCredentialSiteURL: "site.example.invalid/api", AccountCredentialUsername: "u@example.invalid", AccountCredentialPassword: "synthetic-password", AccountCredentialAuthMode: "password", AccountCredentialTOTP: "otpauth://totp/x?secret=jbswy3dpehpk3pxp"})
	input.Type = &passwordType
	require.NoError(t, PreflightAccountCheckinCredentials(t.Context(), input, 0))
	assert.Equal(t, `"https://site.example.invalid"`, string(input.Credentials[AccountCredentialSiteURL]))
	assert.Equal(t, `"password"`, string(input.Credentials[AccountCredentialAuthMode]))
	assert.Equal(t, `"JBSWY3DPEHPK3PXP"`, string(input.Credentials[AccountCredentialTOTP]))
	name := "site account"
	input.Name = &name
	created, err := model.CreateAccount(t.Context(), *input)
	require.NoError(t, err)
	// An update that only changes the token method keeps the stored password
	// and TOTP and switches the mode.
	update := &model.AccountInput{Type: &passwordType, Credentials: map[string]common.RawMessage{AccountCredentialAccessToken: common.RawMessage(`"synthetic-access"`), AccountCredentialAuthMode: common.RawMessage(`"token"`)}}
	stored, err := created.OpenCredentials()
	require.NoError(t, err)
	assert.NotEqual(t, `"synthetic-password"`, string(update.Credentials[AccountCredentialPassword]), "the update input carries no stored secret")
	require.NoError(t, PreflightAccountCheckinCredentials(t.Context(), update, created.Id))
	assert.Equal(t, `"synthetic-access"`, string(update.Credentials[AccountCredentialAccessToken]))
	assert.Equal(t, `"synthetic-password"`, string(update.Credentials[AccountCredentialPassword]))
	assert.Equal(t, `"JBSWY3DPEHPK3PXP"`, string(update.Credentials[AccountCredentialTOTP]))
	_, err = model.UpdateAccount(t.Context(), created.Id, *update)
	require.NoError(t, err)
	reloaded, err := model.GetAccount(t.Context(), created.Id)
	require.NoError(t, err)
	after, err := reloaded.OpenCredentials()
	require.NoError(t, err)
	assert.Equal(t, `"token"`, string(after[AccountCredentialAuthMode]))
	assert.Equal(t, `"synthetic-access"`, string(after[AccountCredentialAccessToken]))
	assert.Equal(t, `"synthetic-password"`, string(after[AccountCredentialPassword]), "the stored password survives an update")
	assert.Equal(t, `"JBSWY3DPEHPK3PXP"`, string(after[AccountCredentialTOTP]), "the stored TOTP survives an update")
	assert.Equal(t, `"synthetic-password"`, string(stored[AccountCredentialPassword]))
	view, viewErr := AccountManagementView(reloaded)
	require.NoError(t, viewErr)
	encoded, encErr := common.Marshal(view)
	require.NoError(t, encErr)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "synthetic-access")
	assert.NotContains(t, string(encoded), "synthetic-password")
	assert.NotContains(t, string(encoded), "JBSWY3DPEHPK3PXP")
}

// A re-import updates paused accounts instead of duplicating them, aligns the
// account type with the imported credential mode, keeps a channel's schedule on
// rebinding and leaves the account name readable.
func TestGatewayCheckinReimportKeepsStatusScheduleAndName(t *testing.T) {
	db := accountStoreFixture(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.ChannelCheckinState{}, &model.ChannelCheckinAttempt{}))
	const site = "https://reimport.example.invalid"
	document := func(account string) []byte {
		return []byte(`{"format":"gateway-checkin-accounts","version":2,"exportedAt":"2026-12-24T00:00:00.000Z","accounts":[` + account + `]}`)
	}
	parsed, err := ParseAccountGatewayCheckinExport(document(`{"provider":"newapi","site":"` + site + `","id":"1","user_id":"7","token":"synthetic-token"}`))
	require.NoError(t, err)
	assert.Equal(t, "2026-12-24T00:00:00.000Z", parsed.ExportedAt)

	raw := func(value string) common.RawMessage {
		encoded, err := common.Marshal(value)
		require.NoError(t, err)
		return encoded
	}
	console := model.AccountInput{Name: common.GetPointer("user@example.invalid"), Platform: common.GetPointer("newapi"), Type: common.GetPointer("apikey"), Credentials: map[string]common.RawMessage{
		AccountCredentialSiteURL: raw(site), AccountCredentialUsername: raw("user@example.invalid"), AccountCredentialUserID: raw("7"), AccountCredentialAccessToken: raw("synthetic-old-token"),
	}}
	require.NoError(t, PreflightAccountCheckinCredentials(t.Context(), &console, 0))
	account, err := model.CreateAccount(t.Context(), console)
	require.NoError(t, err)
	_, err = model.UpdateAccount(t.Context(), account.Id, model.AccountInput{Status: common.GetPointer("disabled")})
	require.NoError(t, err)

	channel := model.Channel{Name: "ch-reimport", Type: 1, Models: "m", Key: "k", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: common.GetPointer(site + "/v1"), SiteType: common.GetPointer("none")}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&model.ChannelCheckinState{ChannelID: channel.Id, AccountID: 999999, BindingID: "stale-binding", SiteURL: site + "/old", TimeZone: "Asia/Shanghai", DailyTime: "09:30", JitterSeconds: 600, PlanVersion: 1}).Error)

	entry := document(`{"provider":"newapi","site":"` + site + `","id":"7","user_id":"7","username":"user@example.invalid","password":"synthetic-password","auth_mode":"password"}`)
	result, err := ImportAccountGatewayCheckin(t.Context(), entry)
	require.NoError(t, err)
	require.Empty(t, result.Errors)
	assert.Zero(t, result.Created)
	assert.Equal(t, 1, result.Updated)
	assert.Zero(t, result.Bound, "a paused account is never bound automatically")
	account, err = model.GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.Equal(t, "disabled", account.Status)
	assert.Equal(t, "upstream", account.Type, "a password account is an upstream account")
	view, err := AccountManagementView(account)
	require.NoError(t, err)
	assert.Equal(t, "user@example.invalid", view.Name)
	require.NotNil(t, view.SiteAccount)
	assert.Equal(t, AccountCheckinSiteView{SiteURL: site, Username: "user@example.invalid", UserID: "7", AuthMode: "password"}, *view.SiteAccount)

	_, err = model.UpdateAccount(t.Context(), account.Id, model.AccountInput{Status: common.GetPointer("active")})
	require.NoError(t, err)
	result, err = ImportAccountGatewayCheckin(t.Context(), entry)
	require.NoError(t, err)
	assert.Equal(t, 1, result.Bound)
	var state model.ChannelCheckinState
	require.NoError(t, db.Where("channel_id = ?", channel.Id).Take(&state).Error)
	assert.Equal(t, account.Id, state.AccountID)
	assert.Equal(t, []any{"Asia/Shanghai", "09:30", 600}, []any{state.TimeZone, state.DailyTime, state.JitterSeconds})
	endpoint, err := channelCheckinEndpoint(state.SiteURL, "/api/user/checkin")
	require.NoError(t, err)
	assert.Equal(t, site+"/api/user/checkin", endpoint, "a /v1 channel URL still reaches the site root")

	// Clearing the password leaves a password account without its credential.
	require.ErrorIs(t, PreflightAccountCheckinCredentials(t.Context(), &model.AccountInput{ClearCredentials: []string{AccountCredentialPassword}, Credentials: map[string]common.RawMessage{AccountCredentialAuthMode: raw("password")}}, account.Id), model.ErrAccountInvalid)
}

// sealedAccount carries an empty credential set so the management view of a
// paged row can be built without a database.
func sealedAccount(t *testing.T, id int, status string, rateLimitResetAt, tempUnschedulableUntil int64) *model.Account {
	t.Helper()
	sealed, err := common.SealSecret([]byte("{}"), "accounts/credentials/"+strconv.Itoa(id))
	require.NoError(t, err)
	return &model.Account{Id: id, Status: status, Credentials: sealed, Extra: "{}", RateLimitResetAt: rateLimitResetAt, TempUnschedulableUntil: tempUnschedulableUntil}
}

// A rate-limited account is abnormal, not normal: it sits inside a cooldown
// and needs attention like a failed one. status=active lists only normal rows,
// status=error lists every abnormal row including the cooldowns, and
// status=rate_limited lists only the cooldowns. Every matching row is counted
// and paged, not just the rows of the current page.
func TestAccountCredentialRateLimitedFilter(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "test-crypto-secret-for-filter")
	now := time.Now().Unix()
	local := func(id int, status string, rateLimitResetAt, tempUnschedulableUntil int64) AccountCredentialRow {
		return AccountCredentialRow{
			Kind: "local", RowID: "local:" + strconv.Itoa(id), SourceKey: "local", SourceLabel: "Local",
			Status: status,
			local:  sealedAccount(t, id, status, rateLimitResetAt, tempUnschedulableUntil),
		}
	}
	rows := []AccountCredentialRow{
		local(1, "active", now+300, 0),   // in cooldown: abnormal
		local(2, "active", 0, now+600),   // temp unschedulable: abnormal
		local(3, "active", now-300, 0),   // cooldown over: normal
		local(4, "active", 0, 0),         // never limited: normal
		local(5, "disabled", now+300, 0), // disabled wins over the cooldown
	}

	// No chip: the two cooldown rows count as abnormal, not normal.
	list, err := QueryAccountCredentialRows(t.Context(), rows, AccountCredentialQuery{Source: "all", Visibility: "visible", Sort: "priority", Page: 1, PageSize: 20})
	require.NoError(t, err)
	assert.Equal(t, 5, list.Stats.All)
	assert.Equal(t, 2, list.Stats.Abnormal, "both cooldown rows are abnormal")
	assert.Equal(t, 2, list.Stats.Normal, "only the rows outside a cooldown stay normal")
	assert.Equal(t, 1, list.Stats.Disabled)

	// Each status chip opens exactly the rows its number counts.
	statusCounts := map[string]int{
		"active":       list.Stats.Normal,
		"error":        list.Stats.Abnormal,
		"disabled":     list.Stats.Disabled,
		"rate_limited": 2,
	}
	for status, want := range statusCounts {
		filtered, err := QueryAccountCredentialRows(t.Context(), rows, AccountCredentialQuery{Source: "all", Status: status, Visibility: "visible", Sort: "priority", Page: 1, PageSize: 20})
		require.NoError(t, err, status)
		assert.Len(t, filtered.Items, want, "status=%s opens the rows its chip counts", status)
		assert.Equal(t, want, filtered.Total, "status=%s total matches the chip", status)
	}

	// status=active lists only normal rows; status=error adds the cooldowns.
	activeIDs := statusIDs(t, rows, "active")
	assert.ElementsMatch(t, []int{3, 4}, activeIDs)
	errorIDs := statusIDs(t, rows, "error")
	assert.ElementsMatch(t, []int{1, 2}, errorIDs)
	rateLimitedIDs := statusIDs(t, rows, "rate_limited")
	assert.ElementsMatch(t, []int{1, 2}, rateLimitedIDs)
}

func statusIDs(t *testing.T, rows []AccountCredentialRow, status string) []int {
	t.Helper()
	list, err := QueryAccountCredentialRows(t.Context(), rows, AccountCredentialQuery{Source: "all", Status: status, Visibility: "visible", Sort: "priority", Page: 1, PageSize: 100})
	require.NoError(t, err)
	ids := make([]int, 0, len(list.Items))
	for _, item := range list.Items {
		ids = append(ids, item.local.Id)
	}
	return ids
}

// Paging a rate-limited filter returns the rows of the requested page from
// the full filtered set, never an empty page because the matches live on
// another page.
func TestAccountCredentialRateLimitedFilterPages(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "test-crypto-secret-for-filter")
	now := time.Now().Unix()
	rows := make([]AccountCredentialRow, 0, 25)
	for i := range 25 {
		rows = append(rows, AccountCredentialRow{
			Kind: "local", RowID: "local:" + strconv.Itoa(i+1), SourceKey: "local", SourceLabel: "Local",
			Status: "active",
			local:  sealedAccount(t, i+1, "active", now+300, 0),
		})
	}
	query := AccountCredentialQuery{Source: "all", Status: "rate_limited", Visibility: "visible", Sort: "created", Order: "asc", Page: 2, PageSize: 20}
	list, err := QueryAccountCredentialRows(t.Context(), rows, query)
	require.NoError(t, err)
	assert.Equal(t, 25, list.Total)
	require.Len(t, list.Items, 5, "page 2 holds the remaining five rate-limited rows")
}
