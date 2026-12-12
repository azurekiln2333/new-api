package common

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"

	"github.com/gin-gonic/gin"
)

type siteReviewTransport struct{ next http.RoundTripper }

// SiteReviewTransport preserves ordinary transports and applies review bounds
// at every HTTP dispatch, including requests made through provider SDKs.
func SiteReviewTransport(next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return siteReviewTransport{next: next}
}

func (t siteReviewTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	call := SiteReviewFrom(request.Context())
	if call == nil {
		return t.next.RoundTrip(request)
	}
	if request.Method != http.MethodPost {
		return nil, ErrSiteReviewAttemptLimit
	}
	if err := call.ClaimDispatch(); err != nil {
		return nil, err
	}
	request = request.Clone(request.Context())
	request.GetBody = nil
	request.Header.Del("Idempotency-Key")
	request.Header.Del("X-Idempotency-Key")
	response, err := t.next.RoundTrip(request)
	if err != nil {
		call.SetFailure("transport")
		return response, err
	}
	if response != nil && response.Body != nil {
		response.Body = &siteReviewBody{ReadCloser: response.Body, remaining: 64 << 10, call: call}
	}
	return response, nil
}

type siteReviewBody struct {
	io.ReadCloser
	remaining int
	call      *SiteReviewCall
}

func (b *siteReviewBody) Read(buffer []byte) (int, error) {
	if len(buffer) == 0 {
		return 0, nil
	}
	n, err := b.ReadCloser.Read(buffer[:min(len(buffer), b.remaining+1)])
	if n > b.remaining {
		b.call.SetFailure("too_long")
		_ = b.ReadCloser.Close()
		return 0, ErrSiteReviewResponseTooLarge
	}
	b.remaining -= n
	return n, err
}

type siteReviewContextKey struct{}

// SiteReviewCall is server-created state. No HTTP header, token, model or body
// field is consulted to establish it. The attempt counter follows the context
// through channel, adaptor and HTTP-client retries.
type SiteReviewCall struct {
	SourceRequestID string
	Model           string
	dispatches      atomic.Int32
	admit           func() error
	failure         atomic.Pointer[string]
}

var ErrSiteReviewAttemptLimit = errors.New("site review upstream attempt limit reached")
var ErrSiteReviewRateLimited = errors.New("site review actual-call rate limit reached")
var ErrSiteReviewResponseTooLarge = errors.New("site review response exceeds limit")

type siteReviewAdmissionKey struct{}

// WithSiteReviewAdmission binds host-owned actual-dispatch authorization. It
// never comes from client headers, body fields or plugin arguments.
func WithSiteReviewAdmission(ctx context.Context, admit func() error) context.Context {
	return context.WithValue(ctx, siteReviewAdmissionKey{}, admit)
}

type siteReviewRequestContext struct {
	context.Context
	call            *SiteReviewCall
	admit           func() error
	sourceRequestID string
}

// Keep cancellation/deadlines but never inherit a caller's authenticated
// forwarding, session or channel context into the synthetic request.
func (ctx siteReviewRequestContext) Value(key any) any {
	switch key {
	case siteReviewContextKey{}:
		return ctx.call
	case siteReviewAdmissionKey{}:
		return ctx.admit
	case RequestIdKey:
		return ctx.sourceRequestID
	default:
		return nil
	}
}

func WithSiteReviewCall(ctx context.Context, sourceRequestID, model string) context.Context {
	admit, _ := ctx.Value(siteReviewAdmissionKey{}).(func() error)
	call := &SiteReviewCall{SourceRequestID: sourceRequestID, Model: model, admit: admit}
	return siteReviewRequestContext{Context: ctx, call: call, admit: admit, sourceRequestID: sourceRequestID}
}

func SiteReviewFrom(ctx context.Context) *SiteReviewCall {
	if ctx == nil {
		return nil
	}
	if c, ok := ctx.(*gin.Context); ok {
		if c.Request == nil {
			return nil
		}
		ctx = c.Request.Context()
	}
	if call, ok := ctx.Value(siteReviewContextKey{}).(*SiteReviewCall); ok {
		return call
	}
	return nil
}

func IsSiteReview(ctx context.Context) bool { return SiteReviewFrom(ctx) != nil }

// ClaimDispatch is called at the actual outbound transport boundary, not at
// plugin invocation. An ordinary request has no cap here.
func (call *SiteReviewCall) ClaimDispatch() error {
	if call == nil {
		return nil
	}
	if !call.dispatches.CompareAndSwap(0, 1) {
		return ErrSiteReviewAttemptLimit
	}
	if call.admit != nil {
		if err := call.admit(); err != nil {
			call.SetFailure("rate_limited")
			return ErrSiteReviewRateLimited
		}
	}
	return nil
}

func (call *SiteReviewCall) SetFailure(class string) {
	if call != nil {
		call.failure.CompareAndSwap(nil, &class)
	}
}

func (call *SiteReviewCall) Failure() string {
	if call != nil {
		if value := call.failure.Load(); value != nil {
			return *value
		}
	}
	return ""
}
