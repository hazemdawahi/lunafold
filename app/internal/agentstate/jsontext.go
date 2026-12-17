package agentstate

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Token-level JSON rewriting (state.md §15.3): strings (keys included) are decoded, transformed and,
// only when the result differs, re-encoded the way JSON.stringify does; every other byte is copied.

type strSpan struct {
	start, end int // including the quotes
	escaped    bool
}

// scanJSON validates that data is exactly one JSON value (surrounding whitespace allowed) and
// returns the spans of its string tokens. It is iterative, so nesting depth is unbounded.
func scanJSON(data []byte) ([]strSpan, bool) {
	const (
		stValue = iota
		stKey
		stAfter
	)
	var spans []strSpan
	var stack []byte
	pos, state := 0, stValue
	ws := func() {
		for pos < len(data) {
			switch data[pos] {
			case ' ', '\t', '\n', '\r':
				pos++
			default:
				return
			}
		}
	}
	for {
		ws()
		switch state {
		case stValue:
			if pos >= len(data) {
				return nil, false
			}
			switch c := data[pos]; {
			case c == '{':
				pos++
				ws()
				if pos < len(data) && data[pos] == '}' {
					pos++
					state = stAfter
					continue
				}
				stack = append(stack, '{')
				state = stKey
			case c == '[':
				pos++
				ws()
				if pos < len(data) && data[pos] == ']' {
					pos++
					state = stAfter
					continue
				}
				stack = append(stack, '[')
			case c == '"':
				sp, ok := scanString(data, pos)
				if !ok {
					return nil, false
				}
				spans = append(spans, sp)
				pos = sp.end
				state = stAfter
			case c == '-' || c >= '0' && c <= '9':
				end, ok := scanNumber(data, pos)
				if !ok {
					return nil, false
				}
				pos = end
				state = stAfter
			default:
				matched := false
				for _, lit := range []string{"true", "false", "null"} {
					if strings.HasPrefix(string(data[pos:min(len(data), pos+5)]), lit) {
						pos += len(lit)
						matched = true
						break
					}
				}
				if !matched {
					return nil, false
				}
				state = stAfter
			}
		case stKey:
			if pos >= len(data) || data[pos] != '"' {
				return nil, false
			}
			sp, ok := scanString(data, pos)
			if !ok {
				return nil, false
			}
			spans = append(spans, sp)
			pos = sp.end
			ws()
			if pos >= len(data) || data[pos] != ':' {
				return nil, false
			}
			pos++
			state = stValue
		case stAfter:
			if len(stack) == 0 {
				return spans, pos == len(data)
			}
			if pos >= len(data) {
				return nil, false
			}
			top := stack[len(stack)-1]
			switch c := data[pos]; {
			case c == ',':
				pos++
				if top == '{' {
					state = stKey
				} else {
					state = stValue
				}
			case top == '{' && c == '}', top == '[' && c == ']':
				pos++
				stack = stack[:len(stack)-1]
			default:
				return nil, false
			}
		}
	}
}

func scanString(data []byte, pos int) (strSpan, bool) {
	sp := strSpan{start: pos}
	i := pos + 1
	for i < len(data) {
		c := data[i]
		switch {
		case c == '"':
			sp.end = i + 1
			return sp, true
		case c == '\\':
			sp.escaped = true
			if i+1 >= len(data) {
				return sp, false
			}
			switch data[i+1] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				i += 2
			case 'u':
				if i+6 > len(data) {
					return sp, false
				}
				for _, h := range data[i+2 : i+6] {
					if hexVal(h) < 0 {
						return sp, false
					}
				}
				i += 6
			default:
				return sp, false
			}
		case c < 0x20:
			return sp, false
		default:
			i++
		}
	}
	return sp, false
}

func scanNumber(data []byte, pos int) (int, bool) {
	i := pos
	if data[i] == '-' {
		i++
	}
	digits := func() int {
		n := 0
		for i < len(data) && data[i] >= '0' && data[i] <= '9' {
			i++
			n++
		}
		return n
	}
	switch {
	case i < len(data) && data[i] == '0':
		i++
	case digits() == 0:
		return 0, false
	}
	if i < len(data) && data[i] == '.' {
		i++
		if digits() == 0 {
			return 0, false
		}
	}
	if i < len(data) && (data[i] == 'e' || data[i] == 'E') {
		i++
		if i < len(data) && (data[i] == '+' || data[i] == '-') {
			i++
		}
		if digits() == 0 {
			return 0, false
		}
	}
	return i, true
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// decodeJSONString decodes a string token (quotes included). Lone surrogates are kept as their
// 3-byte WTF-8 form so re-encoding restores them.
func decodeJSONString(tok []byte, escaped bool) string {
	body := tok[1 : len(tok)-1]
	if !escaped {
		return string(body)
	}
	out := make([]byte, 0, len(body))
	for i := 0; i < len(body); {
		c := body[i]
		if c != '\\' {
			out = append(out, c)
			i++
			continue
		}
		switch e := body[i+1]; e {
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'u':
			u := hex4(body[i+2:])
			i += 6
			if utf16.IsSurrogate(rune(u)) && u < 0xDC00 && i+6 <= len(body) && body[i] == '\\' && body[i+1] == 'u' {
				if lo := hex4(body[i+2:]); lo >= 0xDC00 && lo <= 0xDFFF {
					out = utf8.AppendRune(out, utf16.DecodeRune(rune(u), rune(lo)))
					i += 6
					continue
				}
			}
			out = appendWTF8(out, u)
			continue
		default: // '"', '\\', '/'
			out = append(out, e)
		}
		i += 2
	}
	return string(out)
}

func hex4(b []byte) uint16 {
	return uint16(hexVal(b[0])<<12 | hexVal(b[1])<<8 | hexVal(b[2])<<4 | hexVal(b[3]))
}

func appendWTF8(out []byte, u uint16) []byte {
	if u >= 0xD800 && u <= 0xDFFF {
		return append(out, byte(0xE0|u>>12), byte(0x80|(u>>6)&0x3F), byte(0x80|u&0x3F))
	}
	return utf8.AppendRune(out, rune(u))
}

const lowerHex = "0123456789abcdef"

// encodeJSONString is the JS-compatible encoder of state.md §15.3 step 4.
func encodeJSONString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			dst = append(dst, '\\', '"')
		case c == '\\':
			dst = append(dst, '\\', '\\')
		case c == '\b':
			dst = append(dst, '\\', 'b')
		case c == '\t':
			dst = append(dst, '\\', 't')
		case c == '\n':
			dst = append(dst, '\\', 'n')
		case c == '\f':
			dst = append(dst, '\\', 'f')
		case c == '\r':
			dst = append(dst, '\\', 'r')
		case c < 0x20:
			dst = append(dst, '\\', 'u', '0', '0', lowerHex[c>>4], lowerHex[c&0xF])
		case c == 0xED && i+2 < len(s) && s[i+1] >= 0xA0 && s[i+1] <= 0xBF:
			u := uint16(c&0x0F)<<12 | uint16(s[i+1]&0x3F)<<6 | uint16(s[i+2]&0x3F)
			dst = append(dst, '\\', 'u', lowerHex[u>>12], lowerHex[u>>8&0xF], lowerHex[u>>4&0xF], lowerHex[u&0xF])
			i += 2
		default:
			dst = append(dst, c)
		}
	}
	return append(dst, '"')
}

// transformJSON rewrites every string of one JSON value with fn. ok is false when data is not valid
// UTF-8 or not exactly one JSON value; data is then returned unchanged. When no string changes, the
// result is data itself.
func transformJSON(data []byte, fn func(string) string) ([]byte, bool) {
	if !utf8.Valid(data) {
		return data, false
	}
	spans, ok := scanJSON(data)
	if !ok {
		return data, false
	}
	var out []byte
	last := 0
	for _, sp := range spans {
		tok := data[sp.start:sp.end]
		val := decodeJSONString(tok, sp.escaped)
		nv := fn(val)
		if nv == val {
			continue
		}
		if out == nil {
			out = make([]byte, 0, len(data)+64)
		}
		out = append(out, data[last:sp.start]...)
		out = encodeJSONString(out, nv)
		last = sp.end
	}
	if out == nil {
		return data, true
	}
	return append(out, data[last:]...), true
}

// transformJSONL applies transformJSON to every line (split on "\n"; the newlines are kept). Lines
// that do not parse pass through byte for byte.
func transformJSONL(data []byte, fn func(string) string) []byte {
	var out []byte
	changed := false
	for pos := 0; pos < len(data); {
		end := pos
		for end < len(data) && data[end] != '\n' {
			end++
		}
		line := data[pos:end]
		nl, _ := transformJSON(line, fn)
		if !changed && len(nl) == len(line) && (len(line) == 0 || &nl[0] == &line[0]) {
			// unchanged so far: keep sharing data
		} else {
			if !changed {
				out = append(make([]byte, 0, len(data)+64), data[:pos]...)
				changed = true
			}
		}
		if changed {
			out = append(out, nl...)
			if end < len(data) {
				out = append(out, '\n')
			}
		}
		pos = end + 1
	}
	if !changed {
		return data
	}
	return out
}
