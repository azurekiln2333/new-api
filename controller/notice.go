package controller

import (
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func GetNoticeStats(c *gin.Context) {
	stats, err := model.GetNoticeStats(c.Request.Context(), max(c.GetInt("id"), 0))
	writeNoticeStats(c, stats, err)
}

func ReadNotice(c *gin.Context) {
	updateNoticeInteraction(c, true)
}

func SetNoticeLike(c *gin.Context) {
	updateNoticeInteraction(c, false)
}

func updateNoticeInteraction(c *gin.Context, read bool) {
	userID := c.GetInt("id")
	if userID <= 0 {
		common.ApiErrorStatus(c, http.StatusUnauthorized, common.NewMessage("Unauthorized, not logged in and no access token provided"))
		return
	}
	// The body only selects the rendered content revision, never its owner.
	var input struct {
		NoticeHash string `json:"notice_hash"`
	}
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 2048))
	if err != nil || common.Unmarshal(data, &input) != nil || len(input.NoticeHash) != 64 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	for _, r := range input.NoticeHash {
		if !(r >= '0' && r <= '9') && !(r >= 'a' && r <= 'f') {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
	}
	var stats model.NoticeStats
	if read {
		stats, err = model.MarkNoticeRead(c.Request.Context(), input.NoticeHash, userID)
	} else {
		stats, err = model.SetNoticeLike(c.Request.Context(), input.NoticeHash, userID, c.Request.Method == http.MethodPost)
	}
	writeNoticeStats(c, stats, err)
}

func writeNoticeStats(c *gin.Context, stats model.NoticeStats, err error) {
	switch {
	case err == nil:
		common.ApiSuccess(c, stats)
	case errors.Is(err, model.ErrNoticeRevisionMismatch):
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Invalid parameters"), gin.H{"code": "NOTICE_REVISION_MISMATCH"})
	case errors.Is(err, model.ErrNoticeNotFound):
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Invalid parameters"), gin.H{"code": "NOTICE_NOT_FOUND"})
	default:
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Database error, please contact the administrator"))
	}
}
