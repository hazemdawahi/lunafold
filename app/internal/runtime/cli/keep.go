package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/firstlook"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// keepHere is `lunafold projects --keep-here`: the click of keep-here.md §4. Without a daemon, as in setup before the first one
// starts, it is written down here, and the daemon goes on from there.
func (e *Env) keepHere(ctx context.Context, name string) error {
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	list, err := e.client().Projects(ctx)
	down := errors.Is(err, control.ErrDaemonDown)
	if err != nil && !down {
		return err
	}
	if down {
		for _, s := range cfg.Spaces {
			found, err := firstlook.Projects(ctx, e.lookOptions(s.Path))
			if err != nil {
				return err
			}
			for _, p := range found.Projects {
				list = append(list, contract.LocalProject{SpaceID: s.SpaceID, Path: p.Path, Name: p.Name})
			}
		}
	}
	p, err := e.projectNamed(cfg.Spaces, list, name)
	if err != nil {
		return err
	}
	if whole, ok := wholeOf(cfg.Spaces, p); ok { // a worktree is about its repository
		p.Path, p.Name = whole, path.Base(whole)
	}
	a := contract.KeepAnswer{State: contract.KeepStopping}
	if down {
		err = daemon.KeepOffline(e.paths(), cfg.Spaces, p.SpaceID, p.Path, e.Now())
	} else {
		err = e.waits(func() (err error) {
			a, err = e.client().KeepProject(ctx, contract.LocalProjectRequest{SpaceID: p.SpaceID, Path: p.Path})
			return err
		})
	}
	if err != nil {
		return e.noClick(err)
	}
	if a.State == contract.KeepRefused {
		fmt.Fprintf(e.Stderr, "%s\n", statustext.Kept(p.Name, a))
		return errSilent
	}
	e.printf("%s\n", statustext.Kept(p.Name, a))
	return nil
}

// syncAgain is `lunafold projects --sync-again`: the way back of keep-here.md §7, after its one question.
func (e *Env) syncAgain(ctx context.Context, name string) error {
	if !e.Interactive {
		return usageError{"--sync-again asks you first, so it needs a terminal"}
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	list, err := e.client().Projects(ctx)
	if err != nil {
		return err
	}
	p, err := e.projectNamed(cfg.Spaces, list, name)
	if err != nil {
		return err
	}
	if p.Place == "" { // it is in no row of its own: a worktree, or a folder in a project
		whole, _ := wholeOf(cfg.Spaces, p)
		i := slices.IndexFunc(list, func(o contract.LocalProject) bool { return o.SpaceID == p.SpaceID && o.Path == whole })
		if i < 0 {
			return e.noProject(cfg.Spaces, name)
		}
		p = list[i]
	}
	if p.Place != contract.PlaceHere && p.Place != contract.PlaceElsewhere {
		e.printf("%s  %s\n", p.Name, statustext.Place(p)) // it syncs
		return nil
	}
	answer, err := e.ask(statustext.AskAgain(p.Name, p.DeviceName) + " [y/N] ")
	if err != nil {
		return err
	}
	if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
		return nil
	}
	if err := e.waits(func() error {
		return e.client().SyncAgain(ctx, contract.LocalProjectRequest{SpaceID: p.SpaceID, Path: p.Path})
	}); err != nil {
		return e.noClick(err)
	}
	e.printf("%s\n", statustext.SyncsAgain(p.Name))
	return nil
}

// waits is a click that asks the hub: a person who sees nothing for keepHereLookMs is told what it waits for.
func (e *Env) waits(click func() error) error {
	said := make(chan struct{})
	t := time.AfterFunc(contract.KeepHereLookMs*time.Millisecond, func() {
		defer close(said)
		fmt.Fprintln(e.Stderr, statustext.HubAsked)
	})
	err := click()
	if !t.Stop() {
		<-said
	}
	return err
}

// noClick ends a click that did not come to be. What the daemon says of it is a sentence for a person, without a code behind it.
func (e *Env) noClick(err error) error {
	var ce *contract.Error
	if !errors.As(err, &ce) {
		return err
	}
	fmt.Fprintln(e.Stderr, ce.Message)
	if ce.Code == contract.CodeInvalidRequest { // it can never stay here alone: setup lets such a choice go
		return exitStatus(exitUsage)
	}
	return errSilent
}

// wholeOf is what a click on a project is about (keep-here.md §1); ok false: it is a part of that one.
func wholeOf(spaces []contract.LocalSpace, p contract.LocalProject) (whole string, ok bool) {
	i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == p.SpaceID })
	if i < 0 {
		return p.Path, true
	}
	return keephere.WholeOf(spaces[i].Path, p.Path)
}

// projectNamed is the project of a list that a person calls so: by its path in the linked folder, its folder on this disk, or its
// name when only one has it. A folder that is there and in no list counts by its path.
func (e *Env) projectNamed(spaces []contract.LocalSpace, list []contract.LocalProject, name string) (contract.LocalProject, error) {
	at := norm.NFC.String(path.Clean(filepath.ToSlash(name)))
	is := func(space, p string) (contract.LocalProject, bool) {
		i := slices.IndexFunc(list, func(o contract.LocalProject) bool {
			return (space == "" || o.SpaceID == space) && contract.WideKey(o.Path) == contract.WideKey(p)
		})
		if i < 0 {
			return contract.LocalProject{}, false
		}
		return list[i], true
	}
	if filepath.IsAbs(name) {
		if s, rel, err := spaceOf(spaces, name); err == nil && lfsync.ValidPath(rel) {
			if p, ok := is(s.SpaceID, norm.NFC.String(rel)); ok {
				return p, nil
			}
			rel = norm.NFC.String(rel)
			return contract.LocalProject{SpaceID: s.SpaceID, Path: rel, Name: path.Base(rel)}, nil
		}
	} else if p, ok := is("", at); ok {
		return p, nil
	}
	var same []contract.LocalProject
	for _, p := range list {
		if p.Name == at {
			same = append(same, p)
		}
	}
	if len(same) == 1 {
		return same[0], nil
	}
	if len(same) > 1 {
		var paths []string
		for _, p := range same {
			paths = append(paths, p.Path)
		}
		return contract.LocalProject{}, errors.New(statustext.ManyProjects(at, paths))
	}
	for _, s := range spaces {
		if !lfsync.ValidPath(at) {
			break
		}
		if st, err := os.Lstat(filepath.Join(s.Path, filepath.FromSlash(at))); err == nil && st.IsDir() {
			return contract.LocalProject{SpaceID: s.SpaceID, Path: at, Name: path.Base(at)}, nil
		}
	}
	return contract.LocalProject{}, e.noProject(spaces, name)
}

func (e *Env) noProject(spaces []contract.LocalSpace, name string) error {
	in := "your workspace"
	if len(spaces) > 0 {
		in = e.words().Folder(spaces[0].Path)
	}
	return errors.New(statustext.NoProject(name, in))
}
