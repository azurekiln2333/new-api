package console_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApiInfoVisibilityValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		field   string
		wantErr bool
	}{
		{name: "legacy entry", field: ""},
		{name: "visible entry", field: `,"hidden":false`},
		{name: "hidden entry", field: `,"hidden":true`},
		{name: "string is not a boolean", field: `,"hidden":"true"`, wantErr: true},
		{name: "number is not a boolean", field: `,"hidden":1`, wantErr: true},
		{name: "null is not a boolean", field: `,"hidden":null`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := `[{"id":7,"url":"https://api.example.com","route":"Main","description":"Primary","color":"blue","node_name":"private-node"` + tc.field + `}]`
			err := ValidateConsoleSettings(settings, "ApiInfo")
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestApiInfoPublicVisibilityPreservesAdminEntries(t *testing.T) {
	settings := GetConsoleSetting()
	original := settings.ApiInfo
	t.Cleanup(func() { settings.ApiInfo = original })
	settings.ApiInfo = `[
		{"id":7,"url":"https://legacy.example.com","route":"Legacy","description":"Existing entry","color":"blue","node_name":"private-node"},
		{"id":8,"url":"https://hidden.example.com","route":"Private route","description":"Private entry","color":"red","node_name":"private-node","hidden":true},
		{"id":9,"url":"https://visible.example.com","route":"Visible","description":"Public entry","color":"green","node_name":"private-node","hidden":false}
	]`

	require.NoError(t, ValidateConsoleSettings(settings.ApiInfo, "ApiInfo"))
	public := GetPublicApiInfo()
	require.Len(t, public, 2)
	assert.Equal(t, float64(7), public[0]["id"])
	assert.Equal(t, float64(9), public[1]["id"])
	for _, entry := range public {
		assert.NotContains(t, entry, "node_name")
		assert.NotContains(t, entry, "hidden")
	}
	payload, err := common.Marshal(public)
	require.NoError(t, err)
	assert.NotContains(t, string(payload), "hidden.example.com")
	assert.NotContains(t, string(payload), "Private route")
	assert.NotContains(t, string(payload), "private-node")

	admin := GetApiInfo()
	require.Len(t, admin, 3)
	assert.Equal(t, true, admin[1]["hidden"])
	assert.Equal(t, "private-node", admin[1]["node_name"])
	bindings := ApiInfoBindings()
	require.Len(t, bindings, 2)
	assert.Equal(t, float64(7), bindings[0]["id"])
	assert.Equal(t, float64(9), bindings[1]["id"])
	assert.Equal(t, "private-node", bindings[0]["node_name"])
	assert.Equal(t, "private-node", bindings[1]["node_name"])
}

func TestApiInfoAllHiddenAndEmptyListsStayEmpty(t *testing.T) {
	settings := GetConsoleSetting()
	original := settings.ApiInfo
	t.Cleanup(func() { settings.ApiInfo = original })
	for _, data := range []string{
		"",
		"[]",
		`[{"id":1,"url":"https://hidden.example.com","route":"Private","description":"Hidden","color":"blue","node_name":"private-node","hidden":true}]`,
	} {
		settings.ApiInfo = data
		assert.Empty(t, GetPublicApiInfo())
		assert.Empty(t, ApiInfoBindings())
		payload, err := common.Marshal(GetPublicApiInfo())
		require.NoError(t, err)
		assert.JSONEq(t, "[]", string(payload))
	}
}
