package starts

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const keepFor = contract.JobKeepDays * 24 * time.Hour

// look asks for a look at the jobs now.
func (s *Starts) look() {
	select {
	case s.woken <- struct{}{}:
	default:
	}
}

// follow looks after the jobs that the starts made, until ctx ends: how each ended, and whether its results left this device.
func (s *Starts) follow(ctx context.Context) {
	var watch context.CancelFunc
	broken := make(chan struct{}, 1)
	missing := map[string]int{} // for how many looks the store did not have it
	for {
		run, late := s.pass(ctx, missing)
		switch {
		case run && watch == nil:
			var w context.Context
			w, watch = context.WithCancel(ctx)
			s.work.Go(func() {
				_ = s.o.Store.Watch(w, s.look)
				broken <- struct{}{}
			})
		case !run && watch != nil:
			watch()
		}
		every := contract.RunFollowMs * time.Millisecond // without a word of the store: a job can go before its first look
		if len(missing) > 0 {
			every = lookEvery
		} else if !run && !late {
			every = time.Hour // only for the notes that are old
		}
		t := s.o.Clock.NewTimer(every)
		select {
		case <-s.woken:
		case <-t.C():
		case <-broken: // it is begun again at the next look, when a job still runs
			watch()
			watch = nil
			if !s.wait(ctx, lookEvery) {
				t.Stop()
				return
			}
		case <-ctx.Done():
			t.Stop()
			if watch != nil {
				watch()
				<-broken
			}
			return
		}
		t.Stop()
	}
}

// pass is one look. It reports whether a job of a start still runs, and whether one that nobody knows of can still begin.
func (s *Starts) pass(ctx context.Context, missing map[string]int) (run, late bool) {
	s.mu.Lock()
	var follow []*one
	for _, j := range s.sorted() {
		end := time.UnixMilli(j.EndedAt)
		// Without its note nothing opens the results of a job on a PC any more. So one that was off all the time gets its try.
		untried := s.o.PC && j.State == started && j.EndSeq == 0 && j.triedAt.Sub(end) <= keepFor
		switch {
		case j.EndedAt != 0 && s.now().Sub(end) > keepFor && !untried:
			delete(s.all, j.JobID)
			_ = os.Remove(s.path(j.JobID))
		case j.State == started && j.EndedAt == 0:
			follow = append(follow, j)
		case j.State == ended && j.Why == unknown:
			follow = append(follow, j)
			late = late || s.now().Sub(time.UnixMilli(j.EndedAt)) < contract.RunUnknownLookMs*time.Millisecond
		case j.State == started && j.EndSeq == 0:
			s.prove(j)
		}
	}
	s.mu.Unlock()
	if len(follow) == 0 {
		clear(missing)
		return false, false
	}
	for _, j := range follow {
		s.setBack(j)
	}
	list, err := s.o.Store.List(ctx)
	if err != nil {
		return true, late
	}
	jobs := map[string]contract.Job{}
	for _, l := range list {
		jobs[l.JobID] = l
	}
	for _, j := range follow {
		l, there := jobs[j.JobID]
		if j.State == ended { // nobody knew whether it began, and now its folder is there
			if there {
				s.started(j, l.StartedAt)
				run = true
			}
			continue
		}
		if !there {
			missing[j.JobID]++
			// A folder that is there can be read again in a moment, or something took its record away for good.
			_, err := os.Lstat(filepath.Join(s.o.Dir, j.JobID))
			if n := missing[j.JobID]; n < 2 || n < 10 && !errors.Is(err, fs.ErrNotExist) {
				run = true
				continue
			}
		}
		delete(missing, j.JobID)
		if there && l.State == contract.JobRunning {
			run = true
			continue
		}
		s.mu.Lock()
		j.EndedAt = s.now().UnixMilli()
		if l.End != nil {
			j.EndedAt = l.End.EndedAt
		}
		j.Lost, j.Gone = l.End == nil, !there
		s.prove(j)
		s.changed()
		s.mu.Unlock()
		s.keep(j)
	}
	return run, late
}

// setBack has a command on a PC begin again when the clock was set back behind its beginning: what it writes from then on would
// be older than the command, and nobody would open it (data.md §5.2). The clock can have been set back since the last look.
func (s *Starts) setBack(j *one) {
	s.mu.Lock()
	now := s.now()
	is := s.o.PC && j.State == started && now.Before(time.UnixMilli(j.StartedAt))
	if is {
		j.StartedAt = now.Add(-2 * contract.RunFollowMs * time.Millisecond).UnixMilli()
	}
	s.mu.Unlock()
	if is {
		s.keep(j)
	}
}

// prove looks after the endSeq of a job that ended (jobs.md §13.9), until it is there or the note goes. The caller holds mu.
// Of a job whose keeper went away the command can still run, so nothing is proved of it before the system started anew. On a PC
// it cannot.
func (s *Starts) prove(j *one) {
	if j.proving || s.run == nil || !s.o.PC && (j.Gone || j.Lost && j.BootID == s.o.BootID) {
		return
	}
	j.proving = true
	ctx := s.run
	s.work.Go(func() {
		defer func() {
			s.mu.Lock()
			j.proving = false
			s.mu.Unlock()
		}()
		for {
			seq, left, err := s.sent(ctx, j)
			if err == nil {
				s.mu.Lock()
				if j.EndSeq = max(seq, 1); left {
					j.setNotes("end", []string{"left"})
				}
				s.changed()
				s.mu.Unlock()
				s.keep(j)
				return
			}
			s.o.Logger.Debug("the results of a job are not all sent", "job", j.JobID, "err", err)
			if !s.wait(ctx, settle()) || !s.has(j) {
				return
			}
		}
	})
}

func (s *Starts) has(j *one) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.all[j.JobID] == j
}

// errAway: the router did not answer, so nobody knows what is missing there.
var errAway = errors.New("the router is not there")

// sent sends what the project has after the end of a job. Without an error the router knows all of it, up to the commit seq, but
// for what never goes by itself: left reports whether some of that changed since the job began.
func (s *Starts) sent(ctx context.Context, j *one) (seq int64, left bool, err error) {
	root := s.project(j.SpaceID, j.Cwd)
	if s.o.PC && s.runsIn(j.SpaceID, root) { // nothing is opened there now
		return 0, false, errors.New("another command runs in the project")
	}
	defer func() {
		if err != nil && !errors.Is(err, errAway) {
			s.mu.Lock()
			j.triedAt = s.now()
			s.mu.Unlock()
		}
	}()
	seq, behind, left, err := s.flushed(ctx, j, root)
	if err != nil {
		return 0, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, contract.RunResultsSendMs*time.Millisecond)
	defer cancel()
	fresh, err := s.o.Place.Said(ctx, j.SpaceID, root)
	if err != nil {
		return 0, false, err
	}
	for _, f := range fresh {
		delete(behind, f.Path) // the file sync names a big one too until the router has heard of it
		if f.Left {
			left = left || f.ChangedAt >= j.StartedAt
		} else if s.fromBefore(j.EndedAt, f.ChangedAt) {
			return 0, false, errors.New("a big file did not settle yet")
		}
	}
	if len(behind) > 0 {
		return 0, false, errors.New("a file was not sent yet")
	}
	return seq, left, nil
}

// fromBefore reports whether a file that changed at a time is one from before the end of a job. A time that is still to come says
// that the clock was set back: nobody knows then.
func (s *Starts) fromBefore(end, at int64) bool { return at <= end || at > s.now().UnixMilli() }

// flushed is the part of sent for ordinary files. behind are those from before the end that are still on their way, such as a large
// one or while the hub is full. On a PC one can wait for days, since a program has it open: when nothing changed it since the
// command began, it is none of its results.
func (s *Starts) flushed(ctx context.Context, j *one, root string) (seq int64, behind map[string]bool, left bool, err error) {
	select {
	case s.sending <- struct{}{}: // the next flush begins the list of Unsent anew
		defer func() { <-s.sending }()
	case <-ctx.Done():
		return 0, nil, false, errors.Join(errAway, ctx.Err())
	}
	ctx, cancel := context.WithTimeout(ctx, contract.RunResultsSendMs*time.Millisecond)
	defer cancel()
	if seq, err = s.o.Sync.Flush(contract.WithFlushFolder(ctx, root), j.SpaceID); err != nil { // no other project holds the end up
		return 0, nil, false, errors.Join(errAway, err)
	}
	space, here := s.space(j.SpaceID)
	if !here {
		return seq, nil, false, nil
	}
	unsent, whole := s.o.Sync.Unsent(j.SpaceID)
	if !whole {
		return 0, nil, false, errors.New("not every file was looked at")
	}
	behind = map[string]bool{}
	waiting, held := s.o.Sync.PendingPaths(j.SpaceID), map[string]bool{}
	for _, f := range unsent {
		waiting, held[f.Path] = append(waiting, f.Path), f.Held
	}
	for _, p := range waiting {
		if !concerns(p, root) {
			continue
		}
		written, changed, err := timesOf(filepath.Join(space, filepath.FromSlash(p)))
		known := changed != 0
		changed = cmp.Or(changed, written)
		switch {
		case err != nil: // it is not here any more
		case held[p]:
			left = left || changed >= j.StartedAt
		case s.o.PC && known && max(written, changed) < j.StartedAt:
		case s.fromBefore(j.EndedAt, min(written, changed)):
			behind[p] = true
		}
	}
	return seq, behind, left, nil
}

// concerns reports whether a path that was not sent is in the project at root. One that ends in "/" is a whole folder.
func concerns(p, root string) bool {
	return root == "" || p == root || isBelow(p, root) || strings.HasSuffix(p, "/") && isBelow(root+"/", strings.TrimSuffix(p, "/"))
}
