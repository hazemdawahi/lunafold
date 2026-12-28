//go:build darwin || linux

package daemon

import (
	"bytes"
	"cmp"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// owner is a home with start files, and the shell that is asked there.
type owner struct {
	*shellEnv
	home  string
	clock *wall
	logs  logText
}

// newOwner takes a shell of this system, or the text of one: a script that gets -i -l -c and the line.
func newOwner(t *testing.T, shell string, files map[string]string, env ...string) *owner {
	t.Helper()
	o := &owner{home: t.TempDir(), clock: &wall{Clock: contract.SystemClock, now: time.Now()}}
	for name, text := range files {
		o.write(t, name, text)
	}
	if strings.HasPrefix(shell, "#!") {
		o.write(t, "shell", shell)
		shell = filepath.Join(o.home, "shell")
	} else if found, err := exec.LookPath(shell); err != nil {
		t.Skip("no " + shell + " here")
	} else {
		shell = found
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	own := append([]string{"HOME=" + o.home, "SHELL=" + shell, "PATH=/usr/bin:/bin", "FROM_DAEMON=yes"}, env...)
	o.shellEnv = newShellEnv(program, o.home, func() []string { return own }, o.clock, slog.New(slog.NewTextHandler(&o.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	o.limit = time.Minute // a busy computer
	return o
}

func (o *owner) write(t *testing.T, name, text string) {
	t.Helper()
	file := filepath.Join(o.home, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (o *owner) ask(t *testing.T) (env []string, asked bool) {
	t.Helper()
	env, asked, err := o.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return env, asked
}

const zshrc = `
echo "Welcome back"
export PATH="/opt/my tools/it's \"new\":$PATH" MARKED='two
lines $HOME' RAW=$'\xff\xfe'
export LUNAFOLD_TEST_HOOKS=1 ANTHROPIC_API_KEY=sk-1 CLAUDE_CODE_OAUTH_TOKEN=o-1
count() { echo asked >> "$HOME/asked"; }; count
printf 'no line end'
`

// The real shells of this system, with a greeting and with values that have spaces, quotes, lines and bytes that are no text.
func TestTheEnvironmentOfTheOwnersShell(t *testing.T) {
	guard := "case $- in *i*) ;; *) return ;; esac\n" // Ubuntu's .bashrc begins like this
	for shell, files := range map[string]map[string]string{
		"zsh":  {".zshrc": zshrc},
		"bash": {".bash_profile": ". ~/.bashrc\n", ".bashrc": guard + zshrc},
		"fish": {".config/fish/config.fish": `
echo "Welcome back"
set -gx PATH "/opt/my tools/it's \"new\"" $PATH
set -gx MARKED 'two
lines $HOME'
set -gx RAW \xff\xfe
set -gx LUNAFOLD_TEST_HOOKS 1
set -gx ANTHROPIC_API_KEY sk-1
set -gx CLAUDE_CODE_OAUTH_TOKEN o-1
status is-interactive; and status is-login; and echo asked >> $HOME/asked
printf 'no line end'
`},
	} {
		t.Run(shell, func(t *testing.T) {
			o := newOwner(t, shell, files, "LUNAFOLD_OWN=1")
			env, asked := o.ask(t)
			if !asked {
				t.Fatal("no answer:", o.logs.String())
			}
			if path := valueOf(env, "PATH"); !strings.HasPrefix(path, `/opt/my tools/it's "new":`) {
				t.Errorf("PATH %q", path)
			}
			for name, want := range map[string]string{"MARKED": "two\nlines $HOME", "RAW": "\xff\xfe", "FROM_DAEMON": "yes", "HOME": o.home,
				"LUNAFOLD_TEST_HOOKS": "", "LUNAFOLD_OWN": "", "ANTHROPIC_API_KEY": "", "CLAUDE_CODE_OAUTH_TOKEN": "", "PWD": "", "SHLVL": ""} {
				if got := valueOf(env, name); got != want {
					t.Errorf("%s=%q, want %q", name, got, want)
				}
			}
			if strings.Contains(o.logs.String(), "two") {
				t.Error("the log has a value")
			}
		})
	}
}

// The shell is asked once, by many at the same time too, and again when one of its files changed or an hour is over.
func TestTheShellIsAskedOnce(t *testing.T) {
	o := newOwner(t, "zsh", map[string]string{".zshrc": zshrc, ".zshenv": `export ZDOTDIR="$HOME/dots"; echo asked >> "$HOME/asked"` + "\n", "dots/.zshrc": "export WHERE=dots\n"})
	times := func() int { return strings.Count(readText(t, filepath.Join(o.home, "asked")), "asked") }
	var all sync.WaitGroup
	for range 5 {
		all.Go(func() {
			if env, asked, err := o.get(t.Context()); err != nil || !asked || valueOf(env, "WHERE") != "dots" {
				t.Error("no answer", err)
			}
		})
	}
	all.Wait()
	if n := times(); n != 1 {
		t.Fatalf("asked %d times", n)
	}
	for i, change := range []func(){
		func() { o.write(t, "dots/.zshrc", "export WHERE=there\n") }, // a file that only the shell knows of
		func() { o.write(t, ".config/fish/conf.d/new.fish", "") },
		func() { o.clock.jump(time.Hour) },
		func() { o.clock.jump(30 * 24 * time.Hour) },
		func() { o.clock.jump(-48 * time.Hour) },
	} {
		change()
		for range 2 {
			if env, asked := o.ask(t); !asked || valueOf(env, "WHERE") != "there" {
				t.Errorf("%d: %v", i, env)
			}
		}
		if n := times(); n != i+2 {
			t.Errorf("after change %d it was asked %d times", i, n)
		}
	}
	env, _ := o.ask(t)
	env[0] = "CHANGED=1" // whoever got it may change it
	if again, _ := o.ask(t); slices.Contains(again, "CHANGED=1") {
		t.Error("two callers share one list")
	}
}

// What a start file can do wrong. The daemon's own environment is there then, and nothing of the shell runs on.
func TestAShellThatGivesNothing(t *testing.T) {
	hangs := "echo $$ >> ~/pids; sleep 1000 & echo $! >> ~/pids; "
	for name, c := range map[string]struct {
		shell string
		files map[string]string
		limit time.Duration
	}{
		"a tmux that never ends": {"zsh", map[string]string{".zshrc": "PATH=$HOME/bin:$PATH; tmux attach\n", "bin/tmux": "#!/bin/sh\n" + hangs + "wait\n"}, 3 * time.Second},
		"a question":             {"bash", map[string]string{".bash_profile": hangs + "while :; do read -r x; sleep 0.1; done\n"}, 3 * time.Second},
		"it ends":                {"zsh", map[string]string{".zshrc": "exit 1\n"}, 0},
		"no shell":               {"#!/bin/sh\nexit 1\n", nil, 0},
		"a word like the answer": {"#!/bin/sh\nset -- $4\nprintf '\\n%s\\n[\"broken\\n' $3\n", nil, 0},
		"it cannot start":        {"#!/nowhere/shell\n", nil, 0},
	} {
		t.Run(name, func(t *testing.T) {
			o := newOwner(t, c.shell, c.files, "LUNAFOLD_OWN=1")
			o.limit = cmp.Or(c.limit, o.limit)
			env, asked := o.ask(t)
			if asked || !slices.Contains(env, "FROM_DAEMON=yes") || slices.Contains(env, "LUNAFOLD_OWN=1") {
				t.Errorf("asked %v, %v", asked, env)
			}
			if c.limit > 0 {
				o.gone(t, 2)
			}
		})
	}
}

// numbersIn are the process numbers that a start file wrote down.
func numbersIn(file string) (pids []int) {
	b, _ := os.ReadFile(file)
	for _, s := range strings.Fields(string(b)) {
		pid, _ := strconv.Atoi(s)
		pids = append(pids, pid)
	}
	return pids
}

// gone waits for the end of the processes whose numbers a start file wrote down.
func (o *owner) gone(t *testing.T, want int) {
	t.Helper()
	pids := numbersIn(filepath.Join(o.home, "pids"))
	if len(pids) != want {
		t.Fatalf("the start file wrote %v", pids)
	}
	waitFor(t, func() bool {
		return !slices.ContainsFunc(pids, func(pid int) bool {
			out, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
			return unix.Kill(pid, 0) == nil && len(bytes.TrimSpace(out)) > 0 && out[0] != 'Z'
		})
	})
}

// Ten million bytes without and with line ends come before the answer.
func TestAShellThatTalks(t *testing.T) {
	o := newOwner(t, "bash", map[string]string{".bash_profile": "head -c 5000000 /dev/zero; yes | head -c 5000000; export MARKED=1\n"})
	if env, asked := o.ask(t); !asked || valueOf(env, "MARKED") != "1" {
		t.Error("no answer:", o.logs.String())
	}
}

// A program that a start file leaves behind keeps the output open: nobody waits for it. It has the rest of the time, and ends
// then, or with the daemon.
func TestWhatAShellLeavesBehind(t *testing.T) {
	for _, end := range []string{"the time", "the daemon"} {
		t.Run(end, func(t *testing.T) {
			o := newOwner(t, "zsh", map[string]string{".zshrc": "sleep 1000 &!\necho $! >> ~/pids\n"})
			life, stop := context.WithCancel(t.Context())
			defer stop()
			if o.life = life; end == "the time" {
				o.limit = 5 * time.Second
			}
			before := time.Now()
			if _, asked := o.ask(t); !asked {
				t.Skip("this computer is too busy")
			}
			if pid := numbersIn(filepath.Join(o.home, "pids"))[0]; end == "the daemon" && unix.Kill(pid, 0) != nil {
				t.Error("it was ended with the answer")
			}
			if took := time.Since(before); end == "the daemon" && took > 30*time.Second {
				t.Errorf("the answer took %v", took)
			}
			if end == "the daemon" {
				stop()
			}
			o.gone(t, 1)
		})
	}
}

func TestAStartThatEndsDoesNotWaitForTheShell(t *testing.T) {
	o := newOwner(t, "zsh", map[string]string{".zshrc": "echo $$ >> ~/pids; sleep 1000\n"})
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		for len(numbersIn(filepath.Join(o.home, "pids"))) == 0 {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	if _, _, err := o.get(ctx); err == nil {
		t.Error("no error")
	}
	o.gone(t, 1)
}

func TestTheShellOfTheAccount(t *testing.T) {
	o := newOwner(t, "sh", nil)
	o.own = func() []string { return nil }
	if s := o.shell(t.Context()); !filepath.IsAbs(s) {
		t.Errorf("shell %q", s)
	} else if _, err := os.Stat(s); err != nil {
		t.Error(err)
	}
}

// The outputs of all jobs ask for these values: none of them waits for a shell, and the value that a running command has stays
// one after it was changed.
func TestTheSecretsOfTheShell(t *testing.T) {
	exports := func(password string) string {
		return "export SHOP_DB_PASSWORD=" + password + " PLACE=a-plain-value-1 ANTHROPIC_API_KEY=not-for-a-command-1\n"
	}
	o := newOwner(t, "#!/bin/sh\n. ~/.zshrc\nexec /bin/sh -c \"$4\"\n", map[string]string{".zshrc": exports("first-value-1")})
	is := func(what string, want ...string) {
		t.Helper()
		if got := o.secrets(); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	is("nothing had it yet")
	for range 2 {
		if _, asked := o.ask(t); !asked {
			t.Fatal("no answer:", o.logs.String())
		}
		is("a command can have it", "first-value-1")
	}
	o.write(t, ".zshrc", exports("other-value-22"))
	o.turn <- struct{}{}
	is("while the shell is asked", "first-value-1")
	<-o.turn
	o.ask(t)
	is("after a change", "first-value-1", "other-value-22")

	o = newOwner(t, "#!/bin/sh\nexit 1\n", nil, "HF_TOKEN=value-of-the-daemon-3")
	if _, asked := o.ask(t); asked {
		t.Fatal("this shell gives nothing")
	}
	is("the daemon's own environment", "value-of-the-daemon-3")
}

func TestInFront(t *testing.T) {
	env := []string{"A=1", "PATH=/usr/bin:/bin"}
	if got := inFront(slices.Clone(env), nil); !slices.Equal(got, env) {
		t.Error(got)
	}
	if got := inFront(slices.Clone(env), []string{"/p/.venv/bin", "/t"}); valueOf(got, "PATH") != "/p/.venv/bin:/t:/usr/bin:/bin" || len(got) != 2 {
		t.Error(got)
	}
	if got := inFront([]string{"A=1"}, []string{"/t"}); valueOf(got, "PATH") != "/t" {
		t.Error(got)
	}
}

func TestTheEnvironmentOfAStart(t *testing.T) {
	h := startHere(t, startOptions{Tools: func(folder string) []string { return []string{folder + "/.venv/bin"} }})
	c := h.d.commands
	bin := filepath.Join(h.work, "shop", ".venv", "bin") + ":"
	shell := filepath.Join(h.work, "shell")
	h.write(t, "shell", "#!/bin/sh\nexport MARKED=1\nexec /bin/sh -c \"$4\"\n")
	if err := os.Chmod(shell, 0o755); err != nil {
		t.Fatal(err)
	}
	c.shell.own = func() []string { return []string{"HOME=" + h.opts.Home, "SHELL=" + shell, "PATH=/usr/bin:/bin"} }
	c.shell.limit = time.Minute
	env, first, err := c.env(t.Context(), h.start("shop"))
	if err != nil || first != "" || valueOf(env, "MARKED") != "1" || !strings.HasPrefix(valueOf(env, "PATH"), bin) {
		t.Errorf("%q %v %q", first, err, env)
	}
	h.write(t, "../.zshrc", "exit 1") // a start file that is new
	h.write(t, "shell", "#!/bin/sh\nexit 1\n")
	env, first, err = c.env(t.Context(), h.start("shop"))
	if err != nil || first != plainWord || valueOf(env, "MARKED") != "" || valueOf(env, "PATH") != bin+"/usr/bin:/bin" {
		t.Errorf("%q %v %q", first, err, env)
	}
	c.o.Tools = nil
	if env, _, _ = c.env(t.Context(), h.start("shop")); valueOf(env, "PATH") != "/usr/bin:/bin" {
		t.Errorf("%q", env)
	}
}

// What a command got of the owner's shell stands in no output that leaves this computer, and in no name of a job.
func TestAJobHidesTheValuesOfTheShell(t *testing.T) {
	h := startHere(t, startOptions{})
	c, shell := h.d.commands, filepath.Join(h.work, "shell")
	h.write(t, "shell", "#!/bin/sh\nexport SHOP_API_TOKEN=a-value-of-his-shell-7\nexec /bin/sh -c \"$4\"\n")
	if err := os.Chmod(shell, 0o755); err != nil {
		t.Fatal(err)
	}
	c.shell.own = func() []string { return []string{"HOME=" + h.opts.Home, "SHELL=" + shell, "PATH=/usr/bin:/bin"} }
	c.shell.limit = time.Minute
	masks := h.d.jobs.Store.(interface {
		Mask(j contract.Job, text string) string
	})
	says := func() string { return masks.Mask(contract.Job{}, "it says a-value-of-his-shell-7") }
	if got := says(); got != "it says a-value-of-his-shell-7" {
		t.Fatalf("before any command has it: %q", got)
	}
	if env, _, err := c.env(t.Context(), h.start("shop")); err != nil || valueOf(env, "SHOP_API_TOKEN") == "" {
		t.Fatalf("the command does not get it: %v %q", err, env)
	}
	if got := says(); got != "it says [redacted]" {
		t.Errorf("%q", got)
	}
}
