package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type channelCheckinRoundTripFunc func(*http.Request) (*http.Response, error)

func (roundTrip channelCheckinRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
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
			want:    ChannelCheckinSiteStatus{RequiresHuman: true, Result: "requires_human"},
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
		client: &http.Client{Transport: channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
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
		})},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadCredentials: func(context.Context, ChannelCheckinTarget) (channelCheckinCredentials, error) {
			return channelCheckinCredentials{AccessToken: "synthetic-newapi-access", UserID: "42"}, nil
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
		client: &http.Client{Transport: channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
			if request.Method == http.MethodPost {
				claimCount++
			}
			return channelCheckinResponse(http.StatusOK, `{"success":true,"data":{"enabled":true,"captcha_enabled":true,"stats":{"checked_in_today":false}}}`), nil
		})},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadCredentials: func(context.Context, ChannelCheckinTarget) (channelCheckinCredentials, error) {
			return channelCheckinCredentials{AccessToken: "synthetic-token", UserID: "42"}, nil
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
		client: &http.Client{Transport: channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
			paths = append(paths, request.URL.Path)
			if request.URL.Path == "/api/checkin/status" {
				return channelCheckinResponse(http.StatusNotFound, `{"message":"synthetic route absent"}`), nil
			}
			return channelCheckinResponse(http.StatusOK, `{"code":0,"data":{"enabled":true,"checked_in_today":false,"balance":"11","balance_unit":"credits","check_in_date":"2026-12-16"}}`), nil
		})},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadCredentials: func(context.Context, ChannelCheckinTarget) (channelCheckinCredentials, error) {
			return channelCheckinCredentials{AccessToken: "synthetic-sub2api-access"}, nil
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
		client: &http.Client{Transport: channelCheckinRoundTripFunc(func(request *http.Request) (*http.Response, error) {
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
		})},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadCredentials: func(context.Context, ChannelCheckinTarget) (channelCheckinCredentials, error) {
			return channelCheckinCredentials{AccessToken: "synthetic-token", UserID: "42"}, nil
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
		client: &http.Client{Transport: channelCheckinRoundTripFunc(func(*http.Request) (*http.Response, error) {
			called = true
			return channelCheckinResponse(http.StatusOK, `{}`), nil
		})},
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return errors.New("synthetic binding mismatch") },
		validateURL:    func(string) error { return nil },
		loadCredentials: func(context.Context, ChannelCheckinTarget) (channelCheckinCredentials, error) {
			return channelCheckinCredentials{AccessToken: "synthetic-token"}, nil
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
