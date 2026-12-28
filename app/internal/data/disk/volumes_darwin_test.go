//go:build darwin

package disk

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/diskimage"
)

// volume mounts a small disk of its own, as an external drive is one.
func volume(t *testing.T, fs, size string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	image, on := filepath.Join(dir, "disk.sparseimage"), filepath.Join(dir, "drive")
	must(t, os.Mkdir(on, 0o755))
	for _, args := range [][]string{
		{"create", "-quiet", "-size", size, "-type", "SPARSE", "-fs", fs, "-volname", "LFTEST", image},
		{"attach", "-quiet", "-nobrowse", "-noautoopen", "-mountpoint", on, image},
	} {
		if out, err := exec.Command("/usr/bin/hdiutil", args...).CombinedOutput(); err != nil {
			t.Skipf("no disk image here: hdiutil %s: %v %s", args[0], err, out)
		}
	}
	var st unix.Statfs_t
	if err := unix.Statfs(on, &st); err != nil || int64(st.Blocks)*int64(st.Bsize) > 1024*mib {
		t.Fatalf("%s is no small disk of its own (%v): a test that fills it would fill this computer's", on, err)
	}
	t.Cleanup(func() {
		detach := func() error { return exec.Command("/usr/bin/hdiutil", "detach", "-quiet", "-force", on).Run() }
		if err := diskimage.LetGo(on, detach); err != nil {
			t.Errorf("detaching %s: %v", on, err)
		}
	})
	return on
}

// On a drive the data folder is at its top, whatever the disk can do: APFS clones, HFS+ has links and whole seconds, exFAT has
// neither links nor modes, takes no rename that refuses to replace, and gives every empty file a new number.
func TestOnADrive(t *testing.T) {
	if testing.Short() {
		t.Skip("mounts disk images")
	}
	src := newDevice(t, "mac-b", machine, 0)
	src.write("data/a.txt", []byte("a"))
	src.write("data/b.txt", []byte("b"))
	src.write("data/big.raw", noise(1, 6*mib))
	src.write("data/twin.raw", noise(1, 6*mib))
	src.write("data/empty", nil)
	src.write("data/sub/tool", []byte("#!/bin/sh\n"))
	must(t, os.Chmod(src.abs("data/sub/tool"), 0o755))
	files := []string{"data/a.txt", "data/b.txt", "data/big.raw", "data/twin.raw", "data/empty", "data/sub/tool"}
	v1 := src.settle("data", 1, files...)
	must(t, src.s.Past(ctx, v1, false))
	src.write("data/a.txt", []byte("a2"))
	src.write("data/b.txt", []byte("b2"))
	src.write("data/new/c.raw", noise(2, 5*mib))
	v2 := src.settle("data", 2, "data/a.txt", "data/b.txt", "data/big.raw", "data/twin.raw", "data/empty", "data/new/c.raw")

	for fs, by := range map[string]keeping{"APFS": byClone, "HFS+": byLink, "ExFAT": byMove} {
		t.Run(fs, func(t *testing.T) {
			drive := volume(t, fs, "200m")
			d := newDevice(t, "lap-a", laptop, 0)
			d.root = filepath.Join(drive, "code", "proj")
			d.o.Disk = nil // the real one
			must(t, os.MkdirAll(d.root, 0o755))
			d.write("README", []byte("not data"))
			must(t, d.s.Close())
			d.start()
			d.get(src, v1)
			sp, err := d.s.space(spaceID)
			must(t, err)
			sp.Close()
			if sp.f.path != filepath.Join(drive, ".lunafold-data", "lap-a") || sp.f.by != by || !sp.f.folds {
				t.Errorf("the data folder %+v", sp.f)
			}
			if out, err := exec.Command("/usr/bin/tmutil", "isexcluded", sp.f.path).CombinedOutput(); err == nil && !strings.Contains(string(out), "[Excluded]") {
				t.Errorf("Time Machine: %s", out)
			}
			d.write("data/b.txt", []byte("made here"))
			d.get(src, v2)
			for _, p := range []string{"data/a.txt", "data/b.txt", "data/big.raw", "data/twin.raw", "data/empty", "data/new/c.raw"} {
				if d.read(p) != src.read(p) {
					t.Errorf("%s has other bytes", p)
				}
			}
			if exists(d.abs("data/sub")) || d.read("data/b"+strings.ReplaceAll(aside, "mac-b", "lap-a")+".txt") != "made here" {
				t.Errorf("the space has %v", d.tree())
			}
			moved := v2
			moved.Path, moved.Version = "datasets", 3
			must(t, d.s.Move(ctx, moved, "data"))
			if d.read("datasets/new/c.raw") != string(noise(2, 5*mib)) || exists(d.abs("data/new")) {
				t.Errorf("after the move: %v", d.tree())
			}
			r, err := d.s.Room(spaceID)
			if err != nil || r.Total < 150*mib || r.Total > 210*mib || r.Free <= 0 || r.Free >= r.Total {
				t.Errorf("room %+v, %v", r, err)
			}
			must(t, d.s.Drop(ctx, moved))
			must(t, d.s.Tidy(ctx))
			must(t, d.s.Close())
			d.start()
			must(t, d.s.Tidy(ctx))
		})
	}
}

// On a real disk that is full: what fits comes, what does not is refused before its first piece, and a disk that other programs
// fill to the last byte ends a version with the right answer and no damage.
func TestAFullDrive(t *testing.T) {
	if testing.Short() {
		t.Skip("mounts a disk image")
	}
	src := newDevice(t, "mac-b", machine, 0)
	src.write("a.bin", noise(1, 20*mib))
	src.write("b.bin", noise(2, 52*mib))
	a, b := src.settle("a.bin", 1), src.settle("b.bin", 1)
	drive := volume(t, "APFS", "80m")
	d := newDevice(t, "lap-a", laptop, 0)
	d.root, d.o.Disk = filepath.Join(drive, "proj"), nil
	must(t, os.Mkdir(d.root, 0o755))
	d.write("README", []byte("not data"))
	must(t, d.s.Close())
	d.start()
	fill, writes := filepath.Join(drive, "fill"), 0
	d.s.o.Disk = func(string) (int64, int64, error) { return 1 << 40, 1 << 40, nil } // a ledger that knows nothing
	d.s.before = func(op, _ string) error {
		if op != "write" {
			return nil
		}
		if writes++; writes == 3 {
			f, err := os.Create(fill)
			must(t, err)
			buf := noise(9, mib)
			for err == nil {
				_, err = f.Write(buf)
			}
			for err = nil; err == nil; {
				_, err = f.Write(buf[:512])
			}
			f.Close()
		}
		return nil
	}
	came, err := d.pull(src, a, -1)
	if err == nil {
		t.Skip("the image grew")
	}
	wantCode(t, err, contract.CodeInsufficientStorage)
	// APFS writes before it frees: without one free block it refuses to delete a file too, until it has cleared up.
	for try := 0; ; try++ {
		if err = os.Remove(fill); err == nil || try == 40 {
			break
		}
		_ = os.Truncate(fill, 0)
		time.Sleep(250 * time.Millisecond)
	}
	must(t, err)
	d.s.before, d.s.o.Disk = nil, nil
	rest, err := d.pull(src, a, -1)
	if err != nil || len(came) < 2 || len(came)+len(rest) < 5 {
		t.Errorf("came %v, then %v, %v", came, rest, err)
	}
	must(t, d.s.Place(ctx, a))
	if d.read("a.bin") != src.read("a.bin") {
		t.Error("a.bin has other bytes")
	}
	came, err = d.pull(src, b, -1)
	wantCode(t, err, contract.CodeInsufficientStorage)
	if len(came) != 0 {
		t.Errorf("came %v of a version that does not fit", came)
	}
	var fsStat unix.Statfs_t
	must(t, unix.Statfs(drive, &fsStat))
	if free := int64(fsStat.Bavail) * int64(fsStat.Bsize); free < int64(fsStat.Blocks)*int64(fsStat.Bsize)*15/100 {
		t.Errorf("only %d MiB are free", free/mib)
	}
}

// A file that is locked in Finder takes no new version. That is found out before the files beside it change.
func TestALockedFileInTheWay(t *testing.T) {
	src := newDevice(t, "mac-b", machine, 0)
	d := newDevice(t, "lap-a", laptop, 0)
	src.write("data/a", []byte("a"))
	src.write("data/b", []byte("b"))
	d.get(src, src.settle("data", 1, "data/a", "data/b"))
	src.write("data/a", []byte("a2"))
	for name, change := range map[string]func(){"it changes": func() { src.write("data/b", []byte("b2")) }, "it goes": func() { must(t, os.Remove(src.abs("data/b"))) }} {
		change()
		files := []string{"data/a", "data/b"}
		if !exists(src.abs("data/b")) {
			files = files[:1]
		}
		h := d.rec.sets["data"]
		v := src.settle("data", h.Version+1, files...)
		if _, err := d.pull(src, v, -1); err != nil {
			t.Fatal(err)
		}
		before := d.tree()
		must(t, unix.Chflags(d.abs("data/b"), unix.UF_IMMUTABLE))
		err := d.s.Place(ctx, v)
		must(t, unix.Chflags(d.abs("data/b"), 0))
		wantCode(t, err, contract.CodeLocked)
		diff(t, name, d.tree(), before)
		if len(d.rec.open) != 0 {
			t.Errorf("%s: a step stays open: %v", name, d.rec.open)
		}
		must(t, d.s.Place(ctx, v))
		diff(t, name, d.tree(), src.tree())
		src.write("data/a", []byte("a3"))
		src.write("data/b", []byte("b3"))
		d.get(src, src.settle("data", v.Version+1, "data/a", "data/b"))
	}
}

// A compressed file has bytes, although its disk names no data and no holes in it; and a file that is locked in Finder is kept all
// the same.
func TestCompressedAndLockedFiles(t *testing.T) {
	d := newDevice(t, "lap-a", laptop, 0)
	d.write("locked.pt", noise(1, 2*mib))
	must(t, unix.Chflags(d.abs("locked.pt"), unix.UF_IMMUTABLE))
	defer unix.Chflags(d.abs("locked.pt"), 0)
	if f, _, err := d.s.Keep(ctx, spaceID, "locked.pt"); err != nil || !onPC && !exists(d.folder().kept(f.ContentID())) {
		t.Errorf("a locked file: %v", err)
	}
	var from *os.File // of more than one piece: the App Store installs apps compressed
	apps, _ := filepath.Glob("/Applications/*.app/Contents/_CodeSignature/CodeResources")
	for _, p := range apps {
		var st unix.Stat_t
		if unix.Stat(p, &st) == nil && st.Flags&unix.UF_COMPRESSED != 0 && st.Size > 2*contract.WorkerChunkBytes {
			if from, _ = os.Open(p); from != nil {
				break
			}
		}
	}
	if from == nil {
		t.Skip("no compressed file here")
	}
	defer from.Close()
	if err := cloneFile(from, d.abs("packed.xml")); errors.Is(err, unix.EXDEV) {
		t.Skip("it is on another disk")
	} else if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(from.Name())
	must(t, err)
	f, _, err := d.s.Keep(ctx, spaceID, "packed.xml")
	must(t, err)
	for n, p := range f.Pieces {
		off := int64(n) * contract.WorkerChunkBytes
		if p.SHA256 != contract.SHA256Hex(want[off:off+p.Size]) {
			t.Errorf("piece %d was read wrong", n)
		}
	}
	if onPC {
		return
	}
	if got, err := os.ReadFile(d.folder().kept(f.ContentID())); err != nil || string(got) != string(want) {
		t.Errorf("the kept file has other bytes, %v", err)
	}
}
