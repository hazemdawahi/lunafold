package disk

import (
	stdcontext "context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const aside = " (conflict from mac-b 2026-06-01 120000)"

// Each row of the table in data.md §5.4, in one version of a pack.
func TestPlaceByTheTable(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src := newDevice(t, "lap-a", laptop, 0)
		old := []string{"kept", "kept-changed", "kept-gone", "mode", "new-bytes", "new-bytes-changed", "new-bytes-gone", "goes", "goes-changed", "goes-gone", "goes-again", "sub/last"}
		for i, n := range old {
			src.write("data/"+n, noise(uint64(i), 100+i))
		}
		v1 := src.settle("data", 1, paths("data/", old)...)
		d := newDevice(t, "mac-b", machine, by)
		d.get(src, v1)
		diff(t, "the first copy", d.tree(), src.tree())
		if d.asked != 0 {
			t.Error("the first copy asked who uses it")
		}

		// The next version.
		must(t, os.Chmod(src.abs("data/mode"), 0o755))
		for i, n := range []string{"new-bytes", "new-bytes-changed", "new-bytes-gone", "new", "new-there", "new-there-same", "dir/new"} {
			src.write("data/"+n, noise(uint64(100+i), 200+i))
		}
		next := []string{"kept", "kept-changed", "kept-gone", "mode", "new-bytes", "new-bytes-changed", "new-bytes-gone", "new", "new-there", "new-there-same", "dir/new"}
		v2 := src.settle("data", 2, paths("data/", next)...)
		// What programs did here meanwhile.
		for _, n := range []string{"kept-changed", "new-bytes-changed", "goes-changed", "new-there"} {
			d.overwrite("data/"+n, []byte("made here: "+n))
		}
		for _, n := range []string{"kept-gone", "new-bytes-gone", "goes-gone"} {
			must(t, os.Remove(d.abs("data/"+n)))
		}
		must(t, os.WriteFile(d.abs("data/new-there-same"), noise(105, 205), 0o755))
		d.touch("data/new-there-same")
		same := d.tree()["data/new-there-same"]
		d.write("data/goes-again", []byte(d.read("data/goes-again"))) // as the file sync does with a file that is data no more
		d.get(src, v2)

		want := src.tree()
		for p := range want {
			if strings.HasPrefix(p, "data/goes") || p == "data/sub/" || p == "data/sub/last" {
				delete(want, p)
			}
		}
		here := func(n string) string { return contract.SHA256Hex([]byte("made here: " + n))[:8] + " false " }
		got := d.tree()
		want["data/goes-again"] = got["data/goes-again"]
		if !strings.HasPrefix(got["data/goes-again"], contract.SHA256Hex(noise(10, 110))[:8]) {
			t.Errorf("a file that was written anew: %q", got["data/goes-again"])
		}
		for _, n := range []string{"kept-changed", "goes-changed"} { // a change made here stays
			if !strings.HasPrefix(got["data/"+n], here(n)) {
				t.Errorf("%s: %s", n, got["data/"+n])
			}
			want["data/"+n] = got["data/"+n]
		}
		for _, n := range []string{"new-bytes-changed", "new-there"} { // and one that is in the way is beside
			if !strings.HasPrefix(got["data/"+n+aside], here(n)) {
				t.Errorf("%s: %s", n, got["data/"+n+aside])
			}
			want["data/"+n+aside] = got["data/"+n+aside]
			if c := d.rec.copies["data/"+n+aside]; c != (contract.ConflictOf{Path: "data/" + n, DeviceName: "mac-b", At: start.UnixMilli()}) {
				t.Errorf("the conflict copy of %s: %+v", n, c)
			}
		}
		want["data/new-there-same"] = strings.Replace(same, "true", "false", 1) // its time stays, its mode is the version's
		diff(t, "the space", got, want)
		if len(d.rec.copies) != 2 || len(d.rec.open) != 0 {
			t.Errorf("copies %v, open steps %v", d.rec.copies, d.rec.open)
		}
		if set, _ := d.rec.Here(spaceID, "data"); set != v2 {
			t.Errorf("the records have %+v", set)
		}
		// The records have what was placed or left. So the next look finds what programs changed.
		changed := map[string]bool{"data/kept-changed": true, "data/goes-changed": true, "data/goes-again": true}
		for p, f := range d.rec.files {
			st, err := os.Stat(d.abs(p))
			if as := err == nil && st.Size() == f.st.Size && st.ModTime().UnixNano() == f.st.MtimeNs; as == changed[p] {
				t.Errorf("the record of %s: %+v, the file %v", p, f.st, err)
			}
			if !slices.Contains(paths("data/", next), p) && p != "data/goes-changed" && p != "data/goes-again" {
				t.Errorf("the records have %s", p)
			}
		}
		diff(t, "the trash", d.bin(), map[string]string{"data 1": v1.ManifestID + " deleted=false"})
	})
}

func paths(dir string, names []string) (out []string) {
	for _, n := range names {
		out = append(out, dir+n)
	}
	return out
}

// Where a delete counts, a file that is missing is not put back.
func TestPlacePutsNothingBackWhereADeleteCounts(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("data/a", []byte("a"))
	src.write("data/b", []byte("b"))
	v1 := src.settle("data", 1, "data/a", "data/b")
	d := newDevice(t, "lap-c", laptop, 0)
	d.get(src, v1)
	must(t, os.Remove(d.abs("data/a")))
	src.write("data/b", []byte("b2"))
	d.get(src, src.settle("data", 2, "data/a", "data/b"))
	if d.read("data/b") != "b2" || d.read("data/a") != gone {
		t.Errorf("a is %q, b is %q", d.read("data/a"), d.read("data/b"))
	}
}

// A folder that is not there appears in one rename, whatever is in it, and data sets that belong together appear together,
// when all are whole.
func TestADatasetAppearsWhole(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("in/data/train.bin", noise(1, 2*mib))
	src.write("in/data/val.bin", noise(2, 2*mib))
	names := []string{}
	for i := range 40 {
		names = append(names, fmt.Sprintf("in/data/labels/%02d/x.txt", i))
		src.write(names[i], []byte(fmt.Sprint(i)))
	}
	sets := []contract.DataSet{src.settle("in/data/train.bin", 1), src.settle("in/data/val.bin", 1), src.settle("in/data", 1, names...)}
	d := newDevice(t, "mac-b", machine, 0)
	var ops []string
	d.s.before = func(op, what string) error {
		if op == "rename" || op == "begin" || op == "end" {
			ops = append(ops, op+" "+what)
		}
		return nil
	}
	for i, set := range sets {
		wantCode(t, d.s.Place(ctx, sets...), []contract.ErrorCode{contract.CodeNotFound, contract.CodeInvalidState}[min(i, 1)*0])
		if _, err := d.pull(src, set, -1); err != nil {
			t.Fatal(err)
		}
	}
	if len(ops) != 0 || len(d.tree()) != 1 {
		t.Fatalf("something of the dataset appeared: %v, %v", ops, d.tree())
	}
	must(t, d.s.Place(ctx, sets...))
	// The records hold all three steps in one change, or none: after a crash between two of them a part of the dataset would come.
	want := []string{"begin in/data", "rename in", "end in/data", "end in/data/train.bin", "end in/data/val.bin"}
	if !slices.Equal(ops, want) {
		t.Errorf("done: %q", ops)
	}
	diff(t, "the space", d.tree(), src.tree())
}

// One path can be in a pack and a data set of its own (data.md §2.3). The file's own one counts. The device that made the pack's
// file keeps it beside the other; every other device only has a copy of it.
func TestAFileInAPackAndAlone(t *testing.T) {
	src, other := newDevice(t, "lap-a", laptop, 0), newDevice(t, "lap-c", laptop, 0)
	src.write("data/x.txt", []byte("of a"))
	src.write("data/y.txt", []byte("y"))
	other.write("data/x.txt", []byte("of c"))
	pack, alone := src.settle("data", 1, "data/x.txt", "data/y.txt"), other.settle("data/x.txt", 1)

	other.get(src, pack)
	if x, y := other.read("data/x.txt"), other.read("data/y.txt"); x != "of c" || y != "y" {
		t.Errorf("beside the pack: x is %q, y is %q", x, y)
	}
	later := newDevice(t, "mac-b", machine, 0)
	later.get(src, pack)
	giver := src
	if onPC { // where a file is there once: src cannot give the pack any more when the other file took the place of its x
		giver = newDevice(t, "mac-d", machine, 0)
		giver.get(src, pack)
	}
	for _, d := range []*device{later, src} {
		d.get(other, alone)
		copies := map[*device]int{src: 1}[d]
		if x := d.read("data/x.txt"); x != "of c" || len(d.tree()) != 4+copies || len(d.rec.copies) != copies { // with README and data/
			t.Errorf("%s: x is %q among %v, copies %v", d.id, x, d.tree(), d.rec.copies)
		}
	}
	if x := src.read("data/x (conflict from lap-a 2026-06-01 120000).txt"); x != "of a" {
		t.Errorf("beside it is %q", x)
	}

	// Both come to a device at once, as for a folder that appears whole.
	last := newDevice(t, "mac-b", machine, 0)
	if onPC {
		_, err := last.pull(src, pack, -1)
		wantCode(t, err, contract.CodeConflict)
	}
	for from, set := range map[*device]contract.DataSet{giver: pack, other: alone} {
		if _, err := last.pull(from, set, -1); err != nil {
			t.Fatal(err)
		}
	}
	must(t, last.s.Place(ctx, pack, alone))
	if x := last.read("data/x.txt"); x != "of c" || len(last.tree()) != 4 || last.rec.files["data/x.txt"].set != "data/x.txt" {
		t.Errorf("at once: x is %q among %v", x, last.tree())
	}
}

// update is a step with something of everything: files that come, go, change, are in the way and leave the pack for a data set of
// their own. It returns the version before, a device that still has it, and the versions to place.
func update(src *device) (was *device, before contract.DataSet, sets []contract.DataSet) {
	for i, n := range []string{"a", "b", "c", "grows", "sub/x", "sub/y"} {
		src.write("data/"+n, noise(uint64(i), 50+i))
	}
	before = src.settle("data", 1, "data/a", "data/b", "data/c", "data/grows", "data/sub/x", "data/sub/y")
	was = newDevice(src.t, "lap-w", laptop, 0)
	was.get(src, before)
	src.write("data/a", noise(20, 70))
	src.write("data/grows", noise(21, 2*mib))
	src.write("data/new/z", noise(22, 80))
	src.write("data/there", noise(23, 90))
	src.write("data/twin", noise(23, 90))
	must(src.t, os.RemoveAll(src.abs("data/sub")))
	return was, before, []contract.DataSet{src.settle("data/grows", 1), src.settle("data", 2, "data/a", "data/b", "data/c", "data/new/z", "data/there", "data/twin")}
}

// Stopped at each of its changes and run again, a transfer with its step ends in the same space, records and trash.
func TestACrashAtEveryChangeEndsTheSame(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src := newDevice(t, "lap-a", laptop, 0)
		was, before, sets := update(src)
		run := func(t *testing.T, stop int) (d *device, at string, changes int) {
			d = newDevice(t, "mac-b", machine, by)
			d.get(was, before)
			d.overwrite("data/there", []byte("made here"))
			d.overwrite("data/c", []byte("made here"))
			d.s.before = func(op, what string) error {
				if changes++; stop == 0 || changes < stop {
					return nil
				}
				if changes == stop {
					at = op + " " + what
				}
				return errKilled
			}
			for _, set := range sets {
				_, _ = d.pull(src, set, -1)
			}
			if err := d.s.Place(ctx, sets...); stop == 0 {
				must(t, err)
				return d, at, changes
			}
			d.kill()
			if v, _ := d.rec.Here(spaceID, "data"); v.Version == 1 && len(d.rec.open) == 0 && d.read("data/there") != "made here" {
				t.Errorf("stopped at %q: the space changed and the records do not know", at)
			}
			d.start()
			if len(d.rec.open) != 0 {
				t.Errorf("stopped at %q: steps stay open: %v", at, d.rec.open)
			}
			for _, set := range sets {
				if h, ok := d.rec.Here(spaceID, set.Path); !ok || h != set {
					d.get(src, set)
				}
			}
			return d, at, changes
		}
		whole, _, changes := run(t, 0)
		if changes < 25 {
			t.Fatalf("only %d changes", changes)
		}
		tree, known, bin := whole.tree(), whole.known(), whole.bin()
		for stop := 1; stop <= changes; stop++ {
			t.Run(fmt.Sprint(stop), func(t *testing.T) {
				t.Parallel()
				d, at, _ := run(t, stop)
				diff(t, "stopped at "+at+", the space", d.tree(), tree)
				diff(t, "stopped at "+at+", the records", d.known(), known)
				diff(t, "stopped at "+at+", the trash", d.bin(), bin)
				if left, _ := filepath.Glob(filepath.Join(d.o.Folder, d.id, "partial", "place-*")); len(left) != 0 {
					t.Errorf("stopped at %q: %v stays", at, left)
				}
			})
		}
	})
}

// A delete that counts everywhere, a move and a drop, each stopped at every change.
func TestDeleteMoveAndDrop(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	v := mixed(src)
	at := v
	at.Path = "datasets/one"
	src.rec.sets[at.Path] = at
	must(t, os.CopyFS(src.abs(at.Path), os.DirFS(src.abs("data")))) // a source without a second copy reads what is in place
	eachMode(t, func(t *testing.T, by keeping) {
		type result struct {
			tree, known, bin map[string]string
		}
		deleted := start.UnixMilli()
		for name, step := range map[string]func(d *device, v contract.DataSet) error{
			"delete": func(d *device, v contract.DataSet) error {
				v.Version, v.DeletedAt = 2, &deleted
				return d.s.Place(ctx, v)
			},
			"move": func(d *device, v contract.DataSet) error {
				v.Version, v.Path = 2, "datasets/one"
				err := d.s.Move(ctx, v, "data")
				if by != byClone && contract.IsCode(err, contract.CodeInvalidState) {
					// The bytes of the file that was changed in place are in no other file: they come again, and only they.
					came, perr := d.pull(src, v, -1)
					if perr != nil && !errors.Is(perr, errKilled) || by == byLink && len(came) > 2 {
						t.Errorf("came %v, %v", came, perr)
					}
					err = d.s.Move(ctx, v, "data")
				}
				return err
			},
			"drop": func(d *device, v contract.DataSet) error { return d.s.Drop(ctx, v) },
		} {
			run := func(t *testing.T, stop int) (r result, at string, changes int) {
				d := newDevice(t, "mac-b", machine, by)
				d.get(src, v)
				d.overwrite("data/a.txt", []byte("changed here"))
				must(t, os.MkdirAll(d.abs("datasets/one/sub"), 0o755))
				d.overwrite("datasets/one/sub/tool", []byte("in the way"))
				must(t, os.Remove(d.abs("data/sub/twin")))
				d.s.before = func(op, what string) error {
					if changes++; changes == stop {
						at = op + " " + what
					}
					if stop > 0 && changes >= stop {
						return errKilled
					}
					return nil
				}
				if err := step(d, v); stop == 0 {
					must(t, err)
				}
				if stop > 0 {
					d.kill()
					d.start()
					if h, ok := d.rec.Here(spaceID, "data"); ok { // it was not begun
						must(t, step(d, h))
					}
				}
				must(t, d.s.Tidy(ctx))
				r = result{d.tree(), d.known(), d.bin()}
				if r.tree["data/a.txt"] == "" {
					t.Errorf("%s: the file that was changed here is gone", name)
				}
				if name == "drop" || name == "move" {
					if len(r.bin) != 0 {
						t.Errorf("%s: in the trash: %v", name, r.bin)
					}
				}
				kept := 0
				_ = filepath.WalkDir(d.o.Folder, func(p string, e os.DirEntry, _ error) error {
					if e.Type().IsRegular() {
						kept++
					}
					return nil
				})
				if name == "drop" && kept != 0 {
					t.Errorf("a drop at %q left %d kept files", at, kept)
				}
				return r, at, changes
			}
			want, _, changes := run(t, 0)
			switch name {
			case "delete", "drop":
				if len(want.known) != 0 || len(want.tree) != 7 {
					t.Errorf("%s: the space %v, the records %v", name, want.tree, want.known)
				}
			case "move":
				if want.tree["datasets/one/big.raw"] == "" || want.tree["datasets/one/sub/tool"] == want.tree["datasets/one/sub/tool"+aside] || want.known["set datasets/one"] == "" {
					t.Errorf("move: the space %v, the records %v", want.tree, want.known)
				}
			}
			for stop := 1; stop <= changes; stop++ {
				t.Run(fmt.Sprint(name, stop), func(t *testing.T) {
					t.Parallel()
					got, at, _ := run(t, stop)
					diff(t, name+" stopped at "+at+", the space", got.tree, want.tree)
					diff(t, name+" stopped at "+at+", the records", got.known, want.known)
					diff(t, name+" stopped at "+at+", the trash", got.bin, want.bin)
				})
			}
		}
	})
}

// A copy that is in use changes in no way, also when nobody knows. On a machine a program in the project is enough; on a laptop it
// has a file of the data set open.
func TestInUseNothingMoves(t *testing.T) {
	notOnPC(t, "list of what is open: TestAPCAsksForTheFilesThatChange has its question")
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("proj/data/a", []byte("a"))
	src.write("proj/data/big.pt", noise(1, 2*mib))
	pack, big := src.settle("proj/data", 1, "proj/data/a"), src.settle("proj/data/big.pt", 1)
	for _, kind := range []contract.DeviceKind{laptop, machine} {
		d := newDevice(t, map[contract.DeviceKind]string{laptop: "lap-c", machine: "mac-b"}[kind], kind, 0)
		must(t, os.MkdirAll(d.abs("proj/.git"), 0o755))
		d.get(src, pack, big)
		root := ""
		use := d.o.Use
		d.s.o.Use = func(c stdcontext.Context, r string) ([]contract.DataOpen, error) { root = r; return use(c, r) }
		next, gone := big, start.UnixMilli()
		next.Version, next.DeletedAt = 2, &gone
		moved := big
		moved.Version, moved.Path = 2, "proj/data/other.pt"
		for _, c := range []struct {
			name   string
			open   contract.DataOpen
			err    error
			laptop bool
		}{
			{"a terminal in the project", contract.DataOpen{Path: d.abs("proj"), Folder: true}, nil, false},
			{"another file of the folder", contract.DataOpen{Path: d.abs("proj/data/a")}, nil, false},
			{"a reader", contract.DataOpen{Path: d.abs("proj/data/big.pt")}, nil, true},
			{"nobody knows", contract.DataOpen{}, errors.New("permission denied"), true},
		} {
			d.open, d.nose = []contract.DataOpen{c.open}, c.err
			before, records := d.tree(), d.known()
			busy := kind == machine || c.laptop
			for what, err := range map[string]error{"delete": d.s.Place(ctx, next), "move": d.s.Move(ctx, moved, big.Path), "drop": d.s.Drop(ctx, big)} {
				if !busy {
					break
				}
				if !contract.IsCode(err, contract.CodeLocked) {
					t.Errorf("%s, %s, %s: %v", kind, c.name, what, err)
				}
			}
			if busy {
				diff(t, c.name, d.tree(), before)
				diff(t, c.name, d.known(), records)
			} else {
				d.nose = nil
				d.get(src, big)
			}
		}
		if want := map[contract.DeviceKind]string{laptop: d.abs("proj/data"), machine: d.abs("proj")}[kind]; root != want {
			t.Errorf("%s looked at %s, want %s", kind, root, want)
		}
		d.open = []contract.DataOpen{{Path: d.abs("proj"), Folder: true}, {Path: d.abs("proj/data/a")}}
		src.write("proj/data/new.pt", noise(3, 2*mib))
		d.get(src, src.settle("proj/data/new.pt", 1)) // the first copy of a file waits for nobody
	}
}

// Nothing is written through a symlink, outside the space or over something that is no file.
func TestNothingIsWrittenOutside(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("data/a", []byte("a"))
	src.write("data/sub/b", []byte("b"))
	v := src.settle("data", 1, "data/a", "data/sub/b")
	outside := t.TempDir()
	for name, c := range map[string]struct {
		prepare func(d *device)
		code    contract.ErrorCode
	}{
		"the folder is a symlink": {func(d *device) { symlink(t, outside, d.abs("data")) }, contract.CodeParentNotDir},
		"a folder in it is a symlink": {func(d *device) {
			must(t, os.Mkdir(d.abs("data"), 0o755))
			symlink(t, outside, d.abs("data/sub"))
		}, contract.CodeParentNotDir},
		"a file is a folder here": {func(d *device) { must(t, os.MkdirAll(d.abs("data/a/x"), 0o755)) }, contract.CodeConflict},
		"a file is a symlink here": {func(d *device) {
			must(t, os.Mkdir(d.abs("data"), 0o755))
			symlink(t, "/etc/passwd", d.abs("data/a"))
		}, contract.CodeConflict},
		"a folder is a file here":   {func(d *device) { d.write("data", []byte("x")) }, contract.CodeParentNotDir},
		"the space is not here now": {func(d *device) { must(t, os.Rename(d.root, d.root+"-away")) }, contract.CodeUnavailable},
	} {
		d := newDevice(t, "mac-b", machine, 0)
		if _, err := d.pull(src, v, -1); err != nil {
			t.Fatal(err)
		}
		c.prepare(d)
		if err := d.s.Place(ctx, v); !contract.IsCode(err, c.code) {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
		if len(d.rec.open) != 0 || len(d.rec.sets) != 0 {
			t.Errorf("%s: the records have %v", name, d.known())
		}
		if out, _ := os.ReadDir(outside); len(out) != 0 {
			t.Fatalf("%s: %v was written outside", name, out)
		}
	}
	bad := v
	bad.SpaceID = "spc_other"
	d := newDevice(t, "mac-b", machine, 0)
	wantCode(t, d.s.Place(ctx, bad), contract.CodeNotFound)
	wantCode(t, d.s.Place(ctx, v, bad), contract.CodeInvalidRequest)
}

// A file that a program writes a moment before its rename is still there afterwards, beside the new one.
func TestAFileThatChangesAtTheLastMoment(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src := newDevice(t, "lap-a", laptop, 0)
		for _, n := range []string{"a", "b", "c"} {
			src.write("data/"+n, []byte(n+"1"))
		}
		d := newDevice(t, "mac-b", machine, by)
		d.get(src, src.settle("data", 1, "data/a", "data/b", "data/c"))
		src.write("data/a", []byte("a2"))
		src.write("data/new", []byte("new2"))
		v2 := src.settle("data", 2, "data/a", "data/b", "data/new") // c goes
		if _, err := d.pull(src, v2, -1); err != nil {
			t.Fatal(err)
		}
		d.s.before = func(op, what string) error {
			switch {
			case op == "rename" && what == "data/a" || op == "out" && what == "data/a":
				d.s.before = nil
				d.write("data/a", []byte("a, here"))
			case op == "out" && what == "data/c":
				d.write("data/c", []byte("c, here"))
				d.write("data/new", []byte("new, here"))
			}
			return nil
		}
		must(t, d.s.Place(ctx, v2))
		for p, want := range map[string]string{"data/a": "a2", "data/a" + aside: "a, here", "data/b": "b1", "data/c": "c, here",
			"data/new": "new2", "data/new" + aside: "new, here"} {
			if got := d.read(p); got != want {
				t.Errorf("%s is %q, want %q", p, got, want)
			}
		}
	})
}

// On a disk that folds names two names of a version that are one there refuse it whole, a folder of another spelling too; and a
// file whose name only changed its case is renamed.
func TestNamesThatFold(t *testing.T) {
	d := newDevice(t, "lap-c", laptop, 0)
	if !exists(strings.ToUpper(d.root)) {
		t.Skip("this disk tells the names apart")
	}
	src := newDevice(t, "mac-b", machine, 0)
	// A machine's disk tells them apart; here the manifest is written by hand.
	version := func(n int64, files map[string]string) contract.DataSet {
		m, err := src.s.SaveManifest(func(yield func(contract.DataFile, error) bool) {
			for _, p := range slices.Sorted(maps.Keys(files)) {
				b := []byte(files[p])
				if !yield(contract.DataFile{Path: p, Size: int64(len(b)), MtimeMs: 1, Pieces: []contract.Chunk{{SHA256: contract.SHA256Hex(b), Size: int64(len(b))}}}, nil) {
					return
				}
			}
		})
		must(t, err)
		set := contract.DataSet{SpaceID: spaceID, Path: "data", Kind: contract.DataPack, Version: n, ManifestID: m.ID, Size: m.Size, Files: m.Files, Origin: src.id, Home: src.id, GoneIn: n}
		for _, text := range files {
			src.write("x", []byte(text))
			_, _, err := src.s.Keep(ctx, spaceID, "x")
			must(t, err)
			if onPC { // it kept nothing, and its own disk cannot have the files side by side
				must(t, os.WriteFile(src.folder().shelf(contentIDOf([]byte(text))), []byte(text), 0o600))
			}
		}
		src.rec.sets["data"] = set
		return set
	}
	// refused says why the disk cannot hold v. That is said before a byte comes, with the file, and once more at placing, since
	// programs go on in between.
	refused := func(v contract.DataSet) error {
		t.Helper()
		came, err := d.pull(src, v, -1)
		var why *contract.Error
		if !errors.As(err, &why) || len(came) != 0 || why.Details["path"] == nil {
			t.Errorf("came %v, %v; want a refusal with the file, and no byte", came, err)
		}
		d.folder().folds = false // as if the names were no trouble then
		_, err = d.pull(src, v, -1)
		must(t, err)
		d.folder().folds = true
		return d.s.Place(ctx, v)
	}
	for i, files := range []map[string]string{
		{"A.txt": "1", "a.txt": "2"},
		{"Img/1": "1", "img/2": "2"},
		{"Straße": "1", "STRASSE": "2"},
	} {
		if i == 2 && runtime.GOOS == "windows" {
			continue // NTFS compares letter by letter: these are two names there
		}
		v := version(1, files)
		if err := refused(v); !contract.IsCode(err, contract.CodeCaseConflict) || len(d.tree()) != 1 || len(d.rec.open) != 0 {
			t.Errorf("%d: %v; the space %v", i, err, d.tree())
		}
	}
	must(t, os.Mkdir(d.abs("Data"), 0o755))
	v := version(1, map[string]string{"a.txt": "1"})
	wantCode(t, refused(v), contract.CodeCaseConflict)
	must(t, os.Remove(d.abs("Data")))
	d.get(src, v)

	v = version(2, map[string]string{"A.txt": "1", "b.txt": "2"})
	d.get(src, v)
	if names, _ := os.ReadDir(d.abs("data")); len(names) != 2 || names[0].Name() != "A.txt" {
		t.Errorf("the folder has %v", names)
	}
	diff(t, "the records", d.known(), map[string]string{"set data": "2 " + v.ManifestID, "file data/A.txt": "data 1 1 false", "file data/b.txt": "data 1 1 false"})

	d.write("data/own.txt", []byte("not of the version"))
	v = version(3, map[string]string{"A.txt": "1", "b.txt": "2", "Own.txt": "3"})
	wantCode(t, refused(v), contract.CodeCaseConflict)
	if d.read("data/own.txt") != "not of the version" {
		t.Error("the file that was in the way changed")
	}
}

// data.md §3: a device takes and gives only what its own rules call data. Else a program on a machine could get a private file of a
// laptop: it takes the line out of the machine's .gitignore, makes a big file with that name, and the private one makes way for
// it under a name that no line covers. Or it puts a program where git shows nothing.
func TestAVersionIsHeldAgainstTheRulesHere(t *testing.T) {
	mac := newDevice(t, "mac-b", machine, 0)
	lap := newDevice(t, "lap-c", laptop, 0)
	lap.write(".gitignore", []byte("/customers.csv\n/private/\nnode_modules/\ndata/\n*.pt\n"))
	lap.write(".lunafoldignore", []byte("runs/secret.pt\n"))
	lap.write("customers.csv", []byte("private"))
	lap.write("private/a.txt", []byte("private"))
	before := lap.tree()
	kept := func(what string, err error) {
		t.Helper()
		var e *contract.Error
		if !errors.As(err, &e) || e.Code != contract.CodeForbidden || e.Details["rule"] != "kept_local" {
			t.Errorf("%s: %v", what, err)
		}
	}
	big := func(p string) contract.DataSet {
		must(t, os.MkdirAll(filepath.Dir(mac.abs(p)), 0o755))
		return mac.sparse(p, contract.DataMinBytes, 0)
	}
	for _, p := range []string{"customers.csv", "private/a.txt", "private/new.bin", "node_modules/eslint/bin/eslint.js", ".venv/lib/x.pth", "runs/secret.pt"} {
		_, err := lap.pull(mac, big(p), -1)
		kept(p, err)
	}
	mac.write("data/a.txt", []byte("a"))
	mac.write("data/node_modules/x.js", []byte("x"))
	_, err := lap.pull(mac, mac.settle("data", 1, "data/a.txt", "data/node_modules/x.js"), -1)
	kept("a pack with one such file", err)
	diff(t, "the laptop", lap.tree(), before)
	for _, p := range []string{"data/train.bin", "runs/best.pt", "movie.mp4"} { // and what is data comes
		if _, err := lap.pull(mac, big(p), -1); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}

	// The rule file on the disk is not the laptop's own when a machine changed it.
	lap.write(".gitignore", []byte("data/\n*.pt\n"))
	if _, err := lap.pull(mac, big("customers.csv"), -1); err != nil {
		t.Errorf("by the file on the disk it would come: %v", err)
	}
	lap.s.o.OwnRule = func(_, p string) ([]byte, bool) { return []byte("/customers.csv\n"), p == ".gitignore" }
	_, err = lap.pull(mac, big("customers.csv"), -1)
	kept("the laptop's own .gitignore", err)
	lap.s.o.OwnRule = lap.o.OwnRule

	// What the owner leaves out by now is given to nobody.
	lap.write("runs/mine.pt", noise(1, 2*mib))
	mine := lap.settle("runs/mine.pt", 1)
	if _, err := mac.pull(lap, mine, -1); err != nil {
		t.Fatal(err)
	}
	lap.write(".lunafoldignore", []byte("runs/mine.pt\n"))
	_, err = lap.s.Source(ctx, contract.DataTransfer{Set: mine})
	kept("what the owner leaves out by now", err)
}

// In git's stores a name stands for the content. Another file never takes it, and the one that is there never gets another name:
// without its pack a repository is broken.
func TestAGitObjectStaysWhatItIs(t *testing.T) {
	object := ".git/lfs/objects/4d/7a/" + strings.Repeat("4d7a", 16)
	mac := newDevice(t, "mac-b", machine, 0)
	mac.write(object, []byte("made up"))
	v := mac.settle(object, 1)
	lap := newDevice(t, "lap-c", laptop, 0)
	lap.write(object, []byte("the real one"))
	before := lap.tree()
	if _, err := lap.pull(mac, v, -1); err != nil {
		t.Fatal(err)
	}
	wantCode(t, lap.s.Place(ctx, v), contract.CodeConflict)
	diff(t, "the laptop", lap.tree(), before)
	must(t, os.Remove(lap.abs(object)))
	must(t, lap.s.Place(ctx, v))
	if lap.read(object) != "made up" {
		t.Errorf("a new object is %q", lap.read(object))
	}
}

// data.md §4.3: a pack loses files only by a version that goneIn says could take them. One of another device comes in as soon as no
// file goes for it here.
func TestAVersionThatLeavesFilesOut(t *testing.T) {
	mac := newDevice(t, "mac-b", machine, 0)
	for _, p := range []string{"runs/a", "runs/b", "runs/c"} {
		mac.write(p, []byte(p))
	}
	v1 := mac.settle("runs", 1, "runs/a", "runs/b", "runs/c")
	lap := newDevice(t, "lap-c", laptop, 0)
	lap.get(mac, v1)
	mac.write("runs/d", []byte("d"))
	v3 := mac.settle("runs", 3, "runs/a", "runs/d")
	if _, err := lap.pull(mac, v3, -1); err != nil {
		t.Fatal(err)
	}
	before := lap.tree()
	for goneIn, code := range map[int64]contract.ErrorCode{0: contract.CodeInvalidState, 1: contract.CodeInvalidState, 2: "", 3: ""} {
		v3.GoneIn = goneIn
		if code != "" {
			wantCode(t, lap.s.Place(ctx, v3), code)
			diff(t, fmt.Sprintf("goneIn %d", goneIn), lap.tree(), before)
			continue
		}
		d := newDevice(t, "lap-e", laptop, 0) // version 2, which it missed, may be the one without them
		d.get(lap, v1)
		d.get(mac, v3)
		diff(t, fmt.Sprintf("goneIn %d", goneIn), d.tree(), mac.treeOf("runs/a", "runs/d"))
		diff(t, "the trash", d.bin(), map[string]string{"runs 1": v1.ManifestID + " deleted=false"})
	}
	// The file sync has the one here by now, and somebody wrote the other one: both stay.
	v3.GoneIn = 1
	delete(lap.rec.files, "runs/b")
	lap.write("runs/c", []byte("newer"))
	must(t, lap.s.Place(ctx, v3))
	if b, c, d := lap.read("runs/b"), lap.read("runs/c"), lap.read("runs/d"); b != "runs/b" || c != "newer" || d != "d" {
		t.Errorf("there are %q, %q and %q", b, c, d)
	}
}

// treeOf is tree with only these files of data.
func (d *device) treeOf(files ...string) map[string]string {
	out := d.tree()
	maps.DeleteFunc(out, func(p, what string) bool { return p != "README" && what != "folder" && !slices.Contains(files, p) })
	return out
}

// A folder that this user may not write is found out before anything changes, and nothing stays open: a step that ended halfway
// would leave the folder between two versions.
func TestAFolderThatTakesNoChange(t *testing.T) {
	needsBits(t)
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("data/a", []byte("a"))
	src.write("data/sub/b", []byte("b"))
	d := newDevice(t, "lap-c", laptop, 0)
	v1 := src.settle("data", 1, "data/a", "data/sub/b")
	d.get(src, v1)
	src.write("data/a", []byte("a2"))
	src.write("data/sub/b", []byte("b2"))
	src.write("data/sub/deep/c", []byte("c"))
	v2 := src.settle("data", 2, "data/a", "data/sub/b", "data/sub/deep/c")
	if _, err := d.pull(src, v2, -1); err != nil {
		t.Fatal(err)
	}
	must(t, os.Chmod(d.abs("data/sub"), 0o555))
	defer os.Chmod(d.abs("data/sub"), 0o755)
	before := d.tree()
	wantCode(t, d.s.Place(ctx, v2), contract.CodeLocked)
	diff(t, "the space", d.tree(), before)
	if len(d.rec.open) != 0 {
		t.Errorf("a step stays open: %v", d.rec.open)
	}
	must(t, os.Chmod(d.abs("data/sub"), 0o755))
	must(t, d.s.Place(ctx, v2))
	diff(t, "the space", d.tree(), src.tree())
}

// A folder of small files that became one big file, and the way back: the one goes to the trash before the other comes.
func TestADataSetOfAnotherKind(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src := newDevice(t, "lap-a", laptop, 0)
		src.write("models/base/a", []byte("a"))
		src.write("models/base/sub/b", []byte("b"))
		d := newDevice(t, "mac-b", machine, by)
		v1 := src.settle("models/base", 1, "models/base/a", "models/base/sub/b")
		d.get(src, v1)
		must(t, src.s.Past(ctx, v1, true))
		must(t, os.RemoveAll(src.abs("models/base")))
		src.write("models/base", noise(1, 2*mib))
		v3 := src.settle("models/base", 3)
		wantCode(t, d.s.Place(ctx, v3), contract.CodeInvalidState) // not whole: nothing goes for it
		if d.read("models/base/a") != "a" {
			t.Fatal("the old one went before the new one was whole")
		}
		d.clock.Advance(2 * day)
		d.get(src, v3)
		diff(t, "one file", d.tree(), src.tree())
		must(t, src.s.Past(ctx, v3, true))
		must(t, os.Remove(src.abs("models/base")))
		src.write("models/base/c", []byte("c"))
		d.clock.Advance(2 * day)
		d.get(src, src.settle("models/base", 5, "models/base/c"))
		diff(t, "a folder again", d.tree(), src.tree())
		if len(d.bin()) != 2 || len(d.rec.open) != 0 {
			t.Errorf("the trash has %v, open steps %v", d.bin(), d.rec.open)
		}
	})
}

// Days can pass between a crash and the next start, and a training can run by then: a step that is done again asks too, and waits.
func TestAnOldStepWaitsForTheProgram(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("a.pt", noise(1, 2*mib))
	d := newDevice(t, "mac-b", machine, 0)
	d.get(src, src.settle("a.pt", 1))
	src.write("a.pt", noise(2, 2*mib))
	v2 := src.settle("a.pt", 2)
	if _, err := d.pull(src, v2, -1); err != nil {
		t.Fatal(err)
	}
	d.s.before = func(op, _ string) error {
		if op == map[bool]string{false: "rename", true: "out"}[onPC] { // where the old file is still in its place
			return errKilled
		}
		return nil
	}
	if err := d.s.Place(ctx, v2); err == nil {
		t.Fatal("it was not stopped")
	}
	d.kill()
	d.open = []contract.DataOpen{{Path: d.abs("a.pt")}}
	d.start()
	must(t, d.s.Tidy(ctx))
	if d.read("a.pt") != string(noise(1, 2*mib)) || len(d.rec.open) != 1 {
		t.Errorf("the file changed under the program, or the step is lost: %v", d.rec.open)
	}
	d.open = nil
	must(t, d.s.Tidy(ctx))
	if d.read("a.pt") != string(noise(2, 2*mib)) || len(d.rec.open) != 0 {
		t.Errorf("the step did not go on: %v", d.rec.open)
	}
}

// A program of a Mac writes an accent as a letter and a mark (NFD), and the kernel names its files so. The records have the space
// path (NFC).
func TestInUseWithAnAccent(t *testing.T) {
	d := newDevice(t, "lap-c", laptop, 0)
	d.write("data/mod\u00e8le.pt", noise(1, 2*mib))
	v := d.settle("data/mod\u00e8le.pt", 1)
	d.write("data/x/\u00e9.txt", []byte("x"))
	pack := d.settle("data", 1, "data/x/\u00e9.txt")
	d.open = []contract.DataOpen{{Path: d.abs("data/mode\u0300le.pt")}}
	wantCode(t, d.s.Drop(ctx, v), contract.CodeLocked)
	d.open = []contract.DataOpen{{Path: d.abs("data/mode\u0300le.pt.tmp")}}
	must(t, d.s.Drop(ctx, v))
	d.open = []contract.DataOpen{{Path: d.abs("data/x/\u00e9.txt")}}
	wantCode(t, d.s.Drop(ctx, pack), contract.CodeLocked)
}

// Where the disk has links a rename is one more name for the file: no byte is copied, so it takes no room.
func TestARenameTakesNoRoom(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("old.pt", noise(1, 60*mib))
	d, disk := onSmallDisk(t, "mac-b", machine, byLink)
	v := src.settle("old.pt", 1)
	d.get(src, v)
	moved := v
	moved.Path, moved.Version = "new.pt", 2
	must(t, d.s.Move(ctx, moved, "old.pt"))
	if d.read("new.pt") != src.read("old.pt") || exists(d.abs("old.pt")) {
		t.Errorf("the space has %v", d.tree())
	}
	disk.check(t, 0)
	if st, err := lstat(d.abs("new.pt")); err != nil || int(st.links) != 1+second() {
		t.Errorf("the file has %d names, %v; want its own and the kept one", st.links, err)
	}
}

// A move stopped halfway, and the router gave the copy at the old path a version of its own meanwhile. It stays: the step that is still
// open took it away, and the device said that it has it.
func TestAMoveWhoseCopyIsANewerOne(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("runs/a.pt", noise(1, 2*mib))
	src.write("runs/c.pt", noise(2, 2*mib))
	v1 := src.settle("runs/a.pt", 1)
	d := newDevice(t, "lap-c", laptop, 0)
	d.get(src, v1)
	moved := v1
	moved.Path, moved.Version = "runs/b.pt", 2
	d.s.before = func(op, _ string) error {
		if op == "out" {
			return errKilled
		}
		return nil
	}
	if err := d.s.Move(ctx, moved, v1.Path); !errors.Is(err, errKilled) || len(d.rec.open) != 1 {
		t.Fatalf("%v, steps %v", err, d.rec.open)
	}
	d.s.before = nil
	v3 := v1
	v3.Version = 3
	d.rec.sets[v1.Path] = v3
	want := d.read(v1.Path)
	d.get(src, src.settle("runs/c.pt", 1))
	if got := d.read(v1.Path); got != want || len(d.rec.open) != 0 || d.rec.sets[v1.Path] != v3 || d.rec.files[v1.Path].set != v1.Path {
		t.Errorf("%d bytes are there, steps %v, records %v", len(got), d.rec.open, d.known())
	}
	d.get(src, func() contract.DataSet { src.write(moved.Path, noise(1, 2*mib)); return src.settle(moved.Path, 4) }())
	if d.read(moved.Path) != want || d.read(v1.Path) != want {
		t.Errorf("both are data sets of their own: %v", d.tree())
	}
}

// The router repeats a move until this device says that it followed. The last of these words can come after a newer version has
// come to the old path, with the same bytes: that one stays (D-988).
func TestAMoveIsFollowedOnce(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src := newDevice(t, "lap-a", laptop, 0)
		src.write("old.txt", []byte("the same bytes"))
		v := src.settle("old.txt", 1)
		d := newDevice(t, "mac-b", machine, by)
		d.get(src, v)
		moved := v
		moved.Path, moved.Version = "new.txt", 2
		must(t, d.s.Move(ctx, moved, "old.txt"))
		d.get(src, src.settle("old.txt", 3))
		must(t, d.s.Move(ctx, moved, "old.txt"))
		if d.read("old.txt") != "the same bytes" || d.read("new.txt") != "the same bytes" {
			t.Errorf("the space has %v", d.tree())
		}
		if h, ok := d.rec.Here(spaceID, "old.txt"); !ok || h.Version != 3 {
			t.Errorf("the record of the old path: %+v", h)
		}
	})
}

// A pack can name files that another pack has here. That one's manifest is read once for all of them.
func TestAPackInPlaceOfAnother(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	var files []string
	for i := range 60 {
		files = append(files, fmt.Sprintf("runs/exp/%03d", i))
		src.write(files[i], []byte(fmt.Sprint("old", i)))
	}
	d := newDevice(t, "mac-b", machine, 0)
	d.get(src, src.settle("runs", 1, files...))
	for i := 0; i < len(files); i += 2 {
		src.write(files[i], []byte(fmt.Sprint("new", i)))
	}
	d.overwrite(files[2], []byte("made here"))
	inner := src.settle("runs/exp", 1, files...)
	d.get(src, inner)
	want := src.tree()
	beside := files[2] + aside
	want[beside] = d.tree()[beside]
	diff(t, "the space", d.tree(), want)
	if d.read(beside) != "made here" {
		t.Errorf("the file that a program made is %q", d.read(beside))
	}
	if _, owner, _ := d.rec.Stat(spaceID, files[0]); owner != "runs/exp" {
		t.Errorf("%s belongs to %q", files[0], owner)
	}
}

// A clone, a link and a copy have the bytes, and two files of a space never change together.
func TestTwoFilesNeverChangeTogether(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src := newDevice(t, "lap-a", laptop, 0)
		src.write("data/one", noise(1, 5*mib))
		src.write("data/two", noise(1, 5*mib))
		src.write("other.pt", noise(1, 5*mib))
		pack, other := src.settle("data", 1, "data/one", "data/two"), src.settle("other.pt", 1)
		d := newDevice(t, "mac-b", machine, by)
		d.get(src, pack)
		if d.by == byMove { // nothing of it was kept
			_, err := d.pull(src, other, -1)
			must(t, err)
			must(t, d.s.Place(ctx, other))
		} else {
			d.get(src, other)
		}
		f, err := os.OpenFile(d.abs("data/one"), os.O_WRONLY, 0)
		must(t, err)
		_, err = f.WriteAt([]byte("written in place"), 4*mib+10)
		must(t, errors.Join(err, f.Close()))
		if want := string(noise(1, 5*mib)); d.read("data/two") != want || d.read("other.pt") != want || d.read("data/one") == want {
			t.Error("a file changed with another one")
		}
		// The bytes that a program wrote into a link do not come back as the old version.
		src.write("third.pt", noise(1, 5*mib))
		third := src.settle("third.pt", 1)
		if _, err := d.pull(src, third, -1); err != nil {
			t.Fatal(err)
		}
		must(t, d.s.Place(ctx, third))
		if d.read("third.pt") != string(noise(1, 5*mib)) {
			t.Error("the third file has bytes that a program wrote into the first")
		}
	})
}

// A copy that was not kept, since the disk had no room when it was read, still follows a move: its bytes are at the old path.
func TestMoveOfACopyThatWasNotKept(t *testing.T) {
	d := newDevice(t, "lap-a", laptop, 0)
	d.s.o.Disk = func(string) (int64, int64, error) { return 1 << 30, 1 << 40, nil } // below the reserve
	d.write("data/a", []byte("text"))
	v := d.settle("data/a", 1, "data/a")
	if d.folder().by != byClone {
		t.Skip("only a clone needs room")
	}
	if exists(d.folder().kept(d.content(v))) {
		t.Fatal("it was kept")
	}
	d.s.o.Disk = d.o.Disk
	v.Path, v.Version = "data/b", 2
	must(t, d.s.Move(ctx, v, "data/a"))
	if got := d.read("data/b"); got != "text" || exists(d.abs("data/a")) {
		t.Errorf("data/b has %q, and data/a is there: %v", got, exists(d.abs("data/a")))
	}
	if h, _ := d.rec.Here(spaceID, "data/b"); h.Version != 2 || len(d.rec.open) > 0 {
		t.Errorf("here: %+v, open steps: %v", h, d.rec.open)
	}
}

// Two devices made the same file, and only one of them had enough others for a pack. The file that is a data set of its own here
// stays as it is under the pack.
func TestPlaceAPackAroundAFileOfItsOwn(t *testing.T) {
	src := newDevice(t, "mac-a", machine, 0)
	src.write("data/a", []byte("of the server"))
	src.write("data/b", []byte("b"))
	pack := src.settle("data", 1, "data/a", "data/b")
	d := newDevice(t, "lap-b", laptop, 0)
	d.write("data/a", []byte("of the laptop"))
	own := d.settle("data/a", 1, "data/a")
	d.get(src, pack)
	if got := d.read("data/a") + ", " + d.read("data/b"); got != "of the laptop, b" {
		t.Errorf("the files: %s", got)
	}
	if h, _ := d.rec.Here(spaceID, "data/a"); h != own || len(d.rec.copies) > 0 {
		t.Errorf("here: %+v, conflict copies: %v", h, d.rec.copies)
	}
	if f := d.rec.files["data/a"]; f.set != "data/a" {
		t.Errorf("the file is in %q now", f.set)
	}
}

// The file sync has a file of a pack from Release on. A version of the pack without it takes nothing away, however small the file.
func TestPlaceAPackWithoutAFileThatWasLetGo(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	files := []string{"data/a", "data/empty", "data/goes", "data/stays"}
	for _, p := range files {
		src.write(p, []byte(p))
	}
	src.write("data/empty", nil)
	v1 := src.settle("data", 1, files...)
	d := newDevice(t, "mac-b", machine, 0)
	d.get(src, v1)
	delete(d.rec.files, "data/a")
	delete(d.rec.files, "data/empty")
	v2 := src.settle("data", 2, "data/stays")
	d.get(src, v2)
	for p, want := range map[string]bool{"data/a": true, "data/empty": true, "data/goes": false, "data/stays": true} {
		if got := exists(d.abs(p)); got != want {
			t.Errorf("%s is there: %v, want %v", p, got, want)
		}
	}
}

// What a program made up on a server before the data came: the computer's file has the name, and the server's another one. A later
// version of the same file replaces it as any other does.
func TestTheComputersFileHasTheName(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		mac, d := newDevice(t, "lap-a", laptop, 0), newDevice(t, "mac-b", machine, by)
		for _, dev := range []*device{mac, d} {
			for i, p := range []string{"data/train.bin", "data/images/1", "data/images/2"} {
				dev.write(p, []byte(fmt.Sprint(dev.id, i)))
			}
		}
		must(t, os.Remove(d.abs("data/images/2")))
		d.write("data/images/3", []byte("only here"))
		d.settle("data/train.bin", 1)
		d.settle("data/images", 1, "data/images/1", "data/images/3")
		d.get(mac, mac.settle("data/train.bin", 2))
		pack := mac.settle("data/images", 2, "data/images/1", "data/images/2")
		pack.GoneIn = 2
		d.get(mac, pack)
		for p, want := range map[string]string{"data/train.bin": "lap-a0", "data/train" + aside + ".bin": "mac-b0",
			"data/images/1": "lap-a1", "data/images/1" + aside: "mac-b1", "data/images/2": "lap-a2"} {
			if got := d.read(p); got != want {
				t.Errorf("%s: %q, want %q", p, got, want)
			}
		}

		mac.write("data/train.bin", []byte("the next one"))
		d.get(mac, mac.settle("data/train.bin", 3))
		d.write("runs/log.bin", []byte("made on the server"))
		own := d.settle("runs/log.bin", 1)
		mac.get(d, own)
		mac.write("runs/log.bin", []byte("changed on the computer"))
		next := mac.settle("runs/log.bin", 2)
		next.Origin = own.Origin
		d.get(mac, next)
		if a, b := d.read("data/train.bin"), d.read("runs/log.bin"); a != "the next one" || b != "changed on the computer" || len(d.rec.copies) != 2 {
			t.Errorf("%q, %q, copies %v", a, b, d.rec.copies)
		}
	})
}
