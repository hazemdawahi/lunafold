package disk

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// A Windows PC reads a file of a workspace one piece at a time (data.md §5.2). These run on every system.

// A command can begin between any two pieces. No file is open at that moment, so a training that saves by a rename never meets
// Lunafold; what was read ends as for a file that has not settled, nothing changes, and all of it works once the command ended.
func TestACommandBeginsBetweenTwoPieces(t *testing.T) {
	src := newDevice(t, "mac-b", machine, 0)
	src.write("m.bin", noise(2, 13*mib))
	v := src.settle("m.bin", 1)
	for name, c := range map[string]struct {
		code contract.ErrorCode
		work func(d *device, set contract.DataSet) error
	}{
		"keep": {contract.CodeConflict, func(d *device, _ contract.DataSet) error {
			_, _, err := d.s.Keep(ctx, spaceID, "m.bin")
			return err
		}},
		"send": {contract.CodeLocked, func(d *device, set contract.DataSet) error {
			from, err := d.s.Source(ctx, contract.DataTransfer{Set: set})
			must(t, err)
			defer from.Close()
			return from.Pieces(ctx, 0, 4, func([]byte) error { return nil })
		}},
		"compare": {contract.CodeLocked, func(d *device, _ contract.DataSet) error { return d.s.Place(ctx, v) }},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDevice(t, "lap-c", laptop, byPC)
			d.write("m.bin", noise(1, 13*mib)) // four pieces, and as long as the one that comes
			var set contract.DataSet
			if name == "send" {
				set = d.settle("m.bin", 1)
			} else if name == "compare" {
				_, err := d.pull(src, v, -1)
				must(t, err)
			}
			before := d.tree()
			for begins := 1; ; begins++ {
				asked := 0
				d.running = func(p string) bool {
					if asked++; p != "m.bin" || isOpen(t, d.abs(p)) {
						t.Errorf("asked %d times: %s is open", asked, p)
					}
					return asked >= begins
				}
				err := c.work(d, set)
				if asked < begins {
					must(t, err)
					if begins < 6 {
						t.Errorf("it asked only %d times for four pieces", asked)
					}
					break
				}
				wantCode(t, err, c.code)
				diff(t, "the space", d.tree(), before)
				if len(d.rec.open) != 0 {
					t.Fatalf("a step is open: %v", d.rec.open)
				}
			}
			if isOpen(t, d.abs("m.bin")) {
				t.Error("m.bin stays open")
			}
			if name == "compare" && d.read("m.bin") != src.read("m.bin") {
				t.Error("the version is not in its place")
			}
		})
	}
}

// Nobody can list what is open on a PC, and the question for one file is in the way of a program for a moment. So it is asked for the
// files that a version replaces or removes, and for no other.
func TestAPCAsksForTheFilesThatChange(t *testing.T) {
	src, d := newDevice(t, "mac-b", machine, 0), newDevice(t, "lap-c", laptop, byPC)
	names := []string{"data/changes", "data/goes", "data/stays"}
	for _, p := range names {
		src.write(p, []byte(p))
	}
	d.get(src, src.settle("data", 1, names...))
	src.write("data/changes", []byte("changed"))
	must(t, os.Remove(src.abs("data/goes")))
	src.write("data/comes", []byte("new"))
	v := src.settle("data", 2, "data/changes", "data/comes", "data/stays")
	_, err := d.pull(src, v, -1)
	must(t, err)
	asked := map[string]bool{}
	d.s.o.Use = func(_ context.Context, p string) ([]contract.DataOpen, error) {
		asked[p] = true
		return slices.DeleteFunc(slices.Clone(d.open), func(o contract.DataOpen) bool { return o.Path != p }), d.nose
	}
	before := d.tree()
	for _, p := range []string{"data/changes", "data/goes"} {
		d.open = []contract.DataOpen{{Path: d.abs(p)}}
		wantCode(t, d.s.Place(ctx, v), contract.CodeLocked)
		diff(t, p+" is open", d.tree(), before)
	}
	d.open, d.nose = nil, os.ErrPermission
	wantCode(t, d.s.Place(ctx, v), contract.CodeLocked)
	d.nose, d.running = nil, func(string) bool { return true }
	wantCode(t, d.s.Place(ctx, v), contract.CodeLocked)
	diff(t, "a command runs", d.tree(), before)
	d.running, d.open = nil, []contract.DataOpen{{Path: d.abs("data/stays")}}
	must(t, d.s.Place(ctx, v))
	diff(t, "the space", d.tree(), src.tree())
	if len(asked) != 2 || !asked[d.abs("data/changes")] || !asked[d.abs("data/goes")] {
		t.Errorf("asked for %v", asked)
	}
	// What has nothing in its place is in nobody's way.
	d.running = func(string) bool { return true }
	src.write("first.pt", []byte("first"))
	d.get(src, src.settle("first.pt", 1))
}

// What a program writes through a memory mapping moves no time on Windows. So there each file that a version replaces or removes is
// read once more, when no program has it any more, and what was written stays.
func TestAWriteThatMovesNoTimeStays(t *testing.T) {
	src, d := newDevice(t, "mac-b", machine, 0), newDevice(t, "lap-c", laptop, byPC)
	names := []string{"data/changes", "data/goes", "data/written", "data/written and gone"}
	for i, p := range names {
		src.write(p, noise(uint64(i), 5*mib)) // two pieces
	}
	d.get(src, src.settle("data", 1, names...))
	mine := noise(50, 5*mib)
	for _, p := range names[2:] {
		before, err := os.Stat(d.abs(p))
		must(t, err)
		must(t, os.WriteFile(d.abs(p), mine, 0o644))
		must(t, os.Chtimes(d.abs(p), before.ModTime(), before.ModTime()))
	}
	src.write("data/changes", noise(10, 5*mib))
	src.write("data/written", noise(11, 5*mib))
	must(t, os.Remove(src.abs("data/goes")))
	must(t, os.Remove(src.abs("data/written and gone")))
	v := src.settle("data", 2, "data/changes", "data/written")
	_, err := d.pull(src, v, -1)
	must(t, err)
	before := d.tree()
	d.open = []contract.DataOpen{{Path: d.abs("data/written")}}
	if n := d.opens(func() { wantCode(t, d.s.Place(ctx, v), contract.CodeLocked) })["data/written"]; n > 1 { // once to ask what it is
		t.Errorf("a file that a program has was opened %d times", n)
	}
	diff(t, "a program has it", d.tree(), before)
	d.open = nil
	must(t, d.s.Place(ctx, v))
	for p, want := range map[string]string{"data/changes": src.read("data/changes"), "data/goes": gone, "data/written": src.read("data/written"),
		"data/written (conflict from lap-c 2026-06-01 120000)": string(mine), "data/written and gone": string(mine)} {
		if d.read(p) != want {
			t.Errorf("%s has other bytes", p)
		}
	}
}

// idOf is the content id of a file with the bytes b, of any size.
func idOf(b []byte) string {
	var pieces []contract.Chunk
	for k := contract.DataPieceSize(int64(len(b)), 0); len(b) > 0; {
		p := b[:min(k, int64(len(b)))]
		pieces, b = append(pieces, contract.Chunk{SHA256: contract.SHA256Hex(p), Size: int64(len(p))}), b[len(p):]
	}
	return contract.ContentID(pieces)
}

// A program saves by a rename fifty times a second over the file that Lunafold keeps, sends and replaces: each file is always one
// whole save, and on this system no save fails for Lunafold (on Windows the number is told).
func TestAProgramThatSavesAllTheTime(t *testing.T) {
	const size = 5 * mib // two pieces
	d := newDevice(t, "lap-c", laptop, byPC)
	src := newDevice(t, "mac-b", machine, 0)
	texts, whole := [][]byte{}, map[string]bool{}
	for i := range 6 {
		texts = append(texts, noise(uint64(i), size))
		whole[idOf(texts[i])] = true
	}
	d.write("m.bin", texts[0])
	set := d.settle("m.bin", 1)
	from, err := d.s.Source(ctx, contract.DataTransfer{Set: set})
	must(t, err)
	defer from.Close()
	src.write("m.bin", noise(99, size))
	whole[idOf(noise(99, size))] = true

	var saves, failed atomic.Int32
	ended, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for i := 1; ; i++ {
			select {
			case <-ended:
				return
			case <-time.After(20 * time.Millisecond):
			}
			beside := d.root + "-saving"
			if err := os.WriteFile(beside, texts[i%len(texts)], 0o644); err != nil {
				t.Error(err)
				return
			}
			saves.Add(1)
			if os.Rename(beside, d.abs("m.bin")) != nil {
				failed.Add(1)
			}
		}
	}()
	kept, gave, placed := 0, 0, 0
	for end, n := time.Now().Add(3*time.Second), int64(2); time.Now().Before(end) || saves.Load() < 20; n++ {
		switch f, _, err := d.s.Keep(ctx, spaceID, "m.bin"); {
		case err == nil && !whole[f.ContentID()]:
			t.Fatal("half of a save was kept")
		case err == nil:
			kept++
		default:
			wantCode(t, err, contract.CodeConflict)
		}
		var got []byte
		err := from.Pieces(ctx, 0, 2, func(p []byte) error { got = append(got, p...); return nil })
		if err == nil && idOf(got) != idOf(texts[0]) {
			t.Fatal("the version was given with other bytes")
		} else if err == nil {
			gave++
		} else {
			wantCode(t, err, contract.CodeConflict)
		}
		if n%8 == 0 && placed < 3 { // each leaves a conflict copy of the save that was there
			src.touch("m.bin")
			v := src.settle("m.bin", n)
			_, err := d.pull(src, v, -1)
			must(t, err)
			if err = d.s.Place(ctx, v); err == nil {
				placed++
			} else if !contract.IsCode(err, contract.CodeLocked) && !contract.IsCode(err, contract.CodeInvalidState) {
				t.Fatal(err)
			}
		}
	}
	close(ended)
	<-stopped
	must(t, d.s.Tidy(ctx))
	must(t, filepath.WalkDir(d.root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || e.Name() == "README" {
			return err
		}
		b, err := os.ReadFile(p)
		if !whole[idOf(b)] {
			t.Errorf("%s is no whole save", e.Name())
		}
		return err
	}))
	t.Logf("STATUS %d saves by a rename, %d failed; kept %d times, given %d times, placed %d times", saves.Load(), failed.Load(), kept, gave, placed)
	if failed.Load() > 0 && runtime.GOOS != "windows" {
		t.Error("a save failed")
	}
}

// oneCopy runs fn as on the disks that keep no second copy of a file in place: one without clones and links, and that of a PC.
func oneCopy(t *testing.T, fn func(t *testing.T, by keeping)) {
	t.Run("neither", func(t *testing.T) { fn(t, byMove) })
	t.Run("on a PC", func(t *testing.T) { fn(t, byPC) })
}

// opens counts how often each path of the space is opened while fn runs.
func (d *device) opens(fn func()) map[string]int {
	d.t.Helper()
	sp, err := d.s.space(spaceID)
	must(d.t, err)
	defer sp.Close()
	out := map[string]int{}
	lfsync.TraceOpens(func(root, rel string) {
		if root == sp.dir.Root() {
			out[rel]++
		}
	})
	defer lfsync.TraceOpens(nil)
	fn()
	return out
}

// What lies in its place with the bytes that come does not come again, also when no version put it there: he copied the folder
// himself, or the records forgot all of it when a part was gone. It is read once, whatever happens to the connection.
func TestWhatLiesInThePlaceDoesNotCome(t *testing.T) {
	oneCopy(t, func(t *testing.T, by keeping) {
		src, d := newDevice(t, "mac-b", machine, 0), newDevice(t, "lap-c", laptop, by)
		names := []string{"data/a", "data/b", "data/c", "data/d", "data/e", "data/f"}
		for i, p := range names {
			src.write(p, noise(uint64(i), 13*mib)) // four pieces
			d.write(p, noise(uint64(i), 13*mib))
		}
		v := src.settle("data", 1, names...)
		must(t, os.Remove(d.abs("data/b")))
		mine := append(noise(2, 12*mib), noise(50, mib)...)
		d.write("data/c", mine)               // as long, and other bytes at its end
		d.write("data/d", noise(3, 13*mib+1)) // longer
		read := int64(0)
		d.s.o.Read = func(bytes int64) { read += bytes }

		came, err := d.pull(src, v, 6)
		if want := []int64{4, 5, 6, 7, 8, 9}; !errors.Is(err, errCut) || !slices.Equal(came, want) {
			t.Fatalf("came %v, want %v: %v", came, want, err)
		}
		came, err = d.pull(src, v, -1)
		if want := []int64{10, 11, 12, 13, 14, 15}; err != nil || !slices.Equal(came, want) {
			t.Fatalf("came %v, want %v: %v", came, want, err)
		}
		if want := int64(4 * 13 * mib); read != want { // a, c, e and f, once each
			t.Errorf("read %d bytes, want %d", read, want)
		}
		if n := d.opens(func() { must(t, d.s.Place(ctx, v)) })["data/f"]; n > 2 {
			t.Errorf("placing opened data/f %d times", n)
		}
		for _, p := range names {
			if d.read(p) != src.read(p) {
				t.Errorf("%s has other bytes", p)
			}
		}
		if d.read("data/c (conflict from lap-c 2026-06-01 120000)") != string(mine) {
			t.Error("what was there of data/c is gone")
		}
	})
}

// The room that a version needs is that of what comes. A file that turns out to be another one needs it like every other, less what
// an earlier try left of it.
func TestWhatLiesInThePlaceNeedsNoRoom(t *testing.T) {
	oneCopy(t, func(t *testing.T, by keeping) {
		src, d := newDevice(t, "mac-b", machine, 0), newDevice(t, "lap-c", laptop, by)
		var names []string
		for i := range 10 {
			names = append(names, fmt.Sprintf("data/%d", i))
			src.write(names[i], noise(uint64(i), 4*mib))
			d.write(names[i], noise(uint64(i), 4*mib))
		}
		v := src.settle("data", 1, names...)
		must(t, os.Remove(d.abs("data/9")))
		d.write("data/3", noise(50, 4*mib))
		room := int64(5 * mib)
		d.o.Disk = func(string) (int64, int64, error) { return contract.DiskReserve(1<<40) + room, 1 << 40, nil }
		d.s.o.Disk = d.o.Disk
		came, err := d.pull(src, v, -1)
		if wantCode(t, err, contract.CodeInsufficientStorage); len(came) > 0 {
			t.Errorf("came %v, and there is room for one of two", came)
		}
		d.write("data/3", noise(3, 4*mib))
		if came, err = d.pull(src, v, -1); err != nil || !slices.Equal(came, []int64{9}) {
			t.Fatalf("came %v, %v", came, err)
		}
		must(t, d.s.Place(ctx, v))

		src.write("m.bin", noise(20, 12*mib))
		d.write("m.bin", noise(21, 12*mib))
		m := src.settle("m.bin", 1)
		room = 13 * mib
		if _, err := d.pull(src, m, 2); !errors.Is(err, errCut) {
			t.Fatal(err)
		}
		room -= 8 * mib
		must(t, d.s.Close())
		d.start() // and it does not remember what it read
		if came, err = d.pull(src, m, -1); err != nil || !slices.Equal(came, []int64{2}) {
			t.Fatalf("came %v, %v", came, err)
		}
		must(t, d.s.Place(ctx, m))
	})
}

// While a command runs no file of its project is opened for a version that comes: what both versions have goes by the records, and
// what only lies there comes.
func TestNothingIsOpenedForAVersionThatComesWhileACommandRuns(t *testing.T) {
	src, d := newDevice(t, "mac-b", machine, 0), newDevice(t, "lap-c", laptop, byPC)
	names := []string{"data/a", "data/b", "data/lies-there", "data/new"}
	for _, p := range names {
		src.write(p, []byte(p))
	}
	d.get(src, src.settle("data", 1, names[:2]...))
	d.write("data/lies-there", []byte("data/lies-there"))
	v := src.settle("data", 2, names...)
	d.running = func(string) bool { return true }
	var came []int64
	var err error
	opened := d.opens(func() { came, err = d.pull(src, v, -1) })
	if err != nil || !slices.Equal(came, []int64{2, 3}) {
		t.Fatalf("came %v, %v", came, err)
	}
	for _, p := range names {
		if opened[p] > 0 {
			t.Errorf("while a command ran it opened %s", p)
		}
	}
	wantCode(t, d.s.Place(ctx, v), contract.CodeLocked)
	d.running = nil
	must(t, d.s.Place(ctx, v))
	for _, p := range names {
		if d.read(p) != p {
			t.Errorf("%s has other bytes", p)
		}
	}
}

// Nothing is written through a link. So a version with a file behind one is refused before a byte of it comes, and names the link.
func TestALinkWhereAFolderHasToBe(t *testing.T) {
	src := newDevice(t, "mac-b", machine, 0)
	src.write("data/a", []byte("a"))
	src.write("data/raw/deep/b", noise(1, 5*mib))
	v := src.settle("data", 1, "data/a", "data/raw/deep/b")
	eachMode(t, func(t *testing.T, by keeping) {
		for _, link := range []string{"data", "data/raw"} {
			d, outside := newDevice(t, "lap-c", laptop, by), t.TempDir()
			refused := func(err error) {
				t.Helper()
				wantCode(t, err, contract.CodeParentNotDir)
				var e *contract.Error
				if p := ""; errors.As(err, &e) {
					if p, _ = e.Details["path"].(string); e.Details["blockingPath"] != link || !strings.HasPrefix(p, link+"/") {
						t.Errorf("%s: the answer has %v", link, e.Details)
					}
				}
				if out, _ := os.ReadDir(outside); len(out) > 0 {
					t.Fatalf("%s: %v was written behind it", link, out)
				}
			}
			must(t, os.MkdirAll(filepath.Dir(d.abs(link)), 0o755))
			symlink(t, outside, d.abs(link))
			came, err := d.pull(src, v, -1)
			if refused(err); len(came) > 0 {
				t.Errorf("%s: came %v", link, came)
			}
			if rows, err := loadAll[coming](d.s, onItsWay); err != nil || len(rows) > 0 {
				t.Errorf("%s: on its way are %v, %v", link, rows, err)
			}
			must(t, os.Remove(d.abs(link)))
			_, err = d.pull(src, v, -1)
			must(t, err)
			symlink(t, outside, d.abs(link)) // it can come later too
			refused(d.s.Place(ctx, v))
			must(t, os.Remove(d.abs(link)))
			must(t, d.s.Place(ctx, v))
			diff(t, "the space", d.tree(), src.tree())
		}
	})
}
