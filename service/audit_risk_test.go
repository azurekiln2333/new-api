package service

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// C3: only a confirmed review verdict that actually rejected the request scores
// a violation; a released or observing review never does.
func TestAuditRiskInputsCountConfirmedRejectionsOnly(t *testing.T) {
	review := &relaycommon.RequestPluginReview{Model: "deepseek-v4.1-flash", Verdict: "violates", Category: "malware"}
	confirmed := relaycommon.RequestPluginStep{Instance: "rp", Plugin: "request-filter", Stage: "ingress", Action: "reject", Judgment: "confirmed", Review: review}
	released := relaycommon.RequestPluginStep{Instance: "rp", Plugin: "request-filter", Stage: "ingress", Action: "continue", HitAction: "observe", Judgment: "confirmed", Review: review}
	observed := relaycommon.RequestPluginStep{Instance: "rp", Plugin: "request-filter", Stage: "ingress", Action: "continue", HitAction: "observe", Judgment: "review_passed",
		Review: &relaycommon.RequestPluginReview{Model: "m", Verdict: "allowed", Category: "none"}}

	inputs := auditRiskInputs([]relaycommon.RequestPluginStep{confirmed, released, observed}, 42, "req-1", "text", true)
	require.Len(t, inputs, 1, "only the rejection counts")
	assert.Equal(t, "malware", inputs[0].Category)
	assert.True(t, inputs[0].SelfContained)
	assert.Equal(t, "text", inputs[0].Message)
	assert.Zero(t, len(auditRiskInputs([]relaycommon.RequestPluginStep{released, observed}, 42, "req-1", "", false)))
	assert.Zero(t, len(auditRiskInputs([]relaycommon.RequestPluginStep{confirmed}, 0, "req-1", "", false)), "no user means no suspicion")
}

// A repeated delivery of the same step is observed once, so a retried request
// cannot raise a user's score twice for one finding.
func TestAuditRiskInputsDedupeOneStep(t *testing.T) {
	review := &relaycommon.RequestPluginReview{Model: "m", Verdict: "violates", Category: "malware"}
	step := relaycommon.RequestPluginStep{Instance: "rp", Plugin: "request-filter", Stage: "ingress", Action: "reject", Judgment: "confirmed", Review: review}
	inputs := auditRiskInputs([]relaycommon.RequestPluginStep{step, step}, 7, "req-2", "", false)
	require.Len(t, inputs, 1)
}
