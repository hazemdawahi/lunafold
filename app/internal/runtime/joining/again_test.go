package joining

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// cut lets the new computer's run end behind the yes of the other one.
func (p *pair) cut() {
	p.t.Helper()
	p.hub.after = func(side string, l []contract.Signed) []contract.Signed {
		if side == "new" {
			return nil
		}
		return l
	}
	if _, newErr, onErr := p.run(false); newErr == nil || onErr != nil {
		p.t.Fatalf("the run that is cut: new %v, on %v", newErr, onErr)
	}
	p.hub.after = nil
}

func (p *pair) remove() {
	p.t.Helper()
	if err := p.on.Remove(p.t.Context(), "My-PC", Removal{}); err != nil {
		p.t.Fatal(err)
	}
	p.again()
	p.new.clock = fast(1)
}

func (p *pair) bothIn(newErr, onErr error) {
	p.t.Helper()
	if n := len(p.on.Disk.List().Machines); newErr != nil || onErr != nil || n != 2 || p.new.Disk.Me() == "" {
		p.t.Errorf("new %v, on %v, %d machines; the other computer ends with %q", newErr, onErr, n, p.onP.last())
	}
}

// TestNotTheSameThenRemovedThenAgain: "Not the same" after the yes on the other computer. The screen says to remove the new one
// there and to run the same command again, and that run brings it in.
func TestNotTheSameThenRemovedThenAgain(t *testing.T) {
	p := newPair(t)
	p.newP.late = func(ctx context.Context) bool {
		for ctx.Err() == nil && !p.hub.has(2) {
			time.Sleep(time.Millisecond)
		}
		return false // "Not the same"
	}
	_, newErr, _ := p.run(false)
	stopIs(t, newErr, CodeNo, "Then remove My-PC there")
	p.newP.late = nil
	p.remove()
	_, newErr, onErr := p.run(false)
	p.bothIn(newErr, onErr)
}

// TestCutThenRemovedThenAgain: the person sees the computer whose run was cut on the other one, removes it and begins again.
func TestCutThenRemovedThenAgain(t *testing.T) {
	p := newPair(t)
	p.cut()
	p.remove()
	_, newErr, onErr := p.run(false)
	p.bothIn(newErr, onErr)
}

// TestCutThenRemovedThenTheCode: the same, and the next try goes by the recovery code. Both computers agree that it is in.
func TestCutThenRemovedThenTheCode(t *testing.T) {
	p, code := pairWithCode(t)
	p.cut()
	p.remove()
	p.newP.code = code
	_, newErr, _ := p.run(true)
	if err := p.on.Disk.Fresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.bothIn(newErr, nil)
	if n := len(p.on.Disk.StillListed()); n > 0 {
		t.Errorf("the other computer holds %d of the list for removed", n)
	}
}

// TestNobodyIsInWithKeysThatWereTakenOff: a hub that hides the lists leaves the new computer its keys of before. The other one
// lets nobody in with them, and does not say that it did.
func TestNobodyIsInWithKeysThatWereTakenOff(t *testing.T) {
	p := newPair(t)
	p.cut()
	p.remove()
	hidden := false
	p.hub.after = func(side string, l []contract.Signed) []contract.Signed {
		if side == "new" && !hidden {
			hidden = true
			return nil
		}
		return l
	}
	_, newErr, onErr := p.run(false)
	stopIs(t, onErr, CodeRemoved, "Nobody was let in")
	stopIs(t, newErr, CodeNo, "said no")
	p.nobodyIn()
	if said := p.onP.sawAll(); strings.Count(said, "My-PC is in.") != 1 { // that of the run that was cut
		t.Errorf("it said: %s", said)
	}
}

// TestRemovedComputerAndTheSSHOfTheServers: a list takes no SSH key off a server, so the end of a removal says where it stands.
func TestRemovedComputerAndTheSSHOfTheServers(t *testing.T) {
	const ssh = "Take its key out of ~/.ssh/authorized_keys"
	computer, server := contract.KindComputer, contract.KindServer
	for _, x := range []struct {
		kinds []contract.MachineKind
		gone  string
		says  bool
	}{
		{[]contract.MachineKind{computer, computer, server}, "computer-2", true},
		{[]contract.MachineKind{computer, computer}, "computer-2", false},
		{[]contract.MachineKind{computer, server}, "server-2", false},
	} {
		c, p, _, _ := here(t, x.kinds...)
		if err := c.Remove(t.Context(), x.gone, Removal{}); err != nil {
			t.Fatalf("%s: %v", x.gone, err)
		}
		if said := p.sawAll(); strings.Contains(said, ssh) != x.says {
			t.Errorf("%v without %s: it said %q", x.kinds, x.gone, said)
		}
	}
}

// TestRemovedThereFirstHere: a computer that was taken off one workspace begins another, with a hub that has no list yet.
func TestRemovedThereFirstHere(t *testing.T) {
	_, p, _, w := here(t, contract.KindComputer, contract.KindComputer)
	gone := w.M[1]
	w.Change(0, without(gone.ID))
	if !gone.Disk.Removed() {
		t.Fatal("it does not know that it was removed")
	}
	b := Beginning{Workspace: gone.Disk.Workspace(), DeviceID: "dev_01kdq000000000000000000fst", Name: "MacBook Air",
		Spaces: []contract.ListSpace{{ID: "spc_01kdq0000000000000000000bb", Name: "dev"}}, Folders: map[string]string{"spc_01kdq0000000000000000000bb": "/Users/ana/dev"}}
	hub := newHub(t)
	gone.Disk.Hub = hub.client("first")
	c := &Computer{API: hub.client("first"), Dir: gone.Dir, Disk: gone.Disk, Ask: p, Say: func(string) {}, clock: fast(0)}
	// In the workspace that took it off it begins nothing.
	stopIs(t, c.First(t.Context(), b), CodeRemoved, "taken off your list")
	b.Workspace = "dep_01kdq0000000000000000000bb"
	if err := c.First(t.Context(), b); err != nil {
		t.Fatalf("the first computer of a new workspace: %v", err)
	}
	if d := signing.Open(gone.Dir); len(hub.lists) != 1 || d.Me() != b.DeviceID || d.Workspace() != b.Workspace || d.Removed() {
		t.Errorf("the new hub has %d lists, and it is %q in %q", len(hub.lists), d.Me(), d.Workspace())
	}
}
