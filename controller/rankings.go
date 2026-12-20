package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Rankings are global aggregates with no viewer scoping: one cached snapshot
// serves every visitor. Sending private, no-cache with a content-derived ETag
// lets browsers revalidate on repeat visits and receive 304 Not Modified while
// ensuring fresh snapshots appear immediately after any change.
const (
	rankingsCacheControl = "private, no-cache"
	etagVersionRankings  = "rankings:v1"
)

type rankingsAPIResponse struct {
	Success          bool                              `json:"success"`
	Data             *service.RankingsResponse         `json:"data"`
	Coverage         model.UsageStatisticsCoverageView `json:"coverage"`
	PreviousCoverage model.UsageStatisticsCoverageView `json:"previous_coverage"`
}

func GetRankings(c *gin.Context) {
	result, err := service.GetRankingsSnapshot(c.Request.Context(), c.DefaultQuery("period", "week"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}

	// Marshal a typed struct so the field order and derived ETag stay
	// deterministic across calls and replicas.
	payload, err := common.Marshal(rankingsAPIResponse{
		Success:          true,
		Data:             result,
		Coverage:         result.Coverage,
		PreviousCoverage: result.PreviousCoverage,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	etag := common.ETagFor(etagVersionRankings, string(payload))

	c.Header("Cache-Control", rankingsCacheControl)
	c.Header("ETag", etag)
	c.Header("Vary", "Accept-Encoding")
	if common.ETagMatches(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		c.Writer.WriteHeaderNow()
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", payload)
}
