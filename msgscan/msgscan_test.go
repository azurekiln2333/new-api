package msgscan

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanMessagesOriginalSpans(t *testing.T) {
	for _, tc := range []struct {
		name, body, container string
		kind                  ContainerKind
		items, roles          []string
	}{
		{
			name:      "spaced messages and scalar items",
			body:      ` { "model":"example", "messages" : [ { "content":"hello", "role" : "user" }, "text", 1.25e+03, true, null, [ 1, 2 ] ], "outside": {"keep":42} } `,
			container: "messages", kind: ContainerArray,
			items: []string{`{ "content":"hello", "role" : "user" }`, `"text"`, `1.25e+03`, `true`, `null`, `[ 1, 2 ]`},
			roles: []string{"user", "", "", "", "", ""},
		},
		{
			name:      "priority independent of order",
			body:      `{"prompt":"fallback","contents":["gemini"],"input":["responses"],"messages":[{"role":"assistant","unknown":9}]}`,
			container: "messages", kind: ContainerArray,
			items: []string{`{"role":"assistant","unknown":9}`}, roles: []string{"assistant"},
		},
		{
			name:      "last duplicate top key and fallback type",
			body:      `{"messages":["discard"],"input":[{"role":null,"type":"message"}],"messages":null}`,
			container: "input", kind: ContainerArray,
			items: []string{`{"role":null,"type":"message"}`}, roles: []string{"message"},
		},
		{
			name:      "duplicate messages not merged",
			body:      `{"messages":["discard"],"messages":[{"role":"user","role":4,"type":"input_text"},{"role":"user","role":"assistant"},{"role":"","type":"other"}]}`,
			container: "messages", kind: ContainerArray,
			items: []string{`{"role":"user","role":4,"type":"input_text"}`, `{"role":"user","role":"assistant"}`, `{"role":"","type":"other"}`},
			roles: []string{"input_text", "assistant", ""},
		},
		{
			name:      "escaped key and unicode role",
			body:      `{"mess\u0061ges":[{"r\u006fle":"\u7528户","content":"\u4f60好\/path\\file\n"}]}`,
			container: "messages", kind: ContainerArray,
			items: []string{`{"r\u006fle":"\u7528户","content":"\u4f60好\/path\\file\n"}`}, roles: []string{"用户"},
		},
		{
			name:      "string container retains quotes",
			body:      `{"messages":{},"input":"hello\n\u4e16界","contents":[1]}`,
			container: "input", kind: ContainerString,
			items: []string{`"hello\n\u4e16界"`}, roles: []string{""},
		},
		{name: "empty array wins", body: `{"messages":[],"input":"unused"}`, container: "messages", kind: ContainerArray},
		{name: "empty prompt", body: `{"prompt":""}`, container: "prompt", kind: ContainerString, items: []string{`""`}, roles: []string{""}},
		{name: "non-container body", body: `{"messages":42,"unknown":[1,2]}`},
		{name: "valid non-object body", body: `["not a request object",1]`},
		{
			name:      "surrogate role and long unknown key",
			body:      `{"messages01234567890123456789012345678901234567890":["ignored"],"messages":[{"role":"\ud83d\ude00-user","type":"ignored"}]}`,
			container: "messages", kind: ContainerArray,
			items: []string{`{"role":"\ud83d\ude00-user","type":"ignored"}`}, roles: []string{"😀-user"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body)
			scan, err := ScanMessages(body)
			require.NoError(t, err)
			assert.True(t, scan.BodyComplete)
			assert.Equal(t, sha256.Sum256(body), scan.BodySHA256)
			assert.Equal(t, tc.container, scan.Container)
			assert.Equal(t, tc.kind, scan.ContainerKind)
			require.Len(t, scan.Segments, len(tc.items))
			readerScan, err := ScanMessagesReaderAt(bytes.NewReader(body), int64(len(body)))
			require.NoError(t, err)
			assert.Equal(t, scan, readerScan)
			var reconstructed bytes.Buffer
			previous := 0
			for index, segment := range scan.Segments {
				assert.Equal(t, index, segment.Index)
				assert.Equal(t, tc.items[index], string(segment.Bytes(body)))
				assert.Equal(t, tc.roles[index], segment.Role)
				assert.Equal(t, sha256.Sum256([]byte(tc.items[index])), segment.RawSHA256)
				require.GreaterOrEqual(t, segment.Start, previous)
				require.Greater(t, segment.End, segment.Start)
				assert.GreaterOrEqual(t, segment.Start, scan.Start)
				assert.LessOrEqual(t, segment.End, scan.End)
				reconstructed.Write(body[previous:segment.Start])
				reconstructed.Write(segment.Bytes(body))
				previous = segment.End
			}
			reconstructed.Write(body[previous:])
			assert.Equal(t, body, reconstructed.Bytes())
			if tc.kind == ContainerNone {
				assert.Zero(t, scan.Start)
				assert.Equal(t, len(body), scan.End)
			}
		})
	}
}

func TestScanMessagesCanonicalIdentity(t *testing.T) {
	first, err := ScanMessages([]byte(`{"messages":[{ "role":"user", "content":"\u4f60好\/file", "n":1e+03 }]}`))
	require.NoError(t, err)
	second, err := ScanMessages([]byte(`{"messages":[{"n":1e+03,"content":"你好/file","role":"user"}]}`))
	require.NoError(t, err)
	require.Len(t, first.Segments, 1)
	require.Len(t, second.Segments, 1)
	assert.True(t, first.Segments[0].Canonical)
	assert.NotEqual(t, first.Segments[0].RawSHA256, second.Segments[0].RawSHA256)
	assert.Equal(t, first.Segments[0].CanonSHA256, second.Segments[0].CanonSHA256)
	assert.Equal(t, sha256.Sum256([]byte(`{"content":"你好/file","n":1e+03,"role":"user"}`)), first.Segments[0].CanonSHA256)

	for _, length := range []int{MaxCanonicalBytes - 1, MaxCanonicalBytes, MaxCanonicalBytes + 1} {
		const prefix = `{"role":"user","content":"`
		const suffix = `"}`
		item := prefix + strings.Repeat("x", length-len(prefix)-len(suffix)) + suffix
		scan, err := ScanMessages([]byte(`{"messages":[` + item + `]}`))
		require.NoError(t, err)
		require.Len(t, scan.Segments, 1)
		segment := scan.Segments[0]
		assert.Equal(t, length <= MaxCanonicalBytes, segment.Canonical)
		assert.Equal(t, "user", segment.Role)
		assert.Equal(t, sha256.Sum256([]byte(item)), segment.RawSHA256)
		if !segment.Canonical {
			assert.Equal(t, segment.RawSHA256, segment.CanonSHA256)
		}
	}
}

func TestScanMessagesCanonicalSequence(t *testing.T) {
	longText := strings.Repeat("window text / ", 3000)
	oversized := `{"role":"user","content":"` + strings.Repeat("x", MaxCanonicalBytes) + `"}`
	items := []struct {
		raw, canonical, role string
	}{
		{raw: `{ "role":"user", "content":"` + longText + `" }`, canonical: `{"content":"` + longText + `","role":"user"}`, role: "user"},
		{raw: `{}`, canonical: `{}`},
		{raw: `[{"z":18446744073709551615,"a":9007199254740993},1e+03,-0,0.000]`, canonical: `[{"a":9007199254740993,"z":18446744073709551615},1e+03,-0,0.000]`},
		{raw: `{"role":"assistant","content":"\u4f60好\/file\\path\n\ud83d\ude00","n":1e-003}`, canonical: `{"content":"你好/file\\path\n😀","n":1e-003,"role":"assistant"}`, role: "assistant"},
		{raw: `"a scalar between canonical values"`},
		{raw: oversized, role: "user"},
		{raw: `[]`, canonical: `[]`},
		{raw: `{"z":{"b":true,"a":null},"role":"user","role":"assistant","content":"last"}`, canonical: `{"content":"last","role":"assistant","z":{"a":null,"b":true}}`, role: "assistant"},
	}
	var body bytes.Buffer
	body.WriteString(`{"messages":[`)
	for index, item := range items {
		if index > 0 {
			body.WriteString(", \n\t")
		}
		body.WriteString(item.raw)
	}
	body.WriteString(`],"outside":{"unchanged":true}}`)
	payload := body.Bytes()
	for _, source := range []string{"memory", "reader"} {
		t.Run(source, func(t *testing.T) {
			var scan Scan
			var err error
			if source == "memory" {
				scan, err = ScanMessages(payload)
			} else {
				reader := &sequentialReaderAt{body: payload}
				scan, err = ScanMessagesReaderAt(reader, int64(len(payload)))
				assert.Equal(t, int64(len(payload)), reader.next)
			}
			require.NoError(t, err)
			require.Len(t, scan.Segments, len(items))
			assert.True(t, scan.BodyComplete)
			assert.Equal(t, sha256.Sum256(payload), scan.BodySHA256)
			for index, item := range items {
				segment := scan.Segments[index]
				assert.Equal(t, item.raw, string(segment.Bytes(payload)), "message %d", index)
				assert.Equal(t, sha256.Sum256([]byte(item.raw)), segment.RawSHA256, "message %d", index)
				assert.Equal(t, item.role, segment.Role, "message %d", index)
				assert.Equal(t, item.canonical != "", segment.Canonical, "message %d", index)
				wantCanonical := segment.RawSHA256
				if item.canonical != "" {
					wantCanonical = sha256.Sum256([]byte(item.canonical))
				}
				assert.Equal(t, wantCanonical, segment.CanonSHA256, "message %d must not reuse the preceding value or round numeric lexemes", index)
			}
		})
	}
}

func TestScanMessagesInvalidJSONFallsBack(t *testing.T) {
	for _, body := range []string{
		``, ` `, `{"messages":[`, `{"messages":[1,]}`, `{"messages":[01]}`,
		`{"messages":[1e]}`, `{"messages":[-.1]}`, `{"messages":[truefalse]}`,
		`{"messages":["\x"]}`, `{"messages":["\u012z"]}`,
		"{\"messages\":[\"raw\nnewline\"]}",
		`{"messages":[],"outside":}`, `{"messages":[]} trailing`,
		`{"messages":[],}`, `{"messages":[{}],"outside":[1,]}`,
		`{"messages":[{"n":9007199254740993},[1e+03],{"n":1e}]}`,
		`{"messages":[{"n":9007199254740993},[],{"content":"last"}]} trailing`,
	} {
		t.Run(body, func(t *testing.T) {
			scan, err := ScanMessages([]byte(body))
			require.Error(t, err)
			assert.Equal(t, Scan{Start: 0, End: len(body), BodySHA256: sha256.Sum256([]byte(body)), BodyComplete: true}, scan)
			readerScan, readerErr := ScanMessagesReaderAt(strings.NewReader(body), int64(len(body)))
			require.Error(t, readerErr)
			assert.Equal(t, scan, readerScan)
		})
	}
}

// sequentialReaderAt rejects overlapping reads and requests larger than the
// scanner's bounded window. It exercises the disk-style API without making
// the whole-body Bytes method available to the scanner.
type sequentialReaderAt struct {
	body []byte
	next int64
}

func (r *sequentialReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off != r.next || len(p) > 32<<10 {
		return 0, errors.New("non-sequential or unbounded read")
	}
	n := copy(p, r.body[off:])
	r.next += int64(n)
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func TestScanMessagesReaderAtLongMessage(t *testing.T) {
	role := strings.Repeat("用", 20)
	item := `{"content":"` + strings.Repeat("long history / 日本語 / ", 120_000) + `","role":"` + role + `"}`
	body := []byte(`{"ignored":"` + strings.Repeat("x", 32_765) + `","messages":[` + item + `]}`)
	reader := &sequentialReaderAt{body: body}
	scan, err := ScanMessagesReaderAt(reader, int64(len(body)))
	require.NoError(t, err)
	require.Len(t, scan.Segments, 1)
	assert.Equal(t, int64(len(body)), reader.next)
	assert.True(t, scan.BodyComplete)
	assert.Equal(t, sha256.Sum256(body), scan.BodySHA256)
	segment := scan.Segments[0]
	assert.Equal(t, item, string(segment.Bytes(body)))
	assert.Equal(t, sha256.Sum256([]byte(item)), segment.RawSHA256)
	assert.Equal(t, segment.RawSHA256, segment.CanonSHA256)
	assert.False(t, segment.Canonical)
	assert.Equal(t, strings.Repeat("用", 10), segment.Role)
	assert.True(t, utf8.ValidString(segment.Role))
	memoryScan, err := ScanMessages(body)
	require.NoError(t, err)
	assert.Equal(t, scan, memoryScan)
}

func TestSegmentBytesAndSourceBounds(t *testing.T) {
	body := []byte("prefix-message-suffix")
	view := (Segment{Start: 7, End: 14}).Bytes(body)
	require.Equal(t, "message", string(view))
	view[0] = 'M'
	assert.Equal(t, byte('M'), body[7])
	for _, segment := range []Segment{{Start: -1, End: 1}, {Start: 2, End: 1}, {End: len(body) + 1}} {
		assert.Nil(t, segment.Bytes(body))
	}
	_, err := ScanMessagesReaderAt(nil, 0)
	require.Error(t, err)
	_, err = ScanMessagesReaderAt(bytes.NewReader(nil), -1)
	require.Error(t, err)
	scan, err := ScanMessagesReaderAt(strings.NewReader(`{"messages":[]}`), 100)
	require.Error(t, err)
	assert.False(t, scan.BodyComplete)
	assert.Zero(t, scan.BodySHA256, "an incomplete source must not expose a partial digest")
}

func TestScanMessagesWindowBoundaries(t *testing.T) {
	const prefix = `{"messages":[{"role":"user","content":"`
	for _, boundary := range []int{32<<10 - 2, 32<<10 - 1, 32 << 10} {
		itemBody := prefix + strings.Repeat("x", boundary-len(prefix)) + `\u4f60\ud83d\ude00\/\\\n","number":-1.25e+03}]}`
		reader := &sequentialReaderAt{body: []byte(itemBody)}
		scan, err := ScanMessagesReaderAt(reader, int64(len(itemBody)))
		require.NoError(t, err)
		require.Len(t, scan.Segments, 1)
		segment := scan.Segments[0]
		assert.Equal(t, sha256.Sum256(segment.Bytes([]byte(itemBody))), segment.RawSHA256)
		assert.Equal(t, "user", segment.Role)
		assert.True(t, segment.Canonical)
		assert.True(t, scan.BodyComplete)
		assert.Equal(t, sha256.Sum256([]byte(itemBody)), scan.BodySHA256)
	}
}

func TestScanMessagesInvalidDigestDrainsOnce(t *testing.T) {
	for _, body := range []string{
		`{"messages":[{"content":"` + strings.Repeat("x", 32<<10) + `"},{"content":"\x"}]}`,
		`!` + strings.Repeat("unparsed suffix ", 8000),
		`{"messages":[]} trailing ` + strings.Repeat("unparsed suffix ", 8000),
		`{"messages":["` + strings.Repeat("x", 32<<10) + `\x` + strings.Repeat("unparsed suffix ", 8000),
	} {
		reader := &sequentialReaderAt{body: []byte(body)}
		scan, err := ScanMessagesReaderAt(reader, int64(len(body)))
		require.Error(t, err)
		assert.Equal(t, int64(len(body)), reader.next)
		assert.True(t, scan.BodyComplete)
		assert.Equal(t, sha256.Sum256([]byte(body)), scan.BodySHA256)
		assert.Empty(t, scan.Segments)
		assert.Empty(t, scan.Container)
	}
}
