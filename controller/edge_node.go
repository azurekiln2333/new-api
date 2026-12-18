package controller

import (
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// edgeNodeLimits bound request bodies on the node API so an unauthenticated
// caller cannot force large allocations.
const (
	edgeNodeHandshakeBodyLimit = 4 << 10
	edgeNodeSnapshotBodyLimit  = 4 << 10
	edgeNodeLeaseBodyLimit     = 4 << 10
	edgeNodeIngestBodyLimit    = 1 << 20
	edgeNodeIngestBatchLimit   = 1000
)

func edgeNodeSetNoStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
}

func edgeNodeError(c *gin.Context, err error) {
	var authErr *service.EdgeNodeAuthError
	if errors.As(err, &authErr) {
		edgeNodeSetNoStore(c)
		c.AbortWithStatusJSON(authErr.Status, gin.H{
			"success": false, "code": authErr.Code, "message": authErr.Text,
		})
		return
	}
	var nodeErr *service.EdgeNodeError
	if errors.As(err, &nodeErr) {
		edgeNodeSetNoStore(c)
		c.AbortWithStatusJSON(nodeErr.Status, gin.H{
			"success": false, "code": nodeErr.Code, "message": nodeErr.Text,
		})
		return
	}
	message := err.Error()
	status := http.StatusInternalServerError
	switch {
	case strings.HasPrefix(message, "invalid") || strings.Contains(message, "unknown snapshot entity") || strings.Contains(message, "limit"):
		status = http.StatusBadRequest
	}
	edgeNodeSetNoStore(c)
	c.AbortWithStatusJSON(status, gin.H{"success": false, "message": message})
}

// EdgeNodeHandshake verifies the one-time SESSION_SECRET HMAC challenge and
// returns a short-lived node token bound to the instance list entry.
//
// Request (JSON):
//
//	{"node_name": "...", "challenge": "<base64 of 32 bytes>", "issued_at": <unix>, "proof": "<base64 of 32 bytes>"}
func EdgeNodeHandshake(c *gin.Context) {
	edgeNodeSetNoStore(c)
	var request struct {
		NodeName  string `json:"node_name"`
		Challenge string `json:"challenge"`
		IssuedAt  int64  `json:"issued_at"`
		Proof     string `json:"proof"`
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, edgeNodeHandshakeBodyLimit+1))
	if err != nil || len(body) > edgeNodeHandshakeBodyLimit {
		edgeNodeError(c, errors.New("invalid handshake body"))
		return
	}
	if err := common.Unmarshal(body, &request); err != nil {
		edgeNodeError(c, errors.New("invalid handshake body"))
		return
	}
	challenge, err := base64.StdEncoding.DecodeString(request.Challenge)
	if err != nil {
		edgeNodeError(c, errors.New("invalid handshake challenge"))
		return
	}
	proof, err := base64.StdEncoding.DecodeString(request.Proof)
	if err != nil {
		edgeNodeError(c, errors.New("invalid handshake proof"))
		return
	}
	token, expiresAt, err := service.EdgeNodeHandshake(challenge, request.IssuedAt, proof, request.NodeName)
	if err != nil {
		edgeNodeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true, "node_name": strings.TrimSpace(request.NodeName),
		"token": token, "expires_at": expiresAt,
	})
}

// edgeNodeAuthenticate extracts and verifies the node token for a node API
// call. On failure it writes the 401/403 answer and returns nil.
func edgeNodeAuthenticate(c *gin.Context) *service.EdgeNodeVerification {
	token := strings.TrimSpace(c.GetHeader(common.EdgeNodeTokenHeader))
	claimedNode := strings.TrimSpace(c.GetHeader("X-Edge-Node-Name"))
	verification, err := service.EdgeNodeAuthenticate(token, claimedNode)
	if err != nil {
		edgeNodeError(c, err)
		return nil
	}
	return verification
}

// EdgeNodeSnapshot serves the incremental token/user/channel snapshot for one
// node. Query: entity=token|user|channel&since=<cursor>. Upstream channel keys
// and token keys are sealed with a SESSION_SECRET-derived key inside the
// response body.
func EdgeNodeSnapshot(c *gin.Context) {
	edgeNodeSetNoStore(c)
	verification := edgeNodeAuthenticate(c)
	if verification == nil {
		return
	}
	entity := strings.TrimSpace(c.Query("entity"))
	if !service.EdgeNodeEntitySupported(entity) {
		edgeNodeError(c, errors.New("invalid snapshot entity"))
		return
	}
	var since int64
	if raw := strings.TrimSpace(c.Query("since")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			edgeNodeError(c, errors.New("invalid snapshot cursor"))
			return
		}
		since = parsed
	}
	snapshot, err := service.EdgeNodeSnapshot(c.Request.Context(), verification.NodeName, entity, since)
	if err != nil {
		edgeNodeError(c, err)
		return
	}
	c.JSON(http.StatusOK, snapshot)
}

// EdgeNodeLeaseAcquire takes one limited-pool slot. Unlimited pools never call
// this endpoint (the worker admits them locally).
func EdgeNodeLeaseAcquire(c *gin.Context) {
	edgeNodeSetNoStore(c)
	verification := edgeNodeAuthenticate(c)
	if verification == nil {
		return
	}
	var request struct {
		ChannelID int    `json:"channel_id"`
		EntryID   string `json:"entry_id"`
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, edgeNodeLeaseBodyLimit+1))
	if err != nil || len(body) > edgeNodeLeaseBodyLimit {
		edgeNodeError(c, errors.New("invalid lease body"))
		return
	}
	if err := common.Unmarshal(body, &request); err != nil {
		edgeNodeError(c, errors.New("invalid lease body"))
		return
	}
	entryID, err := strconv.ParseInt(request.EntryID, 10, 64)
	if err != nil || entryID <= 0 || request.ChannelID <= 0 {
		edgeNodeError(c, errors.New("invalid lease allocation"))
		return
	}
	allocation, ok := service.EdgeNodeAllocationForChannel(c.Request.Context(), request.ChannelID, entryID)
	if !ok {
		edgeNodeError(c, errors.New("invalid lease allocation"))
		return
	}
	if allocation.MaxConcurrentRequests == nil && !edgeNodeChannelSharedLimited(allocation.ChannelID) {
		edgeNodeError(c, errors.New("invalid lease: unlimited pool must be admitted locally"))
		return
	}
	lease, err := service.EdgeNodeLeaseAcquire(c.Request.Context(), verification.NodeName, allocation)
	if err != nil {
		edgeNodeError(c, err)
		return
	}
	c.JSON(http.StatusOK, lease)
}

// edgeNodeChannelSharedLimited reports whether the channel has a positive
// shared concurrency limit (so a Key without an override limit is limited).
func edgeNodeChannelSharedLimited(channelID int) bool {
	channel, err := model.GetChannelById(channelID, false)
	if err != nil || channel == nil {
		return false
	}
	settings := channel.GetSetting()
	return settings.MaxConcurrentRequests != nil && *settings.MaxConcurrentRequests > 0
}

func EdgeNodeLeaseRenew(c *gin.Context) {
	edgeNodeSetNoStore(c)
	verification := edgeNodeAuthenticate(c)
	if verification == nil {
		return
	}
	leaseID := strings.TrimSpace(c.Param("lease_id"))
	if leaseID == "" {
		edgeNodeError(c, errors.New("invalid lease id"))
		return
	}
	lease, err := service.EdgeNodeLeaseRenew(verification.NodeName, leaseID)
	if err != nil {
		edgeNodeError(c, err)
		return
	}
	c.JSON(http.StatusOK, lease)
}

func EdgeNodeLeaseRelease(c *gin.Context) {
	edgeNodeSetNoStore(c)
	verification := edgeNodeAuthenticate(c)
	if verification == nil {
		return
	}
	leaseID := strings.TrimSpace(c.Param("lease_id"))
	if leaseID == "" {
		edgeNodeError(c, errors.New("invalid lease id"))
		return
	}
	if err := service.EdgeNodeLeaseRelease(verification.NodeName, leaseID); err != nil {
		edgeNodeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// edgeNodeIngestRecord is the wire form of one settled usage record. The
// request_id is the idempotency key: replaying the same record charges once.
type edgeNodeIngestRecord struct {
	RequestId        string `json:"request_id"`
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

// EdgeNodeUsageIngest applies a replayed batch of settled usage records
// idempotently by request_id.
func EdgeNodeUsageIngest(c *gin.Context) {
	edgeNodeSetNoStore(c)
	verification := edgeNodeAuthenticate(c)
	if verification == nil {
		return
	}
	var request struct {
		Records []edgeNodeIngestRecord `json:"records"`
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, edgeNodeIngestBodyLimit+1))
	if err != nil || len(body) > edgeNodeIngestBodyLimit {
		edgeNodeError(c, errors.New("invalid ingest body"))
		return
	}
	if err := common.Unmarshal(body, &request); err != nil {
		edgeNodeError(c, errors.New("invalid ingest body"))
		return
	}
	if len(request.Records) == 0 {
		edgeNodeError(c, errors.New("invalid ingest batch: empty"))
		return
	}
	if len(request.Records) > edgeNodeIngestBatchLimit {
		edgeNodeError(c, errors.New("invalid ingest batch: limit exceeded"))
		return
	}
	records := make([]model.EdgeNodeUsageInput, 0, len(request.Records))
	for _, record := range request.Records {
		if len(record.RequestId) > 64 {
			edgeNodeError(c, errors.New("invalid ingest record: request_id too long"))
			return
		}
		records = append(records, model.EdgeNodeUsageInput{
			RequestId: record.RequestId, UserId: record.UserId, TokenId: record.TokenId, Quota: record.Quota,
			Username: record.Username, TokenName: record.TokenName, ModelName: record.ModelName,
			ChannelId: record.ChannelId, PromptTokens: record.PromptTokens, CompletionTokens: record.CompletionTokens,
			UseTimeSeconds: record.UseTimeSeconds, IsStream: record.IsStream, Group: record.Group,
			Content: record.Content, Other: record.Other,
		})
	}
	result, err := service.EdgeNodeIngest(verification.NodeName, records)
	if err != nil {
		edgeNodeError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

// SetEdgeNodeInstanceDisabled is the root-only admin action that revokes every
// edge-node token of one listed instance immediately. The next node API call
// reads the instance row and is refused with 403.
func SetEdgeNodeInstanceDisabled(c *gin.Context) {
	var request struct {
		Disabled bool `json:"disabled"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorMsg(c, "invalid request")
		return
	}
	nodeName := strings.TrimSpace(c.Param("node_name"))
	if nodeName == "" {
		common.ApiErrorMsg(c, "node_name is required")
		return
	}
	found, err := model.SetSystemInstanceDisabled(nodeName, request.Disabled)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !found {
		common.ApiErrorMsg(c, "instance not found")
		return
	}
	common.ApiSuccess(c, gin.H{"node_name": nodeName, "disabled": request.Disabled})
}
