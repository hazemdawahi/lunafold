package joining

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

func ids(l contract.MachineList) (out []string) {
	for _, m := range l.Machines {
		out = append(out, m.ID)
	}
	return out
}

func rename(id, name string) func(*contract.MachineList) {
	return func(l *contract.MachineList) {
		for i := range l.Machines {
			if l.Machines[i].ID == id {
				l.Machines[i].Name = name
			}
		}
	}
}

func without(id string) func(*contract.MachineList) {
	return func(l *contract.MachineList) {
		l.Machines = slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return m.ID == id })
	}
}

// TestCodeShowsWhoComesAlong: the hub shows the list of before a removal. The new computer cannot know it, so the owner sees
// each name before the code signs (trust.md §16.1). Two runs of him at once ask about the new names alone.
func TestCodeShowsWhoComesAlong(t *testing.T) {
	p, own := pairWithCode(t)
	_, stolen := p.w.Machine(contract.KindComputer)
	_, box := p.w.Machine(contract.KindServer)
	stolen.Name, box.Name, box.Values = "MacBook-Pro", "gpu-box", contract.ValuesScope{All: true}
	p.hub.lists = append(p.hub.lists, p.w.Next(0, func(l *contract.MachineList) { l.Machines = append(l.Machines, stolen, box) }))
	if err := p.on.Disk.Fresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	var asked [][]string
	p.newP.code = own
	p.newP.mine = func(buttons []string) int {
		asked = append(asked, buttons)
		if i := slices.Index(buttons, "Take out MacBook-Pro"); i >= 0 {
			return i
		}
		return len(buttons) - 1
	}
	_, late := p.w.Machine(contract.KindServer)
	late.Name = "nas"
	moved := false
	p.hub.put = func(contract.Signed) *contract.Error {
		if moved {
			return nil
		}
		moved = true
		p.hub.lists = append(p.hub.lists, p.w.Next(0, func(l *contract.MachineList) { l.Machines = append(l.Machines, late) }))
		return &contract.Error{Code: contract.CodeConflict}
	}
	if _, err, _ := p.run(true); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Take out computer-1|Take out MacBook-Pro|Take out gpu-box|All of these are mine",
		"Take out computer-1|Take out gpu-box|All of these are mine",
		"Take out computer-1|Take out gpu-box|Take out nas|All of these are mine",
	}
	if len(asked) != len(want) {
		t.Fatalf("he was asked %q", asked)
	}
	for i := range want {
		if got := strings.Join(asked[i], "|"); got != want[i] {
			t.Errorf("question %d has %q, want %q", i+1, got, want[i])
		}
	}
	l := p.new.Disk.List()
	if got, all := ids(l), []string{p.w.M[0].ID, box.ID, late.ID, p.new.Disk.Me()}; !slices.Equal(got, all) {
		t.Errorf("the new list has %q, want %q", got, all)
	}
	for _, m := range l.Machines {
		if m.Kind == contract.KindServer && (m.Values.All || len(m.Values.Only) > 0) {
			t.Errorf("%s has .env values without a new yes", m.Name)
		}
	}
	if off, err := p.new.Disk.Dropped(contract.MachineList{Machines: []contract.Machine{stolen}}); err != nil || len(off) != 1 {
		t.Errorf("the one that he took out is not kept as removed: %v", err)
	}
	if got := contract.LostSince(p.new.Disk.Since(0, ""), p.new.Disk.Me(), 0); len(got) != 1 || got[0].ID != stolen.ID {
		t.Errorf("lost: %+v", got)
	}
}

// Whoever is taken out was lost, or was removed before and an old list of the hub names him once more. Only the person can say which, and what he
// says goes into the list that the code signs (trust.md §16.1).
func TestCodeAsksWhetherItWasLost(t *testing.T) {
	const back = 2
	for name, x := range map[string]struct {
		why  []int // his answers, one after the other
		lost bool
	}{
		"lost": {[]int{1}, true}, "removed before": {[]int{0, 0}, false}, "back, and then lost": {[]int{back, 1}, true}, "back, and then removed before": {[]int{back, 0, 0}, false},
		"removed before, not sure, and then lost": {[]int{0, 1, 1}, true},
	} {
		t.Run(name, func(t *testing.T) {
			p, own := pairWithCode(t)
			_, stolen := p.w.Machine(contract.KindComputer)
			stolen.Name = "MacBook-Pro"
			p.hub.lists = append(p.hub.lists, p.w.Next(0, func(l *contract.MachineList) { l.Machines = append(l.Machines, stolen) }))
			if err := p.on.Disk.Fresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			p.newP.code = own
			p.newP.mine = func(buttons []string) int {
				if i := slices.Index(buttons, "Take out MacBook-Pro"); i >= 0 {
					return i
				}
				return len(buttons) - 1
			}
			asked := 0
			p.newP.why = func(title string) int {
				if title != "Take out MacBook-Pro" {
					t.Errorf("the question is %q", title)
				}
				asked++
				return x.why[asked-1]
			}
			if _, err, _ := p.run(true); err != nil {
				t.Fatal(err)
			}
			if asked != len(x.why) {
				t.Errorf("he was asked %d times", asked)
			}
			l := p.new.Disk.List()
			if slices.Contains(ids(l), stolen.ID) || slices.Equal(l.Lost, []string{stolen.ID}) != x.lost {
				t.Errorf("machines %q, lost %q", ids(l), l.Lost)
			}
			if got := contract.LostSince(p.new.Disk.Since(0, ""), p.new.Disk.Me(), 0); (len(got) == 1) != x.lost {
				t.Errorf("whose work counts: %+v", got)
			}
		})
	}
}

// drops makes the new computer one that was in the workspace, removed gone and lost its way since: it joins again.
func drops(t *testing.T, p *pair, gone *contract.Machine) (me string) {
	t.Helper()
	m, line := p.w.Machine(contract.KindComputer)
	_, *gone = p.w.Machine(contract.KindComputer)
	gone.Name = "MacBook-Pro"
	both := p.w.Next(0, func(l *contract.MachineList) { l.Machines = append(l.Machines, line, *gone) })
	p.hub.lists = append(p.hub.lists, both)
	if err := p.on.Disk.Fresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m.Begin(p.on.Disk.Workspace(), p.hub.lists...); err != nil {
		t.Fatal(err)
	}
	if err := m.Add(p.w.Next(len(p.w.M)-2, without(gone.ID))); err != nil {
		t.Fatal(err)
	}
	p.new.Dir, p.new.Disk = m.Dir, m.Disk
	return m.ID
}

// TestNobodyComesBackWithAJoin: the hub shows a computer that joins again the list from before a removal that was made on it
// (trust.md §11.5, §15.4).
func TestNobodyComesBackWithAJoin(t *testing.T) {
	var gone contract.Machine
	p := newPair(t)
	drops(t, p, &gone)
	if err := signing.DropKeys(p.new.Dir); err != nil { // the hub does not know it any more
		t.Fatal(err)
	}
	_, err, onErr := p.run(false)
	stopIs(t, err, CodeNo, "MacBook-Pro is on the list of computer-1, and you removed it here.")
	stopIs(t, onErr, CodeNo, "My-PC stopped. Nothing was changed.")
	if p.new.Disk.Me() != "" || p.token != "" || p.newP.keys != 0 || len(p.on.Disk.List().Machines) != 3 {
		t.Error("the new computer came in")
	}

	p, own := pairWithCode(t)
	drops(t, p, &gone)
	if err := signing.DropKeys(p.new.Dir); err != nil {
		t.Fatal(err)
	}
	p.newP.code = own
	was := p.new.Disk.Was(p.hub.newest())
	p.newP.mine = func(buttons []string) int {
		if slices.ContainsFunc(buttons, func(b string) bool { return strings.Contains(b, "MacBook-Pro") || strings.Contains(b, "computer-2") }) {
			t.Errorf("he is asked about %q", buttons)
		}
		return len(buttons) - 1
	}
	if _, err, _ := p.run(true); err != nil {
		t.Fatal(err)
	}
	if got := ids(p.new.Disk.List()); slices.Contains(got, gone.ID) || !slices.Contains(got, was) || len(got) != 3 {
		t.Errorf("the new list has %q", got)
	}
	if !slices.Contains(p.said, "MacBook-Pro was removed here, so it does not come along.") {
		t.Errorf("it said %q", p.said)
	}
}

// TestTwoListsJoinAgain: the hub has a good list that does not follow the one of this computer. The same command brings it in
// anew, and takes nothing of its own list along (trust.md §11.5).
func TestTwoListsJoinAgain(t *testing.T) {
	p := newPair(t)
	m, line := p.w.Machine(contract.KindComputer)
	p.hub.lists = append(p.hub.lists, p.w.Next(0, func(l *contract.MachineList) { l.Machines = append(l.Machines, line) }))
	if err := p.on.Disk.Fresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m.Begin(p.on.Disk.Workspace(), p.hub.lists...); err != nil {
		t.Fatal(err)
	}
	m.Hub = p.hub.client(m.ID)
	p.new.Dir, p.new.Disk = m.Dir, m.Disk
	calls := func() int { p.hub.mu.Lock(); defer p.hub.mu.Unlock(); return p.hub.n }
	if _, err := p.new.Join(t.Context(), Wanted{Name: "My-PC"}, false); err != nil || calls() != 0 {
		t.Fatalf("one that is in was asked: %v", err)
	}
	// Each side took another list after the second one.
	mine, theirs := p.w.Next(1, rename(line.ID, "here")), p.w.Next(0, rename(line.ID, "there"))
	if err := m.Take([]contract.Signed{mine}); err != nil {
		t.Fatal(err)
	}
	p.hub.lists = append(p.hub.lists, theirs)
	came, err, onErr := p.run(false)
	if err != nil || onErr != nil {
		t.Fatalf("new: %v, on: %v", err, onErr)
	}
	if came.DeviceID == line.ID || p.new.Disk.Me() != came.DeviceID || p.new.Disk.Problem() != nil {
		t.Errorf("it is %s with %v", came.DeviceID, p.new.Disk.Problem())
	}
	if l := p.new.Disk.List(); l.N != 4 || len(l.Machines) != 2 {
		t.Errorf("it follows list %d with %d machines", l.N, len(l.Machines))
	}
}

// TestRemoveOnceMore: the hub answers a removal with a list of another computer that still names the machine, and nobody
// says yes again. It counts for nothing here, and the same command finds it (trust.md §11.3).
func TestRemoveOnceMore(t *testing.T) {
	c, p, h, w := here(t, contract.KindComputer, contract.KindComputer, contract.KindComputer)
	stolen := w.M[1]
	other := w.Next(2, rename(w.M[2].ID, "Desk"))
	if err := c.Disk.Add(w.Next(0, without(stolen.ID))); err != nil {
		t.Fatal(err)
	}
	h.lists = append(h.lists, other)
	c.Pull = func(context.Context) error { t.Error("it waits for what counts for nothing"); return nil }
	if err := c.Disk.Fresh(t.Context()); err != nil || len(c.Disk.StillListed()) != 1 {
		t.Fatalf("%v, %d still listed", err, len(c.Disk.StillListed()))
	}
	if err := c.Remove(t.Context(), "computer-2", Removal{}); err != nil {
		t.Fatal(err)
	}
	if len(c.Disk.StillListed()) != 0 || slices.Contains(ids(h.newest()), stolen.ID) || c.Disk.List().N != 3 {
		t.Errorf("list %d still names it", c.Disk.List().N)
	}
	if saw := p.sawAll(); !strings.Contains(saw, "Here it counts for nothing already.") {
		t.Errorf("he read %q", saw)
	}
}
