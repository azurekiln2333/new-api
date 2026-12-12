package controller

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// ProfileRequest is the start body of the diagnostics endpoint. Only the kind
// and the bounded duration are client-controlled; paths, file names and profiler
// options are decided by the server.
type ProfileRequest struct {
	Kind            string `json:"kind"`
	DurationSeconds int    `json:"duration_seconds"`
}

// setProfileNoStore keeps profile metadata and content out of every cache. Profile
// data describes the process, so a shared cache must never replay it.
func setProfileNoStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.Header("X-Content-Type-Options", "nosniff")
}

// ErrInvalidProfileRequest keeps a malformed start body a client error. It must
// not be reported as 500: nothing failed on the server.
var ErrInvalidProfileRequest = errors.New("invalid profile request")

type profileDiagnosticsState struct {
	Enabled bool                   `json:"enabled"`
	Job     *common.ProfileJobView `json:"job,omitempty"`
}

func writeProfileDiagnosticsError(c *gin.Context, err error) {
	setProfileNoStore(c)
	c.JSON(profileErrorStatus(err), gin.H{
		"success": false,
		"message": profileErrorText(err),
	})
}

// profileErrorText maps every failure to a fixed sentence for the response.
// Internal errors carry filesystem paths and OS errno text, so the response never
// echoes them; start failures are logged server-side on the admin logs page so a
// root can still see the cause. Only the typed sentinels and the fixed default
// are ever produced here.
func profileErrorText(err error) string {
	switch {
	case errors.Is(err, common.ErrProfileDisabled):
		return "profile diagnostics are disabled"
	case errors.Is(err, common.ErrProfileKindNotAllowed):
		return "unsupported profile kind"
	case errors.Is(err, common.ErrProfileDurationOutOfRange):
		return "profile duration is out of range"
	case errors.Is(err, common.ErrProfileInProgress):
		return "a profile is already running"
	case errors.Is(err, common.ErrProfileNotReady):
		return "profile is not ready"
	case errors.Is(err, common.ErrProfileNotFound):
		return "profile not found"
	case errors.Is(err, ErrInvalidProfileRequest):
		return "invalid profile request"
	default:
		return "profile operation failed"
	}
}

// GetProfileDiagnostics reports whether sampling is enabled and the state of the
// current or last sample. It never blocks on a running sample: the console polls
// this endpoint instead of holding one request open for the whole window.
func GetProfileDiagnostics(c *gin.Context) {
	setProfileNoStore(c)
	state := profileDiagnosticsState{Enabled: common.ProfileDiagnosticsEnabled()}
	if !state.Enabled {
		writeProfileDiagnosticsError(c, common.ErrProfileDisabled)
		return
	}
	if job, ok := common.CurrentProfileJob(); ok {
		state.Job = &job
	}
	common.ApiSuccess(c, state)
}

// StartProfileDiagnostics begins one bounded sample.
func StartProfileDiagnostics(c *gin.Context) {
	setProfileNoStore(c)
	if !common.ProfileDiagnosticsEnabled() {
		writeProfileDiagnosticsError(c, common.ErrProfileDisabled)
		return
	}
	var request ProfileRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeProfileDiagnosticsError(c, ErrInvalidProfileRequest)
		return
	}
	job, err := common.StartProfileJob(request.Kind, request.DurationSeconds)
	if err != nil {
		if profileErrorStatus(err) == http.StatusInternalServerError {
			// Server log only: the path and errno stay on the root-only logs page,
			// never in the response or the audit record.
			common.SysError(common.LogText("profile start failed: %v", err))
		}
		writeProfileDiagnosticsError(c, err)
		return
	}
	common.ApiSuccess(c, job)
}

// CancelProfileDiagnostics stops the running sample and removes its partial file.
func CancelProfileDiagnostics(c *gin.Context) {
	setProfileNoStore(c)
	job, err := common.CancelProfileJob()
	if err != nil {
		writeProfileDiagnosticsError(c, err)
		return
	}
	common.ApiSuccess(c, job)
}

// DownloadProfileDiagnostics streams the finished sample as a downloadable pprof
// file. The file name comes from the server-side job, never from the request.
func DownloadProfileDiagnostics(c *gin.Context) {
	setProfileNoStore(c)
	file, view, err := common.OpenProfileJob(c.Param("id"))
	if err != nil {
		writeProfileDiagnosticsError(c, err)
		return
	}
	defer file.Close()

	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", `attachment; filename="`+view.Kind+`-`+view.ID+`.pprof"`)
	c.Header("Content-Length", strconv.FormatInt(view.Size, 10))
	c.Status(http.StatusOK)
	if _, err := io.Copy(c.Writer, file); err != nil {
		// The body is already streaming; log the interruption without appending
		// JSON to a partial download. Only the transfer error is recorded, never
		// the file path.
		common.SysError(common.LogText("profile download interrupted: %v", err))
	}
}

// DeleteProfileDiagnostics removes the retained sample.
func DeleteProfileDiagnostics(c *gin.Context) {
	setProfileNoStore(c)
	if err := common.DeleteProfileJob(c.Param("id")); err != nil {
		writeProfileDiagnosticsError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"deleted": true})
}

func profileErrorStatus(err error) int {
	switch {
	case errors.Is(err, common.ErrProfileDisabled):
		return http.StatusForbidden
	case errors.Is(err, common.ErrProfileKindNotAllowed), errors.Is(err, common.ErrProfileDurationOutOfRange),
		errors.Is(err, ErrInvalidProfileRequest):
		return http.StatusBadRequest
	case errors.Is(err, common.ErrProfileInProgress), errors.Is(err, common.ErrProfileNotReady):
		return http.StatusConflict
	case errors.Is(err, common.ErrProfileNotFound):
		return http.StatusNotFound
	default:
		return http.StatusInternalServerError
	}
}
