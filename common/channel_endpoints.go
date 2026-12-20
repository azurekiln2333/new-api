package common

import (
	"fmt"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// ValidateChannelSupportedEndpoints is shared by save-time validation and
// runtime routing, including configurations saved before validation existed.
func ValidateChannelSupportedEndpoints(channelType int, settings *dto.ChannelSettings) error {
	if err := settings.ValidateSupportedEndpoints(); err != nil {
		return err
	}
	if err := ValidateChannelModelEndpoints(channelType, settings); err != nil {
		return err
	}
	if settings == nil || len(settings.SupportedEndpoints) == 0 {
		return nil
	}
	// These channels use the ordinary OpenAI adaptor's Chat/Responses paths.
	// Fixed custom URLs and native multi-protocol gateways have different contracts.
	switch channelType {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeAzure,
		constant.ChannelTypeOpenAIMax, constant.ChannelTypeOpenRouter,
		constant.ChannelTypeXinference:
	default:
		return fmt.Errorf("supported_endpoints is not supported for this channel type")
	}
	// A Messages upstream is an Anthropic-shaped endpoint behind an OpenAI
	// channel. Only the plain OpenAI channel is verified for it.
	for _, endpoint := range settings.SupportedEndpoints {
		if endpoint == dto.ChannelEndpointMessages && channelType != constant.ChannelTypeOpenAI {
			return fmt.Errorf("supported_endpoints messages is only supported for the OpenAI channel type")
		}
	}
	return nil
}

// ValidateChannelModelEndpoints validates model-level upstream endpoint pins.
// A pin narrows the protocols the channel serves, so it follows the same
// channel-type rules as supported_endpoints. Non-empty pins are accepted only
// for channel types whose adaptor can reach the pinned protocol.
func ValidateChannelModelEndpoints(channelType int, settings *dto.ChannelSettings) error {
	if settings == nil || len(settings.ModelEndpoints) == 0 {
		return nil
	}
	switch channelType {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeAzure,
		constant.ChannelTypeOpenAIMax, constant.ChannelTypeOpenRouter,
		constant.ChannelTypeXinference:
	default:
		for _, endpoint := range settings.ModelEndpoints {
			if endpoint != "" {
				return fmt.Errorf("model_endpoints is not supported for this channel type")
			}
		}
		return nil
	}
	for _, endpoint := range settings.ModelEndpoints {
		if endpoint == dto.ChannelEndpointMessages && channelType != constant.ChannelTypeOpenAI {
			return fmt.Errorf("model_endpoints messages is only supported for the OpenAI channel type")
		}
	}
	return nil
}
