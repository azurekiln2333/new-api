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

var (
	ErrSecretBoxUnconfigured = errors.New("Set CRYPTO_SECRET or SESSION_SECRET before storing account credentials")
	ErrSecretBoxInvalid      = errors.New("Stored secret could not be opened")
)

// secretBox requires an explicitly configured, restart-stable secret. The
// process-random defaults used by legacy signing must never encrypt durable data.
// A purpose includes the owning table, field and row ID, for example
// "accounts/credentials/17". It binds both the derived key and authenticated data.
func secretBox(purpose string) (cipher.AEAD, error) {
	secret := os.Getenv("CRYPTO_SECRET")
	if secret == "" {
		secret = os.Getenv("SESSION_SECRET")
	}
	if secret == "" {
		return nil, ErrSecretBoxUnconfigured
	}
	if purpose == "" {
		return nil, ErrSecretBoxInvalid
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "new-api/secret-box/v1/"+purpose, 32)
	if err != nil {
		return nil, ErrSecretBoxInvalid
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrSecretBoxInvalid
	}
	return cipher.NewGCM(block)
}

func SealSecret(plaintext []byte, purpose string) (string, error) {
	box, err := secretBox(purpose)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, box.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", ErrSecretBoxInvalid
	}
	sealed := box.Seal(nonce, nonce, plaintext, []byte(purpose))
	return "v1:" + base64.StdEncoding.EncodeToString(sealed), nil
}

func OpenSecret(envelope, purpose string) ([]byte, error) {
	box, err := secretBox(purpose)
	if err != nil {
		return nil, err
	}
	encoded, ok := strings.CutPrefix(envelope, "v1:")
	if !ok {
		return nil, ErrSecretBoxInvalid
	}
	sealed, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(sealed) < box.NonceSize()+box.Overhead() {
		return nil, ErrSecretBoxInvalid
	}
	opened, err := box.Open(nil, sealed[:box.NonceSize()], sealed[box.NonceSize():], []byte(purpose))
	if err != nil {
		return nil, ErrSecretBoxInvalid
	}
	return opened, nil
}
