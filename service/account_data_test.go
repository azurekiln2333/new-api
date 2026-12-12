package service

import (
	"context"
	"fmt"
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

func TestAccountQuotaBucketsPreserveExplicitZeroAndUnknownStates(t *testing.T) {
	zero, credits, used, remaining, resetAt := 0.0, 12.5, 3.5, 9.0, int64(1900000000)
	snapshot := AccountUsageSnapshot{
		FetchedAt: 100,
		QuotaBuckets: []AccountQuotaBucket{
			{ID: "cnb.credits", Kind: "credits", Label: "CNB credits", Unit: "credits", State: "known", Total: &credits, Used: &zero, Remaining: &credits, Frozen: &zero, Utilization: &zero, ResetAt: &resetAt},
			{ID: "cnb.dev-core-hours", Kind: "core_hours", Label: "Development core hours", Unit: "core_hours", State: "partial", Used: &used, Remaining: &remaining},
			{ID: "cnb.ci-core-hours", Kind: "core_hours", Label: "CI core hours", Unit: "core_hours", State: "unknown"},
			{ID: "codebuddy.enterprise-credits", Kind: "credits", Label: "Enterprise credit balance", Unit: "credits", State: "unlimited"},
		},
	}
	encoded, err := common.Marshal(snapshot)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), "\"used\":0")
	assert.Contains(t, string(encoded), "\"frozen\":0")
	assert.Contains(t, string(encoded), "\"reset_at\":1900000000")
	assert.Contains(t, string(encoded), "\"state\":\"partial\"")
	assert.Contains(t, string(encoded), "\"state\":\"unknown\"")
	assert.Contains(t, string(encoded), "\"state\":\"unlimited\"")
	var decoded AccountUsageSnapshot
	require.NoError(t, common.Unmarshal(encoded, &decoded))
	require.Len(t, decoded.QuotaBuckets, 4)
	assert.Equal(t, 0.0, *decoded.QuotaBuckets[0].Used, "known zero differs from omitted usage")
	assert.Equal(t, 0.0, *decoded.QuotaBuckets[0].Frozen)
	assert.Nil(t, decoded.QuotaBuckets[2].Total)
	assert.Nil(t, decoded.QuotaBuckets[3].Remaining)
	assert.Equal(t, resetAt, *decoded.QuotaBuckets[0].ResetAt)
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
