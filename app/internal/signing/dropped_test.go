package signing_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

func names(l contract.MachineList, id string) bool {
	return slices.ContainsFunc(l.Machines, func(m contract.Machine) bool { return m.ID == id })
}

func raw(t *testing.T, d *signing.Disk) contract.MachineList {
	t.Helper()
	s, err := d.Newest()
	if err != nil {
		t.Fatal(err)
	}
	l, _, err := signing.ReadList(signtest.Workspace, s)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// adds is a list with one machine more and the yes of machine i, also one that no computer makes: Next leaves out who was taken
// off.
func adds(t *testing.T, w *signtest.World, i int, m contract.Machine) contract.Signed {
	t.Helper()
	var l contract.MachineList
	if err := json.Unmarshal([]byte(w.Next(i, func(*contract.MachineList) {}).Text), &l); err != nil {
		t.Fatal(err)
	}
	l.Machines = append(l.Machines, m)
	text, _ := json.Marshal(l)
	s, err := w.Sign(i, contract.PurposeList, string(text))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func rename(i int, name string) func(*contract.MachineList) error {
	return func(l *contract.MachineList) error { l.Machines[i].Name = name; return nil }
}

// The hub answers a removal with another computer's list, which still names the machine (trust.md §11.3, §15.5). It counts for
// nothing on the computer that removed it from the first yes on: with nobody there, after a restart, and with each list after it.
func TestARemovalStaysWhenTheHubTookAnotherList(t *testing.T) {
	ctx := context.Background()
	w := signtest.New(t, computer, computer, computer)
	h := withHub(w)
	gone, name := w.M[1], w.M[1].List().Machines[1].Name
	yes := func(i int) func(context.Context, string) (contract.Signed, error) {
		return func(_ context.Context, text string) (contract.Signed, error) {
			return w.Sign(i, contract.PurposeList, text)
		}
	}
	h.beforeIt = func() {
		if err := w.M[2].Change(ctx, rename(2, "other"), yes(2)); err != nil {
			t.Error(err)
		}
	}
	asked, away := 0, errors.New("nobody is there")
	err := w.M[0].Change(ctx, func(l *contract.MachineList) error { remove(gone.ID)(l); return nil }, func(ctx context.Context, text string) (contract.Signed, error) {
		if asked++; asked > 1 {
			return contract.Signed{}, away
		}
		return yes(0)(ctx, text)
	})
	want(t, "the second question", err, away)
	if err := gone.Fresh(ctx); err != nil || gone.Me() == "" {
		t.Fatalf("the removed one has not got the hub's list: %v", err)
	}
	e := file("a", "x")
	check := func(when string, d *signing.Disk) {
		t.Helper()
		if !names(raw(t, d), gone.ID) {
			t.Fatalf("%s: the newest list does not name it, so this test shows nothing", when)
		}
		if names(d.List(), gone.ID) {
			t.Errorf("%s: it is on the list", when)
		}
		change, err := gone.SignChange(signtest.SpaceID, e, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.CheckChange(signtest.SpaceID, e, change)
		want(t, when+": a change", err, signing.ErrNotOnList)
		start, _ := gone.Sign(contract.PurposeStart, "{}")
		_, err = d.Check(contract.PurposeStart, start)
		want(t, when+": a command", err, signing.ErrNotOnList)
		if text, err := d.Next(func(*contract.MachineList) {}); err != nil || strings.Contains(text, gone.ID) {
			t.Errorf("%s: a list signed here names it: %v", when, err)
		}
		if still := d.StillListed(); len(still) != 1 || still[0].ID != gone.ID {
			t.Errorf("%s: the owner is asked about %d machines", when, len(still))
		}
		says(t, d, name+" is still on the list of your other machines")
	}
	check("at once", w.M[0].Disk)
	again := signing.Open(w.M[0].Dir)
	again.Hub = h
	check("after a restart", again)
	if err := w.M[2].Change(ctx, rename(1, "new-name"), yes(2)); err != nil {
		t.Fatal(err)
	}
	if err := again.Fresh(ctx); err != nil || again.List().N != 3 {
		t.Fatalf("list %d, %v", again.List().N, err)
	}
	name = "new-name"
	check("with the next list", again)

	// The second yes takes it off for all of them.
	if err := again.Change(ctx, func(l *contract.MachineList) error { remove(gone.ID)(l); return nil }, yes(0)); err != nil {
		t.Fatal(err)
	}
	_ = gone.Fresh(ctx)
	if len(again.StillListed()) != 0 || again.Words() != "" || !gone.Removed() {
		t.Errorf("after the second yes: %q, removed %v", again.Words(), gone.Removed())
	}
}

// Nothing makes a machine forget whom it saw taken off: no other list, no join, no code, no new workspace (trust.md §3.2).
func TestNobodyWhoWasTakenOffComesBack(t *testing.T) {
	w := signtest.New(t, computer, computer, computer)
	all := w.M[0].List().Machines
	w.Change(0, remove(w.M[1].ID))
	d, me, was := w.M[2], all[2], all[1]
	_, other := w.Machine(computer)
	first := func(machines ...contract.Machine) contract.Signed {
		t.Helper()
		var l contract.MachineList
		l.At, l.Spaces, l.Machines = 1798500000001, w.M[0].List().Spaces, machines
		s, err := w.Code.SignFirst(signtest.Workspace, l)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	with := func(change func(*contract.Machine)) contract.Machine {
		m := other
		change(&m)
		return m
	}
	back := map[string]contract.Machine{
		"as it was":        was,
		"its id":           with(func(m *contract.Machine) { m.ID = was.ID }),
		"its day key":      with(func(m *contract.Machine) { m.Day = was.Day }),
		"its key for .env": with(func(m *contract.Machine) { m.Seal = was.Seal }),
	}
	refused := func(when string, err error) {
		t.Helper()
		if no := new(signing.DroppedError); !errors.As(err, &no) || no.Name != was.Name {
			t.Errorf("%s: %v", when, err)
		}
	}
	for what, m := range back {
		refused("a join with "+what, d.Begin(signtest.Workspace, first(me, m)))
		if off, err := d.Dropped(contract.MachineList{Machines: []contract.Machine{me, m}}); err != nil || len(off) != 1 || off[0].ID != m.ID {
			t.Errorf("%s: %d of the list were taken off here, %v", what, len(off), err)
		}
	}
	if !d.TookOff() || signing.Open(t.TempDir()).TookOff() {
		t.Error("whether a machine was ever taken off here")
	}
	if d.List().N != 2 {
		t.Fatalf("a join that was refused left list %d", d.List().N)
	}
	// Its own chain is another one now, and names nobody of before.
	if err := d.BeginFirst(signtest.Workspace, first(me)); err != nil {
		t.Fatal(err)
	}
	for what, m := range back {
		byYes := adds(t, w, 2, m)
		want(t, "a yes with "+what, d.Take(one(byYes)), signing.ErrTwoLists)
		refused("a list made here with "+what, d.Add(byYes))
		newest, _ := d.Newest()
		byCode, err := w.Code.SignNext(signtest.Workspace, newest, 1, func(l *contract.MachineList) { l.Machines = append(l.Machines, m) })
		if err != nil {
			t.Fatal(err)
		}
		want(t, "the code with "+what, d.Take(one(byCode)), signing.ErrTwoLists)
		// A list of the code may follow one that is not known here. That it is not taken is said all the same.
		if byCode, err = w.Code.SignNext(signtest.Workspace, first(me, m), 1, func(*contract.MachineList) {}); err != nil {
			t.Fatal(err)
		}
		want(t, "the code after another list with "+what, d.Take(one(byCode)), signing.ErrTwoLists)
	}
	// Somebody else began a moment before: the list goes, and what was taken off stays.
	conflict := func(context.Context, contract.Signed) error {
		return contract.NewError(contract.CodeConflict, "another one was first")
	}
	want(t, "the first list", d.SendFirst(context.Background(), conflict), signing.ErrNotFirst)
	again := signing.Open(d.Dir)
	want(t, "without a list", again.Problem(), signing.ErrNoList)
	refused("a join after that", again.Begin(signtest.Workspace, first(me, was)))
	if err := again.Begin(signtest.Workspace, first(me, other)); err != nil || again.Me() != me.ID {
		t.Errorf("a join that names nobody of them: %v", err)
	}
	refused("a join after a join", again.Begin(signtest.Workspace, first(me, was)))
}

// The file says it in the form of trust.md §10.1, before the list is used.
func TestWhoWasTakenOffStandsInTheFile(t *testing.T) {
	w := signtest.New(t, computer, computer, server)
	all := w.M[0].List().Machines
	w.Change(0, remove(w.M[1].ID))
	w.Change(0, remove(w.M[2].ID))
	b, err := os.ReadFile(filepath.Join(signing.Dir(w.M[0].Dir), "lists.json"))
	if err != nil {
		t.Fatal(err)
	}
	var kept struct {
		Dropped []map[string]string `json:"dropped"`
	}
	if err := json.Unmarshal(b, &kept); err != nil || len(kept.Dropped) != 2 {
		t.Fatalf("%d machines, %v", len(kept.Dropped), err)
	}
	for i, m := range all[1:] {
		if o := kept.Dropped[i]; len(o) != 4 || o["id"] != m.ID || o["name"] != m.Name || o["day"] != m.Day || o["seal"] != m.Seal {
			t.Errorf("machine %d: %v", i, o)
		}
	}
}
