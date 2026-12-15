package model

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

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
			require.NoError(t, db.Migrator().DropTable(&Account{}, &AccountProxyEscrow{}))
			t.Cleanup(func() {
				assert.NoError(t, db.Migrator().DropTable(&Account{}, &AccountProxyEscrow{}))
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
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountProxyEscrow{}))
			recorder.reset()
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountProxyEscrow{}))
			assert.Empty(t, recorder.schemaMutations(), "second fresh migration performs no DDL")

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
			assert.True(t, strings.HasPrefix(created.Credentials, "v1:"))
			opened, err := created.OpenCredentials()
			require.NoError(t, err)
			assert.JSONEq(t, string(credentials["custom"]), string(opened["custom"]))
			assert.NotContains(t, created.Credentials, "synthetic-model-access")
			proxyKey := "synthetic-orphan-key"
			proxyJSON := []byte(`{"proxy_key":"synthetic-orphan-key","name":"unreferenced"}`)
			escrow, escrowCreated, err := StoreAccountProxyEscrow(t.Context(), proxyKey, proxyJSON)
			require.NoError(t, err)
			assert.True(t, escrowCreated)
			assert.True(t, strings.HasPrefix(escrow.Payload, "v1:"))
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
			t.Run("pending intent preserves the full public budget during manual credential recovery", func(t *testing.T) {
				public := map[string]common.RawMessage{
					"access_token": common.RawMessage(`"synthetic-recovery-old-access"`),
					"refresh_token": common.RawMessage(`"synthetic-recovery-old-refresh"`),
					"retained": common.RawMessage(`{"large":9007199254740993,"enabled":false}`),
					"padding": common.RawMessage(`""`),
				}
				raw, err := common.Marshal(public)
				require.NoError(t, err)
				public["padding"] = common.RawMessage(`"` + strings.Repeat("x", 24000-len(raw)) + `"`)
				raw, err = common.Marshal(public)
				require.NoError(t, err)
				require.Len(t, raw, 24000)
				clear(raw)
				account, err := CreateAccount(t.Context(), AccountInput{
					Name: common.GetPointer("manual intent recovery"), Platform: common.GetPointer("openai"), Type: common.GetPointer("oauth"), Credentials: public,
				})
				require.NoError(t, err)
				pending := maps.Clone(public)
				pending["_new_api_refresh"] = common.RawMessage(`{"owner":"synthetic-pending-owner","token_fingerprint":"` + strings.Repeat("a", 64) + `"}`)
				claimed, err := CompareAndSwapAccountCredentials(t.Context(), account, pending)
				require.NoError(t, err)

				for _, input := range []AccountInput{
					{ClearCredentials: []string{"_new_api_refresh"}},
					{Credentials: map[string]common.RawMessage{"padding": common.RawMessage(`""`)}, ClearCredentials: []string{"_new_api_refresh"}},
					{Credentials: map[string]common.RawMessage{"padding": common.RawMessage(`""`), "_new_api_refresh": common.RawMessage(`null`)}},
					{Credentials: map[string]common.RawMessage{"padding": common.RawMessage(`""`), "_new_api_refresh": common.RawMessage(`{"owner":"synthetic-other-owner","token_fingerprint":"` + strings.Repeat("a", 64) + `"}`)}},
					{Credentials: map[string]common.RawMessage{"padding": common.RawMessage(`""`), "_new_api_refresh": common.RawMessage(`{"owner":"synthetic-pending-owner","token_fingerprint":"` + strings.Repeat("b", 64) + `"}`)}},
				} {
					input.Notes = common.GetPointer("must not erase uncertain ownership")
					_, err = UpdateAccount(t.Context(), account.Id, input)
					assert.ErrorIs(t, err, ErrAccountInvalid, "public edits cannot remove or replace an existing refresh intent at any size")
					stored, err := GetAccount(t.Context(), account.Id)
					require.NoError(t, err)
					assert.Equal(t, *claimed, *stored)
				}

				for _, patch := range []map[string]common.RawMessage{
					{"padding": common.RawMessage(`"` + strings.Repeat("x", len(public["padding"])-1) + `"`)},
					{"_new_api_refresh": common.RawMessage(`{"owner":"synthetic-different-owner","token_fingerprint":"` + strings.Repeat("a", 64) + `"}`)},
					{"_new_api_refresh": common.RawMessage(`{"owner":"synthetic-pending-owner","token_fingerprint":"` + strings.Repeat("b", 64) + `"}`)},
					pending,
				} {
					_, err = UpdateAccount(t.Context(), account.Id, AccountInput{Credentials: patch, Notes: common.GetPointer("must not commit")})
					assert.ErrorIs(t, err, ErrAccountInvalid, "neither public fields nor a supplied replacement intent gain storage capacity")
					stored, err := GetAccount(t.Context(), account.Id)
					require.NoError(t, err)
					assert.Equal(t, *claimed, *stored, "invalid recovery remains atomic")
				}

				resealed, err := UpdateAccount(t.Context(), account.Id, AccountInput{
					Credentials: map[string]common.RawMessage{"refresh_token": public["refresh_token"], "access_token": common.RawMessage(`""`)},
					ClearCredentials: []string{"absent-user-field"}, Notes: common.GetPointer("keep manual recovery settings"), Priority: common.GetPointer(0),
				})
				require.NoError(t, err, "same-token edits must fit without clearing uncertain refresh ownership")
				opened, err := resealed.OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, pending, opened, "same token, blank input and missing clear target preserve every public field and the exact intent")
				_, err = CompareAndSwapAccountCredentials(t.Context(), claimed, public)
				assert.ErrorIs(t, err, ErrAccountConflict, "an obsolete owner still cannot clear a resealed intent")
				require.NoError(t, StoreAccountUsage(t.Context(), resealed, `{"rate_limit":{"primary_window":{"used_percent":12}},"fetched_at":100}`, 100))

				replacement := map[string]common.RawMessage{
					"access_token": common.RawMessage(`"synthetic-recovery-new-access"`),
					"refresh_token": common.RawMessage(`"synthetic-recovery-new-refresh"`),
				}
				recovered, err := UpdateAccount(t.Context(), account.Id, AccountInput{Credentials: replacement})
				require.NoError(t, err, "a genuine token replacement retains the complete accepted public capacity")
				opened, err = recovered.OpenCredentials()
				require.NoError(t, err)
				want := maps.Clone(pending)
				maps.Copy(want, replacement)
				assert.Equal(t, want, opened, "recovery preserves owner/fingerprint for the refresh service to interpret")
				assert.Equal(t, "keep manual recovery settings", recovered.Notes)
				assert.Zero(t, recovered.Priority)
				assert.Empty(t, recovered.UsageSnapshot)
				assert.Zero(t, recovered.UsageFetchedAt)
				assert.NotContains(t, replacement, "_new_api_refresh", "the input patch remains caller-owned")
				assert.NotContains(t, recovered.Credentials, "synthetic-recovery-new-refresh")

				// The refresh service, not UpdateAccount, claims the new token and
				// resolves its intent through the same exact-envelope CAS lifecycle.
				next := maps.Clone(want)
				next["_new_api_refresh"] = common.RawMessage(`{"owner":"synthetic-successor-owner","token_fingerprint":"` + strings.Repeat("b", 64) + `"}`)
				successor, err := CompareAndSwapAccountCredentials(t.Context(), recovered, next)
				require.NoError(t, err)
				delete(next, "_new_api_refresh")
				resolved, err := CompareAndSwapAccountCredentials(t.Context(), successor, next)
				require.NoError(t, err)
				opened, err = resolved.OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, next, opened)
				assert.Equal(t, public["retained"], opened["retained"])
				assert.Equal(t, public["padding"], opened["padding"])
				raw, err = common.Marshal(opened)
				require.NoError(t, err)
				assert.Len(t, raw, 24000, "no imported public field was dropped to make room")
				clear(raw)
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
			changed, err = UpdateAccount(t.Context(), created.Id, AccountInput{ExtraJSON: common.GetPointer(`{"large":9007199254740993,"enabled":false}`)})
			require.NoError(t, err)
			assert.JSONEq(t, `{"large":9007199254740993,"enabled":false}`, changed.Extra)
			_, err = UpdateAccount(t.Context(), created.Id, AccountInput{ExtraJSON: common.GetPointer(`[]`)})
			assert.ErrorIs(t, err, ErrAccountInvalid)
			_, err = UpdateAccount(t.Context(), created.Id, AccountInput{ExtraJSON: common.GetPointer(`{}`), Extra: map[string]common.RawMessage{}})
			assert.ErrorIs(t, err, ErrAccountInvalid)
			before := *changed
			recorder.reset()
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountProxyEscrow{}))
			require.NoError(t, db.AutoMigrate(&Account{}, &AccountProxyEscrow{}))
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
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, _, err = ListAccounts(ctx, AccountFilter{}, 0, 20)
			assert.Error(t, err, "cancelled reads are not successful empty lists")
		})
	}
}
