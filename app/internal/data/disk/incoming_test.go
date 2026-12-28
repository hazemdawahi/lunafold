package disk

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// mixed is a pack with every kind of file: small ones, one of three pieces, one with a hole, an empty one, a program, and the
// same bytes twice.
func mixed(d *device) contract.DataSet {
	d.write("data/a.txt", []byte("a"))
	d.write("data/big.raw", noise(1, 9*mib))
	holes := append(append(noise(2, 4*mib), make([]byte, 4*mib)...), noise(3, 100)...)
	d.write("data/holes.raw", holes)
	d.write("data/empty", nil)
	d.write("data/sub/tool", []byte("#!/bin/sh\n"))
	must(d.t, os.Chmod(d.abs("data/sub/tool"), 0o755))
	d.touch("data/sub/tool")
	d.write("data/sub/twin", []byte("a"))
	return d.settle("data", 1, "data/a.txt", "data/big.raw", "data/holes.raw", "data/empty", "data/sub/tool", "data/sub/twin")
}

// The pieces that have to come: not the hole, and not the same bytes a second time. (Order: a.txt, big.raw 1 to 3, holes.raw
// 4 to 6, sub/tool 7, sub/twin 8.)
var mixedPieces = []int64{0, 1, 2, 3, 4, 6, 7}

func TestATransferGoesOnAtTheNextPiece(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	set := mixed(src)
	for cut := range mixedPieces {
		for _, how := range []string{"closed", "killed"} {
			d := newDevice(t, "mac-b", machine, 0)
			d.s.batchBytes = 5 * mib // saved after each second big piece
			first, err := d.pull(src, set, cut)
			if !errors.Is(err, errCut) || !slices.Equal(first, mixedPieces[:cut]) {
				t.Fatalf("cut %d: %v, came %v", cut, err, first)
			}
			if how == "killed" { // the same, but what Close saved is lost
				d = newDevice(t, "mac-b", machine, 0)
				d.s.batchBytes = 5 * mib
				_, _ = d.pullAndKill(src, set, cut)
				d.start()
			}
			row, _, err := load[coming](d.s, onItsWay, wayKey(spaceID, "data"))
			must(t, err)
			rest, err := d.pull(src, set, -1)
			must(t, err)
			if how == "closed" && !slices.Equal(slices.Concat(first, rest), mixedPieces) {
				t.Errorf("cut %d, %s: came %v, then %v", cut, how, first, rest)
			}
			for _, n := range rest {
				if n < row.Pieces {
					t.Errorf("cut %d, %s: piece %d was counted (%d) and came again", cut, how, n, row.Pieces)
				}
			}
			if entries, _ := os.ReadDir(d.root); len(entries) != 1 {
				t.Errorf("a version on its way shows in the space: %v", entries)
			}
			must(t, d.s.Place(ctx, set))
			diff(t, "the space", d.tree(), src.tree())
			d.s.db.Close()
		}
	}
}

// pullAndKill is pull whose process dies at the cut.
func (d *device) pullAndKill(src *device, set contract.DataSet, cut int) ([]int64, error) {
	t := contract.DataTransfer{Set: set}
	from, err := src.s.Source(ctx, t)
	must(d.t, err)
	defer from.Close()
	to, err := d.s.Sink(ctx, t)
	must(d.t, err)
	defer d.kill()
	var text bytes.Buffer
	must(d.t, from.Manifest(&text))
	must(d.t, to.TakeManifest(ctx, &text))
	var came []int64
	for {
		at, pieces, err := to.Next(ctx)
		if err != nil || len(pieces) == 0 {
			return came, err
		}
		if err := from.Pieces(ctx, at, int64(len(pieces)), func(p []byte) error {
			if len(came) == cut {
				return errCut
			}
			came = append(came, at)
			at++
			return to.Take(ctx, p)
		}); err != nil {
			return came, err
		}
	}
}

// No number is saved before the bytes it counts are on disk, and a file has its whole name only after its last piece.
func TestAPieceCountsAfterItIsOnDisk(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	set := mixed(src)
	d := newDevice(t, "mac-b", machine, 0)
	d.s.batchBytes = 5 * mib
	unflushed, saves := 0, 0
	d.s.before = func(op, what string) error {
		switch op {
		case "write", "land":
			unflushed++
		case "flush":
			unflushed = 0
		case "save":
			if saves++; unflushed > 0 {
				t.Errorf("%d changes are not on disk when %s is saved", unflushed, what)
			}
		}
		return nil
	}
	flushed := 0
	flush = func(string, []string) error { flushed++; return nil }
	defer func() { flush = func(string, []string) error { return nil } }()
	if _, err := d.pull(src, set, -1); err != nil {
		t.Fatal(err)
	}
	if flushed < 3 || saves < flushed {
		t.Errorf("%d flushes, %d saves for three batches", flushed, saves)
	}
}

func TestAWrongPieceIsAskedForAgain(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("m.bin", noise(1, 9*mib))
	set := src.settle("m.bin", 1)
	d := newDevice(t, "mac-b", machine, 0)
	to, err := d.s.Sink(ctx, contract.DataTransfer{Set: set})
	must(t, err)
	wantCode(t, to.TakeManifest(ctx, strings.NewReader("lfm1\n")), contract.CodeInvalidRequest)
	text, err := os.ReadFile(src.s.manifest(set.ManifestID))
	must(t, err)
	must(t, to.TakeManifest(ctx, bytes.NewReader(text)))
	wantCode(t, to.Take(ctx, []byte("x")), contract.CodeInvalidRequest) // nobody asked
	from, pieces, err := to.Next(ctx)
	if err != nil || from != 0 || len(pieces) != 3 {
		t.Fatalf("from %d, %d pieces, %v", from, len(pieces), err)
	}
	if _, more, err := to.Next(ctx); err != nil || len(more) != 0 {
		t.Fatalf("asked again: %v, %v", more, err)
	}
	wantCode(t, to.Finish(ctx), contract.CodeInvalidState)
	good := noise(1, 9*mib)
	bad := slices.Clone(good[:4*mib])
	bad[77]++
	wantCode(t, to.Take(ctx, bad), contract.CodeDigestMismatch)
	wantCode(t, to.Take(ctx, good[:4*mib-1]), contract.CodeDigestMismatch)
	must(t, to.Take(ctx, good[:4*mib]))
	wantCode(t, to.Take(ctx, bad), contract.CodeDigestMismatch)
	must(t, to.Close())
	wantCode(t, d.s.Place(ctx, set), contract.CodeInvalidState)
	came, err := d.pull(src, set, -1)
	if err != nil || !slices.Equal(came, []int64{1, 2}) {
		t.Fatalf("came %v, %v", came, err)
	}
	must(t, d.s.Place(ctx, set))
	diff(t, "the space", d.tree(), src.tree())
}

// A connection that is lost can still have its end open on the other side: the next one takes the version over.
func TestTheNextSinkTakesOver(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("m.bin", noise(1, 9*mib))
	set := src.settle("m.bin", 1)
	text, err := os.ReadFile(src.s.manifest(set.ManifestID))
	must(t, err)
	d := newDevice(t, "mac-b", machine, 0)
	old, err := d.s.Sink(ctx, contract.DataTransfer{Set: set})
	must(t, err)
	must(t, old.TakeManifest(ctx, bytes.NewReader(text)))
	_, _, err = old.Next(ctx)
	must(t, err)
	must(t, old.Take(ctx, noise(1, 9*mib)[:4*mib]))
	if came, err := d.pull(src, set, -1); err != nil || !slices.Equal(came, []int64{1, 2}) {
		t.Fatalf("came %v, %v", came, err)
	}
	wantCode(t, old.Take(ctx, noise(1, 9*mib)[4*mib:8*mib]), contract.CodeInvalidState)
	must(t, old.Close())
	must(t, d.s.Place(ctx, set))
	diff(t, "the space", d.tree(), src.tree())
}

// Two connections come while the first one is still busy. The one that waited, and was taken over before its turn, touches nothing:
// its numbers are of files that a newer one works on.
func TestASinkThatIsTakenOverBeforeItsTurn(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("m.bin", noise(1, 9*mib))
	set := src.settle("m.bin", 1)
	d := newDevice(t, "mac-b", machine, 0)
	if _, err := d.pull(src, set, 2); !errors.Is(err, errCut) {
		t.Fatal(err)
	}
	key := wayKey(spaceID, "m.bin")
	first, err := d.s.Sink(ctx, contract.DataTransfer{Set: set})
	must(t, err)
	busy := first.(*sink)
	busy.mu.Lock() // it reads the disk
	second := make(chan error, 1)
	go func() {
		_, err := d.s.Sink(ctx, contract.DataTransfer{Set: set})
		second <- err
	}()
	for waits := false; !waits; time.Sleep(time.Millisecond) {
		d.s.mu.Lock()
		waits = d.s.sinks[key] != busy
		d.s.mu.Unlock()
	}
	if came, err := d.pull(src, set, -1); err != nil || !slices.Equal(came, []int64{2}) {
		t.Fatalf("came %v, %v", came, err)
	}
	row, _, err := load[coming](d.s, onItsWay, key)
	must(t, err)
	busy.mu.Unlock()
	wantCode(t, <-second, contract.CodeInvalidState)
	if now, _, err := load[coming](d.s, onItsWay, key); err != nil || now != row || !now.Whole {
		t.Errorf("the row is %+v, %v; it was %+v", now, err, row)
	}
	must(t, d.s.Place(ctx, set))
	diff(t, "the space", d.tree(), src.tree())
}

// What is on the disk already does not come again: the files of the version here, those of another data set, and what came of a
// version that nobody wants any more. A damaged one does.
func TestWhatIsHereDoesNotCome(t *testing.T) {
	notOnPC(t, "second copy to take the bytes from")
	src := newDevice(t, "lap-a", laptop, 0)
	files := []string{"data/a", "data/b", "data/c", "data/d"}
	for i, p := range files {
		src.write(p, noise(uint64(i), 1000))
	}
	v1 := src.settle("data", 1, files...)
	d := newDevice(t, "mac-b", machine, 0)
	d.get(src, v1)
	d.write("own.pt", noise(50, 2*mib))
	d.settle("own.pt", 1)

	src.write("data/b", noise(50, 2*mib)) // the bytes of own.pt
	src.write("data/c", noise(60, 1000))
	src.write("data/e", noise(2, 1000)) // what data/c was
	src.write("data/f", noise(61, 9*mib))
	v2 := src.settle("data", 2, "data/a", "data/b", "data/c", "data/d", "data/e", "data/f")
	came, err := d.pull(src, v2, 2)
	if !errors.Is(err, errCut) || !slices.Equal(came, []int64{2, 5}) { // c, and the first piece of f
		t.Fatalf("came %v, %v", came, err)
	}

	src.write("data/a", noise(62, 1000))
	v3 := src.settle("data", 3, "data/a", "data/b", "data/c", "data/d", "data/e", "data/f")
	bad := d.folder().kept(contentIDOf(noise(60, 1000)))
	must(t, os.WriteFile(bad, noise(63, 1000), 0o600))
	came, err = d.pull(src, v3, -1)
	if err != nil || !slices.Equal(came, []int64{0, 2, 6, 7}) { // a, c again, and the rest of f
		t.Fatalf("came %v, %v", came, err)
	}
	must(t, d.s.Place(ctx, v3))
	for _, p := range []string{"data/a", "data/b", "data/c", "data/d", "data/e", "data/f"} {
		if d.read(p) != src.read(p) {
			t.Errorf("%s has other bytes", p)
		}
	}
	wantCode(t, d.s.Place(ctx, v2), contract.CodeConflict)
	if _, err := d.s.Sink(ctx, contract.DataTransfer{Set: v2}); !contract.IsCode(err, contract.CodeConflict) {
		t.Errorf("a sink for an older version: %v", err)
	}
}

func contentIDOf(b []byte) string {
	return contract.ContentID([]contract.Chunk{{SHA256: contract.SHA256Hex(b), Size: int64(len(b))}})
}

// A source that changes while it is read: the version goes on from the kept bytes; without them it ends, and never with bytes
// of another version.
func TestASourceThatChanges(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src := newDevice(t, "lap-a", laptop, by)
		v1 := noise(1, 9*mib)
		src.write("m.bin", v1)
		set := src.settle("m.bin", 1)
		d := newDevice(t, "mac-b", machine, 0)
		from, err := src.s.Source(ctx, contract.DataTransfer{Set: set})
		must(t, err)
		defer from.Close()
		take := func(n int64) error {
			return from.Pieces(ctx, n, 1, func(p []byte) error {
				if !bytes.Equal(p, v1[n*4*mib:min((n+1)*4*mib, 9*mib)]) {
					t.Errorf("piece %d has other bytes", n)
				}
				return nil
			})
		}
		must(t, take(0))
		f, err := os.OpenFile(src.abs("m.bin"), os.O_WRONLY, 0) // written in place, as numpy and SQLite do
		must(t, err)
		_, err = f.WriteAt([]byte("new"), 5*mib)
		must(t, errors.Join(err, f.Close()))
		if err = take(1); by == byClone {
			must(t, err)
		} else {
			wantCode(t, err, contract.CodeConflict)
		}
		if by == byPC { // it is another file by its time, also for the pieces that did not change
			wantCode(t, take(2), contract.CodeConflict)
			wantCode(t, take(0), contract.CodeConflict)
		} else {
			must(t, take(2))
			must(t, take(0))
		}
		must(t, os.WriteFile(src.abs("m.bin")+".tmp", noise(2, 9*mib), 0o644)) // and replaced, as torch.save by careful people
		must(t, os.Rename(src.abs("m.bin")+".tmp", src.abs("m.bin")))
		if _, err := d.pull(src, set, -1); by == byClone {
			must(t, err)
		} else {
			wantCode(t, err, contract.CodeConflict)
			next := src.settle("m.bin", 2) // the version that settles next goes instead
			if _, err := d.pull(src, next, -1); err != nil {
				t.Fatal(err)
			}
			must(t, d.s.Place(ctx, next))
			if d.read("m.bin") != src.read("m.bin") {
				t.Error("the next version has other bytes")
			}
		}
		src.write("other.bin", nil)
		other := set
		other.Path, other.ManifestID = "other.bin", strings.Repeat("0", 64)
		if _, err := src.s.Source(ctx, contract.DataTransfer{Set: other}); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("a version that is not here: %v", err)
		}
	})
}

// Keep never takes a mix of two states of a file.
func TestKeepRefusesAFileThatChanges(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		d := newDevice(t, "lap-a", laptop, by)
		d.write("m.bin", noise(1, 9*mib))
		d.s.before = func(op, what string) error {
			if op == "keep" && what == "m.bin" {
				d.s.before = nil
				d.overwrite("m.bin", noise(2, 9*mib))
			}
			return nil
		}
		f, st, err := d.s.Keep(ctx, spaceID, "m.bin")
		if d.by == byMove { // it has no moment in between
			must(t, err)
		} else {
			wantCode(t, err, contract.CodeConflict)
			f, st, err = d.s.Keep(ctx, spaceID, "m.bin")
			must(t, err)
		}
		if now, _ := d.s.space(spaceID); now != nil {
			if cur, err := now.dir.Stat("m.bin"); err != nil || !cur.SameFile(st) || f.Size != 9*mib || len(f.Pieces) != 3 {
				t.Errorf("kept %+v at %+v, the file is %+v, %v", f, st, cur, err)
			}
			now.Close()
		}
		_, _, err = d.s.Keep(ctx, spaceID, "gone.bin")
		wantCode(t, err, contract.CodeConflict)
		symlink(t, "/etc/passwd", d.abs("link.bin"))
		_, _, err = d.s.Keep(ctx, spaceID, "link.bin")
		wantCode(t, err, map[bool]contract.ErrorCode{true: contract.CodeConflict, false: contract.CodeParentNotDir}[by == byPC])
	})
}

// GiveUp frees what came, and what another version needs stays.
func TestGiveUp(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("a.bin", noise(1, 9*mib))
	src.write("b.bin", noise(1, 9*mib))
	a, b := src.settle("a.bin", 1), src.settle("b.bin", 1)
	d := newDevice(t, "mac-b", machine, 0)
	_, err := d.pull(src, a, 2)
	if !errors.Is(err, errCut) {
		t.Fatal(err)
	}
	files := func() (names []string) {
		_ = filepath.WalkDir(d.o.Folder, func(p string, e os.DirEntry, _ error) error {
			if e.Type().IsRegular() {
				names = append(names, e.Name())
			}
			return nil
		})
		return names
	}
	if len(files()) != 1 {
		t.Fatalf("on its way: %v", files())
	}
	must(t, d.s.GiveUp(spaceID, "a.bin"))
	if left := files(); len(left) != 0 {
		t.Errorf("a version that was given up left %v", left)
	}
	r, err := d.s.Room(spaceID)
	if err != nil || r.Promised != 0 {
		t.Errorf("room %+v, %v", r, err)
	}
	if _, err := d.pull(src, b, -1); err != nil {
		t.Fatal(err)
	}
	must(t, d.s.GiveUp(spaceID, "a.bin"))
	must(t, d.s.Place(ctx, b))
	if d.read("b.bin") != src.read("b.bin") {
		t.Error("b.bin has other bytes")
	}
}
