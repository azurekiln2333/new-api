package edgeworker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const workerTestSecret = "edge-worker-test-session-secret"

// fakeEdgeServer implements the server side of the R74 protocol for the
// worker tests: it verifies the SESSION_SECRET handshake HMAC, issues tokens
// bound to one node, serves an incremental snapshot and applies usage
// idempotently by request_id.
type fakeEdgeServer struct {
	t               *testing.T
	server          *httptest.Server
	mu              sync.Mutex
	handshakes      int
	tokens          map[string]bool
	sinceSeen       []string
	snapshot        []SnapshotItem
	applied         map[string]int
	ingestCalls     int
	failNextIngest  bool
	rejectTokenOnce bool
	disabled        bool
}

func newFakeEdgeServer(t *testing.T) *fakeEdgeServer {
	fake := &fakeEdgeServer{t: t, tokens: map[string]bool{}, applied: map[string]int{}}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.handle))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *fakeEdgeServer) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/edge-node/handshake":
		f.handshake(w, r)
	default:
		f.mu.Lock()
		token := r.Header.Get(common.EdgeNodeTokenHeader)
		valid := f.tokens[token]
		if f.rejectTokenOnce {
			f.rejectTokenOnce = false
			valid = false
			delete(f.tokens, token)
		}
		f.mu.Unlock()
		if !valid {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": "edge_token_invalid", "message": "invalid"})
			return
		}
		switch {
		case r.URL.Path == "/api/edge-node/snapshot":
			f.handleSnapshot(w, r)
		case r.URL.Path == "/api/edge-node/usage":
			f.handleUsage(w, r)
		case r.URL.Path == "/api/edge-node/leases" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"lease_id": "lease-1", "expires_at": time.Now().Add(time.Minute).Unix(), "entry_id": 7})
		case strings.HasSuffix(r.URL.Path, "/renew"):
			_ = json.NewEncoder(w).Encode(map[string]any{"lease_id": "lease-1", "expires_at": time.Now().Add(time.Minute).Unix(), "entry_id": 7})
		case r.Method == http.MethodDelete:
			_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func (f *fakeEdgeServer) handshake(w http.ResponseWriter, r *http.Request) {
	var request struct {
		NodeName  string `json:"node_name"`
		Challenge string `json:"challenge"`
		IssuedAt  int64  `json:"issued_at"`
		Proof     string `json:"proof"`
	}
	body, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(body, &request); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	challenge, err := base64.StdEncoding.DecodeString(request.Challenge)
	proof, proofErr := base64.StdEncoding.DecodeString(request.Proof)
	if err != nil || proofErr != nil || len(challenge) != sha256.Size || len(proof) != sha256.Size {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	expected := common.EdgeNodeHandshakeMAC(workerTestSecret, request.NodeName, challenge, request.IssuedAt)
	if !bytes.Equal(expected, proof) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": "edge_handshake_refused", "message": "rejected"})
		return
	}
	f.mu.Lock()
	f.handshakes++
	if f.disabled {
		f.mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": "edge_instance_disabled", "message": "disabled"})
		return
	}
	token := "token-" + request.NodeName + "-" + time.Now().Format("150405.000000000")
	f.tokens[token] = true
	f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{
		"node_name": request.NodeName, "token": token, "expires_at": time.Now().Add(common.EdgeNodeTokenTTL).Unix(),
	})
}

func (f *fakeEdgeServer) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entity := r.URL.Query().Get("entity")
	f.sinceSeen = append(f.sinceSeen, entity+"@"+r.URL.Query().Get("since"))
	items := []SnapshotItem{}
	for _, item := range f.snapshot {
		if item.Entity == entity {
			items = append(items, item)
		}
	}
	cursor := int64(1)
	if len(items) > 0 {
		cursor = items[len(items)-1].Revision
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"cursor": cursor, "entity": entity, "items": items})
}

func (f *fakeEdgeServer) handleUsage(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Records []UsageRecord `json:"records"`
	}
	body, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(body, &request); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ingestCalls++
	if f.failNextIngest {
		f.failNextIngest = false
		// The server applied the batch but the reply was lost: the worker still
		// holds the records and replays them; the ledger makes the replay a
		// duplicate with no second charge.
		for _, record := range request.Records {
			if _, ok := f.applied[record.RequestID]; !ok {
				f.applied[record.RequestID] = record.Quota
			}
		}
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	result := IngestResult{}
	for _, record := range request.Records {
		if _, ok := f.applied[record.RequestID]; ok {
			result.Duplicates++
			continue
		}
		f.applied[record.RequestID] = record.Quota
		result.Applied++
	}
	_ = json.NewEncoder(w).Encode(result)
}

func TestWorkerHandshakeSnapshotAndTokenRenewal(t *testing.T) {
	fake := newFakeEdgeServer(t)
	fake.snapshot = []SnapshotItem{
		{Entity: "channel", ID: "9", Revision: 3, Data: json.RawMessage(`{"id":9,"name":"edge-channel","unlimited":false,"key_entries":[{"entry_id":11,"position":0,"max_concurrent_requests":2,"key_sealed":"e1:abc"}]}`)},
	}
	client := NewClient(Config{BaseURL: fake.server.URL, NodeName: "edge-a", Secret: workerTestSecret})
	require.NoError(t, client.Handshake(t.Context()))
	assert.EqualValues(t, 1, fake.handshakes)

	snapshot := NewSnapshot()
	require.NoError(t, client.SyncAll(t.Context(), snapshot))
	assert.Equal(t, int64(3), snapshot.Cursors["channel"])
	info, ok := snapshot.ChannelByID(9)
	require.True(t, ok)
	assert.Equal(t, "edge-channel", info.Name)
	assert.False(t, info.PoolIsUnlimited(11))

	// The next sync sends the stored cursor for the entity.
	require.NoError(t, client.SyncAll(t.Context(), snapshot))
	assert.Contains(t, fake.sinceSeen, "channel@3")
	assert.Contains(t, fake.sinceSeen, "token@0")
	assert.Contains(t, fake.sinceSeen, "user@0")

	// A 401 (expired/revoked token) triggers exactly one fresh handshake and a
	// retry of the same call.
	fake.mu.Lock()
	fake.rejectTokenOnce = true
	fake.mu.Unlock()
	require.NoError(t, client.SyncAll(t.Context(), snapshot))
	assert.EqualValues(t, 2, fake.handshakes)

	// A disabled instance is refused at handshake time and not retried forever.
	fake.mu.Lock()
	fake.tokens = map[string]bool{}
	fake.disabled = true
	fake.mu.Unlock()
	err := client.SyncAll(t.Context(), snapshot)
	var handshakeErr *HandshakeError
	require.ErrorAs(t, err, &handshakeErr)
	assert.Equal(t, http.StatusForbidden, handshakeErr.Status)
	assert.Equal(t, "edge_instance_disabled", handshakeErr.Code)

	// A bad secret cannot complete the handshake.
	badClient := NewClient(Config{BaseURL: fake.server.URL, NodeName: "edge-a", Secret: "wrong-secret"})
	fake.mu.Lock()
	fake.disabled = false
	fake.mu.Unlock()
	err = badClient.Handshake(t.Context())
	require.ErrorAs(t, err, &handshakeErr)
	assert.Equal(t, http.StatusUnauthorized, handshakeErr.Status)
}

func TestWorkerUnlimitedPoolsSkipLeaseCalls(t *testing.T) {
	channel := ChannelInfo{Unlimited: true}
	channel.KeyEntries = []ChannelKeyEntrySnapshot{{EntryID: 1}, {EntryID: 2}}
	assert.True(t, channel.PoolIsUnlimited(1), "unlimited channel: nil override inherits the open pool")

	zero := 0
	channel.Unlimited = false
	channel.KeyEntries[1].MaxConc = &zero
	assert.True(t, channel.PoolIsUnlimited(2), "explicit zero override is its own unlimited pool")
	assert.False(t, channel.PoolIsUnlimited(1), "nil override inherits the channel's limited pool")

	positive := 3
	channel.KeyEntries[0].MaxConc = &positive
	assert.False(t, channel.PoolIsUnlimited(1), "positive override has its own limited pool")
	assert.True(t, channel.PoolIsUnlimited(404), "an unknown entry is never leased by the worker")

	// An unlimited channel snapshot decodes with Unlimited=true and takes no
	// lease: PoolIsUnlimited is the only gate before any lease call, so the
	// unlimited path performs zero cross-region round trips.
	var decoded ChannelInfo
	require.NoError(t, json.Unmarshal([]byte(`{"id":1,"unlimited":true,"key_entries":[{"entry_id":5}]}`), &decoded))
	assert.True(t, decoded.PoolIsUnlimited(5))
}

func TestWorkerOfflineQueueReplaysIdempotently(t *testing.T) {
	fake := newFakeEdgeServer(t)
	queuePath := filepath.Join(t.TempDir(), "usage-queue.jsonl")
	queue, err := OpenQueue(queuePath)
	require.NoError(t, err)

	record := UsageRecord{RequestID: "req-1", UserId: 7, TokenId: 3, Quota: 42, ModelName: "m"}
	require.NoError(t, queue.Enqueue(record))
	require.NoError(t, queue.Enqueue(record), "the same request_id is enqueued once")
	require.NoError(t, queue.Enqueue(UsageRecord{RequestID: "req-2", UserId: 7, TokenId: 3, Quota: 8}))
	require.Len(t, queue.Pending(), 2)
	require.Error(t, queue.Enqueue(UsageRecord{UserId: 7}))

	// The queue survives a restart (fsynced JSONL).
	reopened, err := OpenQueue(queuePath)
	require.NoError(t, err)
	require.Len(t, reopened.Pending(), 2)

	client := NewClient(Config{BaseURL: fake.server.URL, NodeName: "edge-a", Secret: workerTestSecret})
	require.NoError(t, client.Handshake(t.Context()))

	// First replay: the server applies the batch but its reply is lost. The
	// worker keeps the records queued.
	fake.mu.Lock()
	fake.failNextIngest = true
	fake.mu.Unlock()
	_, err = reopened.Replay(t.Context(), client)
	require.Error(t, err)
	require.Len(t, reopened.Pending(), 2)

	// Second replay: the server now answers duplicate for the two already
	// applied records; they are removed from the queue and were charged once.
	confirmed, err := reopened.Replay(t.Context(), client)
	require.NoError(t, err)
	assert.Equal(t, 2, confirmed)
	assert.Empty(t, reopened.Pending())
	fake.mu.Lock()
	assert.Equal(t, 42, fake.applied["req-1"])
	assert.Equal(t, 8, fake.applied["req-2"])
	assert.Len(t, fake.applied, 2)
	fake.mu.Unlock()

	// After the restart the request_ids already applied are still remembered:
	// re-enqueueing one is refused as a duplicate, and pending is empty.
	afterRestart, err := OpenQueue(queuePath)
	require.NoError(t, err)
	assert.Empty(t, afterRestart.Pending())
	require.NoError(t, afterRestart.Enqueue(record))
	assert.Empty(t, afterRestart.Pending())

	// A fresh record still replays normally.
	require.NoError(t, afterRestart.Enqueue(UsageRecord{RequestID: "req-3", UserId: 7, TokenId: 3, Quota: 1}))
	confirmed, err = afterRestart.Replay(context.Background(), client)
	require.NoError(t, err)
	assert.Equal(t, 1, confirmed)
	assert.Empty(t, afterRestart.Pending())
}

func TestWorkerDecryptsSealedSnapshotCredential(t *testing.T) {
	purpose := common.EdgeNodeChannelKeyPurpose(9, 0)
	sealed, err := common.SealEdgeNodeSnapshotSecretWithSecret(workerTestSecret, "sk-secret", purpose)
	require.NoError(t, err)
	opened, err := DecryptSnapshotKey(workerTestSecret, purpose, sealed)
	require.NoError(t, err)
	assert.Equal(t, "sk-secret", opened)
	_, err = DecryptSnapshotKey(workerTestSecret, common.EdgeNodeChannelKeyPurpose(9, 1), sealed)
	assert.ErrorIs(t, err, common.ErrSecretBoxInvalid)
}
