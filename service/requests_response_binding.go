package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// RecordResponsesRequestID associates an accepted upstream response with its
// original captured request. Call once after retry/stream identity checks. A
// diagnostic storage failure must not change the relay or accounting outcome.
func RecordResponsesRequestID(c *gin.Context, info *relaycommon.RelayInfo, responseID string) {
	if c == nil || c.Request == nil || info == nil || responseID == "" {
		return
	}
	if enabled, _, _, _ := common.RequestContentCaptureSettings(); !enabled {
		return
	}
	if info.UserId <= 0 || info.UserId != common.GetContextKeyInt(c, constant.ContextKeyUserId) ||
		info.TokenId != common.GetContextKeyInt(c, constant.ContextKeyTokenId) ||
		info.RequestId == "" || info.RequestId != c.GetString(common.RequestIdKey) {
		return
	}
	snapshot := common.RequestContent(c)
	if snapshot == nil || snapshot.RequestID != info.RequestId || snapshot.UserID != info.UserId {
		return
	}
	binding, ok := model.NewRequestResponseBinding(snapshot, info.TokenId)
	if !ok {
		return
	}
	if err := model.BindRequestResponseID(c.Request.Context(), binding, responseID); err != nil {
		logger.LogWarn(c, common.LogText("request response binding failed"))
	}
}
