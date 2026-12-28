package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/deps"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/homebrew"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// What waits for the owner's look (environment.md §11.6).

// waiting is an item of `lunafold back --look`, and what the owner's answer is about.
type waiting struct {
	control.LookItem
	p     *readyProject // nil for a tool of Homebrew
	token string        // of p; "" when nobody can say what a yes would be for
	item  homebrew.Item
	// database: of p's databases, which the owner starts himself.
	database bool
}

// lookAt looks now. The projects come first, then Homebrew's tools.
func (r *ready) lookAt(ctx context.Context) (all []waiting) {
	if !r.on() {
		return nil
	}
	r.look(ctx)
	r.mu.Lock()
	seen, brew := r.seen, r.brew
	r.mu.Unlock()
	for _, p := range seen {
		if p.trouble != nil && !p.not {
			all = append(all, r.lookOf(ctx, p))
		}
		for _, t := range p.lines {
			if !p.not {
				all = append(all, waiting{p: p, token: "database", database: true,
					LookItem: control.LookItem{Project: t.Project, Why: t.Why(), Command: t.Fix, Yours: true}})
			}
		}
	}
	for _, i := range slices.Concat(brew.Failed, brew.Left) {
		b := restore.Homebrew{Said: brew.Said}
		switch i.Is {
		case homebrew.Password:
			b.Password = []string{i.ID()}
		case homebrew.Unbuilt:
			b.Unbuilt = []string{i.ID()}
		case homebrew.Foreign:
			b.Foreign = []string{i.ID()}
		default:
			b.Failed = []string{i.ID()}
		}
		n := restore.Notes(nil, b)[0]
		all = append(all, waiting{item: i, LookItem: control.LookItem{Project: i.Name, Why: strings.TrimPrefix(n.Text, i.Name+" "), Command: n.Fix, Yours: true}})
	}
	for i, w := range all {
		of := w.item.ID()
		if w.p != nil {
			of = w.p.key
		}
		data, _ := json.Marshal([]any{w.LookItem, of, w.token})
		all[i].ID = contract.SHA256Hex(data)
	}
	return all
}

// lookOf shows what the owner's yes for a project runs, and what a server changed of the project.
func (r *ready) lookOf(ctx context.Context, p *readyProject) waiting {
	w := waiting{p: p, LookItem: control.LookItem{Project: p.trouble.Project, Why: p.trouble.Why()}}
	root, err := os.OpenRoot(p.dir)
	if err != nil {
		return w
	}
	defer root.Close()
	x := r.index(ctx, p)
	w.token = r.token(p, root, x)
	if !p.trouble.Kind.Look() {
		w.Yours = p.trouble.Kind == restore.Also
		return w
	}
	var commands, reads []string
	for _, u := range p.left {
		line, before := deps.Typed(u), ""
		if u.Folder != "" {
			line, before = "(cd "+u.Folder+" && "+line+")", u.Folder+": "
		}
		commands, reads = append(commands, line), append(reads, u.Reads...)
		for _, own := range ownPart(p.dir, u) {
			if u.Language == needs.Node { // else its command says it
				w.Scripts = append(w.Scripts, control.LookScript{Name: before + own.Name, Line: own.Line})
			}
		}
		w.Hosts = append(w.Hosts, needs.PinsOf(u, readSome(root, u.Lock)).Hosts...)
		w.Files = append(w.Files, r.verdict(p, root, x, u).changed...)
	}
	w.Command = strings.Join(commands, " && ")
	slices.Sort(w.Hosts)
	w.Hosts = slices.Compact(w.Hosts)
	slices.SortFunc(w.Files, func(a, b string) int { // those that an install reads first
		if ina, inb := slices.Contains(reads, a), slices.Contains(reads, b); ina != inb {
			if ina {
				return -1
			}
			return 1
		}
		return cmp.Compare(a, b)
	})
	w.Files = slices.Compact(w.Files)
	if w.More = len(w.Files) - contract.ProjectNamesShownMax; w.More > 0 {
		w.Files = w.Files[:contract.ProjectNamesShownMax]
	} else {
		w.More = 0
	}
	return w
}

// find is the item of an answer. When something of it changed since the owner saw it, there is none.
func (r *ready) find(ctx context.Context, id string) (waiting, error) {
	all := r.lookAt(ctx)
	i := slices.IndexFunc(all, func(w waiting) bool { return w.ID == id })
	if i < 0 || all[i].p != nil && all[i].token == "" {
		return waiting{}, contract.NewError(contract.CodeConflict, "this changed meanwhile: look again")
	}
	return all[i], nil
}

// yes is the owner's Enter: what he saw may run, or what failed is tried again now.
func (r *ready) yes(ctx context.Context, id string) error {
	w, err := r.find(ctx, id)
	if err != nil {
		return err
	}
	if w.Yours {
		return contract.NewError(contract.CodeBadRequest, "Lunafold does not do this by itself")
	}
	r.mu.Lock()
	mem := r.mem.Projects[w.p.key]
	if mem.Not = ""; w.Command != "" {
		mem.Yes = w.token
	}
	for key, one := range mem.Units {
		one.Failed, one.Broke = nil, nil
		mem.Units[key] = one
	}
	r.mem.Projects[w.p.key] = mem
	delete(r.rests, w.p.key)
	for _, u := range w.p.units {
		delete(r.rests, string(u.Manager))
	}
	r.mu.Unlock()
	r.save()
	r.wake()
	return nil
}

// refuse is the owner's no: it is not said again until something of it changes.
func (r *ready) refuse(ctx context.Context, id string) error {
	w, err := r.find(ctx, id)
	if err != nil {
		return err
	}
	r.mu.Lock()
	if w.p == nil {
		r.mem.Homebrew.Refuse(w.item)
		if is := r.mem.Formulae[w.item.Name]; !w.item.Cask && is.State == isWaiting { // also when he installs it himself later
			r.mem.Formulae[w.item.Name] = start{State: isOver}
		}
	} else {
		mem := r.mem.Projects[w.p.key]
		if !w.database {
			mem.Not = w.token
		}
		mem.NoDatabases = true
		r.mem.Projects[w.p.key] = mem
		r.endWishes(w.p.key)
	}
	r.mu.Unlock()
	r.save()
	r.wake()
	return nil
}
