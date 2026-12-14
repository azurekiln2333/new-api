package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
	"gorm.io/gorm"
)

type firstByteTestTransport func(*http.Request) (*http.Response, error)

func (f firstByteTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type firstByteTestBody struct {
	read   func([]byte) (int, error)
	closed bool
}

func (b *firstByteTestBody) Read(p []byte) (int, error) { return b.read(p) }
func (b *firstByteTestBody) Close() error {
	b.closed = true
	return nil
}

func TestSiteReviewTransportCapsActualSDKDispatchAndResponse(t *testing.T) {
	initDefaultHTTPClientFixture(t)
	zero := 0
	settings := dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1, UpstreamFirstByteTimeoutSeconds: &zero}
	cached, err := GetRelayHttpClientWithProxySettings("", settings)
	require.NoError(t, err)
	originalTransport := cached.Transport
	t.Cleanup(func() { cached.Transport = originalTransport })
	for _, tc := range []struct {
		name         string
		status, size int
	}{
		{"SDK retryable error", http.StatusServiceUnavailable, 2},
		{"response at byte bound", http.StatusOK, 64 << 10},
		{"response exceeds byte bound", http.StatusOK, (64 << 10) + 1},
		{"redirect returned without follow-up", http.StatusTemporaryRedirect, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			cached.Transport = firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				assert.Nil(t, request.GetBody, "the underlying HTTP1 transport cannot replay review POSTs")
				assert.Empty(t, request.Header.Get("Idempotency-Key"))
				assert.Empty(t, request.Header.Get("X-Idempotency-Key"))
				return &http.Response{StatusCode: tc.status, Request: request, Header: http.Header{"Content-Type": {"application/json"}, "Location": {"https://other.example/leak"}}, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", tc.size)))}, nil
			})
			admissions := 0
			ctx := common.WithSiteReviewAdmission(t.Context(), func() error { admissions++; return nil })
			ctx = common.WithSiteReviewCall(ctx, "review-source", "review-model")
			client, err := GetRelayHttpClientForContext(ctx, settings)
			require.NoError(t, err)
			assert.NotSame(t, cached, client)
			request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://bedrock.example/model", strings.NewReader(`{}`))
			require.NoError(t, err)
			request.Header.Set("Idempotency-Key", "retry-is-forbidden")
			request.Header.Set("X-Idempotency-Key", "retry-is-forbidden")
			if tc.status == http.StatusServiceUnavailable {
				sdk := bedrockruntime.New(bedrockruntime.Options{Region: "us-east-1", BaseEndpoint: aws.String("https://bedrock.example"),
					Credentials: credentials.NewStaticCredentialsProvider("access", "secret", ""), HTTPClient: client,
					Retryer: retry.NewStandard(func(options *retry.StandardOptions) {
						options.Backoff = retry.BackoffDelayerFunc(func(int, error) (time.Duration, error) { return 0, nil })
					}),
				})
				_, err = sdk.InvokeModel(ctx, &bedrockruntime.InvokeModelInput{ModelId: aws.String("model"), Body: []byte(`{}`), ContentType: aws.String("application/json")})
				require.Error(t, err)
			} else {
				response, err := client.Do(request)
				require.NoError(t, err)
				assert.Equal(t, tc.status, response.StatusCode)
				body, readErr := io.ReadAll(response.Body)
				require.NoError(t, response.Body.Close())
				if tc.size > 64<<10 {
					assert.ErrorIs(t, readErr, common.ErrSiteReviewResponseTooLarge)
					assert.Equal(t, "too_long", common.SiteReviewFrom(ctx).Failure())
				} else {
					require.NoError(t, readErr)
					assert.Len(t, body, tc.size)
				}
			}
			assert.Equal(t, 1, calls, "SDK retries, redirects and a later client share one actual dispatch claim")
			assert.Equal(t, 1, admissions)
			second, err := GetRelayHttpClientForContext(ctx, settings)
			require.NoError(t, err)
			_, err = second.Do(request)
			assert.ErrorIs(t, err, common.ErrSiteReviewAttemptLimit)
			assert.Equal(t, 1, calls)
		})
	}
}

func TestChannelManagementRequestReacquiresCapacityAndKeepsItUntilBodyClose(t *testing.T) {
	setupCapacityRedis(t)
	previousClient := httpClient
	t.Cleanup(func() { httpClient = previousClient })

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		const channelID = 82701
		limited := dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}
		existing, apiErr := AcquireChannelCapacity(ctx, channelID, limited)
		require.Nil(t, apiErr)
		defer existing.Release()
		admission := NewChannelDiagnosticAdmission(ctx, 0)
		defer admission.Close()

		var outbound *http.Request
		var upstreamBody *firstByteTestBody
		cached := &http.Client{Timeout: time.Second, Transport: firstByteTestTransport(func(r *http.Request) (*http.Response, error) {
			outbound = r
			upstreamBody = &firstByteTestBody{read: func([]byte) (int, error) {
				<-r.Context().Done()
				return 0, r.Context().Err()
			}}
			return &http.Response{StatusCode: http.StatusOK, Body: upstreamBody}, nil
		})}
		httpClient = cached
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://before.example/metrics", nil)
		require.NoError(t, err)
		request.Header.Set("Authorization", "Bearer previous-key")

		call := ChannelManagementCall{
			Request: request, Admission: admission, ChannelID: channelID, Timeout: time.Minute,
			Reload: func() (*http.Request, dto.ChannelSettings, error) {
				fresh, err := http.NewRequest(http.MethodGet, "https://after.example/metrics", nil)
				if err == nil {
					fresh.Header.Set("Authorization", "Bearer current-key")
					fresh.Header.Set("Host", "inference.internal")
				}
				return fresh, limited, err
			},
		}
		resp, callErr := DoChannelManagementRequest(call)
		var refusal *types.NewAPIError
		require.ErrorAs(t, callErr, &refusal)
		require.Equal(t, types.ErrorCodeChannelCapacitySaturated, refusal.GetErrorCode())
		require.Nil(t, resp)
		require.Nil(t, outbound, "a lowered cap must be acquired again before sending")
		assert.Equal(t, 1, *ReadChannelConcurrency(ctx, []int{channelID})[channelID].Current)
		existing.Release()
		resp, callErr = DoChannelManagementRequest(call)
		require.NoError(t, callErr)
		require.NotNil(t, resp)
		defer resp.Body.Close()
		assert.Equal(t, "after.example", outbound.URL.Host)
		assert.Equal(t, "Bearer current-key", outbound.Header.Get("Authorization"))
		assert.Equal(t, "inference.internal", outbound.Host)
		assert.Equal(t, 1, *ReadChannelConcurrency(ctx, []int{channelID})[channelID].Current, "headers must not release the slot")

		// The virtual clock advances beyond the cached relay client's timeout.
		<-time.After(2 * time.Second)
		require.NoError(t, outbound.Context().Err(), "the management deadline controls the response lifetime")
		assert.Equal(t, time.Second, cached.Timeout, "management must not mutate the cached client")
		cancel()
		_, err = io.ReadAll(resp.Body)
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, *ReadChannelConcurrency(t.Context(), []int{channelID})[channelID].Current, "the caller still owns body cleanup")
		require.NoError(t, resp.Body.Close())
		require.NoError(t, resp.Body.Close())
		assert.True(t, upstreamBody.closed)
		assert.Zero(t, *ReadChannelConcurrency(t.Context(), []int{channelID})[channelID].Current)
	})
}

func TestChannelManagementRequestRedirectsPreserveHostAndOrigin(t *testing.T) {
	for _, tc := range []struct {
		name     string
		location string
		status   int
		calls    int
	}{
		{name: "same_origin_absolute", location: "https://upstream.example/next", status: http.StatusOK, calls: 2},
		{name: "cross_origin", location: "https://other.example/next", status: http.StatusFound, calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previousClient := httpClient
			t.Cleanup(func() { httpClient = previousClient })
			var requests []*http.Request
			httpClient = &http.Client{Transport: firstByteTestTransport(func(r *http.Request) (*http.Response, error) {
				requests = append(requests, r)
				status := http.StatusOK
				headers := make(http.Header)
				if len(requests) == 1 {
					status = http.StatusFound
					headers.Set("Location", tc.location)
				}
				return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader("ok"))}, nil
			})}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://upstream.example/start", nil)
			require.NoError(t, err)
			req.Header.Set("Host", "virtual.internal")
			req.Header.Set("Authorization", "Bearer channel-key")
			req.Header.Set("X-Channel-Secret", "static-secret")
			resp, err := DoChannelManagementRequest(ChannelManagementCall{Request: req, Timeout: time.Minute})
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, tc.status, resp.StatusCode)
			require.Len(t, requests, tc.calls)
			for _, sent := range requests {
				assert.Equal(t, "upstream.example", sent.URL.Host, "channel credentials must stay on the saved origin")
				assert.Equal(t, "virtual.internal", sent.Host)
				assert.Equal(t, "Bearer channel-key", sent.Header.Get("Authorization"))
				assert.Equal(t, "static-secret", sent.Header.Get("X-Channel-Secret"))
			}
			assert.Equal(t, "virtual.internal", req.Header.Get("Host"), "the original request stays unchanged")
		})
	}
}

func TestChannelManagementRequestDeadlineCleansUpOnSendFailure(t *testing.T) {
	setupCapacityRedis(t)
	previousClient := httpClient
	t.Cleanup(func() { httpClient = previousClient })

	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		const channelID = 82702
		admission := NewChannelDiagnosticAdmission(ctx, 0)
		defer admission.Close()
		var attempted bool
		httpClient = &http.Client{Transport: firstByteTestTransport(func(r *http.Request) (*http.Response, error) {
			attempted = true
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://upstream.example/metrics", nil)
		require.NoError(t, err)
		resp, err := DoChannelManagementRequest(ChannelManagementCall{
			Request: request, Admission: admission, ChannelID: channelID, Timeout: time.Second,
		})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.True(t, attempted)
		assert.Nil(t, resp)
		assert.Zero(t, *ReadChannelConcurrency(ctx, []int{channelID})[channelID].Current)
	})
}

func TestUpstreamFirstByteTimeoutCancelsAndClosesAttempt(t *testing.T) {
	for _, headers := range []bool{false, true} {
		t.Run(fmt.Sprintf("headers=%t", headers), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				parent := context.Background()
				var attemptContext context.Context
				var body *firstByteTestBody
				transport := withUpstreamFirstByteTimeout(firstByteTestTransport(func(req *http.Request) (*http.Response, error) {
					attemptContext = req.Context()
					if !headers {
						<-req.Context().Done()
						return nil, req.Context().Err()
					}
					body = &firstByteTestBody{read: func([]byte) (int, error) {
						<-req.Context().Done()
						return 0, req.Context().Err()
					}}
					return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
				}), 1)
				req := httptest.NewRequest(http.MethodPost, "https://upstream.example", nil).WithContext(parent)
				resp, err := transport.RoundTrip(req)
				require.Error(t, err)
				assert.Nil(t, resp)
				assert.True(t, IsUpstreamFirstByteTimeout(fmt.Errorf("outer: %w", err)))
				gatewayErr := types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
				assert.Equal(t, types.ErrorCodeUpstreamFirstByteTimeout, gatewayErr.GetErrorCode())
				assert.Equal(t, http.StatusGatewayTimeout, gatewayErr.StatusCode)
				assert.False(t, types.IsSkipRetryError(gatewayErr))
				assert.True(t, IsUpstreamFirstByteTimeout(context.Cause(attemptContext)))
				assert.NoError(t, parent.Err())
				if headers {
					assert.True(t, body.closed, "body must close before channel failover")
				}
			})
		})
	}
}

func TestUpstreamFirstBytePreservesPayloadAndLongStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attemptContext context.Context
		payload := strings.NewReader("data: hello\n\ndata: world\n\n")
		body := &firstByteTestBody{read: payload.Read}
		transport := withUpstreamFirstByteTimeout(firstByteTestTransport(func(req *http.Request) (*http.Response, error) {
			attemptContext = req.Context()
			return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
		}), 1)
		resp, err := transport.RoundTrip(httptest.NewRequest(http.MethodPost, "https://upstream.example", nil))
		require.NoError(t, err)
		assert.EqualValues(t, 1, payload.Size()-int64(payload.Len()), "only one byte may be consumed before the handler")
		// synctest advances a virtual clock; no wall-clock sleep is involved.
		<-time.After(2 * time.Second)
		require.NoError(t, attemptContext.Err(), "productive streams outlive the first-byte deadline")
		data, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.Equal(t, "data: hello\n\ndata: world\n\n", string(data))
		assert.ErrorIs(t, attemptContext.Err(), context.Canceled, "EOF releases the derived context")
		require.NoError(t, resp.Body.Close())
		assert.True(t, body.closed)
	})
}

func TestUpstreamFirstByteCancellationAndDeadlineWinner(t *testing.T) {
	for _, scenario := range []string{"parent before byte", "parent after byte", "close after byte", "deadline before buffered byte"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				parent, cancel := context.WithCancel(context.Background())
				defer cancel()
				var attemptContext context.Context
				var body *firstByteTestBody
				transport := withUpstreamFirstByteTimeout(firstByteTestTransport(func(req *http.Request) (*http.Response, error) {
					attemptContext = req.Context()
					first := true
					body = &firstByteTestBody{read: func(p []byte) (int, error) {
						if scenario == "parent before byte" {
							cancel()
							return 0, req.Context().Err()
						}
						if scenario == "deadline before buffered byte" {
							<-req.Context().Done()
						}
						if first {
							first = false
							p[0] = 'x'
							return 1, nil
						}
						<-req.Context().Done()
						return 0, req.Context().Err()
					}}
					return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
				}), 1)
				resp, err := transport.RoundTrip(httptest.NewRequest(http.MethodPost, "https://upstream.example", nil).WithContext(parent))
				switch scenario {
				case "parent before byte":
					require.ErrorIs(t, err, context.Canceled)
					assert.False(t, IsUpstreamFirstByteTimeout(err))
					assert.Nil(t, resp)
				case "deadline before buffered byte":
					require.Error(t, err)
					assert.True(t, IsUpstreamFirstByteTimeout(err), "expired attempts cannot deliver a late buffered byte")
					assert.Nil(t, resp)
				default:
					require.NoError(t, err)
					if scenario == "parent after byte" {
						cancel()
						_, readErr := io.ReadAll(resp.Body)
						assert.ErrorIs(t, readErr, context.Canceled)
					}
					require.NoError(t, resp.Body.Close())
					assert.ErrorIs(t, attemptContext.Err(), context.Canceled)
				}
				assert.True(t, body.closed)
			})
		})
	}
}

type firstByteTestUpgradeBody struct{ bytes.Buffer }

func (*firstByteTestUpgradeBody) Close() error { return nil }

func TestUpstreamFirstByteEmptyAndUpgradeResponses(t *testing.T) {
	for _, scenario := range []string{"no body", "empty EOF", "upgrade"} {
		t.Run(scenario, func(t *testing.T) {
			var attemptContext context.Context
			var body io.ReadCloser = http.NoBody
			status := http.StatusNoContent
			if scenario == "empty EOF" {
				body = io.NopCloser(strings.NewReader(""))
			} else if scenario == "upgrade" {
				upgrade := &firstByteTestUpgradeBody{}
				_, err := upgrade.WriteString("upgraded payload")
				require.NoError(t, err)
				body, status = upgrade, http.StatusSwitchingProtocols
			}
			transport := withUpstreamFirstByteTimeout(firstByteTestTransport(func(req *http.Request) (*http.Response, error) {
				attemptContext = req.Context()
				return &http.Response{StatusCode: status, Body: body}, nil
			}), 1)
			resp, err := transport.RoundTrip(httptest.NewRequest(http.MethodGet, "https://upstream.example", nil))
			require.NoError(t, err)
			if scenario == "upgrade" {
				assert.Equal(t, "upgraded payload", body.(*firstByteTestUpgradeBody).String(), "101 must not pre-read")
				writer, ok := resp.Body.(io.Writer)
				require.True(t, ok, "upgraded body keeps its write interface")
				_, err := writer.Write([]byte("!"))
				require.NoError(t, err)
				assert.Equal(t, "upgraded payload!", body.(*firstByteTestUpgradeBody).String())
				assert.NoError(t, attemptContext.Err())
			} else {
				data, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				assert.Empty(t, data)
			}
			require.NoError(t, resp.Body.Close())
			assert.ErrorIs(t, attemptContext.Err(), context.Canceled)
		})
	}
	tracker := &closeCountingRoundTripper{}
	client := &http.Client{Transport: withUpstreamFirstByteTimeout(tracker, 1)}
	client.CloseIdleConnections()
	assert.Equal(t, int32(1), tracker.closes.Load())
}

func TestUpstreamFirstByteTimeoutSDKRetries(t *testing.T) {
	for _, timeout := range []bool{true, false} {
		t.Run(fmt.Sprintf("timeout=%t", timeout), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				attempts := 0
				transport := withUpstreamFirstByteTimeout(firstByteTestTransport(func(req *http.Request) (*http.Response, error) {
					attempts++
					if timeout {
						<-req.Context().Done()
						return nil, req.Context().Err()
					}
					status := http.StatusOK
					if attempts == 1 {
						status = http.StatusServiceUnavailable
					}
					return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
				}), 1)
				client := bedrockruntime.New(bedrockruntime.Options{
					Region: "us-east-1", BaseEndpoint: aws.String("https://bedrock.example"),
					Credentials: credentials.NewStaticCredentialsProvider("access", "secret", ""),
					HTTPClient:  &http.Client{Transport: transport},
					Retryer: retry.NewStandard(func(o *retry.StandardOptions) {
						o.Backoff = retry.BackoffDelayerFunc(func(int, error) (time.Duration, error) { return 0, nil })
					}),
				})
				parent := context.Background()
				_, err := client.InvokeModel(parent, &bedrockruntime.InvokeModelInput{ModelId: aws.String("test-model"), Body: []byte(`{}`), ContentType: aws.String("application/json")})
				if timeout {
					require.Error(t, err)
					assert.True(t, IsUpstreamFirstByteTimeout(err), "SDK and url wrappers retain timeout identity")
					var gatewayErr *types.NewAPIError
					require.True(t, errors.As(err, &gatewayErr))
					assert.Equal(t, http.StatusGatewayTimeout, gatewayErr.StatusCode)
					assert.False(t, types.IsSkipRetryError(gatewayErr))
					assert.Equal(t, 1, attempts, "SDK must return to gateway channel selection after one timeout")
				} else {
					require.NoError(t, err)
					assert.Equal(t, 2, attempts, "ordinary SDK transient-error retries remain enabled")
				}
				assert.NoError(t, parent.Err())
			})
		})
	}
}

func TestUpstreamFirstByteTimeoutCacheOverrides(t *testing.T) {
	defaultClient := initDefaultHTTPClientFixture(t)
	previousDB := model.DB
	previousSeconds := model.CurrentRequestPolicy().UpstreamFirstByteTimeoutSeconds
	common.OptionMapRWMutex.Lock()
	previousOptions := common.OptionMap
	common.OptionMap = maps.Clone(previousOptions)
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	common.OptionMapRWMutex.Unlock()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	model.DB = db
	t.Cleanup(func() {
		assert.NoError(t, model.UpdateRequestPolicyOptions(map[string]string{"UpstreamFirstByteTimeoutSeconds": strconv.Itoa(previousSeconds)}))
		model.DB = previousDB
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
		sqlDB, err := db.DB()
		require.NoError(t, err)
		assert.NoError(t, sqlDB.Close())
	})
	require.NoError(t, model.UpdateRequestPolicyOptions(map[string]string{"UpstreamFirstByteTimeoutSeconds": "1"}))
	zero, short, long := 0, 1, 2
	for _, proxy := range []string{"", "http://timeout-proxy.example:8080"} {
		zeroClient, err := GetRelayHttpClientWithProxySettings(proxy, dto.ChannelSettings{UpstreamFirstByteTimeoutSeconds: &zero})
		require.NoError(t, err)
		shortClient, err := GetRelayHttpClientWithProxySettings(proxy, dto.ChannelSettings{UpstreamFirstByteTimeoutSeconds: &short})
		require.NoError(t, err)
		longClient, err := GetRelayHttpClientWithProxySettings(proxy, dto.ChannelSettings{UpstreamFirstByteTimeoutSeconds: &long})
		require.NoError(t, err)
		shortAgain, err := GetRelayHttpClientWithProxySettings(proxy, dto.ChannelSettings{UpstreamFirstByteTimeoutSeconds: &short})
		require.NoError(t, err)
		assert.NotSame(t, zeroClient, shortClient)
		assert.NotSame(t, shortClient, longClient)
		assert.Same(t, shortClient, shortAgain)
		inherited, err := GetRelayHttpClientWithProxySettings(proxy, dto.ChannelSettings{})
		require.NoError(t, err)
		assert.Same(t, shortClient, inherited)
		background, err := GetHttpClientWithProxySettings(proxy, dto.ChannelSettings{UpstreamFirstByteTimeoutSeconds: &long})
		require.NoError(t, err)
		assert.Same(t, zeroClient, background, "channel overrides only apply to generation attempts")
		legacy, err := GetHttpClientWithProxy(proxy)
		require.NoError(t, err)
		assert.Same(t, zeroClient, legacy, "global deadline must not affect polling and discovery")
		if proxy == "" {
			assert.Same(t, defaultClient, zeroClient)
		}
	}
	require.NoError(t, model.UpdateRequestPolicyOptions(map[string]string{"UpstreamFirstByteTimeoutSeconds": "2"}))
	inherited, err := GetRelayHttpClientWithProxySettings("", dto.ChannelSettings{})
	require.NoError(t, err)
	overridden, err := GetRelayHttpClientWithProxySettings("", dto.ChannelSettings{UpstreamFirstByteTimeoutSeconds: &long})
	require.NoError(t, err)
	assert.Same(t, overridden, inherited, "global updates select the current timeout's cached transport")
	disabled, err := GetRelayHttpClientWithProxySettings("", dto.ChannelSettings{UpstreamFirstByteTimeoutSeconds: &zero})
	require.NoError(t, err)
	assert.Same(t, defaultClient, disabled, "explicit zero stays disabled after a global update")
}

func TestUpstreamFirstByteTimeoutOnlyAppliesToRelayClients(t *testing.T) {
	for _, relayAttempt := range []bool{false, true} {
		t.Run(fmt.Sprintf("relay=%t", relayAttempt), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				clientConn, serverConn := net.Pipe()
				t.Cleanup(func() { _ = clientConn.Close(); _ = serverConn.Close() })
				serverDone := make(chan error, 1)
				go func() {
					defer serverConn.Close()
					request, err := http.ReadRequest(bufio.NewReader(serverConn))
					if err == nil {
						_, err = io.Copy(io.Discard, request.Body)
						_ = request.Body.Close()
					}
					if err == nil {
						<-time.After(2 * time.Second)
						_, err = io.WriteString(serverConn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
					}
					serverDone <- err
				}()
				previousTransport := http.DefaultTransport
				http.DefaultTransport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return clientConn, nil }}
				ResetProxyClientCache()
				t.Cleanup(func() {
					http.DefaultTransport = previousTransport
					ResetProxyClientCache()
				})
				timeout := 1
				settings := dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1, UpstreamFirstByteTimeoutSeconds: &timeout}
				selectClient := GetHttpClientWithProxySettings
				if relayAttempt {
					selectClient = GetRelayHttpClientWithProxySettings
				}
				client, err := selectClient("", settings)
				require.NoError(t, err)
				resp, err := client.Get("http://upstream.example/pending")
				if relayAttempt {
					require.Error(t, err)
					assert.True(t, IsUpstreamFirstByteTimeout(err))
					assert.Nil(t, resp)
					assert.Error(t, <-serverDone, "timed-out upstream connection must close")
					return
				}
				require.NoError(t, err, "polling and discovery may wait beyond the generation deadline")
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				assert.Equal(t, "ok", string(body))
				assert.NoError(t, <-serverDone)
			})
		})
	}
}

func withRelayHTTPTransportSettings(t *testing.T) {
	t.Helper()
	prevMaxIdle := common.RelayMaxIdleConns
	prevPerHost := common.RelayMaxIdleConnsPerHost
	prevTimeout := common.RelayIdleConnTimeout
	prevPingIdle, prevPingTimeout := common.RelayHTTP2PingIdleTimeout, common.RelayHTTP2PingTimeout
	common.RelayMaxIdleConns = 500
	common.RelayMaxIdleConnsPerHost = 100
	common.RelayIdleConnTimeout = 90
	common.RelayHTTP2PingIdleTimeout, common.RelayHTTP2PingTimeout = 1, 1
	t.Cleanup(func() {
		common.RelayMaxIdleConns = prevMaxIdle
		common.RelayMaxIdleConnsPerHost = prevPerHost
		common.RelayIdleConnTimeout = prevTimeout
		common.RelayHTTP2PingIdleTimeout, common.RelayHTTP2PingTimeout = prevPingIdle, prevPingTimeout
	})
}

func initDefaultHTTPClientFixture(t *testing.T) *http.Client {
	t.Helper()
	withRelayHTTPTransportSettings(t)
	if httpClient == nil {
		InitHttpClient()
	} else {
		ResetProxyClientCache()
	}
	require.NotNil(t, httpClient)
	t.Cleanup(ResetProxyClientCache)
	return httpClient
}

func TestShardedRoundTripperPerOriginRotation(t *testing.T) {
	s := &shardedRoundTripper{n: 4}
	originA := "https://a.example:443"
	originB := "https://b.example:443"

	gotA := make([]uint32, 0, 8)
	for range 8 {
		gotA = append(gotA, s.pickShard(originA))
	}
	assert.Equal(t, []uint32{0, 1, 2, 3, 0, 1, 2, 3}, gotA)

	gotB := make([]uint32, 0, 4)
	for range 4 {
		gotB = append(gotB, s.pickShard(originB))
	}
	assert.Equal(t, []uint32{0, 1, 2, 3}, gotB, "independent origins must have independent counters")

	var wg sync.WaitGroup
	const workers = 32
	const perWorker = 50
	var badShardCount atomic.Uint32
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for range perWorker {
				idx := s.pickShard(originA)
				if idx >= 4 {
					badShardCount.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, uint32(0), badShardCount.Load())
}

func TestOriginKeyUsesSchemeAndHost(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "HTTPS://Example.COM:8443/path", nil)
	assert.Equal(t, "https://Example.COM:8443", originKey(req))
}

func testTLSClientConfig(t *testing.T, server *httptest.Server) *tls.Config {
	t.Helper()
	pool := x509.NewCertPool()
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	require.True(t, pool.AppendCertsFromPEM(certPEM))
	return &tls.Config{RootCAs: pool}
}

func startHTTP2TLSServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

func drainClose(t *testing.T, resp *http.Response) {
	t.Helper()
	require.NotNil(t, resp)
	_, err := io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
}

func TestAutoOneShardNegotiatesHTTP2SingleConnection(t *testing.T) {
	withRelayHTTPTransportSettings(t)

	var mu sync.Mutex
	addrs := make(map[string]struct{})
	var sawHTTP2 atomic.Bool

	server := startHTTP2TLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		addrs[r.RemoteAddr] = struct{}{}
		mu.Unlock()
		if r.ProtoMajor == 2 {
			sawHTTP2.Store(true)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	client := newHTTPClientWithPolicyAndTLS(defaultHTTPTransportPolicy(), testTLSClientConfig(t, server))
	for range 4 {
		resp, err := client.Get(server.URL)
		require.NoError(t, err)
		assert.Equal(t, 2, resp.ProtoMajor)
		drainClose(t, resp)
	}

	mu.Lock()
	defer mu.Unlock()
	assert.True(t, sawHTTP2.Load())
	assert.Len(t, addrs, 1, "auto+1 must reuse a single HTTP/2 connection")
}

func TestFourShardHTTP2ReusesExactlyFourConnections(t *testing.T) {
	withRelayHTTPTransportSettings(t)

	var mu sync.Mutex
	addrs := make(map[string]struct{})
	var nonHTTP2Count atomic.Uint32

	server := startHTTP2TLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		addrs[r.RemoteAddr] = struct{}{}
		mu.Unlock()
		if r.ProtoMajor != 2 {
			nonHTTP2Count.Add(1)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	policy := HTTPTransportPolicy{Protocol: dto.HTTPProtocolAuto, Shards: 4}
	client := newHTTPClientWithPolicyAndTLS(policy, testTLSClientConfig(t, server))
	for range 8 {
		resp, err := client.Get(server.URL)
		require.NoError(t, err)
		assert.Equal(t, 2, resp.ProtoMajor)
		drainClose(t, resp)
	}

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, uint32(0), nonHTTP2Count.Load())
	assert.Len(t, addrs, 4, "four shards must establish and reuse exactly four connections")
}

func TestForcedHTTP1AgainstHTTP2Server(t *testing.T) {
	withRelayHTTPTransportSettings(t)

	var nonHTTP1Count atomic.Uint32
	server := startHTTP2TLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 1 {
			nonHTTP1Count.Add(1)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	policy := HTTPTransportPolicy{Protocol: dto.HTTPProtocolHTTP1, Shards: 1}
	client := newHTTPClientWithPolicyAndTLS(policy, testTLSClientConfig(t, server))
	resp, err := client.Get(server.URL)
	require.NoError(t, err)
	assert.Equal(t, 1, resp.ProtoMajor)
	drainClose(t, resp)
	assert.Equal(t, uint32(0), nonHTTP1Count.Load())

	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	assert.False(t, transport.DisableKeepAlives)
	assert.False(t, transport.ForceAttemptHTTP2)
	assert.NotNil(t, transport.TLSNextProto)
	assert.Len(t, transport.TLSNextProto, 0)
}

func TestForcedHTTP1ConcurrentDistinctConnections(t *testing.T) {
	withRelayHTTPTransportSettings(t)

	const k = 8
	var mu sync.Mutex
	addrs := make(map[string]struct{})
	arrived := make(chan struct{}, k)
	release := make(chan struct{})
	var nonHTTP1Count atomic.Uint32

	server := startHTTP2TLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		addrs[r.RemoteAddr] = struct{}{}
		mu.Unlock()
		if r.ProtoMajor != 1 {
			nonHTTP1Count.Add(1)
		}
		arrived <- struct{}{}
		<-release
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	policy := HTTPTransportPolicy{Protocol: dto.HTTPProtocolHTTP1, Shards: 1}
	client := newHTTPClientWithPolicyAndTLS(policy, testTLSClientConfig(t, server))

	errCh := make(chan error, k)
	for range k {
		go func() {
			resp, err := client.Get(server.URL)
			if err != nil {
				errCh <- err
				return
			}
			if resp.ProtoMajor != 1 {
				errCh <- fmt.Errorf("expected HTTP/1.x, got %s", resp.Proto)
				_ = resp.Body.Close()
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			errCh <- nil
		}()
	}

	for range k {
		<-arrived
	}
	mu.Lock()
	activeAddrs := len(addrs)
	mu.Unlock()
	close(release)

	for range k {
		require.NoError(t, <-errCh)
	}
	assert.Equal(t, uint32(0), nonHTTP1Count.Load())
	assert.Equal(t, k, activeAddrs, "all HTTP/1.1 handlers active together must use K distinct connections")
}

func TestHTTPClientCachePolicyAndCompatibility(t *testing.T) {
	defaultClient := initDefaultHTTPClientFixture(t)

	compat, err := GetHttpClientWithProxy("")
	require.NoError(t, err)
	aware, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{})
	require.NoError(t, err)
	assert.Same(t, defaultClient, compat)
	assert.Same(t, compat, aware)
	assert.Same(t, GetHttpClient(), aware)

	http1, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1})
	require.NoError(t, err)
	assert.NotSame(t, aware, http1)

	sharded, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{HTTP2ConnectionShards: 4})
	require.NoError(t, err)
	assert.NotSame(t, aware, sharded)
	assert.NotSame(t, http1, sharded)

	proxyA := "http://proxy.example:8080"
	proxyAlias := "http://proxy.example:8080/"
	clientA, err := GetHttpClientWithProxy(proxyA)
	require.NoError(t, err)
	clientAlias, err := GetHttpClientWithProxy(proxyAlias)
	require.NoError(t, err)
	assert.Same(t, clientA, clientAlias, "canonical proxy aliases must share the default policy client")

	proxyHTTP1, err := GetHttpClientWithProxySettings(proxyA, dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1})
	require.NoError(t, err)
	assert.NotSame(t, clientA, proxyHTTP1)

	insecure, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{TLSInsecureSkipVerify: true})
	require.NoError(t, err)
	assert.NotSame(t, aware, insecure, "skip-verify channels must not share the verifying client")
	insecureHTTP1, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1, TLSInsecureSkipVerify: true})
	require.NoError(t, err)
	assert.NotSame(t, http1, insecureHTTP1)
	proxyInsecure, err := GetHttpClientWithProxySettings(proxyA, dto.ChannelSettings{TLSInsecureSkipVerify: true})
	require.NoError(t, err)
	assert.NotSame(t, clientA, proxyInsecure)
}

func TestChannelTLSInsecureSkipVerifyAcceptsUntrustedUpstream(t *testing.T) {
	initDefaultHTTPClientFixture(t)
	upstream := startHTTP2TLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	connectProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		target, err := net.Dial("tcp", r.Host)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer target.Close()
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		go func() { _, _ = io.Copy(target, conn) }()
		_, _ = io.Copy(conn, target)
	}))
	t.Cleanup(connectProxy.Close)

	skip := dto.ChannelSettings{TLSInsecureSkipVerify: true}
	testCases := []struct {
		name      string
		proxy     string
		settings  dto.ChannelSettings
		wantProto int // zero means certificate verification must fail
	}{
		{name: "default direct verifies", settings: dto.ChannelSettings{}},
		{name: "default proxy verifies", proxy: connectProxy.URL, settings: dto.ChannelSettings{}},
		{name: "http1 verifies", settings: dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1}},
		{name: "skip direct", settings: skip, wantProto: 2},
		{name: "skip proxy", proxy: connectProxy.URL, settings: skip, wantProto: 2},
		{name: "skip http1", settings: dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1, TLSInsecureSkipVerify: true}, wantProto: 1},
		{name: "skip sharded", settings: dto.ChannelSettings{HTTP2ConnectionShards: 3, TLSInsecureSkipVerify: true}, wantProto: 2},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client, err := GetHttpClientWithProxySettings(tc.proxy, tc.settings)
			require.NoError(t, err)
			resp, err := client.Get(upstream.URL)
			if tc.wantProto == 0 {
				var verifyErr *tls.CertificateVerificationError
				require.ErrorAs(t, err, &verifyErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantProto, resp.ProtoMajor)
			drainClose(t, resp)
		})
	}
}

func TestHTTPClientCacheConcurrentGetOrCreate(t *testing.T) {
	initDefaultHTTPClientFixture(t)

	proxyURL := "http://concurrent-proxy.example:9090"
	const workers = 32
	results := make([]*http.Client, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		i := i
		go func() {
			defer wg.Done()
			client, err := GetHttpClientWithProxySettings(proxyURL, dto.ChannelSettings{HTTP2ConnectionShards: 3})
			errs[i] = err
			results[i] = client
		}()
	}
	wg.Wait()
	for i := range workers {
		require.NoError(t, errs[i])
	}
	for i := 1; i < workers; i++ {
		assert.Same(t, results[0], results[i])
	}
}

type closeCountingRoundTripper struct {
	closes atomic.Int32
}

func (c *closeCountingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       http.NoBody,
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

func (c *closeCountingRoundTripper) CloseIdleConnections() {
	c.closes.Add(1)
}

func TestShardedRoundTripperCloseIdleConnectionsFansOut(t *testing.T) {
	trackers := []*closeCountingRoundTripper{{}, {}, {}}
	shards := make([]http.RoundTripper, len(trackers))
	for i, tracker := range trackers {
		shards[i] = tracker
	}
	s := &shardedRoundTripper{shards: shards, n: uint32(len(shards))}
	s.CloseIdleConnections()
	for _, tracker := range trackers {
		assert.Equal(t, int32(1), tracker.closes.Load())
	}
}

func TestInvalidateProxyClientClosesAllPolicyVariants(t *testing.T) {
	initDefaultHTTPClientFixture(t)

	proxyURL := "http://invalidate-proxy.example:8080"
	defaultClient, err := GetHttpClientWithProxy(proxyURL)
	require.NoError(t, err)
	http1Client, err := GetHttpClientWithProxySettings(proxyURL, dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1})
	require.NoError(t, err)
	shardedClient, err := GetHttpClientWithProxySettings(proxyURL, dto.ChannelSettings{HTTP2ConnectionShards: 2})
	require.NoError(t, err)
	insecureClient, err := GetHttpClientWithProxySettings(proxyURL, dto.ChannelSettings{TLSInsecureSkipVerify: true})
	require.NoError(t, err)

	InvalidateProxyClient(proxyURL)

	afterDefault, err := GetHttpClientWithProxy(proxyURL)
	require.NoError(t, err)
	afterHTTP1, err := GetHttpClientWithProxySettings(proxyURL, dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1})
	require.NoError(t, err)
	afterSharded, err := GetHttpClientWithProxySettings(proxyURL, dto.ChannelSettings{HTTP2ConnectionShards: 2})
	require.NoError(t, err)
	afterInsecure, err := GetHttpClientWithProxySettings(proxyURL, dto.ChannelSettings{TLSInsecureSkipVerify: true})
	require.NoError(t, err)

	assert.NotSame(t, defaultClient, afterDefault)
	assert.NotSame(t, http1Client, afterHTTP1)
	assert.NotSame(t, shardedClient, afterSharded)
	assert.NotSame(t, insecureClient, afterInsecure)
}

func TestResetProxyClientCacheKeepsDefaultPointerAndRecreatesVariants(t *testing.T) {
	defaultClient := initDefaultHTTPClientFixture(t)

	http1Client, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1})
	require.NoError(t, err)
	shardedClient, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{HTTP2ConnectionShards: 3})
	require.NoError(t, err)
	proxyClient, err := GetHttpClientWithProxy("http://reset-proxy.example:8080")
	require.NoError(t, err)
	insecureClient, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{TLSInsecureSkipVerify: true})
	require.NoError(t, err)

	ResetProxyClientCache()

	assert.Same(t, defaultClient, GetHttpClient(), "default httpClient pointer must stay stable across reset")
	aware, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{})
	require.NoError(t, err)
	assert.Same(t, defaultClient, aware)

	afterHTTP1, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1})
	require.NoError(t, err)
	afterSharded, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{HTTP2ConnectionShards: 3})
	require.NoError(t, err)
	afterProxy, err := GetHttpClientWithProxy("http://reset-proxy.example:8080")
	require.NoError(t, err)
	afterInsecure, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{TLSInsecureSkipVerify: true})
	require.NoError(t, err)
	assert.NotSame(t, http1Client, afterHTTP1)
	assert.NotSame(t, shardedClient, afterSharded)
	assert.NotSame(t, proxyClient, afterProxy)
	assert.NotSame(t, insecureClient, afterInsecure)
}

func TestResetProxyClientCacheClosesDefaultIdlePool(t *testing.T) {
	defaultClient := initDefaultHTTPClientFixture(t)
	tracker := &closeCountingRoundTripper{}
	previousTransport := defaultClient.Transport
	defaultClient.Transport = tracker
	t.Cleanup(func() {
		defaultClient.Transport = previousTransport
	})

	ResetProxyClientCache()

	assert.Same(t, defaultClient, GetHttpClient())
	assert.GreaterOrEqual(t, tracker.closes.Load(), int32(1), "reset must close idle connections on the stable default client")
	aware, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{})
	require.NoError(t, err)
	assert.Same(t, defaultClient, aware)
}

func TestResetProxyClientCacheConcurrentWithGetHttpClient(t *testing.T) {
	initDefaultHTTPClientFixture(t)

	const workers = 64
	var wg sync.WaitGroup
	wg.Add(workers * 2)
	for range workers {
		go func() {
			defer wg.Done()
			_ = GetHttpClient()
		}()
		go func() {
			defer wg.Done()
			ResetProxyClientCache()
		}()
	}
	wg.Wait()
	assert.NotNil(t, GetHttpClient())
	aware, err := GetHttpClientWithProxySettings("", dto.ChannelSettings{})
	require.NoError(t, err)
	assert.Same(t, GetHttpClient(), aware)
}

func TestCloseIdleConnectionsRedialsHTTP2(t *testing.T) {
	withRelayHTTPTransportSettings(t)

	var mu sync.Mutex
	addrs := make([]string, 0, 2)

	server := startHTTP2TLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		addrs = append(addrs, r.RemoteAddr)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	client := newHTTPClientWithPolicyAndTLS(defaultHTTPTransportPolicy(), testTLSClientConfig(t, server))
	resp, err := client.Get(server.URL)
	require.NoError(t, err)
	drainClose(t, resp)

	client.CloseIdleConnections()

	resp, err = client.Get(server.URL)
	require.NoError(t, err)
	drainClose(t, resp)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, addrs, 2)
	assert.NotEqual(t, addrs[0], addrs[1], "after CloseIdleConnections the next request must redial")
}

func TestNormalizeHTTPTransportPolicyClampsWithoutPanic(t *testing.T) {
	assert.Equal(t, defaultHTTPTransportPolicy(), NormalizeHTTPTransportPolicy(dto.ChannelSettings{}))
	assert.Equal(t, HTTPTransportPolicy{Protocol: dto.HTTPProtocolAuto, Shards: 1}, NormalizeHTTPTransportPolicy(dto.ChannelSettings{HTTPProtocol: "AUTO"}))
	assert.Equal(t, HTTPTransportPolicy{Protocol: dto.HTTPProtocolHTTP1, Shards: 1}, NormalizeHTTPTransportPolicy(dto.ChannelSettings{HTTPProtocol: "HTTP1", HTTP2ConnectionShards: 8}))
	assert.Equal(t, HTTPTransportPolicy{Protocol: dto.HTTPProtocolAuto, Shards: 1}, NormalizeHTTPTransportPolicy(dto.ChannelSettings{HTTPProtocol: "http3"}))
	assert.Equal(t, HTTPTransportPolicy{Protocol: dto.HTTPProtocolAuto, Shards: 1}, NormalizeHTTPTransportPolicy(dto.ChannelSettings{HTTP2ConnectionShards: -3}))
	assert.Equal(t, HTTPTransportPolicy{Protocol: dto.HTTPProtocolAuto, Shards: 8}, NormalizeHTTPTransportPolicy(dto.ChannelSettings{HTTP2ConnectionShards: 99}))
}

// serveHTTP2ProbePeer can withhold PING acknowledgements without sending FIN or
// RST, reproducing an upstream connection silently lost by an intermediary.
func serveHTTP2ProbePeer(conn net.Conn, acknowledge bool, pings *atomic.Int32) error {
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	preface := make([]byte, len(http2.ClientPreface))
	if _, err := io.ReadFull(conn, preface); err != nil {
		return err
	}
	if string(preface) != http2.ClientPreface {
		return fmt.Errorf("unexpected HTTP/2 preface: %q", preface)
	}
	framer := http2.NewFramer(conn, conn)
	framer.ReadMetaHeaders = hpack.NewDecoder(4096, nil)
	if err := framer.WriteSettings(); err != nil {
		return err
	}
	var streamID uint32
	for {
		frame, err := framer.ReadFrame()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch frame := frame.(type) {
		case *http2.SettingsFrame:
			if !frame.IsAck() {
				if err := framer.WriteSettingsAck(); err != nil {
					return err
				}
			}
		case *http2.MetaHeadersFrame:
			streamID = frame.StreamID
			var block bytes.Buffer
			if err := hpack.NewEncoder(&block).WriteField(hpack.HeaderField{Name: ":status", Value: "200"}); err != nil {
				return err
			}
			if err := framer.WriteHeaders(http2.HeadersFrameParam{StreamID: streamID, BlockFragment: block.Bytes(), EndHeaders: true}); err != nil {
				return err
			}
			if err := framer.WriteData(streamID, false, []byte("start")); err != nil {
				return err
			}
		case *http2.PingFrame:
			if frame.IsAck() {
				continue
			}
			count := pings.Add(1)
			if acknowledge {
				if err := framer.WritePing(true, frame.Data); err != nil {
					return err
				}
				if count >= 2 && streamID != 0 {
					if err := framer.WriteData(streamID, true, []byte("end")); err != nil {
						return err
					}
					streamID = 0
				}
			}
		}
	}
}

func TestRelayHTTP2HealthCheck(t *testing.T) {
	for _, tc := range []struct {
		name        string
		idleTimeout int
		acknowledge bool
	}{
		{name: "disabled", idleTimeout: 0},
		{name: "healthy slow response", idleTimeout: 1, acknowledge: true},
		{name: "unresponsive connection", idleTimeout: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withRelayHTTPTransportSettings(t)
			common.RelayHTTP2PingIdleTimeout = tc.idleTimeout

			var connections, pings atomic.Int32
			peerErrors := make(chan error, 4)
			server := httptest.NewUnstartedServer(nil)
			server.EnableHTTP2 = true
			server.Config.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){
				"h2": func(_ *http.Server, conn *tls.Conn, _ http.Handler) {
					connection := connections.Add(1)
					acknowledge := tc.acknowledge || connection > 1
					peerErrors <- serveHTTP2ProbePeer(conn, acknowledge, &pings)
				},
			}
			server.StartTLS()
			t.Cleanup(server.Close)
			client := newHTTPClientWithPolicyAndTLS(defaultHTTPTransportPolicy(), testTLSClientConfig(t, server))
			client.Timeout = 7 * time.Second
			if tc.idleTimeout == 0 {
				client.Timeout = 3 * time.Second
			}
			t.Cleanup(client.CloseIdleConnections)

			resp, err := client.Get(server.URL)
			require.NoError(t, err)
			require.Equal(t, 2, resp.ProtoMajor)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, resp.Body.Close())
			if tc.idleTimeout == 0 {
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Zero(t, pings.Load(), "disabled probes must preserve the existing transport behavior")
			} else if tc.acknowledge {
				require.NoError(t, err, "a slow response must survive acknowledged health checks")
				assert.Equal(t, "startend", string(body))
				assert.GreaterOrEqual(t, pings.Load(), int32(2))
				assert.Equal(t, int32(1), connections.Load())
			} else {
				require.ErrorContains(t, err, "http2: client connection lost")
				assert.Equal(t, "start", string(body), "already delivered content must not be replayed")
				assert.Equal(t, int32(1), connections.Load())
				require.NoError(t, <-peerErrors, "the peer must observe the failed connection close")

				resp, err = client.Get(server.URL)
				require.NoError(t, err)
				body, err = io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				assert.Equal(t, "startend", string(body))
				assert.Equal(t, int32(2), connections.Load(), "the next request must establish a fresh connection")
			}
		})
	}
}
