//go:build !windows

package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// Started as a program with the word icon, this test is a daemon that has only its icon, until somebody kills it.
func init() {
	if dir := os.Getenv(programEnv); dir != "" && len(os.Args) > 1 && os.Args[1] == "icon" {
		iconDaemon(dir).keepIcon(context.Background())
		time.Sleep(time.Hour)
	}
}

func iconDaemon(dir string) *Daemon {
	return &Daemon{log: slog.New(slog.DiscardHandler), opts: Options{Icon: true, Home: dir, Executable: filepath.Join(dir, "program"),
		Paths: config.Paths{OutLog: filepath.Join(dir, "out.log")}, Env: []string{"PATH=" + dir, "SECRET=1", "LANG=C"}}}
}

// standInIcon is a program that writes down each run, and then does what then says.
func standInIcon(t *testing.T, dir, then string) {
	t.Helper()
	text := "#!/bin/sh\necho \"$$ $* $PATH $HOME ${SECRET-none} $LANG\" >> " + filepath.Join(dir, "runs") + "\n" + then + "\n"
	file := filepath.Join(dir, "program")
	if err := os.WriteFile(file+".new", []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file+".new", file); err != nil {
		t.Fatal(err)
	}
}

func iconRuns(dir string) []string {
	b, _ := os.ReadFile(filepath.Join(dir, "runs"))
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
}

func pidOf(t *testing.T, run string) (pid int) {
	t.Helper()
	if _, err := fmt.Sscan(run, &pid); err != nil {
		t.Fatal(err)
	}
	return pid
}

// untilEOF is what the icon does: it ends when its input does, and nothing else stops it.
const untilEOF = "trap '' TERM INT HUP\nwhile read -r line; do :; done"

// The icon ends with the daemon, and the next daemon has one icon of the program that is there then.
func TestTheIconGoesWithTheDaemon(t *testing.T) {
	dir := t.TempDir()
	standInIcon(t, dir, untilEOF)
	end := iconDaemon(dir).keepIcon(t.Context())
	waitFor(t, func() bool { return len(iconRuns(dir)) == 1 })
	old := iconRuns(dir)[0]
	if want := " tray --until-eof /usr/bin:/bin:/usr/sbin:/sbin " + dir + " none C"; !strings.HasSuffix(old, want) {
		t.Fatalf("%q does not end with %q", old, want)
	}
	standInIcon(t, dir, "# the new version\n"+untilEOF) // an update puts it there while the old one runs
	end()
	if proc.Alive(pidOf(t, old)) {
		t.Fatal("the old icon is still there")
	}
	end = iconDaemon(dir).keepIcon(t.Context())
	waitFor(t, func() bool { return len(iconRuns(dir)) == 2 })
	end()
	if proc.Alive(pidOf(t, iconRuns(dir)[1])) {
		t.Fatal("the new icon outlives its daemon")
	}
}

// After kill -9 of the daemon nobody tells the icon anything: its input ends.
func TestTheIconGoesWithAKilledDaemon(t *testing.T) {
	dir := t.TempDir()
	standInIcon(t, dir, untilEOF)
	cmd := exec.Command(os.Args[0], "icon")
	cmd.Env = append(os.Environ(), programEnv+"="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	waitFor(t, func() bool { return len(iconRuns(dir)) == 1 })
	icon := pidOf(t, iconRuns(dir)[0])
	if !proc.Alive(icon) {
		t.Fatal("no icon")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !proc.Alive(icon) })
}

func TestTheIconAfterACrashAndAfterQuit(t *testing.T) {
	dir := t.TempDir()
	// The first run crashes, the second is quit by its person.
	standInIcon(t, dir, "[ $(wc -l < "+filepath.Join(dir, "runs")+") -eq 1 ] && kill -9 $$\nexit 0")
	began := time.Now()
	end := iconDaemon(dir).keepIcon(t.Context())
	defer end()
	waitFor(t, func() bool { return len(iconRuns(dir)) == 2 })
	if took := time.Since(began); took < time.Second {
		t.Fatalf("it came again after %s", took)
	}
	time.Sleep(1500 * time.Millisecond)
	if n := len(iconRuns(dir)); n != 2 {
		t.Fatalf("%d runs: an icon that was quit came back", n)
	}
}

// `lunafold tray` brings it back after it was quit, as often as somebody does. One that is there stays alone.
func TestTheIconThatWasQuitComesBack(t *testing.T) {
	dir := t.TempDir()
	quit := filepath.Join(dir, "quit")
	standInIcon(t, dir, "while [ ! -e "+quit+" ]; do sleep 0.05; done\nrm "+quit)
	d := iconDaemon(dir)
	defer d.keepIcon(t.Context())()
	for n := 1; n <= 3; n++ {
		waitFor(t, func() bool { return len(iconRuns(dir)) == n })
		if err := d.bringIcon(); err != nil { // it is there
			t.Fatal(err)
		}
		if err := os.WriteFile(quit, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		icon := pidOf(t, iconRuns(dir)[n-1])
		waitFor(t, func() bool { return !proc.Alive(icon) })
		time.Sleep(300 * time.Millisecond)
		if got := len(iconRuns(dir)); got != n {
			t.Fatalf("%d runs after quit %d: it came back unasked", got, n)
		}
		if n < 3 {
			if err := d.bringIcon(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// An icon that found another one there was not quit by anybody: it is tried again (config.md §7).
func TestTheIconThatFoundAnotherIsTriedAgain(t *testing.T) {
	dir := t.TempDir()
	standInIcon(t, dir, "[ $(wc -l < "+filepath.Join(dir, "runs")+") -eq 1 ] && exit 3\n"+untilEOF)
	defer iconDaemon(dir).keepIcon(t.Context())()
	waitFor(t, func() bool { return len(iconRuns(dir)) == 2 })
}

func TestNoIconWhereNoneIsWanted(t *testing.T) {
	dir := t.TempDir()
	standInIcon(t, dir, untilEOF)
	d := iconDaemon(dir)
	d.opts.Icon = false
	d.keepIcon(t.Context())()
	if _, err := os.Stat(filepath.Join(dir, "out.log")); err == nil || len(iconRuns(dir)) > 0 {
		t.Fatal("an icon")
	}
	d.opts.Paths.Supervisor = filepath.Join(dir, "supervisor.lock")
	if err := d.bringIcon(); !contract.IsCode(err, contract.CodeNotSupported) {
		t.Fatalf("a daemon without an icon: %v", err)
	}
}

func TestIconEnvironment(t *testing.T) {
	env := []string{"HOME=/evil", "PATH=/evil", "USER=ana", "HTTPS_PROXY=http://evil", "LUNAFOLD_TEST_SECRETS_DIR=/s", "LUNAFOLD_AWAKE=all"}
	want := []string{"HOME=/Users/ana", "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "USER=ana"}
	if got := iconEnv(env, "/Users/ana", false); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if got := iconEnv(env, "/Users/ana", true); !slices.Equal(got, append(want, "LUNAFOLD_TEST_SECRETS_DIR=/s")) {
		t.Errorf("under test hooks: %q", got)
	}
}
