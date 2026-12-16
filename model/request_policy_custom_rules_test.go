package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestPolicyUpstreamErrorCustomRules(t *testing.T) {
	t.Run("build parses and compiles rules", func(t *testing.T) {
		value := `[{"id":"round-limit","name":"Turn limit","enabled":true,"match_status_codes":"400,500-599","match_type":"contains","match_pattern":"reached 100","channel_ids":[89],"response_status":429,"response_code":"turn_limit","response_message":"Custom message","skip_retry":true,"skip_auto_disable":true}]`
		snapshot, err := BuildRequestPolicy(map[string]string{UpstreamErrorCustomRulesOption: value})
		require.NoError(t, err)
		require.Len(t, snapshot.UpstreamErrorCustomRules, 1)
		rule := snapshot.UpstreamErrorCustomRules[0]
		assert.Equal(t, "round-limit", rule.ID)
		assert.True(t, rule.Enabled)
		assert.Equal(t, 429, rule.ResponseStatus)
		assert.Equal(t, "turn_limit", rule.ResponseCode)
		assert.Equal(t, "Custom message", rule.ResponseMessage)
		assert.True(t, rule.SkipRetry)
		assert.True(t, rule.SkipAutoDisable)
		assert.JSONEq(t, value, snapshot.Options[UpstreamErrorCustomRulesOption])

		matched := snapshot.MatchUpstreamErrorCustomRules(400, "context_length_exceeded", "invalid_request_error", "This conversation has reached 100 model turns", 89)
		require.NotNil(t, matched)
		assert.Equal(t, "round-limit", matched.ID)
		assert.Nil(t, snapshot.MatchUpstreamErrorCustomRules(400, "x", "y", "This conversation has reached 100 model turns", 7), "channel filter excludes other channels")
		assert.Nil(t, snapshot.MatchUpstreamErrorCustomRules(401, "x", "y", "This conversation has reached 100 model turns", 89), "status filter")
		assert.Nil(t, snapshot.MatchUpstreamErrorCustomRules(400, "x", "y", "unrelated message", 89))
	})

	t.Run("defaults to any channel when channel_ids is empty", func(t *testing.T) {
		snapshot, err := BuildRequestPolicy(map[string]string{UpstreamErrorCustomRulesOption: `[{"id":"any","name":"Any","match_pattern":"reached 100","response_message":"m"}]`})
		require.NoError(t, err)
		rule := snapshot.MatchUpstreamErrorCustomRules(400, "", "", "reached 100 turns", 0)
		require.NotNil(t, rule)
		assert.Equal(t, "upstream_custom_error", rule.ResponseCode)
		assert.NotNil(t, snapshot.MatchUpstreamErrorCustomRules(400, "", "", "reached 100 turns", 5))
	})

	t.Run("regex matching", func(t *testing.T) {
		snapshot, err := BuildRequestPolicy(map[string]string{UpstreamErrorCustomRulesOption: `[{"id":"re","name":"Re","match_type":"regex","match_pattern":"reached\\s+\\d+\\s+turns","response_message":"m"}]`})
		require.NoError(t, err)
		require.NotNil(t, snapshot.MatchUpstreamErrorCustomRules(400, "", "", "reached 105 turns", 0))
		assert.Nil(t, snapshot.MatchUpstreamErrorCustomRules(400, "", "", "normal message", 0))
	})

	t.Run("disabled rules never match", func(t *testing.T) {
		snapshot, err := BuildRequestPolicy(map[string]string{UpstreamErrorCustomRulesOption: `[{"id":"off","name":"Off","enabled":false,"match_pattern":"reached 100","response_message":"m"}]`})
		require.NoError(t, err)
		assert.Nil(t, snapshot.MatchUpstreamErrorCustomRules(400, "", "", "reached 100 turns", 0))
	})

	t.Run("first matching rule wins", func(t *testing.T) {
		snapshot, err := BuildRequestPolicy(map[string]string{UpstreamErrorCustomRulesOption: `[{"id":"first","name":"First","match_pattern":"reached","response_message":"first"},{"id":"second","name":"Second","match_pattern":"reached","response_message":"second"}]`})
		require.NoError(t, err)
		matched := snapshot.MatchUpstreamErrorCustomRules(400, "", "", "reached 100 turns", 0)
		require.NotNil(t, matched)
		assert.Equal(t, "first", matched.ID)
	})

	for _, tc := range []struct {
		name  string
		value string
		valid bool
	}{
		{"not an array", `{}`, false},
		{"empty rules allowed", `[]`, true},
		{"blank message rejected", `[{"id":"x","name":"X","match_pattern":"p","response_message":"  "}]`, false},
		{"unknown field rejected", `[{"id":"x","name":"X","match_pattern":"p","response_message":"m","extra":1}]`, false},
		{"duplicate id rejected", `[{"id":"x","name":"X","match_pattern":"p","response_message":"m"},{"id":"x","name":"Y","match_pattern":"q","response_message":"n"}]`, false},
		{"bad id rejected", `[{"id":"Bad Id!","name":"X","match_pattern":"p","response_message":"m"}]`, false},
		{"bad match_type rejected", `[{"id":"x","name":"X","match_type":"glob","match_pattern":"p","response_message":"m"}]`, false},
		{"bad regex rejected", `[{"id":"x","name":"X","match_type":"regex","match_pattern":"(","response_message":"m"}]`, false},
		{"backreference regex rejected", `[{"id":"x","name":"X","match_type":"regex","match_pattern":"(a)\\1","response_message":"m"}]`, false},
		{"nested quantifier regex rejected", `[{"id":"x","name":"X","match_type":"regex","match_pattern":"(a+)+","response_message":"m"}]`, false},
		{"non-capturing nested quantifier regex rejected", `[{"id":"x","name":"X","match_type":"regex","match_pattern":"(?:a+)+","response_message":"m"}]`, false},
		{"flag-scoped nested quantifier regex rejected", `[{"id":"x","name":"X","match_type":"regex","match_pattern":"(?i:a+)+","response_message":"m"}]`, false},
		{"doubly nested quantifier regex rejected", `[{"id":"x","name":"X","match_type":"regex","match_pattern":"((a+))+","response_message":"m"}]`, false},
		{"nested brace quantifier regex rejected", `[{"id":"x","name":"X","match_type":"regex","match_pattern":"(a{1,3}){1,3}","response_message":"m"}]`, false},
		{"case-insensitive and lazy regex accepted", `[{"id":"x","name":"X","match_type":"regex","match_pattern":"(?i)reached.*?\\d+\\s+turns","response_message":"m"}]`, true},
		{"bad response status rejected", `[{"id":"x","name":"X","match_pattern":"p","response_message":"m","response_status":200}]`, false},
		{"bad response status text rejected", `[{"id":"x","name":"X","match_pattern":"p","response_message":"m","response_status":700}]`, false},
		{"bad status code list rejected", `[{"id":"x","name":"X","match_pattern":"p","response_message":"m","match_status_codes":"abc"}]`, false},
		{"status code out of range", `[{"id":"x","name":"X","match_pattern":"p","response_message":"m","match_status_codes":"99"}]`, false},
		{"status code range accepted", `[{"id":"x","name":"X","match_pattern":"p","response_message":"m","match_status_codes":"400,500-599"}]`, true},
		{"non positive channel id rejected", `[{"id":"x","name":"X","match_pattern":"p","response_message":"m","channel_ids":[0]}]`, false},
		{"message too long rejected", `[{"id":"x","name":"X","match_pattern":"p","response_message":"` + strings.Repeat("a", 1025) + `"}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, err := BuildRequestPolicy(map[string]string{UpstreamErrorCustomRulesOption: tc.value})
			if tc.valid {
				require.NoError(t, err)
				require.NotNil(t, snapshot)
				return
			}
			require.Error(t, err)
			assert.Nil(t, snapshot)
		})
	}
}

func TestRequestPolicyRelayApiSwitchOptions(t *testing.T) {
	defaults, err := BuildRequestPolicy(nil)
	require.NoError(t, err)
	assert.True(t, defaults.RelayApiEnabled)
	assert.Empty(t, defaults.RelayApiDisabledMessage)
	assert.Equal(t, "true", defaults.Options[RelayApiEnabledOption])

	snapshot, err := BuildRequestPolicy(map[string]string{
		RelayApiEnabledOption:         "false",
		RelayApiDisabledMessageOption: "  Maintenance window  ",
	})
	require.NoError(t, err)
	assert.False(t, snapshot.RelayApiEnabled)
	assert.Equal(t, "Maintenance window", snapshot.RelayApiDisabledMessage)
	assert.Equal(t, "false", snapshot.Options[RelayApiEnabledOption])
	assert.Equal(t, "Maintenance window", snapshot.Options[RelayApiDisabledMessageOption])

	_, err = BuildRequestPolicy(map[string]string{RelayApiEnabledOption: "not-a-bool"})
	assert.Error(t, err)
	_, err = BuildRequestPolicy(map[string]string{RelayApiDisabledMessageOption: strings.Repeat("a", 1025)})
	assert.Error(t, err)
}

func TestRequestPolicyRelaySwitchIsNotAPolicyKey(t *testing.T) {
	assert.True(t, IsRelayApiSwitchOption(RelayApiEnabledOption))
	assert.True(t, IsRelayApiSwitchOption(RelayApiDisabledMessageOption))
	assert.False(t, IsRequestPolicyOption(RelayApiEnabledOption))
	assert.False(t, IsRequestPolicyOption(RelayApiDisabledMessageOption))
	assert.True(t, IsRequestPolicyOption(UpstreamErrorCustomRulesOption))
}

func TestRefreshRequestPolicySnapshotPreservesRelayApiSwitch(t *testing.T) {
	prevSnapshot := CurrentRequestPolicy()
	t.Cleanup(func() { ReplaceRequestPolicySnapshot(prevSnapshot) })

	common.OptionMapRWMutex.Lock()
	wasNil := common.OptionMap == nil
	if wasNil {
		common.OptionMap = make(map[string]string)
	}
	prevEnabled, hadEnabled := common.OptionMap[RelayApiEnabledOption]
	prevMessage, hadMessage := common.OptionMap[RelayApiDisabledMessageOption]
	common.OptionMap[RelayApiEnabledOption] = "false"
	common.OptionMap[RelayApiDisabledMessageOption] = "  Scheduled maintenance  "
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		if wasNil {
			common.OptionMap = nil
		} else {
			if hadEnabled {
				common.OptionMap[RelayApiEnabledOption] = prevEnabled
			} else {
				delete(common.OptionMap, RelayApiEnabledOption)
			}
			if hadMessage {
				common.OptionMap[RelayApiDisabledMessageOption] = prevMessage
			} else {
				delete(common.OptionMap, RelayApiDisabledMessageOption)
			}
		}
		common.OptionMapRWMutex.Unlock()
	})

	require.NoError(t, refreshRequestPolicySnapshot())
	snapshot := CurrentRequestPolicy()
	assert.False(t, snapshot.RelayApiEnabled)
	assert.Equal(t, "Scheduled maintenance", snapshot.RelayApiDisabledMessage)
}
