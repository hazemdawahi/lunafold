package daemon

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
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
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// unitSyncer is the file sync with the projects that it knows.
type unitSyncer struct {
	*fakes.Syncer
	units []lfsync.Unit
}

func (s *unitSyncer) Units(string) []lfsync.Unit { return s.units }

// keepEnv is a daemon's computer with these repositories in its linked folder.
func keepEnv(t *testing.T, projects ...string) (e *env, work string) {
	e = newEnv(t)
	work = filepath.Join(filepath.Dir(e.paths.Root), "work")
	for _, p := range projects {
		if err := os.MkdirAll(filepath.Join(work, filepath.FromSlash(p), ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.router.Handle("GET /v1/projects", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.ProjectsResponse{Projects: []contract.Project{{ProjectID: "prj_1", SpaceID: e.spaceID, Root: "app",
			Name: "app", Kind: contract.ProjectRepository, State: contract.ProjectPresent}}})
	})
	e.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(contract.ValuesView{}) })
	e.router.Handle("GET /v1/data", func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(contract.DataView{}) })
	return e, work
}

func places(list []contract.LocalProject) []string {
	var out []string
	for _, p := range list {
		s := p.Path + " " + string(p.Place)
		if p.DeviceName != "" {
			s += " " + p.DeviceName
		}
		if p.HubCopy {
			s += " copy"
		}
		if p.Stopping {
			s += " stopping"
		}
		if p.SameName {
			s += " same"
		}
		if p.Missing {
			s += " missing"
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func TestProjectsOfThisComputer(t *testing.T) {
	e, work := keepEnv(t, "app", "shop", "secret", "theirs", "busy")
	var logs lockedBuffer
	e.opts.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	sy := &unitSyncer{Syncer: e.syncer, units: []lfsync.Unit{{Path: "app", UsedAt: 5000}, {Path: "shop", UsedAt: 1000, Coming: true}, {Path: "secret", UsedAt: 9}}}
	e.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) { return sy, nil }
	e.syncer.Folders.ReviewPaths = map[string]bool{"busy": true}
	e.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Kept = &contract.KeptList{Rev: 1, Folders: []contract.KeptFolder{{ID: "kep_a", SpaceID: e.spaceID, Path: "theirs", Name: "theirs", DeviceID: "dev_o", DeviceName: "MacBook Air", Since: 1}}}
	})
	c, _ := e.start(t)
	ctx := t.Context()
	keep := func(p string) contract.KeepAnswer {
		t.Helper()
		a, err := c.KeepProject(ctx, contract.LocalProjectRequest{SpaceID: e.spaceID, Path: p})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	if a := keep("secret"); a.State != contract.KeepKept || a.HubCopy {
		t.Errorf("kept: %+v", a)
	}
	if a := keep("busy"); a.State != contract.KeepRefused || a.Reason != contract.KeepReasonReview {
		t.Errorf("a change waits for a yes: %+v", a)
	}
	for _, p := range []string{"nowhere", "../work", "", "/etc"} {
		if _, err := c.KeepProject(ctx, contract.LocalProjectRequest{SpaceID: e.spaceID, Path: p}); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("%q: %v", p, err)
		}
	}
	list, err := c.Projects(ctx)
	if want := []string{"app all", "secret here", "shop coming", "theirs elsewhere MacBook Air copy"}; err != nil || !slices.Equal(places(list), want) {
		t.Errorf("projects %q %v, want %q", places(list), err, want)
	}
	if _, err := os.Lstat(filepath.Join(work, "secret", ".git", keephere.GitMark)); err != nil {
		t.Error(err)
	}
	if err := c.SyncAgain(ctx, contract.LocalProjectRequest{SpaceID: e.spaceID, Path: "secret"}); err != nil {
		t.Error(err)
	}
	if list, _ = c.Projects(ctx); !slices.Contains(places(list), "secret all") {
		t.Errorf("after the way back: %q", places(list))
	}
	for _, m := range e.router.Received() {
		if raw, _ := contract.Marshal(m); strings.Contains(string(raw), "secret") {
			t.Errorf("a message names it: %s", raw)
		}
	}
	if s := logs.String(); strings.Contains(s, "secret") {
		t.Errorf("the log names it:\n%s", s)
	}
}

// A folder that moved, one that goes back, one that another computer keeps and that is not here, and a click that is not at its end. An
// old name has a row when a new folder stands there, and when the workspace has a project of that name, which is not on this disk.
func TestTheRowsOfKeptFolders(t *testing.T) {
	e, work := keepEnv(t, "better", "ml", "back", "waits")
	me, _, err := config.Load(e.paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	st, err := keephere.Open(e.paths.Root)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []keephere.Folder{
		{ID: "kep_m", Path: "better", HubPath: "ml", Was: []string{"ml", "app", "older"}, State: contract.KeepKept},
		{ID: "kep_b", Path: "back", HubPath: "back", State: contract.KeepKept, By: &keephere.Holder{DeviceID: me.DeviceID, Name: "this computer"}},
		{ID: "kep_w", Path: "waits", HubPath: "waits", State: contract.KeepStopping},
	} {
		f.SpaceID, f.Since = e.spaceID, 1
		if _, err := st.Keep(work, f); err != nil {
			t.Fatal(err)
		}
	}
	e.syncer.Folders.Lifting = func(ctx context.Context, _ contract.Lift) error { <-ctx.Done(); return ctx.Err() } // hours
	e.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Kept = &contract.KeptList{Rev: 1, Folders: []contract.KeptFolder{
			{ID: "kep_m", SpaceID: e.spaceID, Path: "ml", Name: "ml", DeviceID: me.DeviceID, DeviceName: "Test Mac", Since: 1},
			{ID: "kep_a", SpaceID: e.spaceID, Path: "theirs", Name: "theirs", DeviceID: "dev_o", DeviceName: "MacBook Air", Since: 1}}}
	})
	c, _ := e.start(t)
	want := []string{"app here same missing", "back coming", "better here copy", "ml here copy", "theirs elsewhere MacBook Air copy missing", "waits here stopping"}
	var got []string
	defer func() {
		if t.Failed() {
			t.Errorf("rows %q, want %q", got, want)
		}
	}()
	waitFor(t, func() bool {
		list, err := c.Projects(t.Context())
		got = places(list)
		return err == nil && slices.Equal(got, want)
	})
}

// What setup writes down before the first start holds from the first moment, and ends when the daemon runs.
func TestKeepWithoutTheDaemon(t *testing.T) {
	e, work := keepEnv(t, "secret")
	spaces := []contract.LocalSpace{{SpaceID: e.spaceID, Path: work, Name: "work"}}
	for range 2 { // twice is once
		if err := KeepOffline(e.paths, spaces, e.spaceID, "secret", time.Unix(1_800_000_000, 0)); err != nil {
			t.Fatal(err)
		}
	}
	st, err := keephere.Open(e.paths.Root)
	if err != nil || len(st.List()) != 1 || st.List()[0].State != contract.KeepStopping {
		t.Fatalf("%v %+v", err, st.List())
	}
	if _, err := os.Lstat(filepath.Join(work, "secret", ".git", keephere.GitMark)); err != nil {
		t.Error(err)
	}
	c, _ := e.start(t)
	waitFor(t, func() bool {
		list, err := c.Projects(t.Context())
		return err == nil && slices.Equal(places(list), []string{"secret here"})
	})
	if err := KeepOffline(e.paths, spaces, e.spaceID, "other", time.Now()); err == nil {
		t.Error("written while a daemon runs")
	}
}

// The list was lost: the marks in the folders hold, and the list is written again before anything syncs.
func TestALostListComesBack(t *testing.T) {
	e, work := keepEnv(t, "secret", "app", "deep/er")
	spaces := []contract.LocalSpace{{SpaceID: e.spaceID, Path: work, Name: "work"}}
	for _, p := range []string{"secret", "deep/er"} {
		if err := KeepOffline(e.paths, spaces, e.spaceID, p, time.Unix(1_800_000_000, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(e.paths.Root, keephere.FileName)); err != nil {
		t.Fatal(err)
	}
	var first []string // what holds when the file sync is made
	e.opts.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) {
		st, err := keephere.Open(e.paths.Root)
		if err != nil {
			t.Error(err)
			return e.syncer, nil
		}
		for _, f := range st.List() {
			first = append(first, f.Path)
		}
		return e.syncer, nil
	}
	c, _ := e.start(t)
	slices.Sort(first)
	if want := []string{"deep/er", "secret"}; !slices.Equal(first, want) {
		t.Errorf("the list has %q", first)
	}
	list, err := c.Projects(t.Context())
	if want := []string{"deep/er here", "secret here"}; err != nil || !slices.Equal(places(list), want) {
		t.Errorf("%q %v", places(list), err)
	}
}

// The list of what a next computer gets ready with (environment.md §11.2) names no lock file of a kept project: not from the
// first word after a start on, whatever was written down before the click, and not in the file. After "Sync again" it does.
func TestTheComputersListNamesNoKeptProject(t *testing.T) {
	w := newListWorld(t)
	for i, p := range []string{"shop", "secret"} {
		w.install(p, "1.0.0")
		w.project(p, int64(i+1))
		w.write("work/"+p+"/compose.yaml", "services: {}\n")
	}
	// Both have a database that ran in Docker here, and so has a folder in the first one.
	w.write("work/shop/secret/compose.yaml", "services: {}\n")
	runs := func(projects ...string) {
		w.d.list.mem.Databases = map[string]contract.ListedDatabase{}
		for _, p := range projects {
			n := contract.ListedDatabase{SpaceID: w.space.SpaceID, Files: []string{p + "/compose.yaml"}, Service: "db", Kind: contract.DatabasePostgres, At: w.clock.Now().UnixMilli()}
			w.d.list.mem.Databases[wishKey(n.SpaceID, n)] = n
		}
	}
	listed := func(want ...string) {
		t.Helper()
		var got, ran []string
		for lock := range w.locks() {
			got = append(got, filepath.Dir(lock))
		}
		for _, n := range w.list.Databases {
			ran = append(ran, filepath.Dir(n.Files[0]))
		}
		if slices.Sort(got); !slices.Equal(got, want) {
			t.Errorf("the list has %q, want %q", got, want)
		}
		if slices.Sort(ran); !slices.Equal(ran, want) {
			t.Errorf("the list has the databases of %q, want %q", ran, want)
		}
	}
	runs("shop", "secret")
	w.pass()
	listed("secret", "shop")

	if err := w.d.openKept(); err != nil {
		t.Fatal(err)
	}
	f, err := w.d.kept.Keep(w.space.Path, keephere.Folder{SpaceID: w.space.SpaceID, Path: "secret", HubPath: "secret", Since: 1, State: contract.KeepKept})
	if err != nil {
		t.Fatal(err)
	}
	w.start()
	w.d.list.tell()
	listed("shop")
	runs("shop", "secret")
	w.install("secret", "2.0.0")
	w.asked = nil
	w.pass()
	if listed("shop"); slices.Contains(w.asked, "secret") {
		t.Error("its files were looked at")
	}
	if data, err := os.ReadFile(w.d.list.file); err != nil || strings.Contains(string(data), "secret") || !strings.Contains(string(data), "shop") {
		t.Errorf("the file has %s, %v", data, err)
	}

	if err := w.d.kept.Drop(f.ID, w.space.Path); err != nil {
		t.Fatal(err)
	}
	runs("shop", "secret")
	w.pass()
	listed("secret", "shop")

	// A folder that is kept inside a project that syncs.
	if _, err := w.d.kept.Keep(w.space.Path, keephere.Folder{SpaceID: w.space.SpaceID, Path: "shop/secret", HubPath: "shop/secret", Since: 1, State: contract.KeepKept}); err != nil {
		t.Fatal(err)
	}
	runs("shop", "secret", "shop/secret")
	w.d.list.tell()
	listed("secret", "shop")
	w.pass()
	listed("secret", "shop")
}

// What was edited while a project was private goes at once when it syncs again, without a new connection. Nothing of it goes before.
func TestTheValuesOfAProjectThatSyncsAgain(t *testing.T) {
	e := newEnv(t)
	work := filepath.Join(filepath.Dir(e.paths.Root), "work")
	for _, p := range []string{"app/.git", "secret/.git"} {
		if err := os.MkdirAll(filepath.Join(work, filepath.FromSlash(p)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(contract.ValuesView{}) })
	e.router.Handle("GET /v1/data", func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(contract.DataView{}) })
	w, _ := e.onList(t, contract.KindComputer, contract.KindComputer)
	e.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) {
		return &unitSyncer{Syncer: e.syncer, units: []lfsync.Unit{{Path: "app"}, {Path: "secret"}}}, nil
	}
	var listed atomic.Bool // the hub has the project again
	e.router.Handle("GET /v1/projects", func(w http.ResponseWriter, _ *http.Request) {
		answer := contract.ProjectsResponse{}
		for _, root := range []string{"app", "secret"} {
			if root == "secret" && !listed.Load() {
				continue
			}
			answer.Projects = append(answer.Projects, contract.Project{SpaceID: e.spaceID, Root: root, Kind: contract.ProjectRepository, State: contract.ProjectPresent})
		}
		_ = json.NewEncoder(w).Encode(answer)
	})
	puts := make(chan string, 20)
	e.router.Handle("PUT /v1/values/files", func(rw http.ResponseWriter, r *http.Request) {
		var req contract.PutValuesFileRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(rw).Encode(contract.PutValuesFileResponse{Copies: []contract.CopyResult{}})
		puts <- req.Root + "/" + req.Name
	})
	write := func(rel string) {
		t.Helper()
		file, old := filepath.Join(work, filepath.FromSlash(rel)), time.Now().Add(-time.Hour)
		if err := os.WriteFile(file, []byte("KEY=s3cret-value\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, old, old); err != nil {
			t.Fatal(err)
		}
	}
	next := func(what, want string) {
		t.Helper()
		for {
			select {
			case got := <-puts:
				if got == want {
					return
				}
				if strings.HasPrefix(got, "secret/") {
					t.Fatalf("%s: %s went", what, got)
				}
			case <-time.After(10 * time.Second): // less than a tick
				t.Fatalf("%s: %s did not go", what, want)
			}
		}
	}
	write("app/.env")
	c, _ := e.start(t)
	next("at the welcome", "app/.env")
	r := contract.LocalProjectRequest{SpaceID: e.spaceID, Path: "secret"}
	if a, err := c.KeepProject(t.Context(), r); err != nil || a.State != contract.KeepKept {
		t.Fatalf("kept: %+v %v", a, err)
	}
	write("secret/.env")
	write("app/.env.local")
	if err := e.router.Push(&contract.ValuesChangedMsg{}); err != nil {
		t.Fatal(err)
	}
	next("while it is private", "app/.env.local")
	text, err := c.AskHere(t.Context(), contract.HereAsk{Kind: contract.HereSyncAgain, SpaceID: e.spaceID, Path: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	yes, err := w.Sign(0, contract.PurposeHere, text)
	if err != nil {
		t.Fatal(err)
	}
	r.Yes = &yes
	listed.Store(true)
	if err := c.SyncAgain(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	next("it syncs again", "secret/.env")
}
