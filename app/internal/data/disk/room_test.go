package disk

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// smallDisk is a disk of 100 MiB with what a device has on it. Clones share their bytes, so the same bytes count once.
type smallDisk struct {
	d      *device
	others int64 // what other programs have
	least  int64 // the least that was free when somebody looked, or wrote
}

const small = 100 * mib

func onSmallDisk(t testing.TB, id string, kind contract.DeviceKind, by keeping) (*device, *smallDisk) {
	d := newDevice(t, id, kind, by)
	disk := &smallDisk{d: d, least: small}
	d.s.o.Disk = disk.look
	d.o.Disk = disk.look
	return d, disk
}

func (s *smallDisk) look(string) (free, total int64, err error) {
	used, ahead := s.others, int64(0)
	seen := map[string]bool{}
	err = filepath.WalkDir(filepath.Dir(s.d.root), func(p string, e os.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return nil
		}
		st, err := lstat(p)
		if err != nil {
			return nil
		}
		b, err := os.ReadFile(p)
		if key := contract.SHA256Hex(b); err == nil && !seen[key] {
			seen[key] = true
			used += st.took
			if onPC { // Windows gives a file that grows more than it asks for until it is closed, which nobody can help
				ahead += max(st.took-(st.size+4095)/4096*4096, 0)
			}
		}
		return nil
	})
	free = small - used
	s.least = min(s.least, free+ahead)
	return free, small, err
}

func (s *smallDisk) check(t testing.TB, by int64) {
	t.Helper()
	_, _, _ = s.look("")
	if s.least < small*contract.DiskReservePercent/100-by {
		t.Errorf("only %d MiB were free", s.least/mib)
	}
}

// Two versions that fit one by one and not together: the second is refused before its first piece, also after a restart.
func TestTheLedgerCountsEveryPromise(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("a.bin", noise(1, 41*mib))
	src.write("b.bin", noise(2, 45*mib))
	src.write("c.bin", noise(3, 38*mib))
	a, b, c := src.settle("a.bin", 1), src.settle("b.bin", 1), src.settle("c.bin", 1)
	d, disk := onSmallDisk(t, "lap-b", laptop, 0)
	d.s.batchBytes = 8 * mib
	if came, err := d.pull(src, a, 3); !errors.Is(err, errCut) || len(came) != 3 {
		t.Fatal(came, err)
	}
	for _, how := range []string{"running", "started again"} {
		came, err := d.pull(src, b, -1)
		wantCode(t, err, contract.CodeInsufficientStorage)
		if len(came) != 0 {
			t.Errorf("%s: pieces %v of a version that does not fit", how, came)
		}
		r, err := d.s.Room(spaceID)
		if err != nil || r.Promised != 41*mib-3*4*mib || r.Reserve != 15*mib || r.Total != small {
			t.Errorf("%s: room %+v, %v", how, r, err)
		}
		d.kill()
		d.start()
	}
	var e *contract.Error
	if _, err := d.pull(src, b, -1); !errors.As(err, &e) || e.Details["limitName"] != "diskReservePercent" {
		t.Errorf("%v has details %v", err, e.Details)
	}
	d.get(src, c) // this one fits beside a
	d.get(src, a)
	disk.check(t, 0)
	wantCode(t, func() error { _, err := d.pull(src, b, -1); return err }(), contract.CodeInsufficientStorage)
	must(t, d.s.Drop(ctx, a))
	d.get(src, b)
	disk.check(t, 0)
}

// Somebody frees or takes room while Lunafold looks: what is promised comes from the promises alone, and is never below zero.
func TestRoomThatChangesWhileItLooks(t *testing.T) {
	src, d := newDevice(t, "lap-a", laptop, 0), newDevice(t, "lap-b", laptop, 0)
	src.write("a.bin", noise(1, 8*mib))
	a := src.settle("a.bin", 1)
	for _, promised := range []int64{0, 4 * mib} { // the second half of a.bin
		for _, step := range []int64{mib, -mib} {
			free := int64(50 * mib)
			d.s.o.Disk = func(string) (int64, int64, error) { free += step; return free, small, nil }
			want := Room{Free: 50*mib + step, Total: small, Promised: promised, Reserve: 15 * mib}
			if r, err := d.s.Room(spaceID); err != nil || r != want {
				t.Errorf("%d MiB more at each look: room %+v, %v, not %+v", step/mib, r, err, want)
			}
		}
		if promised == 0 {
			d.s.o.Disk = nil
			if came, err := d.pull(src, a, 1); !errors.Is(err, errCut) || len(came) != 1 {
				t.Fatal(came, err)
			}
		}
	}
}

// Two file systems can take their room from one disk: on a server /Users is a volume, and /work is in the container's own file
// system. What is promised on one counts on the other, and the trash of one gives way for the other.
func TestTwoFileSystemsOnOneDisk(t *testing.T) {
	if testing.Short() {
		t.Skip("mounts a disk image")
	}
	other := volume(t, "APFS", "60m")
	const total = 10 << 30
	const room = total / 100 * 60 // above the reserve
	// moves gives the device another workspace on the other file system.
	moves := func(d *device) {
		d.root = filepath.Join(other, contract.NewULID(time.Now()), "proj")
		must(t, os.MkdirAll(d.root, 0o755))
	}
	// comes asks for the room of a version.
	comes := func(d *device, path string, size int64) error {
		f := contract.DataFile{Path: ".", Size: size}
		for n := int64(0); contract.DataPieceSize(size, n) > 0; n++ {
			f.Pieces = append(f.Pieces, contract.Chunk{SHA256: contract.SHA256Hex(fmt.Append(nil, path, n)), Size: contract.DataPieceSize(size, n)})
		}
		var text bytes.Buffer
		m, err := contract.WriteDataManifest(&text, func(yield func(contract.DataFile, error) bool) { yield(f, nil) })
		must(t, err)
		k, err := d.s.Sink(ctx, contract.DataTransfer{Set: contract.DataSet{SpaceID: spaceID, Path: path, Kind: contract.DataFileSet, Version: 1,
			ManifestID: m.ID, Size: m.Size, Files: 1, Origin: "mac-a", Home: "mac-a", GoneIn: 1}})
		must(t, err)
		defer k.Close()
		return k.TakeManifest(ctx, &text)
	}
	for _, c := range []struct {
		name                string
		moreFree, moreTotal int64 // of the other one
		one                 bool
	}{
		{"one disk", 0, 0, true},
		{"one disk, and somebody writes", 1 - contract.DataBatchBytes, 0, true},
		{"another disk of that size", -contract.DataBatchBytes, 0, false},
		{"a bigger disk", 0, 1, false},
	} {
		d := newDevice(t, "mac-b", machine, 0)
		d.s.o.Disk = func(dir string) (int64, int64, error) {
			if strings.HasPrefix(dir, other) {
				return contract.DiskReserve(total) + room + c.moreFree, total + c.moreTotal, nil
			}
			return contract.DiskReserve(total) + room, total, nil
		}
		must(t, comes(d, "a.bin", room*2/3))
		moves(d)
		if err := comes(d, "b.bin", room*2/3); contract.IsCode(err, contract.CodeInsufficientStorage) != c.one || !c.one && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}

	src, d := newDevice(t, "mac-a", machine, 0), newDevice(t, "mac-b", machine, 0)
	src.write("old.pt", noise(1, 8*mib))
	old, at := src.settle("old.pt", 1), start.UnixMilli()
	d.get(src, old)
	old.Version, old.DeletedAt = 2, &at
	must(t, d.s.Place(ctx, old))
	d.s.o.Disk = func(string) (int64, int64, error) {
		return contract.DiskReserve(total) + room - int64(len(d.kept()))*8*mib, total, nil
	}
	moves(d)
	if err := comes(d, "new.pt", room-mib); err != nil || len(d.bin()) != 0 {
		t.Errorf("%v, and the trash has %v", err, d.bin())
	}
}

// Another program takes the room in the middle: the version stops above the reserve, keeps what it has, and goes on later.
func TestOtherProgramsFillTheDisk(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("a.bin", noise(1, 41*mib))
	a := src.settle("a.bin", 1)
	d, disk := onSmallDisk(t, "lap-b", laptop, 0)
	d.s.batchBytes = 8 * mib
	writes := 0
	d.s.before = func(op, _ string) error {
		if op == "write" {
			if writes++; writes == 4 {
				disk.others = 50 * mib
			}
		}
		return nil
	}
	came, err := d.pull(src, a, -1)
	wantCode(t, err, contract.CodeInsufficientStorage)
	if len(came) < 4 || len(came) > 7 {
		t.Errorf("came %v", came)
	}
	disk.check(t, 0)
	disk.others = 0
	rest, err := d.pull(src, a, -1)
	if err != nil || len(came)+len(rest) != 11 {
		t.Errorf("came %v, then %v, %v", came, rest, err)
	}
	must(t, d.s.Place(ctx, a))
	disk.check(t, 0)
	// Below the reserve already, a version whose bytes are here is placed all the same, where that writes nothing.
	disk.others = 50 * mib
	src.write("twin.bin", noise(1, 41*mib))
	twin := src.settle("twin.bin", 1)
	came, err = d.pull(src, twin, -1)
	if onPC {
		wantCode(t, err, contract.CodeInsufficientStorage) // it knows already that it has to make a copy
		return
	}
	if err != nil || len(came) != 0 {
		t.Fatalf("came %v, %v", came, err)
	}
	if err := d.s.Place(ctx, twin); !clones(t) {
		wantCode(t, err, contract.CodeInsufficientStorage) // it would be a copy
	} else {
		must(t, err)
	}
}

// The text of a manifest counts too: a device that announces a version of millions of pieces fills no disk with it.
func TestAManifestFillsNoDisk(t *testing.T) {
	const pieces = 400000
	set := contract.DataSet{SpaceID: spaceID, Path: "huge.bin", Kind: contract.DataFileSet, Version: 1, Size: pieces * contract.WorkerChunkBytes, Files: 1,
		ManifestID: strings.Repeat("0", 64)}
	line := zeros + " 4194304\n"
	sent := 0
	text := io.MultiReader(strings.NewReader(fmt.Sprintf("lfm1\nfile %d - 1 .\n", set.Size)), readerFunc(func(p []byte) (int, error) {
		n := 0
		for ; n+len(line) <= len(p) && sent < pieces*len(line); sent += len(line) {
			n += copy(p[n:], line)
		}
		return n, nil
	}))
	d := newDevice(t, "lap-b", laptop, 0)
	free := contract.DiskReserve(2<<40) + 12*mib
	d.s.o.Disk = func(string) (int64, int64, error) { free -= mib; return free, 2 << 40, nil }
	k, err := d.s.Sink(ctx, contract.DataTransfer{Set: set})
	must(t, err)
	defer k.Close()
	wantCode(t, k.TakeManifest(ctx, text), contract.CodeInsufficientStorage)
	if sent > 20*mib {
		t.Errorf("%d MiB of text were taken", sent/mib)
	}
	if left, _ := os.ReadDir(d.s.manifests); len(left) != 0 {
		t.Errorf("%v stay", left)
	}
	// A record that is bigger than the whole disk is refused before its text is asked for: that one has no end either.
	d.s.o.Disk = func(string) (int64, int64, error) { return 1 << 39, 1 << 40, nil }
	_, err = d.s.Sink(ctx, contract.DataTransfer{Set: set})
	wantCode(t, err, contract.CodeInsufficientStorage)
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// Holes take no room, on the way and in place, and nobody asks for them.
func TestAHoleTakesNoRoom(t *testing.T) {
	notOnPC(t, "holes")
	src := newDevice(t, "lap-a", laptop, 0)
	f, err := os.Create(src.abs("sparse.bin"))
	must(t, err)
	must(t, f.Truncate(400*mib))
	_, err = f.WriteAt(noise(1, 4*mib), 200*mib)
	must(t, errors.Join(err, f.Close()))
	src.touch("sparse.bin")
	set := src.settle("sparse.bin", 1)
	d := newDevice(t, "lap-b", laptop, 0)
	d.s.o.Disk = func(string) (int64, int64, error) { return 85 * mib, 500 * mib, nil } // 10 MiB above the reserve
	came, err := d.pull(src, set, -1)
	if err != nil || len(came) != 1 || came[0] != 50 {
		t.Fatalf("came %v, %v", came, err)
	}
	must(t, d.s.Place(ctx, set))
	st, err := lstat(d.abs("sparse.bin"))
	if err != nil || st.size != 400*mib || st.took > 5*mib {
		t.Errorf("%d bytes take %d, %v", st.size, st.took, err)
	}
}

// Files of nothing but zeros have their size, whatever is asked for of them.
func TestFilesOfZeros(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src := newDevice(t, "lap-a", laptop, 0)
		sizes := []int{1, mib, 4*mib - 1, 4 * mib, 4*mib + 1, 8 * mib}
		names := []string{}
		for _, n := range sizes {
			names = append(names, fmt.Sprintf("data/%d", n))
			src.write(names[len(names)-1], make([]byte, n))
		}
		set := src.settle("data", 1, names...)
		d := newDevice(t, "mac-b", machine, by)
		came, err := d.pull(src, set, -1)
		if err != nil || len(came) != 4 { // of 1, 1 MiB, 4 MiB less one, and the last byte of 4 MiB and one
			t.Fatalf("came %v, %v", came, err)
		}
		must(t, d.s.Place(ctx, set))
		for i, n := range sizes {
			if got := d.read(names[i]); got != string(make([]byte, n)) {
				t.Errorf("the file of %d zeros has %d bytes", n, len(got))
			}
		}
	})
}

// The trash gives way in its order: first what a machine made and a machine replaced, the oldest first, for newer data and above
// its share of the disk; the rest only below the reserve.
func TestTheTrashGivesWayInOrder(t *testing.T) {
	mac, lap := newDevice(t, "mac-a", machine, 0), newDevice(t, "lap-c", laptop, 0)
	setup := func(t *testing.T, own, run int) (*device, *smallDisk, map[string]string) {
		d, disk := onSmallDisk(t, "lap-b", laptop, 0)
		for i, c := range []struct {
			from *device
			path string
			size int
		}{{lap, "own-old.pt", own}, {mac, "run1.pt", run}, {mac, "run2.pt", run}, {lap, "own-new.pt", own}, {mac, "run3.pt", run}} {
			c.from.write(c.path, noise(uint64(i), c.size*mib))
			v := c.from.settle(c.path, 1)
			d.get(c.from, v)
			at := start.UnixMilli()
			v.Version, v.DeletedAt = 2, &at
			must(t, d.s.Place(ctx, v))
			d.clock.Advance(time26h)
		}
		if len(d.bin()) != 5 {
			t.Fatalf("the trash has %v", d.bin())
		}
		return d, disk, d.bin()
	}
	left := func(t *testing.T, d *device, all map[string]string, gone ...string) {
		t.Helper()
		want := map[string]string{}
		for k, v := range all {
			want[k] = v
		}
		for _, g := range gone {
			delete(want, g+" 1")
		}
		diff(t, "the trash", d.bin(), want)
	}
	t.Run("for newer data", func(t *testing.T) {
		d, disk, all := setup(t, 7, 7) // 35 of 100 MiB are trash, 15 the reserve
		lap.write("new.bin", noise(20, 60*mib))
		d.get(lap, lap.settle("new.bin", 1))
		left(t, d, all, "run1.pt", "run2.pt")
		disk.check(t, 0)
	})
	t.Run("not when it would not help", func(t *testing.T) {
		d, disk, all := setup(t, 7, 7)
		lap.write("huge.bin", noise(21, 80*mib))
		_, err := d.pull(lap, lap.settle("huge.bin", 1), -1)
		wantCode(t, err, contract.CodeInsufficientStorage)
		left(t, d, all)
		disk.check(t, 0)
	})
	t.Run("above its share", func(t *testing.T) {
		d, disk, all := setup(t, 7, 7)
		disk.others = 20 * mib // 35 of 80 MiB are more than 40 percent
		must(t, d.s.Tidy(ctx))
		left(t, d, all, "run1.pt")
	})
	t.Run("above its share, and what is left is the owner's", func(t *testing.T) {
		d, disk, all := setup(t, 14, 2)
		disk.others = 48 * mib // 14 MiB too much, and the three runs have 6
		must(t, d.s.Tidy(ctx))
		left(t, d, all, "run1.pt", "run2.pt", "run3.pt")
	})
	t.Run("below the reserve", func(t *testing.T) {
		d, disk, all := setup(t, 7, 7)
		disk.others = 72 * mib // 22 MiB are missing: the three runs do not do
		must(t, d.s.Tidy(ctx))
		left(t, d, all, "run1.pt", "run2.pt", "run3.pt", "own-old.pt")
		if free, _, _ := disk.look(""); free < 15*mib {
			t.Errorf("%d MiB are free", free/mib)
		}
	})
	t.Run("only as far as it gives room back", func(t *testing.T) {
		d, disk, all := setup(t, 7, 7)
		disk.others = 95 * mib
		d.write("own-old.pt", noise(0, 7*mib)) // somebody has the same bytes again
		d.settle("own-old.pt", 3)
		must(t, d.s.Tidy(ctx))
		left(t, d, all, "run1.pt", "run2.pt", "run3.pt", "own-old.pt", "own-new.pt")
		if d.read("own-old.pt") != string(noise(0, 7*mib)) {
			t.Error("a file of the space changed")
		}
	})
}

// Below the reserve the half of a version that nobody brings now goes before what a person deleted: it can come again.
func TestAHalfFileGivesWayFirst(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("mine.pt", noise(1, 20*mib))
	src.write("coming.pt", noise(2, 40*mib))
	d, disk := onSmallDisk(t, "lap-c", laptop, 0)
	v, at := src.settle("mine.pt", 1), start.UnixMilli()
	d.get(src, v)
	v.Version, v.DeletedAt = 2, &at
	must(t, d.s.Place(ctx, v))
	coming := src.settle("coming.pt", 1)
	if _, err := d.pull(src, coming, 5); !errors.Is(err, errCut) {
		t.Fatal(err)
	}
	disk.others = 50 * mib
	must(t, d.s.Tidy(ctx))
	if len(d.bin()) != 1 {
		t.Error("the deleted file is gone")
	}
	if free, _, _ := disk.look(""); free < 15*mib {
		t.Errorf("%d MiB are free", free/mib)
	}
	disk.others = 0
	if came, err := d.pull(src, coming, -1); err != nil || len(came) != 10 {
		t.Errorf("then it comes from its start: %v, %v", came, err)
	}
}

// A half file that is gone, with a container that was made anew or by somebody's hand, is asked for again, and its room too.
func TestTheRoomOfALostHalfFile(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("a.bin", noise(1, 60*mib))
	a := src.settle("a.bin", 1)
	d, disk := onSmallDisk(t, "mac-b", machine, 0)
	d.s.batchBytes = 8 * mib
	if _, err := d.pull(src, a, 13); !errors.Is(err, errCut) {
		t.Fatal(err)
	}
	must(t, os.RemoveAll(d.o.Folder))
	disk.others = 40 * mib // the two pieces that were not counted would fit, and not all of it
	came, err := d.pull(src, a, -1)
	wantCode(t, err, contract.CodeInsufficientStorage)
	if len(came) != 0 {
		t.Errorf("came %v of a version that does not fit", came)
	}
	disk.others = 0
	if came, err = d.pull(src, a, -1); err != nil || len(came) != 15 {
		t.Errorf("came %v, %v", came, err)
	}
	must(t, d.s.Place(ctx, a))
	disk.check(t, 0)
}

// A version counts on bytes that only the trash has, and needs room for the rest. The trash gives way for it, but not with those.
func TestTheTrashKeepsWhatAVersionCountsOn(t *testing.T) {
	src := newDevice(t, "mac-a", machine, 0)
	d, disk := onSmallDisk(t, "mac-b", machine, 0)
	at := start.UnixMilli()
	for i, p := range []string{"old.pt", "older.pt"} {
		src.write(p, noise(uint64(i), 20*mib))
		v := src.settle(p, 1)
		d.get(src, v)
		v.Version, v.DeletedAt = 2, &at
		must(t, d.s.Place(ctx, v))
	}
	src.write("runs/again.pt", noise(0, 20*mib)) // as old.pt
	src.write("runs/new.pt", noise(9, 50*mib))   // 45 MiB are free above the reserve
	set := src.settle("runs", 1, "runs/again.pt", "runs/new.pt")
	came, err := d.pull(src, set, -1)
	if err != nil || len(came) != 13 {
		t.Fatalf("came %v, %v; want the 13 pieces of new.pt", came, err)
	}
	must(t, d.s.Place(ctx, set))
	disk.check(t, 0)
	if d.read("runs/again.pt") != src.read("runs/again.pt") {
		t.Error("again.pt has other bytes")
	}
}

// A version that never comes holds the room of the others for a day, and has to ask again after that.
func TestAPromiseForNothing(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("a.bin", noise(1, 50*mib))
	src.write("b.bin", noise(2, 50*mib))
	a, b := src.settle("a.bin", 1), src.settle("b.bin", 1)
	d, disk := onSmallDisk(t, "mac-b", machine, 0)
	if _, err := d.pull(src, a, 0); !errors.Is(err, errCut) {
		t.Fatal(err)
	}
	d.clock.Advance(23 * time.Hour)
	_, err := d.pull(src, b, -1)
	wantCode(t, err, contract.CodeInsufficientStorage)
	d.clock.Advance(2 * time.Hour)
	d.get(src, b)
	_, err = d.pull(src, a, -1)
	wantCode(t, err, contract.CodeInsufficientStorage)
	disk.check(t, 0)
}

// Where a disk can have so many files and no more (ext4), a version of small ones leaves the reserve of them too: without any left
// git and the agent stop as on a full disk.
func TestTheNumberOfFiles(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	var files []string
	for i := range 30 {
		files = append(files, fmt.Sprintf("data/%02d", i))
		src.write(files[i], []byte(fmt.Sprint(i)))
	}
	set := src.settle("data", 1, files...)
	for _, c := range []struct {
		by   keeping
		free int64
		ok   bool
	}{{byLink, 44, false}, {byLink, 45, true}, {byClone, 74, false}, {byClone, 75, true}} { // of 100, and a clone is a second file
		if c.by == byClone && !clones(t) {
			continue
		}
		d := newDevice(t, "mac-b", machine, c.by)
		d.s.inodes = func(string) (int64, int64, error) { return c.free, 100, nil }
		came, err := d.pull(src, set, -1)
		if c.ok {
			must(t, err)
			continue
		}
		wantCode(t, err, contract.CodeInsufficientStorage)
		if len(came) != 0 {
			t.Errorf("came %v", came)
		}
	}
	d := newDevice(t, "mac-b", machine, byLink)
	many := set
	many.Files = 5 << 32
	_, err := d.s.Sink(ctx, contract.DataTransfer{Set: many})
	if _, total, ierr := inodes(d.root); ierr == nil && total > 0 && total < many.Files {
		wantCode(t, err, contract.CodeInsufficientStorage)
	}
}

// On a disk without holes (exFAT, HFS+) a file grows with its pieces: it does not take the room of all of them with the first, and
// its zeros take room like other bytes.
func TestADiskWithoutHoles(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("a.bin", noise(1, 41*mib))
	a := src.settle("a.bin", 1)
	d := newDevice(t, "lap-c", laptop, byMove)
	disk := &smallDisk{d: d, least: small}
	d.o.Disk = disk.look
	restart := func() {
		must(t, d.s.Close())
		d.start()
		d.s.solid, d.s.batchBytes = true, 4*mib
		d.s.folders = map[string]*folder{} // so that the disk is looked at again
	}
	restart()
	half := func() int64 {
		t.Helper()
		files, _ := filepath.Glob(filepath.Join(d.o.Folder, d.id, "partial", "*", "*"))
		if len(files) != 1 {
			t.Fatalf("on its way: %v", files)
		}
		st, err := lstat(files[0])
		must(t, err)
		return st.size
	}
	if _, err := d.pull(src, a, 3); !errors.Is(err, errCut) || half() != 12*mib {
		t.Fatalf("%v, and the file has %d MiB", err, half()/mib)
	}
	restart()
	if came, err := d.pull(src, a, 2); !errors.Is(err, errCut) || len(came) != 2 || came[0] != 3 || half() != 20*mib {
		t.Fatalf("came %v, %v, and the file has %d MiB", came, err, half()/mib)
	}
	disk.others = 100*mib - 15*mib - 41*mib - 4096*2 // it fits to the byte, its half counted once
	if came, err := d.pull(src, a, -1); err != nil || len(came) != 6 {
		t.Fatalf("came %v, %v", came, err)
	}
	must(t, d.s.Place(ctx, a))
	disk.check(t, 0)

	disk.others = 20 * mib // 24 MiB are left above the reserve
	holes := src.sparse("holes.bin", 40*mib, 9)
	came, err := d.pull(src, holes, -1)
	wantCode(t, err, contract.CodeInsufficientStorage)
	if len(came) != 0 {
		t.Errorf("came %v", came)
	}
	disk.others = 0
	if came, err := d.pull(src, holes, -1); err != nil || len(came) != 1 {
		t.Fatalf("came %v, %v", came, err)
	}
	must(t, d.s.Place(ctx, holes))
	if d.read("holes.bin") != src.read("holes.bin") {
		t.Error("holes.bin has other bytes")
	}
	disk.check(t, 0)
}

// A clone takes the room of its file again once a program writes over that one in place. So there is none where that room is not
// free above the reserve, and one that is there goes when the disk fills up. What is in the trash alone stays as long as it can.
func TestNoCloneWithoutItsRoom(t *testing.T) {
	if !clones(t) {
		t.Skip("this disk has no clones")
	}
	d, disk := onSmallDisk(t, "lap-c", laptop, byClone)
	d.write("big.db", noise(1, 40*mib))
	d.write("small.pt", noise(2, 2*mib))
	disk.others = 10 * mib // 33 MiB are free above the reserve
	d.settle("big.db", 1)
	d.settle("small.pt", 1)
	if got := d.kept(); !slices.Equal(got, []string{d.contentOf(d.rec.sets["small.pt"], ".")}) {
		t.Errorf("kept: %v", got)
	}
	disk.others = 0
	d.settle("big.db", 1)
	if len(d.kept()) != 2 {
		t.Error("with room there is no clone")
	}
	disk.others = 10 * mib
	must(t, d.s.Tidy(ctx))
	if len(d.kept()) != 1 {
		t.Error("the clone stays without its room")
	}
	disk.others = 0
	was := d.settle("big.db", 1)
	must(t, os.Remove(d.abs("big.db")))
	d.gone(was)
	disk.others = 10 * mib
	must(t, d.s.Tidy(ctx))
	if _, err := d.restore("big.db", 1); err != nil {
		t.Errorf("the one in the trash: %v", err)
	}
}

// The clones count together: a program that writes over every file, in place or as a new one, never meets a disk that Lunafold's
// copies filled (data.md §5.2). The version before stays as far as there is room for it.
func TestTheClonesCountTogether(t *testing.T) {
	if !clones(t) {
		t.Skip("this disk has no clones")
	}
	const n = 12
	name := func(i int) string { return fmt.Sprintf("runs/%02d.pt", i) }
	d, disk := onSmallDisk(t, "lap-c", laptop, byClone)
	for i := range n {
		d.write(name(i), noise(uint64(i), 4*mib))
	}
	disk.others = 7 * mib // 45 MiB are free, 30 of them above the reserve
	for i := range n {
		d.settle(name(i), 1)
	}
	must(t, d.s.Tidy(ctx))
	if got := len(d.kept()); got != 7 {
		t.Errorf("%d of the files are kept a second time", got)
	}
	for i := range n / 2 {
		if i%2 == 0 {
			d.write(name(i), noise(uint64(100+i), 4*mib))
		} else {
			must(t, os.Remove(d.abs(name(i))))
			d.write(name(i), noise(uint64(100+i), 4*mib))
		}
	}
	must(t, d.s.Tidy(ctx)) // 21 MiB are free now
	if got := len(d.kept()); got != 7 {
		t.Errorf("%d are kept: the versions before are lost, or the disk is too full", got)
	}
	for i := n / 2; i < n; i++ {
		d.write(name(i), noise(uint64(100+i), 4*mib))
	}
	disk.check(t, 0)

	// The disk fills up for another reason: the biggest go first, and only as many as have to.
	d, disk = onSmallDisk(t, "lap-d", laptop, byClone)
	for i, size := range []int{2, 3, 10, 5} {
		d.write(name(i), noise(uint64(i), size*mib))
		d.settle(name(i), 1)
	}
	disk.others = 53 * mib // 12 MiB are left above the reserve
	must(t, d.s.Tidy(ctx))
	want := []string{d.contentOf(d.rec.sets[name(0)], "."), d.contentOf(d.rec.sets[name(1)], "."), d.contentOf(d.rec.sets[name(3)], ".")}
	slices.Sort(want)
	if got := d.kept(); !slices.Equal(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
}

const time26h = 26 * 3600 * 1e9

// Without clones, bytes that two files need are copied, and the copy counts too.
func TestACopyCountsToo(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("data/one", noise(1, 45*mib))
	src.write("data/two", noise(1, 45*mib))
	set := src.settle("data", 1, "data/one", "data/two")
	d, disk := onSmallDisk(t, "mac-b", machine, byLink)
	_, err := d.pull(src, set, -1) // the copy is counted before the first piece
	wantCode(t, err, contract.CodeInsufficientStorage)
	if len(d.tree()) != 1 {
		t.Errorf("the space has %v", d.tree())
	}
	disk.check(t, 0)
}
