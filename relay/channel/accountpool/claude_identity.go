// SPDX-License-Identifier: LGPL-3.0-only
// Claude OAuth identity shaping and fingerprint sampling adapted from sub2api
// (https://github.com/Wei-Shaw/sub2api), licensed under GNU LGPL version 3.
// Sources: backend/internal/service/gateway_claude_oauth_body.go,
// gateway_billing_block.go and backend/internal/pkg/claude/constants.go,
// inspected at b0d97176144fddc6e860a011bb43e10397650165.
// Adaptation: use detached host DTOs, retain client blocks/optional zeros and
// existing model/usage handling; omit tool renaming, cache/default rewrites and
// account/session metadata synthesis.
package accountpool

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf16"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

const (
	claudeOAuthCLIVersion   = "2.1.321"
	claudeOAuthSystemPrompt = "You are Claude Code, Anthropic's official CLI for Claude."
	claudeOAuthBillingKey   = "x-anthropic-billing-header:"
)

// shapeClaudeOAuthRequest is shared by native, Chat and Responses input. Its
// caller supplies a detached Claude request after the ordinary conversion; an
// existing Claude Code system stays native and receives one consistent marker.
func shapeClaudeOAuthRequest(converted any) (*dto.ClaudeRequest, error) {
	request, ok := converted.(*dto.ClaudeRequest)
	if !ok || request == nil {
		return nil, errors.New("account pool Claude conversion failed")
	}
	var blocks []map[string]json.RawMessage
	if request.System != nil {
		data, err := common.Marshal(request.System)
		if err != nil {
			return nil, errors.New("account pool Claude system instructions are invalid")
		}
		switch common.GetJsonType(data) {
		case "null":
		case "string":
			var text string
			if common.Unmarshal(data, &text) != nil {
				return nil, errors.New("account pool Claude system instructions are invalid")
			}
			if strings.TrimSpace(text) != "" {
				blocks = []map[string]json.RawMessage{{"type": json.RawMessage(`"text"`), "text": data}}
			}
		case "array":
			if common.Unmarshal(data, &blocks) != nil {
				return nil, errors.New("account pool Claude system instructions are invalid")
			}
		default:
			return nil, errors.New("account pool Claude system instructions are invalid")
		}
	}

	nativeIdentity := false
	for _, block := range blocks {
		var blockType, text string
		if common.Unmarshal(block["type"], &blockType) != nil || blockType != "text" || common.Unmarshal(block["text"], &text) != nil {
			return nil, errors.New("account pool Claude system instructions are invalid")
		}
		if strings.HasPrefix(strings.TrimSpace(text), "You are Claude Code,") {
			nativeIdentity = true
		}
	}
	// Existing CLI attribution belongs to the transport identity, not to user
	// instructions. Regenerate it with this wrapper's pinned header version.
	var existingBilling string
	billingBlocks := 0
	instructions := blocks[:0]
	for _, block := range blocks {
		var text string
		_ = common.Unmarshal(block["text"], &text)
		if nativeIdentity && strings.HasPrefix(text, claudeOAuthBillingKey) && strings.Contains(text, "cc_version=") && strings.Contains(text, "cc_entrypoint=cli") {
			existingBilling = text
			billingBlocks++
			continue
		}
		instructions = append(instructions, block)
	}
	blocks = instructions
	if !nativeIdentity && len(blocks) > 0 {
		// Move original blocks intact, including client cache-control/TTL and
		// future block members. Prefix the first text rather than flattening
		// all blocks and losing their individual boundaries.
		var firstText string
		_ = common.Unmarshal(blocks[0]["text"], &firstText)
		prefixed, err := common.Marshal("[System Instructions]\n" + firstText)
		if err != nil {
			return nil, errors.New("account pool Claude system instructions are invalid")
		}
		blocks[0]["text"] = prefixed
		messages := make([]dto.ClaudeMessage, 0, len(request.Messages)+2)
		messages = append(messages,
			dto.ClaudeMessage{Role: "user", Content: blocks},
			dto.ClaudeMessage{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "text", Text: common.GetPointer("Understood. I will follow these instructions.")}}},
		)
		request.Messages = append(messages, request.Messages...)
	}

	fingerprint, err := claudeOAuthFingerprint(request)
	if err != nil {
		return nil, err
	}
	billingText := claudeOAuthBillingKey + " cc_version=" + claudeOAuthCLIVersion + "." + fingerprint + "; cc_entrypoint=cli;"
	if nativeIdentity && billingBlocks == 1 && existingBilling == billingText {
		return request, nil
	}
	billing := dto.ClaudeMediaMessage{Type: "text", Text: &billingText}
	if nativeIdentity {
		// Keep the client's native blocks byte-semantically intact.
		system := make([]any, 0, len(blocks)+1)
		system = append(system, billing)
		for _, block := range blocks {
			system = append(system, block)
		}
		request.System = system
	} else {
		request.System = []dto.ClaudeMediaMessage{
			billing,
			{Type: "text", Text: common.GetPointer(claudeOAuthSystemPrompt)},
		}
	}
	return request, nil
}

// claudeOAuthFingerprint matches CLI UTF-16 sampling, including surrogate
// handling. It reads only the first user text and never logs or retains it.
func claudeOAuthFingerprint(request *dto.ClaudeRequest) (string, error) {
	var firstText string
	for _, message := range request.Messages {
		if message.Role != "user" {
			continue
		}
		if message.IsStringContent() {
			firstText = message.GetStringContent()
		} else {
			parts, err := message.ParseContent()
			if err != nil {
				return "", errors.New("account pool Claude message content is invalid")
			}
			for _, part := range parts {
				if part.Type == "text" {
					firstText = part.GetText()
					break
				}
			}
		}
		break
	}
	units := make([]uint16, 0, 22)
	for _, r := range firstText {
		units = utf16.AppendRune(units, r)
		if len(units) > 20 {
			break
		}
	}
	sample := make([]uint16, 0, 3)
	for _, index := range [...]int{4, 7, 20} {
		if index < len(units) {
			sample = append(sample, units[index])
		} else {
			sample = append(sample, '0')
		}
	}
	const salt = "59cf53e54c78"
	sum := sha256.Sum256([]byte(salt + string(utf16.Decode(sample)) + claudeOAuthCLIVersion))
	return hex.EncodeToString(sum[:2])[:3], nil
}
