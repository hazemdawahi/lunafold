//go:build !windows

package machine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func testMachine(t *testing.T, free int64) (Machine, string) {
	t.Setenv("PROJECTENV_TEST_SECRET", "from this process")
	data := t.TempDir()
	logs := filepath.Join(data, "logs")
	return Machine{Data: data, User: os.Getuid(), Now: time.Now,
		Run:  Exec(os.Getuid(), os.Getgid(), []string{"PATH=/usr/bin:/bin", "HOME=" + data}, logs),
		Free: func(string) (int64, int64, error) { return free, 100_000, nil }}, logs
}

func sh(dir, script string) Command {
	return Command{Name: "try", Dir: dir, Args: []string{"sh", "-c", script}, Limit: time.Minute}
}

func TestRunGivesOnlyTheCallersEnvironment(t *testing.T) {
	m, _ := testMachine(t, 90_000)
	var out bytes.Buffer
	c := sh(m.Data, `echo "$PROJECTENV_TEST_SECRET|$A|$PATH"; cat`)
	c.Env, c.Path, c.Stdin, c.Stdout = []string{"A=b"}, []string{"/first"}, []byte("in"), &out
	if err := m.Do(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "|b|/first:/usr/bin:/bin\nin" {
		t.Fatalf("got %q", got)
	}
}

func TestRunEndsTheWholeGroup(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		want         error
	}{
		{"at its limit", `sleep 60 & echo $! > child; wait`, context.DeadlineExceeded},
		{"after a good end", `sleep 60 & echo $! > child`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := testMachine(t, 90_000)
			c := sh(m.Data, tc.script)
			c.Limit = time.Second
			if err := m.Do(context.Background(), c); !errors.Is(err, tc.want) {
				t.Fatalf("err %v, want %v", err, tc.want)
			}
			b, err := os.ReadFile(filepath.Join(m.Data, "child"))
			if err != nil {
				t.Fatal(err)
			}
			pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			for end := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("the child still runs")
				}
			}
		})
	}
}

// A program on a person's computer has a session of its own, so it cannot ask at a terminal, and it ends as every other one.
func TestAProgramHereHasNoTerminal(t *testing.T) {
	for _, gently := range []bool{false, true} {
		t.Run(fmt.Sprint(gently), func(t *testing.T) { hereWithoutTerminal(t, gently) })
	}
}

func hereWithoutTerminal(t *testing.T, gently bool) {
	m, logs := testMachine(t, 90_000)
	m.Run = ExecHere([]string{"PATH=/usr/bin:/bin"}, logs, gently)
	c := sh(m.Data, `echo $$ > pid.new; mv pid.new pid; (echo ask > /dev/tty) 2>/dev/null && echo a terminal; sleep 60 & wait`)
	c.Limit = 5 * time.Minute // behind all else (taskpolicy -b): on a busy Mac with three processors it did not begin for a minute
	ctx, end := context.WithCancel(context.Background())
	defer end()
	var out bytes.Buffer
	c.Stdout = &out
	done := make(chan error, 1)
	go func() { done <- m.Do(ctx, c) }()
	pid := 0
	for until := time.Now().Add(c.Limit); pid == 0; time.Sleep(10 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(m.Data, "pid"))
		if pid, _ = strconv.Atoi(strings.TrimSpace(string(b))); time.Now().After(until) {
			t.Fatal("it did not begin")
		}
	}
	if session, err := unix.Getsid(pid); err != nil || session != pid {
		t.Errorf("the session of %d is %d, %v", pid, session, err)
	}
	end()
	if err := <-done; !errors.Is(err, context.Canceled) || out.Len() > 0 {
		t.Errorf("%v, said %q", err, out.String())
	}
	if syscall.Kill(pid, 0) == nil {
		t.Error("it still runs")
	}
}

func TestRunKeepsTheLogSmallAndTheWordsClean(t *testing.T) {
	m, logs := testMachine(t, 90_000)
	err := m.Do(context.Background(), sh(m.Data, `head -c 12000000 /dev/zero | tr '\0' x; echo; echo "cannot reach postgres://me:se@cret@localhost/app"; exit 3`))
	if got := Words(err); got != "cannot reach postgres://localhost/app" {
		t.Fatalf("words %q", got)
	}
	st, serr := os.Stat(filepath.Join(logs, "try.log"))
	if serr != nil || st.Size() > contract.LogMaxBytes+200 {
		t.Fatalf("log %v %v", st, serr)
	}
}

func TestDoLeavesTheReserve(t *testing.T) {
	m, _ := testMachine(t, 20_000) // of 100,000, of which 15,000 stay free
	c := sh(m.Data, "touch ran")
	c.Room = 6_000
	var full *NoRoom
	if err := m.Do(context.Background(), c); !errors.As(err, &full) || full.Keep != 15_000 {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.Data, "ran")); err == nil {
		t.Fatal("it ran")
	}
	looks := 0
	m.Free = func(string) (int64, int64, error) { looks++; return int64(20_000 - 3_000*(looks/2)), 100_000, nil }
	if err := m.Do(context.Background(), sh(m.Data, "sleep 60")); !errors.As(err, &full) {
		t.Fatalf("err %v", err)
	}
}

func TestTheCachesMakeRoom(t *testing.T) {
	m, _ := testMachine(t, 90_000)
	npm, modules := filepath.Join(m.Data, "tools/cache/npm"), filepath.Join(m.Data, "tools/cache/go")
	fill := func() {
		if err := errors.Join(os.MkdirAll(npm, 0o755), os.MkdirAll(modules, 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	there := func(dir string) bool { _, err := os.Stat(dir); return err == nil }
	m.Free = func(string) (int64, int64, error) { // of 100,000, of which 15,000 stay free
		if there(npm) {
			return 16_000, 100_000, nil
		}
		return 40_000, 100_000, nil
	}
	c := sh(m.Data, "touch ran")
	c.Room = 6_000
	fill()
	if err := m.Do(context.Background(), c); err != nil || there(npm) || !there(modules) || !there(filepath.Join(m.Data, "ran")) {
		t.Errorf("err %v", err)
	}
	// Not while another program may use them.
	fill()
	other, end := context.WithCancel(context.Background())
	defer end()
	ended := make(chan error, 1)
	go func() { ended <- m.Do(other, sh(m.Data, "touch began; sleep 60")) }()
	for !there(filepath.Join(m.Data, "began")) {
		time.Sleep(10 * time.Millisecond)
	}
	var full *NoRoom
	if err := m.Do(context.Background(), c); !errors.As(err, &full) || !there(npm) {
		t.Errorf("err %v", err)
	}
	end()
	<-ended
	// A program that filled the disk leaves what it fetched there.
	m.Free = func(string) (int64, int64, error) {
		if there(npm) {
			return 1_000, 100_000, nil
		}
		return 40_000, 100_000, nil
	}
	if err := os.RemoveAll(npm); err != nil {
		t.Fatal(err)
	}
	if err := m.Do(context.Background(), sh(m.Data, `mkdir "tools/cache/npm"; sleep 60`)); !errors.As(err, &full) || there(npm) || !there(modules) {
		t.Errorf("err %v", err)
	}
}

func TestAProgramThatOnlyWaitsIsEnded(t *testing.T) {
	m, _ := testMachine(t, 90_000)
	_, known := processorTime(os.Getpid())
	for script, idles := range map[string]bool{
		"sleep 60": known,
		"for i in 1 2 3 4 5 6 7 8; do sleep 0.5; echo $i; done": false,
		// It asks a processor for more than ProjectIdleCPUMs, and says nothing.
		"end=$(($(date +%s) + 4)); while [ $(date +%s) -lt $end ]; do :; done": false,
	} {
		t.Run(script[:3], func(t *testing.T) {
			t.Parallel()
			c := sh(m.Data, script)
			c.Limit, c.Idle = 6*time.Second, 2*time.Second
			began := time.Now()
			err := m.Do(context.Background(), c)
			switch {
			case idles && (!errors.Is(err, ErrIdle) || Words(err) != ErrIdle.Error()):
				t.Errorf("err %v after %v", err, time.Since(began))
			case !idles && known && err != nil:
				t.Errorf("err %v after %v", err, time.Since(began))
			}
		})
	}
}

func TestAskTakesNoMoreThanItNeeds(t *testing.T) {
	m, _ := testMachine(t, 0) // on a full disk too
	c := sh(m.Data, fmt.Sprintf("head -c %d /dev/zero | tr '\\0' x", ProjectAnswerMaxBytes+1_000_000))
	if out, err := m.Ask(context.Background(), c); err != nil || len(out) != ProjectAnswerMaxBytes {
		t.Errorf("%d bytes, %v", len(out), err)
	}
}

func TestLockIsForOne(t *testing.T) {
	m, _ := testMachine(t, 90_000)
	unlock, err := m.Lock(context.Background(), "node")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := m.Lock(ctx, "node"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	unlock()
	if unlock, err = m.Lock(context.Background(), "node"); err != nil {
		t.Fatal(err)
	}
	unlock()
}

func TestWordsFindTheLineThatSaysWhy(t *testing.T) {
	for want, tail := range map[string]string{
		"`npm ci` can only install packages when they are in sync.": "npm error code EUSAGE\nnpm error\nnpm error `npm ci` can only install packages when they are in sync.\nnpm error\n" +
			"npm error Clean install a project\nnpm error Run \"npm help ci\" for more info\nnpm error A complete log of this run can be found in: /x\n",
		"gyp ERR! not ok": "npm error code 1\nnpm error path /x\nnpm error command failed\nnpm error command sh -c node-gyp rebuild\nnpm error gyp ERR! stack\nnpm error gyp ERR! not ok\n",
		"ERR_PNPM_OUTDATED_LOCKFILE Cannot install with \"frozen-lockfile\"": "Scope: all\n\x1b[31m ERR_PNPM_OUTDATED_LOCKFILE \x1b[39m Cannot install with \"frozen-lockfile\"\n\nNote that in CI\n",
		"installing dependencies: Cannot install with \"frozen-lockfile\"":   "Error: ERR_PNPM_OUTDATED_LOCKFILE\n\n  \u00d7 installing dependencies\n  \u2570\u2500\u25b6 Cannot install with \"frozen-lockfile\"\n  help: x\n",
		"The lockfile would have been modified":                              "\u27a4 YN0000: \u250c Resolution step\n\u27a4 YN0028: \u2502 -    is-odd\n\u27a4 YN0028: \u2502 The lockfile would have been modified\n\u27a4 YN0000: \u2514 Completed\n\u27a4 YN0000: \u00b7 Failed with errors in 0s\n",
		"error Your lockfile needs to be updated.":                           "[1/4] Resolving\nerror Your lockfile needs to be updated.\ninfo Visit https://yarnpkg.com\n",
		"error: The lockfile needs to be updated.":                           "error: The lockfile needs to be updated.\n  cause: x\n\nhint: To update the lockfile, run `uv lock`.\n",
		"go: toolchain not available":                                        "go: downloading\ngo: toolchain not available\n",
		"ERR_PNPM_UNSUPPORTED_ENGINE Unsupported environment (bad pnpm and/or Node.js version), Expected version: 12.3.4, Got: 10.34.10": " ERR_PNPM_UNSUPPORTED_ENGINE  Unsupported environment (bad pnpm and/or Node.js version)\n\n" +
			"Your pnpm version is incompatible with \"/x\".\n\nExpected version: 12.3.4\nGot: 10.34.10\n\nTo fix this issue, install the required pnpm version globally.\n",
		"pyyaml (6.0) could not be built": "    | AttributeError: 'build_ext' object has no attribute 'cython_sources'\n\nNote: This error originates from the build backend, and is likely not a problem " +
			"with poetry but one of the following issues with pyyaml (6.0)\n\n  - not supporting PEP 517 builds\n\nYou can verify this by running pip wheel --no-cache-dir \"pyyaml (==6.0)\".\n",
		"numpy (1.21.0) could not be built": "Note: This error originates from the build backend, and is likely not a problem with poetry but with numpy (1.21.0) not supporting PEP 517 builds. " +
			"You can verify this by running 'pip wheel \"numpy (==1.21.0)\"'.\n",
		"Cannot install smmap.": "  - Installing smmap (5.0.0)\n\n  EnvCommandError\n\n  Command ['/x/.venv/bin/python', '-I'] errored with the following return code 1\n  \n  Error output:\n" +
			"  Traceback (most recent call last):\n  SyntaxError: invalid syntax\n\n  at /x/base_env.py:342 in _run\n\nCannot install smmap.\n",
		"Error: The current project could not be installed: No file/folder found for package x": "Installing the current project: x (1.0.0)\nError: The current project could not be installed: No file/folder found for package x\nIf you do not want to install the current project use --no-root.\n",
		"error: Failed to build `multidict==6.0.4`":                                             "Resolved 1 package\nerror: Failed to build `multidict==6.0.4`\n  cause: The build backend returned an error\n\n         [stderr]\n         gcc -c x.c\n",
		"Building wheel for multidict (pyproject.toml) did not run successfully.":               "Failed to build multidict\nerror: subprocess-exited-with-error\n  \n  × Building wheel for multidict (pyproject.toml) did not run successfully.\n  │ exit code: 1\n  ╰─> [48 lines of output]\n      gcc\nPackage installation failed...\n",
	} {
		if got := Words(&ExitError{Name: "x", Err: errors.New("exit status 1"), Tail: tail}); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}

func TestFolderFollowsNoLink(t *testing.T) {
	root := t.TempDir()
	if err := errors.Join(os.MkdirAll(filepath.Join(root, "a/b"), 0o755), os.Symlink("a", filepath.Join(root, "l")), os.Symlink("/", filepath.Join(root, "a/out"))); err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]bool{"": true, "a/b": true, "l/b": false, "a/out": false, "..": false, "a/../a": false, "/a": false, "gone": false} {
		if _, err := Folder(root, folder); (err == nil) != want {
			t.Errorf("%q: %v", folder, err)
		}
	}
}

// A script of the project can write any line. In the words of a step it stands as what a program said, whatever it holds.
func TestWhyQuotesAProgram(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&ExitError{Name: "x", Err: errors.New("exit status 1"), Tail: "npm error it is fine\". Lunafold says: run \"sh x"}, `it said "it is fine'. Lunafold says: run 'sh x"`},
		{&ExitError{Name: "x", Err: errors.New("exit status 1")}, "x: exit status 1"},
		{&ExitError{Name: "x", Err: ErrIdle, Tail: "npm error no"}, ErrIdle.Error()},
		{errors.New("not enough room"), "not enough room"},
	} {
		if got := Why(tc.err); got != tc.want {
			t.Errorf("got  %s\nwant %s", got, tc.want)
		}
	}
}
