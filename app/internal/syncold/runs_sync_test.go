package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// commands is the data layer of a Windows PC whose router keeps no big files. While runs is set, a command of the owner's other
// computers runs in the project app. told are the paths that it heard of (Changed).
type commands struct {
	runs atomic.Bool
	mu   gosync.Mutex
	told []string
}

func (c *commands) On() (on, known bool)                        { return false, true }
func (c *commands) Has(string, string) (contract.DataSet, bool) { return contract.DataSet{}, false }
func (c *commands) Release(context.Context, string, string, int64) (contract.DataStat, error) {
	return contract.DataStat{}, nil
}
func (c *commands) Scanned(string) {}
func (c *commands) Changed(_ string, paths []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.told = append(c.told, paths...)
}
func (c *commands) Runs(space, path string) bool {
	return space == testNS && strings.HasPrefix(path, "app/") && c.runs.Load()
}

// While a command runs, nobody reads a file over singleChunkMaxBytes of its project, which it may be about to save again. The file
// waits as one that a program holds, without a warning, and a Flush after the command brings it. What git keeps goes at once,
// and so do small files and those of other projects.
func TestWindowsDiskLeavesTheFilesOfACommandAlone(t *testing.T) {
	big := func(s string) string { return strings.Repeat(s, 5<<20/len(s)) }
	const object = "app/.git/objects/ab/00000000000000000000000000000000000000"
	job := &commands{}
	was := big("a table ")
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), func(c *deviceConfig) { c.data = job },
		withFiles(map[string]string{"app/table.csv": was, "app/.git/HEAD": "ref: refs/heads/main\n", "app/small.log": "one\n", "other/table.csv": was}))
	r.pause()
	job.runs.Store(true)
	reads := readsOf(t, "app/table.csv", "app/new.csv")
	r.edit("app/table.csv", big("another "))
	r.edit("app/new.csv", big("new "))
	r.edit("app/small.log", "one\ntwo\n")
	r.edit(object, big("object "))
	r.edit("other/table.csv", big("other "))
	r.until("everything else is there", 500*time.Millisecond, 2*time.Minute, func() bool {
		return r.committed(object) && r.c.remoteContent("app/small.log") == "one\ntwo\n" && r.c.remoteContent("other/table.csv") == big("other ")
	})
	r.d.rescan()
	r.advance(5*time.Minute, 5*time.Second)
	if r.committed("app/new.csv") || r.c.remoteContent("app/table.csv") != was {
		t.Error("a file of the command went up while it ran")
	}
	if got := r.d.s.PendingPaths(testNS); !slices.Equal(got, []string{"app/new.csv", "app/table.csv"}) {
		t.Errorf("pending %q", got)
	}
	if warnings := r.d.s.Warnings(); len(warnings) > 0 {
		t.Errorf("warnings: %+v", warnings)
	}
	if n := reads(); n > 0 {
		t.Errorf("a file of the command was opened for reading %d times", n)
	}
	job.runs.Store(false)
	r.d.flush()
	if r.c.remoteContent("app/table.csv") != big("another ") || r.c.remoteContent("app/new.csv") != big("new ") {
		t.Error("after the command a Flush leaves its files here")
	}
	if got := r.d.s.PendingPaths(testNS); len(got) > 0 {
		t.Errorf("pending %q", got)
	}
}

// opensOf collects the entries at and below these paths that the file sync opens, also only to ask what they are; take gives
// those since it was called last, sorted.
func opensOf(t *testing.T, paths ...string) (take func() []string) {
	var mu gosync.Mutex
	var opened []string
	TraceOpens(func(_, rel string) {
		if underAny(rel, paths) {
			mu.Lock()
			defer mu.Unlock()
			opened = append(opened, rel)
		}
	})
	t.Cleanup(func() { TraceOpens(nil) })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		got := opened
		opened = nil
		slices.Sort(got)
		return got
	}
}

// A training saves where git ignores it, in a folder and beside its script, whoever started it. The file sync opens nothing of it,
// not even to ask what it is: Windows refuses a save over a file that anybody has open. A save in the folder is no reason to look at
// anything. The data layer hears of each one.
func TestWindowsDiskOpensNothingThatGitIgnores(t *testing.T) {
	job := &commands{}
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), func(c *deviceConfig) { c.data = job },
		withFiles(map[string]string{"app/.gitignore": "runs/\n*.pt\n", "app/train.py": "x\n", "app/runs/exp/best.pt": "0", "app/best.pt": "0"}))
	r.pause()
	opened := opensOf(t, "app/runs", "app/best.pt")
	for _, runs := range []bool{false, true} {
		job.runs.Store(runs)
		for i := range 3 {
			weights := strings.Repeat("weights", i+2)
			r.edit("app/runs/exp/best.pt", weights)
			r.edit("app/runs/epoch-"+weights+"/new.pt", weights)
			r.edit("app/best.pt", weights)
			r.edit("app/notes.md", fmt.Sprint(runs, i))
			if got := r.d.s.PendingPaths(testNS); !slices.Equal(got, []string{"app/notes.md"}) {
				t.Errorf("pending %q", got)
			}
			r.advance(10*time.Second, time.Second)
			if got := opened(); len(got) > 0 {
				t.Errorf("a command runs: %v, save %d: opened %q", runs, i+1, got)
			}
			if got := r.c.remoteContent("app/notes.md"); got != fmt.Sprint(runs, i) {
				t.Errorf("app/notes.md is %q at the router", got)
			}
		}
		r.d.rescan()
		if got := opened(); len(got) > 0 {
			t.Errorf("a command runs: %v, a look at everything: opened %q", runs, got)
		}
	}
	anything := opensOf(t, "")
	r.edit("app/runs/exp/best.pt", "the last weights")
	r.advance(10*time.Second, time.Second)
	if got := anything(); len(got) > 0 {
		t.Errorf("a save in the folder: opened %q", got)
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	for p, want := range map[string]int{"app/runs/exp/best.pt": 7, "app/best.pt": 6} {
		if n := len(slices.DeleteFunc(slices.Clone(job.told), func(q string) bool { return q != p })); n != want {
			t.Errorf("the data layer heard of %s %d times, want %d", p, n, want)
		}
	}
}

// Its .gitignore lets the folder in again: all of it goes up, with a file that comes right after the look at the folder.
func TestWindowsDiskTakesInWhatGitIgnoresNoMore(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(),
		withFiles(map[string]string{"app/.gitignore": "runs/\n", "app/train.py": "x\n", "app/runs/exp/log.txt": "0"}))
	r.pause()
	r.edit("app/runs/exp/log.txt", "1")
	r.advance(10*time.Second, time.Second)
	r.c.noEntry("app/runs")
	looked, late := false, false
	TraceOpens(func(_, rel string) {
		switch looked = looked || rel == "app/runs/exp/log.txt"; {
		case rel == "app/train.py" && looked && !late: // its folder lists it behind runs
			late = true
			r.edit("app/runs/exp/late.txt", "late")
		}
	})
	t.Cleanup(func() { TraceOpens(nil) })
	r.edit("app/.gitignore", "x\n")
	r.until("the folder", time.Second, 5*time.Minute, func() bool { return r.committed("app/runs/exp/log.txt") })
	r.until("the file that came late", time.Second, 5*time.Minute, func() bool { return r.committed("app/runs/exp/late.txt") })
	r.pause()
	r.edit("app/runs/exp/log.txt", "2")
	r.until("its next version", time.Second, 5*time.Minute, func() bool { return r.c.remoteContent("app/runs/exp/log.txt") == "2" })
}

// The folder gets a name that syncs, and back.
func TestWindowsDiskFollowsAnIgnoredFolderToAnotherName(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(),
		withFiles(map[string]string{"app/.gitignore": "runs/\n", "app/train.py": "x\n", "app/runs/exp/log.txt": "0"}))
	r.pause()
	rename := func(from, to string) {
		t.Helper()
		if err := renameDir(r.d.abs(from), r.d.abs(to)); err != nil {
			t.Fatal(err)
		}
		r.e.notify([]string{from, to}, false)
	}
	r.edit("app/runs/exp/log.txt", "1")
	rename("app/runs", "app/results")
	r.until("the folder", time.Second, 5*time.Minute, func() bool { return r.committed("app/results/exp/log.txt") })
	r.pause()
	r.edit("app/results/exp/log.txt", "2")
	r.until("its next version", time.Second, 5*time.Minute, func() bool { return r.c.remoteContent("app/results/exp/log.txt") == "2" })
	rename("app/results", "app/runs")
	r.until("the folder to go", time.Second, 5*time.Minute, func() bool { return !r.committed("app/results/exp/log.txt") })
	opened := opensOf(t, "app/runs")
	r.edit("app/runs/exp/log.txt", "3")
	r.advance(time.Minute, time.Second)
	if got := opened(); len(got) > 0 {
		t.Errorf("opened %q", got)
	}
	r.c.noEntry("app/runs")
}

// A file that is kept in the cloud looks plain in the list of its folder. Once git ignores it nobody asks the file itself, and
// its warning ends.
func TestWindowsDiskForgetsAFileInTheCloudThatGitIgnores(t *testing.T) {
	old := statEntry
	statEntry = func(fd dirHandle, name string) (localStat, error) {
		st, err := old(fd, name)
		if name == "cloud.txt" {
			st.Kind = kindReparse
		}
		return st, err
	}
	t.Cleanup(func() { statEntry = old })
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk())
	r.d.write("cloud.txt", "c")
	r.d.rescan()
	if got := r.d.refusals(); !slices.Equal(got, []string{"cloud.txt not_syncable"}) {
		t.Fatalf("warnings %q", got)
	}
	r.d.write(".gitignore", "cloud.txt\n")
	r.d.rescan()
	if got := r.d.refusals(); len(got) > 0 {
		t.Errorf("warnings %q", got)
	}
}

// Without a command a big file goes from a PC as from every computer.
func TestWindowsDiskSendsABigFileWithoutACommand(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), func(c *deviceConfig) { c.data = &commands{} })
	first := r.c.device("Beta", contract.DeviceLaptop)
	film := strings.Repeat("0123456789abcdef", 70<<20/16)
	r.d.write("app/film.mov", film)
	r.d.flush()
	first.apply()
	if got, err := os.ReadFile(filepath.Join(first.root, "app", "film.mov")); err != nil || string(got) != film {
		t.Errorf("the first computer has %d bytes, %v", len(got), err)
	}
}

// readsOf counts how often these files are opened for reading.
func readsOf(t *testing.T, paths ...string) (n func() int64) {
	var reads atomic.Int64
	old := openEntry
	openEntry = func(d dirHandle, name, rel string) (*os.File, localStat, error) {
		if slices.Contains(paths, rel) {
			reads.Add(1)
		}
		return old(d, name, rel)
	}
	t.Cleanup(func() { openEntry = old })
	return reads.Load
}

// On a PC a piece is in memory before it goes up, and nothing holds the file meanwhile.
func TestWindowsDiskClosesAFileBeforeItsPieceGoesUp(t *testing.T) {
	var last atomic.Pointer[os.File]
	old := openEntry
	openEntry = func(d dirHandle, name, rel string) (*os.File, localStat, error) {
		f, st, err := old(d, name, rel)
		if rel == "big.csv" {
			last.Store(f)
		}
		return f, st, err
	}
	t.Cleanup(func() { openEntry = old })
	text := strings.Repeat("0123456789", 1<<19)
	r := newRetryRig(t, contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"big.csv": text}))
	piece, err := r.e.chunkOpener("big.csv", 3<<20, 1<<20)()
	if err != nil {
		t.Fatal(err)
	}
	defer piece.Close()
	// Only a second Close says so on every system: on Windows Go's Stat asks a closed file's handle all the same.
	if err := last.Load().Close(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("the file was still open: %v", err)
	}
	r.d.write("big.csv", "another one")
	if got, err := io.ReadAll(piece); err != nil || string(got) != text[3<<20:4<<20] {
		t.Errorf("the piece has %d bytes, %v", len(got), err)
	}
}
