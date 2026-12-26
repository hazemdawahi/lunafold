// Package agentstate syncs an agent's state namespace (agt_<kind>) by the class rules of state.md §13:
// path tokens (§15), the project-directory encoding (§16), sanitization detectors (§14.3),
// lease-fenced session uploads, conflict branches and materialization.
package agentstate

import (
	"crypto/sha256"
	"encoding/hex"
	"runtime"
	"strconv"
	"unicode/utf16"

	"golang.org/x/text/unicode/norm"
)

// Limits of state.md §16.
const (
	encMaxName          = 200
	encLinuxMaxLen      = 143
	encLinuxPrefixBytes = 126
)

// encName is step 1: every UTF-16 code unit outside [A-Za-z0-9] becomes "-".
func encName(units []uint16) []byte {
	out := make([]byte, len(units))
	for i, u := range units {
		switch {
		case u >= 'a' && u <= 'z', u >= 'A' && u <= 'Z', u >= '0' && u <= '9':
			out[i] = byte(u)
		default:
			out[i] = '-'
		}
	}
	return out
}

// Enc is the Claude project-directory name of input (state.md §16 steps 1–3). input must already be
// the path the agent process sees (see EncInput).
func Enc(input string) string {
	units := utf16.Encode([]rune(input))
	name := encName(units)
	if len(name) <= encMaxName {
		return string(name)
	}
	var h int32
	for _, u := range units {
		h = h*31 + int32(u)
	}
	abs := int64(h)
	if abs < 0 {
		abs = -abs
	}
	return string(name[:encMaxName]) + "-" + strconv.FormatInt(abs, 36)
}

// EncLinuxFallback is step 4: the 143-character name used on Linux when a 144-character name fails
// with ENAMETOOLONG. It returns Enc(input) when that is short enough already.
func EncLinuxFallback(input string) string {
	if out := Enc(input); len(out) <= encLinuxMaxLen {
		return out
	}
	sum := sha256.Sum256([]byte(input))
	return string(encName(utf16.Encode([]rune(input)))[:encLinuxPrefixBytes]) + "-" + hex.EncodeToString(sum[:])[:16]
}

// EncInput normalizes a realpath the way the agent sees it: NFC on macOS, the disk's own letters on Windows, unchanged
// elsewhere.
func EncInput(realPath string) string {
	switch runtime.GOOS {
	case "darwin":
		return norm.NFC.String(realPath)
	case "windows":
		return canonicalPath(realPath)
	}
	return realPath
}
