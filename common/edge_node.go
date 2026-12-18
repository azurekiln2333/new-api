package common

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"
)

// Edge-node (R74) protocol constants. A worker holds no database or Redis
// connection: it authenticates once per connection with a SESSION_SECRET HMAC
// handshake and then calls the main server over HTTPS with a short-lived node
// token bound to one entry of the instance list.
const (
	EdgeNodeTokenHeader              = "X-Edge-Node-Token"
	EdgeNodeHandshakeHeaderChallenge = "X-Edge-Node-Challenge"
	EdgeNodeHandshakeHeaderProof     = "X-Edge-Node-Proof"
	EdgeNodeHandshakeHeaderIssuedAt  = "X-Edge-Node-Issued-At"

	// EdgeNodeTokenTTL is the lifetime of one issued node token. The worker
	// renews automatically before expiry; an expired or revoked token simply
	// repeats the handshake.
	EdgeNodeTokenTTL = 15 * time.Minute
	// EdgeNodeHandshakeWindow bounds how old a handshake proof may be. The
	// challenge is single use on the server; this window bounds replay of a
	// captured proof before the nonce is forgotten.
	EdgeNodeHandshakeWindow = 2 * time.Minute
)

var (
	ErrEdgeNodeSecretUnconfigured = errors.New("SESSION_SECRET is not configured for edge node authentication")
	ErrEdgeNodeTokenInvalid       = errors.New("edge node token is invalid")
	ErrEdgeNodeTokenExpired       = errors.New("edge node token has expired")
)

// edgeNodeDerivedKey derives a purpose-bound key from SESSION_SECRET. The raw
// secret never crosses the network and is never stored in a token.
func edgeNodeDerivedKey(secret, purpose string) []byte {
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "new-api/edge-node/v1/"+purpose, 32)
	if err != nil {
		return nil
	}
	return key
}

// EdgeNodeHandshakeMAC answers a server challenge with an HMAC keyed by a
// SESSION_SECRET-derived node key. The raw secret never leaves the worker.
func EdgeNodeHandshakeMAC(secret, nodeName string, challenge []byte, issuedAt int64) []byte {
	if secret == "" {
		return nil
	}
	key := edgeNodeDerivedKey(secret, "handshake")
	if key == nil {
		return nil
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("new-api/edge-node/handshake/v1"))
	mac.Write([]byte{0})
	mac.Write([]byte(nodeName))
	mac.Write([]byte{0})
	mac.Write([]byte(hex.EncodeToString(challenge)))
	mac.Write([]byte{0})
	mac.Write([]byte(time.Unix(issuedAt, 0).UTC().Format(time.RFC3339)))
	return mac.Sum(nil)
}

// EdgeNodeTokenClaims is the signed payload of a short-lived node token. It is
// bound to exactly one instance name; the server checks that the instance is
// still listed and not disabled on every call, so disabling revokes at once.
type EdgeNodeTokenClaims struct {
	NodeName  string `json:"n"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
	Nonce     string `json:"j"`
}

// IssueEdgeNodeToken mints a signed node token valid for ttl.
func IssueEdgeNodeToken(secret, nodeName string, now time.Time, ttl time.Duration) (string, EdgeNodeTokenClaims, error) {
	if secret == "" || nodeName == "" {
		return "", EdgeNodeTokenClaims{}, ErrEdgeNodeSecretUnconfigured
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", EdgeNodeTokenClaims{}, err
	}
	claims := EdgeNodeTokenClaims{
		NodeName:  nodeName,
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(ttl).Unix(),
		Nonce:     hex.EncodeToString(nonce),
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", EdgeNodeTokenClaims{}, err
	}
	key := edgeNodeDerivedKey(secret, "token")
	if key == nil {
		return "", EdgeNodeTokenClaims{}, ErrEdgeNodeSecretUnconfigured
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(payload)
	signature := mac.Sum(nil)
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return encoded + "." + base64.RawURLEncoding.EncodeToString(signature), claims, nil
}

// VerifyEdgeNodeToken checks the signature and expiry. The caller must still
// check the instance list (listed, not disabled) for the returned node name.
func VerifyEdgeNodeToken(secret, token string, now time.Time) (EdgeNodeTokenClaims, error) {
	if secret == "" {
		return EdgeNodeTokenClaims{}, ErrEdgeNodeSecretUnconfigured
	}
	encoded, signature, ok := strings.Cut(token, ".")
	if !ok || encoded == "" || signature == "" {
		return EdgeNodeTokenClaims{}, ErrEdgeNodeTokenInvalid
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return EdgeNodeTokenClaims{}, ErrEdgeNodeTokenInvalid
	}
	got, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return EdgeNodeTokenClaims{}, ErrEdgeNodeTokenInvalid
	}
	key := edgeNodeDerivedKey(secret, "token")
	mac := hmac.New(sha256.New, key)
	mac.Write(payload)
	if !hmac.Equal(got, mac.Sum(nil)) {
		return EdgeNodeTokenClaims{}, ErrEdgeNodeTokenInvalid
	}
	var claims EdgeNodeTokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil || claims.NodeName == "" || claims.ExpiresAt == 0 {
		return EdgeNodeTokenClaims{}, ErrEdgeNodeTokenInvalid
	}
	if now.Unix() >= claims.ExpiresAt {
		return EdgeNodeTokenClaims{}, ErrEdgeNodeTokenExpired
	}
	return claims, nil
}

// edgeNodeSnapshotSecret returns the configured SESSION_SECRET. Snapshot
// payloads are additionally encrypted with a key derived from it, so the
// upstream channel keys are never readable in transit even inside TLS.
func edgeNodeSnapshotSecret() (string, error) {
	secret := os.Getenv("SESSION_SECRET")
	if secret == "" {
		return "", ErrEdgeNodeSecretUnconfigured
	}
	return secret, nil
}

// EdgeNodeChannelKeyPurpose binds one sealed upstream key to one channel key
// position, so a sealed value cannot be replayed onto another channel or slot.
func EdgeNodeChannelKeyPurpose(channelID, position int) string {
	return "channel-key/" + itoa(channelID) + "/" + itoa(position)
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var digits [20]byte
	index := len(digits)
	for value > 0 {
		index--
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		index--
		digits[index] = '-'
	}
	return string(digits[index:])
}

func edgeNodeSnapshotAEAD(secret, purpose string) (cipher.AEAD, error) {
	if secret == "" {
		return nil, ErrEdgeNodeSecretUnconfigured
	}
	if purpose == "" {
		return nil, ErrSecretBoxInvalid
	}
	key := edgeNodeDerivedKey(secret, "snapshot/"+purpose)
	if key == nil {
		return nil, ErrSecretBoxInvalid
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrSecretBoxInvalid
	}
	return cipher.NewGCM(block)
}

// SealEdgeNodeSnapshotSecret encrypts a snapshot value (for example a channel
// upstream key) with a key derived from SESSION_SECRET. The envelope never
// contains the raw key and is bound to its purpose.
func SealEdgeNodeSnapshotSecret(plaintext, purpose string) (string, error) {
	secret, err := edgeNodeSnapshotSecret()
	if err != nil {
		return "", err
	}
	return SealEdgeNodeSnapshotSecretWithSecret(secret, plaintext, purpose)
}

// SealEdgeNodeSnapshotSecretWithSecret is SealEdgeNodeSnapshotSecret with an
// explicit secret, so a worker (or a test) that holds SESSION_SECRET can seal
// without the variable being set in its environment.
func SealEdgeNodeSnapshotSecretWithSecret(secret, plaintext, purpose string) (string, error) {
	box, err := edgeNodeSnapshotAEAD(secret, purpose)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, box.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", ErrSecretBoxInvalid
	}
	sealed := box.Seal(nonce, nonce, []byte(plaintext), []byte(purpose))
	return "e1:" + base64.StdEncoding.EncodeToString(sealed), nil
}

// OpenEdgeNodeSnapshotSecret decrypts a value sealed by
// SealEdgeNodeSnapshotSecret. A rotated SESSION_SECRET makes old envelopes
// unreadable; the worker re-syncs a fresh snapshot after the handshake.
func OpenEdgeNodeSnapshotSecret(envelope, purpose string) (string, error) {
	secret, err := edgeNodeSnapshotSecret()
	if err != nil {
		return "", err
	}
	return OpenEdgeNodeSnapshotSecretWithSecret(secret, envelope, purpose)
}

// OpenEdgeNodeSnapshotSecretWithSecret is OpenEdgeNodeSnapshotSecret with an
// explicit secret.
func OpenEdgeNodeSnapshotSecretWithSecret(secret, envelope, purpose string) (string, error) {
	box, err := edgeNodeSnapshotAEAD(secret, purpose)
	if err != nil {
		return "", err
	}
	encoded, ok := strings.CutPrefix(envelope, "e1:")
	if !ok {
		return "", ErrSecretBoxInvalid
	}
	sealed, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(sealed) < box.NonceSize()+box.Overhead() {
		return "", ErrSecretBoxInvalid
	}
	opened, err := box.Open(nil, sealed[:box.NonceSize()], sealed[box.NonceSize():], []byte(purpose))
	if err != nil {
		return "", ErrSecretBoxInvalid
	}
	return string(opened), nil
}
