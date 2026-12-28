package disk

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/data/inuse"
)

// What only a real Windows shows: files that a program holds, its names, long paths and a second volume.

const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

func open(p string, access, share uint32) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: p, Err: err}
	}
	return os.NewFile(uintptr(h), p), nil
}

// isOpen reports whether anybody has the file at p open. A scanner lets go of it after a moment.
func isOpen(t *testing.T, p string) bool {
	t.Helper()
	for range 50 {
		f, err := open(p, windows.GENERIC_READ, 0)
		if err == nil {
			f.Close()
			return false
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}

// openShared opens a file to write it, as a program that lets others rename it meanwhile.
func openShared(p string) (*os.File, error) {
	return open(p, windows.GENERIC_READ|windows.GENERIC_WRITE, shareAll)
}

// holds are the ways a program has a file. blocks: no other file can take its place meanwhile. reads: it can be read.
var holds = []struct {
	name          string
	blocks, reads bool
	hold          func(t *testing.T, p string) (letGo func())
}{
	{"reads it as C and Python do", true, true, func(t *testing.T, p string) func() {
		return held(t, p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	}},
	{"writes it as C and Python do", true, true, func(t *testing.T, p string) func() {
		return held(t, p, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	}},
	{"has it alone", true, false, func(t *testing.T, p string) func() {
		return held(t, p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0)
	}},
	{"has it mapped", false, true, func(t *testing.T, p string) func() { // as NumPy has a dataset
		f, err := open(p, windows.GENERIC_READ, shareAll)
		must(t, err)
		defer f.Close()
		m, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READONLY, 0, 0, nil)
		must(t, err)
		defer windows.CloseHandle(m)
		view, err := windows.MapViewOfFile(m, windows.FILE_MAP_READ, 0, 0, 0)
		must(t, err)
		return func() { must(t, windows.UnmapViewOfFile(view)) }
	}},
}

func held(t *testing.T, p string, access, share uint32) func() {
	t.Helper()
	f, err := open(p, access, share)
	must(t, err)
	return func() { must(t, f.Close()) }
}

// A program has a file while a version takes its place or removes it: the version waits, nothing changes, and it goes on once the
// program lets go. The same when the program opens it a moment after the question, which "nobody asks" stands for.
func TestWindowsAFileThatAProgramHas(t *testing.T) {
	for _, h := range holds {
		for _, op := range []string{"replaced", "deleted"} {
			for _, asks := range []bool{true, false} {
				t.Run(h.name+", "+op+map[bool]string{false: ", nobody asks"}[asks], func(t *testing.T) {
					src, d := newDevice(t, "mac-b", machine, 0), newDevice(t, "lap-c", laptop, byPC)
					if asks {
						d.s.o.Use = inuse.Look(-1, -1)
					}
					names := []string{"data/a", "data/held", "data/z"}
					for i, p := range names {
						src.write(p, noise(uint64(i), 3000))
					}
					d.get(src, src.settle("data", 1, names...))
					before := d.tree()
					for i, p := range names {
						src.write(p, noise(uint64(10+i), 3000))
					}
					if op == "deleted" {
						must(t, os.Remove(src.abs("data/held")))
						names = []string{"data/a", "data/z"}
					}
					v := src.settle("data", 2, names...)
					_, err := d.pull(src, v, -1)
					must(t, err)

					letGo := h.hold(t, d.abs("data/held"))
					began := time.Now()
					err = d.s.Place(ctx, v)
					took := time.Since(began)
					letGo()
					if took > 30*time.Second {
						t.Errorf("it waited %s for the program", took)
					}
					t.Logf("STATUS %s: %v after %d ms", t.Name(), err, took.Milliseconds())
					if err == nil && !h.blocks {
						diff(t, "the space", d.tree(), src.tree())
						return
					}
					wantCode(t, err, contract.CodeLocked)
					if d.read("data/held") != string(noise(1, 3000)) {
						t.Error("the file that the program had is another one")
					}
					if asks {
						diff(t, "while the program has it", d.tree(), before)
						if len(d.rec.open) != 0 {
							t.Errorf("a step is open: %v", d.rec.open)
						}
						must(t, d.s.Place(ctx, v))
					} else {
						must(t, d.s.Tidy(ctx)) // the step that was begun ends
						if h, _ := d.rec.Here(spaceID, "data"); h.Version != 2 {
							must(t, d.s.Place(ctx, v))
						}
					}
					diff(t, "the space", d.tree(), src.tree())
					if len(d.rec.open) != 0 {
						t.Errorf("a step is open: %v", d.rec.open)
					}
				})
			}
		}
	}
}

// Keep reads a file that a program has, where the program lets it, and says "not settled" where not.
func TestWindowsKeepsAFileThatAProgramHas(t *testing.T) {
	for _, h := range holds {
		t.Run(h.name, func(t *testing.T) {
			d := newDevice(t, "lap-c", laptop, byPC)
			text := noise(1, 5*mib)
			d.write("m.bin", text)
			letGo := h.hold(t, d.abs("m.bin"))
			f, _, err := d.s.Keep(ctx, spaceID, "m.bin")
			letGo()
			if !h.reads {
				wantCode(t, err, contract.CodeConflict)
				f, _, err = d.s.Keep(ctx, spaceID, "m.bin")
			}
			if err != nil || f.ContentID() != idOf(text) {
				t.Errorf("%v, %v", f.ContentID(), err)
			}
		})
	}
}

// A folder that is some program's current one cannot go, and nobody waits for it: its files go, and it goes with a later version or
// stays empty.
func TestWindowsAFolderThatAProgramIsIn(t *testing.T) {
	src, d := newDevice(t, "mac-b", machine, 0), newDevice(t, "lap-c", laptop, byPC)
	d.s.o.Use = inuse.Look(-1, -1)
	src.write("runs/one/a", []byte("a"))
	src.write("runs/one/b", []byte("b"))
	v := src.settle("runs", 1, "runs/one/a", "runs/one/b")
	d.get(src, v)
	src.write("runs/one/a", []byte("a2"))
	next := src.settle("runs", 2, "runs/one/a", "runs/one/b")

	home, err := os.Getwd()
	must(t, err)
	must(t, os.Chdir(d.abs("runs/one")))
	defer os.Chdir(home)
	began := time.Now()
	d.get(src, next)
	diff(t, "a new version", d.tree(), src.tree())
	at := start.UnixMilli()
	next.Version, next.DeletedAt = 3, &at
	must(t, d.s.Place(ctx, next))
	if took := time.Since(began); took > 30*time.Second {
		t.Errorf("it waited %s for the folder", took)
	}
	if exists(d.abs("runs/one/a")) || exists(d.abs("runs/one/b")) || len(d.rec.open) != 0 {
		t.Errorf("the space has %v, open steps %v", d.tree(), d.rec.open)
	}
	must(t, os.Chdir(home))
	if p, err := d.restore("runs", 2); err != nil || p != "runs/one/a" || d.read("runs/one/a") != "a2" || d.read("runs/one/b") != "b" {
		t.Errorf("%s, %v: %v", p, err, d.tree())
	}
}

// A name that Windows does not take is refused before a byte comes, with the file (D-423). Lunafold never makes up another name.
func TestWindowsRefusesTheNamesOfAVersion(t *testing.T) {
	src, d := newDevice(t, "mac-b", machine, 0), newDevice(t, "lap-c", laptop, byPC)
	src.write("x", []byte("x"))
	f, _, err := src.s.Keep(ctx, spaceID, "x")
	must(t, err)
	for _, name := range []string{"con", "sub/aux.txt", "step:100.ckpt", "a?.npy", "ends.", "ends ", "COM1.bin", "sub./x"} {
		f.Path = name
		one := func(yield func(contract.DataFile, error) bool) { yield(f, nil) }
		m, err := src.s.SaveManifest(one)
		must(t, err)
		k, err := d.s.Sink(ctx, contract.DataTransfer{Set: contract.DataSet{SpaceID: spaceID, Path: "data", Kind: contract.DataPack, Version: 1,
			ManifestID: m.ID, Size: m.Size, Files: 1, Origin: src.id, Home: src.id, GoneIn: 1}})
		must(t, err)
		var text strings.Builder
		_, err = contract.WriteDataManifest(&text, one)
		must(t, err)
		if err = k.TakeManifest(ctx, strings.NewReader(text.String())); err == nil {
			_, _, err = k.Next(ctx)
		}
		must(t, k.Close())
		var why *contract.Error
		if !errors.As(err, &why) || why.Code != contract.CodeInvalidPath || why.Details["path"] != "data/"+name {
			t.Errorf("%q: %v", name, err)
		}
	}
	if len(d.tree()) != 1 {
		t.Errorf("the space has %v", d.tree())
	}
}

// A path of 400 letters comes, changes, goes home and goes.
func TestWindowsAPathOf400Letters(t *testing.T) {
	src, d := newDevice(t, "mac-b", machine, 0), newDevice(t, "lap-c", laptop, byPC)
	d.s.o.Use = inuse.Look(-1, -1)
	long := "data/" + strings.Repeat(strings.Repeat("n", 60)+"/", 7) + "a.pt"
	if len(long) < 400 {
		t.Fatal(len(long))
	}
	src.write(long, noise(1, 5*mib))
	d.get(src, src.settle("data", 1, long))
	src.write(long, noise(2, 5*mib))
	v := src.settle("data", 2, long)
	d.get(src, v)
	diff(t, "the space", d.tree(), src.tree())
	d.write(long, noise(3, 5*mib))
	mine := d.settle("data", 3, long)
	src.get(d, mine)
	diff(t, "back at the other one", src.tree(), d.tree())
	at := start.UnixMilli()
	mine.Version, mine.DeletedAt = 4, &at
	must(t, d.s.Place(ctx, mine))
	if exists(d.abs(long)) || exists(d.abs("data")) {
		t.Errorf("the space has %v", d.tree())
	}
	if _, err := d.restore("data", 3); err != nil || d.read(long) != string(noise(3, 5*mib)) {
		t.Errorf("from the trash: %v", err)
	}
}

// A workspace on another volume than the home folder has its data folder inside, where nobody else can open it, and every version
// comes, changes and goes there by a rename.
func TestWindowsAWorkspaceOnAnotherVolume(t *testing.T) {
	drive := volume(t, "", "")
	src, d := newDevice(t, "mac-b", machine, 0), newDevice(t, "lap-c", laptop, byPC)
	d.root = filepath.Join(drive, "code", "proj")
	d.o.Disk = nil // the real one
	d.o.Use = inuse.Look(-1, -1)
	must(t, os.MkdirAll(d.root, 0o755))
	must(t, d.s.Close())
	d.start()
	src.write("data/a", noise(1, 5*mib))
	src.write("data/b", []byte("b"))
	v := src.settle("data", 1, "data/a", "data/b")
	d.get(src, v)
	sp, err := d.s.space(spaceID)
	must(t, err)
	sp.Close()
	top := filepath.Join(d.root, ".lunafold-tmp-data")
	if sp.f.path != filepath.Join(top, d.id) {
		t.Errorf("the data folder is %s", sp.f.path)
	}
	list, err := windows.GetNamedSecurityInfo(top, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	must(t, err)
	if control, _, err := list.Control(); err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Errorf("the data folder takes what the folder above says: %s, %v", list, err)
	}
	for _, p := range []string{"data/a", "data/b"} {
		of, err := windows.GetNamedSecurityInfo(d.abs(p), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		must(t, err)
		if control, _, err := of.Control(); err != nil || control&windows.SE_DACL_PROTECTED != 0 {
			t.Errorf("%s has the list of the data folder: %s, %v", p, of, err)
		}
	}
	src.write("data/b", []byte("b2"))
	next := src.settle("data", 2, "data/a", "data/b")
	d.get(src, next)
	if d.read("data/a") != src.read("data/a") || d.read("data/b") != "b2" {
		t.Errorf("the space has %v", d.tree())
	}
	r, err := d.s.Room(spaceID)
	if err != nil || r.Total < 50*mib || r.Total > 101*mib || r.Free <= 0 || r.Free >= r.Total {
		t.Errorf("room %+v, %v", r, err)
	}
	at := start.UnixMilli()
	next.Version, next.DeletedAt = 3, &at
	must(t, d.s.Place(ctx, next))
	if _, err := d.restore("data", 2); err != nil || d.read("data/b") != "b2" {
		t.Errorf("from the trash: %v", err)
	}
	must(t, d.s.Close()) // nothing of it is open when the disk goes
}
