package values

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// ForStart sends the environment files of the folder's project as they are now, since a command starts on device next (jobs.md
// §14.3): also those of the places inside it, which keep theirs for themselves. behind are those whose newest text the router did not
// take for that device, left those that never go, and gone those that it got from here and that are not here any more, as space paths:
// nobody deletes those there (values.md §4.4). A device that may not have the project's values is no reason for behind: the device says
// that itself. Of the places inside it says nothing, so their files are in left then. It takes at most valuesReadyWaitMs.
func (w *Watch) ForStart(ctx context.Context, space contract.LocalSpace, folder, device string) (behind, left, gone []string) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(contract.ValuesReadyWaitMs)*time.Millisecond)
	defer cancel()
	p, err := w.Computer.find(ctx, space, folder, true)
	switch {
	case errors.Is(err, envfile.ErrLeftOut), space.Outside(p.Project.Root):
		return nil, nil, nil // nothing starts from there
	case err != nil:
		w.Logger.Info("the environment files of a project were not looked at before a start", "spaceId", space.SpaceID, "path", p.Project.Root, "err", err)
		return []string{path.Join(p.Project.Root, ".env")}, nil, nil
	}
	now := func(f func(ctx context.Context)) error {
		return w.now(ctx, func(ctx context.Context) {
			w.wait = 0
			defer func() { w.wait = lookInterval }()
			f(ctx)
		})
	}
	if p.Project.Root == "" && !p.git { // only what lies right in it was looked at, and a new file further down has no place yet
		_ = now(func(ctx context.Context) {
			if w.changed() || w.rest > 0 || w.missed(w.Spaces()) {
				_, _ = w.look(ctx)
			}
		})
	}
	to, _ := onList(w.Computer.Book, device)
	known := w.known()
	for at := p.Project; !p.git && !known[at] && at.Root != ""; { // its files can go with a folder further up
		if at.Root = parent(at.Root); at.Root == "" || !known[at] {
			continue
		}
		if up, err := w.Computer.findAt(ctx, space, at.Root); err == nil && may(to, at) {
			p = up // and the yes for that one is enough
		} else {
			defer w.Changed() // they go with the folder of the start from now on, and that one lets go of them
		}
		break
	}
	all, places, shut := []project{p}, append(inside(space, p.Project.Root, known), p.Project), []string(nil)
	for _, at := range places[:len(places)-1] {
		q, err := w.Computer.findAt(ctx, space, at.Root)
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, envfile.ErrLeftOut), space.Outside(at.Root):
		case err != nil:
			shut = append(shut, path.Join(at.Root, ".env"))
		default:
			all = append(all, q)
		}
	}
	for _, c := range w.Computer.readSeen().Copies {
		if _, err := os.Lstat(onDisk(space, c.ValuesFileRef)); slices.Contains(places, c.ValuesProject) && c.To == device && c.Text != "" && errors.Is(err, fs.ErrNotExist) {
			gone = append(gone, path.Join(c.Root, c.Name))
		}
	}
	slices.Sort(gone)
	gets := func(i int) bool { return i == 0 || may(to, all[i].Project) }
	for i, p := range all { // until it is known better
		for _, name := range p.Names {
			if gets(i) {
				behind = append(behind, path.Join(p.Project.Root, name))
			}
		}
	}
	if slices.ContainsFunc(all, func(p project) bool { return len(p.Names)+len(p.Left) > 0 }) {
		var sent []project
		var late []string
		if now(func(ctx context.Context) {
			var err error
			sent = slices.Clone(all)
			if late, err = w.sendThese(ctx, space, sent, gets, device); err != nil {
				w.Logger.Info("the environment files of a project did not all go before a start", "spaceId", space.SpaceID, "path", p.Project.Root, "err", err)
			}
		}) == nil {
			all, behind = sent, late
		}
	}
	for i, p := range all {
		at := func(name string) string { return path.Join(p.Project.Root, name) }
		for _, name := range p.Names {
			if !gets(i) {
				left = append(left, at(name))
			}
		}
		for _, l := range p.Left {
			inner := slices.ContainsFunc(places, func(in contract.ValuesProject) bool {
				return len(in.Root) > len(p.Project.Root) && strings.HasPrefix(at(l.Name), in.Root+"/")
			})
			switch {
			case l.Why == WhyEmpty, l.Why == WhyInner && inner, slices.Contains(p.Names, l.Name) && l.Why != WhyInner: // it says nothing, or is the file of another one of these, or has its word
			case gets(i) && (l.Why == envfile.WhyUnreadable || l.Why == WhyInner): // the last of a place that this computer heard of just now
				behind = append(behind, at(l.Name))
			default:
				left = append(left, at(l.Name))
			}
		}
	}
	return append(behind, shut...), left, gone
}

// known are the places that keep their files for themselves (look.known), as far as the last look knew them or something was sent since.
func (w *Watch) known() map[contract.ValuesProject]bool {
	own := map[contract.ValuesProject]bool{}
	for _, at := range w.Computer.readSeen().Projects {
		own[at] = true
	}
	if last := w.Computer.own.Load(); last != nil {
		maps.Copy(own, *last)
	}
	return own
}

// inside are those of them further down than root that lie in no repository on the way: one is a project of its own.
func inside(space contract.LocalSpace, root string, known map[contract.ValuesProject]bool) (all []contract.ValuesProject) {
	for at := range known {
		if at.SpaceID != space.SpaceID || at.Root == root || root != "" && !strings.HasPrefix(at.Root, root+"/") {
			continue
		}
		git := false
		for in := at.Root; len(in) > len(root) && !git; in = parent(in) {
			_, err := os.Lstat(filepath.Join(onDisk(space, contract.ValuesFileRef{Name: in}), ".git"))
			git = err == nil
		}
		if !git {
			all = append(all, at)
		}
	}
	slices.SortFunc(all, func(a, b contract.ValuesProject) int { return strings.Compare(a.Root, b.Root) })
	return all
}

// sendThese is Send for ForStart, and returns the files, as space paths, that the router does not have for device as they are here. An
// empty file does not go: a program that writes one empties it first.
func (w *Watch) sendThese(ctx context.Context, space contract.LocalSpace, all []project, gets func(i int) bool, device string) (late []string, err error) {
	c := w.Computer
	each := func(is func(p project, name string) bool) {
		for i, p := range all {
			for _, name := range p.Names {
				if gets(i) && is(p, name) {
					late = append(late, path.Join(p.Project.Root, name))
				}
			}
		}
	}
	every := func(project, string) bool { return true }
	if w.Welcomed != nil && !w.Welcomed() {
		each(every)
		return late, contract.NewError(contract.CodeUnavailable, "your hub does not answer")
	}
	l, err := c.look(ctx)
	if err != nil {
		each(every)
		return late, err
	}
	defer l.release()
	for i := range all {
		p, err := c.findAt(ctx, space, all[i].Project.Root)
		if err != nil {
			each(every)
			return late, err
		}
		p.found = slices.DeleteFunc(p.found, func(f envfile.Found) bool {
			return !w.ready(onDisk(space, contract.ValuesFileRef{ValuesProject: p.Project, Name: f.Name}), &f)
		})
		all[i] = p
	}
	l.note(all...)
	if err = l.ask(ctx); errors.Is(err, ErrOldHub) {
		return nil, l.save()
	} else if err != nil {
		each(every)
		return late, errors.Join(err, l.save())
	}
	for i := range all {
		err = errors.Join(err, l.send(ctx, space, &all[i], nil))
	}
	err = errors.Join(err, l.have(ctx, all), l.save())
	each(func(p project, name string) bool {
		i := slices.IndexFunc(p.Files, func(f FileReport) bool { return f.Name == name })
		read := slices.ContainsFunc(p.found, func(f envfile.Found) bool { return f.Name == name })
		switch {
		case i >= 0 && p.Files[i].Outcomes[device] != Refused:
		case slices.ContainsFunc(p.Left, func(f envfile.Left) bool { return f.Name == name && f.Why == WhyInner }):
		case !read && len(fileOf(l.view, contract.ValuesFileRef{ValuesProject: p.Project, Name: name}).Names) == 0: // it is empty, and nobody has values of it
		default:
			return true
		}
		return false
	})
	return late, err
}
