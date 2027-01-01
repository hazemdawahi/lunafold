package starts

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datasync"
)

// What a Windows PC does in its own way, on every system, with the shell of that one.

func (w *world) spans(want ...datasync.JobSpan) {
	w.t.Helper()
	got := w.s.Spans()
	ok := len(got) == len(want)
	for i := 0; ok && i < len(got); i++ {
		ok = got[i].SpaceID == want[i].SpaceID && got[i].Root == want[i].Root && got[i].State == want[i].State && got[i].Waits == want[i].Waits &&
			got[i].Began.Equal(want[i].Began) && got[i].Ended.Equal(want[i].Ended)
	}
	if !ok {
		w.t.Fatalf("the projects with a command are %+v, want %+v", got, want)
	}
}

func span(state string, began time.Time) datasync.JobSpan {
	return datasync.JobSpan{SpaceID: space, Root: "search-model", State: state, Began: began}
}

// No command begins, and the router is asked for no big file, before what git ignores there was looked at once. A second start
// beside a command that runs has no look and waits for none.
func TestTheLookOfAPC(t *testing.T) {
	var looks atomic.Int64
	var broken atomic.Bool
	in(t, func(w *world) {
		w.o.PC = true
		w.o.Place.Look = func(_ context.Context, spaceID, folder string) error {
			if spaceID != space || folder != "search-model" || w.asked.Load() > 0 {
				t.Errorf("a look at %s %s, after %d questions", spaceID, folder, w.asked.Load())
			}
			if looks.Add(1) <= 3 || broken.Load() {
				return errors.New("no connection")
			}
			return nil
		}
	}, func(t *testing.T, w *world) {
		id := w.starts()
		set(w, &w.list, []contract.Job{{JobRecord: contract.JobRecord{JobID: id}, State: contract.JobRunning}})
		after(2 * time.Second) // two looks, the pause after the second is two seconds
		w.waits(id, data, "looking for big files", false)
		w.spans(span(datasync.JobWaits, time.Time{}))
		if looks.Load() != 2 || w.asked.Load() != 0 {
			t.Fatalf("%d looks, %d questions", looks.Load(), w.asked.Load())
		}
		w.again() // a new daemon looks again
		after(20 * time.Second)
		w.began(id)
		w.ran(1)
		if looks.Load() < 4 {
			t.Fatalf("the command began after %d looks", looks.Load())
		}
		w.spans(span(datasync.JobRuns, time.UnixMilli(w.note(id).StartedAt)))

		broken.Store(true)
		had, m := looks.Load(), w.msg()
		m.Command = "another"
		w.ask(m)
		after(2 * time.Second)
		w.began(m.JobID)
		if looks.Load() != had {
			t.Fatal("a look beside a command that runs")
		}
	})
}

// A command goes with its keeper there: one that was cut off, also one whose folder went, has its proof without a new sign-in.
// Two in one project have theirs when both are over, and then the project has no command.
func TestTheEndOnAPC(t *testing.T) {
	for name, gone := range map[string]bool{"its keeper was killed": false, "its folder went": true} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) { w.o.PC = true }, func(t *testing.T, w *world) {
				job := func(id string, state contract.JobState) contract.Job {
					return contract.Job{JobRecord: contract.JobRecord{JobID: id}, State: state}
				}
				first := w.starts()
				set(w, &w.list, []contract.Job{job(first, contract.JobRunning)})
				after(3 * time.Second)
				began := time.UnixMilli(w.note(first).StartedAt)
				second := w.msg()
				second.Command = "another"
				set(w, &w.list, []contract.Job{job(first, contract.JobRunning), job(second.JobID, contract.JobRunning)})
				w.ask(second)
				after(3 * time.Second)
				w.began(second.JobID)
				lost := []contract.Job{job(second.JobID, contract.JobRunning)}
				if !gone {
					lost = append(lost, job(first, contract.JobLost))
				}
				set(w, &w.list, lost)
				after(time.Hour)
				if n := w.note(first); !n.Lost || n.Gone != gone || n.EndSeq != 0 {
					t.Fatalf("while another one runs there: %+v", n)
				}
				w.spans(span(datasync.JobRuns, began))
				w.again()
				w.spans(span(datasync.JobRuns, began))

				set(w, &w.flush, func() (int64, error) { return 0, errors.New("no connection") })
				over := span(datasync.JobEnded, began)
				over.Ended = time.UnixMilli(time.Now().UnixMilli())
				set(w, &w.list, append(lost[1:], contract.Job{JobRecord: contract.JobRecord{JobID: second.JobID}, State: contract.JobEnded,
					End: &contract.JobEnd{EndedAt: over.Ended.UnixMilli()}}))
				after(time.Minute)
				w.spans(over)
				w.again()
				w.spans(over)
				set(w, &w.flush, func() (int64, error) { return 9, nil })
				after(2 * contract.DataSettleMs * time.Millisecond)
				if a, b := w.note(first), w.note(second.JobID); a.EndSeq != 9 || b.EndSeq != 9 {
					t.Fatalf("the proofs are %d and %d", a.EndSeq, b.EndSeq)
				}
				w.spans()
			})
		})
	}
}

// endsNow has the command of a start run for an hour and end, and gives when it began and ended.
func (w *world) endsNow(id string) (began, ended time.Time) {
	w.t.Helper()
	job := contract.Job{JobRecord: contract.JobRecord{JobID: id}, State: contract.JobRunning}
	set(w, &w.list, []contract.Job{job})
	after(3 * time.Second)
	w.began(id)
	after(time.Hour)
	ended = time.UnixMilli(time.Now().UnixMilli())
	job.State, job.End = contract.JobEnded, &contract.JobEnd{EndedAt: ended.UnixMilli()}
	set(w, &w.list, []contract.Job{job})
	after(time.Minute)
	return time.UnixMilli(w.note(id).StartedAt), ended
}

func ready(context.Context, Start, func(State)) ([]string, error) { return nil, nil }

// Of several commands in one project the looks need the end of the newest one without a proof, and whether a start waits there.
func TestTheSpanOfSeveralCommands(t *testing.T) {
	in(t, func(w *world) {
		w.o.PC = true
		w.flush = func() (int64, error) { return 0, errors.New("no connection") }
	}, func(t *testing.T, w *world) {
		first := w.starts()
		began, ended := w.endsNow(first)
		want := span(datasync.JobEnded, began)
		want.Ended = ended
		w.spans(want)

		set(w, &w.setup, waiting("installing packages (uv)"))
		second := w.msg()
		second.Command = "another"
		w.ask(second)
		after(time.Second)
		want.Waits = true
		w.spans(want)

		set(w, &w.setup, ready)
		w.again()
		_, want.Ended = w.endsNow(second.JobID)
		want.Waits = false
		w.spans(want)
	})
}

// The looks ask for the projects with each file. That of a start that waits is looked up once a second, since its files can
// still come, and with them the top of the project; and anew right before the look for the command.
func TestTheProjectOfAStartThatWaits(t *testing.T) {
	looked := make(chan string, 1)
	in(t, func(w *world) {
		top := filepath.Join(w.space, "search-model", ".git")
		w.o.PC, w.applied = true, 0
		w.o.Place.Files = func(_ context.Context, s Start) (int64, error) {
			if get(w, &w.applied) >= s.Seq { // the last file comes right behind a question
				w.s.Spans()
				must(t, os.MkdirAll(top, 0o755))
			}
			return s.Seq, nil
		}
		w.o.Place.Look = func(_ context.Context, _, folder string) error {
			looked <- folder + " " + w.s.Spans()[0].Root
			return nil
		}
	}, func(t *testing.T, w *world) {
		m := w.msg()
		m.Cwd = "search-model/src"
		w.ask(m)
		after(time.Second)
		is := func(root string) {
			t.Helper()
			want := span(datasync.JobWaits, time.Time{})
			want.Root = root
			w.spans(want)
		}
		top := filepath.Join(w.space, "search-model", ".git")
		is("search-model/src")
		must(t, os.Mkdir(top, 0o755))
		is("search-model/src")
		after(lookEvery)
		is("search-model")
		must(t, os.Remove(top))
		after(lookEvery)
		is("search-model/src")
		set(w, &w.applied, 7)
		after(5 * time.Second)
		if got := <-looked; got != "search-model search-model" {
			t.Fatalf("the look was at %s", got)
		}
	})
}

// What the person does in the project between the look and the command is told before the command. What is missing here after
// that has to come first.
func TestAChangeBehindTheLook(t *testing.T) {
	for name, changes := range map[string]bool{"nothing changed": false, "a big file went": true} {
		t.Run(name, func(t *testing.T) {
			var looks atomic.Int64
			in(t, func(w *world) {
				w.o.PC = true
				w.setup = func(context.Context, Start, func(State)) ([]string, error) { return nil, errors.New("not yet") }
				w.o.Place.Look = func(context.Context, string, string) error {
					if looks.Add(1) == 2 {
						set(w, &w.missing, lacks("", 28<<30))
					}
					return nil
				}
				w.o.Place.Unseen = func(spaceID, folder string) bool {
					return spaceID == space && folder == "search-model" && changes && looks.Load() == 1
				}
			}, func(t *testing.T, w *world) {
				id := w.starts()
				after(time.Minute)
				w.waits(id, setup, "looking at the packages", true)
				if looks.Load() != 1 {
					t.Fatalf("%d looks", looks.Load())
				}
				set(w, &w.setup, ready)
				after(time.Minute)
				if changes {
					w.waits(id, data, "waiting for data/ (28 GB left) from MacBook Air, which has to stay on", false)
					set(w, &w.missing, func() (contract.DataMissing, error) { return contract.DataMissing{}, nil })
					after(2 * contract.RunDataAskMs * time.Millisecond)
				}
				w.began(id)
				w.ran(1)
				if got := looks.Load(); got > 2 || got == 2 != changes {
					t.Fatalf("%d looks", got)
				}
			})
		})
	}
}

// wrongClock is a clock that somebody sets.
type wrongClock struct {
	contract.Clock
	ahead atomic.Int64
}

func (c *wrongClock) Now() time.Time { return c.Clock.Now().Add(time.Duration(c.ahead.Load())) }

// A clock that is an hour ahead is set right while a command runs. What the command writes from then on counts, and so does what
// it wrote before, whose time is later than now.
func TestTheClockOfAPCIsSetBack(t *testing.T) {
	clock := &wrongClock{Clock: contract.SystemClock}
	in(t, func(w *world) {
		w.o.PC, w.o.Clock = true, clock
		clock.ahead.Store(int64(time.Hour))
	}, func(t *testing.T, w *world) {
		id := w.starts()
		job := contract.Job{JobRecord: contract.JobRecord{JobID: id}, State: contract.JobRunning}
		set(w, &w.list, []contract.Job{job})
		after(10 * time.Minute)
		checkpoint := clock.Now()
		clock.ahead.Store(0)
		right := time.Now()
		after(contract.RunFollowMs * time.Millisecond)
		began := time.UnixMilli(w.note(id).StartedAt)
		if began.After(right) || began.Before(right.Add(-2*contract.RunFollowMs*time.Millisecond-time.Second)) {
			t.Fatalf("it began at %s, and the clock was set back at %s", began, right)
		}
		w.again()
		after(time.Minute)
		w.spans(span(datasync.JobRuns, began))

		set(w, &w.fresh, func() ([]contract.FreshFile, error) {
			return []contract.FreshFile{{Path: "search-model/runs/a.pt", ChangedAt: checkpoint.UnixMilli()}}, nil
		})
		job.State, job.End = contract.JobEnded, &contract.JobEnd{EndedAt: time.Now().UnixMilli()}
		set(w, &w.list, []contract.Job{job})
		after(30 * time.Minute)
		if n := w.note(id); n.EndedAt == 0 || n.EndSeq != 0 {
			t.Fatalf("the proof does not wait for the checkpoint: %+v", n)
		}
		set(w, &w.fresh, func() ([]contract.FreshFile, error) { return nil, nil })
		after(time.Minute)
		if n := w.note(id); n.EndSeq != 9 {
			t.Fatalf("no proof: %+v", n)
		}
	})
}

// A PC that was off for longer than a note is kept still sends the results of its last command. A note goes at that age once
// the router was there and the results did not all leave.
func TestAPCThatWasOffForAWeek(t *testing.T) {
	for name, settles := range map[string]bool{"all is sent": true, "a file never settles": false} {
		t.Run(name, func(t *testing.T) {
			offline := func() (int64, error) { return 0, errors.New("no connection") }
			in(t, func(w *world) { w.o.PC, w.flush = true, offline }, func(t *testing.T, w *world) {
				id := w.starts()
				began, ended := w.endsNow(id)
				w.end()
				time.Sleep(keepFor + 24*time.Hour)
				w.begin()
				after(24 * time.Hour) // on again, and without a connection
				want := span(datasync.JobEnded, began)
				want.Ended = ended
				w.spans(want)
				if !settles {
					set(w, &w.fresh, func() ([]contract.FreshFile, error) {
						return []contract.FreshFile{{Path: "search-model/runs/a.pt", ChangedAt: ended.UnixMilli()}}, nil
					})
				}
				set(w, &w.flush, func() (int64, error) { return 9, nil })
				after(2 * contract.DataSettleMs * time.Millisecond)
				if n := w.note(id); settles && n.EndSeq != 9 {
					t.Fatalf("no proof: %+v", n)
				}
				after(2 * time.Hour)
				if _, err := os.Stat(filepath.Join(w.notes, id+".json")); !errors.Is(err, os.ErrNotExist) || w.note(id).JobID != "" {
					t.Fatalf("the note stays: %+v, %v", w.note(id), err)
				}
			})
		})
	}
}

// Of what stays here only a file that nothing wrote or changed since the command began is none of its results.
func TestAFileThatIsHeldOnAPC(t *testing.T) {
	t.Setenv("LUNAFOLD_TEST_HOOKS", "1")
	t.Setenv(testQuietEnv, "200")
	w := newWorld(t)
	w.o.PC = true
	defer w.cleanJobs()
	at := func(name string) string { return filepath.Join(w.space, "search-model", name) }
	for _, name := range []string{"held.db", "moved.txt"} {
		must(t, os.WriteFile(at(name), []byte("x"), 0o600))
	}
	time.Sleep(50 * time.Millisecond)
	w.pending = []string{"search-model/held.db", "search-model/new.txt"}
	w.begin()
	defer w.end()
	m := w.msg()
	m.Command = moves // the time of the last write stays
	w.ask(m)
	eventually(t, "its end", func() bool { return w.note(m.JobID).EndedAt != 0 })
	w.began(m.JobID) // a start without a command has an end too, and says why
	time.Sleep(time.Second)
	if w.note(m.JobID).EndSeq != 0 {
		t.Fatal("proved although a file of the command stays")
	}
	set(w, &w.pending, []string{"search-model/held.db"})
	eventually(t, "the proof", func() bool { return w.note(m.JobID).EndSeq != 0 })
}

// The folder of a command keeps its name on a PC, also one that begins with a dot.
func TestTheNameOfAFolderOnAPC(t *testing.T) {
	in(t, func(w *world) { w.o.PC = true }, func(t *testing.T, w *world) {
		must(t, os.MkdirAll(filepath.Join(w.space, ".dotfiles", ".config"), 0o700))
		for _, cwd := range []string{"", ".dotfiles", ".dotfiles/.config", "search-model", "not/there"} {
			if got := w.s.spelled(w.space, cwd); got != cwd {
				t.Errorf("%q is %q", cwd, got)
			}
		}
	})
}

// A device that was cut off while it started a command knows since when what it wrote counts.
func TestACommandThatBeganUnseen(t *testing.T) {
	in(t, func(w *world) {
		w.o.PC = true
		w.o.Shell = func(ctx context.Context, _ io.Reader, _ ...string) *exec.Cmd {
			self, _ := os.Executable()
			return exec.CommandContext(ctx, self, "-test.run=^$") // it says nothing of a command
		}
	}, func(t *testing.T, w *world) {
		m := w.msg()
		must(t, os.Mkdir(filepath.Join(w.jobs, m.JobID), 0o700))
		began := time.Now()
		w.ask(m)
		after(time.Minute)
		w.began(m.JobID)
		if at := time.UnixMilli(w.note(m.JobID).StartedAt); at.Sub(began) > time.Second {
			t.Fatalf("it began %s after it was asked for", at.Sub(began))
		}
	})
}

// A job that looks lost at one look after the other counts as lost for its note after ten of them, a second apart, however many come
// at once. The store has it for as long as its folder is there, and the starts from then on (D-1198).
func TestALostJobStaysInAList(t *testing.T) {
	in(t, nil, func(t *testing.T, w *world) {
		id := w.starts()
		folder := filepath.Join(w.jobs, id)
		must(t, os.Mkdir(folder, 0o700))
		is := func(state contract.JobState) {
			set(w, &w.list, []contract.Job{{JobRecord: contract.JobRecord{JobID: id}, State: state}})
		}
		is(contract.JobRunning)
		after(3 * time.Second)
		is(contract.JobLost)
		for range 100 {
			w.s.look()
			after(50 * time.Millisecond)
		}
		if n := w.note(id); n.Lost || n.EndedAt != 0 {
			t.Fatalf("after five seconds: %+v", n)
		}
		is(contract.JobRunning)
		after(10 * time.Second)
		is(contract.JobLost)
		after(5 * time.Second)
		if n := w.note(id); n.Lost {
			t.Fatalf("the looks before it ran again count: %+v", n)
		}
		after(15 * time.Second)
		if n := w.note(id); !n.Lost {
			t.Fatalf("after twenty seconds: %+v", n)
		}
		if l := w.s.List(); len(l) != 0 {
			t.Fatalf("the store has it, and the starts too: %+v", l)
		}
		must(t, os.Remove(folder))
		set(w, &w.list, nil)
		if l := w.s.List(); len(l) != 1 || !l[0].Lost || l[0].JobID != id {
			t.Fatalf("its folder went, and it is in no list: %+v, note %+v", l, w.note(id))
		}
	})
}

func TestWhatAPCRefuses(t *testing.T) {
	in(t, func(w *world) { w.o.PC, w.applied = true, 0 }, func(t *testing.T, w *world) {
		m := w.msg()
		m.Command = "echo a\necho b"
		if r := w.ask(m); r.State != contract.JobStartRefused || r.Why != contract.JobStartCommand {
			t.Fatalf("two lines: %+v", r)
		}
		id := w.starts()
		w.end()
		w.o.BootID = "another sign-in"
		w.begin()
		after(time.Second)
		w.notStarted(id, target, "gpu-box was restarted or signed out before everything was ready.")
	})
}

// A file that this device can never keep ends the start with the name of the file, on every system.
func TestAFileThatCannotBeKept(t *testing.T) {
	for want, c := range map[string]struct {
		folder, file string
		link         bool
	}{
		"gpu-box cannot keep data/aux.bin (28 GB) under this name. Give it another name, then start it again.":                         {"data/aux.bin", "data/aux.bin", false},
		"gpu-box cannot keep data/b.bin (28 GB) under this name. Give it another name, then start it again.":                           {"data/b.bin", "", false},
		"gpu-box cannot keep data/con (28 GB) under this name. Give it another name, then start it again.":                             {"data/con", "data/con", false},
		"gpu-box cannot keep data/raw/ (28 GB), because of the name of data/raw/con.txt. Give it another name, then start it again.":   {"data/raw", "data/raw/con.txt", false},
		"gpu-box cannot keep data/raw/ (28 GB), because of a name in it.":                                                              {"data/raw", "", false},
		"gpu-box cannot keep data/ (28 GB), because data is a link to another place there. Make it a folder, then start it again.":     {"data", "data", true},
		"gpu-box cannot keep data/ (28 GB), because data/raw is a link to another place there. Make it a folder, then start it again.": {"data", "data/raw", true},
	} {
		in(t, func(w *world) {
			w.missing = func() (contract.DataMissing, error) {
				return contract.DataMissing{Files: 1, Bytes: 28 << 30, Folder: "search-model/" + c.folder, From: laptop, Why: contract.DataWhyRefused}, nil
			}
			w.o.Refused = func(spaceID, path string) (string, bool) {
				if spaceID != space || path != "search-model/"+c.folder || c.file == "" {
					return "", false
				}
				return "search-model/" + c.file, c.link
			}
		}, func(t *testing.T, w *world) {
			id := w.starts()
			after(5 * time.Second)
			w.notStarted(id, data, want)
		})
	}
}
