package signing_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// The other part of the workspace went on: the hub has another list under the number that is here, and one after it. This machine
// says it all the same (trust.md §11.5).
func TestAnotherChainThatIsLongerIsSeen(t *testing.T) {
	w := signtest.New(t, computer, computer)
	h := withHub(w)
	mine := w.Next(0, func(l *contract.MachineList) { l.Machines[1].Name = "mine" })
	other := w.Next(1, func(l *contract.MachineList) { l.Machines[0].Name = "theirs" })
	if err := errors.Join(w.M[0].Take(one(mine)), w.M[1].Take(one(other))); err != nil {
		t.Fatal(err)
	}
	third := w.Next(1, func(l *contract.MachineList) { l.Machines[0].Name = "theirs again" })
	h.lists = append(h.lists, other, third)
	want(t, "another chain", w.M[0].Fresh(t.Context()), signing.ErrTwoLists)
	want(t, "what the program knows", w.M[0].Problem(), signing.ErrTwoLists)
	says(t, w.M[0].Disk, "Your cloud account has another list of machines than this computer")
	if l := w.M[0].List(); l.N != 2 || l.Machines[1].Name != "mine" {
		t.Errorf("it took the other one: %+v", l)
	}
}

// The person made a new recovery code while the hub was away. Later that list goes nowhere: he hears that the code from before still
// counts, and never that it is over (trust.md §11.3).
func TestAYesThatWentNowhereIsSaid(t *testing.T) {
	for name, comes := range map[string]func(w *signtest.World, h *hub){
		"another computer was quicker": func(w *signtest.World, h *hub) {
			h.lists = append(h.lists, w.Next(1, func(l *contract.MachineList) { l.Machines[1].Name = "theirs" }))
		},
		"the hub never takes it": func(_ *signtest.World, h *hub) { h.no = contract.NewError(contract.CodeInvalidRequest, "never") },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := signtest.New(t, computer, computer)
				h, d, dir := withHub(w), w.M[0].Disk, t.TempDir()
				var news []string
				k, _, _ := keeper(w.M[0], nil)
				k.Changed = func(before, after contract.MachineList) { // as the daemon does
					newest, _ := d.Newest()
					more, err := yes.KeepNews(dir, d.Me(), before, after, newest.By)
					if err != nil {
						t.Error(err)
					}
					news = append(news, more...)
				}
				old := d.List().Recovery
				fresh, err := signing.NewCode().Keys(signtest.Workspace)
				if err != nil {
					t.Fatal(err)
				}
				h.down = errors.New("away")
				if err := d.Change(t.Context(), func(l *contract.MachineList) error { l.Recovery = fresh.Public(); return nil }, func(_ context.Context, text string) (contract.Signed, error) {
					s, err := w.Sign(0, contract.PurposeList, text)
					if err != nil {
						return s, err
					}
					return fresh.Cosign(signtest.Workspace, s)
				}); err != nil || !d.CodeUnsent() || d.List().Recovery != fresh.Public() {
					t.Fatalf("%v, unsent %v", err, d.CodeUnsent())
				}
				k.Ask(t.Context())
				synctest.Wait()
				if len(d.Undone()) != 0 || len(news) != 0 {
					t.Fatalf("it is not over yet: %v, %q", d.Undone(), news)
				}
				h.down = nil
				comes(w, h)
				k.Ask(t.Context())
				synctest.Wait()
				if d.List().Recovery != old || d.CodeUnsent() {
					t.Fatal("the new code counts after all")
				}
				if strings.Contains(strings.Join(news, "\n"), "recovery code") {
					t.Errorf("the news speak of the code: %q", news)
				}
				const said = "Your last yes on this computer did not go through: a new recovery code. The one that you had before still counts, the new one opens nothing. Do it once more."
				undone := signing.Open(w.M[0].Dir).Undone() // after a new start too
				if got := yes.Undone(undone, d.List()); !slices.Equal(got, []string{said}) {
					t.Errorf("he hears %q", got)
				}
				d.SawUndone(undone)
				if left := d.Undone(); len(left) != 0 {
					t.Errorf("he hears it again: %+v", left)
				}
			})
		})
	}
}

// Change asks once more when another computer was quicker, so the list of before needs no line.
func TestAYesThatIsAskedForAgainIsNotSaidToBeOver(t *testing.T) {
	w := signtest.New(t, computer, computer, server)
	h := withHub(w)
	asked := 0
	err := w.M[0].Change(t.Context(), func(l *contract.MachineList) error { l.Machines[2].Files = ""; return nil }, func(_ context.Context, text string) (contract.Signed, error) {
		if asked++; asked == 1 {
			h.lists = append(h.lists, w.Next(1, func(l *contract.MachineList) { l.Machines[1].Name = "theirs" }))
		}
		return w.Sign(0, contract.PurposeList, text)
	})
	if l := w.M[0].List(); err != nil || asked != 2 || l.N != 3 || l.Machines[1].Name != "theirs" || l.Machines[2].Files != "" {
		t.Fatalf("%v, asked %d times, %+v", err, asked, l)
	}
	if left := w.M[0].Undone(); len(left) != 0 {
		t.Errorf("he is told %q", yes.Undone(left, w.M[0].List()))
	}
}
