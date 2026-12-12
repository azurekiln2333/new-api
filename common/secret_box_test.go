package common

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSecretBoxRoundTripAndBinding(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-secret-box-key-for-tests")
	t.Setenv("SESSION_SECRET", "")
	plaintext := []byte(`{"access_token":"synthetic-access-only"}`)
	purpose := "accounts/credentials/17"
	first, err := SealSecret(plaintext, purpose)
	require.NoError(t, err)
	second, err := SealSecret(plaintext, purpose)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(first, "v1:"))
	assert.NotEqual(t, first, second, "each encryption gets a fresh nonce")
	assert.NotContains(t, first, "synthetic-access-only")
	opened, err := OpenSecret(first, purpose)
	require.NoError(t, err)
	assert.Equal(t, plaintext, opened)
	for _, other := range []string{"accounts/credentials/18", "proxies/password/17"} {
		opened, err = OpenSecret(first, other)
		assert.ErrorIs(t, err, ErrSecretBoxInvalid)
		assert.Nil(t, opened)
	}
	encoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(first, "v1:"))
	require.NoError(t, err)
	encoded[len(encoded)-1] ^= 1
	opened, err = OpenSecret("v1:"+base64.StdEncoding.EncodeToString(encoded), purpose)
	assert.ErrorIs(t, err, ErrSecretBoxInvalid)
	assert.Nil(t, opened)
	t.Setenv("CRYPTO_SECRET", "synthetic-replacement-key-for-tests")
	opened, err = OpenSecret(first, purpose)
	assert.ErrorIs(t, err, ErrSecretBoxInvalid)
	assert.Nil(t, opened)
}

func TestSecretBoxStableSecretAndInvalidEnvelopes(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "")
	t.Setenv("SESSION_SECRET", "")
	_, err := SealSecret([]byte("synthetic"), "accounts/credentials/1")
	require.ErrorIs(t, err, ErrSecretBoxUnconfigured)
	assert.Equal(t, "Set CRYPTO_SECRET or SESSION_SECRET before storing account credentials", err.Error())
	_, err = OpenSecret("v1:anything", "accounts/credentials/1")
	assert.ErrorIs(t, err, ErrSecretBoxUnconfigured)
	t.Setenv("SESSION_SECRET", "synthetic-stable-session-secret")
	sealed, err := SealSecret(nil, "accounts/credentials/1")
	require.NoError(t, err)
	opened, err := OpenSecret(sealed, "accounts/credentials/1")
	require.NoError(t, err)
	assert.Empty(t, opened)
	for _, envelope := range []string{"", "v2:unknown", "v1:!", "v1:AA=="} {
		_, err = OpenSecret(envelope, "accounts/credentials/1")
		assert.ErrorIs(t, err, ErrSecretBoxInvalid)
	}
	_, err = SealSecret([]byte("synthetic"), "")
	assert.ErrorIs(t, err, ErrSecretBoxInvalid)
}
