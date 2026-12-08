package controller

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/gin-gonic/gin"
)

// currentAnnouncementIDs uses the same published option as GetStatus. A request
// sees one enabled/list snapshot; deleting an announcement leaves retained
// interactions outside subsequent reads and writes.
func currentAnnouncementIDs(c *gin.Context) ([]int, bool) {
	common.OptionMapRWMutex.RLock()
	enabled := console_setting.GetConsoleSetting().AnnouncementsEnabled
	var announcements []map[string]any
	if enabled {
		announcements = console_setting.GetAnnouncements()
	}
	common.OptionMapRWMutex.RUnlock()
	if !enabled {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Announcement not found"))
		return nil, false
	}
	if len(announcements) > 100 {
		common.ApiErrorT(c, "Announcements cannot exceed 100 entries")
		return nil, false
	}

	ids := make([]int, 0, len(announcements))
	for _, announcement := range announcements {
		// Only numeric JSON IDs participate. Parse their integer representation
		// explicitly so strings, fractions and overflow cannot be coerced into
		// the identity of another announcement by the configured decoder.
		encoded, err := common.Marshal(announcement["id"])
		if err != nil || common.GetJsonType(encoded) != "number" {
			continue
		}
		id, err := strconv.Atoi(string(encoded))
		if err != nil || id <= 0 || slices.Contains(ids, id) {
			continue
		}
		ids = append(ids, id)
	}
	return ids, true
}

// GetAnnouncementStats includes zero counts for published IDs without rows and
// never exposes interactions for announcements removed from the current list.
func GetAnnouncementStats(c *gin.Context) {
	ids, ok := currentAnnouncementIDs(c)
	if !ok {
		return
	}
	userID := max(c.GetInt("id"), 0)
	stats, err := model.GetAnnouncementStats(ids, userID)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Database error, please contact the administrator"))
		return
	}
	for _, id := range ids {
		item := stats[id]
		if userID == 0 {
			item.LikedByMe = false
		}
		stats[id] = item
	}
	common.ApiSuccess(c, stats)
}

func ReadAnnouncement(c *gin.Context) {
	updateAnnouncementInteraction(c, model.MarkAnnouncementRead)
}

// SetAnnouncementLike serves the explicit POST/DELETE desired-state routes;
// retrying a request cannot toggle it back to the previous state.
func SetAnnouncementLike(c *gin.Context) {
	liked := c.Request.Method == http.MethodPost
	updateAnnouncementInteraction(c, func(announcementID, userID int) error {
		return model.SetAnnouncementLike(announcementID, userID, liked)
	})
}

func updateAnnouncementInteraction(c *gin.Context, update func(int, int) error) {
	userID := c.GetInt("id")
	if userID <= 0 {
		common.ApiErrorStatus(c, http.StatusUnauthorized, common.NewMessage("Unauthorized, not logged in and no access token provided"))
		return
	}
	ids, ok := currentAnnouncementIDs(c)
	if !ok {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 || !slices.Contains(ids, id) {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Announcement not found"))
		return
	}
	if err := update(id, userID); err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Database error, please contact the administrator"))
		return
	}
	stats, err := model.GetAnnouncementStats([]int{id}, userID)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Database error, please contact the administrator"))
		return
	}
	common.ApiSuccess(c, stats[id])
}
