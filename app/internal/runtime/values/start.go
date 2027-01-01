package values

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// ForStart sends the environment files of the folder's project as they are now, since a command starts on device next (jobs.md
// §14.3). behind are those whose newest text the router did not take for that device, left those that never go, and gone those that it got
// from here and that are not here any more, as space paths: nobody deletes those there (values.md §4.4).
// A device that may not have the values is no reason for behind: the device says that itself. It takes at most valuesReadyWaitMs.
func (w *Watch) ForStart(ctx context.Context, space contract.LocalSpace, folder, device string) (behind, left, gone []string) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(contract.ValuesReadyWaitMs)*time.Millisecond)
	defer cancel()
	p, err := w.Computer.find(ctx, space, folder, true)
	at := func(name string) string { return path.Join(p.Project.Root, name) }
	switch {
	case errors.Is(err, envfile.ErrLeftOut), space.Outside(p.Project.Root):
		return nil, nil, nil // nothing starts from there
	case err != nil:
		w.Logger.Info("the environment files of a project were not looked at before a start", "spaceId", space.SpaceID, "path", p.Project.Root, "err", err)
		return []string{at(".env")}, nil, nil
	}
	for _, c := range w.Computer.readSeen().Copies {
		if _, err := os.Lstat(onDisk(space, c.ValuesFileRef)); c.ValuesProject == p.Project && c.To == device && c.Text != "" && errors.Is(err, fs.ErrNotExist) {
			gone = append(gone, at(c.Name))
		}
	}
	slices.Sort(gone)
	if len(p.Names)+len(p.Left) == 0 {
		return nil, nil, gone
	}
	behind = nil
	for _, name := range p.Names {
		behind = append(behind, at(name)) // until it is known better
	}
	_ = w.now(ctx, func(ctx context.Context) {
		w.wait = 0
		defer func() { w.wait = lookInterval }()
		late, err := w.sendOne(ctx, space, folder, device, &p)
		if err != nil {
			w.Logger.Info("the environment files of a project did not all go before a start", "spaceId", space.SpaceID, "path", p.Project.Root, "err", err)
		}
		behind = nil
		for _, name := range late {
			behind = append(behind, at(name))
		}
	})
	for _, l := range p.Left {
		switch l.Why {
		case WhyEmpty: // it says nothing
		case WhyInner: // it goes as the file of a place inside, and to device only with a yes for that one
			if m, _ := onList(w.Computer.Book, device); !slices.ContainsFunc(w.Computer.readSeen().Projects, func(in contract.ValuesProject) bool {
				return in.SpaceID == space.SpaceID && len(in.Root) > len(p.Project.Root) && strings.HasPrefix(at(l.Name), in.Root+"/") && may(m, in)
			}) {
				left = append(left, at(l.Name))
			}
		case envfile.WhyUnreadable:
			behind = append(behind, at(l.Name))
		default:
			left = append(left, at(l.Name))
		}
	}
	return behind, left, gone
}

// sendOne is Send for ForStart, and returns the names of the files that the router does not have for device as they are here. An empty
// file does not go: a program that writes one empties it first.
func (w *Watch) sendOne(ctx context.Context, space contract.LocalSpace, folder, device string, p *project) (late []string, err error) {
	c := w.Computer
	if w.Welcomed != nil && !w.Welcomed() {
		return p.Names, contract.NewError(contract.CodeUnavailable, "your hub does not answer")
	}
	l, err := c.look(ctx)
	if err != nil {
		return p.Names, err
	}
	defer l.release()
	if *p, err = c.find(ctx, space, folder, true); err != nil {
		return p.Names, err
	}
	p.found = slices.DeleteFunc(p.found, func(f envfile.Found) bool {
		return !w.ready(onDisk(space, contract.ValuesFileRef{ValuesProject: p.Project, Name: f.Name}), &f)
	})
	l.note(*p)
	if err = l.ask(ctx); errors.Is(err, ErrOldHub) {
		return nil, l.save()
	} else if err != nil {
		return p.Names, errors.Join(err, l.save())
	}
	err = errors.Join(l.send(ctx, space, p, nil), l.have(ctx, []project{*p}), l.save())
	for _, name := range p.Names {
		ref := contract.ValuesFileRef{ValuesProject: p.Project, Name: name}
		i := slices.IndexFunc(p.Files, func(f FileReport) bool { return f.Name == name })
		read := slices.ContainsFunc(p.found, func(f envfile.Found) bool { return f.Name == name })
		switch {
		case i >= 0 && p.Files[i].Outcomes[device] != Refused:
		case slices.ContainsFunc(p.Left, func(f envfile.Left) bool { return f.Name == name && f.Why == WhyInner }):
		case !read && len(fileOf(l.view, ref).Names) == 0: // it is empty, and nobody has values of it
		default:
			late = append(late, name)
		}
	}
	return late, err
}
