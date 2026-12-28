package node

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
)

// stream.md §8.7: a session's title is often the owner's first words. The sessions of this disk, the agent's own title and a
// terminal's session leave without this device's secrets, and the parts that sent them keep what they had.
func TestTitlesLeaveWithoutSecrets(t *testing.T) {
	const value, other = "s3cret-value-1", "hT7pQ2xV9mKe4Rz1" // one of this device's own, one that only its name tells
	title := "Why does " + value + " answer 401? DB_PASSWORD=" + other
	want := "Why does " + agentstate.SecretToken(value) + " answer 401? DB_PASSWORD=" + agentstate.SecretToken(other)
	reg := func(id string) contract.SessionRegistration {
		return contract.SessionRegistration{SessionID: id, Agent: "claude", SpaceID: "spc_1", Kind: contract.RunnerACP, StateSync: contract.StateSyncMetadata, UpdatedAt: 1, Title: &title}
	}
	var hooks contract.RouterClient
	n, p := newNode(t, func(c *Config) {
		c.Secrets, c.Components.Tokenizer, c.Components.ReplaceKeys = []string{value}, realTokenizer, agentstate.ReplaceKeysText
		c.Components.Hooks = func(d HookDeps) (HookHandler, error) { hooks = d.Router; return nil, nil }
	})
	p.agent.Regs = []contract.SessionRegistration{reg("on-the-disk")}
	run(t, n)
	waitWelcomed(t, n)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	state := contract.SessionStateMsg{SessionID: "s", Epoch: 1, State: contract.HolderIdle, Snapshot: &contract.SessionSnapshot{Title: contract.Some(title)}}
	if err := n.Events.State(ctx, state); err != nil {
		t.Fatal(err)
	}
	if _, err := hooks.Call(ctx, &contract.SessionRegisterMsg{Session: reg("in-a-terminal")}); err != nil {
		t.Fatal(err)
	}
	titles := func() (out []string) {
		for _, m := range fakews.OfType[*contract.SessionRegisterMsg](p.router) {
			out = append(out, m.Session.SessionID+": "+*m.Session.Title)
		}
		for _, m := range fakews.OfType[*contract.SessionStateMsg](p.router) {
			text, _ := m.Snapshot.Title.Get()
			out = append(out, m.SessionID+": "+text)
		}
		return out
	}
	if !p.router.WaitFor(5*time.Second, func([]contract.Message) bool { return len(titles()) >= 3 }) {
		t.Fatalf("the router got %q", titles())
	}
	seen := map[string]bool{}
	for _, got := range titles() {
		id, text, _ := strings.Cut(got, ": ")
		if seen[id] = true; text != want {
			t.Errorf("the title of %s is %q", id, text)
		}
	}
	if len(seen) != 3 {
		t.Errorf("titles of %v", seen)
	}
	raw, err := json.Marshal(p.router.Received())
	if err != nil || strings.Contains(string(raw), value) || strings.Contains(string(raw), other) {
		t.Errorf("a value left this device: %v %.300s", err, raw)
	}
	if kept, _ := state.Snapshot.Title.Get(); kept != title || !strings.Contains(title, value) {
		t.Errorf("the sender's own title became %q", kept)
	}
}

// A title is cut (agents.md §3.5), so its end can be the beginning of a secret.
func TestATitleCutInASecretLosesItsEnd(t *testing.T) {
	n, _ := newNode(t, func(c *Config) {
		c.Secrets, c.Components.Tokenizer = []string{"s3cret-value-1"}, realTokenizer
	})
	for title, want := range map[string]string{
		"Why does s3cret-value-":  "Why does",
		"Why does s3cr":           "Why does",
		"Why does s3c":            "Why does s3c", // shorter than titleSecretMinBytes
		"Why does it take 40 s":   "Why does it take 40 s",
		"Why does s3cret-value-1": "Why does " + agentstate.SecretToken("s3cret-value-1"),
	} {
		if got := n.cleanTitle(title); got != want {
			t.Errorf("%q became %q, not %q", title, got, want)
		}
	}
}
