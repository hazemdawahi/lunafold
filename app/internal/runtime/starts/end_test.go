//go:build !windows

package starts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// leave writes the note that a program which was cut off in launching leaves.
func (w *world) leave() string {
	w.t.Helper()
	m, now := w.msg(), time.Now().UnixMilli()
	b, err := json.Marshal(note{V: 1, JobID: m.JobID, SpaceID: m.SpaceID, Cwd: m.Cwd, Dir: filepath.Join(w.space, m.Cwd), Command: m.Command, Seq: m.Seq,
		From: m.From, AskedAt: now, MovedAt: now, BootID: w.o.BootID, State: launching, Over: []string{files, env, setup, data}})
	must(w.t, err)
	must(w.t, os.MkdirAll(w.notes, 0o700))
	must(w.t, os.WriteFile(filepath.Join(w.notes, m.JobID+".json"), b, 0o600))
	return m.JobID
}

// lists is what the store has now: jobs that run, or that ended in this moment.
func (w *world) lists(state contract.JobState, ids ...string) {
	var all []contract.Job
	now := time.Now().UnixMilli()
	for _, id := range ids {
		j := contract.Job{JobRecord: contract.JobRecord{JobID: id, StartedAt: now}, State: state}
		if state == contract.JobEnded {
			j.End = &contract.JobEnd{EndedAt: now}
		}
		all = append(all, j)
	}
	set(w, &w.list, all)
}

// The program was cut off while it started the command, and the next one gave up on it. When the command begins after all, its
// start knows that soon, and has no end before the real one.
func TestACommandThatBeginsLate(t *testing.T) {
	const looks = contract.RunFollowMs*time.Millisecond + time.Second
	for name, c := range map[string]struct{ late, within time.Duration }{
		"after minutes": {contract.RunUnknownLookMs * time.Millisecond / 2, looks},
		"much later":    {3 * contract.RunUnknownLookMs * time.Millisecond, time.Hour + looks},
	} {
		t.Run(name, func(t *testing.T) {
			var id string
			in(t, func(w *world) { id = w.leave() }, func(t *testing.T, w *world) {
				after(15 * time.Second)
				if n := w.note(id); n.State != ended || n.Why != unknown || n.EndedAt == 0 {
					t.Fatalf("it is %+v", n)
				}
				after(c.late)
				w.lists(contract.JobRunning, id)
				after(c.within)
				w.began(id)
				if n, in := w.note(id), w.s.Folders(); n.EndedAt != 0 || n.Why != "" || n.Text != "" || len(in) != 1 {
					t.Fatalf("it has an old end: %+v, works in %v", n, in)
				}
				after(time.Hour)
				if n := w.note(id); n.EndSeq != 0 || n.EndedAt != 0 {
					t.Fatalf("it runs, and its end is proved: %+v", n)
				}
				w.again()
				w.lists(contract.JobEnded, id)
				end := time.Now().UnixMilli()
				after(2 * looks)
				if n := w.note(id); n.EndedAt != end || n.EndSeq != 9 {
					t.Fatalf("its real end is not there: %+v", n)
				}
			})
		})
	}
}

// What the router does not know yet of big files holds the proof of the end back, but for one that nobody here can read: that one
// never goes, and the job says so when it is of its time.
func TestBigFilesAtTheEnd(t *testing.T) {
	for name, c := range map[string]struct {
		left    bool
		changed time.Duration // from the end of the job
		waits   time.Duration // for the proof
		note    bool
	}{
		"from before the end":          {changed: -time.Minute, waits: day},
		"from after the end":           {changed: time.Second, waits: 0},
		"the clock was set back":       {changed: 2 * time.Hour, waits: 2 * time.Hour},
		"nobody can read it":           {left: true, changed: -time.Minute, note: true},
		"nobody could read it earlier": {left: true, changed: -2 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, nil, func(t *testing.T, w *world) {
				id := w.starts()
				w.lists(contract.JobRunning, id)
				after(time.Hour)
				at := time.Now().Add(c.changed).UnixMilli()
				set(w, &w.fresh, func() ([]contract.FreshFile, error) {
					return []contract.FreshFile{{Path: "search-model/checkpoints/last.pt", Size: 5 << 30, ChangedAt: at, Left: c.left}}, nil
				})
				w.lists(contract.JobEnded, id)
				if c.waits > 0 {
					after(min(c.waits, 3*time.Hour) - time.Minute)
					if n := w.note(id); n.EndedAt == 0 || n.EndSeq != 0 {
						t.Fatalf("proved although the file is only here: %+v", n)
					}
					if c.waits == day {
						return
					}
				}
				after(10 * time.Minute)
				s, _ := w.s.Of(id)
				if s.EndSeq != 9 || slices.Contains(s.Notes, "left") != c.note {
					t.Fatalf("the end says %+v", s)
				}
			})
		})
	}
}

// The same for ordinary files, with the real times of a disk.
func TestOrdinaryFilesAtTheEnd(t *testing.T) {
	t.Setenv("LUNAFOLD_TEST_HOOKS", "1")
	t.Setenv(testQuietEnv, "200")
	file := func(p string, held bool) []contract.UnsentFile {
		return []contract.UnsentFile{{Path: "elsewhere/a.txt", Held: true}, {Path: p, Bytes: 2 << 30, Held: held}}
	}
	for name, c := range map[string]struct {
		change  func(*world)
		command string
		then    func(*world) // nil: the proof is there at once
		note    bool
	}{
		"nobody can read a result": {change: func(w *world) { w.unsent = file("search-model/last.pt", true) },
			command: "echo x > last.pt; chmod 0 last.pt", note: true},
		"nobody can read a big result": {change: func(w *world) { // the file sync does not open it, so it names it as one that goes
			w.unsent = file("search-model/big.pt", false)
			w.fresh = func() ([]contract.FreshFile, error) {
				return []contract.FreshFile{{Path: "search-model/big.pt", Size: 2 << 30, ChangedAt: time.Now().UnixMilli(), Left: true}}, nil
			}
		}, command: "echo x > big.pt; chmod 0 big.pt", note: true},
		"nobody can read a folder": {change: func(w *world) { w.unsent = file("search-model/out/", true) },
			command: "mkdir out; chmod 0 out", note: true},
		"nobody could read a file before": {change: func(w *world) {
			w.unsent = file("search-model/old.pt", true)
			must(w.t, os.WriteFile(filepath.Join(w.space, "search-model", "old.pt"), nil, 0))
			time.Sleep(50 * time.Millisecond)
		}, command: "true"},
		"nobody can read a file of another project": {change: func(w *world) {
			w.unsent = file("other/last.pt", true)
			must(w.t, os.Mkdir(filepath.Join(w.space, "other"), 0o755))
		}, command: "echo x > ../other/last.pt"},
		"a large one is on its way": {change: func(w *world) { w.unsent = file("search-model/model.bin", false) },
			command: "echo x > model.bin", then: func(w *world) { set(w, &w.unsent, nil) }},
		"not every file was looked at": {change: func(w *world) { w.unsure = true },
			command: "echo x > a.txt", then: func(w *world) { set(w, &w.unsure, false) }},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c.change(w)
			w.begin()
			defer func() { w.end() }()
			m := w.msg()
			m.Command = c.command
			w.ask(m)
			eventually(t, "its end", func() bool { return w.note(m.JobID).EndedAt != 0 })
			if c.then != nil {
				time.Sleep(time.Second)
				if w.note(m.JobID).EndSeq != 0 {
					t.Fatal("proved although a file is only here")
				}
				c.then(w)
			}
			eventually(t, "the proof", func() bool { return w.note(m.JobID).EndSeq != 0 })
			w.again()
			if s, _ := w.s.Of(m.JobID); s.EndSeq != 9 || slices.Contains(s.Notes, "left") != c.note {
				t.Fatalf("the end says %+v", s)
			}
		})
	}
	t.Run("the clock was set back", func(t *testing.T) {
		var back time.Duration
		w := newWorld(t)
		w.o.Clock = sleeper{contract.SystemClock, w, &back}
		w.pending = []string{"search-model/a.txt"}
		w.begin()
		defer w.end()
		m := w.msg()
		m.Command = "sleep 1"
		w.ask(m)
		eventually(t, "the job", func() bool { return w.note(m.JobID).State == started })
		set(w, &back, -time.Hour)
		for deadline := time.Now().Add(1500 * time.Millisecond); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) { // also after the end
			must(t, os.WriteFile(filepath.Join(w.space, "search-model", "a.txt"), []byte("x"), 0o644))
		}
		eventually(t, "its end", func() bool { return w.note(m.JobID).EndedAt != 0 })
		time.Sleep(time.Second)
		if w.note(m.JobID).EndSeq != 0 {
			t.Fatal("proved although nobody knows from when the file is")
		}
		set(w, &back, 0)
		eventually(t, "the proof", func() bool { return w.note(m.JobID).EndSeq != 0 })
	})
}

// The list of what was not sent is that of the last flush. So two jobs that end together are proved one after the other.
func TestTwoEndsAtOnce(t *testing.T) {
	in(t, nil, func(t *testing.T, w *world) {
		a := w.starts()
		m := w.msg()
		m.Command = "echo other"
		w.ask(m)
		w.lists(contract.JobRunning, a, m.JobID)
		after(time.Minute)
		var now, most atomic.Int64
		set(w, &w.flush, func() (int64, error) {
			most.Store(max(most.Load(), now.Add(1)))
			defer now.Add(-1)
			time.Sleep(10 * time.Second)
			return 9, nil
		})
		w.lists(contract.JobEnded, a, m.JobID)
		after(time.Minute)
		if x, y := w.note(a).EndSeq, w.note(m.JobID).EndSeq; x != 9 || y != 9 || most.Load() != 1 {
			t.Fatalf("they are %d and %d, with %d flushes at once", x, y, most.Load())
		}
	})
}
