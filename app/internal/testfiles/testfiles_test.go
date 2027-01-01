package testfiles

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"
)

func TestMadeFilesAreWhole(t *testing.T) {
	for _, kind := range Kinds {
		t.Run(string(kind), func(t *testing.T) {
			seen := map[string]int64{}
			for size, seeds := range map[int]int64{0: 10, 5_000: 10, 200_000: 3} {
				for seed := int64(1); seed <= seeds; seed++ {
					b := Make(kind, seed, size)
					if err := Check(kind, b); err != nil {
						t.Fatalf("seed %d, %d bytes: %v", seed, size, err)
					}
					if !bytes.Equal(b, Make(kind, seed, size)) {
						t.Fatalf("seed %d makes two files", seed)
					}
					if other, ok := seen[string(b)]; ok {
						t.Fatalf("the seeds %d and %d make the same file of %d bytes", other, seed, size)
					}
					seen[string(b)] = seed
					if size > 0 && (len(b) < size/2 || len(b) > size*2) {
						t.Errorf("asked for %d bytes, got %d", size, len(b))
					}
				}
			}
			// What a sync that went wrong leaves.
			whole, other := Make(kind, 1, 50_000), Make(kind, 2, 90_000)
			for what, b := range map[string][]byte{
				"nothing":             {},
				"the first half":      whole[:len(whole)/2],
				"without its end":     whole[:len(whole)-1],
				"one after the other": append(bytes.Clone(whole[:len(whole)/2]), other[len(whole)/2:]...),
			} {
				if kind == CSV && what != "nothing" && what != "without its end" {
					continue // half a table can be a table
				}
				if kind == JPG && what == "one after the other" || kind == MP3 && what == "one after the other" {
					continue // so can the frames of two songs, and the dots of two pictures
				}
				if kind == MP4 && what == "one after the other" && len(whole) == len(other) {
					continue
				}
				if err := Check(kind, b); err == nil {
					t.Errorf("%s passes", what)
				}
			}
		})
	}
}

func TestFolderHasEverySortOfFile(t *testing.T) {
	files := Folder(1)
	kinds, empty := map[string]int{}, 0
	for p, b := range files {
		if n := utf8.RuneCountInString(filepath.Base(p)); len(b) == 0 {
			empty++
		} else if kind := Kind(filepath.Ext(p)[1:]); n > 200 {
			t.Errorf("%s has %d letters", p, n)
		} else if err := Check(kind, b); err != nil {
			t.Errorf("%s: %v", p, err)
		} else {
			kinds[string(kind)]++
		}
	}
	if len(kinds) != len(Kinds) || empty != 2 || len(files) != 4+4*len(Kinds) || Names.NFC == Names.NFD {
		t.Errorf("%d files, %d of them empty: %v", len(files), empty, kinds)
	}
}

func TestVideoOfAnySize(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.mp4")
	const size = 20 << 20
	if err := WriteVideo(p, 3, size); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) != size {
		t.Fatalf("%d bytes, %v", len(b), err)
	}
	if err := Check(MP4, b); err != nil {
		t.Fatal(err)
	}
}
