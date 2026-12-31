package sync

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	at := map[string]localStat{}
	var files []string
	for _, p := range paths {
		if _, object := objectFile(p); object != "" {
			continue
		}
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

// sweep deletes what is older than setupKeptDays by the time in its name. A folder with another name is not its own.
func (k *keptFiles) sweep() error {
	all, err := os.ReadDir(k.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	old := k.clock.Now().Add(-contract.SetupKeptDays * 24 * time.Hour)
	errs := []error{err}
	for _, d := range all {
		at, err := time.Parse(keptTime, d.Name()[:min(len(d.Name()), len(keptTime))])
		if err == nil && d.IsDir() && at.Before(old) && !at.Before(keptSince) {
			errs = append(errs, os.RemoveAll(filepath.Join(k.dir, d.Name())))
		}
	}
	return errors.Join(errs...)
}

const keyReplaced = "replaced"

// replacedWork is what put kept in the last jobReportMs, for one line of `lunafold status`.
type replacedWork struct {
	At    int64    `json:"at"`
	Count int64    `json:"count"`
	Paths []string `json:"paths"`
}

// replaced notes files that put kept and that newer ones took the place of.
func (s *stampBook) replaced(now int64, paths ...string) error {
	var w replacedWork
	if _, err := s.getWork(keyReplaced, &w); err != nil {
		return err
	}
	if now-w.At >= contract.JobReportMs {
		w = replacedWork{}
	}
	w.At, w.Count = now, w.Count+int64(len(paths))
	w.Paths = append(w.Paths, paths[:min(len(paths), reportPaths-len(w.Paths))]...)
	return s.setWork(keyReplaced, w)
}

// replacedLine is that line; place is the folder as the person reads it.
func (s *stampBook) replacedLine(now int64, place string) (c signedCount, ok bool, err error) {
	var w replacedWork
	if ok, err := s.getWork(keyReplaced, &w); err != nil || !ok || now-w.At >= contract.JobReportMs {
		return c, false, err
	}
	return signedCount{Reason: reasonReplaced, Count: w.Count, Paths: w.Paths, Place: place}, true, nil
}
