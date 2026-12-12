package middleware_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/router"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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

func TestMidjourneyImageRoutesIgnoreBodyAndPreserveResourceProtection(t *testing.T) {
	previousDB := model.DB
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, sqlDB.Close())
		model.DB = previousDB
	})
	require.NoError(t, database.AutoMigrate(&model.Midjourney{}))
	model.DB = database

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	router.SetRelayRouter(engine)
	for _, test := range []struct {
		name          string
		resource      string
		contentLength int64
		wantStatus    int
	}{
		{name: "healthy", contentLength: -1, wantStatus: http.StatusBadRequest},
		{name: "cpu unknown length", resource: "cpu", contentLength: -1, wantStatus: http.StatusBadRequest},
		{name: "cpu declared giant", resource: "cpu", contentLength: 1 << 20, wantStatus: http.StatusBadRequest},
		{name: "memory", resource: "memory", contentLength: -1, wantStatus: http.StatusServiceUnavailable},
		{name: "disk", resource: "disk", contentLength: -1, wantStatus: http.StatusServiceUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			var overload *common.SystemOverload
			if test.resource != "" {
				overload = &common.SystemOverload{
					Code: "system_" + test.resource + "_overloaded", Resource: test.resource, Usage: 99, Threshold: 90,
				}
			}
			middleware.UseAdmissionOverloadForTest(t, overload)
			for _, path := range []string{"/mj/image/missing", "/fast/mj/image/missing"} {
				t.Run(path, func(t *testing.T) {
					body := &unauthorizedPlaygroundBody{}
					request := httptest.NewRequest(http.MethodGet, path, body)
					request.ContentLength = test.contentLength
					if test.contentLength < 0 {
						request.TransferEncoding = []string{"chunked"}
					}
					response := httptest.NewRecorder()

					engine.ServeHTTP(response, request)

					assert.Equal(t, test.wantStatus, response.Code, response.Body.String())
					assert.Zero(t, body.reads, "public image GET admission must never inspect an attached body")
					assert.False(t, body.closed, "the server still owns the ignored body")
					if test.wantStatus == http.StatusServiceUnavailable {
						assert.Contains(t, response.Body.String(), "system_"+test.resource+"_overloaded")
					} else {
						assert.JSONEq(t, `{"error":"midjourney_task_not_found"}`, response.Body.String(), "the image route remains public and reaches the task lookup")
					}
				})
			}
		})
	}
}
