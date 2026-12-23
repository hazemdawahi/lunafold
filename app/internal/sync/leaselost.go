package sync

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// lostRoot is the space path of a session cwd ("" for the space root).
func lostRoot(cwd string) string {
	root := nfc(cwd)
	if root == "." || root == "/" {
		root = ""
	}
	return root
}

// errLeaseLostPending stops a commit that has a path under a session folder whose lease loss
// still waits for its conflict copies; the round runs again once they are made.
var errLeaseLostPending = errors.New("sync: a lease loss is being handled")

// leaseLostPending runs before local changes are committed. It has the lease oracle fence every
// lease past its deadline first (modes.md §5.5), so a process that was stopped past a fence
// (SIGSTOP, a paused VM) and wakes with its upload long due turns its late edits into conflict
// copies instead of committing them (state.md §8.2). It reports whether batch has a path under a
// session folder whose loss is not handled yet; the next round then scans everything again.
func (e *engine) leaseLostPending(batch []change) bool {
	if dc, ok := e.s.deps.Leases.(interface{ CheckDeadlines() }); ok {
		dc.CheckDeadlines()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for root := range e.lostPending {
		for _, c := range batch {
			if isUnder(c.path, root) {
				e.fullDue = true
				return true
			}
		}
	}
	return false
}

// leaseLost handles an involuntary lease loss (state.md §8.2): every local change below the
// session cwd made after lastAck becomes a conflict copy instead of a normal commit, deleted files
// are restored, and the new holder's versions stay current. Warning lease_lost_edits lists them.
func (e *engine) leaseLost(ctx context.Context, cwd string, lastAck time.Time) {
	if err := e.ensureRoot(); err != nil {
		return
	}
	root := lostRoot(cwd)
	out := newScanOut(false)
	pf, ex := e.upRules.frame(parentOf(root))
	if root == "" {
		pf, ex = e.rootFrame(), false
	}
	if ex || (root != "" && e.rules.decide(pf, root, true).excluded) {
		return
	}
	if err := e.walk(root, e.localPath(root), pf, true, out); err != nil {
		e.log.Warn("lease lost: scanning the session folder", "cwd", cwd, "err", err)
		return
	}
	if _, err := e.hashItems(ctx, out); err != nil {
		return
	}
	cut := lastAck.UnixNano()
	var paths []string
	for _, c := range e.diff(out) {
		if !isUnder(c.path, root) {
			continue
		}
		switch c.op {
		case contract.OpPut:
			if c.st.MtimeNs <= cut || c.conflictOf != nil {
				continue // a conflict copy not committed yet (an earlier report of this loss) stays one
			}
			if inGit(c.path) {
				// No conflict copies inside .git (state.md §12.3): objects and new files commit
				// normally; a file the new holder has loses as on a non-authority device.
				if gitObject(c.path) || !e.recs[c.path].remote() {
					continue
				}
				e.gitLoser(ctx, c)
				paths = append(paths, c.path)
				continue
			}
			if _, err := e.conflictCopyLocal(c.path); err != nil {
				e.log.Warn("lease lost: conflict copy", "path", c.path, "err", err)
				continue
			}
			if r := e.recs[c.path]; r != nil && r.remote() {
				e.refetch[c.path] = false
			}
			paths = append(paths, c.path)
		case contract.OpDelete:
			e.restoreTree(c.path, nil)
			paths = append(paths, c.path)
		}
	}
	if len(paths) == 0 {
		return
	}
	sort.Strings(paths)
	e.warn(contract.WarnLeaseLostEdits, cwd, "edits made after the session lease was lost were kept as conflict copies",
		map[string]any{"spaceId": e.ns, "cwd": cwd, "paths": paths})
	e.signal()
}
