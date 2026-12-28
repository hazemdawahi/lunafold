package codex

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var _ agentstate.Placer = (*Adapter)(nil)

// The name on a device that never had the session comes from the time in its id, in UTC.
func TestPlaceName(t *testing.T) {
	for sid, want := range map[string]string{
		testFilesSid:                           "2025/12/01/rollout-2025-12-01T10-00-00-" + testFilesSid + ".jsonl",
		"019b76da-a7ff-7000-8000-000000000000": "2025/12/31/rollout-2025-12-31T23-59-59-019b76da-a7ff-7000-8000-000000000000.jsonl",
		// Version 4 holds no time, and neither does a time that no name can have.
		"0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b": "1970/01/01/rollout-1970-01-01T00-00-00-0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b.jsonl",
		"ffffffff-ffff-7fff-bfff-ffffffffffff": "1970/01/01/rollout-1970-01-01T00-00-00-ffffffff-ffff-7fff-bfff-ffffffffffff.jsonl",
	} {
		if got := filepath.ToSlash(placeName(sid)); got != want {
			t.Errorf("%s: %s, want %s", sid, got, want)
		}
		if name := rolloutName.FindStringSubmatch(filepath.Base(want)); name == nil || name[2] != sid {
			t.Errorf("Codex would not find %s", want)
		}
	}
}

func TestPlaceOfASession(t *testing.T) {
	h := testFilesAt(t)
	place := func(rest string) string {
		t.Helper()
		p, ok := h.a.SessionDevicePath(testFilesSid, "/anywhere", rest)
		if ok != (p != "") {
			t.Errorf("%q: %q %v", rest, p, ok)
		}
		return p
	}
	made := filepath.Join(h.dir, "sessions", filepath.FromSlash("2025/12/01/rollout-2025-12-01T10-00-00-"+testFilesSid+".jsonl"))
	if got := place("transcript.jsonl"); got != made {
		t.Errorf("a session that was never here: %s, want %s", got, made)
	}
	for _, rest := range []string{"", "../x", "transcript.jsonl/x", "/transcript.jsonl", "dir/subagents/a.jsonl", "Transcript.jsonl"} {
		if got := place(rest); got != "" {
			t.Errorf("%q has the place %s", rest, got)
		}
	}
	for _, sid := range []string{"", "../../x", testFilesSid + "x", "019AD95A-D500-7A31-8F02-5D6E7F8091A2", testFilesSid + "\n"} {
		if p, ok := h.a.SessionDevicePath(sid, "/anywhere", "transcript.jsonl"); ok {
			t.Errorf("the id %q has the place %s", sid, p)
		}
	}

	// A file that is there keeps its name, whatever day it lies in: with a second file beside it Codex would open one of the
	// two and never see the turns in the other. So one that Codex has compressed gets none, until the plain one is back.
	line := testFilesNew(false, testFilesSid, testFilesCwd).String()
	there := h.write("sessions/2025/11/30/rollout-2025-11-30T23-00-00-"+testFilesSid+".jsonl", line)
	if got := place("transcript.jsonl"); got != there {
		t.Errorf("a session that is here: %s, want %s", got, there)
	}
	if err := os.Rename(there, there+".zst"); err != nil {
		t.Fatal(err)
	}
	if got := place("transcript.jsonl"); got != "" {
		t.Errorf("a compressed session has the place %s", got)
	}
	h.write("sessions/2025/11/30/rollout-2025-11-30T23-00-00-"+testFilesSid+".jsonl", line)
	if got := place("transcript.jsonl"); got != there {
		t.Errorf("a session with its compressed copy: %s, want %s", got, there)
	}
	if c, ok := h.a.find(testFilesSid); !ok || c.Path != there {
		t.Errorf("a session with its compressed copy: %+v %v", c, ok)
	}

	// One that was edited here has none: writing one of its files would take turns away that no other device has.
	h.write("sessions/2025/12/02/rollout-2025-12-02T08-00-00-"+testFilesSid+"_"+testFilesOther+".jsonl", line)
	if got := place("transcript.jsonl"); got != "" {
		t.Errorf("an edited session has the place %s", got)
	}
}

// A folder that cannot be read may hold the session.
func TestPlaceWithoutALook(t *testing.T) {
	h := testFilesAt(t)
	h.write("sessions/2025", "a file where a folder should be")
	if _, ok := h.a.SessionDevicePath(testFilesSid, "/anywhere", "transcript.jsonl"); !ok { // that is no folder of sessions: nothing is hidden there
		t.Error("no place beside a file")
	}
	if err := os.RemoveAll(filepath.Join(h.dir, "sessions")); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" { // a file in its place is no folder there, and nothing is hidden in one
		return
	}
	h.write("sessions", "x")
	if got, ok := h.a.SessionDevicePath(testFilesSid, "/anywhere", "transcript.jsonl"); ok {
		t.Errorf("a place in a folder that cannot be read: %s", got)
	}
	if _, err := h.a.ListLocal(t.Context()); !contract.IsCode(err, contract.CodeInternal) {
		t.Errorf("a list of a folder that cannot be read: %v", err)
	}
}

func TestTranscriptCwd(t *testing.T) {
	h := testFilesAt(t)
	l := testFilesNew(false, testFilesSid, "/Users/sam/dev/my fün").add("turn_context", `{"cwd":"/elsewhere"}`).add("session_meta", `{"cwd":"/elsewhere"}`)
	for text, want := range map[string]string{l.String(): "/Users/sam/dev/my fün", l.lines[0][:len(l.lines[0])-1]: "/Users/sam/dev/my fün",
		l.lines[1]: "", "": "", "\n" + l.lines[0]: "", l.lines[0][:50]: "", `{"cwd":"/x"}`: ""} {
		if got := h.a.TranscriptCwd([]byte(text)); got != want {
			t.Errorf("%.60q: %q, want %q", text, got, want)
		}
	}
	if roots := h.a.DeviceRoots(); len(roots) != 1 || roots[0] != filepath.Join(h.dir, "sessions") {
		t.Errorf("roots %v", roots)
	}
}
