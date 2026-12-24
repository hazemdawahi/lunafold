//go:build !windows

package codex_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agents/codex"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/adaptertest"
)

// suiteOpen returns the adapter of a computer whose Codex and codex-acp are the fake ones (agents.md §8.11). It is signed in, and
// a session starts in Workspace access, which the runtime sets after each start: Codex's own first mode asks nobody.
func suiteOpen(t *testing.T) adaptertest.Open {
	t.Helper()
	dir := t.TempDir()
	fake, err := adaptertest.BuildFakeAgent(dir)
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "codex")
	if err := os.Link(fake, program); err != nil {
		t.Fatal(err)
	}
	argv, _ := json.Marshal([]string{fake})
	return func(t *testing.T, home string) contract.AgentAdapter {
		t.Helper()
		for name, text := range map[string]string{"auth.json": `{"auth_mode": "chatgpt"}`, "fake.json": `{"Mode": "workspace-write"}`} {
			if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, ".codex", name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		a, err := codex.New(codex.Options{Role: contract.DeviceLaptop, Home: home, Executable: program,
			Environ: func() []string {
				return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "LUNAFOLD_ACP_AGENT_COMMAND=" + string(argv)}
			}})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
}

// The suite of agent-profiles.md §9. What Codex does in another way is in the tests below.
func TestAdapterSuite(t *testing.T) {
	adaptertest.Run(t, suiteOpen(t), map[string]string{
		"permission": "Codex's \"No\" ends the reply (TestSuiteNo)",
		"plan":       "a plan of Codex's is one text (TestSuitePlan)",
		"never-synced file": "Codex writes its file itself, byte for byte (state.md §13.2); " +
			"the events lose the contents before they leave the device (stream.md §8.7; TestSuiteNeverSynced)",
	})
}

func TestSuiteNo(t *testing.T) {
	d := adaptertest.NewDevice(t, suiteOpen(t), "dev")
	a := d.Start()
	sid, _ := a.New()
	for _, c := range []struct{ kind, stop, status string }{{"allow_once", "end_turn", "completed"}, {"reject_once", "cancelled", "failed"}} {
		before := len(a.Updates())
		ended := a.Go(sid, "fake:permission", "fake:echo after the question")
		q := <-a.Asked
		if ts := d.Turn(sid); ts != contract.TurnMidTurn {
			t.Errorf("turn state %s while the agent asks", ts)
		}
		q.Pick(t, c.kind)
		if stop := <-ended; stop != c.stop {
			t.Errorf("%s: the reply ended with %q", c.kind, stop)
		}
		status, said := "", ""
		for _, u := range a.Updates()[before:] {
			if s, _ := u.Fields["status"].(string); s != "" && u.Fields["toolCallId"] == q.ToolCall["toolCallId"] {
				status = s
			}
			if u.Kind() == "agent_message_chunk" {
				said += u.Fields["content"].(map[string]any)["text"].(string)
			}
		}
		if status != c.status || (said == "after the question") != (c.kind == "allow_once") {
			t.Errorf("%s: the call ended %q, and Codex said %q", c.kind, status, said)
		}
	}
	if got := a.Ask(sid, "fake:echo still here"); got != "still here" || d.Turn(sid) != contract.TurnIdle {
		t.Errorf("after a no it said %q", got)
	}
}

func TestSuitePlan(t *testing.T) {
	d := adaptertest.NewDevice(t, suiteOpen(t), "dev")
	a := d.Start()
	sid, _ := a.New()
	const want = "1. first\n2. second"
	if got := a.Ask(sid, "fake:plan first; second"); got != want {
		t.Errorf("live %q", got)
	}
	if !slices.ContainsFunc(d.Events(sid), func(ev contract.CanonicalEventInput) bool {
		var data struct {
			Update struct {
				SessionUpdate string
				Content       struct{ Text string }
			}
		}
		return json.Unmarshal(ev.Data, &data) == nil && data.Update.SessionUpdate == "agent_message_chunk" && data.Update.Content.Text == want
	}) {
		t.Error("the plan is no message in the transcript")
	}
}

func TestSuiteNeverSynced(t *testing.T) {
	d := adaptertest.NewDevice(t, suiteOpen(t), "dev")
	d.Write(".env", "PLAIN=planted-value-1\n")
	a := d.Start()
	sid, _ := a.New()
	a.Say(sid, "fake:read .env")
	raw, read := d.Logical(sid), false
	for _, ev := range d.Events(sid) {
		read = read || bytes.Contains(ev.Data, []byte(".env")) && bytes.Contains(ev.Data, []byte(`"read"`))
	}
	if !bytes.Contains(raw, []byte("planted-value-1")) || !read {
		t.Error("the transcript is not what Codex wrote, or no event says which file was read")
	}
}
