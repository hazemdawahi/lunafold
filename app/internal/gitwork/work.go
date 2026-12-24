package gitwork

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ErrNoCommit is the answer for a folder whose branch has no commit yet: there is nothing that a save could stand on.
var ErrNoCommit = errors.New("git work: the folder has no commit yet")

// Kind is what git makes of a file that Save asks about.
type Kind int

const (
	New     Kind = iota + 1 // git does not have it yet
	Edited                  // git has it, with another content
	Ignored                 // git leaves it out
)

// SaveOptions says what Save saves, and where.
type SaveOptions struct {
	Dir     string // the top folder of a working tree
	Ref     string // below refs/lunafold/. Two saves of one Ref never run at once: that is the caller's part
	Head    string // the commit the work stands on; "": what FolderHead says
	Message string
	Index   string // where the private index goes, absolute; "": a temporary file
	// LeaveOut reports what stays out of the commit: what the file sync keeps on this device (state.md §10.1 to §10.3, with
	// the copies of secret files and settings that hold a key), and what is too large. Save asks for each file that is new
	// or has another content, and for a new one first for the folders above it, with a "/" at the end. Where git ignores a
	// file, false says that the file sync has it all the same: then Save names it, and leaves it out too.
	LeaveOut func(path string, size int64, kind Kind) bool
	Now      time.Time // the commit's time; zero: git's clock
}

// Saved is what a save found.
type Saved struct {
	Commit  string // names all of the folder's work; it is Head when there is none
	Head    string
	Branch  string // "" when the folder is on no branch
	Changed bool   // false: the last save had it all, and nothing was written
	// LeftOut names what Commit has not, or not as it is in the folder; a folder has a "/" at the end. These are files that may
	// not be in it, that the owner hid from git, that git cannot read, does not take or keeps in another form, or that git
	// ignores and the file sync has; and repositories and other worktrees inside the folder with work of their own.
	LeftOut []string
	// InTheMiddleOf is "", or merge, rebase, cherry-pick, revert, bisect, or conflicts without one of these. The files are
	// saved as they are; that git was in the middle of it is not.
	InTheMiddleOf string
	// Aside is the commit of the changes that git put aside for this merge or rebase (autostash), or "". The files in the
	// folder are without them. Commit has it as its second parent.
	Aside string
}

// Save makes a commit of everything in a folder that is not committed, and lets o.Ref name it (D-826). Its first parent is
// Head. Nothing in the folder changes: no file, not its index, HEAD, branch and logs. What was staged is saved as a change
// like all others, and an empty folder is not saved. On a disk that ignores case, a file of which only the case of the
// name changed keeps its old name: git sees no change there.
func Save(ctx context.Context, g Git, o SaveOptions) (Saved, error) {
	if !strings.HasPrefix(o.Ref, "refs/lunafold/") {
		return Saved{}, fmt.Errorf("git work: %q is no ref of a save", o.Ref)
	}
	if o.LeaveOut == nil {
		return Saved{}, errors.New("git work: no function that says what stays out")
	}
	f, err := open(ctx, g, o.Dir)
	if err != nil {
		return Saved{}, err
	}
	if o.Head == "" {
		if o.Head, _, err = f.head(ctx); err != nil {
			return Saved{}, err
		}
	}
	s := saving{folder: f, o: o}
	if s.saved.Head, s.headTree, err = f.commit(ctx, o.Head); err != nil {
		return Saved{}, err
	}
	if s.saved.InTheMiddleOf, s.saved.Aside, err = f.inTheMiddleOf(ctx); err != nil {
		return Saved{}, err
	}
	branch, err := f.git(ctx, "", "symbolic-ref", "-q", "HEAD")
	if err != nil && exitCode(err) != 1 { // 1: on no branch
		return Saved{}, err
	}
	s.saved.Branch = strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/")

	drop, err := f.private(o.Index)
	if err != nil {
		return Saved{}, err
	}
	defer drop()
	// A `git gc` that takes new objects or their folders away can be in the way once, and so can a program that writes a file
	// while git reads it, or an object that nobody can read. The second time all is made again.
	if err = s.make(ctx, nil); failed(err) || len(s.broken) > 0 {
		err = s.make(ctx, []string{"GIT_AUTHOR_NAME=Lunafold", "GIT_AUTHOR_EMAIL=lunafold@localhost", "GIT_COMMITTER_NAME=Lunafold", "GIT_COMMITTER_EMAIL=lunafold@localhost"})
	}
	if err != nil {
		return Saved{}, err
	}
	return s.saved, nil
}

// FolderHead is the commit that a folder is at: the last one in its own log of HEAD. HEAD itself names a branch, and the
// sync of another machine can move or delete that one while the folder stays as it is. logged is false when there is no
// such log: then it is what HEAD names, and a caller that knows the commit of its last save trusts that more.
func FolderHead(ctx context.Context, g Git, dir string) (commit string, logged bool, err error) {
	f, err := open(ctx, g, dir)
	if err != nil {
		return "", false, err
	}
	return f.head(ctx)
}

// ---------------------------------------------------------------------------------------------
// A folder of git
// ---------------------------------------------------------------------------------------------

const gitlink = "160000" // the mode of a repository inside: a commit has only its name

type folder struct {
	g             Git
	dir           string // without a link in it
	own, common   string // its git folder, and the repository's: two for a worktree
	env           []string
	index         string   // the private index
	folds         bool     // the disk takes names for the same that differ only in case
	links, sparse bool     // core.symlinks and core.sparseCheckout
	forNew        []string // settings with which git takes a new file
}

func open(ctx context.Context, g Git, dir string) (*folder, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err == nil {
		dir, err = filepath.Abs(dir)
	}
	if err != nil {
		return nil, fmt.Errorf("git work: %w", err)
	}
	f := &folder{g: g, dir: dir, env: top(dir)}
	out, err := f.git(ctx, "", "rev-parse", "--is-inside-work-tree", "--show-prefix", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	own, ok := strings.CutPrefix(strings.TrimSuffix(out, "\n"), "true\n\n")
	if !ok { // core.worktree can name any other folder of the computer
		return nil, fmt.Errorf("git work: %s is not the top folder of a working tree", dir)
	}
	f.own, f.common = own, own
	if to, err := os.ReadFile(filepath.Join(own, "commondir")); err == nil {
		f.common = from(own, strings.TrimSpace(string(to)))
	}

	// Hooks that git's configuration names run whatever core.hooksPath says (git 2.54). Their names can hold a "=", so -c
	// cannot turn them off, and bytes that are not UTF-8: git finds these only without the owner's language.
	out, err = f.run(ctx, []string{"LC_ALL=C"}, "", "config", "-z", "--get-regexp", `^(hook\..*\.command|core\.(filemode|symlinks|sparsecheckout))$`)
	if err != nil && exitCode(err) != 1 { // 1: there is none
		return nil, err
	}
	n := 0
	give := func(key string, value bool) {
		f.env = append(f.env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n, key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%t", n, value))
		n++
	}
	is := map[string]bool{"core.filemode": true, "core.symlinks": true}
	for _, line := range fields([]byte(out)) {
		key, value, set := strings.Cut(line, "\n")
		if hook, ok := strings.CutSuffix(key, ".command"); ok {
			give(hook+".enabled", false)
		} else {
			is[key] = !set || !slices.Contains([]string{"false", "no", "off", "0", ""}, strings.ToLower(value))
		}
	}
	f.links, f.sparse = is["core.symlinks"], is["core.sparsecheckout"]

	// The configuration can come from another machine, so what this disk does is asked here.
	a, errA := os.Lstat(f.at(".git"))
	b, errB := os.Lstat(f.at(".GIT"))
	f.folds = errA == nil && errB == nil && os.SameFile(a, b)
	give("core.ignoreCase", f.folds)
	written, err := os.Stat(f.at(".git/HEAD"))
	if err != nil {
		written, err = os.Stat(f.at(".git")) // a file in a worktree
	}
	if runtime.GOOS == "windows" || err == nil && written.Mode()&0o100 != 0 {
		give("core.fileMode", false) // a disk without modes, such as exFAT, shows every file as a program, also one of git's
	} else if !is["core.filemode"] {
		f.forNew = []string{"-c", "core.fileMode=true"}
	}
	f.env = append(f.env, "GIT_CONFIG_COUNT="+strconv.Itoa(n))
	return f, nil
}

// from is a path as a file of git in dir names it.
func from(dir, to string) string {
	if filepath.IsAbs(to) {
		return to
	}
	return filepath.Join(dir, to)
}

func (f *folder) at(name string) string { return filepath.Join(f.dir, filepath.FromSlash(name)) }

func (f *folder) run(ctx context.Context, env []string, stdin string, args ...string) (string, error) {
	r := Run{Dir: f.dir, Env: slices.Concat(f.env, env), Args: slices.Concat(settings, args)}
	if stdin != "" {
		r.Stdin = []byte(stdin)
	}
	out, err := f.g(ctx, r)
	return string(out), err
}

// git runs with the folder's own index, gitIn with the private one.
func (f *folder) git(ctx context.Context, stdin string, args ...string) (string, error) {
	return f.run(ctx, nil, stdin, args...)
}

func (f *folder) gitIn(ctx context.Context, stdin string, args ...string) (string, error) {
	return f.run(ctx, []string{"GIT_INDEX_FILE=" + f.index}, stdin, args...)
}

// commit is the id of the commit that name names, and of its tree.
func (f *folder) commit(ctx context.Context, name string) (id, tree string, err error) {
	if strings.HasPrefix(name, "-") { // an option for git
		return "", "", fmt.Errorf("git work: %q is no commit", name)
	}
	out, err := f.git(ctx, "", "rev-parse", name+"^{commit}", name+"^{tree}")
	ids := strings.Fields(out)
	if err != nil || len(ids) != 2 {
		return "", "", cmp.Or(err, fmt.Errorf("git work: %q is no commit", name))
	}
	return ids[0], ids[1], nil
}

var idRe = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

func (f *folder) head(ctx context.Context) (string, bool, error) {
	// From the file: HEAD@{0} is the branch's new commit for some versions of git, and `git log -g` fails when the branch or
	// its commit is not here.
	log, err := os.ReadFile(filepath.Join(f.own, "logs", "HEAD"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", false, fmt.Errorf("git work: %w", err)
	}
	log = log[:strings.LastIndexByte(string(log), '\n')+1] // a line that is half there does not count
	lines := strings.Split(string(log), "\n")
	if words := strings.Fields(lines[max(len(lines)-2, 0)]); len(words) > 1 && idRe.MatchString(words[1]) && !isZero(words[1]) {
		return words[1], true, nil
	}
	if exists(filepath.Join(f.common, "reftable")) { // this format has its logs elsewhere
		out, err := f.git(ctx, "", "rev-list", "-g", "-n1", "HEAD")
		if id := strings.TrimSpace(out); err == nil && id != "" {
			return id, true, nil
		}
		if err != nil && exitCode(err) < 0 {
			return "", false, err
		}
	}
	out, err := f.git(ctx, "", "rev-parse", "-q", "--verify", "HEAD^{commit}")
	if exitCode(err) > 0 {
		return "", false, ErrNoCommit
	}
	return strings.TrimSpace(out), false, err
}

// inTheMiddleOf says what git is in the middle of there, and which commit has the changes that it put aside for it.
func (f *folder) inTheMiddleOf(ctx context.Context) (what, aside string, err error) {
	aside = "MERGE_AUTOSTASH"
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		if exists(filepath.Join(f.own, dir)) {
			what = "rebase"
			if id, err := os.ReadFile(filepath.Join(f.own, dir, "autostash")); err == nil && idRe.Match(bytes.TrimSpace(id)) {
				aside = string(bytes.TrimSpace(id))
			}
		}
	}
	// Some of these are no files in a repository of the format reftable.
	out, err := f.git(ctx, aside+"\nMERGE_HEAD\nCHERRY_PICK_HEAD\nREVERT_HEAD\n", "cat-file", "--batch-check=%(objecttype) %(objectname)")
	if err != nil {
		return "", "", err
	}
	aside = ""
	for i, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if id, ok := strings.CutPrefix(line, "commit "); ok && i == 0 {
			aside = id
		} else if ok {
			what = cmp.Or(what, []string{"", "merge", "cherry-pick", "revert"}[i])
		}
	}
	if todo, err := os.ReadFile(filepath.Join(f.own, "sequencer", "todo")); err == nil && what == "" { // between two of several commits
		if what = "cherry-pick"; strings.HasPrefix(string(todo), "revert") {
			what = "revert"
		}
	}
	if what == "" && exists(filepath.Join(f.own, "BISECT_LOG")) {
		what = "bisect"
	}
	return what, aside, nil
}

// private chooses the place of the private index. drop deletes it, with the lock of a git that was killed.
func (f *folder) private(index string) (drop func(), err error) {
	if f.index = index; index != "" {
		return func() { _, _ = os.Remove(index), os.Remove(index+".lock") }, nil
	}
	dir, err := os.MkdirTemp("", "lunafold-index-")
	if err != nil {
		return nil, fmt.Errorf("git work: %w", err)
	}
	f.index = filepath.Join(dir, "index")
	return func() { _ = os.RemoveAll(dir) }, nil
}

// copyIndex makes the private index a copy of the folder's, with its time. By the time git knows which files it has to
// read, since they can have changed in the moment after it wrote the index. Where the folder has no index, or one that was
// cut off, as after a power cut, the private one is made of head, and lost is true.
func (f *folder) copyIndex(ctx context.Context, head string) (lost bool, err error) {
	for _, old := range []string{f.index, f.index + ".lock"} { // of a save that was killed
		if err := os.Remove(old); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, fmt.Errorf("git work: %w", err)
		}
	}
	var data []byte
	var fi fs.FileInfo
	index, err := os.Open(filepath.Join(f.own, "index"))
	if err == nil {
		defer index.Close()
		if data, err = io.ReadAll(index); err == nil {
			fi, err = index.Stat() // git replaces the file, it never writes into it
		}
	}
	if errors.Is(err, fs.ErrNotExist) || err == nil && !sound(data, len(head)/2) {
		_, err = f.gitIn(ctx, "", "read-tree", head)
		return true, err
	}
	if err == nil {
		err = os.WriteFile(f.index, data, 0o600)
	}
	if err == nil {
		err = os.Chtimes(f.index, fi.ModTime(), fi.ModTime())
	}
	if err != nil {
		return false, fmt.Errorf("git work: %w", err)
	}
	return false, nil
}

// sound reports whether an index is whole. It ends with a checksum of size bytes over the rest, or with as many zeros
// (index.skipHash); more zeros than that and what fills up a name are a hole. Git itself reads a cut one without an error.
func sound(index []byte, size int) bool {
	rest := len(index) - size
	if rest < 0 {
		return false
	}
	if zeros := len(index) - len(bytes.TrimRight(index, "\x00")); zeros >= size {
		return zeros <= size+8
	}
	if size == sha256.Size {
		sum := sha256.Sum256(index[:rest])
		return bytes.Equal(sum[:], index[rest:])
	}
	sum := sha1.Sum(index[:rest])
	return bytes.Equal(sum[:], index[rest:])
}

// change is a path as `git diff --raw` names it, with the mode and the object of its two sides.
type change struct {
	path, status               string
	oldMode, newMode, old, new string
}

func changes(out string) ([]change, error) {
	f := fields([]byte(out))
	var all []change
	for i := 0; i+1 < len(f); i += 2 {
		w := strings.Fields(strings.TrimPrefix(f[i], ":"))
		if len(w) != 5 {
			return nil, fmt.Errorf("git work: git named a change as %q", f[i])
		}
		all = append(all, change{path: f[i+1], status: w[4][:1], oldMode: w[0], newMode: w[1], old: w[2], new: w[3]})
	}
	return all, nil
}

// staged is what differs between the private index and head, edited what differs between the folder and that index.
func (f *folder) staged(ctx context.Context, head string) ([]change, error) {
	out, err := f.gitIn(ctx, "", "diff-index", "--cached", "--raw", "-z", "--no-abbrev", "--no-renames", "--no-relative", "--ignore-submodules=none", head)
	if err != nil {
		return nil, err
	}
	return changes(out)
}

func (f *folder) edited(ctx context.Context) ([]change, error) {
	// Not `git ls-files -m -d`: that one follows a link that stands where a folder was.
	out, err := f.gitIn(ctx, "", "diff-files", "--raw", "-z", "--no-abbrev", "--no-renames", "--no-relative", "--ignore-submodules=dirty")
	if err != nil {
		return nil, err
	}
	return changes(out)
}

// untracked lists the files that git neither has nor ignores. A repository inside has a "/" at the end. closed are the
// folders that cannot be opened: git says no more of them than a warning, and goes on.
func (f *folder) untracked(ctx context.Context) (names, closed []string, err error) {
	var said bytes.Buffer
	out, err := f.g(ctx, Run{Dir: f.dir, Env: slices.Concat(f.env, []string{"GIT_INDEX_FILE=" + f.index, "LC_ALL=C"}),
		Args: slices.Concat(settings, []string{"ls-files", "-z", "-o", "--exclude-standard"}), Stderr: &said})
	for line := range strings.Lines(said.String()) {
		if _, name, ok := strings.Cut(line, "could not open directory '"); ok {
			if end := strings.LastIndex(name, "': "); end > 0 {
				closed = append(closed, strings.TrimSuffix(name[:end], "/")+"/")
			}
		}
	}
	return fields(out), closed, err
}

// entry is a file as an index has it. By its tag git does not look at the file in the folder: a small letter means that it
// takes the file for unchanged, S that the file is not there, as in a sparse checkout. M is one side of a conflict.
type entry struct {
	path, mode, id string
	tag            byte
}

func (f *folder) entries(ctx context.Context) ([]entry, error) {
	out, err := f.gitIn(ctx, "", "ls-files", "-z", "-v", "-s")
	if err != nil {
		return nil, err
	}
	var all []entry
	for _, line := range fields([]byte(out)) {
		info, name, ok := strings.Cut(line, "\t")
		w := strings.Fields(info)
		if !ok || len(w) != 4 {
			return nil, fmt.Errorf("git work: git named a file as %q", line)
		}
		all = append(all, entry{path: name, tag: w[0][0], mode: w[1], id: w[2]})
	}
	return all, nil
}

// hidden names the files that are not looked at, and where that can hide a change.
func (f *folder) hidden(entries []entry) (names []string) {
	for _, e := range entries {
		if e.tag >= 'a' && e.tag != 's' || (e.tag == 'S' || e.tag == 's') && exists(f.at(e.path)) {
			names = append(names, e.path)
		}
	}
	return names
}

// apart is edited without what is no change. Where two names differ only in case and the disk has one file for both, as
// with the sources of Linux on a Mac, git calls the one changed that the file is not. both are the names of a file that is
// neither.
func (f *folder) apart(ctx context.Context, entries []entry) (edited []change, both []string, err error) {
	all, err := f.edited(ctx)
	if err != nil || !f.folds {
		return all, nil, err
	}
	group := map[string][]string{} // by what the disk makes of a name
	for _, c := range all {
		group[contract.APFSKey(c.path)] = nil
	}
	twins := false
	for _, e := range entries {
		key := contract.APFSKey(e.path)
		if names, ok := group[key]; ok && !slices.Contains(names, e.path) {
			group[key], twins = append(names, e.path), twins || len(names) > 0
		}
	}
	if !twins {
		return all, nil, nil
	}
	if err := f.refresh(ctx); err != nil {
		return nil, nil, err
	}
	if all, err = f.edited(ctx); err != nil {
		return nil, nil, err
	}
	changed := map[string]bool{}
	for _, c := range all {
		changed[c.path] = true
	}
	for _, c := range all {
		names := group[contract.APFSKey(c.path)]
		if len(names) < 2 || c.status == "D" {
			edited = append(edited, c)
		} else if !slices.ContainsFunc(names, func(name string) bool { return !changed[name] }) {
			both = append(both, c.path)
		}
	}
	return edited, both, nil
}

// refresh makes a file that only has a new time no change in the private index.
func (f *folder) refresh(ctx context.Context) error {
	if _, err := f.gitIn(ctx, "", "update-index", "-q", "--refresh"); err != nil && exitCode(err) != 1 {
		return err
	}
	return nil
}

// look makes git look at the named files again, in the folder's index or the private one.
func look(ctx context.Context, git func(ctx context.Context, stdin string, args ...string) (string, error), names []string) error {
	for _, flag := range []string{"--no-assume-unchanged", "--no-skip-worktree"} {
		if len(names) > 0 {
			if _, err := git(ctx, lines(names), "update-index", "-z", flag, "--stdin"); err != nil {
				return err
			}
		}
	}
	return nil
}

// whole reports with an error that git cannot read an object of commit, and names those that are there and broken or that
// are missing. head and what it holds count as there.
func (f *folder) whole(ctx context.Context, commit, head string) (broken []string, err error) {
	out, err := f.git(ctx, "", "rev-list", "--objects", "--no-object-names", commit, "--not", head)
	if err != nil {
		return nil, err
	}
	if out, err = f.git(ctx, out, "cat-file", "--batch-check"); err != nil { // reads the beginning of each
		return nil, err
	}
	for line := range strings.Lines(out) {
		if id, ok := strings.CutSuffix(line, " missing\n"); ok {
			broken = append(broken, id)
		}
	}
	if len(broken) > 0 {
		err = fmt.Errorf("git work: git cannot read the object %s", broken[0])
	}
	return broken, err
}

// set changes entries of the private index: a line "<mode> <object>\t<path>" for each, with the mode 0 for one that goes.
func (f *folder) set(ctx context.Context, lines string) error {
	if lines == "" {
		return nil
	}
	_, err := f.gitIn(ctx, lines, "update-index", "-z", "--index-info")
	return err
}

// read is the tree and the parents of a commit.
func (f *folder) read(ctx context.Context, commit string) (tree string, parents []string, err error) {
	out, err := f.git(ctx, "", "cat-file", "commit", commit)
	header, _, _ := strings.Cut(out, "\n\n")
	for line := range strings.Lines(header) {
		if id, ok := strings.CutPrefix(line, "tree "); ok {
			tree = strings.TrimSpace(id)
		} else if id, ok := strings.CutPrefix(line, "parent "); ok {
			parents = append(parents, strings.TrimSpace(id))
		}
	}
	return tree, parents, err
}

// ours reports whether dir is another worktree of this repository, as agents make for their helpers: its work has a branch
// of its own.
func (f *folder) ours(dir string) bool {
	text, err := os.ReadFile(filepath.Join(dir, ".git"))
	to, ok := strings.CutPrefix(string(text), "gitdir: ")
	if err != nil || !ok {
		return false
	}
	a, errA := os.Stat(filepath.Dir(from(dir, strings.TrimRight(to, "\r\n"))))
	b, errB := os.Stat(filepath.Join(f.common, "worktrees"))
	return errA == nil && errB == nil && os.SameFile(a, b)
}

func exists(name string) bool {
	_, err := os.Lstat(name)
	return err == nil
}

// lines is a list as git reads it with -z.
func lines(names []string) string { return strings.Join(names, "\x00") + "\x00" }

// ---------------------------------------------------------------------------------------------
// Save
// ---------------------------------------------------------------------------------------------

type saving struct {
	*folder
	o        SaveOptions
	headTree string
	saved    Saved
	leftOut  map[string]bool
	folders  map[string]bool // what LeaveOut said of them
	broken   []string        // objects that git cannot read
}

// make writes the commit and the ref, when there is something new. who is the name in the commit, nil: the owner's.
func (s *saving) make(ctx context.Context, who []string) error {
	s.leftOut, s.folders, s.saved.Changed = map[string]bool{}, map[string]bool{}, false
	tree, err := s.tree(ctx)
	if err != nil {
		return err
	}
	s.saved.LeftOut = slices.Sorted(maps.Keys(s.leftOut))

	out, err := s.git(ctx, "", "rev-parse", "-q", "--verify", s.o.Ref)
	last := strings.TrimSpace(out)
	if err != nil && exitCode(err) != 1 { // 1: this is the first save
		return err
	}
	parents := []string{s.saved.Head}
	if s.saved.Aside != "" {
		parents = append(parents, s.saved.Aside)
	}
	if s.saved.Commit = s.saved.Head; tree != s.headTree || len(parents) > 1 {
		if last != "" {
			// Without its commit here the last save counts as another one.
			was, its, err := s.read(ctx, last)
			if err != nil && !failed(err) {
				return err
			}
			if err == nil && was == tree && slices.Equal(its, parents) {
				s.saved.Commit = last
				return nil
			}
		}
		if s.o.Now.Unix() > 0 {
			at := fmt.Sprintf("@%d %s", s.o.Now.Unix(), s.o.Now.Format("-0700"))
			who = append(who, "GIT_AUTHOR_DATE="+at, "GIT_COMMITTER_DATE="+at)
		}
		args := []string{"-c", "i18n.commitEncoding=UTF-8", "commit-tree", tree}
		for _, id := range parents {
			args = append(args, "-p", id)
		}
		out, err := s.run(ctx, who, s.o.Message, args...)
		if err != nil {
			return err
		}
		s.saved.Commit = strings.TrimSpace(out)
		if s.broken, err = s.whole(ctx, s.saved.Commit, s.saved.Head); err != nil {
			// Such as one that the session wrote right before a power cut. Git takes a broken one for there, and writes it
			// again only when it is gone.
			for _, id := range s.broken {
				name := filepath.Join(s.common, "objects", id[:2], id[2:])
				if file, err := os.Open(name); err == nil { // else it can be a good one of somebody else
					_, _ = file.Close(), os.Remove(name)
				}
			}
			return err
		}
	}
	if s.saved.Commit == last {
		return nil
	}
	s.saved.Changed = true
	return s.name(ctx, last)
}

// name lets the ref name the commit, if it still names last.
func (s *saving) name(ctx context.Context, last string) error {
	name := func() error {
		// Where the owner has git log every ref, it does not log this one: a line for each save.
		_, err := s.git(ctx, "", "-c", "core.logAllRefUpdates=false", "update-ref", "--no-deref", s.o.Ref, s.saved.Commit, last)
		return err
	}
	err := name()
	if exitCode(err) <= 0 {
		return err
	}
	// The lock of a git that was killed stays. Only a save writes this ref, and git holds such a lock for a moment.
	lock := filepath.Join(s.common, filepath.FromSlash(s.o.Ref)+".lock")
	fi, statErr := os.Lstat(lock)
	if statErr != nil || time.Since(fi.ModTime()).Abs() < contract.GitLockRetryMs*time.Millisecond || os.Remove(lock) != nil {
		return err
	}
	return name()
}

// tree writes the tree of the folder as it is now. A session can write meanwhile: what changed while git read it is read
// once more, and then it counts as it was read.
func (s *saving) tree(ctx context.Context) (string, error) {
	lost, err := s.copyIndex(ctx, s.saved.Head)
	if err != nil {
		return "", err
	}
	entries, err := s.entries(ctx)
	if err != nil {
		return "", err
	}
	hidden := s.hidden(entries)
	if err := look(ctx, s.gitIn, hidden); err != nil {
		return "", err
	}
	staged, err := s.unstage(ctx, entries)
	if err != nil {
		return "", err
	}

	taken := slices.Collect(maps.Keys(staged)) // what git reads, or read when the session staged it
	tried := map[string]int{}
	for range 3 {
		edited, both, err := s.apart(ctx, entries)
		if err != nil {
			return "", err
		}
		for _, name := range both {
			s.leftOut[name] = true
		}
		var gone strings.Builder
		var known, added []string // for git to take: files that it has, and new ones
		for _, c := range edited {
			_, isHidden := slices.BinarySearch(hidden, c.path)
			fi, err := os.Lstat(s.at(c.path))
			switch {
			case s.leftOut[c.path]:
			case isHidden: // the owner told git not to look at it, as at a password that is only for this computer
				s.leftOut[c.path] = true
			case (c.status == "D" || err != nil) && lost && s.sparse: // only the lost index knew which files were never here
			case (c.status == "D" || err != nil) && runtime.GOOS == "darwin" && !utf8.ValidString(c.path): // a Mac's disk has no such name
				s.leftOut[c.path] = true
			case c.status == "D" || err != nil:
				fmt.Fprintf(&gone, "0 %s\t%s\x00", c.old, c.path)
			case c.newMode == gitlink:
				if c.oldMode != gitlink && !s.ours(s.at(c.path)) { // a repository where a file was
					s.leftOut[c.path+"/"] = true
				}
			case !fi.Mode().IsRegular() && fi.Mode()&fs.ModeSymlink == 0: // git would wait for what comes out of a pipe
				s.leftOut[c.path] = true
			case !s.staysOut(c.path, fi.Size(), cmp.Or(staged[c.path], Edited)):
				known = append(known, c.path)
			}
		}
		if err := s.set(ctx, gone.String()); err != nil {
			return "", err
		}
		names, closed, err := s.untracked(ctx)
		if err != nil {
			return "", err
		}
		for _, name := range closed {
			s.leftOut[name] = true
		}
		for _, name := range names {
			fi, err := os.Lstat(s.at(name))
			switch {
			case err != nil || s.leftOut[name]: // gone again, or known
			case strings.HasSuffix(name, "/"):
				if !s.ours(s.at(name)) && !s.outside(name, New) {
					s.leftOut[name] = true
				}
			case s.staysOut(name, fi.Size(), New):
			case tried[name] == 2: // git does not take this name
				s.leftOut[name] = true
			default:
				tried[name]++
				added = append(added, name)
			}
		}
		if len(known)+len(added) == 0 {
			break
		}
		taken = slices.Concat(taken, known, added)
		if s.forNew == nil { // all at once
			known, added = append(known, added...), nil
		}
		if err := s.add(ctx, known); err != nil {
			return "", err
		}
		if err := s.add(ctx, added, s.forNew...); err != nil {
			return "", err
		}
	}
	if slices.ContainsFunc(entries, func(e entry) bool { return e.tag == 'M' }) {
		s.saved.InTheMiddleOf = cmp.Or(s.saved.InTheMiddleOf, "conflicts") // as `git stash pop` leaves them
		if err := s.settle(ctx); err != nil {
			return "", err
		}
	}
	if err := s.otherForm(ctx, taken); err != nil {
		return "", err
	}
	if err := s.ignored(ctx); err != nil {
		return "", err
	}
	out, err := s.gitIn(ctx, "", "write-tree")
	return strings.TrimSpace(out), err
}

// settle gives the files that are left with a conflict in the private index, since no file could go in for them, the
// state of the head. Git makes no tree of an index with a conflict.
func (s *saving) settle(ctx context.Context) error {
	out, err := s.gitIn(ctx, "", "ls-files", "-z", "--unmerged")
	if err != nil {
		return err
	}
	var back strings.Builder
	done := map[string]bool{}
	for _, line := range fields([]byte(out)) { // one for each side
		_, name, _ := strings.Cut(line, "\t")
		if done[name] {
			continue
		}
		done[name] = true
		was, err := s.run(ctx, []string{"GIT_LITERAL_PATHSPECS=1"}, "", "ls-tree", "-z", s.saved.Head, "--", name)
		if err != nil {
			return err
		}
		fmt.Fprintf(&back, "0 %s\t%s\x00", strings.Repeat("0", len(s.saved.Head)), name)
		if info, _, ok := strings.Cut(was, "\t"); ok {
			w := strings.Fields(info)
			fmt.Fprintf(&back, "%s %s\t%s\x00", w[0], w[2], name)
		}
	}
	return s.set(ctx, back.String())
}

// staysOut reports whether a file may not get into the commit, and names it, or the first folder above it that stays out.
func (s *saving) staysOut(name string, size int64, kind Kind) bool {
	if strings.HasPrefix(path.Base(name), ".lunafold-tmp-") {
		return true // the file sync's own for a moment, not worth a word: it can hold the values of a .env (state.md §10.1)
	}
	if kind == New && s.outside(name, kind) {
		return true
	}
	if contract.IsNeverSyncedFold(name, contract.FoldWide) || s.o.LeaveOut(name, size, kind) {
		s.leftOut[name] = true
		return true
	}
	return false
}

// outside reports whether a folder above name stays out, or name itself where it is a folder. A new one is named.
func (s *saving) outside(name string, kind Kind) bool {
	for i := range len(name) {
		if name[i] != '/' {
			continue
		}
		dir := name[:i+1]
		out, known := s.folders[dir]
		if !known {
			out = s.o.LeaveOut(dir, 0, kind)
			s.folders[dir] = out
		}
		if out {
			if kind == New {
				s.leftOut[dir] = true
			}
			return true
		}
	}
	return false
}

// unstage gives those files in the private index the state of the head that the session staged and no save may have, and a
// repository inside too. An object that git could not read is forgotten there, so that git reads the file again. kinds are
// the files that differ there from the head: New when that one does not have them.
func (s *saving) unstage(ctx context.Context, entries []entry) (kinds map[string]Kind, err error) {
	staged, err := s.staged(ctx, s.saved.Head)
	if err != nil {
		return nil, err
	}
	kinds = map[string]Kind{}
	var back strings.Builder
	differs := map[string]string{} // repositories inside, with the commit that the head has of them
	for _, c := range staged {
		kind, mode := Edited, c.oldMode
		if isZero(c.oldMode) {
			kind, mode = New, "0"
		}
		kinds[c.path] = kind
		if c.newMode == gitlink {
			differs[c.path] = c.old
		} else if fi, err := os.Lstat(s.at(c.path)); err != nil || c.status == "D" || c.status == "U" || !s.staysOut(c.path, fi.Size(), kind) {
			continue
		}
		fmt.Fprintf(&back, "%s %s\t%s\x00", mode, c.old, c.path)
	}
	for _, e := range entries {
		if e.mode == gitlink && !s.ours(s.at(e.path)) && s.hasWork(ctx, e.path, cmp.Or(differs[e.path], e.id)) {
			s.leftOut[e.path+"/"] = true
		} else if e.tag != 'M' && !s.leftOut[e.path] && slices.Contains(s.broken, e.id) {
			fmt.Fprintf(&back, "%s %s\t%s\x00", e.mode, e.id, e.path)
		}
	}
	s.helpers(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return kinds, s.set(ctx, back.String())
}

// helpers names the other worktrees of this repository inside the folder, as agents make them for their helpers, in which
// something is not committed. What is committed there has a branch of its own.
func (s *saving) helpers(ctx context.Context) {
	all := filepath.Join(s.common, "worktrees")
	in, _ := os.ReadDir(all)
	for _, d := range in {
		to, err := os.ReadFile(filepath.Join(all, d.Name(), "gitdir"))
		if err != nil {
			continue
		}
		dir, err := filepath.EvalSymlinks(filepath.Dir(from(filepath.Join(all, d.Name()), strings.TrimSpace(string(to)))))
		if name, ok := strings.CutPrefix(dir, s.dir+string(filepath.Separator)); err == nil && ok && s.hasWork(ctx, name, "") {
			s.leftOut[filepath.ToSlash(name)+"/"] = true
		}
	}
}

// hasWork reports whether a repository inside has something that is not committed, or is at another commit than this one.
func (s *saving) hasWork(ctx context.Context, name, commit string) bool {
	dir := s.at(name)
	in, err := os.ReadDir(dir)
	if len(in) == 0 && (err == nil || !exists(dir)) { // empty: it was never fetched
		return false
	}
	if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
		return false // a file by now, which is saved like any other
	}
	if !exists(filepath.Join(dir, ".git")) {
		return true // files where git expects a repository; it does not look at them
	}
	out, err := s.g(ctx, Run{Dir: dir, Env: top(dir), Args: slices.Concat(settings, []string{"status", "--porcelain=v2", "--branch", "-z", "--untracked-files=normal"})})
	if err != nil {
		return true
	}
	for _, line := range fields(out) {
		if id, ok := strings.CutPrefix(line, "# branch.oid "); ok && commit != "" && id != commit || !strings.HasPrefix(line, "# ") {
			return true
		}
	}
	return false
}

// ignored names the files that git ignores and the file sync has all the same, such as the owner's own notes for an agent.
// They are not saved: somebody can merge or push a save, and git was told that they are nobody else's.
func (s *saving) ignored(ctx context.Context) error {
	out, err := s.gitIn(ctx, "", "ls-files", "-z", "-o", "-i", "--exclude-standard", "--directory", "--no-empty-directory")
	if err != nil {
		return err
	}
	for _, name := range fields([]byte(out)) { // a folder where git ignores all of it
		if s.outside(name, Ignored) {
			continue
		}
		_ = filepath.WalkDir(s.at(name), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return ctx.Err() // gone again
			}
			rel, _ := filepath.Rel(s.dir, p)
			rel = filepath.ToSlash(rel)
			switch {
			case d.IsDir() && exists(filepath.Join(p, ".git")):
				if !s.ours(p) {
					s.leftOut[rel+"/"] = true
				}
				return fs.SkipDir
			case d.IsDir() && s.outside(rel+"/", Ignored):
				return fs.SkipDir
			case !d.IsDir() && !contract.IsNeverSyncedFold(rel, contract.FoldWide):
				if fi, err := d.Info(); err == nil && !s.o.LeaveOut(rel, fi.Size(), Ignored) {
					s.leftOut[rel] = true
				}
			}
			return ctx.Err()
		})
	}
	return ctx.Err()
}

// otherForm names those of the files that git took and would not give back as they are: a filter of the project drops
// something, such as the results in a notebook, or the encoding in .gitattributes is not the file's. That .gitattributes
// or a setting changes the ends of lines is no loss: each commit of the session does so.
func (s *saving) otherForm(ctx context.Context, names []string) error {
	if len(names) == 0 {
		return nil
	}
	out, err := s.gitIn(ctx, lines(names), "check-attr", "-z", "--stdin", "filter", "working-tree-encoding")
	if err != nil {
		return err
	}
	for said := range slices.Chunk(fields([]byte(out)), 3) { // <path> <attribute> <value>
		if len(said) < 3 || slices.Contains([]string{"unspecified", "unset", "lfs"}, said[2]) || s.leftOut[said[0]] {
			continue
		}
		here, err := os.ReadFile(s.at(said[0]))
		if fi, statErr := os.Lstat(s.at(said[0])); err != nil || statErr != nil || !fi.Mode().IsRegular() {
			continue
		}
		there, err := s.gitIn(ctx, "", "cat-file", "--filters", ":0:"+said[0])
		if err != nil && !failed(err) {
			return err
		}
		if err != nil || there != string(here) {
			s.leftOut[said[0]] = true
		}
	}
	return nil
}

// add puts files into the private index as they are on the disk, and takes those out that are gone. Git ends at the first
// one that it cannot take. Those that nobody can open go first, and then the list is tried in halves until one stands alone.
func (s *saving) add(ctx context.Context, names []string, with ...string) error {
	for try := 1; len(names) > 0; try++ {
		_, err := s.gitIn(ctx, lines(names), slices.Concat(with, []string{"update-index", "--add", "--remove", "--replace", "-z", "--stdin"})...)
		if !failed(err) {
			return err
		}
		_ = os.Remove(s.index + ".lock") // of a git that a signal ended
		open := slices.DeleteFunc(slices.Clone(names), s.closed)
		half := len(names) / 2
		switch {
		case len(open) < len(names):
			names = open
			continue
		case half > 0:
			if err := s.add(ctx, names[:half], with...); err != nil {
				return err
			}
			return s.add(ctx, names[half:], with...)
		case exitCode(err) < 0 && try < 3: // a program cut the file off while git read it
			continue
		case exitCode(err) > 0:
			// Is it the file, its filter or its encoding? A full disk stops the whole save. Git follows a link here, so a
			// link is no question.
			if fi, statErr := os.Lstat(s.at(names[0])); statErr == nil && !fi.Mode().IsRegular() {
				return err
			}
			if _, writeErr := s.git(ctx, "", "hash-object", "-w", "--no-filters", "--", names[0]); exitCode(writeErr) > 0 {
				if _, readErr := s.git(ctx, "", "hash-object", "--no-filters", "--", names[0]); readErr == nil {
					return err
				}
			}
		}
		s.leftOut[names[0]] = true
		return ctx.Err()
	}
	return nil
}

// closed reports whether nobody here can open a file, and names it.
func (s *saving) closed(name string) bool {
	fi, err := os.Lstat(s.at(name))
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(s.at(name))
	if err == nil {
		_ = f.Close()
	}
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return false
	}
	s.leftOut[name] = true
	return true
}

// ---------------------------------------------------------------------------------------------
// Put
// ---------------------------------------------------------------------------------------------

// Put writes the work of a commit that Save made into another folder, as changes that are not committed. The folder must be
// at the commit's first parent and have no change and no new file of its own, else Put changes nothing. It leaves the
// folder's HEAD, branch and logs alone, and its index but for files that git would not show otherwise.
//
// A call that was cut, or done, runs again and ends the same, also with a newer save or with the folder's own commit: a mark
// in the folder's part of the repository tells which half written files are Put's own. Until Put returned nil the folder
// is nobody's, and an edit in it is lost.
//
// protected is asked before the first write for the files of the work that make a tool run something without a word (state.md
// §10.4). On a computer such a change waits for its owner. An error of it ends Put, and so does the need to ask when it is nil.
func Put(ctx context.Context, g Git, dir, commit string, protected func(paths []string) error) error {
	f, err := open(ctx, g, dir)
	if err != nil {
		return err
	}
	head, _, err := f.head(ctx)
	if err != nil {
		return err
	}
	if commit, _, err = f.commit(ctx, commit); err != nil {
		return err
	}
	mark := filepath.Join(f.own, "lunafold-put")
	text, err := os.ReadFile(mark)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("git work: %w", err)
	}
	cut := strings.Fields(string(text)) // the saves of calls that were cut
	if commit == head && len(cut) == 0 {
		return nil // a save without work
	}
	var work, earlier []change
	if commit != head {
		if work, err = f.work(ctx, head, commit); err != nil {
			return err
		}
	}
	half := map[string]bool{} // files that a cut call can have written
	for _, id := range cut {
		its := work
		if id != commit {
			if its, err = f.work(ctx, head, id); err != nil {
				return err
			}
			earlier = append(earlier, its...)
		}
		for _, c := range its {
			half[c.path] = true
		}
	}
	var ask []string
	for _, c := range work {
		if contract.IsProtectedFold(c.path, contract.FoldWide) {
			ask = append(ask, c.path)
		}
	}
	if len(ask) > 0 {
		if protected == nil {
			return fmt.Errorf("git work: somebody has to agree to a change of %s", strings.Join(ask, ", "))
		}
		if err := protected(ask); err != nil {
			return err
		}
	}
	drop, err := f.private("")
	if err != nil {
		return err
	}
	defer drop()

	marked, odd, err := f.room(ctx, head, work, half)
	if err != nil {
		if len(cut) == 0 && f.holds(ctx, commit) {
			return nil // a call before this one was done, and its caller did not get to know it
		}
		return err
	}
	var theirs, ours strings.Builder // git takes away what the earlier saves brought when an index has it
	for _, c := range earlier {
		if c.status != "D" {
			fmt.Fprintf(&theirs, "%s %s\t%s\x00", c.newMode, c.new, c.path)
		}
		if c.status == "A" {
			fmt.Fprintf(&ours, "0 %s\t%s\x00", c.old, c.path)
		} else if c.oldMode == gitlink {
			fmt.Fprintf(&ours, "%s %s\t%s\x00", c.oldMode, c.old, c.path)
		}
	}
	if err := f.set(ctx, theirs.String()); err != nil {
		return err
	}
	with := []string{"-c", "core.sparseCheckout=false"} // outside the patterns of a sparse checkout too
	if !f.links && canLink(f.dir) {
		with = append(with, "-c", "core.symlinks=true") // the configuration comes from a Windows PC
	}
	put := func(how ...string) error {
		_, err := f.gitIn(ctx, "", slices.Concat(with, []string{"read-tree", "-u"}, how)...)
		return err
	}
	how := []string{"-m", head, commit} // git looks once more that it goes over nothing
	if len(cut) > 0 || odd {
		how = []string{"--reset", commit}
	}
	if err := put(append([]string{"-n"}, how...)...); err != nil { // tells what git refuses, and changes nothing
		return err
	}
	if commit != head && !slices.Contains(cut, commit) {
		if err := writeMark(mark, append(cut, commit)); err != nil {
			return err
		}
	}
	if len(cut) > 0 { // the lock of a cut call; nobody else works in a folder with the mark
		if err := os.Remove(filepath.Join(f.own, "index.lock")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("git work: %w", err)
		}
	}
	if err := put(how...); err != nil {
		return err
	}
	if ours.Len() > 0 {
		if _, err := f.git(ctx, ours.String(), "update-index", "-z", "--index-info"); err != nil {
			return err
		}
	}
	if err := f.show(ctx, work, marked); err != nil {
		return err
	}
	if err := os.Remove(mark); err != nil {
		return fmt.Errorf("git work: %w", err)
	}
	return nil
}

// work is what a commit of Save changes against head, the commit that it must stand on.
func (f *folder) work(ctx context.Context, head, commit string) ([]change, error) {
	_, parents, err := f.read(ctx, commit)
	if err != nil {
		return nil, err
	}
	if len(parents) == 0 || parents[0] != head {
		return nil, fmt.Errorf("git work: the folder is at %s, and the work of %s stands on %s", head, commit, strings.Join(parents, ", "))
	}
	if _, err := f.whole(ctx, commit, head); err != nil {
		return nil, err
	}
	out, err := f.git(ctx, "", "diff-tree", "-r", "--raw", "-z", "--no-abbrev", "--no-renames", "--no-relative", head, commit)
	if err != nil {
		return nil, err
	}
	return changes(out)
}

// canLink reports whether the disk of a folder can hold a link.
func canLink(dir string) bool {
	name := filepath.Join(dir, ".lunafold-tmp-link")
	_ = os.Remove(name) // of a call that was cut
	return os.Symlink("x", name) == nil && os.Remove(name) == nil
}

// show makes git see all of the work in the folder, else the next save would not have it: marked are files at which git does
// not look there, and a new file that git ignores was staged where it comes from. A link that stands where the index has a
// repository is staged: `git status` fails on it otherwise. Only these are changed in the folder's index.
func (f *folder) show(ctx context.Context, work []change, marked []string) error {
	if err := look(ctx, f.git, marked); err != nil {
		return err
	}
	var added []string
	var linked strings.Builder
	for _, c := range work {
		if c.status == "A" {
			added = append(added, "./"+c.path) // else a name such as ":!x" is a rule for git
		} else if c.oldMode == gitlink && c.newMode == "120000" {
			fmt.Fprintf(&linked, "%s %s\t%s\x00", c.newMode, c.new, c.path)
		}
	}
	if linked.Len() > 0 {
		if _, err := f.git(ctx, linked.String(), "update-index", "-z", "--index-info"); err != nil {
			return err
		}
	}
	if len(added) == 0 {
		return nil
	}
	ignored, err := f.git(ctx, lines(added), "check-ignore", "-z", "--stdin")
	if exitCode(err) == 1 { // there is none
		return nil
	}
	if err == nil {
		_, err = f.run(ctx, []string{"GIT_LITERAL_PATHSPECS=1"}, ignored, "add", "-N", "-f", "--sparse", "--pathspec-from-file=-", "--pathspec-file-nul")
	}
	return err
}

// writeMark names the saves in the mark, all at once.
func writeMark(name string, saves []string) error {
	_ = os.Remove(name + ".new") // of a call that was cut; a link is not followed
	f, err := os.OpenFile(name+".new", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, err = f.WriteString(strings.Join(saves, "\n"))
		err = errors.Join(err, f.Sync(), f.Close())
	}
	if err == nil {
		err = os.Rename(name+".new", name)
	}
	if err != nil {
		return fmt.Errorf("git work: %w", err)
	}
	return nil
}

// room reports with an error that the folder has something of its own, and makes the private index. The files in half can
// be in any state. marked are those files of work at which git does not look in this folder. odd: git calls a file changed
// that is just as git wrote it.
func (f *folder) room(ctx context.Context, head string, work []change, half map[string]bool) (marked []string, odd bool, err error) {
	of := maps.Clone(half)        // the files that Put may touch
	folded := map[string]string{} // the files that go, by what the disk makes of their name
	for _, c := range work {
		of[c.path] = true
		if c.status == "D" {
			folded[contract.APFSKey(c.path)] = c.path
		}
	}
	if _, err := f.copyIndex(ctx, head); err != nil {
		return nil, false, err
	}
	entries, err := f.entries(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, e := range entries {
		if of[e.path] && (e.tag == 'S' || e.tag >= 'a') {
			marked = append(marked, e.path)
		}
	}
	if err := f.clash(entries, work); err != nil {
		return nil, false, err
	}
	if err := look(ctx, f.gitIn, f.hidden(entries)); err != nil {
		return nil, false, err
	}
	if err := f.refresh(ctx); err != nil {
		return nil, false, err
	}

	own := func(name string) error { return fmt.Errorf("git work: the folder has a change of its own: %s", name) }
	staged, err := f.staged(ctx, head)
	if err != nil {
		return nil, false, err
	}
	edited, both, err := f.apart(ctx, entries)
	if err != nil {
		return nil, false, err
	}
	added, _, err := f.untracked(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, c := range staged {
		added = append(added, c.path)
	}
	for _, name := range append(added, both...) {
		if !half[name] {
			return nil, false, own(name)
		}
	}
	for _, c := range edited {
		if half[c.path] {
			continue
		}
		if !f.fresh(ctx, head, c) {
			return nil, false, own(c.path)
		}
		odd = true
	}

	// What is left are ignored files. Git would replace them without a word.
	for _, c := range work {
		if c.status == "D" {
			continue
		}
		for up := path.Dir(c.path); up != "."; up = path.Dir(up) {
			if fi, err := os.Lstat(f.at(up)); err == nil && !fi.IsDir() && !of[up] {
				return nil, false, own(up)
			}
		}
		fi, err := os.Lstat(f.at(c.path))
		if err != nil {
			continue
		}
		if fi.IsDir() {
			err := filepath.WalkDir(f.at(c.path), func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				rel, err := filepath.Rel(f.dir, p)
				if err == nil && !of[filepath.ToSlash(rel)] {
					err = own(filepath.ToSlash(rel))
				}
				return err
			})
			if err != nil {
				return nil, false, err
			}
			continue
		}
		if half[c.path] || c.status != "A" {
			continue
		}
		if old, ok := folded[contract.APFSKey(c.path)]; ok { // only the case of the name changes
			if was, err := os.Lstat(f.at(old)); err == nil && os.SameFile(was, fi) {
				continue
			}
		}
		if same, err := f.same(ctx, c, fi); err != nil {
			return nil, false, err
		} else if !same {
			return nil, false, own(c.path)
		}
	}
	return marked, odd, nil
}

// clash reports with an error a file of the work for which this disk has no place of its own, since another one of the work,
// or one that stays, has the same name but for its case: git writes one over the other without a word.
func (f *folder) clash(entries []entry, work []change) error {
	if !f.folds {
		return nil
	}
	of, at := map[string]bool{}, map[string]string{} // at: by what the disk makes of a name
	for _, c := range work {
		of[c.path] = true
	}
	for _, e := range entries {
		if !of[e.path] {
			at[contract.APFSKey(e.path)] = e.path
		}
	}
	for _, folders := range []bool{false, true} { // the files, and then the folders that they need
		for _, c := range work {
			for name := c.path; c.status != "D" && name != "."; name = path.Dir(name) {
				key := contract.APFSKey(name)
				if other, ok := at[key]; ok && other != name {
					return fmt.Errorf("git work: this disk cannot hold %s beside %s", c.path, other)
				}
				if !folders {
					at[key] = name
					break
				}
			}
		}
	}
	return nil
}

// holds reports whether the files in the folder are those of commit.
func (f *folder) holds(ctx context.Context, commit string) bool {
	if _, err := f.gitIn(ctx, "", "-c", "core.sparseCheckout=false", "read-tree", "--reset", commit); err != nil {
		return false
	}
	_ = f.refresh(ctx)
	edited, err := f.edited(ctx)
	if err != nil || slices.ContainsFunc(edited, func(c change) bool { return !f.fresh(ctx, commit, c) }) {
		return false
	}
	added, _, err := f.untracked(ctx)
	return err == nil && len(added) == 0
}

// fresh reports whether a file that git calls changed is just as git writes it for commit. That is so in a new folder too when
// the project has a file that does not follow its own .gitattributes, such as one that LFS should hold and git does.
func (f *folder) fresh(ctx context.Context, commit string, c change) bool {
	fi, err := os.Lstat(f.at(c.path))
	if err != nil || modeOf(fi) != c.oldMode {
		return false
	}
	here, err := os.ReadFile(f.at(c.path))
	if err != nil {
		return false
	}
	was, err := f.git(ctx, "", "cat-file", "--filters", commit+":"+c.path)
	return err == nil && was == string(here)
}

// modeOf is the mode that git has for a file, "" when it is no regular one.
func modeOf(fi fs.FileInfo) string {
	switch {
	case !fi.Mode().IsRegular():
		return ""
	case fi.Mode()&0o100 != 0:
		return "100755"
	}
	return "100644"
}

// same reports whether the file that is there already is the one that c brings.
func (f *folder) same(ctx context.Context, c change, fi fs.FileInfo) (bool, error) {
	if modeOf(fi) != c.newMode {
		return false, nil
	}
	id, err := f.git(ctx, "", "hash-object", "--", c.path)
	return strings.TrimSpace(id) == c.new, err
}
