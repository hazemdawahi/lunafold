package datasync

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/data"
)

func TestRunsSeesACommandInItsProjectAlone(t *testing.T) {
	jobs := []JobSpan{{SpaceID: "s", Root: "app", State: JobRuns}, {SpaceID: "s", Root: "old", State: JobEnded}, {SpaceID: "s", Root: "next", State: JobWaits},
		{SpaceID: "whole", State: JobRuns}}
	for path, want := range map[string]bool{"app": true, "app/data/x.bin": true, "apple/x.bin": false, "x.bin": false, "old/x.bin": false, "next/x.bin": false} {
		if got := runsIn(jobs, "s", path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
	if !runsIn(jobs, "whole", "any/x.bin") || runsIn(jobs, "other", "app/x.bin") || runsIn(nil, "s", "app") {
		t.Error("a job of the whole space counts for all of it, and one of another space for none")
	}
}

func TestJobAtSaysWhatMayBeOpened(t *testing.T) {
	at := time.Unix(1000, 0)
	first, last := at.Add(2*time.Minute), at.Add(3*time.Minute)
	jobs := []JobSpan{{SpaceID: "s", Root: "app", State: JobEnded, Began: at.Add(time.Minute), Ended: last}, {SpaceID: "s", Root: "app/sub", State: JobEnded, Began: at, Ended: first},
		{SpaceID: "s", Root: "app/runs/nested", State: JobWaits}, {SpaceID: "s", Root: "again", State: JobEnded, Began: at, Ended: last, Waits: true},
		{SpaceID: "s", Root: "next", State: JobWaits}, {SpaceID: "s", Root: "both", State: JobRuns}, {SpaceID: "s", Root: "both/sub", State: JobEnded, Began: at, Ended: last}}
	ended := func(root string, began time.Time, waits, results bool) data.Job {
		return data.Job{State: data.JobEnded, Root: root, Since: began.UnixNano(), Ended: last.UnixNano(), Waits: waits, Results: results}
	}
	for path, want := range map[string]data.Job{
		"app/data/x.bin":              ended("app", at.Add(time.Minute), false, false),
		"app/Runs/x.pt":               ended("app", at.Add(time.Minute), false, true),
		"app/sub/x.bin":               ended("app", at, false, false),                 // the end of the last one, and what changed since the first began
		"app/runs/nested/data/x.bin":  ended("app", at.Add(time.Minute), true, false), // the innermost project says what the folder is
		"again/data":                  ended("again", at, true, false),
		"next/data":                   {State: data.JobWaits, Root: "next", Waits: true},
		"next/checkpoints":            {State: data.JobWaits, Root: "next", Waits: true, Results: true},
		"next/checkpoints/data/x.bin": {State: data.JobWaits, Root: "next", Waits: true, Results: true},
		"both/sub/runs/x.pt":          {State: data.JobRuns, Root: "both", Results: true},
		"old/runs/x.pt":               {},
	} {
		if got := jobAt(jobs, "s", path); got != want {
			t.Errorf("%s: %+v, want %+v", path, got, want)
		}
	}
}

// Whatever changed before a look began is out with that look, once it came to its end.
func TestUnseen(t *testing.T) {
	bubble(t, "what somebody said", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		began, end := make(chan bool), make(chan error)
		s.look = func(ctx context.Context, _ string) (Look, error) {
			select {
			case began <- true:
				return Look{}, <-end
			case <-ctx.Done():
				return Look{}, ctx.Err()
			}
		}
		unseen := func(when string, want ...string) {
			t.Helper()
			synctest.Wait()
			var got []string
			for _, folder := range []string{"", "p", "p/sub", "q"} {
				if s.loop.changed(aSpace, folder) {
					got = append(got, folder)
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s: something changed in %q, want %q", when, got, want)
			}
		}
		s.start()
		<-began
		unseen("the first look runs", "", "p", "p/sub", "q")
		end <- nil
		unseen("it ended")
		s.loop.Changed(aSpace, []string{"p/data/a.bin"})
		unseen("a file changed", "", "p")
		<-began
		s.loop.Changed(aSpace, []string{"q/b.bin"})
		unseen("another one, while a look runs", "", "p", "q")
		end <- nil
		unseen("that look ended", "", "q")
		<-began
		end <- errors.New("no disk")
		unseen("the next one failed", "", "q")
		<-began
		end <- nil
		unseen("and the one after it did not")
		s.loop.Scanned(aSpace)
		unseen("anything may have changed", "", "p", "p/sub", "q")
	})
	d := &Device{}
	if !d.Unseen(aSpace, "p") {
		t.Error("before the records are open nobody knows it")
	}
	if d.welcomed = true; d.Unseen(aSpace, "p") {
		t.Error("where the router keeps no big files, nobody waits for a look")
	}
}

// The file that a start names when this device can never keep it under its name (data-moves.md §5.4).
func TestRefused(t *testing.T) {
	bubble(t, "a name that this disk does not take", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		fails := true
		s.place = func([]contract.DataSet) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if !fails {
				return nil
			}
			return contract.NewError(contract.CodeInvalidPath, "no such name").WithDetails(map[string]any{"path": "app/data/aux.txt"})
		}
		s.loop.o.NoReach = true
		s.start()
		s.loop.Connected()
		s.order("x1", "app/data", 1)
		time.Sleep(time.Minute)
		for path, want := range map[string]string{"app/data": "app/data/aux.txt", "app": "app/data/aux.txt", "": "app/data/aux.txt", "other": "", "app/data/aux.txt": ""} {
			if got, link := s.loop.refused(aSpace, path); got != want || link {
				t.Errorf("%q: %q, want %q", path, got, want)
			}
		}
		s.mu.Lock()
		fails = false
		if n := len(s.reports); n == 0 || !s.reports[n-1].NoReach {
			t.Errorf("the reports do not say noReach: %+v", s.reports)
		}
		s.mu.Unlock()
		s.order("x2", "app/data", 2)
		time.Sleep(time.Minute)
		if got, _ := s.loop.refused(aSpace, "app"); got != "" {
			t.Errorf("it is here, and %q is refused", got)
		}
	})
}

// A command that begins can change a file in the very moment in which a piece of it is read. That is no version that is gone.
func TestAPieceThatACommandChanged(t *testing.T) {
	l, runs := New(Options{}), false
	m := &move{set: aSet("runs/last.pt", 3)}
	conflict := contract.NewError(contract.CodeConflict, "it changed")
	if err := l.cannotGive(m, conflict); err != conflict || len(l.drops) > 0 {
		t.Errorf("on another system: %v, %+v", err, l.drops)
	}
	l.o.Runs = func(space, path string) bool { return runs && space == aSpace && path == "runs/last.pt" }
	for _, runs = range []bool{true, false, false} {
		want, drops := conflict.Code, 1
		if runs {
			want, drops = contract.CodeLocked, 0
		}
		if err := l.cannotGive(m, conflict); contract.CodeOf(err) != want || len(l.drops) != drops || l.isTorn(m.set) == runs {
			t.Errorf("a command runs %v: %v, %+v", runs, err, l.drops)
		}
	}
	if l.isTorn(aSet("runs/last.pt", 4)) {
		t.Error("the next version is not here either")
	}
}
