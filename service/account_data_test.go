package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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

func accountStoreFixture(t *testing.T) *gorm.DB {
	t.Helper()
	t.Setenv("CRYPTO_SECRET", "synthetic-service-account-key")
	if dialect := os.Getenv("TEST_ACCOUNT_DIALECT"); dialect != "" && dialect != "sqlite" {
		t.Setenv("TEST_TASK_DB_DIALECT", dialect)
		db := useProviderPluginDatabase(t)
		db.Logger = logger.Discard
		require.NoError(t, db.AutoMigrate(&model.Account{}, &model.AccountProxyEscrow{}))
		return db
	}
	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/accounts.db"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Account{}, &model.AccountProxyEscrow{}))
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
			assert.True(t, strings.HasPrefix(row.Credentials, "v1:"))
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
					assert.Equal(t, `"synthetic-registration-key"`, string(secrets["registrationToken"]))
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
					want = "[" + want + "]"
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
	result, err := ImportAccountData(t.Context(), payload)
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
	assert.True(t, strings.HasPrefix(stored.ImportData, "v1:"))
	exported, err := ExportAccountData(t.Context(), []int{stored.Id})
	require.NoError(t, err)
	assert.Equal(t, "sub2api-data", exported.Type)
	assert.Equal(t, 1, exported.Version)
	assert.Equal(t, payload.Proxies, exported.Proxies)
	require.Len(t, exported.Accounts, 1)
	want, err := common.Marshal(payload.Accounts[0])
	require.NoError(t, err)
	actual, err := common.Marshal(exported.Accounts[0])
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(actual))
	exported.Type = "sub2api-bundle"
	reimported, err := ImportAccountData(t.Context(), *exported)
	require.NoError(t, err)
	assert.Equal(t, 1, reimported.AccountCreated)
	assert.Equal(t, 2, reimported.ProxyReused)
	rows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{}, 0, 10)
	require.NoError(t, err)
	again, err := ExportAccountData(t.Context(), []int{rows[0].Id})
	require.NoError(t, err)
	actual, err = common.Marshal(again.Accounts[0])
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(actual))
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
	result, err := ImportAccountData(t.Context(), AccountDataPayload{Proxies: []AccountDataProxy{primary, backup}, Accounts: []AccountDataAccount{account}})
	require.NoError(t, err)
	require.Equal(t, 1, result.AccountCreated)
	account.Name = "reuse only primary"
	result, err = ImportAccountData(t.Context(), AccountDataPayload{Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{account}})
	require.NoError(t, err)
	require.Equal(t, 1, result.AccountCreated)
	rows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{Keyword: account.Name}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	exported, err := ExportAccountData(t.Context(), []int{rows[0].Id})
	require.NoError(t, err)
	assert.Equal(t, []AccountDataProxy{primary, backup}, exported.Proxies, "an escrow reuse must preserve the referenced backup, not only the primary")
}

func TestAccountDataEscrowDoesNotCopyUnrelatedProxyBundlePerAccount(t *testing.T) {
	accountStoreFixture(t)
	primary := AccountDataProxy{ProxyKey: "synthetic-small-key", Name: "selected", Protocol: "http", Host: "selected.invalid", Port: 8080, Status: "active"}
	unrelated := AccountDataProxy{ProxyKey: "synthetic-unrelated-key", Name: "unrelated", Protocol: "http", Host: "unrelated.invalid", Port: 8081, Password: strings.Repeat("x", 41000), Status: "active"}
	account := AccountDataAccount{Name: "bounded escrow", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-small-access"`)}, ProxyKey: &primary.ProxyKey, Concurrency: 3, Priority: 50}
	result, err := ImportAccountData(t.Context(), AccountDataPayload{Proxies: []AccountDataProxy{primary, unrelated}, Accounts: []AccountDataAccount{account}})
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
	result, err := ImportAccountData(t.Context(), AccountDataPayload{Proxies: []AccountDataProxy{proxy}, Accounts: []AccountDataAccount{account}})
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
	result, err = ImportAccountData(t.Context(), AccountDataPayload{Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{account}})
	require.NoError(t, err)
	require.Equal(t, 1, result.AccountCreated)
	rows, _, err = model.ListAccounts(t.Context(), model.AccountFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	exported, err := ExportAccountData(t.Context(), []int{rows[0].Id})
	require.NoError(t, err)
	assert.Equal(t, []AccountDataProxy{proxy}, exported.Proxies)
	result, err = ImportAccountData(t.Context(), AccountDataPayload{Proxies: []AccountDataProxy{proxy}, Accounts: []AccountDataAccount{}})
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
	result, err := ImportAccountData(t.Context(), AccountDataPayload{Proxies: []AccountDataProxy{proxy}, Accounts: []AccountDataAccount{account}})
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
					result, err := ImportAccountData(t.Context(), AccountDataPayload{Proxies: []AccountDataProxy{backup}, Accounts: []AccountDataAccount{}})
					require.NoError(t, err)
					require.Equal(t, 1, result.ProxyCreated)
				}
				proxies = []AccountDataProxy{primary, replacement}
			}
			if scenario == "same key reused is unambiguous" {
				proxies = []AccountDataProxy{primary, backup}
			}
			account := AccountDataAccount{Name: "ambiguous backup", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-ambiguity-access"`)}, ProxyKey: &primary.ProxyKey}
			result, err := ImportAccountData(t.Context(), AccountDataPayload{Proxies: proxies, Accounts: []AccountDataAccount{account}})
			require.NoError(t, err)
			if scenario == "same key reused is unambiguous" {
				require.Equal(t, 1, result.AccountCreated)
				rows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{}, 0, 10)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				exported, err := ExportAccountData(t.Context(), []int{rows[0].Id})
				require.NoError(t, err)
				assert.Equal(t, []AccountDataProxy{primary, backup}, exported.Proxies)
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

func TestAccountUsageTransientFailuresRetainLastGoodQuotaAndSummarizeBodies(t *testing.T) {
	accountStoreFixture(t)
	for _, test := range []struct {
		name, platform               string
		status                       int
		body, wantClass, wantMessage string
	}{
		{"Claude 429 envelope", "anthropic", http.StatusTooManyRequests, `{"type":"error","error":{"type":"rate_limit_error","message":"retry later secret=synthetic-provider-secret"}}`, "rate_limit", "Account usage is rate limited"},
		{"Claude 503 envelope", "anthropic", http.StatusServiceUnavailable, `{"type":"error","error":{"type":"api_error","message":"` + strings.Repeat("upstream private detail ", 20) + `"}}`, "upstream", "Upstream usage service is temporarily unavailable"},
		{"Codex timeout", "openai", 0, "timeout", "timeout", "Account usage request timed out"},
		{"Codex network", "openai", 0, "network", "network", "Failed to fetch account usage"},
	} {
		t.Run(test.name, func(t *testing.T) {
			account, err := model.CreateAccount(t.Context(), model.AccountInput{
				Name: common.GetPointer("transient usage"), Platform: common.GetPointer(test.platform), Type: common.GetPointer("oauth"),
				Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-usage-access"`), "chatgpt_account_id": common.RawMessage(`"synthetic-account-id"`)},
			})
			require.NoError(t, err)
			prior := AccountUsageSnapshot{FetchedAt: 1234}
			if test.platform == "anthropic" {
				prior.FiveHour = &AccountUsageWindow{Utilization: common.GetPointer(12.5), ResetsAt: "2030-01-02T03:04:05Z"}
				prior.SevenDay = &AccountUsageWindow{Utilization: common.GetPointer(44.0)}
				prior.SevenDayOpus = &AccountUsageWindow{Utilization: common.GetPointer(76.0)}
				prior.QuotaBuckets = []AccountQuotaSnapshotBucket{{ID: "credits", Kind: "credits", Label: "Credits", Unit: "credits", State: "known", Remaining: common.GetPointer(17.0)}}
			} else {
				prior.RateLimit = &AccountCodexRateLimit{PrimaryWindow: &AccountCodexWindow{UsedPercent: common.GetPointer(8.0), LimitWindowSeconds: 18000, ResetAt: 1900000000}}
				prior.QuotaBuckets = []AccountQuotaSnapshotBucket{{ID: "core", Kind: "core_hours", Label: "Core hours", Unit: "core_hours", State: "partial", Remaining: common.GetPointer(3.0)}}
			}
			encodedPrior, err := common.Marshal(&prior)
			require.NoError(t, err)
			require.NoError(t, model.DB.Model(&model.Account{}).Where("id = ?", account.Id).Updates(map[string]any{"usage_snapshot": string(encodedPrior), "usage_fetched_at": prior.FetchedAt}).Error)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if test.status == 0 {
					if test.body == "timeout" {
						http.Error(w, "not reached", http.StatusInternalServerError)
						return
					}
					if test.body == "network" {
						return
					}
					http.Error(w, "not reached", http.StatusBadGateway)
					return
				}
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			t.Cleanup(upstream.Close)
			fetcher := AccountUsageFetcher{Client: upstream.Client(), ClaudeBaseURL: upstream.URL, CodexBaseURL: upstream.URL}
			if test.body == "timeout" {
				fetcher.Client = &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
					<-request.Context().Done()
					return nil, request.Context().Err()
				})}
			}
			snapshot, err := fetcher.Refresh(t.Context(), account.Id)
			require.NoError(t, err)
			assert.Equal(t, test.wantClass, snapshot.ErrorClass)
			assert.Equal(t, test.wantMessage, snapshot.Message)
			assert.EqualValues(t, prior.FetchedAt, snapshot.FetchedAt, "last successful sample time is not overwritten by refresh failure")
			assert.NotContains(t, snapshot.Message, "synthetic-provider-secret")
			assert.NotContains(t, snapshot.Message, `{"type":"error"`)
			stored, err := model.GetAccount(t.Context(), account.Id)
			require.NoError(t, err)
			var persisted AccountUsageSnapshot
			require.NoError(t, common.UnmarshalJsonStr(stored.UsageSnapshot, &persisted))
			assert.Equal(t, snapshot, &persisted)
			if test.platform == "anthropic" {
				assert.Equal(t, 12.5, *persisted.FiveHour.Utilization)
				assert.Equal(t, 44.0, *persisted.SevenDay.Utilization)
				assert.Equal(t, 76.0, *persisted.SevenDayOpus.Utilization)
			} else {
				assert.Equal(t, 8.0, *persisted.RateLimit.PrimaryWindow.UsedPercent)
			}
			view, err := AccountManagementView(stored)
			require.NoError(t, err)
			require.NotNil(t, view.UsageSnapshot)
			assert.Equal(t, test.wantClass, view.UsageSnapshot.ErrorClass)
			assert.Equal(t, test.wantMessage, view.UsageSnapshot.Message)
			if test.platform == "anthropic" {
				assert.Equal(t, 12.5, *view.UsageSnapshot.FiveHour.Utilization, "the usage cell keeps rendering the last successful window")
			}
		})
	}
}

func TestAccountUsageErrorBodiesAreNeverRenderedVerbatim(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		want   string
	}{
		{http.StatusTooManyRequests, `{"type":"error","error":{"type":"rate_limit_error","message":"private rate limit text"}}`, "Account usage is rate limited"},
		{http.StatusBadGateway, `{"type":"error","error":{"type":"api_error","message":"private server detail"}}`, "Upstream usage service is temporarily unavailable"},
		{http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"private schema detail"}}`, "Upstream usage request failed (HTTP 400)"},
	} {
		message := accountUsageErrorSummary(test.status, []byte(test.body))
		assert.Equal(t, test.want, message)
		assert.NotContains(t, message, test.body)
	}
}

func TestAccountUsageTransientRefreshRetainsLastSuccessfulSnapshot(t *testing.T) {
	accountStoreFixture(t)
	for _, scenario := range []struct {
		name, platform, successBody string
		status                      int
		errorBody                   string
		transportError              error
		wantClass, wantMessage      string
	}{
		{
			name: "rate limited Claude", platform: "anthropic", status: http.StatusTooManyRequests,
			successBody: `{"five_hour":{"utilization":12.5,"resets_at":"2030-01-02T03:04:05Z"},"seven_day":{"utilization":42},"seven_day_opus":{"utilization":33},"quota_buckets":[{"id":"credits","kind":"credits","label":"Credits","unit":"credits","state":"known","remaining":7}]}`,
			errorBody:   `{"type":"error","error":{"type":"rate_limit_error","message":"secret provider detail synthetic-private-upstream"}}`,
			wantClass:   "rate_limit", wantMessage: "Account usage is rate limited",
		},
		{
			name: "server error Codex", platform: "openai", status: http.StatusServiceUnavailable,
			successBody: `{"rate_limit":{"primary_window":{"used_percent":8,"limit_window_seconds":18000,"reset_at":1900000000},"secondary_window":{"used_percent":31,"limit_window_seconds":604800,"reset_at":1900000001}},"quota_buckets":[{"id":"cores","kind":"core_hours","label":"Core hours","unit":"core_hours","state":"partial","remaining":3}]}`,
			errorBody:   `{"type":"error","error":{"type":"api_error","message":"` + strings.Repeat("private upstream detail ", 30) + `"}}`,
			wantClass:   "upstream", wantMessage: "Upstream usage service is temporarily unavailable",
		},
		{
			name: "timeout", platform: "anthropic", wantClass: "timeout", wantMessage: "Account usage request timed out",
			successBody: `{"five_hour":{"utilization":19},"seven_day":{"utilization":39}}`, transportError: context.DeadlineExceeded,
		},
		{
			name: "network failure", platform: "openai", wantClass: "network", wantMessage: "Failed to fetch account usage",
			successBody: `{"rate_limit":{"primary_window":{"used_percent":9,"limit_window_seconds":18000}}}`, transportError: errors.New("synthetic transport private detail"),
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			account, err := model.CreateAccount(t.Context(), model.AccountInput{
				Name: common.GetPointer("transient usage"), Platform: common.GetPointer(scenario.platform), Type: common.GetPointer("oauth"),
				Credentials: map[string]common.RawMessage{
					"access_token":       common.RawMessage(`"synthetic-usage-access"`),
					"chatgpt_account_id": common.RawMessage(`"synthetic-account-id"`),
				},
			})
			require.NoError(t, err)
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				if calls == 1 {
					w.WriteHeader(http.StatusOK)
					_, _ = io.WriteString(w, scenario.successBody)
					return
				}
				w.WriteHeader(scenario.status)
				_, _ = io.WriteString(w, scenario.errorBody)
			}))
			t.Cleanup(upstream.Close)
			fetcher := AccountUsageFetcher{Client: upstream.Client(), ClaudeBaseURL: upstream.URL, CodexBaseURL: upstream.URL}
			if scenario.transportError != nil {
				fetcher.Client = &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
					calls++
					if calls == 1 {
						return &http.Response{
							StatusCode: http.StatusOK, Header: make(http.Header),
							Body: io.NopCloser(strings.NewReader(scenario.successBody)), Request: request,
						}, nil
					}
					return nil, scenario.transportError
				})}
			}

			first, err := fetcher.Refresh(t.Context(), account.Id)
			require.NoError(t, err)
			require.Empty(t, first.ErrorClass)
			require.True(t, accountUsageSnapshotHasData(first))
			priorSnapshotBytes, err := common.Marshal(first)
			require.NoError(t, err)
			priorSnapshot := string(priorSnapshotBytes)
			priorFetchedAt := first.FetchedAt

			refreshed, err := fetcher.Refresh(t.Context(), account.Id)
			require.NoError(t, err)
			assert.Equal(t, scenario.wantClass, refreshed.ErrorClass)
			assert.Equal(t, scenario.wantMessage, refreshed.Message)
			assert.Equal(t, priorFetchedAt, refreshed.FetchedAt, "transient refresh keeps the last successful sample time")
			assert.True(t, accountUsageSnapshotHasData(refreshed))
			assert.NotContains(t, refreshed.Message, "synthetic-private-upstream")
			assert.NotContains(t, refreshed.Message, "synthetic transport private detail")
			assert.NotContains(t, refreshed.Message, `{"type":"error"`)
			assert.LessOrEqual(t, len(refreshed.Message), 160)

			stored, err := model.GetAccount(t.Context(), account.Id)
			require.NoError(t, err)
			assert.Equal(t, priorFetchedAt, stored.UsageFetchedAt, "persistent successful-data timestamp must remain intact")
			var persisted AccountUsageSnapshot
			require.NoError(t, common.UnmarshalJsonStr(stored.UsageSnapshot, &persisted))
			assert.Equal(t, scenario.wantClass, persisted.ErrorClass)
			assert.Equal(t, priorFetchedAt, persisted.FetchedAt)
			assert.True(t, accountUsageSnapshotHasData(&persisted))
			for _, raw := range []string{priorSnapshot, stored.UsageSnapshot} {
				if scenario.platform == "anthropic" {
					assert.Contains(t, raw, `"five_hour"`)
					assert.Contains(t, raw, `"seven_day"`)
				} else {
					assert.Contains(t, raw, `"rate_limit"`)
				}
			}

			view, err := AccountManagementView(stored)
			require.NoError(t, err)
			require.NotNil(t, view.UsageSnapshot)
			assert.Equal(t, scenario.wantClass, view.UsageSnapshot.ErrorClass)
			assert.Equal(t, scenario.wantMessage, view.UsageSnapshot.Message)
			assert.True(t, accountUsageSnapshotHasData(view.UsageSnapshot), "account usage UI projection keeps the last-good quota visible")
		})
	}
}

func TestAccountUsageErrorBodiesAreSummarized(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"rate-limit envelope", http.StatusTooManyRequests, `{"type":"error","error":{"type":"rate_limit_error","message":"private provider error"}}`, "Account usage is rate limited"},
		{"server-error envelope", http.StatusBadGateway, `{"type":"error","error":{"type":"api_error","message":"private provider error"}}`, "Upstream usage service is temporarily unavailable"},
		{"unknown error envelope", http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"private provider error"}}`, "Upstream usage request failed (HTTP 400)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			message := accountUsageErrorSummary(test.status, []byte(test.body))
			assert.Equal(t, test.want, message)
			assert.NotContains(t, message, test.body)
			assert.NotContains(t, message, "private provider error")
		})
	}
}

func TestAccountUsageTransientRefreshRetainsLastGoodSnapshotAndSafeErrors(t *testing.T) {
	accountStoreFixture(t)
	for _, tc := range []struct {
		name, platform, successBody string
		status                      int
		errorBody                   string
		transportErr                error
		wantClass, wantMessage      string
	}{
		{
			name: "Claude 429", platform: "anthropic", status: http.StatusTooManyRequests,
			successBody: `{"five_hour":{"utilization":12.5,"resets_at":"2030-01-02T03:04:05Z"},"seven_day":{"utilization":42},"seven_day_opus":{"utilization":33},"quota_buckets":[{"id":"credits","kind":"credits","label":"Credits","unit":"credits","state":"known","remaining":17}]}`,
			errorBody:   `{"type":"error","error":{"type":"rate_limit_error","message":"secret synthetic-private-upstream detail"}}`,
			wantClass:   "rate_limit", wantMessage: "Account usage is rate limited",
		},
		{
			name: "Codex 5xx", platform: "openai", status: http.StatusServiceUnavailable,
			successBody: `{"rate_limit":{"primary_window":{"used_percent":8,"limit_window_seconds":18000,"reset_at":1900000000},"secondary_window":{"used_percent":31,"limit_window_seconds":604800,"reset_at":1900000001}},"quota_buckets":[{"id":"core","kind":"core_hours","label":"Core hours","unit":"core_hours","state":"partial","remaining":3}]}`,
			errorBody:   `{"type":"error","error":{"type":"api_error","message":"` + strings.Repeat("private provider detail ", 25) + `"}}`,
			wantClass:   "upstream", wantMessage: "Upstream usage service is temporarily unavailable",
		},
		{
			name: "timeout", platform: "anthropic",
			successBody:  `{"five_hour":{"utilization":19},"seven_day":{"utilization":39}}`,
			transportErr: context.DeadlineExceeded, wantClass: "timeout", wantMessage: "Account usage request timed out",
		},
		{
			name: "network", platform: "openai",
			successBody:  `{"rate_limit":{"primary_window":{"used_percent":9,"limit_window_seconds":18000}}}`,
			transportErr: errors.New("synthetic private transport detail"), wantClass: "network", wantMessage: "Failed to fetch account usage",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account, err := model.CreateAccount(t.Context(), model.AccountInput{
				Name: common.GetPointer("usage recovery"), Platform: common.GetPointer(tc.platform), Type: common.GetPointer("oauth"),
				Credentials: map[string]common.RawMessage{
					"access_token":       common.RawMessage(`"synthetic-usage-recovery-token"`),
					"chatgpt_account_id": common.RawMessage(`"synthetic-usage-recovery-account"`),
				},
			})
			require.NoError(t, err)
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				if calls == 1 {
					w.WriteHeader(http.StatusOK)
					_, _ = io.WriteString(w, tc.successBody)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.errorBody)
			}))
			t.Cleanup(upstream.Close)
			fetcher := AccountUsageFetcher{Client: upstream.Client(), ClaudeBaseURL: upstream.URL, CodexBaseURL: upstream.URL}
			if tc.transportErr != nil {
				calls = 0
				fetcher.Client = &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
					calls++
					if calls == 1 {
						return &http.Response{
							StatusCode: http.StatusOK, Header: make(http.Header),
							Body: io.NopCloser(strings.NewReader(tc.successBody)), Request: request,
						}, nil
					}
					return nil, tc.transportErr
				})}
			}

			first, err := fetcher.Refresh(t.Context(), account.Id)
			require.NoError(t, err)
			require.Empty(t, first.ErrorClass)
			require.True(t, accountUsageSnapshotHasData(first))
			firstEncoded, err := common.Marshal(first)
			require.NoError(t, err)
			firstFetchedAt := first.FetchedAt

			refreshed, err := fetcher.Refresh(t.Context(), account.Id)
			require.NoError(t, err)
			assert.Equal(t, tc.wantClass, refreshed.ErrorClass)
			assert.Equal(t, tc.wantMessage, refreshed.Message)
			assert.Equal(t, firstFetchedAt, refreshed.FetchedAt, "failed refresh retains the last successful timestamp")
			assert.True(t, accountUsageSnapshotHasData(refreshed))
			assert.NotContains(t, refreshed.Message, "synthetic-private-upstream")
			assert.NotContains(t, refreshed.Message, "synthetic private transport detail")
			assert.NotContains(t, refreshed.Message, `{"type":"error"`)
			assert.LessOrEqual(t, len(refreshed.Message), 160)

			stored, err := model.GetAccount(t.Context(), account.Id)
			require.NoError(t, err)
			assert.Equal(t, firstFetchedAt, stored.UsageFetchedAt)
			var persisted AccountUsageSnapshot
			require.NoError(t, common.UnmarshalJsonStr(stored.UsageSnapshot, &persisted))
			assert.Equal(t, tc.wantClass, persisted.ErrorClass)
			assert.Equal(t, firstFetchedAt, persisted.FetchedAt)
			assert.True(t, accountUsageSnapshotHasData(&persisted))
			assert.NotEqual(t, string(firstEncoded), stored.UsageSnapshot, "the transient error is recorded alongside prior quota")

			view, err := AccountManagementView(stored)
			require.NoError(t, err)
			require.NotNil(t, view.UsageSnapshot)
			assert.Equal(t, tc.wantClass, view.UsageSnapshot.ErrorClass)
			assert.Equal(t, tc.wantMessage, view.UsageSnapshot.Message)
			assert.True(t, accountUsageSnapshotHasData(view.UsageSnapshot), "the table view keeps last-good windows while displaying the refresh error")
		})
	}
}

func TestAccountUsageErrorBodyProjectionIsBoundedAndSafe(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   string
	}{
		{http.StatusTooManyRequests, `{"type":"error","error":{"type":"rate_limit_error","message":"private provider detail"}}`, "Account usage is rate limited"},
		{http.StatusServiceUnavailable, `{"type":"error","error":{"type":"api_error","message":"private provider detail"}}`, "Upstream usage service is temporarily unavailable"},
		{http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"private schema detail"}}`, "Upstream usage request failed (HTTP 400)"},
	} {
		message := accountUsageErrorSummary(tc.status, []byte(tc.body))
		assert.Equal(t, tc.want, message)
		assert.NotContains(t, message, tc.body)
		assert.NotContains(t, message, "private provider detail")
	}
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
