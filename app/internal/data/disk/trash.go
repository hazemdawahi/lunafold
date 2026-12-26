//go:build darwin || linux

package disk

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Trashed is a version in the trash (data.md §5.6).
type Trashed struct {
	ID      string           `json:"id"`
	Set     contract.DataSet `json:"set"`
	At      int64            `json:"at"` // when it was replaced or deleted here
	Deleted bool             `json:"deleted,omitempty"`
	Folder  string           `json:"folder"` // the data folder with its bytes
	// Machine: a machine made it and a machine replaced or deleted it, so it gives way first.
	Machine bool `json:"machine,omitempty"`
	// Short: it lived less than dataShortLivedMs, and gives way to the next such version.
	Short bool `json:"short,omitempty"`
	// Age is what the trash's own clock said.
	Age int64 `json:"age"`
}

// trashAge is the trash's own clock: the time that this device saw pass, a day at most for one look. So a clock that jumps
// ahead does not empty the trash.
type trashAge struct {
	Seen int64 `json:"seen"`
	Age  int64 `json:"age"`
}

func (s *Store) age() (int64, error) {
	a, ok, err := load[trashAge](s, general, "age")
	if err != nil {
		return 0, err
	}
	now := s.now()
	if ok {
		a.Age += min(max(now-a.Seen, 0), contract.DataShortLivedMs)
	}
	a.Seen = now
	return a.Age, s.save(general, map[string]any{"age": a})
}

// discard puts a version into the trash. A step that is done again after a crash puts it there again, under the same id.
func (s *Store) discard(f *folder, old contract.DataSet, deleted, byMachine bool) error {
	s.ledger.Lock()
	defer s.ledger.Unlock()
	age, err := s.age()
	if err != nil {
		return err
	}
	id := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%d\x00%s", old.SpaceID, old.Path, old.Version, old.ManifestID))
	t := Trashed{ID: hex.EncodeToString(id[:16]), Set: old, At: s.now(), Deleted: deleted, Folder: f.path, Age: age,
		Machine: byMachine && s.o.Kind(old.Home) == contract.DeviceMachine}
	// A clock that was set back makes no version short-lived.
	lived := t.At - old.ChangedAt
	t.Short = lived >= 0 && lived < contract.DataShortLivedMs
	rows, err := loadAll[Trashed](s, inTrash)
	if err != nil {
		return err
	}
	save := map[string]any{}
	for id, r := range rows {
		// What a person made this morning does not go for what a machine made since.
		if !t.Short || !r.Short || r.Set.SpaceID != old.SpaceID || r.Set.Path != old.Path || r.Set.Home != old.Home {
			continue
		}
		if s.fleeting(r, old) {
			save[id] = nil // its bytes go with the next Tidy
			continue
		}
		r.Short = false
		save[id] = r
	}
	save[t.ID] = t
	return s.save(inTrash, save)
}

// fleeting reports whether all that a version had and the one after it, next, has not was itself less than a day old. A pack
// has a new version whenever one of its files changes, and a rename makes one too: how long a version lived says nothing about
// its files then.
func (s *Store) fleeting(r Trashed, next contract.DataSet) bool {
	for c, err := range s.changes(&r.Set, &next) {
		if err != nil || c.old != nil && !c.kept() && r.At-c.old.MtimeMs >= contract.DataShortLivedMs {
			return false
		}
	}
	return true
}

// Past implements contract.DataKeeper.
func (s *Store) Past(ctx context.Context, old contract.DataSet, deleted bool) error {
	sp, err := s.lookSpace(old.SpaceID)
	if err != nil {
		return err
	}
	defer sp.Close()
	return s.toTrash(ctx, sp.f, old, deleted, s.o.Role == contract.DeviceMachine)
}

// named ends the protection of bytes that were kept a moment ago: something else names them now, or nothing needs to.
func (s *Store) named(set *contract.DataSet) error {
	for f, err := range s.files(set) {
		if err != nil {
			return err
		}
		s.mu.Lock()
		delete(s.fresh, mark(f.ContentID()))
		s.mu.Unlock()
	}
	return nil
}

// toTrash is discard for a version of which something was kept. Else there is nothing to wait for.
func (s *Store) toTrash(ctx context.Context, f *folder, old contract.DataSet, deleted, byMachine bool) error {
	if err := s.named(&old); err != nil {
		return err
	}
	for file, err := range s.files(&old) {
		if err != nil {
			return err
		}
		if ok, err := s.have(ctx, f, file); err != nil {
			return err
		} else if ok {
			return s.discard(f, old, deleted, byMachine)
		}
	}
	return nil
}

// Trash lists the versions in the trash, the newest first.
func (s *Store) Trash() ([]Trashed, error) {
	rows, err := loadAll[Trashed](s, inTrash)
	out := make([]Trashed, 0, len(rows))
	for _, t := range rows {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b Trashed) int { return cmp.Or(cmp.Compare(b.At, a.At), cmp.Compare(a.ID, b.ID)) })
	return out, err
}

// giver is a version that can give its room back: one in the trash, or one on its way that nobody brings now.
type giver struct {
	set       contract.DataSet
	folder    string
	order     int
	key       string // of its row
	age, when int64  // the oldest goes first
}

// The order in which they give way.
const (
	byMachines = iota // a machine made it and a machine replaced or deleted it
	onTheWay          // it can come again
	byOthers
)

// bin is all that names kept bytes, for one look under Store.ledger.
type bin struct {
	s *Store
	// names counts the givers that name some bytes, by their mark, and has a bit set for bytes that a version here needs, and
	// one for those that a step or a look needs. waits has the bytes of the versions on their way, by the folder of their
	// partial files.
	names     map[uint64]int32
	waits     map[string]map[uint64]struct{}
	manifests map[string]struct{}
	held      []contract.DataSet
	heldBytes int64 // of held, the same bytes once
	givers    []giver
	over      []string // rows of the trash whose time is over
}

const (
	isHere = 1 << 29
	inUse  = 1 << 30
)

// look finds out what every kept byte is there for. An error means that nothing may be removed.
func (s *Store) look(ctx context.Context) (*bin, error) {
	b := &bin{s: s, names: map[uint64]int32{}, waits: map[string]map[uint64]struct{}{}, manifests: map[string]struct{}{}}
	// A version goes from being on its way over a step to being here, also while this looks: read in that order, one of the three
	// has it.
	ways, err := loadAll[coming](s, onItsWay)
	if err != nil {
		return nil, err
	}
	for key, w := range ways {
		s.mu.Lock()
		open := s.sinks[key] != nil
		s.mu.Unlock()
		ids := map[uint64]struct{}{}
		b.waits[(&folder{path: w.Folder}).coming(key)] = ids
		if err := b.each(ctx, w.Set, func(m uint64, _ contract.DataFile) {
			if ids[m] = struct{}{}; open {
				b.names[m] |= inUse
			}
		}); err != nil {
			return nil, err
		}
		if !open {
			b.givers = append(b.givers, giver{set: w.Set, folder: w.Folder, order: onTheWay, key: key, when: w.At})
		}
	}
	steps, err := s.o.Records.Steps()
	if err != nil {
		return nil, err
	}
	for _, st := range steps {
		if err := b.each(ctx, st.Set, func(m uint64, _ contract.DataFile) { b.names[m] |= inUse }); err != nil {
			return nil, err
		}
	}
	b.held = slices.Collect(s.o.Records.Held())
	for _, set := range b.held {
		if err := b.each(ctx, set, func(m uint64, f contract.DataFile) {
			if b.names[m]&isHere == 0 {
				b.heldBytes += f.Size
			}
			b.names[m] |= isHere
		}); err != nil {
			return nil, err
		}
	}
	// What was kept or saved a moment ago is on its way into the records, also when a giver names it now.
	s.mu.Lock()
	for m, since := range s.fresh {
		if b.names[m] != 0 || s.now()-since > contract.DataShortLivedMs {
			delete(s.fresh, m)
		} else {
			b.names[m] = inUse
		}
	}
	for id, since := range s.texts {
		if _, named := b.manifests[id]; named || s.now()-since > contract.DataShortLivedMs {
			delete(s.texts, id)
		} else {
			b.manifests[id] = struct{}{}
		}
	}
	s.mu.Unlock()
	age, err := s.age()
	if err != nil {
		return nil, err
	}
	rows, err := loadAll[Trashed](s, inTrash)
	if err != nil {
		return nil, err
	}
	for id, t := range rows {
		if age-t.Age >= s.o.Retention().Milliseconds() {
			b.over = append(b.over, id)
			continue
		}
		order := byOthers
		if t.Machine {
			order = byMachines
		}
		b.givers = append(b.givers, giver{set: t.Set, folder: t.Folder, order: order, key: id, age: t.Age, when: t.At})
	}
	for _, g := range b.givers {
		if err := b.put(ctx, g); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(b.givers, func(x, y giver) int {
		return cmp.Or(cmp.Compare(x.order, y.order), cmp.Compare(x.age, y.age), cmp.Compare(x.when, y.when), cmp.Compare(x.key, y.key))
	})
	return b, nil
}

// each calls fn for the files of a version that have bytes. A manifest that is gone names nothing.
func (b *bin) each(ctx context.Context, set contract.DataSet, fn func(m uint64, f contract.DataFile)) error {
	b.manifests[set.ManifestID] = struct{}{}
	for f, err := range b.s.files(&set) {
		if contract.IsCode(err, contract.CodeNotFound) {
			return nil
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return err
		}
		if f.Size > 0 {
			fn(mark(f.ContentID()), f)
		}
	}
	return nil
}

func (b *bin) put(ctx context.Context, g giver) error {
	return b.each(ctx, g.set, func(m uint64, _ contract.DataFile) { b.names[m]++ })
}

// weigh takes the givers of a disk out of b one by one, and returns them with the room that each would give back after the ones
// before it.
func (b *bin) weigh(f *folder) (out []giver, gains []int64, err error) {
	for _, g := range b.givers {
		if g.folder != f.path {
			continue
		}
		gain := int64(0)
		add := func(p string) {
			if st, err := lstat(p); err == nil && st.Nlink == 1 { // else a file of a space has it too
				gain += st.Blocks * 512
			}
		}
		if err := b.each(context.Background(), g.set, func(m uint64, file contract.DataFile) {
			if b.names[m]--; b.names[m] == 0 {
				add(f.kept(file.ContentID()))
			}
		}); err != nil {
			return nil, nil, err
		}
		if g.order == onTheWay {
			half, _ := os.ReadDir(f.coming(g.key))
			for _, e := range half {
				add(filepath.Join(f.coming(g.key), e.Name()))
			}
		}
		out, gains = append(out, g), append(gains, gain)
	}
	return out, gains, nil
}

// want is room that a version on its way lacks.
type want struct {
	f     *folder
	key   string
	bytes int64
}

// clean removes what nothing names any more and what the trash has to give up (data.md §5.6): a version whose time is over;
// of what a machine made and replaced, the oldest, while the trash is too big or somebody needs the room; and while the disk is
// below its reserve, half of a version that nobody brings now, then the rest of the trash, the oldest first. A file or a disk
// that takes no change stops nothing else. The caller holds s.ledger.
func (s *Store) clean(ctx context.Context, w *want) error {
	b, err := s.look(ctx)
	if err != nil {
		return err
	}
	if err := s.dropRows(b.over); err != nil {
		return err
	}
	folders, err := s.knownFolders()
	errs := []error{err}
	for _, f := range folders {
		errs = append(errs, s.cleanFolder(ctx, f, b, w))
	}
	return errors.Join(append(errs, s.sweepManifests(b))...)
}

func (s *Store) cleanFolder(ctx context.Context, f *folder, b *bin, w *want) error {
	errs := []error{s.sweep(f, b)}
	rows, gains, err := b.weigh(f)
	if err != nil {
		return err
	}
	free, total, err := s.disk(f.path)
	if err != nil {
		return err
	}
	key, need := "", int64(0)
	if w != nil && s.oneDisk(w.f, f.path) {
		key, need = w.key, w.bytes
	}
	spare, err := s.spare(f, key)
	if err != nil {
		return err
	}
	trash, machines := int64(0), int64(0)
	for i, g := range gains {
		if rows[i].order != onTheWay {
			trash += g
		}
		if rows[i].order == byMachines {
			machines += g
		}
	}
	below := contract.DiskReserve(total) - free
	lack := need - spare
	if lack > machines {
		lack = 0 // it would not be enough
	}
	first := max(lack, below, trash-(free+trash)/100*contract.MachineSpaceMaxPercent)
	given, n := int64(0), 0 // the first n rows go; one behind the last that gives room back stays
	for i, g := range rows {
		if given >= below && (g.order != byMachines || given >= first) {
			break
		}
		if given += gains[i]; gains[i] > 0 {
			n = i + 1
		}
	}
	for _, g := range rows[n:] {
		if err := b.put(ctx, g); err != nil {
			return err
		}
	}
	if n > 0 {
		var trashed []string
		ways := map[string]any{}
		for _, g := range rows[:n] {
			if g.order == onTheWay {
				ways[g.key] = nil
				delete(b.waits, f.coming(g.key))
			} else {
				trashed = append(trashed, g.key)
			}
		}
		if err := errors.Join(s.dropRows(trashed), s.save(onItsWay, ways)); err != nil {
			return err
		}
		errs = append(errs, s.sweep(f, b))
	}
	return errors.Join(append(errs, s.unkeep(ctx, f, b))...)
}

// unkeep gives up clones of files that are in place, the biggest first, until the disk has the room for the bytes of all that stay
// (affords): programs that write over those files would fill it. The clone of a file that a program wrote over already has taken
// its room, and is often the only copy of what was there: it stays.
func (s *Store) unkeep(ctx context.Context, f *folder, b *bin) error {
	if f.by != byClone {
		return nil
	}
	free, total, err := s.disk(f.path)
	if err != nil {
		return err
	}
	room, twice := free-contract.DiskReserve(total), b.heldBytes
	var errs []error
	if twice > room { // else nobody has to look at each file
		type clone struct {
			size int64
			path string
		}
		var clones []clone
		twice = 0
		seen := map[uint64]bool{}
		for _, set := range b.held {
			sp, err := s.lookSpace(set.SpaceID)
			if err != nil {
				continue // its folder is away, and nobody writes to it
			}
			errs = append(errs, b.each(ctx, set, func(m uint64, file contract.DataFile) {
				p := f.kept(file.ContentID())
				if file.Size == 0 || seen[m] || !exists(p) {
					return
				}
				if st, err := sp.dir.Stat(set.FilePath(file.Path)); err == nil && (st.Size != file.Size || msOf(st.MtimeNs) != file.MtimeMs) {
					return
				}
				seen[m] = true
				if twice += file.Size; b.names[m] == isHere {
					clones = append(clones, clone{file.Size, p})
				}
			}))
			sp.Close()
		}
		slices.SortFunc(clones, func(a, b clone) int { return cmp.Compare(b.size, a.size) })
		for _, c := range clones {
			if twice <= room {
				break
			}
			if err := s.do("remove", c.path, func() error { return os.Remove(c.path) }); err != nil {
				errs = append(errs, err)
				continue
			}
			twice -= c.size
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.twice[f.path] = twice
	return errors.Join(errs...)
}

func (s *Store) dropRows(ids []string) error {
	gone := map[string]any{}
	for _, id := range ids {
		gone[id] = nil
	}
	return s.save(inTrash, gone)
}

// sweep removes the bytes in a data folder that nothing in b names. What is in there under another name than Lunafold's stays.
func (s *Store) sweep(f *folder, b *bin) error {
	var errs []error
	remove := func(p string) {
		if err := s.do("remove", p, func() error { return os.RemoveAll(p) }); err != nil {
			errs = append(errs, err)
		}
	}
	// among goes through the folders in dir that are named by n letters.
	among := func(dir string, n int, fn func(p string, files []os.DirEntry)) {
		dirs, err := os.ReadDir(filepath.Join(f.path, dir))
		errs = append(errs, err)
		for _, d := range dirs { // macOS writes ._ files beside where a disk has no place for attributes
			if p := filepath.Join(f.path, dir, d.Name()); d.IsDir() && len(d.Name()) == n {
				files, err := os.ReadDir(p)
				if err == nil {
					fn(p, files)
				} else if !errors.Is(err, os.ErrNotExist) { // a version that is whole now takes its folder away
					errs = append(errs, err)
				}
			}
		}
	}
	among("partial", 32, func(p string, files []os.DirEntry) {
		ids, waits := b.waits[p]
		if !waits {
			remove(p)
			return
		}
		for _, e := range files {
			if len(e.Name()) != 64 {
				continue
			}
			if _, ok := ids[mark(e.Name())]; !ok {
				remove(filepath.Join(p, e.Name()))
			}
		}
	})
	among("keep", 2, func(p string, files []os.DirEntry) {
		for _, e := range files {
			if len(e.Name()) == 64 && b.names[mark(e.Name())] == 0 {
				remove(filepath.Join(p, e.Name()))
			}
		}
	})
	return errors.Join(errs...)
}

// sweepManifests removes the manifests that nothing names: a pack that changes every few minutes leaves one each time, and one
// of a million files has a hundred megabytes.
func (s *Store) sweepManifests(b *bin) error {
	entries, err := os.ReadDir(s.manifests)
	errs := []error{err}
	for _, e := range entries {
		if _, needed := b.manifests[e.Name()]; needed || len(e.Name()) != 64 { // else it is being written
			continue
		}
		p := s.manifest(e.Name())
		errs = append(errs, s.do("remove", p, func() error { return os.Remove(p) }))
	}
	return errors.Join(errs...)
}

// Tidy ends the steps that a crash or a missing disk left open, and keeps the trash to its time and its size.
func (s *Store) Tidy(ctx context.Context) error {
	s.placing.Lock()
	defer s.placing.Unlock()
	s.resume(ctx)
	s.ledger.Lock()
	defer s.ledger.Unlock()
	return s.clean(ctx, nil)
}

// Restore puts a version of the trash back to its path and returns where its first file is. What is there by then stays, and the
// restored file gets the name of a conflict copy. The records hear nothing of it: what came back is new, as if a program had
// written it. not_found when bytes are gone, or a program that held a file wrote into them: the other files came back, if there
// are any.
func (s *Store) Restore(ctx context.Context, id string) (path string, err error) {
	defer full(&err)
	s.placing.Lock()
	defer s.placing.Unlock()
	s.resume(ctx)
	t, ok, err := load[Trashed](s, inTrash, id)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", contract.NewError(contract.CodeNotFound, "this version is not in the trash")
	}
	sp, err := s.space(t.Set.SpaceID)
	if err != nil {
		return "", err
	}
	defer sp.Close()
	if sp.f.path != t.Folder {
		return "", contract.NewError(contract.CodeUnavailable, "the version is on another disk")
	}
	r, gone := s.newRun(sp, nil), false
	for f, err := range s.files(&t.Set) {
		if err != nil {
			return "", err
		}
		p := t.Set.FilePath(f.Path)
		cur, err := sp.dir.Stat(p)
		taken := cur != none || contract.IsCode(err, contract.CodeConflict) // a folder, or a link
		if contract.IsCode(err, contract.CodeParentNotDir) {
			gone = true // a file has the name of its folder
			continue
		}
		if err != nil && !taken {
			return "", err
		}
		if cur != none {
			if got, err := r.content(ctx, p, cur, nil, f.Size); err != nil {
				return "", err
			} else if got == f.ContentID() {
				path = cmp.Or(path, p)
				continue
			}
		}
		if taken {
			p = s.asideName(sp, p)
		}
		if f.Size > 0 {
			ok, err := s.verify(ctx, sp.f, f.ContentID())
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
			if !ok {
				gone = true
				continue
			}
		}
		path = cmp.Or(path, p)
		r.jobs = append(r.jobs, job{path: p, id: f.ContentID(), size: f.Size, mtimeMs: f.MtimeMs, exec: f.Exec})
	}
	if r.databases(ctx) {
		return "", errLocked()
	}
	if err := r.stage(ctx); err != nil {
		return "", errors.Join(err, s.unstage(sp.f, sp.id))
	}
	if err := r.takeOut(); err != nil {
		return "", err
	}
	if err := r.putIn(); err != nil {
		return "", err
	}
	if err := errors.Join(r.settle(), s.unstage(sp.f, sp.id)); err != nil {
		return "", err
	}
	if gone {
		return path, contract.NewError(contract.CodeNotFound, "bytes of this version are gone")
	}
	return path, s.dropRows([]string{id})
}
