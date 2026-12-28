package datasync

import (
	"context"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Two computers with their real records and disks, and a tunnel in memory between them. The router of these tests has no path
// between two computers, so the test orders the transfers.
type pair struct {
	*world
	time     *fakes.Clock
	mac, air *device
}

func newPair(t *testing.T) *pair {
	clock := fakes.NewClock(time.Now().Truncate(time.Second))
	p := &pair{world: newWorld(t, clock), time: clock}
	t.Cleanup(p.runHub())
	came := make(chan net.Conn)
	dial := func(ctx context.Context, _ string) (net.Conn, error) {
		mine, theirs := net.Pipe()
		select {
		case came <- theirs:
			return mine, nil
		case c := <-came:
			return c, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	p.mac, p.air = p.device(macID, contract.DeviceLaptop, t.TempDir()), p.device(airID, contract.DeviceLaptop, t.TempDir())
	for _, d := range []*device{p.mac, p.air} {
		d.dial = dial
		d.up()
		t.Cleanup(func() { d.end() })
		d.online()
	}
	return p
}

// patience is what a busy computer gets for one step: a look at 1000 files waits for the disk again and again.
const patience = 6 * time.Minute

// said asks a device, while the time goes on. The names are in the order of the answer.
func (p *pair) said(d *device, folder string) (names []string, files []contract.FreshFile) {
	p.t.Helper()
	type answer struct {
		files []contract.FreshFile
		err   error
	}
	got := make(chan answer, 1)
	go func() {
		files, err := d.loop.Said(p.t.Context(), spaceID, folder)
		got <- answer{files, err}
	}()
	for end := time.Now().Add(patience); ; {
		select {
		case a := <-got:
			if a.err != nil {
				p.t.Fatal(a.err)
			}
			for _, f := range a.files {
				names = append(names, f.Path)
			}
			return names, a.files
		case <-time.After(time.Millisecond):
			if time.Now().After(end) {
				p.t.Fatal("Said does not answer")
			}
			p.time.Advance(10 * time.Millisecond)
		}
	}
}

func (p *pair) want(d *device, folder string, want ...string) {
	p.t.Helper()
	if got, _ := p.said(d, folder); !slices.Equal(got, want) {
		p.t.Fatalf("not said yet on %s: %q, want %q", d.name(), got, want)
	}
}

func (p *pair) until(what string, fn func() bool) {
	p.t.Helper()
	for end := time.Now().Add(patience); !fn(); time.Sleep(time.Millisecond) {
		if p.t.Failed() || time.Now().After(end) {
			p.t.Fatal("it never happened: " + what)
		}
		p.time.Advance(100 * time.Millisecond)
	}
}

// bring moves the router's version of a data set from one computer to the other. As the router does, it orders another transfer
// when one ended: on a busy computer the time of the test can run away from it.
func (p *pair) bring(path string, from, to *device) {
	p.t.Helper()
	set, ok := p.hub.Hub.Get(spaceID, path)
	if !ok {
		p.t.Fatalf("the router has no %s", path)
	}
	id := ""
	p.until(path+" is in place on "+to.name(), func() bool {
		if h, ok := to.layer.Here(spaceID, path); ok && h.Version == set.Version {
			return true
		}
		if id == "" || to.ended(id) {
			id = p.order(set, from, to)
		}
		return false
	})
}

// order has a version go from one computer to the other, and returns the id of the transfer.
func (p *pair) order(set contract.DataSet, from, to *device) string {
	p.t.Helper()
	o := contract.DataTransferOrder{Transfer: p.hub.Hub.Transfer(set, from.id, to.id), Relay: true}
	for _, d := range []*device{from, to} {
		if _, err := d.loop.OnTransfer(p.t.Context(), o); err != nil {
			p.t.Fatal(err)
		}
	}
	return o.Transfer.TransferID
}

// ended reports whether nothing more comes of a transfer.
func (d *device) ended(id string) bool {
	d.loop.mu.Lock()
	defer d.loop.mu.Unlock()
	m := d.loop.moves[id]
	return m == nil || m.over()
}

// What a start asks before it goes: every file that the router does not know as it is on this disk, and never none on a doubt.
func TestSaidOnARealDisk(t *testing.T) {
	p := newPair(t)
	now := p.time.Now
	settled := func() { p.time.Advance(settle + time.Second) }
	p.want(p.mac, "")

	p.mac.write("data/old.bin", noise(1, 9*mib)) // an hour ago
	p.want(p.mac, "")
	if _, ok := p.hub.Hub.Get(spaceID, "data/old.bin"); !ok {
		t.Error("the router has not heard of the file")
	}

	p.mac.writeAt("data/new.bin", noise(2, 9*mib), now()) // in this very second
	p.mac.write("data/small.idx", "beside it")            // a small one that comes with an older time
	names, files := p.said(p.mac, "")
	if !slices.Contains(names, "data/new.bin") || !slices.Contains(names, "data/small.idx") || !files[0].Input {
		t.Errorf("not said yet: %+v", files)
	}
	for _, f := range files {
		if at := time.UnixMilli(f.ChangedAt); time.Since(at) > 5*time.Minute || time.Until(at) > 5*time.Minute {
			t.Errorf("%s changed at %v", f.Path, at)
		}
	}
	settled()
	p.want(p.mac, "")

	p.mac.write("data/big.bin", noise(3, 9*mib)) // settled, and beside it a small one that is not
	p.mac.write("data/more.idx", "a small one")
	names, _ = p.said(p.mac, "")
	slices.Sort(names)
	if !slices.Equal(names, []string{"data/big.bin", "data/more.idx"}) {
		t.Errorf("not said yet: %q", names)
	}
	settled()
	p.want(p.mac, "")

	p.mac.write("data/open.bin", noise(4, 9*mib)) // a program still writes it
	open := func(o ...contract.DataOpen) { p.mac.mu.Lock(); p.mac.open = o; p.mac.mu.Unlock() }
	open(contract.DataOpen{Path: p.mac.path("data/open.bin"), Writing: true})
	for range 3 {
		settled()
		p.want(p.mac, "", "data/open.bin")
	}
	open()
	p.want(p.mac, "")

	for i := range 3 { // it never rests
		p.mac.writeAt("runs/train.log", strings.Repeat("a line\n", i+1), now())
		p.want(p.mac, "", "runs/train.log")
		settled()
	}
	p.want(p.mac, "")
	if err := os.Remove(p.mac.path("data/old.bin")); err != nil { // a delete is a change too
		t.Fatal(err)
	}
	p.want(p.mac, "", "data/old.bin")
	settled()
	p.want(p.mac, "")
	if set, _ := p.hub.Hub.Get(spaceID, "data/old.bin"); set.DeletedAt == nil {
		t.Error("the router has not heard of the delete")
	}
}

// One command on two computers at once writes the same names. The first version that the router hears of has the name. The other
// computer gets that one and keeps its own beside it as a conflict copy, and until that is said, Said names it: nothing goes
// away without a word.
func TestTwoComputersMakeOneFile(t *testing.T) {
	p := newPair(t)
	p.pack = 2
	one, two := noise(1, 9*mib), noise(2, 9*mib)
	p.mac.write("runs/last.pt", one)
	p.want(p.mac, "")
	p.air.write("runs/last.pt", two)
	p.want(p.air, "", "runs/last.pt")
	p.want(p.air, "", "runs/last.pt") // for as long as the first is not here
	p.air.writeAt("runs/train.log", "epoch 1", p.time.Now())
	if _, files := p.said(p.air, ""); len(files) != 2 || files[0].ChangedAt == 0 || files[1].ChangedAt == 0 {
		t.Errorf("not each has its own time: %+v", files)
	}
	if err := os.Remove(p.air.path("runs/train.log")); err != nil {
		t.Fatal(err)
	}
	p.bring("runs/last.pt", p.mac, p.air)
	p.until("the copy has settled and is said", func() bool {
		names, _ := p.said(p.air, "")
		return len(names) == 0
	})
	if p.air.read("runs/last.pt") != one || p.mac.read("runs/last.pt") != one {
		t.Error("another version has the name")
	}
	var copied contract.DataSet
	for _, set := range p.hub.Hub.All(spaceID) {
		if set.ConflictOf != nil {
			copied = set
		}
	}
	if copied.Path == "" || p.air.read(copied.Path) != two {
		t.Fatalf("the router knows no copy of the other version: %+v", p.hub.Hub.All(spaceID))
	}
	p.bring(copied.Path, p.air, p.mac) // home, to the computer that asked for both
	if p.mac.read(copied.Path) != two {
		t.Error("the copy is another one")
	}
}
