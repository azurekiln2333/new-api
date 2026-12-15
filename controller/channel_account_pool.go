package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var (
	errChannelAccountPoolRootSessionRequired = errors.New("Unauthorized, insufficient privileges")
	errChannelAccountPoolSensitiveWriteDenied = errors.New("channel sensitive write denied")
)

// channelAccountPoolSessionError is shared by the staged API and the generic
// locked-delta check. RootAuth validates the live session before this boundary;
// legacy tokens and PATs cannot use their Root role as a browser session.
func channelAccountPoolSessionError(c *gin.Context) error {
	identity, session := middleware.GetSessionAuthIdentity(c)
	if c.GetInt("role") < common.RoleRootUser || !session || identity.UserID != c.GetInt("id") ||
		c.GetBool("use_access_token") || c.GetBool("access_token_legacy") || c.GetInt("access_token_id") != 0 {
		return errChannelAccountPoolRootSessionRequired
	}
	return nil
}

// preserveUnchangedChannelAccountPool removes an unchanged submitted member
// before locking. It carries no edit intent and cannot restore an obsolete pool
// after another writer changes it between the initial read and the locked edit.
func preserveUnchangedChannelAccountPool(channel, previous *model.Channel) (bool, error) {
	if channel.Setting == nil || strings.TrimSpace(*channel.Setting) == "" {
		return false, nil
	}
	var settings map[string]common.RawMessage
	if common.UnmarshalJsonStr(*channel.Setting, &settings) != nil {
		return false, model.ErrChannelAccountPoolInvalid
	}
	if _, present := settings["account_pool"]; !present {
		return false, nil
	}
	submitted, err := channel.AccountPoolSettings()
	if err != nil {
		return true, err
	}
	stored, err := previous.AccountPoolSettings()
	if err != nil {
		return true, err
	}
	submittedRevision, err := model.ChannelAccountPoolRevision(submitted)
	if err != nil {
		return true, err
	}
	storedRevision, err := model.ChannelAccountPoolRevision(stored)
	if err != nil {
		return true, err
	}
	if submittedRevision != storedRevision {
		return true, nil
	}
	delete(settings, "account_pool")
	encoded, err := common.Marshal(settings)
	if err != nil {
		return true, model.ErrChannelAccountPoolInvalid
	}
	channel.Setting = common.GetPointer(string(encoded))
	return true, nil
}

// validateChannelAccountPoolPatch leaves the pool's type/status check to the
// locked effective channel. The existing validator still normalizes every other
// submitted setting, while pool shape was checked without a repair write.
func validateChannelAccountPoolPatch(channel *model.Channel) error {
	pool, err := channel.AccountPoolSettings()
	if err != nil {
		return err
	}
	if pool == nil {
		return validateChannel(channel, false)
	}
	var settings map[string]common.RawMessage
	if common.UnmarshalJsonStr(*channel.Setting, &settings) != nil {
		return model.ErrChannelAccountPoolInvalid
	}
	rawPool := settings["account_pool"]
	delete(settings, "account_pool")
	encoded, err := common.Marshal(settings)
	if err != nil {
		return model.ErrChannelAccountPoolInvalid
	}
	checked := *channel
	checked.Setting = common.GetPointer(string(encoded))
	if err := validateChannel(&checked, false); err != nil {
		return err
	}
	if checked.Setting != nil && *checked.Setting == string(encoded) {
		// Preserve unchanged request bytes for the existing sensitive-write
		// comparison; merely deferring staging validation is not an edit.
		checked.Setting = channel.Setting
		*channel = checked
		return nil
	}
	if common.UnmarshalJsonStr(*checked.Setting, &settings) != nil {
		return model.ErrChannelAccountPoolInvalid
	}
	settings["account_pool"] = rawPool
	encoded, err = common.Marshal(settings)
	if err != nil {
		return model.ErrChannelAccountPoolInvalid
	}
	checked.Setting = common.GetPointer(string(encoded))
	*channel = checked
	return nil
}

// validateChannelAccountPoolEdit authorizes the actual pool delta only after
// merging the freshly locked settings. Reference validation shares the owning
// transaction and never opens account credentials.
func validateChannelAccountPoolEdit(c *gin.Context, tx *gorm.DB, baseline, stored *model.Channel, requireSensitiveWrite bool) error {
	if err := stored.PreserveUpstreamSettings(baseline); err != nil {
		return model.ErrChannelAccountPoolInvalid
	}
	beforePool, err := baseline.AccountPoolSettings()
	if err != nil {
		return err
	}
	afterPool, err := stored.AccountPoolSettings()
	if err != nil {
		return err
	}
	beforeRevision, err := model.ChannelAccountPoolRevision(beforePool)
	if err != nil {
		return err
	}
	afterRevision, err := model.ChannelAccountPoolRevision(afterPool)
	if err != nil {
		return err
	}
	if beforeRevision != afterRevision {
		if err := channelAccountPoolSessionError(c); err != nil {
			return err
		}
	}
	if requireSensitiveWrite && !requireChannelSensitiveWrite(c) {
		return errChannelAccountPoolSensitiveWriteDenied
	}
	return model.ValidateChannelAccountPool(tx, stored)
}

func GetChannelAccountPool(c *gin.Context) {
	setAuthNoStore(c)
	if err := channelAccountPoolSessionError(c); err != nil {
		writeChannelAccountPoolError(c, err)
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		writeChannelAccountPoolError(c, model.ErrChannelAccountPoolInvalid)
		return
	}
	view, err := model.GetChannelAccountPool(c.Request.Context(), id)
	if err != nil {
		writeChannelAccountPoolError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func SetChannelAccountPool(c *gin.Context) {
	setAuthNoStore(c)
	if err := channelAccountPoolSessionError(c); err != nil {
		writeChannelAccountPoolError(c, err)
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		writeChannelAccountPoolError(c, model.ErrChannelAccountPoolInvalid)
		return
	}
	var input struct {
		Revision string `json:"revision"`
		AccountPool common.RawMessage `json:"account_pool"`
	}
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10), &input) != nil ||
		input.Revision == "" || len(input.Revision) > 128 || len(input.AccountPool) == 0 {
		writeChannelAccountPoolError(c, model.ErrChannelAccountPoolInvalid)
		return
	}
	var pool *dto.ChannelAccountPool
	if common.Unmarshal(input.AccountPool, &pool) != nil {
		writeChannelAccountPoolError(c, model.ErrChannelAccountPoolInvalid)
		return
	}
	audit := snapshotChannelAuditActor(c).draft("channel.update", map[string]any{
		"id": id, "changed_fields": []string{"account_pool"},
	}, true)
	view, err := model.SetChannelAccountPool(c.Request.Context(), id, input.Revision, pool, audit)
	if err != nil {
		writeChannelAccountPoolError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, view)
}

// Never render raw settings, account identifiers, credentials or driver errors.
func writeChannelAccountPoolError(c *gin.Context, err error) {
	// Keep the existing secret-free failure audit. Only a committed mutation
	// marks its transactional successful audit as already recorded.
	status, code, message := http.StatusServiceUnavailable, "CHANNEL_ACCOUNT_POOL_UNAVAILABLE", "Database error, please contact the administrator"
	switch {
	case errors.Is(err, errChannelAccountPoolRootSessionRequired):
		status, code, message = http.StatusForbidden, "CHANNEL_ACCOUNT_POOL_SESSION_REQUIRED", "Unauthorized, insufficient privileges"
	case errors.Is(err, model.ErrChannelAccountPoolInvalid):
		status, code, message = http.StatusBadRequest, "CHANNEL_ACCOUNT_POOL_INVALID", "Invalid parameters"
	case errors.Is(err, model.ErrChannelAccountPoolStaging):
		status, code, message = http.StatusBadRequest, "CHANNEL_ACCOUNT_POOL_STAGING", "Unsupported operation"
	case errors.Is(err, model.ErrChannelAccountPoolRevisionStale):
		status, code, message = http.StatusConflict, "CHANNEL_ACCOUNT_POOL_REVISION_STALE", "Please try again later."
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, model.ErrChannelKeyEntryNotFound):
		status, code, message = http.StatusNotFound, "CHANNEL_ACCOUNT_POOL_NOT_FOUND", "Channel does not exist"
	}
	common.ApiErrorStatus(c, status, common.NewMessage(message), gin.H{"code": code})
}
