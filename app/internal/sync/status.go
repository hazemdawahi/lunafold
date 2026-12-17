package sync

import (
	"errors"
	"maps"
	"sort"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// statusData is the published view of an engine, guarded by engine.mu.
type statusData struct {
	state       contract.SyncState
	pendingUp   int64
	pendingDown int64
	lastErr     *contract.ErrorBody
	warnings    map[string]contract.Warning
	guards      []contract.LocalGuard
	reviews     []ReviewItem
	flushCopies []string
	pending     []string
	lastSyncAt  int64
	// noSpace: a remote version waits because the disk is full (Apply and WaitApplied fail fast).
	noSpace bool
}

// SpaceReport is the per-space status beyond contract.NamespaceSyncStatus: the daemon's
// DaemonSpaceStatus and guards (config.md §3), device.status warnings, and the review queue.
type SpaceReport struct {
	SpaceID          string
	Path             string
	State            contract.SyncState
	AppliedSeq       int64
	PendingUploads   int64
	PendingDownloads int64
	LastSyncAt       *int64
	LastError        *contract.ErrorBody
	Guards           []contract.LocalGuard
	Warnings         []contract.Warning
	Reviews          []ReviewItem
}

func (e *engine) status() contract.NamespaceSyncStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	return contract.NamespaceSyncStatus{Namespace: e.ns, AppliedSeq: e.applied, PendingUploads: e.st.pendingUp,
		PendingDownloads: e.st.pendingDown, LastError: e.st.lastErr}
}

func (e *engine) report() SpaceReport {
	e.mu.Lock()
	defer e.mu.Unlock()
	r := SpaceReport{SpaceID: e.ns, Path: e.root, State: e.st.state, AppliedSeq: e.applied,
		PendingUploads: e.st.pendingUp, PendingDownloads: e.st.pendingDown, LastError: e.st.lastErr,
		Guards: append([]contract.LocalGuard(nil), e.st.guards...), Reviews: append([]ReviewItem(nil), e.st.reviews...)}
	if e.st.lastSyncAt > 0 {
		v := e.st.lastSyncAt
		r.LastSyncAt = &v
	}
	keys := make([]string, 0, len(e.st.warnings))
	for k := range e.st.warnings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		r.Warnings = append(r.Warnings, e.st.warnings[k])
	}
	return r
}

// publish copies the loop-owned state into the status fields.
func (e *engine) publish() {
	guards := []contract.LocalGuard{}
	if e.rootIssue != "" {
		var n int64
		for _, r := range e.recs {
			if r.observed() && r.Kind != contract.EntryDir {
				n++
			}
		}
		guards = append(guards, contract.LocalGuard{SpaceID: e.ns, Reason: contract.LocalGuardRootMissing, DeleteCount: n})
	}
	// Every held guard is one the router holds (409 mass_delete_guard): it keeps the router's reason.
	for _, g := range e.meta.Guards {
		id, reason := g.ConfirmationID, g.Reason
		if reason == "" {
			reason = string(contract.GuardServerThreshold) // an answer without a reason
		}
		guards = append(guards, contract.LocalGuard{SpaceID: e.ns, Reason: reason, DeleteCount: g.DeleteCount, ConfirmationID: &id})
	}
	reviews := e.reviewList()
	var pendingDown int64
	for range e.deferred {
		pendingDown++
	}
	pending := make([]string, 0, len(e.pending))
	for _, c := range e.pending {
		pending = append(pending, c.path)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.st.guards, e.st.reviews, e.st.pending = guards, reviews, pending
	e.st.pendingUp, e.st.pendingDown = int64(len(e.pending)), pendingDown
	if full := len(e.noSpace) > 0; full != e.st.noSpace {
		e.st.noSpace = full
		if full { // wake WaitApplied callers
			close(e.appliedCh)
			e.appliedCh = make(chan struct{})
		}
	}
	switch {
	case e.paused != "":
		e.st.state = contract.SyncPaused
	case e.rootIssue != "":
		e.st.state = contract.SyncPausedRootMissing
	case len(e.meta.Guards) > 0:
		e.st.state = contract.SyncGuardPending
	case e.st.lastErr != nil:
		e.st.state = contract.SyncError
	case e.st.pendingUp > 0 || e.st.pendingDown > 0:
		e.st.state = contract.SyncSyncing
	default:
		e.st.state = contract.SyncIdle
	}
}

func (e *engine) setLastError(err error) {
	var body *contract.ErrorBody
	if err != nil {
		var ce *contract.Error
		if !errors.As(err, &ce) {
			ce = contract.NewError(contract.CodeInternal, err.Error())
		}
		b := ce.Body()
		body = &b
	}
	e.mu.Lock()
	e.st.lastErr = body
	if body == nil {
		e.st.lastSyncAt = e.clock().Now().UnixMilli()
	}
	e.mu.Unlock()
}

func warnKey(code contract.WarningCode, key string) string { return string(code) + "\x00" + key }

// warn sets a warning (replacing one with the same code and key).
func (e *engine) warn(code contract.WarningCode, key, message string, details map[string]any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if details == nil {
		details = map[string]any{}
	}
	e.st.warnings[warnKey(code, key)] = contract.Warning{Code: code, Message: message, Details: details}
}

// clearWarn removes one warning; key "" removes every warning of code.
func (e *engine) clearWarn(code contract.WarningCode, key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if key != "" {
		delete(e.st.warnings, warnKey(code, key))
		return
	}
	for k := range e.st.warnings {
		if strings.HasPrefix(k, string(code)+"\x00") {
			delete(e.st.warnings, k)
		}
	}
}

// warnedKeys lists the keys of the warnings of code.
func (e *engine) warnedKeys(code contract.WarningCode) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for k := range e.st.warnings {
		if key, ok := strings.CutPrefix(k, string(code)+"\x00"); ok {
			out = append(out, key)
		}
	}
	return out
}

// clearPathWarns removes the path-keyed warnings of code for p and the keys below it.
func (e *engine) clearPathWarns(code contract.WarningCode, p string) {
	prefix := warnKey(code, p)
	e.mu.Lock()
	defer e.mu.Unlock()
	for k := range e.st.warnings {
		if k == prefix || strings.HasPrefix(k, prefix+"/") || strings.HasPrefix(k, prefix+"\x00") {
			delete(e.st.warnings, k)
		}
	}
}

func (e *engine) pendingPaths() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := append([]string(nil), e.st.pending...)
	out = append(out, e.st.flushCopies...)
	sort.Strings(out)
	return out
}

func (s *Syncer) sortedEngines() []*engine {
	list := s.engineList()
	sort.Slice(list, func(i, j int) bool { return list[i].ns < list[j].ns })
	return list
}

// Report returns the status of every space beyond Status: state, guards, warnings and reviews.
func (s *Syncer) Report() []SpaceReport {
	out := []SpaceReport{}
	for _, e := range s.sortedEngines() {
		out = append(out, e.report())
	}
	return out
}

// Warnings are the current warnings of every space for device.status (seam S10); details carry
// the spaceId so equal warnings of two spaces stay apart.
func (s *Syncer) Warnings() []contract.Warning {
	out := []contract.Warning{}
	for _, e := range s.sortedEngines() {
		for _, w := range e.report().Warnings {
			if _, ok := w.Details["spaceId"]; !ok {
				d := make(map[string]any, len(w.Details)+1)
				maps.Copy(d, w.Details)
				d["spaceId"] = e.ns
				w.Details = d
			}
			out = append(out, w)
		}
	}
	return out
}

// Guards are the local guards of every space (root_missing, and the guards the router holds for
// this device's commits with their own reason) for device.status sync.guards and DaemonStatus.
func (s *Syncer) Guards() []contract.LocalGuard {
	out := []contract.LocalGuard{}
	for _, e := range s.sortedEngines() {
		out = append(out, e.report().Guards...)
	}
	return out
}

// PendingPaths lists the paths of ns not yet committed and the conflict copies the last Flush made
// for lock-blocked changes (handoff.md §2.1 R4/R6 continuation.pendingPaths, CR-16).
func (s *Syncer) PendingPaths(ns string) []string {
	if e := s.engine(ns); e != nil {
		return e.pendingPaths()
	}
	return nil
}

// DownloadedBytes is the number of bytes ns has downloaded so far; with AppliedSeq it is the
// progress measure of the handoff stall check (handoff.md §2.2 A2).
func (s *Syncer) DownloadedBytes(ns string) int64 {
	if e := s.engine(ns); e != nil {
		return e.downloaded.Load()
	}
	return 0
}
