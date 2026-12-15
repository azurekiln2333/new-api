package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// Account-pool lifecycle cases share one file and real database fixture. The
// existing fixture selects actual MySQL/PostgreSQL via TEST_TASK_DB_DIALECT.
func accountPoolFixture(t *testing.T) *gorm.DB {
	t.Helper()
	previousClient := httpClient
	t.Cleanup(func() { httpClient = previousClient })
	db := useProviderPluginDatabase(t)
	t.Setenv("CRYPTO_SECRET", "synthetic-account-pool-encryption-key")
	require.NoError(t, db.AutoMigrate(&model.Account{}))
	return db
}

func accountPoolTestAccount(t *testing.T, platform string, expires time.Time) *model.Account {
	t.Helper()
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("synthetic pool account"), Platform: &platform, Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{
			"access_token":  common.RawMessage(`"synthetic-pool-old-access"`),
			"refresh_token": common.RawMessage(`"synthetic-pool-old-refresh"`),
			"account_id":    common.RawMessage(`"synthetic-pool-account"`),
			"expires_at":    common.RawMessage(fmt.Sprintf("%q", expires.Format(time.RFC3339))),
			"retained":      common.RawMessage(`{"large":9007199254740993,"enabled":false}`),
		},
	})
	require.NoError(t, err)
	return account
}

func TestAccountPoolRefreshBeforeExpiryAndAfter401(t *testing.T) {
	accountPoolFixture(t)
	for _, platform := range []string{"anthropic", "openai"} {
		for _, tc := range []struct {
			name      string
			expiresIn time.Duration
			status    int
			wantCalls int32
		}{
			{name: "valid token", expiresIn: 2 * time.Hour},
			{name: "one hour boundary", expiresIn: time.Hour, wantCalls: 1},
			{name: "expired token", expiresIn: -time.Hour, wantCalls: 1},
			{name: "401 forces a refresh", expiresIn: 2 * time.Hour, status: http.StatusUnauthorized, wantCalls: 1},
			{name: "403 does not force token exchange", expiresIn: 2 * time.Hour, status: http.StatusForbidden},
		} {
			t.Run(platform+"/"+tc.name, func(t *testing.T) {
				account := accountPoolTestAccount(t, platform, time.Now().Add(tc.expiresIn))
				const priorUsage = `{"five_hour":{"utilization":12},"fetched_at":100}`
				require.NoError(t, model.StoreAccountUsage(t.Context(), account, priorUsage, 100))
				account, err := model.GetAccount(t.Context(), account.Id)
				require.NoError(t, err)
				var calls atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
					calls.Add(1)
					assert.Equal(t, http.MethodPost, request.Method)
					assert.Empty(t, request.Header.Get("Authorization"))
					assert.Empty(t, request.Header.Get("ChatGPT-Account-Id"))
					var form map[string]string
					if platform == "anthropic" {
						assert.Equal(t, "application/json", request.Header.Get("Content-Type"))
						assert.NoError(t, common.DecodeJson(request.Body, &form))
						assert.Equal(t, "9d1c250a-e61b-44d9-88ed-5944d1962f5e", form["client_id"])
					} else {
						assert.Equal(t, "application/x-www-form-urlencoded", request.Header.Get("Content-Type"))
						assert.NoError(t, request.ParseForm())
						form = map[string]string{"client_id": request.PostForm.Get("client_id"), "grant_type": request.PostForm.Get("grant_type"), "refresh_token": request.PostForm.Get("refresh_token")}
						assert.Equal(t, "app_EMoamEEZ73f0CkXaXp7hrann", form["client_id"])
					}
					assert.Equal(t, "refresh_token", form["grant_type"])
					assert.Equal(t, "synthetic-pool-old-refresh", form["refresh_token"])
					_, _ = io.WriteString(w, `{"access_token":"synthetic-pool-new-access","refresh_token":"synthetic-pool-new-refresh","expires_in":7200,"token_type":"Bearer","scope":"user:inference"}`)
				}))
				defer upstream.Close()
				refresher := &AccountCredentialRefresher{client: upstream.Client(), claudeTokenURL: upstream.URL, codexTokenURL: upstream.URL}
				updated, err := refresher.Refresh(t.Context(), account, tc.status)
				require.NoError(t, err)
				assert.Equal(t, tc.wantCalls, calls.Load())
				assert.Equal(t, "active", updated.Status)
				values, err := updated.OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, `{"large":9007199254740993,"enabled":false}`, string(values["retained"]))
				wantAccess := `"synthetic-pool-old-access"`
				if tc.wantCalls > 0 {
					wantAccess = `"synthetic-pool-new-access"`
					assert.NotEqual(t, account.Credentials, updated.Credentials)
					assert.Empty(t, updated.UsageSnapshot)
					assert.Zero(t, updated.UsageFetchedAt)
				} else {
					assert.Equal(t, priorUsage, updated.UsageSnapshot)
					assert.EqualValues(t, 100, updated.UsageFetchedAt)
				}
				assert.Equal(t, wantAccess, string(values["access_token"]))
				assert.True(t, strings.HasPrefix(updated.Credentials, "v1:"))
				assert.NotContains(t, updated.Credentials, "synthetic-pool-new-access")
				stored, err := model.GetAccount(t.Context(), account.Id)
				require.NoError(t, err)
				assert.Equal(t, updated.Credentials, stored.Credentials)
			})
		}
	}
}

func TestAccountPoolRefreshResealingCannotReplaceRejectedToken(t *testing.T) {
	for _, platform := range []string{"anthropic", "openai"} {
		for _, when := range []string{"before refresh", "after Redis grant", "while Redis is held"} {
			t.Run(platform+"/"+when, func(t *testing.T) {
				accountPoolFixture(t)
				account := accountPoolTestAccount(t, platform, time.Now().Add(2*time.Hour))
				server := miniredis.RunT(t)
				client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
				t.Cleanup(func() { assert.NoError(t, client.Close()) })
				key := "new-api:account-refresh:" + strconv.Itoa(account.Id)
				if when == "while Redis is held" {
					require.NoError(t, client.Set(t.Context(), key, "synthetic-other-refresh-owner", time.Minute).Err())
				}
				var edited atomic.Bool
				var editErr error
				reseal := func(ctx context.Context) {
					if !edited.CompareAndSwap(false, true) {
						return
					}
					_, editErr = model.UpdateAccount(ctx, account.Id, model.AccountInput{Credentials: map[string]common.RawMessage{
						"retained": common.RawMessage(`{"large":9007199254740993,"enabled":false,"note":"same token"}`),
					}})
				}
				if when == "before refresh" {
					reseal(t.Context())
				} else {
					client.AddHook(&accountPoolRedisHook{after: func(ctx context.Context, command redis.Cmder) error {
						if command.Name() != "set" || command.Err() != nil || edited.Load() {
							return nil
						}
						reseal(ctx)
						if when == "while Redis is held" {
							return client.Del(ctx, key).Err()
						}
						return nil
					}})
				}
				var calls atomic.Int32
				refresher := &AccountCredentialRefresher{redisClient: client, client: &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
					calls.Add(1)
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"synthetic-reseal-new-access","refresh_token":"synthetic-reseal-new-refresh","expires_in":7200}`))}, nil
				})}}
				updated, err := refresher.Refresh(t.Context(), account, http.StatusUnauthorized)
				require.NoError(t, editErr)
				require.True(t, edited.Load())
				require.NoError(t, err)
				require.NotNil(t, updated)
				assert.EqualValues(t, 1, calls.Load(), "changing encrypted metadata is not a replacement for a rejected access token")
				opened, err := updated.OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, `"synthetic-reseal-new-access"`, string(opened["access_token"]))
				assert.Equal(t, `{"large":9007199254740993,"enabled":false,"note":"same token"}`, string(opened["retained"]))
				_, err = refresher.Refresh(t.Context(), account, http.StatusUnauthorized)
				require.NoError(t, err)
				assert.EqualValues(t, 1, calls.Load(), "the actual rotated replacement still prevents replay by a stale caller")
			})
		}
	}
}

func TestAccountPoolRefreshRetainsRotationThroughInFlightReseal(t *testing.T) {
	for _, platform := range []string{"anthropic", "openai"} {
		for _, edit := range []string{"same token", "credential metadata", "equivalent JSON token", "equivalent JSON intent", "different intent owner"} {
			t.Run(platform+"/"+edit, func(t *testing.T) {
				accountPoolFixture(t)
				account := accountPoolTestAccount(t, platform, time.Now().Add(2*time.Hour))
				var calls atomic.Int32
				refresher := &AccountCredentialRefresher{client: &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
					calls.Add(1)
					current, err := model.GetAccount(request.Context(), account.Id)
					if err != nil {
						return nil, err
					}
					patch := map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-pool-old-access"`)}
					switch edit {
					case "credential metadata":
						patch = map[string]common.RawMessage{"retained": common.RawMessage(`{"large":9007199254740993,"enabled":false,"during":"POST"}`)}
					case "equivalent JSON token":
						patch = map[string]common.RawMessage{"refresh_token": common.RawMessage(`"synthetic-pool-old-\u0072efresh"`)}
					case "equivalent JSON intent", "different intent owner":
						opened, err := current.OpenCredentials()
						if err != nil {
							return nil, err
						}
						var intent map[string]common.RawMessage
						err = common.Unmarshal(opened["_new_api_refresh"], &intent)
						clearAccountCredentialValues(opened)
						if err != nil {
							return nil, err
						}
						if edit == "different intent owner" {
							intent["owner"] = common.RawMessage(`"synthetic-successor-owner"`)
						}
						raw, err := common.Marshal(intent)
						if edit == "equivalent JSON intent" && err == nil {
							raw = []byte(fmt.Sprintf(`{"token_fingerprint":%s,"owner":%s}`, intent["token_fingerprint"], intent["owner"]))
						}
						clearAccountCredentialValues(intent)
						if err != nil {
							return nil, err
						}
						patch = map[string]common.RawMessage{"_new_api_refresh": raw}
					}
					_, err = model.UpdateAccount(request.Context(), account.Id, model.AccountInput{Credentials: patch, Notes: common.GetPointer("edited while refreshing")})
					if err != nil {
						return nil, err
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"synthetic-in-flight-access","refresh_token":"synthetic-in-flight-refresh","expires_in":7200}`))}, nil
				})}}
				updated, err := refresher.Refresh(t.Context(), account, 401)
				if edit == "different intent owner" {
					require.Error(t, err)
					assert.Nil(t, updated)
				} else {
					require.NoError(t, err, "a metadata-only reseal during HTTP must retain the completed rotation")
					require.NotNil(t, updated)
				}
				current, readErr := model.GetAccount(t.Context(), account.Id)
				require.NoError(t, readErr)
				opened, openErr := current.OpenCredentials()
				require.NoError(t, openErr)
				assert.Equal(t, "edited while refreshing", current.Notes)
				if edit == "different intent owner" {
					var intent struct {
						Owner string `json:"owner"`
					}
					require.NoError(t, common.Unmarshal(opened["_new_api_refresh"], &intent))
					assert.Equal(t, "synthetic-successor-owner", intent.Owner)
					assert.Equal(t, `"synthetic-pool-old-refresh"`, string(opened["refresh_token"]))
				} else {
					assert.Equal(t, `"synthetic-in-flight-access"`, string(opened["access_token"]))
					assert.Equal(t, `"synthetic-in-flight-refresh"`, string(opened["refresh_token"]))
					assert.NotContains(t, opened, "_new_api_refresh")
					retained := `{"large":9007199254740993,"enabled":false}`
					if edit == "credential metadata" {
						retained = `{"large":9007199254740993,"enabled":false,"during":"POST"}`
					}
					assert.Equal(t, retained, string(opened["retained"]))
					_, err = (&AccountCredentialRefresher{client: refresher.client}).Refresh(t.Context(), account, 401)
					require.NoError(t, err)
				}
				assert.EqualValues(t, 1, calls.Load(), "the response is retained without replaying the consumed refresh token")
			})
		}
	}
}

func TestAccountPoolRefreshLocalCredentialValidationDoesNotConsumeToken(t *testing.T) {
	accountPoolFixture(t)
	account := accountPoolTestAccount(t, "openai", time.Now().Add(2*time.Hour))
	invalid, err := model.UpdateAccount(t.Context(), account.Id, model.AccountInput{Credentials: map[string]common.RawMessage{"email": common.RawMessage(`123`)}})
	require.NoError(t, err, "generic imported credential metadata accepts a JSON number")
	var calls atomic.Int32
	refresher := &AccountCredentialRefresher{client: &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		if err := request.ParseForm(); err != nil {
			return nil, err
		}
		assert.Equal(t, "synthetic-pool-old-refresh", request.PostForm.Get("refresh_token"))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"synthetic-local-recovery-access","refresh_token":"synthetic-local-recovery-refresh","expires_in":7200}`))}, nil
	})}}
	result, err := refresher.Refresh(t.Context(), invalid, 401)
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Zero(t, calls.Load(), "local credential validation happened before the token POST")
	fixed, err := model.UpdateAccount(t.Context(), account.Id, model.AccountInput{Credentials: map[string]common.RawMessage{"email": common.RawMessage(`"synthetic-fixed@example.invalid"`)}})
	require.NoError(t, err)
	result, err = (&AccountCredentialRefresher{client: refresher.client}).Refresh(t.Context(), fixed, 401)
	require.NoError(t, err, "fixing only the metadata must recover the proved unsent refresh token")
	require.NotNil(t, result)
	opened, err := result.OpenCredentials()
	require.NoError(t, err)
	assert.Equal(t, `"synthetic-local-recovery-refresh"`, string(opened["refresh_token"]))
	assert.Equal(t, `"synthetic-fixed@example.invalid"`, string(opened["email"]))
	assert.EqualValues(t, 1, calls.Load())
}

func TestAccountPoolRefreshStaleSnapshotReusesShortLivedRotation(t *testing.T) {
	for _, status := range []int{0, http.StatusUnauthorized} {
		t.Run(fmt.Sprintf("status=%d", status), func(t *testing.T) {
			accountPoolFixture(t)
			account := accountPoolTestAccount(t, "anthropic", time.Now().Add(-time.Minute))
			var calls atomic.Int32
			client := &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
				calls.Add(1)
				// A provider may keep its access token while rotating the grant;
				// the new lifetime is valid but still inside the proactive hour.
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"synthetic-pool-old-access","refresh_token":"synthetic-short-lived-rotated-refresh","expires_in":1800}`))}, nil
			})}
			first, err := (&AccountCredentialRefresher{client: client}).Refresh(t.Context(), account, status)
			require.NoError(t, err)
			second, err := (&AccountCredentialRefresher{client: client}).Refresh(t.Context(), account, status)
			require.NoError(t, err, "a later independent caller must recognize the saved token rotation")
			require.NotNil(t, second)
			assert.Equal(t, first.Credentials, second.Credentials)
			assert.EqualValues(t, 1, calls.Load(), "a changed refresh token identifies rotation even if access token and proactive window are unchanged")
		})
	}
}

func TestAccountPoolRefreshForcedWaiterCannotAcceptUnforcedReseal(t *testing.T) {
	db := accountPoolFixture(t)
	account := accountPoolTestAccount(t, "openai", time.Now().Add(2*time.Hour))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	releaseRead := sync.OnceFunc(func() { close(release) })
	var held atomic.Bool
	const callback = "test:account_pool_held_healthy_read"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "Account" && held.CompareAndSwap(false, true) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}))
	t.Cleanup(func() { assert.NoError(t, db.Callback().Query().Remove(callback)) })
	var calls atomic.Int32
	refresher := &AccountCredentialRefresher{client: &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"synthetic-waiter-new-access","refresh_token":"synthetic-waiter-new-refresh","expires_in":7200}`))}, nil
	})}}
	var callers sync.WaitGroup
	defer func() {
		releaseRead()
		callers.Wait()
		_, _, _ = refresher.group.Do(strconv.Itoa(account.Id), func() (any, error) { return nil, nil })
	}()
	type outcome struct {
		account *model.Account
		err     error
		forced  bool
	}
	results := make(chan outcome, 2)
	callers.Go(func() {
		current, err := refresher.Refresh(ctx, account, 0)
		results <- outcome{account: current, err: err}
	})
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the healthy unforced read did not enter its held flight")
	}
	_, err := model.UpdateAccount(ctx, account.Id, model.AccountInput{Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-pool-old-access"`)}})
	require.NoError(t, err)
	joined := &accountPoolWaiterContext{Context: ctx, waiting: make(chan struct{})}
	callers.Go(func() {
		current, err := refresher.Refresh(joined, account, 401)
		results <- outcome{account: current, err: err, forced: true}
	})
	select {
	case <-joined.waiting:
	case <-ctx.Done():
		t.Fatal("the forced waiter did not join the unforced flight")
	}
	releaseRead()
	for range 2 {
		result := <-results
		if result.forced {
			require.NoError(t, result.err)
			require.NotNil(t, result.account)
		}
	}
	assert.EqualValues(t, 1, calls.Load(), "the 401 waiter requires a real refresh after an unforced same-token reseal")
	current, err := model.GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	opened, err := current.OpenCredentials()
	require.NoError(t, err)
	assert.Equal(t, `"synthetic-waiter-new-access"`, string(opened["access_token"]))
}

func TestAccountPoolRefreshRetainsMaximumPublicCredentialDocument(t *testing.T) {
	for _, oversized := range []bool{false, true} {
		t.Run(fmt.Sprintf("provider replacement exceeds public limit=%t", oversized), func(t *testing.T) {
			accountPoolFixture(t)
			credentials := map[string]common.RawMessage{
				"access_token":  common.RawMessage(fmt.Sprintf("%q", "synthetic-"+strings.Repeat("a", 256))),
				"refresh_token": common.RawMessage(fmt.Sprintf("%q", "synthetic-"+strings.Repeat("r", 256))),
				"expires_at":    common.RawMessage(`"1"`),
				"retained":      common.RawMessage(`{"large":9007199254740993,"enabled":false}`),
				"padding":       common.RawMessage(`""`),
			}
			raw, err := common.Marshal(credentials)
			require.NoError(t, err)
			credentials["padding"] = common.RawMessage(fmt.Sprintf("%q", strings.Repeat("x", 24000-len(raw))))
			raw, err = common.Marshal(credentials)
			require.NoError(t, err)
			require.Len(t, raw, 24000, "the complete public import document is legal at its existing boundary")
			account, err := model.CreateAccount(t.Context(), model.AccountInput{
				Name: common.GetPointer("synthetic full credential"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"), Credentials: credentials,
			})
			require.NoError(t, err)
			var calls atomic.Int32
			refresher := &AccountCredentialRefresher{client: &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
				calls.Add(1)
				var body map[string]string
				if err := common.DecodeJson(request.Body, &body); err != nil {
					return nil, err
				}
				assert.Equal(t, "synthetic-"+strings.Repeat("r", 256), body["refresh_token"])
				access := "synthetic-budget-access"
				if oversized {
					access += strings.Repeat("y", 1024)
				}
				response := fmt.Sprintf(`{"access_token":%q,"refresh_token":"synthetic-budget-refresh","expires_in":7200}`, access)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
			})}}
			updated, err := refresher.Refresh(t.Context(), account, 401)
			assert.EqualValues(t, 1, calls.Load(), "the bounded internal intent cannot consume the accepted public credential budget")
			if oversized {
				require.Error(t, err, "an oversized provider replacement is rejected, never trimmed to make it fit")
				assert.Nil(t, updated)
			} else {
				require.NoError(t, err)
				require.NotNil(t, updated)
			}
			stored, err := model.GetAccount(t.Context(), account.Id)
			require.NoError(t, err)
			opened, err := stored.OpenCredentials()
			require.NoError(t, err)
			assert.Equal(t, string(credentials["padding"]), string(opened["padding"]))
			assert.Equal(t, string(credentials["retained"]), string(opened["retained"]))
			if oversized {
				_, err = (&AccountCredentialRefresher{client: refresher.client}).Refresh(t.Context(), stored, 401)
				require.Error(t, err)
				assert.EqualValues(t, 1, calls.Load(), "a final size rejection still cannot replay a consumed refresh token")
			}
		})
	}
}

func TestAccountPoolRefreshSingleFlightAndCanceledWaiter(t *testing.T) {
	accountPoolFixture(t)
	account := accountPoolTestAccount(t, "openai", time.Now().Add(-time.Minute))
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	entered, release := make(chan struct{}), make(chan struct{})
	releaseExchange := sync.OnceFunc(func() { close(release) })
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-release
		_, _ = io.WriteString(w, `{"access_token":"synthetic-pool-shared-access","refresh_token":"synthetic-pool-shared-refresh","expires_in":7200}`)
	}))
	defer upstream.Close()
	var callers sync.WaitGroup
	defer callers.Wait()
	defer releaseExchange()
	refresher := &AccountCredentialRefresher{client: upstream.Client(), codexTokenURL: upstream.URL}
	defer func() {
		releaseExchange()
		callers.Wait()
		_, _, _ = refresher.group.Do(strconv.Itoa(account.Id), func() (any, error) { return nil, nil })
	}()
	type outcome struct {
		account *model.Account
		err     error
	}
	results := make(chan outcome, 2)
	callers.Go(func() { current, err := refresher.Refresh(ctx, account, 0); results <- outcome{current, err} })
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("token exchange did not start")
	}
	canceledContext, cancel := context.WithCancel(ctx)
	canceledWaiter := &accountPoolWaiterContext{Context: canceledContext, waiting: make(chan struct{})}
	canceled := make(chan error, 1)
	callers.Go(func() { _, err := refresher.Refresh(canceledWaiter, account, http.StatusUnauthorized); canceled <- err })
	select {
	case <-canceledWaiter.waiting:
	case <-ctx.Done():
		t.Fatal("cancelable waiter did not join the exchange")
	}
	cancel()
	require.ErrorIs(t, <-canceled, context.Canceled)
	joinedContext := &accountPoolWaiterContext{Context: ctx, waiting: make(chan struct{})}
	callers.Go(func() {
		current, err := refresher.Refresh(joinedContext, account, http.StatusUnauthorized)
		results <- outcome{current, err}
	})
	select {
	case <-joinedContext.waiting: // Registration precedes this select barrier.
	case <-ctx.Done():
		t.Fatal("second waiter did not join the exchange")
	}
	releaseExchange()
	first, second := <-results, <-results
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	assert.Equal(t, first.account.Credentials, second.account.Credentials)
	assert.EqualValues(t, 1, calls.Load(), "same-account 401 and pre-expiry refresh share one rotation")
	// A later request carrying the rejected old envelope reloads the winner.
	current, err := refresher.Refresh(t.Context(), account, http.StatusUnauthorized)
	require.NoError(t, err)
	assert.Equal(t, first.account.Credentials, current.Credentials)
	assert.EqualValues(t, 1, calls.Load(), "a consumed refresh token is never sent again")
}

func TestAccountPoolRefreshRejectsStaleWriteAndKeepsConcurrentSettings(t *testing.T) {
	db := accountPoolFixture(t)
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprintf("replacement=%t", replace), func(t *testing.T) {
			account := accountPoolTestAccount(t, "anthropic", time.Now())
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				patch := model.AccountInput{Notes: common.GetPointer("concurrent note"), Priority: common.GetPointer(7)}
				if replace {
					patch.Credentials = map[string]common.RawMessage{
						"access_token": common.RawMessage(`"synthetic-pool-admin-access"`), "refresh_token": common.RawMessage(`"synthetic-pool-admin-refresh"`),
						"expires_at": common.RawMessage(fmt.Sprintf("%q", time.Now().Add(2*time.Hour).Format(time.RFC3339))),
					}
				}
				_, err := model.UpdateAccount(request.Context(), account.Id, patch)
				assert.NoError(t, err, "provider HTTP must hold no account transaction")
				_, _ = io.WriteString(w, `{"access_token":"synthetic-pool-obsolete-access","refresh_token":"synthetic-pool-obsolete-refresh","expires_in":7200}`)
			}))
			defer upstream.Close()
			refresher := &AccountCredentialRefresher{client: upstream.Client(), claudeTokenURL: upstream.URL}
			current, err := refresher.Refresh(t.Context(), account, http.StatusUnauthorized)
			require.NoError(t, err)
			assert.Equal(t, "concurrent note", current.Notes)
			assert.Equal(t, 7, current.Priority)
			opened, err := current.OpenCredentials()
			require.NoError(t, err)
			want := `"synthetic-pool-obsolete-access"`
			if replace {
				want = `"synthetic-pool-admin-access"`
			}
			assert.Equal(t, want, string(opened["access_token"]))
			var stored model.Account
			require.NoError(t, db.First(&stored, account.Id).Error)
			assert.Equal(t, stored.Credentials, current.Credentials)
		})
	}
}

func TestAccountPoolRefreshFailureHasNoUsableCredentialOrSecretLogs(t *testing.T) {
	db := accountPoolFixture(t)
	var logs capacityDiagnosticLog
	common.LogWriterMu.Lock()
	previousWriter, previousErrorWriter := gin.DefaultWriter, gin.DefaultErrorWriter
	gin.DefaultWriter, gin.DefaultErrorWriter = &logs, &logs
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter, gin.DefaultErrorWriter = previousWriter, previousErrorWriter
		common.LogWriterMu.Unlock()
	})
	model.DB = db.Session(&gorm.Session{Logger: gormlogger.New(logWriterForAccountPool{&logs}, gormlogger.Config{LogLevel: gormlogger.Info})})
	for _, tc := range []struct {
		name, body string
		status     int
		writeFail  bool
	}{
		{name: "reflected upstream failure", status: 401, body: `{"error":"synthetic-pool-old-refresh"}`},
		{name: "malformed reflected response", status: 200, body: `synthetic-pool-old-refresh`},
		{name: "oversized response", status: 200, body: strings.Repeat("x", (1<<20)+1)},
		{name: "expiry overflow", status: 200, body: `{"access_token":"synthetic-pool-new-access","refresh_token":"synthetic-pool-new-refresh","expires_in":9223372036854775807}`},
		{name: "failed secret persistence", status: 200, body: `{"access_token":"synthetic-pool-new-access","refresh_token":"synthetic-pool-new-refresh","expires_in":7200}`, writeFail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := accountPoolTestAccount(t, "openai", time.Now())
			var rejectWrite atomic.Bool
			if tc.writeFail {
				const callback = "test:account_pool_write_failure"
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
					if values, ok := tx.Statement.Dest.(map[string]any); ok && values["credentials"] != nil && rejectWrite.Load() {
						_ = tx.AddError(errors.New("driver contains synthetic-pool-new-refresh"))
					}
				}))
				t.Cleanup(func() { assert.NoError(t, db.Callback().Update().Remove(callback)) })
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				rejectWrite.Store(tc.writeFail)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer upstream.Close()
			refresher := &AccountCredentialRefresher{client: upstream.Client(), codexTokenURL: upstream.URL}
			result, err := refresher.Refresh(t.Context(), account, http.StatusUnauthorized)
			require.Error(t, err)
			assert.Nil(t, result)
			assert.NotContains(t, fmt.Sprintf("%+v", err), "synthetic-pool-")
			current, readErr := model.GetAccount(t.Context(), account.Id)
			require.NoError(t, readErr)
			values, openErr := current.OpenCredentials()
			require.NoError(t, openErr)
			assert.Equal(t, `"synthetic-pool-old-access"`, string(values["access_token"]))
			assert.Equal(t, `"synthetic-pool-old-refresh"`, string(values["refresh_token"]))
		})
	}
	for _, secret := range []string{"synthetic-pool-old-access", "synthetic-pool-old-refresh", "synthetic-pool-new-access", "synthetic-pool-new-refresh"} {
		assert.NotContains(t, logs.String(), secret)
	}
}

type logWriterForAccountPool struct{ *capacityDiagnosticLog }

func (writer logWriterForAccountPool) Printf(format string, args ...any) {
	_, _ = fmt.Fprintf(writer.capacityDiagnosticLog, format, args...)
}

func TestAccountPoolRefreshTwoRedisClientsRotateOnce(t *testing.T) {
	for _, backend := range []string{"miniredis", "real Redis"} {
		t.Run(backend, func(t *testing.T) {
			address := os.Getenv("TEST_REDIS_ADDR")
			if backend == "miniredis" {
				address = miniredis.RunT(t).Addr()
			} else if address == "" {
				t.Skip("TEST_REDIS_ADDR is required for the real Redis refresh gate")
			}
			accountPoolFixture(t)
			account := accountPoolTestAccount(t, "openai", time.Now())
			ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
			defer stop()
			first := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
			peer := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
			t.Cleanup(func() { assert.NoError(t, first.Close()); assert.NoError(t, peer.Close()) })
			require.NoError(t, first.Ping(t.Context()).Err())
			if backend == "real Redis" {
				info, err := first.Info(t.Context(), "server").Result()
				require.NoError(t, err)
				for line := range strings.SplitSeq(info, "\n") {
					if strings.HasPrefix(line, "redis_version:") {
						t.Log(strings.TrimSpace(line))
					}
				}
			}
			previousRDB := common.RDB
			t.Cleanup(func() { common.RDB = previousRDB })
			common.RedisEnabled, common.RDB = true, first
			entered, release := make(chan struct{}), make(chan struct{})
			releaseExchange := sync.OnceFunc(func() { close(release) })
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				if calls.Add(1) == 1 {
					close(entered)
				}
				<-release
				_, _ = io.WriteString(w, `{"access_token":"synthetic-redis-access","refresh_token":"synthetic-redis-refresh","expires_in":7200}`)
			}))
			defer upstream.Close()
			var callers sync.WaitGroup
			defer callers.Wait()
			defer releaseExchange()
			contended := make(chan struct{})
			peer.AddHook(&accountPoolRedisHook{after: func(ctx context.Context, command redis.Cmder) error {
				if command.Name() == "set" && command.Err() == nil && command.(*redis.BoolCmd).Val() == false {
					select {
					case <-contended:
					default:
						close(contended)
					}
				}
				return nil
			}})
			nodes := []*AccountCredentialRefresher{
				{client: upstream.Client(), codexTokenURL: upstream.URL, redisClient: first},
				{client: upstream.Client(), codexTokenURL: upstream.URL, redisClient: peer},
			}
			defer func() {
				releaseExchange()
				callers.Wait()
				for _, node := range nodes {
					_, _, _ = node.group.Do(strconv.Itoa(account.Id), func() (any, error) { return nil, nil })
				}
			}()
			type outcome struct {
				account *model.Account
				err     error
			}
			results := make(chan outcome, 2)
			callers.Go(func() { current, err := nodes[0].Refresh(ctx, account, 401); results <- outcome{current, err} })
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("first Redis-owned exchange did not start")
			}
			callers.Go(func() { current, err := nodes[1].Refresh(ctx, account, 401); results <- outcome{current, err} })
			select {
			case <-contended:
			case <-ctx.Done():
				t.Fatal("independent Redis client did not contend for the held refresh owner")
			}
			releaseExchange()
			one, two := <-results, <-results
			require.NoError(t, one.err)
			require.NoError(t, two.err)
			assert.Equal(t, one.account.Credentials, two.account.Credentials)
			assert.EqualValues(t, 1, calls.Load(), "independent groups must share a Redis refresh owner")
		})
	}
}

func TestAccountPoolRefreshMissingCoordinatorAndUntrustedTLSFailClosed(t *testing.T) {
	accountPoolFixture(t)
	account := accountPoolTestAccount(t, "anthropic", time.Now())
	previousRDB := common.RDB
	t.Cleanup(func() { common.RDB = previousRDB })
	common.RedisEnabled, common.RDB = true, nil
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	refresher := &AccountCredentialRefresher{claudeTokenURL: server.URL}
	result, err := refresher.Refresh(t.Context(), account, 401)
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Zero(t, calls.Load())
	common.RedisEnabled = false
	previousInsecure := common.TLSInsecureSkipVerify
	common.TLSInsecureSkipVerify = true
	t.Cleanup(func() { common.TLSInsecureSkipVerify = previousInsecure })
	result, err = refresher.Refresh(t.Context(), account, 401)
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Zero(t, calls.Load(), "account refresh always verifies TLS despite relay operator opt-out")
}

func TestAccountPoolRefreshTimeoutAndRedirect(t *testing.T) {
	// The virtual-clock case is transport-only: external SQL I/O must never
	// participate in a synctest bubble or determine its timer progression.
	synctest.Test(t, func(t *testing.T) {
		refresher := &AccountCredentialRefresher{client: &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
			<-request.Context().Done()
			return nil, request.Context().Err()
		})}}
		values, err := refresher.exchange(t.Context(), "anthropic", nil, "synthetic-timeout-refresh")
		require.Error(t, err)
		assert.Nil(t, values)
	})
	accountPoolFixture(t)
	account := accountPoolTestAccount(t, "openai", time.Now())
	var forwarded atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { forwarded.Add(1) }))
	defer target.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Location", target.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer upstream.Close()
	refresher := &AccountCredentialRefresher{client: upstream.Client(), codexTokenURL: upstream.URL}
	result, err := refresher.Refresh(t.Context(), account, http.StatusUnauthorized)
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Zero(t, forwarded.Load(), "a refresh token never follows a redirect")
}

// Done is evaluated by Refresh only after its DoChan registration. This gives
// the fixture an actual joined-waiter barrier without sleeps or production hooks.
type accountPoolWaiterContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (ctx *accountPoolWaiterContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

type accountPoolRedisHook struct {
	before func(context.Context, redis.Cmder) error
	after  func(context.Context, redis.Cmder) error
}

func (hook *accountPoolRedisHook) BeforeProcess(ctx context.Context, command redis.Cmder) (context.Context, error) {
	if hook.before != nil {
		return ctx, hook.before(ctx, command)
	}
	return ctx, nil
}

func (hook *accountPoolRedisHook) AfterProcess(ctx context.Context, command redis.Cmder) error {
	if hook.after != nil {
		return hook.after(ctx, command)
	}
	return nil
}

func (*accountPoolRedisHook) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}

func (*accountPoolRedisHook) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

// These wrappers lose one acknowledgement only AFTER the real engine commits.
// They exercise ambiguous SQL outcomes rather than simulating a rolled-back write.
type accountPoolCommitFaultPool struct {
	*sql.DB
	commits atomic.Int32
	failAt  int32
}

type accountPoolCommitFaultTx struct {
	*sql.Tx
	pool *accountPoolCommitFaultPool
}

func (pool *accountPoolCommitFaultPool) GetDBConn() (*sql.DB, error) { return pool.DB, nil }

func (pool *accountPoolCommitFaultPool) BeginTx(ctx context.Context, options *sql.TxOptions) (gorm.ConnPool, error) {
	transaction, err := pool.DB.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	return &accountPoolCommitFaultTx{Tx: transaction, pool: pool}, nil
}

func (transaction *accountPoolCommitFaultTx) Commit() error {
	if err := transaction.Tx.Commit(); err != nil {
		return err
	}
	if transaction.pool.commits.Add(1) == transaction.pool.failAt {
		return errors.New("fixture: synthetic refresh commit acknowledgement lost")
	}
	return nil
}

func TestAccountPoolRefreshPendingRotationSurvivesCoordinatorLoss(t *testing.T) {
	for _, backend := range []string{"miniredis", "real Redis"} {
		t.Run(backend, func(t *testing.T) {
			address := os.Getenv("TEST_REDIS_ADDR")
			if backend == "miniredis" {
				address = miniredis.RunT(t).Addr()
			} else if address == "" {
				t.Skip("TEST_REDIS_ADDR is required for the real Redis fault gate")
			}
			for _, fault := range []string{"refresh owner lost during exchange", "failed rotation persistence", "response lost after rotation"} {
				t.Run(fault, func(t *testing.T) {
					db := accountPoolFixture(t)
					account := accountPoolTestAccount(t, "openai", time.Now())
					first := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
					peer := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
					t.Cleanup(func() { assert.NoError(t, first.Close()); assert.NoError(t, peer.Close()) })
					require.NoError(t, first.Ping(t.Context()).Err())
					if backend == "real Redis" {
						info, err := first.Info(t.Context(), "server").Result()
						require.NoError(t, err)
						for line := range strings.SplitSeq(info, "\n") {
							if strings.HasPrefix(line, "redis_version:") {
								t.Log(strings.TrimSpace(line))
							}
						}
					}
					oldClient := common.RDB
					t.Cleanup(func() { common.RDB = oldClient })
					common.RedisEnabled, common.RDB = true, first
					var rejectPersistence atomic.Bool
					const callback = "test:account_pool_rotation_persistence_fault"
					require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
						if values, ok := tx.Statement.Dest.(map[string]any); ok && values["credentials"] != nil && rejectPersistence.Load() {
							_ = tx.AddError(errors.New("fixture: synthetic-pool-new-refresh persistence unavailable"))
						}
					}))
					t.Cleanup(func() { assert.NoError(t, db.Callback().Update().Remove(callback)) })
					var calls atomic.Int32
					refresher := &AccountCredentialRefresher{redisClient: first, client: &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
						calls.Add(1)
						// The exact persisted source must already carry a crash-safe
						// refresh intent, without moving tokens into a public column.
						claimed, err := model.GetAccount(request.Context(), account.Id)
						if err != nil {
							return nil, err
						}
						assert.NotEqual(t, account.Credentials, claimed.Credentials, "refresh intent must commit before consuming the provider token")
						assert.Equal(t, "{}", claimed.Extra)
						if fault == "failed rotation persistence" {
							rejectPersistence.Store(true)
						}
						if fault == "refresh owner lost during exchange" {
							key := "new-api:account-refresh:" + strconv.Itoa(account.Id)
							if err := peer.Del(request.Context(), key).Err(); err != nil {
								return nil, err
							}
						}
						if fault == "response lost after rotation" {
							return nil, io.ErrUnexpectedEOF
						}
						return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"synthetic-pool-new-access","refresh_token":"synthetic-pool-new-refresh","expires_in":7200}`))}, nil
					})}}
					result, err := refresher.Refresh(t.Context(), account, 401)
					require.Error(t, err)
					assert.Nil(t, result)
					rejectPersistence.Store(false)
					// Recreate a node-local refresher and lose all Redis lock evidence.
					// Neither is permission to reuse a potentially consumed token.
					require.NoError(t, peer.Del(t.Context(), "new-api:account-refresh:"+strconv.Itoa(account.Id)).Err())
					restarted := &AccountCredentialRefresher{redisClient: peer, client: refresher.client}
					current, err := model.GetAccount(t.Context(), account.Id)
					require.NoError(t, err)
					for _, source := range []*model.Account{account, current} {
						result, err = restarted.Refresh(t.Context(), source, 401)
						require.Error(t, err)
						assert.Nil(t, result)
					}
					assert.EqualValues(t, 1, calls.Load(), "an unresolved consumed refresh token is never retried after node/coordinator state loss")
					// Merely resealing the same tokens or editing notes cannot
					// resolve an uncertain rotation. A different refresh token can.
					_, err = model.UpdateAccount(t.Context(), account.Id, model.AccountInput{
						Notes:       common.GetPointer("keep pending ownership"),
						Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-pool-old-access"`)},
					})
					require.NoError(t, err)
					_, err = restarted.Refresh(t.Context(), account, 401)
					require.Error(t, err)
					assert.EqualValues(t, 1, calls.Load())
					replacement, err := model.UpdateAccount(t.Context(), account.Id, model.AccountInput{Credentials: map[string]common.RawMessage{
						"access_token":  common.RawMessage(`"synthetic-manual-recovery-access"`),
						"refresh_token": common.RawMessage(`"synthetic-manual-recovery-refresh"`),
						"expires_at":    common.RawMessage(fmt.Sprintf("%q", time.Now().Add(2*time.Hour).Format(time.RFC3339))),
					}})
					require.NoError(t, err)
					recovered, err := restarted.Refresh(t.Context(), replacement, 0)
					require.NoError(t, err)
					opened, err := recovered.OpenCredentials()
					require.NoError(t, err)
					assert.Equal(t, `"synthetic-manual-recovery-refresh"`, string(opened["refresh_token"]))
					assert.EqualValues(t, 1, calls.Load(), "manual replacement never replays the abandoned token")
				})
			}
		})
	}
}

func TestAccountPoolRefreshLostCommitAcknowledgementReloadsDurableState(t *testing.T) {
	for _, tc := range []struct {
		name      string
		failAt    int32
		wantCalls int32
	}{
		{name: "intent acknowledgement is lost", failAt: 1},
		{name: "rotation acknowledgement is lost", failAt: 2, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := accountPoolFixture(t)
			account := accountPoolTestAccount(t, "anthropic", time.Now())
			sqlDB, err := db.DB()
			require.NoError(t, err)
			pool := &accountPoolCommitFaultPool{DB: sqlDB, failAt: tc.failAt}
			faulted := db.Session(&gorm.Session{NewDB: true, Initialized: true})
			faulted.ConnPool, faulted.Statement.ConnPool = pool, pool
			model.DB = faulted
			var calls atomic.Int32
			client := &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
				calls.Add(1)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"synthetic-ack-access","refresh_token":"synthetic-ack-refresh","expires_in":7200}`))}, nil
			})}
			refresher := &AccountCredentialRefresher{client: client}
			result, err := refresher.Refresh(t.Context(), account, 401)
			if tc.wantCalls == 0 {
				require.Error(t, err)
				assert.Nil(t, result)
			} else {
				require.NoError(t, err, "the real rotation committed; readback must recover it without replay")
				require.NotNil(t, result)
				opened, err := result.OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, `"synthetic-ack-refresh"`, string(opened["refresh_token"]))
			}
			assert.Equal(t, tc.wantCalls, calls.Load())
			assert.GreaterOrEqual(t, pool.commits.Load(), tc.failAt)
			_, _ = (&AccountCredentialRefresher{client: client}).Refresh(t.Context(), account, 0)
			assert.Equal(t, tc.wantCalls, calls.Load(), "a restarted caller does not replay the pre-commit token")
		})
	}
}

func TestAccountPoolRefreshBeforeDispatchFailureDoesNotPoisonCredential(t *testing.T) {
	for _, cause := range []string{"coordinator error", "administrative disable", "administrative unschedulable", "administrative expiry", "administrative proxy", "same-token reseal", "credential metadata reseal", "new owner wins", "new credential wins"} {
		t.Run(cause, func(t *testing.T) {
			db := accountPoolFixture(t)
			account := accountPoolTestAccount(t, "openai", time.Now().Add(2*time.Hour))
			server := miniredis.RunT(t)
			client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
			t.Cleanup(func() { assert.NoError(t, client.Close()) })
			previousRDB := common.RDB
			common.RedisEnabled, common.RDB = true, client
			t.Cleanup(func() { common.RDB = previousRDB })
			var injected atomic.Bool
			var injectedError error
			const callback = "test:account_pool_before_dispatch"
			require.NoError(t, db.Callback().Update().After("gorm:update").Register(callback, func(tx *gorm.DB) {
				values, ok := tx.Statement.Dest.(map[string]any)
				if !ok || values["credentials"] == nil || cause == "coordinator error" || !injected.CompareAndSwap(false, true) {
					return
				}
				// Runs in the intent transaction: edit scheduling or replace the
				// actual row before its final pre-dispatch reload, without HTTP.
				switch cause {
				case "administrative disable":
					injectedError = tx.Session(&gorm.Session{NewDB: true}).Model(&model.Account{}).Where("id = ?", account.Id).Update("status", "disabled").Error
				case "administrative unschedulable":
					injectedError = tx.Session(&gorm.Session{NewDB: true}).Model(&model.Account{}).Where("id = ?", account.Id).Update("schedulable", false).Error
				case "administrative expiry":
					injectedError = tx.Session(&gorm.Session{NewDB: true}).Model(&model.Account{}).Where("id = ?", account.Id).Update("expires_at", time.Now().Add(-time.Hour).Unix()).Error
				case "administrative proxy":
					injectedError = tx.Session(&gorm.Session{NewDB: true}).Model(&model.Account{}).Where("id = ?", account.Id).Update("proxy_id", 19).Error
				case "same-token reseal", "credential metadata reseal", "new owner wins":
					sealed, ok := values["credentials"].(string)
					if !ok {
						injectedError = errors.New("fixture: missing claimed envelope")
						return
					}
					plain, err := common.OpenSecret(sealed, "accounts/credentials/"+strconv.Itoa(account.Id))
					if err != nil {
						injectedError = err
						return
					}
					defer clear(plain)
					var document map[string]common.RawMessage
					if err := common.Unmarshal(plain, &document); err != nil {
						injectedError = err
						return
					}
					defer clearAccountCredentialValues(document)
					if cause == "credential metadata reseal" {
						document["retained"] = common.RawMessage(`{"large":9007199254740993,"edited":"before POST"}`)
					}
					if cause == "new owner wins" {
						var intent map[string]common.RawMessage
						if err := common.Unmarshal(document["_new_api_refresh"], &intent); err != nil {
							injectedError = err
							return
						}
						defer clearAccountCredentialValues(intent)
						intent["owner"] = common.RawMessage(`"synthetic-pre-send-new-owner"`)
						document["_new_api_refresh"], err = common.Marshal(intent)
						if err != nil {
							injectedError = err
							return
						}
					}
					raw, err := common.Marshal(document)
					if err != nil {
						injectedError = err
						return
					}
					defer clear(raw)
					sealed, err = common.SealSecret(raw, "accounts/credentials/"+strconv.Itoa(account.Id))
					if err != nil {
						injectedError = err
						return
					}
					injectedError = tx.Session(&gorm.Session{NewDB: true}).Model(&model.Account{}).Where("id = ?", account.Id).Update("credentials", sealed).Error
				case "new credential wins":
					replacement := map[string]common.RawMessage{
						"access_token":  common.RawMessage(`"synthetic-pre-send-admin-access"`),
						"refresh_token": common.RawMessage(`"synthetic-pre-send-admin-refresh"`),
						"expires_at":    common.RawMessage(fmt.Sprintf("%q", time.Now().Add(2*time.Hour).Format(time.RFC3339))),
					}
					raw, err := common.Marshal(replacement)
					if err != nil {
						injectedError = err
						return
					}
					defer clear(raw)
					sealed, err := common.SealSecret(raw, "accounts/credentials/"+strconv.Itoa(account.Id))
					if err != nil {
						injectedError = err
						return
					}
					injectedError = tx.Session(&gorm.Session{NewDB: true}).Model(&model.Account{}).Where("id = ?", account.Id).Update("credentials", sealed).Error
				}
			}))
			t.Cleanup(func() { assert.NoError(t, db.Callback().Update().Remove(callback)) })
			client.AddHook(&accountPoolRedisHook{before: func(_ context.Context, command redis.Cmder) error {
				if cause == "coordinator error" && (command.Name() == "eval" || command.Name() == "evalsha") && injected.CompareAndSwap(false, true) {
					return errors.New("fixture: transient pre-dispatch coordinator error")
				}
				return nil
			}})
			var calls atomic.Int32
			refresher := &AccountCredentialRefresher{redisClient: client, client: &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
				calls.Add(1)
				if err := request.ParseForm(); err != nil {
					return nil, err
				}
				assert.Equal(t, "synthetic-pool-old-refresh", request.PostForm.Get("refresh_token"))
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"synthetic-pre-send-new-access","refresh_token":"synthetic-pre-send-new-refresh","expires_in":7200}`))}, nil
			})}}
			_, firstErr := refresher.Refresh(t.Context(), account, 401)
			require.True(t, injected.Load(), "the failure happened after intent persistence but before any token POST")
			require.NoError(t, injectedError)
			assert.Zero(t, calls.Load())
			if cause != "new credential wins" {
				require.Error(t, firstErr)
			}
			if cause == "administrative disable" || cause == "administrative unschedulable" || cause == "administrative expiry" {
				input := model.AccountInput{}
				switch cause {
				case "administrative disable":
					input.Status = common.GetPointer("active")
				case "administrative unschedulable":
					input.Schedulable = common.GetPointer(true)
				case "administrative expiry":
					input.ExpiresAt = common.GetPointer(int64(0))
				}
				_, err := model.UpdateAccount(t.Context(), account.Id, input)
				require.NoError(t, err)
			} else if cause == "administrative proxy" {
				require.NoError(t, db.WithContext(t.Context()).Model(&model.Account{}).Where("id = ?", account.Id).Update("proxy_id", nil).Error)
			}
			current, err := model.GetAccount(t.Context(), account.Id)
			require.NoError(t, err)
			if cause == "new credential wins" {
				opened, err := current.OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, `"synthetic-pre-send-admin-refresh"`, string(opened["refresh_token"]), "cleanup cannot erase a newer credential or owner")
				return
			}
			if cause == "new owner wins" {
				opened, err := current.OpenCredentials()
				require.NoError(t, err)
				var intent struct {
					Owner string `json:"owner"`
				}
				require.NoError(t, common.Unmarshal(opened["_new_api_refresh"], &intent))
				assert.Equal(t, "synthetic-pre-send-new-owner", intent.Owner)
				_, err = refresher.Refresh(t.Context(), current, 401)
				require.Error(t, err)
				assert.Zero(t, calls.Load(), "a different owner's pending intent is never cleared")
				return
			}
			updated, err := refresher.Refresh(t.Context(), current, 401)
			require.NoError(t, err, "a proved zero-dispatch attempt must not permanently poison its refresh token")
			require.NotNil(t, updated)
			if cause == "credential metadata reseal" {
				opened, err := updated.OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, `{"large":9007199254740993,"edited":"before POST"}`, string(opened["retained"]))
			}
			assert.EqualValues(t, 1, calls.Load(), "only the recovered attempt sends one token POST")
		})
	}
}

func TestAccountPoolRefreshKeepsAdministrativeEligibility(t *testing.T) {
	for _, change := range []string{"disabled", "unschedulable", "account expired", "proxy assigned", "proxy import assigned", "provider changed", "type changed", "deleted"} {
		t.Run(change, func(t *testing.T) {
			db := accountPoolFixture(t)
			account := accountPoolTestAccount(t, "anthropic", time.Now())
			client := &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
				var err error
				switch change {
				case "disabled":
					_, err = model.UpdateAccount(request.Context(), account.Id, model.AccountInput{Status: common.GetPointer("disabled")})
				case "unschedulable":
					_, err = model.UpdateAccount(request.Context(), account.Id, model.AccountInput{Schedulable: common.GetPointer(false)})
				case "account expired":
					_, err = model.UpdateAccount(request.Context(), account.Id, model.AccountInput{ExpiresAt: common.GetPointer(time.Now().Add(-time.Hour).Unix())})
				case "proxy assigned":
					err = db.WithContext(request.Context()).Model(&model.Account{}).Where("id = ?", account.Id).Update("proxy_id", 19).Error
				case "proxy import assigned":
					sealed, sealErr := common.SealSecret([]byte(`{"account":{"proxy_key":"synthetic-proxy-reference"}}`), "accounts/import/"+strconv.Itoa(account.Id))
					err = sealErr
					if err == nil {
						err = db.WithContext(request.Context()).Model(&model.Account{}).Where("id = ?", account.Id).Update("import_data", sealed).Error
					}
				case "provider changed":
					_, err = model.UpdateAccount(request.Context(), account.Id, model.AccountInput{Platform: common.GetPointer("openai")})
				case "type changed":
					_, err = model.UpdateAccount(request.Context(), account.Id, model.AccountInput{Type: common.GetPointer("apikey")})
				case "deleted":
					_, err = model.DeleteAccounts(request.Context(), []int{account.Id})
				}
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"synthetic-admin-race-access","refresh_token":"synthetic-admin-race-refresh","expires_in":7200}`))}, nil
			})}
			refresher := &AccountCredentialRefresher{client: client}
			result, err := refresher.Refresh(t.Context(), account, 401)
			require.Error(t, err)
			assert.Nil(t, result, "a rotation cannot authorize an administratively ineligible account")
			if change == "deleted" {
				return
			}
			current, err := model.GetAccount(t.Context(), account.Id)
			require.NoError(t, err)
			if change != "provider changed" && change != "type changed" {
				opened, err := current.OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, `"synthetic-admin-race-refresh"`, string(opened["refresh_token"]), "keep the completed rotation encrypted even when it cannot serve this request")
			}
		})
	}
}

func TestAccountPoolRefreshImportedCredentialBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name         string
		platform     string
		kind         string
		expiry       common.RawMessage
		refresh      common.RawMessage
		status       int
		body         string
		wantCalls    int32
		wantError    bool
		wantRetain   bool
		unconfigured bool
	}{
		{name: "missing stable crypto configuration", platform: "anthropic", kind: "oauth", expiry: common.RawMessage(`1`), unconfigured: true, wantError: true},
		{name: "Unix number expiry", platform: "openai", kind: "oauth", expiry: common.RawMessage(`1`), wantCalls: 1},
		{name: "Unix string expiry", platform: "anthropic", kind: "oauth", expiry: common.RawMessage(`"1"`), wantCalls: 1},
		{name: "malformed expiry", platform: "openai", kind: "oauth", expiry: common.RawMessage(`"synthetic-invalid-time"`), wantError: true},
		{name: "negative expiry", platform: "anthropic", kind: "oauth", expiry: common.RawMessage(`-1`), wantError: true},
		{name: "setup token healthy without refresh", platform: "anthropic", kind: "setup-token", refresh: common.RawMessage(`null`)},
		{name: "setup token inside final hour without refresh", platform: "anthropic", kind: "setup-token", expiry: common.RawMessage(fmt.Sprintf("%q", time.Now().Add(30*time.Minute).Format(time.RFC3339))), refresh: common.RawMessage(`null`)},
		{name: "setup token expired without refresh", platform: "anthropic", kind: "setup-token", expiry: common.RawMessage(`1`), refresh: common.RawMessage(`null`), wantError: true},
		{name: "setup token unauthorized inside final hour", platform: "anthropic", kind: "setup-token", expiry: common.RawMessage(fmt.Sprintf("%q", time.Now().Add(30*time.Minute).Format(time.RFC3339))), refresh: common.RawMessage(`null`), status: 401, wantError: true},
		{name: "setup token unauthorized without refresh", platform: "anthropic", kind: "setup-token", refresh: common.RawMessage(`null`), status: 401, wantError: true},
		{name: "Claude omits optional rotated token", platform: "anthropic", kind: "oauth", expiry: common.RawMessage(`1`), body: `{"access_token":"synthetic-import-new-access","expires_in":7200}`, wantCalls: 1, wantRetain: true},
		{name: "Codex requires rotated token", platform: "openai", kind: "oauth", expiry: common.RawMessage(`1`), body: `{"access_token":"synthetic-import-new-access","expires_in":7200}`, wantCalls: 1, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accountPoolFixture(t)
			credentials := map[string]common.RawMessage{
				"access_token": common.RawMessage(`"synthetic-import-old-access"`), "token": common.RawMessage(`"synthetic-setup-access"`),
				"refresh_token": common.RawMessage(`"synthetic-import-old-refresh"`), "account_id": common.RawMessage(`"synthetic-import-account"`),
			}
			if tc.kind == "setup-token" {
				delete(credentials, "access_token")
			}
			if tc.refresh != nil {
				credentials["refresh_token"] = tc.refresh
			}
			if tc.expiry != nil {
				credentials["expires_at"] = tc.expiry
			}
			account, err := model.CreateAccount(t.Context(), model.AccountInput{Name: &tc.name, Platform: &tc.platform, Type: &tc.kind, Credentials: credentials})
			require.NoError(t, err)
			if tc.unconfigured {
				t.Setenv("CRYPTO_SECRET", "")
				t.Setenv("SESSION_SECRET", "")
			}
			var calls atomic.Int32
			refresher := &AccountCredentialRefresher{client: &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
				calls.Add(1)
				body := tc.body
				if body == "" {
					body = `{"access_token":"synthetic-import-new-access","refresh_token":"synthetic-import-new-refresh","expires_in":7200}`
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}}
			result, err := refresher.Refresh(t.Context(), account, tc.status)
			assert.Equal(t, tc.wantCalls, calls.Load())
			if tc.wantError {
				require.Error(t, err)
				assert.Nil(t, result)
				return
			}
			require.NoError(t, err)
			opened, err := result.OpenCredentials()
			require.NoError(t, err)
			if tc.wantRetain {
				assert.Equal(t, `"synthetic-import-old-refresh"`, string(opened["refresh_token"]))
			}
		})
	}
}

func TestAccountPoolSelectionFiltersAndSortsWithoutSideEffects(t *testing.T) {
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	base := model.Account{Id: 1, Platform: "openai", Type: "oauth", Status: "active", Schedulable: true, AutoPauseOnExpired: true, Priority: 50, Concurrency: 3, Credentials: "sealed-selection-source"}
	for _, tc := range []struct {
		name     string
		modify   func(*model.Account)
		platform string
		bound    []int
		want     bool
	}{
		{name: "bound active", want: true},
		{name: "no bindings", bound: []int{}},
		{name: "unbound account", bound: []int{2}},
		{name: "unsupported platform", platform: "gemini"},
		{name: "other platform", modify: func(account *model.Account) { account.Platform = "anthropic" }},
		{name: "unsupported credential type", modify: func(account *model.Account) { account.Type = "apikey" }},
		{name: "disabled", modify: func(account *model.Account) { account.Status = "disabled" }},
		{name: "error", modify: func(account *model.Account) { account.Status = "error" }},
		{name: "not schedulable", modify: func(account *model.Account) { account.Schedulable = false }},
		{name: "account expired", modify: func(account *model.Account) { account.ExpiresAt = now.Unix() }},
		{name: "expired without auto pause stays ineligible", modify: func(account *model.Account) { account.ExpiresAt = now.Unix(); account.AutoPauseOnExpired = false }},
		{name: "future expiry", modify: func(account *model.Account) { account.ExpiresAt = now.Unix() + 1 }, want: true},
		{name: "rate limited", modify: func(account *model.Account) { account.RateLimitResetAt = now.Unix() + 1 }},
		{name: "overloaded", modify: func(account *model.Account) { account.OverloadUntil = now.Unix() + 1 }},
		{name: "temporarily unschedulable", modify: func(account *model.Account) { account.TempUnschedulableUntil = now.Unix() + 1 }},
		{name: "cooldown boundary", modify: func(account *model.Account) {
			account.RateLimitResetAt = now.Unix()
			account.OverloadUntil = now.Unix()
			account.TempUnschedulableUntil = now.Unix()
		}, want: true},
		{name: "Claude setup token", platform: "anthropic", modify: func(account *model.Account) { account.Platform, account.Type = "anthropic", "setup-token" }, want: true},
		{name: "soft deleted", modify: func(account *model.Account) { account.DeletedAt = gorm.DeletedAt{Time: now, Valid: true} }},
		{name: "unlimited capacity remains a candidate", modify: func(account *model.Account) { account.Concurrency = 0 }, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := base
			if tc.modify != nil {
				tc.modify(&candidate)
			}
			platform := tc.platform
			if platform == "" {
				platform = "openai"
			}
			bound := tc.bound
			if bound == nil {
				bound = []int{1}
			}
			input := []model.Account{candidate}
			before := slices.Clone(input)
			selected := AccountPoolCandidates(input, bound, platform, now)
			assert.Equal(t, before, input, "selection never mutates or disables source accounts")
			if tc.want {
				require.Len(t, selected, 1)
				assert.Equal(t, candidate, selected[0])
			} else {
				assert.Empty(t, selected)
			}
		})
	}
	input := []model.Account{base, base, base, base}
	for index := range input {
		input[index].Id = index + 1
	}
	input[0].Priority, input[0].LastUsedAt = 2, 1
	input[1].Priority, input[1].LastUsedAt = 1, 20
	input[2].Priority, input[2].LastUsedAt = 1, 0
	input[3].Priority, input[3].LastUsedAt = 1, 20
	before := slices.Clone(input)
	selected := AccountPoolCandidates(input, []int{4, 3, 2, 1, 1}, "openai", now)
	require.Len(t, selected, 4)
	ids := make([]int, len(selected))
	for index := range selected {
		ids[index] = selected[index].Id
	}
	assert.Equal(t, []int{3, 2, 4, 1}, ids, "priority, oldest/never-used, then stable ID; duplicate bindings cannot duplicate candidates")
	assert.Equal(t, before, input)
	selected[0].Status = "disabled"
	assert.Equal(t, before, input, "result owns its value slice")
}
