package disk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const day = 24 * time.Hour

// gone is what finding a deleted data set does.
func (d *device) gone(set contract.DataSet) {
	d.t.Helper()
	must(d.t, d.s.Past(ctx, set, true))
	delete(d.rec.sets, set.Path)
	for p, f := range d.rec.files {
		if f.set == set.Path {
			delete(d.rec.files, p)
		}
	}
}

// goes takes a version away that then waits in the trash: its files are deleted here, and on a PC, which has nothing of a file that
// a program deleted, by a delete that came.
func (d *device) goes(set contract.DataSet) {
	d.t.Helper()
	if !onPC {
		must(d.t, os.RemoveAll(d.abs(set.Path)))
		d.gone(set)
		return
	}
	at := d.now()
	set.Version, set.DeletedAt = set.Version+1, &at
	must(d.t, d.s.Place(ctx, set))
}

// days lets time pass, with the hourly look of a daemon that runs.
func (d *device) days(n int) {
	d.t.Helper()
	for range n * 4 {
		d.clock.Advance(6 * time.Hour)
		must(d.t, d.s.Tidy(ctx))
	}
}

func (d *device) restore(path string, version int64) (string, error) {
	d.t.Helper()
	rows, err := d.s.Trash()
	must(d.t, err)
	for _, r := range rows {
		if r.Set.Path == path && r.Set.Version == version {
			return d.s.Restore(ctx, r.ID)
		}
	}
	return "", contract.NewError(contract.CodeNotFound, "not in the trash")
}

// A version that was replaced or deleted here, by a program or by Lunafold, comes back byte for byte for 30 days and not after.
// Without clones, one that a program wrote over in place cannot, and says so; without links either, only what Lunafold replaced.
func TestTheTrashGivesBackFor30Days(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src := newDevice(t, "lap-a", laptop, 0)
		d := newDevice(t, "mac-b", machine, by)
		old := map[string]string{}
		sets := map[string]contract.DataSet{}
		for i, p := range []string{"replaced.pt", "deleted-elsewhere.pt", "deleted.pt", "written-over.pt", "renamed-over.pt"} {
			src.write(p, noise(uint64(i), 5*mib))
			sets[p] = src.settle(p, 1)
			d.get(src, sets[p])
			old[p] = d.read(p)
		}
		d.clock.Advance(2 * day)
		src.write("replaced.pt", noise(10, 2*mib))
		d.get(src, src.settle("replaced.pt", 2))
		at := start.UnixMilli()
		v := sets["deleted-elsewhere.pt"]
		v.Version, v.DeletedAt = 2, &at
		must(t, d.s.Place(ctx, v))
		must(t, os.Remove(d.abs("deleted.pt")))
		d.gone(sets["deleted.pt"])
		f, err := os.OpenFile(d.abs("written-over.pt"), os.O_WRONLY, 0)
		must(t, err)
		_, err = f.WriteAt([]byte("in place"), 100)
		must(t, errors.Join(err, f.Close()))
		must(t, d.s.Past(ctx, sets["written-over.pt"], false))
		d.settle("written-over.pt", 2)
		d.write("tmp", noise(11, 100))
		must(t, os.Rename(d.abs("tmp"), d.abs("renamed-over.pt")))
		must(t, d.s.Past(ctx, sets["renamed-over.pt"], false))
		d.settle("renamed-over.pt", 2)

		can := map[string]bool{"replaced.pt": true, "deleted-elsewhere.pt": true, "deleted.pt": d.by != byMove, "written-over.pt": d.by == byClone, "renamed-over.pt": d.by != byMove}
		d.days(29)
		if n := len(d.bin()); n != map[keeping]int{byClone: 5, byLink: 4, byMove: 2}[d.by] {
			t.Errorf("%d versions in the trash after 29 days: %v", n, d.bin())
		}
		d.kill()
		d.start()
		for p, want := range old {
			there := d.read(p)
			at, err := d.restore(p, 1)
			if !can[p] {
				wantCode(t, err, contract.CodeNotFound)
				continue
			}
			must(t, err)
			if exp := strings.Replace(p, ".pt", " (conflict from mac-b 2026-07-02 120000).pt", 1); strings.HasPrefix(there, "(no such") == (at != p) || at != p && at != exp {
				t.Errorf("%s came back as %s, over %.20q", p, at, there)
			}
			if d.read(at) != want || at != p && d.read(p) != there {
				t.Errorf("%s came back with other bytes, or took the place of a file", at)
			}
			if st, err := os.Stat(d.abs(at)); err != nil || st.ModTime().UnixMilli() != must2(src.stat(p, sets[p])) {
				t.Errorf("%s came back with the time %v, %v", at, st.ModTime(), err)
			}
		}
		if len(d.bin()) != 0 {
			t.Errorf("what came back is in the trash: %v", d.bin())
		}

		src.write("late.pt", noise(12, 100))
		v = src.settle("late.pt", 1)
		d.get(src, v)
		v.Version, v.DeletedAt = 2, &at
		must(t, d.s.Place(ctx, v))
		d.days(29)
		if len(d.bin()) != 1 {
			t.Errorf("after 29 days: %v", d.bin())
		}
		d.days(2)
		if len(d.bin()) != 0 {
			t.Errorf("after 31 days: %v", d.bin())
		}
		if by == byClone {
			for _, p := range d.kept() {
				if p == contentIDOf(noise(12, 100)) {
					t.Error("the bytes of a version whose time is over are still there")
				}
			}
		}
	})
}

func must2(n int64, err error) int64 {
	if err != nil {
		panic(err)
	}
	return n
}

// stat is the time that a version's manifest has for its one file.
func (d *device) stat(_ string, set contract.DataSet) (ms int64, err error) {
	err = d.s.ReadManifest(set, func(f contract.DataFile) error { ms = f.MtimeMs; return nil })
	return ms, err
}

// kept are the names of the kept bytes.
func (d *device) kept() (names []string) {
	_ = filepath.WalkDir(filepath.Join(d.o.Folder, d.id, "keep"), func(p string, e os.DirEntry, _ error) error {
		if e.Type().IsRegular() {
			names = append(names, e.Name())
		}
		return nil
	})
	slices.Sort(names)
	return names
}

// A version of a pack comes back file by file: what is as it was stays, what is there under its name stays too.
func TestAPackComesBack(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	d := newDevice(t, "mac-b", machine, 0)
	v1 := mixed(src)
	d.get(src, v1)
	want := d.tree()
	must(t, os.RemoveAll(src.abs("data/sub")))
	src.write("data/a.txt", []byte("a, version 2"))
	v2 := src.settle("data", 2, "data/a.txt", "data/big.raw", "data/holes.raw", "data/empty")
	d.get(src, v2)
	if _, err := d.restore("data", 1); err != nil {
		t.Fatal(err)
	}
	want["data/a (conflict from mac-b 2026-06-01 120000).txt"] = want["data/a.txt"]
	want["data/a.txt"] = src.tree()["data/a.txt"]
	diff(t, "the space", d.tree(), want)
	_, err := d.s.Restore(ctx, "nothing")
	wantCode(t, err, contract.CodeNotFound)
}

// A checkpoint that is written again every hour costs one version more, and the one from last month stays its full time.
func TestTheGoodVersionSurvivesHourlyOnes(t *testing.T) {
	src := newDevice(t, "mac-a", machine, 0)
	d := newDevice(t, "lap-b", laptop, 0)
	src.write("last.pt", noise(0, 2*mib))
	d.get(src, src.settle("last.pt", 1))
	d.days(20)
	src.clock.Advance(20 * day)
	for hour := range 24 {
		src.write("last.pt", noise(uint64(hour+1), 2*mib))
		d.get(src, src.settle("last.pt", int64(hour+2)))
		src.clock.Advance(time.Hour)
		d.clock.Advance(time.Hour)
	}
	must(t, d.s.Tidy(ctx))
	if got := d.bin(); len(got) != 2 || got["last.pt 1"] == "" || got["last.pt 24"] == "" {
		t.Errorf("the trash has %v", got)
	}
	if n := len(d.kept()); n != 2+second() {
		t.Errorf("%d versions are kept", n)
	}
	// The home, whose own program writes them, keeps as much.
	old := src.rec.sets["last.pt"]
	for hour := range 24 {
		src.write("last.pt", noise(uint64(hour+50), 2*mib))
		must(t, src.s.Past(ctx, old, false))
		old = src.settle("last.pt", old.Version+1)
		src.clock.Advance(time.Hour)
	}
	must(t, src.s.Tidy(ctx))
	if n := len(src.kept()); n > 3 {
		t.Errorf("the home keeps %d versions", n)
	}
}

// A pack that changes every hour has no version that lived a day. A file of last month that is deleted from it waits its full time
// all the same: how long a version lived says nothing about its files.
func TestTheTrashOfABusyPack(t *testing.T) {
	notOnPC(t, "second copy of what its own programs change")
	d := newDevice(t, "lap-c", laptop, 0)
	d.write("runs/labels.csv", []byte("labels"))
	d.write("runs/log.txt", []byte("0"))
	old := d.settle("runs", 1, "runs/labels.csv", "runs/log.txt")
	d.days(32)
	hours := func(n int, files ...string) {
		for range n {
			d.clock.Advance(time.Hour)
			d.write("runs/log.txt", fmt.Append(nil, old.Version))
			must(t, d.s.Past(ctx, old, false))
			old = d.settle("runs", old.Version+1, files...)
			must(t, d.s.Tidy(ctx))
		}
	}
	hours(3, "runs/labels.csv", "runs/log.txt")
	must(t, os.Remove(d.abs("runs/labels.csv")))
	hours(48, "runs/log.txt")
	d.days(25)
	for _, r := range must2of(d.s.Trash()) {
		if _, err := d.s.Restore(ctx, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	if d.read("runs/labels.csv") != "labels" {
		t.Errorf("the deleted file is gone: %v", d.tree())
	}
	if n := len(d.bin()); n > 5 {
		t.Errorf("the trash has %d versions of one log", n)
	}
}

func must2of[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// What a person made this morning does not go for what a machine made since, and it is no machine's to give away first, also when a
// machine began the data set.
func TestWhatAPersonMadeToday(t *testing.T) {
	for _, first := range []string{"lap-a", "mac-b"} {
		t.Run("begun by "+first, func(t *testing.T) {
			lap, mac := newDevice(t, "lap-a", laptop, 0), newDevice(t, "mac-b", machine, 0)
			d, version := newDevice(t, "lap-c", laptop, 0), int64(0)
			hour := func(from *device, text string) {
				version++
				from.write("labels.pt", []byte(text))
				from.clock.Advance(time.Duration(version) * time.Hour)
				v := from.settle("labels.pt", version)
				v.Origin = first
				from.rec.sets["labels.pt"] = v
				d.clock.Advance(time.Hour)
				d.get(from, v)
			}
			if first == mac.id {
				hour(mac, "the first")
			}
			hour(lap, "a person's")
			mine := version
			for i := range 3 {
				hour(mac, fmt.Sprint("machine ", i))
			}
			rows := must2of(d.s.Trash())
			i := slices.IndexFunc(rows, func(r Trashed) bool { return r.Set.Version == mine })
			if i < 0 || rows[i].Machine {
				t.Fatalf("the trash has %+v", rows)
			}
			if p, err := d.s.Restore(ctx, rows[i].ID); err != nil || d.read(p) != "a person's" {
				t.Errorf("%s, %v", p, err)
			}
		})
	}
}

// A version in the trash is given to who asks for it, and only under the workspace that it was in.
func TestTheTrashIsOfOneWorkspace(t *testing.T) {
	d := newDevice(t, "lap-c", laptop, 0)
	d.write("a.pt", noise(1, 2*mib))
	v := d.settle("a.pt", 1)
	d.goes(v)
	spaces := append(d.o.Spaces(), contract.LocalSpace{SpaceID: "spc_other", Path: d.root})
	d.s.o.Spaces = func() []contract.LocalSpace { return spaces }
	src, err := d.s.Source(ctx, contract.DataTransfer{Set: v})
	must(t, err)
	must(t, src.Close())
	v.SpaceID = "spc_other"
	_, err = d.s.Source(ctx, contract.DataTransfer{Set: v})
	wantCode(t, err, contract.CodeNotFound)
}

// One kept file that cannot be removed does not stop the clean-up of the others, nor what comes.
func TestTheCleanUpGoesOn(t *testing.T) {
	needsBits(t)
	src := newDevice(t, "lap-a", laptop, 0)
	d := newDevice(t, "lap-c", laptop, 0)
	at := start.UnixMilli()
	for i := range 6 {
		p := fmt.Sprintf("%d.pt", i)
		src.write(p, noise(uint64(i), 2*mib))
		v := src.settle(p, 1)
		d.get(src, v)
		v.Version, v.DeletedAt = 2, &at
		must(t, d.s.Place(ctx, v))
	}
	stuck := filepath.Dir(d.folder().kept(contentIDOf(noise(3, 2*mib))))
	must(t, os.Chmod(stuck, 0o500))
	defer os.Chmod(stuck, 0o700)
	d.clock.Advance(20 * time.Hour)
	for range 31 {
		d.clock.Advance(day)
		_ = d.s.Tidy(ctx)
	}
	if err := d.s.Tidy(ctx); err == nil || len(d.kept()) != 1 {
		t.Errorf("%d files are kept, %v; want the one that stays", len(d.kept()), err)
	}
	src.write("new.pt", noise(9, 2*mib))
	d.get(src, src.settle("new.pt", 1))
	must(t, os.Chmod(stuck, 0o700))
	must(t, d.s.Tidy(ctx))
	if len(d.kept()) != second() { // of new.pt
		t.Errorf("%v are kept", d.kept())
	}
}

// What the Finder and others leave in the store is not Lunafold's: it stays, and harms nothing.
func TestOtherNamesInTheStore(t *testing.T) {
	d := newDevice(t, "lap-c", laptop, 0)
	top := d.o.Folder + "/" + d.id
	others := []string{"keep/.DS_Store", "keep/ab/.DS_Store", "keep/ab/x", "partial/.DS_Store", "partial/" + strings.Repeat("a", 32) + "x/y"}
	for _, p := range others {
		must(t, os.MkdirAll(filepath.Dir(filepath.Join(top, p)), 0o700))
		must(t, os.WriteFile(filepath.Join(top, p), []byte("x"), 0o600))
	}
	d.write("a.pt", noise(1, 2*mib))
	d.settle("a.pt", 1)
	must(t, d.s.Tidy(ctx))
	d.kill()
	d.start()
	must(t, d.s.Tidy(ctx))
	for _, p := range others {
		if !exists(filepath.Join(top, p)) {
			t.Errorf("%s is gone", p)
		}
	}
}

// A file of the version is a folder now, and a folder is a file: the files that can come back do, beside what is there.
func TestRestoreOverAFolder(t *testing.T) {
	d := newDevice(t, "lap-c", laptop, 0)
	d.write("data/a", []byte("a"))
	d.write("data/b", []byte("b"))
	d.write("data/sub/c", []byte("c"))
	v := d.settle("data", 1, "data/a", "data/b", "data/sub/c")
	d.goes(v)
	d.write("data/a/new", []byte("new"))
	d.write("data/sub", []byte("a file"))
	_, err := d.restore("data", 1)
	wantCode(t, err, contract.CodeNotFound) // sub/c has no place
	beside := "data/a" + strings.Replace(aside, "mac-b", "lap-c", 1)
	if d.read(beside) != "a" || d.read("data/b") != "b" || d.read("data/a/new") != "new" || d.read("data/sub") != "a file" {
		t.Errorf("the space has %v", d.tree())
	}
	if len(d.bin()) != 1 {
		t.Error("the rest of the version is not in the trash any more")
	}
}

// A program can hold a file that goes, and write into it later. The version in the trash never comes back with other bytes: it is
// as it was, or the answer says that it is gone.
func TestALateWriter(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src := newDevice(t, "lap-a", laptop, 0)
		src.write("a.pt", noise(1, 2*mib))
		v := src.settle("a.pt", 1)
		d := newDevice(t, "lap-c", laptop, by)
		d.get(src, v)
		f, err := openShared(d.abs("a.pt"))
		must(t, err)
		defer f.Close()
		at := start.UnixMilli()
		v.Version, v.DeletedAt = 2, &at
		must(t, d.s.Place(ctx, v))
		_, err = f.WriteAt([]byte("late"), mib)
		must(t, err)
		p, err := d.restore("a.pt", 1)
		if by == byClone {
			must(t, err)
			if d.read(p) != src.read("a.pt") {
				t.Error("it came back with other bytes")
			}
			return
		}
		wantCode(t, err, contract.CodeNotFound)
		if exists(d.abs("a.pt")) {
			t.Error("bytes of another version came back")
		}
	})
}

// A clock that jumps empties no trash and makes no old version short-lived.
func TestAClockThatJumps(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	d := newDevice(t, "lap-b", laptop, 0)
	src.write("a.pt", noise(1, 2*mib))
	v := src.settle("a.pt", 1)
	d.get(src, v)
	d.clock.Advance(10 * day)
	d.goes(v)
	for range 3 { // forward by a year and back, as when somebody sets the date
		d.clock.Advance(365 * day)
		must(t, d.s.Tidy(ctx))
		must(t, d.s.Tidy(ctx))
		d.clock.Advance(-365 * day)
		must(t, d.s.Tidy(ctx))
	}
	if len(d.bin()) != 1 {
		t.Fatal("a clock that jumped emptied the trash")
	}
	d.days(20)
	if at, err := d.restore("a.pt", 1); err != nil || d.read(at) != string(noise(1, 2*mib)) {
		t.Fatalf("%s, %v", at, err)
	}

	// Back before the version was made: how long it lived is unknown, so it is no short-lived one.
	src.clock.Advance(100 * day)
	src.write("b.pt", noise(2, 2*mib))
	d.get(src, src.settle("b.pt", 1))
	for i := range 5 {
		src.write("b.pt", noise(uint64(10+i), 2*mib))
		src.clock.Advance(-30 * day)
		d.get(src, src.settle("b.pt", int64(i+2)))
	}
	if got := d.bin(); got["b.pt 1"] == "" {
		t.Errorf("the version from before the jump is gone: %v", got)
	}
}

// A drive that is not connected is no delete: nothing is made, forgotten or counted wrong, and all goes on when it is back.
func TestADriveThatIsAway(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src := newDevice(t, "lap-a", laptop, 0)
		d := newDevice(t, "lap-b", laptop, by)
		drive := filepath.Dir(d.root) // with the data folder
		src.write("a.pt", noise(1, 9*mib))
		src.write("b.pt", noise(2, 9*mib))
		a, b := src.settle("a.pt", 1), src.settle("b.pt", 1)
		d.get(src, a)
		at := start.UnixMilli()
		dead := a
		dead.Version, dead.DeletedAt = 2, &at
		must(t, d.s.Place(ctx, dead))
		if _, err := d.pull(src, b, 2); !errors.Is(err, errCut) {
			t.Fatal(err)
		}
		before, bin := d.tree(), d.bin()

		for _, away := range []string{"gone", "an empty folder"} {
			must(t, os.Rename(drive, drive+"-away"))
			if away != "gone" {
				must(t, os.MkdirAll(d.root, 0o755)) // what is left of a mount
				d.rec.sets["c.pt"] = a
			}
			d.kill()
			d.start()
			_, err := d.pull(src, b, -1)
			wantCode(t, err, contract.CodeUnavailable)
			wantCode(t, d.s.Place(ctx, a), contract.CodeUnavailable)
			wantCode(t, d.s.Past(ctx, a, true), contract.CodeUnavailable)
			_, _, err = d.s.Keep(ctx, spaceID, "a.pt")
			wantCode(t, err, contract.CodeUnavailable)
			_, err = d.s.Room(spaceID)
			wantCode(t, err, contract.CodeUnavailable)
			_, err = d.restore("a.pt", 1)
			wantCode(t, err, contract.CodeUnavailable)
			d.days(3)
			if made, _ := filepath.Glob(filepath.Join(drive, ".*")); len(made) != 0 {
				t.Errorf("%s: %v was made where the drive was", away, made)
			}
			must(t, os.RemoveAll(drive))
			must(t, os.Rename(drive+"-away", drive))
			delete(d.rec.sets, "c.pt")
		}
		diff(t, "the space", d.tree(), before)
		diff(t, "the trash", d.bin(), bin)
		if came, err := d.pull(src, b, -1); err != nil || !slices.Equal(came, []int64{2}) {
			t.Errorf("came %v, %v", came, err)
		}
		must(t, d.s.Place(ctx, b))
		if at, err := d.restore("a.pt", 1); err != nil || d.read(at) != src.read("a.pt") || d.read("b.pt") != src.read("b.pt") {
			t.Errorf("%s, %v", at, err)
		}
	})
}

// The bytes of a version that settled and is in no record yet are safe, and those of a look that ended early go after a day.
func TestTidyLeavesWhatIsBeingKept(t *testing.T) {
	notOnPC(t, "second copy to keep")
	d := newDevice(t, "lap-a", laptop, 0)
	d.write("a.pt", noise(1, 2*mib))
	_, _, err := d.s.Keep(ctx, spaceID, "a.pt")
	must(t, err)
	must(t, d.s.Tidy(ctx))
	if len(d.kept()) != 1 {
		t.Fatal("Tidy removed what was kept a moment ago")
	}
	d.clock.Advance(25 * time.Hour)
	must(t, d.s.Tidy(ctx))
	if len(d.kept()) != 0 {
		t.Error("bytes that no version names stay")
	}
	set := d.settle("a.pt", 1)
	d.clock.Advance(25 * time.Hour)
	must(t, d.s.Tidy(ctx))
	if len(d.kept()) != 1 {
		t.Error("the version here lost its kept bytes")
	}
	must(t, d.s.Drop(ctx, set))
	if len(d.kept()) != 0 || d.read("a.pt") != gone {
		t.Error("a drop left bytes")
	}
	// A manifest goes with the last version that names it, and one that a look just saved waits for its record, a day at most.
	if left, _ := os.ReadDir(d.s.manifests); len(left) != 0 {
		t.Errorf("manifests that nothing names stay: %v", left)
	}
	d.write("b.pt", noise(2, 1000))
	f, _, err := d.s.Keep(ctx, spaceID, "b.pt")
	must(t, err)
	f.Path = "."
	m, err := d.s.SaveManifest(func(yield func(contract.DataFile, error) bool) { yield(f, nil) })
	must(t, err)
	must(t, d.s.Tidy(ctx))
	if !exists(d.s.manifest(m.ID)) {
		t.Error("the manifest of a version that is being saved is gone")
	}
	d.clock.Advance(25 * time.Hour)
	must(t, d.s.Tidy(ctx))
	if exists(d.s.manifest(m.ID)) {
		t.Error("a manifest that no version names stays")
	}
}

// A pack that changes every few minutes leaves no manifest behind for each time: one of a million files has a hundred megabytes.
func TestManifestsOfABusyPack(t *testing.T) {
	notOnPC(t, "second copy of what its own programs change")
	d := newDevice(t, "lap-a", laptop, 0)
	d.write("runs/log.txt", []byte("0"))
	d.write("runs/sample.txt", []byte("one"))
	old := d.settle("runs", 1, "runs/log.txt", "runs/sample.txt")
	for i := range int64(60) {
		d.clock.Advance(5 * time.Minute)
		d.write("runs/log.txt", fmt.Append(nil, i))
		must(t, d.s.Past(ctx, old, false))
		old = d.settle("runs", i+2, "runs/log.txt", "runs/sample.txt")
		must(t, d.s.Tidy(ctx))
	}
	if left, _ := os.ReadDir(d.s.manifests); len(left) != 2 || len(d.bin()) != 1 {
		t.Errorf("%d manifests, and the trash has %v", len(left), d.bin())
	}
}
