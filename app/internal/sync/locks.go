package sync

import (
	"context"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// blockedLock is another principal's enforced lock that blocks this device's commits (state.md
// §11.3): the changes stay pending until lock.changed or expiry.
type blockedLock struct {
	lockID    string
	path      string
	infinity  bool
	expiresAt int64
	kept      bool // the folder is kept on one computer (contract.Lock.Kept)
}

// ownerLock is the open_in_app lock taken while an office owner file exists (state.md §10.2).
type ownerLock struct {
	lockID    string
	owner     string
	refreshAt time.Time
}

func lockKey(l contract.Lock) string {
	if l.LockID != "" {
		return l.LockID
	}
	return "path:" + l.Path
}

// block remembers a lock reported by 423 locked or lock.changed.
func (e *engine) block(l contract.Lock) {
	if l.Informational || (!l.Kept && l.Holder.Kind == contract.HolderDevice && l.Holder.ID == e.deviceID() && l.Holder.ID != "") {
		return
	}
	exp := l.ExpiresAt
	if exp == 0 {
		exp = e.s.id.now().Add(contract.FileLockDefaultTtlS * time.Second).UnixMilli()
	}
	if most := e.s.id.now().Add(contract.FileLockMaxTtlS * time.Second).UnixMilli(); e.signs() {
		exp = min(exp, most) // no hub holds a file up for longer than a lock can last
	}
	e.blocked[lockKey(l)] = blockedLock{lockID: l.LockID, path: l.Path, infinity: l.Depth == contract.DepthInfinity, expiresAt: exp, kept: l.Kept}
}

// blockedBy returns the lock covering a change of p (recursive: p's whole subtree), if any.
func (e *engine) blockedBy(p string, recursive bool) *blockedLock {
	now := e.s.id.now().UnixMilli()
	for _, b := range e.blocked {
		if b.expiresAt <= now {
			continue
		}
		if b.path == p || (b.infinity && isUnder(p, b.path)) || (recursive && isUnder(b.path, p)) {
			return &b
		}
	}
	return nil
}

// lockChanged handles lock.changed: a released or expired lock unblocks its paths for a new scan.
func (e *engine) lockChanged(_ context.Context, msg contract.LockChangedMsg) {
	if msg.Lock != nil {
		e.block(*msg.Lock)
		return
	}
	for k, b := range e.blocked {
		if b.path == msg.Path {
			e.unblock(k, b)
		}
	}
}

// unblock drops a block and rescans what it covered: its path and, for a depth-infinity lock,
// every known directory below it, since the blocked changes may be anywhere in that subtree.
func (e *engine) unblock(k string, b blockedLock) {
	delete(e.blocked, k)
	dirty := []string{b.path}
	if b.infinity {
		for q, r := range e.recs {
			if q != b.path && isUnder(q, b.path) && (r.Kind == contract.EntryDir || r.Local.Kind == kindDir) {
				dirty = append(dirty, q)
			}
		}
	}
	e.markDirty(dirty...)
}

// maintainLocks drops expired blocks and refreshes this device's open_in_app locks.
func (e *engine) maintainLocks(ctx context.Context) error {
	now := e.s.id.now().UnixMilli()
	for k, b := range e.blocked {
		if b.expiresAt <= now {
			e.unblock(k, b)
		}
	}
	for target, o := range e.owners {
		if e.clock().Now().Before(o.refreshAt) {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, opTimeout)
		ttl := int64(contract.FileLockDefaultTtlS)
		_, err := e.s.deps.Storage.RefreshLock(cctx, e.ns, o.lockID, contract.RefreshLockRequest{TimeoutS: &ttl})
		cancel()
		if contract.IsCode(err, contract.CodeNotFound) {
			delete(e.owners, target)
			e.markDirty(o.owner)
			continue
		}
		o.refreshAt = e.clock().Now().Add(lockRefreshEvery)
		if err != nil {
			o.refreshAt = e.clock().Now().Add(time.Duration(contract.ReconnectMaxMs) * time.Millisecond)
		}
	}
	return nil
}

// lockRefreshEvery refreshes open_in_app locks at half their TTL.
const lockRefreshEvery = contract.FileLockDefaultTtlS * time.Second / 2

// syncOwnerLocks takes an open_in_app lock for each office owner file the scan found and releases
// the locks whose owner file is gone from the directories it covered.
func (e *engine) syncOwnerLocks(ctx context.Context, out *scanOut) {
	want := map[string]string{}
	for owner, target := range out.owners {
		want[target] = owner
	}
	for target, owner := range want {
		if _, ok := e.owners[target]; ok {
			continue
		}
		ttl := int64(contract.FileLockDefaultTtlS)
		done, err := e.mayName(ctx, []change{{op: contract.OpPut, path: target, kind: contract.EntryFile}})
		if err != nil {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, opTimeout)
		l, err := e.s.deps.Storage.AcquireLock(cctx, e.ns, contract.CreateLockRequest{Path: target,
			Reason: contract.LockReasonOpenInApp, TimeoutS: &ttl})
		cancel()
		done()
		if err != nil {
			e.log.Debug("open_in_app lock not taken", "path", target, "err", err)
			continue
		}
		e.owners[target] = &ownerLock{lockID: l.LockID, owner: owner, refreshAt: e.clock().Now().Add(lockRefreshEvery)}
	}
	for target, o := range e.owners {
		if _, ok := want[target]; ok || !out.covers(o.owner) {
			continue
		}
		e.releaseOwner(ctx, target, o)
	}
}

func (e *engine) releaseOwner(ctx context.Context, target string, o *ownerLock) {
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	if err := e.s.deps.Storage.ReleaseLock(cctx, e.ns, o.lockID, false); err != nil && !contract.IsCode(err, contract.CodeNotFound) {
		e.log.Debug("releasing an open_in_app lock", "path", target, "err", err)
	}
	delete(e.owners, target)
}

// releaseOwnerLocks releases every open_in_app lock (Stop), within a short budget.
func (e *engine) releaseOwnerLocks() {
	if len(e.owners) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for target, o := range e.owners {
		e.releaseOwner(ctx, target, o)
	}
}

// flushConflictCopy turns a put blocked by another principal's lock into a conflict copy at flush
// (handoff.md §2.1 R4, CR-16); the copy is listed in continuation.pendingPaths.
func (e *engine) flushConflictCopy(c change) {
	if b := e.blockedBy(c.path, c.recursive); b != nil && b.kept || e.signs() {
		e.putBack(c) // the folder is closed for everybody, and the list that says so is on its way here; and no lock is signed
		return
	}
	cp, err := e.conflictCopyLocal(c.path)
	if err != nil {
		e.log.Warn("conflict copy of a locked path", "path", c.path, "err", err)
		e.putBack(c)
		return
	}
	if r := e.recs[c.path]; r != nil && r.remote() {
		e.refetch[c.path] = false
	}
	e.mu.Lock()
	e.st.flushCopies = append(e.st.flushCopies, cp)
	e.mu.Unlock()
}
