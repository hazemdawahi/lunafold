//go:build !windows

package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The version decides before everything else, and a program is asked once while its file stays the same.
func TestHereAsksTheProgram(t *testing.T) {
	h := whereAt(t)
	program, calls := filepath.Join(t.TempDir(), "codex"), filepath.Join(t.TempDir(), "calls")
	says := func(version string, at time.Time) {
		t.Helper()
		testProcWrite(t, program, "#!/bin/sh\necho \"$@\" >> '"+calls+"'\n"+version+"\n", 0o755)
		if err := os.Chtimes(program, at, at); err != nil {
			t.Fatal(err)
		}
	}
	h.a.o.Environ = func() []string { return []string{"PATH=" + os.Getenv("PATH")} }
	asked := func() int {
		raw, _ := os.ReadFile(calls)
		if rest := strings.ReplaceAll(string(raw), "--version\n", ""); rest != "" {
			t.Errorf("Codex was started with %q", rest)
		}
		return strings.Count(string(raw), "\n")
	}
	check := func(what string, on, old, fails bool, questions int) {
		t.Helper()
		gotOn, gotOld, err := h.here(program)
		if gotOn != on || gotOld != old || (err != nil) != fails || asked() != questions {
			t.Fatalf("%s: on %v, old %v, %v, asked %d times", what, gotOn, gotOld, err, asked())
		}
	}
	start := time.Now().Add(-time.Hour)
	says("echo codex-cli 0.171.0", start)
	check("no Codex home yet", false, false, false, 1)
	if err := os.Mkdir(h.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	check("new enough", true, false, false, 1)
	locks := h.write("thread-writer-locks/.coordination.lock", "")
	check("somebody opened a session", true, false, false, 1)

	says("echo codex-cli 0.170.2", start.Add(time.Minute))
	check("too old, beside an app that locks", false, true, false, 2)
	check("asked again", false, true, false, 2)
	says("echo codex-cli 0.180.0", start.Add(time.Minute)) // a version manager's file stays the same
	check("nobody can see that", false, true, false, 2)
	if err := os.Chtimes(filepath.Dir(locks), time.Now(), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(program); err != nil || !st.ModTime().Equal(start.Add(time.Minute)) {
		t.Fatal("the program's file did not stay the same")
	}
	check("until a Codex takes a lock", true, false, false, 3)

	says("exit 1", start.Add(2*time.Minute))
	check("it does not answer", false, false, true, 4)
	check("so it is asked again", false, false, true, 5)
}
