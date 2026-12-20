package dto

import (
	"encoding/json"
	"testing"

	"github.com/MoeForge/moego/regexp"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelSettingsAvoidAfter429Contract(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		invalid    bool
	}{
		{name: "legacy", body: `{"proxy":"","force_format":true}`},
		{name: "disabled", body: `{"avoid_after_429_enabled":false}`},
		{name: "enabled defaults", body: `{"avoid_after_429_enabled":true}`},
		{name: "one and minimum cooldown", body: `{"avoid_after_429_enabled":true,"avoid_after_429_threshold":1,"avoid_after_429_cooldown_seconds":1}`},
		{name: "two and maximum cooldown", body: `{"avoid_after_429_enabled":true,"avoid_after_429_threshold":2,"avoid_after_429_cooldown_seconds":86400}`},
		{name: "explicit zero threshold", body: `{"avoid_after_429_enabled":true,"avoid_after_429_threshold":0}`, invalid: true},
		{name: "unsupported threshold", body: `{"avoid_after_429_enabled":true,"avoid_after_429_threshold":3}`, invalid: true},
		{name: "fractional threshold", body: `{"avoid_after_429_enabled":true,"avoid_after_429_threshold":1.5}`, invalid: true},
		{name: "explicit zero cooldown", body: `{"avoid_after_429_enabled":true,"avoid_after_429_cooldown_seconds":0}`, invalid: true},
		{name: "negative cooldown", body: `{"avoid_after_429_enabled":true,"avoid_after_429_cooldown_seconds":-1}`, invalid: true},
		{name: "excessive cooldown", body: `{"avoid_after_429_enabled":true,"avoid_after_429_cooldown_seconds":86401}`, invalid: true},
		{name: "fractional cooldown", body: `{"avoid_after_429_enabled":true,"avoid_after_429_cooldown_seconds":1.5}`, invalid: true},
		{name: "wrong switch type", body: `{"avoid_after_429_enabled":"true"}`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var settings ChannelSettings
			err := kitutil.Unmarshal([]byte(tc.body), &settings)
			if err == nil {
				err = settings.ValidateRequestLimits()
			}
			if tc.invalid {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			encoded, err := kitutil.Marshal(settings)
			require.NoError(t, err)
			var source, restored map[string]any
			require.NoError(t, kitutil.Unmarshal([]byte(tc.body), &source))
			require.NoError(t, kitutil.Unmarshal(encoded, &restored))
			for _, field := range []string{"avoid_after_429_enabled", "avoid_after_429_threshold", "avoid_after_429_cooldown_seconds"} {
				value, provided := source[field]
				if !provided || field == "avoid_after_429_enabled" && value == false {
					assert.NotContains(t, restored, field, "legacy/default-off settings acquire no opt-in fields")
					continue
				}
				assert.Equal(t, value, restored[field], "a saved setting must survive the independent DTO codec")
			}
		})
	}
}

func TestChannelSettingsSupportedEndpoints(t *testing.T) {
	for _, tc := range []struct {
		name, body, wantError string
		wantEndpoints         []string
	}{
		{name: "legacy", body: `{}`},
		{name: "null", body: `{"supported_endpoints":null}`},
		{name: "empty", body: `{"supported_endpoints":[]}`, wantEndpoints: []string{}},
		{name: "chat", body: `{"supported_endpoints":["chat"]}`, wantEndpoints: []string{"chat"}},
		{name: "responses", body: `{"supported_endpoints":["responses"]}`, wantEndpoints: []string{"responses"}},
		{name: "both", body: `{"supported_endpoints":["chat","responses"]}`, wantEndpoints: []string{"chat", "responses"}},
		{name: "messages", body: `{"supported_endpoints":["messages"]}`, wantEndpoints: []string{"messages"}},
		{name: "chat and messages", body: `{"supported_endpoints":["chat","messages"]}`, wantEndpoints: []string{"chat", "messages"}},
		{name: "responses and messages", body: `{"supported_endpoints":["responses","messages"]}`, wantEndpoints: []string{"responses", "messages"}},
		{name: "all preserves declared order", body: `{"supported_endpoints":["messages","chat","responses"]}`, wantEndpoints: []string{"messages", "chat", "responses"}},
		{name: "gemini", body: `{"supported_endpoints":["gemini"]}`, wantEndpoints: []string{"gemini"}},
		{name: "all four preserves declared order", body: `{"supported_endpoints":["gemini","messages","chat","responses"]}`, wantEndpoints: []string{"gemini", "messages", "chat", "responses"}},
		{name: "unknown", body: `{"supported_endpoints":["realtime"]}`, wantError: "supported_endpoints must contain only chat, responses, messages or gemini"},
		{name: "noncanonical name", body: `{"supported_endpoints":[" Messages "]}`, wantError: "supported_endpoints must contain only chat, responses, messages or gemini"},
		{name: "model endpoint pin unknown", body: `{"model_endpoints":{"gpt-4o":"realtime"}}`, wantError: "model_endpoints must contain only chat, responses, messages or gemini"},
		{name: "model endpoint pin empty model", body: `{"model_endpoints":{" ":"gemini"}}`, wantError: "model_endpoints must not contain an empty model name"},
		{name: "gemini auth unknown", body: `{"gemini_upstream_auth":"query"}`, wantError: "gemini_upstream_auth must be x-goog-api-key or bearer"},
		{name: "duplicates", body: `{"supported_endpoints":["chat","chat"]}`, wantError: "supported_endpoints must not contain duplicates"},
		{name: "messages duplicate", body: `{"supported_endpoints":["messages","chat","messages"]}`, wantError: "supported_endpoints must not contain duplicates"},
		{name: "passthrough conflict", body: `{"supported_endpoints":["responses"],"pass_through_body_enabled":true}`, wantError: "supported_endpoints cannot be combined with pass_through_body_enabled"},
		{name: "messages passthrough conflict", body: `{"supported_endpoints":["messages"],"pass_through_body_enabled":true}`, wantError: "supported_endpoints cannot be combined with pass_through_body_enabled"},
		{name: "legacy passthrough", body: `{"pass_through_body_enabled":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var settings ChannelSettings
			require.NoError(t, kitutil.Unmarshal([]byte(tc.body), &settings))
			err := settings.ValidateSupportedEndpoints()
			if tc.wantError != "" {
				require.EqualError(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantEndpoints, settings.SupportedEndpoints)
			encoded, err := kitutil.Marshal(settings)
			require.NoError(t, err)
			var restored ChannelSettings
			require.NoError(t, kitutil.Unmarshal(encoded, &restored))
			assert.Equal(t, settings.PassThroughBodyEnabled, restored.PassThroughBodyEnabled)
			if len(tc.wantEndpoints) == 0 {
				assert.NotContains(t, string(encoded), "supported_endpoints")
			} else {
				assert.Equal(t, tc.wantEndpoints, restored.SupportedEndpoints)
			}
		})
	}
}

func TestAdvancedCustomValidateResponsesToChatConverterPath(t *testing.T) {
	valid := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1/chat/completions",
				Converter:    advancedCustomConverterOpenAIResponsesToOpenAIChat,
			},
		},
	}
	require.NoError(t, valid.Validate())

	validGemini := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1beta/models/{model}:generateContent",
				Converter:    advancedCustomConverterOpenAIResponsesToGemini,
			},
		},
	}
	require.NoError(t, validGemini.Validate())

	tests := []struct {
		name         string
		incomingPath string
	}{
		{name: "chat completions", incomingPath: "/v1/chat/completions"},
		{name: "responses compact", incomingPath: "/v1/responses/compact"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &AdvancedCustomConfig{
				Routes: []AdvancedCustomRoute{
					{
						IncomingPath: tt.incomingPath,
						UpstreamPath: "/v1/chat/completions",
						Converter:    advancedCustomConverterOpenAIResponsesToOpenAIChat,
					},
				},
			}
			err := config.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "converter does not match incoming_path")
		})
	}
}

func TestAdvancedCustomValidateModelListRouteConstraints(t *testing.T) {
	valid := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: AdvancedCustomModelListPath,
				UpstreamPath: "https://upstream.example/custom/models",
				Converter:    advancedCustomConverterNone,
			},
		},
	}
	require.NoError(t, valid.Validate())

	tests := []struct {
		name   string
		routes []AdvancedCustomRoute
		want   string
	}{
		{
			name: "model matching rules",
			routes: []AdvancedCustomRoute{
				{
					IncomingPath: AdvancedCustomModelListPath,
					UpstreamPath: "/v1/models",
					Models:       []string{"gpt-4o"},
				},
			},
			want: "models must be empty",
		},
		{
			name: "converter",
			routes: []AdvancedCustomRoute{
				{
					IncomingPath: AdvancedCustomModelListPath,
					UpstreamPath: "/v1/models",
					Converter:    advancedCustomConverterOpenAIChatToOpenAIResponses,
				},
			},
			want: "converter must be none",
		},
		{
			name: "model placeholder",
			routes: []AdvancedCustomRoute{
				{
					IncomingPath: AdvancedCustomModelListPath,
					UpstreamPath: "/v1/models/{model}",
				},
			},
			want: "upstream_path must not contain {model}",
		},
		{
			name: "duplicate routes",
			routes: []AdvancedCustomRoute{
				{IncomingPath: AdvancedCustomModelListPath, UpstreamPath: "/v1/models"},
				{IncomingPath: AdvancedCustomModelListPath, UpstreamPath: "/provider/models"},
			},
			want: "duplicates the /v1/models route",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := (&AdvancedCustomConfig{Routes: tt.routes}).Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestAdvancedCustomModelListRouteRequiresExactIncomingPath(t *testing.T) {
	config := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/{model}",
				UpstreamPath: "/generic/{model}",
			},
			{
				IncomingPath: AdvancedCustomModelListPath,
				UpstreamPath: "/provider/models",
			},
		},
	}
	require.NoError(t, config.Validate())

	route, ok := config.ModelListRoute()
	require.True(t, ok)
	assert.Equal(t, "/provider/models", route.UpstreamPath)
}

func TestAdvancedCustomValidateBalanceRouteConstraints(t *testing.T) {
	valid := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{{
			IncomingPath: AdvancedCustomBalancePath,
			UpstreamPath: "/provider/balance",
			Converter:    advancedCustomConverterNone,
		}},
	}
	require.NoError(t, valid.Validate())

	route, ok := valid.BalanceRoute()
	require.True(t, ok)
	assert.Equal(t, "/provider/balance", route.UpstreamPath)

	tests := []struct {
		name   string
		routes []AdvancedCustomRoute
		want   string
	}{
		{
			name: "model matching rules",
			routes: []AdvancedCustomRoute{{
				IncomingPath: AdvancedCustomBalancePath,
				UpstreamPath: "/provider/balance",
				Models:       []string{"gpt-4o"},
			}},
			want: "models must be empty",
		},
		{
			name: "converter",
			routes: []AdvancedCustomRoute{{
				IncomingPath: AdvancedCustomBalancePath,
				UpstreamPath: "/provider/balance",
				Converter:    advancedCustomConverterOpenAIChatToOpenAIResponses,
			}},
			want: "converter must be none",
		},
		{
			name: "model placeholder",
			routes: []AdvancedCustomRoute{{
				IncomingPath: AdvancedCustomBalancePath,
				UpstreamPath: "/provider/{model}/balance",
			}},
			want: "upstream_path must not contain {model}",
		},
		{
			name: "duplicate routes",
			routes: []AdvancedCustomRoute{
				{IncomingPath: AdvancedCustomBalancePath, UpstreamPath: "/provider/balance"},
				{IncomingPath: AdvancedCustomBalancePath, UpstreamPath: "/provider/credits"},
			},
			want: "duplicates the /v1/dashboard/billing/credit_grants route",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := (&AdvancedCustomConfig{Routes: tt.routes}).Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestAdvancedCustomValidateDuplicateIncomingPathWithDisjointModels(t *testing.T) {
	config := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1/chat/completions",
				Converter:    advancedCustomConverterOpenAIResponsesToOpenAIChat,
				Models:       []string{"gpt-4o"},
			},
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1beta/models/{model}:generateContent",
				Converter:    advancedCustomConverterOpenAIResponsesToGemini,
				Models:       []string{"gemini-2.5-flash"},
			},
		},
	}

	require.NoError(t, config.Validate())
}

func TestAdvancedCustomValidateDuplicateIncomingPathRejectsOverlappingModels(t *testing.T) {
	config := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1/chat/completions",
				Converter:    advancedCustomConverterOpenAIResponsesToOpenAIChat,
				Models:       []string{"shared-model"},
			},
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1beta/models/{model}:generateContent",
				Converter:    advancedCustomConverterOpenAIResponsesToGemini,
				Models:       []string{"shared-model"},
			},
		},
	}

	err := config.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "models overlaps")
}

func TestAdvancedCustomValidateDuplicateIncomingPathRejectsMultipleCatchAllRoutes(t *testing.T) {
	config := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1/chat/completions",
				Converter:    advancedCustomConverterOpenAIResponsesToOpenAIChat,
			},
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1beta/models/{model}:generateContent",
				Converter:    advancedCustomConverterOpenAIResponsesToGemini,
			},
		},
	}

	err := config.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "catch-all already exists")
}

func TestAdvancedCustomValidateDuplicateIncomingPathRequiresCatchAllLast(t *testing.T) {
	config := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1/chat/completions",
				Converter:    advancedCustomConverterOpenAIResponsesToOpenAIChat,
			},
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1beta/models/{model}:generateContent",
				Converter:    advancedCustomConverterOpenAIResponsesToGemini,
				Models:       []string{"gemini-2.5-flash"},
			},
		},
	}

	err := config.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "catch-all route must be last")
}

func TestAdvancedCustomMatchPathForModel(t *testing.T) {
	config := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1beta/models/{model}:generateContent",
				Converter:    advancedCustomConverterOpenAIResponsesToGemini,
				Models:       []string{"gemini-2.5-flash"},
			},
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1/chat/completions",
				Converter:    advancedCustomConverterOpenAIResponsesToOpenAIChat,
				Models:       []string{"gpt-4o"},
			},
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1/responses",
				Converter:    advancedCustomConverterNone,
			},
		},
	}
	require.NoError(t, config.Validate())

	geminiRoute, ok := config.MatchPathForModel("/v1/responses", "gemini-2.5-flash")
	require.True(t, ok)
	assert.Equal(t, advancedCustomConverterOpenAIResponsesToGemini, geminiRoute.Converter)

	chatRoute, ok := config.MatchPathForModel("/v1/responses", "gpt-4o")
	require.True(t, ok)
	assert.Equal(t, advancedCustomConverterOpenAIResponsesToOpenAIChat, chatRoute.Converter)

	fallbackRoute, ok := config.MatchPathForModel("/v1/responses", "unknown-model")
	require.True(t, ok)
	assert.Equal(t, advancedCustomConverterNone, fallbackRoute.Converter)
}

func TestAdvancedCustomMatchPathForModelRegexRules(t *testing.T) {
	config := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1beta/models/{model}:generateContent",
				Converter:    advancedCustomConverterOpenAIResponsesToGemini,
				Models:       []string{"re:^gemini-"},
			},
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1/chat/completions",
				Converter:    advancedCustomConverterOpenAIResponsesToOpenAIChat,
				Models:       []string{"re:(?i)^OAI-"},
			},
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1/responses",
				Converter:    advancedCustomConverterNone,
			},
		},
	}
	require.NoError(t, config.Validate())

	geminiRoute, ok := config.MatchPathForModel("/v1/responses", "gemini-2.5-flash")
	require.True(t, ok)
	assert.Equal(t, advancedCustomConverterOpenAIResponsesToGemini, geminiRoute.Converter)

	chatRoute, ok := config.MatchPathForModel("/v1/responses", "oai-test")
	require.True(t, ok)
	assert.Equal(t, advancedCustomConverterOpenAIResponsesToOpenAIChat, chatRoute.Converter)

	fallbackRoute, ok := config.MatchPathForModel("/v1/responses", "gpt-4o")
	require.True(t, ok)
	assert.Equal(t, advancedCustomConverterNone, fallbackRoute.Converter)
}

func TestAdvancedCustomRouteModelRegexRulesAreCachedCompiled(t *testing.T) {
	require.True(t, matchAdvancedCustomRouteModelRule("re:^cache-probe-", "cache-probe-model"))

	cached, ok := advancedCustomModelRegexCache.Load("^cache-probe-")
	require.True(t, ok)
	require.NotNil(t, cached)
	_, isRegexp := cached.(*regexp.Regexp)
	require.True(t, isRegexp)

	// Invalid patterns never match and are cached as nil so they are not recompiled.
	require.False(t, matchAdvancedCustomRouteModelRule("re:(", "anything"))
	cached, ok = advancedCustomModelRegexCache.Load("(")
	require.True(t, ok)
	re, _ := cached.(*regexp.Regexp)
	require.Nil(t, re)

	// Cached entries keep matching correctly on subsequent calls.
	require.True(t, matchAdvancedCustomRouteModelRule("re:^cache-probe-", "cache-probe-other"))
	require.False(t, matchAdvancedCustomRouteModelRule("re:^cache-probe-", "other-model"))
}

func TestAdvancedCustomMatchPathForModelExactRuleDoesNotMatchPrefix(t *testing.T) {
	config := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1beta/models/{model}:generateContent",
				Converter:    advancedCustomConverterOpenAIResponsesToGemini,
				Models:       []string{"gemini"},
			},
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1/responses",
				Converter:    advancedCustomConverterNone,
			},
		},
	}
	require.NoError(t, config.Validate())

	fallbackRoute, ok := config.MatchPathForModel("/v1/responses", "gemini-2.5-flash")
	require.True(t, ok)
	assert.Equal(t, advancedCustomConverterNone, fallbackRoute.Converter)
}

func TestAdvancedCustomValidateDuplicateIncomingPathRejectsInvalidRegexModels(t *testing.T) {
	tests := []struct {
		name   string
		models []string
		want   string
	}{
		{name: "empty regex", models: []string{"re:"}, want: "regex is empty"},
		{name: "invalid regex", models: []string{"re:["}, want: "regex is invalid"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &AdvancedCustomConfig{
				Routes: []AdvancedCustomRoute{
					{
						IncomingPath: "/v1/responses",
						UpstreamPath: "/v1beta/models/{model}:generateContent",
						Converter:    advancedCustomConverterOpenAIResponsesToGemini,
						Models:       tt.models,
					},
				},
			}

			err := config.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestAdvancedCustomValidateDuplicateIncomingPathRejectsDuplicateRegexModels(t *testing.T) {
	config := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1beta/models/{model}:generateContent",
				Converter:    advancedCustomConverterOpenAIResponsesToGemini,
				Models:       []string{"re:^gemini-"},
			},
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1/chat/completions",
				Converter:    advancedCustomConverterOpenAIResponsesToOpenAIChat,
				Models:       []string{"re:^gemini-"},
			},
		},
	}

	err := config.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "models overlaps")
}

func TestAdvancedCustomMatchPathForModelUsesFirstMatchingRegexRoute(t *testing.T) {
	config := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1beta/models/{model}:generateContent",
				Converter:    advancedCustomConverterOpenAIResponsesToGemini,
				Models:       []string{"re:^gemini-"},
			},
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1/chat/completions",
				Converter:    advancedCustomConverterOpenAIResponsesToOpenAIChat,
				Models:       []string{"gemini-2.5-flash"},
			},
		},
	}
	require.NoError(t, config.Validate())

	route, ok := config.MatchPathForModel("/v1/responses", "gemini-2.5-flash")
	require.True(t, ok)
	assert.Equal(t, advancedCustomConverterOpenAIResponsesToGemini, route.Converter)
}

func TestAdvancedCustomSupportedEndpointTypesForModel(t *testing.T) {
	config := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/responses",
				UpstreamPath: "/v1beta/models/{model}:generateContent",
				Converter:    advancedCustomConverterOpenAIResponsesToGemini,
				Models:       []string{"re:^gemini-"},
			},
			{
				IncomingPath: "/v1beta/models/{model}:generateContent",
				UpstreamPath: "/v1beta/models/{model}:generateContent",
				Models:       []string{"re:^gemini-"},
			},
			{
				IncomingPath: "/v1beta/models/{model}:streamGenerateContent",
				UpstreamPath: "/v1beta/models/{model}:streamGenerateContent",
				Models:       []string{"re:^gemini-"},
			},
			{
				IncomingPath: "/v1/chat/completions",
				UpstreamPath: "/v1/chat/completions",
				Models:       []string{"gpt-4o"},
			},
			{
				IncomingPath: "/v1/messages",
				UpstreamPath: "/v1/messages",
			},
			{
				IncomingPath: "/custom/endpoint",
				UpstreamPath: "/custom/endpoint",
			},
		},
	}
	require.NoError(t, config.Validate())

	assert.Equal(t, []types.EndpointType{
		types.EndpointTypeOpenAIResponse,
		types.EndpointTypeGemini,
		types.EndpointTypeAnthropic,
	}, config.SupportedEndpointTypesForModel("gemini-2.5-flash"))
	assert.Equal(t, []types.EndpointType{
		types.EndpointTypeOpenAI,
		types.EndpointTypeAnthropic,
	}, config.SupportedEndpointTypesForModel("gpt-4o"))
	assert.Equal(t, []types.EndpointType{
		types.EndpointTypeAnthropic,
	}, config.SupportedEndpointTypesForModel("other-model"))
}

func TestAdvancedCustomValidateAlphaSearchConverterPath(t *testing.T) {
	valid := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "/v1/alpha/search",
				UpstreamPath: "/v1/alpha/search",
				Converter:    advancedCustomConverterNone,
			},
		},
	}
	require.NoError(t, valid.Validate())
	assert.Equal(t, []types.EndpointType{
		types.EndpointTypeOpenAIAlphaSearch,
	}, valid.SupportedEndpointTypesForModel("gpt-5.1"))

	nonNoneConverters := []string{
		advancedCustomConverterClaudeMessagesToOpenAIChat,
		advancedCustomConverterOpenAIChatToClaudeMessages,
		advancedCustomConverterOpenAIChatToOpenAIResponses,
		advancedCustomConverterOpenAIResponsesToOpenAIChat,
		advancedCustomConverterOpenAIResponsesToGemini,
		advancedCustomConverterGeminiContentToOpenAIChat,
		advancedCustomConverterOpenAIChatToGeminiContent,
	}
	for _, converter := range nonNoneConverters {
		t.Run(converter, func(t *testing.T) {
			config := &AdvancedCustomConfig{
				Routes: []AdvancedCustomRoute{
					{
						IncomingPath: "/v1/alpha/search",
						UpstreamPath: "/v1/alpha/search",
						Converter:    converter,
					},
				},
			}
			err := config.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "converter does not match incoming_path")
		})
	}
}

func TestAdvancedCustomValidateRoutePassThroughBody(t *testing.T) {
	valid := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath:           "/v1/chat/completions",
				UpstreamPath:           "/v1/chat/completions",
				PassThroughBodyEnabled: true,
			},
			{
				IncomingPath:           "/v1/rerank",
				UpstreamPath:           "/v1/rerank",
				Converter:              AdvancedCustomConverterSGLangRerank,
				PassThroughBodyEnabled: true,
			},
			{
				IncomingPath: "/v1/messages",
				UpstreamPath: "/v1/chat/completions",
				Converter:    advancedCustomConverterClaudeMessagesToOpenAIChat,
			},
		},
	}
	require.NoError(t, valid.Validate())

	route, ok := valid.MatchPathForModel("/v1/chat/completions", "gpt-4o")
	require.True(t, ok)
	assert.True(t, route.PassThroughBodyEnabled)
	route, ok = valid.MatchPathForModel("/v1/messages", "gpt-4o")
	require.True(t, ok)
	assert.False(t, route.PassThroughBodyEnabled)

	encoded, err := json.Marshal(valid.Routes[2])
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "pass_through_body_enabled")

	tests := []struct {
		name  string
		route AdvancedCustomRoute
		want  string
	}{
		{
			name: "converter route",
			route: AdvancedCustomRoute{
				IncomingPath:           "/v1/messages",
				UpstreamPath:           "/v1/chat/completions",
				Converter:              advancedCustomConverterClaudeMessagesToOpenAIChat,
				PassThroughBodyEnabled: true,
			},
			want: "pass_through_body_enabled requires converter none",
		},
		{
			name: "model list route",
			route: AdvancedCustomRoute{
				IncomingPath:           AdvancedCustomModelListPath,
				UpstreamPath:           "/v1/models",
				PassThroughBodyEnabled: true,
			},
			want: "pass_through_body_enabled must be false for /v1/models",
		},
		{
			name: "balance route",
			route: AdvancedCustomRoute{
				IncomingPath:           AdvancedCustomBalancePath,
				UpstreamPath:           "/provider/balance",
				PassThroughBodyEnabled: true,
			},
			want: "pass_through_body_enabled must be false for /v1/dashboard/billing/credit_grants",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := (&AdvancedCustomConfig{Routes: []AdvancedCustomRoute{tt.route}}).Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestChannelSettingsHTTPTransportJSONRoundTrip(t *testing.T) {
	legacy := `{"proxy":"http://127.0.0.1:8080","force_format":true}`
	var settings ChannelSettings
	require.NoError(t, json.Unmarshal([]byte(legacy), &settings))
	assert.Equal(t, "http://127.0.0.1:8080", settings.Proxy)
	assert.True(t, settings.ForceFormat)
	assert.Empty(t, settings.HTTPProtocol)
	assert.Zero(t, settings.HTTP2ConnectionShards)

	encoded, err := json.Marshal(settings)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "http_protocol")
	assert.NotContains(t, string(encoded), "http2_connection_shards")
	assert.NotContains(t, string(encoded), "tls_insecure_skip_verify")

	explicit := ChannelSettings{
		Proxy:                 "socks5://127.0.0.1:1080",
		HTTPProtocol:          HTTPProtocolHTTP1,
		HTTP2ConnectionShards: 1,
		TLSInsecureSkipVerify: true,
	}
	encoded, err = json.Marshal(explicit)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"http_protocol":"http1"`)
	assert.Contains(t, string(encoded), `"tls_insecure_skip_verify":true`)

	var decoded ChannelSettings
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.Equal(t, explicit.HTTPProtocol, decoded.HTTPProtocol)
	assert.Equal(t, 1, decoded.HTTP2ConnectionShards)
	assert.True(t, decoded.TLSInsecureSkipVerify)

	sharded := ChannelSettings{HTTP2ConnectionShards: 4}
	encoded, err = json.Marshal(sharded)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"http2_connection_shards":4`)
	assert.NotContains(t, string(encoded), "http_protocol")
}

func TestChannelSettingsValidateHTTPTransport(t *testing.T) {
	require.NoError(t, (&ChannelSettings{}).ValidateHTTPTransport())
	require.NoError(t, (&ChannelSettings{HTTPProtocol: "AUTO"}).ValidateHTTPTransport())
	require.NoError(t, (&ChannelSettings{HTTPProtocol: "http1"}).ValidateHTTPTransport())
	require.NoError(t, (&ChannelSettings{HTTP2ConnectionShards: 8}).ValidateHTTPTransport())

	err := (&ChannelSettings{HTTPProtocol: "http2"}).ValidateHTTPTransport()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http_protocol")

	err = (&ChannelSettings{HTTP2ConnectionShards: -1}).ValidateHTTPTransport()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http2_connection_shards")

	err = (&ChannelSettings{HTTP2ConnectionShards: 9}).ValidateHTTPTransport()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http2_connection_shards")

	err = (&ChannelSettings{HTTPProtocol: "http1", HTTP2ConnectionShards: 2}).ValidateHTTPTransport()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http2_connection_shards")
}

func TestChannelSettingsAccountPoolBindingCodecContract(t *testing.T) {
	for _, tc := range []struct {
		name               string
		body               string
		wantError          bool
		wantEffectiveIDs   []int
		wantUnsetOverrides bool
	}{
		{name: "legacy account ids", body: `{"account_pool":{"platform":"openai","account_ids":[4,7]}}`, wantEffectiveIDs: []int{4, 7}},
		{name: "null account pool remains absent", body: `{"account_pool":null}`},
		{name: "nil account pool remains absent", body: `{"proxy":""}`},
		{name: "explicit bindings empty supersedes legacy ids", body: `{"account_pool":{"platform":"openai","account_ids":[4],"bindings":[]}}`, wantEffectiveIDs: []int{}},
		{name: "null bindings inherit legacy ids", body: `{"account_pool":{"platform":"openai","account_ids":[9],"bindings":null}}`, wantEffectiveIDs: []int{9}},
		{name: "explicit empty model scope is preserved", body: `{"account_pool":{"platform":"openai","bindings":[{"account_id":4,"models":[]}]}}`, wantEffectiveIDs: []int{4}},
		{name: "nil overrides remain inherited", body: `{"account_pool":{"platform":"openai","bindings":[{"account_id":4}]}}`, wantEffectiveIDs: []int{4}, wantUnsetOverrides: true},
		{name: "null models remain inherited", body: `{"account_pool":{"platform":"openai","bindings":[{"account_id":4,"models":null}]}}`, wantEffectiveIDs: []int{4}, wantUnsetOverrides: true},
		{name: "explicit zero false and model scope", body: `{"account_pool":{"platform":"anthropic","bindings":[{"account_id":4,"priority":0,"weight":0,"enabled":false,"models":["claude-sonnet"]}]}}`, wantEffectiveIDs: []int{4}},
		{name: "invalid platform", body: `{"account_pool":{"platform":"gemini"}}`, wantError: true},
		{name: "duplicate account ids", body: `{"account_pool":{"platform":"openai","account_ids":[4,4]}}`, wantError: true},
		{name: "invalid account id", body: `{"account_pool":{"platform":"openai","bindings":[{"account_id":0}]}}`, wantError: true},
		{name: "priority out of bounds", body: `{"account_pool":{"platform":"openai","bindings":[{"account_id":4,"priority":1000001}]}}`, wantError: true},
		{name: "weight out of bounds", body: `{"account_pool":{"platform":"openai","bindings":[{"account_id":4,"weight":1000001}]}}`, wantError: true},
		{name: "duplicate model scope", body: `{"account_pool":{"platform":"openai","bindings":[{"account_id":4,"models":["gpt-5","gpt-5"]}]}}`, wantError: true},
		{name: "sticky duration out of bounds", body: `{"account_pool":{"platform":"openai","sticky_seconds":86401}}`, wantError: true},
		{name: "wrong optional scalar types", body: `{"account_pool":{"platform":"openai","bindings":[{"account_id":4,"enabled":0}]}}`, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var settings ChannelSettings
			err := kitutil.Unmarshal([]byte(tc.body), &settings)
			if err == nil {
				err = settings.ValidateRequestLimits()
			}
			if tc.wantError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			encoded, err := kitutil.Marshal(settings)
			require.NoError(t, err)
			var restored ChannelSettings
			require.NoError(t, kitutil.Unmarshal(encoded, &restored))
			if settings.AccountPool == nil {
				assert.Nil(t, restored.AccountPool)
				assert.NotContains(t, string(encoded), `"account_pool"`)
				return
			}
			require.NotNil(t, restored.AccountPool)
			assert.Equal(t, settings.AccountPool.Platform, restored.AccountPool.Platform)
			assert.Equal(t, settings.AccountPool.AccountIDs, restored.AccountPool.AccountIDs)
			if settings.AccountPool.Bindings == nil {
				assert.Nil(t, restored.AccountPool.Bindings, "absent bindings remain inherited legacy IDs")
			} else {
				require.NotNil(t, restored.AccountPool.Bindings)
				assert.Equal(t, *settings.AccountPool.Bindings, *restored.AccountPool.Bindings)
				if len(*restored.AccountPool.Bindings) == 0 {
					assert.Contains(t, string(encoded), `"bindings":[]`)
				}
			}
			effective := restored.AccountPool.EffectiveBindings()
			effectiveIDs := make([]int, 0, len(effective))
			for _, binding := range effective {
				effectiveIDs = append(effectiveIDs, binding.AccountID)
			}
			assert.Equal(t, tc.wantEffectiveIDs, effectiveIDs, "effective bindings preserve legacy IDs unless an explicit list replaces them")
			if len(effective) == 1 {
				binding := effective[0]
				if tc.name == "explicit empty model scope is preserved" {
					require.NotNil(t, binding.Models)
					assert.Empty(t, *binding.Models)
					assert.Contains(t, string(encoded), `"models":[]`)
					return
				}
				if tc.wantUnsetOverrides || settings.AccountPool.Bindings == nil {
					// A legacy account_ids binding has no stored overrides; only an
					// explicit bindings entry can carry zero/false values.
					assert.Nil(t, binding.Priority)
					assert.Nil(t, binding.Weight)
					assert.Nil(t, binding.Enabled)
					assert.Nil(t, binding.Models)
					assert.NotContains(t, string(encoded), `"priority"`)
					assert.NotContains(t, string(encoded), `"weight"`)
					assert.NotContains(t, string(encoded), `"enabled"`)
					assert.NotContains(t, string(encoded), `"models"`)
					return
				}
				require.NotNil(t, binding.Priority)
				require.NotNil(t, binding.Weight)
				require.NotNil(t, binding.Enabled)
				assert.Zero(t, *binding.Priority)
				assert.Zero(t, *binding.Weight)
				assert.False(t, *binding.Enabled)
				require.NotNil(t, binding.Models)
				assert.Equal(t, []string{"claude-sonnet"}, *binding.Models)
				assert.Contains(t, string(encoded), `"priority":0`)
				assert.Contains(t, string(encoded), `"weight":0`)
				assert.Contains(t, string(encoded), `"enabled":false`)
			}
		})
	}
}

func TestChannelOtherSettingsValidateToolLossPolicy(t *testing.T) {
	require.NoError(t, (*ChannelOtherSettings)(nil).ValidateToolLossPolicy())
	require.NoError(t, (&ChannelOtherSettings{}).ValidateToolLossPolicy())
	require.NoError(t, (&ChannelOtherSettings{ToolLossPolicy: "allow"}).ValidateToolLossPolicy())
	require.NoError(t, (&ChannelOtherSettings{ToolLossPolicy: "safe"}).ValidateToolLossPolicy())
	require.NoError(t, (&ChannelOtherSettings{ToolLossPolicy: "strict"}).ValidateToolLossPolicy())

	err := (&ChannelOtherSettings{ToolLossPolicy: "drop"}).ValidateToolLossPolicy()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tool_loss_policy")
}

func TestModelEndpointExactAndPrefix(t *testing.T) {
	settings := ChannelSettings{SupportedEndpoints: []string{"chat"}, ModelEndpoints: map[string]string{
		"gemini-*": "gemini", "gemini-3*": "responses", "gemini-3-pro": "messages",
	}}
	require.NoError(t, settings.ValidateSupportedEndpoints())
	assert.Equal(t, "messages", settings.ModelEndpoint("gemini-3-pro"))
	assert.Equal(t, "responses", settings.ModelEndpoint("gemini-3-flash"))
	assert.Equal(t, "gemini", settings.ModelEndpoint("gemini-2"))
	assert.Empty(t, settings.ModelEndpoint("other"))
	for _, pattern := range []string{"*", "gem*ini", "gemini-**", " gemini-*"} {
		settings.ModelEndpoints = map[string]string{pattern: "gemini"}
		require.Error(t, settings.ValidateSupportedEndpoints(), pattern)
	}
}
