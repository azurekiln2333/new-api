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

func TestScanMessagesCanonicalStringObjects(t *testing.T) {
	longRole := strings.Repeat("r", 32) + "-full-role-tail"
	unicodeRole := strings.Repeat("用", 20)
	const itemPrefix = `{"role":"user","content":"`
	const itemSuffix = `"}`
	boundaryText := strings.Repeat("x", (64<<10)-len(itemPrefix)-len(itemSuffix))
	const longRolePrefix = `{"content":"hello","role":"`
	boundaryRole := strings.Repeat("r", (64<<10)-len(longRolePrefix)-len(itemSuffix))
	for _, tc := range []struct {
		name, raw, canonical, role string
	}{
		{"role first", `{"role":"user","content":"hello"}`, `{"content":"hello","role":"user"}`, "user"},
		{"content first with whitespace", "{\n\t\"content\" : \"hello\", \"role\" : \"assistant\"\r\n}", `{"content":"hello","role":"assistant"}`, "assistant"},
		{"empty strings", `{"role":"","content":""}`, `{"content":"","role":""}`, ""},
		{"literal HTML and line separators", "{\"role\":\"<>&\u2028\u2029\",\"content\":\"<>&/\u2028\u2029日本😀�\"}", `{"content":"\u003c\u003e\u0026/\u2028\u2029日本😀�","role":"\u003c\u003e\u0026\u2028\u2029"}`, "<>&\u2028\u2029"},
		{"full role beyond metadata prefix", `{"role":"` + longRole + `","content":"hello"}`, `{"content":"hello","role":"` + longRole + `"}`, longRole[:32]},
		{"full unicode role", `{"content":"hello","role":"` + unicodeRole + `"}`, `{"content":"hello","role":"` + unicodeRole + `"}`, strings.Repeat("用", 10)},
		{"escaped values and HTML", `{"role":"\u7528户","content":"\u4f60好\/file\\path\n\"quote\"\t\b\f\r\u0000\ud83d\ude00\u2028\u2029<>&"}`, `{"content":"你好/file\\path\n\"quote\"\t\b\f\r\u0000😀\u2028\u2029\u003c\u003e\u0026","role":"用户"}`, "用户"},
		{"unpaired surrogates", `{"role":"\ud800","content":"\udc00\ud800x"}`, `{"content":"��x","role":"�"}`, "�"},
		{"invalid UTF8 is replaced", `{"role":"user","content":"` + string([]byte{0xff, 0xc0}) + `x"}`, `{"content":"��x","role":"user"}`, "user"},
		{"below 64KiB", itemPrefix + boundaryText[1:] + itemSuffix, `{"content":"` + boundaryText[1:] + `","role":"user"}`, "user"},
		{"exactly 64KiB role first", itemPrefix + boundaryText + itemSuffix, `{"content":"` + boundaryText + `","role":"user"}`, "user"},
		{"exactly 64KiB content first", `{"content":"` + boundaryText + `","role":"user"}`, `{"content":"` + boundaryText + `","role":"user"}`, "user"},
		{"above 64KiB", itemPrefix + boundaryText + "x" + itemSuffix, "", "user"},
		{"full role exactly 64KiB", longRolePrefix + boundaryRole + itemSuffix, longRolePrefix + boundaryRole + itemSuffix, strings.Repeat("r", 32)},
		{"full role above 64KiB", longRolePrefix + boundaryRole + "r" + itemSuffix, "", strings.Repeat("r", 32)},
		{"missing role", `{"content":"hello"}`, `{"content":"hello"}`, ""},
		{"missing content", `{"role":"user"}`, `{"role":"user"}`, "user"},
		{"duplicate role", `{"role":"user","content":"hello","role":"assistant"}`, `{"content":"hello","role":"assistant"}`, "assistant"},
		{"duplicate content", `{"content":"first","role":"user","content":"last"}`, `{"content":"last","role":"user"}`, "user"},
		{"duplicate role ends in null", `{"role":"user","content":"hello","role":null}`, `{"content":"hello","role":null}`, ""},
		{"duplicate content ends in null", `{"content":"first","role":"user","content":null}`, `{"content":null,"role":"user"}`, "user"},
		{"escaped role key", `{"r\u006fle":"user","content":"hello"}`, `{"content":"hello","role":"user"}`, "user"},
		{"escaped content key", `{"role":"user","cont\u0065nt":"hello"}`, `{"content":"hello","role":"user"}`, "user"},
		{"escaped duplicate ends in null", `{"role":"user","content":"hello","r\u006fle":null}`, `{"content":"hello","role":null}`, ""},
		{"case sensitive map keys", `{"Role":"upper","Content":"kept","role":"user","content":"hello"}`, `{"Content":"kept","Role":"upper","content":"hello","role":"user"}`, "user"},
		{"unknown string key", `{"role":"user","content":"hello","name":"tool"}`, `{"content":"hello","name":"tool","role":"user"}`, "user"},
		{"unknown numeric keys preserve lexemes", `{"role":"user","content":"hello","z":18446744073709551615,"a":9007199254740993,"exp":1e+03,"zero":-0,"decimal":0.000}`, `{"a":9007199254740993,"content":"hello","decimal":0.000,"exp":1e+03,"role":"user","z":18446744073709551615,"zero":-0}`, "user"},
		{"nested content", `{"role":"user","content":{"z":[true,null],"a":"text"}}`, `{"content":{"a":"text","z":[true,null]},"role":"user"}`, "user"},
		{"array content", `{"content":[{"type":"text","text":"hello"}],"role":"user"}`, `{"content":[{"text":"hello","type":"text"}],"role":"user"}`, "user"},
		{"numeric role", `{"role":9007199254740993,"content":"hello"}`, `{"content":"hello","role":9007199254740993}`, ""},
		{"boolean content", `{"role":"user","content":false}`, `{"content":false,"role":"user"}`, "user"},
		{"type fallback", `{"role":null,"content":"hello","type":"input_text"}`, `{"content":"hello","role":null,"type":"input_text"}`, "input_text"},
		{"array message", `[{"role":"user","content":"hello"},1e-003]`, `[{"content":"hello","role":"user"},1e-003]`, ""},
		{"scalar message", `"hello"`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prefix = `{"messages":[`
			payload := []byte(prefix + tc.raw + `],"outside":true}`)
			rawDigest := sha256.Sum256([]byte(tc.raw))
			canonicalDigest := rawDigest
			if tc.canonical != "" {
				canonicalDigest = sha256.Sum256([]byte(tc.canonical))
			}
			want := Scan{
				Container: "messages", ContainerKind: ContainerArray,
				Start: len(prefix) - 1, End: len(prefix) + len(tc.raw) + 1,
				BodySHA256: sha256.Sum256(payload), BodyComplete: true,
				Segments: []Segment{{
					Index: 0, Start: len(prefix), End: len(prefix) + len(tc.raw), Role: tc.role,
					RawSHA256: rawDigest, CanonSHA256: canonicalDigest, Canonical: tc.canonical != "",
				}},
			}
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
					assert.Equal(t, want, scan)
					require.Len(t, scan.Segments, 1)
					assert.Equal(t, tc.raw, string(scan.Segments[0].Bytes(payload)))
				})
			}
		})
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
		{raw: `{"content":"after fallback","role":"assistant"}`, canonical: `{"content":"after fallback","role":"assistant"}`, role: "assistant"},
		{raw: `{"role":"","content":""}`, canonical: `{"content":"","role":""}`},
		{raw: `{"role":"user","content":"hello","content":null}`, canonical: `{"content":null,"role":"user"}`, role: "user"},
		{raw: `{"role":"user","content":"final"}`, canonical: `{"content":"final","role":"user"}`, role: "user"},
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
		`{"messages":[{"role":"user","content":"ok"},{"role":"assistant","content":"bad","content":}]}`,
		`{"messages":[{"role":"user","content":"ok"},{"role":"assistant","content":"\"}]}`,
		`{"messages":[{"role":"user","content":"ok"},{"role":"assistant","content":"bad\x"}]}`,
		`{"messages":[{"role":"user","content":"ok"}]} trailing`,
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
	for _, body := range []string{
		`{"messages":[]}`,
		`{"messages":[{"role":"user","content":"first"},{"role":"assistant","content":"` + strings.Repeat("x", 32<<10),
	} {
		scan, err := ScanMessagesReaderAt(strings.NewReader(body), int64(len(body)+10))
		require.Error(t, err)
		assert.False(t, scan.BodyComplete)
		assert.Zero(t, scan.BodySHA256, "an incomplete source must not expose a partial digest")
		assert.Empty(t, scan.Segments)
		assert.Empty(t, scan.Container)
	}
}

func TestScanMessagesWindowBoundaries(t *testing.T) {
	const prefix = `{"messages":[`
	const contentPrefix = `{"role":"user","content":"`
	const rolePrefix = `{"content":"hello","role":"`
	for _, boundary := range []struct {
		name   string
		offset int
	}{
		{"last two bytes", 32<<10 - 2},
		{"last byte", 32<<10 - 1},
		{"next window", 32 << 10},
	} {
		text := strings.Repeat("x", boundary.offset-len(prefix)-len(contentPrefix))
		roleText := strings.Repeat("x", boundary.offset-len(prefix)-len(rolePrefix))
		keyPadding := strings.Repeat(" ", boundary.offset-len(prefix)-1)
		for _, tc := range []struct {
			name, raw, canonical, role string
		}{
			{"literal key", `{` + keyPadding + `"role":"user","content":"hello"}`, `{"content":"hello","role":"user"}`, "user"},
			{"escaped key", `{` + keyPadding + `"r\u006fle":"user","content":"hello"}`, `{"content":"hello","role":"user"}`, "user"},
			{"number and escaped content", contentPrefix + text + `\u4f60\ud83d\ude00\/\\\n","number":-1.25e+03}`, `{"content":"` + text + `你😀/\\\n","number":-1.25e+03,"role":"user"}`, "user"},
			{"literal content", contentPrefix + text + "你😀<>&/\u2028\u2029\"}", `{"content":"` + text + `你😀\u003c\u003e\u0026/\u2028\u2029","role":"user"}`, "user"},
			{"literal full role", rolePrefix + roleText + `你😀"}`, rolePrefix + roleText + `你😀"}`, strings.Repeat("x", 32)},
			{"escaped content", contentPrefix + text + `\u4f60\ud83d\ude00"}`, `{"content":"` + text + `你😀","role":"user"}`, "user"},
			{"escaped full role", rolePrefix + roleText + `\u4f60\ud83d\ude00"}`, rolePrefix + roleText + `你😀"}`, strings.Repeat("x", 32)},
			{"invalid UTF8 content", contentPrefix + text + string([]byte{0xe4, 0xbd}) + `X"}`, `{"content":"` + text + `��X","role":"user"}`, "user"},
			{"invalid UTF8 full role", rolePrefix + roleText + string([]byte{0xe4, 0xbd}) + `X"}`, rolePrefix + roleText + `��X"}`, strings.Repeat("x", 32)},
		} {
			t.Run(boundary.name+"/"+tc.name, func(t *testing.T) {
				body := []byte(prefix + tc.raw + `]}`)
				scan, err := ScanMessages(body)
				require.NoError(t, err)
				reader := &sequentialReaderAt{body: body}
				readerScan, err := ScanMessagesReaderAt(reader, int64(len(body)))
				require.NoError(t, err)
				assert.Equal(t, int64(len(body)), reader.next)
				assert.Equal(t, scan, readerScan)
				require.Len(t, scan.Segments, 1)
				assert.True(t, scan.BodyComplete)
				assert.Equal(t, sha256.Sum256(body), scan.BodySHA256)
				segment := scan.Segments[0]
				assert.Equal(t, tc.raw, string(segment.Bytes(body)))
				assert.Equal(t, sha256.Sum256([]byte(tc.raw)), segment.RawSHA256)
				assert.Equal(t, sha256.Sum256([]byte(tc.canonical)), segment.CanonSHA256)
				assert.Equal(t, tc.role, segment.Role)
				assert.True(t, segment.Canonical)
			})
		}
	}
}

// TestScanMessagesSpansStraddlingWindows pins the 32 KiB input-window refill for
// the simple-span canonical path. A token may be split across two windows while
// the recorded offsets stay absolute in the request body and the canonical bytes
// stay byte-identical to the standard decoder's output.
func TestScanMessagesSpansStraddlingWindows(t *testing.T) {
	const (
		boundary = 32 << 10
		head     = `{"pad":"`
		mid      = `","messages":[`
		itemHead = `{"role":"user","content":"AA`
	)
	// partial is the non-empty byte prefix of marker that ends window A; the
	// remaining marker bytes start window B.
	for _, tc := range []struct {
		name, raw, marker, partial, canonical, role string
	}{
		{name: "content rune straddles", raw: itemHead + "你" + `CC"}`, marker: "你", partial: "\xe4", canonical: `{"content":"AA你CC","role":"user"}`, role: "user"},
		{name: "four byte rune straddles", raw: itemHead + "😀" + `CC"}`, marker: "😀", partial: "\xf0\x9f", canonical: `{"content":"AA😀CC","role":"user"}`, role: "user"},
		{name: "role rune straddles", raw: `{"content":"AA","role":"x你y"}`, marker: "你", partial: "\xe4", canonical: `{"content":"AA","role":"x你y"}`, role: "x你y"},
		{name: "content escape straddles", raw: `{"role":"user","content":"AA\nCC"}`, marker: `\n`, partial: `\`, canonical: `{"content":"AA\nCC","role":"user"}`, role: "user"},
		{name: "closing quote straddles", raw: `{"role":"user","content":"AA"}`, marker: `"}`, partial: `"`, canonical: `{"content":"AA","role":"user"}`, role: "user"},
		{name: "literal key straddles", raw: `{"role":"user","content":"hello"}`, marker: `"role"`, partial: `"`, canonical: `{"content":"hello","role":"user"}`, role: "user"},
		{name: "escaped key straddles", raw: `{"r\u006fle":"user","content":"hello"}`, marker: `"r\u006fle"`, partial: `"`, canonical: `{"content":"hello","role":"user"}`, role: "user"},
		{name: "invalid UTF8 straddles", raw: itemHead + string([]byte{0xe4, 0xbd}) + `XCC"}`, marker: string([]byte{0xe4, 0xbd}), partial: "\xe4", canonical: `{"content":"AA` + "\uFFFD\uFFFD" + `XCC","role":"user"}`, role: "user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lead := len(tc.partial)
			require.GreaterOrEqual(t, lead, 1)
			require.Less(t, lead, len(tc.marker), "the marker must straddle the window boundary")
			require.Equal(t, tc.marker[:lead], tc.partial)
			index := strings.Index(tc.raw, tc.marker)
			require.GreaterOrEqual(t, index, 0)
			require.Equal(t, 1, strings.Count(tc.raw, tc.marker), "the marker must be unique in the message")

			padding := strings.Repeat("p", boundary-lead-len(head)-len(mid)-index)
			body := []byte(head + padding + mid + tc.raw + "]}")
			rawStart := len(head) + len(padding) + len(mid)
			markerStart := rawStart + index
			require.Equal(t, boundary-lead, markerStart)
			require.Greater(t, markerStart+len(tc.marker), boundary)

			scan, err := ScanMessages(body)
			require.NoError(t, err)
			assert.True(t, scan.BodyComplete)
			assert.Equal(t, sha256.Sum256(body), scan.BodySHA256)
			assert.Equal(t, "messages", scan.Container)
			assert.Equal(t, ContainerArray, scan.ContainerKind)
			require.Len(t, scan.Segments, 1)
			reader := &sequentialReaderAt{body: body}
			readerScan, err := ScanMessagesReaderAt(reader, int64(len(body)))
			require.NoError(t, err)
			assert.Equal(t, int64(len(body)), reader.next)
			assert.Equal(t, scan, readerScan)

			segment := scan.Segments[0]
			assert.Equal(t, rawStart, segment.Start)
			assert.Equal(t, rawStart+len(tc.raw), segment.End)
			assert.Equal(t, tc.raw, string(segment.Bytes(body)))
			assert.Equal(t, sha256.Sum256([]byte(tc.raw)), segment.RawSHA256)
			assert.Equal(t, sha256.Sum256([]byte(tc.canonical)), segment.CanonSHA256)
			assert.True(t, segment.Canonical)
			assert.Equal(t, tc.role, segment.Role)
			assert.Equal(t, rawStart-1, scan.Start)
			assert.Equal(t, rawStart+len(tc.raw)+1, scan.End)
		})
	}
}

func TestScanMessagesInvalidDigestDrainsOnce(t *testing.T) {
	for _, body := range []string{
		`{"messages":[{"content":"` + strings.Repeat("x", 32<<10) + `"},{"content":"\x"}]}`,
		`{"messages":[{"role":"user","content":"first"},{"content":"` + strings.Repeat("x", 32<<10) + `\x"}]}`,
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
		memoryScan, memoryErr := ScanMessages([]byte(body))
		require.Error(t, memoryErr)
		assert.Equal(t, scan, memoryScan)
	}
}
