package sync

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a swap took out of its place (state.md §5.4, D-701). On macOS and Linux a new version and the file that it replaces
// change places in one step, so what stood there is looked at once more after it is out: a save of that very moment has a name
// then, and is not gone.

// asidePrefix begins the name of an entry that was taken out of its place: `<asidePrefix><mark of the new entry>-<mark of the
// entry that was looked at>-<its own name><asideEnd>`. So the name says, also after a kill and without the database, whose text
// it is and where it belongs. A scan never just removes one.
const asidePrefix = tmpPrefix + "was-"

const (
	markLen = 12
	// noMark stands for the new entry when there is none, after a delete.
	noMark = "000000000000"
	// asideNameMax is the room that asideName has for the entry's own name.
	asideNameMax = contract.SegmentMaxBytes - len(asidePrefix) - 2*(markLen+1) - len(asideEnd)
	// asideEnd keeps a tool that runs what ends in .test.ts, say, from taking it for one of its files.
	asideEnd = "~"
)

// isAside reports whether name is the name of such an entry.
func isAside(name string) bool { return strings.HasPrefix(name, asidePrefix) }

// mark is what tells an entry from every other one that stands at its place: 12 letters of a hash of its kind, size, time and
// inode, none of which a rename changes.
func mark(st localStat) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%d %d %d %d", st.Kind, st.Size, st.MtimeNs, st.Ino))
	return hex.EncodeToString(h[:markLen/2])
}

// asideName is the name for the entry name while it is out of its place. One that does not fit is cut before its extension.
func asideName(brought, looked, name string) string {
	if len(name) > asideNameMax {
		stem, ext := splitExt(name)
		name = truncateUTF8(truncateUTF8(stem, asideNameMax-len(ext))+ext, asideNameMax)
	}
	return asidePrefix + brought + "-" + looked + "-" + name + asideEnd
}

// parseAside takes such a name apart. cut: name may be a part of the entry's own only.
func parseAside(aside string) (brought, looked, name string, cut, ok bool) {
	rest, whole := strings.CutSuffix(strings.TrimPrefix(aside, asidePrefix), asideEnd)
	if !whole || len(rest) < 2*(markLen+1)+1 || rest[markLen] != '-' || rest[2*markLen+1] != '-' {
		return "", "", "", false, false
	}
	name = rest[2*(markLen+1):]
	return rest[:markLen], rest[markLen+1 : 2*markLen+1], name, len(name) > asideNameMax-4, true // a cut never goes through a letter
}

// swapsAt reports whether new versions swap in at rel, on the disk dev. Inside .git git's own locks stand around a write, and a
// conflict copy there would break the repository.
func (l *localFS) swapsAt(rel string, dev uint64) bool {
	l.dmu.Lock()
	defer l.dmu.Unlock()
	return l.swaps && !inGit(rel) && !l.plain[dev]
}

// noSwaps notes that the disk dev cannot swap two names, or gives an entry another inode when it renames it.
func (l *localFS) noSwaps(dev uint64) {
	l.dmu.Lock()
	defer l.dmu.Unlock()
	if l.plain == nil {
		l.plain = map[uint64]bool{}
	}
	l.plain[dev] = true
}

// noteLeft notes that something is left beside rel, or that rel is another entry by now than the one just written (leftAside).
func (l *localFS) noteLeft(rel string) {
	l.dmu.Lock()
	defer l.dmu.Unlock()
	if l.left == nil {
		l.left = map[string]bool{}
	}
	l.left[rel] = true
}

// swapLook is how long an entry that came out of its place stays before it is looked at once more and goes. A program that opened
// the file right before the swap writes in that time, and what it wrote is kept.
const swapLook = contract.SwapLookMs * time.Millisecond

// takenOut is such an entry: aside in the folder of rel, looked at last as st.
type takenOut struct {
	rel, aside string
	st         localStat
	at         time.Time
}

// dropTaken looks once more at the entries that came out swapLook ago or before, and removes them or notes what is left. With all it
// waits for the others too. So a page of files waits once, and the room of the old ones is free while the next ones come.
func (l *localFS) dropTaken(all bool) {
	l.dmu.Lock()
	var due []takenOut
	for len(l.taken) > 0 && (all || time.Since(l.taken[0].at) >= swapLook) {
		due, l.taken = append(due, l.taken[0]), l.taken[1:]
	}
	l.dmu.Unlock()
	for _, t := range due {
		time.Sleep(swapLook - time.Since(t.at))
		pfd, err := l.openDir(parentOf(t.rel), false)
		if err != nil {
			continue // a scan finds it, wherever its folder is by now
		}
		if !dropAside(pfd, t.aside, t.st) {
			l.noteLeft(t.rel)
		}
		closeDir(pfd)
	}
}

// leftAside reports whether the last change at rel left something beside it that nobody has looked at yet, and forgets it: the
// folder is to be scanned again.
func (l *localFS) leftAside(rel string) bool {
	l.dropTaken(true)
	l.dmu.Lock()
	defer l.dmu.Unlock()
	left := l.left[rel]
	delete(l.left, rel)
	return left
}

// cannotSwap reports an error of swapEntry that says that the disk has no such call.
func cannotSwap(err error) bool {
	return errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EXDEV)
}

// swapIn puts tmp, a new entry of rel's directory pfd, at rel, where cur stood at the last look. Whatever stands there by now is
// kept, unless it is cur (dropTaken). The stat is always that of the new entry: when somebody saved rel right after it, the next scan
// sees an edit.
func (l *localFS) swapIn(pfd dirHandle, tmp, rel string, cur localStat) (localStat, error) {
	l.dropTaken(false)
	name := baseOf(rel)
	ours, err := statAt(pfd, tmp)
	at, aside := tmp, "" // where the new entry is, and the name of the one that came out
	switch {
	case err != nil:
	case cur.Kind == kindNone:
		if err = moveEntry(pfd, tmp, pfd, name); errors.Is(err, syscall.EEXIST) {
			err = errLocalChanged
		}
	default:
		beside := asideName(mark(ours), mark(cur), name)
		if err = moveEntry(pfd, tmp, pfd, beside); err != nil {
			if errors.Is(err, syscall.ENAMETOOLONG) {
				err = replaceEntry(pfd, tmp, name)
			}
			break
		}
		at = beside
		if st, serr := statAt(pfd, beside); serr == nil && mark(st) != mark(ours) {
			ours, err = st, syscall.ENOTSUP
		} else {
			err = swapEntry(pfd, beside, name)
		}
		switch {
		case err == nil:
			aside = beside
		case errors.Is(err, syscall.ENOENT):
			err = errLocalChanged
		case cannotSwap(err):
			l.noSwaps(cur.Dev)
			err = replaceEntry(pfd, beside, name)
		}
	}
	if err != nil {
		if st, serr := statAt(pfd, at); serr == nil && mark(st) == mark(ours) {
			_ = removeAt(pfd, at, false)
		}
		return localStat{}, &os.PathError{Op: "rename", Path: rel, Err: err}
	}
	l.changed("rename", rel)
	if aside != "" {
		l.dmu.Lock()
		l.taken = append(l.taken, takenOut{rel, aside, cur, time.Now()})
		l.dmu.Unlock()
	}
	st, err := statAt(pfd, name)
	switch {
	case err != nil:
		return localStat{}, err
	case st.Kind == kindNone:
		// Its folder went to the trash or away with it: nothing is in place, and the caller tries again.
		return localStat{}, &os.PathError{Op: "stat", Path: rel, Err: syscall.ENOENT}
	case mark(st) != mark(ours) && l.swapsAt(rel, st.Dev):
		l.noteLeft(rel)
		return ours, nil
	}
	return st, nil
}

// dropAside removes the entry aside when it is still the one that was looked at, and reports whether nothing is left there.
func dropAside(pfd dirHandle, aside string, looked localStat) bool {
	st, err := statAt(pfd, aside)
	if err != nil || st.Kind == kindNone {
		return err == nil
	}
	if mark(st) != mark(looked) {
		return false
	}
	err = removeEntry(pfd, aside, false)
	return err == nil || errors.Is(err, syscall.ENOENT)
}

// takeOut removes the entry rel of pfd, which was cur at the last look. It leaves its place first, so a save of that moment is
// seen and goes back (errLocalChanged). A file stays for swapLook too, for a program that opened it right before: many has dropTaken
// look once more at all of them together, and one alone waits here.
func (l *localFS) takeOut(pfd dirHandle, rel string, cur localStat, many bool) error {
	l.dropTaken(false)
	name := baseOf(rel)
	aside := asideName(noMark, mark(cur), name)
	switch err := moveEntry(pfd, name, pfd, aside); {
	case errors.Is(err, syscall.ENAMETOOLONG):
		return l.remove(rel, false)
	case errors.Is(err, syscall.ENOENT):
		return errLocalChanged
	case err != nil:
		return &os.PathError{Op: "remove", Path: rel, Err: err}
	}
	l.changed("remove", rel)
	if cur.Kind == kindFile {
		if st, err := statAt(pfd, aside); many && err == nil && mark(st) == mark(cur) {
			l.dmu.Lock()
			l.taken = append(l.taken, takenOut{rel, aside, cur, time.Now()})
			l.dmu.Unlock()
			return nil
		} else if !many {
			time.Sleep(swapLook)
		}
	}
	if dropAside(pfd, aside, cur) {
		return nil
	}
	if st, err := statAt(pfd, aside); err == nil && st.Ino != cur.Ino {
		if st.Ino = cur.Ino; mark(st) == mark(cur) {
			l.noSwaps(cur.Dev) // the rename alone gave it another inode: the next try goes without one
		}
	}
	if err := moveEntry(pfd, aside, pfd, name); err != nil {
		l.noteLeft(rel) // a new file has the place
	} else {
		l.changed("rename", rel)
	}
	return errLocalChanged
}

// settleAsides brings the entries that a swap, or a kill in the middle of one, left in the folder dir to where they belong: names
// are those of the folder fd, which has the name dirName on this disk. It reports whether the names are other ones now.
func (e *engine) settleAsides(fd dirHandle, dir, dirName string, names []string) (changed bool) {
	for _, n := range names {
		if !isAside(n) || inGit(joinPath(dir, n)) {
			continue
		}
		if err := e.settleAside(fd, dir, dirName, n); err != nil {
			e.log.Warn("settling what a swap left", "path", joinPath(dirName, n), "err", err)
			continue
		}
		changed = true
	}
	return changed
}

func (e *engine) settleAside(fd dirHandle, dir, dirName, aside string) error {
	brought, looked, own, cut, ok := parseAside(aside)
	st, err := statAt(fd, aside)
	if err != nil || !ok || st.Kind == kindNone {
		return err
	}
	from, to := joinPath(dirName, aside), joinPath(dirName, own)
	if m := mark(st); m == brought || m == looked {
		return e.fs.remove(from, false) // the new entry, whose swap never came, or the one that it replaced
	}
	if !cut {
		there, err := statAt(fd, own)
		if err != nil {
			return err
		}
		if there.Kind == kindNone {
			return e.fs.rename(from, to)
		}
		if there.Kind == st.Kind && there.Size == st.Size && e.sameText(from, to, st.Kind) {
			return e.fs.remove(from, false)
		}
	}
	p := joinPath(dir, nfc(own))
	cp := conflictPath(p, e.deviceName(), e.s.id.now(), func(q string) bool {
		there, err := statAt(fd, baseOf(q))
		return err != nil || there.Kind != kindNone || e.recs[q] != nil
	})
	stays := e.keptLocal(cp, from, st.Kind)
	if !stays && e.keptLocal(p, from, st.Kind) {
		return errors.New("it never leaves this device, and its copy would")
	}
	if err := e.fs.rename(from, joinPath(dirName, baseOf(cp))); err != nil {
		return err
	}
	if !stays {
		e.noteConflictCopy(cp, p)
	}
	e.noteAside(p, cp, false)
	return nil
}

// sameText reports whether the local entries a and b, both of this kind, hold the same.
func (e *engine) sameText(a, b string, kind fileKind) bool {
	switch kind {
	case kindFile:
		x, _, aerr := e.hashFile(a)
		y, _, berr := e.hashFile(b)
		return aerr == nil && berr == nil && x.ContentID == y.ContentID
	case kindSymlink:
		x, aerr := e.fs.readlink(a)
		y, berr := e.fs.readlink(b)
		return aerr == nil && berr == nil && x == y
	}
	return false
}
