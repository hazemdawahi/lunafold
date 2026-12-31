package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

func keepRig(t *testing.T) (r *rig, kept func() []keephere.Folder) {
	r = newRig(t, true)
	for _, p := range []string{"ml", "shop/site", "blog/site"} {
		if err := os.MkdirAll(filepath.Join(r.home, "work", filepath.FromSlash(p), ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	answer := func(v any) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(v) }
	}
	r.router.Handle("GET /v1/projects", answer(contract.ProjectsResponse{Projects: []contract.Project{{ProjectID: "prj_1", SpaceID: r.spaceID,
		Root: "ml", Name: "ml", Kind: contract.ProjectRepository, State: contract.ProjectPresent}}}))
	r.router.Handle("GET /v1/values", answer(contract.ValuesView{}))
	r.router.Handle("GET /v1/data", answer(contract.DataView{}))
	return r, func() []keephere.Folder {
		st, err := keephere.Open(filepath.Join(r.home, ".lunafold"))
		if err != nil {
			t.Fatal(err)
		}
		return st.List()
	}
}

func TestKeepHereBeforeTheDaemon(t *testing.T) {
	r, kept := keepRig(t)
	if code, _, errOut := r.run(t, "", "projects", "--keep-here", "site"); code != exitError || !strings.Contains(errOut, "2 projects are called site. Name one by its path: ") ||
		!strings.Contains(errOut, "blog/site") || !strings.Contains(errOut, "shop/site") {
		t.Errorf("two of one name: %d %q", code, errOut)
	}
	if code, _, errOut := r.run(t, "", "projects", "--keep-here", "nothing"); code != exitError || !strings.Contains(errOut, "There is no project nothing in ") {
		t.Errorf("no such project: %d %q", code, errOut)
	}
	if len(kept()) != 0 {
		t.Fatalf("kept %+v", kept())
	}
	code, out, errOut := r.run(t, "", "projects", "--keep-here", "shop/site")
	if code != 0 || out != "Nothing of site goes up any more. The rest follows by itself.\n" {
		t.Errorf("by path: %d %q %q", code, out, errOut)
	}
	if code, _, errOut = r.run(t, "", "projects", "--keep-here", filepath.Join(r.home, "work", "blog", "site")); code != 0 {
		t.Errorf("by folder: %d %q", code, errOut)
	}
	if code, _, errOut := r.run(t, "", "projects", "--sync-again", "shop/site"); code != exitUsage || !strings.Contains(errOut, "terminal") {
		t.Errorf("without a terminal: %d %q", code, errOut)
	}
	if l := kept(); len(l) != 2 || l[0].State != contract.KeepStopping {
		t.Errorf("kept %+v", l)
	}
	for _, args := range [][]string{{"--keep-here"}, {"--keep-here", "ml", "--all"}, {"--keep-here", "ml", "--sync-again", "ml"}, {"--keep-here", "ml", "more"}} {
		if code, _, _ := r.run(t, "", append([]string{"projects"}, args...)...); code != exitUsage {
			t.Errorf("%q: %d", args, code)
		}
	}
}

func TestKeepHereAndBack(t *testing.T) {
	r, kept := keepRig(t)
	jobs := newJobsHub(t, r)
	const words = "four words are good"
	jobs.w.M[0].Dir = config.PathsIn(filepath.Join(r.home, ".lunafold")).StateDir
	jobs.w.M[0].Disk = signing.Open(jobs.w.M[0].Dir)
	jobs.w.Change(0, func(l *contract.MachineList) {
		l.Spaces = append(l.Spaces, contract.ListSpace{ID: r.spaceID, Name: "work"})
	})
	aPassword(t, jobs.w, words)
	r.syncer.Folders.KnownPaths = map[string]bool{"ml": true}
	no := true
	r.router.Handle("PUT /v1/ns/"+r.spaceID+"/keep/{id}", func(w http.ResponseWriter, _ *http.Request) {
		if no {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeInvalidState, Message: "no",
				Details: map[string]any{"state": "session", "deviceName": "gpu-box"}}})
			return
		}
		_ = json.NewEncoder(w).Encode(contract.KeepResponse{Rev: 1})
	})
	r.router.Handle("DELETE /v1/ns/"+r.spaceID+"/keep/{id}", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.KeepResponse{Rev: 2})
	})
	r.startDaemon(t)
	if code, _, errOut := r.run(t, "", "projects", "--keep-here", "ml"); code != exitError || errOut != "A session is working in ml on gpu-box. Stop it first.\n" || len(kept()) != 0 {
		t.Errorf("refused: %d %q %+v", code, errOut, kept())
	}
	no = false
	if code, out, errOut := r.run(t, "", "projects", "--keep-here", "ml"); code != 0 || out != "ml is on this computer only now. Your hub still has the old copy.\n" {
		t.Errorf("kept: %d %q %q", code, out, errOut)
	}
	if code, out, errOut := r.run(t, "", "projects"); code != 0 || !strings.Contains(out, "This computer only  just now  Your hub still has the old copy.\n") {
		t.Errorf("the list: %d\n%s%s", code, out, errOut)
	}
	t.Chdir(filepath.Join(r.home, "work", "ml"))
	for _, args := range [][]string{{"run", "my", "pc", "--", "true"}, {"values", "send"}} {
		if code, out, errOut := r.run(t, "", args...); code == 0 || !strings.Contains(out+errOut, "This project stays on this computer only.") {
			t.Errorf("%q: %d %q %q", args, code, out, errOut)
		}
	}
	if n := len(jobs.sent()); n != 0 {
		t.Errorf("%d starts reached the router", n)
	}
	// With a list no letter is a yes: it is the person's, with his password (trust.md §5.1).
	again := contract.HereAsk{Kind: contract.HereSyncAgain, SpaceID: r.spaceID, Path: "ml"}
	if said, err := hereYes(t, r, jobs.w, again, "2"); !errors.Is(err, yes.ErrNo) || !strings.Contains(said, "It goes to your hub and to all your machines.") || len(kept()) != 1 {
		t.Errorf("no: %v %q %+v", err, said, kept())
	}
	if said, err := hereYes(t, r, jobs.w, again, "1", words); err != nil || !strings.HasSuffix(said, "ml syncs again.\n") || len(kept()) != 0 {
		t.Errorf("yes: %v %q %+v", err, said, kept())
	}
}

// What a click is about (keep-here.md §1): setup lets go a choice that ends with exitUsage, as one that can never be.
func TestKeepHereIsAboutAWholeRepository(t *testing.T) {
	for _, on := range []bool{false, true} {
		r, kept := keepRig(t)
		work := filepath.Join(r.home, "work")
		for name, text := range map[string]string{"ml/src/a.txt": "a", "ml/.git/worktrees/fix/HEAD": "ref: refs/heads/fix\n",
			"ml-fix/.git": "gitdir: " + filepath.Join(work, "ml", ".git", "worktrees", "fix") + "\n"} {
			name = filepath.Join(work, filepath.FromSlash(name))
			if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(text), 0o644)); err != nil {
				t.Fatal(err)
			}
		}
		says := "Nothing of ml goes up any more. The rest follows by itself.\n"
		if on {
			for method, rev := range map[string]int64{"PUT": 1, "DELETE": 2} {
				r.router.Handle(method+" /v1/ns/"+r.spaceID+"/keep/{id}", func(w http.ResponseWriter, _ *http.Request) {
					_ = json.NewEncoder(w).Encode(contract.KeepResponse{Rev: rev})
				})
			}
			r.startDaemon(t)
			says = "ml is on this computer only now. Your hub still has the old copy.\n"
		}
		if code, out, errOut := r.run(t, "", "projects", "--keep-here", "ml/src"); code != exitUsage || out != "" || len(kept()) != 0 ||
			errOut != "src belongs to the repository ml, so it cannot stay on this computer alone.\n" {
			t.Errorf("a part, daemon %v: %d %q %q %+v", on, code, out, errOut, kept())
		}
		if code, out, errOut := r.run(t, "", "projects", "--keep-here", "ml-fix"); code != 0 || out != says || len(kept()) != 1 || kept()[0].Path != "ml" {
			t.Errorf("a worktree, daemon %v: %d %q %q %+v", on, code, out, errOut, kept())
		}
		if !on {
			continue
		}
		for _, a := range []string{"n", ""} {
			e, out, errOut := r.env(a+"\n", "projects", "--sync-again", "ml")
			e.Interactive = true
			if code := Run(context.Background(), e); code != 0 || !strings.Contains(out.String()+errOut.String(), "ml goes to your hub and to all your computers. Sync again? [y/N] ") || len(kept()) != 1 {
				t.Errorf("%q: %d %q %q", a, code, out, errOut)
			}
		}
		e, out, errOut := r.env("y\n", "projects", "--sync-again", "ml-fix")
		e.Interactive = true
		if code := Run(context.Background(), e); code != 0 || !strings.HasSuffix(out.String(), "ml syncs again.\n") || len(kept()) != 0 {
			t.Errorf("back at the worktree: %d %q %q %+v", code, out, errOut, kept())
		}
	}
}

// Another computer keeps a project that is not here: it cannot be kept here too, and "Sync again" is for all but that computer.
func TestKeepHereOfAnotherComputersProject(t *testing.T) {
	r, kept := keepRig(t)
	r.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Kept = &contract.KeptList{Rev: 1, Folders: []contract.KeptFolder{{ID: "kep_a", SpaceID: r.spaceID, Path: "infra", Name: "infra",
			DeviceID: "dev_o", DeviceName: "MacBook Air", Since: 1}}}
	})
	r.router.Handle("DELETE /v1/ns/"+r.spaceID+"/keep/{id}", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.KeepResponse{Rev: 2})
	})
	r.startDaemon(t)
	if code, _, errOut := r.run(t, "", "projects", "--keep-here", "infra"); code != exitError || errOut != "This project stays on MacBook Air only.\n" ||
		len(kept()) != 1 || kept()[0].By == nil {
		t.Errorf("%d %q %+v", code, errOut, kept())
	}
	if code, out, errOut := r.run(t, "", "projects"); code != 0 || !strings.Contains(strings.Join(strings.Fields(out), " "), " infra Only on MacBook Air not used yet Your hub still has the old copy.") {
		t.Errorf("the list: %d\n%s%s", code, out, errOut)
	}
	e, out, errOut := r.env("y\n", "projects", "--sync-again", "infra")
	e.Interactive = true
	if code := Run(context.Background(), e); code != 0 || !strings.HasSuffix(out.String(), "infra syncs again.\n") ||
		!strings.Contains(out.String()+errOut.String(), "infra goes to your hub and to all your computers but MacBook Air. Sync again? [y/N] ") {
		t.Errorf("sync again: %q %q", out, errOut)
	}
}

// The table of projects: when each was used, by the hub or by its folder, and one line for each, whatever is to say of it.
func TestProjectsWithTheirPlaces(t *testing.T) {
	r := newRig(t, true)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *int64 { ms := now.Add(-d).UnixMilli(); return &ms }
	e, out, _ := r.env("", "projects")
	e.Now = func() time.Time { return now }
	hub := func(id string, used *int64) contract.Project {
		return contract.Project{ProjectID: id, SpaceID: "s", Root: id, Name: id, Kind: contract.ProjectRepository, State: contract.ProjectPresent, LastActivityAt: used}
	}
	here := func(p contract.LocalProject, used *int64) contract.LocalProject {
		p.SpaceID, p.Name, p.LastActivityAt = "s", p.Path, used
		return p
	}
	printProjects(&e, []contract.LocalSpace{{SpaceID: "s", Path: filepath.Join(e.Home, "dev")}},
		[]contract.Project{hub("written", nil), hub("talked", ago(2*time.Hour)), hub("old", ago(90*24*time.Hour))},
		[]contract.LocalProject{
			here(contract.LocalProject{Path: "written", Place: contract.PlaceAll, Servers: []string{"gpu-box"}}, ago(3*time.Minute)),
			here(contract.LocalProject{Path: "talked", Place: contract.PlaceHere, HubCopy: true}, ago(24*time.Hour)),
			here(contract.LocalProject{Path: "old", Place: contract.PlaceAll}, ago(80*24*time.Hour)),
			here(contract.LocalProject{Path: "waits", Place: contract.PlaceHere, Stopping: true, Reason: contract.KeepReasonSession, ReasonDevice: "gpu-box"}, ago(3*time.Hour)),
			here(contract.LocalProject{Path: "infra", Place: contract.PlaceElsewhere, DeviceName: "MacBook Air", HubCopy: true, Missing: true}, nil),
			here(contract.LocalProject{Path: "before", Place: contract.PlaceHere, SameName: true, Missing: true}, nil),
		}, false)
	want := `written  ~/dev/written  All computers + gpu-box  3 min ago
talked   ~/dev/talked   This computer only       2 h ago       Your hub still has the old copy.
waits    ~/dev/waits                             3 h ago       A session is working in waits on gpu-box. Stop it first.
infra                   Only on MacBook Air      not used yet  Your hub still has the old copy.
before                                           not used yet  Your workspace has a project of this name too.
1 project not used in the last 30 days: ` + "`lunafold projects --all` lists it\n"
	if got := out.String(); got != filepath.FromSlash(want) {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// Without the daemon nobody knows the places: the list says why.
func TestProjectsWithoutTheDaemon(t *testing.T) {
	r, _ := keepRig(t)
	if code, out, errOut := r.run(t, "", "projects"); code != 0 || out != filepath.FromSlash("ml  ~/work/ml  not used yet\n") ||
		errOut != "lunafold: the daemon is not running (start it with `lunafold daemon start`)\n" {
		t.Errorf("%d %q %q", code, out, errOut)
	}
}
