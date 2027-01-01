package signing_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// lost is the list of the recovery code that takes the machine with this id off as lost, over the newest one of m.
func lost(t *testing.T, w *signtest.World, m *signtest.Machine, id string) contract.Signed {
	t.Helper()
	last, err := m.Newest()
	if err != nil {
		t.Fatal(err)
	}
	next, err := w.Code.SignNext(signtest.Workspace, last, 1798700000000, func(l *contract.MachineList) {
		l.Machines = slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return m.ID == id })
		l.Lost = []string{id}
	})
	if err != nil {
		t.Fatal(err)
	}
	return next
}

// Who was lost stands in the list that takes him off and in no later one, whoever makes that.
func TestWhoWasLostStandsInOneList(t *testing.T) {
	w := signtest.New(t, contract.KindComputer, contract.KindComputer, contract.KindServer)
	mac, desk, next := w.M[0], w.M[1], lost(t, w, w.M[1], w.M[0].ID)
	for _, m := range w.M[1:] {
		if err := m.Take([]contract.Signed{next}); err != nil {
			t.Fatal(err)
		}
	}
	if got := contract.LostSince(desk.Since(0, ""), desk.Me(), 0); len(got) != 1 || got[0].ID != mac.ID || got[0].Day == "" {
		t.Fatalf("lost: %+v", got)
	}
	w.M = w.M[1:]
	w.Change(0, func(l *contract.MachineList) { l.Machines[0].Name = "Desk" })
	if l := desk.List(); l.N != 3 || len(l.Lost) != 0 {
		t.Fatalf("list %d says %q", l.N, l.Lost)
	}
	last, err := desk.Newest()
	if err != nil || strings.Contains(last.Text, "lost") {
		t.Fatalf("its text: %s, %v", last.Text, err)
	}
	again, err := w.Code.SignNext(signtest.Workspace, last, 1798700000000, func(l *contract.MachineList) { l.Machines[0].Name = "Desk 2" })
	if err != nil || strings.Contains(again.Text, "lost") {
		t.Fatalf("the code's next one: %s, %v", again.Text, err)
	}
	if got := contract.LostSince(desk.Since(0, ""), desk.Me(), 1); len(got) != 1 {
		t.Fatalf("a later list forgets who was lost: %+v", got)
	}
}

// A list whose lost ones are no machines that left has a wrong form.
func TestTheFormOfWhoWasLost(t *testing.T) {
	w := signtest.New(t, contract.KindComputer, contract.KindComputer)
	last, err := w.M[0].Newest()
	if err != nil {
		t.Fatal(err)
	}
	for name, ids := range map[string][]string{
		"one that stays": {w.M[1].ID}, "no id": {"MacBook Pro"}, "twice": {w.M[0].ID, w.M[0].ID}, "a folder": {signtest.SpaceID},
	} {
		if _, err := w.Code.SignNext(signtest.Workspace, last, 1, func(l *contract.MachineList) { l.Machines, l.Lost = l.Machines[1:], ids }); err == nil {
			t.Errorf("%s: it was signed", name)
		}
	}
}

// What a lost computer sealed for the recovery code still has its signature. A command of it does not, and nothing of any other machine that left.
func TestWhatALostComputerSignedBefore(t *testing.T) {
	w := signtest.New(t, contract.KindComputer, contract.KindComputer, contract.KindServer)
	mac, desk := w.M[0], w.M[1]
	sealed, err := mac.Sign(contract.PurposeValues, `{"to":"recovery"}`)
	start, err2 := mac.Sign(contract.PurposeStart, `{}`)
	if err := errors.Join(err, err2, desk.Take([]contract.Signed{lost(t, w, desk, mac.ID)})); err != nil {
		t.Fatal(err)
	}
	if _, err := desk.Check(contract.PurposeValues, sealed); !errors.Is(err, signing.ErrNotOnList) {
		t.Errorf("without the word of the list: %v", err)
	}
	gone := []string{contract.LostSince(desk.Since(0, ""), desk.Me(), 0)[0].ID}
	if m, err := desk.CheckLeft(contract.PurposeValues, sealed, gone); err != nil || m.ID != mac.ID || m.Kind != contract.KindComputer {
		t.Errorf("what it sealed: %+v, %v", m, err)
	}
	if _, err := desk.CheckLeft(contract.PurposeStart, start, gone); err == nil {
		t.Error("a command of the lost computer counts")
	}
	if _, err := desk.CheckLeft(contract.PurposeValues, sealed, nil); !errors.Is(err, signing.ErrNotOnList) {
		t.Errorf("one that was removed: %v", err)
	}
	other := sealed
	other.Text = `{"to":"recovery","version":2}`
	if _, err := desk.CheckLeft(contract.PurposeValues, other, gone); err == nil {
		t.Error("another text under its signature")
	}
}

// Whoever has the lost laptop signs a list after the older one that names a computer of his own. The hub says that its storage went back, and then
// shows that list in the place of the one that took the laptop off. That one the hub had once, so it gives way to none.
func TestNoListTakesThePlaceOfOneThatTheHubHad(t *testing.T) {
	for name, off := range map[string]func(t *testing.T, w *signtest.World) contract.Signed{
		"the code's":         func(t *testing.T, w *signtest.World) contract.Signed { return lost(t, w, w.M[1], w.M[0].ID) },
		"another computer's": func(_ *testing.T, w *signtest.World) contract.Signed { return w.Next(1, remove(w.M[0].ID)) },
	} {
		t.Run(name, func(t *testing.T) {
			w := signtest.New(t, computer, computer)
			h := withHub(w)
			desk := w.M[1]
			h.lists = append(h.lists, off(t, w))
			if err := desk.Fresh(t.Context()); err != nil || desk.List().N != 2 || len(desk.List().Machines) != 1 {
				t.Fatalf("list %d, %v", desk.List().N, err)
			}
			_, his := w.Machine(computer)
			evil := w.Next(0, func(l *contract.MachineList) { l.Machines = append(l.Machines[1:], his) })
			h.lists, h.no = h.lists[:1], contract.NewError(contract.CodeUnavailable, "later")
			_ = desk.Fresh(t.Context())
			h.lists, h.no = append(h.lists[:1:1], evil), nil
			_ = desk.Fresh(t.Context())
			if l := desk.List(); l.N != 2 || slices.ContainsFunc(l.Machines, func(m contract.Machine) bool { return m.ID == his.ID }) {
				t.Errorf("list %d has his computer", l.N)
			}
		})
	}
}
