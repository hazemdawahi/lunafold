//go:build !windows

package daemon

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

const exeEnd = ""

func daemonEnv(home string) []string {
	return []string{"HOME=" + home, "SHELL=" + filepath.Join(home, "shell"), "PATH=/usr/bin:/bin"}
}

func askToStop(f *far) error { return f.daemon.Process.Signal(syscall.SIGTERM) }

// unreadable makes a file one that nobody can read until the test ends.
func unreadable(t *testing.T, file string) {
	t.Helper()
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
}

// codexStandIn puts a codex into dir that says version and writes down how it was called, and gives the PATH that finds it.
func codexStandIn(t *testing.T, dir, version string) (path string) {
	t.Helper()
	text := "#!/bin/sh\necho \"$@\" >> '" + filepath.Join(dir, "calls") + "'\necho codex-cli " + version + "\n"
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	return "PATH=" + dir + ":/usr/bin:/bin"
}

// longRun writes a line when it begins, and one when the test lets it end.
const longRun = "echo began >> starts.log; while [ ! -e go ]; do sleep 0.1; done; echo over >> starts.log"

// The command has what the owner's shell exports, and no file of this computer does.
func TestTheEnvironmentIsInNoFile(t *testing.T) {
	const mark = "Zq7-marked-value-of-the-shell"
	f := newFar(t)
	secret := filepath.Join(t.TempDir(), "value") // outside of the home that is searched
	if err := os.WriteFile(secret, []byte(mark), 0o600); err != nil {
		t.Fatal(err)
	}
	f.write("shell", "#!/bin/sh\nFROM_SHELL=$(cat '"+secret+"')\nexport FROM_SHELL\necho \"$FROM_SHELL\"\nexec /bin/sh -c \"$4\"\n")
	f.write("applied", "5")
	f.run()
	f.ask(jobA, `echo "${#FROM_SHELL}" >> starts.log`)
	f.wait("the command", func() bool { return f.lines() != "" })
	f.is(jobA, "started")
	f.stop()
	if want := strconv.Itoa(len(mark)) + "\n"; f.lines() != want {
		t.Fatalf("the command did not have it: %q", f.lines())
	}
	files := 0
	if err := filepath.WalkDir(f.home, func(path string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() || path == f.program { // the program is this test, with the mark in it
			return err
		}
		b, err := os.ReadFile(path)
		if files++; bytes.Contains(b, []byte(mark)) {
			t.Errorf("%s has it", path)
		}
		return err
	}); err != nil || files < 5 {
		t.Fatal(files, err)
	}
}
