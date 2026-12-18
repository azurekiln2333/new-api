package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newAdvancedCustomModelListChannel(baseURL string, key string, upstreamPath string, auth *dto.AdvancedCustomRouteAuth) *model.Channel {
	config := &dto.AdvancedCustomConfig{
		Routes: []dto.AdvancedCustomRoute{
			{
				IncomingPath: dto.AdvancedCustomModelListPath,
				UpstreamPath: upstreamPath,
				Converter:    "none",
				Auth:         auth,
			},
		},
	}
	channel := &model.Channel{
		Type:    constant.ChannelTypeAdvancedCustom,
		Key:     key,
		BaseURL: &baseURL,
	}
	channel.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: config})
	return channel
}

func TestSingleKeyDiscoveryKeepsSelectedMappingAndChannelInheritance(t *testing.T) {
	channelMapping := `{"alias":"channel-upstream","shared":"channel-shared"}`
	firstMapping := `{"alias":"first-upstream"}`
	lastMapping := `{"alias":"Last-Upstream"}`
	channel := &model.Channel{Key: "first\ninherit\nlast", Models: "alias,shared", ModelMapping: &channelMapping,
		KeyEntryIDs: []int64{101, 102, 103}, KeyEntryRevisions: []int64{1, 1, 1},
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 3,
			MultiKeyModelMappings: map[int]string{0: firstMapping, 2: lastMapping}}}
	for _, tc := range []struct {
		name   string
		key    string
		index  []int
		mapped string
	}{
		{name: "ad hoc credential inherits", key: "typed", mapped: "channel-upstream"},
		{name: "selected inheriting key", key: "inherit", index: []int{1}, mapped: "channel-upstream"},
		{name: "selected nonzero key", key: "last", index: []int{2}, mapped: "Last-Upstream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discovery := newSingleKeyChannel(channel, tc.key, tc.index...)
			assert.Equal(t, tc.key, discovery.Key)
			if len(tc.index) == 0 {
				assert.Empty(t, discovery.KeyEntryIDs)
				assert.Empty(t, discovery.KeyEntryRevisions)
				assert.Empty(t, discovery.ChannelInfo.MultiKeyModelMappings)
			} else {
				index := tc.index[0]
				assert.Equal(t, []int64{channel.KeyEntryIDs[index]}, discovery.KeyEntryIDs)
				assert.Equal(t, []int64{channel.KeyEntryRevisions[index]}, discovery.KeyEntryRevisions)
			}
			resolved, ok := discovery.RoutingUpstreamModelNameForKey(0, "alias")
			require.True(t, ok)
			assert.Equal(t, tc.mapped, resolved, "discovery must not inherit another allocation's position-zero override")
			resolved, ok = discovery.RoutingUpstreamModelNameForKey(0, "shared")
			require.True(t, ok)
			assert.Equal(t, "channel-shared", resolved)
			if discovery.ChannelInfo.MultiKeyModelMappings != nil {
				discovery.ChannelInfo.MultiKeyModelMappings[0] = `{"alias":"draft"}`
			}
			assert.Equal(t, map[int]string{0: firstMapping, 2: lastMapping}, channel.ChannelInfo.MultiKeyModelMappings)
			assert.Equal(t, "first\ninherit\nlast", channel.Key)
			assert.True(t, channel.ChannelInfo.IsMultiKey)
		})
	}
}

func TestParseOpenAIModelIDsStrictResponseContract(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		want      []string
		wantError string
	}{
		{name: "malformed JSON", body: `{"data":`, wantError: "invalid OpenAI Models response"},
		{name: "missing data", body: `{"object":"list"}`, wantError: "data is required"},
		{name: "null data", body: `{"data":null}`, wantError: "data is required"},
		{name: "empty data", body: `{"data":[]}`, wantError: "no valid model IDs"},
		{name: "missing ID", body: `{"data":[{}]}`, wantError: "model ID is required"},
		{name: "null entry", body: `{"data":[null]}`, wantError: "model ID is required"},
		{name: "all IDs empty", body: `{"data":[{"id":""},{"id":"   "}]}`, wantError: "model ID is required"},
		{name: "mixed invalid entry", body: `{"data":[{"id":"valid"},{}]}`, wantError: "model ID is required"},
		{name: "error envelope", body: `{"data":[],"error":{"message":"private"}}`, wantError: "upstream returned an error response"},
		{name: "failed envelope", body: `{"data":[],"success":false}`, wantError: "upstream returned an error response"},
		{
			name: "normalizes valid IDs",
			body: `{"data":[{"id":" gpt-4.1 "},{"id":"gpt-4.1"},{"id":"o3"}]}`,
			want: []string{"gpt-4.1", "o3"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			models, err := parseOpenAIModelIDs([]byte(test.body))
			if test.wantError != "" {
				require.ErrorContains(t, err, test.wantError)
				require.Nil(t, models)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.want, models)
		})
	}
	models, err := parseAuthoritativeOpenAIModelIDs([]byte(`{"data":[]}`))
	require.NoError(t, err)
	assert.Empty(t, models, "an explicit valid empty inventory remains authoritative")
}

func TestFetchAdvancedCustomModelsAppliesHeaderOverrideAfterRouteAuth(t *testing.T) {
	type receivedRequest struct {
		Headers http.Header
		Host    string
	}
	received := make(chan receivedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- receivedRequest{Headers: r.Header.Clone(), Host: r.Host}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4.1"}]}`))
	}))
	defer server.Close()

	channel := newAdvancedCustomModelListChannel(server.URL, "secret-key", "/provider/models", &dto.AdvancedCustomRouteAuth{
		Type:  dto.AdvancedCustomAuthTypeHeader,
		Name:  "X-Route-Key",
		Value: "route-{api_key}",
	})
	headerOverride := `{
		"X-Route-Key":"global-{api_key}",
		"X-Static":"static-value",
		"X-Client":"{client_header:X-Client}",
		"Host":"models.example.test",
		"*":""
	}`
	channel.HeaderOverride = &headerOverride

	models, err := fetchChannelUpstreamModelIDs(channel)
	require.NoError(t, err)
	require.Equal(t, []string{"gpt-4.1"}, models)

	request := <-received
	require.Equal(t, "global-secret-key", request.Headers.Get("X-Route-Key"))
	require.Equal(t, "static-value", request.Headers.Get("X-Static"))
	require.Empty(t, request.Headers.Get("X-Client"))
	require.Equal(t, "models.example.test", request.Host)
}

func TestFetchAdvancedCustomModelsUsesEnabledSavedMultiKey(t *testing.T) {
	authorization := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization <- r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4.1-mini"}]}`))
	}))
	defer server.Close()

	channel := newAdvancedCustomModelListChannel(server.URL, "disabled-key\nenabled-key", "/v1/models", nil)
	channel.ChannelInfo = model.ChannelInfo{
		IsMultiKey: true,
		MultiKeyStatusList: map[int]int{
			0: common.ChannelStatusManuallyDisabled,
			1: common.ChannelStatusEnabled,
		},
	}

	models, err := fetchChannelUpstreamModelIDs(channel)
	require.NoError(t, err)
	require.Equal(t, []string{"gpt-4.1-mini"}, models)
	require.Equal(t, "Bearer enabled-key", <-authorization)
}

func TestFetchAdvancedCustomModelsRejectsNonOKResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"data":[{"id":"must-not-be-used"}]}`))
	}))
	defer server.Close()

	channel := newAdvancedCustomModelListChannel(server.URL, "secret-key", "/v1/models", nil)
	models, err := fetchChannelUpstreamModelIDs(channel)
	require.ErrorContains(t, err, "status code: 502")
	require.Nil(t, models)
}

func TestFetchAdvancedCustomModelsRedactsQueryKeyFromTransportErrors(t *testing.T) {
	const secret = "secret key/+"
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	baseURL := server.URL
	server.Close()

	channel := newAdvancedCustomModelListChannel(baseURL, secret, "/v1/models", &dto.AdvancedCustomRouteAuth{
		Type:  dto.AdvancedCustomAuthTypeQuery,
		Name:  "custom-token",
		Value: "prefix-{api_key}",
	})

	_, err := fetchChannelUpstreamModelIDs(channel)
	require.Error(t, err)
	require.NotContains(t, err.Error(), secret)
	require.NotContains(t, err.Error(), "custom-token")
	require.NotContains(t, err.Error(), "prefix-")

	direct := sanitizeFetchModelsError(&url.Error{
		Op:  http.MethodGet,
		URL: baseURL + "/v1/models?custom-token=prefix-" + url.QueryEscape(secret),
		Err: errors.New("connection refused"),
	}, secret)
	require.EqualError(t, direct, "connection refused")

	queryValue := "prefix-" + secret
	queryError := sanitizeAdvancedCustomRequestError(
		errors.New("dial "+queryValue+": connection refused"),
		queryValue,
		baseURL+"/v1/models?custom-token="+url.QueryEscape(queryValue),
	)
	require.NotContains(t, queryError.Error(), queryValue)
	require.EqualError(t, queryError, "dial [REDACTED]: connection refused")
}

func TestFetchOrdinaryOpenAIModelsRequiresExplicitInventory(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		wantErr string
	}{
		{name: "empty inventory", body: `{"object":"list","data":[]}`},
		{name: "missing inventory", body: `{"object":"list"}`, wantErr: "invalid OpenAI Models response: data is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			baseURL := server.URL
			channel := &model.Channel{
				Type:    constant.ChannelTypeOpenAI,
				Key:     "ordinary-key",
				BaseURL: &baseURL,
			}
			models, err := fetchChannelUpstreamModelIDs(channel)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Empty(t, models)
		})
	}
}

func TestFetchModelsAdvancedCustomCreatePreview(t *testing.T) {
	receivedAuthorization := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAuthorization <- r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data":[{"id":"preview-model"}]}`))
	}))
	defer server.Close()

	config := dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
		IncomingPath: dto.AdvancedCustomModelListPath,
		UpstreamPath: "/preview/models",
		Converter:    "none",
	}}}
	configBytes, err := common.Marshal(config)
	require.NoError(t, err)
	rawConfig := string(configBytes)
	baseURL := server.URL
	emptyProxy := ""
	req := fetchModelsRequest{
		BaseURL:        &baseURL,
		Type:           constant.ChannelTypeAdvancedCustom,
		Key:            "create-preview-key",
		AdvancedCustom: &rawConfig,
		Proxy:          &emptyProxy,
	}
	body, err := common.Marshal(req)
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", bytes.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	FetchModels(ctx)

	var response struct {
		Success bool     `json:"success"`
		Message string   `json:"message"`
		Data    []string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success, response.Message)
	require.Equal(t, []string{"preview-model"}, response.Data)
	require.Equal(t, "Bearer create-preview-key", <-receivedAuthorization)
}

func TestFetchModelsAdvancedCustomEditPreviewUsesSavedKeyAndExplicitClears(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ChannelKeyEntry{}))
	receivedHeaders := make(chan http.Header, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedHeaders <- r.Header.Clone()
		_, _ = w.Write([]byte(`{"data":[{"id":"edited-preview-model"}]}`))
	}))
	defer server.Close()

	savedChannel := newAdvancedCustomModelListChannel("http://127.0.0.1:1", "disabled-saved-key\nenabled-saved-key", "/saved/models", nil)
	savedChannel.Name = "saved advanced channel"
	savedChannel.Models = "old-model"
	savedChannel.ChannelInfo = model.ChannelInfo{
		IsMultiKey: true,
		MultiKeyStatusList: map[int]int{
			0: common.ChannelStatusManuallyDisabled,
			1: common.ChannelStatusEnabled,
		},
	}
	savedHeaderOverride := `{"X-Saved":"must-not-be-sent"}`
	savedChannel.HeaderOverride = &savedHeaderOverride
	savedChannel.SetSetting(dto.ChannelSettings{Proxy: "http://127.0.0.1:1"})
	require.NoError(t, savedChannel.Insert())

	preserved, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{ChannelID: savedChannel.Id})
	require.NoError(t, err)
	require.Equal(t, "http://127.0.0.1:1", preserved.GetBaseURL())
	require.Equal(t, savedHeaderOverride, *preserved.HeaderOverride)
	require.Equal(t, "http://127.0.0.1:1", preserved.GetSetting().Proxy)

	previewConfig := dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
		IncomingPath: dto.AdvancedCustomModelListPath,
		UpstreamPath: "/edited/models",
		Converter:    "none",
	}}}
	configBytes, err := common.Marshal(previewConfig)
	require.NoError(t, err)
	rawConfig := string(configBytes)
	baseURL := server.URL
	explicitEmpty := ""
	req := fetchModelsRequest{
		ChannelID:      savedChannel.Id,
		BaseURL:        &baseURL,
		Type:           constant.ChannelTypeAdvancedCustom,
		Key:            "request-key-must-be-ignored",
		AdvancedCustom: &rawConfig,
		HeaderOverride: &explicitEmpty,
		Proxy:          &explicitEmpty,
	}
	cleared, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID:      savedChannel.Id,
		BaseURL:        &explicitEmpty,
		AdvancedCustom: &rawConfig,
		HeaderOverride: &explicitEmpty,
		Proxy:          &explicitEmpty,
	})
	require.NoError(t, err)
	require.NotNil(t, cleared.BaseURL)
	require.Empty(t, *cleared.BaseURL)
	require.NotNil(t, cleared.HeaderOverride)
	require.Empty(t, *cleared.HeaderOverride)
	require.Empty(t, cleared.GetSetting().Proxy)

	body, err := common.Marshal(req)
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", bytes.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	FetchModels(ctx)

	var response struct {
		Success bool     `json:"success"`
		Message string   `json:"message"`
		Data    []string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success, response.Message)
	require.Equal(t, []string{"edited-preview-model"}, response.Data)
	require.NotContains(t, recorder.Body.String(), "enabled-saved-key")
	require.NotContains(t, recorder.Body.String(), "request-key-must-be-ignored")

	require.Len(t, receivedHeaders, 2)
	authorizations := make([]string, 0, 2)
	for range 2 {
		headers := <-receivedHeaders
		authorizations = append(authorizations, headers.Get("Authorization"))
		require.Empty(t, headers.Get("X-Saved"))
	}
	require.ElementsMatch(t, []string{"Bearer disabled-saved-key", "Bearer enabled-saved-key"}, authorizations)
}

func TestFailedAdvancedCustomDetectionDoesNotStageFullRemoval(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[null]}`))
	}))
	defer server.Close()

	channel := newAdvancedCustomModelListChannel(server.URL, "secret-key", "/v1/models", nil)
	channel.Name = "empty discovery response"
	channel.Models = "gpt-4.1,o3"
	settings := channel.GetOtherSettings()
	settings.UpstreamModelUpdateCheckEnabled = true
	settings.UpstreamModelUpdateAutoSyncEnabled = true
	channel.SetOtherSettings(settings)
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, model.EnsureChannelKeyEntries(channel))

	modelsChanged, autoAdded, err := checkAndPersistChannelUpstreamModelUpdates(channel, &settings, true, true)
	require.ErrorContains(t, err, "model ID is required")
	require.False(t, modelsChanged)
	require.Zero(t, autoAdded)
	require.Empty(t, settings.UpstreamModelUpdateLastDetectedModels)
	require.Empty(t, settings.UpstreamModelUpdateLastRemovedModels)

	reloaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	persistedSettings := reloaded.GetOtherSettings()
	require.Empty(t, persistedSettings.UpstreamModelUpdateLastDetectedModels)
	require.Empty(t, persistedSettings.UpstreamModelUpdateLastRemovedModels)
	require.Equal(t, "gpt-4.1,o3", reloaded.Models)
}

func TestChannelManagementModelDiscoveryPersistence(t *testing.T) {
	setupChannelCreateTest(t)
	for _, mode := range []string{"apply", "routing edited", "replaced source", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			channel := &model.Channel{
				Name: "model-update-" + mode, Type: constant.ChannelTypeOpenAI,
				Key: "saved-key", Models: "old", Group: "default",
				ParamOverride: common.GetPointer(`{"temperature":0.5}`),
			}
			channel.SetOtherSettings(dto.ChannelOtherSettings{
				UpstreamModelUpdateLastDetectedModels: []string{"new"},
				UpstreamModelUpdateLastRemovedModels:  []string{"old"},
			})
			require.NoError(t, channel.Insert())
			t.Cleanup(func() { require.NoError(t, channel.Delete()) })
			var source model.Channel
			require.NoError(t, model.DB.Select(channelUpstreamModelUpdateSelectFields).First(&source, channel.Id).Error)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "replaced source" {
				// The credential changes through the authoritative path, so the
				// allocation rows move with it and only the stale snapshot remains.
				_, err := model.UpdateChannelLocked(channel.Id, func(stored *model.Channel) error {
					stored.Key = "replacement-key"
					return nil
				})
				require.NoError(t, err)
			}
			if mode == "routing edited" {
				require.NoError(t, model.DB.Model(channel).Updates(map[string]any{
					"group": "updated", "priority": int64(7), "weight": uint(9), "tag": "updated-tag",
				}).Error)
			}
			if mode == "canceled" {
				cancel()
			}
			_, _, _, _, changed, err := applyChannelUpstreamModelUpdates(ctx, &source, []string{"new"}, nil, []string{"old"})
			stored, loadErr := model.GetChannelById(channel.Id, true)
			require.NoError(t, loadErr)
			if mode == "replaced source" || mode == "canceled" {
				require.Error(t, err)
				assert.False(t, changed)
				assert.Equal(t, "old", stored.Models)
				assert.Equal(t, "old", source.Models, "failed persistence must not mutate the source snapshot")
				assert.Equal(t, []string{"new"}, stored.GetOtherSettings().UpstreamModelUpdateLastDetectedModels)
				return
			}
			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, "new", stored.Models)
			// A real catalog change advances the authorization epoch so old
			// model failures and WebSocket pins cannot be reused after restore.
			require.Equal(t, int64(1), stored.ChannelInfo.AuthorizationEpoch)
			preChangeEpoch := stored.ChannelInfo.AuthorizationEpoch
			// A second discovery that only records metadata must not advance it.
			settings := source.GetOtherSettings()
			settings.UpstreamModelUpdateLastDetectedModels = []string{"old"}
			settings.UpstreamModelUpdateLastRemovedModels = []string{"new"}
			_, err = persistChannelUpstreamModelUpdate(ctx, &source, settings, "new", false)
			require.NoError(t, err)
			pending, err := reloadManagementChannel(ctx, source.Id)
			require.NoError(t, err)
			assert.Equal(t, preChangeEpoch, pending.ChannelInfo.AuthorizationEpoch)
			require.Equal(t, "new", pending.Models)
			restoreSource := *pending
			_, _, _, _, changedAgain, err := applyChannelUpstreamModelUpdates(ctx, &restoreSource, []string{"old"}, nil, []string{"new"})
			require.NoError(t, err)
			require.True(t, changedAgain, "restoring the catalog is a real authorization change")
			restored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, "old", restored.Models, "the restored catalog is persisted")
			assert.Equal(t, preChangeEpoch+1, restored.ChannelInfo.AuthorizationEpoch)
			assert.Equal(t, restored.Models, restoreSource.Models)
			concurrentRouting := source.Group != stored.Group || source.Priority != stored.Priority || source.Weight != stored.Weight || source.Tag != stored.Tag
			if !concurrentRouting {
				assert.Empty(t, restored.GetOtherSettings().UpstreamModelUpdateLastDetectedModels)
				assert.Empty(t, restored.GetOtherSettings().UpstreamModelUpdateLastRemovedModels)
			}
			var abilities []model.Ability
			require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
			require.Len(t, abilities, 1)
			assert.Equal(t, restored.Models, abilities[0].Model)
			if mode == "routing edited" {
				assert.Equal(t, "updated", abilities[0].Group)
				assert.Equal(t, common.GetPointer(int64(7)), abilities[0].Priority)
				assert.Equal(t, uint(9), abilities[0].Weight)
				assert.Equal(t, common.GetPointer("updated-tag"), abilities[0].Tag)
				assert.Equal(t, stored.Group, source.Group)
				assert.Equal(t, stored.Priority, source.Priority)
				assert.Equal(t, stored.Weight, source.Weight)
				assert.Equal(t, stored.Tag, source.Tag)
			}
		})
	}
}

func TestChannelManagementModelDiscoveryCancellation(t *testing.T) {
	setupChannelCreateTest(t)
	started, closed := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(closed)
	}))
	defer upstream.Close()
	channel := &model.Channel{Name: "model-update-cancel", Type: constant.ChannelTypeOpenAI, Key: "saved-key", Models: "old", BaseURL: &upstream.URL}
	channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
	channel.SetOtherSettings(dto.ChannelOtherSettings{UpstreamModelUpdateLastCheckTime: 123})
	require.NoError(t, model.DB.Create(channel).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(channel).Error) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		settings := channel.GetOtherSettings()
		_, _, err := checkAndPersistChannelUpstreamModelUpdatesContext(ctx, channel, &settings, true, true)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("model discovery did not start")
	}
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("model discovery ignored caller cancellation")
	}
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream request remained open")
	}
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, int64(123), stored.GetOtherSettings().UpstreamModelUpdateLastCheckTime)
	assert.Equal(t, "old", stored.Models)
	sample := service.ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id]
	require.NotNil(t, sample.Current)
	assert.Zero(t, *sample.Current)
}

func TestChannelManagementModelPreviewUsesCurrentPolicyAndSavedCapacity(t *testing.T) {
	setupChannelCreateTest(t)
	var channelID int
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer typed-key", r.Header.Get("Authorization"))
		assert.Equal(t, "typed-key", r.Header.Get("X-Current"))
		assert.Empty(t, r.Header.Get("X-Stale"))
		sample := service.ReadChannelConcurrency(r.Context(), []int{channelID})[channelID]
		if assert.NotNil(t, sample.Current) {
			assert.Equal(t, 1, *sample.Current)
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"draft-model"}]}`)
	}))
	defer upstream.Close()
	channel := &model.Channel{
		Name: "model-preview-current-policy", Type: constant.ChannelTypeOpenAI, Key: "saved-key",
		BaseURL: common.GetPointer("http://127.0.0.1:1"), HeaderOverride: common.GetPointer(`{"X-Stale":"old"}`),
	}
	channel.SetSetting(dto.ChannelSettings{Proxy: "http://127.0.0.1:1", MaxConcurrentRequests: common.GetPointer(1)})
	require.NoError(t, model.DB.Create(channel).Error)
	channelID = channel.Id
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(channel).Error) })
	draft := newSingleKeyChannel(channel, "typed-key")
	currentSettings, err := common.Marshal(dto.ChannelSettings{Proxy: "http://127.0.0.1:1", MaxConcurrentRequests: common.GetPointer(2), TLSInsecureSkipVerify: true})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(channel).Updates(map[string]any{
		"setting": string(currentSettings), "header_override": `{"X-Current":"{api_key}"}`,
	}).Error)
	preview := fetchModelsRequest{ChannelID: channel.Id, Key: "typed-key", BaseURL: &upstream.URL, Proxy: common.GetPointer("")}
	models, err := fetchChannelUpstreamModelIDsForRequest(t.Context(), draft, channelModelDiscoveryOptions{Preview: &preview, SourceType: channel.Type})
	require.NoError(t, err)
	assert.Equal(t, []string{"draft-model"}, models)
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "saved-key", stored.Key)
	assert.Equal(t, "http://127.0.0.1:1", stored.GetBaseURL())
	assert.Equal(t, "http://127.0.0.1:1", stored.GetSetting().Proxy)
	sample := service.ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id]
	require.NotNil(t, sample.Current)
	assert.Zero(t, *sample.Current)
}

// TestFetchModelsUsesTypedKeyForSavedChannel pins the edit-form discovery of a
// saved non-Advanced-Custom channel: the key the operator typed is used (never
// the stored one) together with the saved base URL, and a field the request omits
// keeps its saved value, while an explicit empty value clears it.
func TestFetchModelsUsesTypedKeyForSavedChannel(t *testing.T) {
	db := setupModelListControllerTestDB(t)

	received := make(chan http.Header, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/models", r.URL.Path)
		received <- r.Header.Clone()
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4.1"},{"id":"gpt-4.1-mini"}]}`))
	}))
	t.Cleanup(server.Close)

	savedBaseURL := server.URL
	savedHeaderOverride := `{"X-Saved":"saved"}`
	saved := &model.Channel{Name: "saved single key", Type: constant.ChannelTypeOpenAI, Key: "sk-stored", Models: "gpt-4.1", Group: "default", BaseURL: &savedBaseURL}
	saved.HeaderOverride = &savedHeaderOverride
	require.NoError(t, db.Create(saved).Error)

	// A request that only carries the typed key discovers through the saved base
	// URL and the typed key, never the stored one.
	body, err := common.Marshal(map[string]any{"channel_id": saved.Id, "key": "sk-typed\nsk-ignored"})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", bytes.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	FetchModels(ctx)

	var response struct {
		Success bool     `json:"success"`
		Message string   `json:"message"`
		Data    []string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success, response.Message)
	assert.Equal(t, []string{"gpt-4.1", "gpt-4.1-mini"}, response.Data)

	headers := <-received
	assert.Equal(t, "Bearer sk-typed", headers.Get("Authorization"), "the typed key must be the one sent upstream")
	assert.Equal(t, "saved", headers.Get("X-Saved"), "an omitted field keeps its saved value")

	// Without a typed key the stored key is used, and an explicit empty
	// header_override clears the saved one instead of keeping it.
	body, err = common.Marshal(map[string]any{"channel_id": saved.Id, "key": "", "header_override": ""})
	require.NoError(t, err)
	recorder = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", bytes.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	FetchModels(ctx)
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success, response.Message)

	headers = <-received
	assert.Equal(t, "Bearer sk-stored", headers.Get("Authorization"), "a request without a key keeps the saved key")
	assert.Empty(t, headers.Get("X-Saved"), "an explicit empty header_override clears the saved one")

	reloaded, err := model.GetChannelById(saved.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "sk-stored", reloaded.Key, "discovery never changes the saved channel")
	assert.Equal(t, savedHeaderOverride, *reloaded.HeaderOverride)
}

func TestFetchModelsUsesSharedChannelFetchBehavior(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("x-api-key") != "first-key" {
			t.Errorf("unexpected x-api-key header: %s", r.Header.Get("x-api-key"))
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected Authorization header: %s", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":" claude-sonnet "},{"id":"claude-sonnet"}]}`))
	}))
	t.Cleanup(server.Close)

	body, err := common.Marshal(map[string]any{
		"base_url": server.URL,
		"type":     constant.ChannelTypeAnthropic,
		"key":      "first-key\nsecond-key",
	})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", bytes.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")

	FetchModels(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.JSONEq(t, `{"success":true,"message":"","data":["claude-sonnet"]}`, recorder.Body.String())
}

func TestFetchModelsDiscoversEveryDraftMultiKeyAndReturnsPerKeyCandidates(t *testing.T) {
	setupChannelCreateTest(t)
	credentials := []string{"draft-alpha-credential", "draft-beta-credential", "draft-duplicate-credential", "draft-duplicate-credential"}
	modelsByCredential := map[string][]string{
		credentials[0]: {"model-alpha", "model-shared"},
		credentials[1]: {"model-beta", "model-shared"},
		credentials[2]: {"model-duplicate"},
	}
	var callsMu sync.Mutex
	calls := make(map[string]int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path)
		credential := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		callsMu.Lock()
		calls[credential]++
		callsMu.Unlock()
		models, ok := modelsByCredential[credential]
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		items := make([]map[string]string, 0, len(models))
		for _, name := range models {
			items = append(items, map[string]string{"id": name})
		}
		body, err := common.Marshal(map[string]any{"data": items})
		require.NoError(t, err)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)

	payload, err := common.Marshal(map[string]any{
		"base_url":  server.URL,
		"type":      constant.ChannelTypeOpenAI,
		"key":       strings.Join(credentials, "\n"),
		"multi_key": true,
	})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", bytes.NewReader(payload))
	ctx.Request.Header.Set("Content-Type", "application/json")

	FetchModels(ctx)

	var result struct {
		Success bool                   `json:"success"`
		Data    []string               `json:"data"`
		Results []MultiKeyModelsResult `json:"results"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
	require.True(t, result.Success, recorder.Body.String())
	assert.Equal(t, []string{"model-alpha", "model-shared", "model-beta", "model-duplicate"}, result.Data)
	require.Len(t, result.Results, len(credentials))
	assert.Equal(t, []string{"model-alpha", "model-shared"}, result.Results[0].Models)
	assert.Equal(t, []string{"model-beta", "model-shared"}, result.Results[1].Models)
	assert.Equal(t, []string{"model-duplicate"}, result.Results[2].Models)
	assert.Equal(t, []string{"model-duplicate"}, result.Results[3].Models,
		"duplicate credential text remains two independently addressed draft allocations")
	for i, keyResult := range result.Results {
		assert.Equal(t, i, keyResult.KeyIndex)
		assert.Empty(t, keyResult.KeyEntryID, "draft keys have no persisted allocation ID yet")
		assert.Empty(t, keyResult.Error)
		assert.NotContains(t, recorder.Body.String(), credentials[i])
	}
	callsMu.Lock()
	assert.Equal(t, map[string]int{
		credentials[0]: 1, credentials[1]: 1, credentials[2]: 2,
	}, calls, "every supplied allocation is queried exactly once, even equal credentials")
	callsMu.Unlock()
	t.Run("draft positions match creation after empty lines", func(t *testing.T) {
		payload, err := common.Marshal(map[string]any{
			"base_url": server.URL, "type": constant.ChannelTypeOpenAI,
			"key": "\n draft-alpha-credential \n\ndraft-beta-credential\n", "multi_key": true,
		})
		require.NoError(t, err)
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", bytes.NewReader(payload))
		ctx.Request.Header.Set("Content-Type", "application/json")
		FetchModels(ctx)

		var result struct {
			Success bool                   `json:"success"`
			Data    []string               `json:"data"`
			Results []MultiKeyModelsResult `json:"results"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
		require.True(t, result.Success, recorder.Body.String())
		assert.Equal(t, []string{"model-alpha", "model-shared", "model-beta"}, result.Data)
		require.Len(t, result.Results, 2, "creation drops empty input lines before assigning Key positions")
		assert.Equal(t, 0, result.Results[0].KeyIndex)
		assert.Equal(t, []string{"model-alpha", "model-shared"}, result.Results[0].Models)
		assert.Equal(t, 1, result.Results[1].KeyIndex)
		assert.Equal(t, []string{"model-beta", "model-shared"}, result.Results[1].Models)
	})
}

func TestFetchModelsDraftMultiKeyReportsFailuresAndKeepsSuccessfulUnionCandidateOnly(t *testing.T) {
	setupChannelCreateTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer valid-key":
			_, _ = w.Write([]byte(`{"data":[{"id":"candidate-a"}]}`))
		case "Bearer empty-key":
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(server.Close)

	for _, tc := range []struct {
		name        string
		credentials string
		wantUnion   []string
		wantErrors  []bool
	}{
		{name: "mixed success and empty inventory", credentials: "valid-key\nempty-key\nbroken-key", wantUnion: []string{"candidate-a"}, wantErrors: []bool{false, false, true}},
		{name: "every key fails", credentials: "broken-one\nbroken-two", wantUnion: []string{}, wantErrors: []bool{true, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := common.Marshal(map[string]any{
				"base_url": server.URL, "type": constant.ChannelTypeOpenAI,
				"key": tc.credentials, "multi_key": true,
			})
			require.NoError(t, err)
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", bytes.NewReader(payload))
			ctx.Request.Header.Set("Content-Type", "application/json")
			FetchModels(ctx)

			var result struct {
				Success bool                   `json:"success"`
				Partial bool                   `json:"partial"`
				Data    []string               `json:"data"`
				Results []MultiKeyModelsResult `json:"results"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
			require.True(t, result.Success, recorder.Body.String())
			assert.True(t, result.Partial)
			assert.Equal(t, tc.wantUnion, result.Data)
			require.Len(t, result.Results, len(tc.wantErrors))
			for i, wantError := range tc.wantErrors {
				assert.Equal(t, i, result.Results[i].KeyIndex)
				assert.Equal(t, wantError, result.Results[i].Error != "")
				if wantError {
					assert.Equal(t, "Failed to fetch models", result.Results[i].Error)
				}
			}
		})
	}
	t.Run("structured draft credentials use the same boundaries as creation", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			key  string
			want []string
		}{
			{name: "Vertex object array", key: `[ {"project_id":"one","private_key":"first-secret"}, {"project_id":"two","private_key":"second-secret"} ]`, want: []string{`{"private_key":"first-secret","project_id":"one"}`, `{"private_key":"second-secret","project_id":"two"}`}},
			{name: "Vertex string and object array", key: `[" {\"project_id\":\"one\"} ", {"project_id":"two"}]`, want: []string{`{"project_id":"one"}`, `{"project_id":"two"}`}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				seen := make(chan string, len(tc.want))
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					seen <- strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
					_, _ = w.Write([]byte(`{"data":[{"id":"vertex-candidate"}]}`))
				}))
				t.Cleanup(upstream.Close)
				payload, err := common.Marshal(map[string]any{
					"base_url": upstream.URL, "type": constant.ChannelTypeVertexAi,
					"key": tc.key, "multi_key": true,
				})
				require.NoError(t, err)
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", bytes.NewReader(payload))
				ctx.Request.Header.Set("Content-Type", "application/json")
				FetchModels(ctx)
				var result struct {
					Success bool                   `json:"success"`
					Results []MultiKeyModelsResult `json:"results"`
				}
				require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
				require.True(t, result.Success, recorder.Body.String())
				require.Len(t, result.Results, len(tc.want))
				require.Len(t, seen, len(tc.want))
				actual := make([]string, 0, len(tc.want))
				for range tc.want {
					actual = append(actual, <-seen)
				}
				assert.ElementsMatch(t, tc.want, actual, "JSON strings are unquoted and JSON objects are kept intact")
				assert.NotContains(t, recorder.Body.String(), "first-secret")
				assert.NotContains(t, recorder.Body.String(), "second-secret")
			})
		}
	})
}

func TestFetchModelsDraftCredentialParsingMatchesCreatedAllocations(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	for _, tc := range []struct {
		name        string
		channelType int
		key         string
	}{
		{name: "empty middle line", channelType: constant.ChannelTypeOpenAI, key: "alpha\n\nbeta"},
		{name: "trimmed blank disabled allocation", channelType: constant.ChannelTypeOpenAI, key: "alpha\n \nbeta"},
		{name: "ordinary JSON array preserves legacy parsing", channelType: constant.ChannelTypeOpenAI, key: `["alpha","beta"]`},
		{name: "Vertex JSON strings are unquoted", channelType: constant.ChannelTypeVertexAi, key: `[" {\"project_id\":\"one\"} ", {"project_id":"two"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := make(chan string, 8)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				calls <- key
				body, err := common.Marshal(map[string]any{"data": []map[string]string{{"id": "model:" + key}}})
				require.NoError(t, err)
				_, _ = w.Write(body)
			}))
			t.Cleanup(upstream.Close)
			create, err := common.Marshal(AddChannelRequest{Mode: "multi_to_single", Channel: &model.Channel{
				Name: t.Name(), Type: tc.channelType, Key: tc.key, BaseURL: &upstream.URL,
				Other: `{"default":"us-central1"}`, Models: "manual", Group: "default", Status: common.ChannelStatusEnabled,
			}})
			require.NoError(t, err)
			created := postAddChannel(t, rootID, common.RoleRootUser, string(create))
			var creation struct {
				Success bool `json:"success"`
				Data    struct {
					ID int `json:"id"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(created.Body.Bytes(), &creation))
			require.True(t, creation.Success, created.Body.String())
			stored, err := model.GetChannelById(creation.Data.ID, true)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, stored.Delete()) })
			var entries []model.ChannelKeyEntry
			require.NoError(t, model.DB.Where("channel_id = ? AND retired_at = 0", stored.Id).Order("position").Find(&entries).Error)
			payload, err := common.Marshal(map[string]any{
				"base_url": upstream.URL, "type": tc.channelType, "key": tc.key, "multi_key": true,
			})
			require.NoError(t, err)
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/fetch_models", bytes.NewReader(payload))
			ctx.Request.Header.Set("Content-Type", "application/json")
			FetchModels(ctx)
			var preview struct {
				Success bool                   `json:"success"`
				Results []MultiKeyModelsResult `json:"results"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &preview))
			require.True(t, preview.Success, recorder.Body.String())
			require.Len(t, preview.Results, len(entries), "draft positions must describe the exact allocations creation will persist")
			var wantCalls []string
			for i, entry := range entries {
				assert.Equal(t, i, preview.Results[i].KeyIndex)
				if strings.TrimSpace(entry.Key) == "" {
					assert.True(t, preview.Results[i].Skipped)
					assert.Empty(t, preview.Results[i].Error)
					continue
				}
				wantCalls = append(wantCalls, entry.Key)
				assert.Equal(t, []string{"model:" + entry.Key}, preview.Results[i].Models)
				assert.Empty(t, preview.Results[i].Error)
			}
			require.Len(t, calls, len(wantCalls), "blank allocations never send an unauthenticated request")
			actual := make([]string, 0, len(wantCalls))
			for range wantCalls {
				actual = append(actual, <-calls)
			}
			assert.ElementsMatch(t, wantCalls, actual)
		})
	}
}

func TestFetchNewAPIModelsUsesOpenAIContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path)
		assert.Equal(t, "Bearer new-api-key", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, err := w.Write([]byte(`{"data":[{"id":"gpt-5"},{"id":" gpt-5-mini "}]}`))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	baseURL := server.URL
	channel := &model.Channel{
		Type:    constant.ChannelTypeNewAPI,
		Key:     "new-api-key",
		BaseURL: &baseURL,
	}

	models, err := fetchChannelUpstreamModelIDs(channel)

	require.NoError(t, err)
	require.Equal(t, []string{"gpt-5", "gpt-5-mini"}, models)
}

func TestNormalizeModelNames(t *testing.T) {
	result := normalizeModelNames([]string{
		" gpt-4o ",
		"",
		"gpt-4o",
		"gpt-4.1",
		"   ",
	})

	require.Equal(t, []string{"gpt-4o", "gpt-4.1"}, result)
}

func TestMergeModelNames(t *testing.T) {
	result := mergeModelNames(
		[]string{"gpt-4o", "gpt-4.1"},
		[]string{"gpt-4.1", " gpt-4.1-mini ", "gpt-4o"},
	)

	require.Equal(t, []string{"gpt-4o", "gpt-4.1", "gpt-4.1-mini"}, result)
}

func TestSubtractModelNames(t *testing.T) {
	result := subtractModelNames(
		[]string{"gpt-4o", "gpt-4.1", "gpt-4.1-mini"},
		[]string{"gpt-4.1", "not-exists"},
	)

	require.Equal(t, []string{"gpt-4o", "gpt-4.1-mini"}, result)
}

func TestIntersectModelNames(t *testing.T) {
	result := intersectModelNames(
		[]string{"gpt-4o", "gpt-4.1", "gpt-4.1", "not-exists"},
		[]string{"gpt-4.1", "gpt-4o-mini", "gpt-4o"},
	)

	require.Equal(t, []string{"gpt-4o", "gpt-4.1"}, result)
}

func TestApplySelectedModelChanges(t *testing.T) {
	t.Run("add and remove together", func(t *testing.T) {
		result := applySelectedModelChanges(
			[]string{"gpt-4o", "gpt-4.1", "claude-3"},
			[]string{"gpt-4.1-mini"},
			[]string{"claude-3"},
		)

		require.Equal(t, []string{"gpt-4o", "gpt-4.1", "gpt-4.1-mini"}, result)
	})

	t.Run("add wins when conflict with remove", func(t *testing.T) {
		result := applySelectedModelChanges(
			[]string{"gpt-4o"},
			[]string{"gpt-4.1"},
			[]string{"gpt-4.1"},
		)

		require.Equal(t, []string{"gpt-4o", "gpt-4.1"}, result)
	})
}

func TestCollectPendingApplyUpstreamModelChanges(t *testing.T) {
	settings := dto.ChannelOtherSettings{
		UpstreamModelUpdateLastDetectedModels: []string{" gpt-4o ", "gpt-4o", "gpt-4.1"},
		UpstreamModelUpdateLastRemovedModels:  []string{" old-model ", "", "old-model"},
	}

	pendingAddModels, pendingRemoveModels := collectPendingApplyUpstreamModelChanges(settings)

	require.Equal(t, []string{"gpt-4o", "gpt-4.1"}, pendingAddModels)
	require.Equal(t, []string{"old-model"}, pendingRemoveModels)
}

func TestNormalizeChannelModelMapping(t *testing.T) {
	modelMapping := `{
		" alias-model ": " upstream-model ",
		"": "invalid",
		"invalid-target": ""
	}`
	channel := &model.Channel{
		ModelMapping: &modelMapping,
	}

	result := normalizeChannelModelMapping(channel)
	require.Equal(t, map[string]string{
		"alias-model": "upstream-model",
	}, result)
}

func TestCollectPendingUpstreamModelChangesFromModels_WithModelMapping(t *testing.T) {
	pendingAddModels, pendingRemoveModels := collectPendingUpstreamModelChangesFromModels(
		[]string{"alias-model", "gpt-4o", "stale-model"},
		[]string{"gpt-4o", "gpt-4.1", "mapped-target"},
		[]string{"gpt-4.1"},
		map[string]string{
			"alias-model": "mapped-target",
		},
	)

	require.Equal(t, []string{}, pendingAddModels)
	require.Equal(t, []string{"stale-model"}, pendingRemoveModels)
}

func TestCollectPendingUpstreamModelChangesFromModels_WithIgnoredRegexPatterns(t *testing.T) {
	pendingAddModels, pendingRemoveModels := collectPendingUpstreamModelChangesFromModels(
		[]string{"gpt-4o"},
		[]string{"gpt-4o", "claude-3-5-sonnet", "sora-video", "gpt-4.1"},
		[]string{"regex:^sora-.*$", "gpt-4.1"},
		nil,
	)

	require.Equal(t, []string{"claude-3-5-sonnet"}, pendingAddModels)
	require.Equal(t, []string{}, pendingRemoveModels)
}

func TestBuildUpstreamModelUpdateTaskNotificationContent_OmitOverflowDetails(t *testing.T) {
	channelSummaries := make([]upstreamModelUpdateChannelSummary, 0, 12)
	for i := range 12 {
		channelSummaries = append(channelSummaries, upstreamModelUpdateChannelSummary{
			ChannelName: "channel-" + string(rune('A'+i)),
			AddCount:    i + 1,
			RemoveCount: i,
		})
	}

	require.NoError(t, i18n.Init())
	content := buildUpstreamModelUpdateTaskNotificationContent(
		i18n.LangEn,
		24,
		12,
		56,
		21,
		9,
		[]int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12},
		channelSummaries,
		[]string{
			"gpt-4.1", "gpt-4.1-mini", "o3", "o4-mini", "gemini-2.5-pro", "claude-3.7-sonnet",
			"qwen-max", "deepseek-r1", "llama-3.3-70b", "mistral-large", "command-r-plus", "doubao-pro-32k",
			"hunyuan-large",
		},
		[]string{
			"gpt-3.5-turbo", "claude-2.1", "gemini-1.5-pro", "mixtral-8x7b", "qwen-plus", "glm-4",
			"yi-large", "moonshot-v1", "doubao-lite",
		},
	)

	require.Contains(t, content, i18n.Translate(i18n.LangEn, i18n.MsgChannelUpstreamUpdateMoreChannels, map[string]any{"Count": 4}))
	require.Contains(t, content, i18n.Translate(i18n.LangEn, i18n.MsgChannelUpstreamUpdateMoreOmitted, map[string]any{"Count": 1}))
	require.Contains(t, content, i18n.Translate(i18n.LangEn, i18n.MsgChannelUpstreamUpdateFailedChannels, map[string]any{
		"Shown": 10,
		"Total": 12,
		"Ids":   "1, 2, 3, 4, 5, 6, 7, 8, 9, 10",
	}))
	require.Contains(t, content, i18n.Translate(i18n.LangEn, i18n.MsgChannelUpstreamUpdateMoreOmitted, map[string]any{"Count": 2}))
}

func TestShouldSendUpstreamModelUpdateNotification(t *testing.T) {
	channelUpstreamModelUpdateNotifyState.Lock()
	channelUpstreamModelUpdateNotifyState.lastNotifiedAt = 0
	channelUpstreamModelUpdateNotifyState.lastChangedChannels = 0
	channelUpstreamModelUpdateNotifyState.lastFailedChannels = 0
	channelUpstreamModelUpdateNotifyState.Unlock()

	baseTime := int64(2000000)

	require.True(t, shouldSendUpstreamModelUpdateNotification(baseTime, 6, 0))
	require.False(t, shouldSendUpstreamModelUpdateNotification(baseTime+3600, 6, 0))
	require.True(t, shouldSendUpstreamModelUpdateNotification(baseTime+3600, 7, 0))
	require.False(t, shouldSendUpstreamModelUpdateNotification(baseTime+7200, 7, 0))
	require.True(t, shouldSendUpstreamModelUpdateNotification(baseTime+8000, 0, 3))
	require.False(t, shouldSendUpstreamModelUpdateNotification(baseTime+9000, 0, 3))
	require.True(t, shouldSendUpstreamModelUpdateNotification(baseTime+10000, 0, 4))
	require.True(t, shouldSendUpstreamModelUpdateNotification(baseTime+90000, 7, 0))
	require.True(t, shouldSendUpstreamModelUpdateNotification(baseTime+90001, 0, 0))
}

func TestDetectAllChannelUpstreamModelUpdatesRejectsExistingActiveTask(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))

	existing, err := model.CreateSystemTask(model.SystemTaskTypeModelUpdate, nil, nil)
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/upstream-models/detect-all", nil)

	DetectAllChannelUpstreamModelUpdates(ctx)

	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Contains(t, recorder.Body.String(), existing.TaskID)
	require.Contains(t, recorder.Body.String(), "A model update task is already running or queued")
}
