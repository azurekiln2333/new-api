package common

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestContentRawSnapshotMetadataAndIsolation(t *testing.T) {
	payload := RawMessage(`{"messages":[{"role":"user","content":"original"}]}`)
	source := &RequestContentRawSource{Size: 73, Reader: io.NopCloser(strings.NewReader("original body"))}
	t.Cleanup(source.Release)
	original := &RequestContentSnapshot{
		Ref: "capture-ref", RequestID: "ingress-request", UserID: 7, TokenID: 0,
		SubmitNodeName: "ingress-node", CreatedAt: 1734000000,
		Status: RequestContentStatusTruncated, CapturedBytes: len(payload), Truncated: true,
		Payload: payload,
		Raw: &RequestContentRaw{
			Ref: "capture-ref", RequestID: "ingress-request", UserID: 7, TokenID: 0,
			CreatedAt: 1734000000, TotalBytes: 73, SHA256: "body-digest", PrefixDigest: "prefix-digest",
			Container: "messages", Kind: 1, ExplicitSessionKey: "session", PreviousResponseID: "response",
			Segments: []RequestContentSegment{{Index: 0, Start: 13, End: 59, Role: "user", RawSHA256: "raw-digest", CanonSHA256: "canonical-digest", Canonical: true}},
			Source:   source,
		},
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("token_id", 91)
	RestoreRequestContent(c, original)

	full := RequestContent(c)
	require.NotNil(t, full)
	got := RequestContentRawSnapshot(c)
	require.NotNil(t, got)
	want := *full
	want.Payload = nil
	wantRaw := *full.Raw
	wantRaw.Segments = append([]RequestContentSegment(nil), full.Raw.Segments...)
	want.Raw = &wantRaw
	assert.Equal(t, &want, got, "only the legacy payload is omitted; all ingress and raw metadata must match")
	assert.Nil(t, got.Payload)
	require.NotNil(t, got.Raw)
	assert.NotSame(t, full.Raw, got.Raw)
	assert.Same(t, source, got.Raw.Source, "copies must share the single ownership gate, not duplicate its lease")

	got.Ref, got.RequestID, got.SubmitNodeName = "changed", "changed", "changed"
	got.UserID, got.TokenID, got.CreatedAt = 99, 99, 99
	got.Status, got.CapturedBytes, got.Truncated = RequestContentStatusUnavailable, 0, false
	got.Raw.Ref, got.Raw.SHA256, got.Raw.Container = "changed", "changed", "changed"
	got.Raw.ExplicitSessionKey, got.Raw.PreviousResponseID = "changed", "changed"
	got.Raw.Segments[0] = RequestContentSegment{Index: 9, Role: "assistant"}
	got.Raw.Segments = append(got.Raw.Segments, RequestContentSegment{Index: 10})
	assert.Equal(t, &want, RequestContentRawSnapshot(c), "returned raw descriptors and segment arrays must not mutate the capture")
	assert.Equal(t, original.Raw, full.Raw)
	assert.Equal(t, payload, RequestContent(c).Payload)

	// The existing accessor must still own its payload, both across calls and
	// independently of the snapshot originally supplied to Restore.
	full.Payload[0] = '!'
	assert.Equal(t, payload, RequestContent(c).Payload)
	original.Payload[0] = '?'
	assert.Equal(t, byte('{'), RequestContent(c).Payload[0])
}

func TestRequestContentRawSnapshotDoesNotClonePayload(t *testing.T) {
	original := &RequestContentSnapshot{
		Ref: "capture-ref", RequestID: "ingress-request", UserID: 7,
		Status: RequestContentStatusRecorded,
		Raw:    &RequestContentRaw{Segments: []RequestContentSegment{{Index: 0, Start: 0, End: 13}}},
	}
	withoutPayload, _ := gin.CreateTestContext(httptest.NewRecorder())
	RestoreRequestContent(withoutPayload, original)
	original.Payload = RawMessage(`{"prompt":"` + strings.Repeat("x", 2<<20) + `"}`)
	original.CapturedBytes = len(original.Payload)
	withPayload, _ := gin.CreateTestContext(httptest.NewRecorder())
	RestoreRequestContent(withPayload, original)

	var got *RequestContentSnapshot
	emptyAllocs := testing.AllocsPerRun(1, func() { got = RequestContentRawSnapshot(withoutPayload) })
	require.NotNil(t, got)
	payloadAllocs := testing.AllocsPerRun(1, func() { got = RequestContentRawSnapshot(withPayload) })
	require.NotNil(t, got)
	assert.Nil(t, got.Payload)
	assert.Equal(t, original.CapturedBytes, got.CapturedBytes)
	assert.Equal(t, emptyAllocs, payloadAllocs, "a retained projection must not add a payload-sized allocation to the raw accessor")
}

func TestRequestContentRawSnapshotAbsentAndMetadataOnly(t *testing.T) {
	assert.Nil(t, RequestContentRawSnapshot(nil))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	assert.Nil(t, RequestContentRawSnapshot(c))

	for _, status := range []string{RequestContentStatusDisabled, RequestContentStatusNoContent, RequestContentStatusUnavailable, RequestContentStatusInvalid} {
		t.Run(status, func(t *testing.T) {
			original := &RequestContentSnapshot{Ref: "capture-ref", RequestID: "ingress-request", UserID: 7, Status: status}
			RestoreRequestContent(c, original)
			assert.Equal(t, original, RequestContentRawSnapshot(c))
		})
	}
	for _, segments := range [][]RequestContentSegment{nil, {}} {
		original := &RequestContentSnapshot{Ref: "capture-ref", Raw: &RequestContentRaw{Segments: segments}}
		RestoreRequestContent(c, original)
		got := RequestContentRawSnapshot(c)
		require.NotNil(t, got)
		require.NotNil(t, got.Raw)
		assert.Equal(t, segments, got.Raw.Segments, "nil and empty descriptors keep their exact shape")
		assert.Nil(t, got.Raw.Source)
	}

	// An installed snapshot must not bypass the existing internal-review
	// exclusion, even when it came from a restore rather than ingress.
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).
		WithContext(WithSiteReviewCall(t.Context(), "origin", "review-model"))
	assert.Nil(t, RequestContentRawSnapshot(c))
}

type requestContentLeaseReader struct {
	io.ReadCloser
	reads  int
	closes int
}

func (r *requestContentLeaseReader) Read(p []byte) (int, error) {
	r.reads++
	return r.ReadCloser.Read(p)
}

func (r *requestContentLeaseReader) Close() error {
	r.closes++
	return r.ReadCloser.Close()
}

func TestRequestContentRawSnapshotSourceLifetime(t *testing.T) {
	t.Setenv(requestContentEnabledEnv, "true")
	t.Setenv(requestContentMaxBytesEnv, "4096")
	for _, disk := range []bool{false, true} {
		storageName := "memory"
		if disk {
			storageName = "file"
		}
		for _, outcome := range []string{"untaken cleanup", "taken cleanup", "rejected close"} {
			t.Run(storageName+"/"+outcome, func(t *testing.T) {
				previous := GetDiskCacheConfig()
				SetDiskCacheConfig(DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
				t.Cleanup(func() { SetDiskCacheConfig(previous) })
				payload := []byte(`{"messages":[{"role":"user","content":"original"}],"prompt_cache_key":"session"}`)
				c, storage := requestMessageScanContext(t, payload)
				require.Equal(t, disk, storage.IsDisk())
				require.True(t, BeginRequestContentCapture(c))
				_, err := GetRequestBody(c)
				require.NoError(t, err)
				full := RequestContent(c)
				require.NotNil(t, full)
				require.NotNil(t, full.Raw)
				require.NotNil(t, full.Raw.Source)
				tracked := &requestContentLeaseReader{ReadCloser: full.Raw.Source.Reader}
				full.Raw.Source.Reader = tracked
				first, second := RequestContentRawSnapshot(c), RequestContentRawSnapshot(c)
				require.NotNil(t, first)
				require.NotNil(t, second)
				require.NotNil(t, first.Raw)
				require.NotNil(t, second.Raw)
				assert.Same(t, full.Raw.Source, first.Raw.Source)
				assert.Same(t, first.Raw.Source, second.Raw.Source)
				assert.Zero(t, tracked.reads, "snapshot access must not read or clone the source body")
				assert.Zero(t, tracked.closes)

				if outcome == "untaken cleanup" {
					CleanupBodyStorage(c)
					assert.Equal(t, 1, tracked.closes, "request cleanup releases an untaken lease")
				} else {
					reader, size, taken := first.Raw.Source.Take()
					require.True(t, taken, "snapshot access must leave ownership available for enqueue")
					t.Cleanup(func() {
						if tracked.closes == 0 {
							require.NoError(t, reader.Close())
						}
					})
					assert.Same(t, tracked, reader)
					assert.Equal(t, int64(len(payload)), size)
					if outcome == "rejected close" {
						require.NoError(t, reader.Close())
					}
					CleanupBodyStorage(c)
					if outcome == "taken cleanup" {
						assert.Zero(t, tracked.closes, "request cleanup cannot close the writer's taken lease")
						actual, err := io.ReadAll(reader)
						require.NoError(t, err)
						assert.Equal(t, payload, actual, "a taken memory/file lease outlives its body storage")
						require.NoError(t, reader.Close())
					}
				}
				reader, size, taken := second.Raw.Source.Take()
				assert.False(t, taken, "every snapshot shares one Take gate")
				assert.Nil(t, reader)
				assert.Zero(t, size)
				first.Raw.Source.Release()
				second.Raw.Source.Release()
				CleanupBodyStorage(c)
				assert.Equal(t, 1, tracked.closes, "drop/finish and request cleanup must not double-close the lease")
				_, err = storage.NewReader()
				assert.ErrorIs(t, err, ErrStorageClosed)
				assert.Nil(t, RequestContentRawSnapshot(c).Raw)
			})
		}
	}
}

func TestEvidenceOriginalKeepsBytesForNormalWriterAndHit(t *testing.T) {
	payloads := map[string][]byte{
		"clean":   []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}]}`),
		"invalid": []byte(`{"messages":[{"role":"user","content":"cut"`),
	}
	for name, payload := range payloads {
		t.Run(name, func(t *testing.T) {
			c, _ := requestMessageScanContext(t, payload)
			require.True(t, BeginRequestContentCapture(c))
			t.Cleanup(func() { ReleaseRequestContentRaw(c) })
			_, err := GetRequestBody(c)
			require.NoError(t, err)
			requestID := c.GetString(RequestIdKey)
			t.Cleanup(func() { DropEvidenceOriginal(requestID) })
			reader, size := EvidenceOriginal(requestID)
			require.NotNil(t, reader, "evidence original must be copied on first read")
			got, err := io.ReadAll(reader)
			require.NoError(t, err)
			assert.Equal(t, int64(len(payload)), size)
			assert.Equal(t, payload, got)
			// The normal writer still owns its own single-use raw lease.
			snapshot := RequestContentRawSnapshot(c)
			require.NotNil(t, snapshot)
			require.NotNil(t, snapshot.Raw, "the normal raw writer must keep its source")
			require.NotNil(t, snapshot.Raw.Source, "the normal raw writer must keep its single-use lease")
			lease, leaseSize, taken := snapshot.Raw.Source.Take()
			require.True(t, taken)
			body, err := io.ReadAll(lease)
			require.NoError(t, err)
			_ = lease.Close()
			assert.Equal(t, int64(len(payload)), leaseSize)
			assert.Equal(t, payload, body)
		})
	}
}

func TestEvidenceOriginalCopiedWhenUsageCaptureIsDisabled(t *testing.T) {
	payload := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"disabled"}]}`)
	c, _ := requestMessageScanContext(t, payload)
	require.True(t, BeginEvidenceOriginalCapture(c))
	t.Cleanup(func() { ReleaseRequestContentRaw(c) })
	_, err := GetRequestBody(c)
	require.NoError(t, err)
	requestID := c.GetString(RequestIdKey)
	t.Cleanup(func() { DropEvidenceOriginal(requestID) })
	// Usage-log content stays disabled; evidence keeps its own lease and the
	// request-content snapshot reports nothing.
	require.Nil(t, RequestContent(c))
	reader, size := EvidenceOriginal(requestID)
	require.NotNil(t, reader, "evidence original is independent of the usage-log capture switch")
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, int64(len(payload)), size)
	assert.Equal(t, payload, got)
}

// A body that a request never touched keeps only a lease: an in-memory body
// shares the stored slice (zero copy) and a disk body pins one storage reader
// without copying any bytes into memory. The lease outlives the request's
// storage cleanup and is released with it.
func TestEvidenceOriginalLeaseHoldsNoBodyCopy(t *testing.T) {
	t.Run("memory shares the stored slice", func(t *testing.T) {
		payload := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"no hit"}]}`)
		c, storage := requestMessageScanContext(t, payload)
		require.True(t, BeginEvidenceOriginalCapture(c))
		t.Cleanup(func() { ReleaseEvidenceOriginal(c) })
		_, err := GetRequestBody(c)
		require.NoError(t, err)
		requestID := c.GetString(RequestIdKey)
		t.Cleanup(func() { DropEvidenceOriginal(requestID) })
		source := EvidenceOriginalSource(c)
		require.NotNil(t, source)
		stored, err := storage.Bytes()
		require.NoError(t, err)
		require.NotEmpty(t, source.data)
		assert.Equal(t, &stored[0], &source.data[0], "memory lease must share the stored slice, not copy it")
		assert.Nil(t, source.disk)
	})
	t.Run("disk pins a reader without copying to memory", func(t *testing.T) {
		diskCacheTestFixture(t)
		payload := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"` + strings.Repeat("a", 256<<10) + `"}]}`)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 7)
		t.Cleanup(func() { CleanupBodyStorage(c) })
		require.True(t, BeginEvidenceOriginalCapture(c))
		t.Cleanup(func() { ReleaseEvidenceOriginal(c) })
		seeker, err := GetRequestBody(c)
		require.NoError(t, err)
		storage, ok := seeker.(BodyStorage)
		require.True(t, ok)
		require.True(t, storage.IsDisk(), "the fixture body must be disk-backed")
		requestID := c.GetString(RequestIdKey)
		t.Cleanup(func() { DropEvidenceOriginal(requestID) })
		source := EvidenceOriginalSource(c)
		require.NotNil(t, source)
		assert.Nil(t, source.data, "a disk lease must not hold an in-memory copy of the body")
		require.NotNil(t, source.disk)
		// The lease outlives the request's storage cleanup; the bytes still read
		// back exactly and the pinned file is released when the request ends.
		CleanupBodyStorage(c)
		reader, size := EvidenceOriginal(requestID)
		require.NotNil(t, reader)
		got, err := io.ReadAll(reader)
		require.NoError(t, err)
		require.NoError(t, reader.Close())
		assert.Equal(t, int64(len(payload)), size)
		assert.Equal(t, payload, got)
		DropEvidenceOriginal(requestID)
		ReleaseEvidenceOriginal(c)
		reader, _ = EvidenceOriginal(requestID)
		assert.Nil(t, reader, "the last release drops the lease and its pinned reader")
	})
}
