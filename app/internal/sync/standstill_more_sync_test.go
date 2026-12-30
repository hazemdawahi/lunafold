package sync

import (
	"context"
	"strings"
	"testing"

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
