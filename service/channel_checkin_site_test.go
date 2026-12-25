package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type channelCheckinRoundTripFunc func(*http.Request) (*http.Response, error)

func (roundTrip channelCheckinRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

// clientWithTransport wraps a synthetic transport in the client shape the
// adapter uses for one site request.
func clientWithTransport(roundTrip http.RoundTripper) (*http.Client, error) {
	return &http.Client{Transport: roundTrip}, nil
}

func channelCheckinResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    &http.Request{},
	}
}

func channelCheckinFloat(value float64) *float64 {
	return &value
}

func TestParseSub2APICheckinStatus(t *testing.T) {
	for _, test := range []struct {
		name    string
		variant string
		body    string
		want    ChannelCheckinSiteStatus
		wantErr bool
	}{
		{
			name:    "legacy eligible",
			variant: "legacy",
			body:    `{"code":0,"data":{"enabled":true,"can_checkin":true,"checked_in":false,"balance":"12.50","balance_unit":"USD","period_key":"2026-12-16"}}`,
			want:    ChannelCheckinSiteStatus{Eligible: true, Result: "eligible", Balance: channelCheckinFloat(12.5), BalanceUnit: "USD", Period: "2026-12-16"},
		},
		{
			name:    "already checked in preserves zero balance",
			variant: "v1",
			body:    `{"code":0,"data":{"enabled":true,"checked_in_today":true,"today_reward":0,"balance":0,"balance_unit":"credits","check_in_date":"2026-12-16"}}`,
			want:    ChannelCheckinSiteStatus{CheckedIn: true, Result: "checked_in", Balance: channelCheckinFloat(0), BalanceUnit: "credits", Period: "2026-12-16"},
		},
		{
			name:    "disabled is unavailable",
			variant: "user",
			body:    `{"code":0,"data":{"enabled":false,"claimed_today":false,"amount":8}}`,
			want:    ChannelCheckinSiteStatus{Disabled: true, Result: "unavailable"},
		},
		{
			name:    "can_checkin false without checked_in is unavailable not checked",
			variant: "legacy",
			body:    `{"code":0,"data":{"enabled":true,"can_checkin":false}}`,
			want:    ChannelCheckinSiteStatus{Result: "unavailable"},
		},
		{
			name:    "interactive verification stops automatic work",
			variant: "v1",
			body:    `{"code":0,"data":{"enabled":true,"checked_in_today":false,"captcha_enabled":true}}`,
			want:    ChannelCheckinSiteStatus{RequiresHuman: true, HumanReason: ChannelCheckinHumanReasonSiteChallenge, Result: "requires_human"},
		},
		{
			name:    "incomplete status is rejected",
			variant: "v1",
			body:    `{"code":0,"data":{"enabled":true}}`,
			wantErr: true,
		},
		{
			name:    "unknown protocol is rejected",
			variant: "unknown",
			body:    `{"code":0,"data":{"checked_in_today":false}}`,
			wantErr: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseSub2APICheckinStatus([]byte(test.body), test.variant)
			if test.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestParseNewAPICheckinStatusAndQuotaUnits(t *testing.T) {
	status, err := parseNewAPICheckinStatus([]byte(`{"success":true,"data":{"enabled":true,"stats":{"checked_in_today":false,"records":[]},"captcha_enabled":false}}`))
	require.NoError(t, err)
	assert.True(t, status.Eligible)
	assert.Equal(t, "eligible", status.Result)

	for _, test := range []struct {
		name     string
		body     string
		siteBody string
		want     *float64
		unit     string
	}{
		{name: "zero quota converts to real zero USD", body: `{"success":true,"data":{"quota":0}}`, siteBody: `{"success":true,"data":{"quota_per_unit":500000}}`, want: channelCheckinFloat(0), unit: "USD"},
		{name: "quota converts using site's unit", body: `{"success":true,"data":{"user":{"quota":"1250000"}}}`, siteBody: `{"success":true,"data":{"quota_per_unit":500000}}`, want: channelCheckinFloat(2.5), unit: "USD"},
		{name: "token quota retains token unit", body: `{"success":true,"data":{"quota":1250000}}`, siteBody: `{"success":true,"data":{"quota_per_unit":500000,"display_in_currency":false}}`, want: channelCheckinFloat(1250000), unit: "tokens"},
		{name: "missing quota is omitted", body: `{"success":true,"data":{"quota":null}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, unit, err := parseNewAPIQuota([]byte(test.body), []byte(test.siteBody))
			require.NoError(t, err)
			assert.Equal(t, test.want, got)
			assert.Equal(t, test.unit, unit)
		})
	}

	_, _, err = parseNewAPIQuota([]byte(`{"success":true,"data":{"quota":-1}}`), []byte(`{"success":true,"data":{"quota_per_unit":500000}}`))
	require.Error(t, err, "negative quota must not become a balance")
	_, _, err = parseNewAPIQuota([]byte(`{"success":false,"message":"synthetic provider detail"}`), nil)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "synthetic provider detail")
}

func TestChannelCheckinSiteAdapterChecksBoundNewAPIAndKeepsClaimSingleShot(t *testing.T) {
	var requests []struct {
		method string
		path   string
		auth   string
		userID string
		body   string
	}
	claimCount := 0
	claimSucceeded := false
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				var body string
				if request.Body != nil {
					encoded, readErr := io.ReadAll(request.Body)
					require.NoError(t, readErr)
					body = string(encoded)
				}
				requests = append(requests, struct {
					method string
					path   string
					auth   string
					userID string
					body   string
				}{request.Method, request.URL.Path, request.Header.Get("Authorization"), request.Header.Get("New-Api-User"), body})
				switch request.Method + " " + request.URL.Path {
				case "GET /api/user/checkin":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"enabled":true,"stats":{"checked_in_today":`+strconv.FormatBool(claimSucceeded)+`,"records":[]}}}`), nil
				case "GET /subpath/api/user/checkin":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"enabled":true,"stats":{"checked_in_today":`+strconv.FormatBool(claimSucceeded)+`,"records":[]}}}`), nil
				case "GET /subpath/api/user/self":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota":0}}`), nil
				case "GET /subpath/api/status":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota_per_unit":500000}}`), nil
				case "POST /subpath/api/user/checkin":
					claimCount++
					claimSucceeded = true
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota_awarded":250000,"checkin_date":"2026-12-16"}}`), nil
				case "GET /api/user/self":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota":0}}`), nil
				case "GET /api/status":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota_per_unit":500000}}`), nil
				case "POST /api/user/checkin":
					claimCount++
					claimSucceeded = true
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota_awarded":250000,"checkin_date":"2026-12-16"}}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{"success":false}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-newapi-access", UserID: "42"}, nil
		},
	}
	target := ChannelCheckinTarget{ChannelID: 8, SiteType: "newapi", AccountID: 27, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid/subpath"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	assert.True(t, status.Eligible)
	assert.Equal(t, "USD", status.BalanceUnit)
	assert.Equal(t, channelCheckinFloat(0), status.Balance)

	status, err = adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	final, err := adapter.SubmitReserved(t.Context(), target, "2026-12-16", status)
	require.NoError(t, err, final)
	assert.Equal(t, 1, claimCount)
	assert.Len(t, requests, 10, "preflight and confirmation reads surround exactly one claim")
	for _, request := range requests {
		assert.Equal(t, "Bearer synthetic-newapi-access", request.auth)
		assert.Equal(t, "42", request.userID)
		assert.NotContains(t, request.path, "login")
	}
	assert.Equal(t, "POST", requests[6].method)
	assert.Equal(t, "/subpath/api/user/checkin", requests[6].path)
	assert.Equal(t, "{}", requests[6].body)
}

func TestChannelCheckinSiteAdapterRequiresHumanForStatusChallenge(t *testing.T) {
	claimCount := 0
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				if request.Method == http.MethodPost {
					claimCount++
				}
				return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"enabled":true,"captcha_enabled":true,"stats":{"checked_in_today":false}}}`), nil
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-token", UserID: "42"}, nil
		},
	}
	target := ChannelCheckinTarget{ChannelID: 2, SiteType: "newapi", AccountID: 4, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	assert.True(t, status.RequiresHuman)
	assert.False(t, status.Eligible)
	status, err = adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	_, err = adapter.SubmitReserved(t.Context(), target, "2026-12-16", status)
	assert.ErrorIs(t, err, ErrChannelCheckinRequiresHuman)
	assert.Zero(t, claimCount)
}

func TestChannelCheckinSiteAdapterUsesSub2APISafeReadVariant(t *testing.T) {
	var paths []string
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				paths = append(paths, request.URL.Path)
				if request.URL.Path == "/api/checkin/status" {
					return channelCheckinResponse(http.StatusNotFound, `{"message":"synthetic route absent"}`), nil
				}
				return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"enabled":true,"checked_in_today":false,"balance":"11","balance_unit":"credits","check_in_date":"2026-12-16"}}`), nil
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-sub2api-access"}, nil
		},
	}
	target := ChannelCheckinTarget{ChannelID: 3, SiteType: "sub2api", AccountID: 5, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}
	status, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	assert.True(t, status.Eligible)
	assert.Equal(t, "credits", status.BalanceUnit)
	assert.Equal(t, []string{"/api/checkin/status", "/api/v1/check-in/status"}, paths)
}

func TestChannelCheckinSiteAdapterMapsClaimChallengeToHumanWithoutRetry(t *testing.T) {
	postCount := 0
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				if request.Method == http.MethodPost {
					postCount++
					return channelCheckinResponse(http.StatusBadRequest, `{"success":false,"message":"Turnstile verification required"}`), nil
				}
				if request.URL.Path == "/api/user/checkin" {
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"enabled":true,"stats":{"checked_in_today":false}}}`), nil
				}
				if request.URL.Path == "/api/status" {
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota_per_unit":500000}}`), nil
				}
				return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota":100}}`), nil
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-token", UserID: "42"}, nil
		},
	}
	target := ChannelCheckinTarget{ChannelID: 1, SiteType: "newapi", AccountID: 2, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	_, err = adapter.SubmitReserved(t.Context(), target, "2026-12-16", status)
	require.ErrorIs(t, err, ErrChannelCheckinRequiresHuman)
	assert.Equal(t, 1, postCount, "an interactive challenge is never retried or bypassed")
	assert.NotContains(t, err.Error(), "Turnstile")
}

func TestChannelCheckinSiteAdapterFailsClosedForBindingMismatchAndCanceledContext(t *testing.T) {
	called := false
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(*http.Request) (*http.Response, error) {
				called = true
				return channelCheckinResponse(http.StatusOK, `{}`), nil
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return errors.New("synthetic binding mismatch") },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-token"}, nil
		},
	}
	target := ChannelCheckinTarget{ChannelID: 7, SiteType: "newapi", AccountID: 9, BindingID: "old-binding", SiteURL: "https://site.example.invalid"}
	_, err := adapter.CheckStatus(t.Context(), target)
	require.Error(t, err)
	assert.False(t, called)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = adapter.CheckStatus(ctx, target)
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, called)
}

type channelCheckinSiteSynthetic struct {
	mu       sync.Mutex
	writeErr error
	calls    []string
	base     string
	now      time.Time
}

func (site *channelCheckinSiteSynthetic) record(call string) {
	site.mu.Lock()
	defer site.mu.Unlock()
	site.calls = append(site.calls, call)
}

func (site *channelCheckinSiteSynthetic) recorded() []string {
	site.mu.Lock()
	defer site.mu.Unlock()
	return slices.Clone(site.calls)
}

func channelCheckinSiteSyntheticSession(t *testing.T, site *channelCheckinSiteSynthetic) channelCheckinSessionSource {
	return channelCheckinSessionSource{
		Load: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-expired", RefreshToken: "synthetic-refresh-1", ExpiresAt: site.now.Add(-time.Minute).Unix()}, nil
		},
		Save: func(context.Context, ChannelCheckinTarget, channelCheckinSession) error {
			site.record("save")
			site.mu.Lock()
			defer site.mu.Unlock()
			return site.writeErr
		},
	}
}

func TestChannelCheckinSiteAdapterRenewsWithRefreshTokenAndPersistsRotation(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	var received []string
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch request.Method + " " + request.URL.Path {
				case "POST /api/v1/auth/refresh":
					body, _ := io.ReadAll(request.Body)
					received = append(received, string(body))
					return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"access_token":"synthetic-access-2","refresh_token":"synthetic-refresh-2","expires_in":3600}}`), nil
				case "GET /api/checkin/status":
					if request.Header.Get("Authorization") != "Bearer synthetic-access-2" {
						return channelCheckinResponse(http.StatusUnauthorized, `{"message":"unauthorized"}`), nil
					}
					return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"enabled":true,"checked_in":false,"can_checkin":true,"balance":"3","period_key":"2027-01-15"}}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession:    channelCheckinSiteSyntheticSession(t, site).Load,
		saveSession:    channelCheckinSiteSyntheticSession(t, site).Save,
		nowFunc:        func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 4, SiteType: "sub2api", AccountID: 6, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	assert.Equal(t, "eligible", status.Result)
	assert.Equal(t, []string{`{"refresh_token":"synthetic-refresh-1"}`}, received, "refresh sends the stored refresh token")
	assert.Equal(t, []string{"save"}, site.recorded(), "the rotated token pair is written back once")
}

func TestChannelCheckinSiteAdapterFallsBackToPasswordLoginWithTOTP(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	var twoFactorCode string
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch request.Method + " " + request.URL.Path {
				case "POST /api/v1/auth/refresh":
					return channelCheckinResponse(http.StatusUnauthorized, `{"code":401,"message":"refresh token expired"}`), nil
				case "POST /api/v1/auth/login":
					body, _ := io.ReadAll(request.Body)
					assert.Equal(t, `{"email":"synthetic@example.invalid","password":"synthetic-password"}`, string(body))
					return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"requires_2fa":true,"temp_token":"synthetic-temp"}}`), nil
				case "POST /api/v1/auth/login/2fa":
					var payload struct {
						TempToken string `json:"temp_token"`
						TOTPCode  string `json:"totp_code"`
					}
					body, _ := io.ReadAll(request.Body)
					require.NoError(t, common.Unmarshal(body, &payload))
					assert.Equal(t, "synthetic-temp", payload.TempToken)
					twoFactorCode = payload.TOTPCode
					return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"access_token":"synthetic-access","refresh_token":"synthetic-refresh-new","expires_in":3600}}`), nil
				case "GET /api/checkin/status":
					assert.Equal(t, "Bearer synthetic-access", request.Header.Get("Authorization"))
					return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"enabled":true,"checked_in":true,"can_checkin":false,"balance":"3","period_key":"2027-01-15"}}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-expired", RefreshToken: "synthetic-refresh-1", ExpiresAt: site.now.Add(-time.Minute).Unix(),
				Username: "synthetic@example.invalid", Password: "synthetic-password", TOTP: "JBSWY3DPEHPK3PXP"}, nil
		},
		saveSession: channelCheckinSiteSyntheticSession(t, site).Save,
		nowFunc:     func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 4, SiteType: "sub2api", AccountID: 6, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	assert.Equal(t, "checked_in", status.Result)
	assert.Equal(t, "309848", twoFactorCode, "RFC 6238 code for the fixed clock")
	assert.Equal(t, []string{"save"}, site.recorded())
}

func TestChannelCheckinSiteAdapterNewAPIRefreshRenewsExpiredAccessToken(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch request.Method + " " + request.URL.Path {
				case "POST /api/user/auth/refresh":
					assert.Equal(t, "synthetic-refresh-1", request.Header.Get("X-Auth-Session"))
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"access_token":"synthetic-access-2","access_expires_at":1800003600,"session":{"sid":"synthetic-refresh-1"},"user":{"id":42}}}`), nil
				case "GET /api/user/checkin":
					assert.Equal(t, "Bearer synthetic-access-2", request.Header.Get("Authorization"))
					assert.Equal(t, "42", request.Header.Get("New-Api-User"))
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"enabled":true,"stats":{"checked_in_today":false}}}`), nil
				case "GET /api/user/self":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota":0}}`), nil
				case "GET /api/status":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota_per_unit":500000}}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-expired", RefreshToken: "synthetic-refresh-1", SessionID: "synthetic-refresh-1", UserID: "42", ExpiresAt: site.now.Add(-time.Minute).Unix()}, nil
		},
		saveSession: channelCheckinSiteSyntheticSession(t, site).Save,
		nowFunc:     func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 8, SiteType: "newapi", AccountID: 27, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	assert.True(t, status.Eligible)
	assert.Equal(t, []string{"save"}, site.recorded())
}

func TestChannelCheckinSiteAdapterStopsAtHumanChallengeDuringRenewal(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	loginCount := 0
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch request.Method + " " + request.URL.Path {
				case "POST /api/v1/auth/refresh":
					return channelCheckinResponse(http.StatusUnauthorized, `{"code":401}`), nil
				case "POST /api/v1/auth/login":
					loginCount++
					return channelCheckinResponse(http.StatusForbidden, `{"code":403,"message":"Turnstile verification required"}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-expired", RefreshToken: "synthetic-refresh-1", ExpiresAt: site.now.Add(-time.Minute).Unix(),
				Username: "synthetic@example.invalid", Password: "synthetic-password"}, nil
		},
		saveSession: channelCheckinSiteSyntheticSession(t, site).Save,
		nowFunc:     func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 4, SiteType: "sub2api", AccountID: 6, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.ErrorIs(t, err, ErrChannelCheckinRequiresHuman)
	assert.True(t, status.RequiresHuman)
	assert.Equal(t, "requires_human", status.Result)
	assert.Equal(t, 1, loginCount, "a human challenge is never retried or bypassed")
	assert.Empty(t, site.recorded(), "a failed renewal never writes credentials")
}

func TestChannelCheckinSiteAdapterStopsAtHumanChallengeWhileTokenStillValid(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch request.Method + " " + request.URL.Path {
				case "POST /api/v1/auth/refresh":
					return channelCheckinResponse(http.StatusUnauthorized, `{"code":401}`), nil
				case "POST /api/v1/auth/login":
					return channelCheckinResponse(http.StatusForbidden, `{"code":403,"message":"Turnstile verification required"}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			// The access token is still inside the renewal window, so the old
			// token could keep working; a human challenge must still stop here.
			return channelCheckinSession{AccessToken: "synthetic-access", RefreshToken: "synthetic-refresh-1", ExpiresAt: site.now.Add(30 * time.Second).Unix(),
				Username: "synthetic@example.invalid", Password: "synthetic-password"}, nil
		},
		saveSession: channelCheckinSiteSyntheticSession(t, site).Save,
		nowFunc:     func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 4, SiteType: "sub2api", AccountID: 6, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.ErrorIs(t, err, ErrChannelCheckinRequiresHuman)
	assert.True(t, status.RequiresHuman)
	assert.Equal(t, "requires_human", status.Result)
	assert.Empty(t, site.recorded(), "a human challenge never writes credentials")
}

func TestChannelCheckinSiteAdapterKeepsValidTokenOnTemporaryRenewalFailure(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				if request.Method+" "+request.URL.Path == "POST /api/v1/auth/refresh" {
					return channelCheckinResponse(http.StatusServiceUnavailable, `{"code":503}`), nil
				}
				return channelCheckinResponse(http.StatusNotFound, `{}`), nil
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-access", RefreshToken: "synthetic-refresh-1", ExpiresAt: site.now.Add(30 * time.Second).Unix(),
				Username: "synthetic@example.invalid", Password: "synthetic-password"}, nil
		},
		saveSession: channelCheckinSiteSyntheticSession(t, site).Save,
		nowFunc:     func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 4, SiteType: "sub2api", AccountID: 6, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	_, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err, "a temporary renewal failure keeps the still-valid token")
}

func TestChannelCheckinSiteAdapterNewAPIUnauthorizedIsNotHuman(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		want      error
		wantHuman bool
	}{
		{name: "unauthorized", status: http.StatusUnauthorized, body: `{"success":false,"message":"unauthorized"}`, want: ErrChannelCheckinCredentialExpired},
		{name: "unavailable", status: http.StatusServiceUnavailable, body: `{"success":false,"message":"unavailable"}`, want: ErrChannelCheckinSiteRequest},
		{
			name: "human challenge", status: http.StatusForbidden, body: `{"success":false,"message":"Turnstile verification required"}`,
			want: ErrChannelCheckinRequiresHuman, wantHuman: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
			adapter := &channelCheckinSiteAdapter{
				clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
					return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
						return channelCheckinResponse(tc.status, tc.body), nil
					}))
				},
				validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
				validateURL:    func(string) error { return nil },
				loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
					return channelCheckinSession{AccessToken: "synthetic-access", UserID: "42", ExpiresAt: site.now.Add(time.Hour).Unix()}, nil
				},
				saveSession: channelCheckinSiteSyntheticSession(t, site).Save,
				nowFunc:     func() time.Time { return site.now },
			}
			target := ChannelCheckinTarget{ChannelID: 8, SiteType: "newapi", AccountID: 27, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

			status, err := adapter.CheckStatus(t.Context(), target)
			if tc.wantHuman {
				require.ErrorIs(t, err, tc.want)
				assert.True(t, status.RequiresHuman)
				assert.Equal(t, ChannelCheckinResultRequiresHuman, status.Result)
				return
			}
			require.ErrorIs(t, err, tc.want)
			assert.False(t, status.RequiresHuman, "only an explicit human challenge is requires_human")
		})
	}
}

func TestChannelCheckinSiteAdapterSerializesRenewalPerAccount(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	var mu sync.Mutex
	refreshCount := 0
	firstRefreshEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	var sessionMu sync.Mutex
	saved := channelCheckinSession{AccessToken: "synthetic-expired", RefreshToken: "synthetic-refresh-1", ExpiresAt: site.now.Add(-time.Minute).Unix()}
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				if request.Method+" "+request.URL.Path == "POST /api/v1/auth/refresh" {
					mu.Lock()
					refreshCount++
					count := refreshCount
					mu.Unlock()
					if count == 1 {
						close(firstRefreshEntered)
						<-releaseFirst
						return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"access_token":"synthetic-access-2","refresh_token":"synthetic-refresh-2","expires_in":3600}}`), nil
					}
					return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"access_token":"synthetic-access-3","refresh_token":"synthetic-refresh-3","expires_in":3600}}`), nil
				}
				return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"enabled":true,"checked_in":false,"can_checkin":true}}`), nil
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			sessionMu.Lock()
			defer sessionMu.Unlock()
			return saved, nil
		},
		saveSession: func(_ context.Context, _ ChannelCheckinTarget, session channelCheckinSession) error {
			sessionMu.Lock()
			saved = session
			sessionMu.Unlock()
			return nil
		},
		nowFunc: func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 4, SiteType: "sub2api", AccountID: 6, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	errs := make(chan error, 2)
	go func() {
		_, err := adapter.CheckStatus(t.Context(), target)
		errs <- err
	}()
	<-firstRefreshEntered
	go func() {
		_, err := adapter.CheckStatus(t.Context(), target)
		errs <- err
	}()
	select {
	case <-time.After(100 * time.Millisecond):
	case <-errs:
		t.Fatal("second renewal overlapped the first one for the same account")
	}
	close(releaseFirst)
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	assert.Equal(t, 1, refreshCount, "with the rotated token persisted, the second call must not refresh again")
}

func TestChannelCheckinSiteAdapterAppliesBoundEgressToEverySiteRequest(t *testing.T) {
	requests := 0
	adapter := &channelCheckinSiteAdapter{
		clientFactory: nil,
		client: func() *http.Client {
			client, err := clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				requests++
				return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"enabled":true,"checked_in":false,"can_checkin":true}}`), nil
			}))
			require.NoError(t, err)
			return client
		}(),
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		egress: func(context.Context, ChannelCheckinTarget) (*model.Proxy, error) {
			return &model.Proxy{Id: 3, Protocol: "socks5", Host: "127.0.0.1", Port: 1}, nil
		},
		loadSession: channelCheckinSiteSyntheticSession(t, &channelCheckinSiteSynthetic{now: time.Now()}).Load,
	}
	target := ChannelCheckinTarget{ChannelID: 4, SiteType: "sub2api", AccountID: 6, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}
	_, _ = adapter.CheckStatus(t.Context(), target)
	assert.Zero(t, requests, "an unavailable egress fails closed without a direct connection")

	adapter.egress = func(context.Context, ChannelCheckinTarget) (*model.Proxy, error) {
		return nil, errors.New("synthetic egress lookup failure")
	}
	_, err := adapter.CheckStatus(t.Context(), target)
	require.ErrorIs(t, err, ErrChannelCheckinSiteRequest)
	assert.Zero(t, requests)
}

func TestChannelCheckinSessionFromCredentialsUsesGatewayFieldNames(t *testing.T) {
	values := map[string]common.RawMessage{
		AccountCredentialSiteURL:      []byte(`"https://site.example.invalid"`),
		AccountCredentialUsername:     []byte(`"synthetic@example.invalid"`),
		AccountCredentialEmail:        []byte(`"synthetic@example.invalid"`),
		AccountCredentialUserID:       []byte(`"42"`),
		AccountCredentialPassword:     []byte(`"synthetic-password"`),
		AccountCredentialAccessToken:  []byte(`"synthetic-access"`),
		AccountCredentialRefreshToken: []byte(`"synthetic-refresh"`),
		AccountCredentialTOTP:         []byte(`"otpauth://totp/x?secret=jbswy3dpehpk3pxp"`),
		AccountCredentialAuthMode:     []byte(`"password"`),
		"expires_at":                  []byte(`"1800003600"`),
	}
	session, err := channelCheckinSessionFromCredentials("newapi", values)
	require.NoError(t, err)
	assert.Equal(t, "synthetic-access", session.AccessToken)
	assert.Equal(t, "synthetic-refresh", session.RefreshToken)
	assert.Equal(t, "42", session.UserID)
	assert.Equal(t, "synthetic@example.invalid", session.Username)
	assert.Equal(t, "synthetic@example.invalid", session.Email)
	assert.Equal(t, "synthetic-password", session.Password)
	assert.Equal(t, "JBSWY3DPEHPK3PXP", session.TOTP)
	assert.Equal(t, int64(1800003600), session.ExpiresAt)
}

func TestChannelCheckinSiteAdapterNewAPIRenewsAndRetriesAfter401(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	var paths []string
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				paths = append(paths, request.Method+" "+request.URL.Path+" "+request.Header.Get("Authorization"))
				switch request.Method + " " + request.URL.Path {
				case "GET /api/user/checkin":
					if request.Header.Get("Authorization") == "Bearer synthetic-revoked" {
						return channelCheckinResponse(http.StatusUnauthorized, `{"success":false,"message":"unauthorized"}`), nil
					}
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"enabled":true,"stats":{"checked_in_today":false}}}`), nil
				case "POST /api/user/auth/refresh":
					if request.Header.Get("X-Auth-Session") != "synthetic-sid" {
						return channelCheckinResponse(http.StatusUnauthorized, `{"success":false}`), nil
					}
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"access_token":"synthetic-renewed","access_expires_at":1800003600,"session":{"sid":"synthetic-sid"},"user":{"id":"42"}}}`), nil
				case "GET /api/user/self":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota":0}}`), nil
				case "GET /api/status":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota_per_unit":500000}}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-revoked", RefreshToken: "synthetic-refresh", SessionID: "synthetic-sid", UserID: "42", ExpiresAt: site.now.Add(time.Hour).Unix()}, nil
		},
		saveSession: channelCheckinSiteSyntheticSession(t, site).Save,
		nowFunc:     func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 8, SiteType: "newapi", AccountID: 27, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	assert.True(t, status.Eligible)
	require.NotEmpty(t, paths)
	assert.Equal(t, "GET /api/user/checkin Bearer synthetic-revoked", paths[0], "the first read uses the stored token")
	assert.Equal(t, "POST /api/user/auth/refresh ", paths[1], "a 401 renews with the refresh token before retrying")
	assert.Equal(t, "GET /api/user/checkin Bearer synthetic-renewed", paths[2], "the original read is replayed with the rotated token")
}

func TestChannelCheckinSiteAdapterNewAPI401FallsBackToPasswordLogin(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	var paths []string
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				paths = append(paths, request.Method+" "+request.URL.Path+" "+request.Header.Get("Authorization"))
				switch request.Method + " " + request.URL.Path {
				case "GET /api/user/checkin":
					if request.Header.Get("Authorization") == "Bearer synthetic-revoked" {
						return channelCheckinResponse(http.StatusUnauthorized, `{"success":false,"message":"unauthorized"}`), nil
					}
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"enabled":true,"stats":{"checked_in_today":false}}}`), nil
				case "POST /api/user/auth/refresh":
					return channelCheckinResponse(http.StatusUnauthorized, `{"success":false}`), nil
				case "POST /api/user/login":
					var payload map[string]string
					body, _ := io.ReadAll(request.Body)
					require.NoError(t, common.Unmarshal(body, &payload))
					assert.Equal(t, "synthetic-user", payload["username"])
					assert.Equal(t, "synthetic-password", payload["password"])
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"access_token":"synthetic-logged-in","access_expires_at":1800003600,"user":{"id":"42"}}}`), nil
				case "GET /api/user/self":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota":0}}`), nil
				case "GET /api/status":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota_per_unit":500000}}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-revoked", RefreshToken: "synthetic-refresh", SessionID: "synthetic-sid", UserID: "42", ExpiresAt: site.now.Add(time.Hour).Unix(),
				Username: "synthetic-user", Password: "synthetic-password"}, nil
		},
		saveSession: channelCheckinSiteSyntheticSession(t, site).Save,
		nowFunc:     func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 8, SiteType: "newapi", AccountID: 27, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	assert.True(t, status.Eligible)
	assert.Contains(t, paths, "POST /api/user/auth/refresh ")
	assert.Contains(t, paths, "POST /api/user/login ")
	assert.Contains(t, paths, "GET /api/user/checkin Bearer synthetic-logged-in")
}

func TestChannelCheckinSiteAdapterNewAPI401StopsWhenReloginFails(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch request.Method + " " + request.URL.Path {
				case "GET /api/user/checkin":
					return channelCheckinResponse(http.StatusUnauthorized, `{"success":false,"message":"unauthorized"}`), nil
				default:
					return channelCheckinResponse(http.StatusUnauthorized, `{"success":false}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-revoked", UserID: "42", ExpiresAt: site.now.Add(time.Hour).Unix(),
				Username: "synthetic-user", Password: "wrong-password"}, nil
		},
		saveSession: channelCheckinSiteSyntheticSession(t, site).Save,
		nowFunc:     func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 8, SiteType: "newapi", AccountID: 27, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.Error(t, err, "a failed relogin is a renewal failure, not a success")
	assert.False(t, status.RequiresHuman, "a rejected credential is not a human challenge")
	assert.False(t, errors.Is(err, ErrChannelCheckinRequiresHuman))
}

func TestChannelCheckinSiteAdapterRejectsStaleTokenWhenConflictStillOld(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	refreshCalls := 0
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				if request.Method+" "+request.URL.Path == "POST /api/v1/auth/refresh" {
					refreshCalls++
					return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"access_token":"synthetic-access-2","refresh_token":"synthetic-refresh-2","expires_in":3600}}`), nil
				}
				return channelCheckinResponse(http.StatusNotFound, `{}`), nil
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			// The store still holds the consumed pair: the other writer has not
			// committed yet. The account also has a password, so a second
			// attempt would fall into the password login and succeed.
			return channelCheckinSession{AccessToken: "synthetic-expired", RefreshToken: "synthetic-refresh-1", Username: "synthetic-user", Password: "synthetic-password", ExpiresAt: site.now.Add(-time.Minute).Unix()}, nil
		},
		saveSession: func(context.Context, ChannelCheckinTarget, channelCheckinSession) error {
			return model.ErrAccountConflict
		},
		nowFunc: func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 4, SiteType: "sub2api", AccountID: 6, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	_, err := adapter.CheckStatus(t.Context(), target)
	require.ErrorIs(t, err, ErrChannelCheckinCredential, "the stale pair must not be used again after a conflict")
	assert.False(t, errors.Is(err, ErrChannelCheckinRequiresHuman))
	assert.Equal(t, 1, refreshCalls, "an unchanged stored pair never falls through to a password login")
}

func TestChannelCheckinSiteAdapterKeepsStoredTokenAfterPersistConflict(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	conflict := 0
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch request.Method + " " + request.URL.Path {
				case "POST /api/v1/auth/refresh":
					return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"access_token":"synthetic-access-2","refresh_token":"synthetic-refresh-2","expires_in":3600}}`), nil
				case "GET /api/checkin/status":
					assert.Equal(t, "Bearer synthetic-access-stored", request.Header.Get("Authorization"), "the stored token wins after a conflict")
					return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"enabled":true,"checked_in":false,"can_checkin":true}}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-expired", RefreshToken: "synthetic-refresh-1", ExpiresAt: site.now.Add(-time.Minute).Unix()}, nil
		},
		saveSession: func(_ context.Context, _ ChannelCheckinTarget, _ channelCheckinSession) error {
			conflict++
			// Another node rotated the account first; the store already holds
			// the pair that won, so the compare-and-swap reports a conflict.
			return model.ErrAccountConflict
		},
		nowFunc: func() time.Time { return site.now },
	}
	// On conflict the adapter reloads the stored pair through the same source
	// instead of using the stale copy that lost the compare-and-swap.
	adapter.loadSession = func(_ context.Context, _ ChannelCheckinTarget) (channelCheckinSession, error) {
		if conflict == 0 {
			return channelCheckinSession{AccessToken: "synthetic-expired", RefreshToken: "synthetic-refresh-1", ExpiresAt: site.now.Add(-time.Minute).Unix()}, nil
		}
		return channelCheckinSession{AccessToken: "synthetic-access-stored", RefreshToken: "synthetic-refresh-stored", ExpiresAt: site.now.Add(time.Hour).Unix()}, nil
	}
	target := ChannelCheckinTarget{ChannelID: 4, SiteType: "sub2api", AccountID: 6, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	_, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	assert.Equal(t, 1, conflict, "the writer attempted the store once, then used the stored pair")
}

func TestChannelCheckinSiteAdapterNewAPI401WithTOTP2FAAndSingleRetry(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	var paths []string
	var saved channelCheckinSession
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				paths = append(paths, request.Method+" "+request.URL.Path+" "+request.Header.Get("Authorization"))
				switch request.Method + " " + request.URL.Path {
				case "GET /api/user/checkin":
					if request.Header.Get("Authorization") == "Bearer synthetic-revoked" {
						return channelCheckinResponse(http.StatusUnauthorized, `{"success":false,"message":"unauthorized"}`), nil
					}
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"enabled":true,"stats":{"checked_in_today":false}}}`), nil
				case "POST /api/user/auth/refresh":
					return channelCheckinResponse(http.StatusUnauthorized, `{"success":false}`), nil
				case "GET /api/user/login/encryption-key":
					return channelCheckinResponse(http.StatusNotFound, `{"success":false}`), nil
				case "POST /api/user/login":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"require_verification":true,"flow_token":"synthetic-flow","methods":[{"method":"2fa","available":true}]}}`), nil
				case "POST /api/user/login/verify":
					var payload map[string]string
					body, _ := io.ReadAll(request.Body)
					require.NoError(t, common.Unmarshal(body, &payload))
					assert.Equal(t, "synthetic-flow", payload["flow_token"])
					assert.Equal(t, "2fa", payload["method"])
					assert.Equal(t, "309848", payload["code"], "RFC 6238 code for the fixed clock")
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"access_token":"synthetic-logged-in","access_expires_at":1800003600,"session":{"sid":"synthetic-sid"},"user":{"id":"42"}}}`), nil
				case "GET /api/user/self":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota":0}}`), nil
				case "GET /api/status":
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"quota_per_unit":500000}}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-revoked", RefreshToken: "synthetic-refresh", SessionID: "synthetic-sid", UserID: "42", ExpiresAt: site.now.Add(time.Hour).Unix(),
				Username: "synthetic-user", Password: "synthetic-password", TOTP: "JBSWY3DPEHPK3PXP"}, nil
		},
		saveSession: func(_ context.Context, _ ChannelCheckinTarget, session channelCheckinSession) error {
			saved = session
			return nil
		},
		nowFunc: func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 8, SiteType: "newapi", AccountID: 27, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	assert.True(t, status.Eligible)
	assert.Contains(t, paths, "POST /api/user/login/verify ")
	checkReads := 0
	for _, path := range paths {
		if strings.HasPrefix(path, "GET /api/user/checkin") {
			checkReads++
		}
	}
	assert.Equal(t, 2, checkReads, "the original read is replayed exactly once after the relogin rotates the token")
	replayed := slices.Index(paths, "GET /api/user/checkin Bearer synthetic-logged-in")
	assert.Greater(t, replayed, slices.Index(paths, "POST /api/user/login/verify "), "the replay sends the rotated token after the relogin")
	assert.Equal(t, "synthetic-logged-in", saved.AccessToken, "the rotated session from the password login is persisted")
	assert.Equal(t, "synthetic-sid", saved.SessionID)
}

func TestChannelCheckinSiteAdapterNewAPI401StopsAfterSingleRetryIsRejected(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	checkReads, refreshCalls, loginCalls := 0, 0, 0
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch request.Method + " " + request.URL.Path {
				case "GET /api/user/checkin":
					checkReads++
					return channelCheckinResponse(http.StatusUnauthorized, `{"success":false,"message":"unauthorized"}`), nil
				case "POST /api/user/auth/refresh":
					refreshCalls++
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"access_token":"synthetic-renewed","access_expires_at":1800003600,"session":{"sid":"synthetic-sid"},"user":{"id":"42"}}}`), nil
				case "POST /api/user/login":
					loginCalls++
					return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"access_token":"synthetic-logged-in","access_expires_at":1800003600}}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-revoked", RefreshToken: "synthetic-refresh", SessionID: "synthetic-sid", UserID: "42", ExpiresAt: site.now.Add(time.Hour).Unix(),
				Username: "synthetic-user", Password: "synthetic-password", TOTP: "JBSWY3DPEHPK3PXP"}, nil
		},
		saveSession: channelCheckinSiteSyntheticSession(t, site).Save,
		nowFunc:     func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 8, SiteType: "newapi", AccountID: 27, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.ErrorIs(t, err, ErrChannelCheckinCredentialExpired)
	assert.False(t, status.RequiresHuman, "a still rejected token is a credential failure, not a human challenge")
	assert.Equal(t, 2, checkReads, "the original read is replayed once and never looped")
	assert.Equal(t, 1, refreshCalls)
	assert.Zero(t, loginCalls, "a rotated token that is already rejected does not fall into a password login")
}

func TestChannelCheckinSiteAdapterNewAPI401HumanChallengeDuringRelogin(t *testing.T) {
	site := &channelCheckinSiteSynthetic{base: "https://site.example.invalid", now: time.Unix(1_800_000_000, 0)}
	loginCalls := 0
	adapter := &channelCheckinSiteAdapter{
		clientFactory: func(ChannelCheckinTarget) (*http.Client, error) {
			return clientWithTransport(channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch request.Method + " " + request.URL.Path {
				case "GET /api/user/checkin":
					return channelCheckinResponse(http.StatusUnauthorized, `{"success":false,"message":"unauthorized"}`), nil
				case "POST /api/user/auth/refresh":
					return channelCheckinResponse(http.StatusUnauthorized, `{"success":false}`), nil
				case "POST /api/user/login":
					loginCalls++
					return channelCheckinResponse(http.StatusForbidden, `{"success":false,"message":"Turnstile verification required"}`), nil
				default:
					return channelCheckinResponse(http.StatusNotFound, `{}`), nil
				}
			}))
		},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-revoked", RefreshToken: "synthetic-refresh", SessionID: "synthetic-sid", UserID: "42", ExpiresAt: site.now.Add(time.Hour).Unix(),
				Username: "synthetic-user", Password: "synthetic-password"}, nil
		},
		saveSession: channelCheckinSiteSyntheticSession(t, site).Save,
		nowFunc:     func() time.Time { return site.now },
	}
	target := ChannelCheckinTarget{ChannelID: 8, SiteType: "newapi", AccountID: 27, BindingID: "synthetic-binding", SiteURL: "https://site.example.invalid"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.ErrorIs(t, err, ErrChannelCheckinRequiresHuman)
	assert.True(t, status.RequiresHuman, "a human challenge during the 401 relogin stays separate from a rejected credential")
	assert.Equal(t, 1, loginCalls)
}
