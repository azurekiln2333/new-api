package controller

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type nodeUpdateRequest struct {
	Mode  string   `json:"mode"`
	Nodes []string `json:"nodes"`
}

// NodeUpdateTargets lists the instances with their manual updater capability
// and online state. It never returns an updater endpoint or token.
func NodeUpdateTargets(c *gin.Context) {
	instances, err := model.ListSystemInstances()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"nodes": service.DescribeNodeUpdateTargets(instances, common.GetTimestamp()),
		"self":  common.NodeName,
	})
}

// NodeUpdateStatus returns the newest node update task and its decoded state.
func NodeUpdateStatus(c *gin.Context) {
	task, err := model.GetLatestSystemTask(service.NodeUpdateTaskType)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if task == nil {
		common.ApiSuccess(c, nil)
		return
	}
	response := task.ToResponse()
	response.State = service.DecodeNodeUpdateState(task)
	common.ApiSuccess(c, response)
}

func requireNodeUpdateProof(c *gin.Context, request *nodeUpdateRequest) *model.AuthFlowAuthorization {
	if c.ContentType() != "application/json" || c.GetBool("use_access_token") {
		c.AbortWithStatus(http.StatusForbidden)
		return nil
	}
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok || identity.SessionID == "" || c.GetInt("role") != common.RoleRootUser || identity.UserID != c.GetInt("id") {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("A dashboard login session is required"))
		return nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16384))
	defer clear(raw)
	if err != nil || common.GetJsonType(raw) != "object" || common.Unmarshal(raw, request) != nil {
		common.ApiErrorT(c, "Invalid request")
		return nil
	}
	request.Mode = strings.ToLower(strings.TrimSpace(request.Mode))
	nodes, ok := service.NormalizeNodeUpdateTargets(request.Nodes)
	if !ok {
		common.ApiErrorT(c, "Invalid request")
		return nil
	}
	request.Nodes = nodes
	context, err := common.Marshal(service.NodeUpdateContext{Mode: request.Mode, Nodes: request.Nodes})
	if err != nil {
		common.ApiErrorT(c, "Operation failed")
		return nil
	}
	return middleware.RequireSecurityProof(c, service.VerificationOperation{
		Scope: service.VerificationScopeNodeUpdate, Context: context,
	})
}

// TriggerNodeUpdate starts the manual multi-node update. The proof commits
// before target state is validated so a failed request never restores it.
func TriggerNodeUpdate(c *gin.Context) {
	var request nodeUpdateRequest
	auth := requireNodeUpdateProof(c, &request)
	if auth == nil {
		return
	}
	instances, err := model.ListSystemInstances()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	targets, err := service.ValidateNodeUpdateTargets(instances, common.GetTimestamp(), request.Mode, request.Nodes)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage(err.Error()))
		return
	}
	task, err := service.StartNodeUpdateTask(request.Mode, targets, common.NodeName)
	if err != nil {
		if errors.Is(err, service.ErrNodeUpdateAlreadyRunning) {
			common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage(err.Error()))
			return
		}
		common.ApiError(c, err)
		return
	}
	auditParams := map[string]any{
		"task_id": task.TaskID,
		"mode":    request.Mode,
		"nodes":   targets,
	}
	if _, err := model.RecordManagementAuditDurable(c.Request.Context(), buildAuditDraft(snapshotAuditActor(c), service.VerificationScopeNodeUpdate, auditParams)); err != nil {
		common.ApiErrorT(c, "Operation failed")
		return
	}
	markAuditLogged(c)
	response := task.ToResponse()
	response.State = service.DecodeNodeUpdateState(task)
	common.ApiSuccess(c, response)
}
