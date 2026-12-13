package openai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestObserveStreamChoicesDedupesFunctionCallNames(t *testing.T) {
	info := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
	seen := make(map[string]struct{})
	var names []string

	chunks := []string{
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"get_weather","arguments":""}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"q\":"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"c2","type":"function","function":{"name":"get_time","arguments":""}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"{}"}}]}}]}`,
	}
	for _, chunk := range chunks {
		observeStreamChoices(info, chunk, seen, &names)
	}

	require.Len(t, names, 2)
	assert.Equal(t, []string{"get_weather", "get_time"}, names)
	assert.Empty(t, info.StreamStatus.ResponseOutcome(), "tool call deltas carry no finish reason")

	observeStreamChoices(info, `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`, seen, &names)
	assert.Equal(t, "completed", info.StreamStatus.ResponseOutcome())
	assert.False(t, info.PerformanceBusinessRejection)

	filtered := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
	observeStreamChoices(filtered, `{"choices":[{"index":0,"delta":{},"finish_reason":"content_filter"}]}`, map[string]struct{}{}, &names)
	assert.True(t, filtered.PerformanceBusinessRejection)
}

// A20: physical peer close must precede waiting for a blocked response.done
// billing worker. The old main goroutine starts a second charge while that
// worker is blocked, and cannot close the target until both charges return.
func TestRealtimeCloseJoinsBillingWorkerExactlyOnce(t *testing.T) {
	testRealtimeTerminalWorker(t, false)
}

func TestRealtimeUpstreamNormalClosePreservesTerminalDuringBilling(t *testing.T) {
	testRealtimeTerminalWorker(t, true)
}

func testRealtimeTerminalWorker(t *testing.T, upstreamCloses bool) {
	t.Helper()
	database, err := gorm.Open(sqlite.Open(t.TempDir()+"/realtime.db"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	connection, err := database.DB()
	require.NoError(t, err)
	oldDB, oldRedis, oldBatch := model.DB, common.RedisEnabled, common.BatchUpdateEnabled
	model.DB, common.RedisEnabled, common.BatchUpdateEnabled = database, false, false
	t.Cleanup(func() {
		model.DB, common.RedisEnabled, common.BatchUpdateEnabled = oldDB, oldRedis, oldBatch
		assert.NoError(t, connection.Close())
	})
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Token{}))
	user := model.User{Username: "realtime-join", Quota: 1000000}
	require.NoError(t, database.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "realtime-join-token", UnlimitedQuota: true}
	require.NoError(t, database.Create(&token).Error)
	oldModelRatio, oldCompletionRatio, oldGroupRatio := ratio_setting.ModelRatio2JSONString(), ratio_setting.CompletionRatio2JSONString(), ratio_setting.GroupRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o-realtime-preview":2}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"gpt-4o-realtime-preview":4}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	t.Cleanup(func() {
		assert.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldModelRatio))
		assert.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(oldCompletionRatio))
		assert.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroupRatio))
	})
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	var quotaReads atomic.Int32
	require.NoError(t, database.Callback().Query().Before("gorm:query").Register("test:realtime-join", func(tx *gorm.DB) {
		if tx.Statement.Table != "users" {
			return
		}
		if quotaReads.Add(1) == 1 {
			close(entered)
			<-release
		}
	}))
	t.Cleanup(func() { assert.NoError(t, database.Callback().Query().Remove("test:realtime-join")) })
	upstreamClosed := make(chan struct{})
	closeSent := make(chan struct{})
	const terminal = `{"type":"response.done","response":{"usage":{"total_tokens":3,"input_tokens":1,"output_tokens":2,"input_token_details":{"text_tokens":1},"output_token_details":{"text_tokens":2}}}}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, upgradeErr := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if upgradeErr != nil {
			return
		}
		defer ws.Close()
		_ = ws.WriteMessage(websocket.TextMessage, []byte(terminal))
		if upstreamCloses {
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "finished"), time.Now().Add(time.Second))
			close(closeSent)
		}
		_, _, _ = ws.ReadMessage()
		close(upstreamClosed)
	}))
	t.Cleanup(upstream.Close)
	done := make(chan struct{})
	var got *dto.RealtimeUsage
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		client, upgradeErr := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if upgradeErr != nil {
			return
		}
		defer client.Close()
		target, _, dialErr := websocket.DefaultDialer.DialContext(r.Context(), "ws"+strings.TrimPrefix(upstream.URL, "http"), nil)
		if dialErr != nil {
			return
		}
		defer target.Close()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = r
		info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, UsingGroup: "default", UserGroup: "default", OriginModelName: "gpt-4o-realtime-preview", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o-realtime-preview"}, ClientWs: client, TargetWs: target}
		_, got = OpenaiRealtimeHandler(c, info)
	}))
	t.Cleanup(gateway.Close)
	client, _, err := websocket.DefaultDialer.DialContext(context.Background(), "ws"+strings.TrimPrefix(gateway.URL, "http"), nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = client.Close()
		releaseOnce.Do(func() { close(release) })
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("Realtime workers did not join")
		}
	})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		require.FailNow(t, "response.done never entered billing")
	}
	if upstreamCloses {
		select {
		case <-closeSent:
		case <-time.After(3 * time.Second):
			require.FailNow(t, "upstream normal close was not sent")
		}
		// With a separate socket reader the close handshake can finish while
		// the request worker is still in billing. It must not drop its frame.
		select {
		case <-upstreamClosed:
		case <-time.After(3 * time.Second):
			require.FailNow(t, "upstream close handshake did not finish while billing was held")
		}
		select {
		case <-done:
			require.FailNow(t, "handler returned before terminal billing finished")
		default:
		}
		releaseOnce.Do(func() { close(release) })
		require.NoError(t, client.SetReadDeadline(time.Now().Add(3*time.Second)))
		_, body, readErr := client.ReadMessage()
		require.NoError(t, readErr, "normal upstream close must preserve the already read terminal frame")
		assert.JSONEq(t, terminal, string(body))
	} else {
		require.NoError(t, client.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second)))
		select {
		case <-upstreamClosed:
		case <-time.After(3 * time.Second):
			require.FailNow(t, "normal client close must close the physical upstream before joining billing")
		}
		select {
		case <-done:
			require.FailNow(t, "handler returned while billing worker still owned its context")
		default:
		}
		releaseOnce.Do(func() { close(release) })
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		require.FailNow(t, "handler did not join the released worker")
	}
	require.NotNil(t, got)
	assert.Equal(t, 3, got.TotalTokens)
	assert.EqualValues(t, 1, quotaReads.Load(), "one terminal usage is charged exactly once before final settlement")
	var savedUser model.User
	var savedToken model.Token
	require.NoError(t, database.First(&savedUser, user.Id).Error)
	require.NoError(t, database.First(&savedToken, token.Id).Error)
	assert.Equal(t, 1000000-18, savedUser.Quota, "one input plus two output tokens at the explicit 2/4 test ratios")
	assert.Equal(t, 18, savedToken.UsedQuota)
}
