package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// kept/files: what was here before a change whose writer may never have seen it, and before `lunafold restore`, for
// setupKeptDays (state.md §18.5, §18.9).
//
//	<state folder's parent>/kept/files/2026-12-30 114912/<path in the space>

// newKeptFiles is the folder of this machine: ~/.lunafold/kept/files on a computer, /data/state/kept/files on a server.
func newKeptFiles(stateDir string, server bool, clock contract.Clock) *keptFiles {
	if !server {
		stateDir = filepath.Dir(stateDir)
	}
	return &keptFiles{dir: filepath.Join(stateDir, "kept", "files"), clock: clock}
}

// keptTime is the time in a folder's name, UTC, as in the folders of package kept beside it.
const keptTime = "2006-01-02 150405"

// keptFiles is that folder. Nobody but the owner can look into it.
type keptFiles struct {
	dir   string
	clock contract.Clock
	// young are the folders whose days are not over by what this machine counted (countDays), whatever its clock says.
	young map[string]bool
	// longer is how many the last sweep left because of that.
	longer int
}

// put copies what is at the paths of the space root into one new place, and returns it once the copies are on the disk. Only
// then may the caller write over the paths or delete them. What it gives together stays together: a database and its -wal.
//
// It is a copy also on the same disk. Were the file moved, its place would be empty until the new version is there, and a
// program that ends in between would take that for a delete. It needs no more room in the end, since the old version leaves its
// place. A path with nothing there, a folder and git's objects are left out; "" says that nothing was to be kept.
//
// After an error nothing is kept, and nothing may be replaced: errLocalChanged when a program is writing the file, and the
// disk's own error when there is no room.
func (k *keptFiles) put(root *localFS, paths ...string) (place string, err error) {
	return k.putAll(root, slices.DeleteFunc(slices.Clone(paths), isObject)...)
}

// putAll is put with git's objects too: for those of a repository that goes as a whole.
func (k *keptFiles) putAll(root *localFS, paths ...string) (place string, err error) {
	at := map[string]localStat{}
	var files []string
	for _, p := range paths {
		st, err := root.lstat(p)
		if err != nil {
			return "", err
		}
		switch st.Kind {
		case kindFile, kindSymlink:
			at[p] = st
			files = append(files, p)
		case kindNone, kindDir:
		default: // a place that never syncs, as a link to another drive on Windows: nothing may go over it
			return "", fmt.Errorf("%s is no file that can be kept", p)
		}
	}
	if len(files) == 0 {
		return "", nil
	}
	place, err = k.fill(files, func(to *localFS, p string) error {
		if at[p].Kind == kindSymlink {
			target, err := root.readlink(p)
			if err == nil {
				_, err = to.writeSymlink(p, target, nil)
			}
			return err
		}
		f, st, err := root.openFile(p)
		if err != nil {
			return err
		}
		defer f.Close()
		if !st.sameFile(at[p]) {
			return errLocalChanged
		}
		_, err = to.writeFile(p, st.exec(), st.MtimeNs/int64(time.Millisecond), func(w io.Writer) error {
			_, err := io.Copy(w, f)
			return err
		}, nil)
		return err
	})
	if err != nil {
		return "", err
	}
	for _, p := range files { // all of them once more: a program can write the database while its -wal is copied
		if now, err := root.lstat(p); err != nil || !now.sameFile(at[p]) {
			return "", errors.Join(errLocalChanged, err, os.RemoveAll(place))
		}
	}
	return place, nil
}

// notSigned is at the end of the name of a version there that no machine of the list signed, so that nothing opens it by its kind.
const notSigned = ".not-signed"

// add writes a version that may not go into the folder: write gives its bytes. It returns the file's own path. One that no machine
// signed is added as p+notSigned.
func (k *keptFiles) add(p string, exec bool, mtimeMs int64, write func(w io.Writer) error) (string, error) {
	place, err := k.fill([]string{p}, func(to *localFS, p string) error {
		_, err := to.writeFile(p, exec, mtimeMs, write, nil)
		return err
	})
	return filepath.Join(place, filepath.FromSlash(p)), err
}

// fill makes a folder for now and has one put each path into it. After an error it is gone again.
func (k *keptFiles) fill(paths []string, one func(to *localFS, p string) error) (place string, err error) {
	if err := os.MkdirAll(k.dir, 0o700); err != nil {
		return "", err
	}
	base, err := openRoot(k.dir, false)
	if err != nil {
		return "", err
	}
	defer base.Close()
	name := k.clock.Now().UTC().Format(keptTime)
	for n := 1; ; n++ { // one of its own, also for two of one second
		if place = filepath.Join(k.dir, name); n > 1 {
			place += fmt.Sprintf(" %d", n)
		}
		if err := os.Mkdir(place, 0o700); err == nil {
			break
		} else if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(place))
			place = ""
		}
	}()
	to, err := openRoot(place, false)
	if err != nil {
		return place, err
	}
	defer to.Close()
	to.private = true
	for _, p := range paths {
		if err := one(to, p); err != nil {
			return place, err
		}
	}
	return place, errors.Join(to.syncDirs(), to.syncDir(""), base.syncDir(""), flushPath(filepath.Dir(k.dir)), flushPath(filepath.Dir(filepath.Dir(k.dir))))
}

// flushPath puts the entries of a folder on the disk.
func flushPath(dir string) error {
	fd, err := openDirPath(dir)
	if err != nil {
		return err
	}
	defer closeDir(fd)
	return flushDir(fd)
}

// keptSince is before the first version that kept files. A folder with an earlier time was made while the clock was wrong, as after
// an empty battery, and nobody knows how old it is.
var keptSince = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// times are the folders of all times.
func (k *keptFiles) times() (dirs []string) {
	all, _ := os.ReadDir(k.dir)
	for _, d := range all {
		dirs = append(dirs, filepath.Join(k.dir, d.Name()))
	}
	return dirs
}

// sweep deletes what is from before seen by the time in its name, when its days are over by countDays too. A folder with another name is
// not its own.
func (k *keptFiles) sweep(seen time.Time) error {
	k.longer = 0
	all, err := os.ReadDir(k.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	errs := []error{err}
	for _, d := range all {
		at, err := time.Parse(keptTime, d.Name()[:min(len(d.Name()), len(keptTime))])
		if err != nil || !d.IsDir() || !at.Before(seen) || at.Before(keptSince) {
			continue
		}
		if k.young[d.Name()] {
			k.longer++
			continue
		}
		errs = append(errs, os.RemoveAll(filepath.Join(k.dir, d.Name())))
	}
	return errors.Join(errs...)
}

const keySeen = "seen"

// seenWork is when the person saw the lines of `lunafold status`: what was kept before stays setupKeptDays from then on.
type seenWork struct {
	// Last is the time up to which he has read what was kept: its line is over.
	Last int64 `json:"last"`
	// Marks are such times, at most one a day, the oldest first. The first one can be older than setupKeptDays, no other one is.
	Marks []int64 `json:"marks"`
}

// see notes that he saw them now. said is when they were made last. What was kept after that, or in the last moment before he looked, can
// be on no screen yet, so its line stays for the next look.
func (s *stampBook) see(now, said int64) error {
	var w seenWork
	if _, err := s.getWork(keySeen, &w); err != nil {
		return err
	}
	const day = 24 * 3600 * 1000
	if w.Last > now {
		w.Last = 0
	}
	w.Last = max(w.Last, min(said, now-contract.ValuesLookIntervalMs))
	w.Marks = slices.DeleteFunc(w.Marks, func(m int64) bool { return m > now }) // the clock was ahead
	if n := len(w.Marks); n == 0 || now-w.Marks[n-1] >= day {
		w.Marks = append(w.Marks, now)
	}
	for len(w.Marks) > 1 && w.Marks[1] <= now-contract.SetupKeptDays*day {
		w.Marks = w.Marks[1:]
	}
	var r replacedWork
	if _, err := s.getWork(keyReplaced, &r); err != nil {
		return err
	}
	if r.At > now { // the clock was ahead when that line came, and he sees it now
		r.At = now
		if err := s.setWork(keyReplaced, r); err != nil {
			return err
		}
	}
	all := map[string]replacedWork{}
	if _, err := s.getWork(keyEmptied, &all); err != nil {
		return err
	}
	for by, r := range all {
		r.At = min(r.At, now)
		all[by] = r
	}
	if len(all) > 0 {
		if err := s.setWork(keyEmptied, all); err != nil {
			return err
		}
	}
	return s.setWork(keySeen, w)
}

// linesSeen is the time up to which he has read what was kept, and the last time he looked that is setupKeptDays ago; the zero time: never.
// On a server nobody looks, so its days begin at once: each computer keeps its own. Its lines are over after jobReportMs.
func (e *engine) linesSeen(now time.Time) (last int64, before time.Time, err error) {
	old := now.Add(-contract.SetupKeptDays * 24 * time.Hour)
	if !e.laptop() {
		return now.UnixMilli() - contract.JobReportMs, old, nil
	}
	var w seenWork
	_, err = e.stamps.getWork(keySeen, &w)
	for _, m := range w.Marks {
		if m <= old.UnixMilli() {
			before = time.UnixMilli(m)
		}
	}
	if ms := now.UnixMilli(); w.Last > ms { // the clock was ahead: a line that comes from now on was not seen, also when the clock is there again
		w.Last = ms - 1
		err = errors.Join(err, e.stamps.setWork(keySeen, w))
	}
	return w.Last, before, err
}

const keyDays = "keptDays"

// keptDays is how long the file sync ran here, by what passed between two looks and not by the time that the clock shows, and how long it
// had run when the days of each folder in kept/files began (state.md §18.5).
type keptDays struct {
	Ran  int64            `json:"ran"`
	From map[string]int64 `json:"from,omitempty"`
}

// countDays counts what passed since the last look, and gives the folders of names whose days are not over. begin: those of all the others
// begin now. More than an hour between two looks is no time that passed, but a clock that was set or a machine that slept.
func (s *stampBook) countDays(names []string, passed time.Duration, begin bool) (young map[string]bool, err error) {
	var w keptDays
	if _, err := s.getWork(keyDays, &w); err != nil {
		return nil, err
	}
	w.Ran += min(max(passed.Milliseconds(), 0), contract.FullRescanIntervalS*1000)
	from := map[string]int64{}
	young = map[string]bool{}
	for _, n := range names {
		at, began := w.From[n]
		if !began && begin {
			at, began = w.Ran, true
		}
		if began {
			from[n] = at
		}
		if !began || w.Ran-at < contract.SetupKeptDays*24*3600*1000 {
			young[n] = true
		}
	}
	w.From = from
	return young, s.setWork(keyDays, w)
}

// countKept is countDays for what lies in kept/files now. begin: the person has seen the lines, or nobody ever looks here.
func (e *engine) countKept(now time.Time, begin bool) error {
	var names []string
	all, err := os.ReadDir(e.keptFiles.dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, d := range all {
		names = append(names, d.Name())
	}
	passed := time.Duration(0)
	if !e.keeps.looked.IsZero() {
		passed = now.Sub(e.keeps.looked)
	}
	young, err := e.stamps.countDays(names, passed, begin)
	if err == nil {
		e.keeps.looked, e.keptFiles.young = now, young
	}
	return err
}

// sweepKept looks what may leave kept/files. When it cannot be counted, nothing goes.
func (e *engine) sweepKept(now time.Time) error {
	_, seen, err := e.linesSeen(now)
	if err != nil {
		return err
	}
	if err := e.countKept(now, !e.laptop()); err != nil {
		e.log.Warn("counting the days of kept files", "err", err)
		return nil
	}
	if err := e.keptFiles.sweep(seen); err != nil {
		e.log.Warn("cleaning up kept files", "err", err)
	}
	if n := e.keptFiles.longer; n > 0 && !e.keeps.saidLonger {
		e.keeps.saidLonger = true
		e.log.Info("kept files stay longer than the clock says: it was set, or this machine was off or asleep for a part of their days", "folders", n)
	}
	return nil
}

// Seen says that the person has seen the lines of `lunafold status`, all of them (trust.md §11.4). An agent that ran it has not.
func (s *Syncer) Seen() {
	for _, e := range s.engineList() {
		if e.signs() {
			e.mu.Lock()
			now, said := e.nowMs(), e.keeps.saidMs // and not what a round that runs does until it ends
			e.mu.Unlock()
			e.post(func(context.Context) {
				if err := errors.Join(e.stamps.see(now, said), e.countKept(e.clock().Now(), true)); err != nil {
					e.log.Error("what the person saw", "err", err)
				}
				e.sawNews()
				e.persist()
			})
		}
	}
}

const keyReplaced = "replaced"

// keyEmptied is where those lie that a lost machine deleted, by its name.
const keyEmptied = "emptied"

// replacedWork is what put kept, for one line of `lunafold status`, until the person has read it.
type replacedWork struct {
	At    int64    `json:"at"`
	Count int64    `json:"count"`
	Paths []string `json:"paths"`
}

// over: seen is the time of linesSeen.
func (w replacedWork) over(seen int64) bool { return w.At <= seen }

// replaced notes files that put kept and that newer ones took the place of.
func (s *stampBook) replaced(now, seen int64, paths ...string) error {
	var w replacedWork
	if _, err := s.getWork(keyReplaced, &w); err != nil {
		return err
	}
	return s.setWork(keyReplaced, w.with(now, seen, paths...))
}

func (w replacedWork) with(now, seen int64, paths ...string) replacedWork {
	if w.over(seen) {
		w = replacedWork{}
	}
	known := slices.Concat(w.Paths, paths)
	paths = slices.DeleteFunc(slices.Clone(paths), func(p string) bool { // one file counts once, and a database with its -wal is one
		db, wal := strings.CutSuffix(p, dbSuffixes[dbWal])
		return slices.Contains(w.Paths, p) || wal && slices.Contains(known, db)
	})
	w.At, w.Count = now, w.Count+int64(len(paths))
	w.Paths = append(w.Paths, paths[:min(len(paths), reportPaths-len(w.Paths))]...)
	return w
}

// emptied is replaced for the file at p that the machine by deleted before the person lost it, and emptiedLines are the lines about those.
func (s *stampBook) emptied(now, seen int64, by, p string) error {
	all := map[string]replacedWork{}
	if _, err := s.getWork(keyEmptied, &all); err != nil {
		return err
	}
	all[by] = all[by].with(now, seen, p)
	return s.setWork(keyEmptied, all)
}

func (s *stampBook) emptiedLines(seen int64, place string) (lines []signedCount, err error) {
	all := map[string]replacedWork{}
	_, err = s.getWork(keyEmptied, &all)
	for _, by := range slices.Sorted(maps.Keys(all)) {
		if w := all[by]; !w.over(seen) {
			lines = append(lines, signedCount{Reason: reasonReplaced, Machine: by, Count: w.Count, Paths: w.Paths, Place: place})
		}
	}
	return lines, err
}

// replacedLine is that line; place is the folder as the person reads it.
func (s *stampBook) replacedLine(seen int64, place string) (c signedCount, ok bool, err error) {
	var w replacedWork
	if ok, err := s.getWork(keyReplaced, &w); err != nil || !ok || w.over(seen) {
		return c, false, err
	}
	return signedCount{Reason: reasonReplaced, Count: w.Count, Paths: w.Paths, Place: place}, true, nil
}
