package model

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type accountQuotaMigrationLegacy struct {
	Id             int    `gorm:"primaryKey"`
	Name           string `gorm:"type:varchar(100);not null"`
	Platform       string `gorm:"type:varchar(50);not null"`
	Type           string `gorm:"type:varchar(20);not null"`
	Credentials    string `gorm:"type:text"`
	Extra          string `gorm:"type:text"`
	Status         string `gorm:"type:varchar(20)"`
	Schedulable    bool
	UsageSnapshot  string `gorm:"type:text"`
	UsageFetchedAt int64
}

func (accountQuotaMigrationLegacy) TableName() string { return "accounts" }

type accountStoreLegacySchema struct {
	Id          int    `gorm:"primaryKey"`
	Name        string `gorm:"type:varchar(100);not null;index"`
	Platform    string `gorm:"type:varchar(50);not null;index"`
	Type        string `gorm:"type:varchar(20);not null;index"`
	Credentials string `gorm:"type:text"`
}

func (accountStoreLegacySchema) TableName() string { return "accounts" }

func assertChannelCheckinRowsGone(t *testing.T, channelIDs ...int) {
	t.Helper()
	var count int64
	require.NoError(t, DB.Model(&ChannelCheckinState{}).Where("channel_id IN ?", channelIDs).Count(&count).Error)
	assert.Zero(t, count, "deleting the account removes every binding bound to it")
}
func TestAccountStoreDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
			if dialect == "sqlite" {
				dsn = "local"
				previousPath := common.SQLitePath
				common.SQLitePath = filepath.Join(t.TempDir(), "accounts.db") + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)"
				t.Cleanup(func() { common.SQLitePath = previousPath })
			}
			if dsn == "" {
				t.Skip("external account database DSN is not configured")
			}
			t.Setenv("ACCOUNT_TEST_DSN", dsn)
			t.Setenv("CRYPTO_SECRET", "synthetic-account-store-encryption-key")
			db, dbType, err := chooseDB("ACCOUNT_TEST_DSN", false)
			require.NoError(t, err)
			connection, err := db.DB()
			require.NoError(t, err)
			connection.SetMaxOpenConns(1)
			previousDB, previousType := DB, common.MainDatabaseType()
			DB = db
			common.SetMainDatabaseType(dbType)
			require.NoError(t, db.Migrator().DropTable(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}, &ChannelCheckinState{}))
			t.Cleanup(func() {
				assert.NoError(t, db.Migrator().DropTable(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}, &ChannelCheckinState{}))
				DB = previousDB
				common.SetMainDatabaseType(previousType)
				assert.NoError(t, connection.Close())
			})
			var version string
			query := "SELECT version()"
			if dialect == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Logf("account store engine=%s version=%s", dialect, version)
			freshRecorder := &migrationSQLRecorder{}
			freshDB := db.Session(&gorm.Session{Logger: freshRecorder})
			require.NoError(t, freshDB.AutoMigrate(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			require.True(t, freshDB.Migrator().HasColumn(&Account{}, "quota_paused"))
			require.True(t, freshDB.Migrator().HasColumn(&Account{}, "quota_policy_revision"))
			require.True(t, freshDB.Migrator().HasIndex(&Account{}, "idx_accounts_quota_paused"))
			freshRecorder.reset()
			require.NoError(t, freshDB.AutoMigrate(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			assert.Empty(t, freshRecorder.schemaMutations(), "fresh quota-state migration is idempotent")
			require.NoError(t, freshDB.Migrator().DropTable(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			require.NoError(t, db.AutoMigrate(&accountQuotaMigrationLegacy{}))
			legacyFetchedAt := time.Now().Unix() - 60
			// A legacy account row keeps the pre-quota schema so the migration
			// path from released versions stays covered.
			legacy := accountQuotaMigrationLegacy{
				Id: 1, Name: "legacy quota migration", Platform: "anthropic", Type: "oauth",
				Credentials: "synthetic-legacy-account-envelope",
				Extra:       `{"quota_protection":{"bucket_id":"five-hour","unit":"percent","pause_below":20,"resume_above":30}}`,
				Status:      "active", Schedulable: true,
				UsageSnapshot:  `{"five_hour":{"utilization":90},"fetched_at":` + strconv.FormatInt(legacyFetchedAt, 10) + `}`,
				UsageFetchedAt: legacyFetchedAt,
			}
			require.NoError(t, db.Create(&legacy).Error)
			require.False(t, db.Migrator().HasColumn(&accountQuotaMigrationLegacy{}, "quota_paused"))
			recorder := &migrationSQLRecorder{}
			db = db.Session(&gorm.Session{Logger: recorder})
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			require.True(t, db.Migrator().HasColumn(&Account{}, "quota_paused"))
			require.True(t, db.Migrator().HasColumn(&Account{}, "quota_policy_revision"))
			assert.True(t, db.Migrator().HasIndex(&Account{}, "idx_accounts_quota_paused"))
			var migrated Account
			require.NoError(t, DB.First(&migrated, legacy.Id).Error)
			assert.False(t, migrated.QuotaPaused, "released rows acquire the zero quota-pause default")
			assert.Zero(t, migrated.QuotaPolicyRevision)
			assert.Equal(t, legacy.UsageSnapshot, migrated.UsageSnapshot)
			assert.Equal(t, legacy.UsageFetchedAt, migrated.UsageFetchedAt)
			assert.Equal(t, legacy.Extra, migrated.Extra)
			quotaSample := func(account *Account, utilization float64, fetchedAt int64) AccountQuotaSample {
				return AccountQuotaSample{
					FetchedAt: fetchedAt, PolicyFingerprint: AccountQuotaPolicyFingerprint(account),
					Buckets: []AccountQuotaBucket{{ID: "five-hour", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: &utilization}},
				}
			}
			pauseAt := time.Now().Unix()
			require.NoError(t, StoreAccountUsage(t.Context(), &migrated, `{"fetched_at":`+strconv.FormatInt(pauseAt, 10)+`}`, pauseAt, quotaSample(&migrated, 90, pauseAt)))
			require.NoError(t, DB.First(&migrated, legacy.Id).Error)
			assert.True(t, migrated.QuotaPaused, "fresh low usage transitions a migrated account into quota pause")
			resumeAt := time.Now().Unix()
			require.NoError(t, StoreAccountUsage(t.Context(), &migrated, `{"fetched_at":`+strconv.FormatInt(resumeAt, 10)+`}`, resumeAt, quotaSample(&migrated, 60, resumeAt)))
			require.NoError(t, DB.First(&migrated, legacy.Id).Error)
			assert.False(t, migrated.QuotaPaused, "a fresh recovered balance clears only the quota pause")
			assert.EqualValues(t, resumeAt, migrated.UsageFetchedAt)
			// Hard delete: a soft-deleted row keeps id 1 occupied while PostgreSQL's
			// sequence still returns 1 for the next insert, so the account created
			// below would collide on the primary key.
			require.NoError(t, DB.Unscoped().Delete(&migrated).Error)
			recorder.reset()
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			assert.Empty(t, recorder.schemaMutations(), "repeat migration of an upgraded account schema performs no DDL")
			require.NoError(t, db.Migrator().DropTable(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			require.NoError(t, db.AutoMigrate(&accountStoreLegacySchema{}))
			legacyStore := accountStoreLegacySchema{Id: 900001, Name: "legacy account", Platform: "legacy", Type: "oauth", Credentials: "legacy-sealed-envelope"}
			require.NoError(t, db.Create(&legacyStore).Error)
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			var upgraded Account
			require.NoError(t, DB.First(&upgraded, legacyStore.Id).Error)
			assert.Equal(t, legacyStore.Name, upgraded.Name)
			assert.Equal(t, legacyStore.Platform, upgraded.Platform)
			assert.Equal(t, legacyStore.Type, upgraded.Type)
			assert.Equal(t, legacyStore.Credentials, upgraded.Credentials)
			assert.False(t, upgraded.Pinned)
			assert.False(t, upgraded.Hidden)
			assert.Empty(t, upgraded.GroupName)
			tags, err := AccountMetadataTags(upgraded.Tags)
			require.NoError(t, err)
			assert.Empty(t, tags, "legacy tag projection defaults to an empty list")
			recorder.reset()
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			assert.Empty(t, recorder.schemaMutations(), "second upgrade migration performs no DDL")

			credentials := map[string]common.RawMessage{
				"access_token": common.RawMessage(`"synthetic-model-access"`),
				"custom":       common.RawMessage(`{"large":9007199254740993,"enabled":false}`),
			}
			created, err := CreateAccount(t.Context(), AccountInput{
				Name: common.GetPointer("Claude 合成"), Platform: common.GetPointer("anthropic"),
				Type: common.GetPointer("oauth"), Credentials: credentials,
			})
			require.NoError(t, err)
			assert.Positive(t, created.Id)
			assert.Equal(t, 3, created.Concurrency)
			assert.Equal(t, 50, created.Priority)
			assert.Equal(t, 1.0, created.RateMultiplier)
			assert.True(t, created.Schedulable)
			assert.True(t, created.AutoPauseOnExpired)
			assert.True(t, strings.HasPrefix(created.Credentials, "v2:"))
			opened, err := created.OpenCredentials()
			require.NoError(t, err)
			assert.JSONEq(t, string(credentials["custom"]), string(opened["custom"]))
			assert.NotContains(t, created.Credentials, "synthetic-model-access")
			proxyKey := "synthetic-orphan-key"
			proxyJSON := []byte(`{"proxy_key":"synthetic-orphan-key","name":"unreferenced"}`)
			escrow, escrowCreated, err := StoreAccountProxyEscrow(t.Context(), proxyKey, proxyJSON)
			require.NoError(t, err)
			assert.True(t, escrowCreated)
			assert.True(t, strings.HasPrefix(escrow.Payload, "v2:"))
			proxyPayload, err := escrow.OpenPayload()
			require.NoError(t, err)
			assert.JSONEq(t, `{"proxy_key":"synthetic-orphan-key","name":"unreferenced"}`, string(proxyPayload))
			clear(proxyPayload)
			moved := *escrow
			moved.Id++
			_, err = moved.OpenPayload()
			assert.ErrorIs(t, err, common.ErrSecretBoxInvalid)
			reused, escrowCreated, err := StoreAccountProxyEscrow(t.Context(), proxyKey, []byte(`{"proxy_key":"synthetic-orphan-key","name":"updated"}`))
			require.NoError(t, err)
			assert.False(t, escrowCreated)
			assert.Equal(t, escrow.Id, reused.Id)
			proxyPayload, err = reused.OpenPayload()
			require.NoError(t, err)
			assert.JSONEq(t, `{"proxy_key":"synthetic-orphan-key","name":"updated"}`, string(proxyPayload))
			clear(proxyPayload)
			escrows, err := ListAccountProxyEscrows(t.Context(), 0, 100)
			require.NoError(t, err)
			require.Len(t, escrows, 1)
			escrows, err = ListAccountProxyEscrows(t.Context(), reused.Id, 100)
			require.NoError(t, err)
			assert.Empty(t, escrows)
			escrowBefore := *reused
			t.Run("proxy escrow has one durable owner across concurrent imports", func(t *testing.T) {
				connection.SetMaxOpenConns(2)
				defer connection.SetMaxOpenConns(1)
				start := make(chan struct{})
				type storedResult struct {
					escrow  *AccountProxyEscrow
					created bool
					err     error
				}
				results := make(chan storedResult, 2)
				var workers sync.WaitGroup
				for range 2 {
					workers.Go(func() {
						<-start
						row, created, err := StoreAccountProxyEscrow(t.Context(), "synthetic-concurrent-proxy", []byte(`{"proxy_key":"synthetic-concurrent-proxy"}`))
						results <- storedResult{row, created, err}
					})
				}
				close(start)
				workers.Wait()
				close(results)
				created, id := 0, 0
				for result := range results {
					require.NoError(t, result.err)
					require.NotNil(t, result.escrow)
					if result.created {
						created++
					}
					if id == 0 {
						id = result.escrow.Id
					}
					assert.Equal(t, id, result.escrow.Id)
				}
				assert.Equal(t, 1, created)
				rows, err := ListAccountProxyEscrows(t.Context(), reused.Id, 100)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				assert.Equal(t, id, rows[0].Id)
			})

			zero, err := CreateAccount(t.Context(), AccountInput{
				Name: common.GetPointer("Codex zero"), Platform: common.GetPointer("openai"), Type: common.GetPointer("oauth"), Credentials: credentials,
				Concurrency: common.GetPointer(0), Priority: common.GetPointer(0), RateMultiplier: common.GetPointer(0.0),
				Schedulable: common.GetPointer(false), AutoPauseOnExpired: common.GetPointer(false),
			})
			require.NoError(t, err)
			assert.Zero(t, zero.Concurrency)
			assert.Zero(t, zero.Priority)
			assert.Zero(t, zero.RateMultiplier)
			assert.False(t, zero.Schedulable)
			assert.False(t, zero.AutoPauseOnExpired)
			for _, filter := range []AccountFilter{
				{Keyword: "合成"}, {Platform: "anthropic"}, {Type: "oauth", Platform: "anthropic"}, {Status: "active", Keyword: "Claude"},
			} {
				rows, total, err := ListAccounts(t.Context(), filter, 0, 1)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				assert.EqualValues(t, 1, total)
				assert.Equal(t, created.Id, rows[0].Id)
			}
			changed, err := UpdateAccount(t.Context(), created.Id, AccountInput{Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`""`)}})
			require.NoError(t, err)
			opened, err = changed.OpenCredentials()
			require.NoError(t, err)
			assert.Equal(t, `"synthetic-model-access"`, string(opened["access_token"]))
			changed, err = UpdateAccount(t.Context(), created.Id, AccountInput{ClearCredentials: []string{"access_token"}})
			require.NoError(t, err)
			opened, err = changed.OpenCredentials()
			require.NoError(t, err)
			assert.NotContains(t, opened, "access_token")
			assert.Contains(t, opened, "custom")
			t.Run("credential CAS preserves intervening changes and rejects stale envelopes", func(t *testing.T) {
				expected, err := GetAccount(t.Context(), zero.Id)
				require.NoError(t, err)
				_, err = UpdateAccount(t.Context(), zero.Id, AccountInput{Notes: common.GetPointer("keep concurrent notes"), Priority: common.GetPointer(7)})
				require.NoError(t, err)
				replacement := map[string]common.RawMessage{
					"access_token":  common.RawMessage(`"synthetic-CAS-access"`),
					"refresh_token": common.RawMessage(`"synthetic-CAS-refresh"`),
					"custom":        common.RawMessage(`{"large":9007199254740993,"enabled":false}`),
				}
				updated, err := CompareAndSwapAccountCredentials(t.Context(), expected, replacement)
				require.NoError(t, err)
				assert.NotEqual(t, expected.Credentials, updated.Credentials)
				assert.Equal(t, "keep concurrent notes", updated.Notes)
				assert.Equal(t, 7, updated.Priority)
				opened, err := updated.OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, replacement, opened)
				assert.Empty(t, updated.UsageSnapshot)
				assert.Zero(t, updated.UsageFetchedAt)
				_, err = CompareAndSwapAccountCredentials(t.Context(), expected, credentials)
				assert.ErrorIs(t, err, ErrAccountConflict)
				stored, err := GetAccount(t.Context(), zero.Id)
				require.NoError(t, err)
				assert.Equal(t, *updated, *stored)
				assert.NotContains(t, stored.Credentials, "synthetic-CAS-access")

				_, err = UpdateAccount(t.Context(), zero.Id, AccountInput{Platform: common.GetPointer("anthropic")})
				require.NoError(t, err)
				_, err = CompareAndSwapAccountCredentials(t.Context(), updated, credentials)
				assert.ErrorIs(t, err, ErrAccountConflict, "a refresh for the previous provider must not replace the current account")
			})
			t.Run("refresh intent has a bounded budget beyond a complete public credential", func(t *testing.T) {
				values := map[string]common.RawMessage{
					"access_token":  common.RawMessage(`"synthetic-budget-old-access"`),
					"refresh_token": common.RawMessage(`"synthetic-budget-old-refresh"`),
					"retained":      common.RawMessage(`{"large":9007199254740993,"enabled":false}`),
					"padding":       common.RawMessage(`""`),
				}
				raw, err := common.Marshal(values)
				require.NoError(t, err)
				values["padding"] = common.RawMessage(`"` + strings.Repeat("x", 24000-len(raw)) + `"`)
				raw, err = common.Marshal(values)
				require.NoError(t, err)
				require.Len(t, raw, 24000, "the public credential limit remains fully usable")
				publicInput := AccountInput{Name: common.GetPointer("full public budget"), Platform: common.GetPointer("openai"), Type: common.GetPointer("oauth"), Credentials: values}
				owner, err := CreateAccount(t.Context(), publicInput)
				require.NoError(t, err)
				_, err = UpdateAccount(t.Context(), owner.Id, AccountInput{Notes: common.GetPointer("keep concurrent intent notes")})
				require.NoError(t, err)
				claimedValues := maps.Clone(values)
				claimedValues["_new_api_refresh"] = common.RawMessage(`{"owner":"synthetic-refresh-owner","token_fingerprint":"` + strings.Repeat("a", 64) + `"}`)
				claimed, err := CompareAndSwapAccountCredentials(t.Context(), owner, claimedValues)
				require.NoError(t, err, "internal refresh intent must not consume the public 24000-byte budget")
				assert.Equal(t, "keep concurrent intent notes", claimed.Notes)
				opened, err := claimed.OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, claimedValues, opened, "retain every user credential and exact raw numeric value")
				assert.NotContains(t, values, "_new_api_refresh", "CAS must not mutate the caller's object")
				assert.NotContains(t, claimed.Credentials, "synthetic-refresh-owner")
				_, err = CompareAndSwapAccountCredentials(t.Context(), owner, claimedValues)
				assert.ErrorIs(t, err, ErrAccountConflict)
				rotation := maps.Clone(values)
				rotation["access_token"] = common.RawMessage(`"synthetic-budget-new-access"`)
				rotation["refresh_token"] = common.RawMessage(`"synthetic-budget-new-refresh"`)
				rotated, err := CompareAndSwapAccountCredentials(t.Context(), claimed, rotation)
				require.NoError(t, err)
				opened, err = rotated.OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, rotation, opened)
				assert.NotContains(t, opened, "_new_api_refresh")

				for _, intent := range []common.RawMessage{
					common.RawMessage(`null`),
					common.RawMessage(`"synthetic-invalid-intent"`),
					common.RawMessage(`{"owner":"","token_fingerprint":"` + strings.Repeat("a", 64) + `"}`),
					common.RawMessage(`{"owner":"` + strings.Repeat("x", 129) + `","token_fingerprint":"` + strings.Repeat("a", 64) + `"}`),
					common.RawMessage(`{"owner":"synthetic-owner","token_fingerprint":"` + strings.Repeat("z", 64) + `"}`),
					common.RawMessage(`{"owner":"synthetic-owner","token_fingerprint":"` + strings.Repeat("a", 63) + `"}`),
					common.RawMessage(`{"owner":"synthetic-owner","token_fingerprint":"` + strings.Repeat("a", 64) + `","extra":true}`),
					common.RawMessage(`{"owner":"synthetic-owner","token_fingerprint":"` + strings.Repeat("a", 64) + `"` + strings.Repeat(" ", 513) + `}`),
				} {
					invalid := maps.Clone(values)
					invalid["_new_api_refresh"] = intent
					_, err := CompareAndSwapAccountCredentials(t.Context(), rotated, invalid)
					assert.ErrorIs(t, err, ErrAccountInvalid)
				}
				overPublic := maps.Clone(values)
				overPublic["padding"] = common.RawMessage(`"` + strings.Repeat("x", len(values["padding"])-1) + `"`)
				// Increase exactly one byte beyond the public credential object.
				overRaw, err := common.Marshal(overPublic)
				require.NoError(t, err)
				require.Len(t, overRaw, 24001)
				_, err = CompareAndSwapAccountCredentials(t.Context(), rotated, overPublic)
				assert.ErrorIs(t, err, ErrAccountInvalid)
				overPublic["_new_api_refresh"] = claimedValues["_new_api_refresh"]
				_, err = CompareAndSwapAccountCredentials(t.Context(), rotated, overPublic)
				assert.ErrorIs(t, err, ErrAccountInvalid, "internal allowance cannot enlarge user fields")
				publicInput.Credentials = claimedValues
				_, err = CreateAccount(t.Context(), publicInput)
				assert.ErrorIs(t, err, ErrAccountInvalid, "public create must not gain the internal allowance")
				_, err = UpdateAccount(t.Context(), rotated.Id, AccountInput{Credentials: claimedValues})
				assert.ErrorIs(t, err, ErrAccountInvalid, "public update must not gain the internal allowance")
				stored, err := GetAccount(t.Context(), rotated.Id)
				require.NoError(t, err)
				assert.Equal(t, rotated.Credentials, stored.Credentials, "every rejected budget/intent attempt preserves the committed row")
			})
			t.Run("usage cache rejects an older response for unchanged credentials", func(t *testing.T) {
				older, err := GetAccount(t.Context(), zero.Id)
				require.NoError(t, err)
				newer, err := GetAccount(t.Context(), zero.Id)
				require.NoError(t, err)
				const freshSnapshot = `{"five_hour":{"utilization":12},"fetched_at":200}`
				require.NoError(t, StoreAccountUsage(t.Context(), newer, freshSnapshot, 200))
				err = StoreAccountUsage(t.Context(), older, `{"five_hour":{"utilization":91},"fetched_at":100}`, 100)
				assert.ErrorIs(t, err, ErrAccountConflict)
				// A same-second response is stale too: timestamps alone do not
				// identify the cache state against which the request was made.
				err = StoreAccountUsage(t.Context(), older, `{"five_hour":{"utilization":92},"fetched_at":200}`, 200)
				assert.ErrorIs(t, err, ErrAccountConflict)
				stored, err := GetAccount(t.Context(), zero.Id)
				require.NoError(t, err)
				assert.Equal(t, freshSnapshot, stored.UsageSnapshot)
				assert.EqualValues(t, 200, stored.UsageFetchedAt)
				current := *stored
				require.NoError(t, StoreAccountUsage(t.Context(), &current, freshSnapshot, 200), "identical writes remain valid on MySQL")
				_, err = CompareAndSwapAccountCredentials(t.Context(), stored, credentials)
				require.NoError(t, err)
				assert.ErrorIs(t, StoreAccountUsage(t.Context(), stored, freshSnapshot, 200), ErrAccountConflict)
			})
			t.Run("credential CAS has one winner for a shared envelope", func(t *testing.T) {
				expected, err := GetAccount(t.Context(), zero.Id)
				require.NoError(t, err)
				start := make(chan struct{})
				results := make(chan error, 2)
				var workers sync.WaitGroup
				for _, value := range []common.RawMessage{common.RawMessage(`"synthetic-winner-one"`), common.RawMessage(`"synthetic-winner-two"`)} {
					workers.Go(func() {
						<-start
						_, err := CompareAndSwapAccountCredentials(t.Context(), expected, map[string]common.RawMessage{"access_token": value})
						results <- err
					})
				}
				close(start)
				workers.Wait()
				close(results)
				wins, conflicts := 0, 0
				for err := range results {
					if err == nil {
						wins++
						continue
					}
					require.ErrorIs(t, err, ErrAccountConflict)
					conflicts++
				}
				assert.Equal(t, 1, wins)
				assert.Equal(t, 1, conflicts)
			})
			t.Run("sparse metadata preserves scheduler and source isolation", func(t *testing.T) {
				owner, err := CreateAccount(t.Context(), AccountInput{
					Name: common.GetPointer("metadata owner"), Platform: common.GetPointer("openai"), Type: common.GetPointer("oauth"),
					Priority: common.GetPointer(0), Credentials: credentials,
				})
				require.NoError(t, err)
				// The Team 4 field is used only when that additive schema is in
				// the integrated tree. Never define a second scheduling column.
				hasWeight := DB.Migrator().HasColumn(&Account{}, "weight")
				state := map[string]any{"status": "disabled", "proxy_id": 27, "concurrency": 9, "usage_snapshot": `{"rate_limit":{"primary_window":{"used_percent":25}}}`, "rate_limit_reset_at": int64(99), "extra": `{"bound_channel_ids":[17],"keep":false}`}
				if hasWeight {
					state["weight"] = uint(7)
				}
				require.NoError(t, DB.Model(owner).Updates(state).Error)
				before, err := GetAccount(t.Context(), owner.Id)
				require.NoError(t, err)
				local := AccountMetadataIdentity{Kind: "local", AccountID: owner.Id}
				sources := []CPASource{{Name: "same", BaseURL: "https://one.invalid", Revision: "one"}, {Name: "same", BaseURL: "https://two.invalid", Revision: "two"}}
				require.NoError(t, DB.Create(&sources).Error)
				first := AccountMetadataIdentity{Kind: "cpa", SourceID: sources[0].Id, AuthIndex: "same.json"}
				second := AccountMetadataIdentity{Kind: "cpa", SourceID: sources[1].Id, AuthIndex: "same.json"}
				available := map[AccountMetadataIdentity]string{first: "one", second: "two"}
				count, err := PatchAccountMetadata(t.Context(), AccountMetadataPatch{Items: []AccountMetadataIdentity{local, first}, Pinned: common.RawMessage(`true`), GroupName: common.RawMessage(`" Production "`), Tags: common.RawMessage(`[" one ","Two"]`)}, available)
				require.NoError(t, err)
				assert.Equal(t, 2, count)
				for _, metadataFirst := range []bool{true, false} {
					for _, concurrent := range []bool{false, true} {
						t.Run(fmt.Sprintf("metadata-first=%t/concurrent=%t", metadataFirst, concurrent), func(t *testing.T) {
							metadataWrite := func() error {
								_, err := PatchAccountMetadata(t.Context(), AccountMetadataPatch{Items: []AccountMetadataIdentity{local, first}, Hidden: common.RawMessage(`false`), GroupName: common.RawMessage(`"Team A"`)}, available)
								return err
							}
							schedulerWrite := func() error {
								updates := map[string]any{"priority": 0, "notes": "scheduler edit"}
								if hasWeight {
									updates["weight"] = uint(7)
								}
								return DB.Model(&Account{}).Where("id = ?", owner.Id).Updates(updates).Error
							}
							if concurrent {
								connection.SetMaxOpenConns(2)
								defer connection.SetMaxOpenConns(1)
								start, results := make(chan struct{}), make(chan error, 2)
								var workers sync.WaitGroup
								for _, write := range []func() error{metadataWrite, schedulerWrite} {
									workers.Go(func() { <-start; results <- write() })
								}
								close(start)
								workers.Wait()
								close(results)
								for result := range results {
									require.NoError(t, result)
								}
							} else if metadataFirst {
								require.NoError(t, metadataWrite())
								require.NoError(t, schedulerWrite())
							} else {
								require.NoError(t, schedulerWrite())
								require.NoError(t, metadataWrite())
							}
							stored, err := GetAccount(t.Context(), owner.Id)
							require.NoError(t, err)
							assert.Zero(t, stored.Priority)
							assert.Equal(t, before.Credentials, stored.Credentials)
							assert.Equal(t, before.ProxyId, stored.ProxyId)
							assert.Equal(t, before.Extra, stored.Extra)
							assert.Equal(t, before.Status, stored.Status)
							assert.Equal(t, before.Concurrency, stored.Concurrency)
							assert.Equal(t, before.UsageSnapshot, stored.UsageSnapshot)
							assert.Equal(t, before.RateLimitResetAt, stored.RateLimitResetAt)
							assert.Equal(t, "scheduler edit", stored.Notes)
							assert.Equal(t, "Team A", stored.GroupName)
							assert.JSONEq(t, `["one","Two"]`, stored.Tags, "group-only edits retain tags")
							if hasWeight {
								var weight uint
								require.NoError(t, DB.Model(&Account{}).Select("weight").Where("id = ?", owner.Id).Scan(&weight).Error)
								assert.Equal(t, uint(7), weight)
							}
						})
					}
				}
				metadata, err := ListCPAAccountMetadata(t.Context(), nil)
				require.NoError(t, err)
				assert.Equal(t, "Team A", metadata[first].GroupName)
				assert.NotContains(t, metadata, second)
				_, err = PatchAccountMetadata(t.Context(), AccountMetadataPatch{Items: []AccountMetadataIdentity{local, {Kind: "local", AccountID: owner.Id + 99999}}, GroupName: common.RawMessage(`"must roll back"`)}, available)
				assert.ErrorIs(t, err, ErrAccountMetadataNotFound)
				stored, err := GetAccount(t.Context(), owner.Id)
				require.NoError(t, err)
				assert.Equal(t, "Team A", stored.GroupName)
				for _, raw := range []string{`{"items":[{"kind":"local","account_id":1}],"pinned":null}`, `{"items":[{"kind":"local","account_id":1}],"tags":["a"," a "]}`, `{"items":[{"kind":"local","account_id":1,"source_id":2}],"hidden":false}`, `{"items":[{"kind":"local","account_id":1}],"weight":7}`, `{"items":[{"kind":"local","account_id":1}],"tags":[null]}`} {
					_, err := ParseAccountMetadataPatch([]byte(raw))
					assert.ErrorIs(t, err, ErrAccountInvalid, raw)
				}
				_, err = PatchAccountMetadata(t.Context(), AccountMetadataPatch{Items: []AccountMetadataIdentity{local, first}, Pinned: common.RawMessage(`false`), Hidden: common.RawMessage(`false`), GroupName: common.RawMessage(`""`), Tags: common.RawMessage(`[]`)}, available)
				require.NoError(t, err)
				stored, err = GetAccount(t.Context(), owner.Id)
				require.NoError(t, err)
				assert.False(t, stored.Pinned)
				assert.False(t, stored.Hidden)
				assert.Empty(t, stored.GroupName)
				assert.Equal(t, "[]", stored.Tags)
				for _, authIndex := range []string{"new.json", "NEW.json"} {
					identity := AccountMetadataIdentity{Kind: "cpa", SourceID: sources[0].Id, AuthIndex: authIndex}
					available[identity] = "one"
					start, results := make(chan struct{}), make(chan error, 2)
					connection.SetMaxOpenConns(2)
					var workers sync.WaitGroup
					for _, patch := range []AccountMetadataPatch{{Items: []AccountMetadataIdentity{identity}, Pinned: common.RawMessage(`true`)}, {Items: []AccountMetadataIdentity{identity}, Tags: common.RawMessage(`["keep"]`)}} {
						workers.Go(func() { <-start; _, err := PatchAccountMetadata(t.Context(), patch, available); results <- err })
					}
					close(start)
					workers.Wait()
					close(results)
					connection.SetMaxOpenConns(1)
					for result := range results {
						require.NoError(t, result)
					}
				}
				metadata, err = ListCPAAccountMetadata(t.Context(), nil)
				require.NoError(t, err)
				for _, authIndex := range []string{"new.json", "NEW.json"} {
					value, ok := metadata[AccountMetadataIdentity{Kind: "cpa", SourceID: sources[0].Id, AuthIndex: authIndex}]
					require.True(t, ok)
					assert.True(t, value.Pinned)
					assert.Equal(t, []string{"keep"}, value.Tags)
				}
				require.NoError(t, DB.Transaction(func(tx *gorm.DB) error { return DeleteCPAAccountMetadataForSourceTx(tx, sources[0].Id) }))
				_, err = PatchAccountMetadata(t.Context(), AccountMetadataPatch{Items: []AccountMetadataIdentity{second}, Hidden: common.RawMessage(`true`)}, available)
				require.NoError(t, err)
				metadata, err = ListCPAAccountMetadata(t.Context(), nil)
				require.NoError(t, err)
				assert.NotContains(t, metadata, first)
				assert.True(t, metadata[second].Hidden)
				assert.True(t, slices.Contains(metadata[second].Tags, "") == false)
				_, err = PatchAccountMetadata(t.Context(), AccountMetadataPatch{Items: []AccountMetadataIdentity{second}, Pinned: common.RawMessage(`true`)}, map[AccountMetadataIdentity]string{second: "obsolete"})
				assert.ErrorIs(t, err, ErrAccountConflict)
				assert.False(t, errors.Is(err, ErrAccountStorage))
			})
			changed, err = UpdateAccount(t.Context(), created.Id, AccountInput{ExtraJSON: common.GetPointer(`{"large":9007199254740993,"enabled":false}`)})
			require.NoError(t, err)
			assert.JSONEq(t, `{"large":9007199254740993,"enabled":false}`, changed.Extra)
			_, err = UpdateAccount(t.Context(), created.Id, AccountInput{ExtraJSON: common.GetPointer(`[]`)})
			assert.ErrorIs(t, err, ErrAccountInvalid)
			_, err = UpdateAccount(t.Context(), created.Id, AccountInput{ExtraJSON: common.GetPointer(`{}`), Extra: map[string]common.RawMessage{}})
			assert.ErrorIs(t, err, ErrAccountInvalid)
			before := *changed
			recorder.reset()
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			assert.Empty(t, recorder.schemaMutations(), "migration with existing account data remains idempotent")
			var storedEscrow AccountProxyEscrow
			require.NoError(t, DB.First(&storedEscrow, escrow.Id).Error)
			assert.Equal(t, escrowBefore, storedEscrow)
			stored, err := GetAccount(t.Context(), created.Id)
			require.NoError(t, err)
			assert.Equal(t, before, *stored)
			count, err := DeleteAccounts(t.Context(), []int{created.Id, created.Id})
			require.NoError(t, err)
			assert.EqualValues(t, 1, count)
			_, err = GetAccount(t.Context(), created.Id)
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			var deleted Account
			require.NoError(t, DB.Unscoped().First(&deleted, created.Id).Error)
			assert.True(t, deleted.DeletedAt.Valid)
			assert.Empty(t, deleted.Credentials, "soft deletion erases the stored credential envelope")
			require.NoError(t, db.AutoMigrate(&ChannelCheckinState{}))
			binding := ChannelCheckinState{ChannelID: created.Id + 9000, AccountID: created.Id, BindingID: "binding-delete", SiteURL: "https://site.example.invalid", PendingAction: "checkin", NextRunAt: 1797200000}
			require.NoError(t, DB.Create(&binding).Error)
			second := ChannelCheckinState{ChannelID: created.Id + 9002, AccountID: created.Id, BindingID: "binding-delete-2", SiteURL: "https://site.example.invalid", PendingAction: "check", NextRunAt: 1797200000}
			require.NoError(t, DB.Create(&second).Error)
			other := ChannelCheckinState{ChannelID: created.Id + 9001, AccountID: created.Id + 7, BindingID: "binding-keep", SiteURL: "https://site.example.invalid", PendingAction: "checkin", NextRunAt: 1797200000}
			require.NoError(t, DB.Create(&other).Error)
			_, err = DeleteAccounts(t.Context(), []int{created.Id})
			require.NoError(t, err)
			assertChannelCheckinRowsGone(t, binding.ChannelID, second.ChannelID)
			// A repeated deletion must not disturb other rows either.
			_, err = DeleteAccounts(t.Context(), []int{created.Id})
			require.NoError(t, err)
			assertChannelCheckinRowsGone(t, binding.ChannelID, second.ChannelID)
			var kept ChannelCheckinState
			require.NoError(t, DB.Where("channel_id = ?", other.ChannelID).Take(&kept).Error)
			// CHAR(32) is blank padded on PostgreSQL, so compare the trimmed value.
			assert.Equal(t, other.BindingID, strings.TrimRight(kept.BindingID, " "))
			// Remove this case's rows by primary key so a shared database keeps no residue.
			require.NoError(t, DB.Where("channel_id = ?", other.ChannelID).Delete(&ChannelCheckinState{}).Error)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, _, err = ListAccounts(ctx, AccountFilter{}, 0, 20)
			assert.Error(t, err, "cancelled reads are not successful empty lists")
		})
	}
}

func TestAccountQuotaProtectionPauseAndResumeBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	percent := func(value float64) *float64 { return &value }
	policy := func(account *Account, value string) *Account {
		account.Extra = `{"quota_protection":` + value + `}`
		return account
	}
	for _, tc := range []struct {
		name       string
		extra      string
		paused     bool
		update     func(*Account)
		buckets    []AccountQuotaBucket
		fetchedAge int64
		want       AccountQuotaAction
	}{
		{name: "below threshold pauses", extra: `{"bucket_id":"five-hour","unit":"percent","pause_below":20}`, buckets: []AccountQuotaBucket{{ID: "five-hour", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: percent(81)}}, want: AccountQuotaPause},
		{name: "exactly at threshold does not pause", extra: `{"bucket_id":"five-hour","unit":"percent","pause_below":20}`, buckets: []AccountQuotaBucket{{ID: "five-hour", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: percent(80)}}, want: AccountQuotaNoChange},
		{name: "known zero pauses", extra: `{"bucket_id":"five-hour","unit":"percent","pause_below":20}`, buckets: []AccountQuotaBucket{{ID: "five-hour", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: percent(100)}}, want: AccountQuotaPause},
		{name: "failed sample is not zero", extra: `{"bucket_id":"five-hour","unit":"percent","pause_below":20}`, buckets: []AccountQuotaBucket{{ID: "five-hour", Unit: "percent", State: "failed", Utilization: percent(100)}}, want: AccountQuotaNoChange},
		{name: "unknown sample is not zero", extra: `{"bucket_id":"five-hour","unit":"percent","pause_below":20}`, buckets: []AccountQuotaBucket{{ID: "five-hour", Unit: "percent", State: "unknown"}}, want: AccountQuotaNoChange},
		{name: "missing bucket is not zero", extra: `{"bucket_id":"five-hour","unit":"percent","pause_below":20}`, want: AccountQuotaNoChange},
		{name: "unit mismatch is not zero", extra: `{"bucket_id":"five-hour","unit":"credits","pause_below":20}`, buckets: []AccountQuotaBucket{{ID: "five-hour", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: percent(100)}}, want: AccountQuotaNoChange},
		{name: "stale snapshot is ignored", extra: `{"bucket_id":"five-hour","unit":"percent","pause_below":20}`, buckets: []AccountQuotaBucket{{ID: "five-hour", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: percent(100)}}, fetchedAge: 301, want: AccountQuotaNoChange},
		{name: "5h low and 7d high pauses on any low", extra: `[{"bucket_id":"five-hour","unit":"percent","pause_below":20},{"bucket_id":"seven-day","unit":"percent","pause_below":20}]`, buckets: []AccountQuotaBucket{{ID: "seven-day", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: percent(10)}, {ID: "five-hour", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: percent(90)}}, want: AccountQuotaPause},
		{name: "native points pause below threshold", extra: `{"bucket_id":"credits","unit":"points","pause_below":100}`, buckets: []AccountQuotaBucket{{ID: "credits", Unit: "points", State: "known", Remaining: percent(99)}}, want: AccountQuotaPause},
		{name: "native points within hysteresis neither resumes nor re-pauses", extra: `{"bucket_id":"credits","unit":"points","pause_below":100,"resume_above":150}`, paused: true, buckets: []AccountQuotaBucket{{ID: "credits", Unit: "points", State: "known", Remaining: percent(120)}}, want: AccountQuotaNoChange},
		{name: "paused account recovers once every bucket reaches resume threshold", extra: `[{"bucket_id":"five-hour","unit":"percent","pause_below":20,"resume_above":30},{"bucket_id":"seven-day","unit":"percent","pause_below":20}]`, paused: true, buckets: []AccountQuotaBucket{{ID: "five-hour", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: percent(60)}, {ID: "seven-day", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: percent(70)}}, want: AccountQuotaResume},
		{name: "paused account does not resume while another bucket is unknown", extra: `[{"bucket_id":"five-hour","unit":"percent","pause_below":20},{"bucket_id":"seven-day","unit":"percent","pause_below":20}]`, paused: true, buckets: []AccountQuotaBucket{{ID: "five-hour", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: percent(10)}}, want: AccountQuotaNoChange},
		{name: "crossed reset without previous sample evidence does not resume", extra: `{"bucket_id":"five-hour","unit":"percent","pause_below":20}`, paused: true, buckets: []AccountQuotaBucket{{ID: "five-hour", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: percent(99), ResetAt: now.Unix() - 600, ExpiresAt: now.Unix() + 600}}, fetchedAge: 10},
		{name: "clearing protection resumes only its own marker", extra: ``, paused: true, want: AccountQuotaResume},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := policy(&Account{QuotaPaused: tc.paused}, tc.extra)
			sample := AccountQuotaSample{FetchedAt: now.Unix() - tc.fetchedAge, PolicyFingerprint: AccountQuotaPolicyFingerprint(account), Buckets: tc.buckets}
			if tc.name == "failed sample is not zero" {
				sample.ErrorClass = "network"
			}
			if tc.name == "clearing protection resumes only its own marker" {
				account.Extra = `{}`
				sample = AccountQuotaSample{FetchedAt: now.Unix(), PolicyFingerprint: ""}
			}
			action, err := EvaluateAccountQuotaProtection(account, sample, now)
			require.NoError(t, err)
			assert.Equal(t, tc.want, action)
		})
	}
	t.Run("failed observation never fabricates zero", func(t *testing.T) {
		account := policy(&Account{}, `{"bucket_id":"five-hour","unit":"percent","pause_below":20}`)
		sample := AccountQuotaSample{FetchedAt: now.Unix(), PolicyFingerprint: AccountQuotaPolicyFingerprint(account), ErrorClass: "network"}
		action, err := EvaluateAccountQuotaProtection(account, sample, now)
		require.NoError(t, err)
		assert.Equal(t, AccountQuotaNoChange, action)
	})
	t.Run("policy fingerprint changes with revision and canonical JSON", func(t *testing.T) {
		account := policy(&Account{QuotaPolicyRevision: 3}, `[{"bucket_id":"b","unit":"percent","pause_below":10},{"bucket_id":"a","unit":"percent","pause_below":20}]`)
		first := AccountQuotaPolicyFingerprint(account)
		require.NotEmpty(t, first)
		policy(account, ` [ { "pause_below" : 20 , "unit" : "percent" , "bucket_id" : "a" } , { "bucket_id" : "b" , "unit" : "percent" , "pause_below" : 10 } ] `)
		assert.Equal(t, first, AccountQuotaPolicyFingerprint(account), "whitespace and order are not a policy change")
		account.QuotaPolicyRevision++
		assert.NotEqual(t, first, AccountQuotaPolicyFingerprint(account), "A to B to A is fenced by the revision")
		policy(account, `{}`)
		assert.Empty(t, AccountQuotaPolicyFingerprint(account))
	})
	for _, invalid := range []string{`{"bucket_id":"","unit":"percent","pause_below":1}`, `{"bucket_id":"x","unit":"percent","pause_below":null}`, `{"bucket_id":"x","unit":"percent","pause_below":1,"resume_above":0}`, `{"bucket_id":"x","unit":"percent","pause_below":101}`, `{"bucket_id":"x","unit":"percent","pause_below":1,"resume_above":101}`, `[{"bucket_id":"x","unit":"percent","pause_below":1},{"bucket_id":"x","unit":"percent","pause_below":2}]`, `{"bucket_id":"x","unit":"percent","pause_below":1,"unknown":true}`} {
		_, err := AccountQuotaProtectionsFor(policy(&Account{}, invalid))
		assert.ErrorIs(t, err, ErrAccountQuotaProtection, invalid)
		assert.ErrorIs(t, err, ErrAccountInvalid, "quota policy failures map to invalid account input")
	}
}

func TestAccountQuotaStateCommitsWithUsageAndGuardsConcurrentState(t *testing.T) {
	previousPath := common.SQLitePath
	common.SQLitePath = filepath.Join(t.TempDir(), "accounts-quota.db") + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)"
	previousDB, previousType := DB, common.MainDatabaseType()
	t.Cleanup(func() {
		common.SQLitePath, DB = previousPath, previousDB
		common.SetMainDatabaseType(previousType)
	})
	t.Setenv("ACCOUNT_QUOTA_TEST", "local")

	t.Setenv("CRYPTO_SECRET", "synthetic-account-quota-encryption-key")
	db, dbType, err := chooseDB("ACCOUNT_QUOTA_TEST", false)
	require.NoError(t, err)
	DB = db
	common.SetMainDatabaseType(dbType)
	require.NoError(t, db.AutoMigrate(&Account{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()
	now := time.Now().Unix()
	account, err := CreateAccount(t.Context(), AccountInput{
		Name: common.GetPointer("quota decision"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-quota-access"`)},
		Extra:       map[string]common.RawMessage{"quota_protection": common.RawMessage(`{"bucket_id":"five-hour","unit":"percent","pause_below":20,"resume_above":30}`)},
	})
	require.NoError(t, err)
	sample := func(account *Account, utilization float64, fetchedAt int64) AccountQuotaSample {
		return AccountQuotaSample{FetchedAt: fetchedAt, PolicyFingerprint: AccountQuotaPolicyFingerprint(account), Buckets: []AccountQuotaBucket{{ID: "five-hour", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: &utilization}}}
	}
	require.NoError(t, StoreAccountUsage(t.Context(), account, `{"usage":1}`, now, sample(account, 90, now)))
	stored, err := GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.True(t, stored.QuotaPaused)
	assert.EqualValues(t, now, stored.UsageFetchedAt)
	// A delayed transport snapshot (old account state) cannot overwrite the
	// committed same-second cache.
	staleTransport := *account
	staleTransport.UsageSnapshot = `{"usage":0}`
	assert.ErrorIs(t, StoreAccountUsage(t.Context(), &staleTransport, `{"usage":0}`, now, sample(&staleTransport, 95, now)), ErrAccountConflict)
	stored, err = GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.True(t, stored.QuotaPaused)
	// Exactly 30 percent remaining is still inside the strict resume threshold.
	require.NoError(t, StoreAccountUsage(t.Context(), stored, `{"usage":2}`, now, sample(stored, 70, now)))
	stored, err = GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.True(t, stored.QuotaPaused)
	// 31 percent remaining exceeds resume_above and clears only the quota pause.
	require.NoError(t, StoreAccountUsage(t.Context(), stored, `{"usage":3}`, now, sample(stored, 69, now)))
	stored, err = GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.False(t, stored.QuotaPaused)
	assert.Equal(t, "active", stored.Status)
	assert.EqualValues(t, now, stored.UsageFetchedAt)
	assert.JSONEq(t, `{"usage":3}`, stored.UsageSnapshot)
	// A fresh low sample pauses again. Manual disable and schedulable=false are
	// independent state and are never undone by a recovered quota response.
	require.NoError(t, StoreAccountUsage(t.Context(), stored, `{"usage":4}`, now, sample(stored, 90, now)))
	stored, err = GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	require.True(t, stored.QuotaPaused)
	disabled, err := UpdateAccount(t.Context(), account.Id, AccountInput{Status: common.GetPointer("disabled")})
	require.NoError(t, err)
	require.NoError(t, StoreAccountUsage(t.Context(), disabled, `{"usage":5}`, now, sample(disabled, 0, now)))
	disabled, err = GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.Equal(t, "disabled", disabled.Status)
	assert.True(t, disabled.QuotaPaused)
	unschedulable, err := UpdateAccount(t.Context(), account.Id, AccountInput{Status: common.GetPointer("active"), Schedulable: common.GetPointer(false)})
	require.NoError(t, err)
	require.NoError(t, StoreAccountUsage(t.Context(), unschedulable, `{"usage":6}`, now, sample(unschedulable, 0, now)))
	unschedulable, err = GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.Equal(t, "active", unschedulable.Status)
	assert.False(t, unschedulable.Schedulable)
	assert.True(t, unschedulable.QuotaPaused)
	// Changing the policy fences old cached observations and resets only the
	// quota marker owned by the policy.
	clearedPolicy, err := UpdateAccount(t.Context(), account.Id, AccountInput{ExtraJSON: common.GetPointer(`{}`)})
	require.NoError(t, err)
	assert.False(t, clearedPolicy.QuotaPaused)
	assert.Equal(t, "active", clearedPolicy.Status)
	assert.False(t, clearedPolicy.Schedulable)
	schedulable := true
	stored, err = UpdateAccount(t.Context(), account.Id, AccountInput{Schedulable: &schedulable, Extra: map[string]common.RawMessage{"quota_protection": common.RawMessage(`{"bucket_id":"five-hour","unit":"percent","pause_below":20,"resume_above":30}`)}})
	require.NoError(t, err)
	stalePolicySnapshot := *stored
	require.NoError(t, StoreAccountUsage(t.Context(), stored, `{"usage":7}`, now, sample(stored, 90, now)))
	stored, err = GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	require.True(t, stored.QuotaPaused)
	// Applying an unrelated edit does not invalidate the policy or cache.
	notes := stored.Notes
	notes = "unrelated note edit"
	unchanged, err := UpdateAccount(t.Context(), account.Id, AccountInput{Notes: &notes})
	require.NoError(t, err)
	assert.Equal(t, stored.QuotaPolicyRevision, unchanged.QuotaPolicyRevision, "notes-only edits never bump or clear quota state")
	assert.True(t, unchanged.QuotaPaused)
	assert.Equal(t, stored.UsageSnapshot, unchanged.UsageSnapshot)
	baselineRevision := unchanged.QuotaPolicyRevision
	changed, err := UpdateAccount(t.Context(), account.Id, AccountInput{Extra: map[string]common.RawMessage{"quota_protection": common.RawMessage(`[{"bucket_id":"five-hour","unit":"percent","pause_below":25}]`)}})
	require.NoError(t, err)
	assert.Greater(t, changed.QuotaPolicyRevision, baselineRevision)
	assert.True(t, changed.QuotaPaused, "a policy change preserves its own pause marker; the marker is owned by the new policy and re-evaluated on the next sample")
	assert.Empty(t, changed.UsageSnapshot)
	assert.Zero(t, changed.UsageFetchedAt)
	// The delayed request body from the previous policy is rejected, even if
	// its cache snapshot was captured before the policy changed.
	assert.ErrorIs(t, StoreAccountUsage(t.Context(), &stalePolicySnapshot, `{"usage":8}`, now, sample(&stalePolicySnapshot, 90, now)), ErrAccountConflict)
	changed, err = GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.True(t, changed.QuotaPaused, "a stale sample cannot change scheduling state under the new policy")
	assert.Empty(t, changed.UsageSnapshot)
	// Clearing protection clears only its own pause marker.
	off, err := UpdateAccount(t.Context(), changed.Id, AccountInput{ExtraJSON: common.GetPointer(`{}`)})
	require.NoError(t, err)
	assert.Empty(t, AccountQuotaPolicyFingerprint(off))
	assert.False(t, off.QuotaPaused)
	assert.Equal(t, "active", off.Status)
	// A positive sample carrying a 0.0% utilization (100 remaining) under no
	// policy stays a plain cache value and never touches scheduling state.
	clearSample := sample(off, 0, now+5)
	clearSample.Buckets = append(clearSample.Buckets, AccountQuotaBucket{ID: "credits", Unit: "points", State: "known"})
	require.NoError(t, StoreAccountUsage(t.Context(), off, `{"usage":6}`, now+5, clearSample))
	off, err = GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.False(t, off.QuotaPaused)
	assert.EqualValues(t, now+5, off.UsageFetchedAt)
}
