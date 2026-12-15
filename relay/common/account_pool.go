package common

import (
	"context"

	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// AccountPoolCredential is private host authorization for one selected Account
// attempt. It is never parsed from client JSON or used as a channel API key.
// Implementations must return fixed, secret-free errors and persisted credentials.
// Capacity is owned by the host's single combined channel/Account lease.
// AccountPoolIdentity is the admin-only attribution of one dispatched attempt.
// Source is a bounded credential-provenance label, never a file name, path or
// secret. ChannelID/KeyEntryID name the saved binding and public empty-key
// allocation that authorized it, so one Account used through two channels stays
// distinguishable. Priority/Weight are the binding values actually used.
type AccountPoolIdentity struct {
	AccountID   int    `json:"account_id"`
	AccountName string `json:"account_name"`
	Source      string `json:"source,omitempty"`
	ChannelID   int    `json:"channel_id"`
	KeyEntryID  int64  `json:"key_entry_id"`
	Priority    int    `json:"priority"`
	Weight      int    `json:"weight"`
}

type AccountPoolCredential interface {
	AccountID() int
	LogIdentity() AccountPoolIdentity
	Platform() string
	Revalidate(context.Context) error
	ClaudeAccessToken(context.Context) (string, error)
	CodexCredential(context.Context) (*hosttypes.CodexOAuthKey, error)
	BeforeDispatch(context.Context) error
	SanitizeResponseJSON([]byte) ([]byte, error)
}

const accountPoolAttemptContextKey = "host_account_pool_attempt"

// SetAccountPoolAttempt replaces, rather than stacks, trusted attempt state.
// Selection calls this with nil before binding any new channel/allocation.
func SetAccountPoolAttempt(c *gin.Context, attempt AccountPoolCredential) {
	if c != nil {
		c.Set(accountPoolAttemptContextKey, attempt)
	}
}

func AccountPoolAttemptFrom(c *gin.Context) AccountPoolCredential {
	if c == nil {
		return nil
	}
	value, _ := c.Get(accountPoolAttemptContextKey)
	attempt, _ := value.(AccountPoolCredential)
	return attempt
}
