package agentstate

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// The whole files of the setup of the other computers on this one (state.md §13.7): what they changed is written, what
// they deleted is removed, and a copy of this computer's own is kept before.

// deviceLists holds the generated lists, those of each computer in a folder with its id (D-880).
const deviceLists = "config/devices/"

// generatedPath reports whether only a generator writes lp.
func generatedPath(lp string) bool { return generatedPaths[lp] || strings.HasPrefix(lp, deviceLists) }

// listPath is where this computer's generated list lp is stored: in a folder of its own, or at lp at an older router.
func (s *Sync) listPath(lp string) string {
	if !s.merge.lists || s.merge.noLists || s.id == "" {
		return lp
	}
	return deviceLists + s.id + "/" + path.Base(lp)
}

// listStored reports whether the list that this computer committed last at p needs no other commit. One path for all
// computers has another's by now. A list of its own that is gone goes up again: beside an older computer, which takes it
// out at each of its passes, once in configLostResendHours.
func (s *Sync) listStored(p string) bool {
	_, stored := s.remote[p]
	return stored || !strings.HasPrefix(p, deviceLists) || s.merge.older != nil && s.clock.Now().Before(s.merge.listsAgain[p])
}

// listSent notes that this computer's list at p was committed.
func (s *Sync) listSent(p string) {
	note(&s.merge.listsAgain, p, s.clock.Now().Add(contract.ConfigLostResendHours*time.Hour))
}

// SystemJunk are the files that nobody made: a file manager leaves them in every folder that somebody opens, and a write
// that was cut its temp file.
func SystemJunk(name string) bool {
	return name == ".DS_Store" || name == "Thumbs.db" || name == "desktop.ini" || strings.HasPrefix(name, "._") || lfsync.IsTemp(name)
}

// syncSetup is the pass of a laptop over the config class: it sends what changed here, removes what the others deleted and
// writes what they changed. With first it writes at most the first group of that.
func (s *Sync) syncSetup(ctx context.Context, files []contract.StateFile, first bool) error {
	on, err := s.setupMerges(ctx)
	if err != nil {
		return err // nobody can tell yet whether an older computer is at work
	}
	if s.setupMerger() == nil || !on && !s.merge.lists || s.id == "" && s.deps.Router != nil {
		return s.uploadConfig(ctx, files)
	}
	s.merge.paths = nil
	for _, f := range files {
		if f.DevicePath != "" && !inConfigTree(f.LogicalPath) {
			s.merge.paths = append(s.merge.paths, f.LogicalPath)
		}
	}
	if on {
		if s.away() {
			return nil
		}
		if err := s.beforeMerge(ctx, files); err != nil {
			return err
		}
	}
	err = s.uploadConfig(ctx, files)
	if ctx.Err() != nil {
		return errors.Join(err, ctxError(ctx))
	}
	errs := []error{err}
	if on {
		errs = append(errs, s.removeDeleted()...)
	}
	if items := s.planReceive(on); len(items) > 0 {
		_, left, rerrs := s.runBusy(ctx, items, first)
		if errs = append(errs, rerrs...); left && ctx.Err() == nil {
			s.wakeUp()
		}
	}
	if dir, err := s.configDir(); err == nil && s.st.ConfigDir == "" {
		s.st.ConfigDir, s.st.ConfigVolume, _ = strings.Cut(dir, " ")
	}
	if cannot, err := s.keptElsewhere(ctx); err == nil {
		s.older.cannot = cannot
	} else if ctx.Err() == nil {
		s.logf().Info("what the other computers keep for themselves was not read", "namespace", s.ns, "err", err)
	}
	return errors.Join(errs...)
}

// beforeMerge is what a pass has to know before it sends anything.
func (s *Sync) beforeMerge(ctx context.Context, files []contract.StateFile) error {
	t, now := &s.merge, s.clock.Now()
	if now.Sub(t.swept) >= 24*time.Hour {
		if t.swept.IsZero() {
			s.removeTemps()
		}
		t.swept, t.kept = now, nil // a copy may be among those that go
		if err := s.keptStore().Sweep(); err != nil {
			s.logf().Warn("old copies of setup files stay", "err", err)
		}
	}
	// A config dir that is another one than the records are about was put back or made again: it meets the stored setup
	// for the first time. What lies in it did not grow out of the recorded files.
	dir, err := s.configDir()
	replaced := err == nil && s.st.ConfigDir != "" && !s.sameConfigDir(dir)
	if replaced {
		maps.DeleteFunc(s.st.Files, func(lp string, _ *fileRec) bool { return inConfigDir(lp) })
		s.st.ConfigDir, s.st.ConfigVolume, _ = strings.Cut(dir, " ")
	}
	s.setupContext(ctx) // notes a first copy, before the merge makes the first record
	if replaced || s.st.FirstSetup && !t.metFirst {
		if t.deleted, err = s.deletedElsewhere(ctx); err != nil {
			return err
		}
		t.metFirst, t.quick = true, true
		s.logf().Info("this computer's setup meets the stored one for the first time", "namespace", s.ns)
	}
	if err := s.meetOld(ctx); err != nil {
		return err
	}
	s.skillsBack(files)
	return nil
}

// evict notes that the files that are gone with an emptied config dir are not deleted but away (configDeletes), and that one
// of those with parts that is there again is a new one (lookAt). That is on the disk before a file of the merge is back
// there: from then on the folder looks as if it never was empty.
func (s *Sync) evict() error {
	for lp, rec := range s.st.Files {
		if !inConfigDir(lp) || strings.HasPrefix(lp, deviceLists) || rec.DevicePath == "" {
			continue
		}
		info, err := s.peek(lp)
		if s.gone(lp) || (s.mergesFile(lp) || s.joins(lp)) && err == nil && !sameStat(info, rec, rec.DevicePath) {
			rec.DevicePath, s.emptied = "", true
		}
	}
	if !s.emptied {
		return nil
	}
	err := s.save()
	s.emptied = err != nil
	return err
}

// removeTemps removes the temp files that a cut write left in the folders of the setup. No scan of the sync goes there.
func (s *Sync) removeTemps() {
	dirs := map[string]bool{}
	for lp := range s.remote {
		if dp := ""; configPath(lp) && !generatedPath(lp) {
			if dp = s.placeShared(lp); dp != "" {
				dirs[filepath.Dir(dp)] = true
			}
		}
	}
	for dir := range dirs {
		// by a name in it, since the folder can be one of the agent's own
		_ = s.inRoots(s.devRoots(), filepath.Join(dir, "x"), func(d *lfsync.ConfinedDir, rel string) error {
			if rel = path.Dir(rel); rel == "." {
				rel = ""
			}
			return d.RemoveTemps(rel)
		})
	}
}

// deletedElsewhere are the setup files of this computer that the owner deleted on another one, with the content id they had
// last. What a laptop from before D-390 deleted is only lost (noteDeletes).
func (s *Sync) deletedElsewhere(ctx context.Context) (map[string]string, error) {
	out, cursor := map[string]string{}, ""
	owners := map[int64]bool{} // by the seq of the delete: one commit has one message
	for {
		page, err := s.deps.Storage.Deleted(ctx, s.ns, contract.DeletedOptions{Prefix: "config", Cursor: cursor})
		s.answered(err)
		if err != nil {
			return nil, err
		}
		for _, it := range page.Items {
			if _, err := s.peek(it.Path); err != nil {
				continue // not here
			}
			if _, asked := owners[it.DeletedSeq]; !asked {
				was, err := s.deps.Storage.History(ctx, s.ns, contract.HistoryOptions{Path: it.Path, Limit: 1})
				if err != nil && !contract.IsCode(err, contract.CodeNotFound) {
					return nil, err
				}
				v := was.Versions
				owners[it.DeletedSeq] = len(v) == 0 || v[0].Message != nil && *v[0].Message == setupMessage
			}
			if owners[it.DeletedSeq] {
				out[it.Path] = it.LastEntry.ContentID
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			return out, nil
		}
		cursor = *page.NextCursor
	}
}

// meetOld looks once at each file that a computer from before D-874 put over a version that this one had: an old copy
// goes, and this one's goes up again. Any other one meets this one's for the first time.
func (s *Sync) meetOld(ctx context.Context) error {
	t := &s.merge
	for lp, rec := range s.st.Files {
		e, stored := s.remote[lp]
		if !stored || !configPath(lp) || generatedPath(lp) || rec.Own != "" || rec.Version == 0 || e.Version <= rec.Version ||
			e.ContentID == rec.ContentID || !t.olds[e.DeviceID] && s.st.OldPuts[lp] != e.Version || t.again[lp] == e.Version {
			continue
		}
		old, err := s.oldCopy(ctx, e, rec.Version)
		if err != nil {
			return err
		}
		if old {
			note(&t.again, lp, e.Version)
		} else {
			delete(s.st.Files, lp)
		}
	}
	return nil
}

// oldCopy reports whether e, which such a computer put over the version had, has nothing that this one should take. Of a
// file that is one value the older of the two goes. One that merges is an old copy only when it was merged before: a
// laptop commits with setupMessage over the version that it looked at, while the older one puts its file over any other.
func (s *Sync) oldCopy(ctx context.Context, e contract.Entry, had int64) (bool, error) {
	if s.mergeSpec(e.Path) == nil {
		was, err := s.deps.Storage.EntryAt(ctx, s.ns, e.Path, had)
		if contract.IsCode(err, contract.CodeNotFound) {
			return false, nil
		}
		return err == nil && e.MtimeMs <= was.MtimeMs, err
	}
	page, err := s.deps.Storage.History(ctx, s.ns, contract.HistoryOptions{Path: e.Path, BeforeSeq: e.Version, Limit: contract.HistoryPageMax})
	if err != nil && !contract.IsCode(err, contract.CodeNotFound) {
		return false, err
	}
	merged := false // the version after it
	for _, v := range page.Versions {
		if merged && v.Entry != nil && v.Entry.ContentID == e.ContentID {
			return true, nil
		}
		merged = v.Message != nil && *v.Message == setupMessage
	}
	return false, nil
}

// skillsBack makes a skill whole again that another computer deleted while this one changed it: the change stays, so
// every file of it goes up again (D-876).
func (s *Sync) skillsBack(files []contract.StateFile) {
	const skills = "config/skills/"
	skillOf := func(lp string) string {
		name, _, in := strings.Cut(strings.TrimPrefix(lp, skills), "/")
		if !in || !strings.HasPrefix(lp, skills) {
			return ""
		}
		return name
	}
	gone := map[string][]string{} // the files deleted elsewhere, by skill
	for lp, rec := range s.st.Files {
		if name := skillOf(lp); name != "" && rec.Version == 0 && rec.Own == "" && rec.DevicePath != "" {
			if _, stored := s.remote[lp]; !stored {
				gone[name] = append(gone[name], lp)
			}
		}
	}
	for name := range gone {
		if _, whole := s.remote[skills+name+"/SKILL.md"]; whole {
			delete(gone, name) // the skill is there: file by file
		}
	}
	if len(gone) == 0 {
		return
	}
	back := map[string]bool{}
	for lp, e := range s.remote {
		if name := skillOf(lp); gone[name] != nil && isContent(e) {
			back[name] = true // another computer kept a part of it
		}
	}
	for _, f := range files {
		if name := skillOf(f.LogicalPath); gone[name] != nil && !back[name] && f.DevicePath != "" && f.Skip == "" {
			back[name] = s.changedHere(f)
		}
	}
	for name := range back {
		if back[name] {
			for _, lp := range gone[name] {
				delete(s.st.Files, lp)
			}
		}
	}
}

// changedHere reports whether the content of f is another one than its record says.
func (s *Sync) changedHere(f contract.StateFile) bool {
	rec := s.st.Files[f.LogicalPath]
	if rec == nil {
		return true
	}
	info, err := s.devLstat(f.DevicePath)
	if err != nil || sameStat(info, rec, f.DevicePath) || !info.Mode().IsRegular() {
		return false
	}
	data, err := s.devReadFile(f.DevicePath)
	return err == nil && memContent(data).contentID() != rec.ContentID
}

// removeDeleted removes what the owner deleted on another computer and what did not change here, after a copy, and the
// folders that this leaves empty. The files of plugins stay: only their list says which are used.
func (s *Sync) removeDeleted() (errs []error) {
	m := s.setupMerger()
	for _, lp := range slices.Sorted(maps.Keys(s.st.Files)) {
		rec := s.st.Files[lp]
		if !configPath(lp) || rec.Version != 0 || rec.Own != "" || generatedPath(lp) || s.mergesFile(lp) || m.SetupPlugin(lp) {
			continue
		}
		if _, stored := s.remote[lp]; stored {
			continue
		}
		if _, _, never := pathSkip(lp); never || rec.DevicePath == "" {
			delete(s.st.Files, lp)
			continue
		}
		info, err := s.devLstat(rec.DevicePath)
		if err != nil || !sameStat(info, rec, rec.DevicePath) {
			continue // gone by itself, or changed: then it goes up again
		}
		if stays, _ := m.SetupHere(lp, rec.DevicePath); stays {
			continue
		}
		h := s.merge.failed[lp]
		if h != nil && s.clock.Now().Before(h.until) {
			continue
		}
		if err = s.keep(lp, rec.DevicePath, info, s.merge.gone[lp], true); err == nil && s.asRead(rec.DevicePath, info) {
			err = s.devRemove(rec.DevicePath)
		}
		s.noteFailed(context.Background(), lp, err)
		if err != nil {
			errs = append(errs, contract.Errorf(contract.CodeInternal, "delete %s: %v", rec.DevicePath, err))
			continue
		}
		if s.gone(lp) {
			delete(s.st.Files, lp)
			s.removeEmpty(lp, rec.DevicePath)
		}
	}
	return errs
}

// removeEmpty removes the folders of a tree that are empty now that the file lp at dp is gone.
func (s *Sync) removeEmpty(lp, dp string) {
	tree, _, ok := treeRest(lp)
	for p := path.Dir(lp); ok && len(p) > len(tree); p = path.Dir(p) {
		dp = filepath.Dir(dp)
		list, err := os.ReadDir(dp)
		if err != nil || slices.ContainsFunc(list, func(e fs.DirEntry) bool { return !SystemJunk(e.Name()) || e.IsDir() }) {
			return
		}
		for _, e := range list {
			_ = s.devRemove(filepath.Join(dp, e.Name()))
		}
		if s.onDevice(dp, func(d *lfsync.ConfinedDir, rel string) error { return d.RemoveDir(rel) }) != nil {
			return
		}
	}
}

// planReceive are the stored files that this computer has to take, the ones that a session needs first in front. Without
// all they are only the tool lists of the other computers.
func (s *Sync) planReceive(all bool) (items []*cfgItem) {
	m, t, now := s.setupMerger(), &s.merge, s.clock.Now()
	for _, lp := range receiveOrder(sortedRemote(s.remote, configPath)) {
		e, list := s.remote[lp], strings.HasPrefix(lp, deviceLists)
		if !isContent(e) || !list && (!all || generatedPaths[lp] || s.mergeSpec(lp) != nil) || list && strings.HasPrefix(lp, deviceLists+s.id+"/") {
			continue
		}
		rec := s.st.Files[lp]
		here := rec != nil && rec.DevicePath != "" && rec.Own == "" && rec.ContentID == e.ContentID
		if here && !list && (rec.Exec == e.Exec || !inConfigTree(lp)) {
			continue // here, or gone a moment ago: then the wait for its delete runs
		}
		dp := s.placeShared(lp)
		if dp == "" {
			continue
		}
		if _, skip := entrySkip(e); skip || s.st.Skipped[lp] != nil || t.left[lp] == e.ContentID {
			note(&t.left, lp, e.ContentID)
			continue
		}
		if stays, _ := m.SetupHere(lp, dp); stays && !list {
			note(&t.left, lp, "")
			continue
		}
		if h := t.failed[lp]; h != nil && now.Before(h.until) || t.again[lp] == e.Version && rec != nil && rec.DevicePath != "" {
			continue // it failed, or this computer's own goes over it
		}
		info, err := s.devLstat(dp)
		it := &cfgItem{e: e, dp: dp}
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case unsafePath(err): // such as a name that Windows cannot hold: it stays on the others, and nothing waits for it
			note(&t.left, lp, "")
			continue
		case err != nil || info.IsDir():
			continue // it cannot be looked at, or a folder is in its place
		case here && list && sameStat(info, rec, dp):
			continue
		case rec != nil && sameStat(info, rec, dp) || list:
			it.was = info
		case rec != nil:
			continue // it changed since this pass looked: the next one decides
		case e.Kind == contract.EntryFile && info.Mode().IsRegular() && info.Size() == e.Size:
			it.adopt, it.only = true, true
		case e.Kind == contract.EntrySymlink && info.Mode()&os.ModeSymlink != 0:
			it.adopt, it.only, it.target = true, true, s.tok.DetokenizeString(e.Target)
		default:
			continue // a file that this computer did not send yet
		}
		delete(t.left, lp)
		items = append(items, it)
	}
	return s.oneSpelling(items)
}

// receiveOrder puts the files outside the trees first, then what names each skill, then the rest, each in path order.
func receiveOrder(paths []string) []string {
	rank := func(lp string) int {
		switch {
		case !inConfigTree(lp):
			return 0
		case strings.HasSuffix(lp, "/SKILL.md"):
			return 1
		}
		return 2
	}
	slices.SortStableFunc(paths, func(a, b string) int { return rank(a) - rank(b) })
	return paths
}

// oneSpelling leaves out the items whose name another file or folder has here in other letters, on a disk that takes both
// for one: that disk can hold only one of them. A file that is here already goes first.
func (s *Sync) oneSpelling(items []*cfgItem) []*cfgItem {
	if len(items) == 0 || !foldsNames(filepath.Dir(s.placeShared("config/settings.json"))) {
		return items
	}
	spelled := map[string]string{}
	take := func(lp string) bool {
		var parts []string
		for p := lp; p != "."; p = path.Dir(p) {
			if q, ok := spelled[strings.ToLower(p)]; ok && q != p {
				return false
			}
			parts = append(parts, p)
		}
		for _, p := range parts {
			spelled[strings.ToLower(p)] = p
		}
		return true
	}
	for _, lp := range slices.Sorted(maps.Keys(s.st.Files)) {
		if configPath(lp) && s.st.Files[lp].DevicePath != "" {
			take(lp)
		}
	}
	return slices.DeleteFunc(items, func(it *cfgItem) bool {
		if take(it.e.Path) {
			return false
		}
		note(&s.merge.left, it.e.Path, it.e.ContentID)
		return true
	})
}

// foldsNames reports whether the disk of dir finds it under a name in other letters too.
func foldsNames(dir string) bool {
	other := strings.ToUpper(filepath.Base(dir))
	if other == filepath.Base(dir) {
		other = strings.ToLower(other)
	}
	a, err := os.Stat(dir)
	b, berr := os.Stat(filepath.Join(filepath.Dir(dir), other))
	return err == nil && berr == nil && os.SameFile(a, b)
}

// receiveGroup writes fetched files on a laptop, each after a copy of what is there, unless that changed since the plan. The
// lock is released meanwhile.
func (s *Sync) receiveGroup(ctx context.Context, group []*cfgItem) (errs []error) {
	roots := s.devRoots()
	for step := range slices.Chunk(group, contract.SetupWritesTogether) {
		if ctx.Err() != nil {
			return errs
		}
		var ready []*cfgItem
		for _, it := range step {
			s.answered(it.err)
			if s.readyToWrite(it) {
				ready = append(ready, it)
			}
		}
		s.unlocked(func() {
			var wg sync.WaitGroup
			for _, it := range ready {
				wg.Go(func() { it.err = s.writeItem(roots, it) })
			}
			wg.Wait()
		})
		for _, it := range step {
			it.blobs = nil
			if it.err == nil && it.wrote {
				s.recordReceived(it)
			}
			if it.noLink {
				note(&s.merge.left, it.e.Path, it.e.ContentID) // the others keep it, and nothing here waits for it
			}
			if s.noteFailed(ctx, it.e.Path, it.err); it.err != nil && !unsafePath(it.err) {
				errs = append(errs, it.err)
			}
		}
	}
	return errs
}

// readyToWrite reports whether it is written now; the copy of what it replaces is on the disk then.
func (s *Sync) readyToWrite(it *cfgItem) bool {
	lp := it.e.Path
	if cur, ok := s.remote[lp]; !ok || cur.ContentID != it.e.ContentID || it.err != nil {
		return false
	}
	if it.mach {
		note(&s.merge.left, lp, it.e.ContentID) // a Mac program that an older version stored
		return false
	}
	rec := s.st.Files[lp]
	same := rec != nil && rec.Own == "" && rec.ContentID == it.e.ContentID // only its right to run changes
	if it.was != nil && !same && !s.setupMerger().SetupPlugin(lp) && !generatedPath(lp) {
		if it.err = s.keep(lp, it.dp, it.was, it.e.DeviceName, false); it.err != nil {
			return false
		}
	}
	return true
}

// writeItem writes it with the lock released.
func (s *Sync) writeItem(roots []string, it *cfgItem) error {
	return s.writeInRoots(roots, it.dp, func(d *lfsync.ConfinedDir, rel string) error {
		now, err := d.Lstat(rel)
		if it.was == nil && !errors.Is(err, fs.ErrNotExist) || it.was != nil && (err != nil || !now.ModTime().Equal(it.was.ModTime()) || now.Size() != it.was.Size()) {
			return nil // it changed since the plan: the next pass decides
		}
		ok := true
		if it.e.Kind == contract.EntrySymlink {
			if err = d.WriteSymlink(rel, s.tok.DetokenizeString(it.e.Target)); lfsync.NoLink(err) {
				it.noLink = true
				return nil
			}
		} else {
			var data []byte
			for _, c := range it.e.Chunks {
				data = append(data, it.blobs[c.SHA256]...)
			}
			if int64(len(data)) != it.e.Size {
				return contract.Errorf(contract.CodeDigestMismatch, "download %s: %d bytes, want %d", it.e.Path, len(data), it.e.Size)
			}
			ok, err = d.WriteFileOver(rel, data, it.e.Exec, it.was)
		}
		if err != nil && !unsafePath(err) {
			err = contract.Errorf(contract.CodeInternal, "materialize %s: %v", it.dp, err)
		}
		if err != nil || !ok {
			return err
		}
		it.wrote = true
		it.now, err = d.Lstat(rel)
		return err
	})
}

// recordReceived records it as this computer's copy of the stored version.
func (s *Sync) recordReceived(it *cfgItem) {
	lp := it.e.Path
	s.st.Files[lp] = &fileRec{DevicePath: it.dp, Version: it.e.Version, ContentID: it.e.ContentID, LocalSize: it.now.Size(),
		LocalMtime: it.now.ModTime().UnixNano(), LocalCtime: lfsync.Ctime(it.now), Exec: it.e.Exec}
	if s.merge.clashed[lp] {
		delete(s.merge.clashed, lp)
		s.noteClash(lp, it.e.DeviceName, nil)
	}
}

// noteFailed notes how the write of the file lp ended: after a failure it is not tried again at once.
func (s *Sync) noteFailed(ctx context.Context, lp string, err error) {
	if err == nil {
		delete(s.merge.failed, lp)
		return
	}
	h := s.merge.failed[lp]
	if h == nil {
		h = &hold{}
		note(&s.merge.failed, lp, h)
	}
	h.end(ctx, s.clock.Now(), err)
}

// staysAway reports whether this computer does not take the stored setup file lp.
func (s *Sync) staysAway(lp string) bool {
	_, left := s.merge.left[lp]
	return left
}

// unionPut is the put of the one list with the tools of all computers, for a device that reads no other (D-880); nil when
// the stored one says the same. own is this computer's list.
func (s *Sync) unionPut(ctx context.Context, own []byte) (*put, error) {
	const union = "tooling/manifest.json"
	lists := [][]byte{own}
	for _, lp := range sortedRemote(s.remote, func(p string) bool {
		return strings.HasPrefix(p, deviceLists) && path.Base(p) == path.Base(union) && !strings.HasPrefix(p, deviceLists+s.id+"/")
	}) {
		text, err := s.storedText(ctx, s.remote[lp])
		if err != nil {
			return nil, err
		}
		lists = append(lists, text)
	}
	data, err := s.setupMerger().AllTools(lists)
	if err != nil {
		return nil, err
	}
	sum, err := listSum(union, data)
	if _, stored := s.remote[union]; err != nil || stored && s.st.UnionHash == sum {
		return nil, err
	}
	c := memContent(data)
	return &put{change: putContent(union, s.listBase(union), c, s.clock.Now().UnixMilli()), content: c,
		done: func(*contract.Entry) { s.st.UnionHash = sum }}, nil
}

// listSum is the hash of a generated list without the time it was made.
func listSum(lp string, data []byte) (string, error) {
	var list map[string]json.RawMessage
	err := json.Unmarshal(data, &list)
	delete(list, "generatedAt")
	var key []byte
	if err == nil {
		key, err = json.Marshal(list)
	}
	if err != nil {
		return "", contract.Errorf(contract.CodeInternal, "%s: %v", lp, err)
	}
	return contract.SHA256Hex(key), nil
}
