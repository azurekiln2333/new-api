package controller

import (
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

func ListSystemInstances(c *gin.Context) {
	instances, err := model.ListSystemInstances()
	if err != nil {
		common.ApiError(c, err)
		return
	}

	settings, states, err := model.InstanceDNSOverview(c.Request.Context())
	if err != nil {
		common.ApiErrorT(c, "Failed to load settings")
		return
	}
	now := common.GetTimestamp()
	responses := make([]model.SystemInstanceResponse, 0, len(instances))
	for _, instance := range instances {
		view := instance.ToResponse(now)
		view.Rotation = settings.Rotation(instance.NodeName, states[instance.NodeName])
		responses = append(responses, view)
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    responses,
	})
}

// SecretBoxStatusResponse summarizes which live nodes use the current key.
type SecretBoxStatusResponse struct {
	Configured bool     `json:"configured"`
	Mismatched []string `json:"mismatched_nodes"`
	Unreported []string `json:"unreported_nodes"`
}

// GetSecretBoxStatus returns only whether live nodes agree with this node's
// encryption key. Fingerprints and key material are not returned.
func GetSecretBoxStatus(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	keys, err := common.SecretBoxKeyFingerprints()
	if errors.Is(err, common.ErrSecretBoxUnconfigured) {
		common.ApiSuccess(c, SecretBoxStatusResponse{
			Mismatched: []string{}, Unreported: []string{},
		})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	status, err := service.GetSecretBoxNodeStatus(keys.Current, common.GetTimestamp())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, SecretBoxStatusResponse{
		Configured: true,
		Mismatched: status.Mismatched,
		Unreported: status.Unreported,
	})
}

// GetNodeSync answers whether each node runs the latest revision of every
// sync topic.
func GetNodeSync(c *gin.Context) {
	status, err := service.GetNodeSyncStatus()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, status)
}

func DeleteStaleSystemInstances(c *gin.Context) {
	deletedCount, err := model.DeleteStaleSystemInstances(common.GetTimestamp())
	if err != nil {
		common.ApiError(c, err)
		return
	}

	common.ApiSuccess(c, gin.H{
		"deleted_count": deletedCount,
	})
}

func DeleteStaleSystemInstance(c *gin.Context) {
	nodeName := c.Param("node_name")
	if strings.TrimSpace(nodeName) == "" {
		common.ApiErrorMsg(c, "node name is required")
		return
	}

	deleted, err := model.DeleteStaleSystemInstance(nodeName, common.GetTimestamp())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !deleted {
		common.ApiErrorMsg(c, "instance is not stale or no longer exists")
		return
	}

	common.ApiSuccess(c, gin.H{
		"deleted_count": 1,
	})
}

func GetInstanceHealth(c *gin.Context) {
	values := c.Request.Header.Values("X-Instance-Challenge")
	if len(values) != 1 || len(values[0]) != 64 {
		c.Status(http.StatusBadRequest)
		return
	}
	challenge, err := hex.DecodeString(values[0])
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	proof, ready := service.InstanceHealthResponse(challenge)
	if !ready {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ready": true, "proof": proof})
}
