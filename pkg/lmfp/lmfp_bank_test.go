package lmfp

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rebuiltDetectorHeader rewrites bank_built_at inside the vendored detector
// header and re-packs the container, so a test can publish a genuinely loadable
// "new version" without the SDK codec.
func rebuiltDetectorHeader(t *testing.T, bankBuiltAt string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("data", detectorFile))
	require.NoError(t, err)
	headerLen := binary.LittleEndian.Uint32(raw[:4])
	start := (4 + int(headerLen) + 3) / 4 * 4
	var header map[string]any
	require.NoError(t, json.Unmarshal(raw[4:4+int(headerLen)], &header))
	header["bank_built_at"] = bankBuiltAt
	encoded, err := json.Marshal(header)
	require.NoError(t, err)
	padded := (len(encoded) + 3) / 4 * 4
	out := make([]byte, 4, 4+padded+len(raw)-start)
	binary.LittleEndian.PutUint32(out, uint32(len(encoded)))
	out = append(out, encoded...)
	out = append(out, make([]byte, padded-len(encoded))...)
	out = append(out, raw[start:]...)
	return out
}

// bundleForDetector builds a bundle.json that matches one detector payload.
func bundleForDetector(t *testing.T, builtAt string, detector []byte) []byte {
	t.Helper()
	vendored, err := vendoredBank.ReadFile("data/" + bankFile)
	require.NoError(t, err)
	var bundle map[string]any
	require.NoError(t, json.Unmarshal(vendored, &bundle))
	bundle["built_at"] = builtAt
	files := bundle["files"].(map[string]any)
	det := files[detectorFile].(map[string]any)
	det["sha256"] = sha256Hex(detector)
	det["parts"] = []string{"shared_detector.bin.0.zst"}
	det["bytes"] = len(detector)
	encoded, err := json.Marshal(bundle)
	require.NoError(t, err)
	return encoded
}

func TestBundleInfoParsesPublishedLayout(t *testing.T) {
	raw, err := vendoredBank.ReadFile("data/" + bankFile)
	require.NoError(t, err)
	info, err := ParseBundle(raw)
	// The vendored bundle may predate the parser's strict file section; the
	// model list and build time must still be parsed.
	require.NoError(t, err)
	assert.Equal(t, "lmfpd-data-v1", info.Schema)
	assert.Equal(t, "shared-detector-v2", info.DetectorSchema)
	assert.Equal(t, "2026-11-19T05:26:09.347356+00:00", info.BuiltAt)
	assert.Len(t, info.Models, 75)
	assert.Equal(t, "claude-haiku-4.5", info.Models[0].ID)
	assert.NotEmpty(t, info.Detector().SHA256)
	assert.NotEmpty(t, info.Detector().Parts)
}

func TestParseBundleRejectsUnsupportedSchema(t *testing.T) {
	raw, err := vendoredBank.ReadFile("data/" + bankFile)
	require.NoError(t, err)
	for _, tc := range []struct{ name, from, to string }{
		{"data schema", `"lmfpd-data-v1"`, `"lmfpd-data-v2"`},
		{"detector schema", `"shared-detector-v2"`, `"shared-detector-v3"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseBundle(bytes.Replace(raw, []byte(tc.from), []byte(tc.to), 1))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "schema")
		})
	}
}

func TestParseBundleValidatesDetectorParts(t *testing.T) {
	vendored, err := vendoredBank.ReadFile("data/" + bankFile)
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		file map[string]any
	}{
		{"missing detector entry", nil},
		{"empty parts", map[string]any{"parts": []string{}, "bytes": 1, "sha256": strings.Repeat("a", 64)}},
		{"bad part name", map[string]any{"parts": []string{"../x.zst"}, "bytes": 1, "sha256": strings.Repeat("a", 64)}},
		{"bad sha256", map[string]any{"parts": []string{"a.zst"}, "bytes": 1, "sha256": "not-a-digest"}},
		{"non-positive bytes", map[string]any{"parts": []string{"a.zst"}, "bytes": 0, "sha256": strings.Repeat("a", 64)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var bundle map[string]any
			require.NoError(t, json.Unmarshal(vendored, &bundle))
			files := bundle["files"].(map[string]any)
			if tc.file == nil {
				delete(files, detectorFile)
			} else {
				files[detectorFile] = tc.file
			}
			encoded, err := json.Marshal(bundle)
			require.NoError(t, err)
			_, err = ParseBundle(encoded)
			require.Error(t, err)
		})
	}
}

func TestLoadBankLoadsAndIdentifiesVerifiedData(t *testing.T) {
	builtAt := "2026-12-22T02:55:47.000000+00:00"
	detector := rebuiltDetectorHeader(t, builtAt)
	bundle := bundleForDetector(t, builtAt, detector)

	loaded, err := LoadBank(context.Background(), bundle, detector)
	require.NoError(t, err)
	assert.Equal(t, builtAt, loaded.Version())
	bankSum, detectorSum := loaded.Checksums()
	assert.Equal(t, sha256Hex(bundle), bankSum)
	assert.Equal(t, sha256Hex(detector), detectorSum)
	assert.Equal(t, 75, loaded.ModelCount())
	assert.Contains(t, loaded.ModelIDs(), "claude-haiku-4.5")
	analysis, err := loaded.Analyze([]Reply{{Text: "1 2 3", ExpectedCount: 3}})
	require.NoError(t, err)
	assert.Equal(t, builtAt, analysis.BankVersion)
	assert.Equal(t, detectorSum, analysis.DetectorSHA256)
}

func TestLoadBankRejectsMismatchedDetector(t *testing.T) {
	detector := rebuiltDetectorHeader(t, "2026-12-22T02:55:47.000000+00:00")
	bundle := bundleForDetector(t, "2026-12-23T00:00:00.000000+00:00", detector)
	_, err := LoadBank(context.Background(), bundle, detector)
	require.Error(t, err)
	assert.False(t, errors.Is(err, nil))
	// A detector that declares a different build than the bundle is rejected by
	// the SDK, never silently accepted.
	assert.Contains(t, strings.ToLower(err.Error()), "does not match")
}
