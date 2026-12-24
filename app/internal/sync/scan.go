package sync

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"slices"
	"sort"
	"strings"
	gosync "sync"
	"sync/atomic"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// localItem is one included path a scan found on disk.
type localItem struct {
	path     string // NFC space path
	name     string // local relative path (local spelling)
	st       localStat
	target   string // symlink target
	override bool   // never-synced path uploaded under this laptop's override
	digest   *Digest
	unstable bool  // changed while it was hashed: looked at again after the debounce
	unread   error // why it could not be hashed
}

// denied: this user may not read it, so only a change of that makes it worth another look.
func (it *localItem) denied() bool { return errors.Is(it.unread, fs.ErrPermission) }

// scanOut is what one scan saw. Partial scans cover the direct children of dirs and everything
// below trees; records outside are left alone.
type scanOut struct {
	full     bool
	items    map[string]*localItem
	excluded map[string]bool // excluded files and pruned directories
	gone     map[string]bool // directories found missing
	dirs     map[string]bool
	trees    map[string]bool
	owners   map[string]string     // office owner file path → path of the document it locks
	moved    map[string]origin     // folders that moved on this disk → where they were (findMoved)
	ends     map[string]bool       // both places of each of them
	left     map[string]bool       // places that another folder has now, which the router has to hear of (replaced)
	unclear  map[string]bool       // places where one end of a move may be missing
	torn     []string              // those of them that wait for the next scan (scan)
	alone    []string              // folders the scan leaves alone (lostRoots)
	peek     bool                  // of a scan after which nothing is sent: no record goes to what is there (diff)
	never    []contract.UnsentFile // what does not sync for its name or its size
	rootSeen bool
	rootLen  int
}

func newScanOut(full bool) *scanOut {
	return &scanOut{full: full, items: map[string]*localItem{}, excluded: map[string]bool{}, gone: map[string]bool{},
		dirs: map[string]bool{}, trees: map[string]bool{}, owners: map[string]string{}, moved: map[string]origin{},
		ends: map[string]bool{}, left: map[string]bool{}, unclear: map[string]bool{}}
}

// covers reports whether the scan saw p's state: it looked at p's parent directory, walked a tree
// above p, or found a directory above p missing from its listed parent, which takes its whole
// recorded subtree with it, as a full scan sees it (dir_not_empty and a restore otherwise). An empty
// root listing is left to the full scan, which pauses a suddenly empty root (state.md §9). A folder
// left alone, and one above it, is covered by no scan.
func (o *scanOut) covers(p string) bool {
	if o.leftAlone(p) {
		return false
	}
	if o.full || o.dirs[parentOf(p)] {
		return true
	}
	for q := parentOf(p); ; q = parentOf(q) {
		if o.trees[q] {
			return true
		}
		if q == "" {
			return false
		}
		if a := parentOf(q); o.dirs[a] && o.items[q] == nil && !o.excluded[q] && (a != "" || o.rootLen > 0) {
			return true
		}
	}
}

// leftAlone reports whether p is in, or above, a folder that the scan leaves alone.
func (o *scanOut) leftAlone(p string) bool {
	return underAny(p, o.alone) || slices.ContainsFunc(o.alone, func(l string) bool { return isUnder(l, p) })
}

// excludedAt reports whether p or one of its ancestors was excluded by the rules in this scan.
func (o *scanOut) excludedAt(p string) bool {
	for q := p; q != ""; q = parentOf(q) {
		if o.excluded[q] {
			return true
		}
	}
	return false
}

// scan looks at the whole tree (full) or at the directories of the given local paths. When a folder that moved may hold
// a project, or one end of a move may be missing, it looks at the whole tree until two looks agree and every file read
// is the one seen: folders that moved together are named together (state.md §4.1), and they can move on at any moment.
// Moves that two looks agreed on before, in a round that failed, are not looked for again. One from or to a place in, or
// above, a folder that is left alone waits: whether a lost run made it, and it is undone, shows later (handleLosses).
func (e *engine) scan(ctx context.Context, full bool, dirty []string) (*scanOut, error) {
	var dirs []string
	if !full {
		dirs = e.scanDirs(dirty)
	}
	out, err := e.look(full, dirs)
	if err != nil {
		return nil, err
	}
	moving, read := len(out.unclear) > 0 || e.projectMoved(out) && !maps.Equal(out.moved, e.agreed), false
	for n := 1; moving && !read && n < contract.MovedLooksMax; n++ {
		last := out
		if out, err = e.look(true, nil); err != nil {
			return nil, err
		}
		if maps.Equal(last.moved, out.moved) && maps.Equal(last.unclear, out.unclear) {
			if read, err = e.hashItems(ctx, out); err != nil {
				return nil, err
			}
		}
	}
	if read {
		e.agreed = out.moved
	} else if _, err := e.hashItems(ctx, out); err != nil {
		return nil, err
	}
	for p := range out.unclear {
		if r, it := e.recs[p], out.items[p]; r != nil && (it == nil || it.st.Ino != r.Local.Ino) {
			r.sought = true
		}
		if moving && !read { // still on the move: what is there says too little to be sent
			out.torn = append(out.torn, p)
			e.notify([]string{e.localPath(p)}, false)
		}
	}
	for p, from := range out.moved {
		if e.lossAt(p) || e.lossAt(from.path) {
			out.torn = append(out.torn, p, from.path)
		}
	}
	return out, nil
}

// look walks the whole tree (full) or lists dirs, without reading files.
func (e *engine) look(full bool, dirs []string) (*scanOut, error) {
	out := newScanOut(full)
	out.alone = e.lostRoots()
	if full {
		e.refreshRules()
		e.clearWarn(contract.WarnInvalidName, "")
		e.retryUnsafe()
		if err := e.walk("", "", e.rootFrame(), true, out); err != nil {
			return nil, err
		}
	} else {
		for _, d := range dirs {
			pf, ex := e.upRules.frame(parentOf(d))
			if d != "" && (ex || e.upRules.decideIn(pf, d, true).excluded) {
				continue
			}
			if d == "" {
				pf = e.rootFrame()
			}
			if err := e.walk(d, e.localPath(d), pf, false, out); err != nil {
				return nil, err
			}
		}
	}
	e.findMoved(out)
	e.takeRules(out.moved)
	return out, nil
}

// scanDirs turns watcher paths (local spellings) and urgent space paths into the directories to
// list: each path's parent, and the path itself when it is a directory. A directory that no longer
// exists, or that the records do not know as the one it is, is replaced by its nearest ancestor of
// which neither is true: only its parent's listing shows that a folder is new here, or moved.
func (e *engine) scanDirs(dirty []string) []string {
	set := map[string]bool{}
	add := func(p string) {
		set[parentOf(p)] = true
		if r := e.recs[p]; r != nil && r.Kind == contract.EntryDir {
			set[p] = true
		} else if st, err := e.lstatPath(p); err == nil && st.Kind == kindDir {
			set[p] = true
		}
	}
	for _, r := range dirty {
		add(nfc(r))
	}
	for p := range e.urgent {
		add(p)
	}
	clear(e.urgent)
	out := map[string]bool{}
	for d := range set {
		for ; d != ""; d = parentOf(d) {
			if st, err := e.lstatPath(d); err == nil && st.Kind == kindDir && e.recs[d].observed() && e.recs[d].Local.Ino == st.Ino {
				break
			}
		}
		out[d] = true
	}
	list := make([]string, 0, len(out))
	for d := range out {
		list = append(list, d)
	}
	sort.Strings(list)
	return list
}

// dirEntry is a directory entry with its NFC name. kept: the space folds its name onto another
// entry of the folder, and it stays on this device (keptLocal), so it is neither renamed nor synced.
type dirEntry struct {
	name, nfc string
	kept      bool
}

// walk lists directory dir (local name dirName) whose parent's rules are parent. Recursive walks
// descend everywhere; others descend only into directories the records do not know yet, or know as
// another one.
func (e *engine) walk(dir, dirName string, parent *frame, recursive bool, out *scanOut) error {
	if underAny(dir, out.alone) {
		return nil
	}
	fd, err := e.fs.openDir(dirName, false)
	if err != nil {
		var up *unsafePathError
		var nd *notDirError
		switch {
		case errors.As(err, &up):
			e.warn(contract.WarnUnsafePath, dir, "a parent of this path is a symlink; it is not synced", map[string]any{"path": dir})
			out.excluded[dir] = true
			return nil
		case isNotExist(err), errors.As(err, &nd), errors.Is(err, unix.ENOTDIR):
			out.gone[dir] = true
			return nil
		}
		return err
	}
	defer unix.Close(fd)
	names, err := readDirNames(fd)
	if err != nil {
		return err
	}
	if recursive {
		out.trees[dir] = true
	} else {
		out.dirs[dir] = true
	}
	var st unix.Stat_t
	if dir == "" {
		out.rootSeen, out.rootLen = true, len(names)
	} else if unix.Fstat(fd, &st) == nil {
		it, r := out.items[dir], e.recs[dir]
		if it != nil && it.st.Ino != st.Ino || it == nil && r.observed() && r.Local.Ino != st.Ino {
			out.gone[dir] = true // the names are those of another folder than the one its parent listed, or the one known here
		}
	}
	sort.Strings(names)
	present := make(map[string]bool, len(names))
	for _, n := range names {
		present[n] = true
	}
	fr := e.upRules.childFrame(parent, dir, present)
	e.upRules.init()
	e.upRules.frames[dir] = fr
	for _, de := range e.normalizeNames(dir, dirName, names) {
		p := joinPath(dir, de.nfc)
		rel := joinPath(dirName, de.name)
		if de.kept {
			out.excluded[p] = true
			continue
		}
		if rule := pathRule(p); rule != "" {
			e.warn(contract.WarnInvalidName, rel, "this name cannot be synced", map[string]any{"path": rel, "rule": rule})
			if st, err := statAt(fd, de.name); err == nil && !e.upRules.decideIn(fr, p, st.Kind == kindDir).excluded {
				switch st.Kind {
				case kindFile, kindSymlink:
					out.never = append(out.never, contract.UnsentFile{Path: p, Bytes: st.Size, Held: true})
				case kindDir:
					out.never = append(out.never, contract.UnsentFile{Path: p + "/", Held: true})
				}
			}
			continue
		}
		st, err := statAt(fd, de.name)
		if err != nil && e.recs[p].observed() {
			return err // a damaged disk, or a drive that was just pulled: nobody deleted the file
		}
		if err != nil || st.Kind == kindNone || st.Kind == kindOther {
			continue
		}
		d := e.upRules.decideIn(fr, p, st.Kind == kindDir)
		if r := e.recs[p]; r != nil && e.rules.overrideEntry(d, r.NSO) {
			d = decision{override: true}
		}
		if d.excluded {
			out.excluded[p] = true
			if st.Kind == kindFile { // the lock names its document: none for one that stays here
				if target := ownerTarget(de.nfc, present); target != "" && !e.upRules.decideIn(fr, joinPath(dir, target), false).excluded {
					out.owners[p] = joinPath(dir, target)
				}
			}
			e.dropStaleTemp(fd, de.name, rel, st)
			continue
		}
		it := &localItem{path: p, name: rel, st: st, override: d.override}
		switch st.Kind {
		case kindDir:
			out.items[p] = it
			rec := e.recs[p]
			known := rec.observed() && rec.Kind == contract.EntryDir && rec.Local.Ino == st.Ino
			if recursive || !known {
				if err := e.walk(p, rel, fr, true, out); err != nil {
					return err
				}
			}
		case kindFile:
			if st.Size > contract.MaxFileBytes {
				e.warn(contract.WarnInvalidName, p, "the file is larger than maxFileBytes and is not synced",
					map[string]any{"path": p, "rule": "maxFileBytes"})
				out.excluded[p] = true
				out.never = append(out.never, contract.UnsentFile{Path: p, Bytes: st.Size, Held: true})
				continue
			}
			e.clearWarn(contract.WarnInvalidName, p)
			out.items[p] = it
		case kindSymlink:
			target, err := readlinkAt(fd, de.name)
			if err != nil {
				continue
			}
			it.target = target
			out.items[p] = it
		}
	}
	return nil
}

// dropStaleTemp removes a temp file (state.md §5.4) an earlier process left when it died between
// writing and renaming it: one last modified before this syncer was made. This process's own temps
// are newer (agent state) or exist only while a download runs, never during a scan.
func (e *engine) dropStaleTemp(fd int, name, rel string, st localStat) {
	if !strings.HasPrefix(name, tmpPrefix) || st.Kind == kindDir || st.MtimeNs >= e.s.born.UnixNano() {
		return
	}
	if err := unix.Unlinkat(fd, name, 0); err != nil && !isNotExist(err) {
		e.log.Warn("removing a stale temp file", "path", rel, "err", err)
	}
}

// normalizeNames maps a directory's names to NFC. Names that collide after NFC, or after case
// folding in a caseInsensitive space on a case-sensitive filesystem, keep one entry; the others are
// renamed locally to conflict-copy names (state.md §5.2, §5.3) and synced under those names. One
// that stays on this device (keptLocal: ignored, never synced, a settings file with a secret or a
// typo, a folder holding such an entry) is left as it is and not synced: a conflict-copy name would
// take it out of the rule that keeps it local (D-113). walk's frame for dir is set.
func (e *engine) normalizeNames(dir, dirName string, names []string) []dirEntry {
	entries := make([]dirEntry, 0, len(names))
	byKey := map[string][]int{}
	foldCase := e.s.id.caseInsensitive(e.ns) && !e.foldFS
	for _, n := range names {
		de := dirEntry{name: n, nfc: nfc(n)}
		key := de.nfc
		if foldCase {
			key = fold(key)
		}
		byKey[key] = append(byKey[key], len(entries))
		entries = append(entries, de)
	}
	taken := map[string]bool{}
	for _, de := range entries {
		taken[de.nfc] = true
	}
	drop := map[int]bool{}
	for _, idx := range byKey {
		if len(idx) < 2 {
			continue
		}
		keep := idx[0]
		for _, i := range idx {
			if r := e.recs[joinPath(dir, entries[i].nfc)]; r != nil && r.observed() && (r.LocalName == "" || baseOf(r.LocalName) == entries[i].name) {
				keep = i
				break
			}
			if entries[i].name == entries[i].nfc {
				keep = i
			}
		}
		for _, i := range idx {
			if i == keep {
				continue
			}
			from := entries[i]
			if st, err := e.fs.lstat(joinPath(dirName, from.name)); err == nil && st.Kind != kindNone &&
				e.keptLocal(joinPath(dir, from.nfc), joinPath(dirName, from.name), st.Kind) {
				entries[i].kept = true
				continue
			}
			newName := conflictName(from.nfc, e.deviceName(), e.s.id.now(), func(n string) bool { return taken[n] || e.recs[joinPath(dir, n)] != nil })
			if err := e.fs.rename(joinPath(dirName, from.name), joinPath(dirName, newName)); err != nil {
				e.log.Warn("renaming a colliding name", "path", joinPath(dir, from.nfc), "err", err)
				drop[i] = true
				continue
			}
			taken[newName] = true
			e.noteConflictCopy(joinPath(dir, newName), joinPath(dir, entries[keep].nfc))
			entries[i] = dirEntry{name: newName, nfc: newName}
		}
	}
	out := entries[:0]
	for i, de := range entries {
		if !drop[i] {
			out = append(out, de)
		}
	}
	return out
}

// ownerTarget returns the document an office owner file stands for (state.md §10.2): `~$<name>`
// (Word may also drop the first two characters of long names) and `.~lock.<name>#`.
func ownerTarget(name string, present map[string]bool) string {
	switch {
	case strings.HasPrefix(name, ".~lock.") && strings.HasSuffix(name, "#") && len(name) > len(".~lock.#"):
		t := strings.TrimSuffix(strings.TrimPrefix(name, ".~lock."), "#")
		if present[t] {
			return t
		}
	case strings.HasPrefix(name, "~$") && len(name) > 2:
		t := name[2:]
		if present[t] {
			return t
		}
		for n := range present {
			if len(n) == len(t)+2 && n[2:] == t && !strings.HasPrefix(n, "~$") {
				return n
			}
		}
	}
	return ""
}

// hashItems computes the digest of every file whose content may have changed, uploadConcurrency
// at a time. A file that changes while it is read is looked at again after the debounce. same is
// false when a file was gone, or another one in its place, since the scan looked.
func (e *engine) hashItems(ctx context.Context, out *scanOut) (same bool, err error) {
	var todo []*localItem
	for _, it := range out.items {
		if it.st.Kind != kindFile || it.digest != nil {
			continue
		}
		r := e.recs[it.path]
		if r != nil && r.observed() && r.Kind == contract.EntryFile && unchanged(it.st, r.Local) && it.st.exec() == r.Exec {
			continue
		}
		todo = append(todo, it)
	}
	if len(todo) == 0 {
		return true, nil
	}
	sem := make(chan struct{}, e.s.opts.UploadConcurrency)
	var wg gosync.WaitGroup
	var other atomic.Bool
	for _, it := range todo {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			d, st, err := e.hashFile(it.name)
			if err != nil {
				st, _ = e.fs.lstat(it.name)
			}
			if st.Ino != it.st.Ino {
				other.Store(true)
			}
			if it.unread, it.unstable = err, err != nil; !it.unstable {
				it.digest, it.st = &d, st
			}
		}()
	}
	wg.Wait()
	for _, it := range todo {
		if it.unstable && !it.denied() {
			e.notify([]string{it.name}, false)
		}
	}
	return !other.Load(), ctx.Err()
}

// hashFile digests a local file and returns the stat it was read at.
func (e *engine) hashFile(name string) (Digest, localStat, error) {
	f, st, err := e.fs.openFile(name)
	if err != nil {
		return Digest{}, localStat{}, err
	}
	defer f.Close()
	d, err := digestReader(f, st.Size)
	if err != nil {
		return Digest{}, localStat{}, err
	}
	var after unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &after); err != nil {
		return Digest{}, localStat{}, err
	}
	if !toLocalStat(&after).sameFile(st) {
		return Digest{}, localStat{}, errFileChanged
	}
	return d, st, nil
}

// unchanged compares a path's stat with the one recorded when it was last synced (state.md §8.1).
func unchanged(cur, old localStat) bool {
	if cur.Kind != old.Kind {
		return false
	}
	if cur.Kind == kindDir {
		return true
	}
	return cur.sameFile(old)
}

func entryKindOf(k fileKind) contract.EntryKind {
	switch k {
	case kindDir:
		return contract.EntryDir
	case kindSymlink:
		return contract.EntrySymlink
	}
	return contract.EntryFile
}

// sameContent reports whether a local item holds the content of a record's remote entry.
func sameContent(it *localItem, r *record) bool {
	if r == nil || entryKindOf(it.st.Kind) != r.Kind {
		return false
	}
	switch r.Kind {
	case contract.EntryDir:
		return true
	case contract.EntrySymlink:
		return it.target == r.Target
	}
	return it.digest != nil && it.digest.ContentID == r.ContentID
}
