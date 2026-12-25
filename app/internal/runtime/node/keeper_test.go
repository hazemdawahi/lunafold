package node

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// aKeeper writes down what the node asks of it.
type aKeeper struct {
	mu    sync.Mutex
	calls []string
}

func (k *aKeeper) note(call string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.calls = append(k.calls, call)
}

func (k *aKeeper) heard(calls ...string) func() bool {
	return func() bool {
		k.mu.Lock()
		defer k.mu.Unlock()
		return slices.Equal(k.calls, calls)
	}
}

func (k *aKeeper) Want(kinds []string, again bool) {
	call := "want"
	if again {
		call += " again"
	}
	for _, kind := range kinds {
		call += " " + kind
	}
	k.note(call)
}

func (k *aKeeper) Statuses(asked []contract.AgentAuthStatus) []contract.AgentAuthStatus {
	return append(slices.Clone(asked), contract.AgentAuthStatus{Agent: "opencode", State: contract.AgentInstalling})
}

func (k *aKeeper) SignIn(_ context.Context, kind, methodID, on string) error {
	k.note("sign in " + kind + " " + methodID + " " + on)
	return nil
}

func (k *aKeeper) CancelSignIn(kind, on string) { k.note("cancel " + kind + " " + on) }

// The owner's list, the statuses and the taps go between the hub and the keeper of the agents. A hub from before the list
// sends none, and that takes no agent away.
func TestTheKeeperOfAgents(t *testing.T) {
	n, p := newNode(t, nil)
	k := &aKeeper{}
	n.Keep(k)
	p.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) { w.Settings.Agents = []string{"opencode"} })
	run(t, n)
	waitWelcomed(t, n)
	wait := func(calls ...string) {
		t.Helper()
		ok := k.heard(calls...)
		if !p.router.WaitFor(10*time.Second, func([]contract.Message) bool { return ok() }) {
			k.mu.Lock()
			defer k.mu.Unlock()
			t.Fatalf("the keeper heard %q, want %q", k.calls, calls)
		}
	}
	wait("want opencode")
	hello := p.router.Hellos()[0]
	if i := slices.IndexFunc(hello.Agents, func(a contract.AgentAuthStatus) bool { return a.Agent == "opencode" }); i < 0 || hello.Agents[i].State != contract.AgentInstalling || len(hello.Agents) < 2 {
		t.Fatalf("hello says %+v", hello.Agents)
	}
	push := func(m contract.Message) {
		t.Helper()
		if err := p.router.Push(m); err != nil {
			t.Fatal(err)
		}
	}
	push(&contract.SettingsChangedMsg{Settings: contract.Settings{Mode: contract.ModeLaptop, PathMode: contract.PathModeMirror}, Caps: contract.CapsFor(contract.PlanFree)})
	push(&contract.SettingsChangedMsg{Settings: contract.Settings{Mode: contract.ModeLaptop, PathMode: contract.PathModeMirror, Agents: []string{}}, Caps: contract.CapsFor(contract.PlanFree)})
	wait("want opencode", "want again")
	push(&contract.AgentSignInMsg{Agent: "opencode", MethodID: "own_login"})
	wait("want opencode", "want again", "sign in opencode own_login ")
	push(&contract.AgentSignInMsg{Agent: "opencode", MethodID: "KEY", ForDevice: &contract.AgentSignInFor{DeviceID: "dev_SERVER", Name: "gpu-box"}})
	wait("want opencode", "want again", "sign in opencode own_login ", "sign in opencode KEY dev_SERVER")
	push(&contract.AgentSignInCancelMsg{Agent: "opencode"})
	wait("want opencode", "want again", "sign in opencode own_login ", "sign in opencode KEY dev_SERVER", "cancel opencode ")
}
