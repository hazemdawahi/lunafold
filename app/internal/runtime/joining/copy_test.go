package joining

import (
	"context"
	"os"
	"path/filepath"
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
// made its new keys: with an own key that is gone it would else ask for the other one's place.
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
	if p.new.Disk.Me() != "" || p.new.Disk.CopyOf().ID != was.ID || p.new.Disk.Was() != "" {
		t.Errorf("after the cut it is %q, a copy of %q, and was %q", p.new.Disk.Me(), p.new.Disk.CopyOf().ID, p.new.Disk.Was())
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
	if !strings.Contains(said, "This computer is a copy of "+was.Name+", which goes on as it is.") || strings.Contains(said, "take it off") {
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
