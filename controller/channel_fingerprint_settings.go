package controller

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
)

// GetChannelFingerprintSettings returns the root scheduling document with its
// documented defaults applied.
func GetChannelFingerprintSettings(c *gin.Context) {
	settings, _ := setting.ParseChannelFingerprintSettings(currentOptionValue(setting.ChannelFingerprintOptionKey))
	common.ApiSuccess(c, settings)
}

// UpdateChannelFingerprintSettings validates and stores the whole document in
// one ordinary option write, so its audit and sync obligation match other
// administrator settings.
func UpdateChannelFingerprintSettings(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var request setting.ChannelFingerprintSettings
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("Invalid parameters"))
		return
	}
	request = setting.NormalizeChannelFingerprintSettings(request)
	if err := setting.ValidateChannelFingerprintSettings(request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	encoded, err := common.Marshal(request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	draft := buildAuditDraft(snapshotAuditActor(c), "option.update", map[string]any{"key": setting.ChannelFingerprintOptionKey})
	if err := model.UpdateOrdinaryOptionsBatch(c.Request.Context(),
		[]model.Option{{Key: setting.ChannelFingerprintOptionKey, Value: string(encoded)}}, draft); err != nil {
		common.ApiError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, request)
}

// currentOptionValue reads one ordinary option value without exposing others.
func currentOptionValue(key string) string {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return strings.TrimSpace(common.OptionMap[key])
}
