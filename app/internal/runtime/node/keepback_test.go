package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// write puts a file into the linked folder.
func (h *keepHome) write(rel, text string) {
	h.t.Helper()
	name := filepath.Join(h.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

// moves renames a folder, and tells the list as the file sync does.
func (h *keepHome) moves(st *keephere.Store, from, to string) {
	h.t.Helper()
	if err := os.Rename(filepath.Join(h.root, from), filepath.Join(h.root, to)); err != nil {
		h.t.Fatal(err)
	}
	for _, f := range st.List() {
		if f.Path == from {
			if _, err := st.Change(f.ID, from, func(f *keephere.Folder) { f.Path = to }); err != nil {
				h.t.Fatal(err)
			}
		}
	}
}

func lastLift(t *testing.T, s *fakes.Syncer) contract.Lift {
	t.Helper()
	l := s.Lifts()
	if len(l) == 0 {
		t.Fatal("nothing was lifted")
	}
	return l[len(l)-1]
}

// A click on a worktree is about its repository, and a part of a repository cannot be kept alone.
func TestKeepIsAboutAWholeRepository(t *testing.T) {
	h := newKeepHome(t, "api")
	h.write("api/src/a.txt", "a")
	h.write("api/.git/worktrees/fix/HEAD", "ref: refs/heads/fix\n")
	h.write("api-fix/.git", "gitdir: "+filepath.Join(h.root, "api", ".git", "worktrees", "fix")+"\n")
	n, _, st, _ := h.start()
	waitWelcomed(t, n)
	_, err := n.Keeps().Keep(t.Context(), "spc_1", "api/src")
	var e *contract.Error
	if !errors.As(err, &e) || e.Code != contract.CodeInvalidRequest || e.Details["field"] != "path" ||
		e.Message != "src belongs to the repository api, so it cannot stay on this computer alone." || len(st.List()) != 0 {
		t.Errorf("a part of a repository: %v, %q", err, state(st))
	}
	if a, err := n.Keeps().Keep(t.Context(), "spc_1", "api-fix"); err != nil || a.State != contract.KeepKept || state(st) != "api kept" || !h.marked("api") {
		t.Errorf("a worktree: %+v %v, %q", a, err, state(st))
	}
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "api-fix"); err != nil || len(st.List()) != 0 {
		t.Errorf("back at the worktree: %v, %q", err, state(st))
	}
}

// Only a folder that is here can be kept here. Where another computer keeps it, the answer says so.
func TestKeepAFolderThatIsNotHere(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.list = contract.KeptList{Rev: 1, Folders: []contract.KeptFolder{row("kep_a", "infra", "dev_other", "MacBook Air"), row("kep_b", "ml", "dev_other", "MacBook Air")}}
	h.projects = []contract.Project{{ProjectID: "prj_1", SpaceID: "spc_1", Root: "coming", Name: "coming", State: contract.ProjectPresent}}
	n, _, st, _ := h.start()
	waitWelcomed(t, n)
	was := state(st)
	for at, want := range map[string]string{"infra": statustext.StaysOn("MacBook Air"), "coming": "There is no project coming in " + filepath.Base(h.root) + "."} {
		if _, err := n.Keeps().Keep(t.Context(), "spc_1", at); !contract.IsCode(err, contract.CodeNotFound) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", at, err)
		}
	}
	if state(st) != was {
		t.Errorf("list %q, was %q", state(st), was)
	}
	if a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil || a.State != contract.KeepKept { // its copy here is one's own to keep
		t.Errorf("a copy that is here: %+v %v", a, err)
	}
}

// From the hub's yes on the rest follows by itself: the person hears yes, a restart goes on, and nobody is asked twice.
func TestSyncAgainGoesOnByItself(t *testing.T) {
	h := newKeepHome(t, "ml")
	var stuck atomic.Bool
	stuck.Store(true)
	h.setup = func(p *parts) {
		p.syncer.Folders.KnownPaths = map[string]bool{"ml": true}
		p.syncer.Folders.Lifting = func(context.Context, contract.Lift) error {
			if stuck.Load() {
				return contract.NewError(contract.CodeUnavailable, "the line is slow")
			}
			return nil
		}
	}
	n, p, st, stop := h.start()
	waitWelcomed(t, n)
	if _, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil {
		t.Fatal(err)
	}
	n.Keeps().Wait = 500 * time.Millisecond
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "ml"); err != nil {
		t.Fatalf("the hub said yes: %v", err)
	}
	f := st.List()[0]
	if f.By == nil || f.By.DeviceID != n.DeviceID() || f.HubPath != "ml" || !n.Keeps().Goes(f) || !h.marked("ml") {
		t.Errorf("entry %+v", f)
	}
	if got := Stays(contract.LocalSpace{SpaceID: "spc_1", Path: h.root, Kept: st}, "ml"); got != statustext.StaysHere {
		t.Errorf("a job for another machine reads %q", got)
	}
	if !lastLift(t, p.syncer).Own {
		t.Error("this very click opened it: what is gone here is its owner's delete")
	}
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "ml"); err != nil || h.asks("DELETE") != 1 {
		t.Errorf("the same click again: %v, %d questions", err, h.asks("DELETE"))
	}
	_ = stop()

	stuck.Store(false)
	n, p, st, _ = h.start()
	waitWelcomed(t, n)
	eventually(t, "the next start ends it", func() bool { return len(st.List()) == 0 && !h.marked("ml") })
	if l := lastLift(t, p.syncer); l.Own || l.HubPath != "ml" || h.asks("DELETE") != 1 {
		t.Errorf("others can have worked there since: %+v, %d questions", l, h.asks("DELETE"))
	}
}

// Another folder that takes hours on its way back holds up neither the hub's answer nor the person.
func TestSyncAgainBesideALongOne(t *testing.T) {
	h := newKeepHome(t, "big", "ml")
	free := make(chan struct{})
	h.setup = func(p *parts) {
		p.syncer.Folders.KnownPaths = map[string]bool{"big": true, "ml": true}
		p.syncer.Folders.Lifting = func(ctx context.Context, l contract.Lift) error {
			if l.Path == "big" {
				select {
				case <-free:
				case <-ctx.Done():
				}
			}
			return ctx.Err()
		}
	}
	n, _, st, _ := h.start()
	waitWelcomed(t, n)
	for _, at := range []string{"big", "ml"} {
		if _, err := n.Keeps().Keep(t.Context(), "spc_1", at); err != nil {
			t.Fatal(err)
		}
	}
	n.Keeps().Wait = 300 * time.Millisecond
	for _, at := range []string{"big", "ml"} {
		if err := n.Keeps().SyncAgain(t.Context(), "spc_1", at); err != nil {
			t.Errorf("%s: %v", at, err)
		}
	}
	if got := state(st); got != "big kept closed big by this computer, ml kept closed ml by this computer" {
		t.Errorf("list %q", got)
	}
	close(free)
	eventually(t, "both are back", func() bool { return len(st.List()) == 0 })
}

// A click that waits for a long download of another project can be taken back at once: nobody waits for the hub.
func TestSyncAgainWhileAClickWaits(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.wait, h.again = 5*time.Second, 5*time.Minute // of which a round lasts the longer one
	h.setup = func(p *parts) {
		p.syncer.Folders.KnownPaths = map[string]bool{"ml": true}
		p.syncer.Folders.Settling = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	}
	n, _, st, _ := h.start()
	waitWelcomed(t, n)
	if a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil || a != (contract.KeepAnswer{State: contract.KeepStopping}) {
		t.Fatalf("%+v %v", a, err)
	}
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "ml"); err != nil || len(st.List()) != 0 || h.marked("ml") || h.asks("PUT") != 0 {
		t.Errorf("%v, %q, %d questions", err, state(st), h.asks("PUT"))
	}
}

// Another computer opened the project long ago, or this one was killed right after the hub's yes: what is missing here is no delete.
func TestSyncAgainOfAProjectThatIsOpen(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.setup = knows("ml")
	var before []byte
	h.answers = nil
	n, p, st, stop := h.start()
	waitWelcomed(t, n)
	if _, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil {
		t.Fatal(err)
	}
	before, _ = os.ReadFile(filepath.Join(h.dir, keephere.FileName))
	if err := p.router.Push(&contract.FolderKeptMsg{KeptList: contract.KeptList{Rev: 9, Folders: []contract.KeptFolder{}}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the hub has it open", func() bool { return state(st) == "ml kept" })
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "ml"); err != nil || len(st.List()) != 0 {
		t.Fatalf("%v, %q", err, state(st))
	}
	if l := lastLift(t, p.syncer); l.Own || h.asks("DELETE") != 0 {
		t.Errorf("%+v, %d questions", l, h.asks("DELETE"))
	}
	_ = stop()

	// The kill: the list is as it was before the answer, and the router has no row any more.
	if err := os.WriteFile(filepath.Join(h.dir, keephere.FileName), before, 0o600); err != nil {
		t.Fatal(err)
	}
	h.set(func() { h.list = contract.KeptList{Rev: 10} })
	n, p, st, _ = h.start()
	waitWelcomed(t, n)
	if got := state(st); got != "ml kept" {
		t.Errorf("after the kill: %q", got)
	}
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "ml"); err != nil || len(st.List()) != 0 || lastLift(t, p.syncer).Own {
		t.Errorf("%v, %q, %+v", err, state(st), lastLift(t, p.syncer))
	}
}

// A folder that moved keeps its old names. "Sync again" at one of them is about that name alone, and only the one that the hub has closed is asked for.
func TestSyncAgainAtAnOlderName(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.setup = knows("ml")
	n, p, st, _ := h.start()
	waitWelcomed(t, n)
	if _, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil {
		t.Fatal(err)
	}
	h.moves(st, "ml", "second")
	h.moves(st, "second", "third")
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "second"); err != nil {
		t.Fatal(err)
	}
	if f := st.List(); len(f) != 1 || f[0].Path != "third" || f[0].HubPath != "ml" || !slices.Equal(f[0].Was, []string{"ml"}) || h.asks("DELETE") != 0 {
		t.Errorf("list %+v, %d questions", f, h.asks("DELETE"))
	}
	if l := lastLift(t, p.syncer); l.Path != "second" || l.HubPath != "" || l.Own || l.Still("third/a") != true || l.Still("second/a") {
		t.Errorf("lift %+v", l)
	}
	// Another computer opens it: the name that the hub had stays a place of the folder here.
	if err := p.router.Push(&contract.FolderKeptMsg{KeptList: contract.KeptList{Rev: 9, Folders: []contract.KeptFolder{}}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the hub has it open", func() bool { f := st.List(); return f[0].HubPath == "" })
	if _, kept := st.At("spc_1", h.root, "ml/a.txt"); !kept || !slices.Equal(st.List()[0].Was, []string{"ml"}) {
		t.Errorf("the old name is forgotten: %+v", st.List())
	}
}

// The folder that moved syncs again: a new one that stands at its old name was never named, so it stays here.
func TestSyncAgainLeavesANewFolderAtTheOldName(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.setup = knows("ml")
	n, p, st, _ := h.start()
	waitWelcomed(t, n)
	if _, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil {
		t.Fatal(err)
	}
	h.moves(st, "ml", "better")
	h.write("ml/diary.txt", "new")
	if a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil || a.State != contract.KeepKept || len(st.List()) != 1 { // it stays here already
		t.Errorf("%+v %v, %q", a, err, state(st))
	}
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "better"); err != nil || state(st) != "ml kept" {
		t.Errorf("%v, %q", err, state(st))
	}
	if l := lastLift(t, p.syncer); l.Path != "better" || l.HubPath != "ml" || !l.Own || len(l.Was) != 0 || !l.Still("ml/diary.txt") {
		t.Errorf("lift %+v", l)
	}
}

// Each agent forgets what of the folder's memory is gone, before the rule goes; one that cannot holds the folder back.
func TestEachAgentHearsBeforeAFolderSyncsAgain(t *testing.T) {
	h := newKeepHome(t, "ml")
	var agent *fakes.AgentState
	h.setup = func(p *parts) {
		agent = p.agent
		p.syncer.Folders.Lifting = func(context.Context, contract.Lift) error {
			if !slices.ContainsFunc(agent.Calls(), func(c fakes.AgentCall) bool { return c.Method == "Opens" && c.SessionID == "ml" }) {
				t.Error("the folder syncs again before the agent heard of it")
			}
			return nil
		}
	}
	n, _, st, _ := h.start()
	waitWelcomed(t, n)
	if _, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil {
		t.Fatal(err)
	}
	if err := n.Keeps().SyncAgain(t.Context(), "spc_1", "ml"); err != nil || len(st.List()) != 0 {
		t.Errorf("%v, %q", err, state(st))
	}
}

// A click from before the start, with a change that waits for its owner's yes: the reports of the file sync do not name it any more,
// the click finds it all the same, and the hub is not asked.
func TestAReviewHoldsUpAClickFromBefore(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.setup, h.review = knows("ml"), true
	st, err := keephere.Open(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	f, err := st.Keep(h.root, keephere.Folder{SpaceID: "spc_1", Path: "ml", HubPath: "ml", Since: 1, State: contract.KeepStopping})
	if err != nil {
		t.Fatal(err)
	}
	n, _, st, _ := h.start()
	eventually(t, "the reason stands in the list", func() bool { return n.Keeps().Why(f.ID) == KeepWhy{Reason: contract.KeepReasonReview} })
	if h.asks("PUT") != 0 || state(st) != "ml stopping closed ml" {
		t.Errorf("%d questions, %q", h.asks("PUT"), state(st))
	}
	if a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil || a != (contract.KeepAnswer{State: contract.KeepStopping, Reason: contract.KeepReasonReview}) {
		t.Errorf("the same click again: %+v %v", a, err)
	}
}

// A server that is still being added has no files: it stands in no line, and is no other machine.
func TestAServerThatNeverCame(t *testing.T) {
	h := newKeepHome(t, "ml")
	h.setup, h.adding = knows("ml"), true
	n, _, _, _ := h.start()
	waitWelcomed(t, n)
	eventually(t, "the devices are known", func() bool { return n.DeviceName("dev_server") == "gpu-box" })
	if s := n.Keeps().Servers(); len(s) != 0 {
		t.Errorf("servers %q", s)
	}
	if a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml"); err != nil || a != (contract.KeepAnswer{State: contract.KeepKept, HubCopy: true}) {
		t.Errorf("%+v %v", a, err)
	}
	// It comes, of which the hub says nothing: its copy stays there, and the answer has to say so.
	h.mu.Lock()
	h.adding = false
	h.mu.Unlock()
	eventually(t, "the answer knows the server", func() bool {
		a, err := n.Keeps().Keep(t.Context(), "spc_1", "ml")
		return err == nil && a.Others
	})
}

// This computer was taken away with --purge and set up again, so it has another id. The folder that it kept comes back with its own mark
// after the router's list: it is its owner's again, and stays private when another computer says "Sync again". On a server nobody
// clicks: there it goes with the list, whatever its mark says.
func TestAFolderComesBackToAComputerThatWasSetUpAgain(t *testing.T) {
	for _, role := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(role), func(t *testing.T) {
			h := newKeepHome(t)
			h.role = role
			h.list = contract.KeptList{Rev: 5, Folders: []contract.KeptFolder{row("kep_a", "ml", "dev_before", "MacBook Air")}}
			n, p, st, _ := h.start()
			waitWelcomed(t, n)
			if got := state(st); got != "ml kept closed ml by MacBook Air" {
				t.Fatalf("list %q", got)
			}
			h.write("ml/.git/HEAD", "ref: refs/heads/main\n")
			h.write("ml/.git/"+keephere.GitMark, "kep_a\n")
			if _, err := st.Found("spc_1", h.root, []string{"ml"}); err != nil {
				t.Fatal(err)
			}
			if role == contract.DeviceLaptop {
				eventually(t, "it is its owner's again", func() bool { return state(st) == "ml kept closed ml" })
			}
			if err := p.router.Push(&contract.FolderKeptMsg{KeptList: contract.KeptList{Rev: 9, Folders: []contract.KeptFolder{}}}); err != nil {
				t.Fatal(err)
			}
			if role == contract.DeviceMachine {
				eventually(t, "it syncs again", func() bool { return state(st) == "" && !h.marked("ml") })
				return
			}
			eventually(t, "the list was heard", func() bool { return state(st) == "ml kept" })
			time.Sleep(5 * h.again)
			if got := state(st); got != "ml kept" || !h.marked("ml") || slices.Contains(p.syncer.KeepCalls(), "lift ml") {
				t.Errorf("list %q, marked %v, %q: nobody said Sync again for it here", got, h.marked("ml"), p.syncer.KeepCalls())
			}
		})
	}
}
