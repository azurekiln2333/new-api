package controller

import (
	"errors"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Field errors carry names only: submitted secrets and free-form metadata must
// never escape through a validation or database error.
type channelKeyConfigurationError struct {
	field string
}

func (err *channelKeyConfigurationError) Error() string { return "Invalid parameters" }

// effectiveKeyScopeEqual reuses the allocation fingerprint's normalization
// (model.EffectiveKeyAuthorizationModels) so WebSocket close decisions and
// connection fingerprints agree with Channel.KeyServesModel.
func effectiveKeyScopeEqual(beforeMode string, beforeModels []string, afterMode string, afterModels []string) bool {
	before, after := model.EffectiveKeyAuthorizationModels(beforeMode, beforeModels), model.EffectiveKeyAuthorizationModels(afterMode, afterModels)
	return slices.Equal(before, after) && (before == nil) == (after == nil)
}

func channelKeyConfigurationErrorResponse(c *gin.Context, err error) {
	var invalid *channelKeyConfigurationError
	if errors.As(err, &invalid) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"), gin.H{
			"error_code": "channel_key_configuration_invalid", "error_field": invalid.field,
		})
		return
	}
	if errors.Is(err, model.ErrChannelKeyEntryRevisionStale) || errors.Is(err, model.ErrChannelKeyEntriesAmbiguous) {
		channelKeyManageError(c, err)
		return
	}
	// A SQL failure can include a submitted value in its driver message. Keep
	// this boundary fixed even when validation succeeded and persistence failed.
	common.ApiErrorT(c, "Failed to update channel")
}

func handleChannelKeyConfiguration(c *gin.Context, channel *model.Channel, request MultiKeyManageRequest) {
	id, err := strconv.ParseInt(request.KeyEntryID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != request.KeyEntryID {
		channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "key_entry_id"})
		return
	}
	if request.ExpectedRev == nil || *request.ExpectedRev <= 0 || *request.ExpectedRev == math.MaxInt64 {
		channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "expected_rev"})
		return
	}
	if request.ExpectedRevision == nil || *request.ExpectedRevision <= 0 {
		channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "expected_revision"})
		return
	}
	position := slices.Index(channel.KeyEntryIDs, id)
	if position < 0 {
		channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "key_entry_id"})
		return
	}
	if channel.ChannelInfo.KeyEntryRevision != *request.ExpectedRevision || channel.KeyEntryRevisions[position] != *request.ExpectedRev ||
		(request.KeyIndex != nil && *request.KeyIndex != position) {
		channelKeyConfigurationErrorResponse(c, model.ErrChannelKeyEntryRevisionStale)
		return
	}
	validated := model.ChannelKeyEntry{}
	if request.Name != nil {
		if err := validated.SetName(*request.Name); err != nil {
			channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "name"})
			return
		}
	}
	if request.Remark != nil {
		if err := validated.SetRemark(*request.Remark); err != nil {
			channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "remark"})
			return
		}
	}
	if request.Reason != nil && (len(*request.Reason) > 65535 || !utf8.ValidString(*request.Reason) || strings.ContainsRune(*request.Reason, '\x00')) {
		channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "reason"})
		return
	}
	if request.Reason != nil && *request.Reason != "" {
		status := channel.ChannelInfo.MultiKeyStatusList[position]
		if status == 0 || status == common.ChannelStatusEnabled {
			channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "reason"})
			return
		}
	}
	protocol := ""
	if request.UpstreamProtocol != nil {
		protocol, err = dto.NormalizeChannelUpstreamProtocol(*request.UpstreamProtocol)
		if err != nil || (protocol != dto.ChannelUpstreamProtocolInherit && channel.Type != constant.ChannelTypeOpenAI && channel.Type != constant.ChannelTypeAnthropic) {
			channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "upstream_protocol"})
			return
		}
	}
	var concurrency *int
	if len(request.MaxConcurrentRequests) > 0 && (common.Unmarshal(request.MaxConcurrentRequests, &concurrency) != nil ||
		(concurrency != nil && (*concurrency < 0 || *concurrency > dto.MaxChannelConcurrentRequests))) {
		channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "max_concurrent_requests"})
		return
	}
	if request.ScopeMode != nil && *request.ScopeMode != "all" && *request.ScopeMode != "allowlist" {
		channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "scope_mode"})
		return
	}
	if request.Models != nil {
		for _, name := range request.Models {
			if !utf8.ValidString(name) || utf8.RuneCountInString(strings.TrimSpace(name)) > 255 || strings.ContainsAny(name, ",\r\n\x00") {
				channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "models"})
				return
			}
		}
		if err := validated.SetKeyModels(normalizeModelNames(request.Models)); err != nil || len(validated.Models) > 65535 {
			channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "models"})
			return
		}
	}
	secret := ""
	if request.Secret != nil && *request.Secret != "" {
		secret = strings.TrimSpace(*request.Secret)
		if secret == "" || !utf8.ValidString(secret) || strings.ContainsRune(secret, '\x00') {
			channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "secret"})
			return
		}
		if channel.Type == constant.ChannelTypeVertexAi && channel.GetOtherSettings().VertexKeyType != dto.VertexKeyTypeAPIKey {
			var object map[string]any
			if common.UnmarshalJsonStr(secret, &object) != nil || object == nil {
				channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "secret"})
				return
			}
			encoded, err := common.Marshal(object)
			if err != nil {
				channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "secret"})
				return
			}
			secret = string(encoded)
		} else if strings.ContainsAny(secret, "\r\n") || strings.HasPrefix(secret, "[") {
			channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "secret"})
			return
		}
		if channel.Type == constant.ChannelTypeCodex {
			// Decode with the runtime credential type: whitespace-only, null or
			// non-string values must be rejected before an existing key is replaced.
			var credential *types.CodexOAuthKey
			if common.UnmarshalJsonStr(secret, &credential) != nil || credential == nil ||
				strings.TrimSpace(credential.AccessToken) == "" || strings.TrimSpace(credential.AccountID) == "" {
				channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "secret"})
				return
			}
		}
		keys := channel.GetKeys()
		if !channel.ChannelInfo.IsMultiKey {
			keys = []string{channel.Key}
		}
		if position >= len(keys) || len(secret) > 65535 || service.CheckSubmittedPluginCredentials(channel.Type, channel.GetSetting().TaskPluginKey, secret, keys[position]) != nil {
			channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "secret"})
			return
		}
		if err := checkPluginChannelKeys(c, channel, secret, keys[position]); err != nil {
			channelKeyConfigurationErrorResponse(c, &channelKeyConfigurationError{field: "secret"})
			return
		}
	}

	actor := snapshotAuditActor(c)
	var beforeKey string
	var rev int64
	var authorizationChanged bool
	updated, err := model.MutateChannelKeyEntries(c.Request.Context(), channel.Id, *request.ExpectedRevision, func(tx *gorm.DB, current *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
		index, err := channelKeyRequestIndex(request, entries)
		if err != nil {
			return nil, nil, err
		}
		if request.KeyIndex != nil && *request.KeyIndex != index {
			return nil, nil, model.ErrChannelKeyEntryRevisionStale
		}
		entry := &entries[index]
		before := *entry
		beforeScope := before.ScopeMode
		beforeModels := before.KeyModels()
		// Recheck provider and group policy against the locked source. The form
		// snapshot is validation assistance, never the write authority.
		if request.UpstreamProtocol != nil && protocol != dto.ChannelUpstreamProtocolInherit && current.Type != constant.ChannelTypeOpenAI && current.Type != constant.ChannelTypeAnthropic {
			return nil, nil, &channelKeyConfigurationError{field: "upstream_protocol"}
		}
		if request.Reason != nil && *request.Reason != "" && entry.Status == common.ChannelStatusEnabled {
			return nil, nil, &channelKeyConfigurationError{field: "reason"}
		}
		fields := make([]string, 0, 9)
		if request.Name != nil {
			entry.Name = validated.Name
			fields = append(fields, "name")
		}
		if request.Remark != nil {
			entry.Remark = validated.Remark
			fields = append(fields, "remark")
		}
		if request.Reason != nil {
			entry.DisabledReason = *request.Reason
			fields = append(fields, "reason")
		}
		if secret != "" {
			if current.Type != channel.Type || !reflect.DeepEqual(current.Setting, channel.Setting) ||
				!reflect.DeepEqual(current.BaseURL, channel.BaseURL) || current.OtherSettings != channel.OtherSettings {
				return nil, nil, model.ErrChannelKeyEntryRevisionStale
			}
			if service.CheckSubmittedPluginCredentials(current.Type, current.GetSetting().TaskPluginKey, secret, entry.Key) != nil {
				return nil, nil, &channelKeyConfigurationError{field: "secret"}
			}
			beforeKey = current.Key
			entry.Key = secret
			fields = append(fields, "secret")
			if current.ChannelInfo.IsMultiKey {
				current.Key = entry.Key
			}
		}
		if request.UpstreamProtocol != nil {
			entry.UpstreamProtocol = protocol
			fields = append(fields, "upstream_protocol")
		}
		if len(request.MaxConcurrentRequests) > 0 {
			entry.MaxConcurrentRequests = concurrency
			fields = append(fields, "max_concurrent_requests")
			// One capacity identity per Key: an explicit independent limit clears
			// a shared group membership in the same committed write, so admission
			// can never resolve both pools for one allocation.
			if concurrency != nil {
				delete(current.ChannelInfo.KeyConcurrencyGroups, strconv.FormatInt(entry.Id, 10))
				if len(current.ChannelInfo.KeyConcurrencyGroups) == 0 {
					current.ChannelInfo.KeyConcurrencyGroups = nil
				}
			}
		}
		if request.Models != nil {
			entry.Models = validated.Models
			fields = append(fields, "models")
		}
		if request.ScopeMode != nil {
			entry.ScopeMode = *request.ScopeMode
			fields = append(fields, "scope_mode")
		} else if request.Models != nil {
			// The list alone selects an allowlist, unless it is empty.
			if len(validated.Models) == 0 {
				entry.ScopeMode = "all"
			} else {
				entry.ScopeMode = "allowlist"
			}
		}
		if request.Models != nil {
			current.Models = strings.Join(mergeModelNames(current.GetModels(), entry.KeyModels()), ",")
		}
		authorizationChanged = before.Key != entry.Key || before.UpstreamProtocol != entry.UpstreamProtocol ||
			!effectiveKeyScopeEqual(beforeScope, beforeModels, entry.ScopeMode, entry.KeyModels())
		// The epoch reconciler reads ConfigRevision, so every committed edit
		// advances the row revision; presentation and concurrency changes still
		// keep pins and capacity leases because the fingerprint is unchanged.
		if entry.ConfigRevision <= 0 || entry.ConfigRevision == math.MaxInt64 {
			return nil, nil, model.ErrChannelKeyEntryRevisionStale
		}
		entry.ConfigRevision++
		rev = entry.ConfigRevision
		params := map[string]any{"id": current.Id, "action": request.Action, "entry_id": request.KeyEntryID,
			"revision": current.ChannelInfo.KeyEntryRevision + 1, "rev": rev, "fields": fields}
		if _, err := model.EnqueueAuditEventTx(tx, buildAuditDraft(actor, "channel.multi_key_manage", params)); err != nil {
			return nil, nil, err
		}
		return entries, nil, nil
	})
	if err != nil {
		channelKeyConfigurationErrorResponse(c, err)
		return
	}
	markAuditLogged(c)
	if authorizationChanged {
		closeActiveChannelWebSockets([]int{channel.Id})
	}
	if beforeKey != "" {
		service.RevokeRemovedChannelCredentials(updated, beforeKey, updated.Key)
	}
	common.ApiSuccess(c, gin.H{
		"revision":       updated.ChannelInfo.KeyEntryRevision,
		"key_entry_id":   request.KeyEntryID,
		"rev":            rev,
		"channel_models": updated.GetModels(),
	})
}
