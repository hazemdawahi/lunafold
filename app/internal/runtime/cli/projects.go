package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

const projectsUsage = "projects [--all] [--json] | projects --keep-here <name or path> | projects --sync-again <name or path>"

// runProjects is `lunafold projects`: the projects that the router found in the linked folder (files-api.md §6.1), read with the
// laptop's device token, with the place of each and those that are kept here, which the daemon knows (keep-here.md §8).
func runProjects(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args, "keep-here", "sync-again")
	if err != nil {
		return err
	}
	if err := onlyFlags(f, "all", "json", "keep-here", "sync-again"); err != nil {
		return err
	}
	keep, keeps := f["keep-here"]
	again, syncs := f["sync-again"]
	switch {
	case len(pos) != 0, (keeps || syncs) && len(f) != 1:
		return usageError{"unexpected arguments"}
	case keeps:
		return e.keepHere(ctx, keep)
	case syncs:
		return e.syncAgain(ctx, again)
	}
	_, asJSON := f["json"]
	local, down := e.client().Projects(ctx) // a daemon that does not run knows no places
	api, cfg, err := e.api(ctx)
	if err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	res, err := api.ProjectList(rctx)
	if contract.IsCode(err, contract.CodeNotFound) {
		return fmt.Errorf("your hub does not know projects yet: update it with `%s`", contract.SetupCommand(""))
	}
	if err != nil && (asJSON || len(local) == 0) {
		return err
	}
	if asJSON {
		return e.printJSON(res)
	}
	_, all := f["all"]
	if !printProjects(e, cfg.Spaces, res.Projects, local, all) {
		e.printf("%s\n", e.noProjects(ctx, cfg.Spaces))
	}
	if errors.Is(down, control.ErrDaemonDown) { // why nothing says where a project goes
		fmt.Fprintf(e.Stderr, "lunafold: %s\n", message(down))
	}
	return nil
}

// printProjects prints a line per project, the last used first, and under each its worktrees and the projects inside
// it. Without all, the ones that were not used in projectActiveDays are a number, unless that is all of them. local has the
// places, and the projects that the router does not list; nil: nobody knows them. any: there was something to print.
func printProjects(e *Env, spaces []contract.LocalSpace, list []contract.Project, local []contract.LocalProject, all bool) (any bool) {
	places := map[string]contract.LocalProject{}
	list = slices.Clone(list)
	for _, p := range local {
		id := "" // the router's own row, which has more to say
		if i := slices.IndexFunc(list, func(o contract.Project) bool { return o.SpaceID == p.SpaceID && o.Root == p.Path }); i >= 0 {
			id = list[i].ProjectID
			if at := list[i].LastActivityAt; at == nil || p.LastActivityAt != nil && *p.LastActivityAt > *at { // the router knows only sessions
				list[i].LastActivityAt = p.LastActivityAt
			}
		} else {
			id = p.SpaceID + "/" + p.Path
			list = append(list, contract.Project{ProjectID: id, SpaceID: p.SpaceID, Root: p.Path, Name: p.Name, Kind: contract.ProjectFolder,
				State: contract.ProjectPresent, LastActivityAt: p.LastActivityAt})
		}
		places[id] = p
	}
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
			case !all && used[p.ProjectID] < since && !apart(places[p.ProjectID]):
				hidden++
			default:
				rows++
				at, known := places[p.ProjectID]
				cells := []string{indent + p.Name, "", projectNote(p, now)}
				if !at.Missing {
					cells[1] = filepath.Join(home[p.SpaceID], filepath.FromSlash(p.Root))
				}
				if local != nil {
					cells = slices.Insert(cells, 2, "")
				}
				if known {
					cells[2] = statustext.Place(at)
					if notes := statustext.PlaceNotes(at); len(notes) > 0 {
						cells = append(cells, strings.Join(notes, " "))
					}
				}
				fmt.Fprintln(w, strings.Join(cells, "\t"))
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
	}
	return rows+hidden > 0
}

// noProjects says why the list is empty: right after the start nobody has looked yet.
func (e *Env) noProjects(ctx context.Context, spaces []contract.LocalSpace) string {
	if b, err := e.askBack(ctx); err == nil && b.Facts != nil && !b.Facts.Listed {
		return "Lunafold is still looking for your projects. Look again in a minute."
	}
	in := "your folder"
	if len(spaces) == 1 {
		in = e.words().Folder(spaces[0].Path)
	}
	return "No projects yet. A folder with your work in " + in + " shows up here by itself."
}

// apart reports whether a project does not go to all computers: it is listed however long ago it was used.
func apart(p contract.LocalProject) bool {
	return p.Place == contract.PlaceHere || p.Place == contract.PlaceElsewhere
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
