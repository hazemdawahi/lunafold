package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
)

// auth.md §4.5, machine.md §1.4 (D-372): a machine takes both modes of the owner's yes, with the passkeys of its first
// contact only, over restarts too. Another token or enrollment code in its environment, as a recovery gives it, makes it
// trust the passkeys of that day; a router that lists others does not, and neither does an environment without them.
func TestAMachineTrustsTheOwnerAfreshOnlyWithANewCredential(t *testing.T) {
	g := newRig(t, nil)
	first, second := ownertest.New(t, "psk_1"), ownertest.New(t, "psk_2")
	at := int64(10)
	// takes starts the machine at a router with a yes that k gave, and reports whether it takes the yes's modes.
	takes := func(k ownertest.Passkey) bool {
		t.Helper()
		at++
		g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
			w.Owner = ownertest.Proof(k.Yes(t, "dep_01test", g.router.URL, at), k.Public(t))
		})
		before := len(g.router.Welcomed())
		cancel, done := g.run(t)
		eventually(t, "the welcome", func() bool { return len(g.router.Welcomed()) > before })
		refused := 0
		for _, mode := range contract.OwnerYesModes {
			failures := func() []*contract.SessionCreateFailedMsg {
				return fakews.OfType[*contract.SessionCreateFailedMsg](g.router)
			}
			n := len(failures())
			if err := g.router.Push(&contract.SessionCreateMsg{RequestID: "req_" + mode, Agent: "claude", SpaceID: "spc_none", AgentModeID: &mode,
				Lease: contract.Lease{SessionID: "req_" + mode, HolderDeviceID: "dev_01test", Epoch: at, Kind: contract.RunnerACP, Status: contract.LeaseGranted}}); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the answer", func() bool { return len(failures()) > n }) // it has no such space
			if failures()[n].Error.Code == contract.CodeModeNotAllowed {
				refused++
			}
		}
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("the runner did not stop")
		}
		if refused != 0 && refused != len(contract.OwnerYesModes) {
			t.Fatalf("%d of the modes refused", refused)
		}
		return refused == 0
	}
	if !takes(first) {
		t.Fatal("the yes of the first contact is not taken")
	}
	file := filepath.Join(g.data, "state", "owner.json")
	raw, err := os.ReadFile(file)
	if st, serr := os.Stat(file); err != nil || serr != nil || st.Mode().Perm() != 0o600 || strings.Contains(string(raw), machineToken) {
		t.Fatalf("owner.json: %v %v", err, serr)
	}
	if takes(second) {
		t.Fatal("a router that lists another passkey is trusted after a restart")
	}
	g.opts.Env.MachineToken, g.opts.Env.EnrollCode = "", "" // the token of its own is on the volume
	if err := os.WriteFile(filepath.Join(g.data, "state", "device-token"), []byte(machineToken), 0o600); err != nil {
		t.Fatal(err)
	}
	if takes(second) {
		t.Fatal("trusted afresh with nothing in the environment")
	}
	g.opts.Env.EnrollCode = "lfe_FAKE-new-code"
	if !takes(second) {
		t.Fatal("not trusted afresh with a new enrollment code")
	}
}
