//go:build darwin || linux

package disk

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What is really here (data.md §5.3): the records and the counted pieces are no proof of it.

// "Whole" means that every byte is here, whatever a program did to the files since: another device may free its copy on that word.
func TestWholeMeansTheBytesAreHere(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src := newDevice(t, "lap-a", laptop, 0)
		files := []string{"data/gone", "data/stays", "data/written"} // two pieces each
		for i, p := range files {
			src.write(p, noise(uint64(i), 5*mib))
		}
		v1 := src.settle("data", 1, files...)
		d := newDevice(t, "mac-b", machine, by)
		d.get(src, v1)
		whole := func(when string, want ...int64) {
			t.Helper()
			came, err := d.pull(src, v1, -1)
			if err != nil || !slices.Equal(came, want) {
				t.Fatalf("%s: came %v, %v; want %v", when, came, err, want)
			}
			back := newDevice(t, "lap-c", laptop, 0) // the one that has freed its copy gets all of it again
			back.get(d, v1)
			diff(t, when, back.tree(), src.tree())
		}
		whole("nothing happened")

		must(t, os.Remove(d.abs("data/gone")))
		d.overwrite("data/written", noise(9, 5*mib)) // in place, and a link changes with it
		whole("a program wrote and removed files", map[keeping][]int64{byClone: nil, byLink: {4, 5}, byMove: {0, 1, 4, 5}}[by]...)

		// A container that was made anew has its records, on their volume, and nothing else.
		empty := func() {
			must(t, errors.Join(os.RemoveAll(d.abs("data")), os.RemoveAll(d.o.Folder)))
			d.kill()
			d.start()
		}
		empty()
		whole("a new container", 0, 1, 2, 3, 4, 5)
		empty()
		src.write("data/written", noise(10, 5*mib))
		v2 := src.settle("data", 2, files...)
		if came, err := d.pull(src, v2, -1); err != nil || len(came) != 6 {
			t.Fatalf("version 2: came %v, %v", came, err)
		}
		must(t, d.s.Place(ctx, v2))
		diff(t, "version 2", d.tree(), src.tree())

		// A file goes, with what was kept of it, after its version was whole: nothing is placed, and the next transfer brings it.
		src.write("data/written", noise(11, 5*mib))
		v3 := src.settle("data", 3, files...)
		if _, err := d.pull(src, v3, -1); err != nil {
			t.Fatal(err)
		}
		must(t, os.Remove(d.abs("data/gone")))
		_ = os.Remove(d.folder().kept(d.contentOf(v3, "gone")))
		before := d.tree()
		wantCode(t, d.s.Place(ctx, v3), contract.CodeInvalidState)
		diff(t, "a version that is not whole", d.tree(), before)
		if len(d.rec.open) != 0 {
			t.Errorf("a step stays open: %v", d.rec.open)
		}
		if came, err := d.pull(src, v3, -1); err != nil || !slices.Equal(came, []int64{0, 1}) {
			t.Fatalf("the file that went: came %v, %v", came, err)
		}
		must(t, d.s.Place(ctx, v3))
		diff(t, "version 3", d.tree(), src.tree())
	})
}

// contentOf is the content id of a file of a version, by its name in the manifest.
func (d *device) contentOf(set contract.DataSet, name string) (id string) {
	d.t.Helper()
	must(d.t, d.s.ReadManifest(set, func(f contract.DataFile) error {
		if f.Path == name {
			id = f.ContentID()
		}
		return nil
	}))
	return id
}

// While the folder is another one than the records are about, they say nothing about what is here, and nothing is changed. A look,
// which gives them the new tree, goes on.
func TestAnotherTreeTakesNothing(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("a.pt", noise(1, 5*mib))
	v1 := src.settle("a.pt", 1)
	d := newDevice(t, "lap-c", laptop, 0)
	d.get(src, v1)
	src.write("a.pt", noise(2, 5*mib))
	v2 := src.settle("a.pt", 2)
	if _, err := d.pull(src, v2, -1); err != nil {
		t.Fatal(err)
	}
	d.write("b.pt", noise(3, 5*mib))
	before, was := d.tree(), d.rec.tree
	moved := v1
	moved.Path, moved.Version = "c.pt", 2
	d.rec.tree = "another drive at this place"
	_, sink := d.s.Sink(ctx, contract.DataTransfer{Set: v2})
	_, source := d.s.Source(ctx, contract.DataTransfer{Set: v1})
	_, room := d.s.Room(spaceID)
	for what, err := range map[string]error{"Sink": sink, "Source": source, "Place": d.s.Place(ctx, v2), "Move": d.s.Move(ctx, moved, "a.pt"),
		"Drop": d.s.Drop(ctx, v1), "Room": room} {
		if !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("%s: %v", what, err)
		}
	}
	diff(t, "the space", d.tree(), before)
	if _, _, err := d.s.Keep(ctx, spaceID, "b.pt"); err != nil {
		t.Errorf("a look: %v", err)
	}
	d.rec.tree = was
	must(t, d.s.Place(ctx, v2))
}

// A drive can say that a piece is on disk before it is. So what was counted of a half file is read again by the next process.
func TestCountedPiecesAreReadAgain(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("m.bin", noise(1, 17*mib))
	set := src.settle("m.bin", 1)
	for name, lose := range map[string]func(f *os.File) error{
		"zeros":       func(f *os.File) error { _, err := f.WriteAt(make([]byte, 4*mib), 4*mib); return err },
		"other bytes": func(f *os.File) error { _, err := f.WriteAt([]byte("x"), 5*mib); return err },
		"a hole":      func(f *os.File) error { return errors.Join(f.Truncate(4*mib), f.Truncate(17*mib)) },
	} {
		t.Run(name, func(t *testing.T) {
			d := newDevice(t, "mac-b", machine, 0)
			d.s.batchBytes = 4 * mib
			if came, err := d.pull(src, set, 4); !errors.Is(err, errCut) || len(came) != 4 {
				t.Fatal(came, err)
			}
			half := filepath.Join(d.folder().coming(wayKey(spaceID, "m.bin")), src.contentOf(set, "."))
			d.kill()
			f, err := os.OpenFile(half, os.O_RDWR, 0)
			must(t, err)
			must(t, errors.Join(lose(f), f.Close()))
			d.start()
			want := []int64{1, 4}
			if name == "a hole" {
				want = []int64{1, 2, 3, 4}
			}
			if came, err := d.pull(src, set, -1); err != nil || !slices.Equal(came, want) {
				t.Errorf("came %v, %v; want %v", came, err, want)
			}
			must(t, d.s.Place(ctx, set))
			if d.read("m.bin") != src.read("m.bin") {
				t.Error("m.bin has other bytes")
			}
		})
	}
}

// A manifest that comes a byte at a time holds nobody up: the version can be given up, and a newer one from another device comes.
func TestASlowManifestHoldsNothing(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("m.bin", noise(1, 5*mib))
	v1 := src.settle("m.bin", 1)
	d := newDevice(t, "mac-b", machine, 0)
	reads, more := make(chan struct{}), make(chan struct{})
	slow := func() (ended chan error) {
		k, err := d.s.Sink(ctx, contract.DataTransfer{Set: v1})
		must(t, err)
		ended = make(chan error, 1)
		go func() {
			text := bytes.NewReader([]byte("lfm1\nfile "))
			ended <- k.TakeManifest(ctx, readerFunc(func(p []byte) (int, error) {
				reads <- struct{}{}
				<-more
				return text.Read(p[:1])
			}))
		}()
		<-reads
		more <- struct{}{}
		<-reads // it waits for the next byte now
		return ended
	}
	ended := slow()
	must(t, d.s.GiveUp(spaceID, "m.bin"))
	more <- struct{}{}
	wantCode(t, <-ended, contract.CodeInvalidState)

	ended = slow()
	src.write("m.bin", noise(2, 5*mib))
	d.get(src, src.settle("m.bin", 2))
	more <- struct{}{}
	wantCode(t, <-ended, contract.CodeInvalidState)
	if d.read("m.bin") != src.read("m.bin") {
		t.Error("the newer version has other bytes")
	}
}

// The ids of a record become names of files, so one that is not of its form does nothing at all.
func TestARecordThatIsNone(t *testing.T) {
	d := newDevice(t, "mac-b", machine, 0)
	d.write("a.pt", noise(1, 100))
	good := d.settle("a.pt", 1)
	secret := filepath.Join(d.s.manifests, "..", "..", "x")
	must(t, os.WriteFile(secret, []byte("lfm1\n"), 0o600))
	for _, id := range []string{"../../x", "", good.ManifestID[:63]} {
		bad := good
		bad.ManifestID = id
		_, sink := d.s.Sink(ctx, contract.DataTransfer{Set: bad})
		_, source := d.s.Source(ctx, contract.DataTransfer{Set: bad})
		for what, err := range map[string]error{"Sink": sink, "Source": source, "Place": d.s.Place(ctx, bad), "Move": d.s.Move(ctx, bad, "b.pt"), "Drop": d.s.Drop(ctx, bad)} {
			if !contract.IsCode(err, contract.CodeInvalidRequest) {
				t.Errorf("%s of %q: %v", what, id, err)
			}
		}
	}
	if !exists(secret) || d.read("a.pt") != string(noise(1, 100)) {
		t.Error("a file changed")
	}
}

// A link that is made from a space can be anything by the time it is read: a pipe is not waited for, and a symlink not followed.
func TestKeptNamesThatAreNoFiles(t *testing.T) {
	dir := t.TempDir()
	must(t, unix.Mkfifo(filepath.Join(dir, "pipe"), 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "secret"), []byte("key"), 0o600))
	must(t, os.Symlink("secret", filepath.Join(dir, "link")))
	for _, name := range []string{"pipe", "link", "."} {
		done := make(chan error, 1)
		go func() {
			f, err := openFile(filepath.Join(dir, name))
			if err == nil {
				f.Close()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s was opened", name)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s holds the store", name)
		}
	}
}

// When the kept copy is damaged the sender reads the file in place, and gets rid of the copy.
func TestADamagedKeptCopy(t *testing.T) {
	if !clones(t) {
		t.Skip("a link is the file itself")
	}
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("m.bin", noise(1, 9*mib))
	set := src.settle("m.bin", 1)
	kept := src.folder().kept(src.contentOf(set, "."))
	f, err := os.OpenFile(kept, os.O_RDWR, 0)
	must(t, err)
	_, err = f.WriteAt([]byte("damage"), 5*mib)
	must(t, errors.Join(err, f.Close()))
	d := newDevice(t, "mac-b", machine, 0)
	d.get(src, set)
	if d.read("m.bin") != string(noise(1, 9*mib)) {
		t.Error("m.bin has other bytes")
	}
	if exists(kept) {
		t.Error("the damaged copy stays")
	}
}

// Where the disk has links, a kept file that is whole can be the only one of a version in the trash. A file with the same bytes
// that comes later does not take its place: a program that writes into that one would change it.
func TestAKeptLinkThatIsWholeStays(t *testing.T) {
	d := newDevice(t, "lap-c", laptop, byLink)
	at := start.Add(-48 * time.Hour)
	d.write("a.pt", noise(1, 2*mib))
	must(t, os.Chtimes(d.abs("a.pt"), at, at))
	a := d.settle("a.pt", 1)
	must(t, os.Remove(d.abs("a.pt")))
	d.gone(a)
	d.write("b.pt", noise(1, 2*mib))
	must(t, os.Chtimes(d.abs("b.pt"), at, at))
	d.settle("b.pt", 1)
	d.overwrite("b.pt", noise(2, 2*mib))
	if p, err := d.restore("a.pt", 1); err != nil || d.read(p) != string(noise(1, 2*mib)) {
		t.Errorf("%s: %v", p, err)
	}
}
