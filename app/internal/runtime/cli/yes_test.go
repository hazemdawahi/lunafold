package cli

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// yesTyped is an Asker of the first computer of w whose person types these lines, over SSH.
func yesTyped(t *testing.T, w *signtest.World, lines ...string) (*yes.Asker, *bytes.Buffer) {
	var out bytes.Buffer
	d := w.M[0].Disk
	a := yes.Open(yes.Config{Dir: signing.Dir(w.M[0].Dir), Book: d, GOOS: "linux", Getenv: func(string) string { return "" },
		TTY: func() (*yes.Terminal, error) {
			return yes.NewTerminal(strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, func() (func(), error) { return func() {}, nil }, func() {}), nil
		}})
	t.Cleanup(a.Close)
	return a, &out
}

// A forgotten password: the code makes a new key, the new key makes a new code, and each other machine takes both lists.
func TestTheRecoveryCodeMakesANewKeyAndTheKeyANewCode(t *testing.T) {
	w := signtest.New(t, contract.KindComputer, contract.KindComputer, contract.KindServer)
	d := w.M[0].Disk
	others := func() {
		t.Helper()
		l, err := d.Newest()
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range w.M[1:] {
			if err := m.Disk.Take([]contract.Signed{l}); err != nil || m.Disk.List().N != l.List {
				t.Fatalf("another machine did not take list %d: %v", l.List, err)
			}
		}
	}
	code := signing.NewCode()
	key0, err := code.Keys(signtest.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	last, err := d.Newest()
	if err != nil {
		t.Fatal(err)
	}
	next, err := w.Code.SignNext(signtest.Workspace, last, 1798600000000, func(l *contract.MachineList) { l.Recovery = key0.Public() })
	if err == nil {
		next, err = key0.Cosign(signtest.Workspace, next)
	}
	if err = errors.Join(err, d.Take([]contract.Signed{next})); err != nil {
		t.Fatal(err)
	}
	others()
	oldCode, before := code.Text(), d.List()

	a, out := yesTyped(t, w, "2", signing.NewCode().Text(), oldCode, "short", "short", "four words are good", "four words are good")
	if err := newYesKey(t.Context(), d, a, false); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out.String(), "This is not the recovery code that counts now.") || strings.Contains(out.String(), oldCode) {
		t.Fatalf("%s", out)
	}
	others()
	key := a.Key()
	if key == nil || key.Kind != contract.YesPassword || d.List().N != before.N+1 || d.List().Recovery != before.Recovery {
		t.Fatalf("%+v", d.List())
	}

	// A wrong password changes nothing, and the new code that was shown counts for nothing.
	a, out = yesTyped(t, w, "", "1", "not the password", "")
	if err := newRecoveryCode(t.Context(), d, a, false); !errors.Is(err, yes.ErrClosed) || d.List().Recovery != before.Recovery || !strings.Contains(out.String(), "counts for nothing") {
		t.Fatalf("%v\n%s", err, out)
	}
	a, out = yesTyped(t, w, "", "1", "four words are good")
	if err := newRecoveryCode(t.Context(), d, a, false); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	others()
	if d.List().Recovery == before.Recovery || !strings.Contains(out.String(), "Keep both codes until this is with your hub") || !strings.Contains(out.String(), "Keep the old one until all your computers were on") {
		t.Fatalf("%s", out)
	}

	a, out = yesTyped(t, w, oldCode, "")
	if err := newYesKey(t.Context(), d, a, true); !errors.Is(err, yes.ErrClosed) || *a.Key() != *key {
		t.Fatalf("the old code still counts: %v\n%s", err, out)
	}
}

// A machine that was removed here and stands on the newest list all the same is left out of the list that the code signs too.
func TestTheCodeSignsWhileARemovedMachineIsStillListed(t *testing.T) {
	w := signtest.New(t, contract.KindComputer, contract.KindComputer, contract.KindComputer)
	d, gone := w.M[0].Disk, w.M[1].ID
	drop := func(l *contract.MachineList) {
		l.Machines = slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return m.ID == gone })
	}
	other := w.Next(2, func(l *contract.MachineList) { l.Machines[2].Name = "Desk" })
	if err := errors.Join(d.Add(w.Next(0, drop)), d.Take([]contract.Signed{other})); err != nil || len(d.StillListed()) != 1 {
		t.Fatalf("%v, %d still listed", err, len(d.StillListed()))
	}
	change := func(l *contract.MachineList) error { l.Machines[0].Name = "Air"; return nil }
	if err := signByCode(t.Context(), d, w.Code, change, nil); err != nil {
		t.Fatal(err)
	}
	if l := d.List(); l.N != 3 || l.Machines[0].Name != "Air" || len(d.StillListed()) != 0 {
		t.Errorf("list %d, %d still listed", l.N, len(d.StillListed()))
	}
}

func TestYesOnTheCommandLine(t *testing.T) {
	r := newRig(t, true)
	for _, args := range [][]string{{"yes", "now"}, {"yes", "--code", "--waiting"}, {"yes", "--new-key", "--new-code"}, {"yes", "--waiting", "--new-key"}, {"yes", "--password=x"}} {
		if code, out, errOut := r.run(t, "", args...); code != exitUsage || out != "" {
			t.Errorf("%v: %d %q %q", args, code, out, errOut)
		}
	}
	if code, _, errOut := r.run(t, "", "yes"); code != exitError || !strings.Contains(errOut, "on no list of machines yet") {
		t.Errorf("%d %q", code, errOut)
	}
	if _, err := os.Stat(signing.Dir(r.home + "/.lunafold/state")); err == nil {
		t.Error("it made keys for a computer that is on no list")
	}
}
