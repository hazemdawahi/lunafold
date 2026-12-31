package joining

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// copied makes the new computer of p, which is in, one that runs on a copy of its own disk, and gives the one that it was.
func copied(t *testing.T, p *pair) contract.Machine {
	t.Helper()
	first := p.new.Dir
	was := p.on.Disk.List().Machines[1]
	p.new.Dir = t.TempDir()
	signtest.CopyDir(t, p.new.Dir, first)
	p.new.Disk = signing.Open(p.new.Dir)
	if p.new.Disk.Me() != was.ID {
		t.Fatalf("the copy is %q", p.new.Disk.Me())
	}
	if err := p.new.Disk.SetCopy(true); err != nil {
		t.Fatal(err)
	}
	p.token = ""
	p.again()
	return was
}

// TestACopiedDiskComesInAsAMachineOfItsOwn: the other copy goes on under its name, also when the first try is cut after the copy
// made its new keys: until it is in it has the old ones, and it never asks for the other one's place.
func TestACopiedDiskComesInAsAMachineOfItsOwn(t *testing.T) {
	p := newPair(t)
	if _, newErr, onErr := p.run(false); newErr != nil || onErr != nil {
		t.Fatal(newErr, onErr)
	}
	was := copied(t, p)

	p.onP.no = true
	if _, newErr, _ := p.run(false); newErr == nil {
		t.Fatal("it came in without a yes")
	}
	if l := p.hub.newest(); p.new.Disk.Me() != was.ID || p.new.Disk.CopyOf().ID != was.ID || p.new.Disk.Was(l) != "" {
		t.Errorf("after the cut it is %q, a copy of %q, and was %q", p.new.Disk.Me(), p.new.Disk.CopyOf().ID, p.new.Disk.Was(l))
	}
	p.onP.no = false
	p.again()
	came, newErr, onErr := p.run(false)
	if newErr != nil || onErr != nil {
		t.Fatal(newErr, onErr)
	}
	l := p.on.Disk.List()
	if len(l.Machines) != 3 || l.Machines[1].ID != was.ID || l.Machines[1].Day != was.Day {
		t.Fatalf("the list is %s", jsonOf(l.Machines))
	}
	if n := l.Machines[2]; n.ID != came.DeviceID || n.ID == was.ID || n.Day == was.Day || n.Seal == was.Seal || n.Name == was.Name {
		t.Errorf("the copy came in as %s", jsonOf(n))
	}
	if p.new.Disk.CopyOf().ID != "" || p.token == "" {
		t.Error("it still is a copy")
	}
	if strings.Contains(p.onP.sawAll(), "takes the place") {
		t.Error("the other copy was to lose its place")
	}
}

// TestAHubThatLiesTakesNoKey: the hub says once that it does not know this computer, or that it is a copy, and nobody says yes. The
// computer is the machine that it was, and in with its own key as soon as the hub tells the truth (trust.md §10.1).
func TestAHubThatLiesTakesNoKey(t *testing.T) {
	for _, lie := range []string{"401", "copied"} {
		p := newPair(t)
		if _, newErr, onErr := p.run(false); newErr != nil || onErr != nil {
			t.Fatal(newErr, onErr)
		}
		was, key := p.new.Disk.Me(), filepath.Join(p.new.Dir, "trust", "key")
		before, err := os.ReadFile(key)
		if err != nil {
			t.Fatal(err)
		}
		p.hub.lies = lie == "401"
		if err := p.new.Disk.SetCopy(lie == "copied"); err != nil {
			t.Fatal(err)
		}
		p.onP.no = true
		p.again()
		if _, newErr, _ := p.run(false); newErr == nil {
			t.Fatalf("%s: it came in without a yes", lie)
		}
		if after, err := os.ReadFile(key); err != nil || string(after) != string(before) || signing.Open(p.new.Dir).Me() != was {
			t.Errorf("%s: the key of this computer is gone, on the word of the hub alone: %v", lie, err)
		}
		p.hub.lies, p.token = false, ""
		if err := p.new.Disk.SetCopy(false); err != nil {
			t.Fatal(err)
		}
		if came, err := p.new.Join(t.Context(), Wanted{Name: "My-PC"}, false); err != nil || came.DeviceID != was || p.token == "" {
			t.Errorf("%s: it is %q afterwards: %v", lie, came.DeviceID, err)
		}
	}
}

// TestAFoundComputerTakesNobodysPlace: `--recover` began a new first list and gave the id of a lost laptop to a new one. The lost one is
// found and comes in with a yes, or with the code, and the new one stays on the list.
func TestAFoundComputerTakesNobodysPlace(t *testing.T) {
	for _, withCode := range []bool{false, true} {
		p, code := pairWithCode(t)
		if withCode {
			p.newP.code = code
		}
		m, line := p.w.Machine(contract.KindComputer)
		_, fresh := p.w.Machine(contract.KindComputer)
		fresh.ID, fresh.Name = line.ID, "new-laptop"
		before, err := p.w.Code.SignFirst(signtest.Workspace, contract.MachineList{At: 1798500000000,
			Spaces: []contract.ListSpace{{ID: signtest.SpaceID, Name: "dev"}}, Machines: []contract.Machine{line}})
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Begin(signtest.Workspace, before); err != nil {
			t.Fatal(err)
		}
		p.hub.lists = append(p.hub.lists, p.w.Next(0, func(l *contract.MachineList) { l.Machines = append(l.Machines, fresh) }))
		if err := p.on.Disk.Fresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		there := func() bool {
			return slices.ContainsFunc(p.hub.newest().Machines, func(x contract.Machine) bool { return x.Day == fresh.Day })
		}
		if !there() {
			t.Fatal("the new laptop is on no list")
		}
		p.new.Dir, p.new.Disk, p.hub.lies, p.said = m.Dir, m.Disk, true, nil
		if _, err, onErr := p.run(withCode); err != nil || onErr != nil {
			t.Errorf("with the code %v: the found one: %v, the other one: %v", withCode, err, onErr)
		}
		if !there() || len(p.hub.newest().Machines) != 3 {
			t.Errorf("with the code %v: the new laptop was taken off the list: %s", withCode, jsonOf(p.hub.newest().Machines))
		}
		if said := strings.Join(p.said, "\n"); strings.Contains(said, "take it off") {
			t.Errorf("he is told to take the new laptop off: %s", said)
		}
	}
}

// TestACopyWithTheRecoveryCode: with the code too, and nobody is told to take the other copy off.
func TestACopyWithTheRecoveryCode(t *testing.T) {
	p, code := pairWithCode(t)
	p.newP.code = code
	if _, err, _ := p.run(true); err != nil {
		t.Fatal(err)
	}
	if err := p.on.Disk.Fresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	was := copied(t, p)
	p.said = nil
	if _, err, _ := p.run(true); err != nil {
		t.Fatal(err)
	}
	l := p.hub.newest()
	if len(l.Machines) != 3 || l.Machines[1].ID != was.ID {
		t.Fatalf("the list is %s", jsonOf(l.Machines))
	}
	said := strings.Join(p.said, "\n")
	if !strings.Contains(said, "Another computer with this one's key is on as "+was.Name+", and goes on as it is.") || strings.Contains(said, "take it off") {
		t.Errorf("it says %q", said)
	}
}

// TestAFileThatCannotBeReadIsNoLostKey: a join stops, and the day key stays where it is.
func TestAFileThatCannotBeReadIsNoLostKey(t *testing.T) {
	p := newPair(t)
	if _, newErr, onErr := p.run(false); newErr != nil || onErr != nil {
		t.Fatal(newErr, onErr)
	}
	key := filepath.Join(p.new.Dir, "trust", "key")
	before, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.new.Dir, "trust", "lists.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.new.Disk = signing.Open(p.new.Dir)
	_, err = p.new.Join(t.Context(), Wanted{Name: "My-PC", OS: "linux", Arch: "amd64", AppVersion: "0.1.3"}, false)
	stopIs(t, err, "unreadable", "lists.json cannot be read. Nothing was changed.")
	if after, err := os.ReadFile(key); err != nil || string(after) != string(before) {
		t.Errorf("the key is another one: %v", err)
	}
}

// TestWhyNoValues: the question on the other computer says why the new one gets no .env values.
func TestWhyNoValues(t *testing.T) {
	for apart, want := range map[string]string{
		"managed": "It is managed by a company, so it gets no .env values.", "shared": "Another person has admin rights on it, so it gets no .env values.", "": "",
	} {
		p := newPair(t)
		p.new.Apart = func(context.Context) string { return apart }
		if _, newErr, onErr := p.run(false); newErr != nil || onErr != nil {
			t.Fatal(newErr, onErr)
		}
		saw := p.onP.sawAll()
		if want != "" && !strings.Contains(saw, want) || want == "" && strings.Contains(saw, "so it gets no .env values") {
			t.Errorf("%q: he read %q", apart, saw)
		}
	}
}

// TestNobodySaysYesToItself: the hub can still call a computer on that has just lost its key. Nobody is sent to that name to say
// yes there; on a copy it is the name of the other one, which can.
func TestNobodySaysYesToItself(t *testing.T) {
	p := newPair(t)
	if _, newErr, onErr := p.run(false); newErr != nil || onErr != nil {
		t.Fatal(newErr, onErr)
	}
	own := p.new.Disk.Name()
	if err := os.Remove(filepath.Join(p.new.Dir, "trust", "key")); err != nil {
		t.Fatal(err)
	}
	n := &newcomer{Computer: p.new}
	if on := n.others([]string{own, "computer-1"}); own == "" || !slices.Equal(on, []string{"computer-1"}) {
		t.Errorf("%q is sent to %q", own, on)
	}
	if on := n.others([]string{own}); len(on) != 0 {
		t.Errorf("alone it is sent to %q", on)
	}
	if err := p.new.Disk.SetCopy(true); err != nil {
		t.Fatal(err)
	}
	if on := n.others([]string{own}); len(on) != 1 {
		t.Error("the other one of a copy cannot say yes")
	}
}
