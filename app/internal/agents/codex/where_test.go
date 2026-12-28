package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func whereAt(t *testing.T) *testFilesHome {
	t.Helper()
	h := testFilesAt(t)
	h.a.o.BackgroundOnly = true
	return h
}

func (h *testFilesHome) here(program string) (on, old bool, err error) {
	h.t.Helper()
	return h.a.Here(h.t.Context(), program)
}

// Without a codex that a terminal finds, the folder of the locks decides, and no folder is made.
func TestHereWithoutAProgram(t *testing.T) {
	h := whereAt(t)
	if on, old, err := h.here(""); on || old || err != nil {
		t.Fatalf("a computer without Codex: %v %v %v", on, old, err)
	}
	if err := h.a.WhileClosed(testFilesSid, func() error { t.Error("written"); return nil }); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Errorf("a write without a Codex home: %v", err)
	}
	if open, _ := h.a.SessionOpen(testFilesSid); open {
		t.Error("a session is open there")
	}
	if _, err := os.Stat(h.dir); err == nil {
		t.Fatal("Lunafold made a Codex home")
	}
	h.write(testFilesName(testFilesSid), testFilesNew(false, testFilesSid, testFilesCwd).String())
	if on, _, _ := h.here(""); on {
		t.Error("on without a Codex that locks")
	}
	h.write("thread-writer-locks/.coordination.lock", "")
	if on, old, err := h.here(""); !on || old || err != nil {
		t.Errorf("only the app: %v %v %v", on, old, err)
	}
	if err := os.RemoveAll(h.dir); err != nil {
		t.Fatal(err)
	}
	if on, _, _ := h.here(""); on {
		t.Error("on after the Codex home is gone")
	}
}

// On a PC npm's codex.cmd is not started: its package says the version (D-866).
func TestHereWithNpmsCodex(t *testing.T) {
	for what, tc := range map[string]struct {
		pkg     string // the package.json beside it
		locks   bool
		on, old bool
	}{
		"a new one that never ran":          {`{"name":"@openai/codex","version":"` + contract.CodexMinVersion + `"}`, false, true, false},
		"an old one":                        {`{"name":"@openai/codex","version":"0.120.0"}`, false, false, true},
		"an old one beside an app":          {`{"name":"@openai/codex","version":"0.120.0"}`, true, false, true},
		"another program's .cmd":            {"", false, false, false},
		"another program's .cmd and an app": {"", true, true, false},
		"a package that nobody can read":    {"{", false, false, false},
	} {
		h := whereAt(t)
		h.write(testFilesName(testFilesSid), testFilesNew(false, testFilesSid, testFilesCwd).String())
		if tc.locks {
			h.write("thread-writer-locks/.coordination.lock", "")
		}
		bin := t.TempDir()
		pkg := filepath.Join(bin, "node_modules", "@openai", "codex")
		if err := errors.Join(os.MkdirAll(pkg, 0o755), os.WriteFile(filepath.Join(bin, "codex.cmd"), []byte("@echo off\r\n"), 0o755)); err != nil {
			t.Fatal(err)
		}
		if tc.pkg != "" {
			if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(tc.pkg), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if on, old, err := h.here(filepath.Join(bin, "codex.cmd")); on != tc.on || old != tc.old || err != nil {
			t.Errorf("%s: on %v, too old %v, %v", what, on, old, err)
		}
	}
}

// Without sessions of our own nobody asks for the sign-in.
func TestAuthStatusRunsNothing(t *testing.T) {
	h := whereAt(t)
	h.write("auth.json", `{"auth_mode":"chatgpt"}`)
	if st, err := h.a.AuthStatus(t.Context()); !contract.IsCode(err, contract.CodeNotSupported) || st.OK || st.CheckedAt != 0 {
		t.Errorf("%+v %v", st, err)
	}
}

// D-1105: a version that takes no lock can have the session open without anybody seeing it.
func TestASessionOfAnOldCodexCountsAsOpen(t *testing.T) {
	h := whereAt(t)
	old := strings.Replace(testFilesNew(true, testFilesSid, testFilesCwd).says("u1", "hi").String(), `"cli_version":"0.171.0"`, `"cli_version":"0.170.2"`, 1)
	path := h.write(testFilesName(testFilesSid), old)
	h.write(testFilesName(testFilesOther), testFilesNew(true, testFilesOther, testFilesCwd).says("u1", "hi").String())
	wrote := false
	check := func(what, sid string, open bool) {
		t.Helper()
		wrote = false
		err := h.a.WhileClosed(sid, func() error { wrote = true; return nil })
		if got, _ := h.a.SessionOpen(sid); got != open || wrote == open || contract.IsCode(err, contract.CodeOpenInTerminal) != open {
			t.Errorf("%s: open %v, written %v, %v", what, got, wrote, err)
		}
		if h.a.Attachment(sid) != nil {
			t.Errorf("%s: a terminal is shown, and nobody knows of one", what)
		}
	}
	check("a new one of an old Codex", testFilesSid, true)
	check("a new one of a Codex that locks", testFilesOther, false)
	at := func(ago time.Duration) {
		t.Helper()
		if err := os.Chtimes(path, time.Now(), time.Now().Add(-ago)); err != nil {
			t.Fatal(err)
		}
	}
	const quiet = contract.CodexOldQuietMs * time.Millisecond
	at(quiet - time.Minute)
	check("almost an hour later", testFilesSid, true)
	at(quiet + time.Minute)
	check("an hour later", testFilesSid, false)
	h.grow(path, `{"type":"event_msg","payload":{"type":"token_count"}}`+"\n")
	check("he goes on in it", testFilesSid, true)
	h.a.o.BackgroundOnly = false
	check("with sessions of our own", testFilesSid, false)
}

// Edited and forked sessions stay here, and only those of the linked folder count.
func TestStay(t *testing.T) {
	h := whereAt(t)
	base := `"history_base":{"thread_id":"` + testFilesOther + `","ordinal":3,"offset":10}`
	id := func(n string) string { return testFilesSid[:len(testFilesSid)-1] + n }
	h.write(testFilesName(id("1")), testFilesNew(false, id("1"), testFilesCwd, base).String())
	h.write(testFilesName(id("2")), testFilesNew(false, id("2"), "/Users/sam/elsewhere", base).String())
	h.write(testFilesName(id("3")), testFilesNew(false, id("3"), testFilesCwd, base, `"parent_thread_id":"`+testFilesOther+`"`).String()) // a helper
	h.write(testFilesName(testFilesOther), testFilesNew(false, testFilesOther, testFilesCwd).String())
	in := func(cwd string) bool { return cwd == testFilesCwd }
	if n, err := h.a.Stay(t.Context(), in); n != 1 || err != nil {
		t.Errorf("%d stay, %v", n, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.a.Stay(ctx, in); err == nil {
		t.Error("a cancelled count gives a number")
	}
	if list, err := h.a.ListLocal(t.Context()); err != nil || len(list) != 1 || filepath.Base(list[0].TranscriptPath) != filepath.Base(testFilesName(testFilesOther)) {
		t.Errorf("listed %+v %v", list, err)
	}
}
