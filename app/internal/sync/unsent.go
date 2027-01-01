package sync

import (
	"maps"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The list of Syncer.Unsent. A look at the disk puts files on it and a commit takes them off, so it also says how far a
// long upload is. pending says what the next round sends again. This list holds more: files that no change can be made
// of, because they moved under the read, because nobody may read them, or because their name or size does not sync.

// noteUnsent takes what a scan saw, with the changes that come of it.
func (e *engine) noteUnsent(out *scanOut, changes []change) {
	e.mu.Lock()
	defer e.mu.Unlock()
	maps.DeleteFunc(e.unsent, func(p string, _ contract.UnsentFile) bool { return out.covers(strings.TrimSuffix(p, "/")) })
	for _, c := range changes {
		if c.op == contract.OpPut {
			e.unsent[c.path] = contract.UnsentFile{Path: c.path, Bytes: c.st.Size}
		}
	}
	for p, it := range out.items {
		switch {
		case it.st.Kind == kindDir, isNotExist(it.unread): // one that is gone is no loss
		case it.denied():
			e.unsent[p] = contract.UnsentFile{Path: p, Bytes: it.st.Size, Held: true}
		case it.unstable, underAny(p, out.torn) && !e.recs[p].has(it):
			e.unsent[p] = contract.UnsentFile{Path: p, Bytes: it.st.Size, Moving: true, Database: e.ofDB(p), Unfinished: it.killed, Router: e.dbThere(p),
				Waits: underAny(p, out.copies)}
		}
	}
	for p, it := range out.big {
		e.unsent[p] = contract.UnsentFile{Path: p, Bytes: it.st.Size}
	}
	for _, f := range out.never {
		e.unsent[f.Path] = f
	}
	e.noteCommand()
	e.noteHome(out)
	hidden := maps.Clone(out.unseen)
	maps.DeleteFunc(hidden, func(dir string, _ bool) bool { return e.shut[dir] }) // on the list as a whole (leaveShut)
	e.looked = e.looked || out.full && len(out.alone) == 0 && len(hidden) == 0
}

// has reports whether the router has this item as it is on the disk.
func (r *record) has(it *localItem) bool { return r.observed() && unchanged(it.st, r.Local) }

// hold marks files that go up only after the owner did something.
func (e *engine) hold(p string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if f, ok := e.unsent[p]; ok {
		f.Held = true
		e.unsent[p] = f
	}
}

// holdSecret marks a settings file that holds a secret: hold follows for one that does not go.
func (e *engine) holdSecret(p string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if f, ok := e.unsent[p]; ok {
		f.Secret = true
		e.unsent[p] = f
	}
}

// movedOn is a file that was no longer the one of the scan when it was sent.
func (e *engine) movedOn(c change) {
	st, err := e.fs.lstat(c.name)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil && st.Kind == kindNone {
		delete(e.unsent, c.path)
		return
	}
	e.unsent[c.path] = contract.UnsentFile{Path: c.path, Bytes: st.Size, Moving: true, Database: e.ofDB(c.path), Router: e.dbThere(c.path)}
}

// sent is a version that the router has now.
func (e *engine) sent(p string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.unsent, p)
}

// Unsent is contract.Syncer.
func (s *Syncer) Unsent(ns string) ([]contract.UnsentFile, bool) {
	e := s.engine(ns)
	if e == nil {
		return nil, false
	}
	e.mu.Lock()
	files, whole := slices.Collect(maps.Values(e.unsent)), e.st.whole
	for i := range files {
		switch f := &files[i]; {
		case underAny(f.Path, e.st.short):
			f.Held, f.Why = true, e.st.shortFor
		case f.Held || f.Moving || f.Database || f.Waits || f.Command:
		case underAny(f.Path, e.st.shortWhole):
			f.Why = e.st.shortFor
		default:
			f.Why = e.st.refused
		}
	}
	e.mu.Unlock()
	e.recMu.RLock()
	for i, f := range files {
		files[i].Older = f.Why != "" && e.recs[f.Path].remote()
	}
	e.recMu.RUnlock()
	files = e.shownFiles(files)
	if d := s.deps.Data; d != nil {
		files = slices.DeleteFunc(files, func(f contract.UnsentFile) bool {
			_, big := d.Has(ns, f.Path) // the router has heard of it since
			return big && !f.Held
		})
	}
	return files, whole
}
