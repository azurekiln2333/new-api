package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Rankings are global aggregates with no viewer scoping: one cached snapshot
// serves every visitor. A short revalidating lifetime plus a payload ETag lets
// a repeat visit or a period switch re-render from the browser cache without
// waiting for the gateway to serialize and transfer the snapshot again.
const rankingsCacheControl = "private, max-age=15, stale-while-revalidate=120"

func GetRankings(c *gin.Context) {
	result, err := service.GetRankingsSnapshot(c.Request.Context(), c.DefaultQuery("period", "week"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}

	// Marshal once: the ETag hashes exactly the bytes that will be sent.
	payload, err := common.Marshal(gin.H{
		"success":           true,
		"data":              result,
		"coverage":          result.Coverage,
		"previous_coverage": result.PreviousCoverage,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	sum := sha256.Sum256(payload)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`

	c.Header("Cache-Control", rankingsCacheControl)
	c.Header("ETag", etag)
	if etagMatches(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", payload)
}

// etagMatches applies the weak comparison an If-None-Match header allows, so a
// proxy-added W/ prefix still revalidates the same payload.
func etagMatches(header string, etag string) bool {
	for candidate := range strings.SplitSeq(header, ",") {
		if strings.TrimPrefix(strings.TrimSpace(candidate), "W/") == etag {
			return true
		}
	}
	return false
}
