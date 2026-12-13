package controller

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"

	"github.com/gin-gonic/gin"
)

// PlaygroundChannels exposes only routing choices, never channel credentials,
// upstream addresses, headers, or per-key user bindings.
func PlaygroundChannels(c *gin.Context) {
	if c.GetInt("role") < common.RoleAdminUser || !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelRead) {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return
	}
	if c.GetBool("use_access_token") {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return
	}
	userGroup := c.GetString("group")
	group := c.DefaultQuery("group", userGroup)
	if !service.GroupInUserUsableGroups(userGroup, group) {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return
	}
	if path := c.FullPath(); path == "/pg/channels/options" || path == "/pg/channels/selected" {
		parameters, err := url.ParseQuery(c.Request.URL.RawQuery)
		if err != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
		for key, values := range parameters {
			allowed := key == "group"
			if path == "/pg/channels/options" {
				allowed = allowed || key == "page_size" || key == "cursor" || key == "keyword"
			} else {
				allowed = allowed || key == "channel_id"
			}
			if !allowed || len(values) != 1 {
				common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
				return
			}
		}
		var data any
		if path == "/pg/channels/options" {
			pageSize, cursor := 30, 0
			if values, present := parameters["page_size"]; present {
				pageSize, err = strconv.Atoi(values[0])
				if err != nil || pageSize <= 0 || pageSize > 100 {
					common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
					return
				}
			}
			if values, present := parameters["cursor"]; present {
				cursor, err = strconv.Atoi(values[0])
				if err != nil || cursor <= 0 {
					common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
					return
				}
			}
			data, err = service.ListPlaygroundChannelOptions(c.Request.Context(), c.GetInt("id"), userGroup, group, pageSize, cursor, parameters.Get("keyword"))
		} else {
			channelID, parseErr := strconv.Atoi(parameters.Get("channel_id"))
			if parseErr != nil || channelID <= 0 {
				common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
				return
			}
			data, err = service.ReadPlaygroundChannelModels(c.Request.Context(), c.GetInt("id"), userGroup, group, channelID)
		}
		if err != nil {
			common.ApiError(c, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
		return
	}
	options, err := service.ListPlaygroundChannels(c.Request.Context(), c.GetInt("id"), userGroup, group)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"success": true, "data": options})
}

func Playground(c *gin.Context) {
	var newAPIError *types.NewAPIError

	defer func() {
		if newAPIError != nil {
			clientError := service.PrepareSafeClientError(c, newAPIError)
			payload := gin.H{"error": clientError.ToOpenAIError(common.UpstreamAddresses(c)...)}
			service.AddOutboundUpstreamStatus(payload, newAPIError)
			service.WriteGatewayErrorJSON(c, clientError.StatusCode, payload)
		}
	}()

	useAccessToken := c.GetBool("use_access_token")
	if useAccessToken {
		newAPIError = types.NewError(errors.New(i18n.T(c, i18n.MsgRelayAccessTokenUnsupported)), types.ErrorCodeAccessDenied, types.ErrOptionWithSkipRetry())
		return
	}
	if err := service.ValidatePlaygroundAttachments(c); err != nil {
		newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		return
	}

	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, nil, nil)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		return
	}

	userId := c.GetInt("id")

	// Write user context to ensure acceptUnsetRatio is available
	userCache, err := model.GetUserCache(userId)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		return
	}
	userCache.WriteContext(c)

	tempToken := &model.Token{
		UserId: userId,
		Name:   fmt.Sprintf("playground-%s", relayInfo.UsingGroup),
		Group:  relayInfo.UsingGroup,
	}
	_ = middleware.SetupContextForToken(c, tempToken)

	Relay(c, types.RelayFormatOpenAI)
}
