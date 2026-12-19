package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/lmfp"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// GetPublicModelFingerprints serves the anonymized per-group fingerprint
// indicator. The request carries one exact concrete group; an inaccessible or
// unknown group is rejected and never widened. No channel identity, key
// provenance, mapping, upstream model, mismatch verdict or run locator enters
// the response.
func GetPublicModelFingerprints(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	group := strings.TrimSpace(c.Query("group"))
	modelName := strings.TrimSpace(c.Query("model"))
	if len(modelName) > 1024 || strings.ContainsRune(modelName, '\x00') {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("Invalid parameters"))
		return
	}
	if group == "" || group == "all" || group == "auto" {
		// No concrete selected group: report nothing rather than guessing one.
		common.ApiSuccess(c, gin.H{"items": []model.PublicModelFingerprint{}})
		return
	}
	userGroup := ""
	if userID, exists := c.Get("id"); exists {
		if id, ok := userID.(int); ok && id > 0 {
			if cache, err := model.GetUserCache(id); err == nil && cache != nil {
				userGroup = cache.Group
			}
		}
	}
	if !service.IsUserSelectableGroup(userGroup, group) {
		common.ApiErrorStatus(c, http.StatusForbidden, errors.New("the selected group is unavailable"))
		return
	}
	items, err := model.ReadPublicModelFingerprints(c.Request.Context(), group, modelName, common.GetTimestamp())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": items})
}

// GetChannelFingerprintSnapshots returns the latest per-model snapshots of one
// channel for administrators. It revalidates freshness at read time and exposes
// no credential, prompt or upstream text.
func GetChannelFingerprintSnapshots(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	channelID, err := strconv.Atoi(c.Param("id"))
	if err != nil || channelID <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("Invalid channel ID"))
		return
	}
	channel, err := model.ReadChannelKeyEntriesSnapshot(c.Request.Context(), channelID)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusNotFound, errors.New("Channel does not exist"))
		return
	}
	items, err := model.ListChannelModelFingerprints(c.Request.Context(), channel, common.GetTimestamp())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": items})
}

// RecheckChannelModelFingerprint starts one bounded paid recheck of a single
// channel/model pair through the existing preview/start path. Repeated requests
// for an active pair return its existing run instead of spending again.
func RecheckChannelModelFingerprint(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	channelID, err := strconv.Atoi(c.Param("id"))
	if err != nil || channelID <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("Invalid channel ID"))
		return
	}
	var request struct {
		Model string `json:"model"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("Invalid parameters"))
		return
	}
	modelName := strings.TrimSpace(request.Model)
	if modelName == "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("a model is required"))
		return
	}
	// Read the actor from the request context before the run outlives this
	// handler. Gin recycles the context after the response, so a probe that read
	// it later would attribute an upstream charge to whichever request happens to
	// own the pooled context, or to none.
	ownerID := c.GetInt("id")
	jobs, err := service.StartChannelFingerprintSnapshotRun(c.Request.Context(), channelID, modelName,
		func(selection service.FingerprintKeySelection) service.FingerprintProber {
			return func(ctx context.Context, challenge lmfp.Challenge, maxOutputTokens uint) (service.FingerprintProbeResult, error) {
				return runFingerprintProbe(ctx, &model.Channel{Id: channelID}, ownerID, modelName, "", challenge, maxOutputTokens, selection)
			}
		}, false)
	// A second gateway has no local job to return. Check the shared claim
	// after admission fails so this also covers two simultaneous starts.
	if errors.Is(err, service.ErrChannelFingerprintBusy) || errors.Is(err, service.ErrFingerprintTooManyJobs) || errors.Is(err, service.ErrFingerprintPreviewUnavailable) {
		active, lookupErr := model.GetChannelModelFingerprint(c.Request.Context(), channelID, modelName)
		if lookupErr == nil && active.JobID != "" && active.RunActiveAt(common.GetTimestamp()) {
			common.ApiSuccess(c, gin.H{"job_id": active.JobID, "model_name": modelName, "status": active.Status})
			return
		}
	}
	if err != nil {
		status := http.StatusBadRequest
		var message *common.Message
		switch {
		case errors.Is(err, service.ErrFingerprintJobNotFound):
			status = http.StatusNotFound
		case errors.Is(err, model.ErrChannelModelFingerprintStale):
			status = http.StatusConflict
			message = common.NewMessage("channel model fingerprint changed; recheck this model")
		case errors.Is(err, service.ErrFingerprintTooManyJobs):
			status = http.StatusServiceUnavailable
			message = common.NewMessage("too many fingerprint checks are running; wait for one to finish")
		case errors.Is(err, service.ErrChannelFingerprintBusy):
			status = http.StatusServiceUnavailable
			message = common.NewMessage("channel fingerprint scheduling is paused")
		case errors.Is(err, service.ErrFingerprintDataNotConfigured):
			message = common.NewMessage("fingerprint reference data is not available")
		}
		if message != nil {
			common.ApiErrorStatus(c, status, message)
			return
		}
		common.ApiErrorStatus(c, status, err)
		return
	}
	common.ApiSuccess(c, gin.H{"job_id": jobs.ID, "model_name": jobs.Model, "status": jobs.State})
}
