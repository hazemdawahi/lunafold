//go:build unix

package copies

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// gitSettings override the owner's in every git command (copies.md §12): no hook, no watcher, no clean-up of its own, no
// step into a repository inside, and no folder that only looks like a repository, with settings of its own. A branch's
// mergeOptions are overridden where a merge lands, which knows the branch.
var gitSettings = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false",
	"-c", "submodule.recurse=false", "-c", "safe.bareRepository=explicit", "-c", "log.showSignature=false"}

// foreignEnv are the variables that point git at another repository, such as those of a hook that runs lunafold (the list
// of `git rev-parse --local-env-vars`), and three that change what a command may do or see.
var foreignEnv = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "GIT_OBJECT_DIRECTORY", "GIT_DIR",
	"GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE", "GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE",
	"GIT_PREFIX", "GIT_SHALLOW_FILE", "GIT_COMMON_DIR", "GIT_INTERNAL_SUPER_PREFIX",
	"GIT_ALLOW_PROTOCOL", "GIT_CEILING_DIRECTORIES", "GIT_LITERAL_PATHSPECS",
}

// gitEnv is env as git and the project's scripts get it: without Lunafold's own variables, some of which are tokens, and
// with every object as it is, also where the owner has another in its place (git replace).
func gitEnv(env []string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(foreignEnv, name) || strings.HasPrefix(name, "LUNAFOLD_")
	})
	return append(out, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_LFS_SKIP_DOWNLOAD_ERRORS=1", "GIT_NO_REPLACE_OBJECTS=1")
}

// gitRun is one git command: where it runs, and what else it gets.
type gitRun struct {
	dir   string
	stdin string
	env   []string
	// hold is set for a command that changes a folder or a branch: the copy's lock (record.lock). Git holds it too, so it
	// is free only when this process and git are gone, and git runs to its end also when ctx ends (copies.md §11). A
	// command without it dies with ctx.
	hold *os.File
	// hooks is the folder of the only hooks that run, "" for none.
	hooks string
	// out gets stdout as it comes, which gitWith then does not return: a diff can be larger than the memory.
	out io.Writer
}

// gitError is a git that ended with another status than 0.
type gitError struct {
	args   []string
	code   int
	stderr string
}

func (g *gitError) Error() string {
	lines := strings.Split(strings.TrimSpace(g.stderr), "\n")
	cause := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "error: ") || strings.HasPrefix(l, "fatal: ") })
	return fmt.Sprintf("git %s ended with %d: %s", g.args[0], g.code, lines[max(cause, 0)]) // a warning can come before it
}

// paths are the files that git names in a refusal, one on each line that starts with a tab, in every language.
func (g *gitError) paths() []string {
	var out []string
	for line := range strings.Lines(g.stderr) {
		if p, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "\t"); ok {
			out = append(out, p)
		}
	}
	return out
}

// exitCode is the status git ended with, -1 when err is no gitError.
func exitCode(err error) int {
	var g *gitError
	if errors.As(err, &g) {
		return g.code
	}
	return -1
}

// git runs git in dir and returns its stdout.
func (e *Engine) git(ctx context.Context, dir string, args ...string) (string, error) {
	return e.gitWith(ctx, gitRun{dir: dir}, args...)
}

// gitWith runs git as r says and returns its stdout, also with a gitError.
func (e *Engine) gitWith(ctx context.Context, r gitRun, args ...string) (string, error) {
	out, err := e.runGit(ctx, r, args)
	if onceMore(args, exitCode(err)) {
		return e.runGit(ctx, r, args)
	}
	return out, err
}

// onceMore reports whether a git that ended with code runs again, since another git can have been in its way for a moment
// and what it did itself does not matter: one that puts objects into the repository, from which a `git gc` that a commit of
// the session started takes empty folders away, one that reads all branches while one goes, and one that lists or repairs
// the worktrees while another is half made.
func onceMore(args []string, code int) bool {
	switch args[0] {
	case "add", "commit", "commit-tree", "write-tree", "rev-list":
		return code > 0
	case "merge-tree":
		return code > 1 // 1: the two do not fit
	case "worktree":
		return code > 0 && args[1] != "add"
	}
	return false
}

// runGit is one run of git. It has no terminal, so nothing can ask there.
func (e *Engine) runGit(ctx context.Context, r gitRun, args []string) (string, error) {
	if r.hold != nil {
		ctx = context.WithoutCancel(ctx)
	}
	settings := slices.Clone(gitSettings)
	if r.hooks != "" {
		settings = append(settings, "-c", "core.hooksPath="+r.hooks)
	}
	cmd := exec.CommandContext(ctx, "git", append(settings, args...)...)
	cmd.Dir, cmd.SysProcAttr = r.dir, &syscall.SysProcAttr{Setsid: true}
	cmd.Env = slices.Concat(e.env, []string{"LANGUAGE=C"}, r.env) // lockedOut reads its words
	if r.stdin != "" {
		cmd.Stdin = strings.NewReader(r.stdin)
	}
	if r.hold != nil {
		cmd.ExtraFiles = []*os.File{r.hold}
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if r.out != nil {
		cmd.Stdout = r.out
	}
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return out.String(), nil
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(err, exec.ErrNotFound):
		return "", contract.RefuseCopy(contract.CopyRefusalNoGit, nil, "git is not installed here")
	case errors.As(err, &exit):
		return out.String(), &gitError{args: args, code: exit.ExitCode(), stderr: errOut.String()}
	}
	return "", fmt.Errorf("git %s: %w", args[0], err)
}

// fields splits the output of a git command with -z.
func fields(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
}

var gitVersionRe = regexp.MustCompile(`\d+\.\d+(\.\d+)?`)

// gitTooOld refuses a git below copyGitMinVersion. `git version` prints words of its maker around the number.
func gitTooOld(version string) error {
	v := gitVersionRe.FindString(version)
	if semver.Compare(semver.Canonical("v"+v), "v"+contract.CopyGitMinVersion) >= 0 {
		return nil
	}
	return contract.RefuseCopy(contract.CopyRefusalGitTooOld, nil, "git is %s here; own copies need %s or newer", v, contract.CopyGitMinVersion)
}
