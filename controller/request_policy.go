package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func GetRequestPolicy(c *gin.Context) {
	snapshot := model.CurrentRequestPolicy()
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"options":                     snapshot.Options,
		"upstream_error_messages":     snapshot.UpstreamErrorMessageDescriptors(requestPolicyLanguage(c)),
		"upstream_error_custom_rules": snapshot.UpstreamErrorCustomRules,
		"relay_api_enabled":           snapshot.RelayApiEnabled,
		"relay_api_disabled_message":  snapshot.RelayApiDisabledMessage,
	}})
}

func requestPolicyLanguage(c *gin.Context) string {
	// An explicit console language must win over a previously saved account
	// preference so default-filled controls match the currently requested UI.
	if language := i18n.ParseAcceptLanguage(c.GetHeader("Accept-Language")); language != "" {
		return language
	}
	return i18n.StatedLang(c)
}

func UpdateRequestPolicy(c *gin.Context) {
	var request struct {
		Options map[string]string `json:"options"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	if err := model.UpdateRequestPolicyOptions(request.Options, requestPolicyLanguage(c)); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	GetRequestPolicy(c)
}
