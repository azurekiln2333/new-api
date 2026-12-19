// Package edgeworker implements the worker-side client of the R74 edge-node
// protocol: a process that holds no database or Redis connection, authenticates
// over HTTPS with a one-time SESSION_SECRET HMAC handshake, syncs an
// incremental token/user/channel snapshot, takes single leases only for
// limited pools, and replays an offline durable queue idempotently by
// request_id.
package edgeworker

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Config describes one edge worker. NodeName must match the instance entry it
// is allowed to act as; Secret is the shared SESSION_SECRET value.
type Config struct {
	BaseURL   string
	NodeName  string
	Secret    string
	Client    *http.Client
	QueuePath string
	// SessionSecretEnv, when set, is read from the environment instead of Config.Secret.
	SessionSecretEnv string
}

func (c *Config) secret() string {
	if c.Secret != "" {
		return c.Secret
	}
	if c.SessionSecretEnv != "" {
		return os.Getenv(c.SessionSecretEnv)
	}
	return os.Getenv("SESSION_SECRET")
}

func (c *Config) httpClient() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (c *Config) baseURL() string {
	return strings.TrimRight(c.BaseURL, "/")
}

// Client is a connected worker. Token is refreshed by Handshake; every call
// re-checks the server-side instance list through the token.
type Client struct {
	config Config
	mu     sync.Mutex
	token  string
	expiry time.Time
}

// NewClient creates a worker client; call Handshake before any other call.
func NewClient(config Config) *Client {
	return &Client{config: config}
}

// HandshakeError is a refused handshake, including the server's stable code.
type HandshakeError struct {
	Status int
	Code   string
	Text   string
}

func (e *HandshakeError) Error() string { return e.Text }

type apiError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *apiError) Error() string {
	if e.Code != "" {
		return e.Code + ": " + e.Message
	}
	return e.Message
}

// Handshake answers the server challenge with a SESSION_SECRET-derived HMAC
// and stores the short-lived node token. It is called once per connection and
// again when the token is about to expire or the server answered 401.
func (c *Client) Handshake(ctx context.Context) error {
	secret := c.config.secret()
	if secret == "" {
		return errors.New("edge worker: SESSION_SECRET is not configured")
	}
	if c.config.NodeName == "" || c.config.BaseURL == "" {
		return errors.New("edge worker: NodeName and BaseURL are required")
	}
	challenge := make([]byte, sha256.Size)
	if _, err := rand.Read(challenge); err != nil {
		return err
	}
	issuedAt := time.Now().Unix()
	proof := common.EdgeNodeHandshakeMAC(secret, c.config.NodeName, challenge, issuedAt)
	if proof == nil {
		return errors.New("edge worker: failed to derive handshake key")
	}
	body, err := common.Marshal(map[string]any{
		"node_name": c.config.NodeName,
		"challenge": base64.StdEncoding.EncodeToString(challenge),
		"issued_at": issuedAt,
		"proof":     base64.StdEncoding.EncodeToString(proof),
	})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.config.baseURL()+"/api/edge-node/handshake", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.config.httpClient().Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return decodeHandshakeError(response.StatusCode, payload)
	}
	var answer struct {
		Token     string `json:"token"`
		ExpiresAt int64  `json:"expires_at"`
	}
	if err := common.Unmarshal(payload, &answer); err != nil || answer.Token == "" {
		return &HandshakeError{Status: response.StatusCode, Code: "edge_handshake_refused", Text: "invalid handshake answer"}
	}
	c.mu.Lock()
	c.token = answer.Token
	c.expiry = time.Unix(answer.ExpiresAt, 0)
	c.mu.Unlock()
	return nil
}

func decodeHandshakeError(status int, payload []byte) error {
	var body struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = common.Unmarshal(payload, &body)
	if body.Message == "" {
		body.Message = "handshake refused"
	}
	return &HandshakeError{Status: status, Code: body.Code, Text: body.Message}
}

func (c *Client) currentToken() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token
}

func (c *Client) tokenExpiresSoon() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.expiry.IsZero() || time.Until(c.expiry) < time.Minute
}

// ensureToken re-handshakes when no token is held or it is about to expire.
func (c *Client) ensureToken(ctx context.Context) error {
	if c.currentToken() != "" && !c.tokenExpiresSoon() {
		return nil
	}
	return c.Handshake(ctx)
}

// do calls one node API endpoint with the node token. A 401 triggers one
// fresh handshake and retry; a 403 (disabled instance or another instance's
// token) is returned immediately.
func (c *Client) do(ctx context.Context, method, path string, body []byte, out any) error {
	if err := c.ensureToken(ctx); err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		request, err := http.NewRequestWithContext(ctx, method, c.config.baseURL()+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set(common.EdgeNodeTokenHeader, c.currentToken())
		request.Header.Set("X-Edge-Node-Name", c.config.NodeName)
		response, err := c.config.httpClient().Do(request)
		if err != nil {
			return err
		}
		payload, readErr := io.ReadAll(io.LimitReader(response.Body, 8<<20))
		response.Body.Close()
		if readErr != nil {
			return readErr
		}
		if response.StatusCode == http.StatusUnauthorized && attempt == 0 {
			c.mu.Lock()
			c.token = ""
			c.mu.Unlock()
			if err := c.Handshake(ctx); err != nil {
				return err
			}
			continue
		}
		if response.StatusCode >= 400 {
			var apiErr apiError
			_ = common.Unmarshal(payload, &apiErr)
			apiErr.Status = response.StatusCode
			if apiErr.Message == "" {
				apiErr.Message = http.StatusText(response.StatusCode)
			}
			return &apiErr
		}
		if out == nil {
			return nil
		}
		return common.Unmarshal(payload, out)
	}
	return errors.New("edge worker: request retry exhausted")
}

// SealChallengePreview is a small helper for tests: the hex-encoded proof the
// server expects for a given challenge and node.
func SealChallengePreview(secret, nodeName string, challenge []byte, issuedAt int64) string {
	return hex.EncodeToString(common.EdgeNodeHandshakeMAC(secret, nodeName, challenge, issuedAt))
}

// ConstantTimeEqualHex compares two hex strings in constant time.
func ConstantTimeEqualHex(a, b string) bool {
	decodedA, errA := hex.DecodeString(a)
	decodedB, errB := hex.DecodeString(b)
	if errA != nil || errB != nil {
		return false
	}
	return subtle.ConstantTimeCompare(decodedA, decodedB) == 1
}

// SnapshotItem is one changed (or deleted) snapshot row.
type SnapshotItem struct {
	Entity   string          `json:"entity"`
	ID       string          `json:"id"`
	Deleted  bool            `json:"deleted,omitempty"`
	Revision int64           `json:"revision"`
	Data     json.RawMessage `json:"data,omitempty"`
}

// Snapshot is the worker's local mirror of the incremental snapshot entities.
// It holds the cursor per entity so the next sync only transports changes.
type Snapshot struct {
	mu      sync.RWMutex
	Cursors map[string]int64
	Token   map[string]json.RawMessage
	User    map[string]json.RawMessage
	Channel map[string]json.RawMessage
}

// NewSnapshot creates an empty snapshot mirror.
func NewSnapshot() *Snapshot {
	return &Snapshot{
		Cursors: map[string]int64{},
		Token:   map[string]json.RawMessage{},
		User:    map[string]json.RawMessage{},
		Channel: map[string]json.RawMessage{},
	}
}

// Sync fetches changed rows for one entity since the stored cursor and applies
// them to the local mirror.
func (c *Client) Sync(ctx context.Context, snapshot *Snapshot, entity string) (int, error) {
	snapshot.mu.RLock()
	since := snapshot.Cursors[entity]
	snapshot.mu.RUnlock()
	path := "/api/edge-node/snapshot?entity=" + url.QueryEscape(entity) + "&since=" + strconv.FormatInt(since, 10)
	var answer struct {
		Cursor int64          `json:"cursor"`
		Entity string         `json:"entity"`
		Items  []SnapshotItem `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &answer); err != nil {
		return 0, err
	}
	snapshot.mu.Lock()
	defer snapshot.mu.Unlock()
	target := snapshot.entityMap(entity)
	for _, item := range answer.Items {
		if item.Deleted {
			delete(target, item.ID)
			continue
		}
		target[item.ID] = append(json.RawMessage(nil), item.Data...)
	}
	snapshot.Cursors[entity] = answer.Cursor
	return len(answer.Items), nil
}

// SyncAll syncs token, user and channel snapshots in order.
func (c *Client) SyncAll(ctx context.Context, snapshot *Snapshot) error {
	for _, entity := range []string{"token", "user", "channel"} {
		if _, err := c.Sync(ctx, snapshot, entity); err != nil {
			return err
		}
	}
	return nil
}

func (s *Snapshot) entityMap(entity string) map[string]json.RawMessage {
	switch entity {
	case "token":
		return s.Token
	case "user":
		return s.User
	case "channel":
		return s.Channel
	}
	return nil
}

// ChannelKeyEntrySnapshot is one channel key slot in the channel snapshot.
type ChannelKeyEntrySnapshot struct {
	EntryID   int64  `json:"entry_id"`
	Position  int    `json:"position"`
	Name      string `json:"name"`
	Protocol  string `json:"upstream_protocol"`
	MaxConc   *int   `json:"max_concurrent_requests"`
	KeySealed string `json:"key_sealed"`
}

// ChannelInfo is the decoded channel snapshot row the worker routes with.
type ChannelInfo struct {
	ID         int                       `json:"id"`
	Type       int                       `json:"type"`
	Status     int                       `json:"status"`
	Name       string                    `json:"name"`
	BaseURL    string                    `json:"base_url"`
	Models     string                    `json:"models"`
	Group      string                    `json:"group"`
	Unlimited  bool                      `json:"unlimited"`
	KeyEntries []ChannelKeyEntrySnapshot `json:"key_entries"`
}

// Channel returns the decoded channel snapshot row and whether it exists.
func (s *Snapshot) ChannelByID(id int) (*ChannelInfo, bool) {
	s.mu.RLock()
	raw, ok := s.Channel[strconv.Itoa(id)]
	s.mu.RUnlock()
	if !ok {
		return nil, false
	}
	var info ChannelInfo
	if err := common.Unmarshal(raw, &info); err != nil {
		return nil, false
	}
	return &info, true
}

// PoolIsUnlimited reports whether the given channel Key needs no lease: an
// unlimited channel (no shared limit and every Key unlimited), or a key with an
// explicit zero override. Unlimited pools make zero cross-region round trips.
func (info *ChannelInfo) PoolIsUnlimited(entryID int64) bool {
	for _, entry := range info.KeyEntries {
		if entry.EntryID != entryID {
			continue
		}
		if entry.MaxConc != nil {
			// Explicit zero: unlimited Key pool. Positive: limited.
			return *entry.MaxConc <= 0
		}
		// nil override inherits the shared channel pool.
		return info.Unlimited
	}
	return true
}

// Lease is one held limited-pool slot on the server.
type Lease struct {
	LeaseID   string `json:"lease_id"`
	ExpiresAt int64  `json:"expires_at"`
	EntryID   int64  `json:"entry_id"`
}

// LeaseError reports a saturated pool (429) or a lost lease (503).
type LeaseError struct {
	Status int
	Code   string
	Text   string
}

func (e *LeaseError) Error() string { return e.Code + ": " + e.Text }

// AcquireLease takes a single lease for a limited pool. Callers must check
// PoolIsUnlimited first; unlimited pools never reach the network.
func (c *Client) AcquireLease(ctx context.Context, channelID int, entryID int64) (*Lease, error) {
	body, err := common.Marshal(map[string]any{"channel_id": channelID, "entry_id": strconv.FormatInt(entryID, 10)})
	if err != nil {
		return nil, err
	}
	var lease Lease
	if err := c.do(ctx, http.MethodPost, "/api/edge-node/leases", body, &lease); err != nil {
		var typed *apiError
		if errors.As(err, &typed) {
			return nil, &LeaseError{Status: typed.Status, Code: typed.Code, Text: typed.Message}
		}
		return nil, &LeaseError{Text: err.Error()}
	}
	return &lease, nil
}

// RenewLease extends a lease; a 404/503 means the slot was lost.
func (c *Client) RenewLease(ctx context.Context, leaseID string) (*Lease, error) {
	var lease Lease
	if err := c.do(ctx, http.MethodPost, "/api/edge-node/leases/"+url.PathEscape(leaseID)+"/renew", nil, &lease); err != nil {
		return nil, err
	}
	return &lease, nil
}

// ReleaseLease returns the slot; repeated calls are idempotent on the server.
func (c *Client) ReleaseLease(ctx context.Context, leaseID string) error {
	return c.do(ctx, http.MethodDelete, "/api/edge-node/leases/"+url.PathEscape(leaseID), nil, nil)
}

// UsageRecord is one settled usage record carried by the durable queue.
type UsageRecord struct {
	RequestID        string `json:"request_id"`
	UserId           int    `json:"user_id"`
	TokenId          int    `json:"token_id"`
	Quota            int    `json:"quota"`
	Username         string `json:"username"`
	TokenName        string `json:"token_name"`
	ModelName        string `json:"model_name"`
	ChannelId        int    `json:"channel_id"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	UseTimeSeconds   int    `json:"use_time_seconds"`
	IsStream         bool   `json:"is_stream"`
	Group            string `json:"group"`
	Content          string `json:"content"`
	Other            string `json:"other"`
}

// IngestResult is the server's answer for a replayed batch.
type IngestResult struct {
	Applied    int      `json:"applied"`
	Duplicates int      `json:"duplicates"`
	Rejected   []string `json:"rejected,omitempty"`
}

// IngestUsage replays a batch of usage records. The server applies each
// request_id at most once; duplicates are counted and not charged again.
func (c *Client) IngestUsage(ctx context.Context, records []UsageRecord) (*IngestResult, error) {
	if len(records) == 0 {
		return &IngestResult{}, nil
	}
	body, err := common.Marshal(map[string]any{"records": records})
	if err != nil {
		return nil, err
	}
	var result IngestResult
	if err := c.do(ctx, http.MethodPost, "/api/edge-node/usage", body, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// DecryptSnapshotKey opens a sealed snapshot credential (channel key or token
// key) with the worker's SESSION_SECRET.
func DecryptSnapshotKey(secret, purpose, envelope string) (string, error) {
	return common.OpenEdgeNodeSnapshotSecretWithSecret(secret, envelope, purpose)
}
