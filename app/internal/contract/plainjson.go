package contract

import "bytes"

// PlainJSON is JSON without the comments and the trailing commas that the settings files of some agents may have.
func PlainJSON(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	var out []byte
	comma := -1 // where the last comma stands, while only space followed it
	for i := 0; i < len(data); i++ {
		switch c := data[i]; {
		case c == '"':
			end := i + 1
			for end < len(data) && data[end] != '"' {
				if data[end] == '\\' {
					end++
				}
				end++
			}
			end = min(end+1, len(data))
			out, comma = append(out, data[i:end]...), -1
			i = end - 1
		case bytes.HasPrefix(data[i:], []byte("//")):
			if n := bytes.IndexByte(data[i:], '\n'); n >= 0 {
				i += n - 1
			} else {
				i = len(data)
			}
		case bytes.HasPrefix(data[i:], []byte("/*")):
			if n := bytes.Index(data[i+2:], []byte("*/")); n >= 0 {
				i += n + 3
			} else {
				return data // not closed: no JSON
			}
		default:
			if (c == '}' || c == ']') && comma >= 0 {
				out[comma] = ' '
			}
			if c == ',' {
				comma = len(out)
			} else if !bytes.ContainsRune([]byte(" \t\r\n"), rune(c)) {
				comma = -1
			}
			out = append(out, c)
		}
	}
	return out
}
