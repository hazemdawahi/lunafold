package claude

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// These tests run the agent's part of a computer without sessions of our own (config.md §3).

var sevenEvents = []string{"Interrupt", "PreToolUse", "SessionEnd", "SessionStart", "Stop", "StopFailure", "UserPromptSubmit"}

// Install, the check and Uninstall go by the same list of seven. A settings file that names all ten keeps no other of ours.
func TestSevenHooksWithoutSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeFile(t, path, userSettings)
	self := abs("/Applications/Lunafold.app/Contents/MacOS/lunafold")
	h := NewHookInstaller(path, filepath.Join(filepath.Dir(path), "managed.json"), nil, func() (string, error) { return self, nil })
	installed := func() []string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Sorted(maps.Keys(lunafoldHandlers(t, mustJSON(t, raw))))
	}
	check := func() *contract.DoctorCheck {
		checks, err := h.Check(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return findCheck(checks, "claude_hooks_installed")
	}
	if err := h.Install(t.Context(), self); err != nil {
		t.Fatal(err)
	}
	if got := installed(); len(got) != 10 {
		t.Fatalf("with sessions %v are installed", got)
	}
	h.backgroundOnly = true
	for range 2 {
		if err := h.Install(t.Context(), self); err != nil {
			t.Fatal(err)
		}
		if got := installed(); !slices.Equal(got, sevenEvents) {
			t.Errorf("installed: %v", got)
		}
		if c := check(); c == nil || !c.OK {
			t.Errorf("the check says %+v", c)
		}
	}
	h.backgroundOnly = false
	if c := check(); c == nil || c.OK {
		t.Errorf("with sessions the check takes seven hooks for all: %+v", c)
	}
	h.backgroundOnly = true
	if err := h.Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := installed(); len(got) != 0 {
		t.Errorf("left over: %v", got)
	}
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), "/usr/local/bin/guard") || !strings.Contains(string(raw), "say done") {
		t.Errorf("his own hooks are gone:\n%s", raw)
	}
}

// Nothing that only sessions of our own need is looked at, so none of it is reported as missing.
func TestDoctorChecksWithoutSessions(t *testing.T) {
	root := t.TempDir()
	binDir, _ := fakeTools(t, root)
	writeProgram(t, binDir, "node", "echo v1.0.0\n", "echo v1.0.0\n")
	e := newEnv(t, contract.DeviceLaptop, []string{"PATH=" + pathWith(binDir)})
	o := e.a.opts
	o.Executable, o.AdapterPrefix, o.BackgroundOnly = programIn(binDir, "claude"), filepath.Join(e.home, "missing"), true
	a, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a.hooks.self = func() (string, error) { return exe, nil }
	got := map[string]contract.DoctorCheck{}
	for _, c := range a.DoctorChecks(context.Background()) {
		got[c.ID] = c
	}
	for _, id := range []string{"claude_agent_acp", "node_version"} {
		if c, ok := got[id]; ok {
			t.Errorf("looked at: %+v", c)
		}
	}
	if !got["claude_version"].OK {
		t.Errorf("claude's version: %+v", got)
	}
	if c, ok := got["claude_hooks_installed"]; !ok || c.OK {
		t.Errorf("the missing hooks are not reported: %+v", got)
	}
}

// A settings file that names all ten events: the three that only tell a page something answer at once and empty, also
// when a page could answer, and nothing goes out. The others say that the terminal works and rests as with sessions.
func TestHooksForPagesAnswerAtOnce(t *testing.T) {
	r := newHookRig(t)
	r.h.d.Adapter.opts.BackgroundOnly = true
	r.call(t, "SessionStart", map[string]any{"source": "startup"})
	r.call(t, "UserPromptSubmit", map[string]any{"prompt": "go", "source": "user"})
	r.waitStates(t, "running")
	before, stored := len(r.router.Sent()), len(r.events.Stored(testSID))

	type ask struct {
		event string
		in    map[string]any
	}
	calls := []ask{{"PermissionRequest", map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "make"}}}, {"MessageDisplay", map[string]any{"turn_id": "0c9e6a2f-7d41-4f4e-9a15-3f4f7c2b8d10",
		"message_id": "msg_2", "index": 0, "final": true, "delta": "a line"}}}
	for _, a := range asks {
		calls = append(calls, ask{a.event, a.in})
	}
	for _, c := range calls {
		// The relay of this rig answers only when the test says so: a hook that asks it stays until the test ends.
		answered := make(chan contract.HookReply, 1)
		go func() { answered <- r.call(t, c.event, c.in) }()
		select {
		case reply := <-answered:
			if reply != (contract.HookReply{}) {
				t.Errorf("%s: %+v", c.event, reply)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s waits for a page", c.event)
		}
	}
	r.relay.mu.Lock()
	asked := len(r.relay.toolCall)
	r.relay.mu.Unlock()
	if asked != 0 || len(r.events.Stored(testSID)) != stored || len(r.events.EphemeralEvents(testSID)) != 0 || len(r.router.Sent()) != before {
		t.Errorf("%d questions, events %v and %v, messages %v", asked, r.events.Stored(testSID)[stored:], r.events.EphemeralEvents(testSID), r.router.Sent()[before:])
	}
	r.waitStates(t, "running")
	r.call(t, "Stop", nil)
	r.waitStates(t, "running", "idle")
}
