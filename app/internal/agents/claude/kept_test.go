package claude

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// Each folder that a line names is known with the time of its newest line, a helper's too, and a scan that goes on says
// the same as one of the whole file.
func TestTheFoldersASessionWorkedIn(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	a, b, c := filepath.Join(e.space, "a"), filepath.Join(e.space, `b & <c> "d"`), filepath.Join(e.space, "helper")
	side := func(cwd string, sec int) string {
		return line(t, map[string]any{"type": "assistant", "isSidechain": true, "timestamp": ts(sec), "cwd": cwd})
	}
	inner := func(cwd, inside string, sec int) string {
		return line(t, map[string]any{"type": "user", "timestamp": ts(sec), "toolUseResult": map[string]any{"cwd": inside, "text": `"cwd":"/in/a/text"`}, "cwd": cwd})
	}
	lines := []string{
		userPrompt(t, "u1", a, "one", 1), userPrompt(t, "u2", a, "two", 2), userPrompt(t, "u3", b, "three", 3), userPrompt(t, "u4", b, "four", 4),
		inner(a, "/not/a/folder/of/it", 5), inner(a, a, 6), side(c, 7), side(b, 8),
		line(t, map[string]any{"type": "user", "toolUseResult": map[string]any{"cwd": "/only/inside"}, "timestamp": ts(9)}),
	}
	ms := func(sec int) int64 { return parseTS(ts(sec)) }
	want := map[string]int64{a: ms(6), b: ms(8), c: ms(7)}
	see := func(e *testEnv, want map[string]int64) {
		t.Helper()
		ls, err := e.a.LocalSession(t.Context(), testSID)
		if err != nil || !maps.Equal(ls.WorkedIn, want) {
			t.Fatalf("worked in %v %v, want %v", ls.WorkedIn, err, want)
		}
		list, err := e.a.ListLocal(t.Context())
		if err != nil || len(list) != 1 || !maps.Equal(list[0].WorkedIn, want) || list[0].StartAbs != ls.StartAbs || list[0].CwdAbs != ls.CwdAbs {
			t.Fatalf("listed %+v %v, want %+v", list, err, ls)
		}
	}
	p := e.writeTranscript(t, testSID, e.space, lines...)
	see(e, want)

	step := newEnv(t, contract.DeviceLaptop, nil)
	for i := range lines {
		p := step.writeTranscript(t, testSID, step.space, lines[:i+1]...)
		at := testStart.Add(time.Duration(i) * time.Second)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		if _, err := step.a.LocalSession(t.Context(), testSID); err != nil {
			t.Fatal(err)
		}
	}
	see(step, want)

	helper := filepath.Join(strings.TrimSuffix(p, ".jsonl"), "subagents", "workflows", "wf", "agent-1.jsonl")
	writeFile(t, helper, side(c, 20)+side(a, 2))
	want[c] = ms(20)
	see(e, want)

	// a line without a time is as new as its file
	d := filepath.Join(e.space, "d")
	writeFile(t, helper, side(c, 20)+line(t, map[string]any{"cwd": d}))
	at := testStart.Add(time.Hour)
	if err := os.Chtimes(helper, at, at); err != nil {
		t.Fatal(err)
	}
	want[d] = at.UnixMilli()
	see(e, want)
	if _, err := e.a.LocalSession(t.Context(), "3c1f5a52-7a0e-4a35-9a53-5d8f3a1c0001"); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("a session that is not here: %v", err)
	}
}

// keeps gives h a store where the folder rel of the space is kept once the returned func ran.
func (r *hookRig) keeps(t *testing.T, h *HookHandler, rel string, since time.Time) (keep func()) {
	t.Helper()
	store, err := keephere.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(r.e.space, rel), 0o700); err != nil {
		t.Fatal(err)
	}
	profile := h.d.Profile()
	profile.Kept = store
	h.d.Profile = func() contract.PathProfile { return profile }
	return func() {
		if _, err := store.Keep(r.e.space, keephere.Folder{ID: "kep_1", SpaceID: "spc_a", Path: rel, Since: since.UnixMilli(), State: contract.KeepKept}); err != nil {
			t.Error(err)
		}
	}
}

// Every hook of a terminal in a kept folder: no word, no wait, no lease, and the hub hears nothing, whether the hook or
// the transcript names the folder.
func TestATerminalInAKeptFolderIsAlone(t *testing.T) {
	events := []struct {
		name  string
		extra map[string]any
	}{
		{"SessionStart", map[string]any{"source": "startup"}}, {"UserPromptSubmit", map[string]any{"prompt": "hi", "source": "user"}},
		{"PreToolUse", map[string]any{"tool_name": "Bash", "tool_use_id": "toolu_1", "tool_input": map[string]any{"command": "ls"}}},
		{"PermissionRequest", map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}}},
		{"Notification", map[string]any{"notification_type": "permission_prompt"}}, {"MessageDisplay", map[string]any{"message_id": "m", "delta": "text\n"}},
		{"Stop", nil}, {"StopFailure", nil}, {"Interrupt", nil}, {"SessionEnd", map[string]any{"reason": "exit"}},
	}
	for _, background := range []bool{true, false} {
		for _, by := range []string{"hook", "transcript"} {
			r := newHookRig(t)
			r.e.a.opts.BackgroundOnly = background
			r.keeps(t, r.h, "secret", testStart)()
			secret := filepath.Join(r.e.space, "secret")
			for _, ev := range events {
				extra := map[string]any{"cwd": r.e.space}
				maps.Copy(extra, ev.extra)
				if by == "hook" {
					extra["cwd"] = secret
				} else if ev.name == "SessionStart" {
					r.e.writeTranscript(t, testSID, r.e.space, userPrompt(t, "u1", secret, "in there", 5), userPrompt(t, "u2", r.e.space, "and out", 6))
				}
				if out := r.call(t, ev.name, extra); stdout(out) != "" {
					t.Errorf("%s by the %s: %q", ev.name, by, stdout(out))
				}
			}
			if err := r.h.Close(); err != nil {
				t.Fatal(err)
			}
			if sent := r.router.Sent(); len(sent) > 0 || len(r.req.Requests) > 0 || len(r.events.Stored(testSID))+len(r.events.States())+len(r.events.EphemeralEvents(testSID)) > 0 {
				t.Errorf("by the %s: %d messages, leases %q, %d events, %d states", by, len(sent), r.req.Requests, len(r.events.Stored(testSID)), len(r.events.States()))
			}
			if r.e.a.Attachment(testSID) != nil {
				t.Errorf("by the %s: the terminal is noted", by)
			}
		}
	}
}

// The folder is closed in the middle of a reply: the lease goes back while the reply runs on, the hub hears neither of its
// end nor of the next prompt, and no hook asks for a lease again.
func TestTheRuleComesInTheMiddleOfAReply(t *testing.T) {
	hub := newTypedHub()
	c := typedPC(t, hub, "dev_a", 0)
	keep := c.keeps(t, c.h, "secret", testStart)
	c.open(t)
	c.goes(t, "go")
	if hub.answering() != "dev_a" {
		t.Fatal("the reply has no lease")
	}
	stored := hub.text()
	secret := filepath.Join(c.e.space, "secret")
	keep()
	c.transcriptGets(t, userPrompt(t, "u9", secret, "a tool result in the folder", 60))
	c.until(t, "the lease goes back", hub.free)
	asked, before := hub.requests("dev_a"), len(c.net.Sent())
	c.tool(t)
	c.answer(t, "the end of it")
	if out := c.hook(t, "UserPromptSubmit", map[string]any{"prompt": "more", "source": "user"}); out != "" {
		t.Errorf("the next prompt gets a word: %s", out)
	}
	time.Sleep(200 * time.Millisecond) // nothing comes: what would, comes within the rests of 50 ms
	if n := hub.requests("dev_a"); n != asked || !hub.free() {
		t.Errorf("%d more requests for the lease", n-asked)
	}
	for _, msg := range c.net.Sent()[before:] {
		if raw, _ := json.Marshal(msg); strings.Contains(string(raw), testSID) {
			t.Errorf("the hub heard %T of the session", msg)
		}
	}
	if hub.text() != stored && strings.Contains(hub.text(), "the end of it") {
		t.Error("the end of the reply went up")
	}
}

// A terminal in a kept project does not say that the owner is at this computer.
func TestTerminalsOfAKeptProjectDoNotCount(t *testing.T) {
	r := newHookRig(t)
	startClaude(t, r)
	store, err := keephere.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	spaces := []contract.LocalSpace{{SpaceID: "spc_a", Path: filepath.Dir(r.e.space), Kept: store}}
	if got := r.e.a.Terminals(spaces); len(got) != 1 {
		t.Fatalf("terminals %v", got)
	}
	if _, err := store.Keep(spaces[0].Path, keephere.Folder{ID: "kep_1", SpaceID: "spc_a", Path: filepath.Base(r.e.space), State: contract.KeepStopping}); err != nil {
		t.Fatal(err)
	}
	if got := r.e.a.Terminals(spaces); len(got) != 0 {
		t.Errorf("terminals %v", got)
	}
}
