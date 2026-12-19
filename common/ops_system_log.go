package common

import (
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Bounded in-memory system log ring for the admin log viewer. It is fed only
// by SysLog/SysError/FatalLog and read by the admin API; the relay request
// path never writes into it. Every entry is redacted before it is stored, so
// the raw value never lives inside the ring buffer.

const (
	defaultSystemLogCapacity  = 500
	maxSystemLogCapacity      = 5000
	minSystemLogCapacity      = 100
	maxSystemLogMessageLength = 2048
)

type SystemLogEntry struct {
	ID        int64  `json:"id"`
	Seq       int64  `json:"-"`
	Level     string `json:"level"`
	Message   string `json:"message"`
	Timestamp int64  `json:"timestamp"`
	RunID     string `json:"-"`
}

// Ops ring internals. The ring is a fixed-size slice; writes take the lock for
// O(1) pointer/copy work and reads copy at most capacity entries.
var (
	systemLogMu       sync.Mutex
	systemLogEntries  []SystemLogEntry
	systemLogCapacity atomic.Int64
	systemLogDropped  atomic.Int64
	systemLogEnabled  atomic.Int32
)

func init() {
	systemLogCapacity.Store(defaultSystemLogCapacity)
	systemLogEnabled.Store(1)
}

// SystemLogEnabled reports whether the ring accepts entries.
func SystemLogEnabled() bool { return systemLogEnabled.Load() == 1 }

// SetSystemLogCapacity adjusts the retained ring size. Shrinking keeps the most
// recent entries; growing allocates the new slice lazily on the next write.
func SetSystemLogCapacity(capacity int) {
	if capacity < minSystemLogCapacity {
		if capacity <= 0 {
			systemLogEnabled.Store(0)
			return
		}
		capacity = minSystemLogCapacity
	}
	if capacity > maxSystemLogCapacity {
		capacity = maxSystemLogCapacity
	}
	systemLogEnabled.Store(1)
	if int(systemLogCapacity.Load()) == capacity {
		return
	}
	systemLogCapacity.Store(int64(capacity))
	systemLogMu.Lock()
	defer systemLogMu.Unlock()
	if len(systemLogEntries) > capacity {
		systemLogEntries = append([]SystemLogEntry(nil), systemLogEntries[len(systemLogEntries)-capacity:]...)
	} else {
		systemLogEntries = append([]SystemLogEntry(nil), systemLogEntries...)
	}
}

func appendSystemLog(level, message string) {
	if systemLogEnabled.Load() != 1 {
		return
	}
	message = RedactSystemLogMessage(message)
	capacity := int(systemLogCapacity.Load())
	if capacity <= 0 {
		return
	}
	systemLogMu.Lock()
	defer systemLogMu.Unlock()
	entry := SystemLogEntry{ID: nextSystemLogID(), Level: level, Message: message, Timestamp: time.Now().Unix()}
	// The capacity may have been lowered between the atomic load and taking
	// the lock; re-read it under the lock so the ring never grows past its
	// configured bound.
	capacity = int(systemLogCapacity.Load())
	if capacity <= 0 {
		return
	}
	if len(systemLogEntries) >= capacity {
		over := len(systemLogEntries) - capacity + 1
		copy(systemLogEntries, systemLogEntries[over:])
		systemLogEntries = systemLogEntries[:len(systemLogEntries)-over]
		systemLogDropped.Add(int64(over))
	}
	systemLogEntries = append(systemLogEntries, entry)
}

// PurgeSystemLogsBefore removes retained entries older than cutoff. It returns
// the number of removed entries.
func PurgeSystemLogsBefore(cutoff int64) int {
	if cutoff <= 0 {
		return 0
	}
	systemLogMu.Lock()
	defer systemLogMu.Unlock()
	if len(systemLogEntries) == 0 {
		return 0
	}
	kept := systemLogEntries[:0]
	for _, entry := range systemLogEntries {
		if entry.Timestamp >= cutoff {
			kept = append(kept, entry)
		}
	}
	removed := len(systemLogEntries) - len(kept)
	systemLogEntries = kept
	return removed
}

var systemLogID atomic.Int64

func nextSystemLogID() int64 { return systemLogID.Add(1) }

// ClearSystemLog empties the ring and keeps its capacity.
func ClearSystemLog() {
	systemLogMu.Lock()
	systemLogEntries = nil
	systemLogMu.Unlock()
}

// SystemLogSnapshot returns a copy of retained entries matching level (empty
// for all). Entries are ordered oldest first.
func SystemLogSnapshot(level string) []SystemLogEntry {
	systemLogMu.Lock()
	defer systemLogMu.Unlock()
	out := make([]SystemLogEntry, 0, len(systemLogEntries))
	for _, entry := range systemLogEntries {
		if level != "" && entry.Level != level {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// SystemLogStats reports the retained count, configured capacity and dropped count.
func SystemLogStats() (retained int, capacity int, dropped int64) {
	systemLogMu.Lock()
	retained = len(systemLogEntries)
	systemLogMu.Unlock()
	return retained, int(systemLogCapacity.Load()), systemLogDropped.Load()
}

// RedactSystemLogMessage removes credential-shaped values from one log line.
// It is deterministic and safe to call on every SysLog call (bounded number of
// regex passes on a bounded string).
var systemLogRedactors = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	// Authorization: Bearer <token>, Basic <base64>
	{regexp.MustCompile(`(?i)(authorization\s*[:=]\s*(?:bearer|basic)\s+)[A-Za-z0-9._~+/\-=]{4,}`), "${1}[REDACTED]"},
	// key=value / key: value secrets. The value class excludes query separators
	// so a later parameter survives when the line is a URL.
	{regexp.MustCompile(`(?i)\b(api[_-]?key|apikey|x-api-key|x-goog-api-key|access[_-]?token|refresh[_-]?token|id[_-]?token|token|secret|client[_-]?secret|password|passwd|pwd|session|sessionid|cookie|set-cookie|private[_-]?key|authorization)\b(\s*[:=]\s*)("?)[^\s"',;&#]{3,}`), "${1}${2}[REDACTED]"},
	// OpenAI/Anthropic/etc key prefixes regardless of position
	{regexp.MustCompile(`\b(sk-(?:ant-|proj-|live-|test-)?[A-Za-z0-9_\-]{8,}|sk_[A-Za-z0-9]{16,}|sk-or-v1-[A-Za-z0-9]{16,}|AIza[0-9A-Za-z_\-]{20,}|ghp_[A-Za-z0-9]{20,}|gho_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[baprs]-[A-Za-z0-9\-]{10,}|AKIA[0-9A-Z]{16})\b`), "[REDACTED]"},
	// JWTs
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\b`), "[REDACTED]"},
	// URL userinfo (scheme://user:pass@host)
	{regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.\-]*://)([^/\s:@]+):([^/\s@]+)@`), "${1}[REDACTED]@"},
	// Query string credential parameters. The value class stops at '&' and '#',
	// so a second parameter survives the redaction.
	{regexp.MustCompile(`(?i)([?&](?:key|api_key|apikey|token|access_token|secret|password|sig|signature)=)[^&#\s]+`), "${1}[REDACTED]"},
	// Cookie header values
	{regexp.MustCompile(`(?i)((?:cookie|set-cookie)\s*:\s*)([^\r\n]+)`), "${1}[REDACTED]"},
}

func RedactSystemLogMessage(message string) string {
	message = strings.ReplaceAll(message, "\r", "")
	message = strings.ReplaceAll(message, "\n", " ")
	for _, redactor := range systemLogRedactors {
		message = redactor.pattern.ReplaceAllString(message, redactor.replacement)
	}
	if len(message) > maxSystemLogMessageLength {
		cut := maxSystemLogMessageLength
		for cut > 0 && !utf8RuneStart(message[cut]) {
			cut--
		}
		message = message[:cut] + "…"
	}
	return message
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }
