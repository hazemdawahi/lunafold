//go:build !windows

package starts

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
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
	waits := func(paths ...string) (out []contract.UnsentFile) {
		for _, p := range paths {
			out = append(out, contract.UnsentFile{Path: p, Bytes: 2, Held: true, Why: contract.JobResultNoRoom})
		}
		return out
	}
	large := contract.UnsentFile{Path: "search-model/z.bin", Bytes: 6, Held: true, Why: contract.JobResultTooLarge}
	said := func(b *contract.JobResultStays) string {
		if b == nil {
			return ""
		}
		var files []string
		for _, f := range b.Files {
			size := int64(0)
			if f.Size != nil {
				size = *f.Size
			}
			files = append(files, fmt.Sprintf("%s %d %s", f.Path, size, f.Why))
		}
		return fmt.Sprint(b.Count, " ", strings.Join(files, ", "))
	}
	for name, c := range map[string]struct {
		change  func(*world)
		command string
		then    func(*world) // nil: the proof is there at once
		note    bool
		waits   string // what Behind says before the proof
		behind  string // and with it, when there is a note
	}{
		"a result without room": {change: func(w *world) { w.unsent = waits("search-model/out/model.bin") },
			command: "mkdir out; echo x > out/model.bin", then: func(w *world) { set(w, &w.unsent, nil) }, waits: "1 search-model/out/model.bin 2 no_room"},
		"a result that waits for the next day": {change: func(w *world) {
			w.unsent = waits("search-model/a.bin")
			w.unsent[0].Why = contract.JobResultDay
		}, command: "echo x > a.bin", then: func(w *world) { set(w, &w.unsent, nil) }, waits: "1 search-model/a.bin 2 day"},
		"an edit on a used-up day, and an older one": {change: func(w *world) {
			w.unsent = []contract.UnsentFile{{Path: "search-model/a.txt", Bytes: 2}, {Path: "search-model/old.txt", Bytes: 2}}
			w.flush = func() (int64, error) { return 0, contract.NewError(contract.CodePlatformQuotaExceeded, "used up") }
			w.unsure = true
			must(w.t, os.WriteFile(filepath.Join(w.space, "search-model", "old.txt"), nil, 0o600))
			time.Sleep(50 * time.Millisecond)
		}, command: "echo x > a.txt", then: func(w *world) {
			set(w, &w.flush, func() (int64, error) { return 9, nil })
			set(w, &w.unsure, false)
			set(w, &w.unsent, nil)
		}, waits: "1 search-model/a.txt 2 day"},
		"a new repository without room": {change: func(w *world) {
			w.unsent = []contract.UnsentFile{{Path: "search-model/a.txt", Bytes: 2}}
			w.flush = func() (int64, error) {
				return 0, contract.NewError(contract.CodeInsufficientStorage, "full").WithDetails(map[string]any{"limitName": "storageBudgetBytes"})
			}
		}, command: "echo x > a.txt", then: func(w *world) {
			set(w, &w.flush, func() (int64, error) { return 9, nil })
			set(w, &w.unsent, nil)
		}, waits: "1 search-model/a.txt 2 no_room"},
		"a new repository in the project without room": {change: func(w *world) { // no flush of the project waits for it
			w.unsent = []contract.UnsentFile{{Path: "search-model/a.txt", Bytes: 2, Why: contract.JobResultNoRoom}}
		}, command: "echo x > a.txt", then: func(w *world) { set(w, &w.unsent, nil) }, waits: "1 search-model/a.txt 2 no_room"},
		"one waits, and one is too large": {change: func(w *world) {
			w.unsent = append(waits("search-model/a.bin"), large)
		}, command: "echo x > a.bin; echo x > z.bin", then: func(w *world) { set(w, &w.unsent, []contract.UnsentFile{large}) },
			waits: "2 search-model/a.bin 2 no_room, search-model/z.bin 6 too_large", note: true, behind: "1 search-model/z.bin 6 too_large"},
		"a commit without room": {change: func(w *world) {
			w.unsent = waits("search-model/.git/objects/aa/1", "search-model/.git/refs/heads/main")
		},
			command: "mkdir -p .git/objects/aa .git/refs/heads; echo x > .git/objects/aa/1; echo x > .git/refs/heads/main",
			then:    func(w *world) { set(w, &w.unsent, nil) }, waits: "1 search-model/.git/ 4 no_room"},
		"more than have a name": {change: func(w *world) {
			w.unsent = waits("search-model/a", "search-model/b", "search-model/c", "search-model/d")
		}, command: "touch a b c d", then: func(w *world) { set(w, &w.unsent, nil) },
			waits: "4 search-model/a 2 no_room, search-model/b 2 no_room, search-model/c 2 no_room"},
		"one from before has no room": {change: func(w *world) {
			w.unsent = waits("search-model/old.bin")
			must(w.t, os.WriteFile(filepath.Join(w.space, "search-model", "old.bin"), nil, 0o600))
			time.Sleep(50 * time.Millisecond)
		}, command: "true"},
		"a name that can hold a secret": {change: func(w *world) {
			w.private = []string{"search-model/new.key", "search-model/old.key"}
			must(w.t, os.WriteFile(filepath.Join(w.space, "search-model", "old.key"), nil, 0o600))
			time.Sleep(50 * time.Millisecond)
		}, command: "echo K > new.key", note: true, behind: "1 search-model/new.key 0 private"},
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
				if v, _ := w.s.Of(m.JobID); said(v.Behind) != c.waits || slices.Contains(v.Notes, "left") {
					t.Fatalf("while it waits: %q, notes %v, want %q", said(v.Behind), v.Notes, c.waits)
				}
				c.then(w)
			}
			eventually(t, "the proof", func() bool { return w.note(m.JobID).EndSeq != 0 })
			w.again()
			s, _ := w.s.Of(m.JobID)
			if s.EndSeq != 9 || slices.Contains(s.Notes, "left") != c.note || (s.Behind != nil) != c.note || c.behind != "" && said(s.Behind) != c.behind {
				t.Fatalf("the end says %+v, behind %q", s, said(s.Behind))
			}
		})
	}
	t.Run("no flush while the same file waits", func(t *testing.T) {
		w := newWorld(t)
		var flushes atomic.Int64
		w.flush = func() (int64, error) { flushes.Add(1); return 9, nil }
		w.unsent = waits("search-model/model.bin")
		w.begin()
		defer w.end()
		m := w.msg()
		m.Command = "echo x > model.bin"
		w.ask(m)
		eventually(t, "the name of what waits", func() bool { v, _ := w.s.Of(m.JobID); return v.Behind != nil })
		before := flushes.Load()
		time.Sleep(time.Second)
		if n := flushes.Load() - before; n != 0 {
			t.Errorf("%d more flushes", n)
		}
		set(w, &w.unsent, nil)
		eventually(t, "the proof", func() bool { return w.note(m.JobID).EndSeq != 0 })
		if flushes.Load() == before {
			t.Error("proved without a flush")
		}
	})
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

// A database that a program on the target has open does not hold the proof back for ever: the job says which one did not come. The
// first look that finds one open waits for a second one, since that program can be about to end, and then all of it comes.
func TestDatabasesAtTheEnd(t *testing.T) {
	t.Setenv("LUNAFOLD_TEST_HOOKS", "1")
	t.Setenv(testQuietEnv, "200")
	open := func(names ...string) (out []contract.UnsentFile) {
		for _, n := range names {
			out = append(out, contract.UnsentFile{Path: "search-model/" + n, Moving: true, Database: true})
		}
		return out
	}
	big := func(name string) func() ([]contract.FreshFile, error) {
		return func() ([]contract.FreshFile, error) {
			return []contract.FreshFile{{Path: "search-model/" + name, Size: 2 << 30, Left: true, Database: true}}, nil // its -wal is newer
		}
	}
	before := func(w *world, names ...string) {
		for _, n := range names {
			must(w.t, os.WriteFile(filepath.Join(w.space, "search-model", n), []byte("x"), 0o600))
		}
		time.Sleep(50 * time.Millisecond)
	}
	for name, c := range map[string]struct {
		change  func(*world)
		command string
		closes  bool // before the second look
		looks   int64
		dbs     *contract.JobDatabases
		left    bool
	}{
		"a program that was left behind has it open": {change: func(w *world) { w.unsent = open("dev.db", "dev.db-wal") },
			command: "echo x > dev.db; echo x > dev.db-wal", looks: 2, dbs: &contract.JobDatabases{Count: 1, Files: []string{"search-model/dev.db"}}, left: true},
		"only its -wal changed": {change: func(w *world) { before(w, "dev.db"); w.unsent = open("dev.db-wal") },
			command: "echo x > dev.db-wal", looks: 2, dbs: &contract.JobDatabases{Count: 1, Files: []string{"search-model/dev.db"}}, left: true},
		"many": {change: func(w *world) { w.unsent = open("d.db", "c.db", "b.db", "a.db") }, command: "touch a.db b.db c.db d.db", looks: 2,
			dbs: &contract.JobDatabases{Count: 4, Files: []string{"search-model/a.db", "search-model/b.db", "search-model/c.db"}}, left: true},
		"a big one": {change: func(w *world) { before(w, "big.db"); w.fresh = big("big.db") }, command: "echo x > big.db-wal", looks: 2,
			dbs: &contract.JobDatabases{Count: 1, Files: []string{"search-model/big.db"}}, left: true},
		"a big one with nothing beside it": {change: func(w *world) { w.fresh = big("big.db") }, command: "echo x > big.db", looks: 2,
			dbs: &contract.JobDatabases{Count: 1, Files: []string{"search-model/big.db"}}, left: true},
		"a big one that is written after the end too": {change: func(w *world) {
			w.fresh = func() ([]contract.FreshFile, error) {
				list, err := big("big.db")()
				list[0].ChangedAt = time.Now().UnixMilli()
				return list, err
			}
		}, command: "echo x > big.db", looks: 2, dbs: &contract.JobDatabases{Count: 1, Files: []string{"search-model/big.db"}}, left: true},
		"it closes right after the end": {change: func(w *world) { w.unsent = open("dev.db", "dev.db-wal") },
			command: "echo x > dev.db", closes: true, looks: 2},
		"the target's own, which nothing changed": {change: func(w *world) {
			before(w, "dev.db", "dev.db-wal")
			w.unsent, w.pending, w.inUse = open("dev.db", "dev.db-wal"), []string{"search-model/dev.db"}, []string{"search-model/dev.db"}
		}, command: "true", looks: 1},
		"the command was killed in the middle of a change": {change: func(w *world) {
			w.unsent = []contract.UnsentFile{{Path: "search-model/a.db", Moving: true, Database: true, Unfinished: true}}
			w.fresh = func() ([]contract.FreshFile, error) {
				return []contract.FreshFile{{Path: "search-model/big.db", Left: true, Database: true, Unfinished: true}}, nil
			}
		}, command: "echo x > a.db; echo x > big.db", looks: 1, left: true,
			dbs: &contract.JobDatabases{Count: 2, Files: []string{"search-model/a.db", "search-model/big.db"}, Unfinished: []string{"search-model/a.db", "search-model/big.db"}}},
		"one beside others that are open": {change: func(w *world) {
			w.unsent = append(open("b.db", "c.db"), contract.UnsentFile{Path: "search-model/a.db", Moving: true, Database: true, Unfinished: true},
				contract.UnsentFile{Path: "search-model/pg/", Held: true, Database: true})
		}, command: "mkdir pg; touch a.db b.db c.db", looks: 2, left: true,
			dbs: &contract.JobDatabases{Count: 4, Files: []string{"search-model/b.db", "search-model/c.db", "search-model/a.db"}, Unfinished: []string{"search-model/a.db"}}},
		"of another project": {change: func(w *world) {
			w.unsent = []contract.UnsentFile{{Path: "other/dev.db", Database: true}}
			must(w.t, os.Mkdir(filepath.Join(w.space, "other"), 0o755))
		}, command: "echo x > ../other/dev.db", looks: 1},
		"the folder of a database server": {change: func(w *world) {
			w.unsent = []contract.UnsentFile{{Path: "search-model/pgdata/", Held: true, Database: true}}
		}, command: "mkdir pgdata", looks: 1, dbs: &contract.JobDatabases{Count: 1, Files: []string{"search-model/pgdata/"}}, left: true},
		"beside a file that nobody can read": {change: func(w *world) {
			w.unsent = append(open("dev.db"), contract.UnsentFile{Path: "search-model/last.pt", Held: true}, contract.UnsentFile{Path: "search-model/a/", Held: true, Database: true})
		}, command: "mkdir a; echo x > dev.db; echo x > last.pt; chmod 0 last.pt", looks: 2,
			dbs: &contract.JobDatabases{Count: 2, Files: []string{"search-model/dev.db", "search-model/a/"}, Others: true}, left: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			var looks atomic.Int64
			w.flush = func() (int64, error) {
				if looks.Add(1) == 2 && c.closes {
					set(w, &w.unsent, nil)
				}
				return 9, nil
			}
			c.change(w)
			w.begin()
			defer func() { w.end() }()
			m := w.msg()
			m.Command = c.command
			w.ask(m)
			eventually(t, "the proof", func() bool { return w.note(m.JobID).EndSeq != 0 })
			w.again()
			s, _ := w.s.Of(m.JobID)
			if s.EndSeq != 9 || !reflect.DeepEqual(s.Databases, c.dbs) || slices.Contains(s.Notes, "left") != c.left || looks.Load() != c.looks {
				t.Fatalf("the end says %+v %+v after %d looks", s, s.Databases, looks.Load())
			}
		})
	}
	t.Run("an ordinary file beside it holds the proof back", func(t *testing.T) {
		w := newWorld(t)
		w.unsent = append(open("dev.db"), contract.UnsentFile{Path: "search-model/model.bin"})
		w.begin()
		defer w.end()
		m := w.msg()
		m.Command = "echo x > dev.db; echo x > model.bin"
		w.ask(m)
		eventually(t, "its end", func() bool { return w.note(m.JobID).EndedAt != 0 })
		time.Sleep(time.Second)
		if w.note(m.JobID).EndSeq != 0 {
			t.Fatal("proved although a file is only here")
		}
		set(w, &w.unsent, open("dev.db"))
		eventually(t, "the proof", func() bool { return w.note(m.JobID).EndSeq != 0 })
		if s, _ := w.s.Of(m.JobID); s.Databases == nil || s.Databases.Files[0] != "search-model/dev.db" {
			t.Fatalf("the end says %+v", s)
		}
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
