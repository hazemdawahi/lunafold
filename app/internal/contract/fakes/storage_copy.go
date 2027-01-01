package fakes

import (
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Copy is another store with the same state: the storage of a hub as it was at this moment, or one that shows a machine something else
// than the others see.
func (s *Storage) Copy() *Storage {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := *s
	sh := *s.shared
	c.mu, c.shared = &sync.Mutex{}, &sh
	c.blobs, c.idem, c.failures = maps.Clone(s.blobs), maps.Clone(s.idem), map[string][]error{}
	sh.newerOn, sh.leases, sh.guards = maps.Clone(sh.newerOn), maps.Clone(sh.leases), maps.Clone(sh.guards)
	sh.deletes, sh.caseSensitive, sh.room = maps.Clone(sh.deletes), maps.Clone(sh.caseSensitive), maps.Clone(sh.room)
	sh.now, sh.knowsData = maps.Clone(sh.now), maps.Clone(sh.knowsData)
	c.spaces = map[string]*nsState{}
	for id, n := range s.spaces {
		m := *n
		m.entries, m.log, m.deleted = maps.Clone(n.entries), slices.Clone(n.log), maps.Clone(n.deleted)
		m.locks, m.gone, m.history = maps.Clone(n.locks), maps.Clone(n.gone), map[string][]contract.HistoryVersion{}
		for p, v := range n.history {
			m.history[p] = slices.Clone(v)
		}
		c.spaces[id] = &m
	}
	return &c
}

// SetUnchecked makes it the hub of somebody who took over the account: it takes a commit whatever its base and its signatures say.
func (s *Storage) SetUnchecked(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shared.unchecked = on
}

// Records are the commits of a namespace after since, as the feed has them.
func (s *Storage) Records(ns string, since int64) (out []contract.ChangeRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.ns(ns).log {
		if r.Seq > since {
			out = append(out, r)
		}
	}
	return out
}

// GoBack gives this store the state of was, for everybody who has a view of it: the hub's storage was put back to an older day.
func (s *Storage) GoBack(was *Storage) {
	old := was.Copy()
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.spaces)
	maps.Copy(s.spaces, old.spaces)
	clear(s.idem)
	maps.Copy(s.idem, old.idem)
}

// Lose takes p and all below it out of what is there, as a storage that lost them: no record says so, and no delete.
func (s *Storage) Lose(ns, p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.ns(ns).entries, func(q string, _ contract.Entry) bool { return q == p || strings.HasPrefix(q, p+"/") })
}
