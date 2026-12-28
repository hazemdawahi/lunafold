package starts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const day = 24 * time.Hour

func after(d time.Duration) { time.Sleep(d); synctest.Wait() }

func lacks(why contract.DataWhy, bytes int64) func() (contract.DataMissing, error) {
	return func() (contract.DataMissing, error) {
		return contract.DataMissing{Files: 1, Bytes: bytes, Folder: "search-model/data", From: laptop, Why: why}, nil
	}
}

func waiting(text string) Step { return waitingSo(State{Text: text}) }

func waitingSo(st State) Step {
	return func(ctx context.Context, _ Start, say func(State)) ([]string, error) {
		say(st)
		<-ctx.Done()
		return nil, ctx.Err()
	}
}

var forTheYes = waitingSo(State{Text: "waiting for your yes", Asks: true})

// Each state says what it waits for, and whether the caller can close: only when nothing more has to come from there.
func TestTheStatesOfAStart(t *testing.T) {
	in(t, func(w *world) {
		w.applied, w.missing = 3, lacks("", 28<<30)
		w.values, w.setup = waiting("waiting for the .env values of search-model"), waiting("installing packages (uv)")
	}, func(t *testing.T, w *world) {
		id := w.starts()
		after(time.Second)
		w.waits(id, files, "waiting for your files", false)

		// A page asks the owner where a start waits for env, so that is said only while his yes is missing.
		set(w, &w.applied, 5)
		after(3 * time.Second)
		w.waits(id, files, "waiting for the .env values of search-model", false)
		set(w, &w.values, forTheYes)
		w.again()
		after(3 * time.Second)
		w.waits(id, env, "waiting for your yes", false)
		if r := w.ask(w.msg()); r.Why != contract.JobStartSame || r.Waits != env {
			t.Fatalf("a second start hears %+v", r)
		}

		ready := func(context.Context, Start, func(State)) ([]string, error) { return []string{"env"}, nil }
		set(w, &w.values, ready)
		w.again() // a restart asks the step again
		after(3 * time.Second)
		w.waits(id, setup, "installing packages (uv)", false)

		// The data comes in two parts, and the packages are not over.
		set(w, &w.big, 1)
		set(w, &w.missing, lacks("", 14<<30))
		after(10 * time.Second)
		w.waits(id, setup, "installing packages (uv)", false)
		set(w, &w.big, 2)
		set(w, &w.missing, lacks("", 0))
		after(10 * time.Second)
		set(w, &w.missing, func() (contract.DataMissing, error) { return contract.DataMissing{}, nil })
		after(contract.RunDataAskMs * time.Millisecond)
		w.waits(id, setup, "installing packages (uv)", true)
		if n := w.s.List()[0].Notes; len(n) != 1 || n[0] != "env" {
			t.Fatalf("the notes are %v", n)
		}

		set(w, &w.setup, ready)
		w.again()
		after(5 * time.Second)
		w.began(id)
		w.ran(1)
	})
}

func TestTheWordsOfData(t *testing.T) {
	days, at := int64(2), int64(0)
	for name, c := range map[string]struct {
		m    contract.DataMissing
		text string
		ends bool
	}{
		"moves":       {m: contract.DataMissing{}, text: "waiting for data/ (28 GB left) from MacBook Air, which has to stay on"},
		"asleep":      {m: contract.DataMissing{Why: contract.DataWhyAsleep}, text: "waiting for data/ (28 GB left) from MacBook Air, which is asleep or off. It goes on when MacBook Air is awake"},
		"costly":      {m: contract.DataMissing{Why: contract.DataWhyCostly}, text: "waiting for data/ (28 GB left) from MacBook Air. It waits, because the network costs money now"},
		"days":        {m: contract.DataMissing{Why: contract.DataWhyDay, AgainAt: &at, AtLeastDays: &days}, text: "waiting for data/ (28 GB left) from MacBook Air, which has to stay on. Your free hub passes on only a part of that each day, so it takes at least 2 days. The rest comes after 00:00 UTC"},
		"no_path":     {m: contract.DataMissing{Why: contract.DataWhyNoPath}, ends: true, text: "data/ (28 GB) is on MacBook Air, and does not come to gpu-box by itself."},
		"no_room":     {m: contract.DataMissing{Why: contract.DataWhyNoRoom}, ends: true, text: "gpu-box has too little free space for data/ (28 GB). Make room there, then start it again."},
		"month_limit": {m: contract.DataMissing{Why: contract.DataWhyMonthLimit}, ends: true, text: "data/ (28 GB) is on MacBook Air, which sent as much as it may this month."},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				w.missing = func() (contract.DataMissing, error) {
					m := c.m
					m.Files, m.Bytes, m.Folder, m.From = 3, 28<<30, "search-model/data", laptop
					return m, nil
				}
				if c.ends { // it ends also while something else waits
					w.values = forTheYes
				}
			}, func(t *testing.T, w *world) {
				id := w.starts()
				after(5 * time.Second)
				if c.ends {
					w.waits(id, env, "waiting for your yes", false)
					after(contract.RunNoWayMs * time.Millisecond)
					w.notStarted(id, data, c.text)
					return
				}
				w.waits(id, data, c.text, false)
			})
		})
	}
}

// The router knows only what a device told it. So a fact that nothing can come has to stand for a while.
func TestTheWayToTheData(t *testing.T) {
	const looks, ends = "looking for the way to data/", "data/ (28 GB) is on MacBook Air, and does not come to gpu-box by itself."
	noWay := lacks(contract.DataWhyNoPath, 28<<30)
	t.Run("it is there after three answers", func(t *testing.T) {
		in(t, func(w *world) {
			w.missing = func() (contract.DataMissing, error) {
				if w.asked.Load() <= 3 {
					return noWay()
				}
				return contract.DataMissing{}, nil
			}
		}, func(t *testing.T, w *world) {
			id := w.starts()
			after(3 * time.Second)
			w.waits(id, data, looks, false)
			after(contract.RunNoWayMs * time.Millisecond)
			w.began(id)
		})
	})
	t.Run("there is none", func(t *testing.T) {
		in(t, func(w *world) { w.missing = noWay }, func(t *testing.T, w *world) {
			id := w.starts()
			after((contract.RunNoWayMs - 1000) * time.Millisecond)
			w.waits(id, data, looks, false)
			after(3 * time.Second)
			w.notStarted(id, data, ends)
		})
	})
	t.Run("it comes and goes", func(t *testing.T) {
		in(t, func(w *world) {
			begun := time.Now()
			w.missing = func() (contract.DataMissing, error) {
				if time.Since(begun)%(20*time.Second) < 8*time.Second {
					return lacks("", 28<<30)()
				}
				return noWay()
			}
		}, func(t *testing.T, w *world) {
			id := w.starts()
			after(time.Hour)
			if n := w.note(id); n.State != waits {
				t.Fatalf("it is %s: %s", n.State, n.Text)
			}
		})
	})
	t.Run("after a sleep it is looked for anew", func(t *testing.T) {
		var slept time.Duration
		in(t, func(w *world) { w.o.Clock, w.missing = sleeper{contract.SystemClock, w, &slept}, noWay }, func(t *testing.T, w *world) {
			id := w.starts()
			after(20 * time.Second)
			set(w, &slept, time.Hour)
			after(20 * time.Second)
			w.waits(id, data, looks, false)
			after(contract.RunNoWayMs * time.Millisecond)
			w.notStarted(id, data, ends)
		})
	})
}

// sleeper is a clock whose wall jumps as in a sleep: the timers stand still in it.
type sleeper struct {
	contract.Clock
	w     *world
	slept *time.Duration
}

func (c sleeper) Now() time.Time { return c.Clock.Now().Add(get(c.w, c.slept)) }

// Data that comes soon is not waited for longer than it takes, also when nobody saw it coming.
func TestDataThatIsThereSoon(t *testing.T) {
	for name, seen := range map[string]bool{"seen coming": true, "not seen": false} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				begun := time.Now()
				if !seen {
					w.o.Moved = nil
				}
				w.missing = func() (contract.DataMissing, error) {
					if time.Since(begun) < 3*time.Second {
						return lacks("", 4<<20)()
					}
					return contract.DataMissing{}, nil
				}
			}, func(t *testing.T, w *world) {
				id := w.starts()
				time.Sleep(2500 * time.Millisecond)
				set(w, &w.big, 1)
				after(7 * time.Second)
				w.began(id)
			})
		})
	}
	t.Run("later the router is asked from time to time", func(t *testing.T) {
		const every = contract.RunDataAskMs * time.Millisecond
		in(t, func(w *world) { w.missing = lacks(contract.DataWhyAsleep, 28<<30) }, func(t *testing.T, w *world) {
			w.starts()
			after(2 * every)
			asked := w.asked.Load()
			after(10 * every)
			if n := w.asked.Load() - asked; n < 9 || n > 11 || asked > 12 {
				t.Fatalf("it was asked %d times, and then %d in ten times %v", asked, n, every)
			}
		})
	})
}

// What only a machine without a way to this one has holds nothing up. It is said while the start waits, and at the head of the
// output.
func TestBigFilesElsewhere(t *testing.T) {
	const mac = "waiting for data/ (28 GB left) from MacBook Air, which has to stay on"
	for name, c := range map[string]struct {
		is          contract.DataMissingElsewhere
		waits, line string
	}{
		"one file": {contract.DataMissingElsewhere{Files: 1, Bytes: 2 << 30, Folder: "search-model/old.pt", From: desktop},
			". old.pt (2 GB) is only on My PC and will not come here", "[Lunafold: old.pt (2 GB) is only on My PC and did not come here.]"},
		"one that nobody has any more": {contract.DataMissingElsewhere{Files: 1, Bytes: 2 << 30, Folder: "search-model/old.pt"},
			". old.pt (2 GB) is on no machine any more and will not come here", "[Lunafold: old.pt (2 GB) is on no machine any more and did not come here.]"},
		"more": {contract.DataMissingElsewhere{Files: 4, Bytes: 3 << 30, Folder: "search-model/checkpoints", From: desktop},
			". 4 big files (3 GB) will not come here, such as checkpoints/, which is only on My PC",
			"[Lunafold: 4 big files (3 GB) did not come here, such as checkpoints/, which is only on My PC.]"},
	} {
		t.Run(name, func(t *testing.T) {
			var first string
			for _, own := range []string{"", "[Lunafold: this runs without the .env values of search-model.]"} {
				in(t, func(w *world) {
					w.missing = func() (contract.DataMissing, error) {
						m, _ := lacks("", 28<<30)()
						m.Elsewhere = &c.is
						return m, nil
					}
					w.o.Place.Env = func(context.Context, Start) ([]string, string, error) { return nil, own, nil }
					w.first = &first
				}, func(t *testing.T, w *world) {
					id := w.starts()
					after(5 * time.Second)
					w.waits(id, data, mac+c.waits, false)
					set(w, &w.missing, func() (contract.DataMissing, error) { return contract.DataMissing{Elsewhere: &c.is}, nil })
					after(time.Minute)
					w.began(id)
				})
				if want := strings.TrimPrefix(own+"\n"+c.line, "\n"); first != want {
					t.Fatalf("the output begins with %q, want %q", first, want)
				}
			}
		})
	}
}

// A program on the target has a database open, such as its own dev server. The version of the others is not placed there, and the
// start goes on: the output says first whose database the command finds.
func TestADatabaseThatIsOpenOnTheTarget(t *testing.T) {
	db := func(p string) contract.UnsentFile {
		return contract.UnsentFile{Path: "search-model/" + p, Moving: true, Database: true}
	}
	for name, c := range map[string]struct {
		waits  []string // another device's version of it waits
		unsent []contract.UnsentFile
		line   string
	}{
		"another version waits for it": {waits: []string{"search-model/dev.db"}, line: "dev.db is in use on gpu-box, so its own one stays there."},
		"it changed there":             {unsent: []contract.UnsentFile{db("dev.db"), db("dev.db-wal")}, line: "dev.db is in use on gpu-box, so its own one stays there."},
		"only its -wal is on the list": {unsent: []contract.UnsentFile{db("data/dev.db-wal")}, line: "data/dev.db is in use on gpu-box, so its own one stays there."},
		"two": {waits: []string{"search-model/dev.db"}, unsent: []contract.UnsentFile{db("app.db"), db("dev.db")},
			line: "app.db and dev.db are in use on gpu-box, so its own ones stay there."},
		"many": {waits: []string{"search-model/a.db", "search-model/b.db", "search-model/c.db", "search-model/d.db"},
			line: "a.db, b.db and 2 more are in use on gpu-box, so its own ones stay there."},
		"a command there was killed": {waits: []string{"search-model/a.db", "search-model/b.db"}, unsent: []contract.UnsentFile{
			{Path: "search-model/a.db", Moving: true, Database: true, Unfinished: true}, {Path: "search-model/a.db-wal", Moving: true, Database: true}},
			line: "b.db is in use on gpu-box, so its own one stays there.]\n[Lunafold: a.db stays as it is on gpu-box until a program opens it once."},
		"of another project":              {waits: []string{"shop/dev.db"}, unsent: []contract.UnsentFile{{Path: "shop/app.db", Database: true}}},
		"the folder of a database server": {unsent: []contract.UnsentFile{{Path: "search-model/pgdata/", Held: true, Database: true}}},
	} {
		t.Run(name, func(t *testing.T) {
			var first string
			in(t, func(w *world) {
				w.inUse, w.unsent, w.first = c.waits, c.unsent, &first
				w.pending = c.waits // the file sync names it there too
			}, func(t *testing.T, w *world) {
				id := w.starts()
				after(5 * time.Second)
				w.began(id)
			})
			want := ""
			if c.line != "" {
				want = "[Lunafold: " + c.line + "]"
			}
			if first != want {
				t.Fatalf("the output begins with %q, want %q", first, want)
			}
		})
	}
}

// The same with a big database, or one in a folder that git ignores. Every other file that a program there has open still holds the
// start, and so does a database beside a file that is on its way.
func TestABigDatabaseThatIsOpenOnTheTarget(t *testing.T) {
	const db = "search-model/data/app.db"
	inUse := func(files int64) func() (contract.DataMissing, error) {
		return func() (contract.DataMissing, error) {
			return contract.DataMissing{Files: files, Bytes: 8192, Folder: "search-model/data", From: laptop, Why: contract.DataWhyInUse}, nil
		}
	}
	for name, c := range map[string]struct {
		files  int64
		dbs    []string
		killed bool // no program has them open
		others bool
		waits  []string // of the file sync
		line   string   // "": it does not start
	}{
		"only the database":              {files: 1, dbs: []string{db}, line: "data/app.db is in use on gpu-box, so its own one stays there."},
		"a killed command left it":       {files: 1, dbs: []string{db}, killed: true, line: "data/app.db stays as it is on gpu-box until a program opens it once."},
		"with one of the file sync":      {files: 1, dbs: []string{db}, waits: []string{"search-model/dev.db"}, line: "data/app.db and dev.db are in use on gpu-box, so its own ones stay there."},
		"and another file waits there":   {files: 2, dbs: []string{db}, others: true},
		"and another file is still away": {files: 2, dbs: []string{db}},
		"a file that is no database":     {files: 1, others: true},
		"nobody knows":                   {files: 1},
	} {
		t.Run(name, func(t *testing.T) {
			var first string
			in(t, func(w *world) {
				w.missing, w.first, w.inUse = inUse(c.files), &first, c.waits
				w.placing = func() (dbs []contract.UnsentFile, _ bool) {
					for _, p := range c.dbs {
						dbs = append(dbs, contract.UnsentFile{Path: p, Database: true, Unfinished: c.killed})
					}
					return dbs, c.others
				}
			}, func(t *testing.T, w *world) {
				id := w.starts()
				after(10 * time.Second)
				if c.line != "" {
					w.began(id)
					return
				}
				w.waits(id, data, "waiting for data/ (8 KB left) from MacBook Air. It goes on when nothing uses it on gpu-box any more", false)
				set(w, &w.missing, inUse(0)) // everything is there
				after(time.Minute)
				w.began(id)
			})
			want := ""
			if c.line != "" {
				want = "[Lunafold: " + c.line + "]"
			}
			if c.line != "" && first != want {
				t.Fatalf("the output begins with %q, want %q", first, want)
			}
		})
	}
}

// A big file that became an ordinary one is not in the router's answer any more, and still on its way through the file sync.
func TestABigFileThatBecomesAnOrdinaryOne(t *testing.T) {
	ordinary := func() (contract.DataMissing, error) { return contract.DataMissing{Seq: new(int64(9))}, nil }
	t.Run("it is waited for", func(t *testing.T) {
		in(t, func(w *world) { w.missing = lacks("", 2<<30) }, func(t *testing.T, w *world) {
			id := w.starts()
			after(5 * time.Second)
			set(w, &w.missing, ordinary)
			after(time.Minute)
			w.again() // the next program knows it too
			after(time.Hour)
			w.waits(id, data, "waiting for your files", false)
			set(w, &w.applied, 9)
			after(5 * time.Second)
			w.began(id)
		})
	})
	t.Run("nothing was missing", func(t *testing.T) {
		in(t, func(w *world) { w.missing = ordinary }, func(t *testing.T, w *world) {
			id := w.starts()
			after(5 * time.Second)
			w.began(id)
		})
	})
}

// One clock: it runs while nothing of this start moves, and nothing ends by its age.
func TestTheOneClock(t *testing.T) {
	const asleep = "waiting for data/ (28 GB left) from MacBook Air, which is asleep or off. It goes on when MacBook Air is awake"
	t.Run("data that stands still for a day", func(t *testing.T) {
		in(t, func(w *world) { w.missing = lacks(contract.DataWhyAsleep, 28<<30) }, func(t *testing.T, w *world) {
			id := w.starts()
			after(day - time.Minute)
			w.waits(id, data, asleep, false)
			after(2 * time.Minute)
			w.notStarted(id, data, "Nothing moved for 24 hours. It was "+asleep+".")
		})
	})
	t.Run("another project that moves all day", func(t *testing.T) {
		in(t, func(w *world) { w.missing = lacks(contract.DataWhyAsleep, 28<<30) }, func(t *testing.T, w *world) {
			id := w.starts()
			for range 25 {
				after(time.Hour)
				set(w, &w.applied, get(w, &w.applied)+1)
				set(w, &w.loaded, get(w, &w.loaded)+1000)
			}
			w.notStarted(id, data, "Nothing moved for 24 hours. It was "+asleep+".")
		})
	})
	t.Run("files that come slowly", func(t *testing.T) {
		in(t, func(w *world) { w.applied = 3 }, func(t *testing.T, w *world) {
			id := w.starts()
			for range 3 {
				after(time.Minute)
				w.end() // nobody looks for hours, as in a sleep
				after(day - time.Hour)
				w.begin()
				after(time.Minute)
				w.waits(id, files, "waiting for your files", false)
				set(w, &w.loaded, get(w, &w.loaded)+1000)
			}
			after(time.Minute)
			w.end()
			after(day)
			w.begin()
			after(time.Second)
			w.notStarted(id, files, "Nothing moved for 24 hours. It was waiting for your files.")
		})
	})
	// Such as one that the laptop's program writes over all day: each try to send it fails, and the router names no reason.
	t.Run("data that does not come, without a reason", func(t *testing.T) {
		const waits = "waiting for data/ (28 GB left) from MacBook Air, which has to stay on"
		in(t, func(w *world) { w.missing = lacks("", 28<<30) }, func(t *testing.T, w *world) {
			id := w.starts()
			after(day - time.Hour)
			w.waits(id, data, waits, false)
			set(w, &w.missing, lacks("", 27<<30)) // a part of it came
			after(day - time.Hour)
			w.waits(id, data, strings.Replace(waits, "28", "27", 1), false)
			after(2 * time.Hour)
			w.notStarted(id, data, "Nothing moved for 24 hours. It was "+strings.Replace(waits, "28", "27", 1)+".")
		})
	})
	t.Run("data that comes slowly for three days, with restarts", func(t *testing.T) {
		in(t, func(w *world) { w.missing = lacks(contract.DataWhyAsleep, 28<<30) }, func(t *testing.T, w *world) {
			id := w.starts()
			for i := range int64(4) {
				after(20 * time.Hour)
				set(w, &w.big, i+1)
				after(time.Hour)
				w.again()
			}
			w.waits(id, data, asleep, false)
			set(w, &w.missing, func() (contract.DataMissing, error) { return contract.DataMissing{}, nil })
			after(contract.RunDataAskMs * 2 * time.Millisecond)
			w.began(id)
		})
	})
	t.Run("the day's limit of the hub", func(t *testing.T) {
		in(t, func(w *world) {
			begun := time.Now()
			w.missing = func() (contract.DataMissing, error) { // goes on at each midnight for an hour, then waits for the next one
				n := int64(time.Since(begun)/day) + 1
				if n > 2 {
					return contract.DataMissing{}, nil
				}
				at := begun.Add(time.Duration(n) * day).UnixMilli()
				return contract.DataMissing{Files: 1, Bytes: 30<<30 - n<<30, Folder: "search-model/data", From: laptop, Why: contract.DataWhyDay, AgainAt: &at}, nil
			}
		}, func(t *testing.T, w *world) {
			id := w.starts()
			after(2*day - time.Hour)
			w.waits(id, data, "waiting for data/ (28 GB left) from MacBook Air, which has to stay on. The rest comes after 00:00 UTC", false)
			after(2 * time.Hour)
			w.began(id)
		})
	})
	t.Run("a restart does not begin it anew", func(t *testing.T) {
		in(t, func(w *world) { w.values = forTheYes }, func(t *testing.T, w *world) {
			id := w.starts()
			for range 5 {
				after(5 * time.Hour)
				w.again()
			}
			after(time.Minute)
			w.notStarted(id, env, "Nothing moved for 24 hours. It was waiting for your yes.")
		})
	})
	t.Run("a sleep that is longer", func(t *testing.T) {
		in(t, func(w *world) { w.applied = 3 }, func(t *testing.T, w *world) {
			id := w.starts()
			after(time.Hour)
			w.end()
			after(day)
			set(w, &w.applied, 7) // the files come at once at the wake, and it is too late
			w.begin()
			after(time.Second)
			w.notStarted(id, files, "Nothing moved for 24 hours. It was waiting for your files.")
		})
	})
	t.Run("a sleep at whose end something moves at once", func(t *testing.T) {
		var slept time.Duration
		in(t, func(w *world) {
			w.o.Clock = sleeper{contract.SystemClock, w, &slept}
			w.values = func(ctx context.Context, _ Start, say func(State)) ([]string, error) {
				for i := 0; get(w, &slept) == 0; i++ {
					say(State{Text: "waiting for your yes", Mark: "the same"})
					time.Sleep(10 * time.Millisecond) // it speaks before the next look of the start
				}
				at := w.o.Clock.Now().Add(time.Hour)
				say(State{Text: "placing them", Mark: "another", Until: at})
				return nil, nil
			}
		}, func(t *testing.T, w *world) {
			id := w.starts()
			after(time.Minute + 5*time.Millisecond)
			set(w, &slept, 2*day)
			after(5 * time.Second)
			w.notStarted(id, setup, "Nothing moved for 24 hours. It was looking at the packages.")
		})
	})
	t.Run("a sleep right before the command", func(t *testing.T) {
		var slept time.Duration
		in(t, func(w *world) {
			w.o.Clock = sleeper{contract.SystemClock, w, &slept}
			env := w.o.Place.Env
			w.o.Place.Env = func(ctx context.Context, s Start) ([]string, string, error) {
				set(w, &slept, 2*day) // the owner's shell is asked, and the lid closes
				return env(ctx, s)
			}
		}, func(t *testing.T, w *world) {
			id := w.starts()
			after(time.Minute)
			w.notStarted(id, setup, "Nothing moved for 24 hours. It was looking at the packages.")
		})
	})
}

// The command stands in a folder of its project and uses what is beside it: the files of the whole project come first, and one
// that this device could not write ends the start with its name.
func TestAFileBesideTheFolder(t *testing.T) {
	const lib = "shop/common/lib.py"
	change := func(w *world) {
		must(w.t, os.MkdirAll(filepath.Join(w.space, "shop", ".git"), 0o755))
		must(w.t, os.MkdirAll(filepath.Join(w.space, "shop", "backend"), 0o755))
		w.inside = func(folder string) (int64, string) {
			if folder == "shop" {
				return w.applied, w.holds
			}
			return 7, "" // nothing at, below or above shop/backend waits
		}
	}
	ask := func(t *testing.T, w *world) string {
		m := w.msg()
		m.Cwd = "shop/backend"
		if r := w.ask(m); r.State != contract.JobStartWaits {
			t.Fatalf("the answer is %+v", r)
		}
		after(3 * time.Second)
		return m.JobID
	}
	t.Run("it waits", func(t *testing.T) {
		in(t, func(w *world) { change(w); w.applied, w.holds = 3, lib }, func(t *testing.T, w *world) {
			id := ask(t, w)
			w.waits(id, files, "common/lib.py cannot be written in shop on gpu-box now.", false)
			set(w, &w.holds, "")
			set(w, &w.applied, 5)
			after(5 * time.Second)
			w.began(id)
		})
	})
	t.Run("it was repaired a moment ago", func(t *testing.T) {
		in(t, func(w *world) {
			change(w)
			w.refused = func(string) (path, rule string) { return lib, "no_permission" }
			w.flush = func() (int64, error) { set(w, &w.refused, nil); return 5, nil } // the file sync tries it again only then
		}, func(t *testing.T, w *world) { w.began(ask(t, w)) })
	})
	t.Run("the project begins above the folder only when its files came", func(t *testing.T) {
		in(t, func(w *world) { change(w); w.applied = 3; must(w.t, os.Remove(filepath.Join(w.space, "shop", ".git"))) }, func(t *testing.T, w *world) {
			w.o.Place.Files = nil
			w.s.o.Place.Files = func(_ context.Context, s Start) (int64, error) { // .git comes with the last look at the folder alone
				return s.Seq, errors.Join(os.MkdirAll(filepath.Join(w.space, "shop", ".git"), 0o755))
			}
			id := ask(t, w)
			w.waits(id, files, "waiting for your files", false)
			set(w, &w.applied, 5)
			after(5 * time.Second)
			w.began(id)
		})
	})
	for name, c := range map[string]struct {
		rule  string
		there bool
		text  string
	}{
		"it may not be written":         {"no_permission", true, "gpu-box may not write common/lib.py, so it has an older one. Repair its rights there, then run it again."},
		"a new one may not be written":  {"no_permission", false, "gpu-box may not write common/lib.py, so it does not have it. Repair its rights there, then run it again."},
		"it cannot be written":          {"write_failed", true, "gpu-box could not write common/lib.py, so it has an older one. Repair that there, then run it again."},
		"a new one that was not loaded": {"blob_missing", false, "gpu-box could not write common/lib.py, so it does not have it. Repair that there, then run it again."},
		"it has one that git ignores":   {"kept_local", true, "gpu-box keeps its own common/lib.py, which git ignores there. Rename that one, then run it again."},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				change(w)
				if c.there {
					must(t, os.MkdirAll(filepath.Join(w.space, "shop", "common"), 0o755))
					must(t, os.WriteFile(filepath.Join(w.space, filepath.FromSlash(lib)), nil, 0o644))
				}
				w.refused = func(folder string) (path, rule string) {
					if folder == "shop" {
						return lib, c.rule
					}
					return "", ""
				}
			}, func(t *testing.T, w *world) { w.notStarted(ask(t, w), files, c.text) })
		})
	}
}

func TestAFileThatHoldsTheProject(t *testing.T) {
	lock := func(w *world) string { return filepath.Join(w.space, "search-model", ".git", "index.lock") }
	change := func(w *world) {
		w.applied, w.holds = 3, "search-model/.git/refs/heads/main"
		must(w.t, os.Mkdir(filepath.Dir(lock(w)), 0o755))
		must(w.t, os.WriteFile(lock(w), nil, 0o644))
	}
	const text = "git holds .git/index.lock in search-model on gpu-box. Delete it when no git runs there."
	t.Run("for good", func(t *testing.T) {
		in(t, change, func(t *testing.T, w *world) {
			id := w.starts()
			after(2 * time.Second)
			w.waits(id, files, text, false)
			after(contract.GitLockMaxWaitMs * time.Millisecond)
			w.notStarted(id, files, text)
		})
	})
	t.Run("for a while", func(t *testing.T) {
		in(t, change, func(t *testing.T, w *world) {
			id := w.starts()
			after(contract.GitLockMaxWaitMs * time.Millisecond / 2)
			set(w, &w.holds, "")
			set(w, &w.applied, 5)
			after(5 * time.Second)
			w.began(id)
		})
	})
	t.Run("an ordinary file", func(t *testing.T) {
		in(t, func(w *world) { w.applied, w.holds = 3, "search-model/src/a.py" }, func(t *testing.T, w *world) {
			id := w.starts()
			after(2 * time.Second)
			w.waits(id, files, "src/a.py cannot be written in search-model on gpu-box now.", false)
		})
	})
}

// A computer that is switched off for commands ends what waits, whatever it waits for.
func TestSwitchedOffWhileItWaits(t *testing.T) {
	for step, change := range map[string]func(*world){
		files: func(w *world) { w.applied = 3 },
		env:   func(w *world) { w.values = forTheYes },
		setup: func(w *world) { w.setup = waiting("installing packages") },
		data:  func(w *world) { w.missing = lacks("", 28<<30) },
		"last": func(w *world) {
			w.devices = func() ([]contract.Device, error) { return w.both(), nil }
			calls := 0
			w.devices = func() ([]contract.Device, error) {
				if calls++; calls == 1 {
					return w.both(), nil
				}
				return nil, errors.New("no connection")
			}
		},
		"the last moment": func(w *world) {
			w.o.Place.Env = func(context.Context, Start) ([]string, string, error) {
				set(w, &w.allowed, false)
				return nil, "", nil
			}
		},
	} {
		t.Run(step, func(t *testing.T) {
			in(t, change, func(t *testing.T, w *world) {
				id := w.starts()
				after(time.Hour)
				if step != "the last moment" {
					if n := w.note(id); n.State != waits {
						t.Fatalf("it is %s", n.State)
					}
					set(w, &w.allowed, false)
					after(2 * time.Second)
				}
				w.notStarted(id, target, "gpu-box takes no commands any more.")
				if w.calls.Load() != 0 {
					t.Fatal("lunafold-sh was called")
				}
			})
		})
	}
}

func TestTheProjectComesFirst(t *testing.T) {
	const gets = "gpu-box gets search-model now. A server has only the projects that ran there."
	calls := 0
	use := func(second error) func(*world) {
		calls = 0
		return func(w *world) {
			must(w.t, os.RemoveAll(filepath.Join(w.space, "search-model")))
			w.o.Place.Use = func(ctx context.Context, s Start, say func(State)) ([]string, error) {
				if calls++; calls > 1 {
					return nil, second
				}
				say(State{Text: gets})
				select {
				case <-time.After(time.Hour):
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return nil, os.MkdirAll(s.Dir, 0o755)
			}
		}
	}
	t.Run("in an hour", func(t *testing.T) {
		in(t, use(nil), func(t *testing.T, w *world) {
			id := w.starts()
			after(time.Hour - time.Minute)
			w.waits(id, files, gets, false)
			after(2 * time.Minute)
			w.began(id)
		})
	})
	t.Run("and is gone at the second time", func(t *testing.T) {
		in(t, use(&Ended{Why: files, Text: "search-model was renamed or deleted."}), func(t *testing.T, w *world) {
			id := w.starts()
			after(2 * time.Hour)
			w.notStarted(id, files, "search-model was renamed or deleted.")
		})
	})
	t.Run("and is not there", func(t *testing.T) {
		in(t, func(w *world) { must(w.t, os.RemoveAll(filepath.Join(w.space, "search-model"))) }, func(t *testing.T, w *world) {
			id := w.starts()
			after(5 * time.Second)
			w.notStarted(id, files, "The folder search-model is not on gpu-box.")
		})
	})
}

func TestRightBeforeTheCommand(t *testing.T) {
	t.Run("the computer that asked was removed", func(t *testing.T) {
		in(t, func(w *world) {
			w.devices = func() ([]contract.Device, error) {
				all, at := w.both(), int64(1)
				all[1].RevokedAt = &at
				return all, nil
			}
		}, func(t *testing.T, w *world) {
			id := w.starts()
			after(5 * time.Second)
			w.notStarted(id, target, "The computer that asked for it was removed from your workspace.")
		})
	})
	t.Run("the router does not answer", func(t *testing.T) {
		in(t, func(w *world) {
			w.devices = func() ([]contract.Device, error) { return nil, errors.New("no connection") }
		}, func(t *testing.T, w *world) {
			id := w.starts()
			after(time.Hour)
			w.waits(id, setup, "waiting for the connection", true)
			set(w, &w.devices, func() ([]contract.Device, error) { return w.both(), nil })
			after(time.Minute)
			w.began(id)
		})
	})
	t.Run("the packages changed meanwhile", func(t *testing.T) {
		calls := 0
		in(t, func(w *world) {
			w.setup = func(context.Context, Start, func(State)) ([]string, error) {
				if calls++; calls > 1 {
					return nil, &Ended{Why: setup, Text: "Something still runs in this project on gpu-box, and the packages changed. Stop it first, or wait."}
				}
				return nil, nil
			}
		}, func(t *testing.T, w *world) {
			id := w.starts()
			after(5 * time.Second)
			w.notStarted(id, setup, "Something still runs in this project on gpu-box, and the packages changed. Stop it first, or wait.")
		})
	})
	t.Run("the note cannot be written", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root writes everywhere")
		}
		in(t, nil, func(t *testing.T, w *world) {
			w.o.Place.Env = nil
			hold := make(chan struct{})
			w.s.o.Place.Env = func(context.Context, Start) ([]string, string, error) { <-hold; return nil, "", nil }
			id := w.starts()
			after(5 * time.Second)
			writes := noNoteIsWritten(w, id)
			defer writes()
			close(hold)
			after(time.Hour)
			w.ran(0)
			if n := w.note(id); n.State != waits {
				t.Fatalf("it is %s", n.State)
			}
			writes()
			after(2 * time.Minute)
			w.began(id)
			w.ran(1)
		})
	})
}

func TestWhatEndsAStart(t *testing.T) {
	wait := func(w *world) { w.values = forTheYes }
	server := func(w *world) { wait(w); w.o.Server = true }
	t.Run("a server that stops", func(t *testing.T) {
		in(t, server, func(t *testing.T, w *world) {
			id := w.starts()
			after(3 * time.Second)
			w.s.Stopping()
			w.notStarted(id, target, "gpu-box was told to stop.")
			if r := w.ask(w.msg()); r.Why != contract.JobStartStopping || len(w.s.List()) != 1 {
				t.Fatalf("a start after it: %+v", r)
			}
			if b, err := os.ReadFile(w.s.path(id)); err != nil || !strings.Contains(string(b), `"state":"ended"`) {
				t.Fatalf("the disk has %s, %v", b, err)
			}
			w.again()
			w.notStarted(id, target, "gpu-box was told to stop.")
		})
	})
	t.Run("not a computer that stops", func(t *testing.T) {
		in(t, wait, func(t *testing.T, w *world) {
			id := w.starts()
			after(3 * time.Second)
			w.s.Stopping()
			w.again()
			after(3 * time.Second)
			w.waits(id, env, "waiting for your yes", false)
		})
	})
	t.Run("a new start of the system", func(t *testing.T) {
		in(t, wait, func(t *testing.T, w *world) {
			id := w.starts()
			after(3 * time.Second)
			w.end()
			w.o.BootID = "boot-2"
			w.begin()
			after(time.Second)
			w.notStarted(id, target, "This machine started anew before everything was ready.")
		})
	})
	t.Run("the owner", func(t *testing.T) {
		in(t, wait, func(t *testing.T, w *world) {
			id := w.starts()
			after(3 * time.Second)
			if ok, err := w.s.Cancel(context.Background(), id, contract.JobStopperOwner); !ok || err != nil {
				t.Fatal(ok, err)
			}
			w.notStarted(id, target, "It was stopped before it began.")
			if r := w.s.List()[0]; r.StoppedBy != contract.JobStopperOwner || !r.Failed || r.NotStarted != target || r.EndedAt == nil {
				t.Fatalf("the list has %+v", r)
			}
			m := w.msg()
			m.JobID = id
			if r := w.ask(m); r.State != contract.JobStartRefused || r.Why != contract.JobStartOver {
				t.Fatalf("the same id again: %+v", r)
			}
			after(contract.JobKeepDays*day + 2*time.Hour)
			if left, _ := os.ReadDir(w.notes); len(left) != 0 || len(w.s.List()) != 0 {
				t.Fatalf("the notes stay: %v", left)
			}
		})
	})
}

// Said comes back at news.
func TestSaidWaitsForNews(t *testing.T) {
	in(t, func(w *world) { w.applied = 3; w.values = forTheYes }, func(t *testing.T, w *world) {
		id := w.starts()
		after(time.Second)
		go func() { time.Sleep(10 * time.Second); set(w, &w.applied, 5) }()
		begun := time.Now()
		if said, ok := w.s.Said(context.Background(), id, time.Minute); !ok || said == "waiting for your files" || time.Since(begun) > 15*time.Second {
			t.Fatalf("%q, %v after %s", said, ok, time.Since(begun))
		}
		after(3 * time.Second)
		begun = time.Now()
		if said, ok := w.s.Said(context.Background(), id, time.Minute); !ok || said != "waiting for your yes" || time.Since(begun) != time.Minute {
			t.Fatalf("%q, %v after %s", said, ok, time.Since(begun))
		}
	})
}
