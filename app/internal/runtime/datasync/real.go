//go:build darwin || linux

package datasync

import (
	"context"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/data"
	"github.com/hazemdawahi/lunafold/app/internal/data/disk"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// RealLayer is data.Layer as the loop wants it.
type RealLayer struct {
	*data.Layer
	Keeper contract.DataKeeper
	// Tree says how a space's folder is opened for a look; unavailable when it is not there.
	Tree func(spaceID string) (lfsync.DataTreeOptions, error)
	// Left, when set, gets the files that no manifest can hold after each look, each with the rule that its name breaks.
	Left func(spaceID string, files map[string]string)
}

var _ Layer = RealLayer{}

// Look reads for hours the first time, one file after another, so everything else on this computer comes first.
func (r RealLayer) Look(ctx context.Context, spaceID string, how How) (Look, error) {
	o, err := r.Tree(spaceID)
	if err != nil {
		return Look{}, err
	}
	t, err := lfsync.OpenDataTree(o)
	if err != nil {
		return Look{}, err
	}
	defer t.Close()
	if !how.Now { // somebody waits for that one
		defer calm()()
	}
	l, err := r.Layer.LookAs(ctx, spaceID, t, r.Keeper, data.How(how))
	if err == nil {
		unheard, err := r.unheard(spaceID, l)
		if err != nil {
			return Look{}, err
		}
		if l.Waiting == 0 {
			l.Changes = append(l.Changes, unheard...)
		} else {
			for _, c := range unheard {
				l.Fresh = append(l.Fresh, contract.FreshFile{Path: c.Path, Size: *c.Size, ChangedAt: r.Now().UnixMilli() - *c.AgeMs})
			}
		}
		if r.Left != nil {
			r.Left(spaceID, l.Left)
		}
	}
	return Look{Changes: l.Changes, Needed: l.Needed, Waiting: l.Waiting, Next: l.Next, Again: l.Again, Fresh: l.Fresh, Ordinary: l.Ordinary}, err
}

// unheard are the versions that met a conflict. The layer waits with them until the version of the router is here, and nobody
// brings that one when it was deleted meanwhile: so they are said again after each look. One that lacks files which could not
// be read yet looks the same from here, but the look names it (Look.Part). While anything waits, none is said.
func (r RealLayer) unheard(spaceID string, l data.Look) (out []contract.DataChange, err error) {
	steps, err := r.Steps()
	if err != nil {
		return nil, err
	}
	for s := range r.Held() {
		if s.SpaceID != spaceID || s.Version != 0 || slices.Contains(l.Part, s.Path) || slices.ContainsFunc(l.Changes, func(c contract.DataChange) bool { return c.Path == s.Path }) ||
			slices.ContainsFunc(steps, func(st contract.DataStep) bool { return st.Set.SpaceID == spaceID && st.Set.Path == s.Path }) {
			continue
		}
		h, ok := r.Here(spaceID, s.Path)
		if ok && h.Version == 0 && h.ManifestID == s.ManifestID {
			continue // an older version of what comes (Layer.Older), which nobody has to hear of
		}
		out = append(out, putOf(s, h.Version, r.Now()))
	}
	slices.SortFunc(out, func(a, b contract.DataChange) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// Tracked reports whether git tracks a file of size bytes that is, or would be, at a space path (Options.Tracked): this device's
// rules call it data for its size alone.
func (r RealLayer) Tracked(spaceID, path string) bool {
	o, err := r.Tree(spaceID)
	if err != nil {
		return false
	}
	rules, err := lfsync.OpenOwnRules(context.Background(), o)
	if err != nil {
		return false
	}
	defer rules.Close()
	big, err := rules.Takes(path, contract.MaxFileBytes+1)
	if err != nil || !big {
		return false
	}
	small, err := rules.Takes(path, 1)
	return err == nil && !small
}

// RealStore is disk.Store as the loop wants it.
type RealStore struct{ *disk.Store }

var _ Store = RealStore{}

// Restore takes the newest version of set's path with set's manifest out of the trash.
func (r RealStore) Restore(ctx context.Context, set contract.DataSet) error {
	trash, err := r.Trash()
	if err != nil {
		return err
	}
	for _, t := range trash {
		if t.Set.SpaceID == set.SpaceID && t.Set.Path == set.Path && t.Set.ManifestID == set.ManifestID {
			_, err := r.Store.Restore(ctx, t.ID)
			return err
		}
	}
	return contract.NewError(contract.CodeNotFound, "the version is not in the trash")
}

// Free adds up the free bytes of the disks that these folders are on, for Options.Free.
func Free(dirs ...string) (sum int64) {
	for _, dir := range dirs {
		var fs unix.Statfs_t
		if unix.Statfs(dir, &fs) == nil {
			sum += int64(fs.Bavail) * int64(fs.Bsize)
		}
	}
	return sum
}

// Disks asks for the room of each space. Two that say the same size, and the same free bytes give or take a batch, are on one
// disk (data.md §5.5). Of the trash gives way what a machine deleted or replaced (data.md §5.6): the clean-up goes on before a
// version is refused for want of room.
func (r RealStore) Disks(spaceIDs []string) ([]contract.DataDisk, error) {
	out := []contract.DataDisk{}
	yields := map[string]int64{}
	trash, failed := r.Trash()
	for _, t := range trash {
		if t.Machine {
			yields[t.Set.SpaceID] += t.Set.Size
		}
	}
spaces:
	for _, id := range spaceIDs {
		room, err := r.Room(id)
		if err != nil {
			if !contract.IsCode(err, contract.CodeUnavailable) && !contract.IsCode(err, contract.CodeNotFound) {
				failed = err
			}
			continue
		}
		for i := range out {
			if d := room.Free - out[i].Free; room.Total == out[i].Total && max(d, -d) < contract.DataBatchBytes {
				out[i].SpaceIDs = append(out[i].SpaceIDs, id)
				continue spaces
			}
		}
		out = append(out, contract.DataDisk{SpaceIDs: []string{id}, Free: room.Free, Total: room.Total, Reserve: room.Reserve,
			Promised: room.Promised, Trash: room.Trash})
	}
	if len(out) == 0 {
		return nil, failed // one that cannot be read does not hide the others
	}
	for i := range out {
		for _, id := range out[i].SpaceIDs {
			out[i].Yields += yields[id]
		}
		out[i].Yields = min(out[i].Yields, out[i].Trash) // versions share bytes
	}
	return out, nil
}
