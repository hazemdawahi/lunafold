package sync

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/windows"
)

// A program saves by putting a new file in the place of the last one while somebody looks at that one without a pause. Windows
// refuses no save beside a look by the name, and many beside one that opens the file. A name can also have no file for a moment (goes):
// a look that opens what it does not see meets the new file, so statAt opens nothing then. What Windows refuses all the same is its own:
// on ARM 1 to 3 of 3,000 such saves in one play of four, and the last row says how many it refuses when nobody looks.
func TestWindowsALookRefusesNoSave(t *testing.T) {
	const saves = 3000
	opensWhatItMisses := func(d dirHandle, name string) (localStat, error) {
		if st, ok := statByName(d, name); ok && st.Kind != kindNone {
			return st, nil
		}
		// The new file comes between the two steps. Without this wait that was so in one of 3,000 saves, or in none.
		for range 1_000 {
			if st, ok := statByName(d, name); !ok || st.Kind != kindNone {
				break
			}
		}
		return statOpened(d, name)
	}
	inTheList := func(d dirHandle, name string) (localStat, error) { // a list without the name makes a delete (D-1200): the status says how often
		names, err := readDirNames(d)
		if err != nil || !slices.Contains(names, name) {
			return localStat{}, err
		}
		return localStat{Kind: kindFile}, nil
	}
	var opens atomic.Int64 // how often statAt opened the file to see what it is
	look := openToStat
	openToStat = func(d dirHandle, name string) (localStat, error) { opens.Add(1); return look(d, name) }
	t.Cleanup(func() { openToStat = look })
	for _, way := range []struct {
		name          string
		look          func(d dirHandle, name string) (localStat, error) // nil: nobody looks
		goes, refuses bool
	}{{"by its name", statAt, false, false}, {"opened", statOpened, false, true},
		{"by its name, which goes and comes", statAt, true, false}, {"opened when it is not there", opensWhatItMisses, true, true},
		{"in the list of its folder", inTheList, false, false}, {"nobody looks, and it goes and comes", nil, true, false}, {"nobody looks at all", nil, false, false}} {
		t.Run(way.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "best.bin")
			if err := os.WriteFile(file, []byte("first"), 0o644); err != nil {
				t.Fatal(err)
			}
			d, err := openDirPath(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer closeDir(d)
			if _, ok := statByName(d, "best.bin"); !ok {
				t.Fatal("Windows does not say what a file is by its name alone")
			}
			var over atomic.Bool
			var looks, gone, unsaid atomic.Int64
			var lookers gosync.WaitGroup
			for range 2 {
				lookers.Go(func() {
					for way.look != nil && !over.Load() {
						st, err := way.look(d, "best.bin")
						if err != nil {
							t.Errorf("a look says %+v, %v", st, err)
							return
						}
						if looks.Add(1); st.Kind == kindNone {
							gone.Add(1)
						}
						if _, ok := statByName(d, "best.bin"); !ok { // here statAt opens it
							unsaid.Add(1)
						}
					}
				})
			}
			refused, last, done, before := 0, error(nil), 0, opens.Load()
			for i := 0; i < saves || way.refuses && refused == 0 && i < 10*saves; i++ { // whether a save meets an open look is chance
				done = i + 1
				if err := os.WriteFile(file+".tmp", []byte(strings.Repeat("x", i%saves)), 0o644); err != nil {
					t.Fatal(err)
				}
				if way.goes {
					if err := os.WriteFile(file+".first", nil, 0o644); err != nil {
						t.Fatal(err)
					}
					if err := os.Remove(file); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(file+".first", file); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Rename(file+".tmp", file); err != nil {
					refused, last = refused+1, err
				}
			}
			over.Store(true)
			lookers.Wait()
			opened := opens.Load() - before
			t.Logf("STATUS %s: %d of %d saves were refused beside %d looks, of which %d saw no file and %d opened it, the last one with %v; by the name Windows said nothing %d times",
				way.name, refused, done, looks.Load(), gone.Load(), opened, last, unsaid.Load())
			switch {
			case opened > 0:
				t.Errorf("a look opened the file %d times", opened)
			case way.refuses && refused == 0, !way.refuses && !way.goes && refused > 0:
				t.Errorf("%d of %d saves were refused", refused, done)
			}
		})
	}
}

// What Windows says by the name alone is what it says of the open entry.
func TestWindowsALookByNameSaysTheSame(t *testing.T) {
	dir := t.TempDir()
	d, err := openDirPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir(d)
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mark := func(name string, attributes uint32) {
		p, err := windows.UTF16PtrFromString(filepath.Join(dir, name))
		if err == nil {
			err = windows.SetFileAttributes(p, attributes)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	write("a file.txt", "some words")
	write("empty", "")
	write("Zoë Größe 日本.txt", "x")
	write(strings.Repeat("long", 60), "y")
	write("read only", "z")
	mark("read only", windows.FILE_ATTRIBUTE_READONLY)
	defer mark("read only", windows.FILE_ATTRIBUTE_NORMAL)
	write("hidden", "z")
	mark("hidden", windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM)
	if err := os.MkdirAll(filepath.Join(dir, "folder", "below"), 0o755); err != nil {
		t.Fatal(err)
	}
	write("folder/below/one", "1")
	if err := os.Link(filepath.Join(dir, "a file.txt"), filepath.Join(dir, "its other name")); err != nil {
		t.Fatal(err)
	}
	open, err := os.OpenFile(filepath.Join(dir, "a file.txt"), os.O_APPEND|os.O_WRONLY, 0) // written through one name, and still open
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()
	if _, err := open.WriteString(", and more of them"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a file.txt", "A FILE.TXT", "its other name", "empty", "Zoë Größe 日本.txt", strings.Repeat("long", 60), "read only", "hidden",
		"folder", `folder\below`, `folder\below\one`} {
		byName, ok := statByName(d, name)
		opened, err := statOpened(d, name)
		if !ok || err != nil || byName != opened {
			t.Errorf("%s: by its name %+v (%v), opened %+v (%v)", name, byName, ok, opened, err)
		}
	}
	if st, err := statAt(d, "nothing"); err != nil || st != (localStat{}) {
		t.Errorf("what is not there: %+v, %v", st, err)
	}
	if err := os.Symlink("a file.txt", filepath.Join(dir, "link")); err != nil {
		t.Logf("no link here: %v", err)
	} else if st, err := statAt(d, "link"); err != nil || st.Kind != kindSymlink {
		t.Errorf("a link: %+v, %v", st, err)
	}
}
