package agentstate

import (
	"context"
	"maps"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// standing is what the namespace's status is worked out from (config.md §3, D-680); it is under Sync.mu.
type standing struct {
	unsent   map[string]int64 // the files that are not in the router yet, by logical path: since when
	later    map[string]bool  // those of them that this pass leaves to a later one
	looked   bool             // a pass that looked at every file has ended without an error
	lastSync int64
	told     contract.NamespaceSyncStatus // as OnStatus was called last, and when
	toldAt   time.Time
}

// owe notes the files of puts as not in the router yet, each from the moment it was found. Older sessions are waiting.
func (s *Sync) owe(ctx context.Context, puts []put) {
	if len(puts) == 0 || isOlder(ctx) {
		return
	}
	now := s.clock.Now().UnixMilli()
	s.mu.Lock()
	if s.stand.unsent == nil {
		s.stand.unsent = map[string]int64{}
	}
	for _, p := range puts {
		if _, ok := s.stand.unsent[p.change.Path]; !ok {
			s.stand.unsent[p.change.Path] = now
		}
	}
	s.mu.Unlock()
	s.tell()
}

// oweLater notes f, which changed and goes up only when its session rests.
func (s *Sync) oweLater(ctx context.Context, f contract.StateFile) {
	s.mu.Lock()
	note(&s.stand.later, f.LogicalPath, true)
	s.mu.Unlock()
	s.owe(ctx, []put{{change: contract.Change{Path: f.LogicalPath}}})
}

// settled takes the files of puts out again: the router has them, or they stay here.
func (s *Sync) settled(puts []put) {
	s.mu.Lock()
	for _, p := range puts {
		delete(s.stand.unsent, p.change.Path)
	}
	s.mu.Unlock()
	s.tell()
}

// oweSetup is for a pass that may not commit the config class now: it only notes which of files changed.
func (s *Sync) oweSetup(ctx context.Context, files []contract.StateFile) {
	if !s.setupDue() {
		return // the first copy, which waiting tells
	}
	s.partly = true
	var puts []put
	for _, f := range files {
		if f.DevicePath == "" || f.Skip != "" || s.st.Skipped[f.LogicalPath] != nil {
			continue
		}
		if info, err := s.devLstat(f.DevicePath); err == nil && !sameStat(info, s.st.Files[f.LogicalPath], f.DevicePath) {
			puts = append(puts, put{change: contract.Change{Path: f.LogicalPath}})
		}
	}
	s.owe(ctx, puts)
}

// clean ends a pass that looked at every file and had no error: only such a pass ends an earlier one. With partly some
// step was put off, and what it owes stays, as what the pass left for later does.
func (s *Sync) clean() {
	s.mu.Lock()
	s.lastErr = nil
	if !s.partly {
		s.stand.looked = true
		maps.DeleteFunc(s.stand.unsent, func(lp string, _ int64) bool { return !s.stand.later[lp] })
	}
	s.mu.Unlock()
}

// Status is the namespace state for device.status.
func (s *Sync) Status() []contract.NamespaceSyncStatus {
	ready := s.connected()
	s.mu.Lock()
	defer s.mu.Unlock()
	return []contract.NamespaceSyncStatus{s.statusLocked(ready)}
}

func (s *Sync) connected() bool {
	return s.deps.Router != nil && s.deps.Router.State() == contract.ConnReady
}

// statusLocked is Status; ready: the router is connected. The caller holds mu.
func (s *Sync) statusLocked(ready bool) contract.NamespaceSyncStatus {
	st := contract.NamespaceSyncStatus{Namespace: s.ns, State: contract.SyncIdle, AppliedSeq: s.applied,
		PendingUploads: int64(len(s.stand.unsent)) + s.older.up, PendingDownloads: s.pendingDn + s.cfgLeft + s.older.down}
	if max(s.known, s.applied) < s.head {
		st.PendingDownloads = max(st.PendingDownloads, 1)
	}
	switch {
	case s.lastErr != nil:
		e := *s.lastErr
		st.LastError, st.State = &e, contract.SyncError
	case st.PendingUploads > 0 || st.PendingDownloads > 0 || !s.stand.looked:
		st.State = contract.SyncSyncing
	}
	for _, since := range s.stand.unsent {
		if st.OldestPendingAt == nil || since < *st.OldestPendingAt {
			st.OldestPendingAt = &since
		}
	}
	for _, w := range []*contract.SyncWaiting{s.setup.waits, s.older.waits} {
		if w == nil {
			continue
		}
		c := *w
		if st.Waiting != nil {
			c = *st.Waiting
			c.Files, c.Bytes = c.Files+w.Files, c.Bytes+w.Bytes
		}
		st.Waiting = &c
	}
	if st.Waiting != nil {
		st.PendingUploads += st.Waiting.Files
	} else if st.State == contract.SyncIdle && ready {
		s.stand.lastSync = s.clock.Now().UnixMilli()
	}
	if at := s.stand.lastSync; at > 0 {
		st.LastSyncAt = &at
	}
	return st
}

// tell calls OnStatus when the status changed since the last call: news at once, numbers alone at most once in
// FileSyncDebounceMs, and the end of the next pass has what was left out. The caller does not hold mu.
func (s *Sync) tell() {
	ready := s.connected()
	s.mu.Lock()
	st, old, now := s.statusLocked(ready), s.stand.told, s.clock.Now()
	news := st.State != old.State || st.LastError != nil && old.LastError != nil && st.LastError.Code != old.LastError.Code ||
		(st.Waiting == nil) != (old.Waiting == nil) || st.Waiting != nil && st.Waiting.For != old.Waiting.For
	counts := st.PendingUploads != old.PendingUploads || st.PendingDownloads != old.PendingDownloads
	if !news && (!counts || now.Sub(s.stand.toldAt) < contract.FileSyncDebounceMs*time.Millisecond) {
		s.mu.Unlock()
		return
	}
	s.stand.told, s.stand.toldAt = st, now
	s.mu.Unlock()
	if s.deps.OnStatus != nil {
		s.deps.OnStatus(s.ns)
	}
}

// setDown notes how many files of others are still to come, setCfgLeft how many of the setup.
func (s *Sync) setDown(n int64) {
	s.mu.Lock()
	s.pendingDn = n
	s.mu.Unlock()
}

func (s *Sync) setCfgLeft(n int64) {
	s.mu.Lock()
	s.cfgLeft = n
	s.mu.Unlock()
	s.tell()
}
