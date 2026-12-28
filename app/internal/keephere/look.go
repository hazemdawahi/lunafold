package keephere

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// The two marks. Either one counts, always: a folder can get its .git after it was marked, or lose it.
const (
	GitMark = "lunafold-keep-here" // a file in .git, where that is a folder
	// Mark is a folder, with its text in MarkID and a .gitignore of its own: a repository that is made around it later never
	// takes it into a commit, from which it would come back after "Sync again".
	Mark   = ".lunafold-keep-here"
	MarkID = Mark + "/id"
)

// At says whether rel is a kept folder or lies in one, and which: a path at or below the Path, the HubPath or an old place of an
// entry, or a mark on the way up to the linked folder, which itself is never kept. A mark that no entry knows gives a Folder of
// its own, with the state KeepKept. Of several the one that is kept both ways counts.
func (s *Store) At(spaceID, spaceRoot, rel string) (Folder, bool) {
	l := s.look(spaceID, spaceRoot)
	var found Folder
	for p := clean(rel); p != ""; p = parent(p) {
		if f, ok := l.here(p, true); ok && (found.State == contract.KeepNone || f.State == contract.KeepKept) {
			found = f
		}
		if found.State == contract.KeepKept {
			break
		}
	}
	return found, found.State != contract.KeepNone
}

// Outside is At without the folder (contract.KeptFolders).
func (s *Store) Outside(spaceID, root, rel string) bool {
	_, ok := s.At(spaceID, root, rel)
	return ok
}

// Look answers for one pass: it goes by the list as it is now and asks the disk for each folder at most once.
func (s *Store) Look(spaceID, root string) func(rel string, dir bool) contract.KeepState {
	l := s.look(spaceID, root)
	var folder func(p string) contract.KeepState
	folder = func(p string) contract.KeepState {
		if p == "" {
			return contract.KeepNone
		}
		if st, ok := l.done[p]; ok {
			return st
		}
		st := folder(parent(p))
		if st != contract.KeepKept {
			if f, ok := l.here(p, true); ok {
				st = f.State
			}
		}
		l.done[p] = st
		return st
	}
	return func(rel string, dir bool) contract.KeepState {
		p := clean(rel)
		if dir || p == "" {
			return folder(p)
		}
		st := folder(parent(p))
		if f, ok := l.here(p, false); ok && st != contract.KeepKept {
			st = f.State
		}
		return st
	}
}

// look is one look at a space: the entries by the key of their places, and what the disk said of each folder.
type look struct {
	s             *Store
	spaceID, root string
	unread        bool // nobody knows yet which folders of the space are kept
	index
	done  map[string]contract.KeepState
	apart map[string]Folder
}

// index is the list for one space; it is made once after each change.
type index struct {
	byKey map[string][]entry // the entry whose Path it is comes first
	byID  map[string]Folder
}

type entry struct {
	path string
	Folder
}

func (s *Store) look(spaceID, root string) *look {
	unread := s.isUnread(spaceID)
	if unread && !s.reads {
		_ = s.find(spaceID, root)
		unread = s.isUnread(spaceID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	in, ok := s.spaces[spaceID]
	if !ok {
		in = index{map[string][]entry{}, map[string]Folder{}}
		add := func(f Folder, p string) {
			if p != "" {
				in.byKey[contract.WideKey(p)] = append(in.byKey[contract.WideKey(p)], entry{p, f})
			}
		}
		of := slices.DeleteFunc(slices.Clone(s.folders), func(f Folder) bool { return f.SpaceID != spaceID })
		for _, f := range of {
			in.byID[f.ID] = f
			add(f, f.Path)
		}
		for _, f := range of {
			for _, p := range append([]string{f.HubPath}, f.Was...) {
				add(f, p)
			}
		}
		if s.spaces == nil {
			s.spaces = map[string]index{}
		}
		s.spaces[spaceID] = in
	}
	return &look{s: s, spaceID: spaceID, root: root, unread: unread, index: in, done: map[string]contract.KeepState{}}
}

// here says whether p itself is a kept folder. In a space whose marks nobody could look for, each one may be: it is held back
// as if its click was on the way, and nothing is written down of it.
func (l *look) here(p string, dir bool) (Folder, bool) {
	f, ok := l.known(p, dir)
	if !ok && l.unread {
		return Folder{SpaceID: l.spaceID, Path: p, State: contract.KeepStopping}, true
	}
	return f, ok
}

// known says it by the list, or, when p is a folder, by a mark in it or in the repository that it is a worktree of.
func (l *look) known(p string, dir bool) (Folder, bool) {
	var found Folder
	for _, e := range l.entries(p) {
		if same(l.root, e.path, p) && found.State != contract.KeepKept {
			found = e.Folder
		}
	}
	if found.State == contract.KeepKept || !dir {
		return found, found.State != contract.KeepNone
	}
	if inGit(p) {
		return found, found.State != contract.KeepNone // a scan asks for each folder in a .git, and no project lies there
	}
	if id, by, ok := readMark(l.abs(p)); ok {
		return l.marked(p, id, by), true
	}
	if f, ok := l.withStore(p); ok {
		l.s.beside(f, p)
		return f, true
	}
	return found, found.State != contract.KeepNone
}

// beside writes the worktree p into the entry f of its repository, once: when it is removed, or its drive is away, nothing on the
// disk says any more whose it was. An entry that is not there, or a list that cannot be written, changes no answer.
func (s *Store) beside(f Folder, p string) {
	_, _ = s.Change(f.ID, f.Path, func(f *Folder) { f.Was = append(f.Was, p) })
}

// withStore is the kept folder that the store of p lies in, when p is a worktree or has its store elsewhere: what is in such a
// folder is in the store as well, so it stays with it.
func (l *look) withStore(p string) (Folder, bool) {
	git, _ := gitOf(l.abs(p))
	if git == "" || git == filepath.Join(l.abs(p), ".git") {
		return Folder{}, false
	}
	if id, by, ok := readMarkFile(filepath.Join(git, GitMark)); ok {
		return l.marked(p, id, by), true
	}
	at, inside := l.rel(git)
	for q := at; inside && q != ""; q = parent(q) {
		if covers(q, p) {
			return Folder{}, false // a submodule: what is around it was asked with it
		}
		if inGit(q) {
			continue
		}
		if f, ok := l.known(q, false); ok {
			return f, true
		}
		if id, by, ok := readMark(l.abs(q)); ok {
			return l.marked(q, id, by), true
		}
	}
	f, ok := l.stores()[real(git)]
	return f, ok
}

// stores are the entries whose store lies apart from the folder, by the store: nothing in it says that the folder is kept.
func (l *look) stores() map[string]Folder {
	if l.apart == nil {
		l.apart = map[string]Folder{}
		for _, f := range l.byID {
			if git, worktree := gitOf(l.abs(f.Path)); git != "" && !worktree {
				l.apart[real(git)] = f
			}
		}
	}
	return l.apart
}

func real(name string) string {
	if to, err := filepath.EvalSymlinks(name); err == nil {
		return to
	}
	return name
}

func (l *look) abs(p string) string { return filepath.Join(l.root, filepath.FromSlash(p)) }

func (l *look) entries(p string) []entry {
	if len(l.byKey) == 0 {
		return nil // most computers keep nothing, and a scan asks for every folder
	}
	return l.byKey[contract.WideKey(p)]
}

// marked is the entry of a mark, or for one that the list does not know a folder that is kept both ways.
func (l *look) marked(p, id, by string) Folder {
	if f, ok := l.byID[id]; ok {
		return f
	}
	f := Folder{ID: id, SpaceID: l.spaceID, Path: p, State: contract.KeepKept}
	if by != "" {
		f.By = &Holder{DeviceID: by}
	}
	return f
}

// rel is a folder of the disk as a path in the space, when it lies in it. It need not be there, and its name may have other
// letters or another way to the linked folder than the one that Lunafold goes.
func (l *look) rel(abs string) (string, bool) {
	if r, err := filepath.Rel(l.root, abs); err == nil && filepath.IsLocal(r) {
		return clean(filepath.ToSlash(r)), true
	}
	root, err := os.Stat(l.root)
	if err != nil {
		return "", false
	}
	for dir, r := filepath.Clean(abs), ""; ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, root) {
			return clean(filepath.ToSlash(r)), true
		}
		if dir == filepath.Dir(dir) {
			return "", false
		}
		r = filepath.Join(filepath.Base(dir), r)
	}
}

// same says whether a and b, paths in root whose WideKeys are equal, are one path on this disk: equal in NFC, or not two folders
// that are both there. When the disk cannot tell, they are: then the folder stays here.
func same(root, a, b string) bool {
	if norm.NFC.String(a) == norm.NFC.String(b) {
		return true
	}
	if contract.WideKey(a) != contract.WideKey(b) {
		return false
	}
	x, err := os.Lstat(filepath.Join(root, filepath.FromSlash(a)))
	if err != nil {
		return true
	}
	y, err := os.Lstat(filepath.Join(root, filepath.FromSlash(b)))
	return err != nil || os.SameFile(x, y)
}

func inGit(p string) bool {
	return p == ".git" || strings.HasPrefix(p, ".git/") || strings.HasSuffix(p, "/.git") || strings.Contains(p, "/.git/")
}

func clean(rel string) string {
	p := path.Clean(rel)
	if p == "." || p == "/" {
		return ""
	}
	return p
}

func parent(p string) string { return clean(path.Dir(p)) }

func readMark(dir string) (id, by string, ok bool) {
	if info, err := os.Lstat(filepath.Join(dir, ".git")); err == nil && !info.Mode().IsRegular() {
		if id, by, ok = readMarkFile(filepath.Join(dir, ".git", GitMark)); ok {
			return id, by, true
		}
	}
	info, err := os.Lstat(filepath.Join(dir, Mark))
	if err == nil && info.IsDir() {
		id, by, _ = readMarkFile(filepath.Join(dir, filepath.FromSlash(MarkID)))
	}
	return id, by, err == nil
}

// readMarkFile reads a mark. One that is there and cannot be read, or that is empty, counts too: with no id. So does one in a
// folder that nobody may look into: whether it is there cannot be told.
func readMarkFile(name string) (id, by string, ok bool) {
	info, err := os.Lstat(name)
	if err != nil {
		return "", "", errors.Is(err, fs.ErrPermission) && filepath.Base(name) == GitMark
	}
	if !info.Mode().IsRegular() || info.Size() > contract.GitFileMaxBytes {
		return "", "", true
	}
	data, _ := ownfile.Read(name)
	id, rest, _ := strings.Cut(string(data), "\n")
	by, _, _ = strings.Cut(rest, "\n")
	return strings.TrimSpace(id), strings.TrimSpace(by), true
}

// writeMark puts the mark into dir; without that folder there is nothing to mark.
func writeMark(dir string, f Folder) error {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil
	}
	in, err := os.OpenRoot(dir) // on a server the folder is the agent's, and Lunafold is root: no link leads out of it
	if err != nil {
		return err
	}
	defer in.Close()
	text := f.ID + "\n"
	if f.By != nil {
		text += f.By.DeviceID + "\n"
	}
	if git, err := in.Lstat(".git"); err == nil && git.IsDir() {
		return writeMarkFile(in, ".git/"+GitMark, text, info)
	}
	switch mark, err := in.Lstat(Mark); {
	case err == nil && !mark.IsDir():
		return nil // something else has the name: it counts as a mark
	case err != nil:
		if err := in.Mkdir(Mark, 0o755); err != nil {
			return err
		}
		if err := giveTo(in, Mark, info); err != nil {
			return err
		}
	}
	if err := writeMarkFile(in, Mark+"/.gitignore", "*\n", info); err != nil { // first: git never sees the other one
		return err
	}
	return writeMarkFile(in, MarkID, text, info)
}

func writeMarkFile(in *os.Root, name, text string, dir fs.FileInfo) error {
	if info, err := in.Lstat(name); err == nil {
		if !info.Mode().IsRegular() {
			return nil // something else has the name: it counts as a mark, and nothing is written through it
		}
		if have, err := in.ReadFile(name); errors.Is(err, fs.ErrPermission) || err == nil && string(have) == text {
			return nil
		}
	}
	if err := in.WriteFile(name, []byte(text), 0o644); err != nil {
		return err
	}
	return giveTo(in, name, dir)
}

func removeMarks(dir string) error {
	var errs []error
	for _, err := range []error{os.Remove(filepath.Join(dir, ".git", GitMark)), os.RemoveAll(filepath.Join(dir, Mark))} {
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// gitOf is the store of the repository whose files are in dir, "" without a .git there: a folder is the store, a file or a link
// names it. A worktree's is the one that it shares with its repository: the file names <store>/worktrees/<name>.
func gitOf(dir string) (store string, worktree bool) {
	name := filepath.Join(dir, ".git")
	info, err := os.Lstat(name)
	switch {
	case err != nil:
		return "", false
	case info.IsDir():
		return name, false
	case !info.Mode().IsRegular():
		if store, err = filepath.EvalSymlinks(name); err != nil {
			return "", false
		}
		return store, false
	case info.Size() > contract.GitFileMaxBytes:
		return "", false
	}
	data, err := ownfile.Read(name)
	if err != nil {
		return "", false
	}
	to, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return "", false
	}
	store = filepath.FromSlash(strings.TrimSpace(to))
	if !filepath.IsAbs(store) {
		store = filepath.Join(dir, store)
	}
	store = filepath.Clean(store)
	if all := filepath.Dir(store); filepath.Base(all) == "worktrees" {
		return filepath.Dir(all), true
	}
	return store, false
}

// WholeOf says what a click on the folder rel is about: the folder itself, or for a worktree its repository. ok is false when
// rel is only a part of the repository whole, "" for the linked folder: what its files say is in the store of that one too, so
// it cannot be kept alone.
func WholeOf(root, rel string) (whole string, ok bool) {
	l := &look{root: root}
	p := clean(rel)
	for q := p; q != ""; q = parent(q) {
		git, worktree := gitOf(l.abs(q))
		if git == "" {
			if isStore(l.abs(q)) {
				whole = l.about(q)
				return whole, whole == p
			}
			continue
		}
		at, inside := l.rel(git)
		if !inside || covers(q, at) {
			return q, q == p
		}
		whole = l.about(at)
		return whole, worktree && q == p && whole != "" && !inGit(parent(at)) // the store of a submodule is in the one around it
	}
	if git, _ := gitOf(root); git != "" || p == "" {
		return "", false
	}
	return p, true
}

// about is the folder whose files the store at is for: the one around its .git, the one that names it, else a bare one itself.
func (l *look) about(at string) string {
	if i := strings.LastIndex("/"+at+"/", "/.git/"); i >= 0 {
		return at[:max(i-1, 0)]
	}
	for a := at; a != ""; {
		a = parent(a)
		if git, worktree := gitOf(l.abs(a)); git != "" && !worktree {
			if g, ok := l.rel(git); ok && g == at {
				return a
			}
		}
	}
	return at
}

// isStore reports whether dir itself is a store of git, as git tells it.
func isStore(dir string) bool {
	for _, name := range []string{"HEAD", "objects", "refs"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return false
		}
	}
	return true
}
