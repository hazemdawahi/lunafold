package sync

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What git tracks and which files are in Git LFS, read from git's own files without running git (data.md §2.1).

// gitIndex is what an index tracks, by names relative to its repository under the key of the disk (dataWalk.key).
type gitIndex struct {
	files map[string]struct{}
	// sparse are folders of a sparse index, each with its "/": git tracks everything below them.
	sparse []string
	// submodules are repositories of their own.
	submodules []string
	// skipped are the .gitignore files that git reads from the index when the disk has none, as they are spelled.
	skipped []string
	// items are its files, for listGitIndex alone.
	items []gitItem
	// whole: it has the id of the whole tree. A commit, a checkout and a reset write that, and each change of what is staged takes it out.
	whole bool
}

// gitItem is a file of an index: its name in the repository as it is spelled, its object in raw bytes, its mode and the stage of a merge
// that is open. aside: git does not look at the file on the disk, or has no text of it yet (skip-worktree, assume-unchanged, intent-to-add).
// mtimeMs is the file's own time where somebody gave it to git, 0 when git did not note it.
type gitItem struct {
	name, id string
	mode     uint32
	stage    uint16
	aside    bool
	mtimeMs  int64
}

// listGitIndex is parseGitIndex with items.
func listGitIndex(b []byte) *gitIndex {
	return readGitIndex(b, func(name string) string { return name }, true)
}

func (x *gitIndex) tracks(rel string) bool {
	if _, ok := x.files[rel]; ok {
		return true
	}
	for _, dir := range x.sparse {
		if strings.HasPrefix(rel, dir) {
			return true
		}
	}
	return false
}

// GitTracksIn reads the index, file, of the repository in root for a trust list: whether git tracks something in a folder of
// that name, and the folders, in small letters and with a "/", where the files on the disk do not tell what git ignores:
// submodules, those that a sparse index keeps whole, and those whose .gitignore only the index has. An index that cannot be
// read for certain counts as one that does. One that is not there tracks nothing yet.
func GitTracksIn(file, root, folder string) (tracks bool, unclear []string) {
	st, err := os.Stat(file)
	if file != "" && errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxIndexBytes {
		return true, nil
	}
	b, err := os.ReadFile(file)
	x := parseGitIndex(b, strings.ToLower) // a disk may not tell case apart
	if err != nil || x == nil {
		return true, nil
	}
	for name := range x.files {
		tracks = tracks || strings.Contains(name, folder+"/")
	}
	for _, name := range x.skipped {
		if st, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name))); err != nil || !st.Mode().IsRegular() {
			unclear = append(unclear, strings.ToLower(strings.TrimSuffix(name, ".gitignore")))
		}
	}
	for _, dir := range slices.Concat(x.submodules, x.sparse) {
		dir = strings.TrimSuffix(dir, "/") + "/"
		tracks, unclear = tracks || strings.Contains(dir, folder+"/"), append(unclear, dir)
	}
	return tracks, unclear
}

// parseGitIndex reads an index of version 2 to 4 with SHA-1 or SHA-256 ids (https://git-scm.com/docs/index-format). It
// returns nil when the file does not add up to the byte or keeps entries elsewhere: nobody knows then what git tracks.
func parseGitIndex(b []byte, key func(string) string) *gitIndex { return readGitIndex(b, key, false) }

func readGitIndex(b []byte, key func(string) string, list bool) *gitIndex {
	sum1 := func(b []byte) []byte { s := sha1.Sum(b); return s[:] }
	sum256 := func(b []byte) []byte { s := sha256.Sum256(b); return s[:] }
	for _, h := range []struct {
		size int
		sum  func([]byte) []byte
	}{{sha1.Size, sum1}, {sha256.Size, sum256}} {
		n := len(b) - h.size
		if n < 12 || string(b[:4]) != "DIRC" {
			return nil
		}
		// With index.skipHash git writes zeros: the entries alone have to add up then, as they do below.
		if bytes.Equal(b[n:], make([]byte, h.size)) || bytes.Equal(b[n:], h.sum(b[:n])) {
			if x := indexEntries(b[:n], h.size, key, list); x != nil {
				return x
			}
		}
	}
	return nil
}

// indexEntries reads what is before the checksum of an index whose ids have idSize bytes.
func indexEntries(b []byte, idSize int, key func(string) string, list bool) *gitIndex {
	version, count := binary.BigEndian.Uint32(b[4:]), binary.BigEndian.Uint32(b[8:])
	fixed := 40 + idSize + 2 // times, device, inode, mode, ids and size; the object; the flags
	if version < 2 || version > 4 || int64(count) > int64(len(b)/fixed) {
		return nil
	}
	x := &gitIndex{files: make(map[string]struct{}, count)}
	off, name, held := 12, "", 0
	for range count {
		start := off
		if off+fixed > len(b) {
			return nil
		}
		mode, flags := binary.BigEndian.Uint32(b[off+24:]), binary.BigEndian.Uint16(b[off+fixed-2:])
		off += fixed
		id, skipped, aside := b[start+40:start+40+idSize], false, flags&0x8000 != 0
		if flags&0x4000 != 0 {
			if off += 2; version < 3 || off > len(b) {
				return nil
			}
			skipped = b[off-2]&0x40 != 0
			aside = aside || b[off-2]&0x60 != 0
		}
		front := ""
		if version == 4 {
			strip, n := indexVarint(b[off:])
			if n == 0 || strip > len(name) {
				return nil
			}
			off, front = off+n, name[:len(name)-strip]
		}
		end := bytes.IndexByte(b[off:], 0)
		if end < 0 {
			return nil
		}
		name = front + string(b[off:off+end])
		off += end + 1
		if version < 4 {
			off = start + (off-start+7)/8*8
		}
		if off > len(b) || name == "" || int(flags&0xfff) != min(len(name), 0xfff) {
			return nil
		}
		// In version 4 a name can be the one before it and a letter more, so a small file can hold names without end.
		if held += len(name); len(name) > contract.PathMaxBytes || held > maxIndexBytes {
			return nil
		}
		switch mode & 0o170000 {
		case 0o100000, 0o120000:
			x.files[key(name)] = struct{}{}
			if list {
				x.items = append(x.items, gitItem{name, string(id), mode, flags >> 12 & 3, aside,
					int64(binary.BigEndian.Uint32(b[start+8:]))*1000 + int64(binary.BigEndian.Uint32(b[start+12:]))/1_000_000})
			}
			if skipped && path.Base(name) == ".gitignore" {
				x.skipped = append(x.skipped, name)
			}
		case 0o160000:
			x.submodules = append(x.submodules, key(name))
		case 0o040000:
			if !strings.HasSuffix(name, "/") {
				return nil
			}
			x.sparse = append(x.sparse, key(name))
		default:
			return nil
		}
	}
	for off < len(b) {
		// An extension whose name starts with a small letter changes what the entries mean: "sdir" is the sparse folders
		// above, "link" a split index, and another one is news to this reader.
		if off+8 > len(b) || string(b[off:off+4]) != "sdir" && (b[off] < 'A' || b[off] > 'Z') {
			return nil
		}
		x.whole = x.whole || string(b[off:off+4]) == "TREE" && off+10 <= len(b) && b[off+8] == 0 && b[off+9] != '-'
		off += 8 + int(binary.BigEndian.Uint32(b[off+4:]))
	}
	if off != len(b) {
		return nil
	}
	return x
}

// indexVarint reads the number before a name of version 4 (the encoding of OFS_DELTA offsets) and its length, 0 for none.
func indexVarint(b []byte) (v, n int) {
	for i, c := range b[:min(len(b), 5)] {
		if i > 0 {
			v++
		}
		v = v<<7 | int(c&0x7f)
		if c&0x80 == 0 {
			return v, i + 1
		}
	}
	return 0, 0
}

// lfsLine is a line of a .gitattributes that says something about the attribute filter.
type lfsLine struct {
	pattern
	lfs bool
}

// parseLFSLines reads the lines about filter in the .gitattributes of folder dir (a key). macros are what the [attr] lines of
// its repository say about filter; git takes such lines only from the top folder and from info/attributes, where top is set.
func parseLFSLines(data []byte, dir string, top bool, macros map[string]bool, key func(string) string) []lfsLine {
	return parseFilterLines(data, dir, top, macros, key, func(filter string) bool { return filter == "lfs" })
}

// parseFilterLines is parseLFSLines for the filters that is names.
func parseFilterLines(data []byte, dir string, top bool, macros map[string]bool, key func(string) string, is func(filter string) bool) []lfsLine {
	var out []lfsLine
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		glob, attrs := line, ""
		if q, err := strconv.QuotedPrefix(line); err == nil && line[0] == '"' {
			glob, _ = strconv.Unquote(q)
			attrs = line[len(q):]
		} else if i := strings.IndexAny(line, " \t"); i > 0 {
			glob, attrs = line[:i], line[i:]
		}
		lfs, says := false, false
		for _, a := range strings.Fields(attrs) {
			if v, ok := macros[a]; ok {
				lfs, says = v, true
			} else if name, value, _ := strings.Cut(strings.TrimLeft(a, "-!"), "="); name == "filter" {
				lfs, says = a[0] == 'f' && is(value), true
			}
		}
		if name, ok := strings.CutPrefix(glob, "[attr]"); ok {
			if says && top {
				macros[name] = lfs
			}
			continue
		}
		// git lfs track writes a space as [[:space:]]. A pattern with "!" means nothing to git here.
		glob = strings.ReplaceAll(glob, "[[:space:]]", "[ ]")
		if p, ok := compilePattern(key(glob), dir); ok && says && !p.negate {
			out = append(out, lfsLine{p, lfs})
		}
	}
	return out
}

// lfsSays is what the last line that fits a file says: lfs or not; ok is false when none fits.
func lfsSays(lines []lfsLine, path string) (lfs, ok bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i].match(path, false) {
			return lines[i].lfs, true
		}
	}
	return false, false
}
