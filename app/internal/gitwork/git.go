// Package gitwork saves the uncommitted work of a git folder as a commit, puts such a commit down in another folder, and
// says what a commit changes (D-826, D-827). It changes nothing that a session sees but in Put.
package gitwork

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Git runs one git. A caller on a server gives one that runs as another user. When git ended with another status than 0,
// err has ExitCode() int, as *Error and *exec.ExitError have.
type Git func(ctx context.Context, r Run) (out []byte, err error)

// Run is one git command.
type Run struct {
	Dir    string
	Env    []string // added to the runner's; wins over it
	Stdin  []byte
	Args   []string  // the whole command after "git", with the settings of this package first
	Stdout io.Writer // when set, the output goes here and out is nil; an error of it ends git
	Stderr io.Writer // when set, what git says there goes here as well, also when it ends with 0
}

// Error is a git that ended with another status than 0.
type Error struct {
	Args   []string
	Code   int
	Stderr string
}

func (e *Error) Error() string {
	lines := strings.Split(strings.TrimSpace(e.Stderr), "\n")
	cause := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "error: ") || strings.HasPrefix(l, "fatal: ") })
	return fmt.Sprintf("git %s ended with %d: %s", command(e.Args), e.Code, lines[max(cause, 0)]) // a warning can come before it
}

// ExitCode is the status git ended with, -1 when a signal ended it.
func (e *Error) ExitCode() int { return e.Code }

// settings override the owner's in every git command: no hook, no watcher, no clean-up of its own, no second file beside a
// private index (core.splitIndex), no refusal of a file for its line ends (core.safecrlf), no step into a repository
// inside (submodule.recurse), and no folder that only looks like a repository, with a configuration of its own
// (safe.bareRepository). With core.fsync the disk has an object that git writes here before a ref names it.
var settings = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false",
	"-c", "core.splitIndex=false", "-c", "core.safecrlf=false", "-c", "submodule.recurse=false", "-c", "safe.bareRepository=explicit",
	"-c", "core.fsync=objects,reference"}

// top is the environment of a git in the top folder of a working tree. Should the .git there be gone, git does not take one
// from above. It takes no lock to write down what it saw, shows each object as it is and no replacement (git replace), and
// fetches nothing that is missing: a repository can name any program for that.
func top(dir string) []string {
	return []string{"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_ALLOW_PROTOCOL=none"}
}

// command is the git command in args, behind the settings.
func command(args []string) string {
	for len(args) > 2 && args[0] == "-c" {
		args = args[2:]
	}
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

// failed reports whether git ran and ended badly, with a status or by a signal.
func failed(err error) bool {
	var e interface{ ExitCode() int }
	return errors.As(err, &e)
}

// exitCode is the status git ended with, -1 when a signal ended it or err is of another kind.
func exitCode(err error) int {
	var e interface{ ExitCode() int }
	if errors.As(err, &e) {
		return e.ExitCode()
	}
	return -1
}

// kept are the variables of git that reach it: who the owner is, and where git and its configuration are. All others are
// dropped, since one can point git at another repository, such as that of a hook which runs lunafold.
var kept = []string{"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM", "GIT_EXEC_PATH", "GIT_SSH", "GIT_SSH_COMMAND",
	"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"}

func environment(add []string) []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return strings.HasPrefix(name, "GIT_") && !slices.Contains(kept, name)
	})
	return append(append(env, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_LFS_SKIP_DOWNLOAD_ERRORS=1"), add...)
}

// Command is the Git of this user: the git on PATH with a cleaned environment. It has no terminal, so nothing can ask
// there. When ctx ends, git ends with what it started.
func Command(ctx context.Context, r Run) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", r.Args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = r.Dir, environment(r.Env), 5*time.Second
	ownSession(cmd)
	if r.Stdin != nil {
		cmd.Stdin = bytes.NewReader(r.Stdin)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if r.Stdout != nil {
		cmd.Stdout = r.Stdout
	}
	if r.Stderr != nil {
		cmd.Stderr = io.MultiWriter(&errOut, r.Stderr)
	}
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil && r.Stdout != nil:
		return nil, nil
	case err == nil:
		return out.Bytes(), nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.As(err, &exit):
		return out.Bytes(), &Error{Args: r.Args, Code: exit.ExitCode(), Stderr: errOut.String()}
	}
	return nil, fmt.Errorf("git %s: %w", command(r.Args), err)
}

// fields splits the output of a git command with -z.
func fields(out []byte) []string {
	if len(out) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
}
