package data

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// synced is a device with a file of its own and a pack, both answered.
func synced(t *testing.T, kind contract.DeviceKind) *device {
	t.Helper()
	d := newLaptop(t)
	if kind == contract.DeviceMachine {
		d = d.beside("dev_machine", kind)
	}
	d.big("data/train.bin", 3*mib)
	for _, p := range names("data/", ".txt", 11) {
		d.write(p, p)
	}
	d.sync()
	d.trash("the first versions")
	return d
}

// A computer that was removed and added again has another id in the folder that it had: what is missing there was deleted by
// nobody, and a file that changed is nobody's next version (data.md §4.3).
func TestLookOfAnotherDevice(t *testing.T) {
	d := synced(t, contract.DeviceLaptop)
	d.remove("data/train.bin")
	d.remove("data/0003.txt")
	d.id = ""
	if ok, err := d.layer.InTree(testSpace, d.identity()); !ok || err != nil {
		t.Fatalf("no id yet: %v, %v", ok, err)
	}
	d.id = "dev_again"
	if ok, err := d.layer.InTree(testSpace, d.identity()); ok || err != nil {
		t.Fatalf("another id, before a look: %v, %v", ok, err)
	}
	l := d.settled()
	d.said("another id", l, "put data 0 10", "drop data/train.bin 1")
	if ok, err := d.layer.InTree(testSpace, d.identity()); !ok || err != nil {
		t.Fatalf("after a look: %v, %v", ok, err)
	}
	d.restart()
	d.remove("data/0004.txt")
	if l := d.settled(); slices.ContainsFunc(l.Changes, func(c contract.DataChange) bool { return c.Op == contract.DataDelete }) {
		t.Errorf("it said a delete: %q", changes(l))
	}
}

func (d *device) identity() string {
	d.t.Helper()
	id, err := d.tree.Identity()
	if err != nil {
		d.t.Fatal(err)
	}
	return id
}

// later moves the time at which the disk had last changed the recorded files by ns: to later than anything on the disk now, as
// on one that went back to an older state.
func (d *device) later(ns int64) (without int) {
	d.t.Helper()
	if err := d.layer.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(testSpace)).Bucket([]byte("files"))
		return b.ForEach(func(k, v []byte) error {
			set, st, ctime, _ := unpackFile(string(k), v)
			if ctime == 0 {
				without++
				return nil
			}
			return b.Put(k, packFile(set, &st, ctime+ns))
		})
	}); err != nil {
		d.t.Fatal(err)
	}
	return without
}

// A disk that went back to an older state lacks what came to it last (state.md §9, D-712). Nobody deleted it.
func TestLookAtAnOlderStateOfTheDisk(t *testing.T) {
	const hour = int64(3600e9)
	for _, c := range []struct {
		name  string
		older bool
		do    func(d *device)
		want  []string
	}{
		{"a program deleted a file", false, func(d *device) { d.remove("data/train.bin") }, []string{"delete data/train.bin 1"}},
		{"a file is not there yet", true, func(d *device) { d.remove("data/train.bin") }, []string{"drop data/train.bin 1"}},
		{"its folder is not there yet", true, func(d *device) { d.remove("data") }, []string{"drop data 1", "drop data/train.bin 1"}},
		{"a program wrote a file", false, func(d *device) { d.write("data/train.bin", "new") }, []string{"put data/train.bin 1 1"}},
		{"a file has its older text", true, func(d *device) { d.write("data/train.bin", "old") }, []string{"put data/train.bin 0 1"}},
		{"nothing is lost", true, func(*device) {}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := synced(t, contract.DeviceLaptop)
			if c.older {
				if n := d.later(hour); n > 0 {
					t.Fatalf("%d files are recorded without the time", n)
				}
			}
			c.do(d)
			d.said("then", d.settled(), c.want...)
		})
	}
}

// A file that Lunafold placed has the time from the next look on.
func TestLookFillsTheTimeOfPlacedFiles(t *testing.T) {
	a := synced(t, contract.DeviceLaptop)
	b := a.beside("dev_other", contract.DeviceLaptop)
	set, _ := a.hub.Get(testSpace, "data/train.bin")
	b.takeManifest(a, set)
	b.look()
	b.place(set, map[string]string{".": "x"}, nil)
	if n := b.later(0); n != 1 {
		t.Fatalf("%d files without the time after placing", n)
	}
	b.look()
	if n := b.later(0); n != 0 {
		t.Errorf("%d files without the time after a look", n)
	}
	b.quiet("after that")
}

// An unlinked space leaves nothing in the records, and the folder is a new one when it is linked again.
func TestForget(t *testing.T) {
	d := synced(t, contract.DeviceLaptop)
	if err := d.layer.Begin(contract.DataStep{Op: contract.DataStepDrop, Set: contract.DataSet{SpaceID: testSpace, Path: "data/train.bin"}}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := d.layer.Forget(testSpace); err != nil {
			t.Fatal(err)
		}
	}
	for range d.layer.Held() {
		t.Error("something is still held")
	}
	if steps, err := d.layer.Steps(); err != nil || len(steps) > 0 {
		t.Errorf("open steps: %v, %v", steps, err)
	}
	d.remove("data/train.bin")
	d.restart()
	d.said("linked again", d.settled(), "put data 0 11")
}

// A program that starts again before it said a delete gets the version ordered once more: it stays deleted. A newer one comes.
func TestADeleteThatIsNotSaidYet(t *testing.T) {
	d := synced(t, contract.DeviceLaptop)
	was, ok := d.layer.Here(testSpace, "data/train.bin")
	if !ok {
		t.Fatal("it is not here")
	}
	place := func(version int64) error {
		set := was
		set.Version = version
		return d.layer.Begin(contract.DataStep{Op: contract.DataStepPlace, Set: set})
	}
	d.remove("data/train.bin")
	var gone contract.DataChange
	for _, c := range d.settled().Changes {
		if c.Path == "data/train.bin" && c.Op == contract.DataDelete {
			gone = c
		}
	}
	if gone.Base != was.Version {
		t.Fatalf("the look said %+v", gone)
	}
	d.restart()
	if err := place(was.Version); !contract.IsCode(err, contract.CodeConflict) {
		t.Fatalf("the version that is deleted here: %v", err)
	}
	if steps, err := d.layer.Steps(); err != nil || len(steps) > 0 {
		t.Fatalf("open steps: %v, %v", steps, err)
	}
	if err := place(was.Version + 1); err != nil {
		t.Errorf("a newer version: %v", err)
	}
}

// A put that met another version waits for that one. When it is deleted before it came, the file here is said as a new one: once
// the delete is followed, and else when the program starts again.
func TestAPutWhoseVersionIsGone(t *testing.T) {
	for _, followed := range []bool{true, false} {
		d := newLaptop(t)
		d.big("data/train.bin", 3*mib)
		c := d.settled().Changes[0]
		met := contract.DataSet{SpaceID: testSpace, Path: c.Path, Kind: c.Kind, Version: 1, ManifestID: "b", Size: 1, Files: 1, Origin: "dev_other", Home: "dev_other"}
		if err := d.layer.Answer(c, met); err != nil {
			t.Fatal(err)
		}
		d.quiet("while the other version is on its way")
		if followed {
			met.Version, met.DeletedAt = 2, new(int64)
			step := contract.DataStep{Op: contract.DataStepTrash, Set: met}
			if err := errors.Join(d.layer.Begin(step), d.layer.End(step, nil, nil, nil)); err != nil {
				t.Fatal(err)
			}
		} else {
			d.restart()
		}
		d.said("after it is gone", d.settled(), "put data/train.bin 0 1")
	}
}

// A big file that got the name of an ordinary one is no move: the router says invalid_state, and the file is new at that path. No
// version is placed there first, so it waits for none.
func TestAMoveOverAnOrdinaryFile(t *testing.T) {
	for _, now := range []contract.DataSet{{}, {SpaceID: testSpace, Path: "data/b.bin", Kind: contract.DataFileSet, Version: 3, DeletedAt: new(int64), Entry: new(int64)}} {
		d := synced(t, contract.DeviceLaptop)
		if err := os.Rename(d.path("data/train.bin"), d.path("data/b.bin")); err != nil {
			t.Fatal(err)
		}
		var move contract.DataChange
		for _, c := range d.settled().Changes {
			if c.Op == contract.DataMove {
				move = c
			}
		}
		if move.Path != "data/b.bin" || move.From != "data/train.bin" {
			t.Fatalf("the look said %+v", move)
		}
		if err := d.layer.Answer(move, now); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(d.settled().Changes, func(c contract.DataChange) bool {
			return c.Op == contract.DataPut && c.Path == "data/b.bin" && c.Base == 0
		}) {
			t.Errorf("after %+v nobody says the file at its new path", now)
		}
	}
}

// The file sync has a file from Release on, and the data layer says nothing of it any more.
func TestRelease(t *testing.T) {
	ctx := context.Background()
	d := synced(t, contract.DeviceLaptop)
	want := statOf(t, d.path("data/train.bin"))
	step := contract.DataStep{Op: contract.DataStepPlace, Set: contract.DataSet{SpaceID: testSpace, Path: "data/train.bin", Kind: contract.DataFileSet}}
	if err := d.layer.Begin(step); err != nil {
		t.Fatal(err)
	}
	here, _ := d.layer.Here(testSpace, "data/train.bin")
	if _, err := d.layer.Release(ctx, testSpace, "data/train.bin", here.Version); !contract.IsCode(err, contract.CodeLocked) {
		t.Fatalf("while a step has it: %v", err)
	}
	if err := d.layer.End(step, &here, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := d.layer.Release(ctx, testSpace, "data/train.bin", here.Version-1); !contract.IsCode(err, contract.CodeConflict) || got != (contract.DataStat{}) {
		t.Fatalf("with a newer version here than the one that ended: %+v, %v", got, err)
	}
	if set, ok := d.layer.Here(testSpace, "data/train.bin"); !ok || set.Version != here.Version {
		t.Fatalf("then that one is gone: %+v", set)
	}
	d.write("data/train.bin", "changed since")
	for i := range 3 {
		if got, err := d.layer.Release(ctx, testSpace, "data/train.bin", here.Version); err != nil || got != want {
			t.Fatalf("release %d: %+v, %v; want %+v", i, got, err, want)
		}
		if i == 1 {
			d.restart()
		}
	}
	if _, ok := d.layer.Here(testSpace, "data/train.bin"); ok {
		t.Error("it is still here")
	}
	if held := slices.Collect(d.layer.Held()); !slices.ContainsFunc(held, func(s contract.DataSet) bool { return s.Path == "data/train.bin" }) {
		t.Error("its bytes are not held until they are in the trash")
	}
	d.write(".gitignore", "") // so it is no data
	d.write("data/train.bin", "small")
	d.look()
	d.trash("the version that was here", "replaced data/train.bin 1")
	if held := slices.Collect(d.layer.Held()); len(held) != 1 {
		t.Errorf("held after the trash has it: %+v", held)
	}
	if got, err := d.layer.Release(ctx, testSpace, "never/there.bin", 0); err != nil || got != (contract.DataStat{}) {
		t.Errorf("a file that never was here: %+v, %v", got, err)
	}
	// Another data set at the path ends it.
	d.write(".gitignore", "data/\n")
	d.settled()
	if got, err := d.layer.Release(ctx, testSpace, "data/train.bin", 0); err != nil || got != (contract.DataStat{}) {
		t.Errorf("a new file that nobody answered for: %+v, %v", got, err)
	}
}

// A line leaves its pack with the pack's next version, which a device says at once where a file that is gone counts. Elsewhere it
// waits for another change, or for dataSettleMs when the version here is its own: nobody can get that one from it any more.
func TestReleaseALineOfAPack(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, own := range []bool{true, false} {
			d := synced(t, kind)
			if !own { // another device made it
				here, _ := d.layer.Here(testSpace, "data")
				here.Origin, here.Home = "dev_other", "dev_other"
				if err := d.layer.End(contract.DataStep{Op: contract.DataStepPlace, Set: here}, &here, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			want := statOf(t, d.path("data/0003.txt"))
			if got, err := d.layer.Release(context.Background(), testSpace, "data/0003.txt", 0); err != nil || got != want {
				t.Fatalf("%+v, %v", got, err)
			}
			d.write(".gitignore", "data/*\n!data/0003.txt\n") // what git add does here, for this test
			if _, _, ok := d.layer.Stat(testSpace, "data/0003.txt"); ok {
				t.Error("the records still have the file")
			}
			l := d.settled()
			if kind == contract.DeviceMachine && !own {
				d.said("on a machine", l)
				d.write("data/0004.txt", "changed")
				l = d.settled()
			}
			d.said("the pack without the line", l, "put data 1 10")
			d.say(l)
			if set, _ := d.hub.Get(testSpace, "data"); slices.Contains(d.lines(set), "0003.txt") {
				t.Error("the line is still there")
			}
			d.quiet("after that")
			d.restart()
			d.quiet("after a restart")
		}
	}
}

// A server made the version here of a computer's pack, and the file sync takes a file of it: the computer has dataSettleMs to say a
// version without that line. A server that stops does not wait.
func TestReleaseALineOfItsOwnVersion(t *testing.T) {
	for _, stops := range []bool{false, true} {
		d := synced(t, contract.DeviceMachine)
		here, _ := d.layer.Here(testSpace, "data")
		here.Origin = "dev_other"
		if err := d.layer.End(contract.DataStep{Op: contract.DataStepPlace, Set: here}, &here, nil, nil); err != nil {
			t.Fatal(err)
		}
		d.look()
		if _, err := d.layer.Release(context.Background(), testSpace, "data/0003.txt", 0); err != nil {
			t.Fatal(err)
		}
		d.write(".gitignore", "data/*\n!data/0003.txt\n") // what git add does here, for this test
		if stops {
			l, err := d.layer.LookAs(context.Background(), testSpace, d.tree, d.keep, How{Now: true})
			if err != nil {
				t.Fatal(err)
			}
			d.said("it stops", l, "put data 1 10")
			continue
		}
		d.said("at once", d.look())
		l := d.settled()
		d.said("later", l, "put data 1 10")
		d.say(l)
		if set, _ := d.hub.Get(testSpace, "data"); slices.Contains(d.lines(set), "0003.txt") {
			t.Error("the line is still there")
		}
		d.quiet("after that")
	}
}

// The file here is an older one of the same file: what comes takes its place, and a change of it is still nobody's next version.
func TestOlder(t *testing.T) {
	d := newLaptop(t)
	d.big("data/train.bin", 3*mib)
	c := d.settled().Changes[0]
	now := contract.DataSet{SpaceID: testSpace, Path: c.Path, Kind: c.Kind, Version: 4, ManifestID: "b", Size: 1, Files: 1, Origin: "dev_other", Home: "dev_other"}
	if err := d.layer.Older(c, now); err != nil {
		t.Fatal(err)
	}
	want := statOf(t, d.path(c.Path))
	if st, set, ok := d.layer.Stat(testSpace, c.Path); !ok || set != c.Path || st != want {
		t.Errorf("%+v of %q, %v", st, set, ok)
	}
	if h, ok := d.layer.Here(testSpace, c.Path); !ok || h.Version != 0 || h.ManifestID != c.ManifestID {
		t.Errorf("here: %+v, %v", h, ok)
	}
	d.quiet("after that")
	d.write(c.Path, "changed")
	d.said("a change of it", d.settled(), "put data/train.bin 0 1")

	// A file that changed before the answer came is not the one that was meant.
	d = newLaptop(t)
	d.big("data/train.bin", 3*mib)
	c = d.settled().Changes[0]
	d.write(c.Path, "changed")
	d.settled()
	if err := d.layer.Older(c, now); err != nil {
		t.Fatal(err)
	}
	if h, ok := d.layer.Here(testSpace, c.Path); ok {
		t.Errorf("the changed file counts as the version here: %+v", h)
	}
	d.said("it waits for the version of the others", d.look())
}

// Once data, always data: a small file at a marked entry belongs to the data layer, unless git tracks it.
func TestLookKnown(t *testing.T) {
	d := newLaptop(t)
	d.layer.o.Known = func(space, path string) bool { return space == testSpace && path == "small.txt" }
	d.write("small.txt", "x")
	d.write("other.txt", "x")
	d.said("a marked entry", d.settled(), "put small.txt 0 1")
}

// A file that was let go of is the file sync's, also while the record there still says big: the program was stopped in between, and the
// look comes before the file sync's next round. One that somebody changed since is told like any other.
func TestLookKnownAndLetGo(t *testing.T) {
	d := newLaptop(t)
	known := func(_, path string) bool { return path == "small.txt" } // nothing else makes it data
	d.layer.o.Known = known
	d.write("small.txt", "x")
	d.sync()
	here, ok := d.layer.Here(testSpace, "small.txt")
	if !ok {
		t.Fatal("no big file to let go of")
	}
	if _, err := d.layer.Release(context.Background(), testSpace, "small.txt", here.Version); err != nil {
		t.Fatal(err)
	}
	d.said("let go of", d.settled())
	d.restart()
	d.layer.o.Known = known
	d.said("let go of, and started again", d.settled())
	d.write("small.txt", "changed since")
	d.said("changed since", d.settled(), "put small.txt 0 1")
}
