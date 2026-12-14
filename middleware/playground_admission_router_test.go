package middleware_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/router"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/gorilla/websocket"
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

func TestAdmissionQueuedWebSocketControl(t *testing.T) {
	middleware.UseAdmissionOverloadForTest(t, &common.SystemOverload{Code: "system_cpu_overloaded", Resource: "cpu"})
	previous := common.GetPerformanceMonitorConfig()
	t.Cleanup(func() { common.SetPerformanceMonitorConfig(previous) })
	config := previous
	config.CPUQueueEnabled = true
	config.CPUQueueMaxWaitSeconds = 5
	common.SetPerformanceMonitorConfig(config)
	for _, full := range []bool{false, true} {
		name := "accepted"
		if full {
			name = "already_pending"
		}
		t.Run(name, func(t *testing.T) {
			admission := gin.New()
			admission.GET("/v1/responses", middleware.SystemPerformanceCheck(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
			done := make(chan struct{})
			engine := gin.New()
			engine.GET("/v1/responses", func(c *gin.Context) {
				defer close(done)
				var upgrader websocket.Upgrader
				conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
				if !assert.NoError(t, err) {
					return
				}
				relay.ResponsesWebSocketHelper(c, conn, func(r *http.Request, _ string, _ func(*gin.Context) *types.NewAPIError) *types.NewAPIError {
					w := httptest.NewRecorder()
					admission.ServeHTTP(w, r)
					if w.Code >= 400 {
						return types.NewErrorWithStatusCode(errors.New("admission denied"), types.ErrorCodeInvalidRequest, w.Code)
					}
					return nil
				})
			})
			server := httptest.NewServer(engine)
			defer server.Close()
			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", nil)
			require.NoError(t, err)
			defer func() { conn.Close(); <-done }()
			require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
			require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","stream_id":"s","event_id":"create","model":"test","input":"`+strings.Repeat("x", 256<<10)+`"}`)))
			require.Eventually(t, func() bool { return middleware.GetAdmissionStats().Depth == 1 }, 3*time.Second, 5*time.Millisecond)
			if full {
				require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.cancel","response_id":"other"}`)))
			}
			require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.cancel","event_id":"cancel","stream_id":"s"}`)))
			read := func() map[string]any {
				_, body, err := conn.ReadMessage()
				require.NoError(t, err)
				var event map[string]any
				require.NoError(t, common.Unmarshal(body, &event))
				return event
			}
			event := read()
			require.Equal(t, "cancel", event["event_id"])
			assert.Equal(t, "s", event["stream_id"])
			if !full {
				assert.Equal(t, "response.cancelled", event["type"])
				assert.Zero(t, middleware.GetAdmissionStats().Depth)
				return
			}
			require.Equal(t, "error", event["type"])
			// Switch to immediate rejection to resolve the still-queued create.
			config.CPUQueueEnabled = false
			common.SetPerformanceMonitorConfig(config)
			terminal := read()
			assert.Equal(t, "error", terminal["type"])
			assert.Equal(t, "create", terminal["event_id"])
			assert.EqualValues(t, http.StatusServiceUnavailable, terminal["status"])
		})
	}
}
