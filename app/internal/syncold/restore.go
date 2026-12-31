package sync

import (
	"context"
	"maps"
	"net/url"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var (
	_ contract.RestoreTeller = (*Syncer)(nil)
	_ contract.DeviceLister  = (*HTTPStorage)(nil)
)

// backCounts is what is back of a space, guarded by engine.mu: the engine's last count, and what came since.
type backCounts struct {
	projects []contract.ProjectRestore
	missing  map[string]missingFile // not here yet, by path
	listed   bool
	at       time.Time
	asked    bool // the engine counts again at its next chance
}

type missingFile struct {
	project int // in backCounts.projects
	size    int64
}

// backEvery is the least time between two counts of a space: each one looks at every record.
const backEvery = time.Second

// RestoreProjects implements contract.RestoreTeller (state.md §13.8). It tells the last count and has the engines count
// again, so the first answer has nothing yet.
func (s *Syncer) RestoreProjects() (projects []contract.ProjectRestore, listed bool) {
	engines := s.engineList()
	listed = len(engines) > 0
	for _, e := range engines {
		e.mu.Lock()
		projects, listed = append(projects, e.back.projects...), listed && e.back.listed
		ask := !e.back.asked && e.clock().Now().Sub(e.back.at) >= backEvery
		e.back.asked = e.back.asked || ask
		e.mu.Unlock()
		if ask {
			e.post(func(context.Context) { e.countBack() })
		}
	}
	return projects, listed
}

// countBack counts the files that are stored and that this computer takes, by project. The engine's goroutine calls it.
func (e *engine) countBack() {
	in := e.projects()
	has := in.has
	in.has = func(dir string) bool { return e.coming[joinPath(dir, ".git")] != nil || has(dir) }
	b := backCounts{missing: map[string]missingFile{}, listed: e.meta.Materialized || e.coming != nil, at: e.clock().Now()}
	index := map[string]int{}
	add := func(p string, kind contract.EntryKind, size, used int64, here bool) {
		if kind == contract.EntryDir {
			return
		}
		u := in.of(p, false)
		i, ok := index[u]
		if !ok {
			i = len(b.projects)
			index[u], b.projects = i, append(b.projects, contract.ProjectRestore{SpaceID: e.ns, Path: u})
		}
		c := &b.projects[i]
		c.Files++
		if _, inner, _ := gitDirOf(p); inner == "" { // git writes files of its own at any time, also on a computer that just got them
			c.Used = max(c.Used, used)
		}
		if here || e.reviewHeld(p) {
			c.Here++
		} else {
			c.Left += size
			b.missing[p] = missingFile{i, size}
		}
	}
	// What this disk can never hold is no part of a count: it is named, once for a whole folder.
	skipped, refused := e.skippedChanges(), map[string]bool{}
	never := func(p string) bool {
		for ; p != "" && len(skipped) > 0; p = parentOf(p) {
			if neverHere(skipped[p].Rule) {
				refused[p] = true
				return true
			}
		}
		return false
	}
	for p, r := range e.recs {
		if !r.observed() && (baseOf(p) == ".git" && r.Kind == contract.EntryFile || treeEntry(p) != "") {
			continue // skipped for good, since it points outside the synced folders (state.md §12.1)
		}
		if r.remote() && (r.observed() || !e.leftOut(p) && !never(p)) {
			add(p, r.Kind, r.Size, r.Local.MtimeNs/int64(time.Millisecond), r.observed())
		}
	}
	for p, en := range e.coming {
		if e.recs[p] == nil && !e.leftOut(p) {
			add(p, en.Kind, en.Size, en.MtimeMs, false)
		}
	}
	for p, it := range e.deferred {
		if it.entry != nil && e.recs[p] == nil && e.coming[p] == nil {
			add(p, it.entry.Kind, it.entry.Size, it.entry.MtimeMs, false)
		}
	}
	if len(refused) > 0 {
		i, ok := index[""]
		if !ok {
			i, b.projects = len(b.projects), append(b.projects, contract.ProjectRestore{SpaceID: e.ns})
		}
		b.projects[i].Refused = slices.Sorted(maps.Keys(refused))
	}
	e.mu.Lock()
	e.back = b
	e.mu.Unlock()
}

// leftOut reports whether this computer's rules leave the file p in the router.
func (e *engine) leftOut(p string) bool {
	return e.downRules != nil && e.downRules.decide(p, false).excluded
}

// isBack notes that the file at p came: a first copy is one long round, in which nobody can count again.
func (e *engine) isBack(p string, here bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if m, ok := e.back.missing[p]; ok && here {
		delete(e.back.missing, p)
		c := &e.back.projects[m.project] // RestoreProjects gave copies away
		c.Here++
		c.Left -= m.size
	}
}

// ListSessions reads every page of GET /v1/sessions: a new computer asks where the stored sessions were at work.
func (s *HTTPStorage) ListSessions(ctx context.Context) ([]contract.SessionSummary, error) {
	var all []contract.SessionSummary
	for cursor := ""; ; {
		q := url.Values{}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var page contract.SessionsPage
		if err := s.getJSON(ctx, "/v1/sessions", q, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Sessions...)
		if page.NextCursor == nil || *page.NextCursor == "" || *page.NextCursor == cursor {
			return all, nil
		}
		cursor = *page.NextCursor
	}
}

// comingOf are the entries that a first copy brings, by path.
func comingOf(items []applyItem) map[string]*contract.Entry {
	out := make(map[string]*contract.Entry, len(items))
	for _, it := range items {
		if it.entry != nil {
			out[it.path] = it.entry
		}
	}
	return out
}
