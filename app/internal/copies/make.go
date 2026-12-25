//go:build unix

package copies

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Make implements contract.Copies (copies.md §2 to §4).
func (e *Engine) Make(ctx context.Context, dir, title string) (contract.LocalCopy, error) {
	none := contract.LocalCopy{}
	title = strings.Join(strings.FieldsFunc(title, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }), " ")
	if title == "" {
		return none, contract.NewError(contract.CodeInvalidRequest, "a copy needs a title")
	}
	version, err := e.git(ctx, e.dir, "version")
	if exitCode(err) > 0 { // Apple's stand-in for a git that is not installed
		err = contract.RefuseCopy(contract.CopyRefusalNoGit, nil, "git is not installed here")
	}
	if err == nil {
		err = gitTooOld(version)
	}
	if err != nil {
		return none, err
	}
	p, err := e.projectAt(ctx, dir)
	if err != nil {
		return none, err
	}
	e.follow(ctx, p)
	e.settleOthers(ctx, p)

	r := &record{Copy: contract.LocalCopy{CopyID: contract.NewID(contract.IDPrefixCopy, e.deps.Clock.Now()), Project: p.dir, Title: title,
		State: contract.CopyStateMaking, Lacks: []string{}, LeftOut: []string{}, CreatedAt: e.now()},
		Step: &step{Kind: stepMake, StartedAt: e.now()}, Repo: inode(p.common)}
	if err := e.start(ctx, p, r); err != nil {
		return none, err
	}
	names, files, err := e.besides(ctx, p)
	if err != nil {
		return none, err
	}
	if err := e.room(ctx, p, files); err != nil {
		return none, err
	}

	defer func() { letGo(r.lock) }()
	err = e.takePorts(ctx, func(port int64) error { return e.name(ctx, p, r, port) })
	if err == nil {
		err = e.addWorktree(ctx, p, r, "-b", r.Copy.Branch, r.Copy.Path, r.Copy.Base)
	}
	if err == nil {
		err = copyFiles(ctx, p.dir, r.Copy.Path, files)
	}
	if err == nil {
		err = e.equip(ctx, p, r, names)
	}
	if err != nil {
		if left := e.unmake(context.WithoutCancel(ctx), p, r); left != nil {
			e.deps.Logger.Warn("own copies: taking back a copy that could not be made", "copyId", r.Copy.CopyID, "err", left)
		}
		return none, err
	}
	return r.Copy, nil
}

// start fills in where a new copy starts, and refuses a project that gets none (copies.md §3 step 1, §4).
func (e *Engine) start(ctx context.Context, p project, r *record) error {
	head, err := e.git(ctx, p.dir, "symbolic-ref", "-q", "HEAD")
	if err != nil && exitCode(err) != 1 {
		return err
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(head), "refs/heads/")
	if !ok {
		return contract.RefuseCopy(contract.CopyRefusalNoBranch, nil, "%s is on no branch now. Finish what runs there, or switch to a branch first", p.dir)
	}
	// Where a disk takes two spellings for one file, `git switch Main` goes to main, and HEAD says Main from then on.
	spelled, err := e.git(ctx, p.dir, "for-each-ref", "--ignore-case", "--format=%(refname:lstrip=2)", "refs/heads/"+target)
	if err != nil {
		return err
	}
	if names := strings.Fields(spelled); len(names) == 1 {
		target = names[0]
	}
	base, err := e.tip(ctx, p, target)
	if err != nil {
		return err
	}
	if base == "" {
		return contract.RefuseCopy(contract.CopyRefusalNoCommit, nil, "%s has no commit yet. Make a first one, then it can have copies", p.dir)
	}
	tree, err := e.git(ctx, p.dir, "ls-tree", "-r", "-z", "--format=%(objectmode) %(path)", base)
	if err != nil {
		return err
	}
	if modules := gitlinks(tree); len(modules) > 0 {
		return contract.RefuseCopy(contract.CopyRefusalSubmodules, modules, "%s has submodules, so one session at a time works in it", p.dir)
	}
	status, err := e.git(ctx, p.dir, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")
	r.Copy.Target, r.Copy.Base, r.Copy.Uncommitted, r.Took = target, base, int64(len(fields(status))), base
	return err
}

// gitlinks are the paths of repositories inside the project in a list of modes and paths.
func gitlinks(list string) []string {
	var out []string
	for _, f := range fields(list) {
		if name, ok := strings.CutPrefix(f, gitlink+" "); ok {
			out = append(out, name)
		}
	}
	return out
}

// equip runs the project's copy script in the new checkout of a copy, which has its files, and notes what it lacks
// (copies.md §3 steps 4 and 5). names are from besides. Then the copy is whole.
func (e *Engine) equip(ctx context.Context, p project, r *record, names []string) error {
	if err := e.script(ctx, p, r, "make"); err != nil {
		return err
	}
	r.Copy.Lacks = lacks(names, r.Copy.Path)
	r.stands(contract.CopyStateWorking)
	r.Copy.SavedUntil, r.Step = nil, nil
	return e.store(r)
}

// script runs the project's copy script with that word in the copy itself, when it has one and the owner approved it. How
// the script ends changes nothing: what it said is in the copy's log.
func (e *Engine) script(ctx context.Context, p project, r *record, word string) error {
	target, err := e.tip(ctx, p, r.Copy.Target)
	if err != nil {
		return err
	}
	if target == "" { // that branch is gone
		target = r.Copy.Base
	}
	s, err := e.scriptsAt(ctx, p, target)
	if err != nil || s.copy == "" {
		return err
	}
	if ok, err := e.approved(p, s); !ok || err != nil {
		return err
	}
	code, err := e.runScript(ctx, p, r, r.Copy.Path, s.copy, false, word)
	if err == nil && code != 0 {
		e.deps.Logger.Warn("own copies: the project's copy script failed", "copyId", r.Copy.CopyID, "word", word, "code", code)
	}
	return err
}

// dropMade runs the copy script's `drop` in a copy that goes before it was whole: its `make` can have begun, and what that
// started, such as a database on the copy's ports, would stay. Only the end of ctx keeps the copy from going.
func (e *Engine) dropMade(ctx context.Context, p project, r *record) error {
	if link(r.Copy.Path) != "" {
		if err := e.script(ctx, p, r, "drop"); err != nil {
			e.deps.Logger.Warn("own copies: the project's copy script could not run", "copyId", r.Copy.CopyID, "err", err)
		}
	}
	return ctx.Err()
}

// unmake takes back a copy whose making failed or was cut: nobody had it yet.
func (e *Engine) unmake(ctx context.Context, p project, r *record) error {
	if r.Copy.Path == "" { // it had no name yet
		return e.forget(r.Copy.CopyID)
	}
	if err := e.dropMade(ctx, p, r); err != nil {
		return err
	}
	if err := e.dropWorktree(ctx, p, r); err != nil {
		return err
	}
	if err := removeAll(r.beside(".gone-")); err != nil {
		return fmt.Errorf("own copies: %w", err)
	}
	if _, err := e.dropBranch(ctx, p, r, r.Copy.Base); err != nil {
		return err
	}
	if err := e.forget(r.Copy.CopyID); err != nil {
		return err
	}
	return e.tidy(ctx, filepath.Dir(r.Copy.Path))
}

// List implements contract.Copies. It fills Work, calls a copy with new work after its merge working again, and gives a
// copy whose folder somebody deleted the state kept (copies.md §10, §14). In a project that was renamed it takes the
// project's copies over (copies.md §11).
func (e *Engine) List(ctx context.Context, dir string) ([]contract.LocalCopy, error) {
	var p project
	if dir != "" {
		var err error
		if p, err = e.projectAt(ctx, dir); err != nil {
			return nil, err
		}
		e.follow(ctx, p)
	}
	recs, err := e.all()
	if err != nil {
		return nil, err
	}
	out := []contract.LocalCopy{}
	for _, r := range recs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if dir != "" && r.Copy.Project != p.dir {
			continue
		}
		if c, ok := e.look(ctx, r); ok && (dir == "" || c.Project == p.dir) {
			out = append(out, c)
		}
	}
	return out, nil
}

// look is a copy as List shows it, false for one that is no more. One that a command works on, or whose project cannot be
// read, is shown as it was stored.
func (e *Engine) look(ctx context.Context, r *record) (contract.LocalCopy, bool) {
	p := project{dir: r.Copy.Project}
	switch now, at, done, err := e.open(ctx, r.Copy.CopyID); {
	case err == nil:
		defer done()
		r, p = now, at
	case contract.IsCode(err, contract.CodeNotFound):
		return contract.LocalCopy{}, false
	case contract.CopyRefusalOf(err) != contract.CopyRefusalBusy:
		e.deps.Logger.Warn("own copies: a copy cannot be read", "copyId", r.Copy.CopyID, "err", err)
		return r.Copy, true
	}
	c := r.Copy
	if !r.hasFolder() || c.State == contract.CopyStateMaking {
		return c, true
	}
	work, err := e.work(ctx, p, r)
	if err != nil {
		e.deps.Logger.Warn("own copies: what a copy has cannot be counted", "copyId", c.CopyID, "err", err)
		return c, true
	}
	if r.lock != nil && c.State == contract.CopyStateMerged && *work != (contract.CopyWork{}) {
		r.stands(contract.CopyStateWorking)
		if err := e.store(r); err != nil {
			e.deps.Logger.Warn("own copies: storing a copy", "copyId", c.CopyID, "err", err)
		}
		c = r.Copy
	}
	c.Work = work
	return c, true
}

// work counts what a copy has that its target lacks.
func (e *Engine) work(ctx context.Context, p project, r *record) (*contract.CopyWork, error) {
	target, err := e.tip(ctx, p, r.Copy.Target)
	if err != nil {
		return nil, err
	}
	if target == "" { // that branch is gone
		target = r.Copy.Base
	}
	out, err := e.gitTop(ctx, r.Copy.Path, "rev-list", "--count", "HEAD", "refs/heads/"+r.Copy.Branch, "--not", target)
	if err != nil {
		return nil, err
	}
	commits, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("own copies: %w", err)
	}
	changed, added, _, err := e.unsaved(ctx, p, r)
	return &contract.CopyWork{Commits: commits, Files: int64(len(changed) + len(added))}, err
}

// ---------------------------------------------------------------------------------------------
// A place: name, branch, folder, ports, room on the disk
// ---------------------------------------------------------------------------------------------

var (
	notInName    = regexp.MustCompile(`[^a-z0-9]+`)
	windowsNames = regexp.MustCompile(`^(con|prn|aux|nul|com[1-9]|lpt[1-9])$`)
)

// copyName is the nth name for a title (copies.md §2).
func copyName(title string, n int) string {
	after := ""
	if n > 1 {
		after = "-" + strconv.Itoa(n)
	}
	name := strings.Trim(notInName.ReplaceAllString(strings.ToLower(title), "-"), "-")
	name = strings.TrimRight(name[:min(len(name), contract.CopyNameMaxChars-len(after))], "-")
	if name == "" {
		name = "copy"
	} else if windowsNames.MatchString(name) {
		name += "-copy"
	}
	return name + after
}

// freeName is the first name for a title that no branch and no copy of the project has, and what its branch has before it. The
// caller holds newLock.
func (e *Engine) freeName(ctx context.Context, p project, title string) (name, under string, err error) {
	// A branch that a session pushed counts too: other work on it would land in the same pull request.
	out, err := e.git(ctx, p.dir, "for-each-ref", "--ignore-case", "--format=%(refname)", "refs/heads/lunafold", "refs/heads/lunafold-copy",
		"refs/remotes/**/lunafold/**", "refs/remotes/**/lunafold-copy/**")
	if err != nil {
		return "", "", err
	}
	branches := strings.Fields(strings.ToLower(out)) // a disk can take two spellings for one file
	under = "lunafold/"
	if slices.Contains(branches, "refs/heads/lunafold") {
		under = "lunafold-copy/"
	}
	recs, err := e.all()
	if err != nil {
		return "", "", err
	}
	here := e.named(ctx, p)
	taken := func(name string) bool {
		branch := "/" + under + name
		return slices.ContainsFunc(branches, func(b string) bool { return strings.HasSuffix(b, branch) || strings.Contains(b, branch+"/") }) ||
			slices.ContainsFunc(recs, func(o *record) bool {
				return (o.Copy.Name == name || path.Base(o.Copy.Branch) == name) && (o.Copy.Project == p.dir || here[o.Copy.CopyID])
			})
	}
	name = copyName(title, 1)
	for n := 2; taken(name); n++ {
		name = copyName(title, n)
	}
	return name, under, nil
}

// name gives a new copy its name, branch, folder and ports, takes its lock and stores it. The caller holds newLock.
func (e *Engine) name(ctx context.Context, p project, r *record, port int64) error {
	name, under, err := e.freeName(ctx, p, r.Copy.Title)
	if err != nil {
		return err
	}
	folder, err := copiesFolder(p)
	if err != nil {
		return contract.RefuseCopy(contract.CopyRefusalNoPlace, nil, "a copy of %s goes into a folder beside it, and none can be made there: %v", p.dir, err)
	}
	r.Copy.Name, r.Copy.Branch, r.Copy.PortBase = name, under+name, port
	r.Copy.Path = filepath.Join(folder, filepath.Base(p.worktree(r)))
	if r.lock, err = e.tryLock(r.Copy.CopyID); err != nil {
		return err
	}
	return e.store(r)
}

// copiesFolder finds or makes the folder for a project's copies (copies.md §2).
func copiesFolder(p project) (string, error) {
	for n, dir := 2, p.dir+".copies"; ; n++ {
		if ours, err := ownFolder(dir, p.dir); ours || err != nil {
			return dir, err
		}
		dir = p.dir + ".copies-" + strconv.Itoa(n)
	}
}

// ownFolder makes a copies folder with the mode of the project's, or reports whether what is there is one of Lunafold's.
// An empty folder becomes one.
func ownFolder(dir, project string) (bool, error) {
	st, err := os.Stat(project)
	if err != nil {
		return false, err
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return false, err
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return false, err
	}
	ignore := filepath.Join(dir, ".gitignore")
	if text, err := os.ReadFile(ignore); err == nil {
		return contract.IsCopiesFolder(string(text)), nil
	}
	if in, err := os.ReadDir(dir); err != nil || len(in) > 0 {
		return false, nil
	}
	if err = os.WriteFile(ignore, []byte(contract.CopiesFolderIgnore), 0o644); err == nil {
		err = os.Chmod(dir, st.Mode().Perm())
	}
	if err != nil {
		return false, errors.Join(err, os.RemoveAll(dir))
	}
	return true, nil
}

// tidy deletes a copies folder once no copy belongs there and nothing else is in it.
func (e *Engine) tidy(ctx context.Context, dir string) error {
	f, err := e.lock(ctx, newLock)
	if err != nil {
		return err
	}
	defer letGo(f)
	recs, err := e.all()
	if err != nil || slices.ContainsFunc(recs, func(r *record) bool { return filepath.Dir(r.Copy.Path) == dir }) {
		return err
	}
	text, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
	in, _ := os.ReadDir(dir)
	if !contract.IsCopiesFolder(string(text)) || slices.ContainsFunc(in, func(f fs.DirEntry) bool { return f.Name() != ".gitignore" && f.Name() != ".DS_Store" }) {
		return nil
	}
	return os.RemoveAll(dir)
}

// takePorts gives set the first port of the lowest free block and holds newLock until set has stored it.
func (e *Engine) takePorts(ctx context.Context, set func(port int64) error) error {
	f, err := e.lock(ctx, newLock)
	if err != nil {
		return err
	}
	defer letGo(f)
	recs, err := e.all()
	if err != nil {
		return err
	}
	port := int64(contract.CopyPortBase)
	for slices.ContainsFunc(recs, func(r *record) bool {
		back := r.Step != nil && r.Step.Kind == stepRestore
		return r.CheckPort == port || r.Copy.PortBase == port && (r.hasFolder() || back)
	}) {
		port += contract.CopyPortBlockSize
	}
	return set(port)
}

// addWorktree makes the copy's folder with git (copies.md §2). The links between it and the repository are absolute: with
// relative ones git writes an extension into the repository's settings, which an older git refuses. The files come in a
// second step, since they take long and only the first one has to be alone in the repository.
func (e *Engine) addWorktree(ctx context.Context, p project, r *record, what ...string) error {
	run, err := e.changing(ctx, r, p.dir, "worktree.useRelativePaths", "false")
	if err != nil {
		return err
	}
	what = append([]string{"worktree", "add", "-q", "--no-checkout", "--lock", "--reason", lockReason + r.Copy.CopyID}, what...)
	err = e.alone(ctx, p, func() error {
		_, err := e.gitWith(ctx, run, what...)
		return err
	})
	if err != nil {
		return err
	}
	if run, err = e.changing(ctx, r, r.Copy.Path); err != nil { // again: settings can count for the copy's branch or place alone
		return err
	}
	_, err = e.gitWith(ctx, run, "read-tree", "-m", "-u", "HEAD")
	return err
}

// alone calls do while no other call moves a branch of the repository, makes a worktree in it or takes one away. Else a git
// that lists the worktrees fails over one that is half made, or its folder for them goes while it makes one there.
func (e *Engine) alone(ctx context.Context, p project, do func() error) error {
	lock, err := e.lock(ctx, moveLock(p))
	if err != nil {
		return err
	}
	defer letGo(lock)
	return do()
}

// diskFree is what the user can fill of a folder's disk, and all of that disk (a variable so that tests can shrink it).
var diskFree = func(dir string) (free, total int64, err error) {
	var st unix.Statfs_t
	err = unix.Statfs(dir, &st)
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize), err
}

// room refuses a checkout that would leave less of the disk free than contract.DiskReserve. It takes what the project's
// folder has of the files that git tracks, whole where Git LFS made them so and none outside a sparse checkout, and files.
func (e *Engine) room(ctx context.Context, p project, files []string) error {
	out, err := e.git(ctx, p.dir, "ls-files", "-z", "--deduplicate")
	if err != nil {
		return err
	}
	var need int64
	for _, name := range append(fields(out), files...) {
		if fi, err := os.Lstat(filepath.Join(p.dir, name)); err == nil && fi.Mode().IsRegular() {
			need += (fi.Size() + 4095) &^ 4095 // a disk gives whole blocks
		}
	}
	free, total, err := diskFree(filepath.Dir(p.dir))
	missing := need + contract.DiskReserve(total) - free
	if err != nil || missing <= 0 {
		return nil // what the disk does not say, git will
	}
	return contract.RefuseCopy(contract.CopyRefusalDiskFull, nil, "the disk is nearly full. Free %d MB, then there is room for a copy of %s", missing>>20+1, p.dir)
}

// ---------------------------------------------------------------------------------------------
// What git does not carry
// ---------------------------------------------------------------------------------------------

// include copies the files that git does not carry from the project's folder into a checkout of it (copies.md §3 step 3).
// Make uses it for a copy, check for its checkout.
func (e *Engine) include(ctx context.Context, p project, checkout string) error {
	_, files, err := e.besides(ctx, p)
	if err != nil {
		return err
	}
	return copyFiles(ctx, p.dir, checkout, files)
}

// besideGit lists what is in a folder beside the files that git tracks: what git ignores, and the rest. A folder that git
// ignores as a whole, or that is a repository of its own, is one name that ends with a slash.
func (e *Engine) besideGit(ctx context.Context, dir string) (ignored, untracked []string, err error) {
	out, err := e.gitTop(ctx, dir, "ls-files", "-z", "-o", "-i", "--exclude-standard", "--directory")
	if err != nil {
		return nil, nil, err
	}
	rest, err := e.gitTop(ctx, dir, "ls-files", "-z", "-o", "--exclude-standard")
	return fields(out), apart(dir, fields(rest)), err
}

// apart puts a folder that is a repository of its own in the place of the files in it. Git names such a folder itself, but
// it lists the files of one whose link leads nowhere, as after its project was moved.
func apart(dir string, files []string) []string {
	var out []string
	own := map[string]bool{} // by folder
	for _, name := range files {
		for up := range folders(name) {
			is, known := own[up]
			if !known {
				is = exists(filepath.Join(dir, filepath.FromSlash(up), ".git"))
				own[up] = is
			}
			if is {
				if name = ""; !known {
					name = up + "/"
				}
				break
			}
		}
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}

// besides lists what the project's folder has beside git, and which of these files a checkout gets.
func (e *Engine) besides(ctx context.Context, p project) (names, files []string, err error) {
	ignored, untracked, err := e.besideGit(ctx, p.dir)
	if err != nil {
		return nil, nil, err
	}
	names = append(ignored, untracked...)
	if exists(filepath.Join(p.dir, ".worktreeinclude")) {
		out, err := e.git(ctx, p.dir, "ls-files", "-z", "-o", "-i", "--exclude-from=.worktreeinclude")
		if err == nil && out != "" {
			out, err = e.gitWith(ctx, gitRun{dir: p.dir, stdin: out}, "check-ignore", "-z", "--stdin")
		}
		if err != nil && exitCode(err) != 1 { // 1: git ignores none of them
			return nil, nil, err
		}
		files = fields(out)
	} else {
		for _, name := range names {
			fi, err := os.Lstat(filepath.Join(p.dir, name))
			state := strings.Contains(strings.ToLower(path.Base(name)), ".tfstate") // Terraform's
			if err == nil && fi.Size() <= contract.CopyIncludeFileMaxBytes && !state && contract.IsNeverSyncedFold(name, contract.FoldWide) {
				files = append(files, name)
			}
		}
	}
	out, err := e.git(ctx, p.dir, append([]string{"ls-files", "-z", "--"}, contract.CopyLocalFiles...)...)
	if err != nil {
		return nil, nil, err
	}
	for _, name := range contract.CopyLocalFiles {
		if !slices.Contains(fields(out), name) {
			files = append(files, name)
		}
	}
	return names, files, nil
}

// copyFiles copies files of one folder to the same places in another, with their modes. It leaves out what is no plain file
// and what has something in its place there already, and it follows no link, so nothing gets out of the two folders.
func copyFiles(ctx context.Context, from, to string, files []string) error {
	for _, name := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := copyFile(from, to, name); err != nil {
			return fmt.Errorf("own copies: %w", err)
		}
	}
	return nil
}

func copyFile(from, to, name string) error {
	fi, err := os.Lstat(filepath.Join(from, name))
	if err != nil || !fi.Mode().IsRegular() {
		return nil // no such file, or gone since
	}
	in, err := os.Open(filepath.Join(from, name))
	if errors.Is(err, fs.ErrPermission) {
		return nil // the user's own programs cannot read it either
	}
	if err != nil {
		return err
	}
	defer in.Close()
	if ok, err := mkdirs(from, to, path.Dir(name)); !ok {
		return err
	}
	out, err := os.OpenFile(filepath.Join(to, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Chmod(fi.Mode().Perm()), out.Close())
}

// mkdirs makes dir and what is above it below to, with the modes they have below from. false: something that is no folder,
// such as a link, is on the way.
func mkdirs(from, to, dir string) (bool, error) {
	at := ""
	for _, part := range strings.Split(dir, "/") {
		at = path.Join(at, part)
		theirs, err := os.Lstat(filepath.Join(from, at))
		if err != nil || !theirs.IsDir() {
			return false, err
		}
		here := filepath.Join(to, at)
		if err = os.Mkdir(here, 0o700); err == nil {
			err = os.Chmod(here, theirs.Mode().Perm()|0o700)
		}
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return false, err
		}
		if fi, err := os.Lstat(here); err != nil || !fi.IsDir() {
			return false, err
		}
	}
	return true, nil
}

// lacks are the names of the folders that a command makes again and that are among names, but not in the checkout.
func lacks(names []string, checkout string) []string {
	out := []string{}
	for _, name := range names {
		for dir := range folders(name) {
			if base := path.Base(dir); slices.Contains(contract.CopyRemadeFolders, base) {
				if !slices.Contains(out, base) && !exists(filepath.Join(checkout, dir)) {
					out = append(out, base)
				}
				break
			}
		}
	}
	return out
}

// folders are the folders that name is in, the top one first, and name itself when it ends with a slash.
func folders(name string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for i, c := range name {
			if c == '/' && !yield(name[:i]) {
				return
			}
		}
	}
}
