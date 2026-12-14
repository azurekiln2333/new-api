package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetInstanceDNS(c *gin.Context) {
	settings, err := model.ReadInstanceDNS(c.Request.Context())
	if err != nil {
		common.ApiErrorT(c, "Failed to load settings")
		return
	}
	common.ApiSuccess(c, settings)
}

// Bind the proof to the exact bytes sent by the browser. A verification
// request carries only a digest, never a provider credential.
func requireInstanceDNSProof(c *gin.Context, scope string, request any) *model.AuthFlowAuthorization {
	if c.ContentType() != "application/json" || c.GetBool("use_access_token") {
		c.AbortWithStatus(http.StatusForbidden)
		return nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16384))
	defer clear(raw)
	if err != nil || common.GetJsonType(raw) != "object" || common.Unmarshal(raw, request) != nil {
		common.ApiErrorT(c, "Invalid request")
		return nil
	}
	digest := sha256.New()
	if scope == service.VerificationScopeInstanceDNSRotation {
		digest.Write([]byte(c.Param("node_name") + "\n"))
	}
	digest.Write(raw)
	binding, err := common.Marshal(map[string]string{"digest": hex.EncodeToString(digest.Sum(nil))})
	if err != nil {
		common.ApiErrorT(c, "Operation failed")
		return nil
	}
	return middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: scope, Context: binding})
}

func UpdateInstanceDNS(c *gin.Context) {
	var input service.InstanceDNSInput
	auth := requireInstanceDNSProof(c, service.VerificationScopeInstanceDNSUpdate, &input)
	if auth == nil {
		return
	}
	settings, err := input.Settings()
	if err != nil {
		common.ApiErrorT(c, "Invalid request")
		return
	}
	draft := buildAuditDraft(snapshotAuditActor(c), auth.Scope, map[string]any{
		"enabled": settings.Enabled, "zone_id": settings.ZoneID, "record_name": settings.RecordName,
		"probe_mode": settings.ProbeMode, "port": settings.Port, "unbind": input.Unbind,
		"access_updated": input.Token != nil,
	})
	saved, err := model.SaveInstanceDNS(c.Request.Context(), settings, input.Unbind, auth, draft)
	if err != nil {
		common.ApiErrorT(c, "Operation failed")
		return
	}
	markAuditLogged(c)
	if saved.Enabled {
		service.EnqueueSystemTask(service.InstanceDNSTaskType, nil)
	}
	common.ApiSuccess(c, saved)
}

func TestInstanceDNSConnection(c *gin.Context) {
	var input service.InstanceDNSInput
	auth := requireInstanceDNSProof(c, service.VerificationScopeInstanceDNSTest, &input)
	if auth == nil {
		return
	}
	settings, err := input.Settings()
	if err != nil || input.Unbind {
		common.ApiErrorT(c, "Invalid request")
		return
	}
	if service.CheckInstanceDNS(c.Request.Context(), settings) != nil {
		common.ApiErrorT(c, "Connection failed")
		return
	}
	common.ApiSuccess(c, true)
}

func SetInstanceRotation(c *gin.Context) {
	var input struct {
		ManualOut *bool  `json:"manual_out"`
		Revision  string `json:"revision"`
		Version   *int64 `json:"version"`
	}
	auth := requireInstanceDNSProof(c, service.VerificationScopeInstanceDNSRotation, &input)
	if auth == nil {
		return
	}
	if input.ManualOut == nil || input.Version == nil || *input.Version < 0 || input.Revision == "" {
		common.ApiErrorT(c, "Invalid request")
		return
	}
	node := c.Param("node_name")
	draft := buildAuditDraft(snapshotAuditActor(c), auth.Scope, map[string]any{"node_name": node, "manual_out": *input.ManualOut})
	rotation, err := model.SetInstanceManualOut(c.Request.Context(), node, input.Revision, *input.Version, *input.ManualOut, auth, draft)
	if err != nil {
		common.ApiErrorT(c, "Operation failed")
		return
	}
	markAuditLogged(c)
	service.EnqueueSystemTask(service.InstanceDNSTaskType, nil)
	common.ApiSuccess(c, rotation)
}
