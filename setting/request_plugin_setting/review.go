package request_plugin_setting

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

const ReviewTokenUnavailableMessage = "Review API key unavailable. Select another API key."

func ReviewTokenID(config json.RawMessage) (int, bool) {
	var id int
	if common.UnmarshalJsonStr(gjson.GetBytes(config, "reviewTokenId").Raw, &id) != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func HasLegacyReviewCredential(plugin string, config json.RawMessage) bool {
	return plugin == "request-filter" && (gjson.GetBytes(config, "reviewApiKey").Exists() || gjson.GetBytes(config, "_review_secret").Exists() || gjson.GetBytes(config, "review_key_configured").Exists())
}

// Legacy credentials never authorize a review. A tokenless saved instance
// keeps its ordinary local filter and requires an explicit selection.
func SanitizeReviewConfig(plugin string, config json.RawMessage) json.RawMessage {
	if plugin != "request-filter" || len(config) == 0 {
		return config
	}
	legacy := HasLegacyReviewCredential(plugin, config)
	_, selected := ReviewTokenID(config)
	if !legacy && (selected || !gjson.GetBytes(config, "reviewEnabled").Bool()) {
		return config
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(config, &fields) != nil || fields == nil {
		return json.RawMessage("{}")
	}
	delete(fields, "reviewApiKey")
	delete(fields, "_review_secret")
	delete(fields, "review_key_configured")
	delete(fields, "reviewTokenId")
	fields["reviewEnabled"] = json.RawMessage("false")
	encoded, err := common.Marshal(fields)
	if err != nil {
		return json.RawMessage("{}")
	}
	return encoded
}

func PublicInstance(instance Instance, root bool) Instance {
	instance.ReviewOwnerID = 0
	if !root {
		instance.Config = nil
		return instance
	}
	instance.Config = SanitizeReviewConfig(instance.Plugin, instance.Config)
	return instance
}
