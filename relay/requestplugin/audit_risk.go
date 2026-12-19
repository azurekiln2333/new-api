package requestplugin

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/msgscan"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// C4: the global flagged pre-hash list is checked before an instance's own
// JavaScript filter and before any site-model review. A hit is a synchronous
// rejection with the `prehash` rule id, which the interception projection
// already maps to the `prehash_blocked` category.

// prehashRuleID is the rule id a pre-hash rejection records. model's
// interception projection matches this exact value.
const prehashRuleID = "prehash"

// prehashCandidate is one user-authored message that can carry a global hash.
type prehashCandidate struct {
	Text string
	// Index is the message's position in the request.
	Index int
}

// prehashCheck answers whether this instance must block the body before it is
// reviewed. It is enabled only for a request-filter instance that has a
// site-model review configured: without a review there is no AI call for the
// global list to replace, and a filter-only instance keeps its own rules.
func (p *Plan) prehashCheck(ctx context.Context, c *gin.Context, call Call, instance *request_plugin_setting.Instance, body []byte) (jsplugin.TransformResult, bool) {
	if instance.Plugin != "request-filter" || call.Stage != StageIngress || call.form != nil || c == nil {
		return jsplugin.TransformResult{}, false
	}
	if !reviewConfigured(instance.Config) {
		return jsplugin.TransformResult{}, false
	}
	scan, err := common.GetRequestMessageScan(c, body)
	if err != nil || len(scan.Segments) == 0 {
		return jsplugin.TransformResult{}, false
	}
	minLength := model.PrehashMinRunes()
	for _, candidate := range prehashCandidates(scan, body) {
		if utf8.RuneCountInString(candidate.Text) < minLength {
			continue
		}
		blocked, lookupErr := model.IsPrehashBlocked(ctx, candidate.Text)
		if lookupErr != nil {
			// An unreadable list must not block every request: the instance's own
			// filter and its review still run, so the request is judged, not lost.
			continue
		}
		if !blocked {
			continue
		}
		return jsplugin.TransformResult{
			Action:  "reject",
			Code:    string(types.ErrorCodeRequestRejected),
			RuleID:  prehashRuleID,
			Message: "",
		}, true
	}
	return jsplugin.TransformResult{}, false
}

// reviewConfigured reports whether the instance asked for a site-model review.
// The shipped hook compares strictly, so only a JSON true enables it.
func reviewConfigured(config json.RawMessage) bool {
	var member struct {
		ReviewEnabled *bool `json:"reviewEnabled"`
	}
	if len(config) == 0 || common.Unmarshal(config, &member) != nil {
		return false
	}
	return member.ReviewEnabled != nil && *member.ReviewEnabled
}

// prehashCandidates lists the user-authored messages of one request. Only
// messages whose role is user and whose content is text qualify: a system
// prompt, a tool output or an attachment is not a message the user can be
// blocked for repeating. A scan segment spans the whole message object, so the
// content member is what gets hashed, never the role or the JSON framing.
func prehashCandidates(scan msgscan.Scan, body []byte) []prehashCandidate {
	candidates := make([]prehashCandidate, 0, len(scan.Segments))
	for _, segment := range scan.Segments {
		if !strings.EqualFold(segment.Role, "user") {
			continue
		}
		text := segment.Bytes(body)
		if len(text) == 0 {
			continue
		}
		canonical := model.CanonicalPrehashText(messageText(text))
		if canonical != "" {
			candidates = append(candidates, prehashCandidate{Text: canonical, Index: segment.Index})
		}
	}
	return candidates
}

// messageText returns the text a user actually wrote: the string content of a
// chat message, or the concatenated text parts of a multimodal message. Any
// other shape yields nothing, so an attachment or a tool payload is never
// mistaken for a message body.
func messageText(segment []byte) string {
	content := gjson.GetBytes(segment, "content")
	if content.Type == gjson.String {
		return content.Str
	}
	if !content.IsArray() {
		return ""
	}
	var builder strings.Builder
	for _, part := range content.Array() {
		if part.Get("type").Str != "text" {
			continue
		}
		if builder.Len() > 0 {
			builder.WriteByte('\n')
		}
		builder.WriteString(part.Get("text").Str)
	}
	return builder.String()
}

// userMessageCount reports how many user-authored messages the request has,
// which decides whether a confirmed verdict describes a self-contained message.
func userMessageCount(scan msgscan.Scan) int {
	count := 0
	for _, segment := range scan.Segments {
		if strings.EqualFold(segment.Role, "user") {
			count++
		}
	}
	return count
}

// observeConfirmedViolations hands the confirmed findings of one finalized run
// to C3. It runs after the request outcome is decided, so it cannot change it.
// The reviewed text is included only when the request has exactly one user
// message, which is what C4 requires before a digest may become a global block.
func observeConfirmedViolations(c *gin.Context, call Call, outcome Outcome) {
	if c == nil || outcome.Rejected == nil || call.User.ID <= 0 {
		return
	}
	scan, err := common.GetRequestMessageScan(c, outcome.Body)
	if err != nil || len(scan.Segments) == 0 {
		return
	}
	steps := auditSteps(outcome)
	var message string
	selfContained := false
	if userMessageCount(scan) == 1 {
		for _, segment := range scan.Segments {
			if !strings.EqualFold(segment.Role, "user") {
				continue
			}
			if canonical := model.CanonicalPrehashText(messageText(segment.Bytes(outcome.Body))); canonical != "" {
				message, selfContained = canonical, true
				break
			}
		}
	}
	service.ObserveRequestPlugins(steps, call.User.ID, call.User.Username, c.GetString(common.RequestIdKey), message, selfContained)
}
