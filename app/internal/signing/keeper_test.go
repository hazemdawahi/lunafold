package signing_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// answers is POST /v1/trust/token: each request takes the next one, the last one stays.
type answers struct {
	mu   sync.Mutex
	errs []error
	got  []time.Time
	from []int64
}

func (a *answers) TrustToken(_ context.Context, s contract.Signed) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.got, a.from = append(a.got, time.Now()), append(a.from, s.List)
	err := a.errs[0]
	if len(a.errs) > 1 {
		a.errs = a.errs[1:]
	}
	if err != nil {
		return "", err
	}
	return "lfd_new", nil
}

func keeper(m *signtest.Machine, api signing.TokenAPI) (*signing.Keeper, *[]string, *[][2]int64) {
	saved, changed := &[]string{}, &[][2]int64{}
	k := &signing.Keeper{Disk: m.Disk, Tokens: api, Host: "h", Clock: contract.SystemClock, Log: slog.New(slog.DiscardHandler),
		Save:    func(_ context.Context, t string) error { *saved = append(*saved, t); return nil },
		Changed: func(before, after contract.MachineList) { *changed = append(*changed, [2]int64{before.N, after.N}) }}
	k.Start()
	return k, saved, changed
}

func notOnList(lists ...contract.Signed) error {
	e := contract.NewError(contract.CodeUnauthorized, "no token for this key")
	e.Details = map[string]any{"reason": "not_on_list", "lists": lists}
	return e
}

// A refused token is replaced by the day key. Until the hub gives one it is asked again every hour, and nothing is lost.
func TestARefusedTokenIsAskedForAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := signtest.New(t, computer, server)
		// A hub that knows this machine no more, one that is away, one that names lists which are none, then the real one.
		api := &answers{errs: []error{notOnList(), errors.New("unreachable"), notOnList(contract.Signed{Text: "x"}), nil}}
		k, saved, changed := keeper(w.M[1], api)
		if !k.Unauthorized(t.Context()) || len(*saved) != 1 || (*saved)[0] != "lfd_new" || len(*changed) != 0 {
			t.Fatalf("saved %v, changed %v", *saved, *changed)
		}
		var waits []time.Duration
		for i := range api.got[1:] {
			waits = append(waits, api.got[i+1].Sub(api.got[i]))
		}
		if len(waits) != 3 || waits[0] != time.Hour || waits[1] != 30*time.Second || waits[2] != time.Hour {
			t.Errorf("it waited %v", waits)
		}
		if _, err := os.Stat(filepath.Join(w.M[1].Dir, "trust", "key")); err != nil || w.M[1].Removed() || w.M[1].Me() == "" {
			t.Errorf("a word of the hub took something away: %v", err)
		}
		if words := w.M[1].Words(); words != "" {
			t.Errorf("with a token it still says %q", words)
		}
		// A token that is refused at once again does not make it ask without a pause.
		at := time.Now()
		if !k.Unauthorized(t.Context()) || time.Since(at) < 30*time.Second {
			t.Errorf("asked again after %v", time.Since(at))
		}
	})
}

// silentHub is a hub that takes no list until it is well.
type silentHub struct {
	mu   sync.Mutex
	at   []time.Time
	well bool
	has  []contract.Signed
}

func (h *silentHub) Lists(context.Context, int64) ([]contract.Signed, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.has), false, nil
}

// asked is when it was asked to take a list, and how many it has.
func (h *silentHub) asked() (at []time.Time, has int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.at), len(h.has)
}

func (h *silentHub) getsWell() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.well = true
}

func (h *silentHub) PutList(_ context.Context, l contract.Signed) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.at = append(h.at, time.Now())
	if !h.well {
		return contract.NewError(contract.CodeUnavailable, "not now")
	}
	h.has = append(h.has, l)
	return nil
}

// A list that the hub did not take goes again by itself on a connection that stays open, with a growing wait, also when another
// program of this computer made it: a removal waits for no next connection.
func TestAListThatTheHubDidNotTakeGoesAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := signtest.New(t, computer, computer)
		first, err := w.M[0].Newest()
		if err != nil {
			t.Fatal(err)
		}
		hub := &silentHub{has: []contract.Signed{first}}
		w.M[0].Hub = hub
		k, _, _ := keeper(w.M[0], &answers{errs: []error{nil}})
		ctx, stop := context.WithCancel(t.Context())
		go k.Hand(ctx)
		time.Sleep(time.Hour)
		synctest.Wait()
		if at, _ := hub.asked(); len(at) != 0 {
			t.Fatal("it sent what the hub has")
		}
		began := time.Now()
		if err := signing.Open(w.M[0].Dir).Add(w.Next(0, func(l *contract.MachineList) { l.Machines = l.Machines[:1] })); err != nil { // `lunafold remove`
			t.Fatal(err)
		}
		time.Sleep(20 * time.Minute)
		synctest.Wait()
		if at, _ := hub.asked(); len(at) < 5 || len(at) > 7 || at[0].Sub(began) > 30*time.Second || at[2].Sub(at[1]) != 2*at[1].Sub(at[0]) {
			t.Errorf("it asked at %v", at)
		}
		hub.getsWell()
		time.Sleep(time.Hour)
		synctest.Wait()
		before, has := hub.asked()
		if w.M[0].Unsent() || has != 2 {
			t.Errorf("the hub is well, and has %d lists", has)
		}
		time.Sleep(3 * time.Hour)
		synctest.Wait()
		if at, _ := hub.asked(); len(at) != len(before) {
			t.Error("it sent the list once more")
		}
		stop()
		synctest.Wait()
	})
}

// A copy counts only while its lists are those that came with the disk.
func TestAMarkOfACopy(t *testing.T) {
	w := signtest.New(t, computer, server)
	d := w.M[0].Disk
	if d.CopyOf().ID != "" {
		t.Fatal("a copy from the start")
	}
	if err := d.SetCopy(true); err != nil || d.CopyOf().ID != w.M[0].ID || d.CopyOf().Name != "computer-1" {
		t.Fatalf("%v, a copy of %+v", err, d.CopyOf())
	}
	if err := errors.Join(d.SetCopy(false), d.SetCopy(false)); err != nil || d.CopyOf().ID != "" {
		t.Errorf("%v, still a copy", err)
	}
	if err := signing.Open(t.TempDir()).SetCopy(true); err != nil { // without a list it is nobody's
		t.Error(err)
	}
	if err := os.WriteFile(filepath.Join(w.M[0].Dir, "trust", "copy"), []byte("dev_01kdq000000000000000009999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d.CopyOf().ID != "" {
		t.Error("the mark of another one counts")
	}
}

func says(t *testing.T, d *signing.Disk, start string) {
	t.Helper()
	if words := d.Words(); !strings.HasPrefix(words, start) {
		t.Errorf("a person reads %q", words)
	}
}

// Only a signed list that follows its own ends a machine, also when the hub gives it in parts.
func TestARemovedMachineHearsItInTheRefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := signtest.New(t, computer, computer, server)
		h := withHub(w)
		yes := func(_ context.Context, text string) (contract.Signed, error) {
			return w.Sign(0, contract.PurposeList, text)
		}
		for _, change := range []func(*contract.MachineList){func(l *contract.MachineList) { l.Machines[1].Name = "other" }, remove(w.M[2].ID)} {
			if err := w.M[0].Change(t.Context(), func(l *contract.MachineList) error { change(l); return nil }, yes); err != nil {
				t.Fatal(err)
			}
		}
		api := &answers{errs: []error{notOnList(h.lists[1]), notOnList(h.lists[2])}}
		k, saved, changed := keeper(w.M[2], api)
		at := time.Now()
		if k.Unauthorized(t.Context()) || len(*saved) != 0 || !w.M[2].Removed() || time.Since(at) != 0 {
			t.Fatalf("removed %v after %v", w.M[2].Removed(), time.Since(at))
		}
		if len(*changed) != 2 || (*changed)[1] != [2]int64{2, 3} || api.from[1] != 2 {
			t.Errorf("changed %v, asked from %v", *changed, api.from)
		}
		if _, err := os.Stat(filepath.Join(w.M[2].Dir, "trust", "key")); err == nil {
			t.Error("the key of a removed machine is still there")
		}
		says(t, w.M[2].Disk, "This server was removed on "+w.M[0].List().Machines[0].Name+". Its files stay on it.")
		if k.Unauthorized(t.Context()) || len(api.got) != 2 {
			t.Error("a removed machine asks for a token")
		}
	})
}

// A stop ends the waiting.
func TestAskingForATokenEndsWithTheProgram(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k, _, _ := keeper(signtest.New(t, computer).M[0], &answers{errs: []error{notOnList()}})
		ctx, stop := context.WithTimeout(t.Context(), 90*time.Minute)
		defer stop()
		if at := time.Now(); k.Unauthorized(ctx) || time.Since(at) != 90*time.Minute {
			t.Errorf("ended after %v", time.Since(at))
		}
		says(t, k.Disk, "Your cloud copy does not know this computer any more. Your files stay here.")
	})
}

// The program hears of each other list on its disk once: those that it asked for, and those that another program of this
// computer took. A file that cannot be read is none.
func TestTheProgramHearsOfEveryNewList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := signtest.New(t, computer, computer)
		withHub(w)
		k, _, changed := keeper(w.M[1], nil)
		ask := func() { k.Ask(t.Context()); k.Ask(t.Context()); synctest.Wait() }
		ask()
		if len(*changed) != 0 {
			t.Fatalf("changed %v", *changed)
		}
		yes := func(_ context.Context, text string) (contract.Signed, error) {
			return w.Sign(0, contract.PurposeList, text)
		}
		rename := func(name string) {
			if err := w.M[0].Change(t.Context(), func(l *contract.MachineList) error { l.Machines[1].Name = name; return nil }, yes); err != nil {
				t.Fatal(err)
			}
		}
		rename("a")
		ask()
		rename("b")
		cli := signing.Open(w.M[1].Dir)
		cli.Hub = w.M[1].Hub
		if err := cli.Fresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		ask()
		if len(*changed) != 2 || (*changed)[0] != [2]int64{1, 2} || (*changed)[1] != [2]int64{2, 3} {
			t.Errorf("changed %v", *changed)
		}
		if err := os.WriteFile(filepath.Join(w.M[1].Dir, "trust", "lists.json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		ask()
		if len(*changed) != 2 {
			t.Errorf("a broken file is another list: %v", (*changed)[2])
		}
	})
}

// The hub shows another list under the number that is here (trust.md §11.5): this machine keeps its own and says it.
func TestAnotherListUnderTheSameNumberIsSeen(t *testing.T) {
	w := signtest.New(t, computer, computer)
	h := withHub(w)
	other := w.Next(0, func(l *contract.MachineList) { l.Machines[1].Name = "theirs" })
	w.Change(0, func(l *contract.MachineList) { l.Machines[1].Name = "mine" })
	h.lists = append(h.lists, other)
	err := w.M[0].Fresh(t.Context())
	want(t, "another one with the same number", err, signing.ErrTwoLists)
	want(t, "what the program knows", w.M[0].Problem(), signing.ErrTwoLists)
	says(t, w.M[0].Disk, "Your cloud account has another list of machines than this computer")
	if l := w.M[0].List(); l.N != 2 || l.Machines[1].Name != "mine" {
		t.Errorf("it took the other one: %+v", l)
	}
}

// A hub that somebody set up anew has another first list. A machine with the first list alone sees that too, and keeps its own.
func TestAnotherFirstListIsSeen(t *testing.T) {
	w, other := signtest.New(t, computer), signtest.New(t, computer)
	theirs, _ := other.M[0].Newest()
	withHub(w).lists = []contract.Signed{theirs}
	mine := w.M[0].List()
	if err := w.M[0].Fresh(t.Context()); err == nil {
		t.Error("it did not see that the hub has another list")
	}
	if now := w.M[0].List(); w.M[0].Me() == "" || now.Recovery != mine.Recovery {
		t.Errorf("it follows the other one: %+v", now)
	}
}
