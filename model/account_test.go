package model

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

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
			recorder := &migrationSQLRecorder{}
			db = db.Session(&gorm.Session{Logger: recorder})
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			recorder.reset()
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			assert.Empty(t, recorder.schemaMutations(), "second fresh migration performs no DDL")
			require.NoError(t, db.Migrator().DropTable(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			require.NoError(t, db.AutoMigrate(&accountStoreLegacySchema{}))
			legacy := accountStoreLegacySchema{Id: 900001, Name: "legacy account", Platform: "legacy", Type: "oauth", Credentials: "legacy-sealed-envelope"}
			require.NoError(t, db.Create(&legacy).Error)
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountCNB{}, &AccountProxyEscrow{}, &CPAAccountMetadata{}, &CPASource{}))
			var upgraded Account
			require.NoError(t, DB.First(&upgraded, legacy.Id).Error)
			assert.Equal(t, legacy.Name, upgraded.Name)
			assert.Equal(t, legacy.Platform, upgraded.Platform)
			assert.Equal(t, legacy.Type, upgraded.Type)
			assert.Equal(t, legacy.Credentials, upgraded.Credentials)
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
