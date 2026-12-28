package datasync

import (
	"context"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A folder that is kept on one computer is not there for the router (contracts/keep-here.md §1, data-moves.md §3.3). While it
// stops, nothing of it is said and nothing goes out, and what is missing here still comes; once it is kept, neither.

// keptAs is how far a path is kept on one computer.
func (l *Loop) keptAs(spaceID, path string) contract.KeepState {
	if l.o.Kept == nil || path == "" {
		return contract.KeepNone
	}
	return l.o.Kept(spaceID, path)
}

// leavesOut reports whether nothing that comes for a path is taken any more.
func (l *Loop) leavesOut(spaceID string, paths ...string) bool {
	return slices.ContainsFunc(paths, func(p string) bool { return l.keptAs(spaceID, p) == contract.KeepKept })
}

// staysOut reports a transfer that does not go on since its file is kept on one computer.
func (l *Loop) staysOut(set contract.DataSet, takes bool) bool {
	st := l.keptAs(set.SpaceID, set.Path)
	return st == contract.KeepKept || st == contract.KeepStopping && !takes
}

// Keep ends the transfers that the rule of a folder in the space ends, and returns once the router has answered what was said of
// it before, or the connection is gone.
func (l *Loop) Keep(ctx context.Context, spaceID string) error {
	l.mu.Lock()
	var ends []string
	for id, m := range l.moves {
		if m.set.SpaceID == spaceID && !m.gone && l.staysOut(m.set, m.takes) {
			ends = append(ends, id)
		}
	}
	l.stale = true // the router hears of other folders with programs at work
	l.tell()
	l.mu.Unlock()
	for _, id := range ends {
		l.OnCancel(id)
	}
	for {
		l.mu.Lock()
		said := false
		for k := range l.saying {
			said = said || k.spaceID == spaceID && l.keptAs(k.spaceID, k.path) != contract.KeepNone
		}
		news := l.news
		l.mu.Unlock()
		if !said {
			return nil
		}
		if err := l.wait(ctx, news, time.Time{}); err != nil {
			return err
		}
	}
}

// keeps says how far a path of one of the host's spaces is kept on one computer.
func (h Host) keeps(spaceID, path string) contract.KeepState {
	for _, s := range h.Spaces() {
		if s.SpaceID == spaceID {
			return s.Look()(path, false)
		}
	}
	return contract.KeepNone
}
