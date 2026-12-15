package accountpool

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"golang.org/x/net/http/httpguts"
)

var (
	errCredentialUnavailable = errors.New("account pool credential is unavailable")
	errUnsupportedEndpoint   = errors.New("account pool endpoint is not supported")
)

// revalidateCredential binds the wrapper to the host's exact attempt, not just
// another credential for the same account. Never include provider errors here:
// decryption and credential readers can return sensitive underlying values.
func revalidateCredential(c *gin.Context, info *relaycommon.RelayInfo, provider relaycommon.AccountPoolCredential, platform string) (context.Context, error) {
	if c == nil || c.Request == nil || info == nil || info.ChannelMeta == nil || provider == nil {
		return nil, errCredentialUnavailable
	}
	value := reflect.ValueOf(provider)
	if !value.Comparable() || value.Kind() == reflect.Pointer && value.IsNil() || provider != info.AccountPoolAttempt {
		return nil, errCredentialUnavailable
	}
	if provider.AccountID() <= 0 || provider.Platform() != platform {
		return nil, errCredentialUnavailable
	}
	ctx := c.Request.Context()
	if ctx.Err() != nil || provider.Revalidate(ctx) != nil {
		return nil, errCredentialUnavailable
	}
	return ctx, nil
}

// clearCredentialHeaders also handles noncanonical map keys. A failed signer
// must not leave a previous attempt, client cookie or foreign account selected.
func clearCredentialHeaders(header http.Header) {
	for name := range header {
		switch strings.ToLower(name) {
		case "authorization", "x-api-key", "x-goog-api-key", "cookie", "cookie2", "proxy-authorization",
			"chatgpt-account-id", "openai-organization", "openai-project",
			"anthropic-organization", "x-anthropic-organization-id", "x-organization-id":
			delete(header, name)
		}
	}
}

func validCredentialHeaderValue(value string) bool {
	return value != "" && httpguts.ValidHeaderFieldValue(value) && !strings.ContainsAny(value, " \t")
}
