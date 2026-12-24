package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/lmfp"
)

// Fingerprint bank sources reported to the console.
const (
	FingerprintBankSourceBuiltin   = "builtin"
	FingerprintBankSourceOfficial  = "official"
	FingerprintBankSourceDirectory = "directory"
)

// Errors surfaced to the console instead of an internal cause.
var (
	ErrFingerprintBankDirectoryOverride = errors.New("FINGERPRINT_DATA_DIR is set, so the reference bank is read from that directory")
	ErrFingerprintBankChanged           = errors.New("the published reference bank changed; check again before updating")
)

// FingerprintBankStatus is the bank identity the console and the channel
// details show. It never carries the detector bytes.
type FingerprintBankStatus struct {
	Source         string `json:"source"`
	BuiltAt        string `json:"built_at"`
	ModelCount     int    `json:"model_count"`
	BankSHA256     string `json:"bank_sha256"`
	DetectorSHA256 string `json:"detector_sha256"`
	DirectoryOver  bool   `json:"directory_override"`
	DisabledReason string `json:"disabled_reason,omitempty"`
	LastError      string `json:"last_error,omitempty"`
	// StoredBankID is the stored row scoring now uses; 0 means the built-in bank.
	StoredBankID int64 `json:"stored_bank_id,omitempty"`
}

// FingerprintBankCheck reports the comparison with the published release.
type FingerprintBankCheck struct {
	FingerprintBankStatus
	UpToDate      bool                   `json:"up_to_date"`
	AddedModels   int                    `json:"added_models"`
	RemovedModels int                    `json:"removed_models"`
	Latest        *FingerprintBankStatus `json:"latest,omitempty"`
}

// The runtime detector and its published identity load together. A swap only
// happens after the bank is committed and the SDK has accepted it, so an
// in-flight check keeps the detector it started with.
var fingerprintBankState struct {
	mu sync.Mutex
	// detector is the last successfully loaded official bank. Nil means the
	// built-in bank is in use.
	detector *lmfp.Detector
	status   FingerprintBankStatus
	// loadedSelection names what status and detector describe, so a selection
	// change alone forces a reload.
	loadedSelection string
	// lastError is the reason the latest load failed; it stays visible until a
	// load succeeds.
	lastError string
}

// currentFingerprintBankStatus reports the status the console shows, resolving
// the selected bank when the cache is cold.
func currentFingerprintBankStatus() FingerprintBankStatus {
	_, status := fingerprintBankCurrentState(context.Background())
	fingerprintBankState.mu.Lock()
	defer fingerprintBankState.mu.Unlock()
	status.LastError = fingerprintBankState.lastError
	return status
}

// FingerprintBankStatusSnapshot reports the bank currently used for scoring.
func FingerprintBankStatusSnapshot() FingerprintBankStatus {
	_, status := fingerprintBankCurrentState(context.Background())
	fingerprintBankState.mu.Lock()
	defer fingerprintBankState.mu.Unlock()
	status.LastError = fingerprintBankState.lastError
	return status
}

// fingerprintBankStatusFromDetector describes one loaded detector.
func fingerprintBankStatusFromDetector(detector *lmfp.Detector) FingerprintBankStatus {
	if detector == nil {
		return FingerprintBankStatus{Source: FingerprintBankSourceBuiltin}
	}
	bank, det := detector.Checksums()
	return FingerprintBankStatus{
		Source:         detector.Source(),
		BuiltAt:        detector.Version(),
		ModelCount:     detector.ModelCount(),
		BankSHA256:     bank,
		DetectorSHA256: det,
	}
}

// fingerprintBankDirectoryOverride reports whether the operator pinned a data
// directory, which keeps priority over any stored bank.
func fingerprintBankDirectoryOverride() bool {
	return strings.TrimSpace(common.GetEnvOrDefaultString("FINGERPRINT_DATA_DIR", "")) != ""
}

// loadFingerprintBankDetector resolves the reference bank in priority order:
// the operator directory, the active stored bank, then the built-in bank. A
// selection that cannot be resolved falls back to the built-in bank and records
// the reason, but a failed selection read keeps the detector already loaded: a
// transient database error must not change what scoring compares against.
func loadFingerprintBankDetector(ctx context.Context) (*lmfp.Detector, FingerprintBankStatus) {
	selection, selectErr := fingerprintBankSelection(ctx)
	fingerprintBankState.mu.Lock()
	defer fingerprintBankState.mu.Unlock()
	if selectErr != nil {
		fingerprintBankState.lastError = selectErr.Error()
		if fingerprintBankState.loadedSelection == "" {
			// Nothing has ever loaded, so the built-in bank is the only option.
			fingerprintBankState.detector = nil
			fingerprintBankState.status = builtinFingerprintBankStatus()
		}
		status := fingerprintBankState.status
		status.LastError = fingerprintBankState.lastError
		return fingerprintBankState.detector, status
	}
	if fingerprintBankState.detector != nil && fingerprintBankState.loadedSelection == selection {
		fingerprintBankState.lastError = ""
		status := fingerprintBankState.status
		status.LastError = ""
		return fingerprintBankState.detector, status
	}
	if selection == "" {
		fingerprintBankState.detector = nil
		fingerprintBankState.loadedSelection = selection
		fingerprintBankState.status = builtinFingerprintBankStatus()
		fingerprintBankState.lastError = ""
		return nil, fingerprintBankState.status
	}
	detector, storedID, err := loadStoredFingerprintBank(ctx, selection)
	if err != nil {
		fingerprintBankState.detector = nil
		fingerprintBankState.loadedSelection = selection
		fingerprintBankState.status = builtinFingerprintBankStatus()
		fingerprintBankState.lastError = err.Error()
		status := fingerprintBankState.status
		status.LastError = fingerprintBankState.lastError
		return nil, status
	}
	fingerprintBankState.detector = detector
	fingerprintBankState.loadedSelection = selection
	fingerprintBankState.status = fingerprintBankStatusFromDetector(detector)
	fingerprintBankState.status.StoredBankID = storedID
	fingerprintBankState.lastError = ""
	return detector, fingerprintBankState.status
}

// fingerprintBankSelection reads the authoritative selection from the database
// and renders it as the value loadFingerprintBankDetector keys its cache by.
// The database is the only source of truth: a node applies the fingerprint sync
// topic before its options topic, so this node's option map can still be stale.
func fingerprintBankSelection(ctx context.Context) (string, error) {
	bankID, err := model.ActiveFingerprintBankSelection(ctx)
	if err != nil {
		return "", err
	}
	if bankID <= 0 {
		return "", nil
	}
	return strconv.FormatInt(bankID, 10), nil
}

// builtinFingerprintBankStatus describes the bank compiled into the binary, so
// the console can always show its build time, model count and checksum even
// when no release has been adopted yet.
func builtinFingerprintBankStatus() FingerprintBankStatus {
	detector, err := lmfp.Load(context.Background(), lmfp.Options{})
	if err != nil {
		return FingerprintBankStatus{Source: FingerprintBankSourceBuiltin}
	}
	status := fingerprintBankStatusFromDetector(detector)
	status.Source = FingerprintBankSourceBuiltin
	return status
}

// loadStoredFingerprintBank reads one stored bank and loads it through the SDK.
// Stored content is re-verified, so database damage fails closed.
func loadStoredFingerprintBank(ctx context.Context, selection string) (*lmfp.Detector, int64, error) {
	bank, detectorBytes, err := model.ReadFingerprintBankBySelection(ctx, selection)
	if err != nil {
		return nil, 0, err
	}
	detector, err := lmfp.LoadBank(ctx, []byte(bank.BankJSON), detectorBytes)
	if err != nil {
		return nil, 0, err
	}
	return detector, bank.ID, nil
}

// loadFingerprintDetectorWithStatus resolves the detector and keeps status in
// step with it. The operator directory keeps absolute priority.
func fingerprintBankCurrentState(ctx context.Context) (*lmfp.Detector, FingerprintBankStatus) {
	if fingerprintBankDirectoryOverride() {
		return nil, FingerprintBankStatus{Source: FingerprintBankSourceDirectory, DirectoryOver: true,
			DisabledReason: ErrFingerprintBankDirectoryOverride.Error()}
	}
	return loadFingerprintBankDetector(ctx)
}

// fingerprintBankReload is the node sync action: it reloads the selected bank
// and reports a failed load, so the node's sync row shows the reason.
func fingerprintBankReload(ctx context.Context) error {
	if fingerprintBankDirectoryOverride() {
		return nil
	}
	_, status := loadFingerprintBankDetector(ctx)
	if status.LastError != "" {
		return errors.New(status.LastError)
	}
	return nil
}

// ReloadFingerprintBank is the registered node sync action for the bank topic.
func ReloadFingerprintBank(ctx context.Context) error {
	return fingerprintBankReload(ctx)
}

// ReloadFingerprintBankStartup loads the selected bank once before the node
// accepts work, so the first check does not pay the load and a failure is
// reported through the sync state.
func ReloadFingerprintBankStartup(ctx context.Context) {
	fingerprintBankStartupLoad(ctx)
}

// fingerprintBankCheck compares the active bank with the published release
// without persisting anything. Only a bundle read is needed: the detector is
// downloaded by the update the administrator confirms afterwards. A pinned data
// directory keeps priority, so a direct call cannot bypass the page's disabled
// button and report a diff against the wrong bank.
func fingerprintBankCheck(ctx context.Context, fetcher *fingerprintBankFetcher) (*FingerprintBankCheck, error) {
	if fingerprintBankDirectoryOverride() {
		return nil, ErrFingerprintBankDirectoryOverride
	}
	ctx, cancel := context.WithTimeout(ctx, fingerprintBankCheckTimeout)
	defer cancel()
	current := FingerprintBankStatusSnapshot()
	check := &FingerprintBankCheck{FingerprintBankStatus: current}
	if fetcher == nil {
		fetcher = newFingerprintBankFetcher()
	}
	var failures []string
	for _, source := range fetcher.sources {
		bundleBytes, err := fetcher.get(ctx, source, "bundle.json", fingerprintBankMaxBundleBytes, fingerprintBankBundleTimeout)
		if err != nil {
			failures = append(failures, source+" ("+err.Error()+")")
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, fmt.Errorf("the update check timed out after %s: %s", fingerprintBankCheckTimeout, strings.Join(failures, ", "))
			}
			continue
		}
		bundle, err := lmfp.ParseBundle(bundleBytes)
		if err != nil {
			failures = append(failures, source+" ("+err.Error()+")")
			continue
		}
		latest := FingerprintBankStatus{
			Source:         FingerprintBankSourceOfficial,
			BuiltAt:        bundle.BuiltAt,
			ModelCount:     len(bundle.Models),
			BankSHA256:     fingerprintDigestHex(bundleBytes),
			DetectorSHA256: bundle.Detector().SHA256,
		}
		check.Latest = &latest
		check.UpToDate = current.BankSHA256 != "" && current.BankSHA256 == latest.BankSHA256
		if current.BankSHA256 == "" {
			// The built-in bank is a published release too; its identity decides.
			check.UpToDate = current.BuiltAt == latest.BuiltAt
		}
		check.AddedModels, check.RemovedModels = fingerprintBankModelDiff(current, latest, bundle)
		return check, nil
	}
	return nil, fmt.Errorf("the published reference bank could not be read: %s", strings.Join(failures, ", "))
}

// fingerprintBankModelDiff counts the reference models a release adds or
// removes. The built-in bank's model list comes from the loaded detector, so
// both sides are comparable.
func fingerprintBankModelDiff(current, latest FingerprintBankStatus, bundle *lmfp.Bundle) (int, int) {
	currentIDs := currentModelIDs()
	latestIDs := make([]string, len(bundle.Models))
	for i, item := range bundle.Models {
		latestIDs[i] = item.ID
	}
	added, removed := 0, 0
	for _, id := range latestIDs {
		if !slices.Contains(currentIDs, id) {
			added++
		}
	}
	for _, id := range currentIDs {
		if !slices.Contains(latestIDs, id) {
			removed++
		}
	}
	return added, removed
}

// currentModelIDs lists the reference models the active bank ranks against.
func currentModelIDs() []string {
	if detector, _ := loadFingerprintDetector(context.Background()); detector != nil {
		if ids := detector.ModelIDs(); len(ids) > 0 {
			return ids
		}
	}
	return nil
}

// fingerprintBankUpdate downloads, verifies and adopts the published release.
// The stored bank is committed and activated in one selection write before the
// process swaps its detector, so a restart and every other instance load the
// same content.
func fingerprintBankUpdate(ctx context.Context, fetcher *fingerprintBankFetcher, actorID int) (FingerprintBankStatus, error) {
	return fingerprintBankUpdateWithActivation(ctx, fetcher, actorID, fingerprintBankActivate)
}

// Warning text in the status asks the console to show the committed bank with
// a local activation warning instead of a failed update.
const fingerprintBankActivationWarning = "The reference bank was updated, but this instance could not load it locally: "

// fingerprintBankActivateFunc loads a committed selection into this process.
// It returns the warning text when a local read fails after the commit.
type fingerprintBankActivateFunc func(ctx context.Context, id int64) (string, error)

func fingerprintBankActivate(ctx context.Context, id int64) (string, error) {
	_, status, err := activateFingerprintBank(ctx, id)
	if err != nil {
		return fingerprintBankActivationWarning + status.LastError, err
	}
	return "", nil
}

// fingerprintBankUpdateWithActivation downloads, verifies and adopts the
// published release. The local SDK load is finished before the selection is
// committed, so a committed update is never undone by a local activation glitch
// and the next source is never tried after that commit.
func fingerprintBankUpdateWithActivation(ctx context.Context, fetcher *fingerprintBankFetcher, actorID int, activate fingerprintBankActivateFunc) (FingerprintBankStatus, error) {
	if fingerprintBankDirectoryOverride() {
		return FingerprintBankStatusSnapshot(), ErrFingerprintBankDirectoryOverride
	}
	if fetcher == nil {
		fetcher = newFingerprintBankFetcher()
	}
	ctx, cancel := context.WithTimeout(ctx, fingerprintBankUpdateTimeout)
	defer cancel()
	var failures []string
	for _, source := range fetcher.sources {
		release, err := fetcher.fetch(ctx, source)
		if err != nil {
			failures = append(failures, source+" ("+err.Error()+")")
			continue
		}
		if fetcher.expectedDetector != "" && release.bundleID.Detector().SHA256 != strings.ToLower(fetcher.expectedDetector) {
			return FingerprintBankStatusSnapshot(), ErrFingerprintBankChanged
		}
		var loaded *lmfp.Detector
		// The SDK must accept the release before it is stored: a bank that
		// cannot score is never adopted.
		loaded, err = lmfp.LoadBank(ctx, release.bundle, release.detector)
		if err != nil {
			failures = append(failures, source+" ("+err.Error()+")")
			continue
		}
		bank := &model.FingerprintBank{
			BuiltAt:        release.bundleID.BuiltAt,
			ModelCount:     len(release.bundleID.Models),
			BankSHA256:     fingerprintDigestHex(release.bundle),
			DetectorSHA256: fingerprintDigestHex(release.detector),
			BankJSON:       string(release.bundle),
			Source:         model.FingerprintBankSourceOfficial,
			CreatedBy:      actorID,
		}
		if err := model.CreateFingerprintBank(ctx, bank, release.detector, 512*1024); err != nil {
			failures = append(failures, source+" ("+err.Error()+")")
			continue
		}
		if err := model.SetActiveFingerprintBank(ctx, bank.ID); err != nil {
			failures = append(failures, source+" ("+err.Error()+")")
			continue
		}
		// Everything that can fail before the commit has passed. The selection
		// is authoritative, so from here on this source is final: a local read
		// failure never switches to another release.
		warning, activationErr := activate(ctx, bank.ID)
		status := fingerprintBankStatusFromDetector(loaded)
		status.StoredBankID = bank.ID
		if activationErr != nil {
			status.LastError = warning
		} else {
			status.LastError = ""
		}
		return status, nil
	}
	SyncTopicLoadFailed(model.SyncTopicFingerprintBank, errors.New(strings.Join(failures, "; ")))
	return FingerprintBankStatusSnapshot(), fmt.Errorf("the reference bank update failed: %s", strings.Join(failures, ", "))
}

// activateFingerprintBank loads the committed selection into this process.
func activateFingerprintBank(ctx context.Context, id int64) (*lmfp.Detector, FingerprintBankStatus, error) {
	fingerprintBankState.mu.Lock()
	fingerprintBankState.loadedSelection = ""
	fingerprintBankState.detector = nil
	fingerprintBankState.mu.Unlock()
	detector, status := loadFingerprintBankDetector(ctx)
	if status.LastError != "" || detector == nil {
		return nil, status, errors.New(status.LastError)
	}
	return detector, status, nil
}

// fingerprintBankReset returns every instance to the built-in bank. Stored
// releases stay, so an administrator can re-adopt one without downloading it
// again.
func fingerprintBankReset(ctx context.Context) (FingerprintBankStatus, error) {
	if fingerprintBankDirectoryOverride() {
		return FingerprintBankStatusSnapshot(), ErrFingerprintBankDirectoryOverride
	}
	if err := model.SetActiveFingerprintBank(ctx, 0); err != nil {
		return FingerprintBankStatusSnapshot(), err
	}
	fingerprintBankState.mu.Lock()
	fingerprintBankState.loadedSelection = ""
	fingerprintBankState.detector = nil
	fingerprintBankState.status = builtinFingerprintBankStatus()
	fingerprintBankState.lastError = ""
	status := fingerprintBankState.status
	fingerprintBankState.mu.Unlock()
	return status, nil
}

// FingerprintBankStoredList reports the releases kept for re-adoption.
func FingerprintBankStoredList(ctx context.Context, limit int) ([]model.FingerprintBank, error) {
	return model.ListFingerprintBanks(ctx, limit)
}

// CheckFingerprintBank compares the active bank with the published release.
func CheckFingerprintBank(ctx context.Context, fetcher *fingerprintBankFetcher) (*FingerprintBankCheck, error) {
	return fingerprintBankCheck(ctx, fetcher)
}

// fingerprintBankStartupLoad loads the selected bank once during startup and
// records a failure, so the node registry shows it and a later reload repairs it.
func fingerprintBankStartupLoad(ctx context.Context) {
	if fingerprintBankDirectoryOverride() {
		return
	}
	_, status := loadFingerprintBankDetector(ctx)
	if status.LastError != "" {
		SyncTopicLoadFailed(model.SyncTopicFingerprintBank, errors.New(status.LastError))
	}
}
