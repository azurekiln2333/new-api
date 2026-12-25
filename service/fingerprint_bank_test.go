package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/lmfp"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// publishedBankFixture is one complete published release: bundle.json plus the
// zstd-compressed detector parts its files section names.
type publishedBankFixture struct {
	builtAt   string
	bundle    []byte
	detector  []byte
	parts     map[string][]byte
	partNames []string
}

// newPublishedBankFixture rebuilds a genuinely loadable detector for a new
// build time, matching the layout the SDK reads.
func newPublishedBankFixture(t *testing.T, builtAt string, modelIDs []string) *publishedBankFixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "pkg", "lmfp", "data", "shared_detector.bin"))
	require.NoError(t, err)
	headerLen := binary.LittleEndian.Uint32(raw[:4])
	start := (4 + int(headerLen) + 3) / 4 * 4
	var header map[string]any
	require.NoError(t, json.Unmarshal(raw[4:4+int(headerLen)], &header))
	header["bank_built_at"] = builtAt
	if modelIDs != nil {
		header["model_ids"] = modelIDs
	}
	encodedHeader, err := json.Marshal(header)
	require.NoError(t, err)
	padded := (len(encodedHeader) + 3) / 4 * 4
	decoded := make([]byte, 4, 4+padded+len(raw)-start)
	binary.LittleEndian.PutUint32(decoded, uint32(len(encodedHeader)))
	decoded = append(decoded, encodedHeader...)
	decoded = append(decoded, make([]byte, padded-len(encodedHeader))...)
	decoded = append(decoded, raw[start:]...)

	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	require.NoError(t, err)
	compressed := encoder.EncodeAll(decoded, nil)
	encoder.Close()

	// Two parts keep the multi-part merge path exercised.
	mid := len(compressed) / 2
	names := []string{"shared_detector.bin.0.zst", "shared_detector.bin.1.zst"}
	fixture := &publishedBankFixture{
		builtAt:   builtAt,
		detector:  decoded,
		parts:     map[string][]byte{names[0]: compressed[:mid], names[1]: compressed[mid:]},
		partNames: names,
	}
	fixture.bundle = bundleJSONFor(t, builtAt, fixture.parts, names, decoded, modelIDs)
	return fixture
}

func bundleJSONFor(t *testing.T, builtAt string, parts map[string][]byte, names []string, detector []byte, modelIDs []string) []byte {
	t.Helper()
	vendored, err := os.ReadFile(filepath.Join("..", "pkg", "lmfp", "data", "unified_bank.json"))
	require.NoError(t, err)
	var bundle map[string]any
	require.NoError(t, json.Unmarshal(vendored, &bundle))
	bundle["built_at"] = builtAt
	if modelIDs != nil {
		models := bundle["models"].([]any)
		require.Len(t, modelIDs, len(models))
		for i, id := range modelIDs {
			models[i].(map[string]any)["id"] = id
		}
	}
	bytesTotal := 0
	for _, name := range names {
		bytesTotal += len(parts[name])
	}
	files := bundle["files"].(map[string]any)
	det := files["shared_detector.bin"].(map[string]any)
	det["parts"] = names
	det["bytes"] = bytesTotal
	det["sha256"] = fingerprintBankSHA256Hex(detector)
	encoded, err := json.Marshal(bundle)
	require.NoError(t, err)
	return encoded
}

func fingerprintBankSHA256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// newPublishedBankServer serves one fixture under the published /data/ layout.
func newPublishedBankServer(t *testing.T, fixture *publishedBankFixture) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/data/bundle.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(fixture.bundle)
	})
	for name, content := range fixture.parts {
		content := content
		mux.HandleFunc("/data/chunks/"+name, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(content)
		})
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

// useFingerprintBankTestDB installs the bank tables on the isolated test
// database and restores the in-memory fingerprint state afterwards.
func useFingerprintBankTestDB(t *testing.T) {
	t.Helper()
	database := useNodeSync(t)
	require.NoError(t, database.AutoMigrate(&model.FingerprintBank{}, &model.FingerprintBankChunk{},
		&model.SystemTask{}, &model.SystemTaskLock{}, &model.AuditEventOutbox{}, &model.AuditLog{}))
	t.Cleanup(func() {
		require.NoError(t, database.Migrator().DropTable(&model.FingerprintBank{}, &model.FingerprintBankChunk{},
			&model.SystemTask{}, &model.SystemTaskLock{}, &model.AuditEventOutbox{}, &model.AuditLog{}))
	})
	resetFingerprintBankState()
	t.Cleanup(resetFingerprintBankState)
}

func resetFingerprintBankState() {
	fingerprintBankState.mu.Lock()
	fingerprintBankState.detector = nil
	fingerprintBankState.status = FingerprintBankStatus{}
	fingerprintBankState.loadedSelection = ""
	fingerprintBankState.mu.Unlock()
}

// staleFingerprintBankOption rewrites this process's copy of the selection
// option, the way a node that has not yet applied the options topic still holds
// an older value. The database stays authoritative.
func staleFingerprintBankOption(t *testing.T, value string) {
	t.Helper()
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	previous, had := common.OptionMap[model.FingerprintBankActiveOptionKey]
	common.OptionMap[model.FingerprintBankActiveOptionKey] = value
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		defer common.OptionMapRWMutex.Unlock()
		if had {
			common.OptionMap[model.FingerprintBankActiveOptionKey] = previous
			return
		}
		delete(common.OptionMap, model.FingerprintBankActiveOptionKey)
	})
}

// testFetcher builds the production fetcher semantics (bounded reads, no
// redirects) against a local test server instead of the two fixed official
// hosts.
func testFetcher(sources ...string) *fingerprintBankFetcher {
	return &fingerprintBankFetcher{
		client:  &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		sources: sources,
	}
}

func mustVendoredModelIDs(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "pkg", "lmfp", "data", "unified_bank.json"))
	require.NoError(t, err)
	bundle, err := lmfp.ParseBundle(raw)
	require.NoError(t, err)
	ids := make([]string, len(bundle.Models))
	for i, item := range bundle.Models {
		ids[i] = item.ID
	}
	return ids
}

// fingerprintBankAdoptForTest stores and activates one fixture through the
// production adoption path.
func fingerprintBankAdoptForTest(t *testing.T, fixture *publishedBankFixture) error {
	t.Helper()
	server := newPublishedBankServer(t, fixture)
	_, err := fingerprintBankUpdate(context.Background(), testFetcher(server.URL+"/data/"), 7)
	require.NoError(t, err)
	return nil
}

func TestFingerprintBankCheckReportsUpToDate(t *testing.T) {
	useFingerprintBankTestDB(t)
	current := newPublishedBankFixture(t, "2026-12-22T02:55:47Z", nil)
	server := newPublishedBankServer(t, current)
	fetcher := testFetcher(server.URL + "/data/")

	require.NoError(t, fingerprintBankAdoptForTest(t, current))
	status, err := fingerprintBankCheck(context.Background(), fetcher)
	require.NoError(t, err)
	assert.True(t, status.UpToDate)
	assert.Equal(t, current.builtAt, status.BuiltAt)
	assert.Empty(t, status.LastError)
}

func TestFingerprintBankCheckDiffsNewVersion(t *testing.T) {
	useFingerprintBankTestDB(t)
	require.NoError(t, fingerprintBankAdoptForTest(t, newPublishedBankFixture(t, "2026-12-22T02:55:47Z", nil)))

	// The new release adds one model and drops one, keeping detector order.
	vendored := mustVendoredModelIDs(t)
	newIDs := append([]string{"brand-new-model"}, vendored[1:]...)
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", newIDs)
	server := newPublishedBankServer(t, latest)
	fetcher := testFetcher(server.URL + "/data/")

	status, err := fingerprintBankCheck(context.Background(), fetcher)
	require.NoError(t, err)
	assert.False(t, status.UpToDate)
	require.NotNil(t, status.Latest)
	assert.Equal(t, "2026-12-23T00:00:00Z", status.Latest.BuiltAt)
	assert.Equal(t, 1, status.AddedModels)
	assert.Equal(t, 1, status.RemovedModels)
	// A check never persists or activates the new release.
	active, err := model.ActiveFingerprintBank(context.Background())
	require.NoError(t, err)
	require.NotNil(t, active)
	assert.Equal(t, "2026-12-22T02:55:47Z", active.BuiltAt)
}

func TestFingerprintBankCheckHonoursDirectoryOverride(t *testing.T) {
	useFingerprintBankTestDB(t)
	t.Setenv("FINGERPRINT_DATA_DIR", t.TempDir())
	fetcher := testFetcher("https://example.invalid/data/")

	_, err := fingerprintBankCheck(context.Background(), fetcher)
	require.ErrorIs(t, err, ErrFingerprintBankDirectoryOverride)
}

func TestFingerprintBankCheckBoundsTheWholeCheck(t *testing.T) {
	useFingerprintBankTestDB(t)
	previous := fingerprintBankCheckTimeout
	fingerprintBankCheckTimeout = 80 * time.Millisecond
	t.Cleanup(func() { fingerprintBankCheckTimeout = previous })

	hang := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(hang)
		server.Close()
	})
	fetcher := testFetcher(server.URL+"/data/", server.URL+"/mirror/")

	_, err := fingerprintBankCheck(context.Background(), fetcher)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out after")
}

func TestFingerprintBankUpdateAdoptsAndPersists(t *testing.T) {
	useFingerprintBankTestDB(t)
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	server := newPublishedBankServer(t, latest)
	fetcher := testFetcher(server.URL + "/data/")

	status, err := fingerprintBankUpdate(context.Background(), fetcher, 7)
	require.NoError(t, err)
	assert.Equal(t, "official", status.Source)
	assert.Equal(t, latest.builtAt, status.BuiltAt)
	assert.Equal(t, len(mustVendoredModelIDs(t)), status.ModelCount)
	assert.Equal(t, fingerprintBankSHA256Hex(latest.bundle), status.BankSHA256)
	assert.Equal(t, fingerprintBankSHA256Hex(latest.detector), status.DetectorSHA256)

	// The stored bank is what a restarted instance loads from the database.
	detector, err := loadFingerprintDetector(context.Background())
	require.NoError(t, err)
	assert.Equal(t, latest.builtAt, detector.Version())
	assert.Equal(t, "official", detector.Source())
	bank, bankSum := detector.Checksums()
	assert.Equal(t, status.BankSHA256, bank)
	assert.Equal(t, status.DetectorSHA256, bankSum)
}

func TestFingerprintBankUpdateRejectsChecksumMismatch(t *testing.T) {
	useFingerprintBankTestDB(t)
	require.NoError(t, fingerprintBankAdoptForTest(t, newPublishedBankFixture(t, "2026-12-22T02:55:47Z", nil)))
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	// A corrupted part decompresses to bytes that no longer match the digest
	// bundle.json publishes.
	latest.parts[latest.partNames[0]] = append([]byte(nil), latest.parts[latest.partNames[0]]...)
	latest.parts[latest.partNames[0]][0] ^= 0xff
	server := newPublishedBankServer(t, latest)

	_, err := fingerprintBankUpdate(context.Background(), testFetcher(server.URL+"/data/"), 7)
	require.Error(t, err)
	assert.Equal(t, "2026-12-22T02:55:47Z", currentFingerprintBankStatus().BuiltAt)
	assert.Equal(t, "official", currentFingerprintBankStatus().Source)
}

func TestFingerprintBankUpdateFallsBackToMirror(t *testing.T) {
	useFingerprintBankTestDB(t)
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(primary.Close)
	mirror := newPublishedBankServer(t, latest)

	status, err := fingerprintBankUpdate(context.Background(), testFetcher(primary.URL+"/data/", mirror.URL+"/data/"), 7)
	require.NoError(t, err)
	assert.Equal(t, latest.builtAt, status.BuiltAt)
}

func TestFingerprintBankOnlyReadsTheFixedSources(t *testing.T) {
	useFingerprintBankTestDB(t)
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	target := newPublishedBankServer(t, latest)
	// Both published bases are HTTPS; a redirect is refused instead of followed,
	// so a compromised or misconfigured host cannot move the download elsewhere.
	for _, source := range fingerprintBankSources {
		assert.True(t, strings.HasPrefix(source, "https://"), source)
	}
	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(redirecting.Close)

	_, err := fingerprintBankUpdate(context.Background(), testFetcher(redirecting.URL+"/data/"), 7)
	require.Error(t, err)
	assert.Equal(t, "builtin", currentFingerprintBankStatus().Source)
}

func TestFingerprintBankUpdateRejectsOversizedResponses(t *testing.T) {
	useFingerprintBankTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "bundle.json") {
			_, _ = w.Write(bytes.Repeat([]byte(" "), 2<<20))
			return
		}
		_, _ = w.Write(bytes.Repeat([]byte{0}, 9<<20))
	}))
	t.Cleanup(server.Close)

	_, err := fingerprintBankUpdate(context.Background(), testFetcher(server.URL+"/data/"), 7)
	require.Error(t, err)
	assert.Equal(t, "builtin", currentFingerprintBankStatus().Source)
}

func TestFingerprintBankUpdateRejectsOversizedDecompressedFrame(t *testing.T) {
	useFingerprintBankTestDB(t)
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	// A small frame that really expands to 64 MiB, four times the detector limit.
	// The header alone must reject it: decoding first would allocate the whole
	// declared size from a download that passed every size check.
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	require.NoError(t, err)
	frame := encoder.EncodeAll(make([]byte, 64<<20), nil)
	encoder.Close()
	require.Less(t, len(frame), fingerprintBankMaxPartBytes)

	latest.parts = map[string][]byte{latest.partNames[0]: frame}
	latest.partNames = latest.partNames[:1]
	latest.bundle = bundleJSONFor(t, latest.builtAt, latest.parts, latest.partNames, latest.detector, nil)
	server := newPublishedBankServer(t, latest)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err = fingerprintBankUpdate(context.Background(), testFetcher(server.URL+"/data/"), 7)
	runtime.ReadMemStats(&after)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "decompressed size exceeds configured limit",
		"the decoder must reject the declared size from the frame header")
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(64<<20),
		"the declared 64 MiB must never be materialized")
	assert.Equal(t, "builtin", currentFingerprintBankStatus().Source)
}

func TestFingerprintBankUpdateKeepsCurrentOnLoadFailure(t *testing.T) {
	useFingerprintBankTestDB(t)
	require.NoError(t, fingerprintBankAdoptForTest(t, newPublishedBankFixture(t, "2026-12-22T02:55:47Z", nil)))
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	// Valid digest, but the detector header declares another build: the SDK
	// refuses it, so the adoption must fail before anything is persisted.
	broken := bundleJSONFor(t, "2026-12-25T00:00:00Z", latest.parts, latest.partNames, latest.detector, nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "bundle.json") {
			_, _ = w.Write(broken)
			return
		}
		for name, content := range latest.parts {
			if strings.HasSuffix(r.URL.Path, name) {
				_, _ = w.Write(content)
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)

	_, err := fingerprintBankUpdate(context.Background(), testFetcher(server.URL+"/data/"), 7)
	require.Error(t, err)
	status := currentFingerprintBankStatus()
	assert.Equal(t, "2026-12-22T02:55:47Z", status.BuiltAt)
	assert.Equal(t, "official", status.Source)
}

func TestFingerprintBankSyncsAcrossInstances(t *testing.T) {
	useFingerprintBankTestDB(t)
	RegisterSyncTopic(model.SyncTopicFingerprintBank, func(ctx context.Context) error {
		return fingerprintBankReload(ctx)
	})
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	server := newPublishedBankServer(t, latest)
	// Instance A downloads and persists the release.
	_, err := fingerprintBankUpdate(context.Background(), testFetcher(server.URL+"/data/"), 7)
	require.NoError(t, err)
	require.Equal(t, latest.builtAt, currentFingerprintBankStatus().BuiltAt)

	// Instance B starts from its own in-memory state and applies the sync task.
	// The fingerprint topic sorts before options, so the reload must resolve the
	// selection from the database instead of waiting for this node's stale map.
	resetFingerprintBankState()
	staleFingerprintBankOption(t, "")
	require.True(t, syncNodeTopics(context.Background()))
	assert.Equal(t, latest.builtAt, currentFingerprintBankStatus().BuiltAt)
	assert.Equal(t, "official", currentFingerprintBankStatus().Source)
	detector, err := loadFingerprintDetector(context.Background())
	require.NoError(t, err)
	assert.Equal(t, latest.builtAt, detector.Version())
}

// A node applies the fingerprint topic before the options topic, so a reload
// must not depend on this node having reloaded common.OptionMap yet.
func TestFingerprintBankReloadReadsSelectionFromDatabase(t *testing.T) {
	useFingerprintBankTestDB(t)
	RegisterSyncTopic(model.SyncTopicFingerprintBank, func(ctx context.Context) error {
		return fingerprintBankReload(ctx)
	})
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	server := newPublishedBankServer(t, latest)
	_, err := fingerprintBankUpdate(context.Background(), testFetcher(server.URL+"/data/"), 7)
	require.NoError(t, err)

	// This instance still holds an empty map it read before the update, and it
	// applies the fingerprint topic before the options topic.
	resetFingerprintBankState()
	staleFingerprintBankOption(t, "")

	require.True(t, syncNodeTopics(context.Background()))
	assert.Equal(t, latest.builtAt, currentFingerprintBankStatus().BuiltAt)
	assert.Equal(t, "official", currentFingerprintBankStatus().Source)
}

func TestFingerprintBankKeepsLoadedDetectorOnSelectionReadError(t *testing.T) {
	useFingerprintBankTestDB(t)
	require.NoError(t, fingerprintBankAdoptForTest(t, newPublishedBankFixture(t, "2026-12-22T02:55:47Z", nil)))

	// A transient database error must not silently switch scoring back to the
	// built-in bank; the loaded bank stays and the reason is reported.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	detector, status := loadFingerprintBankDetector(cancelled)
	require.NotNil(t, detector, "the last successfully loaded bank keeps scoring")
	assert.Equal(t, "2026-12-22T02:55:47Z", detector.Version())
	assert.Equal(t, FingerprintBankSourceOfficial, status.Source)
	assert.NotEmpty(t, status.LastError)

	// A later successful read still reports the same bank with no error.
	detector, status = loadFingerprintBankDetector(context.Background())
	require.NotNil(t, detector)
	assert.Equal(t, FingerprintBankSourceOfficial, status.Source)
	assert.Empty(t, status.LastError)
}

func TestFingerprintBankAdoptionSucceedsWithLocalActivationWarning(t *testing.T) {
	useFingerprintBankTestDB(t)
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	server := newPublishedBankServer(t, latest)
	active, err := model.ActiveFingerprintBankSelection(context.Background())
	require.NoError(t, err)
	require.Zero(t, active)

	// The SDK has already accepted the bank before the selection commits. A
	// transient local read failure at activation must not retry another source or
	// turn the committed update into an overall failure.
	status, err := fingerprintBankUpdateWithActivation(context.Background(), testFetcher(server.URL+"/data/"), 7, func(context.Context, int64) (string, error) {
		return "The reference bank was updated, but this instance could not load it locally: local activation failed",
			errors.New("local activation failed")
	})
	require.NoError(t, err)
	assert.Equal(t, latest.builtAt, status.BuiltAt)
	assert.NotEmpty(t, status.LastError)
	assert.Contains(t, status.LastError, "local activation failed")
	active, err = model.ActiveFingerprintBankSelection(context.Background())
	require.NoError(t, err)
	assert.Positive(t, active)
}

func TestFingerprintBankResetRestoresBuiltin(t *testing.T) {
	useFingerprintBankTestDB(t)
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	server := newPublishedBankServer(t, latest)
	_, err := fingerprintBankUpdate(context.Background(), testFetcher(server.URL+"/data/"), 7)
	require.NoError(t, err)

	status, err := fingerprintBankReset(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "builtin", status.Source)
	assert.Equal(t, "2026-11-19T05:26:09.347356+00:00", status.BuiltAt)
	detector, err := loadFingerprintDetector(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "builtin", detector.Source())
}

func TestFingerprintBankDirectoryOverrideStaysFirst(t *testing.T) {
	useFingerprintBankTestDB(t)
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	server := newPublishedBankServer(t, latest)
	_, err := fingerprintBankUpdate(context.Background(), testFetcher(server.URL+"/data/"), 7)
	require.NoError(t, err)

	dir := t.TempDir()
	bundlePath := filepath.Join(dir, "unified_bank.json")
	detectorPath := filepath.Join(dir, "shared_detector.bin")
	require.NoError(t, os.WriteFile(bundlePath, latest.bundle, 0o644))
	require.NoError(t, os.WriteFile(detectorPath, latest.detector, 0o644))
	t.Setenv("FINGERPRINT_DATA_DIR", dir)
	t.Setenv("FINGERPRINT_BANK_SHA256", fingerprintBankSHA256Hex(latest.bundle))
	t.Setenv("FINGERPRINT_DETECTOR_SHA256", fingerprintBankSHA256Hex(latest.detector))

	detector, err := loadFingerprintDetector(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "directory", detector.Source())
	status := currentFingerprintBankStatus()
	assert.Equal(t, "directory", status.Source)
	assert.True(t, status.DirectoryOver)
	assert.NotEmpty(t, status.DisabledReason)
	_, err = fingerprintBankUpdate(context.Background(), testFetcher(server.URL+"/data/"), 7)
	require.Error(t, err)
}

func TestFingerprintBankFallsBackToBuiltinOnLoadError(t *testing.T) {
	useFingerprintBankTestDB(t)
	// A selection that names a missing bank keeps the built-in bank and reports
	// the failure instead of failing every check.
	require.NoError(t, model.SetActiveFingerprintBank(context.Background(), 424242))

	detector, err := loadFingerprintDetector(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "builtin", detector.Source())
	status := currentFingerprintBankStatus()
	assert.Equal(t, "builtin", status.Source)
	assert.NotEmpty(t, status.LastError)
}

// runNewestFingerprintBankUpdateTask claims the newest pending bank update task
// the way the system task runner does, runs the handler on it and returns the
// finished task row.
func runNewestFingerprintBankUpdateTask(t *testing.T) *model.SystemTask {
	t.Helper()
	task, err := model.GetActiveSystemTask(model.SystemTaskTypeFingerprintBankUpdate)
	require.NoError(t, err)
	require.NotNil(t, task)
	claimed, ok, err := model.ClaimSystemTask(task.ID, model.SystemTaskTypeFingerprintBankUpdate, "test-runner", common.GetTimestamp()+60)
	require.NoError(t, err)
	require.True(t, ok)
	fingerprintBankUpdateHandler{}.Run(context.Background(), claimed, "test-runner")
	finished, err := model.GetSystemTaskByTaskID(claimed.TaskID)
	require.NoError(t, err)
	require.NotNil(t, finished)
	return finished
}

// storedAuditActions lists the actions of the audit rows delivered for the bank
// update.
func storedAuditActions(t *testing.T) []string {
	t.Helper()
	model.DrainAuditOutbox(context.Background())
	var rows []model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action LIKE ?", "fingerprint_bank.%").Order("id").Find(&rows).Error)
	actions := make([]string, 0, len(rows))
	for _, row := range rows {
		actions = append(actions, row.Action)
	}
	return actions
}

func bankDetectorSHA256(t *testing.T, fixture *publishedBankFixture) string {
	t.Helper()
	bundle, err := lmfp.ParseBundle(fixture.bundle)
	require.NoError(t, err)
	return bundle.Detector().SHA256
}

// stubFingerprintBankFetcher points the bank update at a local published server
// for the rest of the test, the way the production fetcher is fixed to the two
// official hosts.
func stubFingerprintBankFetcher(t *testing.T, sources ...string) {
	t.Helper()
	previous := newFingerprintBankFetcherForUpdate
	newFingerprintBankFetcherForUpdate = func() *fingerprintBankFetcher {
		return testFetcher(sources...)
	}
	t.Cleanup(func() { newFingerprintBankFetcherForUpdate = previous })
}

func assertEqualsOfficialBank(t *testing.T, status FingerprintBankStatus, latest *publishedBankFixture) {
	t.Helper()
	assert.Equal(t, model.FingerprintBankSourceOfficial, status.Source)
	assert.Equal(t, latest.builtAt, status.BuiltAt)
	assert.Equal(t, fingerprintBankSHA256Hex(latest.bundle), status.BankSHA256)
	assert.Equal(t, fingerprintBankSHA256Hex(latest.detector), status.DetectorSHA256)
}

func startFingerprintBankTask(t *testing.T, expectedDetector string, actorID int) (*model.SystemTask, bool) {
	t.Helper()
	task, created, err := StartFingerprintBankUpdateTask(expectedDetector, actorID)
	require.NoError(t, err)
	return task, created
}

func TestFingerprintBankBackgroundUpdateRunsOnce(t *testing.T) {
	useFingerprintBankTestDB(t)
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	server := newPublishedBankServer(t, latest)
	stubFingerprintBankFetcher(t, server.URL+"/data/")

	first, created := startFingerprintBankTask(t, bankDetectorSHA256(t, latest), 7)
	require.True(t, created)
	// A second click while the first update is still pending returns the same
	// task instead of starting another download.
	second, created := startFingerprintBankTask(t, "", 9)
	assert.False(t, created)
	assert.Equal(t, first.TaskID, second.TaskID)
	var count int64
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Where("type = ?", model.SystemTaskTypeFingerprintBankUpdate).Count(&count).Error)
	assert.EqualValues(t, 1, count)

	finished := runNewestFingerprintBankUpdateTask(t)
	assert.Equal(t, model.SystemTaskStatusSucceeded, finished.Status)
	var result FingerprintBankTaskResult
	require.NoError(t, common.UnmarshalJsonStr(finished.Result, &result))
	assertEqualsOfficialBank(t, result.Status, latest)

	// The committed bank is active and the audit trail names the operator.
	assertEqualsOfficialBank(t, FingerprintBankStatusSnapshot(), latest)
	assert.Equal(t, []string{"fingerprint_bank.update_started", "fingerprint_bank.update"}, storedAuditActions(t))
	var auditRows []model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action LIKE ?", "fingerprint_bank.%").Order("id").Find(&auditRows).Error)
	require.Len(t, auditRows, 2)
	assert.Equal(t, "Started updating the fingerprint reference bank", auditRows[0].Content)
	assert.Equal(t, 7, auditRows[0].UserId)
	assert.Contains(t, auditRows[1].Content, "Updated the fingerprint reference bank to ")
	assert.Equal(t, 7, auditRows[1].UserId)

	// Once finished a new update can start again.
	_, created = startFingerprintBankTask(t, "", 7)
	assert.True(t, created)
}

func TestFingerprintBankBackgroundUpdateStatusReportsActiveAndOutcome(t *testing.T) {
	useFingerprintBankTestDB(t)
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	server := newPublishedBankServer(t, latest)
	stubFingerprintBankFetcher(t, server.URL+"/data/")

	// No task has ever run.
	state, err := FingerprintBankUpdateTaskSnapshot()
	require.NoError(t, err)
	assert.Nil(t, state)

	queued, _ := startFingerprintBankTask(t, "", 7)
	state, err = FingerprintBankUpdateTaskSnapshot()
	require.NoError(t, err)
	require.NotNil(t, state)
	assert.Equal(t, queued.TaskID, state.TaskID)
	assert.True(t, state.Active)

	runNewestFingerprintBankUpdateTask(t)
	state, err = FingerprintBankUpdateTaskSnapshot()
	require.NoError(t, err)
	require.NotNil(t, state)
	assert.False(t, state.Active)
	assert.Equal(t, model.SystemTaskStatusSucceeded, state.Status)
	require.NotNil(t, state.BankStatus)
	assertEqualsOfficialBank(t, *state.BankStatus, latest)
}

func TestFingerprintBankBackgroundUpdateKeepsOldBankOnFailure(t *testing.T) {
	useFingerprintBankTestDB(t)
	require.NoError(t, fingerprintBankAdoptForTest(t, newPublishedBankFixture(t, "2026-12-22T02:55:47Z", nil)))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	stubFingerprintBankFetcher(t, server.URL+"/data/")

	_, created := startFingerprintBankTask(t, "", 7)
	require.True(t, created)
	finished := runNewestFingerprintBankUpdateTask(t)
	assert.Equal(t, model.SystemTaskStatusFailed, finished.Status)
	assert.Contains(t, finished.Error, "HTTP 503")

	// Scoring keeps using the bank that was active before the failed update.
	status := FingerprintBankStatusSnapshot()
	assert.Equal(t, model.FingerprintBankSourceOfficial, status.Source)
	assert.Equal(t, "2026-12-22T02:55:47Z", status.BuiltAt)
	assert.Equal(t, []string{"fingerprint_bank.update_started", "fingerprint_bank.update_failed"}, storedAuditActions(t))

	state, err := FingerprintBankUpdateTaskSnapshot()
	require.NoError(t, err)
	require.NotNil(t, state)
	assert.False(t, state.Active)
	assert.Contains(t, state.Error, "HTTP 503")

	// A failed update leaves no active task, so the operator can retry.
	_, created = startFingerprintBankTask(t, "", 7)
	assert.True(t, created)
}

func TestFingerprintBankBackgroundUpdateRejectsDirectoryOverride(t *testing.T) {
	useFingerprintBankTestDB(t)
	t.Setenv("FINGERPRINT_DATA_DIR", t.TempDir())
	stubFingerprintBankFetcher(t, "https://example.invalid/data/")

	_, _, err := StartFingerprintBankUpdateTask("", 7)
	require.ErrorIs(t, err, ErrFingerprintBankDirectoryOverride)
}

func TestFingerprintBankBackgroundUpdateRejectsChangedRelease(t *testing.T) {
	useFingerprintBankTestDB(t)
	latest := newPublishedBankFixture(t, "2026-12-23T00:00:00Z", nil)
	server := newPublishedBankServer(t, latest)
	stubFingerprintBankFetcher(t, server.URL+"/data/")

	_, _, err := StartFingerprintBankUpdateTask(strings.Repeat("0", 64), 7)
	require.ErrorIs(t, err, ErrFingerprintBankChanged)
	var count int64
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Where("type = ?", model.SystemTaskTypeFingerprintBankUpdate).Count(&count).Error)
	assert.Zero(t, count)
}
