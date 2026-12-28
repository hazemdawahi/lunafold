package data

import (
	"bytes"
	"errors"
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
)

// stat fails unless the records say that the version here left a file of set as it is on the disk (want "same"), otherwise
// ("other"), or that no version here has it ("none").
func (d *device) stat(when, path, want, set string) {
	d.t.Helper()
	st, at, ok := d.layer.Stat(testSpace, path)
	got := "none"
	if ok {
		if got = "other"; d.exists(path) && st == statOf(d.t, d.path(path)) {
			got = "same"
		}
	}
	if got != want || at != set {
		d.t.Errorf("%s: %s is %s of %q, want %s of %q", when, path, got, at, want, set)
	}
}

func (d *device) exists(rel string) bool {
	_, gone := d.tree.Gone(rel, contract.DataStat{})
	ok, _ := d.tree.Gone(rel, contract.DataStat{})
	return gone == nil && !ok
}

// held are the versions whose bytes the device needs: path, version, number of files.
func (d *device) held() []string {
	var out []string
	for set := range d.layer.Held() {
		out = append(out, changes(Look{Changes: []contract.DataChange{{Op: "", Path: set.Path, Base: set.Version, Files: &set.Files}}})...)
	}
	slices.Sort(out)
	return out
}

func (d *device) needs(when string, want ...string) {
	d.t.Helper()
	if got := d.held(); !slices.Equal(got, want) {
		d.t.Errorf("%s: holds %q, want %q", when, got, want)
	}
}

// The disk side takes a file for the one of the version here only when it is that one. A change that settled and is not
// answered must not pass for it, or a version from another device would replace it unseen (data.md §5.4).
func TestRecordsStat(t *testing.T) {
	d := newLaptop(t)
	for _, p := range names("data/", ".txt", 11) {
		d.write(p, p)
	}
	d.settled()
	d.stat("nobody answered", "data/0001.txt", "none", "")
	d.needs("nobody answered", " data 0 11")
	d.sync()
	d.stat("answered", "data/0001.txt", "same", "data")
	d.stat("never seen", "data/x.txt", "none", "")

	d.clock.Advance(time.Hour)
	d.write("data/0001.txt", "changed")
	d.write("data/new.txt", "x")
	d.remove("data/0002.txt")
	d.big("data/0003.txt", contract.DataMinBytes)
	d.said("changed", d.settled(), "put data 1 10", "put data/0003.txt 0 1")
	check := func(when string) {
		d.t.Helper()
		d.stat(when, "data/0000.txt", "same", "data")
		d.stat(when, "data/0001.txt", "other", "data")
		d.stat(when, "data/0002.txt", "other", "data")
		d.stat(when, "data/0003.txt", "none", "") // in a data set that nobody knows
		d.stat(when, "data/new.txt", "none", "")
		d.needs(when, " data 0 10", " data 1 11", " data/0003.txt 0 1")
	}
	check("not answered")
	d.restart()
	check("after a restart")
	l := d.look()
	d.say(Look{Changes: l.Changes[1:]})
	d.stat("its own data set is known", "data/0003.txt", "same", "data/0003.txt")
	d.say(Look{Changes: l.Changes[:1]})
	for _, p := range []string{"data/0001.txt", "data/new.txt"} {
		d.stat("answered again", p, "same", "data")
	}
	d.stat("answered again", "data/0002.txt", "none", "")
	d.needs("answered again", " data 2 10", " data/0003.txt 1 1")

	d.rename("data/0003.txt", "data/moved.txt")
	d.said("moved", d.look(), "move data/moved.txt 1 1 from data/0003.txt")
	d.stat("moved", "data/0003.txt", "none", "")
	d.stat("moved", "data/moved.txt", "none", "") // the record keeper has it elsewhere
	d.needs("moved", " data 2 10", " data/moved.txt 1 1")
	d.sync()
	d.stat("the move is known", "data/moved.txt", "same", "data/moved.txt")
}

// A step on a pack leaves a file alone that has a data set of its own since, and takes one over that comes with the pack.
func TestRecordsStepBetweenDataSets(t *testing.T) {
	d := newLaptop(t)
	for _, p := range names("data/", ".txt", 11) {
		d.write(p, p)
	}
	d.write("runs/a.txt", "x")
	d.sync()
	d.clock.Advance(time.Hour)
	d.big("data/0003.txt", contract.DataMinBytes)
	d.said("it grew", d.look(), "put data 1 10", "put data/0003.txt 0 1")

	// Before anybody answers, a version of the pack comes from elsewhere, without that file.
	v2 := d.record("", "data", 1, d.id)
	v2.Version, v2.Home, v2.ManifestID = 2, "dev_server", "from elsewhere"
	d.place(v2, map[string]string{"0001.txt": "theirs"}, nil)
	if l := d.settled(); !slices.Contains(changes(l), "put data/0003.txt 0 1") || len(l.Changes) != 1 {
		t.Fatalf("said %q", changes(l))
	}
	d.stat("placed", "data/0001.txt", "same", "data")

	// A pack takes over a small file that was a data set of its own: that one ends, and the file stays.
	runs := contract.DataSet{SpaceID: testSpace, Path: "runs", Kind: contract.DataPack, Version: 1, ManifestID: "runs", Files: 1, Origin: "dev_server"}
	d.place(runs, map[string]string{"a.txt": "theirs"}, nil)
	d.stat("taken over", "runs/a.txt", "same", "runs")
	d.said("taken over", d.look(), "put data/0003.txt 0 1", "delete runs/a.txt 1")
	d.trash("taken over", "deleted runs/a.txt 1", "replaced data 1")
	d.sync()
	d.stat("taken over", "runs/a.txt", "same", "runs")
}

// data.md §4.2, §5.4: a rename that came from elsewhere takes the records along, and what a program changed meanwhile.
func TestRecordsMoveStep(t *testing.T) {
	d := newLaptop(t)
	for _, p := range names("data/", ".txt", 11) {
		d.write(p, p)
	}
	d.sync()
	d.clock.Advance(time.Hour)
	d.write("data/0001.txt", "mine")
	d.said("mine", d.look(), "put data 1 11")
	to := d.record("", "data", 1, d.id)
	to.Path, to.Version, to.Home = "dataset", 2, "dev_other"
	step := contract.DataStep{Op: contract.DataStepMove, Set: to, From: "data"}
	if err := d.layer.Begin(step); err != nil {
		t.Fatal(err)
	}
	d.rename("data", "dataset")
	d.said("a move is open", d.settled())
	if err := d.layer.End(step, &to, maps.All(map[string]contract.DataStat{}), nil); err != nil {
		t.Fatal(err)
	}
	d.stat("moved", "dataset/0000.txt", "same", "dataset")
	d.stat("moved", "dataset/0001.txt", "other", "dataset")
	d.stat("moved", "data/0000.txt", "none", "")
	d.said("moved", d.look(), "put dataset 2 11")
	d.read("moved", "dataset/0001.txt")
}

// A file whose place a folder takes is gone, and the pack that comes there waits for the answer.
func TestRecordsAnotherKind(t *testing.T) {
	d := newLaptop(t)
	d.write(".gitignore", "")
	d.big("weights", 70*mib)
	d.sync()
	d.remove("weights")
	d.write(".gitignore", "weights/\n")
	for _, p := range names("weights/", ".txt", 11) {
		d.write(p, p)
	}
	l := d.settled()
	d.said("a folder is there", l, "delete weights 1")
	d.say(l)
	d.said("the file's data set ended", d.settled(), "put weights 0 11")
	d.sync()
	if set := d.record("the pack", "weights", 3, d.id); set.Kind != contract.DataPack {
		t.Errorf("%+v", set)
	}
}

// Records of files that are lost or broken are no delete. What is there is read again and is what it was, and of what is not
// there the device says only that it has no copy.
func TestRecordsOfFilesLost(t *testing.T) {
	d := newLaptop(t)
	d.big("data/a.bin", 2*mib)
	d.big("data/b.bin", 2*mib+1)
	for _, p := range names("runs/", ".txt", 11) {
		d.write(p, p)
	}
	d.sync()
	if err := d.layer.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(testSpace)).Bucket([]byte("files"))
		return b.ForEach(func(k, _ []byte) error { return b.Put(k, []byte("of another form")) })
	}); err != nil {
		t.Fatal(err)
	}
	d.remove("data/b.bin")
	d.said("lost", d.settled(), "drop data/b.bin 1")
	if len(d.keep.reads) != 12 {
		t.Errorf("read %q", d.keep.reads)
	}
	d.trash("lost", "deleted data/b.bin 1")
	d.sync()
	d.record("lost", "data/a.bin", 1, d.id)
	d.record("lost", "data/b.bin", 1, d.id)
	d.record("lost", "runs", 1, d.id)
}

// The disk side asks whether the records are about the folder that is there now. They are, or they have nothing in it yet.
func TestRecordsInTree(t *testing.T) {
	d := newLaptop(t)
	in := func(when, tree string, want bool) {
		t.Helper()
		if got, err := d.layer.InTree(testSpace, tree); err != nil || got != want {
			t.Errorf("%s: %v, %v; want %v", when, got, err, want)
		}
	}
	in("no version yet", "one", true)
	in("no version yet", "another", true)
	d.big("data/a.bin", 2*mib)
	d.sync()
	tree, err := d.tree.Identity()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		in("the folder of the look", tree, true)
		in("another folder", "another", false)
		d.restart()
	}
	if ok, err := d.layer.InTree("spc_other", "another"); !ok || err != nil {
		t.Errorf("another workspace: %v, %v", ok, err)
	}
}

// A disk that has no id of its own can have another number after a restart. The records lie on it too, so they are still about its
// folder (state.md §9).
func TestRecordsAfterTheDiskGotAnotherNumber(t *testing.T) {
	d := newLaptop(t)
	d.big("data/a.bin", 2*mib)
	d.big("data/b.bin", 2*mib)
	d.sync()
	d.remove("data/b.bin")
	tree, err := d.tree.Identity()
	if err != nil {
		t.Fatal(err)
	}
	// Without a number in the words the volume has an id. On Windows the number is the serial number of the volume, which stays.
	if number, rest, _ := strings.Cut(tree, ":"); number != "" && runtime.GOOS != "windows" {
		_, rest, _ = strings.Cut(rest, ":")
		if err := d.layer.change(testSpace, func(r *records) error { return r.space.Put(keyTree, []byte("1:2:"+rest)) }); err != nil {
			t.Fatal(err)
		}
	}
	d.restart()
	if ok, err := d.layer.InTree(testSpace, tree); err != nil || !ok {
		t.Errorf("the records are about another folder: %v", err)
	}
	d.said("after the restart", d.settled(), "delete data/b.bin 1")
}

// Two processes never use the records at once. Steps that belong together begin in one change, or a crash between them would show a
// part of a dataset, and Steps are in one order.
func TestRecordsOneProcess(t *testing.T) {
	d := newLaptop(t)
	if l, err := Open(d.layer.o); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("%v, %v", l, err)
	}
	step := func(p string) contract.DataStep {
		return contract.DataStep{Op: contract.DataStepTrash, Set: contract.DataSet{SpaceID: testSpace, Path: p}}
	}
	writes := func() int64 { s := d.layer.db.Stats(); return s.TxStats.GetWrite() }
	was := writes()
	if err := d.layer.Begin(step("b")); err != nil {
		t.Fatal(err)
	}
	one := writes() - was
	if err := d.layer.Begin(step("a"), step("c"), step("d")); err != nil {
		t.Fatal(err)
	}
	if three := writes() - was - one; three > one {
		t.Errorf("three steps took %d writes, one took %d: that is more than one change", three, one)
	}
	d.restart()
	steps, err := d.layer.Steps()
	if err != nil || len(steps) != 4 || steps[0].Set.Path != "a" || steps[3].Set.Path != "d" {
		t.Errorf("%+v, %v", steps, err)
	}
}

// The file of the records is broken: it is put aside, new ones begin, and the next look finds what is here again. One that this user may
// not open is not broken, and stays where it is.
func TestRecordsBroken(t *testing.T) {
	page := int64(os.Getpagesize())
	for name, breaks := range map[string]func(file string) error{
		"other bytes":    func(file string) error { return os.WriteFile(file, bytes.Repeat([]byte("other"), 1<<14), 0o600) },
		"cut off":        func(file string) error { return os.Truncate(file, 2*page) },
		"one page left":  func(file string) error { return os.Truncate(file, page) },
		"a line of text": func(file string) error { return os.WriteFile(file, []byte("text"), 0o600) },
		"no JSON in it": func(file string) error {
			db, err := bolt.Open(file, 0o600, nil)
			if err != nil {
				return err
			}
			return errors.Join(db.Update(func(tx *bolt.Tx) error {
				return tx.Bucket([]byte(testSpace)).Bucket([]byte("sets")).Put([]byte("data/a.bin"), []byte("{"))
			}), db.Close())
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newLaptop(t)
			d.big("data/a.bin", 2*mib)
			d.sync()
			d.close()
			file := filepath.Join(d.state, "data.db")
			if err := breaks(file); err != nil {
				t.Fatal(err)
			}
			broken, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			d.open()
			aside, err := os.ReadFile(file + ".broken")
			if runtime.GOOS == "windows" && len(aside) > len(broken) && len(bytes.Trim(aside[len(broken):], "\x00")) == 0 {
				aside = aside[:len(broken)] // bbolt makes the file larger there before it reads it
			}
			if err != nil || !bytes.Equal(aside, broken) {
				t.Errorf("the broken file is not kept: %d bytes, %v", len(aside), err)
			}
			d.said("with new records", d.settled(), "put data/a.bin 0 1")
		})
	}
	if os.Getuid() == 0 {
		return
	}
	d := newLaptop(t)
	d.close()
	file := filepath.Join(d.state, "data.db")
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	if l, err := Open(d.layer.o); !errors.Is(err, os.ErrPermission) {
		t.Errorf("%v, %v", l, err)
	}
	if _, err := os.Stat(file + ".broken"); err == nil {
		t.Error("a file that this user may not open was put aside")
	}
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	d.open()
}
