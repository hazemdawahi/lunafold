//go:build !windows

package starts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed/signedtest"
)

// startText is a true start of a command that writes its line.
func (w *world) startText() contract.StartText {
	at := time.Now().UnixMilli()
	return contract.StartText{Job: contract.NewID(contract.IDPrefixJob, time.Now()), To: here, SpaceID: space, Cwd: "search-model", Command: aLine,
		Seq: 5, At: at, Until: at + contract.OrderValidMs}
}

// A hub that lies: no command runs, nothing of it is on the disk, and the answer is no signed one (jobs.md §15.9, 1, 2 and 6).
func TestNothingRunsThatNoComputerSigned(t *testing.T) {
	change := func(old, new string) func(*world, *contract.JobStartMsg) {
		return func(w *world, m *contract.JobStartMsg) {
			if !strings.Contains(m.Signed.Text, old) {
				w.t.Fatalf("%q is not in %s", old, m.Signed.Text)
			}
			m.Signed.Text = strings.Replace(m.Signed.Text, old, new, 1)
		}
	}
	by := func(id string) func(*world, *contract.JobStartMsg) {
		return func(w *world, m *contract.JobStartMsg) { *m = *w.signText(w.startText(), id) }
	}
	for name, c := range map[string]struct {
		lie func(*world, *contract.JobStartMsg)
		why signed.No
	}{
		"the older form": {func(w *world, m *contract.JobStartMsg) {
			m.Signed = nil
			m.SpaceID, m.Cwd, m.Command, m.Seq, m.From = space, "search-model", aLine, 5, contract.JobFrom{DeviceID: laptop}
		}, signed.Unsigned},
		"another command beside the text": {func(w *world, m *contract.JobStartMsg) {
			m.Signed.Sig, m.Command = strings.Repeat("A", 86), aLine
		}, signed.Unsigned},
		"a changed command": {change("echo", "ecHo"), signed.Unsigned},
		"a changed folder":  {change("search-model", "search-modem"), signed.Unsigned},
		"a changed number":  {change(`"seq":5`, `"seq":4`), signed.Unsigned},
		"for another machine": {func(w *world, m *contract.JobStartMsg) {
			s := w.startText()
			s.To = desktop
			*m = *w.signText(s, laptop)
		}, signed.Unsigned},
		"under another id":   {func(w *world, m *contract.JobStartMsg) { m.JobID = w.startText().Job }, signed.Unsigned},
		"without a question": {func(w *world, m *contract.JobStartMsg) { m.Ask = "" }, signed.Unsigned},
		"by this server":     {by(here), signed.MayNot},
		"by another server": {func(w *world, m *contract.JobStartMsg) {
			w.books.Change(func(l *contract.MachineList) {
				l.Machines = append(l.Machines, signedtest.Server("dev_01m2h6rpe8nq3q1hhw4qwhkr9e", "trainer"))
			})
			by("dev_01m2h6rpe8nq3q1hhw4qwhkr9e")(w, m)
		}, signed.MayNot},
		"by nobody of the list": {by("dev_01m2h6rpe8nq3q1hhw4qwhkr9f"), signed.Signer},
		"by a computer that was removed": {func(w *world, _ *contract.JobStartMsg) {
			w.books.Remove(laptop)
			must(w.t, w.o.Book.Fresh(context.Background()))
		}, signed.Signer},
		"with a list that the hub hides": {func(w *world, m *contract.JobStartMsg) {
			w.books.Remove(laptop)
			w.books.Away(errors.New("no answer"))
			by(desktop)(w, m)
		}, signed.Lists},
		"to a machine without a list": {func(w *world, _ *contract.JobStartMsg) { w.o.Book.(book).Forget() }, signed.Signer},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, nil, func(t *testing.T, w *world) {
				m := w.signText(w.startText(), laptop)
				c.lie(w, m)
				a, err := w.s.Handle(context.Background(), m)
				var e *contract.Error
				if a.Answer != nil || !errors.As(err, &e) || e.Code != contract.CodeForbidden || e.Details["reason"] != string(c.why) {
					t.Fatalf("the answer is %+v, %v", a, err)
				}
				after(time.Minute)
				w.ran(0)
				if left, _ := os.ReadDir(w.notes); len(left) != 0 || len(w.s.List()) != 0 {
					t.Fatalf("something is left: %v", left)
				}
				if lines := w.o.Refusals.Lines(time.Now()); len(lines) != 1 || !strings.Contains(lines[0], "did not run") || strings.Contains(lines[0], "echo") {
					t.Fatalf("the status says %q", lines)
				}
			})
		})
	}
	t.Run("and a true one with other words beside it", func(t *testing.T) {
		in(t, nil, func(t *testing.T, w *world) {
			m := w.signText(w.startText(), laptop)
			m.Command, m.Cwd, m.From, m.Trust = "echo no >> marker", "", contract.JobFrom{DeviceID: desktop, Agent: "Nobody"}, &contract.TrustGrant{}
			if r, err := w.deliver(m); err != nil || r.State != contract.JobStartWaits {
				t.Fatalf("the answer is %+v, %v", r, err)
			}
			after(time.Minute)
			w.ran(1)
			if n := w.note(m.JobID); n.From != (contract.JobFrom{DeviceID: laptop}) || n.Cwd != "search-model" {
				t.Fatalf("it is %+v", n)
			}
		})
	})
}

// Whether a command sees every edit, and what of the ignored files comes home, is what the computer signed (jobs.md §15.1). A hub that
// puts one of them into the text, takes it out, swaps or empties it has no signed text any more. Beside the text it can write what it
// wants: that is not read.
func TestLiveAndResultsAreThoseThatWereSigned(t *testing.T) {
	const live, named = `,"live":true`, `,"results":["search-model/outputs","search-model/model.pt"]`
	both := []string{"search-model/outputs", "search-model/model.pt"}
	for name, c := range map[string]struct {
		live     bool
		results  []string
		old, new string
	}{
		"live added":                      {false, nil, `"seq":5`, `"seq":5` + live},
		"live taken away":                 {true, both, live, ""},
		"live turned off":                 {true, both, live, `,"live":false`},
		"live emptied":                    {true, both, live, `,"live":null`},
		"results added":                   {false, nil, `"seq":5`, `"seq":5,"results":["search-model/data"]`},
		"results taken away":              {true, both, named, ""},
		"results emptied":                 {true, both, named, `,"results":[]`},
		"one result added":                {true, both, `model.pt"]`, `model.pt","search-model/data"]`},
		"one result left out":             {true, both, `,"search-model/model.pt"]`, `]`},
		"another result":                  {true, both, "search-model/model.pt", "search-model/data.pt"},
		"results in another order":        {true, both, `"search-model/outputs","search-model/model.pt"`, `"search-model/model.pt","search-model/outputs"`},
		"live twice, the last one counts": {true, both, `"seq":5`, `"seq":5,"live":false`},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, nil, func(t *testing.T, w *world) {
				s := w.startText()
				s.Live, s.Results = c.live, c.results
				m := w.signText(s, laptop)
				if !strings.Contains(m.Signed.Text, c.old) {
					t.Fatalf("%q is not in %s", c.old, m.Signed.Text)
				}
				m.Signed.Text = strings.Replace(m.Signed.Text, c.old, c.new, 1)
				w.refusesWith(m, signed.Unsigned)
			})
		})
	}
	for name, c := range map[string]struct {
		live    bool
		results []string
		beside  func(*contract.JobStartMsg)
	}{
		"both beside a text without them": {false, nil, func(m *contract.JobStartMsg) { m.Live, m.Results = true, []string{"search-model/data"} }},
		"none beside a text with both":    {true, both, func(*contract.JobStartMsg) {}},
		"others beside a text with both":  {true, both, func(m *contract.JobStartMsg) { m.Results = []string{"search-model/data", "search-model/outputs"} }},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) { w.applied = 0 }, func(t *testing.T, w *world) {
				s := w.startText()
				s.Live, s.Results = c.live, c.results
				m := w.signText(s, laptop)
				c.beside(m)
				if r, err := w.deliver(m); err != nil || r.State != contract.JobStartWaits || r.Results != (c.results != nil) {
					t.Fatalf("the answer is %+v, %v", r, err)
				}
				if n := w.note(m.JobID); n.Keeps == c.live || !slices.Equal(n.Results, c.results) {
					t.Fatalf("it is noted with keeps %v and %q", n.Keeps, n.Results)
				}
				set(w, &w.applied, 9)
				after(time.Minute)
				w.ran(1)
			})
		})
	}
}

// refusesWith gives the device what a hub made, and nothing may come of it: no command, no note and no signed word.
func (w *world) refusesWith(m *contract.JobStartMsg, why signed.No) {
	w.t.Helper()
	a, err := w.s.Handle(context.Background(), m)
	var e *contract.Error
	if a.Answer != nil || !errors.As(err, &e) || e.Code != contract.CodeForbidden || e.Details["reason"] != string(why) {
		w.t.Fatalf("the answer is %+v, %v", a, err)
	}
	after(time.Minute)
	w.ran(0)
	if left, _ := os.ReadDir(w.notes); len(left) != 0 || len(w.s.List()) != 0 {
		w.t.Fatalf("something is left: %v", left)
	}
}

// A newer Lunafold can mean more than this one can do: then nothing runs here, and it hears why. An older one says nothing of live and
// results: its command keeps its files, and nothing that git ignores comes home.
func TestAnOlderLunafoldBesideANewerOne(t *testing.T) {
	in(t, nil, func(t *testing.T, w *world) {
		s := w.startText()
		s.Live, s.Results = true, []string{"search-model/outputs"}
		newer, err := signed.Sign(w.books.Book(laptop), contract.PurposeStart, struct {
			contract.StartText
			Nice bool `json:"nice"`
		}{s, true})
		must(t, err)
		w.refusesWith(&contract.JobStartMsg{JobID: s.Job, Signed: &newer, Ask: signed.NewAsk()}, signed.Update)
		if lines := w.o.Refusals.Lines(time.Now()); len(lines) != 1 || !strings.HasPrefix(lines[0], "A command came from a newer Lunafold. Update this one.") {
			t.Fatalf("the status says %q", lines)
		}
	})
	in(t, func(w *world) { w.applied = 0 }, func(t *testing.T, w *world) {
		m := w.signText(w.startText(), laptop)
		if strings.Contains(m.Signed.Text, "live") || strings.Contains(m.Signed.Text, "results") {
			t.Fatalf("a start without them says %s", m.Signed.Text)
		}
		if r, err := w.deliver(m); err != nil || r.State != contract.JobStartWaits || r.Results {
			t.Fatalf("the answer is %+v, %v", r, err)
		}
		if n := w.note(m.JobID); !n.Keeps || n.Results != nil {
			t.Fatalf("it is noted with keeps %v and %q", n.Keeps, n.Results)
		}
	})
}

// A true start that the hub delivers again and again runs once: at the same moment, after the job began, after a restart, and with a
// clock that was set back (jobs.md §15.9, 3).
func TestATrueStartRunsOnce(t *testing.T) {
	in(t, nil, func(t *testing.T, w *world) {
		m := w.signText(w.startText(), laptop)
		answers := make(chan contract.JobStartResult, 3)
		for range 3 {
			go func() { r, _ := w.deliver(m); answers <- r }()
		}
		for range 3 {
			if r := <-answers; r.State != contract.JobStartWaits && r.State != contract.JobStartRuns {
				t.Fatalf("the answer is %+v", r)
			}
		}
		after(time.Minute)
		w.ran(1)
		w.again()
		for _, wait := range []time.Duration{0, time.Hour, 24 * time.Hour} { // the note answers, whatever the clock says
			after(wait)
			if r, err := w.deliver(m); err != nil || r.State != contract.JobStartRuns {
				t.Fatalf("the answer after %v is %+v, %v", wait, r, err)
			}
		}
		after(time.Minute)
		w.ran(1)
	})
	t.Run("with the clock set back", func(t *testing.T) {
		in(t, func(w *world) { w.o.Clock = &shifted{Clock: contract.SystemClock} }, func(t *testing.T, w *world) {
			m := w.signText(w.startText(), laptop)
			if r, err := w.deliver(m); err != nil || r.State != contract.JobStartWaits {
				t.Fatalf("the answer is %+v, %v", r, err)
			}
			after(time.Minute)
			w.o.Clock.(*shifted).by = -time.Hour
			for range 2 {
				if r, err := w.deliver(m); err != nil || r.State != contract.JobStartRuns {
					t.Fatalf("the answer is %+v, %v", r, err)
				}
				after(time.Minute)
				w.ran(1)
				w.again()
			}
		})
	})
}

type shifted struct {
	contract.Clock
	by time.Duration
}

func (s *shifted) Now() time.Time { return s.Clock.Now().Add(s.by) }

// What was refused stays refused when its reason is gone: the caller can have started it elsewhere (jobs.md §15.9, 4 and 5).
func TestARefusalIsForGood(t *testing.T) {
	again := func(t *testing.T, w *world, m *contract.JobStartMsg, why contract.JobStartWhy) {
		t.Helper()
		for i := range 3 {
			if r, err := w.deliver(m); err != nil || r.State != contract.JobStartRefused || r.Why != why {
				t.Fatalf("the answer %d is %+v, %v", i, r, err)
			}
			after(time.Second)
			if i == 1 {
				w.again()
			}
		}
		w.ran(0)
	}
	t.Run("off here, and on again", func(t *testing.T) {
		in(t, func(w *world) { w.allowed = false }, func(t *testing.T, w *world) {
			m := w.signText(w.startText(), laptop)
			if r, err := w.deliver(m); err != nil || r.Why != contract.JobStartOffHere {
				t.Fatalf("the answer is %+v, %v", r, err)
			}
			set(w, &w.allowed, true)
			again(t, w, m, contract.JobStartOffHere)
		})
	})
	t.Run("full, and then there is room", func(t *testing.T) {
		in(t, func(w *world) { w.applied = 0 }, func(t *testing.T, w *world) {
			var ids []string
			for i := range contract.RunsWaitingMax {
				m := w.msg()
				m.Command += strings.Repeat(" ", i+1)
				w.ask(m)
				ids = append(ids, m.JobID)
			}
			m := w.signText(w.startText(), laptop)
			if r, err := w.deliver(m); err != nil || r.Why != contract.JobStartFull {
				t.Fatalf("the answer is %+v, %v", r, err)
			}
			for _, id := range ids {
				if ok, err := w.s.Cancel(context.Background(), id, contract.JobStopperOwner); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			set(w, &w.applied, 9)
			again(t, w, m, contract.JobStartFull)
		})
	})
	t.Run("the same as another one, which it names again", func(t *testing.T) {
		in(t, func(w *world) { w.applied = 0 }, func(t *testing.T, w *world) {
			first, m := w.startText(), w.signText(w.startText(), desktop)
			if r, err := w.deliver(w.signText(first, laptop)); err != nil || r.State != contract.JobStartWaits {
				t.Fatalf("the answer is %+v, %v", r, err)
			}
			for range 2 {
				if r, err := w.deliver(m); err != nil || r.Why != contract.JobStartSame || r.JobID != first.Job {
					t.Fatalf("the answer is %+v, %v", r, err)
				}
				w.again()
			}
		})
	})
	const minute = int64(time.Minute / time.Millisecond)
	for name, c := range map[string]struct {
		off   int64
		clock bool
	}{
		"11 minutes old": {-11 * minute, true}, "10 minutes old": {-10 * minute, false}, "from now": {0, false},
		"4 minutes ahead": {4 * minute, false}, "6 minutes ahead": {6 * minute, true}, "56 years ahead, for a clock of 1970": {56 * 365 * 24 * 60 * minute, true},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, nil, func(t *testing.T, w *world) {
				s := w.startText()
				s.At, s.Until = s.At+c.off, s.Until+c.off
				m := w.signText(s, laptop)
				if !c.clock {
					if r, err := w.deliver(m); err != nil || r.State != contract.JobStartWaits {
						t.Fatalf("the answer is %+v, %v", r, err)
					}
					after(time.Minute)
					w.ran(1)
					return
				}
				if r, err := w.deliver(m); err != nil || r.Why != contract.JobStartClock {
					t.Fatalf("the answer is %+v, %v", r, err)
				}
				if c.off > 0 && c.off < 24*60*minute { // its time comes, and it still is refused
					after(time.Duration(c.off) * time.Millisecond)
				}
				again(t, w, m, contract.JobStartClock)
			})
		})
	}
}

// Somebody stopped an id that never came here: when the hub delivers its start later, nothing runs (jobs.md §15.9, 9).
func TestAnIdThatWasClosed(t *testing.T) {
	in(t, nil, func(t *testing.T, w *world) {
		m := w.signText(w.startText(), laptop)
		if known, err := w.s.Close(m.JobID, laptop); known || err != nil {
			t.Fatal(known, err)
		}
		for i := range 3 {
			if r, err := w.deliver(m); err != nil || r.State != contract.JobStartRefused || r.Why != contract.JobStartOver {
				t.Fatalf("the answer %d is %+v, %v", i, r, err)
			}
			w.again()
		}
		after(time.Minute)
		w.ran(0)
		// One that is here is not closed over.
		n := w.signText(w.startText(), laptop)
		if r, err := w.deliver(n); err != nil || r.State != contract.JobStartWaits {
			t.Fatalf("the answer is %+v, %v", r, err)
		}
		if known, err := w.s.Close(n.JobID, laptop); !known || err != nil {
			t.Fatal(known, err)
		}
		after(time.Minute)
		w.ran(1)
		// The notes go after the time in which jobs are kept, far behind the end of every start.
		after(contract.JobKeepDays*24*time.Hour + 2*time.Hour)
		if left, _ := os.ReadDir(w.notes); len(left) != 0 {
			t.Fatalf("left are %v", left)
		}
	})
}

// A start of an older Lunafold that waits when the program is updated names nobody who signed it.
func TestAStartFromBeforeTheSignatures(t *testing.T) {
	in(t, func(w *world) {
		s := &Starts{o: w.o}
		must(w.t, os.MkdirAll(w.notes, 0o700))
		now := time.Now().UnixMilli()
		must(w.t, s.write(note{V: 1, JobID: theOldOne, SpaceID: space, Cwd: "search-model", Dir: filepath.Join(w.space, "search-model"), Command: aLine,
			From: contract.JobFrom{DeviceID: laptop}, AskedAt: now, MovedAt: now, BootID: w.o.BootID, State: waits}))
	}, func(t *testing.T, w *world) {
		after(time.Minute)
		w.notStarted(theOldOne, target, "It was asked for before commands were signed. Run it again.")
	})
}

const theOldOne = "job_01m4ct3ve8hmpcbsmmqz5y9jy0"

// A stop on a disk that takes nothing: the note is emptied and not taken away, so the start that the hub delivers again after a
// restart is still an old one.
func TestTheIdStaysWhenItsEndHasNoRoom(t *testing.T) {
	in(t, func(w *world) { w.applied = 0 }, func(t *testing.T, w *world) {
		m := w.signText(w.startText(), laptop)
		if r, err := w.deliver(m); err != nil || r.State != contract.JobStartWaits {
			t.Fatalf("the answer is %+v, %v", r, err)
		}
		// A folder in the place of the new note: no write of it gets through, as on a full disk.
		block := w.s.path(m.JobID) + newNote
		must(t, os.MkdirAll(filepath.Join(block, "x"), 0o700))
		if ok, err := w.s.Cancel(context.Background(), m.JobID, contract.JobStopperOwner); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if st, err := os.Stat(w.s.path(m.JobID)); err != nil || st.Size() != 0 {
			t.Fatalf("the note is %v, %v", st, err)
		}
		w.end()
		must(t, os.RemoveAll(block))
		set(w, &w.applied, 9)
		w.begin()
		for range 2 {
			if r, err := w.deliver(m); err != nil || r.Why != contract.JobStartOver {
				t.Fatalf("the answer is %+v, %v", r, err)
			}
			after(time.Minute)
		}
		w.ran(0)
	})
}
