package vertex

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/url"
	"strings"
	"sync"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/sync/singleflight"

	"fmt"
	"time"
)

type Credentials struct {
	ProjectID    string `json:"project_id"`
	PrivateKeyID string `json:"private_key_id"`
	PrivateKey   string `json:"private_key"`
	ClientEmail  string `json:"client_email"`
	ClientID     string `json:"client_id"`
}

// accessTokenRefreshMargin is how long before Google's expiry a cached token
// is replaced, so a request never starts with a token about to expire.
const accessTokenRefreshMargin = 5 * time.Minute

type cachedAccessToken struct {
	token     string
	identity  string
	expiresAt time.Time
}

var (
	// accessTokens holds one entry per channel key slot (channel id, plus the
	// key index on multi-key channels).
	accessTokens       sync.Map
	accessTokenFlights singleflight.Group
	// fetchAccessToken is replaced in tests.
	fetchAccessToken = requestAccessToken
)

// channelEgressFetchAccessToken is the channel-bound token exchange, replaced
// in tests alongside fetchAccessToken.
var channelEgressFetchAccessToken = requestAccessTokenForChannel

func getAccessToken(a *Adaptor, info *relaycommon.RelayInfo) (string, error) {
	cacheKey := fmt.Sprintf("%d", info.ChannelId)
	if info.ChannelIsMultiKey {
		cacheKey = fmt.Sprintf("%d-%d", info.ChannelId, info.ChannelMultiKeyIndex)
	}
	creds := a.AccountCredentials
	// A replaced service-account key must not reuse the old key's token.
	identity := creds.ClientEmail + "\x00" + creds.PrivateKeyID
	if token, ok := loadAccessToken(cacheKey, identity); ok {
		return token, nil
	}
	value, err, _ := accessTokenFlights.Do(cacheKey+"\x00"+identity, func() (any, error) {
		// A flight that finished just before this one may have stored a token.
		if token, ok := loadAccessToken(cacheKey, identity); ok {
			return token, nil
		}
		token, lifetime, err := channelEgressFetchAccessToken(creds, info.ChannelId, info.ChannelSetting)
		if err != nil {
			return "", err
		}
		if lifetime > accessTokenRefreshMargin {
			accessTokens.Store(cacheKey, cachedAccessToken{
				token:     token,
				identity:  identity,
				expiresAt: time.Now().Add(lifetime - accessTokenRefreshMargin),
			})
		}
		return token, nil
	})
	if err != nil {
		return "", err
	}
	return value.(string), nil
}

func loadAccessToken(cacheKey, identity string) (string, bool) {
	value, ok := accessTokens.Load(cacheKey)
	if !ok {
		return "", false
	}
	entry := value.(cachedAccessToken)
	if entry.identity != identity || !time.Now().Before(entry.expiresAt) {
		return "", false
	}
	return entry.token, true
}

func createSignedJWT(email, privateKeyPEM string) (string, error) {

	privateKeyPEM = strings.ReplaceAll(privateKeyPEM, "-----BEGIN PRIVATE KEY-----", "")
	privateKeyPEM = strings.ReplaceAll(privateKeyPEM, "-----END PRIVATE KEY-----", "")
	privateKeyPEM = strings.ReplaceAll(privateKeyPEM, "\r", "")
	privateKeyPEM = strings.ReplaceAll(privateKeyPEM, "\n", "")
	privateKeyPEM = strings.ReplaceAll(privateKeyPEM, "\\n", "")

	block, _ := pem.Decode([]byte("-----BEGIN PRIVATE KEY-----\n" + privateKeyPEM + "\n-----END PRIVATE KEY-----"))
	if block == nil {
		return "", fmt.Errorf("failed to parse PEM block containing the private key")
	}

	privateKey, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return "", err
	}

	rsaPrivateKey, ok := privateKey.(*rsa.PrivateKey)
	if !ok {
		return "", fmt.Errorf("not an RSA private key")
	}

	now := time.Now()
	claims := jwt.MapClaims{
		"iss":   email,
		"scope": "https://www.googleapis.com/auth/cloud-platform",
		"aud":   "https://www.googleapis.com/oauth2/v4/token",
		"exp":   now.Add(time.Minute * 35).Unix(),
		"iat":   now.Unix(),
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	signedToken, err := token.SignedString(rsaPrivateKey)
	if err != nil {
		return "", err
	}

	return signedToken, nil
}

func AcquireAccessToken(creds Credentials, proxy string) (string, error) {
	token, _, err := requestAccessToken(creds, proxy)
	return token, err
}

// AcquireChannelAccessToken exchanges the service-account JWT through the
// channel's egress policy and channel proxy, for channels whose egress is
// bound to a node. A direct channel uses the ordinary proxy client.
func AcquireChannelAccessToken(creds Credentials, channelID int, settings dto.ChannelSettings) (string, error) {
	token, _, err := requestAccessTokenForChannel(creds, channelID, settings)
	return token, err
}

// requestAccessToken signs a JWT for the service account and exchanges it for
// an access token. It returns the token and how long Google says it lasts.
func requestAccessToken(creds Credentials, proxy string) (string, time.Duration, error) {
	return requestAccessTokenWithClient(creds, func() (*http.Client, error) {
		return service.GetHttpClientWithProxy(proxy)
	})
}

// requestAccessTokenForChannel signs a JWT and exchanges it through the
// channel's egress policy and channel proxy, so a bound channel obtains its
// Google access token from its bound node. A direct channel keeps the legacy
// exchange hook, so its proxy behavior is unchanged.
func requestAccessTokenForChannel(creds Credentials, channelID int, settings dto.ChannelSettings) (string, time.Duration, error) {
	if settings.EgressNodeMode == "" || settings.EgressNodeMode == dto.EgressNodeModeDirect {
		return fetchAccessToken(creds, settings.Proxy)
	}
	return requestAccessTokenWithClient(creds, func() (*http.Client, error) {
		return service.ChannelEgressClient(context.Background(), service.ChannelEgressRequest{
			ChannelID: channelID, Settings: settings, Purpose: service.ChannelEgressCredential,
		})
	})
}

func requestAccessTokenWithClient(creds Credentials, clientFor func() (*http.Client, error)) (string, time.Duration, error) {
	signedJWT, err := createSignedJWT(creds.ClientEmail, creds.PrivateKey)
	if err != nil {
		return "", 0, fmt.Errorf("failed to create signed JWT: %w", err)
	}
	token, lifetime, err := exchangeJwtForAccessTokenWithClient(signedJWT, clientFor)
	if err != nil {
		return "", 0, fmt.Errorf("failed to exchange JWT for access token: %w", err)
	}
	return token, lifetime, nil
}

// exchangeJwtForAccessToken trades a signed service-account JWT for an access
// token at Google's OAuth endpoint. It goes through the channel proxy only and
// always verifies the certificate; the channel's TLS setting does not apply.
// Without an expires_in field the token is assumed to last one hour, Google's
// documented lifetime.
func exchangeJwtForAccessToken(signedJWT string, proxy string) (string, time.Duration, error) {
	return exchangeJwtForAccessTokenWithClient(signedJWT, func() (*http.Client, error) {
		return service.GetHttpClientWithProxy(proxy)
	})
}

func exchangeJwtForAccessTokenWithClient(signedJWT string, clientFor func() (*http.Client, error)) (string, time.Duration, error) {
	authURL := "https://www.googleapis.com/oauth2/v4/token"
	data := url.Values{}
	data.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
	data.Set("assertion", signedJWT)

	client, err := clientFor()
	if err != nil {
		return "", 0, fmt.Errorf("new proxy http client failed: %w", err)
	}

	resp, err := client.PostForm(authURL, data)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()

	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", 0, err
	}

	accessToken, ok := result["access_token"].(string)
	if !ok {
		return "", 0, fmt.Errorf("failed to get access token: %v", result)
	}
	lifetime := time.Hour
	if seconds, ok := result["expires_in"].(float64); ok && seconds > 0 {
		lifetime = time.Duration(seconds) * time.Second
	}
	return accessToken, lifetime, nil
}
