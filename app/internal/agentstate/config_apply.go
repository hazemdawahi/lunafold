package agentstate

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// The config materialization on the machine (state.md §13.5, §13.6; D-137, D-138, D-140). It holds
// the lock only for short steps: it plans under the lock, hashes local files and fetches blobs with
// the lock released, and takes it again to write one group of files. One runs at a time (cfgBusy).

// cfgSaveEvery is how often a running config materialization saves its records.
const cfgSaveEvery = 5 * time.Second

// adoptStepBytes bounds what one adoption step hashes with the lock released.
const adoptStepBytes = 4 * contract.BlobBatchMaxBytes

// cfgItem is one stored config entry a pass has to bring to this device.
type cfgItem struct {
	e  contract.Entry // a copy: s.remote may change while the lock is released
	dp string
	// adopt: a file of the entry's size, or a symlink, is there without a matching record; it is
	// hashed (or its target read, to equal target) before anything is fetched.
	adopt  bool
	target string
	// On a laptop: only an equal file is taken, and what was there when the plan was made (nil: nothing).
	only bool
	was  fs.FileInfo
	// What writeItem did: it wrote the file, which is now as now says, or it found a link that this PC cannot make.
	wrote  bool
	now    fs.FileInfo
	noLink bool
	// What the step without the lock found: the local copy equals the entry (adopted, with the
	// modification time it had then), the blobs by chunk hash, a Mach-O file, or an error.
	adopted bool
	mtime   int64
	blobs   map[string][]byte
	mach    bool
	err     error
}

// applyConfig materializes the config class on the machine: what the filters skip is left out and
// removed, files that are present are kept or adopted, the rest is fetched in groups; settings.json
// and claude.json are merged into the machine's own copies; deleted entries are removed. With first
// (a handoff's Apply) it copies at most the first group and wakes the background pass for the rest.
func (s *Sync) applyConfig(ctx context.Context, first bool) error {
	items, skipped, errs := s.planConfig(configPath)
	skipped = sortSkipped(skipped)
	s.reportSkipped(skipped)
	left := false
	if len(items) > 0 {
		found, more, rerrs := s.runBusy(ctx, items, first)
		left, errs = more, append(errs, rerrs...)
		if len(found) > 0 {
			s.reportSkipped(sortSkipped(append(skipped, found...)))
		}
	}
	if ctx.Err() != nil {
		return ctxError(ctx) // the records of what was written are saved by the caller
	}
	if left {
		s.wakeUp()
	}
	for lp, rec := range s.st.Files {
		if !configPath(lp) || rec.DevicePath == "" {
			continue
		}
		if _, ok := s.remote[lp]; ok {
			continue
		}
		if err := s.devRemove(rec.DevicePath); err != nil {
			if !unsafePath(err) {
				errs = append(errs, contract.Errorf(contract.CodeInternal, "delete %s: %v", rec.DevicePath, err))
			}
			continue
		}
		delete(s.st.Files, lp)
	}
	for lp := range s.st.Skipped {
		if _, ok := s.remote[lp]; !ok {
			delete(s.st.Skipped, lp)
		}
	}
	return errors.Join(errs...)
}

// runBusy is runConfig as the one pass over the config class.
func (s *Sync) runBusy(ctx context.Context, items []*cfgItem, first bool) (found []contract.SkippedItem, left bool, errs []error) {
	s.cfgBusy, s.cfgDone = true, make(chan struct{})
	defer func() {
		s.cfgBusy = false
		close(s.cfgDone)
		s.setCfgLeft(0)
	}()
	return s.runConfig(ctx, items, first)
}

// wakeUp starts the next pass now.
func (s *Sync) wakeUp() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// applyJoined brings only the joined files up to date while a pass runs: a rule that was taken back must not wait for
// the end of a long one (state.md §14.6). The pass leaves a file alone whose stored entry changed since its plan.
func (s *Sync) applyJoined(ctx context.Context) error {
	if s.deps.Role == contract.DeviceLaptop {
		_, err := s.sendJoined(ctx)
		return err
	}
	items, _, errs := s.planConfig(s.joins)
	for _, it := range items {
		errs = append(errs, s.materializeConfig(ctx, it.e, it.dp))
	}
	return errors.Join(errs...)
}

// configOrder puts the single files (CLAUDE.md, settings.json, claude.json, the plugin JSON files,
// tooling/*) before the trees, each part in path order: the first group then holds the files a
// session depends on most.
func configOrder(paths []string) []string {
	sort.SliceStable(paths, func(i, j int) bool { return !inConfigTree(paths[i]) && inConfigTree(paths[j]) })
	return paths
}

// planConfig decides under the lock what a pass has to do with the stored config entries that want names: which to adopt
// or fetch, in plan order, and what the filters skip. It removes the copy of a skipped entry that this device wrote
// earlier.
func (s *Sync) planConfig(want func(lp string) bool) (items []*cfgItem, skipped []contract.SkippedItem, errs []error) {
	for _, lp := range configOrder(sortedRemote(s.remote, want)) {
		e := s.remote[lp]
		if !isContent(e) {
			continue
		}
		dp := s.placeShared(lp)
		if dp == "" {
			continue
		}
		skip, isSkipped := entrySkip(e)
		if sk := s.st.Skipped[lp]; !isSkipped && sk != nil {
			if sk.Reason == contract.SkipMacBinary && sk.ContentID == e.ContentID {
				size := e.Size
				skip, isSkipped = contract.SkippedItem{Path: lp, Reason: sk.Reason, Bytes: &size}, true
			} else {
				delete(s.st.Skipped, lp)
			}
		}
		if isSkipped {
			skipped = append(skipped, skip)
			if err := s.dropSkipped(lp); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		rec := s.st.Files[lp]
		info, err := s.devLstat(dp)
		switch {
		case unsafePath(err):
			continue // refused with warning unsafe_path: nothing is fetched for it
		case err == nil && rec != nil && rec.ContentID == e.ContentID && rec.DevicePath == dp && (rec.Exec == e.Exec || !inConfigTree(lp)) &&
			(!s.joins(lp) || e.Kind != contract.EntryFile || s.configBase(lp) != nil):
			continue // present and recorded, and what it was joined with is known (state.md §14.6; a stored link is not joined)
		}
		it := &cfgItem{e: e, dp: dp}
		if err == nil && !tokenizedPath(lp) {
			switch {
			case e.Kind == contract.EntryFile && info.Mode().IsRegular() && info.Size() == e.Size:
				it.adopt = true
			case e.Kind == contract.EntrySymlink && info.Mode()&os.ModeSymlink != 0:
				it.adopt, it.target = true, s.tok.DetokenizeString(e.Target)
			}
		}
		items = append(items, it)
	}
	return items, skipped, errs
}

// dropSkipped removes the copy this device wrote earlier for an entry the filters now skip.
func (s *Sync) dropSkipped(lp string) error {
	rec := s.st.Files[lp]
	if rec == nil {
		return nil
	}
	if rec.DevicePath != "" {
		if err := s.devRemove(rec.DevicePath); err != nil && !unsafePath(err) {
			return contract.Errorf(contract.CodeInternal, "delete %s: %v", rec.DevicePath, err)
		}
	}
	delete(s.st.Files, lp)
	return nil
}

// runConfig brings items to this device: first it adopts the local files that equal their entries,
// then it fetches the rest in groups, uploadConcurrency groups at a time. Each step hashes or
// fetches with the lock released and records or writes under it. With first it handles at most the
// first group. It returns the files found to be Mach-O, whether work is left for another pass, and
// the errors. When ctx ends it stops at once; the caller saves the records.
func (s *Sync) runConfig(ctx context.Context, items []*cfgItem, first bool) (found []contract.SkippedItem, left bool, errs []error) {
	if first && len(items) > contract.BlobBatchMaxCount {
		items, left = items[:contract.BlobBatchMaxCount], true
	}
	roots, st := s.devRoots(), s.deps.Storage
	todo := int64(len(items))
	s.setCfgLeft(todo)
	lastSave := s.clock.Now()
	// stepDone ends a step under the lock: progress, the periodic save, a joined file that changed meanwhile (a rule that
	// was taken back does not wait for the last step, state.md §14.6), and whether to go on.
	stepDone := func() bool {
		s.setCfgLeft(todo)
		if now := s.clock.Now(); now.Sub(lastSave) >= cfgSaveEvery {
			_ = s.save()
			lastSave = now
		}
		if seq := s.appliedSeq(); s.pull(ctx, false) == nil && s.appliedSeq() != seq {
			errs = append(errs, s.applyJoined(ctx))
		}
		return ctx.Err() == nil
	}

	var cands, rest []*cfgItem
	for _, it := range items {
		if it.adopt {
			cands = append(cands, it)
		}
	}
	for len(cands) > 0 {
		n, size := 0, int64(0)
		for n < len(cands) && n < contract.BlobBatchMaxCount && (n == 0 || size+cands[n].e.Size <= adoptStepBytes) {
			size += cands[n].e.Size
			n++
		}
		step := cands[:n]
		cands = cands[n:]
		s.unlocked(func() {
			for _, it := range step {
				if ctx.Err() != nil {
					return
				}
				it.adopted, it.mtime = sameLocal(s, roots, it)
			}
		})
		if ctx.Err() != nil {
			return found, true, errs
		}
		for _, it := range step {
			if it.adopted {
				s.recordAdopted(it)
				todo--
			}
		}
		if !stepDone() {
			return found, true, errs
		}
	}

	for _, it := range items {
		if !it.adopted && !it.only {
			rest = append(rest, it)
		}
	}
	groups := configGroups(rest)
	per := s.conc
	if first {
		// One fetch: the first group that needs blobs, with the groups before it, which need none
		// (an empty or symlinked CLAUDE.md must not stand for the single files).
		n := 0
		for n < len(groups) && len(groups[n][0].e.Chunks) == 0 {
			n++
		}
		n = min(n+1, len(groups))
		per = max(n, 1)
		if len(groups) > n {
			groups, left = groups[:n], true
		}
	}
	for g := 0; g < len(groups); g += per {
		step := groups[g:min(g+per, len(groups))]
		s.unlocked(func() {
			var wg sync.WaitGroup
			for _, group := range step {
				wg.Add(1)
				go func() {
					defer wg.Done()
					fetchConfigGroup(ctx, st, group)
				}()
			}
			wg.Wait()
		})
		if ctx.Err() != nil {
			return found, true, errs
		}
		for _, group := range step {
			if s.deps.Role == contract.DeviceLaptop {
				errs = append(errs, s.receiveGroup(ctx, group)...)
				todo -= int64(len(group))
				continue
			}
			for _, it := range group {
				if ctx.Err() != nil {
					return found, true, errs
				}
				s.answered(it.err)
				skip, err := s.writeConfigItem(ctx, it)
				if err != nil {
					errs = append(errs, err)
				}
				if skip != nil {
					found = append(found, *skip)
				}
				todo--
			}
		}
		if !stepDone() {
			return found, true, errs
		}
	}
	return found, left, errs
}

// sameLocal reports whether the local copy of an adoption candidate equals its entry: a regular
// file with the entry's content id and exec bit (and its modification time when it was hashed), or
// a symlink with the entry's target. It runs with the lock released and reads no guarded state.
func sameLocal(s *Sync, roots []string, it *cfgItem) (bool, int64) {
	if it.e.Kind == contract.EntrySymlink {
		var target string
		err := s.inRoots(roots, it.dp, func(d *lfsync.ConfinedDir, rel string) (err error) {
			target, err = d.Readlink(rel)
			return err
		})
		return err == nil && target == it.target, 0
	}
	var runs bool
	var mtime int64
	c, err := fileContent(func() (*os.File, error) {
		var f *os.File
		err := s.inRoots(roots, it.dp, func(d *lfsync.ConfinedDir, rel string) (err error) {
			f, err = d.Open(rel)
			return err
		})
		if err != nil {
			return nil, err
		}
		if info, serr := f.Stat(); serr == nil {
			runs, mtime = mayRun(info, it.e.Exec), info.ModTime().UnixNano()
		}
		return f, nil
	})
	return err == nil && c.contentID() == it.e.ContentID && runs == it.e.Exec, mtime
}

// recordAdopted records an adopted local copy, unless the stored entry changed or the file was
// touched since it was hashed (the next pass decides again).
func (s *Sync) recordAdopted(it *cfgItem) {
	if cur, ok := s.remote[it.e.Path]; !ok || cur.ContentID != it.e.ContentID {
		return
	}
	info, err := s.devLstat(it.dp)
	if err != nil || (it.e.Kind == contract.EntryFile && (info.Size() != it.e.Size || info.ModTime().UnixNano() != it.mtime)) {
		return
	}
	s.st.Files[it.e.Path] = &fileRec{DevicePath: it.dp, Version: it.e.Version, ContentID: it.e.ContentID,
		LocalSize: info.Size(), LocalMtime: info.ModTime().UnixNano(), Exec: it.e.Exec}
}

// configGroups plans the fetch steps over items, in plan order by their first item: the small files
// in groups that one batch-get answers, each bigger file by itself, and what needs no blob
// (symlinks, empty files) in groups of at most blobBatchMaxCount.
func configGroups(items []*cfgItem) [][]*cfgItem {
	pos := make(map[*cfgItem]int, len(items))
	var groups [][]*cfgItem
	var small, plain []*cfgItem
	var chunks []contract.Chunk
	for i, it := range items {
		pos[it] = i
		switch {
		case lfsync.SmallFile(&it.e):
			small = append(small, it)
			chunks = append(chunks, it.e.Chunks[0])
		case it.e.Kind == contract.EntryFile && len(it.e.Chunks) > 0:
			groups = append(groups, []*cfgItem{it})
		default:
			plain = append(plain, it)
		}
	}
	for _, idx := range lfsync.PlanBlobGroups(chunks) {
		group := make([]*cfgItem, len(idx))
		for k, i := range idx {
			group[k] = small[i]
		}
		groups = append(groups, group)
	}
	for len(plain) > 0 {
		n := min(len(plain), contract.BlobBatchMaxCount)
		groups = append(groups, plain[:n])
		plain = plain[n:]
	}
	sort.SliceStable(groups, func(a, b int) bool { return pos[groups[a][0]] < pos[groups[b][0]] })
	return groups
}

// fetchConfigGroup reads the blobs of one group, with the lock released: the small files with one
// batch-get, a bigger file chunk by chunk, its first chunk first. A file of the config trees that
// starts with a Mach-O magic is marked and not kept (state.md §13.5): for a bigger file the other
// chunks are then not fetched.
func fetchConfigGroup(ctx context.Context, st contract.Storage, group []*cfgItem) {
	var chunks []contract.Chunk
	for _, it := range group {
		switch {
		case lfsync.SmallFile(&it.e):
			chunks = append(chunks, it.e.Chunks[0])
		case it.e.Kind == contract.EntryFile && len(it.e.Chunks) > 0:
			blobs := map[string][]byte{}
			for i, c := range it.e.Chunks {
				if blobs[c.SHA256] != nil {
					continue
				}
				data, err := readChunk(ctx, st, c, it.e.Path)
				if err != nil {
					it.err, blobs = err, nil
					break
				}
				if i == 0 && inConfigTree(it.e.Path) && isMachO(data) {
					it.mach, blobs = true, nil
					break
				}
				blobs[c.SHA256] = data
			}
			it.blobs = blobs
		}
	}
	got, failed := fetchBlobs(ctx, st, chunks)
	for _, it := range group {
		if !lfsync.SmallFile(&it.e) {
			continue
		}
		c := it.e.Chunks[0]
		data, ok := got[c.SHA256]
		switch {
		case !ok && failed[c.SHA256] != nil:
			it.err = failed[c.SHA256]
		case !ok:
			it.err = blobMissing(c.SHA256)
		case inConfigTree(it.e.Path) && isMachO(data):
			it.mach = true
		default:
			it.blobs = map[string][]byte{c.SHA256: data}
		}
	}
}

// writeConfigItem writes one fetched entry under the lock, unless the stored entry changed since the
// plan (the next pass takes it). A Mach-O file is remembered by content id, so its blob is not
// fetched again, and a copy written earlier is removed.
func (s *Sync) writeConfigItem(ctx context.Context, it *cfgItem) (*contract.SkippedItem, error) {
	lp := it.e.Path
	if cur, ok := s.remote[lp]; !ok || cur.ContentID != it.e.ContentID {
		return nil, nil
	}
	switch {
	case it.err != nil:
		return nil, it.err
	case it.mach:
		s.st.Skipped[lp] = &skipRec{Reason: contract.SkipMacBinary, ContentID: it.e.ContentID}
		size := it.e.Size
		return &contract.SkippedItem{Path: lp, Reason: contract.SkipMacBinary, Bytes: &size}, s.dropSkipped(lp)
	}
	s.pre = it.blobs
	err := s.materializeConfig(ctx, it.e, it.dp)
	s.pre, it.blobs = nil, nil
	return nil, err
}
