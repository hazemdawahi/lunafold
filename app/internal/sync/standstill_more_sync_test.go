package sync

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A command in a linked worktree keeps the repository of it still too, and one in the linked folder itself keeps all of it. Two commits
// meet, and both have a name after the end.
func TestTheRepositoryOfAWorktreeStandsStill(t *testing.T) {
	needsGit(t)
	for _, in := range []string{"wt", ""} {
		t.Run("in "+in, func(t *testing.T) {
			t.Parallel()
			r, a, b, cmd := jobPair(t, contract.DeviceMachine)
			a.write("proj/a.txt", "one\n")
			a.gitIn("proj", "init", "-q", "-b", "main")
			a.relativePaths("proj")
			a.commitIn("proj", "base")
			a.gitIn("proj", "worktree", "add", "-q", "-b", "side", "../wt")
			a.write("beside/b.txt", "one\n")
			r.settle()
			cmd.begin(in)
			was, wt := b.looks("proj"), b.looks("wt")
			ids := map[string]string{"Mac": a.commitIn("wt", "theirs")}
			a.commitIn("proj", "on main")
			a.write("beside/b.txt", "two\n")
			a.flush()
			for range 3 {
				b.apply()
				b.rescan()
			}
			b.looksLike("proj", was)
			b.looksLike("wt", wt)
			if in == "" {
				b.mustRead("beside/b.txt", "one\n")
			} else {
				b.mustRead("beside/b.txt", "two\n")
			}
			ids["Runs"] = b.commitIn("wt", "result")
			b.flush()
			b.apply()
			cmd.end(in)
			r.settleAll()
			r.keptIn("wt", ids)
			r.takesNothingOut("wt", ids)
			same(t, "", a, b)
		})
	}
}

// A database and its -wal are of one moment: while a change of one of the two waits, neither goes, and in the end each side has both.
func TestADatabaseWaitsWithItsWal(t *testing.T) {
	for _, first := range []string{"run/x.db", "run/x.db-wal"} {
		t.Run(first, func(t *testing.T) {
			t.Parallel()
			r, a, b, cmd := jobPair(t, contract.DeviceMachine)
			db := "SQLite format 3\x00" + strings.Repeat("a", 5000)
			a.write("run/x.db", db)
			a.write("run/x.db-wal", "wal of before")
			r.settle()
			cmd.begin("run")
			a.write(first, db+" theirs")
			a.flush()
			b.apply()
			head := map[string]int64{}
			for _, p := range []string{"run/x.db", "run/x.db-wal"} {
				head[p] = r.c.mustEntry(p).Version
			}
			b.write("run/x.db", db+" ours")
			b.write("run/x.db-wal", "wal of ours")
			for range 3 {
				b.flush()
				b.apply()
			}
			b.mustRead("run/x.db", db+" ours")
			b.mustRead("run/x.db-wal", "wal of ours")
			for p, v := range head {
				if got := r.c.mustEntry(p); got.Version != v {
					t.Errorf("%s went while the command runs", p)
				}
			}
			cmd.end("run")
			r.settleAll()
			same(t, "", a, b)
			has(t, "run", []string{db + " ours", db + " theirs"}, a, b)
		})
	}
}

// Many names wait for days, and each save of the state holds them all.
func BenchmarkTwentyThousandNamesWait(b *testing.B) {
	c := newCluster(b)
	d := c.device("Runs", contract.DeviceMachine)
	d.write("proj/a.txt", "one\n")
	d.flush()
	e := d.s.engine(testNS)
	if err := e.call(testCtx(b), func(context.Context) error {
		for i := range 20_000 {
			e.stand.still["proj/data/a folder/another one/file-"+contract.NewULID(e.clock().Now())+string(rune('a'+i%26))+".json"] = stillName{seq: int64(i)}
		}
		for b.Loop() {
			e.metaDirty = true
			e.persist()
		}
		clear(e.stand.still)
		return nil
	}); err != nil {
		b.Fatal(err)
	}
}

// One path changed on both sides while the command ran, in every way that it can. The device is as one that was offline for that long: an
// edit beats a delete, and of two texts both stay.
func TestOnePathChangesOnBothSides(t *testing.T) {
	change := func(d *device, how, text string) {
		switch how {
		case "edits":
			d.write("run/f.txt", text)
		case "deletes":
			d.remove("run/f.txt")
		case "renames":
			d.write("run/of "+text+".txt", "base")
			d.remove("run/f.txt")
		case "makes a folder of":
			d.remove("run/f.txt")
			d.write("run/f.txt/in.txt", text)
		}
	}
	ways := []string{"edits", "deletes", "renames", "makes a folder of"}
	for _, theirs := range ways {
		for _, ours := range ways {
			for _, how := range []string{"", ", with a restart", ", off at the end"} {
				t.Run("elsewhere it "+theirs+", here it "+ours+how, func(t *testing.T) {
					t.Parallel()
					r, a, b, cmd := jobPair(t, contract.DeviceMachine)
					a.write("run/f.txt", "base")
					a.write("run/stays.txt", "stays")
					r.settle()
					cmd.begin("run")
					change(a, theirs, "theirs")
					a.flush()
					b.apply()
					change(b, ours, "ours")
					was := b.looks("run")
					for range 2 {
						b.flush()
						b.apply()
						a.apply()
					}
					if how == ", with a restart" {
						b.restart()
						b.apply()
					}
					b.looksLike("run", was)
					if how == ", off at the end" {
						b.stop()
						cmd.end("run")
						b.start()
					}
					cmd.end("run")
					r.settleAll()
					same(t, "", a, b)
					want := []string{"stays"}
					for text, way := range map[string]string{"theirs": theirs, "ours": ours} {
						if way == "edits" || way == "makes a folder of" {
							want = append(want, text)
						}
					}
					if theirs == "renames" || ours == "renames" {
						want = append(want, "base")
					}
					has(t, "run", want, a, b)
				})
			}
		}
	}
}

// The command ends, and what waited cannot come in at once: no line, half of it, no room, git at work, or the next command asks already.
// No name is forgotten, also when the program starts again right then.
func TestWhatWaitedComesInAfterTrouble(t *testing.T) {
	needsGit(t)
	for _, how := range []string{"no line", "half of it", "no room", "git at work", "the next command"} {
		for _, restart := range []bool{false, true} {
			t.Run(how+map[bool]string{true: ", with a restart"}[restart], func(t *testing.T) {
				r, a, b, cmd := jobPair(t, contract.DeviceMachine)
				for _, p := range []string{"a.py", "b.py", "gone.py"} {
					a.write("proj/"+p, "one\n")
				}
				a.gitIn("proj", "init", "-q", "-b", "main")
				a.commitIn("proj", "base")
				r.settle()
				cmd.begin("proj")
				a.write("proj/a.py", "theirs a\n")
				a.write("proj/b.py", "theirs b\n")
				a.remove("proj/gone.py")
				ids := map[string]string{"Mac": a.commitIn("proj", "theirs")}
				a.flush()
				b.apply()
				b.write("proj/a.py", "ours a\n")
				b.flush()

				cut := contract.NewError(contract.CodeUnavailable, "the line is cut")
				ask := func(hook func() error) {
					b.st.mu.Lock()
					defer b.st.mu.Unlock()
					b.st.onAsk = hook
				}
				over := func() {}
				switch how {
				case "no line", "the next command": // which could else begin on whole files: a round comes by itself
					ask(func() error { return cut })
					over = func() { ask(nil) }
				case "half of it":
					b.onGetBlob(func(sha string) error {
						if sha == digestBytes([]byte("theirs b\n")).Chunks[0].SHA256 {
							return cut
						}
						return nil
					})
					over = func() { b.onGetBlob(nil) }
				case "no room":
					diskFull.Store(true)
					over = func() {
						diskFull.Store(false)
						eventually(t, 15*time.Second, "room", func() bool { _, err := b.s.Apply(testCtx(t), testNS); return err == nil })
					}
				case "git at work":
					b.write("proj/.git/index.lock", "")
					over = func() { b.remove("proj/.git/index.lock") }
				}
				t.Cleanup(func() { diskFull.Store(false) })
				cmd.end("proj")
				if how == "the next command" {
					cmd.refused("proj", "what waited is not here yet")
				} else {
					_, _ = b.s.Apply(testCtx(t), testNS)
				}
				over()
				if restart {
					b.restart()
				}
				r.settleAll()
				r.keptIn("proj", ids)
				same(t, "", a, b)
				has(t, "proj", []string{"theirs a\n", "ours a\n", "theirs b\n"}, a, b)
				b.mustRead("proj/b.py", "theirs b\n")
				if b.exists("proj/gone.py") {
					t.Error("gone.py is there still")
				}
				b.waitsFor()
				cmd.begin("proj")
			})
		}
	}
}
