package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrChannelModelFingerprintStale         = errors.New("channel model fingerprint changed; recheck this model")
	ErrChannelModelFingerprintRunInProgress = errors.New("a channel model fingerprint run is already in progress")
)

const (
	ChannelModelFingerprintRunning      = "running"
	ChannelModelFingerprintCompleted    = "completed"
	ChannelModelFingerprintInconclusive = "inconclusive"
	ChannelModelFingerprintFailed       = "failed"
	ChannelModelFingerprintCancelled    = "cancelled"
	ChannelModelFingerprintManual       = "manual"
	ChannelModelFingerprintMixed        = "mixed"

	// ChannelModelFingerprintSourceUpstream marks a stored sample that came from a
	// real paid upstream probe. Only this source is routable provenance; a
	// non-upstream row is never published or revalidated as measured.
	ChannelModelFingerprintSourceUpstream = "upstream"

	ChannelModelFingerprintErrProbeFailed          = "probe_failed"
	ChannelModelFingerprintErrReferenceUnavailable = "reference_unavailable"
	ChannelModelFingerprintErrInconclusive         = "inconclusive"
	ChannelModelFingerprintErrCancelled            = "cancelled"
	ChannelModelFingerprintErrConfigurationChanged = "configuration_changed"

	ChannelModelFingerprintFreshSeconds = 24 * 60 * 60
	// A paid run is bounded to three probes of at most ten minutes each. The
	// extra minute lets its terminal snapshot commit before an abandoned claim
	// is eligible for recovery.
	ChannelModelFingerprintRunLeaseSeconds = 31 * 60
)

// ChannelModelFingerprint is one current measurement identity per exact
// channel/model pair. PairKey and ConfigurationDigest are SHA-256 values built
// from length-prefixed exact identities; upstream and credential data never live
// in this table. RunID fences overlapping or late work.
type ChannelModelFingerprint struct {
	PairKey                string   `json:"-" gorm:"type:char(64);primaryKey"`
	ChannelID              int      `json:"-" gorm:"not null;index:ix_channel_fingerprint_channel_model,priority:1"`
	ModelName              string   `json:"model_name" gorm:"type:text;not null"`
	RunID                  string   `json:"revision" gorm:"type:varchar(64);not null"`
	JobID                  string   `json:"-" gorm:"type:varchar(64);not null"`
	ConfigurationDigest    string   `json:"-" gorm:"type:char(64);not null"`
	KeyEntryID             int64    `json:"-" gorm:"type:bigint;not null;default:0"`
	KeyRevision            int64    `json:"-" gorm:"type:bigint;not null;default:0"`
	Source                 string   `json:"-" gorm:"type:varchar(16);not null"`
	EffectiveUpstreamModel string   `json:"effective_upstream_model" gorm:"type:text;not null"`
	RequestedProbability   *float64 `json:"requested_probability,omitempty" gorm:"type:decimal(9,8)"`
	RequestedMatchPercent  *float64 `json:"requested_match_percent" gorm:"type:decimal(7,4)"`
	TopMatchedModel        string   `json:"top_matched_model" gorm:"type:text;not null"`
	TopProbability         *float64 `json:"top_probability,omitempty" gorm:"type:decimal(9,8)"`
	TopMatchPercent        *float64 `json:"top_match_percent" gorm:"type:decimal(7,4)"`
	IsRoutedMismatch       bool     `json:"is_routed_mismatch" gorm:"not null"`
	// BankVersion, BankSHA256 and DetectorSHA256 name the reference bank a result
	// was scored against. They are additive nullable columns: rows written before
	// they existed keep an empty value and render as unknown, never as an older
	// or newer bank.
	BankVersion    string `json:"bank_version" gorm:"type:varchar(64);not null;default:''"`
	BankSHA256     string `json:"bank_sha256" gorm:"type:char(64);not null;default:''"`
	DetectorSHA256 string `json:"detector_sha256" gorm:"type:char(64);not null;default:''"`
	SampledAt              int64    `json:"sampled_at" gorm:"type:bigint;not null;index:ix_channel_fingerprint_fresh,priority:2"`
	Status                 string   `json:"status" gorm:"type:varchar(20);not null;index:ix_channel_fingerprint_fresh,priority:3"`
	ErrorCode              string   `json:"error_code" gorm:"type:varchar(32);not null;default:''"`
	CreatedAt              int64    `json:"-" gorm:"type:bigint;not null"`
	UpdatedAt              int64    `json:"-" gorm:"type:bigint;not null"`
}

func (ChannelModelFingerprint) TableName() string { return "channel_model_fingerprints" }

func ChannelModelFingerprintPairKey(channelID int, modelName string) (string, error) {
	if channelID <= 0 || !utf8.ValidString(modelName) || strings.TrimSpace(modelName) != modelName || modelName == "" || len(modelName) > 1024 || strings.ContainsRune(modelName, '\x00') {
		return "", errors.New("invalid channel model fingerprint identity")
	}
	digest := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%s", channelID, len(modelName), modelName)))
	return hex.EncodeToString(digest[:]), nil
}

func channelModelFingerprintConfiguration(channel *Channel, modelName string, allocation ChannelAllocation, source string) (string, string, error) {
	if channel == nil || channel.Id <= 0 || channel.Status != common.ChannelStatusEnabled || !slices.Contains(channel.GetModels(), modelName) || source != ChannelModelFingerprintSourceUpstream {
		return "", "", ErrChannelModelFingerprintStale
	}
	upstream, ok := channel.RoutingUpstreamModelNameForKey(max(allocation.Position, 0), modelName)
	if !ok {
		return "", "", ErrChannelModelFingerprintStale
	}
	// The configuration fence covers every non-credential setting that can
	// affect routing or the probe. The credential itself is represented only by
	// the existing opaque per-channel credential fingerprint.
	payload := struct {
		Type             int
		Status           int
		Models           string
		ModelMapping     string
		BaseURL          string
		KeyEntryID       int64
		KeyRevision      int64
		CredentialRef    string
		KeyScopeMode     string
		KeyModels        string
		KeyMapping       string
		KeyMappingMode   string
		UpstreamProtocol string
		Settings         string
		Parameters       string
		Headers          string
	}{
		Type: channel.Type, Status: channel.Status, Models: channel.Models,
		ModelMapping: channel.GetModelMapping(), BaseURL: channel.GetBaseURL(), KeyEntryID: allocation.EntryID,
		KeyRevision: allocation.Revision, CredentialRef: ChannelKeyFingerprint(allocation.Key),
		KeyScopeMode:     channel.ChannelInfo.MultiKeyScopeModes[allocation.Position],
		KeyModels:        strings.Join(channel.ChannelInfo.MultiKeyModels[allocation.Position], "\x00"),
		KeyMapping:       channel.ChannelInfo.MultiKeyModelMappings[allocation.Position],
		KeyMappingMode:   channel.ChannelInfo.MultiKeyModelMappingModes[allocation.Position],
		UpstreamProtocol: channel.ChannelInfo.MultiKeyUpstreamProtocols[allocation.Position], Settings: stringValue(channel.Setting),
		Parameters: stringValue(channel.ParamOverride), Headers: stringValue(channel.HeaderOverride),
	}
	encoded, err := common.Marshal(payload)
	if err != nil {
		return "", "", err
	}
	digest := sha256.Sum256(encoded)
	return upstream, hex.EncodeToString(digest[:]), nil
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func validFingerprintProbability(probability *float64) bool {
	return probability == nil || !math.IsNaN(*probability) && !math.IsInf(*probability, 0) && *probability >= 0 && *probability <= 1
}

func validFingerprintStatus(status, errorCode string) bool {
	switch status {
	case ChannelModelFingerprintRunning:
		return errorCode == ""
	case ChannelModelFingerprintCompleted:
		return errorCode == ""
	case ChannelModelFingerprintInconclusive:
		return errorCode == "" || errorCode == ChannelModelFingerprintErrInconclusive
	case ChannelModelFingerprintFailed:
		return errorCode == ChannelModelFingerprintErrProbeFailed || errorCode == ChannelModelFingerprintErrReferenceUnavailable || errorCode == ChannelModelFingerprintErrConfigurationChanged
	case ChannelModelFingerprintCancelled:
		return errorCode == ChannelModelFingerprintErrCancelled
	case ChannelModelFingerprintManual:
		return errorCode == ""
	case ChannelModelFingerprintMixed:
		return errorCode == ""
	default:
		return false
	}
}

func fingerprintMatchPercent(probability *float64) *float64 {
	if probability == nil || math.IsNaN(*probability) || math.IsInf(*probability, 0) || *probability < 0 || *probability > 1 {
		return nil
	}
	percent := *probability * 100
	return &percent
}

func IsChannelModelFingerprintFresh(sampledAt, now int64) bool {
	return sampledAt > 0 && sampledAt <= now && now-sampledAt <= ChannelModelFingerprintFreshSeconds
}

// RunActiveAt uses the same lease for manual rechecks and database claims.
func (snapshot *ChannelModelFingerprint) RunActiveAt(now int64) bool {
	return snapshot.Status == ChannelModelFingerprintRunning && snapshot.SampledAt > 0 &&
		(snapshot.SampledAt > now || now-snapshot.SampledAt < ChannelModelFingerprintRunLeaseSeconds)
}

// BeginChannelModelFingerprintRun locks the owner channel and replaces the
// exact pair with a new run fence before any upstream I/O is issued.
func BeginChannelModelFingerprintRun(ctx context.Context, channelID int, modelName string, allocation ChannelAllocation, source, jobID string) (*ChannelModelFingerprint, error) {
	pairKey, err := ChannelModelFingerprintPairKey(channelID, modelName)
	if err != nil || strings.TrimSpace(jobID) == "" || len(jobID) > 64 {
		return nil, ErrChannelModelFingerprintStale
	}
	var snapshot *ChannelModelFingerprint
	err = ChannelBudgetTransaction(ctx, channelID, func(tx *gorm.DB) error {
		var channel Channel
		if err := tx.First(&channel, channelID).Error; err != nil {
			return err
		}
		if err := ProjectChannelKeyEntries(tx, WithBatchedChannelKeyEntries(tx.Statement.Context), []*Channel{&channel}, false); err != nil {
			return err
		}
		effectiveAllocation, ok := channel.ChannelAllocationByPosition(allocation.Position)
		if !ok || allocation.EntryID <= 0 || allocation.Revision <= 0 ||
			effectiveAllocation.EntryID != allocation.EntryID || effectiveAllocation.Revision != allocation.Revision {
			// The credential captured before registry acceptance was rotated or
			// rescoped. Publishing a running row for it would describe a different
			// allocation than the one the caller will probe.
			return ErrChannelModelFingerprintStale
		}
		upstream, configurationDigest, err := channelModelFingerprintConfiguration(&channel, modelName, allocation, source)
		if err != nil {
			return err
		}
		var existing ChannelModelFingerprint
		lookupErr := lockForUpdate(tx).Where("pair_key = ?", pairKey).First(&existing).Error
		if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return lookupErr
		}
		now := common.GetTimestamp()
		if lookupErr == nil && existing.RunActiveAt(now) {
			return ErrChannelModelFingerprintRunInProgress
		}
		snapshot = &ChannelModelFingerprint{
			PairKey: pairKey, ChannelID: channelID, ModelName: modelName,
			RunID: common.GetUUID(), JobID: jobID, ConfigurationDigest: configurationDigest,
			KeyEntryID: allocation.EntryID, KeyRevision: allocation.Revision, Source: source,
			EffectiveUpstreamModel: upstream, IsRoutedMismatch: false,
			SampledAt: now, Status: ChannelModelFingerprintRunning, CreatedAt: now, UpdatedAt: now,
		}
		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "pair_key"}},
			DoUpdates: clause.Assignments(map[string]any{
				"run_id": snapshot.RunID, "job_id": snapshot.JobID, "configuration_digest": snapshot.ConfigurationDigest,
				"key_entry_id": snapshot.KeyEntryID, "key_revision": snapshot.KeyRevision, "source": snapshot.Source,
				"effective_upstream_model": snapshot.EffectiveUpstreamModel, "requested_probability": nil,
				"requested_match_percent": nil, "top_matched_model": "", "top_probability": nil,
				"top_match_percent": nil, "is_routed_mismatch": snapshot.IsRoutedMismatch,
				"bank_version": "", "bank_sha256": "", "detector_sha256": "",
				"sampled_at": now, "status": snapshot.Status, "error_code": "", "updated_at": now,
			}),
		}).Create(snapshot).Error
	})
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}

func CompleteChannelModelFingerprintRun(ctx context.Context, pairKey, runID, configurationDigest string, result ChannelModelFingerprint) (bool, error) {
	if pairKey == "" || runID == "" || result.PairKey != pairKey || result.RunID != runID ||
		!validFingerprintStatus(result.Status, result.ErrorCode) || !validFingerprintProbability(result.RequestedProbability) ||
		!validFingerprintProbability(result.TopProbability) {
		return false, errors.New("invalid channel model fingerprint result")
	}
	result.RequestedMatchPercent = fingerprintMatchPercent(result.RequestedProbability)
	result.TopMatchPercent = fingerprintMatchPercent(result.TopProbability)
	var updated bool
	err := ChannelBudgetTransaction(ctx, result.ChannelID, func(tx *gorm.DB) error {
		var stored ChannelModelFingerprint
		if err := lockForUpdate(tx).Where("pair_key = ? AND run_id = ?", pairKey, runID).First(&stored).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if stored.Status != ChannelModelFingerprintRunning {
			return nil
		}
		// configuration_changed is the terminal state of a run whose measured
		// configuration no longer matches the digest it began under. This is the
		// only writer here that releases the row for an immediate retry without
		// inventing a measurement, so a late result can never leave a running row
		// holding the pair until the lease expires.
		finishChanged := func() error {
			at := common.GetTimestamp()
			write := tx.Model(&ChannelModelFingerprint{}).
				Where("pair_key = ? AND run_id = ? AND status = ?", pairKey, runID, ChannelModelFingerprintRunning).
				Updates(map[string]any{
					"status": ChannelModelFingerprintFailed, "error_code": ChannelModelFingerprintErrConfigurationChanged,
					"updated_at": at,
				})
			if write.Error != nil {
				return write.Error
			}
			return nil
		}
		if stored.ConfigurationDigest != configurationDigest {
			// A newer run or configuration replaced the fence this result was
			// issued for; that successor owns the row and must not be touched.
			return nil
		}
		var channel Channel
		if err := tx.First(&channel, result.ChannelID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return finishChanged()
			}
			return err
		}
		if err := ProjectChannelKeyEntries(tx, WithBatchedChannelKeyEntries(tx.Statement.Context), []*Channel{&channel}, false); err != nil {
			return err
		}
		position := slices.Index(channel.KeyEntryIDs, stored.KeyEntryID)
		allocation, ok := channel.ChannelAllocationByPosition(position)
		if !ok || position < 0 || allocation.Revision != stored.KeyRevision {
			return finishChanged()
		}
		upstream, currentDigest, err := channelModelFingerprintConfiguration(&channel, stored.ModelName, allocation, stored.Source)
		if err != nil || currentDigest != configurationDigest || upstream != stored.EffectiveUpstreamModel {
			return finishChanged()
		}
		result.SampledAt = stored.SampledAt
		result.CreatedAt = stored.CreatedAt
		result.UpdatedAt = common.GetTimestamp()
		result.ModelName = stored.ModelName
		result.EffectiveUpstreamModel = stored.EffectiveUpstreamModel
		// The mismatch verdict is a terminal detection fact: the top-matched
		// reference model differs from the requested model. It is independent of
		// whether a rename mapping makes upstream differ from requested.
		result.IsRoutedMismatch = result.TopMatchedModel != "" && result.TopMatchedModel != stored.ModelName
		write := tx.Model(&ChannelModelFingerprint{}).Where("pair_key = ? AND run_id = ? AND configuration_digest = ? AND status = ?", pairKey, runID, configurationDigest, ChannelModelFingerprintRunning).Updates(map[string]any{
			"requested_probability": result.RequestedProbability, "requested_match_percent": result.RequestedMatchPercent,
			"top_matched_model": result.TopMatchedModel, "top_probability": result.TopProbability, "top_match_percent": result.TopMatchPercent,
			"is_routed_mismatch": result.IsRoutedMismatch,
			"bank_version": result.BankVersion, "bank_sha256": result.BankSHA256, "detector_sha256": result.DetectorSHA256,
			"status":             result.Status, "error_code": result.ErrorCode, "updated_at": result.UpdatedAt,
		})
		if write.Error != nil {
			return write.Error
		}
		updated = write.RowsAffected == 1
		return nil
	})
	return updated, err
}

// AbandonChannelModelFingerprintRun closes one exact run that can no longer
// publish (the job was stopped by a closed safety gate or its configuration
// changed mid-run) as configuration_changed. It only touches the matching run
// fence, so a successor run is never overwritten; it reports whether a row was
// released.
func AbandonChannelModelFingerprintRun(ctx context.Context, pairKey, runID string) (bool, error) {
	if pairKey == "" || runID == "" {
		return false, nil
	}
	write := dbWithContext(ctx).Model(&ChannelModelFingerprint{}).
		Where("pair_key = ? AND run_id = ? AND status = ?", pairKey, runID, ChannelModelFingerprintRunning).
		Updates(map[string]any{
			"status": ChannelModelFingerprintFailed, "error_code": ChannelModelFingerprintErrConfigurationChanged,
			"updated_at": common.GetTimestamp(),
		})
	if write.Error != nil {
		return false, write.Error
	}
	return write.RowsAffected == 1, nil
}

func DeleteChannelModelFingerprintSnapshotsTx(tx *gorm.DB, channelIDs []int) error {
	if len(channelIDs) == 0 {
		return nil
	}
	return tx.Where("channel_id IN ?", channelIDs).Delete(&ChannelModelFingerprint{}).Error
}

// DeleteChannelModelFingerprintModelsTx prunes the exact pairs one catalog
// write removed for one channel. It runs inside that write's own transaction, so
// a later re-add of the same model cannot revive the removed measurement.
func DeleteChannelModelFingerprintModelsTx(tx *gorm.DB, channelID int, modelNames []string) error {
	if channelID <= 0 || len(modelNames) == 0 {
		return nil
	}
	keys := make([]string, 0, len(modelNames))
	for _, modelName := range modelNames {
		key, err := ChannelModelFingerprintPairKey(channelID, modelName)
		if err != nil {
			return err
		}
		keys = append(keys, key)
	}
	return tx.Where("pair_key IN ?", keys).Delete(&ChannelModelFingerprint{}).Error
}
