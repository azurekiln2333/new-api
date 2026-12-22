package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/egresstest"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// allowPublicTaskMediaTest relaxes the SSRF fetch policy for the artifact URL a
// bound-node fixture uses, which is a documentation example host, not a real
// private address: the artifact path must be judged by the egress policy, not by
// a local DNS lookup the sending node never does.
func allowPublicTaskMediaTest(t *testing.T) {
	t.Helper()
	originalFetchSetting := *system_setting.GetFetchSetting()
	system_setting.GetFetchSetting().EnableSSRFProtection = false
	t.Cleanup(func() { *system_setting.GetFetchSetting() = originalFetchSetting })
}

func newEgressTaskFixture(t *testing.T, baseURL string) (*egresstest.ChannelEgressFixture, *model.Task) {
	t.Helper()
	previousDB := model.DB
	previousType := common.MainDatabaseType()
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	model.DB = database
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		_ = sqlDB.Close()
	})
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Task{}, &model.Midjourney{}))
	require.NoError(t, database.Create(&model.User{
		Id: 7, Username: "artifact-owner", Status: common.UserStatusEnabled,
		Role: common.RoleCommonUser, Group: "default",
	}).Error)
	fixture := egresstest.SetupChannelEgressFixture(t, egresstest.ChannelEgressOptions{BaseURL: baseURL})
	task := &model.Task{
		TaskID: "task_egress_media", Platform: "document", UserId: 7, ChannelId: fixture.Channel.Id,
		Status: model.TaskStatusSuccess, Progress: "100%", SubmitTime: 10, FinishTime: 20,
	}
	require.NoError(t, model.DB.Create(task).Error)
	previousMemoryCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = previousMemoryCache })
	return fixture, task
}

// TestProxyTaskMediaLeavesFromBoundNode proves a CDN artifact of a bound channel
// is fetched by the bound node: the client's Range header survives the hop, the
// upstream's 206 and Content-Range come back unchanged, and this instance never
// dials the CDN.
func TestProxyTaskMediaLeavesFromBoundNode(t *testing.T) {
	const artifactURL = "https://cdn.example/artifacts/video.mp4"
	fixture, task := newEgressTaskFixture(t, "https://api.openai.com")
	allowPublicTaskMediaTest(t)
	t.Cleanup(service.DebugArtifactGatesForTest(t))
	var seenRange, seenAuthorization string
	// The receiver resolves the task's own stored URL, so the fixture row must
	// hold the same CDN address the client asks for.
	task.PrivateData.ResultURL = artifactURL
	require.NoError(t, model.DB.Save(task).Error)
	fixture.ServeUpstream = func(request *http.Request) (*http.Response, bool) {
		seenRange = request.Header.Get("Range")
		seenAuthorization = request.Header.Get("Authorization")
		return &http.Response{StatusCode: http.StatusPartialContent, Proto: "HTTP/1.1",
			Header: http.Header{"Content-Type": []string{"video/mp4"}, "Content-Range": []string{"bytes 0-9/1000"}},
			Body:   io.NopCloser(strings.NewReader("partial-body"))}, true
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/tasks/"+task.TaskID+"/artifacts/video/content", nil)
	c.Request.Header.Set("Range", "bytes=0-9")
	require.NoError(t, proxyTaskMedia(c, task, &channel.TaskContentRequest{URL: artifactURL, Method: http.MethodGet}))

	assert.Equal(t, http.StatusPartialContent, recorder.Code)
	assert.Equal(t, "partial-body", recorder.Body.String())
	assert.Equal(t, "bytes 0-9/1000", recorder.Header().Get("Content-Range"))
	assert.Equal(t, "video/mp4", recorder.Header().Get("Content-Type"))
	assert.Equal(t, "bytes=0-9", seenRange, "the client's range reaches the bound node's upstream request")
	assert.Empty(t, seenAuthorization, "an artifact is public content; no channel credential travels with it")
	assert.Equal(t, int32(1), fixture.UpstreamHits.Load(), "the bound node makes the only upstream call")
	assert.Zero(t, fixture.LocalDirect.Load(), "a bound channel must never dial the CDN from this instance")
}

// TestTaskArtifactContentReadsBoundChannelBaseURLCredentialed proves a video that
// is served from the channel's own base URL keeps its channel credential and its
// range: the artifact is not a CDN object, so it goes through the channel egress
// client with the channel's own headers and the bound node carries it.
func TestTaskArtifactContentReadsBoundChannelBaseURLCredentialed(t *testing.T) {
	const baseURL = "https://media.example"
	fixture, task := newEgressTaskFixture(t, baseURL)
	allowPublicTaskMediaTest(t)
	t.Cleanup(service.DebugArtifactGatesForTest(t))
	var seenAPIKey, seenRange, seenHost string
	fixture.ServeUpstream = func(request *http.Request) (*http.Response, bool) {
		seenAPIKey = request.Header.Get("X-API-Key")
		seenRange = request.Header.Get("Range")
		seenHost = request.Host
		return &http.Response{StatusCode: http.StatusPartialContent, Proto: "HTTP/1.1",
			Header: http.Header{"Content-Type": []string{"video/mp4"}, "Content-Range": []string{"bytes 0-3/64"}},
			Body:   io.NopCloser(strings.NewReader("data"))}, true
	}
	task.Action = "text_to_video"
	task.PrivateData.ResultURL = baseURL + "/videos/result.mp4"
	require.NoError(t, model.DB.Save(task).Error)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", fixture.Channel.Id).
		Update("header_override", `{"X-API-Key":"{api_key}"}`).Error)

	// The plugin adaptor resolves the channel's header override into the
	// descriptor's own headers before the proxy sees it; that resolved credential
	// must survive the hop to the channel's base host.
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/tasks/"+task.TaskID+"/artifacts/video/content", nil)
	c.Request.Header.Set("Range", "bytes=0-3")
	require.NoError(t, proxyTaskMedia(c, task, &channel.TaskContentRequest{
		URL: task.GetResultURL(), Method: http.MethodGet,
		Headers: map[string]string{"X-API-Key": "sk-test", "Range": "bytes=0-3"},
	}))

	assert.Equal(t, http.StatusPartialContent, recorder.Code, recorder.Body.String())
	assert.Equal(t, "data", recorder.Body.String())
	assert.Equal(t, "bytes=0-3", seenRange, "the client's range reaches the channel base URL request")
	assert.Equal(t, "sk-test", seenAPIKey, "a base URL artifact keeps the channel's overridden credential")
	assert.Equal(t, "media.example", seenHost, "the artifact keeps the base URL host")
	assert.Equal(t, int32(1), fixture.UpstreamHits.Load())
	assert.Zero(t, fixture.LocalDirect.Load(), "the bound node carries the base URL artifact")
}

// TestTaskArtifactContentFollowsOneRedirectOnBoundNode proves an artifact URL
// that redirects once is resolved by the bound node itself, and the final 206
// body reaches the client while this instance still never dials.
func TestTaskArtifactContentFollowsOneRedirectOnBoundNode(t *testing.T) {
	const artifactURL = "https://cdn.example/artifacts/video.mp4"
	const finalURL = "https://files.example/objects/video.mp4"
	fixture, task := newEgressTaskFixture(t, "https://api.openai.com")
	allowPublicTaskMediaTest(t)
	t.Cleanup(service.DebugArtifactGatesForTest(t))
	task.PrivateData.ResultURL = artifactURL
	require.NoError(t, model.DB.Save(task).Error)
	var hops []string
	fixture.ServeUpstream = func(request *http.Request) (*http.Response, bool) {
		hops = append(hops, request.Method+" "+request.Host+request.URL.Path+" range="+request.Header.Get("Range"))
		if request.Host == "cdn.example" {
			return &http.Response{StatusCode: http.StatusFound, Proto: "HTTP/1.1",
				Header: http.Header{"Location": []string{finalURL}}, Body: io.NopCloser(strings.NewReader(""))}, true
		}
		return &http.Response{StatusCode: http.StatusPartialContent, Proto: "HTTP/1.1",
			Header: http.Header{"Content-Type": []string{"video/mp4"}, "Content-Range": []string{"bytes 0-9/1000"}},
			Body:   io.NopCloser(strings.NewReader("partial-body"))}, true
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/tasks/"+task.TaskID+"/artifacts/video/content", nil)
	c.Request.Header.Set("Range", "bytes=0-9")
	require.NoError(t, proxyTaskMedia(c, task, &channel.TaskContentRequest{URL: artifactURL, Method: http.MethodGet}))

	assert.Equal(t, http.StatusPartialContent, recorder.Code, recorder.Body.String())
	assert.Equal(t, "partial-body", recorder.Body.String())
	assert.Equal(t, "bytes 0-9/1000", recorder.Header().Get("Content-Range"))
	assert.Equal(t, []string{
		"GET cdn.example/artifacts/video.mp4 range=bytes=0-9",
		"GET files.example/objects/video.mp4 range=bytes=0-9",
	}, hops, "one redirect is followed on the bound node, keeping the client's range")
	assert.Zero(t, fixture.LocalDirect.Load(), "neither hop may dial from this instance")
}
