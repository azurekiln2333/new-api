package operation_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The console risk-control form posts through the ordinary option write path,
// which calls ValidateAuditRiskOption before any value is stored. These cases
// pin the exact bounds the UI mirrors so a drift between the two is caught
// before a save rejects a valid operator input.

func TestValidateAuditRiskOptionBounds(t *testing.T) {
	cases := []struct {
		name    string
		key     string
		value   string
		wantErr bool
	}{
		{"enable on", AutoBanEnabledOptionKey, "true", false},
		{"enable off", AutoBanEnabledOptionKey, "false", false},
		{"enable garbage", AutoBanEnabledOptionKey, "1", true},
		{"threshold min", AutoBanThresholdOptionKey, "1", false},
		{"threshold max", AutoBanThresholdOptionKey, "1000", false},
		{"threshold below min", AutoBanThresholdOptionKey, "0", true},
		{"threshold above max", AutoBanThresholdOptionKey, "1001", true},
		{"threshold not a number", AutoBanThresholdOptionKey, "three", true},
		{"window one minute", AutoBanWindowSecondsOptionKey, "60", false},
		{"window thirty days", AutoBanWindowSecondsOptionKey, "2592000", false},
		{"window below one minute", AutoBanWindowSecondsOptionKey, "59", true},
		{"window above thirty days", AutoBanWindowSecondsOptionKey, "2592001", true},
		{"prehash min", PrehashMinLengthOptionKey, "8", false},
		{"prehash max", PrehashMinLengthOptionKey, "4096", false},
		{"prehash below min", PrehashMinLengthOptionKey, "7", true},
		{"prehash above max", PrehashMinLengthOptionKey, "4097", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateAuditRiskOption(tc.key, tc.value)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

// AuditRisk folds a corrupted option back to the shipped defaults on every
// read, so a hand-edited option row can never widen the admission window or
// admit a one-character message.
func TestAuditRiskNormalizeOutOfRange(t *testing.T) {
	SetAuditRiskForTest(AuditRiskSetting{
		AutoBanEnabled:       true,
		AutoBanThreshold:     0,
		AutoBanWindowSeconds: 30 * 24 * 3600 * 2,
		PrehashMinLength:     1,
	})
	t.Cleanup(func() { SetAuditRiskForTest(DefaultAuditRiskSetting()) })

	policy := AuditRisk()
	assert.True(t, policy.AutoBanEnabled)
	assert.Equal(t, AuditRiskDefaultAutoBanThreshold, policy.AutoBanThreshold)
	assert.Equal(t, AuditRiskDefaultAutoBanWindowSeconds, policy.AutoBanWindowSeconds)
	assert.Equal(t, AuditRiskDefaultPrehashMinLength, policy.PrehashMinLength)
}
