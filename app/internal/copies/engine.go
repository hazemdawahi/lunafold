//go:build unix

// Package copies is the engine of own copies (contracts/copies.md): a session's own copy of a project as a git worktree
// beside it, the project's check on exactly the commit that is merged, the merge, its undo, and what is kept of a copy
// that goes. It runs git and the project's scripts as the user it runs as, and starts no network access of its own.
//
// Not switched on: only `lunafold copies` uses it.
package copies

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// Engine implements contract.Copies. It keeps nothing in memory: several processes can use one state folder.
type Engine struct {
	deps contract.CopiesDeps
	dir  string   // <state>/copies
	env  []string // of git and of the scripts
}

var _ contract.Copies = (*Engine)(nil)

// New is contract.NewCopies.
func New(deps contract.CopiesDeps) (contract.Copies, error) { return newEngine(deps) }

func newEngine(deps contract.CopiesDeps) (*Engine, error) {
	if deps.StateDir == "" || deps.HasKey == nil {
		return nil, contract.NewError(contract.CodeInvalidRequest, "own copies need a state folder and a key detector")
	}
	if deps.Clock == nil {
		deps.Clock = contract.SystemClock
	}
	if deps.Env == nil {
		deps.Env = os.Environ()
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	e := &Engine{deps: deps, dir: filepath.Join(deps.StateDir, "copies"), env: gitEnv(deps.Env)}
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		return nil, fmt.Errorf("own copies: %w", err)
	}
	return e, nil
}

func (e *Engine) now() int64 { return e.deps.Clock.Now().UnixMilli() }

// ---------------------------------------------------------------------------------------------
// Records: one file for each copy
// ---------------------------------------------------------------------------------------------

// record is <state>/copies/<copyId>.json.
type record struct {
	Version int                `json:"version"`
	Copy    contract.LocalCopy `json:"copy"`
	// Step is what was about to change when the file was written, nil once that is done (copies.md §11).
	Step *step `json:"step,omitempty"`
	// CheckPort is the first port of the check that runs, 0 when none does.
	CheckPort int64 `json:"checkPort,omitempty"`
	// Took is the newest commit of the target that the copy has taken in: what the copy has beside it is its own work.
	Took string `json:"took,omitempty"`
	// Repo is the inode of the repository's folder. It stays when the project gets another name, and a duplicate has another.
	Repo uint64 `json:"repo,omitempty"`

	// lock is the copy's lock, held by who has the record from open. Every git that changes something gets it (gitRun.hold).
	lock *os.File
}

type stepKind string

const (
	stepMake    stepKind = "make"
	stepSave    stepKind = "save"
	stepUpdate  stepKind = "update"
	stepMerge   stepKind = "merge"
	stepUndo    stepKind = "undo"
	stepRemove  stepKind = "remove"
	stepRestore stepKind = "restore"
)

// hasFolder reports whether the copy stands in a state with a folder.
func (r *record) hasFolder() bool {
	return r.Copy.State != contract.CopyStateKept && r.Copy.State != contract.CopyStateSaved
}

// beside is a folder next to the copy's own: ".saved-" for what is kept of it, ".gone-" for what is still to be deleted.
func (r *record) beside(prefix string) string {
	dir, name := filepath.Split(r.Copy.Path)
	return filepath.Join(dir, prefix+name)
}

// step is the change that a process began. Update, merge and undo move Branch, and the folder Dir that has it checked
// out ("" = none), From one commit To another; a save commits what is in Dir on top of From. For a removal KeepBranch is what
// the caller asked for. A restore sets it when the branch was there before, and Dir once the folder is whole, before anything
// of the copy goes back into it.
type step struct {
	Kind       stepKind `json:"kind"`
	Dir        string   `json:"dir,omitempty"`
	Branch     string   `json:"branch,omitempty"`
	From       string   `json:"from,omitempty"`
	To         string   `json:"to,omitempty"`
	KeepBranch bool     `json:"keepBranch,omitempty"`
	StartedAt  int64    `json:"startedAt"`
	// Was is how files of a move stood before it, by path, for those of which nothing says so once git began.
	Was map[string]fileWas `json:"was,omitempty"`
}

func (e *Engine) file(name string) string { return filepath.Join(e.dir, name) }

// load reads the record of a copy: not_found when there is none.
func (e *Engine) load(id string) (*record, error) {
	notFound := contract.Errorf(contract.CodeNotFound, "there is no copy %q here", id)
	if ulid, ok := strings.CutPrefix(id, contract.IDPrefixCopy); !ok || !contract.IsULID(ulid) {
		return nil, notFound
	}
	data, err := os.ReadFile(e.file(id + ".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, notFound
	}
	if err != nil {
		return nil, fmt.Errorf("own copies: %w", err)
	}
	r := &record{}
	if err := json.Unmarshal(data, r); err != nil {
		return nil, fmt.Errorf("own copies: %s: %w", id, err)
	}
	return r, nil
}

// store writes the record. It is on the disk when store returns, so a change that follows can be put right.
func (e *Engine) store(r *record) error {
	r.Version, r.Copy.UpdatedAt = 1, e.now()
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("own copies: %w", err)
	}
	if err := config.WriteFileAtomic(e.file(r.Copy.CopyID+".json"), append(data, '\n'), 0o600); err != nil {
		return err
	}
	if e.deps.Changed != nil {
		e.deps.Changed(r.Copy)
	}
	return nil
}

// forget deletes what is stored of a copy, the lock last: who gets that lock afterwards finds no record.
func (e *Engine) forget(id string) error {
	for _, ext := range []string{".log", ".index", ".index.lock", ".json", ".lock"} {
		if err := os.Remove(e.file(id + ext)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("own copies: %w", err)
		}
	}
	return nil
}

// all reads every record, newest first. One that cannot be read is logged and left alone.
func (e *Engine) all() ([]*record, error) {
	entries, err := os.ReadDir(e.dir)
	if err != nil {
		return nil, fmt.Errorf("own copies: %w", err)
	}
	var out []*record
	for _, en := range entries {
		id, ok := strings.CutSuffix(en.Name(), ".json")
		if !ok || !strings.HasPrefix(id, contract.IDPrefixCopy) {
			continue
		}
		r, err := e.load(id)
		if err != nil {
			e.deps.Logger.Warn("a copy's record cannot be read", "copyId", id, "err", err)
			continue
		}
		out = append(out, r)
	}
	slices.Reverse(out) // an id starts with its time, and ReadDir sorts by name
	return out, nil
}

// ---------------------------------------------------------------------------------------------
// Locks
// ---------------------------------------------------------------------------------------------

// newLock is held while a name, a folder or ports for a copy or a check are chosen.
const newLock = "new"

// turnLock is held during a check and the merge after it: one at a time in a repository (copies.md §8).
func turnLock(p project) string { return p.key() }

// letGo lets a lock go. Closing alone can be too late for the next call: a program that this process starts at the same
// moment has the file open as well, until it begins to run.
func letGo(lock *os.File) {
	if lock != nil {
		_ = unix.Flock(int(lock.Fd()), unix.LOCK_UN)
		lock.Close()
	}
}

// tryLock takes the lock of that name, a copy's id or one of the two above. The lock ends with the process, however it
// ends, and with every git that holds it too. nil: another process has it.
func (e *Engine) tryLock(name string) (*os.File, error) {
	f, err := os.OpenFile(e.file(name+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("own copies: %w", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, nil
		}
		return nil, fmt.Errorf("own copies: lock %s: %w", name, err)
	}
	return f, nil
}

// lock is tryLock that waits until ctx ends.
func (e *Engine) lock(ctx context.Context, name string) (*os.File, error) {
	for {
		if f, err := e.tryLock(name); f != nil || err != nil {
			return f, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// open takes the lock of a copy (busy when another command has it), puts right what a dead process left of it and of the
// project's other copies, and returns its record and project. done lets the lock go.
func (e *Engine) open(ctx context.Context, id string) (r *record, p project, done func(), err error) {
	if r, err = e.load(id); err != nil {
		return nil, p, nil, err
	}
	if !r.home() {
		e.seek(ctx, r)
	}
	f, err := e.tryLock(id)
	if err != nil {
		return nil, p, nil, err
	}
	if f == nil {
		return nil, p, nil, contract.RefuseCopy(contract.CopyRefusalBusy, nil, "another command works on %s", r.Copy.Title)
	}
	if r, err = e.load(id); err == nil { // again: it may have changed before the lock was free
		r.lock = f
		if p, err = e.projectAt(ctx, r.Copy.Project); err == nil {
			err = e.settle(ctx, p, r)
		} else if !exists(r.Copy.Project) {
			err = contract.RefuseCopy(contract.CopyRefusalNoRepository, nil, "the project of %s is not at %s any more. Call this once in its folder, wherever that is now", r.Copy.Title, r.Copy.Project)
		}
		if err == nil {
			_, err = e.load(id) // not_found: there was nothing of it to put right
		}
	}
	if err != nil {
		letGo(f)
		return nil, p, nil, err
	}
	e.settleOthers(ctx, p)
	return r, p, func() { letGo(f) }, nil
}

// settle puts right what a dead process left of a copy whose lock is held here, and what somebody did with its folder
// (copies.md §10, §11).
func (e *Engine) settle(ctx context.Context, p project, r *record) error {
	for _, ext := range []string{".index", ".index.lock"} { // an index of our own, with the lock file of the git that died in it
		_ = os.Remove(e.file(r.Copy.CopyID + ext))
	}
	if s := r.Step; s != nil && (s.Kind == stepMake || s.Kind == stepRemove || s.Kind == stepRestore) {
		if err := e.dropRefLocks(ctx, p, r); err != nil {
			return err
		}
		switch s.Kind {
		case stepMake:
			return e.unmake(ctx, p, r)
		case stepRemove:
			return e.finishRemove(ctx, p, r)
		}
		return e.unrestore(ctx, p, r)
	}
	e.dropGone(r)
	there, err := e.reach(ctx, p, r)
	if err != nil {
		return err
	}
	if r.Step != nil {
		err = e.finishMove(ctx, p, r)
	} else if r.Copy.State == contract.CopyStateChecking {
		err = e.dropCheck(p, r)
	}
	switch {
	case err != nil || there == r.hasFolder():
		return err
	case there: // the folder is back
		return e.takePorts(ctx, func(port int64) error {
			r.stands(contract.CopyStateWorking)
			r.Copy.PortBase, r.Copy.SavedUntil = port, nil
			return e.store(r)
		})
	}
	// Somebody deleted the folder. What the repository has of its worktree stays: a folder that was only away, or that comes
	// back from the bin, is found again.
	beside, err := "", error(nil)
	if r.hasFolder() {
		if beside, err = e.staged(ctx, p, r); err != nil {
			return err
		}
	}
	tip, err := e.nameCommits(ctx, p, r, beside)
	if err != nil {
		return err
	}
	if tip == "" {
		return e.forget(r.Copy.CopyID)
	}
	return e.went(r, true)
}

// dropRefLocks deletes the lock files that a killed git left at the refs of a copy that was made, removed or brought back.
func (e *Engine) dropRefLocks(ctx context.Context, p project, r *record) error {
	saved := filepath.Join(p.common, filepath.FromSlash(savedRefs), r.Copy.CopyID) // nobody else changes these
	files, _ := os.ReadDir(saved)
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".lock") {
			if err := os.Remove(filepath.Join(saved, f.Name())); err != nil {
				return fmt.Errorf("own copies: %w", err)
			}
		}
	}
	return e.dropLocks(ctx, p, step{Branch: r.Copy.Branch, StartedAt: r.Step.StartedAt})
}

// settleOthers settles the project's copies whose process died, before something else changes the project. One that a
// command works on is left alone, and one that fails is logged.
func (e *Engine) settleOthers(ctx context.Context, p project) {
	recs, err := e.all()
	if err != nil {
		e.deps.Logger.Warn("own copies: reading the records", "err", err)
		return
	}
	for _, r := range recs {
		if r.Copy.Project != p.dir || r.Step == nil && r.Copy.State != contract.CopyStateChecking {
			continue
		}
		f, err := e.tryLock(r.Copy.CopyID)
		if f == nil {
			continue // its command lives, or the lock cannot be had now (err)
		}
		if r, err = e.load(r.Copy.CopyID); err == nil {
			r.lock = f
			err = e.settle(ctx, p, r)
		}
		if err != nil {
			e.deps.Logger.Warn("own copies: putting right a copy whose process died", "err", err)
		}
		letGo(f)
	}
}

// ---------------------------------------------------------------------------------------------
// Projects
// ---------------------------------------------------------------------------------------------

// project is a working tree that copies are made of, and the repository it belongs to.
type project struct {
	dir    string // its top folder
	common string // the repository's .git, which all its worktrees share
}

// key names the repository in the lock and the approvals.
func (p project) key() string { return digest(p.common) }

// lockReason, followed by the copy's id, is the reason of a worktree's lock: so the repository itself names its copies
// (copies.md §2).
const lockReason = "lunafold copy "

// savedRefs, followed by the copy's id, is where the commits of a copy that went are named (copies.md §10).
const savedRefs = "refs/lunafold/saved/"

// worktree is where the repository keeps what belongs to the copy's worktree alone. Git names it after the copy's folder
// when it makes it, and keeps that name wherever the folder goes.
func (p project) worktree(r *record) string {
	return filepath.Join(p.common, "worktrees", r.Copy.Name+"-"+r.Copy.CopyID[len(r.Copy.CopyID)-6:])
}

// readFile reads a regular file. A pipe would never end.
func readFile(path string) ([]byte, error) {
	if fi, err := os.Lstat(path); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, fs.ErrInvalid
	}
	return os.ReadFile(path)
}

// link is what the .git file of a worktree's folder names, "" when dir has no such file.
func link(dir string) string {
	text, _ := readFile(filepath.Join(dir, ".git"))
	to, ok := strings.CutPrefix(strings.TrimSpace(string(text)), "gitdir: ")
	if !ok {
		return ""
	}
	if !filepath.IsAbs(to) {
		to = filepath.Join(dir, to)
	}
	return to
}

// lockedFor is the id of the copy that the lock of a worktree names, "" for none.
func lockedFor(worktree string) string {
	reason, _ := os.ReadFile(filepath.Join(worktree, "locked"))
	id, ok := strings.CutPrefix(strings.TrimSpace(string(reason)), lockReason)
	if !ok {
		return ""
	}
	return id
}

// named are the ids of the copies that a project's repository names: in the locks of their worktrees, and in savedRefs.
func (e *Engine) named(ctx context.Context, p project) map[string]bool {
	ids := map[string]bool{}
	worktrees, _ := os.ReadDir(filepath.Join(p.common, "worktrees"))
	for _, w := range worktrees {
		ids[lockedFor(filepath.Join(p.common, "worktrees", w.Name()))] = true
	}
	refs, err := e.git(ctx, p.dir, "for-each-ref", "--format=%(refname)", savedRefs)
	if err != nil {
		e.deps.Logger.Warn("own copies: reading a repository's saved copies", "err", err)
	}
	for ref := range strings.Lines(refs) {
		id, _, _ := strings.Cut(strings.TrimPrefix(ref, savedRefs), "/")
		ids[id] = true
	}
	return ids
}

// projectAt finds the project around dir. For a copy, or a folder in one, that is the project it was made of.
func (e *Engine) projectAt(ctx context.Context, dir string) (project, error) {
	out, err := e.git(ctx, dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir", "--git-dir")
	if exitCode(err) > 0 || errors.Is(err, fs.ErrNotExist) {
		return project{}, contract.RefuseCopy(contract.CopyRefusalNoRepository, nil, "%s is in no folder of a git repository", dir)
	}
	if err != nil {
		return project{}, err
	}
	at := append(strings.SplitN(strings.TrimSuffix(out, "\n"), "\n", 3), "", "")
	if strings.Count(out, "\n") > 3 { // git has no -z here
		return project{}, contract.RefuseCopy(contract.CopyRefusalNoPlace, nil, "the name of the folder %q, or of one above it, has a line break", dir)
	}
	p, id := project{dir: at[0], common: at[1]}, lockedFor(at[2])
	recs, err := e.all()
	if err != nil {
		return project{}, err
	}
	for _, r := range recs {
		if r.Copy.CopyID != id && r.Copy.Path != p.dir {
			continue
		}
		if !exists(r.Copy.Path) { // somebody moved the copy: git learns its new place here, and reach from git
			if _, err := e.git(ctx, p.dir, "worktree", "repair"); err != nil {
				e.deps.Logger.Warn("own copies: a copy that was moved", "copyId", r.Copy.CopyID, "err", err)
			}
		}
		p.dir = r.Copy.Project
		break
	}
	return p, nil
}

// reach finds the folder of a copy and sets the links between it and the repository right: both break when the project or
// the copy gets another place (copies.md §11). false: it has no folder.
func (e *Engine) reach(ctx context.Context, p project, r *record) (bool, error) {
	own := p.worktree(r)
	text, err := os.ReadFile(filepath.Join(own, "gitdir"))
	if err != nil {
		if r.hasFolder() && link(r.Copy.Path) != "" {
			return false, contract.RefuseCopy(contract.CopyRefusalNoRepository, nil, "the repository of %s does not know the folder %s any more. "+
				"Take what you need from there and delete it", r.Copy.Title, r.Copy.Path)
		}
		return false, nil
	}
	seen := strings.TrimSpace(string(text)) // the folder's .git, as git knows it
	if !filepath.IsAbs(seen) {
		seen = filepath.Join(own, seen)
	}
	for _, dir := range []string{r.Copy.Path, filepath.Dir(seen)} {
		to := link(dir)
		if filepath.Base(to) != filepath.Base(own) {
			continue
		}
		if dir == r.Copy.Path && samePlace(to, own) && samePlace(dir, filepath.Dir(seen)) {
			return true, nil
		}
		_, err := e.gitWith(ctx, gitRun{dir: p.dir, hold: r.lock}, "worktree", "repair", dir)
		if err != nil { // after this folder's it sets all others right, and stops at the first one that it cannot write into
			err = config.WriteFileAtomic(filepath.Join(dir, ".git"), []byte("gitdir: "+own+"\n"), 0o644)
		}
		if !samePlace(link(dir), own) {
			return false, errors.Join(fmt.Errorf("own copies: the links between %s and its repository cannot be set right", dir), err)
		}
		r.Copy.Path = dir
		return true, e.store(r)
	}
	return false, nil
}

func samePlace(a, b string) bool {
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(x, y)
}

// home reports whether the copy's project is where the record says, with the repository that the copy's folder names.
func (r *record) home() bool {
	to := link(r.Copy.Path)
	return exists(r.Copy.Project) && (to == "" || exists(to))
}

// seek looks for the project of a copy that is not at home: a folder beside the old place with the same repository. A
// duplicate has all that is in it, and is none (record.Repo).
func (e *Engine) seek(ctx context.Context, r *record) {
	above := filepath.Dir(r.Copy.Project)
	dirs, _ := os.ReadDir(above)
	var found []string
	for _, d := range dirs {
		at := project{dir: filepath.Join(above, d.Name()), common: filepath.Join(above, d.Name(), ".git")}
		if lockedFor(at.worktree(r)) == r.Copy.CopyID && inode(at.common) == r.Repo {
			found = append(found, at.dir)
		}
	}
	if len(found) != 1 {
		return
	}
	if p, err := e.projectAt(ctx, found[0]); err == nil {
		e.follow(ctx, p)
	}
}

// inode is the number of a file on its disk, 0 when there is none.
func inode(path string) uint64 {
	var st unix.Stat_t
	if unix.Stat(path, &st) != nil {
		return 0
	}
	return st.Ino
}

// follow takes over the copies of a project that was renamed or moved: its repository names them, and the one at the old
// place does not, if there still is one. So the copies of a project that was duplicated stay with the original. On a disk
// that takes "shop" and "Shop" for one name, the old place can also be the project itself.
func (e *Engine) follow(ctx context.Context, p project) {
	recs, err := e.all()
	if err != nil {
		e.deps.Logger.Warn("own copies: reading the records", "err", err)
		return
	}
	var ids map[string]bool
	for _, r := range recs {
		if r.Copy.Project == p.dir {
			continue
		}
		if ids == nil {
			ids = e.named(ctx, p)
		}
		if !ids[r.Copy.CopyID] {
			continue
		}
		if old, err := e.projectAt(ctx, r.Copy.Project); err == nil && old.dir != p.dir && e.named(ctx, old)[r.Copy.CopyID] {
			continue
		}
		f, err := e.tryLock(r.Copy.CopyID)
		if f == nil {
			continue // its command lives, or the lock cannot be had now (err)
		}
		if r, err = e.load(r.Copy.CopyID); err == nil {
			r.Copy.Project, r.Repo = p.dir, inode(p.common)
			copies, name := filepath.Split(r.Copy.Path)
			for _, dir := range []string{filepath.Join(filepath.Dir(p.dir), filepath.Base(copies)), p.dir + ".copies"} {
				if !exists(copies) && exists(dir) { // the copies went along
					r.Copy.Path = filepath.Join(dir, name)
				}
			}
			err = e.store(r)
		}
		if err != nil {
			e.deps.Logger.Warn("own copies: following a project that was moved", "err", err)
		}
		letGo(f)
	}
}

// digest is the SHA-256 of the parts, each with its length, in lowercase hex.
func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d\n%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}
