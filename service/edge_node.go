package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	dto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"gorm.io/gorm"
)

// EdgeNodeError carries the HTTP status and stable machine code for a node API
// protocol error (for example 429 when a limited pool is saturated).
type EdgeNodeError struct {
	Status int
	Code   string
	Text   string
}

func (e *EdgeNodeError) Error() string { return e.Text }

func newEdgeNodeError(status int, code, text string) *EdgeNodeError {
	return &EdgeNodeError{Status: status, Code: code, Text: text}
}

// EdgeNodeAuthError carries the HTTP status and a stable machine code for a
// refused node API call (401 unknown/expired token, 403 disabled instance or
// a token used from another instance).
type EdgeNodeAuthError struct {
	Status int
	Code   string
	Text   string
}

func (e *EdgeNodeAuthError) Error() string { return e.Text }

func edgeNodeAuthError(status int, code, text string) *EdgeNodeAuthError {
	return &EdgeNodeAuthError{Status: status, Code: code, Text: text}
}

const (
	EdgeNodeCodeTokenInvalid     = "edge_token_invalid"
	EdgeNodeCodeTokenExpired     = "edge_token_expired"
	EdgeNodeCodeInstanceBlocked  = "edge_instance_disabled"
	EdgeNodeCodeInstanceMissing  = "edge_instance_not_listed"
	EdgeNodeCodeHandshakeRefused = "edge_handshake_refused"
	EdgeNodeCodeScopeMismatch    = "edge_instance_mismatch"
)

// edgeNodeConsumedChallenges remembers challenge digests already accepted so a
// captured handshake proof cannot mint a second token inside its validity
// window.
var edgeNodeConsumedChallenges = struct {
	sync.Mutex
	entries map[string]int64
}{entries: make(map[string]int64)}

func consumeEdgeNodeChallenge(digest string, now int64) bool {
	edgeNodeConsumedChallenges.Lock()
	defer edgeNodeConsumedChallenges.Unlock()
	for key, expiry := range edgeNodeConsumedChallenges.entries {
		if expiry <= now {
			delete(edgeNodeConsumedChallenges.entries, key)
		}
	}
	if _, used := edgeNodeConsumedChallenges.entries[digest]; used {
		return false
	}
	edgeNodeConsumedChallenges.entries[digest] = now + int64(common.EdgeNodeHandshakeWindow/time.Second) + 1
	return true
}

// resetEdgeNodeConsumedChallengesForTest clears the single-use challenge set.
func resetEdgeNodeConsumedChallengesForTest() {
	edgeNodeConsumedChallenges.Lock()
	edgeNodeConsumedChallenges.entries = make(map[string]int64)
	edgeNodeConsumedChallenges.Unlock()
}

// EdgeNodeVerification is the verified identity of one node API call.
type EdgeNodeVerification struct {
	NodeName  string
	IssuedAt  int64
	ExpiresAt int64
}

// EdgeNodeHandshake verifies a SESSION_SECRET HMAC proof once and issues a
// short-lived node token bound to the instance name in the instance list.
//
// Binding rules: a listed instance that is disabled refuses the handshake
// (403) so a disabled worker cannot re-register itself; an unlisted node name
// is created in the instance list (the same way nodes appear there today),
// then the token is bound to that entry.
func EdgeNodeHandshake(challenge []byte, issuedAt int64, proof []byte, nodeName string) (string, int64, error) {
	secret := os.Getenv("SESSION_SECRET")
	if secret == "" {
		return "", 0, edgeNodeAuthError(http.StatusServiceUnavailable, "edge_handshake_unconfigured", "SESSION_SECRET is not configured")
	}
	nodeName = strings.TrimSpace(nodeName)
	if nodeName == "" || len(nodeName) > 128 || len(challenge) != sha256.Size || len(proof) != sha256.Size {
		return "", 0, edgeNodeAuthError(http.StatusBadRequest, EdgeNodeCodeHandshakeRefused, "invalid handshake")
	}
	now := time.Now()
	if issuedAt <= 0 || now.Sub(time.Unix(issuedAt, 0)).Abs() > common.EdgeNodeHandshakeWindow {
		return "", 0, edgeNodeAuthError(http.StatusUnauthorized, EdgeNodeCodeHandshakeRefused, "handshake proof is outside its validity window")
	}
	expected := common.EdgeNodeHandshakeMAC(secret, nodeName, challenge, issuedAt)
	if expected == nil || subtle.ConstantTimeCompare(expected, proof) != 1 {
		return "", 0, edgeNodeAuthError(http.StatusUnauthorized, EdgeNodeCodeHandshakeRefused, "handshake proof rejected")
	}
	digest := sha256.Sum256(challenge)
	if !consumeEdgeNodeChallenge(hex.EncodeToString(digest[:]), now.Unix()) {
		return "", 0, edgeNodeAuthError(http.StatusUnauthorized, EdgeNodeCodeHandshakeRefused, "handshake challenge was already used")
	}
	exists, disabled, err := model.ReadSystemInstanceDisabled(nodeName)
	if err != nil {
		return "", 0, err
	}
	if exists && disabled {
		return "", 0, edgeNodeAuthError(http.StatusForbidden, EdgeNodeCodeInstanceBlocked, "instance is disabled")
	}
	if !exists {
		// First valid call from a new node name creates its entry, the same way
		// nodes appear in the instance list today.
		if err := model.UpsertSystemInstance(nodeName, map[string]any{"source": "edge-node"}, now.Unix(), now.Unix()); err != nil {
			return "", 0, err
		}
	}
	token, claims, err := common.IssueEdgeNodeToken(secret, nodeName, now, common.EdgeNodeTokenTTL)
	if err != nil {
		return "", 0, err
	}
	return token, claims.ExpiresAt, nil
}

// EdgeNodeAuthenticate validates the node token and re-checks the instance
// list on every call: a disabled instance is refused immediately and the
// token's node name must match the instance it was issued to.
func EdgeNodeAuthenticate(token string, claimedNode string) (*EdgeNodeVerification, error) {
	secret := os.Getenv("SESSION_SECRET")
	if secret == "" {
		return nil, edgeNodeAuthError(http.StatusServiceUnavailable, "edge_token_unconfigured", "SESSION_SECRET is not configured")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, edgeNodeAuthError(http.StatusUnauthorized, EdgeNodeCodeTokenInvalid, "node token is required")
	}
	claims, err := common.VerifyEdgeNodeToken(secret, token, time.Now())
	if err != nil {
		if errors.Is(err, common.ErrEdgeNodeTokenExpired) {
			return nil, edgeNodeAuthError(http.StatusUnauthorized, EdgeNodeCodeTokenExpired, "node token has expired")
		}
		return nil, edgeNodeAuthError(http.StatusUnauthorized, EdgeNodeCodeTokenInvalid, "node token is invalid")
	}
	// A credential used from a different instance is refused: the token is
	// bound to one entry of the instance list.
	if claimed := strings.TrimSpace(claimedNode); claimed != "" && claimed != claims.NodeName {
		return nil, edgeNodeAuthError(http.StatusForbidden, EdgeNodeCodeScopeMismatch, "node token is bound to another instance")
	}
	exists, disabled, err := model.ReadSystemInstanceDisabled(claims.NodeName)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, edgeNodeAuthError(http.StatusForbidden, EdgeNodeCodeInstanceMissing, "instance is not listed")
	}
	if disabled {
		return nil, edgeNodeAuthError(http.StatusForbidden, EdgeNodeCodeInstanceBlocked, "instance is disabled")
	}
	return &EdgeNodeVerification{NodeName: claims.NodeName, IssuedAt: claims.IssuedAt, ExpiresAt: claims.ExpiresAt}, nil
}

// EdgeNodeSnapshotEntity is one changed row (or, with Deleted, one removed
// row) of a snapshot entity.
type EdgeNodeSnapshotEntity struct {
	Entity   string         `json:"entity"`
	ID       string         `json:"id"`
	Deleted  bool           `json:"deleted,omitempty"`
	Revision int64          `json:"revision"`
	Data     jsonRawMessage `json:"data,omitempty"`
}

type jsonRawMessage = []byte

// EdgeNodeSnapshotResponse is the incremental snapshot answer. Cursor is the
// revision the worker sends as `since` on its next call; only rows whose
// revision is greater are returned. Items carry sealed upstream/token
// credentials (SESSION_SECRET-derived key) in addition to TLS.
type EdgeNodeSnapshotResponse struct {
	Cursor int64                    `json:"cursor"`
	Entity string                   `json:"entity"`
	Items  []EdgeNodeSnapshotEntity `json:"items"`
}

type edgeNodeTokenRow struct {
	ID                 int    `json:"id"`
	UserID             int    `json:"user_id"`
	KeySealed          string `json:"key_sealed"`
	KeyHash            string `json:"key_hash"`
	Status             int    `json:"status"`
	Name               string `json:"name"`
	ExpiredTime        int64  `json:"expired_time"`
	RemainQuota        int    `json:"remain_quota"`
	UnlimitedQuota     bool   `json:"unlimited_quota"`
	ModelLimitsEnabled bool   `json:"model_limits_enabled"`
	ModelLimits        string `json:"model_limits"`
	AllowIPs           string `json:"allow_ips"`
	UsedQuota          int    `json:"used_quota"`
	Group              string `json:"group"`
	CrossGroupRetry    bool   `json:"cross_group_retry"`
	AutoGroups         string `json:"auto_groups"`
}

type edgeNodeUserRow struct {
	ID        int    `json:"id"`
	Username  string `json:"username"`
	Role      int    `json:"role"`
	Status    int    `json:"status"`
	Quota     int    `json:"quota"`
	UsedQuota int    `json:"used_quota"`
	Group     string `json:"group"`
}

type edgeNodeChannelKeyRow struct {
	EntryID        int64  `json:"entry_id"`
	Position       int    `json:"position"`
	Name           string `json:"name"`
	Revision       int64  `json:"revision"`
	Protocol       string `json:"upstream_protocol"`
	MaxConc        *int   `json:"max_concurrent_requests"`
	KeyFingerprint string `json:"key_fingerprint"`
	KeySealed      string `json:"key_sealed"`
}

type edgeNodeChannelRow struct {
	ID             int                     `json:"id"`
	Type           int                     `json:"type"`
	Status         int                     `json:"status"`
	Name           string                  `json:"name"`
	Weight         uint                    `json:"weight"`
	BaseURL        string                  `json:"base_url"`
	Models         string                  `json:"models"`
	Group          string                  `json:"group"`
	ModelMapping   string                  `json:"model_mapping"`
	Priority       int64                   `json:"priority"`
	Setting        string                  `json:"setting"`
	OtherSettings  string                  `json:"other_settings"`
	HeaderOverride string                  `json:"header_override"`
	ParamOverride  string                  `json:"param_override"`
	Tag            string                  `json:"tag"`
	KeyEntries     []edgeNodeChannelKeyRow `json:"key_entries"`
	// Unlimited is true when this channel has no positive shared limit and
	// every Key is unlimited: a worker then never calls a lease for it.
	Unlimited bool `json:"unlimited"`
}

// EdgeNodeSnapshot builds the incremental snapshot for one node and entity.
// Detection is content-hash based: each published row stores the hash of its
// payload; a row whose current hash differs is re-published under the next
// cursor revision, a row that disappeared is published as a deletion. Rows
// whose revision is not greater than the worker's `since` cursor are omitted.
func EdgeNodeSnapshot(ctx context.Context, nodeName, entity string, since int64) (*EdgeNodeSnapshotResponse, error) {
	if entity != model.EdgeNodeEntityToken && entity != model.EdgeNodeEntityUser && entity != model.EdgeNodeEntityChannel {
		return nil, newEdgeNodeError(http.StatusBadRequest, "edge_snapshot_entity_invalid", "unknown snapshot entity")
	}
	response := &EdgeNodeSnapshotResponse{Entity: entity, Items: []EdgeNodeSnapshotEntity{}}
	changed := make([]EdgeNodeSnapshotEntity, 0)
	var changedItems []model.EdgeNodeSyncItem
	var deletedIDs []string
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		state, err := model.EnsureEdgeNodeSyncStateTx(tx, nodeName)
		if err != nil {
			return err
		}
		response.Cursor = state.Revision
		stored, err := model.ListEdgeNodeSyncItems(tx, nodeName, entity)
		if err != nil {
			return err
		}
		current, err := edgeNodeCurrentRows(ctx, tx, entity)
		if err != nil {
			return err
		}
		seen := make(map[string]struct{}, len(current))
		for id, payload := range current {
			seen[id] = struct{}{}
			hash := sha256.Sum256(payload.HashSource)
			hashText := hex.EncodeToString(hash[:])
			if prior, ok := stored[id]; ok && prior.Hash == hashText {
				continue
			}
			changed = append(changed, EdgeNodeSnapshotEntity{Entity: entity, ID: id, Data: payload.Data})
			changedItems = append(changedItems, model.EdgeNodeSyncItem{NodeName: nodeName, Entity: entity, ItemID: id, Hash: hashText})
		}
		for id := range stored {
			if _, ok := seen[id]; ok {
				continue
			}
			deletedIDs = append(deletedIDs, id)
			changed = append(changed, EdgeNodeSnapshotEntity{Entity: entity, ID: id, Deleted: true})
		}
		if len(changed) == 0 {
			return nil
		}
		revision, err := model.AdvanceEdgeNodeSyncRevision(tx, nodeName)
		if err != nil {
			return err
		}
		for index := range changed {
			changed[index].Revision = revision
		}
		for index := range changedItems {
			changedItems[index].Revision = revision
			if err := model.UpsertEdgeNodeSyncItem(tx, changedItems[index]); err != nil {
				return err
			}
		}
		for _, id := range deletedIDs {
			if err := model.DeleteEdgeNodeSyncItem(tx, nodeName, entity, id); err != nil {
				return err
			}
		}
		response.Cursor = revision
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, item := range changed {
		if item.Revision > since {
			response.Items = append(response.Items, item)
		}
	}
	return response, nil
}

// edgeNodeRowPayload is one entity row ready to publish plus the stable
// content used to decide whether it changed. The sealed credentials use a
// fresh nonce per publish, so the change hash is computed over a copy whose
// sealed fields are replaced by the credential fingerprint (sha256 of the
// plaintext): unchanged rows hash identically across syncs.
type edgeNodeRowPayload struct {
	Data       []byte
	HashSource []byte
}

// edgeNodeCurrentRows returns canonical JSON payloads keyed by stable item ID
// for one entity at the current database state.
func edgeNodeCurrentRows(ctx context.Context, tx *gorm.DB, entity string) (map[string]edgeNodeRowPayload, error) {
	rows := make(map[string]edgeNodeRowPayload)
	switch entity {
	case model.EdgeNodeEntityToken:
		var tokens []model.Token
		if err := tx.WithContext(ctx).Unscoped().Find(&tokens).Error; err != nil {
			return nil, err
		}
		for _, token := range tokens {
			if token.DeletedAt.Valid {
				continue
			}
			purpose := common.EdgeNodeChannelKeyPurpose(-1, token.Id)
			sealed, err := common.SealEdgeNodeSnapshotSecret(token.Key, purpose)
			if err != nil {
				return nil, err
			}
			keyHash := sha256.Sum256([]byte(token.Key))
			allowIPs := ""
			if token.AllowIps != nil {
				allowIPs = *token.AllowIps
			}
			row := edgeNodeTokenRow{
				ID: token.Id, UserID: token.UserId, KeySealed: sealed, KeyHash: hex.EncodeToString(keyHash[:]),
				Status: token.Status, Name: token.Name, ExpiredTime: token.ExpiredTime, RemainQuota: token.RemainQuota,
				UnlimitedQuota: token.UnlimitedQuota, ModelLimitsEnabled: token.ModelLimitsEnabled, ModelLimits: token.ModelLimits,
				AllowIPs: allowIPs, UsedQuota: token.UsedQuota, Group: token.Group, CrossGroupRetry: token.CrossGroupRetry,
				AutoGroups: token.AutoGroups,
			}
			payload, err := common.Marshal(row)
			if err != nil {
				return nil, err
			}
			hashRow := row
			hashRow.KeySealed = row.KeyHash
			hashSource, err := common.Marshal(hashRow)
			if err != nil {
				return nil, err
			}
			rows[itoa(token.Id)] = edgeNodeRowPayload{Data: payload, HashSource: hashSource}
		}
	case model.EdgeNodeEntityUser:
		var users []model.User
		if err := tx.WithContext(ctx).Select("id", "username", "role", "status", "quota", "used_quota", "group").Find(&users).Error; err != nil {
			return nil, err
		}
		for _, user := range users {
			row := edgeNodeUserRow{ID: user.Id, Username: user.Username, Role: user.Role, Status: user.Status, Quota: user.Quota, UsedQuota: user.UsedQuota, Group: user.Group}
			payload, err := common.Marshal(row)
			if err != nil {
				return nil, err
			}
			rows[itoa(user.Id)] = edgeNodeRowPayload{Data: payload, HashSource: payload}
		}
	case model.EdgeNodeEntityChannel:
		var channels []model.Channel
		if err := tx.WithContext(ctx).Find(&channels).Error; err != nil {
			return nil, err
		}
		for index := range channels {
			row, err := buildEdgeNodeChannelRow(&channels[index])
			if err != nil {
				return nil, err
			}
			payload, err := common.Marshal(row)
			if err != nil {
				return nil, err
			}
			hashRow := row
			hashRow.KeyEntries = append([]edgeNodeChannelKeyRow(nil), row.KeyEntries...)
			for index := range hashRow.KeyEntries {
				hashRow.KeyEntries[index].KeySealed = hashRow.KeyEntries[index].KeyFingerprint
			}
			hashSource, err := common.Marshal(hashRow)
			if err != nil {
				return nil, err
			}
			rows[itoa(channels[index].Id)] = edgeNodeRowPayload{Data: payload, HashSource: hashSource}
		}
	}
	return rows, nil
}

func buildEdgeNodeChannelRow(channel *model.Channel) (edgeNodeChannelRow, error) {
	row := edgeNodeChannelRow{
		ID: channel.Id, Type: channel.Type, Status: channel.Status, Name: channel.Name,
		Weight: uint(channel.GetWeight()), BaseURL: channel.GetBaseURL(), Models: channel.Models,
		Group: channel.Group, ModelMapping: channel.GetModelMapping(), Priority: channel.GetPriority(),
		OtherSettings: channel.OtherSettings,
	}
	if channel.Setting != nil {
		row.Setting = *channel.Setting
	}
	if channel.HeaderOverride != nil {
		row.HeaderOverride = *channel.HeaderOverride
	}
	if channel.ParamOverride != nil {
		row.ParamOverride = *channel.ParamOverride
	}
	if channel.Tag != nil {
		row.Tag = *channel.Tag
	}
	settings := channel.GetSetting()
	sharedLimited := settings.MaxConcurrentRequests != nil && *settings.MaxConcurrentRequests > 0
	keys := channel.GetKeys()
	row.KeyEntries = make([]edgeNodeChannelKeyRow, 0, len(keys))
	unlimited := !sharedLimited
	for position, key := range keys {
		entry := edgeNodeChannelKeyRow{Position: position, Protocol: dto.ChannelUpstreamProtocolInherit}
		if allocation, ok := channel.ChannelAllocationByPosition(position); ok {
			entry.EntryID = allocation.EntryID
			entry.Name = allocation.Name
			entry.Revision = allocation.Revision
			entry.Protocol = allocation.UpstreamProtocol
			entry.MaxConc = allocation.MaxConcurrentRequests
		}
		// A Key without its own positive limit inherits the shared channel
		// pool; an explicit zero is its own unlimited pool.
		if entry.MaxConc == nil {
			if sharedLimited {
				unlimited = false
			}
		} else if *entry.MaxConc > 0 {
			unlimited = false
		}
		sealed, err := common.SealEdgeNodeSnapshotSecret(key, common.EdgeNodeChannelKeyPurpose(channel.Id, position))
		if err != nil {
			return row, err
		}
		fingerprint := sha256.Sum256([]byte(key))
		entry.KeyFingerprint = hex.EncodeToString(fingerprint[:])
		entry.KeySealed = sealed
		row.KeyEntries = append(row.KeyEntries, entry)
	}
	row.Unlimited = unlimited
	return row, nil
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var digits [20]byte
	index := len(digits)
	for value > 0 {
		index--
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		index--
		digits[index] = '-'
	}
	return string(digits[index:])
}

// ---- Edge-node concurrency leases ----

// edgeNodeLease is one server-held limited-pool lease. A worker that stops
// renewing loses it after edgeNodeLeaseTTL; the slot is then released.
type edgeNodeLease struct {
	id         string
	nodeName   string
	lease      *ChannelCapacityLease
	allocation model.ChannelAllocation
	expiresAt  time.Time
	timer      *time.Timer
}

const edgeNodeLeaseTTL = 45 * time.Second

var edgeNodeLeases = struct {
	sync.Mutex
	byID map[string]*edgeNodeLease
}{byID: make(map[string]*edgeNodeLease)}

// resetEdgeNodeLeasesForTest releases and clears all server-side edge leases.
func resetEdgeNodeLeasesForTest() {
	edgeNodeLeases.Lock()
	leases := make([]*edgeNodeLease, 0, len(edgeNodeLeases.byID))
	for id, entry := range edgeNodeLeases.byID {
		leases = append(leases, entry)
		delete(edgeNodeLeases.byID, id)
	}
	edgeNodeLeases.Unlock()
	for _, entry := range leases {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		entry.lease.Release()
	}
}

// EdgeNodeLease is the answer to a limited-pool acquire: a handle the worker
// renews while the request is alive and releases when it ends.
type EdgeNodeLease struct {
	LeaseID   string `json:"lease_id"`
	ExpiresAt int64  `json:"expires_at"`
	EntryID   int64  `json:"entry_id"`
}

// EdgeNodeLeaseAcquire takes one slot in a limited pool on behalf of a node.
// Unlimited pools never reach this call: the worker reads `unlimited` from its
// snapshot and admits locally with zero cross-region round trips. A new
// attempt for an unlimited allocation is refused here as a protocol error.
func EdgeNodeLeaseAcquire(ctx context.Context, nodeName string, allocation model.ChannelAllocation) (*EdgeNodeLease, error) {
	if allocation.ChannelID <= 0 || allocation.EntryID <= 0 {
		return nil, newEdgeNodeError(http.StatusBadRequest, "edge_lease_allocation_invalid", "invalid allocation")
	}
	if allocation.MaxConcurrentRequests != nil && *allocation.MaxConcurrentRequests <= 0 {
		// Explicit zero: unlimited Key pool, never leased.
		return nil, newEdgeNodeError(http.StatusBadRequest, "edge_lease_unlimited", "unlimited pools do not take leases")
	}
	lease, apiErr := AcquireAllocationChannelCapacity(context.WithoutCancel(ctx), allocation)
	if apiErr != nil {
		switch apiErr.GetErrorCode() {
		case types.ErrorCodeChannelCapacitySaturated:
			return nil, newEdgeNodeError(http.StatusTooManyRequests, "edge_lease_saturated", "pool is saturated")
		case types.ErrorCodeChannelCapacityUnavailable:
			return nil, newEdgeNodeError(http.StatusServiceUnavailable, "edge_lease_unavailable", "lease coordinator unavailable")
		case types.ErrorCodeChannelKeyScopeUnsatisfied:
			return nil, newEdgeNodeError(http.StatusConflict, "edge_lease_refused", apiErr.Error())
		default:
			return nil, newEdgeNodeError(http.StatusBadRequest, "edge_lease_refused", apiErr.Error())
		}
	}
	if lease == nil {
		return nil, newEdgeNodeError(http.StatusServiceUnavailable, "edge_lease_unavailable", "lease was not granted")
	}
	id := common.GetUUID()
	entry := &edgeNodeLease{id: id, nodeName: nodeName, lease: lease, allocation: allocation, expiresAt: time.Now().Add(edgeNodeLeaseTTL)}
	edgeNodeLeases.Lock()
	edgeNodeLeases.byID[id] = entry
	edgeNodeLeases.Unlock()
	entry.timer = time.AfterFunc(edgeNodeLeaseTTL, func() { expireEdgeNodeLease(id) })
	return &EdgeNodeLease{LeaseID: id, ExpiresAt: entry.expiresAt.Unix(), EntryID: allocation.EntryID}, nil
}

func expireEdgeNodeLease(id string) {
	edgeNodeLeases.Lock()
	entry, ok := edgeNodeLeases.byID[id]
	if ok && time.Now().Before(entry.expiresAt) {
		// Renewed concurrently: re-arm for the remaining time.
		entry.timer = time.AfterFunc(time.Until(entry.expiresAt), func() { expireEdgeNodeLease(id) })
		edgeNodeLeases.Unlock()
		return
	}
	if ok {
		delete(edgeNodeLeases.byID, id)
	}
	edgeNodeLeases.Unlock()
	if ok {
		entry.lease.Release()
	}
}

func lookupEdgeNodeLease(nodeName, leaseID string) (*edgeNodeLease, error) {
	edgeNodeLeases.Lock()
	defer edgeNodeLeases.Unlock()
	entry, ok := edgeNodeLeases.byID[leaseID]
	if !ok {
		return nil, newEdgeNodeError(http.StatusNotFound, "edge_lease_missing", "lease is missing or expired")
	}
	if entry.nodeName != nodeName {
		return nil, newEdgeNodeError(http.StatusForbidden, EdgeNodeCodeScopeMismatch, "lease belongs to another instance")
	}
	return entry, nil
}

// EdgeNodeLeaseRenew extends a live lease. A lease whose pool was lost (the
// underlying coordinator refused renewal) reports unavailable so the worker
// fails closed for that request.
func EdgeNodeLeaseRenew(nodeName, leaseID string) (*EdgeNodeLease, error) {
	entry, err := lookupEdgeNodeLease(nodeName, leaseID)
	if err != nil {
		return nil, err
	}
	if leaseErr := entry.lease.Err(); leaseErr != nil {
		edgeNodeLeases.Lock()
		if current, ok := edgeNodeLeases.byID[leaseID]; ok && current == entry {
			delete(edgeNodeLeases.byID, leaseID)
		}
		edgeNodeLeases.Unlock()
		return nil, newEdgeNodeError(http.StatusServiceUnavailable, "edge_lease_unavailable", "lease was lost: "+leaseErr.Error())
	}
	edgeNodeLeases.Lock()
	entry.expiresAt = time.Now().Add(edgeNodeLeaseTTL)
	expiresAt := entry.expiresAt.Unix()
	edgeNodeLeases.Unlock()
	return &EdgeNodeLease{LeaseID: leaseID, ExpiresAt: expiresAt, EntryID: entry.allocation.EntryID}, nil
}

// EdgeNodeLeaseRelease returns the slot immediately when a request ends. A
// repeated release is an idempotent success (the lease is already gone).
func EdgeNodeLeaseRelease(nodeName, leaseID string) error {
	edgeNodeLeases.Lock()
	entry, ok := edgeNodeLeases.byID[leaseID]
	if ok && entry.nodeName != nodeName {
		edgeNodeLeases.Unlock()
		return newEdgeNodeError(http.StatusForbidden, EdgeNodeCodeScopeMismatch, "lease belongs to another instance")
	}
	if ok {
		delete(edgeNodeLeases.byID, leaseID)
	}
	edgeNodeLeases.Unlock()
	if ok {
		entry.lease.Release()
	}
	return nil
}

// ---- Edge-node usage ingest ----

// EdgeNodeIngestResult summarizes one batch replay.
type EdgeNodeIngestResult struct {
	Applied    int      `json:"applied"`
	Duplicates int      `json:"duplicates"`
	Rejected   []string `json:"rejected,omitempty"`
}

// EdgeNodeIngest applies a batch of usage records idempotently by request_id.
// The worker replays its local queue in order; a record already in the ledger
// is counted as a duplicate and not charged again.
func EdgeNodeIngest(nodeName string, records []model.EdgeNodeUsageInput) (*EdgeNodeIngestResult, error) {
	result := &EdgeNodeIngestResult{}
	for _, record := range records {
		record.NodeName = nodeName
		if record.RequestId == "" {
			result.Rejected = append(result.Rejected, record.RequestId)
			continue
		}
		duplicate, err := model.ApplyEdgeNodeUsage(record)
		if err != nil {
			if errors.Is(err, model.ErrEdgeNodeIngestInvalid) {
				result.Rejected = append(result.Rejected, record.RequestId)
				continue
			}
			return result, err
		}
		if duplicate {
			result.Duplicates++
		} else {
			result.Applied++
		}
	}
	return result, nil
}

// EdgeNodeAllocationForChannel resolves the current allocation for one channel
// key so the node API can verify a lease request against the live snapshot.
func EdgeNodeAllocationForChannel(ctx context.Context, channelID int, entryID int64) (model.ChannelAllocation, bool) {
	channel, err := model.GetChannelById(channelID, true)
	if err != nil || channel == nil {
		return model.ChannelAllocation{}, false
	}
	for position := range channel.KeyEntryIDs {
		allocation, ok := channel.ChannelAllocationByPosition(position)
		if ok && allocation.EntryID == entryID {
			return allocation, true
		}
	}
	return model.ChannelAllocation{}, false
}

// edgeNodeSupportedEntities lists the snapshot entities in a stable order.
var edgeNodeSupportedEntities = []string{model.EdgeNodeEntityToken, model.EdgeNodeEntityUser, model.EdgeNodeEntityChannel}

// EdgeNodeEntitySupported reports whether the given snapshot entity exists.
func EdgeNodeEntitySupported(entity string) bool {
	return slices.Contains(edgeNodeSupportedEntities, entity)
}
