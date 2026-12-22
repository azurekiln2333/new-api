package service

import (
	"context"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// CPA usage snapshots are the display source of truth. The in-memory list and
// usage caches only avoid upstream requests; a browser response always reflects
// what the database holds so a restart or another node sees the same numbers.

// cpaUsageMemoryTTL bounds the optional per-credential memory cache. The
// database row, not this TTL, decides what a client is shown.
const cpaUsageMemoryTTL = 5 * time.Minute

// attachUsageSnapshots reads one bulk snapshot query per source and overlays it
// onto the matching credentials. It never fails a list because snapshots are
// missing or unreadable: usage is display-only data.
func (client *CPAClient) attachUsageSnapshots(ctx context.Context, items []CPACredential) error {
	if len(items) == 0 {
		return nil
	}
	for index := range items {
		items[index].UsageSupported = CPAUsageSupported(items[index].Provider)
		items[index].UsageSnapshot = nil
	}
	bySource := make(map[int][]int)
	for index := range items {
		if items[index].SourceID > 0 && items[index].SourceRevision != "" {
			bySource[items[index].SourceID] = append(bySource[items[index].SourceID], index)
		}
	}
	for sourceID, indexes := range bySource {
		revision := items[indexes[0]].SourceRevision
		snapshots, err := model.GetCPAUsageSnapshots(ctx, client.database(), sourceID, revision)
		if err != nil {
			return err
		}
		for _, index := range indexes {
			row, ok := snapshots[items[index].AuthIndex]
			if ok {
				items[index].UsageSnapshot = cpaUsageSnapshotView(row)
			}
		}
	}
	return nil
}

// legacySourceID finds the CPASource row migrated from the legacy CPA options
// gate, matching the base URL normalized by model.NormalizeCPABaseURL.
func legacySourceID(ctx context.Context, database *gorm.DB, baseURL string) int {
	if baseURL == "" {
		return 0
	}
	sources, err := model.ListCPASources(ctx, database)
	if err != nil {
		return 0
	}
	for _, source := range sources {
		if source.BaseURL == baseURL {
			return source.Id
		}
	}
	return 0
}

// cpaUsageSnapshotView projects a stored row for the browser. Only the
// whitelisted usage JSON moves; tokens, management keys and upstream bodies are
// not in the row to begin with.
func cpaUsageSnapshotView(row *model.CPACredentialUsageSnapshot) *CPACredentialUsageSnapshotView {
	if row == nil {
		return nil
	}
	view := &CPACredentialUsageSnapshotView{
		FetchedAt: row.FetchedAt,
		ErrorCode: row.ErrorCode,
		ErrorAt:   row.ErrorAt,
	}
	if row.UsageJSON != "" {
		view.Usage = common.RawMessage(row.UsageJSON)
	}
	return view
}

// UsageSnapshots returns the stored snapshots of one source. It is the read
// path used by tests and callers that need the raw rows without a list.
func (client *CPAClient) UsageSnapshots(ctx context.Context, sourceID int, revision string) (map[string]*CPACredentialUsageSnapshotView, error) {
	rows, err := model.GetCPAUsageSnapshots(ctx, client.database(), sourceID, revision)
	if err != nil {
		return nil, err
	}
	views := make(map[string]*CPACredentialUsageSnapshotView, len(rows))
	for authIndex, row := range rows {
		views[authIndex] = cpaUsageSnapshotView(row)
	}
	return views, nil
}

// usageCacheWarm reports whether the memory cache currently holds this
// credential's usage. Tests use it to prove that a served snapshot comes from
// the database, not from a warm process cache.
func (client *CPAClient) usageCacheWarm(sourceID int, authIndex string) bool {
	client.mutex.Lock()
	defer client.mutex.Unlock()
	bucket, ok := client.sourceCaches[sourceID]
	if !ok {
		return false
	}
	entry, ok := bucket.cache["usage/"+authIndex]
	return ok && client.now().Before(entry.expiresAt)
}

// RefreshCredentialUsageWithSnapshot refreshes one credential and persists the
// outcome under the caller's source revision. A success stores the usage JSON
// and clears any previous error; a failure stores only the error class so the
// last good usage survives. force bypasses the memory cache.
func (client *CPAClient) RefreshCredentialUsageWithSnapshot(ctx context.Context, sourceID int, revision, authIndex string, force bool) (*CPACredentialUsageSnapshotView, error) {
	if sourceID <= 0 || authIndex == "" || len(authIndex) > 128 || strings.ContainsAny(authIndex, "/\\\x00\r\n") {
		return nil, ErrCPACredentialNotFound
	}
	view, err := model.CheckCPASourceRequest(ctx, sourceID, client.database())
	if err != nil {
		return nil, err
	}
	if view.Revision != revision {
		return nil, model.ErrCPASettingsChanged
	}
	if force {
		client.forgetUsageCache(sourceID, authIndex)
	}
	listed, err := client.ListSourceCredentials(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	var credential *CPACredential
	for index := range listed.Items {
		if listed.Items[index].AuthIndex == authIndex {
			credential = &listed.Items[index]
			break
		}
	}
	if credential == nil || credential.Disabled {
		return nil, ErrCPACredentialNotFound
	}
	if !CPAUsageSupported(credential.Provider) {
		return nil, ErrCPAUsageUnsupported
	}
	outcome := client.fetchUsageOutcome(ctx, sourceID, revision, *credential)
	if writeErr := client.saveUsageOutcome(ctx, sourceID, revision, authIndex, credential.Provider, outcome); writeErr != nil {
		return nil, writeErr
	}
	stored, err := model.GetCPAUsageSnapshots(ctx, client.database(), sourceID, revision)
	if err != nil {
		return nil, err
	}
	return cpaUsageSnapshotView(stored[authIndex]), nil
}

// forgetUsageCache drops the optional memory cache entry for one credential so
// (authIndex, "refresh-usage") cannot serve numbers a forced refresh replaces.
func (client *CPAClient) forgetUsageCache(sourceID int, authIndex string) {
	client.mutex.Lock()
	defer client.mutex.Unlock()
	bucket, ok := client.sourceCaches[sourceID]
	if !ok {
		return
	}
	delete(bucket.cache, "usage/"+authIndex)
}

// cpaUsageOutcome is one refresh result before persistence: either usage JSON
// or a classified error, never both.
type cpaUsageOutcome struct {
	usageJSON string
	errorCode string
	err       error
	usage     *AccountUsageSnapshot
}

// fetchUsageOutcome runs the provider probe and classifies the result. A
// provider-level failure (auth, rate_limit, response) is persisted as an error
// class that keeps the last good usage; only management/transport failures are
// returned to the caller.
func (client *CPAClient) fetchUsageOutcome(ctx context.Context, sourceID int, revision string, credential CPACredential) cpaUsageOutcome {
	usage, class, err := client.fetchUsage(ctx, sourceID, revision, credential)
	outcome := cpaUsageOutcome{errorCode: class, err: err, usage: usage}
	if class != "" {
		return outcome
	}
	if err != nil || usage == nil {
		return outcome
	}
	encoded, encodeErr := common.Marshal(usage)
	if encodeErr != nil {
		outcome.errorCode, outcome.err = cpaUsageResponseError, ErrCPAResponse
		return outcome
	}
	outcome.usageJSON = string(encoded)
	return outcome
}

// saveUsageOutcome persists one outcome under the given revision. A superseded
// revision means another write already belongs to the new source settings, so
// the caller reports ErrCPASettingsChanged instead of a silent success.
func (client *CPAClient) saveUsageOutcome(ctx context.Context, sourceID int, revision, authIndex, provider string, outcome cpaUsageOutcome) error {
	now := client.now().Unix()
	write := model.CPAUsageSnapshotWrite{
		SourceID: sourceID, AuthIndex: authIndex, Provider: cpaUsageProvider(provider), Revision: revision,
	}
	if outcome.errorCode != "" {
		write.ErrorCode, write.ErrorAt = outcome.errorCode, now
	} else {
		write.UsageJSON, write.FetchedAt = outcome.usageJSON, now
	}
	written, err := model.SaveCPAUsageSnapshot(ctx, client.database(), write)
	if err != nil {
		return err
	}
	if !written {
		return model.ErrCPASettingsChanged
	}
	return nil
}

