package common

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const legacySecretBoxEnvelope = "v1:AQIDBAUGBwgJCgsM+C+t0tF5qpZG1Pc2k/c5ikycIafdU+g+w1FXlRDzT1Ed85L5abDKHrcyaKljqnJbrmxyGHq2ePqobg=="

func TestSecretBoxRoundTripAndBinding(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-secret-box-key-for-tests")
	t.Setenv("SESSION_SECRET", "")
	plaintext := []byte(`{"access_token":"synthetic-access-only"}`)
	purpose := "accounts/credentials/17"
	first, err := SealSecret(plaintext, purpose)
	require.NoError(t, err)
	second, err := SealSecret(plaintext, purpose)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(first, "v2:"))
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
	parts := strings.SplitN(first, ":", 3)
	require.Len(t, parts, 3)
	encoded, err := base64.StdEncoding.DecodeString(parts[2])
	require.NoError(t, err)
	encoded[len(encoded)-1] ^= 1
	opened, err = OpenSecret("v2:"+parts[1]+":"+base64.StdEncoding.EncodeToString(encoded), purpose)
	assert.ErrorIs(t, err, ErrSecretBoxInvalid)
	assert.Nil(t, opened)
	t.Setenv("CRYPTO_SECRET", "synthetic-replacement-key-for-tests")
	opened, err = OpenSecret(first, purpose)
	assert.ErrorIs(t, err, ErrSecretBoxInvalid)
	assert.Nil(t, opened)
}

func TestSecretBoxRotationUsesFingerprintedPreviousKeysAndRewraps(t *testing.T) {
	const purpose = "accounts/credentials/17"
	const oldKey = "synthetic-legacy-key-for-rotation-tests"
	const secondOldKey = "synthetic-second-legacy-key-for-rotation"
	const newKey = "synthetic-current-key-after-rotation"
	t.Setenv("CRYPTO_SECRET", oldKey)
	t.Setenv("SESSION_SECRET", "")
	t.Setenv("CRYPTO_SECRET_PREVIOUS", "")

	plaintext := []byte(`{"access_token":"synthetic-rotation-access"}`)
	oldEnvelope, err := SealSecret(plaintext, purpose)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(oldEnvelope, "v2:"))
	oldInfo, err := InspectSecretEnvelope(oldEnvelope, purpose)
	require.NoError(t, err)
	assert.Equal(t, oldInfo.Fingerprint, oldInfo.MatchedKeyFingerprint)

	t.Setenv("CRYPTO_SECRET", secondOldKey)
	secondEnvelope, err := SealSecret(plaintext, purpose)
	require.NoError(t, err)
	secondInfo, err := InspectSecretEnvelope(secondEnvelope, purpose)
	require.NoError(t, err)
	assert.NotEqual(t, oldInfo.Fingerprint, secondInfo.Fingerprint)

	t.Setenv("CRYPTO_SECRET", newKey)
	t.Setenv("CRYPTO_SECRET_PREVIOUS", oldKey+","+secondOldKey)
	opened, err := OpenSecret(oldEnvelope, purpose)
	require.NoError(t, err)
	assert.Equal(t, plaintext, opened)
	clear(opened)

	info, err := InspectSecretEnvelope(oldEnvelope, purpose)
	require.NoError(t, err)
	assert.Equal(t, oldInfo.Fingerprint, info.Fingerprint)
	assert.True(t, info.UsesPrevious)
	assert.True(t, info.NeedsRewrap)

	status, err := SecretBoxKeyFingerprints()
	require.NoError(t, err)
	assert.NotEmpty(t, status.Current)
	assert.NotEqual(t, status.Current, oldInfo.Fingerprint)
	assert.Equal(t, []string{oldInfo.Fingerprint, secondInfo.Fingerprint}, status.Previous)
	for _, fingerprint := range append([]string{status.Current}, status.Previous...) {
		for _, key := range []string{oldKey, secondOldKey, newKey} {
			assert.NotContains(t, fingerprint, key)
		}
	}

	rewrapped, changed, err := RewrapSecret(oldEnvelope, purpose)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.NotEqual(t, oldEnvelope, rewrapped)
	newInfo, err := InspectSecretEnvelope(rewrapped, purpose)
	require.NoError(t, err)
	assert.Equal(t, status.Current, newInfo.Fingerprint)
	assert.False(t, newInfo.UsesPrevious)
	assert.False(t, newInfo.NeedsRewrap)
	opened, err = OpenSecret(rewrapped, purpose)
	require.NoError(t, err)
	assert.Equal(t, plaintext, opened)
	clear(opened)

	again, changed, err := RewrapSecret(rewrapped, purpose)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, rewrapped, again, "retrying a current-key rewrap is byte-for-byte idempotent")

	opened, err = OpenSecret(secondEnvelope, purpose)
	require.NoError(t, err)
	assert.Equal(t, plaintext, opened)
	clear(opened)

	t.Setenv("CRYPTO_SECRET_PREVIOUS", "")
	_, err = OpenSecret(oldEnvelope, purpose)
	assert.ErrorIs(t, err, ErrSecretBoxInvalid, "removing the old key makes its rows fail closed")
}

func TestSecretBoxRotationKeepsSessionSecretFallbackAndReadsLegacyEnvelopes(t *testing.T) {
	const purpose = "accounts/credentials/17"
	const oldKey = "synthetic-legacy-key-for-rotation-tests"
	t.Setenv("CRYPTO_SECRET", "")
	t.Setenv("SESSION_SECRET", oldKey)
	t.Setenv("CRYPTO_SECRET_PREVIOUS", "")

	opened, err := OpenSecret(legacySecretBoxEnvelope, purpose)
	require.NoError(t, err)
	assert.Equal(t, `{"access_token":"synthetic-legacy-access"}`, string(opened))
	clear(opened)

	legacyInfo, err := InspectSecretEnvelope(legacySecretBoxEnvelope, purpose)
	require.NoError(t, err)
	assert.Equal(t, "v1", legacyInfo.Version)
	assert.Equal(t, "", legacyInfo.Fingerprint)
	assert.False(t, legacyInfo.UsesPrevious)
	assert.True(t, legacyInfo.NeedsRewrap)

	sessionSealed, err := SealSecret([]byte("synthetic-session-fallback"), purpose)
	require.NoError(t, err)
	sessionInfo, err := InspectSecretEnvelope(sessionSealed, purpose)
	require.NoError(t, err)
	assert.Equal(t, "v2", sessionInfo.Version)
	assert.Equal(t, legacyInfo.MatchedKeyFingerprint, sessionInfo.Fingerprint)

	// Once CRYPTO_SECRET is set it is the write key; the former SESSION_SECRET
	// remains readable only when explicitly retained as a previous key.
	const newKey = "synthetic-new-crypto-secret"
	t.Setenv("CRYPTO_SECRET", newKey)
	t.Setenv("CRYPTO_SECRET_PREVIOUS", "")
	_, err = OpenSecret(legacySecretBoxEnvelope, purpose)
	require.ErrorIs(t, err, ErrSecretBoxInvalid)
	t.Setenv("CRYPTO_SECRET_PREVIOUS", oldKey)
	status, err := SecretBoxKeyFingerprints()
	require.NoError(t, err)
	assert.NotEmpty(t, status.Current)
	assert.Contains(t, status.Previous, legacyInfo.MatchedKeyFingerprint)
	sealed, err := SealSecret([]byte("synthetic-new-value"), purpose)
	require.NoError(t, err)
	info, err := InspectSecretEnvelope(sealed, purpose)
	require.NoError(t, err)
	assert.Equal(t, status.Current, info.Fingerprint)
	assert.False(t, info.UsesPrevious, "new envelopes are always sealed under CRYPTO_SECRET")

	rewrapped, changed, err := RewrapSecret(legacySecretBoxEnvelope, purpose)
	require.NoError(t, err)
	assert.True(t, changed, "legacy v1 rows are rewrapped after the former SESSION_SECRET is explicitly configured as previous")
	info, err = InspectSecretEnvelope(rewrapped, purpose)
	require.NoError(t, err)
	assert.Equal(t, status.Current, info.Fingerprint)
	assert.Equal(t, "v2", info.Version)
}

func TestSecretBoxRotationRejectsUnknownV2FingerprintWithoutTrialFallback(t *testing.T) {
	const purpose = "proxies/password/21"
	oldKey := "synthetic-old-unknown-fingerprint-key"
	t.Setenv("CRYPTO_SECRET", oldKey)
	t.Setenv("SESSION_SECRET", "")
	t.Setenv("CRYPTO_SECRET_PREVIOUS", "")
	sealed, err := SealSecret([]byte("synthetic-proxy-password"), purpose)
	require.NoError(t, err)
	parts := strings.SplitN(sealed, ":", 3)
	require.Len(t, parts, 3)

	t.Setenv("CRYPTO_SECRET", "synthetic-current-unknown-fingerprint-key")
	t.Setenv("CRYPTO_SECRET_PREVIOUS", oldKey)
	unknown := "AAAAAAAAAAAAAAAAAAAAAA"
	assert.NotEqual(t, parts[1], unknown)
	assert.True(t, validSecretBoxFingerprint(unknown))
	_, err = OpenSecret("v2:"+unknown+":"+parts[2], purpose)
	assert.ErrorIs(t, err, ErrSecretBoxInvalid)
	_, err = InspectSecretEnvelope("v2:"+unknown+":"+parts[2], purpose)
	assert.ErrorIs(t, err, ErrSecretBoxInvalid)

	for _, malformed := range []string{
		"v2::" + parts[2],
		"v2:" + parts[1] + ":!",
		"v2:" + parts[1] + ":" + base64.StdEncoding.EncodeToString([]byte("short")),
	} {
		_, err = OpenSecret(malformed, purpose)
		assert.ErrorIs(t, err, ErrSecretBoxInvalid)
	}
}

func TestSecretBoxRotationRejectsMalformedPreviousKeyConfiguration(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-current-key")
	t.Setenv("SESSION_SECRET", "")
	for _, previous := range []string{",", "synthetic-old-key,", "synthetic-current-key,synthetic-old-key", "synthetic-current-key"} {
		t.Run(previous, func(t *testing.T) {
			t.Setenv("CRYPTO_SECRET_PREVIOUS", previous)
			_, err := SealSecret([]byte("synthetic"), "accounts/credentials/1")
			assert.ErrorIs(t, err, ErrSecretBoxInvalid)
			assert.NotContains(t, err.Error(), "synthetic-current-key")
		})
	}
	tooMany := strings.Join([]string{
		"synthetic-old-01", "synthetic-old-02", "synthetic-old-03", "synthetic-old-04",
		"synthetic-old-05", "synthetic-old-06", "synthetic-old-07", "synthetic-old-08",
		"synthetic-old-09", "synthetic-old-10", "synthetic-old-11", "synthetic-old-12",
		"synthetic-old-13", "synthetic-old-14", "synthetic-old-15", "synthetic-old-16",
		"synthetic-old-17",
	}, ",")
	t.Setenv("CRYPTO_SECRET_PREVIOUS", tooMany)
	_, err := SealSecret([]byte("synthetic"), "accounts/credentials/1")
	assert.ErrorIs(t, err, ErrSecretBoxInvalid)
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
