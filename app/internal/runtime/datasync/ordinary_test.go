package datasync

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A file that changes hands between the file sync and the data layer (data-moves.md §4.5), by itself: ends of the two are stand-ins.
func TestChangesHands(t *testing.T) {
	ended := func(version, entry int64) contract.DataSet {
		set := aSet("data/a", version)
		set.DeletedAt, set.Entry = new(int64), &entry
		return set
	}
	says := func(s *stage, change contract.DataChange, answers ...contract.DataAnswer) {
		if s.look == nil {
			s.look = func(context.Context, string) (Look, error) { return Look{Changes: []contract.DataChange{change}}, nil }
		}
		s.say = func([]contract.DataChange) ([]contract.DataAnswer, error) {
			a := answers[0]
			if len(answers) > 1 {
				answers = answers[1:]
			}
			return []contract.DataAnswer{a}, nil
		}
		s.start()
		s.loop.Connected()
	}
	refused := func(set *contract.DataSet, code contract.ErrorCode, older bool) contract.DataAnswer {
		return contract.DataAnswer{Set: set, Older: older, Error: &contract.DataAnswerError{Code: code}}
	}
	inOneLook := func(c contract.DataChange) func(context.Context, string) (Look, error) {
		found := []contract.DataChange{c}
		return func(context.Context, string) (Look, error) {
			defer func() { found = nil }()
			return Look{Changes: found}, nil
		}
	}
	said := func(s *stage, d time.Duration) [][]contract.DataChange {
		time.Sleep(d)
		synctest.Wait()
		s.mu.Lock()
		defer s.mu.Unlock()
		return slices.Clone(s.said)
	}
	move := aPut("data/a", 3)
	move.Op, move.From = contract.DataMove, "data/b"

	bubble(t, "an older version gives way without a conflict copy", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		set := aSet("data/a", 7)
		says(s, aPut("data/a", 0), refused(&set, contract.CodeConflict, true))
		s.want(s.after(time.Second, &s.answered), "older data/a v7")
		s.want(s.after(0, &s.did)) // a transfer brings the other one
	})
	bubble(t, "an older version of a deleted file goes", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		set := aSet("data/a", 7)
		set.DeletedAt = new(int64)
		says(s, aPut("data/a", 0), refused(&set, contract.CodeConflict, true))
		s.want(s.after(time.Second, &s.answered), "older data/a v7")
		s.want(s.after(0, &s.did), "0 give up data/a", "0 place data/a")
	})
	bubble(t, "an ordinary file by now", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		set := ended(7, 40)
		says(s, aPut("data/a", 0), refused(&set, contract.CodeConflict, false))
		s.want(s.after(time.Second, &s.did), "0 entry 40", "0 give up data/a")
		s.want(s.after(0, &s.answered)) // it stays as it is until the file sync asks for it
		if n := len(said(s, oneLook)); n < 2 || n > 4 {
			t.Errorf("said %d times with two looks", n)
		}
	})
	bubble(t, "the index has a newer version", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		says(s, aPut("data/a", 0), refused(nil, contract.CodeInvalidState, false))
		s.want(s.after(time.Second, &s.answered))
		s.want(s.after(0, &s.did))
		if n := len(said(s, 0)); n != 1 {
			t.Errorf("said %d times with one look", n)
		}
		if n := len(said(s, oneLook)); n != 2 {
			t.Errorf("said %d times with two looks", n)
		}
	})
	for _, code := range []contract.ErrorCode{contract.CodeInvalidState, contract.CodeConflict} {
		bubble(t, "a move to where an ordinary file is: "+string(code), contract.DeviceLaptop, func(t *testing.T, s *stage) {
			a := refused(nil, code, false)
			if set := ended(7, 40); code == contract.CodeConflict {
				a.Set = &set
			}
			s.look = inOneLook(move)
			says(s, move, a, contract.DataAnswer{})
			if all := said(s, time.Second); len(all) < 2 || all[1][0].Op != contract.DataDelete || all[1][0].Path != "data/b" || all[1][0].Base != 3 {
				t.Errorf("it says %+v", all)
			}
			if got := s.after(0, &s.answered); len(got) == 0 || got[0][:len("move data/a")] != "move data/a" {
				t.Errorf("the layer heard %v", got)
			}
		})
	}
	bubble(t, "the router says that it is an ordinary file", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.sets["data/a"] = aSet("data/a", 6)
		s.start()
		s.loop.Connected()
		s.after(time.Second, &s.did)
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: ended(7, 40)}}})
		s.want(s.after(time.Second, &s.did), "1 entry 40", "1 give up data/a")
		for _, c := range said(s, 0) {
			t.Errorf("it says %+v", c) // no drop: nobody holds it, as the router knows
		}
		if was, err := s.loop.Release(t.Context(), aSpace, "data/a", 7); err != nil || was.Size != 7 {
			t.Errorf("released as %+v, %v", was, err)
		}
		s.want(s.after(0, &s.did), "2 release data/a")
	})
	bubble(t, "a big file that never came here was deleted", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.sets["data/a"] = aSet("data/a", 6)
		s.start()
		s.loop.Connected()
		s.after(time.Second, &s.did)
		here, never := ended(7, 0), ended(7, 0)
		here.Entry, never.Entry, never.Path = nil, nil, "data/b"
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: here}, {Set: never}}})
		if got := s.after(time.Second, &s.did); !slices.Contains(got, "1 told data/b") || slices.Contains(got, "1 told data/a") {
			t.Errorf("it did %q", got)
		}
	})
	bubble(t, "a file is let go once nothing of it goes on", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		held := make(chan struct{})
		s.run = func(ctx context.Context, _ contract.DataStore, _ contract.DataTransfer) error {
			select {
			case <-held:
			case <-ctx.Done():
			}
			return contract.NewError(contract.CodeNotFound, "gone")
		}
		s.look = inOneLook(aPut("data/b", 0))
		s.start()
		s.order("one", "data/a", 7)
		s.after(time.Second, &s.did)
		locked := func(path string) {
			t.Helper()
			if _, err := s.loop.Release(t.Context(), aSpace, path, 7); !contract.IsCode(err, contract.CodeLocked) {
				t.Errorf("%s: %v", path, err)
			}
		}
		locked("data/a")
		close(held)
		s.after(time.Second, &s.did)
		if _, err := s.loop.Release(t.Context(), aSpace, "data/a", 7); err != nil {
			t.Error(err)
		}
		if _, err := s.loop.Release(t.Context(), aSpace, "data/b", 0); err != nil { // the router has not heard of it, and does not any more
			t.Error(err)
		}
		s.loop.Connected()
		s.after(time.Second, &s.did)
		if slices.ContainsFunc(said(s, 0), func(cs []contract.DataChange) bool { return cs[0].Path == "data/b" }) {
			t.Error("it says a file that it let go")
		}
		s.stop()
		locked("data/a")
	})
}
