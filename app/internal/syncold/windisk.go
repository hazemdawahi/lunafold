package sync

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the disk of a Windows PC holds and cannot hold, as rules without a call on it (D-421 to
// D-425), so that every system runs their tests. The calls are in localfs_windows.go.

// File attributes and reparse tags, as Windows numbers them.
const (
	attrDirectory = 0x10
	attrReparse   = 0x400
	attrRecall    = 0x400000 // FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS

	tagSymlink = 0xA000000C
	tagDedup   = 0x80000013
	tagWOF     = 0x80000017 // compressed by `compact /exe`
	tagAFUnix  = 0x80000023
)

// windowsKind is the kind of an entry by what its handle says. A deduplicated or compressed file is a
// file; any other reparse point but a symlink stands for files elsewhere, and so does a file or folder
// that Windows fetches when it is read. The attribute RECALL_ON_OPEN is not asked for: only a folder's
// listing shows it, and from a handle the same bit means that the file has extended attributes
// (https://learn.microsoft.com/windows/win32/fileio/file-attribute-constants). Opening such an entry
// fetches no content, and then it shows RECALL_ON_DATA_ACCESS.
func windowsKind(attrs, tag uint32) fileKind {
	reparse := attrs&attrReparse != 0
	switch {
	case reparse && tag == tagSymlink:
		return kindSymlink
	case reparse && tag == tagAFUnix:
		return kindOther
	case reparse && tag != tagDedup && tag != tagWOF, attrs&attrRecall != 0:
		return kindReparse
	case attrs&attrDirectory != 0:
		return kindDir
	}
	return kindFile
}

// windowsName names the rule by which Windows cannot hold the path p, and the part of p up to the
// first segment that breaks it (D-423,
// https://learn.microsoft.com/windows/win32/fileio/naming-a-file); rule is "" when it can. A "\" in
// a name counts too: a call would take it for the end of a folder's name.
func windowsName(p string) (at, rule string) {
	end := 0
	for _, seg := range strings.Split(p, "/") {
		end += len(seg)
		switch {
		case strings.ContainsAny(seg, `<>:"|?*\`):
			rule = "windows_char"
		case strings.HasSuffix(seg, "."), strings.HasSuffix(seg, " "):
			rule = "windows_trailing"
		case deviceFile(seg):
			rule = "windows_reserved"
		}
		if rule != "" {
			return p[:end], rule
		}
		end++ // the "/"
	}
	return "", ""
}

// deviceFile reports whether Windows takes name for a device: CON, PRN, AUX, NUL, COM1 to COM9 and
// LPT1 to LPT9, also with a superscript digit, in any case and with any extension.
func deviceFile(name string) bool {
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	if slices.Contains([]string{"CON", "PRN", "AUX", "NUL"}, base) {
		return true
	}
	n, com := strings.CutPrefix(base, "COM")
	if !com {
		n, com = strings.CutPrefix(base, "LPT")
	}
	return com && utf8.RuneCountInString(n) == 1 && strings.Contains("123456789¹²³", n)
}

// shortName reports whether name looks like the 8.3 name Windows may keep beside a long one:
// "GIT~1" opens .git.
func shortName(name string) bool {
	base, ext, _ := strings.Cut(name, ".")
	stem := strings.TrimRight(base, "0123456789")
	return strings.HasSuffix(stem, "~") && stem != base && utf8.RuneCountInString(base) <= 8 && utf8.RuneCountInString(ext) <= 3
}

// standInTarget is the target that a small file holds in place of a symlink, as git writes it where
// it makes no links (core.symlinks): the bare target, with no line end (D-425).
func standInTarget(data []byte) (string, bool) {
	s := string(data)
	bad := func(r rune) bool { return r < 0x20 || r == 0x7f }
	return s, s != "" && len(s) <= contract.PathMaxBytes && utf8.ValidString(s) && !strings.ContainsFunc(s, bad)
}

// A symlink's reparse data (REPARSE_DATA_BUFFER) is the tag, the length of the rest, the byte
// offsets and lengths of the target and of the name to show in the text at its end, and the flags.
const (
	linkHead     = 8  // the tag and the length, which counts from here
	linkText     = 20 // the UTF-16 text
	linkRelative = 1  // SYMLINK_FLAG_RELATIVE
)

var errLinkData = errors.New("not a symlink's reparse data")

// linkTarget is the target in a symlink's reparse data, as the space keeps it: with "/". One that
// names a drive or a server is errLocalTarget.
func linkTarget(data []byte) (string, error) {
	le := binary.LittleEndian
	if len(data) < linkText || le.Uint32(data) != tagSymlink {
		return "", errLinkData
	}
	from := linkText + int(le.Uint16(data[8:]))
	to := from + int(le.Uint16(data[10:]))
	if to > len(data) {
		return "", errLinkData
	}
	text := make([]uint16, (to-from)/2)
	for i := range text {
		text[i] = le.Uint16(data[from+2*i:])
	}
	target := strings.ReplaceAll(string(utf16.Decode(text)), `\`, "/")
	if le.Uint32(data[16:])&linkRelative == 0 || localTarget(target) {
		return "", errLocalTarget
	}
	return target, nil
}

// linkData is the reparse data of a symlink to target. A target with a "\" in a name, or one that
// Windows would take for a drive or a server, is errLocalTarget.
func linkData(target string) ([]byte, error) {
	if target == "" || localTarget(target) || strings.Contains(target, `\`) {
		return nil, errLocalTarget
	}
	text := utf16.Encode([]rune(strings.ReplaceAll(target, "/", `\`)))
	le := binary.LittleEndian
	n := uint16(2 * len(text))
	b := le.AppendUint32(nil, tagSymlink)
	b = le.AppendUint16(b, linkText-linkHead+n)
	b = le.AppendUint16(b, 0) // reserved
	for range 2 {             // the target and the name to show are the same text
		b = le.AppendUint16(b, 0)
		b = le.AppendUint16(b, n)
	}
	b = le.AppendUint32(b, linkRelative)
	for _, u := range text {
		b = le.AppendUint16(b, u)
	}
	return b, nil
}

// fileID is a 128-bit file ID in 64 bits (D-431). NTFS uses the lower 64 only. On ReFS those
// alone are not unique, so both halves count.
func fileID(id [16]byte) uint64 {
	low, high := binary.LittleEndian.Uint64(id[:8]), binary.LittleEndian.Uint64(id[8:])
	if high == 0 {
		return low
	}
	sum := sha256.Sum256(id[:])
	return binary.LittleEndian.Uint64(sum[:8])
}

// localTarget reports whether a target written with "/" starts at a drive or a server on Windows.
func localTarget(target string) bool {
	return strings.HasPrefix(target, "//") || len(target) > 1 && target[1] == ':'
}
