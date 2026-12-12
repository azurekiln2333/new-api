package middleware_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/router"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type unauthorizedPlaygroundBody struct {
	reads  int
	closed bool
}

func (b *unauthorizedPlaygroundBody) Read([]byte) (int, error) {
	b.reads++
	return 0, errors.New("unauthorized request body must not be read")
}

func (b *unauthorizedPlaygroundBody) Close() error {
	b.closed = true
	return nil
}

func TestPlaygroundChannelRoutesRejectAnonymousBeforeAdmissionReadsBody(t *testing.T) {
	middleware.UseAdmissionOverloadForTest(t, &common.SystemOverload{
		Code: "system_cpu_overloaded", Resource: "cpu", Usage: 99, Threshold: 90,
	})
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	router.SetRelayRouter(engine)

	for _, path := range []string{"/pg/channels", "/pg/channels/options", "/pg/channels/selected"} {
		t.Run(path, func(t *testing.T) {
			body := &unauthorizedPlaygroundBody{}
			request := httptest.NewRequest(http.MethodGet, path, body)
			request.ContentLength = -1
			request.TransferEncoding = []string{"chunked"}
			response := httptest.NewRecorder()

			engine.ServeHTTP(response, request)

			assert.Equal(t, http.StatusUnauthorized, response.Code, response.Body.String())
			assert.Zero(t, body.reads, "anonymous requests must not trigger an admission body read")
			assert.False(t, body.closed, "authentication leaves the server-owned body untouched")
		})
	}
}
