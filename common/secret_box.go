package common

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"strings"
)

const (
	secretBoxFingerprintBytes = 16
	secretBoxPreviousMaxKeys  = 16
	secretBoxKeyMaxBytes      = 4096
)

var (
	ErrSecretBoxUnconfigured = errors.New("Set CRYPTO_SECRET or SESSION_SECRET before storing account credentials")
	ErrSecretBoxInvalid      = errors.New("Stored secret could not be opened")
)

type SecretBoxKeyStatus struct {
	Current  string   `json:"current_fingerprint"`
	Previous []string `json:"previous_fingerprints"`
}

type SecretEnvelopeInfo struct {
	Version               string `json:"version"`
	Fingerprint           string `json:"fingerprint,omitempty"`
	MatchedKeyFingerprint string `json:"matched_key_fingerprint"`
	UsesPrevious          bool   `json:"uses_previous"`
	NeedsRewrap           bool   `json:"needs_rewrap"`
}

type secretBoxKey struct {
	material    []byte
	fingerprint string
}

type secretBoxKeyRing struct {
	current  secretBoxKey
	previous []secretBoxKey
}

type secretBoxEnvelope struct {
	version     string
	fingerprint string
	sealed      []byte
}

// Secret-box values are authenticated with AES-GCM and purpose-bound keys.
// CRYPTO_SECRET is the write key; SESSION_SECRET remains the legacy fallback
// when CRYPTO_SECRET is unset. Previous keys are read-only and explicitly listed.
func secretBoxKeys() (secretBoxKeyRing, error) {
	cryptoSecret := os.Getenv("CRYPTO_SECRET")
	sessionSecret := os.Getenv("SESSION_SECRET")
	currentValue := cryptoSecret
	if currentValue == "" {
		currentValue = sessionSecret
	}
	if currentValue == "" {
		return secretBoxKeyRing{}, ErrSecretBoxUnconfigured
	}
	current, err := makeSecretBoxKey(currentValue)
	if err != nil {
		return secretBoxKeyRing{}, err
	}
	ring := secretBoxKeyRing{current: current, previous: make([]secretBoxKey, 0)}
	seen := map[string]struct{}{current.fingerprint: {}}
	addPrevious := func(material string) error {
		if material == "" {
			return ErrSecretBoxInvalid
		}
		key, err := makeSecretBoxKey(material)
		if err != nil {
			return err
		}
		if _, exists := seen[key.fingerprint]; exists {
			clear(key.material)
			return ErrSecretBoxInvalid
		}
		if len(ring.previous) >= secretBoxPreviousMaxKeys {
			clear(key.material)
			return ErrSecretBoxInvalid
		}
		seen[key.fingerprint] = struct{}{}
		ring.previous = append(ring.previous, key)
		return nil
	}
	previousValue := os.Getenv("CRYPTO_SECRET_PREVIOUS")
	if previousValue != "" {
		previousParts := strings.Split(previousValue, ",")
		if len(previousParts) > secretBoxPreviousMaxKeys {
			ring.clear()
			return secretBoxKeyRing{}, ErrSecretBoxInvalid
		}
		for _, material := range previousParts {
			if strings.TrimSpace(material) != material {
				ring.clear()
				return secretBoxKeyRing{}, ErrSecretBoxInvalid
			}
			if err := addPrevious(material); err != nil {
				ring.clear()
				return secretBoxKeyRing{}, err
			}
		}
	}
	return ring, nil
}

func (ring *secretBoxKeyRing) clear() {
	if ring == nil {
		return
	}
	clear(ring.current.material)
	for i := range ring.previous {
		clear(ring.previous[i].material)
	}
}

func makeSecretBoxKey(secret string) (secretBoxKey, error) {
	if len(secret) == 0 || len(secret) > secretBoxKeyMaxBytes {
		return secretBoxKey{}, ErrSecretBoxInvalid
	}
	material := []byte(secret)
	return secretBoxKey{material: material, fingerprint: secretBoxFingerprint(material)}, nil
}

func secretBoxFingerprint(secret []byte) string {
	fingerprint := sha256.Sum256(secret)
	return base64.RawURLEncoding.EncodeToString(fingerprint[:secretBoxFingerprintBytes])
}

func (key secretBoxKey) box(purpose, version, fingerprint string) (cipher.AEAD, error) {
	if len(key.material) == 0 || purpose == "" {
		return nil, ErrSecretBoxInvalid
	}
	info := "new-api/secret-box/" + version + "/" + purpose
	if version == "v2" {
		info += "/" + fingerprint
	}
	derived, err := hkdf.Key(sha256.New, key.material, nil, info, 32)
	if err != nil {
		return nil, ErrSecretBoxInvalid
	}
	defer clear(derived)
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, ErrSecretBoxInvalid
	}
	box, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrSecretBoxInvalid
	}
	return box, nil
}

func secretBoxV2AAD(purpose, fingerprint string) []byte {
	return []byte("new-api/secret-box/v2\x00" + fingerprint + "\x00" + purpose)
}

func sealSecretWithKey(plaintext []byte, purpose string, key secretBoxKey) (string, error) {
	if purpose == "" {
		return "", ErrSecretBoxInvalid
	}
	box, err := key.box(purpose, "v2", key.fingerprint)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, box.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", ErrSecretBoxInvalid
	}
	sealed := box.Seal(nonce, nonce, plaintext, secretBoxV2AAD(purpose, key.fingerprint))
	return "v2:" + key.fingerprint + ":" + base64.StdEncoding.EncodeToString(sealed), nil
}

func parseSecretEnvelope(envelope string) (secretBoxEnvelope, error) {
	if encoded, ok := strings.CutPrefix(envelope, "v1:"); ok {
		if encoded == "" {
			return secretBoxEnvelope{}, ErrSecretBoxInvalid
		}
		sealed, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil || base64.StdEncoding.EncodeToString(sealed) != encoded {
			return secretBoxEnvelope{}, ErrSecretBoxInvalid
		}
		return secretBoxEnvelope{version: "v1", sealed: sealed}, nil
	}
	if rest, ok := strings.CutPrefix(envelope, "v2:"); ok {
		fingerprint, encoded, found := strings.Cut(rest, ":")
		if !found || !validSecretBoxFingerprint(fingerprint) || encoded == "" {
			return secretBoxEnvelope{}, ErrSecretBoxInvalid
		}
		sealed, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil || base64.StdEncoding.EncodeToString(sealed) != encoded {
			return secretBoxEnvelope{}, ErrSecretBoxInvalid
		}
		return secretBoxEnvelope{version: "v2", fingerprint: fingerprint, sealed: sealed}, nil
	}
	return secretBoxEnvelope{}, ErrSecretBoxInvalid
}

func validSecretBoxFingerprint(fingerprint string) bool {
	if len(fingerprint) != base64.RawURLEncoding.EncodedLen(secretBoxFingerprintBytes) {
		return false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(fingerprint)
	return err == nil && len(decoded) == secretBoxFingerprintBytes && base64.RawURLEncoding.EncodeToString(decoded) == fingerprint
}

func secretBoxKeysForEnvelope(ring secretBoxKeyRing, envelope secretBoxEnvelope) ([]secretBoxKey, error) {
	if envelope.version == "v2" {
		if ring.current.fingerprint == envelope.fingerprint {
			return []secretBoxKey{ring.current}, nil
		}
		for _, key := range ring.previous {
			if key.fingerprint == envelope.fingerprint {
				return []secretBoxKey{key}, nil
			}
		}
		return nil, ErrSecretBoxInvalid
	}
	keys := make([]secretBoxKey, 0, 1+len(ring.previous))
	keys = append(keys, ring.current)
	keys = append(keys, ring.previous...)
	return keys, nil
}

func openSecretWithKey(envelope secretBoxEnvelope, purpose string, key secretBoxKey) ([]byte, error) {
	if purpose == "" {
		return nil, ErrSecretBoxInvalid
	}
	box, err := key.box(purpose, envelope.version, envelope.fingerprint)
	if err != nil || len(envelope.sealed) < box.NonceSize()+box.Overhead() {
		return nil, ErrSecretBoxInvalid
	}
	aad := []byte(purpose)
	if envelope.version == "v2" {
		aad = secretBoxV2AAD(purpose, envelope.fingerprint)
	}
	opened, err := box.Open(nil, envelope.sealed[:box.NonceSize()], envelope.sealed[box.NonceSize():], aad)
	if err != nil {
		return nil, ErrSecretBoxInvalid
	}
	return opened, nil
}

func openSecret(ring secretBoxKeyRing, envelope, purpose string) ([]byte, SecretEnvelopeInfo, error) {
	parsed, err := parseSecretEnvelope(envelope)
	if err != nil {
		return nil, SecretEnvelopeInfo{}, err
	}
	keys, err := secretBoxKeysForEnvelope(ring, parsed)
	if err != nil {
		return nil, SecretEnvelopeInfo{}, err
	}
	for _, key := range keys {
		opened, err := openSecretWithKey(parsed, purpose, key)
		if err != nil {
			continue
		}
		info := SecretEnvelopeInfo{Version: parsed.version, MatchedKeyFingerprint: key.fingerprint,
			UsesPrevious: key.fingerprint != ring.current.fingerprint,
			NeedsRewrap:  parsed.version != "v2" || key.fingerprint != ring.current.fingerprint}
		if parsed.version == "v2" {
			info.Fingerprint = parsed.fingerprint
		}
		return opened, info, nil
	}
	return nil, SecretEnvelopeInfo{}, ErrSecretBoxInvalid
}

// SecretBoxKeyFingerprints exposes only one-way identifiers for operational
// status. It never returns configured key material.
func SecretBoxKeyFingerprints() (SecretBoxKeyStatus, error) {
	ring, err := secretBoxKeys()
	if err != nil {
		return SecretBoxKeyStatus{}, err
	}
	defer ring.clear()
	status := SecretBoxKeyStatus{Current: ring.current.fingerprint, Previous: make([]string, 0, len(ring.previous))}
	for _, key := range ring.previous {
		status.Previous = append(status.Previous, key.fingerprint)
	}
	return status, nil
}

// InspectSecretEnvelope authenticates an envelope and reports only its format,
// key fingerprint and rewrap state. Plaintext is discarded before returning.
func InspectSecretEnvelope(envelope, purpose string) (SecretEnvelopeInfo, error) {
	ring, err := secretBoxKeys()
	if err != nil {
		return SecretEnvelopeInfo{}, err
	}
	defer ring.clear()
	opened, info, err := openSecret(ring, envelope, purpose)
	clear(opened)
	if err != nil {
		return SecretEnvelopeInfo{}, err
	}
	return info, nil
}

// RewrapSecret authenticates the saved value and seals it with the current key.
// The unchanged flag makes retries idempotent for already-current v2 rows.
func RewrapSecret(envelope, purpose string) (rewrapped string, changed bool, err error) {
	ring, err := secretBoxKeys()
	if err != nil {
		return "", false, err
	}
	defer ring.clear()
	opened, info, err := openSecret(ring, envelope, purpose)
	if err != nil {
		return "", false, err
	}
	defer clear(opened)
	if !info.NeedsRewrap {
		return envelope, false, nil
	}
	rewrapped, err = sealSecretWithKey(opened, purpose, ring.current)
	if err != nil {
		return "", false, err
	}
	return rewrapped, true, nil
}

func SealSecret(plaintext []byte, purpose string) (string, error) {
	ring, err := secretBoxKeys()
	if err != nil {
		return "", err
	}
	defer ring.clear()
	return sealSecretWithKey(plaintext, purpose, ring.current)
}

func OpenSecret(envelope, purpose string) ([]byte, error) {
	ring, err := secretBoxKeys()
	if err != nil {
		return nil, err
	}
	defer ring.clear()
	opened, _, err := openSecret(ring, envelope, purpose)
	return opened, err
}
