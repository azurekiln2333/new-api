package codex

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

type OAuthKey = types.CodexOAuthKey

// CredentialProvider supplies the exact account credential selected for this
// attempt. The zero-value adaptor continues parsing the existing channel key.
type CredentialProvider interface {
	CodexCredential(context.Context) (*OAuthKey, error)
}

func ParseOAuthKey(raw string) (*OAuthKey, error) {
	if raw == "" {
		return nil, errors.New("codex channel: empty oauth key")
	}
	var key OAuthKey
	if err := common.Unmarshal([]byte(raw), &key); err != nil {
		return nil, errors.New("codex channel: invalid oauth key json")
	}
	return &key, nil
}
