//go:build !windows

package jobs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func newRun(t *testing.T, shared bool) (*Run, *RunView) {
	t.Helper()
	r, err := NewRun(filepath.Join(t.TempDir(), "lunafold", "runs"), shared, contract.JobRunRecord{
		RunID: contract.NewID(contract.IDPrefixRun, time.Now()), Agent: "claude", Jobs: "/h/.lunafold/jobs", Cwd: "/w/app", Space: "/w",
		LimitMs: 7190000, StartedAt: 1797431405000})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	v, err := OpenRun(r.File())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	return r, v
}

func TestRunWords(t *testing.T) {
	r, v := newRun(t, false)
	if w, wraps := v.Word(); w != contract.JobWordRest || wraps {
		t.Errorf("a new run: %q %v", w, wraps)
	}
	for i, s := range []struct{ say, want contract.JobWord }{
		{contract.JobWordReply, contract.JobWordReply},
		{contract.JobWordTool, contract.JobWordTool},
		{contract.JobWordReply, contract.JobWordReply},
		{contract.JobWordStop, contract.JobWordStop},
		{contract.JobWordTool, contract.JobWordStop}, // the agent still reports while the owner's Stop is on its way
		{contract.JobWordReply, contract.JobWordStop},
		{contract.JobWordLeave, contract.JobWordLeave},
		{contract.JobWordStop, contract.JobWordLeave},
		{contract.JobWordTool, contract.JobWordLeave},
		{contract.JobWordRest, contract.JobWordRest},
		{contract.JobWordTool, contract.JobWordTool},
	} {
		if err := r.Say(s.say); err != nil {
			t.Fatal(err)
		}
		if w, _ := v.Word(); w != s.want {
			t.Errorf("%d: after %q it says %q, want %q", i, s.say, w, s.want)
		}
	}
	for _, on := range []bool{true, false} {
		if err := r.WrapUp(on); err != nil {
			t.Fatal(err)
		}
		if w, wraps := v.Word(); w != contract.JobWordTool || wraps != on {
			t.Errorf("wrapup %v: %q %v", on, w, wraps)
		}
	}
	if err := r.put(0, field("later")); err != nil {
		t.Fatal(err)
	}
	if w, _ := v.Word(); w != contract.JobWordReply {
		t.Errorf("the word of a newer version reads as %q", w)
	}
}

func TestRunRecord(t *testing.T) {
	r, v := newRun(t, false)
	rec, err := v.Record()
	if err != nil || rec.V != 1 || rec.SessionID != nil || rec.ConversationID != nil || rec.Cwd != "/w/app" || rec.LimitMs != 7190000 {
		t.Fatalf("a new session: %+v %v", rec, err)
	}
	if err := r.PutBehind("b1x"); err != nil {
		t.Fatal(err)
	}
	if err := r.SetSession("thread \"7\"\n", "c1"); err != nil {
		t.Fatal(err)
	}
	if err := r.PutBehind("b2y"); err != nil {
		t.Fatal(err)
	}
	if rec, err = v.Record(); err != nil || *rec.SessionID != "thread \"7\"\n" || *rec.ConversationID != "c1" || rec.Agent != "claude" {
		t.Errorf("with its session: %+v %v", rec, err)
	}
	for _, id := range []string{"", "b3z\nbg b4w", "b5v\r"} { // an id that would be a line of its own
		if err := r.PutBehind(id); err == nil {
			t.Errorf("PutBehind(%q) was written", id)
		}
	}
	for id, want := range map[string]bool{"b1x": true, "b2y": true, "b1": false, "": false, "b3z": false, "b4w": false, "b5v": false} {
		if v.Behind(id) != want {
			t.Errorf("Behind(%q) = %v", id, !want)
		}
	}
	if err := r.SetSession(strings.Repeat("s", 400), "c1"); err == nil {
		t.Error("an id that does not fit was written over what follows")
	}
	b, err := os.ReadFile(r.File())
	if err != nil || strings.Count(string(b), "\n") != 4 || !strings.HasPrefix(string(b), "rest"+strings.Repeat(" ", 12)+"\n{") {
		t.Errorf("the file, %v:\n%s", err, b)
	}
}

func TestRunIsOverWithItsLock(t *testing.T) {
	r, v := newRun(t, false)
	dir := filepath.Dir(r.File())
	if v.Over() {
		t.Error("over while its agent lives")
	}
	left := filepath.Join(dir, contract.NewID(contract.IDPrefixRun, time.Now())) // of a daemon that crashed
	b, err := os.ReadFile(r.File())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(left, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SweepRuns(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a run that nobody holds stays: %v", err)
	}
	if _, err := os.Stat(r.File()); err != nil {
		t.Errorf("a run that lives went: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if !v.Over() {
		t.Error("not over after its end")
	}
	if _, err := OpenRun(r.File()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the file after the end: %v", err)
	}
	if err := SweepRuns(filepath.Join(dir, "none")); err != nil {
		t.Errorf("no folder: %v", err)
	}
}

func TestRunFileModes(t *testing.T) {
	for shared, want := range map[bool][2]fs.FileMode{false: {0o700, 0o600}, true: {0o755, 0o644}} {
		r, v := newRun(t, shared)
		folder, err := os.Stat(filepath.Dir(r.File()))
		file, err2 := os.Stat(r.File())
		if err != nil || err2 != nil || folder.Mode().Perm() != want[0] || file.Mode().Perm() != want[1] {
			t.Errorf("shared %v: %v %v, %v %v", shared, folder.Mode(), file.Mode(), err, err2)
		}
		if v.OnMachine() {
			t.Error("a run of its own user is not one of a machine")
		}
		if os.Geteuid() == 0 { // root can stand in for the other user
			if err := os.Chown(r.File(), 1234, -1); err != nil || !v.OnMachine() {
				t.Errorf("a run of another user: %v", err)
			}
		}
	}
}
