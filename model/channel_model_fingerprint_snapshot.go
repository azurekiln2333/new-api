package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrChannelModelFingerprintNotFound = errors.New("channel model fingerprint snapshot does not exist")

// GetChannelModelFingerprint reads one exact latest snapshot row.
func GetChannelModelFingerprint(ctx context.Context, channelID int, modelName string) (*ChannelModelFingerprint, error) {
	pairKey, err := ChannelModelFingerprintPairKey(channelID, modelName)
	if err != nil {
		return nil, ErrChannelModelFingerprintNotFound
	}
	var snapshot ChannelModelFingerprint
	if err := dbWithContext(ctx).Where("pair_key = ?", pairKey).First(&snapshot).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrChannelModelFingerprintNotFound
		}
		return nil, err
	}
	return &snapshot, nil
}

// GetChannelModelFingerprintByJob resolves only the current run of a pair.
func GetChannelModelFingerprintByJob(ctx context.Context, channelID int, jobID string) (*ChannelModelFingerprint, error) {
	if channelID <= 0 || jobID == "" || len(jobID) > 64 {
		return nil, ErrChannelModelFingerprintNotFound
	}
	var snapshot ChannelModelFingerprint
	err := dbWithContext(ctx).Where("channel_id = ? AND job_id = ? AND source = ?", channelID, jobID, ChannelModelFingerprintSourceUpstream).Take(&snapshot).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	// A case-insensitive database collation must not alias job handles.
	if snapshot.JobID != jobID {
		return nil, ErrChannelModelFingerprintNotFound
	}
	return &snapshot, nil
}

// GetChannelModelFingerprintTx reads and locks one exact snapshot row inside an
// already-locked channel transaction. Mapping apply uses it to verify the same
// row the preview was built from, after the channel row is locked.
func GetChannelModelFingerprintTx(tx *gorm.DB, channelID int, modelName string) (*ChannelModelFingerprint, error) {
	pairKey, err := ChannelModelFingerprintPairKey(channelID, modelName)
	if err != nil {
		return nil, ErrChannelModelFingerprintNotFound
	}
	var snapshot ChannelModelFingerprint
	if err := lockForUpdate(tx).Where("pair_key = ?", pairKey).First(&snapshot).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrChannelModelFingerprintNotFound
		}
		return nil, err
	}
	return &snapshot, nil
}

// ListChannelModelFingerprints returns every current snapshot of one channel,
// with freshness resolved at read time. Untested models are absent.
func ListChannelModelFingerprints(ctx context.Context, channel *Channel, now int64) ([]ChannelModelFingerprintFreshAt, error) {
	items := []ChannelModelFingerprintFreshAt{}
	if channel == nil || channel.Id <= 0 {
		return items, nil
	}
	var rows []ChannelModelFingerprint
	if err := dbWithContext(ctx).Where("channel_id = ?", channel.Id).Order("model_name").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		items = append(items, ChannelModelFingerprintFreshAt{
			ChannelModelFingerprint: row, Revision: row.RunID,
			Fresh: IsChannelModelFingerprintFresh(row.SampledAt, now) && channel.CurrentSnapshotIsValid(&row),
		})
	}
	return items, nil
}

// ChannelModelFingerprintFreshAt annotates freshness for the administrator DTO
// without persisting a derived value.
type ChannelModelFingerprintFreshAt struct {
	ChannelModelFingerprint
	Fresh bool `json:"fresh"`
	// Revision is the opaque snapshot/run fence, not a channel revision.
	Revision string `json:"revision" gorm:"-"`
}

// ChannelFingerprintMappingRevision binds the exact snapshot run, current
// channel configuration, the requested target and removal choice. Any later
// change to one of them produces a different revision, so a stale preview
// cannot commit. It is an opaque fence, not a channel revision.
func ChannelFingerprintMappingRevision(channel *Channel, snapshot *ChannelModelFingerprint, detectedModel string, models []string, mapping map[string]string, removeRequested bool) (string, error) {
	if channel == nil || snapshot == nil {
		return "", ErrChannelModelFingerprintStale
	}
	mappingKeys := make([]string, 0, len(mapping))
	for key, target := range mapping {
		mappingKeys = append(mappingKeys, key+"\x00"+target)
	}
	slices.Sort(mappingKeys)
	payload := struct {
		PairKey       string
		RunID         string
		Digest        string
		KeyEntryID    int64
		KeyRevision   int64
		DetectedModel string
		Models        []string
		Mapping       []string
		RemoveRequest bool
		// ChannelMapping is the mapping as committed before the correction. It
		// makes an overwritten target part of the fence: a concurrent edit to any
		// other edge changes the digest even when the new target would not.
		ChannelMapping []string
	}{
		PairKey: snapshot.PairKey, RunID: snapshot.RunID, Digest: snapshot.ConfigurationDigest,
		KeyEntryID: snapshot.KeyEntryID, KeyRevision: snapshot.KeyRevision,
		DetectedModel: detectedModel, Models: models, Mapping: mappingKeys, RemoveRequest: removeRequested,
		ChannelMapping: channelFingerprintSortedMapping(channel.GetModelMapping()),
	}
	encoded, err := common.Marshal(payload)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

// channelFingerprintSortedMapping renders one mapping document as sorted
// key\x00value entries, so two byte-different JSON spellings of the same edges
// fence identically.
func channelFingerprintSortedMapping(raw string) []string {
	entries := []string{}
	if strings.TrimSpace(raw) == "" {
		return entries
	}
	parsed := map[string]string{}
	if common.UnmarshalJsonStr(raw, &parsed) != nil {
		return append(entries, "\x00invalid:"+raw)
	}
	for key, target := range parsed {
		entries = append(entries, key+"\x00"+target)
	}
	slices.Sort(entries)
	return entries
}

// IsFreshAt reports whether a stored sample may still drive a routing
// correction at now: it must be a completed measurement inside the 24-hour
// window. Exactly 24 hours is still fresh; one second later is not.
func (snapshot *ChannelModelFingerprint) IsFreshAt(now int64) bool {
	return snapshot != nil && snapshot.Status == ChannelModelFingerprintCompleted &&
		IsChannelModelFingerprintFresh(snapshot.SampledAt, now)
}

// CurrentSnapshotIsValid reports whether a stored sample still describes the
// channel's present configuration. A measurement is only applicable while the
// same provider address, mapping, model scope and measured allocation are in
// place; an edited address or a rotated Key invalidates it.
func (channel *Channel) CurrentSnapshotIsValid(snapshot *ChannelModelFingerprint) bool {
	if channel == nil || snapshot == nil || snapshot.ConfigurationDigest == "" {
		return false
	}
	return channel.PublicFingerprintSampleIsCurrent(*snapshot)
}

// FingerprintKeyResolvesModel reports whether a candidate channel configuration
// actually routes one source name to the expected target through the Key at the
// given entry. A replace-mode Key never parses the channel map and an overlay Key
// can shadow an edge, so a channel-level correction alone would not reach that
// Key's upstream request.
func (channel *Channel) FingerprintKeyResolvesModel(keyEntryID int64, source, expected string) bool {
	if channel == nil || keyEntryID <= 0 || source == "" || expected == "" {
		return false
	}
	position := slices.Index(channel.KeyEntryIDs, keyEntryID)
	if position < 0 {
		return false
	}
	resolved, ok := channel.RoutingUpstreamModelNameForKey(position, source)
	return ok && resolved == expected
}

// InvalidateChannelModelFingerprintPair removes one sampled pair after a mapping
// correction, so its old percentage is never reassigned to the new mapping.
func InvalidateChannelModelFingerprintPairTx(tx *gorm.DB, channelID int, modelName string) error {
	if channelID <= 0 || strings.TrimSpace(modelName) == "" {
		return nil
	}
	pairKey, err := ChannelModelFingerprintPairKey(channelID, modelName)
	if err != nil {
		return err
	}
	return tx.Where("pair_key = ?", pairKey).Delete(&ChannelModelFingerprint{}).Error
}
