package common

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedactSystemLogMessage(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		absent []string
		keep   string
	}{
		{"bearer", "Authorization: Bearer abcdefghijklmnop", []string{"abcdefghijklmnop"}, "[REDACTED]"},
		{"basic", "authorization=Basic dXNlcjpwYXNzMTIz", []string{"dXNlcjpwYXNzMTIz"}, "[REDACTED]"},
		{"key value", "api_key=super-secret-value retries=3", []string{"super-secret-value"}, "retries=3"},
		{"anthropic key", "upstream failed for sk-ant-api03-ABCDEFGHIJ123456", []string{"sk-ant-api03-ABCDEFGHIJ123456"}, "[REDACTED]"},
		{"google key", "key AIzaSyB1234567890abcdefghij rejected", []string{"AIzaSyB1234567890abcdefghij"}, "[REDACTED]"},
		{"jwt", "token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.Zm9vYmFyYmF6cXV4 accepted", []string{"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.Zm9vYmFyYmF6cXV4"}, "[REDACTED]"},
		{"url userinfo", "redis://user:pass123@127.0.0.1:6379", []string{"pass123"}, "[REDACTED]@"},
		{"query", "https://host/cb?api_key=rawtoken&ok=1", []string{"rawtoken"}, "ok=1"},
		{"cookie", "Cookie: session=abcdef123456; other=1", []string{"abcdef123456"}, "[REDACTED]"},
		{"newline", "line1\nline2\r\nline3", []string{"\n", "\r"}, "line1 line2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := RedactSystemLogMessage(tc.input)
			for _, secret := range tc.absent {
				assert.NotContains(t, out, secret)
			}
			assert.Contains(t, out, tc.keep)
		})
	}
	assert.LessOrEqual(t, len(RedactSystemLogMessage(strings.Repeat("a", 5000))), maxSystemLogMessageLength+4)
}

func TestSystemLogRingBoundedAndPaged(t *testing.T) {
	ClearSystemLog()
	t.Cleanup(func() { ClearSystemLog(); SetSystemLogCapacity(defaultSystemLogCapacity) })
	SetSystemLogCapacity(minSystemLogCapacity)
	for i := range minSystemLogCapacity + 25 {
		appendSystemLog("info", "entry "+strings.Repeat("x", 1)+string(rune('a'+i%26)))
	}
	retained, capacity, dropped := SystemLogStats()
	assert.Equal(t, minSystemLogCapacity, capacity)
	assert.LessOrEqual(t, retained, capacity)
	assert.GreaterOrEqual(t, dropped, int64(25))
	snapshot := SystemLogSnapshot("")
	assert.Len(t, snapshot, capacity)
	assert.Greater(t, snapshot[len(snapshot)-1].ID, snapshot[0].ID)

	// Purge by cutoff keeps only entries at or after the cutoff.
	cutoff := snapshot[len(snapshot)-1].Timestamp + 1
	assert.Equal(t, capacity, PurgeSystemLogsBefore(cutoff))
	assert.Empty(t, SystemLogSnapshot(""))
}
