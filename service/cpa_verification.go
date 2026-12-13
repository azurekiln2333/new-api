package service

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	VerificationScopeCPASettings = "cpa.settings.update"
	VerificationScopeCPAProbe    = "cpa.connection.test"
	VerificationScopeCPAImport   = "cpa.credentials.import"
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

// Import authorization binds the entire selected identity set, never remote
// filenames, management credentials or provider secrets.
type CPAImportContext struct {
	Revision    string   `json:"revision"`
	AuthIndexes []string `json:"auth_indexes"`
}

func (input *CPAImportContext) Normalize() error {
	if input.Revision == "" || len(input.Revision) > 64 || !utf8.ValidString(input.Revision) || strings.TrimSpace(input.Revision) != input.Revision ||
		len(input.AuthIndexes) == 0 || len(input.AuthIndexes) > 100 {
		return ErrVerificationContextInvalid
	}
	for _, character := range input.Revision {
		if unicode.IsControl(character) {
			return ErrVerificationContextInvalid
		}
	}
	for _, index := range input.AuthIndexes {
		if index == "" || len(index) > 128 || !utf8.ValidString(index) || strings.TrimSpace(index) != index || strings.ContainsAny(index, "/\\:") {
			return ErrVerificationContextInvalid
		}
		for _, character := range index {
			if unicode.IsControl(character) {
				return ErrVerificationContextInvalid
			}
		}
	}
	input.AuthIndexes = slices.Clone(input.AuthIndexes)
	slices.Sort(input.AuthIndexes)
	input.AuthIndexes = slices.Compact(input.AuthIndexes)
	return nil
}

func CPAImportOperation(input CPAImportContext) (VerificationOperation, error) {
	if err := input.Normalize(); err != nil {
		return VerificationOperation{}, err
	}
	encoded, err := common.Marshal(input)
	return VerificationOperation{Scope: VerificationScopeCPAImport, Context: encoded}, err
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
