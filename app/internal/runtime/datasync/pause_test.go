package datasync

import (
	"context"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestPause(t *testing.T) {
	bubble(t, "it ends what runs", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		ended := 0
		s.run = func(ctx context.Context, _ contract.DataStore, _ contract.DataTransfer) error {
			select {
			case <-ctx.Done():
				s.mu.Lock()
				defer s.mu.Unlock()
				ended++
				return ctx.Err()
			case <-time.After(5 * time.Minute):
				return nil
			}
		}
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1, give)
		s.want(s.after(time.Minute, &s.runs), "0 one background true")
		s.after(0, &s.looks)
		s.loop.Pause([]string{aSpace})
		s.loop.Changed(aSpace, nil)
		s.loop.Scanned(aSpace)
		s.loop.Woke()
		s.loop.Disconnected()
		s.loop.Connected()
		s.want(s.after(3*oneLook, &s.runs))
		s.want(s.after(0, &s.looks))
		if ended != 1 {
			t.Errorf("%d runs ended", ended)
		}
		if up, down := s.loop.Moving(aSpace); up != 1 || down != 0 {
			t.Errorf("%d go out, %d come in", up, down)
		}
		if r := s.reports[len(s.reports)-1]; len(r.Paused) != 1 || r.Paused[0] != aSpace {
			t.Errorf("the router heard %q", r.Paused)
		}
		o := contract.DataTransferOrder{Transfer: contract.DataTransfer{TransferID: "two", Set: aSet("data/b", 1), From: server, To: here}}
		if _, err := s.loop.OnTransfer(context.Background(), o); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("an order: %v", err)
		}
		if _, ok := s.loop.Lookup("one"); ok {
			t.Error("the other end finds its transfer")
		}
		s.loop.Pause(nil)
		s.want(s.after(time.Second, &s.runs), "10860 one background true")
		s.want(s.after(0, &s.looks), "10860 0")
		if r := s.reports[len(s.reports)-1]; len(r.Paused) != 0 {
			t.Errorf("the router heard %q", r.Paused)
		}
	})
	bubble(t, "it places nothing", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.start()
		s.loop.Connected()
		s.after(time.Second, &s.looks)
		s.loop.Pause([]string{aSpace})
		set := aSet("data/a", 2)
		set.DeletedAt = new(int64)
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: set}}})
		s.after(time.Hour, &s.looks)
		s.want(s.after(0, &s.did), "1 told data/a")
		s.loop.Pause(nil)
		s.want(s.after(time.Second, &s.did), "3601 give up data/a", "3601 place data/a")
	})
	bubble(t, "it says nothing, and stops a look", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.look = func(ctx context.Context, _ string) (Look, error) {
			select {
			case <-ctx.Done():
				return Look{}, ctx.Err()
			case <-time.After(time.Minute):
				return Look{Changes: []contract.DataChange{aPut("data/a", 0)}}, nil
			}
		}
		s.start()
		s.after(2*time.Minute, &s.looks) // found, but there is no router
		s.loop.Scanned(aSpace)
		s.want(s.after(time.Second, &s.looks), "120 0")
		s.loop.Pause([]string{aSpace})
		s.loop.Connected()
		s.want(s.after(oneLook, &s.looks))
		if len(s.said) != 0 {
			t.Errorf("%d changes were said", len(s.said))
		}
		s.loop.Pause(nil)
		s.want(s.after(2*time.Minute, &s.looks), "3721 0")
		if len(s.said) != 2 { // what the first look found, and the same from the next one
			t.Errorf("%d changes were said", len(s.said))
		}
	})
}

func TestLookNow(t *testing.T) {
	now := func(s *stage) error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		return s.loop.LookNow(ctx, aSpace)
	}
	bubble(t, "it returns when the router has answered", contract.DeviceMachine, func(t *testing.T, s *stage) {
		s.look = func(ctx context.Context, _ string) (Look, error) {
			select {
			case <-ctx.Done():
				return Look{}, ctx.Err()
			case <-time.After(time.Minute):
				// A small file beside it waits: an ordinary look keeps the new one of an input folder back for that.
				return Look{Changes: []contract.DataChange{aPut("data/a", 0)}, Waiting: 1}, nil
			}
		}
		s.start()
		s.loop.Connected()
		time.Sleep(10 * time.Second) // in the middle of the first look
		if err := now(s); err != nil {
			t.Fatal(err)
		}
		if at := time.Since(s.from); at != 70*time.Second {
			t.Errorf("it took %v", at)
		}
		if len(s.said) != 1 || s.said[0][0].Path != "data/a" {
			t.Errorf("the router heard %v", s.said)
		}
		s.want(s.after(0, &s.looks)[:2], "0 0", "10 0 now")
	})
	bubble(t, "nothing found", contract.DeviceMachine, func(t *testing.T, s *stage) {
		s.start()
		s.loop.Connected()
		s.after(time.Second, &s.looks)
		if err := now(s); err != nil {
			t.Fatal(err)
		}
		s.want(s.after(0, &s.looks), "1 0 now")
	})
	bubble(t, "a router that does not answer", contract.DeviceMachine, func(t *testing.T, s *stage) {
		s.look = func(context.Context, string) (Look, error) {
			return Look{Changes: []contract.DataChange{aPut("data/a", 0)}}, nil
		}
		s.start()
		if err := now(s); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("without a connection: %v", err)
		}
		s.say = func([]contract.DataChange) ([]contract.DataAnswer, error) {
			return nil, contract.NewError(contract.CodeUnavailable, "no answer")
		}
		s.loop.Connected()
		if err := now(s); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("without an answer: %v", err)
		}
		s.mu.Lock()
		s.say = nil
		s.mu.Unlock()
		if err := now(s); err != nil { // before the time for another try
			t.Error(err)
		}
	})
	bubble(t, "a look that fails", contract.DeviceMachine, func(t *testing.T, s *stage) {
		s.look = func(context.Context, string) (Look, error) {
			return Look{}, contract.NewError(contract.CodeInvalidState, "the folder is empty")
		}
		s.start()
		s.loop.Connected()
		if err := now(s); !contract.IsCode(err, contract.CodeInvalidState) {
			t.Error(err)
		}
	})
	bubble(t, "a paused workspace", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.loop.Pause([]string{aSpace})
		s.start()
		s.loop.Connected()
		if err := now(s); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Error(err)
		}
		s.want(s.after(time.Hour, &s.looks))
	})
}

func TestNoWayForAFile(t *testing.T) {
	bubble(t, "it is said again after a while, and when there is another way", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		var reach []contract.DataReach
		s.loop.o.Reach = func() []contract.DataReach { s.mu.Lock(); defer s.mu.Unlock(); return reach }
		s.look = func(context.Context, string) (Look, error) {
			return Look{Changes: []contract.DataChange{aPut("big.bin", 0)}}, nil
		}
		s.say = func(cs []contract.DataChange) ([]contract.DataAnswer, error) {
			return make([]contract.DataAnswer, len(cs)), nil
		}
		waits := s.say
		s.say = func(cs []contract.DataChange) ([]contract.DataAnswer, error) {
			a, err := waits(cs)
			for i := range a {
				a[i].Waits = contract.DataWhyNoPath
			}
			return a, err
		}
		said := func() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.said) }
		s.start()
		s.loop.Connected()
		s.after(time.Second, &s.looks)
		for range 10 { // a program that writes all the time
			s.loop.Changed(aSpace, nil)
			s.after(3*time.Minute, &s.looks)
		}
		if n := said(); n != 1 {
			t.Fatalf("it was said %d times in half an hour", n)
		}
		s.after(oneLook, &s.looks)
		if n := said(); n != 2 {
			t.Fatalf("it was said %d times in an hour and a half", n)
		}
		s.mu.Lock()
		reach = []contract.DataReach{{DeviceID: server}}
		s.mu.Unlock()
		s.after(contract.DataProgressMs*time.Millisecond, &s.looks)
		if n := said(); n != 3 {
			t.Errorf("it was said %d times after the way opened", n)
		}
		if len(s.answered) != 0 {
			t.Errorf("the layer heard %q", s.answered)
		}
	})
}
