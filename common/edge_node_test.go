package common

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEdgeNodeHandshakeMACIsBoundToNodeChallengeAndIssueTime(t *testing.T) {
	secret := "test-session-secret"
	challenge := make([]byte, 32)
	for i := range challenge {
		challenge[i] = byte(i + 1)
	}
	issuedAt := time.Unix(1_800_000_000, 0).Unix()
	proof := EdgeNodeHandshakeMAC(secret, "edge-a", challenge, issuedAt)
	require.Len(t, proof, 32)

	assert.Equal(t, proof, EdgeNodeHandshakeMAC(secret, "edge-a", challenge, issuedAt), "same inputs must agree")
	assert.NotEqual(t, proof, EdgeNodeHandshakeMAC(secret, "edge-b", challenge, issuedAt), "node name is bound")
	assert.NotEqual(t, proof, EdgeNodeHandshakeMAC(secret, "edge-a", challenge, issuedAt+1), "issue time is bound")
	other := append([]byte(nil), challenge...)
	other[0] ^= 0xff
	assert.NotEqual(t, proof, EdgeNodeHandshakeMAC(secret, "edge-a", other, issuedAt), "challenge is bound")
	assert.NotEqual(t, proof, EdgeNodeHandshakeMAC("other-secret", "edge-a", challenge, issuedAt), "secret is bound")
	assert.Nil(t, EdgeNodeHandshakeMAC("", "edge-a", challenge, issuedAt), "empty secret is refused")
}

func TestEdgeNodeTokenRoundTripAndRejections(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	secret := "test-session-secret"
	token, claims, err := IssueEdgeNodeToken(secret, "edge-a", now, EdgeNodeTokenTTL)
	require.NoError(t, err)
	assert.Equal(t, "edge-a", claims.NodeName)
	assert.NotContains(t, token, secret, "raw SESSION_SECRET must never appear in the token")

	verified, err := VerifyEdgeNodeToken(secret, token, now.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, claims, verified)

	_, err = VerifyEdgeNodeToken(secret, token, now.Add(EdgeNodeTokenTTL+time.Second))
	assert.ErrorIs(t, err, ErrEdgeNodeTokenExpired)

	_, err = VerifyEdgeNodeToken("another-secret", token, now)
	assert.ErrorIs(t, err, ErrEdgeNodeTokenInvalid)

	_, err = VerifyEdgeNodeToken(secret, token+"x", now)
	assert.ErrorIs(t, err, ErrEdgeNodeTokenInvalid)

	_, err = VerifyEdgeNodeToken(secret, "not-a-token", now)
	assert.ErrorIs(t, err, ErrEdgeNodeTokenInvalid)

	_, _, err = IssueEdgeNodeToken("", "edge-a", now, EdgeNodeTokenTTL)
	assert.ErrorIs(t, err, ErrEdgeNodeSecretUnconfigured)

	_, err = VerifyEdgeNodeToken("", token, now)
	assert.ErrorIs(t, err, ErrEdgeNodeSecretUnconfigured)
}

func TestEdgeNodeSnapshotSecretSealsAndBindsPurpose(t *testing.T) {
	secret := "test-session-secret"
	purpose := EdgeNodeChannelKeyPurpose(42, 1)
	sealed, err := SealEdgeNodeSnapshotSecretWithSecret(secret, "sk-upstream-123", purpose)
	require.NoError(t, err)
	assert.NotContains(t, sealed, "sk-upstream-123")
	assert.True(t, len(sealed) > len("e1:"))

	opened, err := OpenEdgeNodeSnapshotSecretWithSecret(secret, sealed, purpose)
	require.NoError(t, err)
	assert.Equal(t, "sk-upstream-123", opened)

	_, err = OpenEdgeNodeSnapshotSecretWithSecret(secret, sealed, EdgeNodeChannelKeyPurpose(42, 2))
	assert.ErrorIs(t, err, ErrSecretBoxInvalid, "purpose binds the envelope to one channel key slot")

	_, err = OpenEdgeNodeSnapshotSecretWithSecret("another-secret", sealed, purpose)
	assert.ErrorIs(t, err, ErrSecretBoxInvalid)

	_, err = OpenEdgeNodeSnapshotSecretWithSecret(secret, "plain", purpose)
	assert.ErrorIs(t, err, ErrSecretBoxInvalid)

	_, err = SealEdgeNodeSnapshotSecretWithSecret("", "value", purpose)
	assert.ErrorIs(t, err, ErrEdgeNodeSecretUnconfigured)

	assert.Equal(t, "channel-key/7/0", EdgeNodeChannelKeyPurpose(7, 0))
}
