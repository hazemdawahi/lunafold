package daemon

import (
	"cmp"
	"context"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// openKept reads the list of the folders that are kept on one computer, before anything can sync. A list that was lost is
// written again from the marks in the folders.
func (d *Daemon) openKept() error {
	st, err := keephere.Open(d.opts.Paths.Root)
	if err != nil {
		return err
	}
	d.cmu.Lock()
	d.kept = st
	d.cfg.Spaces = withKept(d.cfg.Spaces, st)
	d.cmu.Unlock()
	if err := st.Find(d.spaces()); err != nil { // the marks hold without the list
		d.log.Warn("the list of folders that stay on this computer was not written", "err", logsafe.Err(err))
	}
	return nil
}

func withKept(spaces []contract.LocalSpace, kept contract.KeptFolders) []contract.LocalSpace {
	spaces = slices.Clone(spaces)
	for i := range spaces {
		spaces[i].Kept = kept
	}
	return spaces
}

func (d *Daemon) keepHere() *node.KeepConfig {
	return &node.KeepConfig{Store: d.kept, Quiet: d.values.Quiet, Changed: func() {
		if d.watch != nil {
			d.watch.notify()
		}
		d.list.wake()
		d.jobs.Changed()
		d.values.Changed() // what was edited while the folder was private goes at once
	}}
}

// syncs are the projects of the file sync, but for those that are kept on one computer: what a computer gets ready, lists and
// reports is about the others.
func (d *Daemon) syncs(t contract.RestoreTeller) (projects []contract.ProjectRestore, listed bool) {
	all, listed := t.RestoreProjects()
	looks := map[string]func(string, bool) contract.KeepState{}
	for _, s := range d.spaces() {
		looks[s.SpaceID] = s.Look()
	}
	return slices.DeleteFunc(slices.Clone(all), func(p contract.ProjectRestore) bool {
		look := looks[p.SpaceID]
		return look != nil && look(p.Path, true) != contract.KeepNone
	}), listed
}

// outside reports whether a path of a space is kept on one computer.
func (d *Daemon) outside(spaceID, rel string) bool {
	return slices.ContainsFunc(d.spaces(), func(s contract.LocalSpace) bool { return s.SpaceID == spaceID && s.Outside(rel) })
}

// Projects is GET /v1/projects: what syncs as one, the last used first, and what is kept on one computer. It asks nobody.
func (b *backend) Projects(context.Context) contract.LocalProjects {
	d := b.d
	keeps, out := d.Node.Keeps(), []contract.LocalProject{}
	listed, servers := keeps.Listed(), keeps.Servers()
	entries := d.kept.List()
	for _, s := range d.spaces() {
		at := map[string]bool{}
		dir := func(p string) string { return filepath.Join(s.Path, filepath.FromSlash(p)) }
		hub := func(p string) (*contract.Project, bool) { // what the workspace has at a path
			i := slices.IndexFunc(listed, func(h contract.Project) bool {
				return h.SpaceID == s.SpaceID && contract.WideKey(h.Root) == contract.WideKey(p)
			})
			if i >= 0 {
				return &listed[i], true
			}
			return nil, d.sameName(s.SpaceID, p)
		}
		add := func(p contract.LocalProject, used int64) {
			key := contract.WideKey(p.Path)
			if p.Path == "" || at[key] {
				return
			}
			at[key] = true
			p.SpaceID, p.Name, p.Missing = s.SpaceID, path.Base(p.Path), !isDir(dir(p.Path))
			h, there := hub(p.Path)
			if p.SameName = there && p.Place == contract.PlaceHere && !p.HubCopy && !p.Stopping; !p.SameName && h != nil && h.LastActivityAt != nil {
				used = max(used, *h.LastActivityAt)
			}
			if used > 0 {
				p.LastActivityAt = &used
			}
			out = append(out, p)
		}
		for _, own := range []bool{true, false} { // the owner's own word first
			for _, f := range entries {
				if f.SpaceID != s.SpaceID || (f.By == nil) != own {
					continue
				}
				p := contract.LocalProject{Path: f.Path, Place: contract.PlaceHere, HubCopy: f.HubPath != ""}
				switch {
				case keeps.Goes(f):
					p.Place, p.HubCopy = contract.PlaceComing, false
				case f.By != nil:
					p.Place, p.DeviceName, p.HubCopy = contract.PlaceElsewhere, cmp.Or(f.By.Name, "another computer"), true
				case f.State == contract.KeepStopping:
					why := keeps.Why(f.ID)
					p.Stopping, p.HubCopy, p.Reason, p.ReasonDevice = true, false, why.Reason, why.Device
				}
				add(p, usedAt(dir(f.Path)))
			}
		}
		for _, f := range entries { // the old places of a folder stay here too
			if f.SpaceID != s.SpaceID || f.By != nil {
				continue
			}
			for _, p := range node.OldPlaces(f) {
				_, there := hub(p)
				if node.Stands(s.Path, p) || there && p != f.HubPath && !isDir(dir(p)) { // a new folder, or the workspace's project of that name
					add(contract.LocalProject{Path: p, Place: contract.PlaceHere, HubCopy: p == f.HubPath}, usedAt(dir(p)))
				}
			}
		}
		look := s.Look()
		for _, u := range d.units(s.SpaceID) {
			if look(u.Path, true) != contract.KeepNone {
				continue
			}
			p := contract.LocalProject{Path: u.Path, Place: contract.PlaceAll, Servers: servers}
			if u.Coming {
				p.Place, p.Servers = contract.PlaceComing, nil
			}
			add(p, u.UsedAt)
		}
	}
	used := func(p contract.LocalProject) int64 {
		if p.LastActivityAt == nil {
			return 0
		}
		return *p.LastActivityAt
	}
	slices.SortStableFunc(out, func(a, b contract.LocalProject) int {
		return cmp.Or(cmp.Compare(used(b), used(a)), cmp.Compare(a.Path, b.Path))
	})
	return contract.LocalProjects{Projects: out}
}

// units are the projects of a space that sync.
func (d *Daemon) units(spaceID string) []lfsync.Unit {
	if t, ok := d.Node.Syncer.(interface{ Units(ns string) []lfsync.Unit }); ok {
		return t.Units(spaceID)
	}
	return nil
}

// sameName reports whether the router has files at a path of a space that never were those of the folder here.
func (d *Daemon) sameName(spaceID, at string) bool {
	t, ok := d.Node.Syncer.(interface{ SameName(ns, path string) bool })
	return ok && t.SameName(spaceID, at)
}

func isDir(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.IsDir()
}

// usedAt is when somebody last worked in a folder that the file sync does not look at, as far as the folder itself says it.
func usedAt(dir string) (ms int64) {
	for _, name := range []string{"", ".git/index", ".git/logs/HEAD"} {
		if st, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); err == nil && st.ModTime().Before(time.Now()) {
			ms = max(ms, st.ModTime().UnixMilli())
		}
	}
	return ms
}

// KeepProject is POST /v1/projects/keep.
func (b *backend) KeepProject(ctx context.Context, r contract.LocalProjectRequest) (contract.KeepAnswer, error) {
	return b.d.Node.Keeps().Keep(ctx, r.SpaceID, r.Path)
}

// SyncAgain is POST /v1/projects/sync-again, with the person's yes.
func (b *backend) SyncAgain(ctx context.Context, r contract.LocalProjectRequest) error {
	said, err := b.d.allowed(ctx, contract.HereAsk{Kind: contract.HereSyncAgain, SpaceID: r.SpaceID, Path: r.Path}, r.Yes)
	if err != nil {
		return err
	}
	if said != nil {
		r.Path = said.Path // the folder that he saw
	}
	return b.d.Node.Keeps().SyncAgain(ctx, r.SpaceID, r.Path)
}

// KeepOffline writes a click down while no daemon runs, before the first one or after a stop: the next one goes on with it. The
// daemon's lock is held meanwhile, so that none starts with the list of before.
func KeepOffline(p config.Paths, spaces []contract.LocalSpace, spaceID, at string, now time.Time) error {
	i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == spaceID })
	if i < 0 || !lfsync.ValidPath(at) {
		return node.NoProject(contract.LocalSpace{}, at)
	}
	s := spaces[i]
	at, err := node.Whole(s, at)
	if err != nil {
		return err
	}
	if !isDir(filepath.Join(s.Path, filepath.FromSlash(at))) {
		return node.NoProject(s, at)
	}
	if err := p.EnsureDirs(); err != nil {
		return err
	}
	release, err := lockDaemon(p.Lock)
	if err != nil {
		return err
	}
	defer release()
	st, err := keephere.Open(p.Root)
	if err != nil {
		return err
	}
	if err := st.Find(spaces); err != nil {
		return err
	}
	if slices.ContainsFunc(st.List(), func(f keephere.Folder) bool {
		is := func(p string) bool { return contract.WideKey(p) == contract.WideKey(at) }
		return f.By == nil && f.SpaceID == s.SpaceID && (is(f.Path) || slices.ContainsFunc(node.OldPlaces(f), is))
	}) {
		return nil
	}
	f, err := st.Keep(s.Path, keephere.Folder{SpaceID: s.SpaceID, Path: at, HubPath: at, Since: now.UnixMilli(), State: contract.KeepStopping})
	if f.ID == "" {
		return err
	}
	return nil // the list holds alone; the file sync writes a mark that is missing
}
