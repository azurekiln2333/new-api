package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeCPABaseURLAcceptsBareHost(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{input: "cpa.azurekiln.cn", want: "https://cpa.azurekiln.cn"},
		{input: "  cpa.example.com/  ", want: "https://cpa.example.com"},
		{input: "https://cpa.example.com", want: "https://cpa.example.com"},
		{input: "http://localhost:8317", want: "http://localhost:8317"},
	}
	for _, tc := range cases {
		got, err := NormalizeCPABaseURL(tc.input)
		require.NoError(t, err, tc.input)
		assert.Equal(t, tc.want, got, tc.input)
	}

	for _, rejected := range []string{"http://cpa.example.com", "cpa.example.com?x=1", "user:pass@cpa.example.com"} {
		_, err := NormalizeCPABaseURL(rejected)
		assert.ErrorIs(t, err, ErrCPASettingsInvalid, rejected)
	}
}
