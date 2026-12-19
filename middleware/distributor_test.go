package middleware

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	filterdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type streamedBodyStorage struct {
	common.BodyStorage
}

func (streamedBodyStorage) Bytes() ([]byte, error) {
	return nil, errors.New("disk body must be read through readers")
}

func TestJSONModelRoutingUsesReadersForDiskBodies(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	large := strings.Repeat("image-data", 32<<10)
	prefix := `{"model":"model-a",`
	acrossRead := prefix + strings.Repeat(" ", (64<<10)-len(prefix)-3) + `"\u006d\u006f\u0064\u0065\u006c":"model-b"}`
	for _, disk := range []bool{false, true} {
		storageName := "memory"
		if disk {
			storageName = "file"
		}
		t.Run(storageName, func(t *testing.T) {
			common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
			for _, tt := range []struct {
				name, body, model, group, wantError string
			}{
				{"large body", `{"model":"model-a","group":"g","stream":true,"background":false,"input":"` + large + `"}`, "model-a", "g", ""},
				{"fields after payload", `{"input":"` + large + `","model":"model-a","group":"g"}`, "model-a", "g", ""},
				{"escaped model key", `{"\u006d\u006f\u0064\u0065\u006c":"model-a"}`, "model-a", "", ""},
				{"nested models", `{"model":"model-a","nested":[{"model":"x"},{"model":"y"}],"text":"\"model\":false"}`, "model-a", "", ""},
				{"long unrelated key", `{"` + large + `":"x","model":"model-a"}`, "model-a", "", ""},
				{"duplicate model", `{"model":"model-a","model":"model-b"}`, "", "", "model must be provided once"},
				{"duplicate key across reads", acrossRead, "", "", "model must be provided once"},
				{"wrong model type", `{"model":false}`, "", "", "field model must be a string"},
				{"wrong group type", `{"model":"model-a","group":[]}`, "", "", "field group must be a string"},
				{"trailing JSON", `{"model":"model-a"} {}`, "", "", "invalid JSON request body"},
				{"truncated payload", `{"model":"model-a","input":"` + large, "", "", "invalid JSON request body"},
			} {
				t.Run(tt.name, func(t *testing.T) {
					storage, err := common.CreateBodyStorage([]byte(tt.body))
					require.NoError(t, err)
					t.Cleanup(func() { require.NoError(t, storage.Close()) })
					require.Equal(t, disk, storage.IsDisk())
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(tt.body))
					c.Request.Header.Set("Content-Type", "application/json")
					if disk {
						c.Set(common.KeyBodyStorage, streamedBodyStorage{storage})
					} else {
						c.Set(common.KeyBodyStorage, storage)
					}
					request, err := getModelFromJSONBody(c)
					if tt.wantError != "" {
						require.EqualError(t, err, tt.wantError)
						return
					}
					require.NoError(t, err)
					assert.Equal(t, tt.model, request.Model)
					assert.Equal(t, tt.group, request.Group)
					if tt.name == "large body" {
						stream, background := jsonBodyBoolFlags(c)
						assert.True(t, stream)
						assert.False(t, background)
					}
					var decoded ModelRequest
					require.NoError(t, common.UnmarshalBodyReusableNoCopy(c, &decoded))
					assert.Equal(t, *request, decoded)
					replayed, err := io.ReadAll(c.Request.Body)
					require.NoError(t, err)
					assert.Equal(t, tt.body, string(replayed))
				})
			}
		})
	}
}

func TestPlaygroundChannelRewritePreservesTokenlessRawCapture(t *testing.T) {
	require.NoError(t, i18n.Init())
	_, channel, _ := setupDistributorModelKeyRoute(t, false, false)
	previousOptions := common.OptionMap
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{
		"log_setting.request_content_enabled":   "true",
		"log_setting.request_content_max_bytes": "262144",
	}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
	})
	previousLogConsume := common.LogConsumeEnabled
	common.LogConsumeEnabled = true
	t.Cleanup(func() { common.LogConsumeEnabled = previousLogConsume })
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "true")
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.MigrateLogRequestDetails())
	require.NoError(t, model.DB.AutoMigrate(&model.Log{}), "the shared SQLite fixture must include the log row linked to raw content")

	original := []byte(fmt.Sprintf(`{"model":"key-route-model","group":"default","channel_id":%d,"messages":[{"role":"user","content":"playground raw identity"}]}`, channel.Id))
	var captured common.RequestContentSnapshot
	var rewritten []byte
	router := gin.New()
	router.POST("/pg/chat/completions",
		BodyStorageCleanup(),
		RequestId(),
		func(c *gin.Context) {
			c.Set("id", 77)
			c.Set("role", common.RoleRootUser)
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		},
		RequestLogDiagnostics(),
		Distribute(),
		func(c *gin.Context) {
			snapshot := common.RequestContent(c)
			require.NotNil(t, snapshot)
			require.NotNil(t, snapshot.Raw, "channel_id rewrite must preserve the original raw capture")
			assert.Equal(t, 0, snapshot.TokenID, "Playground has an exact tokenless identity")
			assert.Equal(t, 0, snapshot.Raw.TokenID)
			assert.EqualValues(t, len(original), snapshot.Raw.TotalBytes)
			storage, err := common.GetBodyStorage(c)
			require.NoError(t, err)
			rewritten, err = io.ReadAll(storage)
			require.NoError(t, err)
			assert.NotContains(t, string(rewritten), "channel_id")
			assert.Contains(t, string(rewritten), "playground raw identity")
			captured = *snapshot
			other := model.NewLogOther()
			other.SetAdmin("request_content", common.RequestContentMetadata{Ref: snapshot.Ref, Status: snapshot.Status})
			require.NoError(t, model.WithLogRequestDetail(c.Request.Context(), snapshot, func(logDB *gorm.DB, detailErr error) error {
				if detailErr != nil {
					return detailErr
				}
				return logDB.Create(&model.Log{UserId: snapshot.UserID, TokenId: snapshot.TokenID, RequestId: snapshot.RequestID,
					CreatedAt: snapshot.CreatedAt, Type: model.LogTypeConsume, Other: other.JSONString()}).Error
			}))
			c.Status(http.StatusOK)
		})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/pg/chat/completions", strings.NewReader(string(original)))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.NotEmpty(t, captured.Ref)
	require.Eventually(t, func() bool {
		detail, err := model.GetLogRequestDetail(t.Context(), captured.Ref)
		return err == nil && detail.StorageVersion == 2
	}, 10*time.Second, 20*time.Millisecond, "the raw writer must persist the original lease after request-body replacement")
	detail, err := model.GetLogRequestDetail(t.Context(), captured.Ref)
	require.NoError(t, err)
	assert.Equal(t, 0, detail.TokenID)
	assert.NotEmpty(t, detail.SessionID)
	rawReader, size, digest, err := model.OpenLogRequestRaw(t.Context(), captured.Ref)
	require.NoError(t, err)
	defer rawReader.Close()
	actual, err := io.ReadAll(rawReader)
	require.NoError(t, err)
	assert.Equal(t, original, actual)
	assert.EqualValues(t, len(original), size)
	assert.NotEmpty(t, digest)
}

// After routing, a second reader for a spilled conversation may no longer be
// available. A complete top-level scan must still decide the turn from the body.
type routedBodyWithoutReader struct{ common.BodyStorage }

func (routedBodyWithoutReader) NewReader() (io.ReadCloser, error) {
	return nil, errors.New("cannot reopen request body")
}

func TestGoalTurnAfterRoutingWithoutReopeningBody(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
	for _, key := range []string{"client_metadata", `\u0063lient_metadata`, "Client_Metadata"} {
		t.Run(key, func(t *testing.T) {
			body := `{"model":"m","` + strings.Repeat("x", 128) + `":0,"` + key + `":{"x-codex-turn-metadata":"{\"turn_trigger\":\"goal\"}"}}`
			storage, err := common.CreateBodyStorage([]byte(body))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, storage.Close()) })
			require.True(t, storage.IsDisk())
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Request.Header.Set("x-codex-turn-metadata", `{"turn_trigger":"user"}`)
			c.Set(common.KeyBodyStorage, streamedBodyStorage{storage})
			routed, err := getModelFromJSONBody(c)
			require.NoError(t, err)
			require.Equal(t, "m", routed.Model)
			c.Set(common.KeyBodyStorage, routedBodyWithoutReader{storage})
			service.ApplyGoalTurnConstraintFromRequest(c)
			assert.True(t, goalTurnFilterPresent(c), "body descriptor takes precedence over the header")
			replayed, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)
			assert.Equal(t, body, string(replayed))
		})
	}
}

// TestGoalTurnMetadataScanDecision covers the routing scan's own decision: when
// the descriptor it located may stand in for the full decode channel selection
// used to perform, and when the body must still be decoded. The oracle is the
// plain decode of the same body plus the goal-turn filter it produces.
func TestGoalTurnMetadataScanDecision(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previous := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	large := strings.Repeat("x", 200)
	for _, tc := range []struct {
		name   string
		body   string
		header string
		goal   bool
	}{
		{
			name: "descriptor located by the scan",
			body: `{"model":"model-a","client_metadata":{"x-codex-turn-metadata":"{\"turn_trigger\":\"goal\"}"}}`,
			goal: true,
		},
		{
			name: "metadata present without the descriptor",
			body: `{"model":"model-a","client_metadata":{"other":1}}`,
		},
		{
			name: "body without any metadata",
			body: `{"model":"model-a","input":"` + large + `"}`,
		},
		{
			name:   "header decides when the body has no descriptor",
			body:   `{"model":"model-a"}`,
			header: `{"turn_trigger":"goal"}`,
			goal:   true,
		},
		{
			name: "escaped client_metadata spelling still resolves",
			body: `{"model":"model-a","\u0063lient_metadata":{"x-codex-turn-metadata":"{\"turn_trigger\":\"goal\"}"}}`,
			goal: true,
		},
		{
			// The host JSON decoder matches struct field names ignoring case, so
			// this spelling still reaches the client_metadata field.
			name: "client_Metadata is the same field as client_metadata",
			body: `{"model":"model-a","client_Metadata":{"x-codex-turn-metadata":"{\"turn_trigger\":\"goal\"}"}}`,
			goal: true,
		},
		{
			// client_metadata decodes into a map, and map keys are matched
			// exactly, so a re-cased descriptor is genuinely absent for the full
			// decode as well. The scan must not be more permissive than it.
			name: "a re-cased key inside the metadata object stays absent",
			body: `{"model":"model-a","client_metadata":{"X-Codex-Turn-Metadata":"{\"turn_trigger\":\"goal\"}"}}`,
		},
		{
			name: "duplicate client_metadata is a decode decision",
			body: `{"model":"model-a","client_metadata":{"a":1},"client_metadata":{"x-codex-turn-metadata":"{\"turn_trigger\":\"goal\"}"}}`,
			goal: true,
		},
		{
			name: "a non-object client_metadata is a decode decision",
			body: `{"model":"model-a","client_metadata":"not-an-object"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, disk := range []bool{false, true} {
				storageName := "memory"
				if disk {
					storageName = "file"
				}
				t.Run(storageName, func(t *testing.T) {
					common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(tc.body))
					c.Request.Header.Set("Content-Type", "application/json")
					if tc.header != "" {
						c.Request.Header.Set("x-codex-turn-metadata", tc.header)
					}
					storage, err := common.CreateBodyStorage([]byte(tc.body))
					require.NoError(t, err)
					defer common.CleanupBodyStorage(c)
					if disk {
						c.Set(common.KeyBodyStorage, streamedBodyStorage{storage})
					} else {
						c.Set(common.KeyBodyStorage, storage)
					}
					_, err = getModelFromJSONBody(c)
					require.NoError(t, err)
					service.ApplyGoalTurnConstraintFromRequest(c)

					// Oracle: the full decode of the same body decides the same turn.
					oracle, _ := gin.CreateTestContext(httptest.NewRecorder())
					oracle.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(tc.body))
					oracle.Request.Header.Set("Content-Type", "application/json")
					if tc.header != "" {
						oracle.Request.Header.Set("x-codex-turn-metadata", tc.header)
					}
					service.ApplyGoalTurnConstraintFromRequest(oracle)

					assert.Equal(t, goalTurnFilterPresent(oracle), goalTurnFilterPresent(c), "classification must match the full decode")
					assert.Equal(t, tc.goal, goalTurnFilterPresent(c))
					// The routing scan must still replay the body for later readers.
					replayed, err := io.ReadAll(c.Request.Body)
					require.NoError(t, err)
					assert.Equal(t, tc.body, string(replayed))
				})
			}
		})
	}
}

func goalTurnFilterPresent(c *gin.Context) bool {
	for _, filter := range service.GetChannelConstraints(c).Filters {
		if filter.Kind == filterdto.FilterGoalTurn {
			return true
		}
	}
	return false
}

func TestChannelMatchesExpectedTaskPluginUsesGenericChannelSetting(t *testing.T) {
	channel := &model.Channel{Type: constant.ChannelTypeTaskPlugin}
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "generic-alpha"})

	assert.True(t, channelMatchesExpectedTaskPlugin(nil, channel, "generic-alpha"))
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, channel, "generic-beta"))
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, channel, ""))
}

func TestChannelMatchesExpectedTaskPluginUsesPinnedLegacyIndex(t *testing.T) {
	registry := jsplugin.NewRegistry()
	alpha, err := registry.Register(distributorTaskPluginSource("legacy-alpha", constant.ChannelTypeKling), jsplugin.Options{})
	require.NoError(t, err)
	pinnedGeneration := registry.Generation()

	require.NoError(t, registry.Unregister("legacy-alpha"))
	_, err = registry.Register(distributorTaskPluginSource("legacy-beta", constant.ChannelTypeKling), jsplugin.Options{})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: pinnedGeneration,
		Plugin:     alpha,
	})
	channel := &model.Channel{Type: constant.ChannelTypeKling}

	assert.True(t, channelMatchesExpectedTaskPlugin(c, channel, "legacy-alpha"))
	assert.False(t, channelMatchesExpectedTaskPlugin(c, channel, "legacy-beta"))
	assert.False(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: constant.ChannelTypeJimeng}, "legacy-alpha"))
}

// Two plugins may declare one built-in channel type, each with its own
// models: a channel of the type serves the plugin of the requested model, and
// when both declare it the first in key order runs.
func TestSharedChannelTypeServesEachDeclaringPlugin(t *testing.T) {
	registry := jsplugin.NewRegistry()
	_, err := registry.Register(distributorEndpointPluginSourceWithModels("zhipu-video", constant.ChannelTypeZhipu_v4, "glm-video", "glm-shared"), jsplugin.Options{})
	require.NoError(t, err)
	_, err = registry.Register(distributorEndpointPluginSourceWithModels("zhipu-image", constant.ChannelTypeZhipu_v4, "glm-image", "glm-shared"), jsplugin.Options{})
	require.NoError(t, err)
	generation := registry.Generation()
	require.Empty(t, registry.RoutingErrors())
	channel := &model.Channel{Id: 1, Type: constant.ChannelTypeZhipu_v4}

	for _, testCase := range []struct{ model, plugin string }{
		{model: "glm-video", plugin: "zhipu-video"},
		{model: "glm-image", plugin: "zhipu-image"},
		{model: "glm-shared", plugin: "zhipu-image"},
	} {
		t.Run(testCase.model, func(t *testing.T) {
			candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", testCase.model)
			require.NotEmpty(t, candidates)
			c, _ := gin.CreateTestContext(nil)
			c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: candidates[len(candidates)-1].Plugin})
			c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
				Generation: generation,
				Plugin:     candidates[len(candidates)-1].Plugin,
				Protocol:   candidates[len(candidates)-1].Protocol,
				Operation:  candidates[len(candidates)-1].Operation,
				Model:      testCase.model,
				Candidates: candidates,
			})
			expected := candidates[len(candidates)-1].Plugin.Meta.Key
			c.Set("expected_task_plugin_key", expected)

			assert.True(t, channelMatchesExpectedTaskPlugin(c, channel, expected))
			require.Nil(t, SetupContextForSelectedChannel(c, channel, testCase.model))
			value, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint)
			require.True(t, exists)
			assert.Equal(t, testCase.plugin, value.(jsplugin.PinnedEndpoint).Plugin.Meta.Key)
		})
	}
}

func TestChannelMatchesExpectedTaskPluginRejectsUnindexedLegacyChannel(t *testing.T) {
	registry := jsplugin.NewRegistry()
	plugin, err := registry.Register(distributorTaskPluginSource("legacy-alpha", constant.ChannelTypeKling), jsplugin.Options{})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: registry.Generation(),
		Plugin:     plugin,
	})

	assert.False(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: constant.ChannelTypeJimeng}, "legacy-alpha"))
	assert.False(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: 0}, "legacy-alpha"))
	assert.True(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: constant.ChannelTypeJimeng}, ""))
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, &model.Channel{Type: constant.ChannelTypeKling}, "legacy-alpha"))

	c.Set("expected_task_plugin_key", "legacy-alpha")
	setupErr := SetupContextForSelectedChannel(c, &model.Channel{Type: constant.ChannelTypeJimeng}, "task-model")
	require.NotNil(t, setupErr)
	assert.Contains(t, setupErr.Error(), "does not match")
}

func TestSharedEndpointRebindsToSelectedLegacyProvider(t *testing.T) {
	registry := jsplugin.NewRegistry()
	_, err := registry.Register(distributorEndpointPluginSource("gemini-shared", constant.ChannelTypeGemini), jsplugin.Options{})
	require.NoError(t, err)
	_, err = registry.Register(distributorEndpointPluginSource("vertex-shared", constant.ChannelTypeVertexAi), jsplugin.Options{})
	require.NoError(t, err)
	candidates := registry.Generation().LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: registry.Generation(), Plugin: candidates[0].Plugin})
	c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
		Generation: registry.Generation(),
		Plugin:     candidates[0].Plugin,
		Protocol:   candidates[0].Protocol,
		Operation:  candidates[0].Operation,
		Model:      "task-model",
		Candidates: candidates,
	})
	c.Set("expected_task_plugin_key", candidates[0].Plugin.Meta.Key)

	geminiChannel := &model.Channel{Id: 1, Type: constant.ChannelTypeGemini}
	vertexChannel := &model.Channel{Id: 2, Type: constant.ChannelTypeVertexAi}
	assert.True(t, channelMatchesExpectedTaskPlugin(c, geminiChannel, candidates[0].Plugin.Meta.Key))
	assert.True(t, channelMatchesExpectedTaskPlugin(c, vertexChannel, candidates[0].Plugin.Meta.Key))
	assert.False(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: constant.ChannelTypeKling}, candidates[0].Plugin.Meta.Key))

	require.Nil(t, SetupContextForSelectedChannel(c, vertexChannel, "task-model"))
	pinnedValue, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint)
	require.True(t, exists)
	pinned, ok := pinnedValue.(jsplugin.PinnedEndpoint)
	require.True(t, ok)
	assert.Equal(t, "vertex-shared", pinned.Plugin.Meta.Key)
	assert.Equal(t, "vertex-shared", c.GetString("expected_task_plugin_key"))
	assert.Equal(t, "vertex-shared", c.GetString("task_plugin_key"))
	assert.True(t, channelMatchesExpectedTaskPlugin(c, geminiChannel, "vertex-shared"), "a retry may select another declared provider")
}

func distributorTaskPluginSource(key string, channelType int) string {
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: %q,
  version: "1.0.0",
  author: {name: "Test"},
  channelTypes: [%d],
  models: ["task-model"],
  fetchMode: "per_task",
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {taskId: "task"}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
`, key, key, channelType)
}

func distributorEndpointPluginSource(key string, channelType int) string {
	return distributorEndpointPluginSourceWithModels(key, channelType, "task-model")
}

func distributorEndpointPluginSourceWithModels(key string, channelType int, models ...string) string {
	encoded, _ := common.Marshal(models)
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: %q,
  version: "1.0.0",
  author: {name: "Test"},
  channelTypes: [%d],
  models: %s,
  fetchMode: "per_task",
  protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {taskId: "task"}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
export const protocols = {openai_responses: {
  decodeRequest: function(ctx) { return {kind: "submit", model: ctx.model, requestBody: ctx.body.value}; },
  renderEvents: function() { return {events: [], state: null, done: false}; },
  renderFinal: function() { return {output: []}; },
}};
`, key, key, channelType, encoded)
}

func TestTokenModelLimitAllowsLegacyAliasAndModifierVariant(t *testing.T) {
	aliasOnly := map[string]bool{"claude-3-7-sonnet-thinking": true}
	assert.True(t, TokenModelLimitAllows(aliasOnly, "claude-3-7-sonnet-thinking"))
	assert.False(t, TokenModelLimitAllows(aliasOnly, "claude-3-7-sonnet"))

	baseOnly := map[string]bool{"claude-3-7-sonnet": true}
	assert.True(t, TokenModelLimitAllows(baseOnly, "claude-3-7-sonnet@thinking:on"))
	assert.True(t, TokenModelLimitAllows(baseOnly, "claude-3-7-sonnet-thinking"))

	wildcard := map[string]bool{"gemini-2.5-flash-thinking-*": true}
	assert.True(t, TokenModelLimitAllows(wildcard, "gemini-2.5-flash-thinking-8192"))
}

// /v1/tools/search and /v1/tools/fetch always route and bill by the DeepSeek
// routing names. A model named in the body is ignored: a chat model there
// would price the call at zero tokens.
func TestGetModelRequestAssignsDeepSeekToolRoutingNames(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct{ path, body, want string }{
		{"/v1/tools/search", `{"query":"deepseek","count":3}`, constant.DeepSeekSearchModel},
		{"/v1/tools/fetch", `{"url":"https://example.com/"}`, constant.DeepSeekFetchModel},
		{"/v1/tools/search", `{"query":"deepseek","model":"deepseek-flash"}`, constant.DeepSeekSearchModel},
		{"/v1/tools/fetch", `{"url":"https://example.com/","model":"deepseek-v4-pro"}`, constant.DeepSeekFetchModel},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		c.Request.Header.Set("Content-Type", "application/json")
		modelRequest, shouldSelectChannel, err := getModelRequest(c)
		require.NoError(t, err, tc.body)
		assert.True(t, shouldSelectChannel, tc.body)
		assert.Equal(t, tc.want, modelRequest.Model, tc.body)
	}
}

func TestTokenModelLimitAllowsExemptAtNameByFullName(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	original := append([]string(nil), settings.ThinkingModelBlacklist...)
	t.Cleanup(func() { settings.ThinkingModelBlacklist = original })
	settings.ThinkingModelBlacklist = append(original, "re:.*@sha256:.*")

	fullOnly := map[string]bool{"opaque@sha256:deadbeef": true}
	assert.True(t, TokenModelLimitAllows(fullOnly, "opaque@sha256:deadbeef"))

	baseOnly := map[string]bool{"opaque": true}
	assert.False(t, TokenModelLimitAllows(baseOnly, "opaque@sha256:deadbeef"))
}

func TestDistributeHidesTaskPluginDetailsButLogsDiagnostics(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCacheEnabled })

	const group = "private-plugin-error-test-group"
	for _, locale := range []struct{ language, message string }{
		{"en", "No available channel for model task-model under group " + group + ": the model is claimed by a task plugin, which has no enabled channel serving it (distributor)"},
		{"zh-CN", "分组 " + group + " 下模型 task-model 无可用渠道：该模型由任务插件认领，但当前没有启用的渠道可服务此模型（distributor）"},
		{"zh-TW", "分組 " + group + " 下模型 task-model 無可用管道：該模型由任務插件認領，但目前沒有啟用的管道可服務此模型（distributor）"},
	} {
		for _, providerCount := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/%d_providers", locale.language, providerCount), func(t *testing.T) {
				registry := jsplugin.NewRegistry()
				keys := []string{"private-provider-alpha", "private-provider-beta"}[:providerCount]
				for index, key := range keys {
					_, err := registry.Register(distributorEndpointPluginSource(key, constant.ChannelTypeKling+index), jsplugin.Options{})
					require.NoError(t, err)
				}
				generation := registry.Generation()
				candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
				require.Len(t, candidates, providerCount)

				var logs bytes.Buffer
				common.LogWriterMu.Lock()
				previousWriter := gin.DefaultErrorWriter
				gin.DefaultErrorWriter = &logs
				common.LogWriterMu.Unlock()
				t.Cleanup(func() {
					common.LogWriterMu.Lock()
					gin.DefaultErrorWriter = previousWriter
					common.LogWriterMu.Unlock()
				})

				router := gin.New()
				router.POST("/v1/responses", RequestId(), func(c *gin.Context) {
					common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
					c.Set("resolved_task_model", "task-model")
					c.Set("expected_task_plugin_key", keys[0])
					c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: candidates[0].Plugin})
					if providerCount > 1 {
						c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
							Generation: generation, Plugin: candidates[0].Plugin,
							Protocol: candidates[0].Protocol, Operation: candidates[0].Operation,
							Model: "task-model", Candidates: candidates,
						})
					}
				}, Distribute(), func(c *gin.Context) {
					t.Error("unavailable requests must stop before the relay handler")
					c.Status(http.StatusNoContent)
				})
				request := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				request.Header.Set("Accept-Language", locale.language)
				recorder := httptest.NewRecorder()
				router.ServeHTTP(recorder, request)

				require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
				requestID := recorder.Header().Get(common.RequestIdKey)
				require.NotEmpty(t, requestID)
				assert.JSONEq(t, fmt.Sprintf(`{"error":{"message":%q,"type":"new_api_error","code":"model_not_found"}}`,
					locale.message+" (request id: "+requestID+")"), recorder.Body.String())
				assert.NotContains(t, recorder.Body.String(), "disable or override")
				for _, key := range keys {
					assert.NotContains(t, recorder.Body.String(), key)
					assert.Contains(t, logs.String(), key)
				}
				assert.Contains(t, logs.String(), requestID)
				assert.Contains(t, logs.String(), `group="`+group+`"`)
				assert.Contains(t, logs.String(), `model="task-model"`)
				assert.Contains(t, logs.String(), "reason=no_eligible_channel")
			})
		}
	}
}

func TestNoAvailableChannelMessageWithoutPlugin(t *testing.T) {
	require.NoError(t, i18n.Init())
	plain, _ := gin.CreateTestContext(nil)
	plain.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	plain.Request.Header.Set("Accept-Language", "en")
	generic := noAvailableChannelMessage(plain, "default", "gpt-4o", i18n.MsgDistributorNoAvailableChannel)
	assert.NotContains(t, generic, "task plugin")
	assert.Contains(t, generic, "gpt-4o")
}

func TestSharedEndpointRebindsToSelectedType61Plugin(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"alpha", "beta"} {
		source := strings.Replace(distributorEndpointPluginSource(key, 0), "channelTypes: [0],", "", 1)
		_, err := registry.Register(source, jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)
	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: candidates[0].Plugin})
	c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{Generation: generation, Plugin: candidates[0].Plugin, Protocol: candidates[0].Protocol, Operation: candidates[0].Operation, Model: "task-model", Candidates: candidates})
	c.Set("expected_task_plugin_key", "alpha")
	channel := &model.Channel{Id: 2, Type: constant.ChannelTypeTaskPlugin}
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "unrelated"})
	assert.False(t, channelMatchesExpectedTaskPlugin(c, channel, "alpha"))
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "beta"})
	require.Nil(t, SetupContextForSelectedChannel(c, channel, "task-model"))
	assert.Equal(t, "beta", c.GetString("task_plugin_key"))
	assert.Equal(t, "beta", c.GetString("expected_task_plugin_key"))
	assert.Equal(t, "beta", c.MustGet(jsplugin.ContextKeyPinnedEndpoint).(jsplugin.PinnedEndpoint).Plugin.Meta.Key)
}

// On a native path two plugins declare, the selected channel names the
// executing plugin, which takes over the route and the task identity.
func TestSharedNativeRouteRebindsToSelectedPlugin(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"route-alpha", "route-beta"} {
		_, err := registry.Register(fmt.Sprintf(`
export const meta = {apiVersion: 1, key: %q, name: %q, version: "1.0.0", author: {name: "Test"}, models: ["task-model"], fetchMode: "per_task",
	routes: [{method: "POST", path: "/probe/v1/jobs", type: "submit", decode: "decode", render: "render"}]};
export const native = {decode() { return {}; }, render() { return {}; }};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }
`, key, key), jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupDeclaredRoutes("POST", "/probe/v1/jobs")
	require.Len(t, candidates, 2)
	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: candidates[0].Plugin})
	c.Set(jsplugin.ContextKeyPinnedRoute, jsplugin.PinnedRoute{Generation: generation, Plugin: candidates[0].Plugin, Route: candidates[0].Route, Candidates: candidates})
	c.Set("expected_task_plugin_key", "route-alpha")
	channel := &model.Channel{Id: 3, Type: constant.ChannelTypeTaskPlugin}
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "unrelated"})
	assert.False(t, channelMatchesExpectedTaskPlugin(c, channel, "route-alpha"))
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "route-beta"})

	require.Nil(t, SetupContextForSelectedChannel(c, channel, "task-model"))
	pinned := c.MustGet(jsplugin.ContextKeyPinnedRoute).(jsplugin.PinnedRoute)
	assert.Same(t, candidates[1].Plugin, pinned.Plugin)
	assert.Equal(t, candidates[1].Route, pinned.Route)
	assert.Same(t, candidates[1].Plugin, c.MustGet(jsplugin.ContextKeyPinnedPlugin).(jsplugin.PinnedPlugin).Plugin)
	for _, key := range []string{"expected_task_plugin_key", "task_plugin_key", "platform"} {
		assert.Equal(t, "route-beta", c.GetString(key), key)
	}
}

func TestChannelMatchesExpectedTaskPluginUsesNewAPIExtensions(t *testing.T) {
	channel := &model.Channel{Type: constant.ChannelTypeNewAPI}
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "single", TaskExtendPluginKeys: []string{"ext-alpha", "ext-beta"}})

	assert.True(t, channelMatchesExpectedTaskPlugin(nil, channel, "ext-alpha"))
	assert.True(t, channelMatchesExpectedTaskPlugin(nil, channel, "single"), "the single key stays valid on a New API channel")
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, channel, "ext-gamma"))
	assert.True(t, channelMatchesExpectedTaskPlugin(nil, channel, ""), "requests without a pinned plugin still use the gateway")
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, &model.Channel{Type: constant.ChannelTypeNewAPI}, "ext-alpha"))
}

func TestSharedEndpointRebindsToBoundNewAPIExtension(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"alpha", "beta"} {
		source := strings.Replace(distributorEndpointPluginSource(key, 0), "channelTypes: [0],", "", 1)
		_, err := registry.Register(source, jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)
	pin := func(expected string) *gin.Context {
		pinned := candidates[0]
		if candidates[1].Plugin.Meta.Key == expected {
			pinned = candidates[1]
		}
		c, _ := gin.CreateTestContext(nil)
		c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: pinned.Plugin})
		c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{Generation: generation, Plugin: pinned.Plugin, Protocol: pinned.Protocol, Operation: pinned.Operation, Model: "task-model", Candidates: candidates})
		c.Set("expected_task_plugin_key", expected)
		return c
	}

	channel := &model.Channel{Id: 3, Type: constant.ChannelTypeNewAPI}
	channel.SetSetting(dto.ChannelSettings{TaskExtendPluginKeys: []string{"unrelated"}})
	assert.False(t, channelMatchesExpectedTaskPlugin(pin("alpha"), channel, "alpha"))

	channel.SetSetting(dto.ChannelSettings{TaskExtendPluginKeys: []string{"beta"}})
	c := pin("alpha")
	require.Nil(t, SetupContextForSelectedChannel(c, channel, "task-model"))
	assert.Equal(t, "beta", c.GetString("task_plugin_key"), "the only bound candidate executes")
	assert.Equal(t, "beta", c.GetString("expected_task_plugin_key"))
	assert.Equal(t, "beta", c.MustGet(jsplugin.ContextKeyPinnedEndpoint).(jsplugin.PinnedEndpoint).Plugin.Meta.Key)

	channel.SetSetting(dto.ChannelSettings{TaskExtendPluginKeys: []string{"alpha", "beta"}})
	c = pin("beta")
	require.Nil(t, SetupContextForSelectedChannel(c, channel, "task-model"))
	assert.Equal(t, "alpha", c.GetString("task_plugin_key"), "the first bound candidate executes regardless of the earlier pin")
	assert.Equal(t, "alpha", c.MustGet(jsplugin.ContextKeyPinnedEndpoint).(jsplugin.PinnedEndpoint).Plugin.Meta.Key)
}

// A task fetch route selects no channel and carries no model name. Key-scope
// routing must stay out of that path: no bound-key lookup, no second selection
// and no 5xx from a channel that was never selected.
func TestDistributeKeepsModelLessTaskRoutesOffTheKeyScopePath(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCacheEnabled })

	reached := false
	router := gin.New()
	router.GET("/v1/videos/:task_id", RequestId(), func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		c.Set("id", 7301)
	}, Distribute(), func(c *gin.Context) {
		reached = true
		c.Status(http.StatusOK)
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/videos/task_jimeng_public", nil))

	assert.True(t, reached, "the route reaches the relay handler")
	assert.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
}

func setupDistributorModelKeyRoute(t *testing.T, cached, custom bool) (*gorm.DB, *model.Channel, *model.Channel) {
	t.Helper()
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	t.Setenv("LOG_SQL_DSN", "")
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousCache, previousMaster, previousRetry := common.MemoryCacheEnabled, common.IsMasterNode, common.RetryTimes
	previousRedis := common.RedisEnabled
	previousAffinity := *operation_setting.GetChannelAffinitySetting()
	previousAutoGroups := setting.AutoGroups2JsonString()
	previousUsableGroups := setting.UserUsableGroups2JSONString()
	previousRatios := ratio_setting.GroupRatio2JSONString()
	previousMaxGroups := setting.GetMaxTokenAutoGroups()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	model.DB = db
	common.MemoryCacheEnabled, common.IsMasterNode, common.RetryTimes = cached, false, 5
	common.RedisEnabled = false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetDatabaseTypes(previousMainType, previousLogType)
		common.IsMasterNode = false
		assert.NoError(t, model.InitLogDB())
		model.LOG_DB = previousLogDB
		common.SetLogDatabaseType(previousLogType)
		common.MemoryCacheEnabled, common.IsMasterNode, common.RetryTimes = previousCache, previousMaster, previousRetry
		common.RedisEnabled = previousRedis
		*operation_setting.GetChannelAffinitySetting() = previousAffinity
		assert.NoError(t, setting.UpdateAutoGroupsByJsonString(previousAutoGroups))
		assert.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previousUsableGroups))
		assert.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousRatios))
		assert.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", previousMaxGroups)))
		if previousDB != nil {
			model.InitChannelCache()
		}
		assert.NoError(t, pool.Close())
	})
	require.NoError(t, model.InitLogDB())
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.Channel{}, &model.ChannelKeyEntry{}, &model.Ability{}, &model.ModelChannelPriority{}, &model.ModelKeyRoute{}, &model.SystemTask{}))
	operation_setting.GetChannelAffinitySetting().Enabled = false
	operation_setting.GetChannelAffinitySetting().RetryAvoidFailedChannels = true
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("2"))
	channels := []*model.Channel{
		{Id: 8101, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "channel-1", Key: "key-1\nkey-2", Models: "key-route-model", Group: "default,vip", Priority: common.GetPointer(int64(10)), ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}},
		{Id: 8102, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "channel-2", Key: "key-3\nkey-4", Models: "key-route-model", Group: "default,vip", Priority: common.GetPointer(int64(0)), ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}},
	}
	for _, channel := range channels {
		channel.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
		require.NoError(t, db.Create(channel).Error)
		require.NoError(t, model.CreateChannelKeyEntries(db, channel))
		require.Len(t, channel.KeyEntryIDs, 2)
		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", channel.Id).Update("channel_info", channel.ChannelInfo).Error)
		for _, group := range []string{"default", "vip"} {
			require.NoError(t, db.Create(&model.Ability{Group: group, Model: "key-route-model", ChannelId: channel.Id, Enabled: true, Priority: channel.Priority, Weight: 100}).Error)
		}
	}
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	if custom {
		ids := []int64{channels[1].KeyEntryIDs[0], channels[0].KeyEntryIDs[0], channels[0].KeyEntryIDs[1], channels[1].KeyEntryIDs[1]}
		for _, group := range []string{"default", "vip"} {
			order, err := model.GetModelKeyRouteOrder("key-route-model", group)
			require.NoError(t, err)
			_, err = model.SaveModelKeyRouteOrder("key-route-model", group, order.Revision, ids)
			require.NoError(t, err)
			for i, entryID := range ids {
				order, err = model.GetModelKeyRouteOrder("key-route-model", group)
				require.NoError(t, err)
				priority := int64((len(ids) - i) * 10)
				_, err = model.SaveModelKeyRouteSettings("key-route-model", group, order.Revision, entryID, &priority, nil)
				require.NoError(t, err)
			}
		}
	}
	return db, channels[0], channels[1]
}

func newDistributorModelKeyRouteContext() *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set("id", 77)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	return c
}

func seedDistributorModelKeyRouteAffinity(t *testing.T, mode, group string, channelID int) {
	t.Helper()
	*operation_setting.GetChannelAffinitySetting() = operation_setting.ChannelAffinitySetting{
		Enabled: true, DefaultTTLSeconds: 60, MaxEntries: 100, SwitchOnSuccess: true,
		RetryAvoidFailedChannels: true, FailureThreshold: 1,
		Rules: []operation_setting.ChannelAffinityRule{{
			Name: t.Name(), ModelRegex: []string{"^key-route-model$"}, SessionMode: mode,
			KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}},
		}},
	}
	seed := newDistributorModelKeyRouteContext()
	seed.Request.Header.Set("X-Session", t.Name())
	_, found := service.GetPreferredChannelByAffinity(seed, "key-route-model", group)
	require.False(t, found)
	t.Cleanup(func() { service.ClearCurrentChannelAffinityCache(seed) })
	if channelID > 0 {
		service.RecordChannelAffinity(seed, channelID)
	}
}

// distributorKeyRouteRequest builds a session-scoped request context for the
// model Key route fixture with an explicit activation flag.
func distributorKeyRouteRequest(t *testing.T, session string) *gin.Context {
	t.Helper()
	c := newDistributorModelKeyRouteContext()
	c.Request.Header.Set("X-Session", session)
	return c
}

func TestModelKeyRouteSessionKeyPinning(t *testing.T) {
	for _, mode := range []string{"prefer", "strict"} {
		t.Run(mode, func(t *testing.T) {
			db, first, second := setupDistributorModelKeyRoute(t, true, true)
			// All four Keys start in one top Priority tier, so every window's first
			// turn is the equal-weight draw across the whole tier.
			for _, entryID := range append(append([]int64{}, first.KeyEntryIDs...), second.KeyEntryIDs...) {
				order, err := model.GetModelKeyRouteOrder("key-route-model", "default")
				require.NoError(t, err)
				priority := int64(0)
				_, err = model.SaveModelKeyRouteSettings("key-route-model", "default", order.Revision, entryID, &priority, nil)
				require.NoError(t, err)
			}
			require.NoError(t, db.Model(&model.ChannelKeyEntry{}).Where("id IN ?", append(first.KeyEntryIDs, second.KeyEntryIDs...)).Update("priority", int64(0)).Error)
			require.NoError(t, model.ReloadChannelCache(t.Context()))
			*operation_setting.GetChannelAffinitySetting() = operation_setting.ChannelAffinitySetting{
				Enabled: true, DefaultTTLSeconds: 60, MaxEntries: 100, SwitchOnSuccess: true,
				RetryAvoidFailedChannels: true, FailureThreshold: 2,
				Rules: []operation_setting.ChannelAffinityRule{{
					Name: t.Name(), ModelRegex: []string{"^key-route-model$"}, SessionMode: mode,
					KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}},
				}},
			}

			// Each window's first turn draws a Key from the equal top tier; every
			// later turn of that window must reuse the same (channel, Key).
			for window := range 4 {
				session := fmt.Sprintf("window-%d", window)
				c := distributorKeyRouteRequest(t, session)
				selected, _, selectErr := service.SelectChannelForRequest(c, "key-route-model", &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "key-route-model"})
				require.Nil(t, selectErr)
				require.NotNil(t, selected)
				boundEntryID := service.RequestPolicy(c).KeyRouteEntryID
				require.Positive(t, boundEntryID)
				require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
				allocation, ok := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
				require.True(t, ok)
				assert.Equal(t, boundEntryID, allocation.EntryID)
				assert.Equal(t, selected.GetKeys()[slices.Index(selected.KeyEntryIDs, boundEntryID)], common.GetContextKeyString(c, constant.ContextKeyChannelKey))
				service.RequestPolicy(c).BeginAttempt(selected, "default")
				service.MarkRequestPolicySuccess(c, nil)
				service.RecordChannelAffinity(c, selected.Id)
				t.Cleanup(func() { service.ClearCurrentChannelAffinityCache(c) })

				for turn := range 2 {
					next := distributorKeyRouteRequest(t, session)
					nextSelected, _, nextErr := service.SelectChannelForRequest(next, "key-route-model", &service.RetryParam{Ctx: next, TokenGroup: "default", ModelName: "key-route-model"})
					require.Nil(t, nextErr)
					require.NotNil(t, nextSelected)
					assert.Equal(t, selected.Id, nextSelected.Id)
					assert.Equal(t, boundEntryID, service.RequestPolicy(next).KeyRouteEntryID, "turn %d keeps the window Key", turn)
					require.Nil(t, SetupContextForSelectedChannel(next, nextSelected, "key-route-model"))
					assert.Equal(t, common.GetContextKeyString(c, constant.ContextKeyChannelKey), common.GetContextKeyString(next, constant.ContextKeyChannelKey))
				}
			}
		})
	}
}

func TestModelKeyRouteSessionKeyRetrySwitch(t *testing.T) {
	// A strict session stops after an affinity failure by design, so the retry
	// that changes Keys only exists in the preferred session mode.
	t.Run("prefer", func(t *testing.T) {
		_, _, second := setupDistributorModelKeyRoute(t, true, true)
		*operation_setting.GetChannelAffinitySetting() = operation_setting.ChannelAffinitySetting{
			Enabled: true, DefaultTTLSeconds: 60, MaxEntries: 100, SwitchOnSuccess: true,
			RetryAvoidFailedChannels: true, FailureThreshold: 3,
			Rules: []operation_setting.ChannelAffinityRule{{
				Name: t.Name(), ModelRegex: []string{"^key-route-model$"}, SessionMode: "prefer",
				KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}},
			}},
		}
		_ = second

		c := distributorKeyRouteRequest(t, t.Name())
		retry := &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "key-route-model"}
		state := service.RequestPolicy(c)
		selected, _, selectErr := service.SelectChannelForRequest(c, "key-route-model", retry)
		require.Nil(t, selectErr)
		require.NotNil(t, selected)
		firstEntryID := state.KeyRouteEntryID
		require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
		state.BeginAttempt(selected, "default")
		service.MarkRequestPolicySuccess(c, nil)
		service.RecordChannelAffinity(c, selected.Id)
		t.Cleanup(func() { service.ClearCurrentChannelAffinityCache(c) })
		bound, found := service.GetPreferredKeyEntryByAffinity(c)
		require.True(t, found)
		require.Equal(t, firstEntryID, bound)

		// The bound Key fails upstream: its allocation is excluded for the rest
		// of this request, so the retry selects a different Key of the same
		// channel, and the successful retry rebinds the window to it.
		service.RecordChannelFailure(c)
		retry.IncreaseRetry()
		retried, _, retryErr := service.CacheGetRandomSatisfiedChannel(retry)
		require.NoError(t, retryErr)
		require.NotNil(t, retried)
		retryEntryID := state.KeyRouteEntryID
		require.NotZero(t, retryEntryID)
		require.NotEqual(t, firstEntryID, retryEntryID, "a retry must not replay the failed Key")
		require.Nil(t, SetupContextForSelectedChannel(c, retried, "key-route-model"))
		state.BeginAttempt(retried, "default")
		service.MarkRequestPolicySuccess(c, nil)
		service.RecordChannelAffinity(c, retried.Id)
		switched, found := service.GetPreferredKeyEntryByAffinity(c)
		require.True(t, found)
		assert.Equal(t, retryEntryID, switched, "SwitchOnSuccess rebinds the window to the Key that succeeded")
	})
}

func TestModelKeyRouteKeyPriorityWeight(t *testing.T) {
	t.Run("equal-priority positive-weight keys draw across the tier and Key default priority wins", func(t *testing.T) {
		for _, cached := range []bool{false, true} {
			t.Run(fmt.Sprintf("cache=%t", cached), func(t *testing.T) {
				db, first, second := setupDistributorModelKeyRoute(t, cached, false)
				order, err := model.GetModelKeyRouteOrder("key-route-model", "default")
				require.NoError(t, err)
				dbOrder := []int64{second.KeyEntryIDs[1], first.KeyEntryIDs[1], second.KeyEntryIDs[0], first.KeyEntryIDs[0]}
				_, err = model.SaveModelKeyRouteOrder("key-route-model", "default", order.Revision, dbOrder)
				require.NoError(t, err)
				seen := make(map[int64]bool, len(dbOrder))
				for range 64 {
					c := newDistributorModelKeyRouteContext()
					state := service.RequestPolicy(c)
					selected, _, selectErr := service.SelectChannelForRequest(c, "key-route-model", &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "key-route-model"})
					require.Nil(t, selectErr)
					require.NotNil(t, selected)
					assert.Contains(t, dbOrder, state.KeyRouteEntryID)
					seen[state.KeyRouteEntryID] = true
					require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
					cacheChannel, cacheErr := model.CacheGetChannel(selected.Id)
					require.NoError(t, cacheErr)
					assert.Zero(t, cacheChannel.ChannelInfo.MultiKeyPollingIndex, "exact route selection must not advance the polling cursor")
				}
				assert.Greater(t, len(seen), 1, "equal-priority default-weight keys must distribute across the tier rather than locking onto the first entry")
				require.NoError(t, db.Model(&model.ChannelKeyEntry{}).Where("id = ?", first.KeyEntryIDs[0]).Update("priority", int64(5)).Error)
				require.NoError(t, model.ReloadChannelCache(t.Context()))
				c := newDistributorModelKeyRouteContext()
				state := service.RequestPolicy(c)
				selected, _, selectErr := service.SelectChannelForRequest(c, "key-route-model", &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "key-route-model"})
				require.Nil(t, selectErr)
				require.NotNil(t, selected)
				assert.Equal(t, first.Id, selected.Id)
				assert.Equal(t, first.KeyEntryIDs[0], state.KeyRouteEntryID)
				require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
				assert.Equal(t, first.GetKeys()[0], common.GetContextKeyString(c, constant.ContextKeyChannelKey))
			})
		}
	})

	t.Run("explicit zero weight leaves the weighted draw and model override beats Key default", func(t *testing.T) {
		for _, cached := range []bool{false, true} {
			t.Run(fmt.Sprintf("cache=%t", cached), func(t *testing.T) {
				db, first, second := setupDistributorModelKeyRoute(t, cached, false)
				order, err := model.GetModelKeyRouteOrder("key-route-model", "default")
				require.NoError(t, err)
				_, err = model.SaveModelKeyRouteOrder("key-route-model", "default", order.Revision, []int64{second.KeyEntryIDs[0], first.KeyEntryIDs[0], first.KeyEntryIDs[1], second.KeyEntryIDs[1]})
				require.NoError(t, err)
				// Save a zero weight on the first saved entry (second's first Key):
				// it is removed from the positive weighted draw with its same-tier peer.
				order, err = model.GetModelKeyRouteOrder("key-route-model", "default")
				require.NoError(t, err)
				zero := uint(0)
				one := uint(1)
				_, err = model.SaveModelKeyRouteSettings("key-route-model", "default", order.Revision, second.KeyEntryIDs[0], nil, &zero)
				require.NoError(t, err)
				order, err = model.GetModelKeyRouteOrder("key-route-model", "default")
				require.NoError(t, err)
				_, err = model.SaveModelKeyRouteSettings("key-route-model", "default", order.Revision, first.KeyEntryIDs[0], nil, &one)
				require.NoError(t, err)
				order, err = model.GetModelKeyRouteOrder("key-route-model", "default")
				require.NoError(t, err)
				_, err = model.SaveModelKeyRouteSettings("key-route-model", "default", order.Revision, first.KeyEntryIDs[1], nil, &one)
				require.NoError(t, err)
				order, err = model.GetModelKeyRouteOrder("key-route-model", "default")
				require.NoError(t, err)
				_, err = model.SaveModelKeyRouteSettings("key-route-model", "default", order.Revision, second.KeyEntryIDs[1], nil, &one)
				require.NoError(t, err)
				// Key default priority lifts second's second Key above the zero-weight tier.
				require.NoError(t, db.Model(&model.ChannelKeyEntry{}).Where("id = ?", second.KeyEntryIDs[1]).Updates(map[string]any{"priority": int64(20), "weight": uint(1)}).Error)
				require.NoError(t, model.ReloadChannelCache(t.Context()))
				c := newDistributorModelKeyRouteContext()
				state := service.RequestPolicy(c)
				selected, _, selectErr := service.SelectChannelForRequest(c, "key-route-model", &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "key-route-model"})
				require.Nil(t, selectErr)
				require.NotNil(t, selected)
				assert.Equal(t, second.Id, selected.Id)
				assert.Equal(t, second.KeyEntryIDs[1], state.KeyRouteEntryID)
				require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
				assert.Equal(t, second.GetKeys()[1], common.GetContextKeyString(c, constant.ContextKeyChannelKey))

				// A model-scope priority override raises first's first Key above it.
				order, err = model.GetModelKeyRouteOrder("key-route-model", "default")
				require.NoError(t, err)
				priority := int64(30)
				_, err = model.SaveModelKeyRouteSettings("key-route-model", "default", order.Revision, first.KeyEntryIDs[0], &priority, nil)
				require.NoError(t, err)
				require.NoError(t, model.ReloadChannelCache(t.Context()))
				c = newDistributorModelKeyRouteContext()
				state = service.RequestPolicy(c)
				selected, _, selectErr = service.SelectChannelForRequest(c, "key-route-model", &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "key-route-model"})
				require.Nil(t, selectErr)
				require.NotNil(t, selected)
				assert.Equal(t, first.Id, selected.Id)
				assert.Equal(t, first.KeyEntryIDs[0], state.KeyRouteEntryID)
				require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
				assert.Equal(t, first.GetKeys()[0], common.GetContextKeyString(c, constant.ContextKeyChannelKey))
			})
		}
	})

	t.Run("pinned channel keeps pin and set-up uses its ordinary allocation", func(t *testing.T) {
		_, first, second := setupDistributorModelKeyRoute(t, false, false)
		order, err := model.GetModelKeyRouteOrder("key-route-model", "default")
		require.NoError(t, err)
		_, err = model.SaveModelKeyRouteOrder("key-route-model", "default", order.Revision, []int64{second.KeyEntryIDs[1], first.KeyEntryIDs[1], second.KeyEntryIDs[0], first.KeyEntryIDs[0]})
		require.NoError(t, err)
		order, err = model.GetModelKeyRouteOrder("key-route-model", "default")
		require.NoError(t, err)
		topPriority := int64(10)
		_, err = model.SaveModelKeyRouteSettings("key-route-model", "default", order.Revision, second.KeyEntryIDs[1], &topPriority, nil)
		require.NoError(t, err)
		c := newDistributorModelKeyRouteContext()
		service.GetChannelConstraints(c).AddPin(filterdto.ChannelPin{ChannelId: second.Id, Source: filterdto.PinSourceToken, Rank: filterdto.PinRankToken})
		state := service.RequestPolicy(c)
		selected, _, selectErr := service.SelectChannelForRequest(c, "key-route-model", &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "key-route-model"})
		require.Nil(t, selectErr)
		require.NotNil(t, selected)
		assert.Equal(t, second.Id, selected.Id)
		assert.Equal(t, second.KeyEntryIDs[1], state.KeyRouteEntryID, "a pinned channel starts with its saved route's first eligible allocation")
		require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
		assert.Equal(t, second.GetKeys()[1], common.GetContextKeyString(c, constant.ContextKeyChannelKey))
		cacheChannel, cacheErr := model.CacheGetChannel(selected.Id)
		require.NoError(t, cacheErr)
		assert.Zero(t, cacheChannel.ChannelInfo.MultiKeyPollingIndex, "exact allocation setup must not advance the polling cursor")
	})
}

func TestModelKeyRouteRuntime(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cache=%t", cached), func(t *testing.T) {
			for _, auto := range []bool{false, true} {
				t.Run(fmt.Sprintf("saved order across attempts/auto=%t", auto), func(t *testing.T) {
					_, first, second := setupDistributorModelKeyRoute(t, cached, true)
					c := newDistributorModelKeyRouteContext()
					group := "default"
					if auto {
						group = "auto"
						common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
						common.SetContextKey(c, constant.ContextKeyTokenCrossGroupRetry, true)
					}
					seedDistributorModelKeyRouteAffinity(t, "prefer", group, first.Id)
					c.Request.Header.Set("X-Session", t.Name())
					retry := &service.RetryParam{Ctx: c, TokenGroup: group, ModelName: "key-route-model"}
					state := service.RequestPolicy(c)
					for attempt, want := range []struct {
						channel *model.Channel
						index   int
					}{{second, 0}, {first, 0}, {first, 1}} {
						var selected *model.Channel
						var selectedGroup string
						if attempt == 0 {
							var selectErr *service.ChannelSelectError
							selected, selectedGroup, selectErr = service.SelectChannelForRequest(c, "key-route-model", retry)
							require.Nil(t, selectErr)
						} else {
							// HTTP retries call this directly, not SelectChannelForRequest.
							var err error
							selected, selectedGroup, err = service.CacheGetRandomSatisfiedChannel(retry)
							require.NoError(t, err)
						}
						require.NotNil(t, selected)
						assert.Equal(t, want.channel.Id, selected.Id)
						assert.Equal(t, want.channel.KeyEntryIDs[want.index], state.KeyRouteEntryID)
						if auto {
							assert.Equal(t, "vip", selectedGroup)
							assert.Equal(t, "vip", common.GetContextKeyString(c, constant.ContextKeyAutoGroup))
							assert.Zero(t, common.GetContextKeyInt(c, constant.ContextKeyAutoGroupIndex))
						}
						require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
						assert.Equal(t, want.index, common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex))
						assert.Equal(t, want.channel.GetKeys()[want.index], common.GetContextKeyString(c, constant.ContextKeyChannelKey))
						allocation, ok := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
						require.True(t, ok)
						assert.Equal(t, want.channel.KeyEntryIDs[want.index], allocation.EntryID)
						assert.Zero(t, state.KeyRouteEntryID)
						state.BeginAttempt(selected, selectedGroup)
						service.RecordChannelFailure(c)
						retry.IncreaseRetry()
					}
					assert.Equal(t, []int64{second.KeyEntryIDs[0], first.KeyEntryIDs[0], first.KeyEntryIDs[1]}, state.TriedKeyEntryIDs)
					var decisions []service.PolicyDecision
					for _, event := range state.Events() {
						if event.Decision.Reason == "model_key_route" && event.Decision.Action == "select" {
							decisions = append(decisions, event.Decision)
						}
					}
					assert.Equal(t, []service.PolicyDecision{
						{Action: "select", Reason: "model_key_route", Source: "routing"},
						{Action: "select", Reason: "model_key_route", Source: "routing"},
						{Action: "select", Reason: "model_key_route", Source: "routing"},
					}, decisions)
				})
			}

			for _, tc := range []struct {
				name        string
				noCustom    bool
				exhausted   bool
				pinned      bool
				disabled    bool
				scoped      bool
				boundOther  bool
				boundSelf   bool
				boundRetry  bool
				unavailable bool
				exclusion   string
				filtered    bool
			}{
				{name: "no saved order", noCustom: true},
				{name: "exhausted saved order falls back to ordinary routing", exhausted: true},
				{name: "pin wins", pinned: true},
				{name: "disabled Key is skipped", disabled: true},
				{name: "Key outside model scope is skipped", scoped: true},
				{name: "Key bound to another user is skipped", boundOther: true},
				{name: "bound user Key wins", boundSelf: true},
				{name: "public route cannot displace a bound Key on retry", boundSelf: true, boundRetry: true},
				{name: "mapped unavailable Key is skipped", unavailable: true},
				{name: "saturated channel is skipped", exclusion: "saturated"},
				{name: "capacity rejected channel is skipped", exclusion: "capacity"},
				{name: "upstream busy channel is skipped", exclusion: "busy"},
				{name: "budget rejected channel is skipped", exclusion: "budget"},
				{name: "request filter wins", filtered: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					db, first, second := setupDistributorModelKeyRoute(t, cached, !tc.noCustom)
					if tc.disabled || tc.scoped || tc.boundOther || tc.boundSelf {
						updates := map[string]any{}
						channel, index := second, 0
						switch {
						case tc.disabled:
							updates["status"] = common.ChannelStatusManuallyDisabled
						case tc.scoped:
							updates["scope_mode"], updates["models"] = "allowlist", `["other-model"]`
						case tc.boundOther:
							updates["bound_user_id"] = 78
						case tc.boundSelf:
							channel, index = first, 1
							updates["bound_user_id"] = 77
						}
						require.NoError(t, db.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[index]).Updates(updates).Error)
					}
					if tc.unavailable {
						second.ChannelInfo.ModelUnavailable = []model.ChannelModelUnavailability{{UpstreamModel: "mapped-route-model", KeyFingerprint: model.ChannelKeyFingerprint("key-3")}}
						require.NoError(t, db.Model(&model.ChannelKeyEntry{}).Where("id = ?", second.KeyEntryIDs[0]).Update("model_mapping", `{"key-route-model":"mapped-route-model"}`).Error)
						require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", second.Id).Update("channel_info", second.ChannelInfo).Error)
					}
					if tc.filtered {
						second.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: false})
						require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", second.Id).Update("setting", second.Setting).Error)
					}
					require.NoError(t, model.ReloadChannelCache(t.Context()))
					c := newDistributorModelKeyRouteContext()
					state := service.RequestPolicy(c)
					state.KeyRouteEntryID = second.KeyEntryIDs[0]
					if tc.exhausted {
						state.TriedKeyEntryIDs = append(append([]int64{}, first.KeyEntryIDs...), second.KeyEntryIDs...)
					}
					if tc.pinned {
						service.GetChannelConstraints(c).AddPin(filterdto.ChannelPin{ChannelId: first.Id, Source: filterdto.PinSourceToken, Rank: filterdto.PinRankToken})
					}
					switch tc.exclusion {
					case "saturated":
						state.SaturatedChannelIDs = []int{second.Id}
					case "capacity":
						state.CapacityRejectedChannelIDs = []int{second.Id}
					case "busy":
						state.UpstreamBusyChannelIDs = []int{second.Id}
					case "budget":
						state.BudgetRejectedChannelIDs = []int{second.Id}
					}
					if tc.filtered {
						service.GetChannelConstraints(c).AddFilter(filterdto.ChannelFilter{Kind: filterdto.FilterResponsesWebSocket})
					}
					if tc.boundRetry {
						state.CapacityRejectedChannelIDs = []int{second.Id}
					}
					selected, _, selectErr := service.SelectChannelForRequest(c, "key-route-model", &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "key-route-model"})
					require.Nil(t, selectErr)
					require.NotNil(t, selected)
					assert.Equal(t, first.Id, selected.Id)
					if tc.pinned && !tc.noCustom && !tc.exhausted {
						assert.Equal(t, first.KeyEntryIDs[0], state.KeyRouteEntryID, "a pinned channel starts with its saved route's first eligible allocation")
					} else if tc.noCustom || tc.exhausted {
						assert.Zero(t, state.KeyRouteEntryID, "no-order paths clear a stale forced allocation")
					} else if tc.boundSelf {
						assert.Equal(t, first.KeyEntryIDs[1], state.KeyRouteEntryID, "the user-bound Key is the only eligible allocation of its channel")
					} else {
						assert.Equal(t, first.KeyEntryIDs[0], state.KeyRouteEntryID)
					}
					require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
					index := 0
					if tc.boundSelf {
						index = 1
						assert.Equal(t, !tc.boundRetry, service.UserBoundChannelRouted(c))
					}
					assert.Equal(t, first.GetKeys()[index], common.GetContextKeyString(c, constant.ContextKeyChannelKey))
				})
			}

			for _, tc := range []struct {
				name, mode string
				hit        bool
				noCustom   bool
				unusable   bool
				pinned     bool
				bound      bool
				missing    bool
				exhausted  bool
			}{
				{name: "saved route overrides preferred affinity", mode: "prefer", hit: true},
				{name: "new preferred session uses saved route", mode: "prefer"},
				{name: "no saved route keeps affinity", mode: "prefer", hit: true, noCustom: true},
				{name: "new Key after disabled saved allocations overrides affinity", mode: "prefer", hit: true, unusable: true},
				{name: "no untried routed Key keeps affinity", mode: "prefer", hit: true, unusable: true, exhausted: true},
				{name: "strict session keeps affinity", mode: "strict", hit: true},
				{name: "unavailable strict binding does not use saved route", mode: "strict", hit: true, missing: true},
				{name: "new strict session uses saved route", mode: "strict"},
				{name: "explicit pin stays ahead of route and affinity", mode: "prefer", hit: true, pinned: true},
				{name: "user-bound Key stays ahead of route and affinity", mode: "prefer", hit: true, bound: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					db, first, second := setupDistributorModelKeyRoute(t, cached, !tc.noCustom)
					if !tc.noCustom {
						order, err := model.GetModelKeyRouteOrder("key-route-model", "default")
						require.NoError(t, err)
						affIDs := []int64{second.KeyEntryIDs[1], second.KeyEntryIDs[0], first.KeyEntryIDs[0], first.KeyEntryIDs[1]}
						_, err = model.SaveModelKeyRouteOrder("key-route-model", "default", order.Revision, affIDs)
						require.NoError(t, err)
						for i, entryID := range affIDs {
							order, err = model.GetModelKeyRouteOrder("key-route-model", "default")
							require.NoError(t, err)
							priority := int64((len(affIDs) - i) * 10)
							_, err = model.SaveModelKeyRouteSettings("key-route-model", "default", order.Revision, entryID, &priority, nil)
							require.NoError(t, err)
						}
					}
					var newKey *model.ChannelKeyEntry
					if tc.unusable {
						// A new Key serves affinity but is absent from the saved order;
						// all the saved allocations have since been disabled.
						for _, channel := range []*model.Channel{first, second} {
							require.NoError(t, db.Model(&model.ChannelKeyEntry{}).Where("id IN ?", channel.KeyEntryIDs).
								Update("status", common.ChannelStatusManuallyDisabled).Error)
						}
						newKey = &model.ChannelKeyEntry{
							ChannelId: first.Id, Position: 2, Key: "new-affinity-key",
							ScopeMode: "all", Models: "[]", Status: common.ChannelStatusEnabled,
						}
						require.NoError(t, db.Create(newKey).Error)
					}
					if tc.bound {
						require.NoError(t, db.Model(&model.ChannelKeyEntry{}).Where("id = ?", first.KeyEntryIDs[1]).Update("bound_user_id", 77).Error)
					}
					require.NoError(t, model.ReloadChannelCache(t.Context()))
					affinityChannelID := 0
					if tc.hit {
						affinityChannelID = first.Id
					}
					if tc.missing {
						affinityChannelID = 99999
					}
					seedDistributorModelKeyRouteAffinity(t, tc.mode, "default", affinityChannelID)
					c := newDistributorModelKeyRouteContext()
					c.Request.Header.Set("X-Session", t.Name())
					if tc.exhausted {
						service.RequestPolicy(c).TriedKeyEntryIDs = []int64{newKey.Id}
					}
					if tc.pinned {
						service.GetChannelConstraints(c).AddPin(filterdto.ChannelPin{ChannelId: first.Id, Source: filterdto.PinSourceToken, Rank: filterdto.PinRankToken})
					}
					selected, group, selectErr := service.SelectChannelForRequest(c, "key-route-model", &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "key-route-model"})
					if tc.missing {
						require.NotNil(t, selectErr)
						assert.Equal(t, "strict_session_binding_unavailable", selectErr.Message)
						assert.Nil(t, selected)
						assert.Zero(t, service.RequestPolicy(c).KeyRouteEntryID)
						return
					}
					require.Nil(t, selectErr)
					require.NotNil(t, selected)
					state := service.RequestPolicy(c)
					if tc.unusable && !tc.exhausted {
						assert.Equal(t, first.Id, selected.Id)
						assert.Equal(t, newKey.Id, state.KeyRouteEntryID)
						require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
						assert.Equal(t, "new-affinity-key", common.GetContextKeyString(c, constant.ContextKeyChannelKey))
						return
					}
					routed := !tc.noCustom && !tc.unusable && !tc.pinned && !tc.bound && (!tc.hit || tc.mode != "strict")
					if tc.pinned && !tc.noCustom && !tc.unusable {
						routed = false
					}
					if tc.pinned && !tc.noCustom && !tc.unusable {
						assert.Equal(t, first.Id, selected.Id)
						assert.Equal(t, first.KeyEntryIDs[0], state.KeyRouteEntryID, "a pinned channel starts with its saved route's first eligible allocation")
						require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
						assert.Equal(t, "key-1", common.GetContextKeyString(c, constant.ContextKeyChannelKey))
						return
					}
					if tc.mode == "strict" && tc.hit && !tc.noCustom && !tc.unusable {
						assert.Equal(t, first.Id, selected.Id)
						assert.Equal(t, first.KeyEntryIDs[0], state.KeyRouteEntryID, "a strict session keeps its channel but starts with its saved route's first eligible allocation")
						require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
						assert.Equal(t, "key-1", common.GetContextKeyString(c, constant.ContextKeyChannelKey))
						return
					}
					if tc.bound && !tc.noCustom && !tc.unusable {
						assert.Equal(t, first.Id, selected.Id)
						assert.Equal(t, first.KeyEntryIDs[1], state.KeyRouteEntryID, "the user-bound Key is the only eligible allocation of its channel")
						require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
						assert.Equal(t, "key-2", common.GetContextKeyString(c, constant.ContextKeyChannelKey))
						assert.True(t, service.UserBoundChannelRouted(c))
						return
					}
					if !routed {
						assert.Equal(t, first.Id, selected.Id)
						assert.Zero(t, state.KeyRouteEntryID)
						for _, event := range state.Events() {
							assert.Zero(t, event.SkippedAffinityChannelID)
						}
						require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
						if tc.unusable {
							assert.Equal(t, "new-affinity-key", common.GetContextKeyString(c, constant.ContextKeyChannelKey))
						}
						if tc.bound {
							assert.Equal(t, "key-2", common.GetContextKeyString(c, constant.ContextKeyChannelKey))
							assert.True(t, service.UserBoundChannelRouted(c))
						}
						return
					}
					assert.Equal(t, second.Id, selected.Id)
					assert.Equal(t, second.KeyEntryIDs[1], state.KeyRouteEntryID)
					var skipped []int
					for _, event := range state.Events() {
						if event.Decision.Reason == "model_key_route" && event.SkippedAffinityChannelID > 0 {
							assert.Equal(t, "skip_affinity", event.Decision.Action)
							assert.Equal(t, second.Id, event.ChannelID)
							encoded, err := common.Marshal(event)
							require.NoError(t, err)
							assert.Contains(t, string(encoded), fmt.Sprintf(`"skipped_affinity_channel_id":%d`, first.Id))
							skipped = append(skipped, event.SkippedAffinityChannelID)
						}
					}
					if tc.hit {
						assert.Equal(t, []int{first.Id}, skipped)
					} else {
						assert.Empty(t, skipped)
					}
					require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
					assert.Equal(t, 1, common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex))
					assert.Equal(t, "key-4", common.GetContextKeyString(c, constant.ContextKeyChannelKey))
					state.BeginAttempt(selected, group)
					service.MarkRequestPolicySuccess(c, nil)
					service.RecordChannelAffinity(c, selected.Id)
					check := newDistributorModelKeyRouteContext()
					check.Request.Header.Set("X-Session", t.Name())
					preferred, found := service.GetPreferredChannelByAffinity(check, "key-route-model", "default")
					require.True(t, found)
					assert.Equal(t, second.Id, preferred, "a routed success still records affinity")
					if tc.mode == "prefer" && tc.hit {
						// An administrator reorders the same session back to channel A.
						order, err := model.GetModelKeyRouteOrder("key-route-model", "default")
						require.NoError(t, err)
						reordered := []int64{first.KeyEntryIDs[1], first.KeyEntryIDs[0], second.KeyEntryIDs[0], second.KeyEntryIDs[1]}
						_, err = model.SaveModelKeyRouteOrder("key-route-model", "default", order.Revision, reordered)
						require.NoError(t, err)
						for i, entryID := range reordered {
							order, err = model.GetModelKeyRouteOrder("key-route-model", "default")
							require.NoError(t, err)
							priority := int64((len(reordered) - i) * 10)
							_, err = model.SaveModelKeyRouteSettings("key-route-model", "default", order.Revision, entryID, &priority, nil)
							require.NoError(t, err)
						}
						next := newDistributorModelKeyRouteContext()
						next.Request.Header.Set("X-Session", t.Name())
						selected, _, selectErr = service.SelectChannelForRequest(next, "key-route-model", &service.RetryParam{Ctx: next, TokenGroup: "default", ModelName: "key-route-model"})
						require.Nil(t, selectErr)
						require.NotNil(t, selected)
						assert.Equal(t, first.Id, selected.Id, "the next request follows the new saved route, not the last affinity")
						assert.Equal(t, first.KeyEntryIDs[1], service.RequestPolicy(next).KeyRouteEntryID)
						require.Nil(t, SetupContextForSelectedChannel(next, selected, "key-route-model"))
						assert.Equal(t, "key-2", common.GetContextKeyString(next, constant.ContextKeyChannelKey))

						order, err = model.GetModelKeyRouteOrder("key-route-model", "default")
						require.NoError(t, err)
						_, err = model.ResetModelKeyRouteOrder("key-route-model", "default", order.Revision)
						require.NoError(t, err)
						withoutRoute := newDistributorModelKeyRouteContext()
						withoutRoute.Request.Header.Set("X-Session", t.Name())
						selected, _, selectErr = service.SelectChannelForRequest(withoutRoute, "key-route-model", &service.RetryParam{Ctx: withoutRoute, TokenGroup: "default", ModelName: "key-route-model"})
						require.Nil(t, selectErr)
						require.NotNil(t, selected)
						assert.Equal(t, second.Id, selected.Id, "without a saved route the successful affinity still applies")
						assert.Equal(t, second.KeyEntryIDs[1], service.RequestPolicy(withoutRoute).KeyRouteEntryID, "without a saved route the bound Key keeps its session")
						require.Nil(t, SetupContextForSelectedChannel(withoutRoute, selected, "key-route-model"))
						assert.Equal(t, "key-4", common.GetContextKeyString(withoutRoute, constant.ContextKeyChannelKey))
					}
				})
			}

			for _, tc := range []struct {
				name           string
				groups         []string
				resetDefault   bool
				wantGroup      string
				wantGroupIndex int
			}{
				{name: "first permitted route", groups: []string{"vip", "default"}, wantGroup: "vip"},
				{name: "later group route before earlier group affinity", groups: []string{"default", "vip"}, resetDefault: true, wantGroup: "vip", wantGroupIndex: 1},
				{name: "unpermitted route is ignored", groups: []string{"default"}, resetDefault: true, wantGroup: "default"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					_, first, second := setupDistributorModelKeyRoute(t, cached, true)
					if tc.resetDefault {
						order, err := model.GetModelKeyRouteOrder("key-route-model", "default")
						require.NoError(t, err)
						_, err = model.ResetModelKeyRouteOrder("key-route-model", "default", order.Revision)
						require.NoError(t, err)
					}
					seedDistributorModelKeyRouteAffinity(t, "prefer", "auto", first.Id)
					c := newDistributorModelKeyRouteContext()
					c.Request.Header.Set("X-Session", t.Name())
					common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, tc.groups)
					common.SetContextKey(c, constant.ContextKeyTokenCrossGroupRetry, true)
					selected, group, selectErr := service.SelectChannelForRequest(c, "key-route-model", &service.RetryParam{Ctx: c, TokenGroup: "auto", ModelName: "key-route-model"})
					require.Nil(t, selectErr)
					require.NotNil(t, selected)
					assert.Equal(t, tc.wantGroup, group)
					assert.Equal(t, tc.wantGroup, common.GetContextKeyString(c, constant.ContextKeyAutoGroup))
					assert.Equal(t, tc.wantGroupIndex, common.GetContextKeyInt(c, constant.ContextKeyAutoGroupIndex))
					if tc.wantGroup == "vip" {
						assert.Equal(t, second.Id, selected.Id)
						assert.Equal(t, second.KeyEntryIDs[0], service.RequestPolicy(c).KeyRouteEntryID)
					} else {
						assert.Equal(t, first.Id, selected.Id)
						assert.Zero(t, service.RequestPolicy(c).KeyRouteEntryID)
					}
					require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
				})
			}

			t.Run("a Key added after the saved order is tried before the ordinary fallback", func(t *testing.T) {
				db, first, second := setupDistributorModelKeyRoute(t, cached, true)
				// A third channel gains the model after the order was saved: it is
				// appended after every saved Key at the highest priority.
				late := &model.Channel{
					Id: 8103, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "channel-3",
					Key: "key-5", Models: "key-route-model", Group: "default,vip", Priority: common.GetPointer(int64(500)),
				}
				require.NoError(t, db.Create(late).Error)
				require.NoError(t, model.CreateChannelKeyEntries(db, late))
				require.Len(t, late.KeyEntryIDs, 1)
				require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", late.Id).Update("channel_info", late.ChannelInfo).Error)
				require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "key-route-model", ChannelId: late.Id, Enabled: true, Priority: late.Priority, Weight: 100}).Error)
				require.NoError(t, model.ReloadChannelCache(t.Context()))
				c := newDistributorModelKeyRouteContext()
				retry := &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "key-route-model"}
				state := service.RequestPolicy(c)
				for attempt, want := range []struct {
					channel *model.Channel
					index   int
				}{{second, 0}, {first, 0}, {first, 1}, {second, 1}, {late, 0}} {
					var selected *model.Channel
					if attempt == 0 {
						var selectErr *service.ChannelSelectError
						selected, _, selectErr = service.SelectChannelForRequest(c, "key-route-model", retry)
						require.Nil(t, selectErr)
					} else {
						var err error
						selected, _, err = service.CacheGetRandomSatisfiedChannel(retry)
						require.NoError(t, err)
					}
					require.NotNil(t, selected)
					assert.Equal(t, want.channel.Id, selected.Id)
					// Saved allocations and appended Keys both report the exact
					// ChannelKeyEntry they selected, so setup forces that Key.
					assert.Equal(t, want.channel.KeyEntryIDs[want.index], state.KeyRouteEntryID)
					require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
					assert.Equal(t, want.index, common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex))
					state.BeginAttempt(selected, "default")
					service.RecordChannelFailure(c)
					retry.IncreaseRetry()
				}
				assert.Equal(t, []int64{second.KeyEntryIDs[0], first.KeyEntryIDs[0], first.KeyEntryIDs[1], second.KeyEntryIDs[1], late.KeyEntryIDs[0]}, state.TriedKeyEntryIDs)
			})

			t.Run("auto groups resolve saved routes before ordinary fallback", func(t *testing.T) {
				_, _, second := setupDistributorModelKeyRoute(t, cached, true)
				order, err := model.GetModelKeyRouteOrder("key-route-model", "default")
				require.NoError(t, err)
				_, err = model.ResetModelKeyRouteOrder("key-route-model", "default", order.Revision)
				require.NoError(t, err)
				c := newDistributorModelKeyRouteContext()
				common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, []string{"default", "vip"})
				selected, group, selectErr := service.SelectChannelForRequest(c, "key-route-model", &service.RetryParam{Ctx: c, TokenGroup: "auto", ModelName: "key-route-model"})
				require.Nil(t, selectErr)
				require.NotNil(t, selected)
				assert.Equal(t, second.Id, selected.Id)
				assert.Equal(t, "vip", group)
				assert.Equal(t, "vip", common.GetContextKeyString(c, constant.ContextKeyAutoGroup))
				assert.Equal(t, 1, common.GetContextKeyInt(c, constant.ContextKeyAutoGroupIndex))
				require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
				assert.Equal(t, "key-3", common.GetContextKeyString(c, constant.ContextKeyChannelKey))
			})

			t.Run("auto capacity rejection restores group", func(t *testing.T) {
				_, first, second := setupDistributorModelKeyRoute(t, cached, true)
				common.RetryTimes = 0
				seedDistributorModelKeyRouteAffinity(t, "prefer", "auto", first.Id)
				c := newDistributorModelKeyRouteContext()
				c.Request.Header.Set("X-Session", t.Name())
				common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, []string{"default", "vip"})
				common.SetContextKey(c, constant.ContextKeyTokenCrossGroupRetry, true)
				retry := &service.RetryParam{Ctx: c, TokenGroup: "auto", ModelName: "key-route-model"}
				selected, _, selectErr := service.SelectChannelForRequest(c, "key-route-model", retry)
				require.Nil(t, selectErr)
				require.NotNil(t, selected)
				assert.Equal(t, second.Id, selected.Id)
				assert.Equal(t, 1, common.GetContextKeyInt(c, constant.ContextKeyAutoGroupIndex))
				require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
				capacityErr := types.NewError(errors.New("saturated"), types.ErrorCodeChannelCapacitySaturated)
				require.True(t, service.RetryChannelAdmission(c, selected.Id, capacityErr, retry))
				assert.Zero(t, common.GetContextKeyInt(c, constant.ContextKeyAutoGroupIndex))
				selected, group, err := service.CacheGetRandomSatisfiedChannel(retry)
				require.NoError(t, err)
				require.NotNil(t, selected)
				assert.Equal(t, first.Id, selected.Id)
				assert.Equal(t, "default", group)
				require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
				require.Len(t, service.RequestPolicy(c).TriedKeyEntryIDs, 2)
				assert.Equal(t, first.KeyEntryIDs[0], service.RequestPolicy(c).TriedKeyEntryIDs[1])
			})

			t.Run("hidden saved and appended Keys still forward through the runtime", func(t *testing.T) {
				db, first, second := setupDistributorModelKeyRoute(t, cached, true)
				require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", second.Id).UpdateColumn("hidden", true).Error)
				require.NoError(t, model.ReloadChannelCache(t.Context()))
				console, err := model.GetModelKeyRouteOrder("key-route-model", "default")
				require.NoError(t, err)
				for _, item := range console.Items {
					assert.NotEqual(t, second.Id, item.ChannelID, "the management projection hides the source")
				}
				c := newDistributorModelKeyRouteContext()
				selected, _, selectErr := service.SelectChannelForRequest(c, "key-route-model", &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "key-route-model"})
				require.Nil(t, selectErr)
				require.NotNil(t, selected)
				assert.Equal(t, second.Id, selected.Id, "saved routing still starts with the hidden source")
				require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
				assert.Equal(t, "key-3", common.GetContextKeyString(c, constant.ContextKeyChannelKey))
				state := service.RequestPolicy(c)
				state.TriedKeyEntryIDs = append(append([]int64{}, first.KeyEntryIDs...), second.KeyEntryIDs...)
				updated, err := model.UpdateChannelKeyAllocations(second.Id, second.ChannelInfo.KeyEntryRevision, func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
					return append(entries, model.ChannelKeyEntry{Key: "new-hidden-forward-key", Status: common.ChannelStatusEnabled}), nil, nil
				})
				require.NoError(t, err)
				selected, _, err = service.CacheGetRandomSatisfiedChannel(&service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "key-route-model"})
				require.NoError(t, err)
				require.NotNil(t, selected)
				assert.Equal(t, second.Id, selected.Id)
				assert.Equal(t, updated.KeyEntryIDs[2], state.KeyRouteEntryID)
				require.Nil(t, SetupContextForSelectedChannel(c, selected, "key-route-model"))
				assert.Equal(t, "new-hidden-forward-key", common.GetContextKeyString(c, constant.ContextKeyChannelKey), "appended hidden Keys retain exact selected allocation identity")
			})

			t.Run("setup retains eligibility and consumes forced ID", func(t *testing.T) {
				_, first, second := setupDistributorModelKeyRoute(t, cached, true)
				c := newDistributorModelKeyRouteContext()
				state := service.RequestPolicy(c)
				state.KeyRouteEntryID = first.KeyEntryIDs[0]
				excluded := []int64{first.KeyEntryIDs[0]}
				setupErr := SetupContextForSelectedChannelExcluding(c, first, "key-route-model", excluded)
				require.NotNil(t, setupErr)
				assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, setupErr.GetErrorCode())
				assert.Equal(t, []int64{first.KeyEntryIDs[0]}, excluded)
				assert.Zero(t, state.KeyRouteEntryID)
				assert.Empty(t, state.TriedKeyEntryIDs)
				state.KeyRouteEntryID = second.KeyEntryIDs[0]
				require.Nil(t, SetupContextForSelectedChannel(c, first, "key-route-model"))
				assert.Zero(t, state.KeyRouteEntryID)
				assert.Equal(t, []int64{first.KeyEntryIDs[0]}, state.TriedKeyEntryIDs)
				state.KeyRouteEntryID = first.KeyEntryIDs[0]
				require.Nil(t, SetupContextForSelectedChannel(c, first, "key-route-model"))
				assert.Equal(t, []int64{first.KeyEntryIDs[0]}, state.TriedKeyEntryIDs, "repeated setup records an allocation only once")
			})
		})
	}
}
