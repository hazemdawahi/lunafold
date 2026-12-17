package sync

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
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

// gitLoser is the non-authority side of a .git conflict (state.md §12.3): a ref's own value is
// committed under refs/lunafold/conflicts/<deviceName>/<UTC>/<refname> with conflictOf (warning
// conflict_branch); other files are kept in .git/lunafold-conflicts/<UTC>/ (never synced). Then the
// remote version replaces the local one.
func (e *engine) gitLoser(ctx context.Context, c change) {
	g, inner, _ := gitDirOf(c.path)
	at := e.s.id.now().UTC()
	ts := at.Format("20060102T150405Z")
	if c.op == contract.OpPut && c.kind == contract.EntryFile {
		data, err := e.fs.readFile(c.name, 64<<20)
		switch {
		case err != nil:
			e.log.Warn("reading a losing .git file", "path", c.path, "err", err)
		case strings.HasPrefix(inner, "refs/"):
			e.conflictRef(g, inner, ts, c.path, data, at)
		case inner == "packed-refs":
			e.conflictPackedRefs(ctx, g, ts, c.path, data, at)
		default:
			keep := joinPath(g, "lunafold-conflicts/"+ts+"/"+inner)
			if _, err := e.fs.writeFile(e.localPath(keep), false, 0, func(w ioWriter) error { _, err := w.Write(data); return err }, nil); err != nil {
				e.log.Warn("keeping a losing .git file", "path", keep, "err", err)
			}
		}
	}
	if r := e.recs[c.path]; r != nil {
		cp := *r
		cp.Local = localStat{}
		e.setRec(c.path, &cp)
	}
	e.refetch[c.path] = true
}

// conflictRef writes the losing ref value under refs/lunafold/conflicts/…; the scan commits it with
// conflictOf.
func (e *engine) conflictRef(g, refname, ts, orig string, value []byte, at time.Time) {
	p := joinPath(g, "refs/lunafold/conflicts/"+refComponent(e.deviceName())+"/"+ts+"/"+refname)
	if _, err := e.fs.writeFile(e.localPath(p), false, 0, func(w ioWriter) error { _, err := w.Write(value); return err }, nil); err != nil {
		e.log.Warn("writing a conflict ref", "path", p, "err", err)
		return
	}
	if e.meta.ConflictOf == nil {
		e.meta.ConflictOf = map[string]contract.ConflictOf{}
	}
	e.meta.ConflictOf[p] = contract.ConflictOf{Path: orig, DeviceName: e.deviceName(), At: at.UnixMilli()}
	e.metaDirty = true
	e.markDirty(p)
	e.warn(contract.WarnConflictBranch, p, "a diverged git ref was kept as a conflict branch",
		map[string]any{"path": orig, "conflictRef": strings.TrimPrefix(p, g+"/")})
}

// conflictPackedRefs keeps each packed ref whose value differs from the remote packed-refs.
func (e *engine) conflictPackedRefs(ctx context.Context, g, ts, orig string, local []byte, at time.Time) {
	remote := map[string]string{}
	if en, err := e.indexEntry(ctx, orig); err == nil && en != nil && en.Kind == contract.EntryFile {
		var buf bytes.Buffer
		if err := e.writeChunks(ctx, &buf, en.Chunks); err == nil {
			remote = parsePackedRefs(buf.Bytes())
		}
	}
	mine := parsePackedRefs(local)
	names := make([]string, 0, len(mine))
	for n := range mine {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if remote[n] != mine[n] {
			e.conflictRef(g, n, ts, orig, []byte(mine[n]+"\n"), at)
		}
	}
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

// packIndexes reads g's pack .idx files.
func (e *engine) packIndexes(g string) [][]byte {
	dir := joinPath(g, "objects/pack")
	fd, err := e.fs.openDir(e.localPath(dir), false)
	if err != nil {
		return nil
	}
	names, err := readDirNames(fd)
	unix.Close(fd)
	if err != nil {
		return nil
	}
	var out [][]byte
	for _, n := range names {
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
