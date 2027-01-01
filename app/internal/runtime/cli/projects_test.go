package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestProjects(t *testing.T) {
	r := newRig(t, true)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	other := contract.NewID(contract.IDPrefixSpace, now) // a space that is not on this computer
	project := func(space, id, root string, kind contract.ProjectKind, ago time.Duration, more ...func(*contract.Project)) contract.Project {
		p := contract.Project{ProjectID: id, SpaceID: space, Root: root, Kind: kind, State: contract.ProjectPresent,
			Name: root[strings.LastIndex(root, "/")+1:]}
		if ago > 0 {
			at := now.Add(-ago).UnixMilli()
			p.LastActivityAt = &at
		}
		for _, m := range more {
			m(&p)
		}
		return p
	}
	in := func(id string) func(*contract.Project) { return func(p *contract.Project) { p.ParentProjectID = &id } }
	of := func(id string) func(*contract.Project) { return func(p *contract.Project) { p.MainProjectID = &id } }
	named := func(n string) func(*contract.Project) { return func(p *contract.Project) { p.Name = n } }
	gone := func(p *contract.Project) { p.State = contract.ProjectMissing }
	const day = 24 * time.Hour
	s := r.spaceID
	list := []contract.Project{
		project(s, "top", "", contract.ProjectWorkspace, 0, named("dev")),
		project(s, "app", "app", contract.ProjectRepository, 50*day),
		project(s, "x", "app/.claude/worktrees/x", contract.ProjectWorktree, 90*day, in("app"), of("app")),
		project(s, "site", "app/site", contract.ProjectRepository, 3*time.Hour, in("app"), named("Website")),
		project(s, "fix", "app-fix", contract.ProjectWorktree, 5*time.Minute, of("app")),
		project(s, "ideas", "ideas", contract.ProjectFolder, 2*day, gone),
		project(s, "old", "old", contract.ProjectRepository, 200*day),
		project(s, "shop", "shop", contract.ProjectRepository, 0),
		project(s, "around", "wt", contract.ProjectWorktree, day, of("inside")), // it lies around its own repository
		project(s, "inside", "wt/repo", contract.ProjectRepository, 30*time.Second, in("around")),
		project(other, "notes", "", contract.ProjectWorkspace, 4*day, named("Notes")),
		project(other, "todo", "todo", contract.ProjectFolder, 5*day),
	}
	router := http.StatusOK
	r.router.Handle("GET /v1/projects", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+cliToken {
			t.Errorf("authorization %q", req.Header.Get("Authorization"))
		}
		if w.WriteHeader(router); router == http.StatusOK {
			_ = json.NewEncoder(w).Encode(contract.ProjectsResponse{Projects: list})
			return
		}
		_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeNotFound, Message: "no such route"}})
	})
	native := filepath.FromSlash // a PC writes its folders with backslashes
	run := func(args ...string) (int, string, string) {
		e, out, errOut := r.env("", append([]string{"projects"}, args...)...)
		e.Now = func() time.Time { return now }
		return Run(context.Background(), e), out.String(), errOut.String()
	}

	want := `app        ~/work/app       2026-11-01
  app-fix  ~/work/app-fix   worktree, 5 min ago
  Website  ~/work/app/site  3 h ago
ideas      ~/work/ideas     folder gone, 2 days ago
Notes      Notes            4 days ago
todo       Notes/todo       5 days ago
wt         ~/work/wt        worktree, 1 day ago
  repo     ~/work/wt/repo   just now
`
	if code, out, errOut := run(); code != 0 || out != native(want)+"3 projects not used in the last 30 days: `lunafold projects --all` lists them\n" {
		t.Errorf("projects: %d %s\n%s\nwant\n%s", code, errOut, out, want)
	}
	code, out, _ := run("--all")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != len(list)-1 { // the linked folder itself had no session
		t.Errorf("--all: %d\n%s", code, out)
	}
	for _, l := range []string{"  x        ~/work/app/.claude/worktrees/x  worktree, 2026-09-22", "old        ~/work/old                      2026-06-04",
		"shop       ~/work/shop                     not used yet"} {
		if !slices.Contains(lines, native(l)) {
			t.Errorf("--all without %q:\n%s", l, out)
		}
	}
	code, out, _ = run("--json")
	var res contract.ProjectsResponse
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || len(res.Projects) != len(list) || res.Projects[3].Name != "Website" {
		t.Errorf("--json: %d %s", code, out)
	}
	// None was used lately, as in a folder that was just linked.
	top := list[:1]
	list = []contract.Project{list[0], list[6], list[7]}
	if code, out, _ := run(); code != 0 || out != native("old   ~/work/old   2026-06-04\nshop  ~/work/shop  not used yet\n") {
		t.Errorf("none used: %d %q", code, out)
	}
	list = top
	if code, out, _ := run(); code != 0 || !strings.HasPrefix(out, "No projects yet. ") {
		t.Errorf("no projects: %d %q", code, out)
	}
	router = http.StatusNotFound
	if code, _, errOut := run(); code != exitError || !strings.Contains(errOut, "your hub does not know projects yet: update it") {
		t.Errorf("an old hub: %d %q", code, errOut)
	}
	if code, _, _ := run("app"); code != exitUsage {
		t.Errorf("an argument: %d", code)
	}
}
