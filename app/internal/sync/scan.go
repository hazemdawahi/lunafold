package sync

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	gosync "sync"
	"sync/atomic"
	"syscall"
	"time"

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
	unstable bool  // changed while it was read, or cannot be read: left as it is until a later scan
	unread   error // why it could not be read
	link     bool  // a small file that stands for a symlink on a Windows PC (windowsFile)
	unknown  bool  // a small file that could not be asked whether it stands for one (windowsFile), or an entry that could not be looked at (walk)
	held     bool  // another program keeps it from being read (errInUse), or from being looked at
	killed   bool  // of a database that is held: the program that changed it was killed in the middle, and none has it open (dbKilled)
	asksRoom bool  // a big file that is an ordinary one while the router has room for it (giveRoom)
	edited   bool  // such a file with other content, which never replaces the link (D-425)
}

// kind is what the item is in the space.
func (it *localItem) kind() contract.EntryKind {
	if it.link {
		return contract.EntrySymlink
	}
	return entryKindOf(it.st.Kind)
}

// denied: this user may not read it, so only a change of that makes it worth another look.
func (it *localItem) denied() bool { return errors.Is(it.unread, fs.ErrPermission) }

// scanOut is what one scan saw. Partial scans cover the direct children of dirs and everything
// below trees; records outside are left alone.
type scanOut struct {
	full     bool
	items    map[string]*localItem
	excluded map[string]bool       // excluded files and pruned directories
	ruledOut map[string]bool       // the folders among them, on a Windows PC (engine.ruledOut)
	big      map[string]*localItem // files that are the data layer's (isBig)
	unseen   map[string]bool       // directories left out: a rule file there cannot be read (ruleData), or nobody can look into them now
	gone     map[string]bool       // directories found missing
	dirs     map[string]bool
	trees    map[string]bool
	owners   map[string]string           // office owner file path → path of the document it locks
	moved    map[string]origin           // folders that moved on this disk → where they were (findMoved)
	ends     map[string]bool             // both places of each of them
	left     map[string]bool             // places that another folder has now, which the router has to hear of (replaced)
	unclear  map[string]bool             // places where one end of a move may be missing
	torn     []string                    // those of them that wait for the next scan (scan)
	copies   []string                    // new folders of torn that can be copies of a kept one (halfCopies)
	alone    []string                    // folders the scan leaves alone (lostRoots)
	peek     bool                        // of a scan after which nothing is sent: no record goes to what is there (diff)
	late     []*localItem                // what is recorded after the upload (diff)
	kept     []string                    // the kept folders that the walk met (settleKept)
	over     map[string]bool             // files over maxFileBytes: the record stays, since what comes next there is done to its version
	never    []contract.UnsentFile       // what does not sync for its name or its size, and the folders of database servers
	strays   []*stray                    // what is no part of a server's projects (beside)
	home     map[string]contract.HomeWhy // what the rules or the disk keep here for good (atHome)
	env      map[string]bool             // the environment files, which never go this way (atHome)
	rootSeen bool
	rootLen  int
	git      *gitIndexes // on a Windows PC
}

func newScanOut(full bool) *scanOut {
	return &scanOut{full: full, items: map[string]*localItem{}, excluded: map[string]bool{}, ruledOut: map[string]bool{}, big: map[string]*localItem{}, unseen: map[string]bool{}, gone: map[string]bool{},
		dirs: map[string]bool{}, trees: map[string]bool{}, owners: map[string]string{}, moved: map[string]origin{},
		ends: map[string]bool{}, left: map[string]bool{}, unclear: map[string]bool{}, over: map[string]bool{}, home: map[string]contract.HomeWhy{}, env: map[string]bool{}}
}

// covers reports whether the scan saw p's state: it looked at p's parent directory, walked a tree
// above p, or found a directory above p missing from its listed parent, or something else in its place, which takes its whole
// recorded subtree with it, as a full scan sees it (dir_not_empty and a restore otherwise). An empty
// root listing is left to the full scan, which pauses a suddenly empty root (state.md §9). A folder
// left alone, and one above it, is covered by no scan, nor is what is in a directory it left out (unseen).
func (o *scanOut) covers(p string) bool {
	if o.leftAlone(p) {
		return false
	}
	for q := p; len(o.unseen) > 0 && q != ""; {
		if q = parentOf(q); o.unseen[q] {
			return false
		}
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
		it := o.items[q]
		if a := parentOf(q); o.dirs[a] && (it == nil && !o.excluded[q] || it != nil && it.st.Kind != kindDir) && (a != "" || o.rootLen > 0) {
			return true
		}
	}
}

// passedBy reports whether p is a folder that the scan saw in the one above it and did not go into, since the records know it
// (walk): that says nothing of what is in it, nor whether anybody may look (holdBack).
func (o *scanOut) passedBy(p string) bool {
	it := o.items[p]
	return it != nil && it.st.Kind == kindDir && !o.dirs[p] && !o.trees[p] && !o.unseen[p]
}

// leftAlone reports whether p is in, or above, a folder that the scan leaves alone.
func (o *scanOut) leftAlone(p string) bool {
	return underAny(p, o.alone) || slices.ContainsFunc(o.alone, func(l string) bool { return isUnder(l, p) })
}

// stays notes an entry that does not sync for its name or its size.
func (o *scanOut) stays(p string, st localStat) {
	if st.Kind == kindDir {
		p, st.Size = p+"/", 0
	}
	o.never = append(o.never, contract.UnsentFile{Path: p, Bytes: st.Size, Held: true})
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
// above, a folder that is left alone waits: whether a lost run made it, and it is undone, shows later (handleLosses). And
// all of them wait for the next scan with a repository that may have left a folder that moved (oneLeft).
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
	together := e.oneLeft(out)
	for p, from := range out.moved {
		if together {
			e.notify([]string{e.localPath(p), e.localPath(from.path)}, false)
		}
		if together || e.lossAt(p) || e.lossAt(from.path) {
			out.torn = append(out.torn, p, from.path)
		}
	}
	return out, nil
}

// look walks the whole tree (full) or lists dirs, without reading files.
func (e *engine) look(full bool, dirs []string) (*scanOut, error) {
	out := newScanOut(full)
	out.alone = e.lostRoots()
	e.beginBig(full)
	defer e.endBig()
	if full {
		clear(e.dbs.asked)
		e.refreshRules()
		e.clearWarn(contract.WarnInvalidName, "")
		if !e.quiet {
			e.retryUnsafe()
			e.retryShut()
		}
		if err := e.walk("", "", e.rootFrame(), true, out); err != nil {
			return nil, err
		}
		e.lookedAtAll()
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
		e.endNameWarnings()
	}
	e.settleGiven()
	e.endOnlyGit()
	if e.fs.windows && e.fs.stale() {
		// The disk went away during the walk, and Go may take a folder it can no longer list for an
		// empty one there (os/dir_windows.go).
		return nil, errRootMissing
	}
	if e.fs.windows {
		e.mu.Lock()
		if full {
			clear(e.ruledOut)
		}
		maps.Copy(e.ruledOut, out.ruledOut)
		e.mu.Unlock()
	}
	e.findMoved(out)
	e.settleKept(out)
	e.keepUsedMoves(out)
	e.takeRules(out.moved)
	if e.fs.windows {
		e.comesAlong(out)
	}
	return out, nil
}

// endNameWarnings ends the warnings about files that cannot sync once they are gone: a look at some folders meets only what
// is there. A warning has the name on the disk, or the path in the space.
func (e *engine) endNameWarnings() {
	for _, p := range e.warnedKeys(contract.WarnInvalidName) {
		onDisk, err := e.fs.lstat(p)
		inSpace, err2 := e.lstatPath(p)
		if err == nil && err2 == nil && onDisk.Kind == kindNone && inSpace.Kind == kindNone {
			e.dropWarn(contract.WarnInvalidName, p)
		}
	}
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
		} else if e.fs.windows {
			// A new folder shows in the list of its parent. Nobody asks what p is, since git may ignore it (walk).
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
			r := e.recs[d]
			if !r.observed() {
				continue // and nobody opens it to find that out: git may ignore it
			}
			if st, err := e.lstatPath(d); err == nil && st.Kind == kindDir && r.Local.Ino == st.Ino {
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
// goes: other devices gave it the name of the other one, and its deletes are still to land here.
type dirEntry struct {
	name, nfc  string
	kept, goes bool
}

// walk lists directory dir (local name dirName) whose parent's rules are parent. Recursive walks
// descend everywhere; others descend only into directories the records do not know yet, or know as
// another one.
func (e *engine) walk(dir, dirName string, parent *frame, recursive bool, out *scanOut) error {
	if underAny(dir, out.alone) || e.inServer(parentOf(dir)) {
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
		case isNotExist(err), errors.As(err, &nd), errors.Is(err, syscall.ENOTDIR):
			out.gone[dir] = true
			return nil
		case dir != "" && e.fs.unread(err):
			// Nobody can look into it now: it waits with all that is in it, as below (D-422).
			e.notSyncable(dir, e.inUse[dir].tries >= applyTriesMax)
			if it := out.items[dir]; it != nil {
				it.held = true
			}
			e.noteHeld(dir)
			out.unseen[dir] = true
			return nil
		case dir != "" && errors.Is(err, fs.ErrPermission):
			e.leaveShut(dir, out)
			return nil
		}
		return err
	}
	defer closeDir(fd)
	names, kinds, err := e.fs.list(fd)
	if err == nil && e.settleAsides(fd, dir, dirName, names) {
		names, kinds, err = e.fs.list(fd)
	}
	if err != nil {
		if dir != "" && !e.fs.windows && errors.Is(err, fs.ErrPermission) {
			e.leaveShut(dir, out)
			return nil
		}
		return &fs.PathError{Op: "read", Path: dir, Err: err}
	}
	if recursive = recursive || e.shut[dir] || e.dbs.servers[dir]; recursive { // nobody saw what changed below a folder that was shut
		out.trees[dir] = true
	} else {
		out.dirs[dir] = true
	}
	if dir == "" {
		out.rootSeen, out.rootLen = true, len(names)
	} else if st, err := statHandle(fd); err == nil {
		it, r := out.items[dir], e.recs[dir]
		if it != nil && it.st.Ino != st.Ino || it == nil && r.observed() && r.Local.Ino != st.Ino {
			out.gone[dir] = true // the names are those of another folder than the one its parent listed, or the one known here
		}
	}
	names = e.partsFollow(dir, dirName, names)
	sort.Strings(names)
	present := make(map[string]bool, len(names))
	for _, n := range names {
		present[n] = true
	}
	if it := out.items[dir]; it != nil && present[".git"] {
		it.st.BirthNs = madeAt(fd, "")
	}
	if e.serverFolder(dir, present) {
		out.excluded[dir], out.home[dir+"/"] = true, contract.HomeServer
		out.never = append(out.never, contract.UnsentFile{Path: dir + "/", Held: true, Database: true})
		delete(out.items, dir)
		return nil
	}
	fr := e.upRules.childFrame(parent, dir, present)
	if fr == nil {
		e.upRules.reset() // the folders below have the old rules in theirs
		out.unseen[dir] = true
		for _, n := range names { // nobody knows whether these may go, and whoever carries them says that they wait
			if contract.IsValuesFile(n) {
				out.atHome(joinPath(dir, nfc(n)), kinds[n], decision{})
			}
		}
		return nil
	}
	e.upRules.init()
	e.upRules.frames[dir] = fr
	e.noteLFS(dir, dirName, present)
	// stat is what the entry p is. On a Windows PC the list has to do for what the rules leave out: to ask such a file itself is to
	// open it, and a training that saves over it at that moment would fail (state.md §8.1). A temp file is asked all the same, since
	// it may be an old one of ours (dropStaleTemp), and so is an object of git, for its size: git never saves over one.
	stat := func(p, rel string) (localStat, error) {
		if k := kinds[baseOf(rel)]; k != kindNone && !strings.HasPrefix(baseOf(rel), tmpPrefix) {
			if d := e.decideFor(fr, p, k); d.excluded && !leavesObject(d, p, k) {
				e.notSyncable(p, false) // a file kept in the cloud can look plain in the list
				return localStat{Kind: k}, nil
			}
		}
		return e.fs.statIn(fd, rel)
	}
	for _, de := range e.normalizeNames(dir, dirName, names) {
		p := joinPath(dir, de.nfc)
		rel := joinPath(dirName, de.name)
		if de.goes {
			e.shut[p], out.unseen[p] = true, true
			continue
		}
		if de.kept {
			out.excluded[p] = true
			continue
		}
		if rule := pathRule(p); rule != "" {
			e.warn(contract.WarnInvalidName, rel, "this name cannot be synced", map[string]any{"path": rel, "rule": rule})
			if st, err := stat(p, rel); err == nil && st.Kind.syncs() && !e.upRules.decideIn(fr, p, st.Kind == kindDir).excluded {
				out.stays(p, st)
			}
			continue
		}
		st, err := stat(p, rel)
		if err == nil && st.Kind == kindNone {
			if r := e.recs[p]; r.observed() {
				// The list named it a moment ago, and a save on a Windows PC can leave a name without a file until the new one is there. So
				// it is not known now, and it is a delete once the list does not name it any more (D-1200).
				out.items[p] = &localItem{path: p, name: rel, st: r.Local, unstable: true, unknown: true, held: true}
				out.unseen[p] = true
			}
			continue
		}
		if dir != "" && !e.fs.windows && errors.Is(err, fs.ErrPermission) {
			e.leaveShut(dir, out) // its names can be listed, and nothing more
			return nil
		}
		if r := e.recs[p]; err != nil && r.observed() {
			if !e.fs.windows { // a damaged disk, or a drive that was just pulled: nobody deleted the file
				return &fs.PathError{Op: "stat", Path: p, Err: err}
			}
			st = r.Local
		}
		d := e.decideFor(fr, p, st.Kind)
		if err != nil && st.Kind != kindNone && !d.excluded {
			// What stands there is not known now: it counts as it is recorded, and waits with all that is in it.
			// A deleted file that a program still has open answers like that on Windows (D-422).
			e.notSyncable(p, e.inUse[p].tries >= applyTriesMax)
			out.items[p] = &localItem{path: p, name: rel, st: st, unstable: true, unread: err, unknown: true, held: true}
			out.unseen[p] = true
			continue
		}
		if err != nil || !st.Kind.syncs() {
			// It stands there and cannot be synced: like an ignored path, and no delete (D-422).
			e.notSyncable(p, !d.excluded && (e.recs[p].remote() || st.Kind == kindReparse))
			out.atHome(p, st.Kind, d)
			out.excluded[p] = true
			continue
		}
		if leavesObject(d, p, st.Kind) && st.Size > maxFileBytes {
			e.overLimit(p, st, out)
			continue
		}
		if d.excluded {
			out.excluded[p] = true
			out.atHome(p, st.Kind, d)
			if w := walOf(p); e.recs[w].observed() && e.isDB(p) {
				out.excluded[w] = true // it stays here with its database, so it is no delete when it is gone (dbFile)
			}
			if st.Kind == kindDir && e.fs.windows {
				out.ruledOut[p] = true
			}
			if d.reason == reasonKept && st.Kind == kindDir {
				out.kept = append(out.kept, p)
			}
			if st.Kind == kindFile { // the lock names its document: none for one that stays here
				if target := ownerTarget(de.nfc, present); target != "" && !e.upRules.decideIn(fr, joinPath(dir, target), false).excluded {
					out.owners[p] = joinPath(dir, target)
				}
			}
			e.dropStaleTemp(fd, de.name, rel, st)
			continue
		}
		if _, rule := e.fs.refuses(de.nfc); rule != "" {
			// Some programs make such a name all the same. It would not get another device's changes.
			e.warnName(p, rule)
			out.excluded[p] = true
			out.stays(p, st)
			continue
		}
		it := &localItem{path: p, name: rel, st: st, override: d.override}
		if e.leaveLink(it, out) || e.isStray(it, fr, out) {
			continue
		}
		switch st.Kind {
		case kindDir:
			rec := e.recs[p]
			if de.nfc == ".git" || rec.observed() && rec.Local.BirthNs != 0 {
				it.st.BirthNs = madeAt(fd, de.name)
			}
			out.items[p] = it
			if e.fs.windows {
				e.mu.Lock()
				delete(e.ruledOut, p) // now, not at the end of the look: what comes behind its back in the folder counts
				e.mu.Unlock()
			}
			known := rec.observed() && rec.Kind == contract.EntryDir && !anotherDir(rec.Local, it.st)
			if recursive || !known {
				if err := e.walk(p, rel, fr, true, out); err != nil {
					return err
				}
			}
		case kindFile:
			if e.dbFile(it, fr, present, out) {
				continue
			}
			big, asks := e.isBig(p, rel, st)
			if it.asksRoom = asks; big {
				e.clearWarn(contract.WarnInvalidName, p)
				out.big[p] = it
				continue
			}
			if st.Size > maxFileBytes {
				e.overLimit(p, st, out)
				continue
			}
			e.clearWarn(contract.WarnInvalidName, p)
			if e.fs.windows {
				if out.git == nil {
					out.git = newGitIndexes(e)
				}
				e.windowsFile(it, out.git)
				e.lookAgain(it, out)
			}
			out.items[p] = it
		case kindSymlink:
			target, err := readlinkAt(fd, de.name)
			if isNotExist(err) {
				continue
			}
			// One that cannot be read is no delete; a later scan looks again. Its folder is not scanned at
			// once for it: a link on macOS may stay unreadable.
			it.target, it.unread, it.unstable = target, err, err != nil
			out.items[p] = it
		}
	}
	return nil
}

// decideFor is decideIn for an entry of this kind, with what its record allows.
func (e *engine) decideFor(f *frame, p string, kind fileKind) decision {
	d := e.upRules.decideIn(f, p, kind == kindDir || kind == kindReparse)
	if r := e.recs[p]; r != nil && e.rules.overrideEntry(d, r.NSO) {
		d = decision{override: true}
	}
	return d
}

// windowsFile settles what an ordinary file of a Windows PC is in the space (D-425). The disk has no
// executable bit, and git (core.symlinks false), like this device where Windows lets its user make no
// link, writes a symlink as a small file that holds its target. The record has the say, and git's
// index with it for a file that is not just as another device wrote it: git on this PC may have made
// or changed it, and its index comes last. The bit ends up in the item's stat, where every other disk
// has it.
func (e *engine) windowsFile(it *localItem, x *gitIndexes) {
	r := e.recs[it.path]
	link, same := r != nil && r.Kind == contract.EntrySymlink, r != nil && unchanged(it.st, r.Local)
	if link && same {
		it.link, it.target = true, r.Target
		return
	}
	var mode uint32
	if !inGit(it.path) && (!same || r.Writer == e.deviceID()) {
		var known bool
		if mode, known = x.mode(it.path); !known {
			// A script or a link that git made here would go up as an ordinary file.
			it.unstable, it.unknown, it.held = true, true, true
			return
		}
	}
	it.st.Mode = 0o644
	if mode == gitExec || r != nil && r.Kind == contract.EntryFile && r.Exec {
		it.st.Mode = 0o755
	}
	if !link && mode != gitLink {
		return
	}
	if it.st.Size <= contract.PathMaxBytes {
		data, err := e.fs.readFile(it.name, contract.PathMaxBytes)
		if err != nil {
			it.unstable, it.unread, it.unknown, it.held = true, err, true, e.fs.unread(err)
			if !it.held {
				e.notify([]string{it.name}, false)
			}
			return
		}
		if target, ok := standInTarget(data); ok && (mode == gitLink || target == r.Target) {
			it.link, it.target = true, target
			return
		}
	}
	it.edited = link && r.Local.Kind == kindFile && mode&gitTypeMask != gitFile
}

// comesAlong gives a file that was moved or renamed here what the disk of a PC cannot say and the record of its last place
// does: the executable bit, that it stands for a symlink, and git's keys of a stored config (D-996). git's index knows a
// file at its new place only once it was told.
func (e *engine) comesAlong(out *scanOut) {
	stays := func(p string, it *localItem) bool { r := e.recs[p]; return r.observed() && r.Local.Ino == it.st.Ino }
	last := map[uint64]*record{} // of each file that is new at its place, by its inode
	for p, it := range out.items {
		if it.st.Kind == kindFile && !stays(p, it) {
			last[it.st.Ino] = nil
		}
	}
	if len(last) == 0 {
		return
	}
	note := func(r *record) {
		if best, ok := last[r.Local.Ino]; ok && r.Local.Kind == kindFile && (best == nil || later(r, best) > 0) {
			last[r.Local.Ino] = r
		}
	}
	for _, r := range e.recs {
		note(r)
	}
	for _, f := range e.former {
		note(f.record)
	}
	for p, it := range out.items {
		r := last[it.st.Ino]
		if r == nil || it.st.Kind != kindFile || stays(p, it) || !it.st.sameFile(r.Local) {
			continue
		}
		if r.Kind == contract.EntrySymlink {
			it.link, it.target = true, r.Target
		} else if r.Exec {
			it.st.Mode = 0o755
		}
		if r.GitOwn != nil && isGitConfig(p) {
			e.gitOwn[p] = r.GitOwn
		}
	}
}

// lookAgain has the files of a git work tree looked at again when it is its index that changed: those
// this device uploaded before the index said that they are executable, or symlinks (D-425). A full
// scan looks at every file anyway.
func (e *engine) lookAgain(it *localItem, out *scanOut) {
	g, inner, _ := gitDirOf(it.path)
	r := e.recs[it.path]
	if out.full || inner != "index" || r != nil && unchanged(it.st, r.Local) {
		return
	}
	for p, mode := range out.git.list(g) {
		p = joinPath(parentOf(g), p)
		if f := e.recs[p]; f.observed() && f.Kind == contract.EntryFile && f.Writer == e.deviceID() &&
			(mode == gitExec && !f.Exec || mode == gitLink) {
			e.markDirty(p)
		}
	}
}

// ruleUnreadable is the invalid_name rule of a file or folder that this user may not read (D-689).
const ruleUnreadable = "unreadable"

// warnUnreadable names one. It does not sync, and only a change of its permissions ends that.
func (e *engine) warnUnreadable(p string) {
	e.warn(contract.WarnInvalidName, p, p+" cannot be read by Lunafold, so it does not sync", map[string]any{"path": p, "rule": ruleUnreadable})
}

// leaveShut leaves the folder dir out of the look with all that is in it: this user may not look into it. Nothing in it is
// taken for a delete, and the rest goes on (D-689).
func (e *engine) leaveShut(dir string, out *scanOut) {
	e.shut[dir], out.unseen[dir] = true, true
	out.stays(dir, localStat{Kind: kindDir})
	e.warnUnreadable(dir)
}

// ruleNotSyncable is the unsafe_path rule of an entry that stands on the disk and cannot be synced
// (D-422).
const ruleNotSyncable = "not_syncable"

// notSyncable warns about such an entry at p when due: the space has something at p, or the entry
// stands for files its owner may expect to sync (kindReparse). A warning no longer due goes.
func (e *engine) notSyncable(p string, due bool) {
	switch {
	case due:
		e.warn(contract.WarnUnsafePath, p, keepMessages[ruleNotSyncable], map[string]any{"path": p, "rule": ruleNotSyncable})
	case e.unsafeRule(p) == ruleNotSyncable:
		e.clearWarn(contract.WarnUnsafePath, p)
	}
}

// ruleTwin is the invalid_name rule of an entry that stays here since it shares its name with another one of its folder, and
// normalizeNames may not rename it.
const ruleTwin = "name_collision"

// dropStaleTemp removes a temp file (state.md §5.4) an earlier process left when it died between
// writing and renaming it: one last modified before this syncer was made. This process's own temps
// are newer (agent state) or exist only while a download runs, never during a scan. A newer one that nobody touched for the time between two
// full looks goes too: a git command had taken it along while a pull wrote it, and wrote it out again. What a cut download left stays for
// downloadPartKeepS, whoever left it. The folder of a restore (Past.Folder) goes once its process is dead.
func (e *engine) dropStaleTemp(fd dirHandle, name, rel string, st localStat) {
	if isAside(name) || e.dropDeadLock(fd, name, rel, st) {
		return // settleAsides has the first
	}
	if st.Kind == kindDir && rel == name && deadStage(name) {
		if err := os.RemoveAll(filepath.Join(e.fs.root, name)); err != nil {
			e.log.Warn("removing what a killed restore left", "path", rel, "err", err)
		}
		return
	}
	age := time.Duration(e.clock().Now().UnixNano() - st.MtimeNs)
	if !strings.HasPrefix(name, tmpPrefix) || st.Kind == kindDir || !isPart(name) && st.MtimeNs >= e.s.born.UnixNano() && age < e.s.opts.FullRescanInterval {
		return
	}
	if isPart(name) && age < contract.DownloadPartKeepS*time.Second {
		return // the next download goes on in it (state.md §5.5)
	}
	if err := removeAt(fd, name, false); err != nil && !isNotExist(err) {
		e.log.Warn("removing a stale temp file", "path", rel, "err", err)
	}
}

// normalizeNames maps a directory's names to NFC. Names that collide after NFC, or after case
// folding in a caseInsensitive space where this disk keeps both, keep one entry; the others are
// renamed locally to conflict-copy names (state.md §5.2, §5.3) and synced under those names. One
// that stays on this device (keptLocal: ignored, never synced, a settings file with a secret or a
// typo, a folder holding such an entry) is left as it is and not synced: a conflict-copy name would
// take it out of the rule that keeps it local (D-113). Inside a .git both of two cases stay, and the router takes one (D-1621).
// The space never holds both, so of two that came from it the newer one is the one that it has: other devices changed the capitals of a
// name. The older one is not looked at until its deletes have landed here. What is left of it then is like any other entry of this
// device, and never takes the name from the newer one (D-1573).
// walk's frame for dir is set.
func (e *engine) normalizeNames(dir, dirName string, names []string) []dirEntry {
	entries := make([]dirEntry, 0, len(names))
	byKey := map[string][]int{}
	foldCase := e.s.id.caseInsensitive(e.ns) && !inGit(joinPath(dir, "x")) // a Mac and a PC keep some apart too, such as "\u0130" and "i"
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
	drop, twins := map[int]bool{}, map[string]bool{}
	for _, idx := range byKey {
		if len(idx) < 2 {
			continue
		}
		newest := int64(0)
		for _, i := range idx {
			if r := e.recs[joinPath(dir, entries[i].nfc)]; r.remote() {
				newest = max(newest, r.Version)
			}
		}
		older := func(i int) bool { // the space had it before the newest one
			r := e.recs[joinPath(dir, entries[i].nfc)]
			return r.observed() && r.Version < newest
		}
		leaves := func(i int) bool { // the folder was deleted or renamed elsewhere, and waits for its big files to follow
			p := joinPath(dir, entries[i].nfc)
			return e.recs[p].left() && e.bigBelow(p)
		}
		keep := idx[max(0, slices.IndexFunc(idx, func(i int) bool { return !leaves(i) && !older(i) }))]
		for _, i := range idx {
			if leaves(i) || older(i) {
				continue
			}
			p := joinPath(dir, entries[i].nfc)
			if r := e.recs[p]; r != nil && r.observed() && (r.LocalName == "" || baseOf(r.LocalName) == entries[i].name) ||
				e.handing && entries[i].name == entries[i].nfc && e.belongsToData(p) {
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
			if leaves(i) {
				entries[i].kept = true
				continue
			}
			from := entries[i]
			p, rel := joinPath(dir, from.nfc), joinPath(dirName, from.name)
			if st, err := e.fs.lstat(rel); err == nil && st.Kind != kindNone {
				waits, more := older(i) && e.deleteToCome(p), st.Kind == kindDir && e.newInside(p, rel)
				if r := e.recs[p]; waits && st.Kind == kindFile && r.observed() && !unchanged(st, r.Local) {
					waits = false // somebody wrote in it here since: its delete does not land, and nothing else would send that text (D-1736)
				}
				if waits || st.Kind == kindDir && !more && p != joinPath(dir, entries[keep].nfc) || e.keptLocal(p, rel, st.Kind) {
					if entries[i].goes, entries[i].kept = waits, !waits; more {
						twins[rel] = true
						e.warnTwin(rel, joinPath(dirName, entries[keep].name), "another entry beside this one has the same name on other machines, and what is new in it does not sync")
					}
					continue
				}
			}
			newName := conflictName(entries[keep].nfc, e.deviceName(), e.s.id.now(), func(n string) bool { return taken[n] || e.recs[joinPath(dir, n)] != nil })
			if err := e.fs.rename(joinPath(dirName, from.name), joinPath(dirName, newName)); err != nil {
				e.log.Warn("renaming a colliding name", "path", joinPath(dir, from.nfc), "err", err)
				drop[i], twins[joinPath(dirName, from.name)] = true, true
				e.warnTwin(joinPath(dirName, from.name), joinPath(dirName, entries[keep].name), "another entry beside this one has the same name on other machines, and neither can be renamed here")
				continue
			}
			taken[newName] = true
			e.noteConflictCopy(joinPath(dir, newName), joinPath(dir, entries[keep].nfc))
			entries[i] = dirEntry{name: newName, nfc: newName}
		}
	}
	for p := range e.oneName {
		if parentOf(p) == dirName && !twins[p] {
			delete(e.oneName, p)
			if e.warnRule(contract.WarnInvalidName, p) == ruleTwin {
				e.dropWarn(contract.WarnInvalidName, p)
			}
		}
	}
	maps.Copy(e.oneName, twins)
	out := entries[:0]
	for i, de := range entries {
		if !drop[i] {
			out = append(out, de)
		}
	}
	return out
}

// warnTwin names the entry rel, which stays on this device alone since its name is that of existing on other machines.
func (e *engine) warnTwin(rel, existing, message string) {
	e.warn(contract.WarnInvalidName, rel, message, map[string]any{"path": rel, "rule": ruleTwin, "existing": existing})
}

// deleteToCome reports whether p, or something in it, is here as the space had it, and the delete of that has not landed yet.
func (e *engine) deleteToCome(p string) bool {
	if r := e.recs[p]; r.observed() && r.remote() {
		return true
	}
	for q, r := range e.recs {
		if r.observed() && r.remote() && isUnder(q, p) {
			return true
		}
	}
	return false
}

// newInside reports whether the folder p (local name local) has something that no other device knows and that no rule keeps here. What
// cannot be read counts as that.
func (e *engine) newInside(p, local string) bool {
	fd, err := e.fs.openDir(local, false)
	if err != nil {
		return true
	}
	defer closeDir(fd)
	names, err := readDirNames(fd)
	return err != nil || slices.ContainsFunc(names, func(n string) bool {
		q, st := joinPath(p, nfc(n)), localStat{}
		if st, err = statEntry(fd, n); err != nil || e.sideRules(p).decide(q, st.Kind == kindDir).excluded {
			return err != nil
		}
		if st.Kind == kindDir {
			return e.newInside(q, joinPath(local, n))
		}
		r := e.recs[q]
		return !r.observed() || !unchanged(st, r.Local)
	})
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

// heldFile is a changed file that another program keeps from being read: how often it was looked at, and
// when it is looked at again.
type heldFile struct {
	tries int
	next  time.Time
}

// holdBack notes the files that the scan out could not read or look at because a program holds them, and
// forgets those that it could, or that are gone. What waited for one of those (heldUp) is looked at again.
// It does the same with what this user may not read, which waits for nobody.
func (e *engine) holdBack(out *scanOut) {
	free := func() {
		for q := range e.heldUp {
			e.urgent[q] = true
		}
		clear(e.heldUp)
	}
	for p := range e.inUse {
		if it := out.items[p]; out.covers(p) && !out.passedBy(p) && (it == nil || !it.held) {
			delete(e.inUse, p)
			e.ownWent(p)
			e.notSyncable(p, false) // it could not be looked at (walk)
			e.readsAgain(p)
			free()
		}
	}
	opened := false
	for dir := range e.shut {
		if out.covers(dir) && !out.unseen[dir] && !out.passedBy(dir) {
			delete(e.shut, dir)
			e.readsAgain(dir)
			free()
			opened = true
		}
	}
	if opened {
		e.retryShut()
	}
	for p, it := range out.items {
		switch {
		case it.held && e.dbs.seen[p] && e.dbBusy(p):
			e.ownWaits(p)
		case it.held:
			e.noteHeld(p)
			e.warnHeld(p, it.unread)
		case it.denied() && it.st.Kind == kindFile:
			e.warnUnreadable(p)
		}
	}
	for _, p := range e.unreadRules {
		if e.noteHeld(p); e.inUse[p].tries >= applyTriesMax {
			_, _, err := e.readRule(p)
			e.warnHeld(p, err)
		}
	}
	for p, l := range e.ruleLooks {
		if string(l.now) != unknownRules || e.fs.windows {
			continue
		}
		if _, _, err := e.readRule(p); errors.Is(err, fs.ErrPermission) { // so nothing new leaves its folder (steady)
			e.warnUnreadable(p)
		}
	}
}

// ruleInUse is the invalid_name rule of a file that has to go up from a Windows PC, and that a program keeps from being read.
const ruleInUse = "in_use"

// warnHeld names a file that still cannot be read after applyTriesMax looks: until then a program may just be saving it.
func (e *engine) warnHeld(p string, err error) {
	switch {
	case err == nil || e.inUse[p].tries < applyTriesMax || e.unsafeRule(p) != "": // or it has its warning
	case e.fs.runs != nil && e.fs.runs(p): // it waits for a command here, which is nothing to repair
	case errors.Is(err, fs.ErrPermission):
		e.warnUnreadable(p)
	default:
		e.warn(contract.WarnInvalidName, p, p+" is open in another program and cannot be read; it goes up once that program closes it", map[string]any{"path": p, "rule": ruleInUse})
	}
}

// readsAgain ends the warning of warnHeld or warnUnreadable at p.
func (e *engine) readsAgain(p string) {
	if rule := e.warnRule(contract.WarnInvalidName, p); rule == ruleUnreadable || rule == ruleInUse {
		e.dropWarn(contract.WarnInvalidName, p)
	}
}

func (e *engine) noteHeld(p string) {
	if _, known := e.inUse[p]; !known {
		e.inUse[p] = e.lookLater(heldFile{})
	}
}

// lookLater is h after one more look. The pause doubles with every look, up to the full rescan interval: a
// program may hold a file for as long as it runs, and the watcher does not say when it lets go (D-424).
func (e *engine) lookLater(h heldFile) heldFile {
	return heldFile{h.tries + 1, e.clock().Now().Add(e.retryWait(h.tries + 1))}
}

// waitForHeld are the known entries whose deletes wait, with the folders above them: they were renamed, and
// under the new name, which has their file ID, a Windows PC cannot read them now, or not all of the .git
// directory they are in, or no rule file of their folder (unreadRules), or this user may not look into them
// (shut). Until it can, they stay at the router under the old name (D-424, D-689).
func (e *engine) waitForHeld() map[string]bool {
	at := map[uint64]string{} // by file ID; a folder's own entry can go up while what is in it waits
	note := func(p string) {
		st, err := e.lstatPath(p)
		if r := e.recs[p]; err == nil && st.Kind != kindNone && (st.Kind == kindDir || !r.observed() || r.Local.Ino != st.Ino) {
			at[st.Ino] = p
		}
	}
	for p := range e.inUse {
		note(p)
		if g, _, in := gitDirOf(p); in {
			note(g)
		}
	}
	for dir := range e.unreadRules {
		note(dir)
	}
	for dir := range e.shut {
		note(dir)
	}
	waits := map[string]bool{}
	for p := range e.recs {
		for a := p; a != "" && len(at) > 0; a = parentOf(a) {
			if r := e.recs[a]; r.observed() && at[r.Local.Ino] != "" && at[r.Local.Ino] != a {
				for ; p != ""; p = parentOf(p) {
					waits[p] = true
				}
				break
			}
		}
	}
	return waits
}

// lookAtHeld has the held files whose pause is over looked at again.
func (e *engine) lookAtHeld(now time.Time) {
	e.dbFree()
	for p, h := range e.inUse {
		if !now.Before(h.next) {
			e.urgent[p] = true
			e.inUse[p] = e.lookLater(h)
		}
	}
}

// hashItems computes the digest of every file whose content may have changed, uploadConcurrency
// at a time. A file that changes while it is read is looked at again after the debounce. same is
// false when a file was gone, or another one in its place, since the scan looked.
func (e *engine) hashItems(ctx context.Context, out *scanOut) (same bool, err error) {
	var todo []*localItem
	for _, it := range out.items {
		if it.st.Kind != kindFile || it.digest != nil || it.link || it.unknown {
			continue
		}
		r := e.recs[it.path]
		_, back := e.backs[it.path]
		if !back && r != nil && r.observed() && r.Kind == contract.EntryFile && unchanged(it.st, r.Local) && it.st.exec() == r.Exec {
			continue
		}
		if it.digest = cmp.Or(e.waitDigest(it), e.wordDigest(it)); it.digest != nil {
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
			if !out.peek {
				e.giveAutocrlf(it)
			}
			d, st, err := e.hashFile(it.name)
			if err != nil {
				st, _ = e.fs.lstat(it.name)
			}
			if st.Ino != it.st.Ino {
				other.Store(true)
			}
			if e.fs.windows {
				st.Mode = it.st.Mode // windowsFile's: the disk has none
			}
			it.held = e.fs.unread(err)
			if it.unread, it.unstable = err, err != nil; !it.unstable {
				it.digest, it.st = &d, st
			}
		}()
	}
	wg.Wait()
	for _, it := range todo {
		if it.unstable && !it.held && !it.denied() {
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
	var d Digest
	if e.ownGitConfig(name) && st.Size <= maxGitConfigBytes {
		data := make([]byte, st.Size)
		if _, err = io.ReadFull(f, data); err == nil {
			d = digestBytes(e.asStored(name, data))
		}
	} else {
		d, err = digestReader(f, st.Size)
	}
	if err != nil {
		return Digest{}, localStat{}, err
	}
	after, err := statHandle(dirHandle(f.Fd()))
	if err != nil {
		return Digest{}, localStat{}, err
	}
	if !after.sameFile(st) {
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
	if r == nil || it.kind() != r.Kind {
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
