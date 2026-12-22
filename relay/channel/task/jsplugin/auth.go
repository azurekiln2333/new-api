package jsplugin

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	vertexcore "github.com/QuantumNous/new-api/relay/channel/vertex"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

type cachedAuth struct {
	header, projectID string
	expiresAt         time.Time
}

var pluginAuthCache sync.Map
var acquireAccessToken = vertexcore.AcquireAccessToken

// acquireChannelAccessToken exchanges a plugin channel's service-account JWT
// through the channel's egress policy and channel proxy.
var acquireChannelAccessToken = func(credentials vertexcore.Credentials, channelID int, settings dto.ChannelSettings) (string, error) {
	return vertexcore.AcquireChannelAccessToken(credentials, channelID, settings)
}

func resolveAuth(meta pluginruntime.AuthMeta, apiKey, proxy string) (map[string]any, error) {
	return resolveAuthForChannel(meta, apiKey, dto.ChannelSettings{Proxy: proxy}, 0)
}

// resolveAuthForChannel resolves the upstream auth of one channel. Settings is
// the channel's complete setting, so a bound oauth2_jwt channel keeps its egress
// node mode, refs and proxy instead of a partially rebuilt policy.
func resolveAuthForChannel(meta pluginruntime.AuthMeta, apiKey string, settings dto.ChannelSettings, channelID int) (map[string]any, error) {
	typeName := strings.TrimSpace(meta.Type)
	if typeName == "" || typeName == "none" || typeName == "api_key" {
		return map[string]any{"authHeader": apiKey}, nil
	}
	proxy := settings.Proxy
	bound := settings.EgressNodeMode != "" && settings.EgressNodeMode != dto.EgressNodeModeDirect
	cacheKey := apiKey + "\x00" + proxy + "\x00" + string(settings.EgressNodeMode) + "\x00" + strings.Join(settings.EgressNodeRefs, ",") + "\x00" + strconv.Itoa(channelID)
	if value, ok := pluginAuthCache.Load(cacheKey); ok {
		entry := value.(cachedAuth)
		if time.Now().Before(entry.expiresAt) {
			return map[string]any{"authHeader": entry.header, "projectId": entry.projectID}, nil
		}
	}
	var credentials vertexcore.Credentials
	if err := common.Unmarshal([]byte(apiKey), &credentials); err != nil {
		return nil, fmt.Errorf("decode oauth2_jwt credentials: %w", err)
	}
	var token string
	var err error
	if bound {
		token, err = acquireChannelAccessToken(credentials, channelID, settings)
	} else {
		token, err = acquireAccessToken(credentials, proxy)
	}
	if err != nil {
		return nil, err
	}
	entry := cachedAuth{header: "Bearer " + token, projectID: credentials.ProjectID, expiresAt: time.Now().Add(25 * time.Minute)}
	pluginAuthCache.Store(cacheKey, entry)
	return map[string]any{"authHeader": entry.header, "projectId": entry.projectID}, nil
}
