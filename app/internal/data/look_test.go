package data

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// data.md §2.4, §3, §4.2: a file is read when it settled, said until it is answered, also by the next process, and not read
// again before it changes. A new time alone is no new version, and a new mode reads nothing.
func TestLookOneFile(t *testing.T) {
	d := newLaptop(t)
	d.big("data/train.bin", 9*mib)
	l := d.look()
	d.said("found", l, "put data/train.bin 0 1")
	d.read("found", "data/train.bin")
	d.restart()
	d.said("not answered", d.look(), "put data/train.bin 0 1")
	d.read("not answered")
	d.say(l)
	d.quiet("answered")
	v1 := d.record("answered", "data/train.bin", 1, d.id)
	if want := (contract.DataSet{SpaceID: testSpace, Path: "data/train.bin", Kind: contract.DataFileSet, Version: 1, ManifestID: v1.ManifestID, Size: 9 * mib,
		Files: 1, Origin: d.id, Home: d.id, ChangedAt: d.clock.Now().UnixMilli(), GoneIn: 1}); v1 != want || !slices.Equal(d.lines(v1), []string{"."}) {
		t.Fatalf("%+v, want %+v", v1, want)
	}
	if here, ok := d.layer.Here(testSpace, "data/train.bin"); !ok || here != v1 {
		t.Fatalf("here %+v", here)
	}

	at := d.clock.Now().Add(-30 * time.Minute)
	if err := os.Chtimes(d.path("data/train.bin"), at, at); err != nil {
		t.Fatal(err)
	}
	d.said("another time", d.look())
	d.read("another time", "data/train.bin")
	d.quiet("another time")
	d.trash("nothing was replaced")

	if runtime.GOOS != "windows" {
		if err := os.Chmod(d.path("data/train.bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		d.said("a mode", d.look(), "put data/train.bin 1 1")
		d.read("a mode")
		d.trash("a mode", "replaced data/train.bin 1")
	} else { // which has no such mode, so other bytes are the version that nobody heard of below
		d.write("data/train.bin", strings.Repeat("y", int(3*mib)))
		d.said("other bytes", d.look(), "put data/train.bin 1 1")
		d.read("other bytes", "data/train.bin")
		d.trash("other bytes", "replaced data/train.bin 1")
	}

	d.write("data/train.bin", strings.Repeat("x", int(2*mib)))
	l = d.look()
	d.said("new bytes before the answer", l, "put data/train.bin 1 1")
	d.trash("the version nobody heard of", "replaced data/train.bin 0")
	d.say(l)
	d.quiet("new bytes")
	d.record("new bytes", "data/train.bin", 2, d.id)

	// A change is taken back before the answer. The hub can have it all the same, so it hears of the version once more.
	d.big("data/train.bin", 3*mib)
	d.look()
	d.write("data/train.bin", strings.Repeat("x", int(2*mib)))
	l = d.look()
	d.said("taken back", l, "put data/train.bin 2 1")
	d.say(l)
	d.quiet("taken back")
	d.record("taken back", "data/train.bin", 2, d.id)
	d.trash("taken back", "replaced data/train.bin 2", "replaced data/train.bin 0")
	d.big("data/train.bin", 4*mib)
	d.said("changed after all", d.look(), "put data/train.bin 2 1")
	d.trash("changed after all", "replaced data/train.bin 2")
}

// data-moves.md §3.2: a version says how long ago the youngest of its files changed on the disk. A first look can find what is there
// since a week, and a copy that keeps the time of the old file (cp -p) is new all the same.
func TestLookSaysTheAgeOfAVersion(t *testing.T) {
	const day = 24 * time.Hour
	began := time.Now()
	d := newLaptop(t)
	// The disk has the time of the computer, and the clock of the layer is a week ahead of it.
	d.clock.Advance(began.Add(7 * day).Sub(d.clock.Now()))
	old := func(when string, l Look, path string, want time.Duration) {
		t.Helper()
		i := slices.IndexFunc(l.Changes, func(c contract.DataChange) bool { return c.Path == path })
		if i < 0 {
			t.Fatalf("%s: nothing is said of %s: %q", when, path, changes(l))
		}
		// The files of this test are younger than its begin by the time that it runs.
		if got := time.Duration(*l.Changes[i].AgeMs) * time.Millisecond; got > want || got < want-time.Since(began)-time.Second {
			t.Errorf("%s: %s is %v old, want %v", when, path, got, want)
		}
	}
	d.big("runs/old.pt", 2*mib)
	for _, p := range names("runs/", ".txt", 11) {
		d.write(p, p)
	}
	old("the first look", d.look(), "runs/old.pt", 7*day)
	l := d.settled()
	old("not answered yet", l, "runs/old.pt", 7*day+settle)
	old("a pack that needed two looks", l, "runs", 7*day+settle)
	d.say(l)
	if set := d.record("said", "runs/old.pt", 1, d.id); set.ChangedAt < began.Add(-time.Second).UnixMilli() || set.ChangedAt > time.Now().UnixMilli() {
		t.Errorf("the router has %v for a file of %v", time.UnixMilli(set.ChangedAt), began)
	}

	d.restart()
	d.clock.Advance(day)
	d.write("runs/0001.txt", "one of them changed")
	l = d.look()
	old("one file of a pack", l, "runs", 8*day+settle)
	d.say(l)
	d.remove("runs/0003.txt")
	l = d.settled()
	d.said("nothing but a delete", l, "put runs 2 10")
	old("nothing but a delete", l, "runs", 0)
	d.say(l)

	// The clock was set ahead since the last look at everything: the time of the file is from before that look, which did not see it.
	d.everywhere()
	d.big("runs/new.pt", 3*mib)
	d.clock.Advance(time.Hour)
	old("a file that the last look did not see", d.look(), "runs/new.pt", time.Hour)
	d.everywhere()
	d.big("runs/busy.pt", 3*mib)
	d.use = func() ([]contract.DataOpen, error) {
		return []contract.DataOpen{{Path: d.path("runs/busy.pt"), Writing: true}}, nil
	}
	d.look()
	d.use = nil
	d.clock.Advance(time.Hour)
	old("one that a look saw while it was written", d.look(), "runs/busy.pt", time.Hour)
}

// What a look cannot say yet has the time of its own change, and not that of the look: who asks at the end of a command has to know
// what of it is from before that end.
func TestLookGivesWhatWaitsItsOwnTime(t *testing.T) {
	d := newLaptop(t)
	d.clock.Advance(time.Now().Add(7 * 24 * time.Hour).Sub(d.clock.Now())) // so the time of a look is never one of the disk
	for _, p := range names("data/", ".txt", 13) {
		d.write(p, p)
	}
	d.big("runs/last.pt", 2*mib)
	d.sync()
	waits := func(when string, want ...string) {
		t.Helper()
		d.clock.Advance(time.Hour)
		l := d.look()
		d.said(when, l)
		var got []string
		for _, f := range l.Fresh {
			got = append(got, f.Path)
			if f.ChangedAt > time.Now().UnixMilli() {
				t.Errorf("%s: %s has the time of the look", when, f.Path)
			}
		}
		if slices.Sort(got); !slices.Equal(got, want) {
			t.Errorf("%s: %q waits, want %q", when, got, want)
		}
	}
	d.write("data/0001.txt", "it settled")
	d.write("data/new.txt", "nobody knows whether more comes")
	waits("an input folder waits for all of its files", "data", "data/new.txt")
	d.keep.fail["data/0001.txt"] = errors.New("the disk is busy")
	waits("a file could not be read", "data")
	clear(d.keep.fail)
	d.sync()
	d.big("runs/last.pt", 3*mib)
	d.big("data/0002.txt", contract.DataMinBytes)
	d.write("data/0003.txt", "changed too")
	d.keep.pastErr = errors.New("no room")
	waits("the version before does not get into the trash", "data", "data/0002.txt", "runs/last.pt")
}

// What never goes by itself is named with its own time too: who asks at the end of a command has to know whether the command wrote it.
func TestLookNamesWhatNeverGoes(t *testing.T) {
	d := newLaptop(t)
	d.clock.Advance(time.Now().Add(7 * 24 * time.Hour).Sub(d.clock.Now())) // so the time of a look is never one of the disk
	d.big("runs/last.pt", 2*mib)
	d.keep.fail["runs/last.pt"] = fs.ErrPermission
	files, rules := []string{"runs/last.pt 2097152"}, map[string]string{"runs/last.pt": "unreadable"}
	if runtime.GOOS == "windows" {
		// It takes neither of the two names below, and a mode closes no folder. A name that is too long for Linux fits here.
		long := "runs/" + strings.Repeat("\u20ac", 90) + ".txt"
		d.write(long, "123")
		files, rules[long] = append(files, long+" 3"), "segmentMaxBytes"
	} else {
		d.write("runs/a\\b.txt", "123")
		d.write("runs/Icon\r", "") // a Mac keeps the picture of the folder in it
		files, rules["runs/a\\b.txt"] = slices.Insert(files, 0, "runs/a\\b.txt 3"), "backslash"
	}
	if os.Geteuid() > 0 { // root reads every folder
		d.big("runs/closed/best.pt", 2*mib)
		if err := os.Chmod(d.path("runs/closed"), 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(d.path("runs/closed"), 0o755) })
		files, rules["runs/closed/"] = slices.Insert(files, 1, "runs/closed/ 0"), "unreadable"
	}
	d.settled()
	l := d.everywhere()
	d.said("nothing of it goes", l)
	now := time.Now()
	if runtime.GOOS == "windows" {
		now = now.Add(20 * time.Millisecond) // Go's clock goes in steps there, so the time of a file can be ahead of it
	}
	var got []string
	for _, f := range l.Fresh {
		got = append(got, fmt.Sprintf("%s %d", f.Path, f.Size))
		if at := time.UnixMilli(f.ChangedAt); !f.Left || at.After(now) || now.Sub(at) > time.Hour {
			t.Errorf("%+v is not left with its own time", f)
		}
	}
	if slices.Sort(got); !slices.Equal(got, files) || !maps.Equal(l.Left, rules) || l.Waiting != 0 {
		t.Errorf("left are %q and %q with %d that wait, want %q and %q", got, l.Left, l.Waiting, files, rules)
	}
}

// data.md §2.4: when a file is settled.
func TestLookWaitsUntilAFileSettled(t *testing.T) {
	open := func(rel string, writing bool) func(*device) {
		return func(d *device) {
			d.use = func() ([]contract.DataOpen, error) {
				return []contract.DataOpen{{Path: d.path("data"), Folder: true}, {Path: d.path(rel), Writing: writing}}, nil
			}
		}
	}
	free := func(d *device) { d.use = nil }
	denied := func(d *device) { d.use = func() ([]contract.DataOpen, error) { return nil, errors.New("denied") } }
	looked := func(d *device) { // six minutes ago
		d.clock.Advance(-3 * settle)
		d.look()
		d.clock.Advance(3 * settle)
	}
	for name, c := range map[string]struct {
		size    int64
		age     time.Duration
		before  func(d *device)
		waits   bool
		advance time.Duration // until it is settled
		after   func(d *device)
	}{
		"two minutes old":     {size: 2 * mib, age: settle},
		"a second less":       {size: 2 * mib, age: settle - time.Second, waits: true, advance: time.Second},
		"a time to come":      {size: 2 * mib, age: -time.Hour, waits: true, advance: settle},
		"open to read":        {size: 2 * mib, age: time.Hour, before: open("data/m.bin", false)},
		"open to write":       {size: 2 * mib, age: time.Hour, before: open("data/m.bin", true), waits: true, after: free},
		"another one open":    {size: 2 * mib, age: time.Hour, before: open("data/m.bin.tmp", true)},
		"nobody can say":      {size: 2 * mib, age: time.Hour, before: denied},
		"nor, just written":   {size: 2 * mib, age: settle - time.Second, before: denied, waits: true, advance: time.Second},
		"small, first look":   {size: 10, age: time.Hour, waits: true, advance: settle},
		"small, just written": {size: 10, age: settle, before: looked},
		"small, a second ago": {size: 10, age: time.Second, before: looked, waits: true, advance: settle - time.Second},
		// The first file of an archive that is being unpacked looks like this.
		"small, new with an old time": {size: 10, age: time.Hour, before: looked, waits: true, advance: settle},
	} {
		t.Run(name, func(t *testing.T) {
			d := newLaptop(t)
			if c.before != nil {
				c.before(d)
			}
			d.big("data/m.bin", c.size)
			at := d.clock.Now().Add(-c.age)
			if err := os.Chtimes(d.path("data/m.bin"), at, at); err != nil {
				t.Fatal(err)
			}
			if c.waits {
				l := d.look()
				d.said("too early", l)
				d.read("too early")
				if l.Waiting != 1 {
					t.Errorf("%d files wait, want 1", l.Waiting)
				}
				if next := l.Next.Sub(d.clock.Now()); c.advance > 0 && next != c.advance {
					t.Errorf("the next look is in %v, want %v", next, c.advance)
				}
				if c.after != nil {
					c.after(d)
				}
				d.clock.Advance(c.advance)
			}
			l := d.look()
			d.said("settled", l, "put data/m.bin 0 1")
			if l.Waiting != 0 {
				t.Errorf("%d files wait", l.Waiting)
			}
		})
	}

	// A file that grows starts again.
	d := newLaptop(t)
	for size := range 4 {
		d.writeAt("data/log.txt", strings.Repeat("x", size+1), d.clock.Now().Add(time.Hour))
		if l := d.look(); l.Waiting != 1 || len(l.Changes) > 0 {
			t.Fatalf("after %d bytes: %+v", size+1, l)
		}
		d.clock.Advance(settle)
	}
	d.said("it stopped", d.look(), "put data/log.txt 0 1")
}

// data.md §2.3: above dataPackMinFiles, and not at it.
func TestLookPackLimit(t *testing.T) {
	for _, n := range []int{contract.DataPackMinFiles, contract.DataPackMinFiles + 1} {
		d := newLaptop(t)
		d.layer.packMin = contract.DataPackMinFiles
		for _, p := range names("data/", ".txt", n) {
			d.write(p, p)
		}
		l := d.settled()
		if n == contract.DataPackMinFiles {
			if len(l.Changes) != n || l.Changes[0].Kind != contract.DataFileSet || l.Changes[0].Path != "data/0000.txt" {
				t.Fatalf("%d changes for %d files", len(l.Changes), n)
			}
			d.write("data/one more.txt", "x")
			d.write("data/sub/two.txt", "x")
			if l = d.settled(); len(l.Changes) != n+1 || changes(l)[0] != "put data 0 2" {
				t.Fatalf("%d changes, the first %q", len(l.Changes), changes(l)[0])
			}
			continue
		}
		d.said("one more", l, fmt.Sprint("put data 0 ", n))
		d.restart()
		d.layer.packMin = contract.DataPackMinFiles
		d.sync()
		if set := d.record("one more", "data", 1, d.id); set.Kind != contract.DataPack {
			t.Fatalf("%+v", set)
		}
	}
}

// data.md §2.3: a pack stays one; big files, and small ones that have a data set already, are not in it.
func TestLookPacks(t *testing.T) {
	d := newLaptop(t)
	files := append(names("data/", ".txt", 6), names("data/more/", ".txt", 6)...)
	for _, p := range files {
		d.write(p, p)
	}
	d.write("data/more.txt", "x")
	d.big("data/video.mp4", 70*mib)
	d.big("data/more/w.pt", mib+1)
	d.write("runs/a.txt", "x")
	d.said("one pack", d.settled(), "put data 0 13", "put data/more/w.pt 0 1", "put data/video.mp4 0 1", "put runs/a.txt 0 1")
	d.sync()
	pack := d.record("one pack", "data", 1, d.id)
	if lines := join(d.lines(pack)[5:8]); lines != "0005.txt more.txt more/0000.txt" {
		t.Fatalf("lines %q", lines)
	}

	d.clock.Advance(time.Hour)
	d.write("data/more/0004.txt", "new")
	d.said("one of them changed", d.look(), "put data 1 13")
	d.read("one of them changed", "data/more/0004.txt")
	d.trash("one of them changed", "replaced data 1")

	for _, p := range files[1:] {
		d.remove(p)
	}
	d.said("most of them went", d.settled(), "put data 1 2")
	d.sync()
	d.trash("most of them went", "replaced data 0")
	d.write("data/new.txt", "x")
	d.said("a pack of two stays one", d.settled(), "put data 2 3")
	d.sync()
	d.trash("one more", "replaced data 2")

	// One grows out of it, and shrinks again.
	d.big("data/more.txt", contract.DataMinBytes)
	d.said("a file that grew", d.look(), "put data 3 2", "put data/more.txt 0 1")
	d.read("a file that grew", "data/more.txt")
	d.sync()
	if lines := join(d.lines(d.record("grown", "data", 4, d.id))); lines != "0000.txt new.txt" {
		t.Errorf("the pack lists %s", lines)
	}
	d.clock.Advance(time.Hour)
	d.write("data/more.txt", "small")
	d.said("a file that shrank", d.look(), "put data/more.txt 1 1")
	d.sync()

	// All of it grows: nothing is left in the pack.
	d.trash("so far", "replaced data 3", "replaced data/more.txt 1")
	d.big("data/0000.txt", contract.DataMinBytes)
	d.big("data/new.txt", contract.DataMinBytes)
	d.said("all of it grew", d.look(), "delete data 4", "put data/0000.txt 0 1", "put data/new.txt 0 1")
	d.sync()
	d.trash("all of it grew", "deleted data 4")
}

// A file that grew out of a pack leaves it at once, also while other files of the pack are being written: two data sets
// never claim one file (data.md §2.3).
func TestLookFileLeavesABusyPack(t *testing.T) {
	d := newLaptop(t)
	for _, p := range names("runs/", ".txt", 11) {
		d.write(p, p)
	}
	d.sync()
	d.clock.Advance(time.Hour)
	d.big("runs/0001.txt", contract.DataMinBytes)
	d.writeAt("runs/0002.txt", "a line more", d.clock.Now())
	l := d.look()
	d.said("one left, one is written", l, "put runs 1 10", "put runs/0001.txt 0 1")
	if l.Waiting != 1 {
		t.Errorf("%d files wait, want 1", l.Waiting)
	}
	d.read("one left, one is written", "runs/0001.txt")
	d.say(l)
	d.clock.Advance(settle)
	d.said("the other one settled", d.look(), "put runs 2 10")
	d.read("the other one settled", "runs/0002.txt")
}

// data.md §2.4: one log that a training keeps writing holds back no other result of a week. A dataset waits for all of its files,
// but not for good.
func TestLookPackTakesWhatSettled(t *testing.T) {
	d := newLaptop(t)
	server := d.beside("dev_server", contract.DeviceMachine)
	server.use = func() ([]contract.DataOpen, error) {
		return []contract.DataOpen{{Path: server.path("runs/train.log"), Writing: true}, {Path: server.path("dataset/train.log"), Writing: true}}, nil
	}
	hour := func(n int) {
		for _, dir := range []string{"runs", "dataset"} {
			for _, p := range names(fmt.Sprintf("%s/%02d-", dir, n), ".txt", 11) {
				server.write(p, p)
			}
			server.write(dir+"/train.log", fmt.Sprint(n))
		}
	}
	says := func(when string, waiting int, want ...string) {
		t.Helper()
		l := server.settled()
		server.said(when, l, want...)
		if server.say(l); l.Waiting != waiting {
			t.Errorf("%s: %d files wait, want %d", when, l.Waiting, waiting)
		}
	}
	hour(0)
	says("the first hour", 2, "put runs 0 11")
	server.clock.Advance(time.Hour)
	hour(1)
	says("the second hour", 2, "put runs 1 22")
	if lines := server.lines(server.record("the second hour", "runs", 2, server.id)); slices.Contains(lines, "train.log") {
		t.Errorf("the log is in the version: %q", lines)
	}
	server.clock.Advance(contract.DataShortLivedMs * time.Millisecond)
	says("a day later", 2, "put dataset 0 22")
	server.use = nil
	says("the training is over", 0, "put dataset 1 23", "put runs 2 23")
	server.quiet("the training is over")
}

// data.md §4.2: a training that clears its results and runs again goes on from the version that the others keep. It does not meet
// that one as a conflict, with one file, with a pack, and also when the server is not the origin.
func TestLookSecondRun(t *testing.T) {
	d := newLaptop(t)
	server := d.beside("dev_server", contract.DeviceMachine)
	files := func(run string) map[string]string {
		texts := map[string]string{}
		for _, p := range names("", ".txt", 11) {
			texts[p] = run + p
		}
		return texts
	}
	run := func(name string) {
		for p, text := range files(name) {
			server.write("runs/"+p, text)
		}
		server.big("runs/last.pt", 2*mib+int64(len(name)))
	}
	d.big("runs/start.pt", 2*mib)
	d.sync()
	start := d.record("from the laptop", "runs/start.pt", 1, d.id)
	server.takeManifest(d, start)
	server.place(start, map[string]string{".": "x"}, nil)

	run("1")
	server.sync()
	for path, texts := range map[string]map[string]string{"runs": files("1"), "runs/last.pt": {".": "x"}} {
		set := d.record("run 1", path, 1, server.id)
		d.takeManifest(server, set)
		d.place(set, texts, nil)
	}
	server.clock.Advance(time.Hour)
	server.remove("runs")
	server.said("rm -rf runs", server.settled(), "delete runs 1", "delete runs/last.pt 1", "delete runs/start.pt 1")
	server.sync()
	server.clock.Advance(time.Hour)
	run("run 2")
	server.big("runs/start.pt", 3*mib)
	server.said("run 2", server.settled(), "put runs 1 11", "put runs/last.pt 1 1", "put runs/start.pt 1 1")
	server.restart()
	server.sync()
	for _, path := range []string{"runs", "runs/last.pt", "runs/start.pt"} {
		server.record("run 2", path, 2, server.id)
	}
}

// A look at files that did not change reads none of them (BenchmarkLook has 100,000).
func TestLookReadsNothingUnchanged(t *testing.T) {
	d := newLaptop(t)
	for _, dir := range names("data/", "", 10) {
		for _, p := range names(dir+"/", ".jpg", 50) {
			d.write(p, p)
		}
	}
	d.sync()
	d.restart()
	d.quiet("after a restart")
	d.clock.Advance(time.Hour)
	d.write("data/0004/0023.jpg", "another picture")
	d.said("one changed", d.look(), "put data 1 500")
	d.read("one changed", "data/0004/0023.jpg")
}

// BenchmarkLook is a look at a pack of 100,000 files that did not change, and at one where a single file did. The files are
// made once, which takes a minute or two.
func BenchmarkLook(b *testing.B) {
	d := newLaptop(b)
	d.layer.packMin = contract.DataPackMinFiles
	for _, dir := range names("data/", "", 100) {
		for _, p := range names(dir+"/", ".jpg", 1000) {
			d.write(p, p)
		}
	}
	d.sync()
	peak := func(b *testing.B, run func()) {
		runtime.GC()
		var before, now runtime.MemStats
		runtime.ReadMemStats(&before)
		stop, done := make(chan struct{}), make(chan uint64)
		go func() {
			most := before.HeapAlloc
			for {
				select {
				case <-stop:
					done <- most
					return
				case <-time.After(5 * time.Millisecond):
					runtime.ReadMemStats(&now)
					most = max(most, now.HeapAlloc)
				}
			}
		}()
		b.ResetTimer()
		run()
		b.StopTimer()
		close(stop)
		b.ReportMetric(float64(<-done-before.HeapAlloc)/float64(mib), "peak-MiB")
	}
	b.Run("unchanged", func(b *testing.B) {
		peak(b, func() {
			for b.Loop() {
				if l := d.look(); len(l.Changes)+l.Waiting+len(d.keep.reads) > 0 {
					b.Fatalf("%d changes, read %d", len(l.Changes), len(d.keep.reads))
				}
			}
		})
	})
	for _, p := range []string{"src/main.go", "data/0050/0500.jpg"} {
		b.Run("an event of "+p, func(b *testing.B) {
			peak(b, func() {
				for b.Loop() {
					if l, err := d.layer.LookAs(context.Background(), testSpace, d.tree, d.keep, How{Paths: []string{p}}); err != nil || len(l.Changes) > 0 {
						b.Fatal(l, err)
					}
				}
			})
		})
	}
	b.Run("one changed", func(b *testing.B) {
		peak(b, func() {
			for b.Loop() {
				d.clock.Advance(time.Hour)
				d.write("data/0050/0500.jpg", "another picture")
				if l := d.look(); len(l.Changes) != 1 || len(d.keep.reads) != 1 {
					b.Fatalf("%d changes, read %d", len(l.Changes), len(d.keep.reads))
				}
			}
		})
	})
}

// data.md §4.2, §4.3: a file that is deleted on a laptop goes everywhere, once it is sure, and its version is in the trash
// first. One that comes back meanwhile was not deleted.
func TestLookDeletes(t *testing.T) {
	d := newLaptop(t)
	d.big("data/a.bin", 2*mib)
	d.big("data/b.bin", 2*mib)
	d.sync()
	d.remove("data/a.bin")
	l := d.look()
	d.said("just gone", l)
	if l.Waiting != 1 {
		t.Errorf("%d files wait, want 1", l.Waiting)
	}
	d.trash("just gone")
	d.clock.Advance(settle)
	l = d.look()
	d.said("gone", l, "delete data/a.bin 1")
	d.trash("gone", "deleted data/a.bin 1")
	d.restart()
	d.said("not answered", d.look(), "delete data/a.bin 1")
	d.say(l)
	d.quiet("answered")
	d.record("answered", "data/a.bin", 0, "")
	if _, ok := d.layer.Here(testSpace, "data/a.bin"); ok {
		t.Error("the layer still has it")
	}

	d.rename("data/b.bin", "../b.bin")
	d.look()
	d.clock.Advance(settle)
	d.rename("../b.bin", "data/b.bin")
	d.quiet("it came back in time")
	d.rename("data/b.bin", "../b.bin")
	l = d.settled()
	d.said("away for longer", l, "delete data/b.bin 1")
	d.rename("../b.bin", "data/b.bin")
	d.said("back before the answer", d.look(), "put data/b.bin 1 1")
	d.say(l) // it comes now, and what is true is said already
	d.sync()
	d.record("the hub had deleted it", "data/b.bin", 3, d.id)

	// Another file comes to the path before the answer: it is the next version, and the last one is in the trash once.
	d.trash("so far", "deleted data/b.bin 1")
	d.remove("data/b.bin")
	d.said("gone again", d.settled(), "delete data/b.bin 3")
	d.big("data/b.bin", 5*mib)
	d.said("another file", d.look(), "put data/b.bin 3 1")
	d.trash("another file", "deleted data/b.bin 3")
	d.sync()

	// One that nobody heard of yet is told as gone too: the answer can be on its way.
	d.big("data/c.bin", 2*mib)
	d.look()
	d.remove("data/c.bin")
	l = d.settled()
	d.said("never answered", l, "delete data/c.bin 0")
	d.trash("never answered", "deleted data/c.bin 0")
	if codes := d.say(l); !slices.Equal(codes, []contract.ErrorCode{contract.CodeNotFound}) {
		t.Fatalf("the hub said %v", codes)
	}
	d.quiet("never answered")
}

// The hub has a newer version of the laptop's own, whose answer was lost. A delete of the older one is said again with that
// version, or the copies of the other devices would stay.
func TestLookDeletesAfterALostAnswer(t *testing.T) {
	laptop := newLaptop(t)
	server := laptop.beside("dev_server", contract.DeviceMachine)
	for _, d := range []*device{laptop, server} {
		d.big("data/a.bin", 2*mib)
		d.sync()
	}
	laptop.clock.Advance(time.Hour)
	laptop.big("data/a.bin", 3*mib)
	for _, c := range laptop.look().Changes {
		if _, err := laptop.hub.Say(laptop.id, laptop.kind, c); err != nil {
			t.Fatal(err)
		}
	}
	laptop.remove("data/a.bin")
	l := laptop.settled()
	laptop.said("gone", l, "delete data/a.bin 1")
	laptop.say(l)
	laptop.said("the hub has a newer one", laptop.look(), "delete data/a.bin 2")
	laptop.sync()
	laptop.record("deleted", "data/a.bin", 0, "")

	// On a machine a delete is no delete for the others, however often it is said.
	server.remove("data/a.bin")
	server.sync()
}

// data.md §4.2, §4.3: rm -rf on a machine takes the machine's copy and nothing else, also of what was made there.
func TestLookDeletesOnAMachine(t *testing.T) {
	laptop := newLaptop(t)
	server := laptop.beside("dev_server", contract.DeviceMachine)
	server.big("runs/last.pt", 2*mib)
	for _, d := range []*device{laptop, server} {
		d.big("data/train.bin", 3*mib)
		for _, p := range names("data/", ".txt", 11) {
			d.write(p, p)
		}
		d.sync()
	}
	made := server.record("made there", "runs/last.pt", 1, server.id)
	laptop.hub.Holds(laptop.id, made)
	file := laptop.record("both", "data/train.bin", 1, laptop.id)

	// Some of the pack go. The server says nothing, and keeps their lines when it says something else.
	for _, p := range names("data/", ".txt", 5) {
		server.remove(p)
	}
	server.said("some went on the server", server.settled())
	server.trash("some went on the server")
	server.write("data/new.txt", "x")
	server.said("the server adds one", server.settled(), "put data 1 12")
	server.read("the server adds one", "data/new.txt")
	server.sync()
	pack := server.record("the server adds one", "data", 2, server.id)
	if lines := server.lines(pack); lines[0] != "0000.txt" || lines[11] != "new.txt" {
		t.Fatalf("lines %q", lines)
	}
	server.trash("the server adds one", "replaced data 1")

	server.remove("data")
	server.remove("runs")
	server.said("rm -rf", server.settled(), "delete data 2", "delete data/train.bin 1", "delete runs/last.pt 1")
	server.trash("rm -rf", "deleted data 2", "deleted data/train.bin 1", "deleted runs/last.pt 1")
	server.sync()
	for _, was := range []contract.DataSet{pack, file, made} {
		if now, _ := laptop.hub.Get(testSpace, was.Path); now != was {
			t.Errorf("the hub has %+v, had %+v", now, was)
		}
		if held := laptop.hub.Holders(testSpace, was.Path); held[server.id] != 0 || held[laptop.id] == 0 {
			t.Errorf("%s is on %v", was.Path, held)
		}
	}
	laptop.quiet("on the laptop")

	// A pack that the server made loses a file for everyone when the server deletes it.
	for _, p := range names("runs/", ".txt", 11) {
		server.write(p, p)
	}
	server.sync()
	server.remove("runs/0000.txt")
	server.said("its own pack", server.settled(), "put runs 1 10")
}

// data.md §4.3: what nobody deleted is not a delete.
func TestLookMissingButNotDeleted(t *testing.T) {
	start := func(t *testing.T) *device {
		d := newLaptop(t)
		d.big("data/train.bin", 3*mib)
		for _, p := range names("data/", ".txt", 11) {
			d.write(p, p)
		}
		d.sync()
		return d
	}
	nothing := func(d *device, when string) {
		d.t.Helper()
		l := d.settled()
		d.said(when, l)
		if l.Waiting+len(l.Ordinary) > 0 {
			d.t.Errorf("%s: %+v", when, l)
		}
		d.trash(when)
	}
	mounted := func(d *device, yes bool) { // the files are on another disk than the folder, or on the same
		if err := d.layer.db.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket([]byte(testSpace)).Bucket([]byte("files"))
			return b.ForEach(func(k, v []byte) error {
				set, st, ctime, _ := unpackFile(string(k), v)
				st.Mounted = yes
				return b.Put(k, packFile(set, &st, ctime))
			})
		}); err != nil {
			d.t.Fatal(err)
		}
	}

	t.Run("an empty root", func(t *testing.T) {
		d := start(t)
		d.rename("data", "../data.away")
		d.remove(".gitignore")
		for range 2 {
			if l, err := d.layer.Look(context.Background(), testSpace, d.tree, d.keep); !contract.IsCode(err, contract.CodeInvalidState) {
				t.Fatalf("%+v, %v", l, err)
			}
			d.clock.Advance(settle)
		}
		d.write(".gitignore", "data/\n")
		d.rename("../data.away", "data")
		d.quiet("it is back")
	})
	t.Run("a disk that was at data is not mounted", func(t *testing.T) {
		d := start(t)
		mounted(d, true)
		d.rename("data", "../unplugged")
		d.dir("data")
		nothing(d, "unplugged")
		d.remove("data")
		d.rename("../unplugged", "data")
		d.quiet("plugged in")
		mounted(d, false) // there is one disk in this test (TestDataTreeOnADrive in package sync has more)
		d.remove("data/train.bin")
		d.said("deleted on that disk", d.settled(), "delete data/train.bin 1")
	})
	t.Run("a folder that cannot be read", func(t *testing.T) {
		if os.Geteuid() == 0 || runtime.GOOS == "windows" {
			t.Skip("root reads every folder, and a mode closes none on Windows")
		}
		d := start(t)
		if err := os.Chmod(d.path("data"), 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(d.path("data"), 0o755)
		nothing(d, "closed")
	})
	t.Run("the folder is a link now", func(t *testing.T) {
		d := start(t)
		d.rename("data", "../elsewhere")
		if err := linkFolder("../elsewhere", d.path("data")); err != nil {
			t.Fatal(err)
		}
		nothing(d, "a link")
	})
	t.Run("the index cannot be read", func(t *testing.T) {
		d := start(t)
		d.write(".git/index", "DIRC")
		d.remove("data/train.bin")
		nothing(d, "no index")
	})
	t.Run("the root is another folder", func(t *testing.T) {
		d := start(t)
		d.big("runs/a.pt", 2*mib)
		d.sync()
		// A step that was open ends with its tree: nothing of it is in the new one.
		if err := d.layer.Begin(contract.DataStep{Op: contract.DataStepPlace, Set: d.record("", "runs/a.pt", 1, d.id)}); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(os.Rename(d.root, d.root+".old"), os.Mkdir(d.root, 0o755)); err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(d.root + ".old")
		if _, err := d.layer.Look(context.Background(), testSpace, d.tree, d.keep); !contract.IsCode(err, contract.CodeInvalidState) {
			t.Fatalf("a tree that is not at its path any more: %v", err)
		}
		d.restart()
		d.write(".gitignore", "data/\nruns/\n")
		d.big("data/new.bin", 2*mib)
		for _, p := range names("data/", ".txt", 6) {
			d.write(p, p)
		}
		d.write("data/0003.txt", "from a backup")
		l := d.look()
		d.said("another tree", l, "put data 0 6", "put data/new.bin 0 1", "drop data/train.bin 1", "drop runs/a.pt 1")
		if len(d.keep.reads) != 7 {
			t.Errorf("read %q of the new tree", d.keep.reads)
		}
		if steps, err := d.layer.Steps(); err != nil || len(steps) != 0 {
			t.Errorf("a step of the old tree is open: %+v, %v", steps, err)
		}
		d.said("again", d.look(), "put data 0 6", "put data/new.bin 0 1", "drop data/train.bin 1", "drop runs/a.pt 1")
		// What was kept of the old tree's versions waits in the trash.
		d.trash("another tree", "deleted data/train.bin 1", "deleted runs/a.pt 1", "replaced data 1")
		// Nothing that was somewhere else counts for a delete or for a newer version: the current pack is placed first, and what
		// differs is kept beside it.
		if codes := d.say(l); !slices.Equal(codes, []contract.ErrorCode{contract.CodeConflict}) {
			t.Fatalf("the hub said %v", codes)
		}
		for _, p := range []string{"data", "data/train.bin", "runs/a.pt"} {
			d.record("another tree", p, 1, d.id)
		}
		d.quiet("the pack has to be placed first")
		texts := map[string]string{}
		for _, p := range names("data/", ".txt", 11) {
			texts[p[len("data/"):]] = p
		}
		d.place(d.record("", "data", 1, d.id), texts, nil)
		d.quiet("placed")
		// From here on a file that goes is a delete again.
		d.remove("data/0000.txt")
		d.said("deleted in this tree", d.settled(), "put data 1 10")
	})
	t.Run("no root", func(t *testing.T) {
		if _, err := lfsync.OpenDataTree(lfsync.DataTreeOptions{Root: t.TempDir() + "/none"}); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	})
}

// data.md §4.3: a rename is one move and reads nothing, for a file of 5 GB and for a pack.
func TestLookMoves(t *testing.T) {
	d := newLaptop(t)
	d.big("one/data/train.bin", 5<<30)
	for _, p := range names("one/data/", ".txt", 11) {
		d.write(p, p)
	}
	d.write("one/runs/a.txt", "x")
	d.sync()

	d.rename("one/data/train.bin", "one/data/old.bin")
	d.said("a file", d.look(), "move one/data/old.bin 1 1 from one/data/train.bin")
	d.read("a file")
	d.trash("a file")
	d.sync()
	d.record("a file", "one/data/old.bin", 2, d.id)
	d.record("a file", "one/data/train.bin", 0, "")

	d.rename("one", "two")
	moves := []string{"move two/data 1 11 from one/data", "move two/data/old.bin 2 1 from one/data/old.bin", "move two/runs/a.txt 1 1 from one/runs/a.txt"}
	d.said("the project", d.look(), moves...)
	d.read("the project")
	d.restart()
	d.said("not answered", d.look(), moves...)

	// A pack that moves with a change: the move first, then the change.
	d.sync()
	d.clock.Advance(time.Hour)
	d.rename("two/data", "two/dataset")
	d.write("two/dataset/0001.txt", "changed")
	d.write("two/dataset/new.txt", "x")
	d.said("moved and changed", d.look(), "move two/dataset 2 11 from two/data", "move two/dataset/old.bin 3 1 from two/data/old.bin")
	d.read("moved and changed")
	d.settled()
	d.read("then what changed", "two/dataset/0001.txt", "two/dataset/new.txt")
	d.sync()
	if lines := d.lines(d.record("moved and changed", "two/dataset", 4, d.id)); len(lines) != 12 {
		t.Errorf("%d lines", len(lines))
	}
	d.trash("moved and changed", "replaced two/dataset 2")
	d.agrees()
}

// A move whose answer is lost, and then the file moves on, comes back, goes, or another one comes to the old path. What the
// device says next is true whether the hub took the move or not, and still nothing is read twice.
func TestLookMovesUnanswered(t *testing.T) {
	for name, then := range map[string]struct {
		do   func(d *device)
		says []string
	}{
		"it moves on": {func(d *device) { d.rename("two/data", "three/data") },
			[]string{"delete one/data 1", "delete one/data/a.bin 1", "put three/data 0 11", "put three/data/a.bin 0 1", "delete two/data 0", "delete two/data/a.bin 0"}},
		"it comes back": {func(d *device) { d.rename("two/data", "one/data") },
			[]string{"put one/data 1 11", "put one/data/a.bin 1 1", "delete two/data 0", "delete two/data/a.bin 0"}},
		"it goes": {func(d *device) { d.remove("two") },
			[]string{"delete one/data 1", "delete one/data/a.bin 1", "delete two/data 0", "delete two/data/a.bin 0"}},
		"another one comes": {func(d *device) { d.rename("other.bin", "one/data/a.bin") },
			[]string{"move two/data 1 11 from one/data", "put one/data/a.bin 1 1", "delete other.bin 1", "put two/data/a.bin 0 1"}},
	} {
		for _, took := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				d := newLaptop(t)
				d.big("one/data/a.bin", 2*mib)
				d.big("other.bin", 3*mib)
				for _, p := range names("one/data/", ".txt", 11) {
					d.write(p, p)
				}
				d.sync()
				d.rename("one/data", "two/data")
				l := d.look()
				d.said("moved", l, "move two/data 1 11 from one/data", "move two/data/a.bin 1 1 from one/data/a.bin")
				if took {
					for _, c := range l.Changes {
						if _, err := d.hub.Say(d.id, d.kind, c); err != nil {
							t.Fatal(err)
						}
					}
				}
				then.do(d)
				d.said(name, d.settled(), then.says...)
				d.read(name)
				d.sync()
				d.agrees()
			})
		}
	}
}

// The folder of a pack gets another name, and at once a big file comes to the old path of one of its small ones.
func TestLookMovesAndTheOldPathIsTaken(t *testing.T) {
	d := newLaptop(t)
	for _, p := range names("data/", ".txt", 11) {
		d.write(p, p)
	}
	d.sync()
	d.clock.Advance(time.Hour)
	d.rename("data", "dataset")
	d.big("data/0001.txt", contract.DataMinBytes)
	l := d.look()
	d.said("moved", l, "move dataset 1 11 from data")
	if l.Waiting != 1 {
		t.Errorf("%d files wait, want 1", l.Waiting)
	}
	d.sync()
	d.record("moved", "dataset", 2, d.id)
	d.record("the new one", "data/0001.txt", 1, d.id)
	d.trash("moved")
}

// On a disk that folds names the old spelling still opens a file that has another one now. It is a rename all the same, and
// no version ever has a file under two spellings.
func TestLookMovesToAnotherSpelling(t *testing.T) {
	d := newLaptop(t)
	if _, err := os.Lstat(d.path(".GITIGNORE")); err != nil {
		t.Skip("this disk tells spellings apart")
	}
	d.big("data/train.bin", 2*mib)
	for _, p := range names("data/", ".txt", 11) {
		d.write(p, p)
	}
	d.sync()
	d.rename("data/train.bin", "data/Train.bin")
	d.rename("data/0001.txt", "data/0001.TXT")
	d.said("a file", d.settled(), "move data/Train.bin 1 1 from data/train.bin", "put data 1 11")
	d.sync()
	if lines := join(d.lines(d.record("a file", "data", 2, d.id))); !strings.Contains(lines, "0001.TXT") || strings.Contains(lines, "0001.txt") {
		t.Errorf("lines %q", lines)
	}
	d.rename("data", "Data")
	l := d.look()
	d.said("the folder", l, "move Data 2 11 from data", "move Data/Train.bin 2 1 from data/Train.bin")
	d.read("the folder")
	d.sync()
}

// Before the record keeper knows a data set, a rename makes it a new one there, still without reading, and the old path is
// told as gone: the answer to it can be on its way.
func TestLookMovesUnsaid(t *testing.T) {
	d := newLaptop(t)
	d.big("data/a.bin", 2*mib)
	l := d.look()
	d.rename("data/a.bin", "data/b.bin")
	d.said("moved", d.look(), "delete data/a.bin 0", "put data/b.bin 0 1")
	d.read("moved")
	d.say(l)
	d.said("the hub took the first one", d.look(), "delete data/a.bin 1", "put data/b.bin 0 1")
	d.sync()
	d.record("moved", "data/a.bin", 0, "")
	d.record("moved", "data/b.bin", 1, d.id)
	d.trash("moved")
}

// data.md §4.2: a machine that is not the origin moves only its own copy. When the new path is taken, what is there is
// placed first.
func TestLookMovesOnAMachine(t *testing.T) {
	laptop := newLaptop(t)
	server := laptop.beside("dev_server", contract.DeviceMachine)
	for _, d := range []*device{laptop, server} {
		d.big("data/a.bin", 2*mib)
		d.big("data/b.bin", 2*mib+1)
		d.sync()
	}
	server.rename("data/a.bin", "data/moved.bin")
	server.sync()
	server.record("moved", "data/a.bin", 1, laptop.id)
	server.record("moved", "data/moved.bin", 1, server.id)
	if held := laptop.hub.Holders(testSpace, "data/a.bin"); len(held) != 1 || held[laptop.id] != 1 {
		t.Errorf("a.bin is on %v", held)
	}

	laptop.big("data/taken.bin", 3*mib)
	laptop.sync()
	server.rename("data/b.bin", "data/taken.bin")
	l := server.look()
	server.said("to a path that is taken", l, "move data/taken.bin 1 1 from data/b.bin")
	if codes := server.say(l); !slices.Equal(codes, []contract.ErrorCode{contract.CodeConflict}) {
		t.Fatalf("the hub said %v", codes)
	}
	server.quiet("the other one has to be placed first")
	if _, ok := server.layer.Here(testSpace, "data/taken.bin"); ok {
		t.Error("the server has no version of it")
	}
}

// A second name of a file, and the usual turn of checkpoints (last.pt becomes prev.pt), read no byte twice.
func TestLookKnownBytes(t *testing.T) {
	d := newLaptop(t)
	d.big("runs/last.pt", 9*mib)
	d.sync()
	if err := os.Link(d.path("runs/last.pt"), d.path("runs/best.pt")); err != nil {
		t.Fatal(err)
	}
	d.said("a second name", d.look(), "put runs/best.pt 0 1")
	d.read("a second name")
	d.sync()

	d.clock.Advance(time.Hour)
	d.rename("runs/last.pt", "runs/prev.pt")
	d.big("runs/last.pt", 10*mib)
	d.said("a turn", d.look(), "put runs/last.pt 1 1", "put runs/prev.pt 0 1")
	d.read("a turn", "runs/last.pt")
	d.sync()
	if last, prev := d.record("a turn", "runs/last.pt", 2, d.id), d.record("a turn", "runs/prev.pt", 1, d.id); last.Size != 10*mib || prev.Size != 9*mib {
		t.Errorf("last %+v, prev %+v", last, prev)
	}
}

// data.md §4.2: a change of an older version waits until the current one is placed, and nobody loses anything.
func TestLookConflict(t *testing.T) {
	laptop := newLaptop(t)
	server := laptop.beside("dev_server", contract.DeviceMachine)
	for _, d := range []*device{laptop, server} {
		d.big("data/train.bin", 2*mib)
		d.sync()
	}
	server.clock.Advance(time.Hour)
	server.big("data/train.bin", 3*mib)
	server.sync()
	current := server.record("the server was first", "data/train.bin", 2, server.id)

	laptop.big("data/train.bin", 4*mib)
	mine := statOf(t, laptop.path("data/train.bin"))
	l := laptop.look()
	laptop.said("the laptop too", l, "put data/train.bin 1 1")
	if codes := laptop.say(l); !slices.Equal(codes, []contract.ErrorCode{contract.CodeConflict}) {
		t.Fatalf("the hub said %v", codes)
	}
	laptop.quiet("waiting for the current version")
	if here, _ := laptop.layer.Here(testSpace, "data/train.bin"); here.Version != 1 {
		t.Fatalf("here %+v", here)
	}
	// The disk side must see that the file is not the one that version 1 left.
	if st, _, ok := laptop.layer.Stat(testSpace, "data/train.bin"); !ok || st == mine {
		t.Fatalf("the laptop's own change passes for version 1: %+v", st)
	}

	beside := "data/train (conflict from laptop).bin"
	laptop.rename("data/train.bin", beside)
	laptop.takeManifest(server, current)
	laptop.place(current, map[string]string{".": strings.Repeat("\x00", int(3*mib))},
		map[string]contract.ConflictOf{beside: {Path: "data/train.bin", DeviceName: "laptop", At: 1}})
	laptop.said("placed", laptop.look(), "put "+beside+" 0 1 beside data/train.bin")
	laptop.sync()
	if set := laptop.record("placed", beside, 1, laptop.id); set.ConflictOf == nil || set.Size != 4*mib {
		t.Errorf("%+v", set)
	}
	// It stays a conflict copy when it changes.
	laptop.clock.Advance(time.Hour)
	laptop.big(beside, 5*mib)
	laptop.said("the copy changed", laptop.look(), "put "+beside+" 1 1 beside data/train.bin")
}

// data.md §4.2, for a pack: what both sides added is there afterwards, and a file that both changed is there twice.
func TestLookConflictInAPack(t *testing.T) {
	laptop := newLaptop(t)
	server := laptop.beside("dev_server", contract.DeviceMachine)
	for _, d := range []*device{laptop, server} {
		for _, p := range names("data/", ".txt", 11) {
			d.write(p, p)
		}
		d.sync()
	}
	server.clock.Advance(time.Hour)
	server.write("data/0001.txt", "from the server")
	server.write("data/server.txt", "x")
	server.sync()
	current := server.record("the server was first", "data", 2, server.id)
	laptop.write("data/0001.txt", "from the laptop")
	laptop.write("data/laptop.txt", "x")
	l := laptop.settled()
	laptop.said("the laptop too", l, "put data 1 12")
	laptop.say(l)
	laptop.quiet("waiting for the current version")

	beside := "data/0001 (conflict from laptop).txt"
	laptop.rename("data/0001.txt", beside)
	laptop.takeManifest(server, current)
	laptop.place(current, map[string]string{"0001.txt": "from the server", "server.txt": "x"},
		map[string]contract.ConflictOf{beside: {Path: "data/0001.txt", DeviceName: "laptop", At: 1}})
	l = laptop.settled()
	laptop.said("placed", l, "put data 2 13", "put "+beside+" 0 1 beside data/0001.txt")
	laptop.read("placed", "data/laptop.txt", beside)
	laptop.sync()
	if lines := join(laptop.lines(laptop.record("both", "data", 3, laptop.id))); !strings.HasSuffix(lines, " laptop.txt server.txt") || strings.Contains(lines, "conflict") {
		t.Errorf("lines %q", lines)
	}
}

// data.md §4.3, §5.4: what Lunafold does itself is no change of a program, before, while and after it happens.
func TestLookSteps(t *testing.T) {
	d := newLaptop(t)
	server := d.beside("dev_server", contract.DeviceMachine)
	for _, dev := range []*device{d, server} {
		for _, p := range names("data/", ".txt", 11) {
			dev.write(p, p)
		}
		dev.big("data/big.bin", 2*mib)
		dev.sync()
	}
	server.clock.Advance(time.Hour)
	server.write("data/0001.txt", "from the server")
	server.write("data/0002.txt", "from the server")
	server.sync()
	v2 := server.record("the server's", "data", 2, server.id)
	d.takeManifest(server, v2)

	// The step is open: half of it is on the disk.
	step := contract.DataStep{Op: contract.DataStepPlace, Set: v2}
	if err := d.layer.Begin(step); err != nil {
		t.Fatal(err)
	}
	d.write("data/0001.txt", "from the server")
	d.remove("data/0002.txt")
	d.remove("data/big.bin")
	d.big("other.pt", 2*mib)
	d.said("a step is open", d.settled(), "put other.pt 0 1")
	d.read("a step is open", "other.pt")
	d.restart()
	if steps, err := d.layer.Steps(); err != nil || len(steps) != 1 || steps[0] != step {
		t.Fatalf("after a crash: %+v, %v", steps, err)
	}
	d.place(v2, map[string]string{"0001.txt": "from the server", "0002.txt": "from the server"}, nil)
	if steps, _ := d.layer.Steps(); len(steps) != 0 {
		t.Fatalf("still open: %+v", steps)
	}
	if here, _ := d.layer.Here(testSpace, "data"); here != v2 {
		t.Fatalf("here %+v", here)
	}
	// What a program did meanwhile is its own change again.
	d.said("ended", d.settled(), "delete data/big.bin 1", "put other.pt 0 1")
	d.sync()

	// A drop: nothing is here then, and nobody hears of a delete.
	drop := contract.DataStep{Op: contract.DataStepDrop, Set: v2}
	if err := d.layer.Begin(drop); err != nil {
		t.Fatal(err)
	}
	d.remove("data")
	d.said("a drop is open", d.settled())
	if err := d.layer.End(drop, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	d.quiet("dropped")
	d.record("dropped", "data", 2, server.id)
}

// A step, or an answer, that comes while a look is on its way wins: the look says nothing about what they touched.
func TestLookMeetsAStep(t *testing.T) {
	d := newLaptop(t)
	d.big("data/a.bin", 2*mib)
	d.big("runs/b.pt", 2*mib)
	d.sync()
	a, b := d.record("", "data/a.bin", 1, d.id), d.record("", "runs/b.pt", 1, d.id)
	a.Version, a.Home, b.Version, b.Home = 2, "dev_server", 2, "dev_server"
	d.clock.Advance(time.Hour)
	d.big("data/a.bin", 3*mib)
	d.big("runs/b.pt", 3*mib)
	d.big("runs/c.pt", 3*mib)
	beside := "runs/b (conflict from Mac 2026-03-01 120000).pt"
	d.big(beside, 3*mib)
	open := contract.DataStep{Op: contract.DataStepPlace, Set: b}
	d.keep.before = func(p string) {
		switch p {
		case "runs/b.pt": // a whole step on the file that was just read
			d.place(a, map[string]string{".": "placed"}, nil)
		case "runs/c.pt": // and one that is open when the look ends
			if err := d.layer.Begin(open); err != nil {
				t.Error(err)
			}
		}
	}
	// The step of b.pt covers a conflict copy that is not named yet, and nothing else in its folder: a step that cannot end
	// would hide the folder for as long.
	d.said("while it reads", d.look(), "put runs/c.pt 0 1")
	d.read("while it reads", "data/a.bin", beside, "runs/b.pt", "runs/c.pt")
	d.keep.before = nil
	d.said("the step is open", d.look(), "put runs/c.pt 0 1")
	d.read("the step is open")
	if here, _ := d.layer.Here(testSpace, "data/a.bin"); here != a {
		t.Fatalf("the look undid a step: %+v", here)
	}
	if err := d.layer.End(open, &b, nil, map[string]contract.ConflictOf{beside: {Path: "runs/b.pt", DeviceName: "Mac", At: 1}}); err != nil {
		t.Fatal(err)
	}
	d.said("the next look", d.look(), "put "+beside+" 0 1 beside runs/b.pt", "put runs/b.pt 2 1", "put runs/c.pt 0 1")
	d.read("the next look", beside, "runs/b.pt")

	// A pack is placed while the look takes some of its files, which were here already, for data sets of their own.
	e := newLaptop(t)
	pack := contract.DataSet{SpaceID: testSpace, Path: "data", Kind: contract.DataPack, Version: 1, ManifestID: "m", Files: 11}
	for _, p := range names("data/", ".txt", 4) {
		e.write(p, "x")
	}
	e.look()
	e.clock.Advance(settle)
	e.keep.before = func(string) {
		if len(e.keep.reads) < 3 {
			return
		}
		e.keep.before = nil
		step, stats := contract.DataStep{Op: contract.DataStepPlace, Set: pack}, map[string]contract.DataStat{}
		if err := e.layer.Begin(step); err != nil {
			t.Error(err)
		}
		for i, p := range names("data/", ".txt", 11) {
			if i >= 4 {
				e.write(p, "x")
			}
			stats[p] = statOf(t, e.path(p))
		}
		if err := e.layer.End(step, &pack, maps.All(stats), nil); err != nil {
			t.Error(err)
		}
	}
	e.said("a pack comes", e.look())
	e.read("a pack comes", names("data/", ".txt", 4)...)
	e.quiet("a pack came")
}

// data-moves.md §3.2: a change has the time of the file itself, as the disk's own clock says it: not one that a program gave the file,
// and never one that is still to come. So what came last is the newest, and comes home first.
func TestLookSaysWhenAFileChanged(t *testing.T) {
	began := time.Now()
	d := newLaptop(t)
	d.clock.Advance(began.Sub(d.clock.Now())) // the disk has the time of the computer
	at := func(h int) time.Time { return began.Add(time.Duration(h) * time.Hour) }
	for h, p := range map[int]string{-99: "runs/past.pt", 5: "runs/later.pt"} {
		d.big(p, 2*mib)
		if err := os.Chtimes(d.path(p), at(h), at(h)); err != nil {
			t.Fatal(err)
		}
	}
	for i, p := range names("data/", ".txt", 11) {
		d.writeAt(p, p, at(-10-i))
	}
	l := d.settled()
	for l.Waiting > 0 { // the one from the future
		d.clock.Advance(time.Hour)
		l = d.look()
	}
	got := map[string]int64{}
	for _, c := range l.Changes {
		got[c.Path] = *c.ChangedAt
		if age := d.clock.Now().UnixMilli() - *c.ChangedAt; *c.AgeMs != age {
			t.Errorf("%s is %d ms old, and changed %d ms ago", c.Path, *c.AgeMs, age)
		}
	}
	for _, p := range []string{"runs/past.pt", "runs/later.pt", "data"} {
		if changed := time.UnixMilli(got[p]); changed.Before(began.Add(-time.Second)) || changed.After(time.Now().Add(settle)) {
			t.Errorf("%s changed at %v, and the test began at %v", p, changed, began)
		}
	}
	d.sync()
	d.clock.Advance(time.Hour)
	d.write("data/old.txt", "old")
	d.big("runs/last.pt", 3*mib)
	for _, p := range []string{"data/old.txt", "runs/last.pt"} {
		if err := os.Chtimes(d.path(p), at(-99), at(-99)); err != nil {
			t.Fatal(err)
		}
	}
	l = d.settled()
	d.said("what came last", l, "put data 1 12", "put runs/last.pt 0 1")
	for _, c := range l.Changes {
		if *c.ChangedAt <= max(got["data"], got["runs/past.pt"]) {
			t.Errorf("%s came last, and is no newer than the others", c.Path)
		}
	}
}

// data.md §2.1: a line of .lunafoldignore for a file of a pack takes it out of the next version at once. It was not deleted here.
func TestLookLeavesOutOfAPack(t *testing.T) {
	d := newLaptop(t)
	files := append(names("data/", ".txt", 11), "data/private/a.txt", "data/plan.txt")
	for _, p := range files {
		d.write(p, p)
	}
	d.sync()
	server := d.beside("dev_server", contract.DeviceMachine)
	for _, p := range files {
		server.write(p, p)
	}
	set := d.record("before", "data", 1, d.id)
	server.takeManifest(d, set)
	texts := map[string]string{}
	for _, p := range files {
		texts[p[len("data/"):]] = p
	}
	server.place(set, texts, nil)
	for _, one := range []*device{d, server} {
		one.write(".lunafoldignore", "plan.txt\nprivate/\n")
	}
	d.said("on the computer", d.look(), "put data 1 11")
	d.read("on the computer")
	d.sync()
	if got := d.lines(d.record("on the computer", "data", 2, d.id)); slices.Contains(got, "plan.txt") || slices.Contains(got, "private/a.txt") {
		t.Errorf("%q", got)
	}
	for _, p := range files {
		if _, err := os.Lstat(d.path(p)); err != nil {
			t.Error(err)
		}
	}
	server.said("a server takes nothing out of a computer's pack", server.settled())
	server.write("data/0002.txt", "changed")
	l := server.settled()
	server.said("nobody could get its next version with them", l, "put data 1 11")
	server.read("its next version", "data/0002.txt")
	for _, p := range files {
		if _, err := os.Lstat(server.path(p)); err != nil {
			t.Error(err)
		}
	}
	d.write(".lunafoldignore", "data/\n")
	l = d.settled()
	d.said("all of the folder", l)
	if len(l.Ordinary) != 11 {
		t.Errorf("ordinary %q", l.Ordinary)
	}
}

// data.md §2.1, §4.3: a data file that git tracks now, that the owner leaves out, or that is a link now was not deleted. It
// is named, and nothing is said until a drop ends its record.
func TestLookHandsOver(t *testing.T) {
	d := newLaptop(t)
	d.big("a.mp4", 70*mib)
	d.big("b.mp4", 70*mib)
	d.big("data/c.bin", 2*mib)
	for _, p := range names("data/", ".txt", 11) {
		d.write(p, p)
	}
	d.sync()
	d.write(".gitignore", "data/\nb.mp4\n")
	d.write(".lunafoldignore", "a.mp4\n")
	want := []string{"a.mp4", "b.mp4"}
	if os.Symlink("x", filepath.Join(t.TempDir(), "link")) == nil || runtime.GOOS != "windows" { // not every user of a PC may make one
		d.rename("data/c.bin", "../c.bin")
		if err := os.Symlink("../../c.bin", d.path("data/c.bin")); err != nil {
			t.Fatal(err)
		}
		want = append(want, "data/c.bin")
	}
	l := d.settled()
	d.said("handed over", l)
	d.read("handed over")
	d.trash("handed over")
	if !slices.Equal(l.Ordinary, want) {
		t.Fatalf("ordinary %q, want %q", l.Ordinary, want)
	}
	// The line stays in the pack when something else changes in it.
	d.clock.Advance(time.Hour)
	d.write("data/0002.txt", "changed")
	l = d.look()
	d.said("another file changed", l, "put data 1 11")
	d.say(l)
	// The file sync has a.mp4 now, and its caller ends the record.
	drop := contract.DataChange{SpaceID: testSpace, Path: "a.mp4", Kind: contract.DataFileSet, Op: contract.DataDrop, Base: 1}
	now, err := d.hub.Say(d.id, d.kind, drop)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.layer.Answer(drop, now); err != nil {
		t.Fatal(err)
	}
	if l := d.look(); slices.Contains(l.Ordinary, "a.mp4") || len(l.Changes) > 0 {
		t.Fatalf("after the drop: %+v", l)
	}
	if _, err := os.Lstat(d.path("a.mp4")); err != nil {
		t.Error(err)
	}
	d.record("after the drop", "a.mp4", 1, d.id)
}

// A look that is stopped, or meets a file that changes, keeps what it read: the next one goes on from there, and nobody hears
// of a version before all of its files are in it.
func TestLookGoesOn(t *testing.T) {
	d := newLaptop(t)
	for _, p := range names("data/", ".txt", 30) {
		d.write(p, p)
	}
	d.look()
	d.clock.Advance(settle)

	ctx, stop := context.WithCancel(context.Background())
	d.keep.before = func(string) {
		if len(d.keep.reads) == 20 {
			stop()
		}
	}
	if _, err := d.layer.Look(ctx, testSpace, d.tree, d.keep); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, ok := d.layer.Here(testSpace, "data"); ok {
		t.Fatal("a part of a pack passes for a version")
	}
	d.restart()

	// While the rest is read, one file is written again.
	d.keep.before = func(p string) {
		if p == "data/0025.txt" {
			d.writeAt(p, "again", d.clock.Now())
		}
	}
	l := d.settled()
	if len(d.keep.reads) != 10 || d.keep.reads[0] != "data/0020.txt" {
		t.Fatalf("read %q", d.keep.reads)
	}
	d.said("one was written meanwhile", l)
	if l.Waiting != 1 {
		t.Errorf("%d files wait, want 1", l.Waiting)
	}
	d.keep.before = nil
	d.clock.Advance(settle)
	d.said("whole", d.look(), "put data 0 30")
	d.read("whole", "data/0025.txt")
	d.sync()
	d.trash("nothing was replaced")

	// A file nobody may read does not hold the others back. It is named.
	d.keep.fail["data/locked.txt"] = fs.ErrPermission
	d.write("data/locked.txt", "x")
	d.write("data/open.txt", "x")
	l = d.settled()
	d.said("one cannot be read", l, "put data 1 31")
	if l.Left["data/locked.txt"] != "unreadable" || l.Waiting != 0 {
		t.Errorf("%+v", l)
	}
	// Another trouble does: the next look tries again.
	d.keep.fail["data/locked.txt"] = contract.NewError(contract.CodeInsufficientStorage, "")
	d.write("data/also.txt", "x")
	if l = d.settled(); l.Waiting == 0 {
		t.Errorf("%+v", l)
	}
	clear(d.keep.fail)
	d.said("it is over", d.look(), "put data 1 33")
}

// Without its manifest a data set is read again as a whole, once, and is what it was.
func TestLookWithoutTheManifest(t *testing.T) {
	d := newLaptop(t)
	for _, p := range names("data/", ".txt", 11) {
		d.write(p, p)
	}
	d.sync()
	clear(d.keep.manifests)
	d.quiet("nobody needs it")
	d.clock.Advance(time.Hour)
	d.write("data/0005.txt", "new")
	if l := d.look(); len(l.Changes) > 0 || l.Waiting == 0 {
		t.Fatalf("%+v", l)
	}
	l := d.look()
	if len(d.keep.reads) != 11 {
		t.Fatalf("read %q", d.keep.reads)
	}
	d.said("read again", l, "put data 1 11")
	d.sync()
}

// A version that does not get into the trash is not given up: the look says nothing and tries again.
func TestLookTrashFails(t *testing.T) {
	d := newLaptop(t)
	d.big("data/a.bin", 2*mib)
	d.big("data/b.bin", 2*mib)
	d.sync()
	d.clock.Advance(time.Hour)
	d.big("data/a.bin", 3*mib)
	d.remove("data/b.bin")
	d.keep.pastErr = errors.New("no room")
	none := d.settled()
	d.said("no trash", none)
	if len(none.Fresh) != 2 {
		t.Errorf("%+v is not what the router does not know", none.Fresh)
	}
	d.keep.pastErr = nil
	d.said("the trash works", d.look(), "put data/a.bin 1 1", "delete data/b.bin 1")
	d.trash("the trash works", "deleted data/b.bin 1", "replaced data/a.bin 1")

	// A file that grows out of a pack is a data set of its own only when the pack lets it go.
	for _, p := range names("runs/", ".txt", 11) {
		d.write(p, p)
	}
	d.sync()
	d.big("runs/0001.txt", contract.DataMinBytes)
	d.keep.pastErr = errors.New("no room")
	l := d.look()
	d.said("the pack stays", l)
	if l.Waiting == 0 {
		t.Error("nothing waits")
	}
	d.keep.pastErr = nil
	d.said("the pack lets it go", d.look(), "put runs 1 10", "put runs/0001.txt 0 1")
}

// data.md §2.1: a session waits for the files that git there needs, whether they changed or not.
func TestLookNeeded(t *testing.T) {
	d := newLaptop(t)
	pack := "app/.git/objects/pack/pack-" + strings.Repeat("1", 40) + ".pack"
	d.big(pack, contract.MaxFileBytes+1)
	d.big("data/x.bin", 2*mib)
	l := d.look()
	d.said("needed", l, "put "+pack+" 0 1", "put data/x.bin 0 1")
	d.say(l)
	if again := d.look(); !slices.Equal(l.Needed, []string{pack}) || !slices.Equal(again.Needed, l.Needed) || len(again.Changes) != 0 {
		t.Errorf("needed %q, then %+v", l.Needed, again)
	}
}

// A device gets versions before it ever looked: a change comes from the version that was placed, and what is missing by then
// was not deleted.
func TestLookFirstAfterPlacing(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
		laptop := newLaptop(t)
		texts := map[string]string{}
		for _, p := range names("data/", ".txt", 11) {
			laptop.write(p, p)
			texts[p[len("data/"):]] = p
		}
		laptop.big("data/train.bin", 2*mib)
		laptop.big("runs/a.pt", 2*mib)
		laptop.sync()
		d := laptop.beside("dev_other", kind)
		for path, files := range map[string]map[string]string{"data": texts, "data/train.bin": {".": "x"}, "runs/a.pt": {".": "x"}} {
			set := laptop.record("", path, 1, laptop.id)
			d.takeManifest(laptop, set)
			d.place(set, files, nil)
		}
		d.clock.Advance(time.Hour)
		d.write("data/0001.txt", "changed")
		d.big("data/train.bin", 3*mib)
		d.remove("data/0002.txt")
		d.remove("runs/a.pt")
		d.said(string(kind), d.look(), "put data 1 11", "put data/train.bin 1 1", "drop runs/a.pt 1")
		d.read(string(kind), "data/0001.txt", "data/train.bin")
		d.sync()
	}
}

// Two devices that got one dataset each by themselves have one version of it: nothing has to move.
func TestLookSameDatasetTwice(t *testing.T) {
	laptop := newLaptop(t)
	server := newDevice(t, laptop.hub, fakes.NewClock(laptop.clock.Now().Add(-24*time.Hour)), "dev_server", contract.DeviceMachine)
	for _, d := range []*device{laptop, server} {
		for _, p := range names("data/", ".txt", 11) {
			d.write(p, p)
		}
		d.sync()
	}
	server.record("one version", "data", 1, laptop.id)
	if held := laptop.hub.Holders(testSpace, "data"); held[laptop.id] != 1 || held[server.id] != 1 {
		t.Errorf("held by %v", held)
	}
}

// SQLite's default mode leaves nothing beside a database while its program writes nothing, also when that one has it open for days. It
// is named as an open one all the same, at once and as long as it lasts, and holds back no other file (contracts/jobs.md §14.3).
func TestLookDatabaseThatIsOpen(t *testing.T) {
	page := contract.DatabaseHeader + strings.Repeat("x", 4096-len(contract.DatabaseHeader))
	for _, c := range []struct {
		path string
		role contract.DeviceKind
	}{{"data/app.db", contract.DeviceLaptop}, {"runs/exp.db", contract.DeviceLaptop}, {"runs/exp.db", contract.DeviceMachine}} {
		t.Run(string(c.role)+" "+c.path, func(t *testing.T) {
			d := newLaptop(t)
			if c.role == contract.DeviceMachine {
				d = d.beside("dev_server", c.role)
			}
			d.write(c.path, page)
			d.sync()
			before := d.record("closed", c.path, 1, d.id)
			d.write(c.path, page+page)
			d.use = func() ([]contract.DataOpen, error) {
				return []contract.DataOpen{{Path: d.path(c.path), Writing: true}}, nil
			}
			for _, later := range []time.Duration{0, 10 * time.Minute, 72 * time.Hour} {
				d.clock.Advance(later)
				l := d.look()
				d.said("a program has it open", l)
				if len(l.Fresh) != 1 || !l.Fresh[0].Left || !l.Fresh[0].Database || l.Left[c.path] != contract.DataLeftDatabaseOpen {
					t.Errorf("%v later it is not told as an open database: %+v, %v", later, l.Fresh, l.Left)
				}
				if !l.Open || l.Waiting != 0 {
					t.Errorf("%v later: somebody looks again: %v, and %d files wait", later, l.Open, l.Waiting)
				}
			}
			d.use = nil // the program ends, which changes nothing on the disk
			l := d.look()
			if len(l.Fresh)+len(l.Left) != 0 || l.Open {
				t.Errorf("it is closed: %+v, %v, %v", l.Fresh, l.Left, l.Open)
			}
			d.say(l)
			if now := d.record("the program closed it", c.path, 2, d.id); now.ManifestID == before.ManifestID {
				t.Error("the change is missing")
			}
		})
	}
}

// A command that was killed in the middle of a change leaves its -wal or its -journal, and nobody has the database open. When nobody can
// say who has it open, it counts as open.
func TestLookDatabaseOfAKilledCommand(t *testing.T) {
	const db = "runs/exp.db"
	for _, rest := range []string{"-wal", "-journal"} {
		d := newLaptop(t)
		d.write(db, contract.DatabaseHeader+"pages")
		d.write(db+rest, "changes")
		for name, c := range map[string]struct {
			open   []contract.DataOpen
			err    error
			killed bool
		}{
			"nobody has it open":    {killed: true},
			"a program has it open": {open: []contract.DataOpen{{Path: d.path(db), Writing: true}}},
			"nobody can say":        {err: errors.New("denied")},
		} {
			d.use = func() ([]contract.DataOpen, error) { return c.open, c.err }
			l := d.everywhere()
			if len(l.Fresh) != 1 || !l.Fresh[0].Left || !l.Fresh[0].Database || l.Fresh[0].Unfinished != c.killed {
				t.Errorf("%s, %s: %+v", rest, name, l.Fresh)
			}
			d.clock.Advance(settle)
		}
	}
}

// A database and the files that SQLite keeps beside it are one thing (data-moves.md §11): the database goes only while it is whole by
// itself, and the others never.
func TestLookDatabase(t *testing.T) {
	d := newLaptop(t)
	d.write("data/dev.db", "pages")
	d.write("data/dev.db-wal", "changes")
	d.write("data/dev.db-shm", "index")
	d.write("data/notes-journal", "a journal of nobody")
	l := d.settled()
	d.said("changes are in the -wal", l, "put data/notes-journal 0 1")
	if l.Waiting != 0 || l.Left["data/dev.db"] != contract.DataLeftDatabaseOpen {
		t.Errorf("waiting %d, left %v", l.Waiting, l.Left)
	}
	d.say(l)
	d.write("data/dev.db-wal", "")
	d.write("data/dev.db", "all pages")
	d.sync()
	set := d.record("the program closed it", "data/dev.db", 1, d.id)

	// It is written again, and the new version waits in the same way.
	d.write("data/dev.db-journal", "the old pages")
	d.write("data/dev.db", "half")
	d.said("a transaction that has not ended", d.settled())
	d.remove("data/dev.db-journal")
	d.sync()
	if now := d.record("it has ended", "data/dev.db", 2, d.id); now.ManifestID == set.ManifestID {
		t.Error("the change is missing")
	}

	// In a pack it holds back no other file.
	for _, name := range names("data/s", ".txt", fewMin+1) {
		d.write(name, name)
	}
	d.write("data/new.db", "pages")
	d.write("data/new.db-wal", "changes")
	l = d.settled()
	if len(l.Changes) != 1 {
		t.Fatalf("said %q", changes(l))
	}
	set2 := l.Changes[0]
	d.say(l)
	for _, line := range d.lines(contract.DataSet{SpaceID: testSpace, Path: "data", Kind: contract.DataPack, ManifestID: set2.ManifestID, Size: *set2.Size, Files: *set2.Files, Version: 1}) {
		if strings.HasPrefix(line, "new.db") {
			t.Errorf("%s is in the pack", line)
		}
	}
}
