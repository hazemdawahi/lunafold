package node

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
)

// pickAdapter records what its agents are opened for.
type pickAdapter struct {
	*fakes.Adapter
	mu     sync.Mutex
	opened []string
}

func (a *pickAdapter) SessionMeta(picked string) json.RawMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.opened = append(a.opened, picked)
	return a.Adapter.SessionMeta(picked)
}

// auth.md §4.5, stream.md §5: `owner` of a welcome and of a settings.changed is checked before anything the router sends
// next, so a grant finds a yes that came just before it. The yes opens only the modes this device takes with it, counts
// again after a restart, and the sessions in its modes are given back when it ends.
func TestTheOwnersYesReachesTheEngine(t *testing.T) {
	k, root := ownertest.New(t, "psk_1"), t.TempDir()
	state, err := os.MkdirTemp("", "node-owner-") // not t.TempDir: a session's lease can be written after the node stopped
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(state) })
	adapter := &pickAdapter{Adapter: fakes.NewAdapter()}
	adapter.SpawnFunc = func(_ context.Context, opts contract.SpawnOptions) (contract.AgentProcess, error) {
		p := fakes.NewProcess(4000)
		a := fakes.NewACPAgent(p)
		a.AddSession("ses_auto", opts.Cwd)
		a.AddSession("ses_bypass", opts.Cwd)
		return p, nil
	}
	config := func(c *Config) {
		c.StateDir, c.OwnerModes = state, func() []string { return []string{"bypassPermissions"} }
		c.Spaces = func() []contract.LocalSpace {
			return []contract.LocalSpace{{SpaceID: "spc_1", Path: root, Name: "proj"}}
		}
		c.Components.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) { return adapter, nil }
	}
	n, p := newNode(t, config)
	p.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) { w.Owner = ownertest.Proof(nil, k.Public(t)) })
	stop := run(t, n)
	waitWelcomed(t, n)
	push := func(m contract.Message) {
		t.Helper()
		if err := p.router.Push(m); err != nil {
			t.Fatal(err)
		}
	}
	settings := func(yes *contract.OwnerYes) *contract.SettingsChangedMsg {
		return &contract.SettingsChangedMsg{Settings: contract.Settings{Mode: contract.ModeAuto, PathMode: contract.PathModeMirror}, Caps: contract.CapsFor(contract.PlanFree),
			Owner: ownertest.Proof(yes, k.Public(t))}
	}
	push(settings(k.Yes(t, "dep_01test", p.router.URL, 10)))
	now := time.Now().UnixMilli()
	for sid, mode := range map[string]string{"ses_auto": "auto", "ses_bypass": "bypassPermissions"} {
		push(&contract.LeaseGrantedMsg{Lease: contract.Lease{SessionID: sid, HolderDeviceID: "dev_01test", Epoch: 3, Kind: contract.RunnerACP, Status: contract.LeaseGranted, GrantedAt: now, ExpiresAt: now + 60_000},
			Reason: contract.GrantPrompt, Session: contract.SessionSummary{SessionID: sid, Agent: "claude", SpaceID: "spc_1", Cwd: "", AgentModeID: &mode}, PickedModeID: mode})
	}
	idle := func(sid string) func([]contract.Message) bool {
		return func([]contract.Message) bool {
			return slices.ContainsFunc(fakews.OfType[*contract.SessionStateMsg](p.router), func(m *contract.SessionStateMsg) bool { return m.SessionID == sid })
		}
	}
	if !p.router.WaitFor(5*time.Second, idle("ses_auto")) || !p.router.WaitFor(5*time.Second, idle("ses_bypass")) {
		t.Fatal("a session did not start")
	}
	adapter.mu.Lock()
	opened := slices.Sorted(slices.Values(adapter.opened))
	adapter.mu.Unlock()
	if !slices.Equal(opened, []string{"", "bypassPermissions"}) {
		t.Fatalf("agents opened for %q", opened)
	}

	again, q := newNode(t, config)
	run(t, again)
	waitWelcomed(t, again) // of a router that sends no owner
	if !again.covers("bypassPermissions") || again.covers("auto") || again.yesUnknown("bypassPermissions") {
		t.Fatalf("after a restart: covers %v; router %v", again.covers("bypassPermissions"), q.router.URL)
	}

	push(settings(nil))
	if !p.router.WaitFor(20*time.Second, func([]contract.Message) bool { return len(fakews.OfType[*contract.LeaseReleaseMsg](p.router)) > 0 }) {
		t.Fatal("the session was not given back when the yes ended")
	}
	if rel := fakews.OfType[*contract.LeaseReleaseMsg](p.router); rel[0].SessionID != "ses_bypass" || n.covers("bypassPermissions") {
		t.Fatalf("released %+v", rel[0])
	}
	added := ownertest.New(t, "psk_2")
	push(&contract.SettingsChangedMsg{Settings: n.Settings(), Caps: n.Caps(), Owner: ownertest.Proof(added.Yes(t, "dep_01test", p.router.URL, 20), k.Public(t), added.Public(t))})
	if !p.router.WaitFor(5*time.Second, func([]contract.Message) bool { return n.yesUnknown("bypassPermissions") }) || n.covers("bypassPermissions") || n.yesUnknown("auto") {
		t.Fatal("a yes of an added passkey counts, or is not reported as unknown")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
