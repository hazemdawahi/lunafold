package cli

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// runProjects is `lunafold projects [--all] [--json]`: the projects that the router found in the linked folder
// (files-api.md §6.1), read with the laptop's device token.
func runProjects(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err != nil {
		return err
	}
	if err := onlyFlags(f, "all", "json"); err != nil {
		return err
	}
	if len(pos) != 0 {
		return usageError{"unexpected arguments"}
	}
	api, cfg, err := e.api(ctx)
	if err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	list, err := api.Projects(rctx)
	if contract.IsCode(err, contract.CodeNotFound) {
		return fmt.Errorf("your hub does not know projects yet: update it with `%s`", contract.SetupCommand("init"))
	}
	if err != nil {
		return err
	}
	if _, ok := f["json"]; ok {
		return e.printJSON(contract.ProjectsResponse{Projects: list})
	}
	_, all := f["all"]
	printProjects(e, cfg.Spaces, list, all)
	return nil
}

// printProjects prints a line per project, the last used first, and under each its worktrees and the projects inside
// it. Without all, the ones that were not used in projectActiveDays are a number, unless that is all of them.
func printProjects(e *Env, spaces []contract.LocalSpace, list []contract.Project, all bool) {
	home := map[string]string{} // each space's folder on this computer, or its name
	owner, under, listed := map[string]string{}, map[string][]contract.Project{}, map[string]bool{}
	for _, p := range list {
		listed[p.ProjectID] = true
		if p.Root == "" {
			home[p.SpaceID] = p.Name
		}
	}
	for _, s := range spaces {
		home[s.SpaceID] = s.Path
		if rest, ok := strings.CutPrefix(s.Path, e.Home+string(filepath.Separator)); ok {
			home[s.SpaceID] = filepath.Join("~", rest)
		}
	}
	for _, p := range list {
		for _, id := range []*string{p.ParentProjectID, p.MainProjectID} {
			if id != nil && listed[*id] {
				owner[p.ProjectID] = *id
			}
		}
		under[owner[p.ProjectID]] = append(under[owner[p.ProjectID]], p)
	}
	used := map[string]int64{} // when each, or one under it, was last used
	for _, p := range list {
		seen := map[string]bool{} // a worktree can lie around its own repository
		for id := p.ProjectID; id != "" && !seen[id] && p.LastActivityAt != nil; id = owner[id] {
			seen[id], used[id] = true, max(used[id], *p.LastActivityAt)
		}
	}
	now := e.Now()
	since := now.AddDate(0, 0, -contract.ProjectActiveDays).UnixMilli()
	if !slices.ContainsFunc(list, func(p contract.Project) bool { return used[p.ProjectID] >= since }) {
		all = true // a folder that was just linked: the number alone would show nothing
	}
	w := tabwriter.NewWriter(e.Stdout, 0, 0, 2, ' ', 0)
	rows, hidden, done := 0, 0, map[string]bool{}
	var show func(ps []contract.Project, indent string)
	show = func(ps []contract.Project, indent string) {
		slices.SortStableFunc(ps, func(a, b contract.Project) int { return cmp.Compare(used[b.ProjectID], used[a.ProjectID]) })
		for _, p := range ps {
			if done[p.ProjectID] {
				continue
			}
			done[p.ProjectID] = true
			switch {
			case p.Kind == contract.ProjectWorkspace && p.LastActivityAt == nil: // no session was started at the top
			case !all && used[p.ProjectID] < since:
				hidden++
			default:
				rows++
				fmt.Fprintf(w, "%s%s\t%s\t%s\n", indent, p.Name, filepath.Join(home[p.SpaceID], filepath.FromSlash(p.Root)), projectNote(p, now))
			}
			show(under[p.ProjectID], indent+"  ")
		}
	}
	show(under[""], "")
	show(slices.Clone(list), "") // what only a circle of worktrees and repositories holds
	w.Flush()
	switch {
	case hidden == 1:
		e.printf("1 project not used in the last %d days: `lunafold projects --all` lists it\n", contract.ProjectActiveDays)
	case hidden > 1:
		e.printf("%d projects not used in the last %d days: `lunafold projects --all` lists them\n", hidden, contract.ProjectActiveDays)
	case rows == 0:
		e.printf("no projects yet: a git repository in your linked folder shows up here by itself\n")
	}
}

// projectNote says when a project was last used, and what is special about it.
func projectNote(p contract.Project, now time.Time) string {
	var notes []string
	if p.State == contract.ProjectMissing {
		notes = append(notes, "folder gone")
	}
	if p.Kind == contract.ProjectWorktree {
		notes = append(notes, "worktree")
	}
	when := "not used yet"
	if p.LastActivityAt != nil {
		at := time.UnixMilli(*p.LastActivityAt)
		switch d := now.Sub(at); {
		case d < time.Minute:
			when = "just now"
		case d < time.Hour:
			when = fmt.Sprintf("%d min ago", d/time.Minute)
		case d < 24*time.Hour:
			when = fmt.Sprintf("%d h ago", d/time.Hour)
		case d < 48*time.Hour:
			when = "1 day ago"
		case d < contract.ProjectActiveDays*24*time.Hour:
			when = fmt.Sprintf("%d days ago", d/(24*time.Hour))
		default:
			when = at.In(now.Location()).Format(time.DateOnly)
		}
	}
	return strings.Join(append(notes, when), ", ")
}
