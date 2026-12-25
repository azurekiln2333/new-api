package service

import (
	"context"
	"net/url"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

var (
	nodeEgressAWSRegionPattern = regexp.MustCompile(`^[a-z0-9-]+$`)
	// Vertex regions always carry a numeric suffix (us-central1, europe-west4),
	// so an arbitrary label ending in -aiplatform.googleapis.com is not accepted.
	nodeEgressGCPRegionPattern = regexp.MustCompile(`^[a-z]+-[a-z]+[0-9]+$`)
)

// loadNodeEgressAWSRegions reads only the AWS channel keys at snapshot
// publication time and reduces them to the set of allowed region names. Keys
// never enter the runtime snapshot, the policy digest, or logs. Every key line
// is read so a multi-key channel keeps every configured region; channel writes
// bump SyncTopicChannels, which republishes the snapshot with the new regions.
func loadNodeEgressAWSRegions(ctx context.Context) (map[int]map[string]bool, error) {
	var rows []struct {
		Id  int
		Key string
	}
	if err := model.DB.WithContext(ctx).Model(&model.Channel{}).
		Select("id", "key").Where("type = ?", constant.ChannelTypeAws).Find(&rows).Error; err != nil {
		return nil, err
	}
	regions := make(map[int]map[string]bool, len(rows))
	for _, row := range rows {
		for line := range strings.SplitSeq(row.Key, "\n") {
			parts := strings.Split(strings.TrimSpace(line), "|")
			if len(parts) != 2 && len(parts) != 3 {
				continue
			}
			region := strings.TrimSpace(parts[len(parts)-1])
			if !nodeEgressAWSRegionPattern.MatchString(region) {
				continue
			}
			if regions[row.Id] == nil {
				regions[row.Id] = make(map[string]bool)
			}
			regions[row.Id][region] = true
		}
	}
	return regions, nil
}

// channelEgressDefaultHost reports a fixed host an adaptor constructs itself
// for a specific channel type and purpose. Each case mirrors the adapter's
// real condition for choosing that host, so a channel with a custom base URL
// cannot reach a provider fallback host.
func channelEgressDefaultHost(decision *nodeEgressDecision, purpose ChannelEgressPurpose, target *url.URL) bool {
	if decision == nil || decision.channel == nil || target.Port() != "" {
		return false
	}
	hostname := strings.ToLower(target.Hostname())
	defaultBase := constant.GetChannelBaseURL(decision.channel.Type)
	isDefaultBase := func(base string) bool {
		return base == "" || base == defaultBase
	}
	switch decision.channel.Type {
	case constant.ChannelTypeAws:
		// Mantle is a relay-only request built by mantleRequestURL
		// (relay/channel/aws/mantle.go:24-44, adaptor.go:88) with no custom
		// base URL. Its region must be one of the channel's own key regions.
		if purpose != ChannelEgressRelayRequest || hasChannelEgressBase(decision.settings, decision.channel) {
			return false
		}
		prefix, ok := strings.CutPrefix(hostname, "bedrock-mantle.")
		if !ok {
			return false
		}
		region, ok := strings.CutSuffix(prefix, ".api.aws")
		return ok && decision.awsRegions[region]
	case constant.ChannelTypeVertexAi:
		// BuildAPIBaseURL (relay/channel/vertex/url_builder.go:38-62) builds
		// these hosts for relay requests when info.ChannelBaseUrl is empty.
		// The credential purpose uses oauth2.googleapis.com instead.
		// A global or multi-region relay also uses this host even when a custom
		// base URL is saved; only a regional base URL switches the host.
		if purpose != ChannelEgressRelayRequest {
			return false
		}
		base := strings.TrimSpace(channelEgressBase(decision.settings, decision.channel))
		if base != "" && !isDefaultBase(base) {
			// A custom regional base keeps that exact region's host, never a
			// different region's constructed host.
			parsed, err := url.Parse(base)
			if err != nil {
				return false
			}
			region := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), "-aiplatform.googleapis.com")
			return strings.EqualFold(hostname, strings.ToLower(parsed.Hostname())) && nodeEgressGCPRegionPattern.MatchString(region)
		}
		switch hostname {
		case "aiplatform.googleapis.com",
			"aiplatform.us.rep.googleapis.com",
			"aiplatform.eu.rep.googleapis.com":
			return true
		}
		region, ok := strings.CutSuffix(hostname, "-aiplatform.googleapis.com")
		return ok && nodeEgressGCPRegionPattern.MatchString(region)
	case constant.ChannelTypeTencent:
		// DispatchAdaptor.Init (relay/channel/tencent/dispatch.go:24-28)
		// switches single-key channels to TokenHub on relay requests when the
		// base URL is empty or explicitly the default.
		if purpose != ChannelEgressRelayRequest {
			return false
		}
		base := strings.TrimSpace(channelEgressBase(decision.settings, decision.channel))
		return hostname == "tokenhub.tencentmaas.com" && isDefaultBase(base)
	case constant.ChannelTypeVolcEngine:
		// GetRequestURL (relay/channel/volcengine/adaptor.go:277) returns the
		// TTS websocket address when the base URL equals the channel default,
		// including when that default was explicitly saved.
		if purpose != ChannelEgressWebSocket || target.Scheme != "wss" {
			return false
		}
		base := strings.TrimSpace(channelEgressBase(decision.settings, decision.channel))
		return hostname == "openspeech.bytedance.com" && base == defaultBase && defaultBase != ""
	case constant.ChannelTypeXunfei:
		// getXunfeiAuthUrl (relay/channel/xunfei/relay-xunfei.go:287-291)
		// always uses the spark websocket host regardless of base URL.
		return purpose == ChannelEgressWebSocket && target.Scheme == "wss" && hostname == "spark-api.xf-yun.com"
	}
	return false
}

// channelEgressBase returns the channel's configured base URL, preferring the
// snapshot's settings over the legacy column.
func channelEgressBase(settings dto.ChannelSettings, channel *model.Channel) string {
	for _, base := range settings.BaseURLs {
		if strings.TrimSpace(base) != "" {
			return base
		}
	}
	if channel.BaseURL != nil {
		return *channel.BaseURL
	}
	return ""
}

func hasChannelEgressBase(settings dto.ChannelSettings, channel *model.Channel) bool {
	return strings.TrimSpace(channelEgressBase(settings, channel)) != ""
}

// channelEgressOfficialHosts is the fixed allowlist of a provider's own
// auxiliary endpoints, as host:port keys. It never includes a host the sending
// node chose.
func channelEgressOfficialHosts(channelType int, purpose ChannelEgressPurpose) []string {
	hosts := func(values ...string) []string {
		keys := make([]string, 0, len(values))
		for _, value := range values {
			keys = append(keys, value+":443")
		}
		return keys
	}
	switch purpose {
	case ChannelEgressCredential:
		switch channelType {
		case constant.ChannelTypeVertexAi:
			return hosts("oauth2.googleapis.com", "www.googleapis.com")
		case constant.ChannelTypeBaidu:
			return hosts("aip.baidubce.com")
		case constant.ChannelTypeCodex:
			return hosts("auth.openai.com")
		}
	case ChannelEgressUsage:
		if channelType == constant.ChannelTypeCodex {
			return hosts("chatgpt.com", "chat.openai.com")
		}
	case ChannelEgressUpdateCheck:
		if channelType == constant.ChannelTypeCodex {
			return hosts("api.github.com")
		}
	}
	return nil
}

// channelEgressAllowsAWSBedrock reports whether target is a Bedrock runtime
// host of an exact region from the channel's own snapshot publication. The
// region never comes from the request, so this is not a wildcard.
func channelEgressAllowsAWSBedrock(decision *nodeEgressDecision, target *url.URL) bool {
	if decision == nil || decision.channel == nil || decision.channel.Type != constant.ChannelTypeAws || len(decision.awsRegions) == 0 || target.Port() != "" {
		return false
	}
	for region := range decision.awsRegions {
		domain := "amazonaws.com"
		if strings.HasPrefix(region, "cn-") {
			domain = "amazonaws.com.cn"
		}
		if strings.EqualFold(target.Hostname(), "bedrock-runtime."+region+"."+domain) {
			return true
		}
	}
	return false
}
