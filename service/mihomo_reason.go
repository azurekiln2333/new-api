package service

import (
	"errors"
	"strings"
)

// ManagedMihomoFailure explains why a managed kernel or a plan push failed in a
// bounded, secret-free way. The reason code is stable JSON; the detail is
// sanitized server-side text for the operator.
const (
	ManagedMihomoReasonNone              = ""
	ManagedMihomoReasonBinaryMissing     = "binary_missing"
	ManagedMihomoReasonWorkDirUnwritable = "workdir_unwritable"
	ManagedMihomoReasonPortInUse         = "port_in_use"
	ManagedMihomoReasonConfigRejected    = "config_rejected"
	ManagedMihomoReasonStartTimeout      = "start_timeout"
	ManagedMihomoReasonProcessExited     = "process_exited"
	ManagedMihomoReasonInvalidNode       = "invalid_node"
	ManagedMihomoReasonListenerFailed    = "listener_failed"
	ManagedMihomoReasonDatabase          = "database_error"
)

const managedMihomoRedactedMarker = "[redacted]"

const managedMihomoStderrLimit = 2 << 10

// ManagedMihomoReason is a bounded reason code plus sanitized detail.
type ManagedMihomoReason struct {
	Code   string `json:"code,omitempty"`
	Detail string `json:"detail,omitempty"`
	Node   string `json:"node,omitempty"`
	Port   int    `json:"port,omitempty"`
	Exit   int    `json:"exit,omitempty"`
}

// Empty reports that no failure was recorded.
func (reason ManagedMihomoReason) Empty() bool { return reason.Code == "" }

// SanitizeManagedMihomoDetail trims server-side stderr to a bounded, single-line
// string and removes anything that looks like a credential, subscription URL or
// bearer token before it reaches logs or the status payload.
func SanitizeManagedMihomoDetail(text string) string {
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := make([]string, 0, 4)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lines = append(lines, line)
	}
	joined := strings.Join(lines, " | ")
	if len(joined) > managedMihomoStderrLimit {
		joined = joined[:managedMihomoStderrLimit]
	}
	lower := strings.ToLower(joined)
	for _, marker := range []string{"authorization", "password", "passwd", "secret", "token", "subscribe", "subscription", "username"} {
		index := strings.Index(lower, marker)
		if index < 0 {
			continue
		}
		joined = joined[:index] + marker + ":" + managedMihomoRedactedMarker
		break
	}
	parts := strings.Fields(joined)
	for i, part := range parts {
		if strings.Contains(part, "://") {
			parts[i] = managedMihomoRedactedMarker
		}
	}
	return strings.Join(parts, " ")
}

// ManagedMihomoError carries a bounded reason alongside the legacy sentinel so
// existing errors.Is checks keep working.
type ManagedMihomoError struct {
	Reason ManagedMihomoReason
	cause  error
}

func (failure *ManagedMihomoError) Error() string {
	if failure.Reason.Detail != "" {
		return failure.Reason.Code + ": " + failure.Reason.Detail
	}
	return failure.Reason.Code
}

func (failure *ManagedMihomoError) Unwrap() error { return failure.cause }

// NewManagedMihomoError wraps a legacy sentinel with a bounded reason.
func NewManagedMihomoError(reason ManagedMihomoReason, cause error) error {
	if reason.Empty() {
		return cause
	}
	if cause == nil {
		cause = ErrManagedMihomoUnavailable
	}
	return &ManagedMihomoError{Reason: reason, cause: cause}
}

// ManagedMihomoReasonOf returns the bounded reason carried by a boot or sync
// failure, or a generic classification when no typed reason is attached.
func ManagedMihomoReasonOf(err error) ManagedMihomoReason {
	if err == nil {
		return ManagedMihomoReason{}
	}
	var typed *ManagedMihomoError
	if errors.As(err, &typed) {
		return typed.Reason
	}
	reason := ManagedMihomoReason{Code: ManagedMihomoReasonConfigRejected, Detail: SanitizeManagedMihomoDetail(err.Error())}
	return reason
}
