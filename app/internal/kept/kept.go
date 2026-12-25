// Package kept holds the copies of files that another computer's version replaced or removed on this one: every folder of
// an agent's setup that a change reached, for contract.SetupKeptDays (contracts/state.md §13.7, D-876).
//
//	<dir>/<agent>/<UTC time> <from>/<logical path>, with index.json beside them
package kept

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// indexName is no logical path of a setup: those begin with a folder.
const indexName = "index.json"

// Item is one file as it was here.
type Item struct {
	LogicalPath string `json:"path"`
	DevicePath  string `json:"device"`
	Removed     bool   `json:"removed,omitempty"` // it was removed here, not replaced
}

// Set is what one change from another computer replaced.
type Set struct {
	Dir   string    `json:"-"`
	Agent string    `json:"agent"`
	From  string    `json:"from"` // the other computer's name
	At    time.Time `json:"at"`
	Items []Item    `json:"items"`
}

// Store is the folder ~/.lunafold/kept.
type Store struct {
	dir   string
	clock contract.Clock
}

// New returns the store in dir, which is made with the first copy (0700).
func New(dir string, clock contract.Clock) *Store { return &Store{dir: dir, clock: clock} }

// Begin starts a set. Nothing is on the disk before its first Keep.
func (s *Store) Begin(agent, from string) *Set {
	return &Set{Agent: agent, From: from, At: s.clock.Now().UTC()}
}

// Keep copies the file or symlink at devicePath into set, and returns once the copy and the index that names it are on the
// disk. Only then may the caller replace or remove the file.
func (s *Store) Keep(set *Set, logicalPath, devicePath string, removed bool) error {
	rel := filepath.FromSlash(logicalPath)
	if !filepath.IsLocal(rel) || !strings.Contains(logicalPath, "/") {
		return contract.Errorf(contract.CodeInvalidPath, "kept: %q is no logical path", logicalPath)
	}
	if set.Dir == "" {
		if err := s.makeDir(set); err != nil {
			return err
		}
	}
	to := filepath.Join(set.Dir, rel)
	if err := makeDirs(set.Dir, filepath.Dir(rel)); err != nil {
		return err
	}
	if err := copyFile(devicePath, to); err != nil {
		return err
	}
	next := *set
	next.Items = append(slices.DeleteFunc(slices.Clone(set.Items), func(i Item) bool { return i.LogicalPath == logicalPath }),
		Item{LogicalPath: logicalPath, DevicePath: devicePath, Removed: removed})
	data, err := json.Marshal(next)
	if err == nil {
		err = writeFile(filepath.Join(set.Dir, indexName), data)
	}
	if err != nil {
		return err
	}
	set.Items = next.Items
	return nil
}

// makeDir makes the folder of set: one of its own, also when another set has its time and name.
func (s *Store) makeDir(set *Set) error {
	name := set.At.Format("2006-01-02 150405") + " " + folderName(set.From)
	agent := filepath.Join(s.dir, folderName(set.Agent))
	if err := os.MkdirAll(filepath.Dir(s.dir), 0o700); err != nil {
		return err
	}
	if err := makeDirs(filepath.Dir(s.dir), filepath.Join(filepath.Base(s.dir), folderName(set.Agent))); err != nil {
		return err
	}
	for n := 1; ; n++ {
		dir := filepath.Join(agent, name)
		if n > 1 {
			dir += fmt.Sprintf(" %d", n)
		}
		err := os.Mkdir(dir, 0o700)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err == nil {
			err = syncDir(agent)
		}
		if err == nil {
			set.Dir = dir
		}
		return err
	}
}

// folderName is name with what a folder can be called on every system.
func folderName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r == ' ' || r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, name)
	if name = strings.TrimSpace(name); len(name) > contract.DeviceNameMaxChars {
		name = strings.TrimSpace(name[:contract.DeviceNameMaxChars])
	}
	if name == "" {
		return "another computer"
	}
	return name
}

// List returns the sets, newest first.
func (s *Store) List() ([]Set, error) {
	dirs, err := s.dirs()
	if err != nil {
		return nil, err
	}
	var out []Set
	for _, dir := range dirs {
		data, err := ownfile.Read(filepath.Join(dir, indexName))
		if errors.Is(err, fs.ErrNotExist) {
			continue // cut off before its first file: nothing was replaced
		}
		set := Set{}
		if err != nil {
			return nil, err
		}
		if json.Unmarshal(data, &set) != nil {
			continue // not ours, or broken: the files in it can still be read by hand
		}
		set.Dir = dir
		out = append(out, set)
	}
	slices.SortStableFunc(out, func(a, b Set) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return len(b.Dir) - len(a.Dir) // of two of one second the numbered one is the later
	})
	return out, nil
}

// dirs are the folders of all sets, in the order of their names.
func (s *Store) dirs() ([]string, error) {
	agents, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range agents {
		if !a.IsDir() {
			continue
		}
		sets, err := os.ReadDir(filepath.Join(s.dir, a.Name()))
		if err != nil {
			return nil, err
		}
		for _, d := range sets {
			if d.IsDir() {
				out = append(out, filepath.Join(s.dir, a.Name(), d.Name()))
			}
		}
	}
	return out, nil
}

// Undo puts the files of set back where they were. What it replaces is kept in a set of its own first.
func (s *Store) Undo(set Set) error {
	now := s.Begin(set.Agent, "before undo")
	for _, it := range set.Items {
		if _, err := os.Lstat(it.DevicePath); err == nil {
			if err := s.Keep(now, it.LogicalPath, it.DevicePath, false); err != nil {
				return err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(it.DevicePath), 0o700); err != nil {
			return err
		}
		if err := copyFile(filepath.Join(set.Dir, filepath.FromSlash(it.LogicalPath)), it.DevicePath); err != nil {
			return err
		}
	}
	return nil
}

// Sweep deletes the sets that are older than contract.SetupKeptDays.
func (s *Store) Sweep() error {
	dirs, err := s.dirs()
	if err != nil {
		return err
	}
	old := s.clock.Now().Add(-contract.SetupKeptDays * 24 * time.Hour)
	var errs []error
	for _, dir := range dirs {
		// the name says when, also of one whose index is broken
		name := filepath.Base(dir)
		at, err := time.Parse("2006-01-02 150405", name[:min(len(name), len("2006-01-02 150405"))])
		if err == nil && at.Before(old) {
			errs = append(errs, os.RemoveAll(dir))
		}
	}
	return errors.Join(errs...)
}

// copyFile puts a copy of the file or symlink from at to, in place of what is there, and returns once it is on the disk.
// Nobody but the owner can read it.
func copyFile(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(from)
		if err != nil {
			return err
		}
		tmp := to + ".lf-kept"
		_ = os.Remove(tmp)
		if err := os.Symlink(target, tmp); err != nil {
			return err
		}
		return rename(tmp, to)
	}
	if !info.Mode().IsRegular() {
		return contract.Errorf(contract.CodeInvalidRequest, "kept: %s is no file", from)
	}
	src, err := ownfile.Open(from, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	return write(to, 0o600|info.Mode().Perm()&0o100, func(w io.Writer) error {
		_, err := io.Copy(w, src)
		return err
	})
}

func writeFile(to string, data []byte) error {
	return write(to, 0o600, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

func write(to string, mode fs.FileMode, fill func(io.Writer) error) error {
	f, err := os.CreateTemp(filepath.Dir(to), ".lf-kept-*")
	if err != nil {
		return err
	}
	err = fill(f)
	if err == nil {
		err = errors.Join(f.Chmod(mode), f.Sync())
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = rename(f.Name(), to)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

func rename(from, to string) error {
	if err := ownfile.Replace(from, to); err != nil {
		return err
	}
	return syncDir(filepath.Dir(to))
}

// makeDirs makes the folders of rel below dir (0700), each on the disk in the one above it.
func makeDirs(dir, rel string) error {
	for _, name := range strings.Split(filepath.ToSlash(rel), "/") {
		next := filepath.Join(dir, name)
		err := os.Mkdir(next, 0o700)
		if err == nil {
			err = syncDir(dir)
		}
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		dir = next
	}
	return nil
}

// syncDir puts the entries of dir on the disk. Windows has no such call for a folder, and needs none.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
