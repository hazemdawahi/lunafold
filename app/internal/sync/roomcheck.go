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
// there lists the files that the router has of the space already; it is asked only when not everything fits.
func CheckRoom(ctx context.Context, space contract.LocalSpace, hub contract.DeploymentStatus, there func(context.Context) (map[string]contract.Entry, error)) (contract.RoomCheck, error) {
	free, known := hub.FirstRoom()
	c, err := countRoom(ctx, space, nil)
	if err != nil {
		return contract.RoomCheck{}, err
	}
	has := slices.ContainsFunc(hub.Spaces, func(s contract.Space) bool { return s.SpaceID == space.SpaceID && s.TotalBytes > 0 })
	if known && has && c.bytes > free {
		entries, err := there(ctx)
		if err != nil {
			return contract.RoomCheck{}, err
		}
		if c, err = countRoom(ctx, space, entries); err != nil {
			return contract.RoomCheck{}, err
		}
	}
	return c.answer(hub, free, known), nil
}

// roomCount is one count of a folder: by project, and by what goes up as one.
type roomCount struct {
	files, bytes    int64
	git             bool // a repository is in it
	projects, units roomUnits
	tooLarge        []contract.RoomFile
	left            []contract.RoomLeft
}

type roomUnit struct {
	files, bytes int64
	usedAt       time.Time
	project      string
	alone        bool // it goes after the projects (alone.go): a file of aloneBytes or more, or a .git with one in it
}

type roomUnits map[string]*roomUnit

func (us roomUnits) add(key string, by roomUnit) {
	u := us[key]
	if u == nil {
		u = &roomUnit{project: by.project}
		us[key] = u
	}
	u.files, u.bytes, u.alone = u.files+by.files, u.bytes+by.bytes, u.alone || by.alone
	if by.usedAt.After(u.usedAt) {
		u.usedAt = by.usedAt
	}
}

// countRoom counts what syncs of the space's folder, but for the files that the router has as they are here (there).
func countRoom(ctx context.Context, space contract.LocalSpace, there map[string]contract.Entry) (*roomCount, error) {
	c := &roomCount{projects: roomUnits{}, units: roomUnits{}}
	stores := roomUnits{}                                                           // each .git by itself, until it is known whether a big file is in it
	ps := projects{has: func(string) bool { return false }, git: map[string]bool{}} // the walk tells of each .git before what is beside it
	look := space.Look()
	err := walkMeasured(ctx, space.Path, space.NeverSyncOverrides, func(m *measure) {
		m.rules.kept = func(p string, isDir, _ bool) bool { return look(p, isDir) != contract.KeepNone }
		m.git = func(dir string) { ps.git[dir], c.git = true, true }
		m.left = func(p string, why contract.RoomWhy) { c.left = append(c.left, contract.RoomLeft{Path: p, Why: why}) }
		m.file = func(p string, st localStat) error {
			if st.Size > maxFileBytes {
				c.tooLarge = append(c.tooLarge, contract.RoomFile{Path: p, Bytes: st.Size})
				return nil
			}
			if e, has := there[p]; has && e.Size == st.Size && e.MtimeMs == st.MtimeNs/1e6 {
				return nil
			}
			f := roomUnit{files: 1, bytes: carriedCost(st.Size), usedAt: time.Unix(0, st.MtimeNs), project: ps.of(p, false), alone: st.Size >= aloneBytes}
			if st.Kind == kindSymlink { // a link has no contents to store
				f.bytes = 0
			}
			c.files, c.bytes = c.files+1, c.bytes+f.bytes
			c.projects.add(f.project, f)
			if g, _, in := gitDirOf(p); in {
				stores.add(g, f)
			} else if f.alone {
				c.units.add(p, f)
			} else {
				c.units.add(f.project, f)
			}
			return nil
		}
	})
	for g, u := range stores {
		if !u.alone {
			g = u.project
		}
		c.units.add(g, *u)
	}
	return c, err
}

// waiting is what has no room when all goes up in the order of the sync (sendFirst).
func (c *roomCount) waiting(free int64) []contract.RoomFile {
	out := []contract.RoomFile{}
	for _, alone := range []bool{false, true} {
		var units []pace.Unit
		for key, u := range c.units {
			if u.alone == alone {
				units = append(units, pace.Unit{Key: key, Bytes: u.bytes, UsedAt: u.usedAt})
			}
		}
		send, wait := pace.Order(units, pace.Room{Free: free, Known: true})
		for _, u := range send {
			free -= u.Bytes
		}
		for _, u := range wait {
			out = append(out, contract.RoomFile{Path: u.Key, Bytes: u.Bytes})
		}
	}
	return out
}

func (c *roomCount) answer(hub contract.DeploymentStatus, free int64, known bool) contract.RoomCheck {
	out := contract.RoomCheck{Files: c.files, Bytes: c.bytes, Git: c.git, Projects: []contract.RoomProject{}, Waiting: []contract.RoomFile{},
		TooLarge: []contract.RoomFile{}, Left: []contract.RoomLeft{}}
	if hub.Storage != nil {
		out.Storage = hub.Storage.Kind
	}
	if known {
		out.RoomBytes = &free
		out.Waiting = c.waiting(free)
	}
	out.Fits = known && len(out.Waiting)+len(c.tooLarge)+len(c.left) == 0
	// A first copy of files takes about a row for each and one for each started doPieceMaxBytes (D-805).
	rows := c.files + c.bytes/contract.DoPieceMaxBytes
	day := int64(contract.FreeDoRowsWrittenPerDay) * (100 - contract.DoDayMarginPercent) / 100 * (100 - contract.DoWaitReservePercent) / 100
	out.Days = hub.Caps.Plan == contract.PlanFree && rows > day

	for key, u := range c.projects {
		out.Projects = append(out.Projects, contract.RoomProject{Path: key, Files: u.files, Bytes: u.bytes})
	}
	slices.SortFunc(out.Projects, func(a, b contract.RoomProject) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.Path, b.Path))
	})
	out.Projects, out.More = most(out.Projects, contract.SetupKeepListMax)
	for i, p := range out.Projects {
		inside := 0
		for other := range c.projects {
			if p.Path != "" && other != p.Path && isUnder(other, p.Path) {
				inside++
			}
		}
		if inside > 0 {
			out.Projects[i].Inside = &inside
		}
	}
	bySize := func(a, b contract.RoomFile) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.Path, b.Path))
	}
	slices.SortFunc(out.Waiting, bySize)
	out.Waiting, out.WaitingMore = most(out.Waiting, contract.SyncProblemsMax)
	slices.SortFunc(c.tooLarge, bySize)
	out.TooLarge, out.TooLargeMore = most(append(out.TooLarge, c.tooLarge...), contract.SyncProblemsMax)
	slices.SortFunc(c.left, func(a, b contract.RoomLeft) int { return cmp.Compare(a.Path, b.Path) })
	out.Left, out.LeftMore = most(append(out.Left, c.left...), contract.SyncProblemsMax)
	return out
}

// most are the first n of list, and how many there are besides.
func most[T any](list []T, n int) ([]T, int) {
	n = min(n, len(list))
	return list[:n], len(list) - n
}
