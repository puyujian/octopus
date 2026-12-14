package op

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
	"unsafe"

	"github.com/bestruirui/octopus/internal/model"
)

const (
	// DefaultRelayLogMaxContentBytes caps each persisted RequestContent / ResponseContent
	// field to 128 KiB so oversized prompts or responses never bloat SQLite or SSE.
	DefaultRelayLogMaxContentBytes = 128 * 1024

	// minEmbeddedBinaryLength avoids false positives on short example strings while
	// stripping actual base64 media payloads.
	minEmbeddedBinaryLength = 128
)

var embeddedBinaryHints = [][]byte{
	[]byte("b64_json"),
	[]byte("inline_data"),
	[]byte("inlineData"),
	[]byte("base64"),
}

func equalFoldASCIIByte(a, lowerB byte) bool {
	if a >= 'A' && a <= 'Z' {
		a += 'a' - 'A'
	}
	return a == lowerB
}

// indexDataSchemeFoldASCII finds the first occurrence of "data:" (ASCII
// case-insensitive) in b without allocating, using SIMD bytes.IndexByte on ':'.
func indexDataSchemeFoldASCII(b []byte) int {
	for offset := 4; offset < len(b); {
		rel := bytes.IndexByte(b[offset:], ':')
		if rel < 0 {
			return -1
		}
		colon := offset + rel
		if equalFoldASCIIByte(b[colon-4], 'd') &&
			equalFoldASCIIByte(b[colon-3], 'a') &&
			equalFoldASCIIByte(b[colon-2], 't') &&
			equalFoldASCIIByte(b[colon-1], 'a') {
			return colon - 4
		}
		offset = colon + 1
	}
	return -1
}

// indexBase64MarkerFoldASCII finds the first occurrence of ";base64," (ASCII
// case-insensitive) in b without allocating, using SIMD bytes.IndexByte on ';'.
func indexBase64MarkerFoldASCII(b []byte) int {
	const markerLen = 8 // len(";base64,")
	for offset := 0; offset+markerLen <= len(b); {
		rel := bytes.IndexByte(b[offset:len(b)-markerLen+1], ';')
		if rel < 0 {
			return -1
		}
		semi := offset + rel
		if b[semi+7] == ',' &&
			equalFoldASCIIByte(b[semi+1], 'b') &&
			equalFoldASCIIByte(b[semi+2], 'a') &&
			equalFoldASCIIByte(b[semi+3], 's') &&
			equalFoldASCIIByte(b[semi+4], 'e') &&
			b[semi+5] == '6' &&
			b[semi+6] == '4' {
			return semi
		}
		offset = semi + 1
	}
	return -1
}

// stringBytesRO returns a read-only byte slice view over s without allocating.
// Callers must never mutate the returned slice.
func stringBytesRO(s string) []byte {
	if len(s) == 0 {
		return nil
	}
	return unsafe.Slice(unsafe.StringData(s), len(s))
}

// boundedBuf accumulates sanitized output up to a hard byte limit.
// When limit > 0 and incoming writes exceed limit, only the first limit bytes
// are kept and overflowed is latched so scanners can stop early without extra
// heap allocations.
type boundedBuf struct {
	buf        bytes.Buffer
	limit      int // <= 0 means unbounded
	overflowed bool
}

func newBoundedBuf(limit int, initialHint int) boundedBuf {
	var b boundedBuf
	b.limit = limit
	grow := initialHint
	if limit > 0 && grow > limit {
		grow = limit
	}
	if grow > DefaultRelayLogMaxContentBytes+4096 {
		grow = DefaultRelayLogMaxContentBytes + 4096
	}
	if grow > 0 {
		b.buf.Grow(grow)
	}
	return b
}

func (b *boundedBuf) Write(p []byte) {
	if len(p) == 0 || b.overflowed {
		return
	}
	if b.limit <= 0 {
		b.buf.Write(p)
		return
	}
	rem := b.limit - b.buf.Len()
	if len(p) <= rem {
		b.buf.Write(p)
		return
	}
	if rem > 0 {
		b.buf.Write(p[:rem])
	}
	b.overflowed = true
}

func (b *boundedBuf) WriteString(s string) {
	if len(s) == 0 || b.overflowed {
		return
	}
	if b.limit <= 0 {
		b.buf.WriteString(s)
		return
	}
	rem := b.limit - b.buf.Len()
	if len(s) <= rem {
		b.buf.WriteString(s)
		return
	}
	if rem > 0 {
		b.buf.WriteString(s[:rem])
	}
	b.overflowed = true
}

func (b *boundedBuf) appendByte(c byte) {
	if b.overflowed {
		return
	}
	if b.limit > 0 && b.buf.Len() >= b.limit {
		b.overflowed = true
		return
	}
	_ = b.buf.WriteByte(c)
}

// SanitizeRelayLogContent strips embedded base64 media payloads and enforces
// the per-field size cap on RequestContent and ResponseContent in place.
func SanitizeRelayLogContent(relayLog *model.RelayLog) {
	if relayLog == nil {
		return
	}
	if relayLog.RequestContent != "" {
		relayLog.RequestContent = SanitizeLogContent(relayLog.RequestContent, DefaultRelayLogMaxContentBytes)
	}
	if relayLog.ResponseContent != "" {
		relayLog.ResponseContent = SanitizeLogContent(relayLog.ResponseContent, DefaultRelayLogMaxContentBytes)
	}
}

// StripEmbeddedBinaryForTokenCount strips embedded base64 media payloads from a
// wire request payload before token estimation so base64 bytes do not inflate
// token counts or burn CPU inside BPE tokenization.
func StripEmbeddedBinaryForTokenCount(payload []byte) string {
	if len(payload) == 0 {
		return ""
	}
	if !hasEmbeddedBinaryHint(payload) {
		return string(payload)
	}
	cleaned, _, _ := stripEmbeddedBinaryBytesBounded(payload, 0)
	return string(cleaned)
}

// SanitizeLogContent strips embedded binary payloads and enforces maxBytes with
// bounded memory usage O(maxBytes). Valid JSON payloads remain valid JSON even
// when truncated (wrapped in a structured truncation object). Plain text is
// truncated on a UTF-8 rune boundary with an explicit marker.
func SanitizeLogContent(content string, maxBytes int) string {
	if content == "" {
		return ""
	}
	src := stringBytesRO(content)
	rawLen := len(content)

	if !hasEmbeddedBinaryHint(src) {
		if maxBytes <= 0 || rawLen <= maxBytes {
			return content
		}
		preview := content[:min(rawLen, maxBytes)]
		if isValidJSONBytes(src) {
			return wrapTruncatedJSON(preview, rawLen, maxBytes)
		}
		return truncatePlainTextUTF8(preview, rawLen, maxBytes)
	}

	limit := 0
	if maxBytes > 0 {
		// Allow maxBytes + 1 bytes so we know unambiguously whether sanitized output
		// exceeded maxBytes without buffering unbounded copies of oversized payloads.
		limit = maxBytes + 1
	}
	cleaned, overflowed, changed := stripEmbeddedBinaryBytesBounded(src, limit)
	if !overflowed && (maxBytes <= 0 || len(cleaned) <= maxBytes) {
		if !changed {
			return content
		}
		return string(cleaned)
	}

	preview := string(cleaned)
	if isValidJSONBytes(src) {
		return wrapTruncatedJSON(preview, rawLen, maxBytes)
	}
	return truncatePlainTextUTF8(preview, rawLen, maxBytes)
}

func isValidJSONBytes(src []byte) bool {
	trimmed := bytes.TrimSpace(src)
	return len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid(trimmed)
}

func hasEmbeddedBinaryHint(b []byte) bool {
	if indexDataSchemeFoldASCII(b) >= 0 || indexBase64MarkerFoldASCII(b) >= 0 {
		return true
	}
	for _, hint := range embeddedBinaryHints {
		if bytes.Contains(b, hint) {
			return true
		}
	}
	return false
}

type truncatedLogJSON struct {
	Truncated     bool   `json:"truncated"`
	OriginalBytes int    `json:"original_bytes"`
	Preview       string `json:"preview"`
}

func wrapTruncatedJSON(cleaned string, originalBytes int, maxBytes int) string {
	const hexDigits = "0123456789abcdef"
	prefix := fmt.Sprintf(`{"truncated":true,"original_bytes":%d,"preview":"`, originalBytes)
	const suffix = `"}`

	if len(prefix)+len(suffix) >= maxBytes {
		// Even the empty wrapper does not fit maxBytes; still return valid JSON.
		return prefix + suffix
	}

	budget := maxBytes - len(prefix) - len(suffix)
	var b bytes.Buffer
	grow := len(prefix) + len(suffix) + min(len(cleaned), budget)
	if grow > maxBytes {
		grow = maxBytes
	}
	b.Grow(grow)
	b.WriteString(prefix)

	written := 0
	for i := 0; i < len(cleaned); {
		c := cleaned[i]
		if c < utf8.RuneSelf {
			switch c {
			case '"', '\\', '\n', '\r', '\t', '\b', '\f':
				if written+2 > budget {
					goto done
				}
				b.WriteByte('\\')
				switch c {
				case '"':
					b.WriteByte('"')
				case '\\':
					b.WriteByte('\\')
				case '\n':
					b.WriteByte('n')
				case '\r':
					b.WriteByte('r')
				case '\t':
					b.WriteByte('t')
				case '\b':
					b.WriteByte('b')
				case '\f':
					b.WriteByte('f')
				}
				written += 2
			default:
				if c < 0x20 {
					if written+6 > budget {
						goto done
					}
					b.WriteString(`\u00`)
					b.WriteByte(hexDigits[c>>4])
					b.WriteByte(hexDigits[c&0x0f])
					written += 6
				} else {
					if written+1 > budget {
						goto done
					}
					b.WriteByte(c)
					written++
				}
			}
			i++
			continue
		}

		r, size := utf8.DecodeRuneInString(cleaned[i:])
		if r == utf8.RuneError && size == 1 {
			// Trailing incomplete multi-byte rune from bounded prefix cut: stop cleanly.
			if len(cleaned)-i < utf8.UTFMax {
				break
			}
			if written+6 > budget {
				break
			}
			b.WriteString(`\ufffd`)
			written += 6
			i++
			continue
		}
		if r == '\u2028' || r == '\u2029' {
			if written+6 > budget {
				break
			}
			if r == '\u2028' {
				b.WriteString(`\u2028`)
			} else {
				b.WriteString(`\u2029`)
			}
			written += 6
			i += size
			continue
		}
		if written+size > budget {
			break
		}
		b.WriteString(cleaned[i : i+size])
		written += size
		i += size
	}

done:
	b.WriteString(suffix)
	return b.String()
}

func truncatePlainTextUTF8(cleaned string, originalBytes int, maxBytes int) string {
	marker := fmt.Sprintf("\n...[truncated, original %d bytes]", originalBytes)
	if len(marker) >= maxBytes {
		return trimUTF8Prefix(cleaned, maxBytes)
	}
	prefix := trimUTF8Prefix(cleaned, maxBytes-len(marker))
	return prefix + marker
}

func trimUTF8Prefix(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	if len(s) <= maxLen {
		return s
	}
	// Walk backward at most 3 bytes to avoid splitting a multi-byte UTF-8 rune.
	cut := maxLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	for cut > 0 && !utf8.ValidString(s[:cut]) {
		cut--
	}
	return s[:cut]
}

type jsonScanFrame struct {
	isObject      bool
	parentKey     string
	lastKey       string
	expectValue   bool
	hasBase64Type bool
}

// stripEmbeddedBinaryBytesBounded performs a single-pass streaming scan over raw
// bytes without unmarshaling into generic Go maps, replacing embedded base64
// media strings while bounding buffer allocation to limit bytes when limit > 0.
func stripEmbeddedBinaryBytesBounded(src []byte, limit int) (cleaned []byte, overflowed bool, changed bool) {
	trimmed := bytes.TrimSpace(src)
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		if out, ovf, chg, ok := stripEmbeddedBinaryJSONBounded(src, limit); ok {
			return out, ovf, chg
		}
	}
	return stripDataURIsPlainBounded(src, limit)
}

func stripEmbeddedBinaryJSONBounded(src []byte, limit int) (cleaned []byte, overflowed bool, changed bool, ok bool) {
	out := newBoundedBuf(limit, len(src))
	stack := make([]jsonScanFrame, 0, 16)
	i := 0
	n := len(src)

	for i < n {
		if out.overflowed {
			return out.buf.Bytes(), true, changed, true
		}
		c := src[i]
		switch c {
		case '{':
			parentKey := ""
			if len(stack) > 0 {
				top := &stack[len(stack)-1]
				if top.isObject && top.expectValue {
					parentKey = top.lastKey
					top.expectValue = false
				}
			}
			stack = append(stack, jsonScanFrame{isObject: true, parentKey: parentKey})
			out.appendByte(c)
			i++

		case '[':
			parentKey := ""
			if len(stack) > 0 {
				top := &stack[len(stack)-1]
				if top.isObject && top.expectValue {
					parentKey = top.lastKey
					top.expectValue = false
				}
			}
			stack = append(stack, jsonScanFrame{isObject: false, parentKey: parentKey})
			out.appendByte(c)
			i++

		case '}', ']':
			if len(stack) == 0 {
				return nil, false, false, false
			}
			stack = stack[:len(stack)-1]
			out.appendByte(c)
			i++

		case ':':
			if len(stack) > 0 && stack[len(stack)-1].isObject {
				stack[len(stack)-1].expectValue = true
			}
			out.appendByte(c)
			i++

		case ',':
			if len(stack) > 0 && stack[len(stack)-1].isObject {
				stack[len(stack)-1].expectValue = false
				stack[len(stack)-1].lastKey = ""
			}
			out.appendByte(c)
			i++

		case '"':
			end := scanJSONStringEnd(src, i)
			if end < 0 {
				return nil, false, false, false
			}
			rawLiteral := src[i : end+1]
			inner := src[i+1 : end]

			isKey := false
			if len(stack) > 0 {
				top := &stack[len(stack)-1]
				if top.isObject && !top.expectValue {
					isKey = true
					// Only retain short key names relevant to media-field detection to avoid
					// allocating memory on pathologically large JSON keys.
					if len(inner) <= 32 {
						top.lastKey = string(inner)
					} else {
						top.lastKey = ""
					}
				}
			}

			if isKey {
				out.Write(rawLiteral)
				i = end + 1
				continue
			}

			var top *jsonScanFrame
			if len(stack) > 0 {
				top = &stack[len(stack)-1]
				if top.isObject && top.expectValue {
					if top.lastKey == "type" && bytes.Equal(inner, []byte("base64")) {
						top.hasBase64Type = true
					}
					top.expectValue = false
				}
			}

			if writeJSONValueSanitized(&out, src, end+1, top, rawLiteral, inner) {
				changed = true
			}
			i = end + 1

		default:
			if len(stack) > 0 && stack[len(stack)-1].isObject && stack[len(stack)-1].expectValue && !isJSONWhitespace(c) {
				// Non-string primitive value (number, bool, null)
				stack[len(stack)-1].expectValue = false
			}
			out.appendByte(c)
			i++
		}
	}

	if out.overflowed {
		return out.buf.Bytes(), true, changed, true
	}
	if len(stack) != 0 {
		return nil, false, false, false
	}
	return out.buf.Bytes(), false, changed, true
}

// writeJSONValueSanitized streams a single JSON string value into out, replacing
// known base64 media fields or inline data URIs without allocating full-size
// intermediate copies. Returns true if any binary payload was omitted.
func writeJSONValueSanitized(out *boundedBuf, src []byte, afterPos int, frame *jsonScanFrame, rawLiteral []byte, inner []byte) bool {
	if len(inner) >= minEmbeddedBinaryLength {
		if frame != nil && frame.isObject {
			switch frame.lastKey {
			case "b64_json":
				out.WriteString(`"[base64 b64_json omitted: `)
				out.WriteString(strconv.Itoa(len(inner)))
				out.WriteString(` bytes]"`)
				return true
			case "data":
				if frame.hasBase64Type ||
					frame.parentKey == "inline_data" ||
					frame.parentKey == "inlineData" ||
					(frame.parentKey == "source" && looksLikeBase64Payload(inner)) ||
					(looksLikeBase64Payload(inner) && objectHasBase64TypeAhead(src, afterPos)) {
					out.WriteString(`"[base64 data omitted: `)
					out.WriteString(strconv.Itoa(len(inner)))
					out.WriteString(` bytes]"`)
					return true
				}
			}
		}

		// Handle data:<type>/<subtype>;base64,<payload> (ASCII case-insensitive)
		// embedded anywhere inside a JSON string literal (exact data URI or
		// prefixed/suffixed text) via direct streaming over the JSON-escaped inner slice.
		if indexDataSchemeFoldASCII(inner) >= 0 && indexBase64MarkerFoldASCII(inner) >= 0 {
			return writeJSONStringSanitizingDataURIs(out, inner)
		}
	}

	out.Write(rawLiteral)
	return false
}

// writeJSONStringSanitizingDataURIs writes a JSON string literal (including surrounding
// quotes) into out while streaming out supported base64 data URIs in place without
// copying or unmarshaling the full string.
func writeJSONStringSanitizingDataURIs(out *boundedBuf, inner []byte) bool {
	const markerLen = 8 // len(";base64,")
	out.appendByte('"')
	if out.overflowed {
		return false
	}

	pos := 0
	n := len(inner)
	changed := false

	for pos < n {
		if out.overflowed {
			return changed
		}
		idx := indexDataSchemeFoldASCII(inner[pos:])
		if idx < 0 {
			out.Write(inner[pos:])
			break
		}
		start := pos + idx
		out.Write(inner[pos:start])
		if out.overflowed {
			return changed
		}

		headerLimit := min(n, start+128)
		b64Idx := indexBase64MarkerFoldASCII(inner[start:headerLimit])
		if b64Idx < 0 {
			out.Write(inner[start : start+5])
			pos = start + 5
			continue
		}

		mimePart := extractSafeMediaMime(inner[start+5 : start+b64Idx])
		if mimePart == "" {
			out.Write(inner[start : start+b64Idx+markerLen])
			pos = start + b64Idx + markerLen
			continue
		}

		payloadStart := start + b64Idx + markerLen
		payloadEnd := payloadStart
		for payloadEnd < n {
			c := inner[payloadEnd]
			if c == '\\' && payloadEnd+1 < n && inner[payloadEnd+1] == '/' {
				payloadEnd += 2
				continue
			}
			if isBase64Byte(c) {
				payloadEnd++
				continue
			}
			break
		}
		payloadLen := payloadEnd - payloadStart
		if payloadLen < minEmbeddedBinaryLength {
			out.Write(inner[start:payloadEnd])
			pos = payloadEnd
			continue
		}

		changed = true
		out.WriteString("[base64 ")
		out.WriteString(mimePart)
		out.WriteString(" omitted: ")
		out.WriteString(strconv.Itoa(payloadLen))
		out.WriteString(" bytes]")
		pos = payloadEnd
	}

	out.appendByte('"')
	return changed
}

// extractSafeMediaMime normalizes a short MIME slice (at most ~123 bytes),
// unescaping JSON `\/` slashes, stripping optional parameters (e.g. `;charset=...`),
// lowercasing, and verifying it is both a supported media type and safe to embed
// verbatim in JSON.
func extractSafeMediaMime(raw []byte) string {
	mimeStr := strings.ReplaceAll(string(raw), `\/`, `/`)
	if semi := strings.IndexByte(mimeStr, ';'); semi >= 0 {
		mimeStr = mimeStr[:semi]
	}
	mimeStr = strings.ToLower(strings.TrimSpace(mimeStr))
	if !isSupportedMediaMime(mimeStr) || !isSafeMimeToken(mimeStr) {
		return ""
	}
	return mimeStr
}

func isSafeMimeToken(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '/' || c == '.' || c == '+' || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

// objectHasBase64TypeAhead scans the remainder of the current JSON object (at
// nesting depth 0) for `"type": "base64"` so Anthropic source blocks with
// `"data"` listed before `"type"` are also stripped.
func objectHasBase64TypeAhead(src []byte, start int) bool {
	depth := 0
	i := start
	n := len(src)
	var lastKey []byte
	expectValue := false

	for i < n {
		c := src[i]
		switch c {
		case '{', '[':
			depth++
			i++
		case '}', ']':
			if depth == 0 {
				return false
			}
			depth--
			i++
		case ':':
			if depth == 0 {
				expectValue = true
			}
			i++
		case ',':
			if depth == 0 {
				expectValue = false
				lastKey = nil
			}
			i++
		case '"':
			end := scanJSONStringEnd(src, i)
			if end < 0 {
				return false
			}
			if depth == 0 {
				inner := src[i+1 : end]
				if !expectValue {
					lastKey = inner
				} else {
					if bytes.Equal(lastKey, []byte("type")) && bytes.Equal(inner, []byte("base64")) {
						return true
					}
					expectValue = false
				}
			}
			i = end + 1
		default:
			if depth == 0 && expectValue && !isJSONWhitespace(c) {
				expectValue = false
			}
			i++
		}
	}
	return false
}

func scanJSONStringEnd(src []byte, quoteStart int) int {
	n := len(src)
	for i := quoteStart + 1; i < n; i++ {
		if src[i] == '\\' {
			i++
			continue
		}
		if src[i] == '"' {
			return i
		}
	}
	return -1
}

func isJSONWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func looksLikeBase64Payload(b []byte) bool {
	if len(b) < minEmbeddedBinaryLength {
		return false
	}
	// Sample prefix and suffix to keep check O(1) on multi-MB payloads.
	checkSlice := func(s []byte) bool {
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c == '\\' && i+1 < len(s) && (s[i+1] == '/' || s[i+1] == 'n' || s[i+1] == 'r') {
				i++
				continue
			}
			if isBase64Byte(c) || c == '\r' || c == '\n' {
				continue
			}
			return false
		}
		return true
	}
	if len(b) <= 512 {
		return checkSlice(b)
	}
	return checkSlice(b[:256]) && checkSlice(b[len(b)-256:])
}

func isBase64Byte(c byte) bool {
	return (c >= 'A' && c <= 'Z') ||
		(c >= 'a' && c <= 'z') ||
		(c >= '0' && c <= '9') ||
		c == '+' || c == '/' || c == '=' || c == '-' || c == '_'
}

func isSupportedMediaMime(mime string) bool {
	lower := strings.ToLower(mime)
	return strings.HasPrefix(lower, "image/") ||
		strings.HasPrefix(lower, "audio/") ||
		strings.HasPrefix(lower, "video/") ||
		strings.HasPrefix(lower, "application/")
}

func stripDataURIsPlainBounded(src []byte, limit int) (cleaned []byte, overflowed bool, changed bool) {
	const markerLen = 8 // len(";base64,")
	if indexDataSchemeFoldASCII(src) < 0 || indexBase64MarkerFoldASCII(src) < 0 {
		if limit > 0 && len(src) > limit {
			return src[:limit], true, false
		}
		return src, false, false
	}
	out := newBoundedBuf(limit, len(src))
	i := 0
	n := len(src)

	for i < n {
		if out.overflowed {
			return out.buf.Bytes(), true, changed
		}
		idx := indexDataSchemeFoldASCII(src[i:])
		if idx < 0 {
			out.Write(src[i:])
			break
		}
		start := i + idx
		out.Write(src[i:start])
		if out.overflowed {
			return out.buf.Bytes(), true, changed
		}

		// Locate ";base64," (ASCII case-insensitive) within reasonable mime header distance (<= 128 bytes).
		headerLimit := min(n, start+128)
		b64Idx := indexBase64MarkerFoldASCII(src[start:headerLimit])
		if b64Idx < 0 {
			out.Write(src[start : start+5])
			i = start + 5
			continue
		}
		mimePart := extractSafeMediaMime(src[start+5 : start+b64Idx])
		if mimePart == "" {
			out.Write(src[start : start+b64Idx+markerLen])
			i = start + b64Idx + markerLen
			continue
		}

		payloadStart := start + b64Idx + markerLen
		payloadEnd := payloadStart
		for payloadEnd < n && isBase64Byte(src[payloadEnd]) {
			payloadEnd++
		}
		payloadLen := payloadEnd - payloadStart
		if payloadLen < minEmbeddedBinaryLength {
			out.Write(src[start:payloadEnd])
			i = payloadEnd
			continue
		}

		changed = true
		out.WriteString("[base64 ")
		out.WriteString(mimePart)
		out.WriteString(" omitted: ")
		out.WriteString(strconv.Itoa(payloadLen))
		out.WriteString(" bytes]")
		i = payloadEnd
	}

	if out.overflowed {
		return out.buf.Bytes(), true, changed
	}
	if !changed {
		return src, false, false
	}
	return out.buf.Bytes(), false, true
}
