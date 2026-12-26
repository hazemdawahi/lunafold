//go:build unix

package copies

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	slashpath "path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// scripts are the texts of a project's contract.CopyCheckScript and contract.CopyCopyScript, "" for one that it has not
// (copies.md §6 "Which text").
type scripts struct{ check, copy string }

// digest is CopyCheck.Scripts.
func (s scripts) digest() string { return digest(s.check, s.copy) }

// byPath are the texts that the project has.
func (s scripts) byPath() map[string]string {
	texts := map[string]string{contract.CopyCheckScript: s.check, contract.CopyCopyScript: s.copy}
	maps.DeleteFunc(texts, func(_, text string) bool { return text == "" })
	return texts
}

// scriptsAt reads the two as the commit target has them, and as the project's folder has them where git does not track
// them.
func (e *Engine) scriptsAt(ctx context.Context, p project, target string) (scripts, error) {
	root, err := os.OpenRoot(p.dir) // a link that leaves the project is no script of it
	if err != nil {
		return scripts{}, fmt.Errorf("own copies: %w", err)
	}
	defer root.Close()
	read := func(name string) (string, error) {
		run := top(p.dir)
		run.stdin = target + ":" + name + "\n"
		out, err := e.gitWith(ctx, run, "cat-file", "--batch", "--follow-symlinks")
		if err != nil {
			return "", err
		}
		head, text, _ := strings.Cut(out, "\n")
		if f := strings.Fields(head); len(f) == 3 && f[1] == "blob" {
			return strings.TrimSuffix(text, "\n"), nil // git adds one
		}
		data, _ := readIn(root, name)
		return string(data), nil
	}
	check, err := read(contract.CopyCheckScript)
	if err != nil {
		return scripts{}, err
	}
	copyScript, err := read(contract.CopyCopyScript)
	return scripts{check: check, copy: copyScript}, err
}

// approvals is <state>/copies/approved.json: the digests of the texts that the owner saw, for each repository (its key).
type approvals map[string][]string

func (e *Engine) approvals() (approvals, error) {
	seen := approvals{}
	data, err := os.ReadFile(e.file("approved.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return seen, nil
	}
	if err != nil {
		return nil, fmt.Errorf("own copies: %w", err)
	}
	if err := json.Unmarshal(data, &seen); err != nil || seen == nil { // the owner is asked again
		e.deps.Logger.Warn("own copies: the approved scripts cannot be read", "err", err)
		return approvals{}, nil
	}
	return seen, nil
}

// unseen are the texts that the owner has not seen for this repository on this device, by path.
func (e *Engine) unseen(p project, s scripts) (map[string]string, error) {
	seen, err := e.approvals()
	texts := s.byPath()
	maps.DeleteFunc(texts, func(name, text string) bool { return slices.Contains(seen[p.key()], digest(name, text)) })
	return texts, err
}

// approved reports whether the owner saw both texts for this repository on this device.
func (e *Engine) approved(p project, s scripts) (bool, error) {
	texts, err := e.unseen(p, s)
	return err == nil && len(texts) == 0, err
}

// approve stores that the owner saw them.
func (e *Engine) approve(ctx context.Context, p project, s scripts) error {
	lock, err := e.lock(ctx, "approved")
	if err != nil {
		return err
	}
	defer letGo(lock)
	seen, err := e.approvals()
	if err != nil {
		return err
	}
	for name, text := range s.byPath() {
		if d := digest(name, text); !slices.Contains(seen[p.key()], d) {
			seen[p.key()] = append(seen[p.key()], d)
		}
	}
	data, err := json.MarshalIndent(seen, "", "  ")
	if err != nil {
		return fmt.Errorf("own copies: %w", err)
	}
	return config.WriteFileAtomic(e.file("approved.json"), append(data, '\n'), 0o600)
}

// checkDir is the checkout in which a copy's check runs, beside the copy.
func checkDir(r *record) string {
	return filepath.Join(filepath.Dir(r.Copy.Path), "check-"+filepath.Base(r.Copy.Path))
}

// check runs the project's check on commit in a checkout of its own and stores how it went in r.Copy.Check (copies.md
// §6); passed is where the copy stands after a check that passed. When ctx ends it stops the scripts, takes the run back
// and returns ctx's error.
func (e *Engine) check(ctx context.Context, p project, r *record, commit string, s scripts, passed contract.CopyState) error {
	err := e.takePorts(ctx, func(port int64) error {
		r.CheckPort = port
		r.stands(contract.CopyStateChecking)
		r.Copy.Check = &contract.CopyCheck{Commit: commit, Scripts: s.digest(), Result: contract.CopyCheckRunning, StartedAt: e.now()}
		return e.store(r)
	})
	var result *contract.CopyCheck
	if err == nil {
		result, err = e.tryOut(ctx, p, r, commit, s)
	}
	if err != nil {
		if left := e.dropCheck(p, r); left != nil {
			return errors.Join(err, left)
		}
		return err
	}
	e.clearCheck(r)
	result.EndedAt = new(e.now())
	r.Copy.Check, r.CheckPort = result, 0
	if result.Result == contract.CopyCheckPassed {
		r.stands(passed)
	} else {
		r.stands(contract.CopyStateCheckFailed)
	}
	return e.store(r)
}

// tryOut makes the checkout, runs the scripts in it and says how it went.
func (e *Engine) tryOut(ctx context.Context, p project, r *record, commit string, s scripts) (*contract.CopyCheck, error) {
	c, dir := *r.Copy.Check, checkDir(r) // not that one itself: who was told of the change may still read it
	if err := os.Remove(e.file(r.Copy.CopyID + ".log")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("own copies: %w", err)
	}
	if err := e.checkout(ctx, p, r, dir, commit, s); err != nil {
		return nil, err
	}
	before, err := e.touched(ctx, dir, commit)
	if err != nil {
		return nil, err
	}
	failed := func(how contract.CopyCheckFailure, code int) *contract.CopyCheck {
		c.Result, c.Failure = contract.CopyCheckFailed, how
		if code < 0 {
			c.Failure = contract.CopyFailureTimeout
		} else {
			c.ExitCode = new(int64(code))
		}
		return &c
	}
	if s.copy != "" {
		defer func() {
			log := e.file(r.Copy.CopyID + ".log")
			end, _ := os.Stat(log)
			code, err := e.runScript(context.WithoutCancel(ctx), p, r, dir, s.copy, true, "drop")
			if err != nil || code != 0 {
				e.deps.Logger.Warn("own copies: copy.sh drop failed after a check", "copyId", r.Copy.CopyID, "exitCode", code, "err", err)
			} else if now, err := os.Stat(log); err == nil && end != nil && now.Size() > end.Size() {
				_ = os.Truncate(log, end.Size()) // the log ends with what the check said last
			}
		}()
		if code, err := e.runScript(ctx, p, r, dir, s.copy, true, "make"); err != nil {
			return nil, err
		} else if code != 0 {
			return failed(contract.CopyFailurePrepare, code), nil
		}
	}
	if code, err := e.runScript(ctx, p, r, dir, s.check, true); err != nil {
		return nil, err
	} else if code != 0 {
		return failed(contract.CopyFailureExit, code), nil
	}
	after, err := e.touched(ctx, dir, commit)
	if err != nil {
		return nil, err
	}
	for path := range after {
		if !before[path] {
			c.Paths = append(c.Paths, path)
		}
	}
	// Git does not look at the two texts: it may not track them, or have another version (checkout).
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("own copies: %w", err)
	}
	defer root.Close()
	for name, text := range s.byPath() {
		if have, err := readIn(root, name); (err != nil || string(have) != text) && !slices.Contains(c.Paths, name) {
			c.Paths = append(c.Paths, name)
		}
	}
	if len(c.Paths) > 0 {
		slices.Sort(c.Paths)
		return failed(contract.CopyFailureChangedFiles, 0), nil
	}
	c.Result = contract.CopyCheckPassed
	return &c, nil
}

// checkout makes dir a checkout of commit with a repository of its own (repository). It gets the two texts, and what git does
// not carry.
func (e *Engine) checkout(ctx context.Context, p project, r *record, dir, commit string, s scripts) error {
	if err := removeAll(dir); err != nil {
		return fmt.Errorf("own copies: %w", err)
	}
	if err := e.room(ctx, p, nil); err != nil {
		return err
	}
	if err := e.repository(ctx, p, r, dir, commit); err != nil {
		return err
	}
	run, err := e.changing(ctx, r, dir)
	if err != nil {
		return err
	}
	run.hold = nil // it can be stopped: the checkout goes then
	if _, err := e.gitWith(ctx, run, "reset", "-q", "--hard", commit); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir) // a link in the commit does not lead out of the checkout
	if err != nil {
		return fmt.Errorf("own copies: %w", err)
	}
	defer root.Close()
	for name, text := range s.byPath() {
		have, err := root.ReadFile(name)
		tracked := err == nil
		if tracked && string(have) == text {
			continue
		}
		folder := slashpath.Dir(name)
		if fi, err := root.Lstat(folder); err == nil && !fi.IsDir() {
			if err := root.Remove(folder); err != nil {
				return fmt.Errorf("own copies: %w", err)
			}
		}
		if err := root.MkdirAll(folder, 0o755); err != nil {
			return fmt.Errorf("own copies: %w", err)
		}
		if err := root.RemoveAll(name); err != nil {
			return fmt.Errorf("own copies: %w", err)
		}
		if err := proc.WriteProgram(func() error { return root.WriteFile(name, []byte(text), 0o755) }); err != nil {
			return fmt.Errorf("own copies: %w", err)
		}
		if tracked { // a check that ends with `git diff --exit-code` does not see that the copy has another one
			if _, err := e.gitWith(ctx, run, "update-index", "--assume-unchanged", name); err != nil {
				return err
			}
		}
	}
	return e.include(ctx, p, dir)
}

// repository makes the .git of a check's checkout, with commit as its HEAD. It has the project's objects, branches, tags and
// settings and the copy's sparse patterns, and nothing that a script does with git there reaches the project: no setting, no
// branch or tag, and no stash of the owner's, which `git stash pop` would take.
func (e *Engine) repository(ctx context.Context, p project, r *record, dir, commit string) error {
	own, err := e.gitDir(ctx, r.Copy.Path)
	if err != nil {
		return err
	}
	format, err := e.gitTop(ctx, p.dir, "rev-parse", "--show-object-format")
	if err != nil {
		return err
	}
	lfs, err := e.gitTop(ctx, p.dir, "config", "--type=path", "lfs.storage")
	if err != nil && exitCode(err) != 1 {
		return err
	}
	if lfs = strings.TrimSuffix(lfs, "\n"); lfs == "" {
		lfs = "lfs"
	}
	if !filepath.IsAbs(lfs) {
		lfs = filepath.Join(p.common, lfs)
	}
	refs, err := e.gitTop(ctx, p.dir, "for-each-ref", "--format=%(objectname) %(refname) %(symref)")
	if err != nil {
		return err
	}

	quoted := func(path string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path) + `"` }
	files := map[string]string{
		"HEAD":                    commit + "\n",
		"objects/info/alternates": filepath.Join(p.common, "objects") + "\n",
		// The format of a repository is read from this file alone, everything else from the two that it includes as well.
		"config": "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tobjectformat = " + strings.TrimSpace(format) +
			"\n[include]\n\tpath = " + quoted(filepath.Join(p.common, "config")) + "\n\tpath = " + quoted(filepath.Join(own, "config.worktree")) +
			"\n[core]\n\tbare = false\n[lfs]\n\tstorage = " + quoted(lfs) + "\n",
	}
	var packed strings.Builder
	for line := range strings.Lines(refs) {
		f := strings.Fields(line)
		switch {
		case len(f) < 2 || f[1] == "refs/stash" || strings.HasPrefix(f[1], "refs/lunafold/"):
		case len(f) > 2: // origin/HEAD
			files[f[1]] = "ref: " + f[2] + "\n"
		default:
			packed.WriteString(f[0] + " " + f[1] + "\n")
		}
	}
	files["packed-refs"] = packed.String()
	for f, from := range map[string]string{"info/sparse-checkout": own, "info/attributes": p.common, "info/exclude": p.common, "shallow": p.common} {
		if data, err := os.ReadFile(filepath.Join(from, filepath.FromSlash(f))); err == nil {
			files[f] = string(data)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("own copies: %w", err)
		}
	}
	for f, text := range files {
		path := filepath.Join(dir, ".git", filepath.FromSlash(f))
		err := os.MkdirAll(filepath.Dir(path), 0o755)
		if err == nil {
			err = os.WriteFile(path, []byte(text), 0o644)
		}
		if err != nil {
			return fmt.Errorf("own copies: %w", err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git", "refs"), 0o755); err != nil {
		return fmt.Errorf("own copies: %w", err)
	}
	return nil
}

// touched are the files that git tracks and that dir has in another way than commit. A script can have made commits of its
// own there, or switched to another: the comparison is with commit in every case. It needs no lock, since a git that the
// script ended can have left one.
func (e *Engine) touched(ctx context.Context, dir, commit string) (map[string]bool, error) {
	out, err := e.gitTop(ctx, dir, "diff", "-z", "--name-only", "--no-renames", "--no-ext-diff", commit, "--")
	if err != nil {
		return nil, err
	}
	paths := map[string]bool{}
	for _, name := range fields(out) {
		paths[name] = true
	}
	return paths, nil
}

// dropCheck deletes the checkout of a check that was cut. The copy is working again.
func (e *Engine) dropCheck(_ project, r *record) error {
	e.clearCheck(r)
	r.stands(contract.CopyStateWorking)
	r.Copy.Check, r.CheckPort = nil, 0
	return e.store(r)
}

// clearCheck deletes the checkout. One that cannot be deleted, such as with files of a container that ran as root, stops
// nothing here: the next check says so.
func (e *Engine) clearCheck(r *record) {
	if err := removeAll(checkDir(r)); err != nil {
		e.deps.Logger.Warn("own copies: the checkout of a check cannot be deleted", "copyId", r.Copy.CopyID, "err", err)
	}
}

// removeAll deletes a folder with everything in it, also with folders that nobody may write (a Go module cache).
func removeAll(dir string) error {
	err := os.RemoveAll(dir)
	if err == nil {
		return nil
	}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// ---------------------------------------------------------------------------------------------
// Running a script
// ---------------------------------------------------------------------------------------------

// watched runs a program with its arguments. A second process ends the whole group once Lunafold is gone and no longer
// holds the other end of the pipe at 3: else a check would run on when its terminal is closed, and keep its ports. What the
// shell itself says stays out of the log: bash tells of each of its programs that a signal ended.
const watched = `exec 4>&2 2>/dev/null
{ read -r x <&3; kill -KILL 0; } >/dev/null 4>&- &
exec 3<&-
"$@" 2>&4 4>&-
code=$?
kill $!
wait $!
exit $code`

// runScript runs the text of one script in dir, with the variables of the copy or of its check, and adds the output to the
// copy's log. Without args it is the check, else copy.sh. It returns the exit code, -1 for a script that ran too long. The
// script's process group is gone when it returns. Make, Restore and Remove run copy.sh in the copy itself with it.
func (e *Engine) runScript(ctx context.Context, p project, r *record, dir, text string, inCheck bool, args ...string) (code int, err error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	name := contract.CopyCheckScript
	if len(args) > 0 {
		name = contract.CopyCopyScript
	}
	alive, watch, err := os.Pipe()
	if err != nil {
		return 0, fmt.Errorf("own copies: %w", err)
	}
	defer watch.Close()
	defer alive.Close()
	output, in, err := os.Pipe()
	if err != nil {
		return 0, fmt.Errorf("own copies: %w", err)
	}
	defer output.Close()
	defer in.Close()
	log, err := openLog(e.file(r.Copy.CopyID + ".log"))
	if err != nil {
		return 0, fmt.Errorf("own copies: %w", err)
	}
	defer log.file.Close()
	line := strings.Join(append([]string{name}, args...), " ")
	log.note(line)
	file, done, err := place(dir, name, text)
	if err != nil {
		log.note(fmt.Sprintf("it cannot run here: %v", err))
		return 126, nil // as a shell says it
	}
	defer done()

	cmd := exec.Command("/bin/sh", slices.Concat([]string{"-c", watched, "sh"}, program(text), []string{file}, args)...)
	cmd.Dir, cmd.Env, cmd.SysProcAttr = dir, e.scriptEnv(p, r, inCheck), &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles, cmd.Stdout, cmd.Stderr = []*os.File{alive}, in, in
	limit := e.deps.Clock.NewTimer(contract.CopyScriptTimeoutMs * time.Millisecond)
	defer limit.Stop()
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("own copies: %s: %w", line, err)
	}
	in.Close()
	copied, exited := make(chan struct{}), make(chan struct{})
	go func() { _, _ = io.Copy(log, output); close(copied) }()
	go func() { _ = cmd.Wait(); close(exited) }()
	select {
	case <-exited:
	case <-limit.C():
		code = -1
	case <-ctx.Done():
		err = ctx.Err()
	}
	endGroup(cmd.Process.Pid) // also what a script that ended left running
	<-exited
	_ = output.SetReadDeadline(time.Now().Add(time.Second)) // a program that left the group can hold the other end
	<-copied
	switch status := cmd.ProcessState.Sys().(syscall.WaitStatus); {
	case err != nil:
		return 0, err
	case code < 0:
		log.note(fmt.Sprintf("%s ran longer than %d minutes and was stopped", line, contract.CopyScriptTimeoutMs/60000))
		return -1, nil
	case status.Signaled():
		return 128 + int(status.Signal()), nil // as a shell says it
	}
	return cmd.ProcessState.ExitCode(), nil
}

// place is where the text of a script is in dir. A copy can have another version there, which nobody approved, or none:
// then the text gets a file beside it until done is called, since many scripts find their project from where they are.
func place(dir, name, text string) (file string, done func(), err error) {
	root, err := os.OpenRoot(dir) // a link in the copy does not lead out of it
	if err != nil {
		return "", nil, err
	}
	if have, err := readIn(root, name); err == nil && string(have) == text {
		root.Close()
		return name, func() {}, nil
	}
	file = approvedFile(name)
	_ = root.Remove(file) // a link there would lead to another file
	made := root.Mkdir(slashpath.Dir(name), 0o755) == nil
	done = func() {
		_ = root.Remove(file)
		if made {
			_ = root.Remove(slashpath.Dir(name))
		}
		root.Close()
	}
	if err := root.WriteFile(file, []byte(text), 0o600); err != nil {
		done()
		return "", nil, err
	}
	return file, done, nil
}

// readIn reads a file in root. A pipe there would never end, and a device never stop.
func readIn(root *os.Root, name string) ([]byte, error) {
	if fi, err := root.Stat(name); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	return root.ReadFile(name)
}

// approvedFile is the file that place makes beside a script.
func approvedFile(name string) string {
	return slashpath.Dir(name) + "/.approved-" + slashpath.Base(name)
}

// endGroup ends a process group: SIGTERM, then SIGKILL after agentExitWaitMs.
func endGroup(pgid int) {
	const step = 10 * time.Millisecond
	for _, signal := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if syscall.Kill(-pgid, signal) != nil {
			return
		}
		for waited := time.Duration(0); waited < contract.AgentExitWaitMs*time.Millisecond; waited += step {
			if syscall.Kill(-pgid, 0) != nil {
				return
			}
			time.Sleep(step)
		}
	}
}

// program is what runs a script: what its first line names, else sh.
func program(text string) []string {
	first, _, _ := strings.Cut(text, "\n")
	if rest, ok := strings.CutPrefix(first, "#!"); ok {
		if f := strings.Fields(rest); len(f) > 0 {
			return f
		}
	}
	return []string{"sh"}
}

// scriptEnv is the environment of a script (copies.md §6).
func (e *Engine) scriptEnv(p project, r *record, inCheck bool) []string {
	env, name, port := slices.Clone(e.env), r.Copy.Name, r.Copy.PortBase
	if inCheck {
		env, name, port = append(env, "CI=1"), name+"-check", r.CheckPort
	}
	// Docker Compose takes no other characters, and none of the last two at the start.
	compose := strings.TrimLeft(strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			return c
		}
		return -1
	}, strings.ToLower(filepath.Base(p.dir)+"-"+name)), "-_")
	first := strconv.FormatInt(port, 10)
	return append(env, "LUNAFOLD_COPY="+name, "LUNAFOLD_PORT_BASE="+first, "PORT="+first, "COMPOSE_PROJECT_NAME="+compose,
		"GIT_CEILING_DIRECTORIES="+filepath.Dir(r.Copy.Path))
}

// logFile is a copy's log. It keeps the newest contract.LogMaxBytes, and never stops the program that writes to it.
type logFile struct {
	file *os.File
	size int64
}

func openLog(path string) (*logFile, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	size, err := f.Seek(0, io.SeekEnd)
	return &logFile{file: f, size: size}, err
}

// note adds a line of Lunafold's own.
func (l *logFile) note(text string) {
	last := make([]byte, 1)
	if _, err := l.file.ReadAt(last, l.size-1); err == nil && last[0] != '\n' {
		text = "\n== " + text
	} else {
		text = "== " + text
	}
	_, _ = io.WriteString(l, text+"\n")
}

func (l *logFile) Write(p []byte) (int, error) {
	if l.size+int64(len(p)) > contract.LogMaxBytes { // the older half goes
		half := make([]byte, contract.LogMaxBytes/2)
		n, _ := l.file.ReadAt(half, max(0, l.size-int64(len(half))))
		_ = l.file.Truncate(0)
		n, _ = l.file.WriteAt(half[:n], 0)
		l.size = int64(n)
	}
	n, _ := l.file.WriteAt(p, l.size)
	l.size += int64(n)
	return len(p), nil
}
