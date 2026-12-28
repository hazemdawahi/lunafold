package keephere

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Find looks for the marks in every space and writes the list again, when it was lost. It is called before anything syncs.
func (s *Store) Find(spaces []contract.LocalSpace) error {
	var errs []error
	for _, sp := range spaces {
		if s.Lost() || s.isUnread(sp.SpaceID) {
			errs = append(errs, s.find(sp.SpaceID, sp.Path))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if err := s.change(func(list []Folder) ([]Folder, error) { return list, nil }); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lost = false
	return nil
}

// find is Find for one space. When its folder cannot be read, since its drive is away for example, that is written down, and the
// next look at the space tries again. A repository is not looked into: a mark deeper than its first .git is found by the first
// scan.
func (s *Store) find(spaceID, root string) error {
	if _, err := os.ReadDir(root); err != nil {
		return s.setUnread(spaceID, true)
	}
	var dirs []string
	var walk func(rel string)
	walk = func(rel string) {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		list, err := os.ReadDir(abs)
		if err != nil {
			return // nothing of it can sync either
		}
		if rel != "" {
			if _, _, ok := readMark(abs); ok {
				dirs = append(dirs, rel)
				return
			}
			if slices.ContainsFunc(list, func(d fs.DirEntry) bool { return d.Name() == ".git" }) {
				return
			}
		}
		for _, d := range list {
			if d.IsDir() && d.Name() != ".git" {
				walk(filepath.ToSlash(filepath.Join(filepath.FromSlash(rel), d.Name())))
			}
		}
	}
	walk("")
	_, err := s.Found(spaceID, root, dirs) // a folder that could not be written down still has its mark
	return errors.Join(err, s.setUnread(spaceID, false))
}

func (s *Store) setUnread(spaceID string, unread bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if unread == slices.Contains(s.unread, spaceID) {
		return nil
	}
	s.unread = slices.DeleteFunc(slices.Clone(s.unread), func(id string) bool { return id == spaceID })
	if unread {
		s.unread = append(s.unread, spaceID)
	}
	return s.write(s.folders)
}

// Any says whether anything of the space can be kept.
func (s *Store) Any(spaceID string) bool {
	return s.isUnread(spaceID) || slices.ContainsFunc(s.all(), func(f Folder) bool { return f.SpaceID == spaceID })
}

// Folders are the kept folders of the space on this disk, or where they were last.
func (s *Store) Folders(spaceID string) (paths []string) {
	for _, f := range s.all() {
		if f.SpaceID == spaceID {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

// Along is for a folder that moved from from to to: the entries of folders in it that lost their marks go along, and get a mark
// again. It returns where they are now.
func (s *Store) Along(spaceID, root, from, to string) (dirs []string, err error) {
	s.marks.Lock()
	defer s.marks.Unlock()
	var errs []error
	for _, f := range s.all() {
		rest, below := strings.CutPrefix(f.Path, from+"/")
		if f.SpaceID != spaceID || !below {
			continue
		}
		p := to + "/" + rest
		dir := filepath.Join(root, filepath.FromSlash(p))
		if _, _, marked := readMark(dir); marked {
			continue // Found takes it along
		}
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(f.Path))); err == nil {
			continue
		}
		dirs = append(dirs, p)
		if err := s.moved(f.ID, f.Path, p); err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, writeMark(dir, f))
	}
	return dirs, errors.Join(errs...)
}

// Found brings the list and the marks of a space together for the kept folders dirs that a look at the disk found: a folder that
// moved takes its entry along, a copy and a mark that the list does not know get one, and a lost mark is written again.
//
// wait are the folders whose mark is not written yet, since something was taken out of them a moment ago: a mark that comes
// back while a program deletes the folder would keep it from going. They are to be asked about again.
func (s *Store) Found(spaceID, root string, dirs []string) (wait []string, err error) {
	s.marks.Lock()
	defer s.marks.Unlock()
	var errs []error
	for _, p := range dirs {
		again, err := s.found(spaceID, root, p)
		if errs = append(errs, err); again {
			wait = append(wait, p)
		}
	}
	return wait, errors.Join(errs...)
}

func (s *Store) found(spaceID, root, p string) (again bool, err error) {
	dir := filepath.Join(root, filepath.FromSlash(p))
	id, by, marked := readMark(dir)
	var here, known []Folder
	for _, f := range s.all() {
		if f.SpaceID != spaceID {
			continue
		}
		if same(root, f.Path, p) {
			here = append(here, f)
		}
		if marked && id != "" && f.ID == id {
			known = append(known, f)
		}
	}
	if i := slices.IndexFunc(here, func(f Folder) bool { return marked && f.ID == id }); i >= 0 {
		if here[i].Path == p {
			return false, nil
		}
		return false, s.moved(id, here[i].Path, p) // only the case of its letters
	}
	if !marked && len(here) == 0 {
		return false, nil // the worktree of a kept repository
	}
	if id == "" && len(here) > 0 { // the mark is lost, or a part of it is
		if changing(dir) || changing(filepath.Join(dir, ".git")) || changing(filepath.Join(dir, Mark)) {
			return true, nil
		}
		return false, writeMark(dir, here[0])
	}
	for _, f := range known {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(f.Path))); errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return false, s.moved(id, f.Path, p)
		}
	}
	if len(here) > 0 {
		return false, writeMark(dir, here[0])
	}
	f := Folder{ID: id, SpaceID: spaceID, Path: p, State: contract.KeepKept, Sessions: []string{}}
	if by != "" {
		f.By = &Holder{DeviceID: by}
	}
	if len(known) > 0 {
		if by != "" { // a copy of another computer's folder ends with that one
			f.By = known[0].By
		}
		if f.By == nil { // one of the owner's own stays, also when that folder goes back at this moment
			f.ID = ""
		}
	}
	if f.ID == "" {
		f.ID = contract.NewID(contract.IDPrefixKept, time.Now())
	}
	if err := s.change(func(list []Folder) ([]Folder, error) { return append(list, f), nil }); err != nil {
		return false, err
	}
	return false, writeMark(dir, f)
}

// Mine reports whether the mark in the folder of f says that its owner keeps it on this computer: it names no other one.
func (s *Store) Mine(root string, f Folder) bool {
	id, by, ok := readMark(filepath.Join(root, filepath.FromSlash(f.Path)))
	return ok && id == f.ID && by == ""
}

// changing reports whether something came into the folder dir, or went, in the last busyFileSyncMs.
func changing(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	ago := time.Since(info.ModTime())
	return ago >= 0 && ago < contract.BusyFileSyncMs*time.Millisecond
}

// moved says that the folder of the entry of id at from is at to now.
func (s *Store) moved(id, from, to string) error {
	_, err := s.Change(id, from, func(f *Folder) { f.Path = to })
	return err
}
