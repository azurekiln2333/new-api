package relay

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

// channelEndpointRelayFormat maps a declared upstream endpoint name to the
// relay format used for conversions. The empty string means no endpoint.
func channelEndpointRelayFormat(endpoint string) types.RelayFormat {
	switch endpoint {
	case dto.ChannelEndpointChat:
		return types.RelayFormatOpenAI
	case dto.ChannelEndpointResponses:
		return types.RelayFormatOpenAIResponses
	case dto.ChannelEndpointMessages:
		return types.RelayFormatClaude
	case dto.ChannelEndpointGemini:
		return types.RelayFormatGemini
	default:
		return ""
	}
}

// upstreamEndpointPriority is the fixed conversion preference for each client
// format, native format first.
func upstreamEndpointPriority(format types.RelayFormat) []string {
	switch format {
	case types.RelayFormatOpenAI:
		return []string{dto.ChannelEndpointChat, dto.ChannelEndpointResponses, dto.ChannelEndpointMessages, dto.ChannelEndpointGemini}
	case types.RelayFormatOpenAIResponses:
		return []string{dto.ChannelEndpointResponses, dto.ChannelEndpointMessages, dto.ChannelEndpointChat, dto.ChannelEndpointGemini}
	case types.RelayFormatClaude:
		return []string{dto.ChannelEndpointMessages, dto.ChannelEndpointResponses, dto.ChannelEndpointChat, dto.ChannelEndpointGemini}
	case types.RelayFormatGemini:
		return []string{dto.ChannelEndpointGemini, dto.ChannelEndpointChat, dto.ChannelEndpointResponses, dto.ChannelEndpointMessages}
	default:
		return nil
	}
}

// endpointUnsupportedError reports that no declared endpoint can serve the
// request, naming the endpoints the channel can use.
func endpointUnsupportedError(c *gin.Context, endpoints []string) *types.NewAPIError {
	if len(endpoints) == 0 {
		return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayChannelEndpointUnsupported)), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	message := i18n.T(c, i18n.MsgRelayChannelEndpointUnsupportedWithEndpoints, map[string]any{"Endpoints": strings.Join(endpoints, ", ")})
	return types.NewErrorWithStatusCode(errors.New(message), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

// resolveTextUpstreamEndpoint freezes the actual upstream text wire format for
// this attempt. The returned format can differ when the legacy global
// Chat-to-Responses policy selects an intermediate conversion.
func resolveTextUpstreamEndpoint(c *gin.Context, info *relaycommon.RelayInfo) (types.RelayFormat, *types.NewAPIError) {
	info.UpstreamTextEndpoint = ""
	info.TextEndpointResolved = false
	info.TextRequestPassThrough = false
	settings := &info.ChannelSetting
	if err := common.ValidateChannelSupportedEndpoints(info.ChannelType, settings); err != nil {
		return "", types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayChannelEndpointInvalid)), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	protocol, err := dto.NormalizeChannelUpstreamProtocol(info.ChannelKeyProtocol)
	if err != nil {
		return "", types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayChannelEndpointInvalid)), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	// An explicitly selected Key is a standalone target; inherit resumes the
	// channel model table. A model rule replaces the channel fallback set.
	allowed := settings.SupportedEndpoints
	keyPinned := false
	modelPinned := false
	if protocol != dto.ChannelUpstreamProtocolInherit {
		if (info.ChannelType != constant.ChannelTypeOpenAI && info.ChannelType != constant.ChannelTypeAnthropic) ||
			(protocol == dto.ChannelEndpointGemini && info.ChannelType != constant.ChannelTypeOpenAI) {
			return "", endpointUnsupportedError(c, allowed)
		}
		allowed = []string{protocol}
		keyPinned = true
	} else if modelEndpoint := settings.ModelEndpoint(info.OriginModelName); modelEndpoint != "" {
		allowed = []string{modelEndpoint}
		modelPinned = true
	}

	if info.RelayFormat == types.RelayFormatOpenAIResponsesCompaction {
		if len(allowed) > 0 && !slices.Contains(allowed, dto.ChannelEndpointResponses) {
			return "", endpointUnsupportedError(c, allowed)
		}
		if len(allowed) > 0 || keyPinned || modelPinned {
			if err := freezeTextUpstreamEndpoint(c, info, types.RelayFormatOpenAIResponsesCompaction, true); err != nil {
				return "", err
			}
		}
		return types.RelayFormatOpenAIResponsesCompaction, nil
	}
	if info.RelayFormat == types.RelayFormatOpenAI && info.RelayMode != relayconstant.RelayModeChatCompletions &&
		(len(allowed) > 0 || keyPinned || modelPinned) {
		return "", endpointUnsupportedError(c, allowed)
	}

	// An undeclared legacy channel keeps the historical routing: no explicit
	// endpoint, native format first, and the global Chat-to-Responses policy
	// may select Responses for Claude or chat clients.
	if len(settings.SupportedEndpoints) == 0 && !keyPinned && !modelPinned {
		if info.RelayFormat != types.RelayFormatGemini && info.RelayFormat != types.RelayFormatOpenAIResponses {
			chat := info.RelayFormat == types.RelayFormatOpenAI && info.RelayMode == relayconstant.RelayModeChatCompletions
			canUpgrade := info.RelayFormat == types.RelayFormatClaude || chat
			if canUpgrade && !passthroughTextRequest(info, info.RelayFormat) &&
				service.ShouldChatCompletionsUseResponsesGlobal(info.ChannelId, info.ChannelType, info.OriginModelName) {
				info.TextEndpointResolved = true
				return types.RelayFormatOpenAIResponses, nil
			}
		}
		return info.RelayFormat, freezeTextUpstreamEndpoint(c, info, info.RelayFormat, false)
	}

	selected := ""
	if len(allowed) == 0 {
		// A Key pinned to a protocol on a channel that declares no endpoints
		// still targets that protocol exclusively.
		switch protocol {
		case dto.ChannelEndpointChat:
			selected = dto.ChannelEndpointChat
		case dto.ChannelEndpointResponses:
			selected = dto.ChannelEndpointResponses
		case dto.ChannelEndpointMessages:
			selected = dto.ChannelEndpointMessages
		case dto.ChannelEndpointGemini:
			selected = dto.ChannelEndpointGemini
		}
	}
	if selected == "" {
		for _, endpoint := range upstreamEndpointPriority(info.RelayFormat) {
			if slices.Contains(allowed, endpoint) {
				selected = endpoint
				break
			}
		}
	}
	if selected == "" {
		return "", endpointUnsupportedError(c, allowed)
	}
	target := channelEndpointRelayFormat(selected)
	return target, freezeTextUpstreamEndpoint(c, info, target, keyPinned || selectedTargetNeedsEndpoint(target, info.RelayFormat))
}

// selectedTargetNeedsEndpoint reports whether the adaptor must be told the
// resolved target explicitly. Native chat conversions keep the historical
// empty endpoint; non-chat targets and Responses-to-chat always record it.
func selectedTargetNeedsEndpoint(target, clientFormat types.RelayFormat) bool {
	switch target {
	case types.RelayFormatClaude, types.RelayFormatGemini:
		return true
	case types.RelayFormatOpenAI:
		return clientFormat == types.RelayFormatOpenAIResponses
	default:
		return target != clientFormat
	}
}

func freezeTextUpstreamEndpoint(c *gin.Context, info *relaycommon.RelayInfo, target types.RelayFormat, explicit bool) *types.NewAPIError {
	if info.ChannelSetting.PassThroughBodyEnabled && target != info.RelayFormat {
		return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayChannelEndpointPassthroughConflict)), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	info.TextEndpointResolved = true
	info.TextRequestPassThrough = target == info.RelayFormat && (info.ChannelSetting.PassThroughBodyEnabled || model_setting.GetGlobalSettings().PassThroughRequestEnabled)
	if explicit {
		info.UpstreamTextEndpoint = target
	}
	return nil
}

// Raw client bodies can only be replayed on the same resolved wire protocol.
func passthroughTextRequest(info *relaycommon.RelayInfo, target types.RelayFormat) bool {
	if info != nil && info.TextEndpointResolved {
		return info.TextRequestPassThrough && target == info.RelayFormat
	}
	return info != nil && target == info.RelayFormat && (info.ChannelSetting.PassThroughBodyEnabled || model_setting.GetGlobalSettings().PassThroughRequestEnabled)
}
