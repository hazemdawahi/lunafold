package sync

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Apply phases of .git files (state.md §12.2): objects with everything else, then packed-refs and
// refs, then HEAD and the other top-level files, then the index.
const (
	applyMain = iota
	applyRefs
	applyTop
	applyIndex
	applyPhases
)

func gitApplyPhase(p string) int {
	switch gitUploadPhase(p) {
	case phaseRefs:
		return applyRefs
	case phaseGitTop:
		return applyTop
	case phaseIndex:
		return applyIndex
	}
	return applyMain
}

// indexLocked reports whether the .git directory g has an index.lock (a git command is running).
func (e *engine) indexLocked(g string) bool {
	st, err := e.lstatPath(joinPath(g, "index.lock"))
	return err == nil && st.Kind != kindNone
}

// noteGitWait remembers since when g's changes wait for index.lock and warns git_locked after
// gitLockMaxWaitMs.
func (e *engine) noteGitWait(g string) {
	since, ok := e.gitWait[g]
	if !ok {
		e.gitWait[g] = e.clock().Now()
		return
	}
	if e.clock().Now().Sub(since) >= contract.GitLockMaxWaitMs*time.Millisecond {
		e.warn(contract.WarnGitLocked, g, "git holds index.lock; .git changes wait", map[string]any{"path": g})
	}
}

func (e *engine) gitUnlocked(g string) {
	if _, ok := e.gitWait[g]; ok {
		delete(e.gitWait, g)
		e.clearWarn(contract.WarnGitLocked, g)
	}
}

// gitLoser has the stored version of a path inside .git take the place of this device's (state.md
// §12.3). The commit of a ref or a detached HEAD is kept on a ref of its own (keepOwn; again right
// before the replacement, since it may move once more until then: beforeGit), and so are the older
// entries of the stash. Any other file is put aside in .git/lunafold-conflicts/<UTC>/ (never synced),
// with an index also what git was in the middle of.
func (e *engine) gitLoser(ctx context.Context, c change) {
	_, inner, _ := gitDirOf(c.path)
	if c.op == contract.OpPut && c.kind == contract.EntryFile && inner != "packed-refs" {
		data, err := e.fs.readFile(c.name, 64<<20)
		switch {
		case err != nil:
		case strings.HasPrefix(inner, "refs/"), isHead(inner) && isObjectID(strings.TrimSpace(string(data))):
			err = e.keepOwn(c.path)
		default:
			_, err = e.fs.writeFile(e.localPath(e.aside(c.path)), false, 0, func(w ioWriter) error { _, err := w.Write(data); return err }, nil)
			if isIndex(inner) {
				_, more := e.endOperation(ctx, c, nil)
				err = errors.Join(err, more)
			} else if inner == stashLog {
				err = errors.Join(err, e.keepStashes(ctx, c.path, true))
			}
		}
		if err != nil {
			e.log.Warn("keeping a losing .git file", "path", c.path, "err", err)
		}
	}
	if r := e.recs[c.path]; r != nil {
		cp := *r
		cp.Local = localStat{}
		e.setRec(c.path, &cp)
	}
	e.refetch[c.path] = true
}

// parsePackedRefs maps ref names to object ids (peeled lines skipped).
func parsePackedRefs(data []byte) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == '#' || line[0] == '^' {
			continue
		}
		id, name, ok := strings.Cut(line, " ")
		if ok && isObjectID(id) {
			out[name] = id
		}
	}
	return out
}

func isObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// namedObjects returns the object ids a ref, packed-refs or index file names (state.md §12.2:
// receivers defer such a change until the objects exist locally).
func namedObjects(inner string, data []byte) []string {
	switch {
	case inner == "packed-refs":
		var ids []string
		for _, id := range parsePackedRefs(data) {
			ids = append(ids, id)
		}
		return ids
	case strings.HasPrefix(inner, "refs/"):
		id := strings.TrimSpace(string(data))
		if isObjectID(id) {
			return []string{id}
		}
	case inner == "index":
		return indexObjects(data)
	}
	return nil
}

// indexObjects lists the blob ids of a SHA-1 git index (versions 2–4), gitlinks left out.
func indexObjects(data []byte) []string {
	if len(data) < 12 || string(data[:4]) != "DIRC" {
		return nil
	}
	version := binary.BigEndian.Uint32(data[4:8])
	count := binary.BigEndian.Uint32(data[8:12])
	if version < 2 || version > 4 {
		return nil
	}
	const fixed = 62
	var ids []string
	off := 12
	for i := uint32(0); i < count; i++ {
		start := off
		if off+fixed > len(data) {
			return ids
		}
		mode := binary.BigEndian.Uint32(data[off+24 : off+28])
		id := hex.EncodeToString(data[off+40 : off+60])
		flags := binary.BigEndian.Uint16(data[off+60 : off+62])
		off += fixed
		if version >= 3 && flags&0x4000 != 0 {
			off += 2
		}
		if version == 4 {
			for off < len(data) && data[off]&0x80 != 0 {
				off++
			}
			off++
		}
		nul := bytes.IndexByte(data[min(off, len(data)):], 0)
		if nul < 0 {
			return ids
		}
		off += nul + 1
		if version < 4 {
			off = start + (off-start+7)/8*8
		}
		if mode&0o170000 != 0o160000 {
			ids = append(ids, id)
		}
	}
	return ids
}

// gitHasObjects reports whether every id exists in .git directory g, loose or in a pack index.
func (e *engine) gitHasObjects(g string, ids []string) bool {
	if len(ids) == 0 {
		return true
	}
	var missing []string
	for _, id := range ids {
		st, err := e.lstatPath(joinPath(g, "objects/"+id[:2]+"/"+id[2:]))
		if err != nil || st.Kind != kindFile {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return true
	}
	packs := e.packIndexes(g)
	for _, id := range missing {
		raw, err := hex.DecodeString(id)
		if err != nil {
			return false
		}
		found := false
		for _, idx := range packs {
			if packHas(idx, raw) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// pruned are the loose objects a scan misses although another device wrote them and no pack here has
// them, with the folders above them. git deleted them here because nothing here names them: the
// branch that does may still be on its way, since objects travel first (state.md §12.2). They are
// fetched again; deleted everywhere, they would leave that branch broken on every device.
func (e *engine) pruned(out *scanOut) map[string]bool {
	kept := map[string]bool{}
	if !e.s.id.known() {
		return kept // nothing is sent yet, and who this device is not known
	}
	packs := map[string][][]byte{}
	for p, r := range e.recs {
		if !r.observed() || out.items[p] != nil || r.Writer == e.deviceID() || !gitObject(p) || !out.covers(p) {
			continue
		}
		g, inner, _ := gitDirOf(p)
		id, err := hex.DecodeString(strings.ReplaceAll(strings.TrimPrefix(inner, "objects/"), "/", ""))
		if err != nil {
			continue // a pack
		}
		if _, ok := packs[g]; !ok {
			packs[g] = e.packIndexes(g)
		}
		if slices.ContainsFunc(packs[g], func(idx []byte) bool { return packHas(idx, id) }) {
			continue
		}
		if st, err := e.lstatPath(joinPath(g, "HEAD")); err != nil || st.Kind != kindFile {
			continue // the whole repository is gone
		}
		for a := p; a != g && !kept[a]; a = parentOf(a) {
			kept[a] = true
		}
	}
	return kept
}

// dirNames are the names in folder p of this disk; none when it cannot be read.
func (e *engine) dirNames(p string) []string {
	fd, err := e.fs.openDir(e.localPath(p), false)
	if err != nil {
		return nil
	}
	defer unix.Close(fd)
	names, _ := readDirNames(fd)
	return names
}

// packIndexes reads g's pack .idx files.
func (e *engine) packIndexes(g string) [][]byte {
	dir := joinPath(g, "objects/pack")
	var out [][]byte
	for _, n := range e.dirNames(dir) {
		if strings.HasSuffix(n, ".idx") {
			if b, err := e.fs.readFile(e.localPath(joinPath(dir, n)), 1<<30); err == nil {
				out = append(out, b)
			}
		}
	}
	return out
}

// packHas looks id up in a version-2 pack index (fan-out table, then sorted ids).
func packHas(idx, id []byte) bool {
	const header = 8
	if len(idx) < header+256*4 || !bytes.Equal(idx[:4], []byte{0xff, 't', 'O', 'c'}) || binary.BigEndian.Uint32(idx[4:8]) != 2 {
		return false
	}
	n := len(id)
	fan := func(i int) int {
		if i < 0 {
			return 0
		}
		return int(binary.BigEndian.Uint32(idx[header+i*4:]))
	}
	lo, hi := fan(int(id[0])-1), fan(int(id[0]))
	base := header + 256*4
	if base+fan(255)*n > len(idx) {
		return false
	}
	i := sort.Search(hi-lo, func(k int) bool { return bytes.Compare(idx[base+(lo+k)*n:base+(lo+k+1)*n], id) >= 0 })
	return lo+i < hi && bytes.Equal(idx[base+(lo+i)*n:base+(lo+i+1)*n], id)
}
