package datasync

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ask calls Said and gives its answer in one line, with the second in which it came.
func (s *stage) ask(folder string) <-chan string {
	out := make(chan string, 1)
	go func() {
		files, err := s.loop.Said(context.Background(), aSpace, folder)
		var names []string
		for _, f := range files {
			name := f.Path
			if f.Input {
				name += " (input)"
			}
			if f.Left {
				name += " (stays)"
			}
			names = append(names, name)
		}
		at := int(time.Since(s.from).Seconds())
		if err != nil {
			line := fmt.Sprintf("%d %s", at, contract.CodeOf(err))
			if e := (*contract.Error)(nil); errors.As(err, &e) && e.Details["reason"] != nil {
				line += fmt.Sprintf(" (%v)", e.Details["reason"])
			}
			out <- line
			return
		}
		out <- strings.TrimSpace(fmt.Sprintf("%d %s", at, strings.Join(names, ", ")))
	}()
	return out
}

func (s *stage) says(got <-chan string, want string) {
	s.t.Helper()
	select {
	case line := <-got:
		if line != want {
			s.t.Errorf("Said answers %q, want %q", line, want)
		}
	case <-time.After(24 * time.Hour):
		s.t.Errorf("Said never answers, want %q", want)
	}
}

// names is says for an answer that can take a second look, which comes a little later.
func (s *stage) names(got <-chan string, want string) {
	s.t.Helper()
	if _, names, _ := strings.Cut(<-got, " "); names != want {
		s.t.Errorf("Said names %q, want %q", names, want)
	}
}

func TestSaid(t *testing.T) {
	looks := func(s *stage, took time.Duration, found ...Look) {
		n := 0
		s.look = func(ctx context.Context, _ string) (Look, error) {
			s.mu.Lock()
			l := found[min(n, len(found)-1)]
			n++
			s.mu.Unlock()
			select {
			case <-time.After(took):
				return l, nil
			case <-ctx.Done():
				return Look{}, ctx.Err()
			}
		}
	}
	fresh := func(paths ...string) (l Look) {
		l.Waiting = len(paths)
		for i, p := range paths {
			l.Fresh = append(l.Fresh, contract.FreshFile{Path: p, Size: 1, ChangedAt: int64(i)})
		}
		return l
	}
	bubble(t, "a look that began before the call does not count", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		looks(s, 10*time.Second, Look{}, fresh("p/data/late.bin"))
		s.start()
		s.loop.Connected()
		time.Sleep(5 * time.Second)
		s.says(s.ask("p"), "20 p/data/late.bin (input)")
	})
	bubble(t, "nothing is left out before the router answered", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		known := false
		s.look = func(context.Context, string) (l Look, _ error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if !known {
				l.Changes = []contract.DataChange{aPut("p/data/a.bin", 0)}
			}
			return l, nil
		}
		s.say = func(cs []contract.DataChange) ([]contract.DataAnswer, error) {
			s.mu.Unlock()
			time.Sleep(5 * time.Second)
			s.mu.Lock()
			known = true
			set := aSet(cs[0].Path, 1)
			return []contract.DataAnswer{{Set: &set}}, nil
		}
		s.start()
		first := s.ask("p")
		s.says(first, "0 unavailable") // no connection
		s.loop.Connected()
		s.says(s.ask("p"), "5")
	})
	bubble(t, "what it names, and in which order", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		looks(s, 0, fresh("p/runs/old.log", "p/runs/new.log", "p/data/a.bin", "p/last.bin", "q/data/b.bin", "p/models/m.bin", "p/.git/objects/pack/x.pack"))
		s.start()
		s.loop.Connected()
		s.says(s.ask("p"), "0 p/.git/objects/pack/x.pack (input), p/models/m.bin (input), p/last.bin (input), p/data/a.bin (input), p/runs/new.log, p/runs/old.log")
		s.says(s.ask("p/none"), "0 p/.git/objects/pack/x.pack (input)") // the store of the repository around it
		s.says(s.ask("r"), "0")
	})
	bubble(t, "what never goes by itself", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		var l Look
		for i, p := range []string{"p/runs/last.pt", "p/data/a\\b.csv", "p/data/postgres/", "q/data/c.csv"} { // nobody can read p/data/postgres
			l.Fresh = append(l.Fresh, contract.FreshFile{Path: p, ChangedAt: int64(i), Left: true})
		}
		looks(s, 0, l)
		s.start()
		s.loop.Connected()
		s.says(s.ask("p"), "0 p/data/a\\b.csv (input) (stays), p/data/postgres/ (stays), p/runs/last.pt (stays)")
	})
	bubble(t, "a big file waits for the small ones of its input folder", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		l := fresh("p/data/a.idx")
		l.Changes = []contract.DataChange{aPut("p/data/train.bin", 0), aPut("p/runs/last.pt", 0)}
		looks(s, 0, l)
		s.start()
		s.loop.Connected()
		s.names(s.ask("p"), "p/data/train.bin (input), p/data/a.idx (input)")
	})
	bubble(t, "what waits for others has its own time and not that of the look", contract.DeviceMachine, func(t *testing.T, s *stage) {
		l := fresh("p/data/a.idx")
		put := aPut("p/data/train.bin", 0)
		put.AgeMs = new(int64(90_000))
		l.Changes = []contract.DataChange{put}
		looks(s, 0, l)
		s.start()
		s.loop.Connected()
		files, err := s.loop.Said(context.Background(), aSpace, "p")
		i := slices.IndexFunc(files, func(f contract.FreshFile) bool { return f.Path == put.Path })
		if err != nil || i < 0 || files[i].ChangedAt != time.Now().UnixMilli()-90_000 {
			t.Errorf("%+v %v at %d", files, err, time.Now().UnixMilli())
		}
	})
	bubble(t, "a command ran in the project while it looked", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		l := fresh("p/data/a.bin", "q/data/b.bin")
		l.Ran = []string{"p"}
		looks(s, 0, l)
		s.start()
		s.loop.Connected()
		for _, folder := range []string{"p", "p/sub", ""} {
			s.says(s.ask(folder), "0 unavailable (changed)")
		}
		s.says(s.ask("q"), "0 q/data/b.bin (input)") // one project does not wait for another
		looks(s, 0, fresh("p/data/a.bin"))
		s.says(s.ask("p"), "0 p/data/a.bin (input)")
	})
	bubble(t, "a file that changed again before the router answered", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		l := fresh("p/runs/last.pt")
		l.Changes = []contract.DataChange{aPut("p/runs/last.pt", 0)} // the version before
		looks(s, 0, l)
		s.start()
		s.loop.Connected()
		s.says(s.ask("p"), "0 p/runs/last.pt")
	})
	bubble(t, "what the router refuses or holds", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		refused := []contract.DataChange{aPut("p/a.bin", 0), aPut("p/c.bin", 0), aPut("q/f.bin", 0)}
		others := []contract.DataChange{aPut("p/b.bin", 0), aPut("p/d.bin", 0), aPut("p/e.bin", 0)}
		s.look = func(context.Context, string) (Look, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return Look{Changes: slices.Concat(refused, others)}, nil
		}
		s.say = func(cs []contract.DataChange) (out []contract.DataAnswer, _ error) {
			for _, c := range cs {
				set := aSet(c.Path, 7)
				a := contract.DataAnswer{Set: &set}
				switch c.Path {
				case "p/a.bin":
					a.Error = &contract.DataAnswerError{Code: contract.CodeConflict}
				case "p/b.bin":
					a.Error, a.Older = &contract.DataAnswerError{Code: contract.CodeConflict}, true // nobody changed it here
				case "p/c.bin":
					a.Held = "held"
				case "p/d.bin":
					a.Rejected = true // the version before comes back out of the trash
				case "p/e.bin":
				default:
					a.Error = &contract.DataAnswerError{Code: contract.CodeInvalidState}
				}
				out = append(out, a)
			}
			others = nil // the router knows them, or they are gone here
			return out, nil
		}
		s.start()
		s.loop.Connected()
		<-s.ask("p")  // it can name p/d.bin while the version before is on its way back
		for range 2 { // and however often it is asked
			time.Sleep(time.Minute)
			s.names(s.ask("p"), "p/a.bin (input), p/c.bin (input)")
		}
	})
	bubble(t, "the router does not answer", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		looks(s, 0, Look{Changes: []contract.DataChange{aPut("p/a.bin", 0)}})
		s.say = func([]contract.DataChange) ([]contract.DataAnswer, error) { return nil, errors.New("lost") }
		s.start()
		s.loop.Connected()
		s.says(s.ask("p"), "0 unavailable")
	})
	bubble(t, "whatever makes it doubtful", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		looks(s, 10*time.Second, Look{})
		s.start()
		s.loop.Connected()
		for _, breaks := range []func(){s.loop.Disconnected, s.loop.Sleeping, s.loop.Connected} {
			s.loop.Woke()
			s.loop.Connected()
			got := s.ask("p")
			time.Sleep(time.Second)
			at := int(time.Since(s.from).Seconds())
			breaks()
			s.says(got, fmt.Sprintf("%d unavailable", at))
		}
		s.loop.Woke()
		s.loop.Connected()
		s.mu.Lock()
		s.look = func(context.Context, string) (Look, error) { return Look{}, errors.New("no disk") }
		s.mu.Unlock()
		time.Sleep(time.Minute)
		s.says(s.ask("p"), fmt.Sprintf("%d unavailable (big_files)", int(time.Since(s.from).Seconds())))
		if _, err := s.loop.Said(t.Context(), bSpace, ""); err == nil {
			t.Error("it knows a workspace that is not here")
		}
		if len(s.loop.askers) != 0 {
			t.Errorf("%d calls are left", len(s.loop.askers))
		}
	})
	bubble(t, "the folder does not come to rest", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.look = func(context.Context, string) (Look, error) {
			s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: aSet("p/data/a.bin", 2), From: "p/data/was.bin"}}})
			time.Sleep(time.Second)
			return Look{}, nil
		}
		s.start()
		s.loop.Connected()
		if line := <-s.ask("p"); !strings.HasSuffix(line, " unavailable (changed)") {
			t.Errorf("Said answers %q", line)
		}
	})
	bubble(t, "something is put to its place for an hour", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		looks(s, 0, Look{})
		s.place = func([]contract.DataSet) error {
			time.Sleep(time.Hour)
			return nil
		}
		s.start()
		s.loop.Connected()
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: aSet("p/data/a.bin", 2), From: "p/data/was.bin"}}})
		time.Sleep(time.Minute)
		got := s.ask("p")
		s.says(s.ask("q"), "60")
		s.says(got, "3600")
	})
	bubble(t, "something comes to its place while it looks", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		looks(s, 10*time.Second, Look{}, Look{}, fresh("p/data/a (conflict).bin"))
		s.start()
		s.loop.Connected()
		time.Sleep(11 * time.Second)
		got := s.ask("p")
		time.Sleep(5 * time.Second)
		s.loop.OnChanged(contract.DataChanged{Sets: []contract.DataNews{{Set: aSet("p/data/a.bin", 2), From: "p/data/was.bin"}}})
		synctest.Wait()
		s.says(got, "31 p/data/a (conflict).bin (input)")
	})
}

// data-moves.md §5.8: a transfer between two computers has a tunnel of its own, once.
func TestATransferBetweenTwoComputers(t *testing.T) {
	const other = "dev_01jx0000000000000000000002"
	relayed := func(o *contract.DataTransferOrder) { o.Relay, o.Transfer.From = true, other }
	given := func(o *contract.DataTransferOrder) { relayed(o); give(o) }
	hangs := func(ctx context.Context, _ contract.DataTransfer, _ contract.DataStore) error {
		<-ctx.Done()
		return ctx.Err()
	}
	runs := func(s *stage, run func(ctx context.Context, tr contract.DataTransfer, store contract.DataStore) error) {
		s.loop.o.Relay = func(ctx context.Context, tr contract.DataTransfer, store contract.DataStore) error {
			s.mu.Lock()
			s.note(&s.runs, "%s", tr.TransferID)
			s.mu.Unlock()
			return run(ctx, tr, store)
		}
	}
	bubble(t, "it comes and is placed", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		runs(s, func(ctx context.Context, tr contract.DataTransfer, store contract.DataStore) error {
			return bring(ctx, store, tr)
		})
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1, relayed)
		s.want(s.after(time.Minute, &s.did), "0 place data/a")
		s.want(s.after(0, &s.runs), "0 one")
	})
	bubble(t, "a device without tunnels", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		s.start()
		o := contract.DataTransferOrder{Transfer: contract.DataTransfer{TransferID: "one", Set: aSet("data/a", 1), From: other, To: here}, Relay: true}
		if _, err := s.loop.OnTransfer(t.Context(), o); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("it answers %v", err)
		}
	})
	bubble(t, "a cut is the router's to know, and nobody dials again", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		runs(s, func(context.Context, contract.DataTransfer, contract.DataStore) error {
			time.Sleep(5 * time.Second)
			return errors.New("cut")
		})
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1, relayed)
		s.order("two", "data/b", 1, given)
		s.want(s.after(time.Hour, &s.words), "5 one failed unavailable") // the giver says nothing
		if got := s.after(0, &s.runs); len(got) != 2 || len(s.loop.moves) != 0 {
			t.Errorf("%q, and %d transfers are left", got, len(s.loop.moves))
		}
	})
	bubble(t, "nothing moves", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		runs(s, hangs)
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1, relayed)
		s.order("two", "data/b", 1, given)
		s.want(s.after(5*time.Hour, &s.words), fmt.Sprintf("%d one failed unavailable", int(still.Seconds())))
		if len(s.loop.moves) != 1 {
			t.Error("the giver gave up, while the receiver can still be reading its disk")
		}
	})
	bubble(t, "it goes to sleep", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		runs(s, hangs)
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1, relayed)
		s.order("two", "data/b", 1, given)
		time.Sleep(3 * time.Second)
		s.loop.Sleeping()
		s.want(s.after(time.Second, &s.words), "3 one failed unavailable")
		if two := s.loop.moves["two"]; two != nil && two.given.IsZero() {
			t.Error("the computer that gives holds its tunnel")
		}
		s.order("three", "data/c", 1, relayed) // an order that came late
		s.want(s.after(time.Second, &s.words), "4 three failed unavailable")
	})
	bubble(t, "a network that costs money", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		costly := false
		s.loop.o.Costly = func() bool { s.mu.Lock(); defer s.mu.Unlock(); return costly }
		runs(s, hangs)
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1, relayed)
		s.order("asked", "data/b", 1, relayed, func(o *contract.DataTransferOrder) { o.Asked = true })
		time.Sleep(time.Second)
		s.mu.Lock()
		costly = true
		s.mu.Unlock()
		s.loop.Connected() // the facts are looked at
		s.want(s.after(5*time.Second, &s.words), "1 one failed unavailable")
	})
	bubble(t, "a computer that gives stays awake", contract.DeviceLaptop, func(t *testing.T, s *stage) {
		held := 0
		s.loop.o.Awake = func() func() { held++; return func() { held-- } }
		runs(s, func(context.Context, contract.DataTransfer, contract.DataStore) error {
			if held != 1 {
				t.Error("it may fall asleep")
			}
			time.Sleep(time.Minute)
			return nil
		})
		s.start()
		s.loop.Connected()
		s.order("one", "data/a", 1, given, func(o *contract.DataTransferOrder) { o.Background = false })
		s.want(s.after(3*time.Minute, &s.words))
		if held != 0 || len(s.loop.moves) != 0 {
			t.Errorf("%d holds, %d transfers", held, len(s.loop.moves))
		}
	})
}
