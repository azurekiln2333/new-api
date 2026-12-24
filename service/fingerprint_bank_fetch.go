package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/pkg/lmfp"
	"github.com/klauspost/compress/zstd"
)

// The reference bank is published at two fixed HTTPS bases, the project site
// and its jsDelivr mirror. Nothing else is ever fetched: an administrator cannot
// point the update at another host.
var fingerprintBankSources = []string{
	"https://lm.ikale.io/data/",
	"https://cdn.jsdmirror.com/npm/lmfpd-data@latest/",
}

// Hard limits keep one update bounded. A published bundle is a few KiB, the
// detector is about 5.4 MB decompressed, and no single response may stream
// without end.
const (
	fingerprintBankMaxBundleBytes     = 1 << 20
	fingerprintBankMaxPartBytes       = 8 << 20
	fingerprintBankMaxCompressedBytes = 24 << 20
	fingerprintBankMaxDetectorBytes   = 16 << 20
	fingerprintBankBundleTimeout      = 15 * time.Second
	fingerprintBankPartTimeout        = 120 * time.Second
	fingerprintBankUpdateTimeout      = 180 * time.Second
)

// fingerprintBankCheckTimeout bounds one comparison of the active bank with
// the published release, across every source it tries. The variable exists so
// a test can shorten the wait.
var fingerprintBankCheckTimeout = 15 * time.Second

// fingerprintBankFetcher reads one published release. Tests build it against a
// local server; production always uses the two fixed bases and the project's
// SSRF-protected client.
type fingerprintBankFetcher struct {
	client *http.Client
	// sources are tried in order. Only a failure falls through to the next one:
	// a primary that already answered "up to date" is final.
	sources []string
	// expectedDetector rejects a release that is not the one the administrator
	// confirmed.
	expectedDetector string
}

// fingerprintBankRelease is one verified published release, ready to store.
type fingerprintBankRelease struct {
	bundle   []byte
	bundleID *lmfp.Bundle
	detector []byte
	source   string
}

func newFingerprintBankFetcher() *fingerprintBankFetcher {
	client := newProtectedFetchHTTPClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &fingerprintBankFetcher{client: client, sources: fingerprintBankSources}
}

// fetch reads bundle.json and the detector parts from one source, verifies the
// published digest and loads the result through the SDK before returning it.
func (f *fingerprintBankFetcher) fetch(ctx context.Context, source string) (*fingerprintBankRelease, error) {
	bundleBytes, err := f.get(ctx, source, "bundle.json", fingerprintBankMaxBundleBytes, fingerprintBankBundleTimeout)
	if err != nil {
		return nil, err
	}
	bundle, err := lmfp.ParseBundle(bundleBytes)
	if err != nil {
		return nil, err
	}
	detector, err := f.fetchDetector(ctx, source, bundle)
	if err != nil {
		return nil, err
	}
	return &fingerprintBankRelease{bundle: bundleBytes, bundleID: bundle, detector: detector, source: source}, nil
}

// fetchDetector downloads the named parts, decompresses them and verifies the
// digest of the decompressed payload. The published byte figure covers the
// compressed parts only, so it bounds the download, never the result length.
func (f *fingerprintBankFetcher) fetchDetector(ctx context.Context, source string, bundle *lmfp.Bundle) ([]byte, error) {
	file := bundle.Detector()
	if file.Bytes > fingerprintBankMaxCompressedBytes {
		return nil, fmt.Errorf("the published detector exceeds the %d byte download limit", fingerprintBankMaxCompressedBytes)
	}
	compressed := make([]byte, 0, min(file.Bytes, int64(fingerprintBankMaxCompressedBytes)))
	for _, part := range file.Parts {
		chunk, err := f.get(ctx, source, "chunks/"+part, min(int64(fingerprintBankMaxPartBytes), int64(fingerprintBankMaxCompressedBytes)), fingerprintBankPartTimeout)
		if err != nil {
			return nil, err
		}
		compressed = append(compressed, chunk...)
		if int64(len(compressed)) > fingerprintBankMaxCompressedBytes {
			return nil, fmt.Errorf("the detector parts exceed the %d byte download limit", fingerprintBankMaxCompressedBytes)
		}
	}
	decoder, err := zstd.NewReader(nil,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxMemory(uint64(fingerprintBankMaxDetectorBytes)),
	)
	if err != nil {
		return nil, err
	}
	defer decoder.Close()
	detector, err := decoder.DecodeAll(compressed, nil)
	if err != nil {
		return nil, fmt.Errorf("the detector parts are not a valid zstd stream: %w", err)
	}
	if len(detector) > fingerprintBankMaxDetectorBytes {
		return nil, fmt.Errorf("the detector exceeds the %d byte limit", fingerprintBankMaxDetectorBytes)
	}
	if fingerprintDigestHex(detector) != file.SHA256 {
		return nil, errors.New("the detector checksum does not match its content")
	}
	return detector, nil
}

// get performs one bounded HTTPS read. A redirect is refused: the published
// bases serve the files directly, so a redirect can only be an attack.
func (f *fingerprintBankFetcher) get(ctx context.Context, source, path string, limit int64, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source+path, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json, application/octet-stream")
	response, err := f.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, fmt.Errorf("%s returned HTTP %d", path, response.StatusCode)
	}
	content, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%s could not be read", path)
	}
	if int64(len(content)) > limit {
		return nil, fmt.Errorf("%s exceeds the %d byte limit", path, limit)
	}
	return content, nil
}

func fingerprintDigestHex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}
