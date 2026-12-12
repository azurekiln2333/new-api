package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	VerificationScopeCPASettings = "cpa.settings.update"
	VerificationScopeCPAProbe    = "cpa.connection.test"
)

// Proofs carry only non-secret intent and current configuration identity. Never
// put a management key (or a digest of a human-selected key) into a proof input.
type CPASettingsContext struct {
	BaseURL   string `json:"base_url"`
	Revision  string `json:"revision"`
	KeyAction string `json:"key_action"`
}

type CPAProbeContext struct {
	Revision string `json:"revision"`
}

func CPASettingsOperation(input model.CPASettingsUpdate) (VerificationOperation, error) {
	action := "keep"
	if input.ManagementKey != "" {
		action = "replace"
	}
	if input.ClearKey {
		action = "clear"
	}
	encoded, err := common.Marshal(CPASettingsContext{BaseURL: input.BaseURL, Revision: input.Revision, KeyAction: action})
	return VerificationOperation{Scope: VerificationScopeCPASettings, Context: encoded}, err
}
