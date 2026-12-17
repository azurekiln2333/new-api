// Package msgscan locates the original message bytes in a JSON request without
// retaining the request or decoding its complete body.
package msgscan

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"unicode/utf8"
)

type ContainerKind uint8

const (
	ContainerNone ContainerKind = iota
	ContainerArray
	ContainerString
)

const MaxCanonicalBytes = 64 << 10

type Segment struct {
	Index, Start, End int
	Role              string
	RawSHA256         [32]byte
	CanonSHA256       [32]byte
	Canonical         bool
}

// Bytes returns a view into body; an invalid range returns nil.
func (s Segment) Bytes(body []byte) []byte {
	if s.Start < 0 || s.End < s.Start || s.End > len(body) {
		return nil
	}
	return body[s.Start:s.End]
}

type Scan struct {
	Container     string
	ContainerKind ContainerKind
	Start, End    int
	Segments      []Segment
	// BodySHA256 covers every original byte, including whitespace and any
	// unread suffix after a syntax error. BodyComplete is false on an I/O
	// failure so callers never mistake a partial digest for raw evidence.
	BodySHA256   [32]byte
	BodyComplete bool
}

func ScanMessages(body []byte) (Scan, error) {
	return ScanMessagesReaderAt(bytes.NewReader(body), int64(len(body)))
}

// ScanMessagesReaderAt reads each input byte at most once. Its scratch space is
// one input window of at most 32 KiB and a bounded canonical codec input of at
// most 64 KiB; the returned metadata grows with the number of message items.
// Neither the reader nor request bytes are retained.
func ScanMessagesReaderAt(r io.ReaderAt, size int64) (Scan, error) {
	if size < 0 || uint64(size) > uint64(^uint(0)>>1) || r == nil {
		return Scan{}, errors.New("invalid message source")
	}
	fallback := Scan{Start: 0, End: int(size)}
	p := scanner{reader: io.NewSectionReader(r, 0, size), size: size, buffer: make([]byte, int(min(size, 32<<10))), bodyDigest: sha256.New()}
	var candidates [4]Scan
	err := p.space()
	if err == nil && p.peek() == '{' {
		err = p.object(0, nil, &candidates)
	} else if err == nil {
		err = p.value(0, nil)
	}
	if err == nil {
		err = p.space()
	}
	if err == nil && p.offset() != size {
		err = errors.New("unexpected JSON suffix")
	}
	// The parser can stop before the end of malformed JSON. The already-read
	// window has been hashed in peek; drain only the remaining windows once.
	// Keep the syntax error, but an incomplete underlying read is authoritative.
	if p.err != nil {
		return fallback, p.err
	}
	if p.reader.Size() > 0 {
		drained, readErr := io.CopyBuffer(p.bodyDigest, p.reader, p.buffer)
		p.bodyRead += drained
		if readErr != nil {
			return fallback, readErr
		}
	}
	if p.bodyRead != size {
		return fallback, io.ErrUnexpectedEOF
	}
	p.bodyDigest.Sum(fallback.BodySHA256[:0])
	fallback.BodyComplete = true
	if err != nil {
		return fallback, err
	}
	for _, candidate := range candidates {
		if candidate.ContainerKind != ContainerNone {
			candidate.BodySHA256, candidate.BodyComplete = fallback.BodySHA256, true
			return candidate, nil
		}
	}
	return fallback, nil
}

var (
	canonicalMessagePrefix   = []byte(`{"content":`)
	canonicalRoleSeparator   = []byte(`,"role":`)
	canonicalMessageSuffix   = []byte(`}`)
	canonicalJSONStringQuote = []byte{'"'}
	canonicalLessEscape      = []byte(`\u003c`)
	canonicalGreaterEscape   = []byte(`\u003e`)
	canonicalAmpersandEscape = []byte(`\u0026`)
	canonicalLineSepEscape   = []byte(`\u2028`)
	canonicalParaSepEscape   = []byte(`\u2029`)
)

// hashCanonicalJSONString writes the encoding/json-compatible representation
// of an already validated, unescaped UTF-8 JSON string directly to the digest.
// Only the five characters encoding/json escapes without an input backslash
// need replacement; ordinary UTF-8 runs are hashed as borrowed slices. The
// caller has already established the string contains no backslash, so the
// quote/control escape cases cannot occur here.
func hashCanonicalJSONString(dst hash.Hash, value []byte) {
	_, _ = dst.Write(canonicalJSONStringQuote[:])
	start := 0
	for offset := 0; offset < len(value); {
		var escaped []byte
		width := 1
		switch value[offset] {
		case '<':
			escaped = canonicalLessEscape
		case '>':
			escaped = canonicalGreaterEscape
		case '&':
			escaped = canonicalAmpersandEscape
		case 0xe2:
			if offset+2 < len(value) && value[offset+1] == 0x80 {
				switch value[offset+2] {
				case 0xa8:
					escaped, width = canonicalLineSepEscape, 3
				case 0xa9:
					escaped, width = canonicalParaSepEscape, 3
				}
			}
		}
		if escaped == nil {
			offset++
			continue
		}
		if start < offset {
			_, _ = dst.Write(value[start:offset])
		}
		_, _ = dst.Write(escaped)
		offset += width
		start = offset
	}
	if start < len(value) {
		_, _ = dst.Write(value[start:])
	}
	_, _ = dst.Write(canonicalJSONStringQuote[:])
}

type scanner struct {
	reader     *io.SectionReader
	size       int64
	buffer     []byte
	base       int64
	pos        int
	n          int
	err        error
	bodyDigest hash.Hash
	bodyRead   int64

	active           bool
	hashStart        int
	digest           hash.Hash
	canonical        []byte
	canonicalReader  bytes.Reader
	canonicalDecoder *json.Decoder
	tooLarge         bool
}

func (p *scanner) offset() int64 { return p.base + int64(p.pos) }

// flushMessage batches hashing and bounded canonical capture at input-window
// boundaries, rather than invoking a hasher for every parsed byte.
func (p *scanner) flushMessage() {
	if !p.active {
		return
	}
	part := p.buffer[p.hashStart:p.pos]
	_, _ = p.digest.Write(part)
	if !p.tooLarge {
		if len(part) > MaxCanonicalBytes-len(p.canonical) {
			p.tooLarge = true
			p.canonical = p.canonical[:0]
		} else {
			p.canonical = append(p.canonical, part...)
		}
	}
	p.hashStart = p.pos
}

func (p *scanner) peek() byte {
	if p.pos < p.n {
		return p.buffer[p.pos]
	}
	if p.offset() >= p.size || p.err != nil {
		return 0
	}
	p.flushMessage()
	p.base += int64(p.pos)
	p.pos, p.n, p.hashStart = 0, 0, 0
	want := min(int64(len(p.buffer)), p.size-p.base)
	n, err := io.ReadFull(p.reader, p.buffer[:int(want)])
	p.n = n
	_, _ = p.bodyDigest.Write(p.buffer[:n])
	p.bodyRead += int64(n)
	if err != nil {
		p.err = err
	}
	if n == 0 {
		return 0
	}
	return p.buffer[0]
}

func (p *scanner) take(want byte) error {
	if p.peek() != want {
		return p.syntaxError()
	}
	p.pos++
	return nil
}

func (p *scanner) syntaxError() error {
	if p.err != nil {
		return p.err
	}
	return errors.New("invalid request JSON")
}

func (p *scanner) space() error {
	for {
		switch p.peek() {
		case ' ', '\t', '\r', '\n':
			p.pos++
		default:
			return p.err
		}
	}
}

func (p *scanner) value(depth int, role *messageRole) error {
	if depth > 10000 {
		return errors.New("JSON nesting exceeds limit")
	}
	switch p.peek() {
	case '{':
		return p.object(depth, role, nil)
	case '[':
		return p.array(depth, nil)
	case '"':
		_, err := p.stringValue(0)
		return err
	case 't':
		return p.literal("true")
	case 'f':
		return p.literal("false")
	case 'n':
		return p.literal("null")
	default:
		return p.number()
	}
}

func (p *scanner) literal(value string) error {
	for i := range len(value) {
		if err := p.take(value[i]); err != nil {
			return err
		}
	}
	return nil
}

func (p *scanner) number() error {
	if p.peek() == '-' {
		p.pos++
	}
	first := p.peek()
	if first == '0' {
		p.pos++
	} else if first >= '1' && first <= '9' {
		for p.peek() >= '0' && p.peek() <= '9' {
			p.pos++
		}
	} else {
		return p.syntaxError()
	}
	if p.peek() == '.' {
		p.pos++
		if p.peek() < '0' || p.peek() > '9' {
			return p.syntaxError()
		}
		for p.peek() >= '0' && p.peek() <= '9' {
			p.pos++
		}
	}
	if p.peek() == 'e' || p.peek() == 'E' {
		p.pos++
		if p.peek() == '+' || p.peek() == '-' {
			p.pos++
		}
		if p.peek() < '0' || p.peek() > '9' {
			return p.syntaxError()
		}
		for p.peek() >= '0' && p.peek() <= '9' {
			p.pos++
		}
	}
	return p.err
}

// stringValue validates a string in-place. Only keys and message roles request
// a bounded decoded prefix; all message text is skipped without allocation.
func (p *scanner) stringValue(limit int) (string, error) {
	if err := p.take('"'); err != nil {
		return "", err
	}
	var raw []byte
	if limit > 0 {
		raw = make([]byte, 1, limit*6+32)
		raw[0] = '"'
	}
	truncated := false
	for {
		ch := p.peek()
		if ch < 0x20 {
			return "", p.syntaxError()
		}
		if ch == '"' {
			p.pos++
			break
		}
		if ch == '\\' {
			p.pos++
			escaped := p.peek()
			p.pos++
			var sequence [6]byte
			sequence[0], sequence[1] = '\\', escaped
			length := 2
			switch escaped {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			case 'u':
				for i := 2; i < 6; i++ {
					digit := p.peek()
					if !(digit >= '0' && digit <= '9' || digit >= 'a' && digit <= 'f' || digit >= 'A' && digit <= 'F') {
						return "", p.syntaxError()
					}
					sequence[i] = digit
					p.pos++
				}
				length = 6
			default:
				return "", p.syntaxError()
			}
			if limit > 0 && !truncated {
				if len(raw)+length <= limit*6+16 {
					raw = append(raw, sequence[:length]...)
				} else {
					truncated = true
				}
			}
			continue
		}
		start := p.pos
		for p.pos < p.n {
			ch = p.buffer[p.pos]
			if ch == '"' || ch == '\\' || ch < 0x20 {
				break
			}
			p.pos++
		}
		if limit > 0 && !truncated {
			part := p.buffer[start:p.pos]
			keep := min(len(part), limit*6+16-len(raw))
			raw = append(raw, part[:keep]...)
			truncated = keep < len(part)
		}
	}
	if limit == 0 {
		return "", nil
	}
	raw = append(raw, '"')
	var decoded string
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return "", err
	}
	if len(decoded) <= limit {
		return decoded, nil
	}
	end := limit
	for end > 0 && !utf8.RuneStart(decoded[end]) {
		end--
	}
	return decoded[:end], nil
}

type messageRole struct {
	role, kind         string
	roleString, isType bool
	canonicalObject    bool
	canonicalFields    uint8
	roleSpan           [2]int
	contentSpan        [2]int
}

func (p *scanner) object(depth int, role *messageRole, candidates *[4]Scan) error {
	if err := p.take('{'); err != nil {
		return err
	}
	if err := p.space(); err != nil {
		return err
	}
	if p.peek() == '}' {
		p.pos++
		return nil
	}
	for {
		keyLimit := 0
		if role != nil || candidates != nil {
			keyLimit = 40
		}
		keyStart := p.offset()
		key, err := p.stringValue(keyLimit)
		if err != nil {
			return err
		}
		literalKey := p.offset()-keyStart == int64(len(key)+2)
		if err := p.space(); err != nil {
			return err
		}
		if err := p.take(':'); err != nil {
			return err
		}
		if err := p.space(); err != nil {
			return err
		}
		var field uint8
		if role != nil {
			switch key {
			case "role":
				field = 1
			case "content":
				field = 2
			}
			// Only two unique literal keys with string values can use the
			// typed codec. Everything else keeps exact map/UseNumber semantics.
			if field == 0 || role.canonicalFields&field != 0 || !literalKey || p.peek() != '"' {
				role.canonicalObject = false
			}
			role.canonicalFields |= field
		}
		valueStart := int(p.offset())
		index := -1
		if candidates != nil {
			switch key {
			case "messages":
				index = 0
			case "input":
				index = 1
			case "contents":
				index = 2
			case "prompt":
				index = 3
			}
		}
		switch {
		case index >= 0:
			candidate, err := p.container(key, depth+1)
			if err != nil {
				return err
			}
			candidates[index] = candidate
		case role != nil && (key == "role" || key == "type"):
			isString := p.peek() == '"'
			var value string
			if isString {
				value, err = p.stringValue(32)
			} else {
				err = p.value(depth+1, nil)
			}
			if err != nil {
				return err
			}
			if key == "role" {
				role.role, role.roleString = value, isString
			} else {
				role.kind, role.isType = value, isString
			}
		default:
			if err := p.value(depth+1, nil); err != nil {
				return err
			}
		}
		if role != nil && role.canonicalObject {
			// Keep offsets, not views of the input window, which can be
			// overwritten before a long string or this object finishes.
			span := [2]int{valueStart + 1, int(p.offset()) - 1}
			if field == 1 {
				role.roleSpan = span
			} else {
				role.contentSpan = span
			}
		}
		if err := p.space(); err != nil {
			return err
		}
		if p.peek() == '}' {
			p.pos++
			return nil
		}
		if err := p.take(','); err != nil {
			return err
		}
		if err := p.space(); err != nil {
			return err
		}
	}
}

func (p *scanner) array(depth int, segments *[]Segment) error {
	if err := p.take('['); err != nil {
		return err
	}
	if err := p.space(); err != nil {
		return err
	}
	if p.peek() == ']' {
		p.pos++
		return nil
	}
	for {
		if segments != nil {
			segment, err := p.message(depth+1, len(*segments))
			if err != nil {
				return err
			}
			*segments = append(*segments, segment)
		} else if err := p.value(depth+1, nil); err != nil {
			return err
		}
		if err := p.space(); err != nil {
			return err
		}
		if p.peek() == ']' {
			p.pos++
			return nil
		}
		if err := p.take(','); err != nil {
			return err
		}
		if err := p.space(); err != nil {
			return err
		}
	}
}

func (p *scanner) container(name string, depth int) (Scan, error) {
	result := Scan{Container: name, Start: int(p.offset())}
	switch p.peek() {
	case '[':
		result.ContainerKind = ContainerArray
		if err := p.array(depth, &result.Segments); err != nil {
			return Scan{}, err
		}
	case '"':
		result.ContainerKind = ContainerString
		segment, err := p.message(depth, 0)
		if err != nil {
			return Scan{}, err
		}
		result.Segments = []Segment{segment}
	default:
		return Scan{}, p.value(depth, nil)
	}
	result.End = int(p.offset())
	return result, nil
}

func (p *scanner) message(depth, index int) (Segment, error) {
	segment := Segment{Index: index, Start: int(p.offset())}
	kind := p.peek()
	p.active, p.hashStart = true, p.pos
	p.tooLarge = kind != '{' && kind != '['
	if p.digest == nil {
		p.digest = sha256.New()
	} else {
		p.digest.Reset()
	}
	p.canonical = p.canonical[:0]
	role := messageRole{canonicalObject: kind == '{'}
	if err := p.value(depth, &role); err != nil {
		return Segment{}, err
	}
	p.flushMessage()
	p.active = false
	segment.End = int(p.offset())
	p.digest.Sum(segment.RawSHA256[:0])
	segment.CanonSHA256 = segment.RawSHA256
	if role.roleString {
		segment.Role = role.role
	} else if role.isType {
		segment.Role = role.kind
	}
	if !p.tooLarge && (kind == '{' || kind == '[') {
		if role.canonicalObject && role.canonicalFields == 3 {
			content := p.canonical[role.contentSpan[0]-segment.Start : role.contentSpan[1]-segment.Start]
			fullRole := p.canonical[role.roleSpan[0]-segment.Start : role.roleSpan[1]-segment.Start]
			// The parser has already validated and retained both complete string
			// spans. With no backslashes, valid UTF-8, and exactly role/content
			// fields, the direct form is byte-for-byte the standard JSON Marshal
			// form: map keys sort as content then role, and Marshal escapes only
			// <, >, &, U+2028 and U+2029 in these strings.
			if bytes.IndexByte(content, '\\') < 0 && bytes.IndexByte(fullRole, '\\') < 0 && utf8.Valid(content) && utf8.Valid(fullRole) {
				p.digest.Reset()
				_, _ = p.digest.Write(canonicalMessagePrefix)
				hashCanonicalJSONString(p.digest, content)
				_, _ = p.digest.Write(canonicalRoleSeparator)
				hashCanonicalJSONString(p.digest, fullRole)
				_, _ = p.digest.Write(canonicalMessageSuffix)
				p.digest.Sum(segment.CanonSHA256[:0])
				segment.Canonical = true
				return segment, nil
			}
		}
		var value any
		// Reuse the decoder's bounded input buffer within this scan. Each
		// parser-proven object/array span is exactly one JSON value: no suffix
		// can be buffered across the reader reset. Do not Decode again to test
		// EOF, because that would leave the decoder with a sticky EOF error.
		p.canonicalReader.Reset(p.canonical)
		if p.canonicalDecoder == nil {
			p.canonicalDecoder = json.NewDecoder(&p.canonicalReader)
			p.canonicalDecoder.UseNumber()
		}
		if err := p.canonicalDecoder.Decode(&value); err != nil {
			return Segment{}, err
		}
		var suffix [1]byte
		if n, err := p.canonicalDecoder.Buffered().Read(suffix[:]); n != 0 || err != io.EOF || p.canonicalReader.Len() != 0 {
			return Segment{}, errors.New("canonical message contains trailing bytes")
		}
		// Keep the existing codec and Number lexemes. Only the decoder's input
		// allocation is reused, never decoded values or canonical hashes.
		canonical, err := json.Marshal(value)
		if err != nil {
			return Segment{}, err
		}
		segment.CanonSHA256 = sha256.Sum256(canonical)
		segment.Canonical = true
	}
	return segment, nil
}
