// Package keephere holds the folders of this device that are kept on one computer (contracts/keep-here.md §3): the list in
// keep-here.json, the marks in the folders, and the one answer to "is this path in one of them". The list and the mark each keep
// a folder alone, and only Drop takes a mark away.
package keephere

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// FileName is the list, in the folder that Open is given.
const FileName = "keep-here.json"

// Folder is an entry of the list.
type Folder struct {
	ID      string `json:"id"`
	SpaceID string `json:"spaceId"`
	Path    string `json:"path"` // on this disk, relative to the space
	// HubPath is the folder's path at the router, written with the click; "" as soon as it is known that the router has nothing
	// of it, or no longer closes it.
	HubPath string `json:"hubPath"`
	// Since is the time of the click, 0 as soon as it is known that the router never had the folder.
	Since    int64              `json:"since"`
	State    contract.KeepState `json:"state"`    // KeepStopping or KeepKept
	Sessions []string           `json:"sessions"` // that worked in it since the click: private for good
	By       *Holder            `json:"by"`       // nil: the owner clicked on this computer; this device itself: it goes back
	// Was are the other places of the folder since the click: every path that it had on this disk, and every worktree that
	// was seen beside it. Each is kept like Path until "Sync again" there, for conversations name it for good.
	Was []string `json:"was,omitempty"`
	// At is when this device wrote an entry of another computer, by its own clock (keep-here.md §10). Clicked: the owner said "Sync again"
	// for it on this device. Accepted: a try to open it found the signature of a computer that says so (contract.Lift).
	At       int64 `json:"at,omitempty"`
	Clicked  bool  `json:"clicked,omitempty"`
	Accepted bool  `json:"accepted,omitempty"`
}

// Holder is the other computer that keeps a folder.
type Holder struct {
	DeviceID string `json:"deviceId"`
	Name     string `json:"name"`
}

type file struct {
	Version int      `json:"version"`
	Folders []Folder `json:"folders"`
	// Unread are the spaces in which nobody could look for the marks since the list was lost: their folder could not be read.
	Unread []string `json:"unread,omitempty"`
}

// Store is the list. One process has the one Store that writes it: the daemon or the runner, and a command only while neither
// runs.
type Store struct {
	path  string
	reads bool // OpenToRead

	// marks is held while marks are written or taken away, and while they are brought together with the list.
	marks   sync.Mutex
	mu      sync.RWMutex
	lost    bool
	unread  []string         // as in the file; until its folder was read, everything in such a space counts as kept
	folders []Folder         // never changed in place: a look goes on with the one it began with
	spaces  map[string]index // what look made of folders
}

var _ contract.KeptFolders = (*Store)(nil)

// Open reads the list in dir, the folder of Lunafold's own files. A list that is missing or broken is an empty one, and Lost.
// One that is there and cannot be read is an error: nothing may sync before it was read.
func Open(dir string) (*Store, error) {
	s := &Store{path: filepath.Join(dir, FileName)}
	data, err := ownfile.Read(s.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		s.lost = true
		return s, nil
	case err != nil:
		return nil, fmt.Errorf("the list of folders kept on this computer: %w", err)
	}
	var f file
	if json.Unmarshal(data, &f) != nil || f.Version != 1 || slices.ContainsFunc(f.Folders, broken) {
		s.lost = true
		return s, nil
	}
	s.folders, s.unread = f.Folders, f.Unread
	return s, nil
}

// OpenToRead is Open for a command beside the daemon. A question can find out something that belongs into the list, and this
// Store leaves that to the daemon's: it would write the list as it was when the command began.
func OpenToRead(dir string) (*Store, error) {
	s, err := Open(dir)
	if err == nil {
		s.reads = true
	}
	return s, err
}

var (
	errBroken = contract.NewError(contract.CodeInvalidRequest, "a kept folder needs a space, a path below it and a state")
	errReads  = contract.NewError(contract.CodeInvalidState, "the list of folders kept on this computer is only open to read")
)

func broken(f Folder) bool {
	return f.ID == "" || f.SpaceID == "" || f.Path == "" || f.State != contract.KeepStopping && f.State != contract.KeepKept
}

// Lost says that the list was missing or broken when it was opened: only the marks tell what it held.
func (s *Store) Lost() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lost
}

func (s *Store) isUnread(spaceID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Contains(s.unread, spaceID)
}

// List are the entries, in the order in which they came.
func (s *Store) List() []Folder {
	out := slices.Clone(s.all())
	for i := range out {
		out[i] = out[i].clone()
	}
	return out
}

func (f Folder) clone() Folder {
	f.Sessions, f.Was = slices.Clone(f.Sessions), slices.Clone(f.Was)
	if f.By != nil {
		by := *f.By
		f.By = &by
	}
	return f
}

func (s *Store) all() []Folder {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.folders
}

// change writes the list that fn makes, whole or not at all; one that is as it was is not written.
func (s *Store) change(fn func([]Folder) ([]Folder, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := fn(slices.Clone(s.folders))
	if err != nil || !s.lost && reflect.DeepEqual(next, s.folders) {
		return err
	}
	return s.write(next)
}

func (s *Store) write(next []Folder) error {
	if s.reads {
		return errReads
	}
	if next == nil {
		next = []Folder{}
	}
	data, err := json.MarshalIndent(file{Version: 1, Folders: next, Unread: s.unread}, "", "  ")
	if err != nil {
		return err
	}
	if err := config.WriteFileAtomic(s.path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	s.folders, s.spaces = next, nil
	return nil
}

func unknown(id string) error {
	return contract.NewError(contract.CodeNotFound, "no folder is kept here as "+id)
}

// at is the entry of id. A copy of a folder that another computer keeps is an entry with the same id: a path that is given
// tells them apart, else it is the first.
func at(list []Folder, id string, path ...string) int {
	return slices.IndexFunc(list, func(f Folder) bool { return f.ID == id && (len(path) == 0 || path[0] == "" || f.Path == path[0]) })
}

// Keep writes an entry, and then its mark into the folder when it is there. Without an ID it is a new one; an ID that is in
// the list is replaced, and keeps the sessions and the old places that it knew. root is the folder of the space on this disk.
func (s *Store) Keep(root string, f Folder) (Folder, error) {
	if f.ID == "" {
		f.ID = contract.NewID(contract.IDPrefixKept, time.Now())
	}
	if f = f.clone(); f.Sessions == nil {
		f.Sessions = []string{}
	}
	if broken(f) {
		return Folder{}, errBroken
	}
	s.marks.Lock() // a scan that finds the entry without its mark would write the same one
	defer s.marks.Unlock()
	err := s.change(func(list []Folder) ([]Folder, error) {
		if i := at(list, f.ID); i >= 0 {
			old := list[max(i, at(list, f.ID, f.Path))]
			for _, id := range old.Sessions {
				if !slices.Contains(f.Sessions, id) {
					f.Sessions = append(f.Sessions, id)
				}
			}
			f.Was = append(f.Was, old.Was...)
			f.leaves(old.Path)
			list[max(i, at(list, f.ID, f.Path))] = f
			return list, nil
		}
		own := 0
		for _, o := range list {
			if o.By == nil {
				own++
			}
		}
		if f.By == nil && own >= contract.KeepHereFoldersMax {
			return nil, contract.NewError(contract.CodeInvalidRequest, fmt.Sprintf("at most %d projects can stay on one computer", contract.KeepHereFoldersMax))
		}
		return append(list, f), nil
	})
	if err != nil {
		return Folder{}, err
	}
	return f, writeMark(filepath.Join(root, filepath.FromSlash(f.Path)), f)
}

// Change changes an entry as it is at this moment, and what others wrote into it a moment ago stays. path "" is the first with
// this id. A new Path is a move.
func (s *Store) Change(id, path string, fn func(*Folder)) (Folder, error) {
	var f Folder
	err := s.change(func(list []Folder) ([]Folder, error) {
		i := at(list, id, path)
		if i < 0 {
			return nil, unknown(id)
		}
		f = list[i].clone()
		if fn(&f); broken(f) {
			return nil, errBroken
		}
		f.leaves(list[i].Path)
		list[i] = f
		return list, nil
	})
	return f.clone(), err
}

// Mark writes the mark of an entry into its folder again: a crash can leave the list without it. path "" is the first with this
// id, and root is the folder of the space on this disk.
func (s *Store) Mark(id, root, path string) error {
	s.marks.Lock()
	defer s.marks.Unlock()
	list := s.all()
	i := at(list, id, path)
	if i < 0 {
		return unknown(id)
	}
	return writeMark(filepath.Join(root, filepath.FromSlash(list[i].Path)), list[i])
}

// leaves writes down where the folder was before. What lies at or below Path or another old place is kept with that one, and a
// change of letter case alone is no other place.
func (f *Folder) leaves(old string) {
	all, places := append(f.Was, old), map[string]bool{contract.WideKey(f.Path): true}
	for _, p := range all {
		places[contract.WideKey(p)] = true
	}
	f.Was = nil
	done := map[string]bool{contract.WideKey(f.Path): true}
	for _, p := range all {
		key := contract.WideKey(p)
		up := parent(key)
		for ; up != "" && !places[up]; up = parent(up) {
		}
		if up == "" && !done[key] {
			f.Was = append(f.Was, p)
		}
		done[key] = true
	}
}

// covers says whether q is p or lies in it.
func covers(p, q string) bool {
	p, q = contract.WideKey(p), contract.WideKey(q)
	return q == p || strings.HasPrefix(q, p+"/")
}

// AddSession makes a session private for good.
func (s *Store) AddSession(id, sessionID string) error {
	_, err := s.Change(id, "", func(f *Folder) {
		if !slices.Contains(f.Sessions, sessionID) {
			f.Sessions = append(f.Sessions, sessionID)
		}
	})
	return err
}

// Drop ends an entry: first the marks in its folder, then the entry, so that a crash in between leaves the folder kept. When
// another entry keeps the same path, the mark becomes that one's. root is the folder of the space on this disk; the entry's path
// is for an id that copies have too.
func (s *Store) Drop(id, root string, path ...string) error {
	s.marks.Lock()
	defer s.marks.Unlock()
	list := s.all()
	i := at(list, id, path...)
	if i < 0 {
		return unknown(id)
	}
	f := list[i]
	dir := filepath.Join(root, filepath.FromSlash(f.Path))
	other := slices.IndexFunc(list, func(o Folder) bool { return o.ID != id && o.SpaceID == f.SpaceID && same(root, o.Path, f.Path) })
	var err error
	if other >= 0 {
		err = writeMark(dir, list[other])
	} else {
		err = removeMarks(dir)
	}
	if err != nil {
		return err
	}
	return s.change(func(list []Folder) ([]Folder, error) {
		if i := at(list, id, f.Path); i >= 0 {
			list = slices.Delete(list, i, i+1)
		}
		return list, nil
	})
}

// Private is rule 2 of keep-here.md §2 (contract.KeptFolders).
func (s *Store) Private(sessionID string, worked []contract.KeptWork) bool {
	for _, f := range s.all() {
		if slices.Contains(f.Sessions, sessionID) {
			return true
		}
	}
	private := false
	for _, w := range worked {
		f, ok := s.At(w.SpaceID, w.Root, w.Rel)
		switch {
		case !ok:
		case f.State == contract.KeepStopping: // not known yet whether the router ever had the folder: nothing is written down
			private = true
		case f.Since == 0 || w.At >= f.Since:
			_ = s.AddSession(f.ID, sessionID) // a mark without an entry has none to write it into; the line says it again
			return true
		}
	}
	return private
}
