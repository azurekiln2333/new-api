package edgeworker

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
)

const queueBatchSize = 200

// Queue is the worker's offline durable usage queue. Each settled usage record
// is appended as one JSON line and fsynced before the worker acknowledges the
// request, so a crash or a link outage between the edge and the main server
// loses no settled usage. The queue is replayed in order; the server's
// request_id ledger makes a replay idempotent (a record applied before a lost
// reply is counted as a duplicate and charged once).
type Queue struct {
	mu      sync.Mutex
	path    string
	pending []UsageRecord
	// seen holds every request_id ever written to the queue, including the
	// ones already applied, so the worker never enqueues the same charge twice.
	seen map[string]struct{}
}

// OpenQueue loads the queue at path (creating parent directories). A partial
// trailing line from a crash is ignored: it was never fsynced as a complete
// record and the request that produced it was not acknowledged.
func OpenQueue(path string) (*Queue, error) {
	if path == "" {
		return nil, errors.New("edgeworker: queue path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	queue := &Queue{path: path, seen: make(map[string]struct{})}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return queue, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		record, ok := decodeQueueLine(line)
		if !ok {
			// A partial trailing line is dropped; it was never acknowledged.
			continue
		}
		if _, duplicate := queue.seen[record.RequestID]; duplicate {
			continue
		}
		queue.seen[record.RequestID] = struct{}{}
		if record.Applied {
			continue
		}
		queue.pending = append(queue.pending, record.UsageRecord)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return queue, nil
}

type queuedLine struct {
	UsageRecord
	Applied bool `json:"applied,omitempty"`
}

func decodeQueueLine(line string) (queuedLine, bool) {
	var entry queuedLine
	if err := unmarshalStrict([]byte(line), &entry); err != nil || entry.RequestID == "" {
		return queuedLine{}, false
	}
	return entry, true
}

// Enqueue appends one settled usage record and fsyncs it before returning. A
// record whose request_id is already queued or applied is ignored (the
// in-process request_id is unique per settled request).
func (q *Queue) Enqueue(record UsageRecord) error {
	if strings.TrimSpace(record.RequestID) == "" {
		return errors.New("edgeworker: request_id is required for an offline usage record")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, exists := q.seen[record.RequestID]; exists {
		return nil
	}
	line, err := marshalLine(queuedLine{UsageRecord: record})
	if err != nil {
		return err
	}
	file, err := os.OpenFile(q.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(line); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	q.seen[record.RequestID] = struct{}{}
	q.pending = append(q.pending, record)
	return nil
}

// Pending returns a copy of the not-yet-applied records in queue order.
func (q *Queue) Pending() []UsageRecord {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]UsageRecord(nil), q.pending...)
}

// Replay sends pending records to the main server in batches, in order. A
// record the server applied or counted as a duplicate is removed from the
// queue; on a transport error the remaining records stay queued for the next
// replay. It returns how many records were confirmed in this call.
func (q *Queue) Replay(ctx context.Context, client *Client) (int, error) {
	confirmed := 0
	for {
		q.mu.Lock()
		if len(q.pending) == 0 {
			q.mu.Unlock()
			return confirmed, nil
		}
		batch := append([]UsageRecord(nil), q.pending[:min(queueBatchSize, len(q.pending))]...)
		q.mu.Unlock()
		if _, err := client.IngestUsage(ctx, batch); err != nil {
			return confirmed, err
		}
		if err := q.markApplied(batch); err != nil {
			return confirmed, err
		}
		confirmed += len(batch)
	}
}

// markApplied moves the given request_ids from pending to applied. The queue
// file is rewritten atomically (temporary file, fsync, rename) so a crash
// never truncates the ledger. Applied entries keep only their request_id, so
// a restarted worker still refuses to enqueue the same charge again.
func (q *Queue) markApplied(batch []UsageRecord) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	applied := make(map[string]struct{}, len(batch))
	for _, record := range batch {
		applied[record.RequestID] = struct{}{}
	}
	remaining := make([]UsageRecord, 0, len(q.pending))
	for _, record := range q.pending {
		if _, ok := applied[record.RequestID]; !ok {
			remaining = append(remaining, record)
		}
	}
	lines := make([]byte, 0, len(q.seen)*128)
	for id := range q.seen {
		if _, ok := applied[id]; !ok {
			continue
		}
		line, err := marshalLine(queuedLine{UsageRecord: UsageRecord{RequestID: id}, Applied: true})
		if err != nil {
			return err
		}
		lines = append(lines, line...)
	}
	for _, record := range remaining {
		line, err := marshalLine(queuedLine{UsageRecord: record})
		if err != nil {
			return err
		}
		lines = append(lines, line...)
	}
	temporary := q.path + ".tmp"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(lines); err != nil {
		file.Close()
		os.Remove(temporary)
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		os.Remove(temporary)
		return err
	}
	if err := file.Close(); err != nil {
		os.Remove(temporary)
		return err
	}
	if err := os.Rename(temporary, q.path); err != nil {
		os.Remove(temporary)
		return err
	}
	q.pending = remaining
	return nil
}

func marshalLine(entry queuedLine) ([]byte, error) {
	line, err := common.Marshal(entry)
	if err != nil {
		return nil, err
	}
	return append(line, '\n'), nil
}

func unmarshalStrict(data []byte, out any) error {
	return common.Unmarshal(data, out)
}
