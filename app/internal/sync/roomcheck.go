package sync

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
)

// The look at the room before the first upload (state.md §2.6): what of a folder goes to the router, project by project, and
// what has no room there. The rules, the projects and the order are those of the sync itself.

// CheckRoom counts what of the space's folder would go up and compares it with the room that hub tells of. It writes nothing.
// there lists what the router has of the space already, sizes by path; it is asked only when not everything fits.
func CheckRoom(ctx context.Context, space contract.LocalSpace, hub contract.DeploymentStatus, there func(context.Context) (map[string]int64, error)) (contract.RoomCheck, error) {
	free, known := hub.FirstRoom()
	c, err := countRoom(ctx, space, nil)
	if err != nil {
		return contract.RoomCheck{}, err
	}
	has := slices.ContainsFunc(hub.Spaces, func(s contract.Space) bool { return s.SpaceID == space.SpaceID && s.TotalBytes > 0 })
	if known && has && c.bytes > free {
		sizes, err := there(ctx)
		if err != nil {
			return contract.RoomCheck{}, err
		}
		if c, err = countRoom(ctx, space, sizes); err != nil {
			return contract.RoomCheck{}, err
		}
	}
	return c.answer(hub, free, known), nil
}

// roomCount is one count of a folder, by project.
type roomCount struct {
	files, bytes int64
	units        map[string]*roomUnit
	tooLarge     []contract.RoomFile
}

type roomUnit struct {
	files, bytes int64
	usedAt       time.Time
}

// countRoom counts what syncs of the space's folder, but for the files that the router has with the same size (there).
func countRoom(ctx context.Context, space contract.LocalSpace, there map[string]int64) (*roomCount, error) {
	c := &roomCount{units: map[string]*roomUnit{}}
	ps := projects{has: func(string) bool { return false }, git: map[string]bool{}} // the walk tells of each .git before what is beside it
	look := space.Look()
	err := walkMeasured(ctx, space.Path, space.NeverSyncOverrides, func(m *measure) {
		m.rules.kept = func(p string, isDir, _ bool) bool { return look(p, isDir) != contract.KeepNone }
		m.git = func(dir string) { ps.git[dir] = true }
		m.file = func(p string, st localStat) error {
			if st.Size > contract.MaxFileBytes {
				c.tooLarge = append(c.tooLarge, contract.RoomFile{Path: p, Bytes: st.Size})
				return nil
			}
			if size, has := there[p]; has && size == st.Size {
				return nil
			}
			key := ps.of(p, false)
			u := c.units[key]
			if u == nil {
				u = &roomUnit{}
				c.units[key] = u
			}
			bytes := st.Size + contract.BlobOverheadBytes
			if st.Kind == kindSymlink { // a link has no contents to store
				bytes = 0
			}
			u.files, u.bytes = u.files+1, u.bytes+bytes
			c.files, c.bytes = c.files+1, c.bytes+bytes
			if at := time.Unix(0, st.MtimeNs); at.After(u.usedAt) {
				u.usedAt = at
			}
			return nil
		}
	})
	return c, err
}

func (c *roomCount) answer(hub contract.DeploymentStatus, free int64, known bool) contract.RoomCheck {
	out := contract.RoomCheck{Files: c.files, Bytes: c.bytes, Projects: []contract.RoomProject{}, TooLarge: []contract.RoomFile{}}
	if hub.Storage != nil {
		out.Storage = hub.Storage.Kind
	}
	if known {
		out.RoomBytes = &free
	}
	var units []pace.Unit
	for key, u := range c.units {
		units = append(units, pace.Unit{Key: key, Bytes: u.bytes, UsedAt: u.usedAt})
	}
	_, wait := pace.Order(units, pace.Room{Free: free, Known: known})
	out.Fits = known && len(wait) == 0 && len(c.tooLarge) == 0
	// A first copy of files takes about a row for each and one for each started doPieceMaxBytes (D-805).
	rows := c.files + c.bytes/contract.DoPieceMaxBytes
	day := int64(contract.FreeDoRowsWrittenPerDay) * (100 - contract.DoDayMarginPercent) / 100 * (100 - contract.DoWaitReservePercent) / 100
	out.Days = hub.Caps.Plan == contract.PlanFree && rows > day

	for key, u := range c.units {
		waits := slices.ContainsFunc(wait, func(w pace.Unit) bool { return w.Key == key })
		out.Projects = append(out.Projects, contract.RoomProject{Path: key, Files: u.files, Bytes: u.bytes, Waits: waits})
	}
	slices.SortFunc(out.Projects, func(a, b contract.RoomProject) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.Path, b.Path))
	})
	out.Projects, out.More = most(out.Projects, contract.SetupKeepListMax)
	slices.SortFunc(c.tooLarge, func(a, b contract.RoomFile) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.Path, b.Path))
	})
	out.TooLarge, out.TooLargeMore = most(append(out.TooLarge, c.tooLarge...), contract.SyncProblemsMax)
	return out
}

// most are the first n of list, and how many there are besides.
func most[T any](list []T, n int) ([]T, int) {
	n = min(n, len(list))
	return list[:n], len(list) - n
}
