package cli

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	started "github.com/hazemdawahi/lunafold/app/internal/runtime/asked"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// trust.md §12: `lunafold yes` asks for the .env values that a job of this computer waits for. A no is for good, for that job.
func TestYesAsksForTheValuesOfAJob(t *testing.T) {
	const words = "four words are good"
	r := newRig(t, true)
	h := newJobsHub(t, r)
	state := config.PathsIn(filepath.Join(r.home, ".lunafold")).StateDir
	h.w.M[0].Dir, h.w.M[0].Disk = state, signing.Open(state)
	aPassword(t, h.w, words)
	d := h.w.M[0].Disk
	r.startDaemon(t)
	projectIn(t, r, "shop", "src")
	start := func(args ...string) string {
		t.Helper()
		if code, out, errOut := r.run(t, "", append([]string{"run"}, args...)...); code != 0 {
			t.Fatalf("%q: %d %s%s", args, code, out, errOut)
		}
		sent := h.sent()
		return sent[len(sent)-1].id
	}
	start("my pc", "--", "true")
	start("gpu-box", "--without-env", "--", "true")
	if got := started.List(state); len(got) != 0 {
		t.Fatalf("a computer, and a job without values, wait for no yes: %+v", got)
	}
	e, _, _ := r.env("")
	e.Now = time.Now // as Run does
	ask := func(lines ...string) (bool, string) {
		t.Helper()
		a, screen := theYesOf(t, h.w, d, lines...)
		did, err := askValues(t.Context(), &e, d, a)
		if err != nil {
			t.Fatalf("%v\n%s", err, screen)
		}
		return did, screen.String()
	}
	waits := func(id string) {
		h.set(func() {
			h.list = append(h.list, contract.JobView{DeviceID: h.box, JobRef: contract.JobRef{JobID: id, Name: "npm test", SpaceID: r.spaceID, Cwd: "shop/src", Waits: "env"}})
		})
	}
	shop := contract.ValuesProject{SpaceID: r.spaceID, Root: "shop"}

	first := start("gpu-box", "--", "npm", "test")
	if got := started.List(state); len(got) != 1 || got[0].JobID != first || got[0].DeviceID != h.box || got[0].Project != shop {
		t.Fatalf("the note of the start: %+v", got)
	}
	if did, screen := ask(); did {
		t.Fatalf("it does not wait yet\n%s", screen)
	}
	waits(first)
	if code, out, errOut := r.run(t, "", "jobs"); code != 0 || !strings.Contains(out, first) {
		t.Fatalf("jobs: %d %s%s", code, out, errOut)
	}
	if got := started.List(state); len(got) != 1 { // the list takes away only its own note of this start
		t.Fatalf("after a look at the list: %+v", got)
	}
	did, screen := ask("2")
	if !did || !strings.Contains(screen, "Let gpu-box use the .env values of shop?") || !strings.Contains(screen, "waits on gpu-box for them.") || !strings.Contains(screen, "lunafold jobs stop "+first) {
		t.Fatalf("the question: %v\n%s", did, screen)
	}
	if did, screen := ask(); did || len(started.List(state)) != 0 || len(d.List().Machines[2].Values.Only) != 0 {
		t.Fatalf("asked again after a no\n%s", screen)
	}
	// Another job of the same project is another question, and two of them are one.
	waits(start("gpu-box", "--", "npm", "test"))
	waits(start("gpu-box", "--", "npm", "run", "build"))
	did, screen = ask("1", words)
	if !did || strings.Count(screen, "Let gpu-box use") != 1 || !slices.Equal(d.List().Machines[2].Values.Only, []contract.ValuesProject{shop}) {
		t.Fatalf("after the yes: %v, %+v\n%s", did, d.List().Machines[2].Values, screen)
	}
	if did, _ := ask(); did || len(started.List(state)) != 0 {
		t.Fatalf("it may use them: %+v", started.List(state))
	}
}

type waitingBackend struct {
	control.Backend
	all []contract.WaitingYes
}

func (b *waitingBackend) Status(context.Context) contract.DaemonStatus {
	return contract.DaemonStatus{Yes: b.all}
}

// The kind of the oldest comes first, each kind once, and one that fails keeps no other from being asked.
func TestYesAsksTheOldestFirst(t *testing.T) {
	r, w := valuesRig(t, contract.KindComputer)
	l, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
	if err != nil {
		t.Fatal(err)
	}
	be := &waitingBackend{all: []contract.WaitingYes{{Kind: contract.WaitsNews}, {Kind: contract.WaitsHere}, {Kind: contract.WaitsJoin}, {Kind: contract.WaitsHere}, {Kind: "later"}}}
	go func() { _ = (&control.Server{Backend: be}).Serve(t.Context(), l) }()
	var order []contract.WaitingKind
	was, broken := yesSources, errors.New("broken")
	t.Cleanup(func() { yesSources = was })
	yesSources = map[contract.WaitingKind]func(context.Context, *Env, *signing.Disk, *yes.Asker) (bool, error){}
	for kind := range was {
		yesSources[kind] = func(context.Context, *Env, *signing.Disk, *yes.Asker) (bool, error) {
			order = append(order, kind)
			if kind == contract.WaitsHere {
				return false, broken
			}
			return kind == contract.WaitsJoin, nil
		}
	}
	a, _ := theYesOf(t, w, w.M[0].Disk)
	e, _, _ := r.env("")
	asked, err := e.askAll(t.Context(), w.M[0].Disk, a)
	if !asked || !errors.Is(err, broken) || len(order) != len(was) || !slices.Equal(order[:2], []contract.WaitingKind{contract.WaitsHere, contract.WaitsJoin}) {
		t.Fatalf("%v %v, order %q", asked, err, order)
	}
}

// The words name the icon only while it runs, on a screen that the person looks at.
func TestHasIcon(t *testing.T) {
	r := newRig(t, true)
	e, _, _ := r.env("")
	if e.hasIcon() {
		t.Fatal("no icon ran yet")
	}
	end, _ := e.holdIcon()
	if got := e.hasIcon(); got != yes.HasScreen(e.getenv) {
		t.Errorf("it runs, and hasIcon says %v", got)
	}
	ssh := e
	ssh.Environ = append(slices.Clone(e.Environ), "SSH_CONNECTION=x")
	if ssh.hasIcon() {
		t.Error("over SSH nobody can click it")
	}
	end()
	if e.hasIcon() {
		t.Error("it ended")
	}
}

func TestWhereHeld(t *testing.T) {
	r := newRig(t, true)
	e, _, _ := r.env("")
	held := func(place string, count int64, folders ...string) contract.HeldDeletes {
		return contract.HeldDeletes{Text: contract.HeldDeletesText{SpaceID: r.spaceID}, Place: place, Folders: folders, FolderCount: count}
	}
	for _, c := range []struct {
		h    contract.HeldDeletes
		want string
	}{
		{held("photos", 0), "photos in ~/work"},
		{held("", 2, "music", "photos"), "music and photos in ~/work"},
		{held("", 5, "music", "photos"), "music, photos and 3 more folders in ~/work"},
		{held("", 0), "~/work"}, // files of the folder itself, or a daemon of before
	} {
		if got := e.whereHeld(c.h); filepath.ToSlash(got) != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}
