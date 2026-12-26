//go:build unix

package homebrew

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine/machinetest"
)

// mac is a Mac whose Homebrew is a script: it writes down how it was called, and then runs <name>.info, <name>.dry or
// <name>.install of its folder of answers, where the test has one.
type mac struct {
	*machinetest.World
	apps string
}

func newMac(t *testing.T) *mac {
	if os.Getuid() == 0 {
		t.Skip("root may write everywhere")
	}
	w := &mac{World: machinetest.New(t, t.TempDir())}
	w.apps = filepath.Join(w.Dir, "Applications")
	if err := os.MkdirAll(w.apps, 0o755); err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(w.Dir, "homebrew")
	w.File(filepath.Join(prefix, "bin", "brew"), 0o755, w.Script("brew", `
env > "$W/env"
for name; do :; done
part=install; [ "$1" = info ] && part=info; [ "$2" = --dry-run ] && part=dry
[ ! -e "$W/answers/$name.$part" ] || . "$W/answers/$name.$part"`))
	old := Places
	Places = []string{prefix}
	t.Cleanup(func() { Places = old })
	return w
}

func (w *mac) answer(name, script string) {
	w.File(filepath.Join(w.Dir, "answers", name), 0o644, script)
}

// cask lets Homebrew answer with these artifacts; APPS in them is the folder of the apps.
func (w *mac) cask(name, artifacts, more string) {
	w.answer(name+".info", fmt.Sprintf("cat <<'END'\n==> Downloading the list\n{\"casks\":[{\"token\":%q,\"tap\":\"homebrew/cask\",\"installed\":null,\"artifacts\":[%s]%s}]}\nEND",
		name, strings.ReplaceAll(artifacts, "APPS", w.apps), more))
}

func (w *mac) install(name string, cask bool) error {
	return Install(context.Background(), w.Machine, name, cask)
}

func (w *mac) log() string {
	b, _ := os.ReadFile(filepath.Join(w.Data, "logs", "project", "homebrew.log"))
	return string(b)
}

func TestInstallFormula(t *testing.T) {
	w := newMac(t)
	t.Setenv("HOMEBREW_CASK_OPTS", "--force")
	if err := w.install("jq", false); err != nil {
		t.Fatal(err)
	}
	same(t, "calls", strings.Join(w.Calls(), "; "), "brew install --dry-run --formula jq; brew install --formula jq")
	b, _ := os.ReadFile(filepath.Join(w.Dir, "env"))
	var env []string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "HOMEBREW_") {
			env = append(env, l)
		}
	}
	slices.Sort(env)
	same(t, "environment", strings.Join(env, " "), "HOMEBREW_NO_ANALYTICS=1 HOMEBREW_NO_ASK=1 HOMEBREW_NO_AUTOREMOVE=1 HOMEBREW_NO_AUTO_UPDATE=1 "+
		"HOMEBREW_NO_ENV_HINTS=1 HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK=1 HOMEBREW_NO_INSTALL_CLEANUP=1 HOMEBREW_NO_INSTALL_UPGRADE=1")
}

func TestInstallNames(t *testing.T) {
	w := newMac(t)
	for _, name := range []string{"", "-f", "--force", "a/b/c", "a b", "jq;id", "$(id)", "JQ", "../jq", "jq\n-f"} {
		for _, cask := range []bool{false, true} {
			if err := w.install(name, cask); !errors.Is(err, ErrFailed) {
				t.Errorf("%q: %v", name, err)
			}
		}
	}
	if calls := w.Calls(); calls != nil {
		t.Errorf("brew was called: %q", calls)
	}
	Places = nil
	if err := w.install("jq", false); !errors.Is(err, ErrBusy) {
		t.Errorf("without Homebrew: %v", err)
	}
}

func TestInstallUpgradesNothing(t *testing.T) {
	w := newMac(t)
	w.answer("tmux.dry", "echo '==> Would install 1 formula:'; echo tmux 3.8a; echo '==> Would upgrade 1 dependency for tmux:'; echo 'libevent 2.1.12_1 -> 2.1.13_1'")
	err := w.install("tmux", false)
	if !errors.Is(err, ErrFailed) {
		t.Fatal(err)
	}
	same(t, "calls", w.Calls(), "[brew install --dry-run --formula tmux]")
	if log := w.log(); !strings.Contains(log, "libevent 2.1.12_1 -> 2.1.13_1") || !strings.Contains(log, "Lunafold did not install tmux: that would upgrade tools that are here.") {
		t.Errorf("the log does not say why: %s", log)
	}
	// One that came along with another tool, and is older than Homebrew's.
	w.answer("ffmpeg.dry", "echo 'Error: ffmpeg 9.1 is already installed\nTo upgrade to 9.1_1, run:\n  brew upgrade ffmpeg' >&2; exit 1")
	if err := w.install("ffmpeg", false); err != nil {
		t.Errorf("a tool that is here: %v", err)
	}
	same(t, "calls", w.Calls(), "[brew install --dry-run --formula ffmpeg]")
}

// On a Mac that Homebrew has no finished builds for, one tool could take hours.
func TestInstallBuildsNothing(t *testing.T) {
	w := newMac(t)
	w.answer("jq.dry", "echo '==> Would install 1 formula:'; echo jq; echo '==> 2 homebrew/core formulae that would build from source'; echo 'jq oniguruma'")
	if err := w.install("jq", false); !errors.Is(err, ErrUnbuilt) || errors.Is(err, ErrFailed) {
		t.Fatal(err)
	}
	same(t, "calls", w.Calls(), "[brew install --dry-run --formula jq]")
	if log := w.log(); !strings.Contains(log, "Lunafold did not install jq: it has no finished build for this Mac.") {
		t.Errorf("the log does not say why: %s", log)
	}
}

func TestInstallEnds(t *testing.T) {
	w := newMac(t)
	w.cask("zed", `{"app":["Zed.app"],"target":"APPS/Zed.app"}`, "")
	for _, c := range []struct {
		name, said string
		cask       bool
		want       error
		why        string
	}{
		{"jq", "Error: jq: Failed to download resource \"jq\"", false, ErrFailed, `it said "Error: jq: Failed to download resource 'jq'"`},
		{"jq", "Error: A `brew install jq` process has already locked /opt/homebrew/Cellar/jq.\nPlease wait for it to finish or terminate it to continue.", false, ErrBusy, ""},
		{"jq", "Error: Another `brew update` process is already running.\nPlease wait for it to finish or terminate it to continue.", false, ErrBusy, ""},
		{"jq", "Error: oniguruma 6.9 is already installed from a/tap!", false, ErrFailed, ""},
		{"zed", "sudo: a terminal is required to read the password; either use the -S option\nError: Failure while executing", true, ErrPassword, ""},
		{"zed", "Error: It seems there is already a Binary at '/opt/homebrew/bin/zed'.", true, ErrFailed, ""},
	} {
		w.answer(c.name+".install", "cat >&2 <<'END'\n"+c.said+"\nEND\nexit 1")
		err := w.install(c.name, c.cask)
		for _, one := range []error{ErrBusy, ErrPassword, ErrFailed} {
			if errors.Is(err, one) != (one == c.want) {
				t.Errorf("%q: %v", c.said, err)
			}
		}
		if c.why != "" {
			same(t, c.said, machine.Why(err), c.why)
		}
	}
}

func TestInstallCask(t *testing.T) {
	w := newMac(t)
	closed := filepath.Join(w.Dir, "closed")
	if err := os.Mkdir(closed, 0o555); err != nil {
		t.Fatal(err)
	}
	w.File(filepath.Join(w.apps, "There.app", "Contents", "Info.plist"), 0o644, "")
	const app = `{"app":["Zed.app"],"target":"APPS/Zed.app"}`
	for _, c := range []struct {
		name, artifacts, more string
		want                  error
		comes                 bool
	}{
		{"plain", `{"uninstall":[{"quit":"x"}]},` + app + `,{"binary":["x",{"target":"zed"}],"target":"APPS/bin/zed"},{"zap":[]},{"manpage":["x"]},` +
			`{"zsh_completion":["x"]},{"generate_completions_from_executable":["x"]}`, `,"depends_on":{"macos":{">=":["12"]},"formula":["jq"]}`, nil, true},
		{"command", `{"binary":["x"]}`, "", nil, true},
		{"font", `{"font":["X.ttf"],"target":"APPS/Fonts/X.ttf"}`, "", nil, true},
		{"there", `{"app":["There.app"],"target":"APPS/There.app"}`, "", nil, false},
		{"installed", app, `,"installed":"1.0"`, nil, false},
		{"pkg", `{"pkg":["x.pkg"]},{"zap":[]}`, "", ErrPassword, false},
		{"installer", app + `,{"installer":[{"script":{}}]}`, "", ErrPassword, false},
		{"script", app + `,{"postflight_steps":[]}`, "", ErrPassword, false},
		{"oldscript", app + `,{"preflight":null}`, "", ErrPassword, false},
		{"needs", app, `,"depends_on":{"cask":["pkg"]}`, ErrPassword, false},
		{"closed", `{"app":["Zed.app"],"target":"` + closed + `/Zed.app"}`, "", ErrPassword, false},
		{"nothing", `{"zap":[]}`, "", ErrPassword, false},
		{"foreign", app, `,"tap":"hashicorp/tap"`, ErrFailed, false},
	} {
		w.cask(c.name, c.artifacts, c.more)
		if err := w.install(c.name, true); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
		want := "brew info --json=v2 --cask " + c.name
		if c.comes {
			want += "; brew install --dry-run --cask " + c.name + "; brew install --cask " + c.name
		}
		same(t, c.name, strings.Join(w.Calls(), "; "), want)
	}
	for name, script := range map[string]string{"gone": "echo \"Error: Cask 'gone' is unavailable: No Cask with this name exists.\" >&2; exit 1", "odd": "echo '[]'"} {
		w.answer(name+".info", script)
		if err := w.install(name, true); !errors.Is(err, ErrFailed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	same(t, "an older answer", target("app", []byte(`["Zed.app",{"x":1}]`), nil), "/Applications/Zed.app")
}

func TestInstallStops(t *testing.T) {
	w := newMac(t)
	w.answer("jq.install", `sleep 600 & echo $! > "$W/child.new"; mv "$W/child.new" "$W/child"; wait`)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	end := make(chan error, 1)
	go func() { end <- Install(ctx, w.Machine, "jq", false) }()
	var pid int
	for until := time.Now().Add(time.Minute); pid == 0; time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(filepath.Join(w.Dir, "child")); err == nil {
			fmt.Sscan(string(b), &pid)
		}
		if time.Now().After(until) {
			t.Fatal("the install did not begin")
		}
	}
	stop()
	err := <-end
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrFailed) || errors.Is(err, ErrBusy) {
		t.Errorf("a stop: %v", err)
	}
	for until := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) { // the system still puts it away
		if time.Now().After(until) {
			t.Fatal("what brew started still runs")
		}
	}
	w.Calls()

	free := w.Machine
	free.Free = func(string) (int64, int64, error) { return 1e9, 100e9, nil }
	var full *machine.NoRoom
	if err := Install(context.Background(), free, "jq", false); !errors.As(err, &full) || errors.Is(err, ErrFailed) {
		t.Errorf("a full disk: %v", err)
	}
	if calls := w.Calls(); calls != nil {
		t.Errorf("brew was called on a full disk: %q", calls)
	}
}
