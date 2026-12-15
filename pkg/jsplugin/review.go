package jsplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MoeForge/moejs"
	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

const (
	CapabilitySiteModelReview = "site-model-review@1"
	MaxReviewTextBytes        = 128 << 10
	MaxReviewPromptBytes      = 16 << 10
	MaxReviewOutputBytes      = 4096
)

var reviewRequiredFields = [...]string{
	"endpoint", "model", "systemPrompt", "text", "maxTokens", "temperature", "timeoutMs",
}

// ReviewModelRequest carries policy and selected text, never an authentication
// credential. Only ingress and egress may invoke the host-owned runner.
type ReviewModelRequest struct {
	Endpoint     string  `json:"endpoint"`
	Model        string  `json:"model"`
	SystemPrompt string  `json:"systemPrompt"`
	Text         string  `json:"text"`
	MaxTokens    int     `json:"maxTokens"`
	Temperature  float64 `json:"temperature"`
	TimeoutMS    int     `json:"timeoutMs"`
	Truncated    bool    `json:"truncated,omitempty"`
}

// Failure validates the shared Go/JavaScript input contract before any cache,
// credential lookup, quota admission or dispatch.
func (request ReviewModelRequest) Failure() string {
	if len(request.Text) > MaxReviewTextBytes || len(request.SystemPrompt) > MaxReviewPromptBytes {
		return "too_long"
	}
	if request.Endpoint != "/v1/chat/completions" || strings.TrimSpace(request.Model) == "" || len(request.Model) > 128 ||
		strings.TrimSpace(request.Text) == "" || strings.TrimSpace(request.SystemPrompt) == "" || !utf8.ValidString(request.Model) ||
		!utf8.ValidString(request.Text) || !utf8.ValidString(request.SystemPrompt) || request.MaxTokens != 32 || request.Temperature != 0 ||
		request.TimeoutMS < 1000 || request.TimeoutMS > 15000 {
		return "invalid_request"
	}
	return ""
}

// ReviewModelResult is the closed, value-free review contract. Raw provider
// output and errors never cross this boundary or enter plugin audit records.
type ReviewModelResult struct {
	Reused    bool   `json:"-"` // Host-only provenance for the administrator step.
	Verdict   string `json:"verdict,omitempty"`
	Category  string `json:"category,omitempty"`
	Failure   string `json:"failure,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type ReviewModelFunc func(context.Context, TransformContext, ReviewModelRequest) (ReviewModelResult, error)
type reviewModelContextKey struct{}

func WithReviewModel(ctx context.Context, fn ReviewModelFunc) context.Context {
	return context.WithValue(ctx, reviewModelContextKey{}, fn)
}

func ReviewFailure(class string) ReviewModelResult {
	switch class {
	case "timeout", "transport", "http", "quota", "invalid_request", "too_long", "invalid_verdict", "rate_limited", "dry_run", "unavailable":
		return ReviewModelResult{Failure: class}
	default:
		return ReviewModelResult{Failure: "transport"}
	}
}

func (result ReviewModelResult) Valid() bool {
	if result.Failure != "" {
		return result.Verdict == "" && result.Category == "" && ReviewFailure(result.Failure).Failure == result.Failure
	}
	if result.Verdict == "allowed" {
		return result.Category == "none"
	}
	if result.Verdict != "violates" {
		return false
	}
	switch result.Category {
	case "malware", "exploitation", "intrusion", "credential_theft", "ddos", "jailbreak", "other_cyber_abuse":
		return true
	}
	return false
}

// ParseReviewVerdict accepts exactly one object (or one enclosing code fence).
// Check member count before decoding so duplicate JSON keys cannot be hidden by
// last-value-wins decoding. Invalid UTF-8 is refused rather than normalized.
func ParseReviewVerdict(output string) ReviewModelResult {
	invalid := ReviewFailure("invalid_verdict")
	if len(output) > MaxReviewOutputBytes || !utf8.ValidString(output) {
		return invalid
	}
	text := strings.TrimSpace(output)
	if strings.HasPrefix(text, "```") {
		header, rest, ok := strings.Cut(text, "\n")
		if !ok || (strings.TrimSpace(header) != "```" && strings.TrimSpace(header) != "```json") {
			return invalid
		}
		inner, ok := strings.CutSuffix(strings.TrimSpace(rest), "```")
		if !ok {
			return invalid
		}
		text = strings.TrimSpace(inner)
	}
	root := gjson.Parse(text)
	if !gjson.Valid(text) || !root.IsObject() {
		return invalid
	}
	count := 0
	known := true
	root.ForEach(func(key, value gjson.Result) bool {
		count++
		known = known && (key.Str == "verdict" || key.Str == "category") && value.Type == gjson.String
		return true
	})
	if !known || count != 2 {
		return invalid
	}
	var result ReviewModelResult
	if common.UnmarshalJsonStr(text, &result) != nil || !result.Valid() {
		return invalid
	}
	return result
}

func (c *runtimeCall) reviewModel(r *moejs.Realm, argument moejs.Value) (moejs.Value, error) {
	if c.transform == nil || (c.hook != "ingress" && c.hook != "egress") || c.transform.Stage != c.hook {
		return moejs.Undefined(), fmt.Errorf("utils.reviewModel is not available in %s", c.hook)
	}
	result := ReviewFailure("invalid_request")
	requestAccepted := false
	var request ReviewModelRequest
	if argument.IsObject() {
		encoded, err := c.runtime.AppendJSON(nil, argument)
		if err != nil {
			return moejs.Undefined(), r.TypeError("utils.reviewModel requires a JSON object")
		}
		var fields map[string]json.RawMessage
		// Preserve the exact optional-zero contract: JSON null must not decode
		// into an apparently explicit 0 temperature or a missing required value.
		if len(encoded) > MaxReviewTextBytes+MaxReviewPromptBytes+2048 {
			result = ReviewFailure("too_long")
		} else if common.Unmarshal(encoded, &fields) == nil && (len(fields) == len(reviewRequiredFields) || len(fields) == len(reviewRequiredFields)+1) && common.Unmarshal(encoded, &request) == nil {
			valid := true
			for _, name := range reviewRequiredFields {
				if _, present := fields[name]; !present {
					valid = false
					break
				}
			}
			for name, value := range fields {
				if strings.TrimSpace(string(value)) == "null" {
					valid = false
				}
				switch name {
				case "endpoint", "model", "systemPrompt", "text", "maxTokens", "temperature", "timeoutMs", "truncated":
				default:
					valid = false
				}
			}
			if failure := request.Failure(); failure != "" {
				result = ReviewFailure(failure)
			} else if valid {
				requestAccepted = true
				result = ReviewFailure("unavailable")
				if fn, ok := c.ctx.Value(reviewModelContextKey{}).(ReviewModelFunc); ok && fn != nil {
					if interrupted := c.offSlot(r, "utils.reviewModel", func() {
						ctx, cancel := context.WithTimeout(c.ctx, time.Duration(request.TimeoutMS)*time.Millisecond)
						defer cancel()
						var callErr error
						result, callErr = fn(ctx, *c.transform, request)
						if ctx.Err() != nil || errors.Is(callErr, context.DeadlineExceeded) {
							result = ReviewFailure("timeout")
						} else if callErr != nil {
							result = ReviewFailure("transport")
						}
					}); interrupted != nil {
						return moejs.Undefined(), interrupted
					}
				}
			}
		}
	}
	if !result.Valid() {
		result = ReviewFailure("invalid_verdict")
	}
	result.Truncated = requestAccepted && request.Truncated
	if c.transform.ReviewObserver != nil {
		c.transform.ReviewObserver(result)
	}
	return plainObject(r, jsMember{"verdict", moejs.String(result.Verdict)}, jsMember{"category", moejs.String(result.Category)}, jsMember{"failure", moejs.String(result.Failure)}, jsMember{"truncated", moejs.Bool(result.Truncated)})
}

// reviewSafeConfig is applied before validation, every hook and the keyword
// view cache. The encrypted host member never enters a pooled JavaScript VM.
func reviewSafeConfig(plugin string, config json.RawMessage) json.RawMessage {
	if plugin != "request-filter" || len(config) == 0 {
		return config
	}
	if !gjson.GetBytes(config, "reviewApiKey").Exists() && !gjson.GetBytes(config, "_review_secret").Exists() {
		return config
	}
	var values map[string]json.RawMessage
	if common.Unmarshal(config, &values) != nil || values == nil {
		return json.RawMessage("{}")
	}
	delete(values, "_review_secret")
	delete(values, "reviewApiKey")
	encoded, err := common.Marshal(values)
	if err != nil {
		return json.RawMessage("{}")
	}
	return encoded
}
