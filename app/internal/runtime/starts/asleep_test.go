package starts

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The way for very large files is asleep (jobs.md §13.4): the file sync alone says when a command can begin and when what it wrote
// is stored. Nobody asks the router for big files.
func TestAStartWithoutBigFiles(t *testing.T) {
	asleep := func(w *world) {
		w.o.Place.Said = nil
		w.applied = 3
		w.missing = func() (contract.DataMissing, error) {
			w.t.Error("the router was asked for big files")
			return contract.DataMissing{Files: 1, Bytes: 1 << 40, Why: contract.DataWhyNoPath}, nil
		}
	}
	t.Run("it begins with its files, and not before", func(t *testing.T) {
		in(t, asleep, func(t *testing.T, w *world) {
			id := w.starts()
			after(time.Hour / 2)
			w.waits(id, files, "waiting for your files", false)
			w.ran(0)
			set(w, &w.applied, 5)
			after(5 * time.Second)
			w.began(id)
			w.ran(1)
		})
	})
	t.Run("it names the large file that comes down first", func(t *testing.T) {
		in(t, asleep, func(t *testing.T, w *world) {
			id := w.starts()
			after(5 * time.Second)
			must(t, os.MkdirAll(filepath.Join(w.space, "demo", ".git"), 0o755))
			must(t, os.WriteFile(filepath.Join(w.space, "demo", ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644))
			must(t, os.MkdirAll(filepath.Join(w.space, "demo", "clips"), 0o755))
			for p, want := range map[string]string{
				"demo/clips/film.mp4":       "waiting for clips/film.mp4 (5 GB) of demo to come down",
				"search-model/data/set.bin": "waiting for data/set.bin (5 GB) to come down",
			} {
				set(w, &w.largeIn, &contract.LargeComing{Path: p, Bytes: 5 << 30})
				after(5 * time.Second)
				w.waits(id, files, want, false)
			}
			set(w, &w.largeIn, nil)
			after(5 * time.Second)
			w.waits(id, files, "waiting for your files", false)
			set(w, &w.applied, 5)
			after(5 * time.Second)
			w.began(id)
		})
	})
	t.Run("a file with an older version here ends it with its name", func(t *testing.T) {
		in(t, asleep, func(t *testing.T, w *world) {
			set(w, &w.refused, func(string) (string, string) { return "search-model/corpus.bin", "newer_elsewhere" })
			id := w.starts()
			set(w, &w.applied, 5)
			after(time.Hour)
			if n := w.note(id); n.State != ended || n.Why != files ||
				n.Text != "gpu-box has an older corpus.bin, since the newer one is only on another machine. Update Lunafold there, then run it again." {
				t.Fatalf("it is %s %s %q", n.State, n.Why, n.Text)
			}
			w.ran(0)
		})
	})
	t.Run("its end is told when what it wrote is stored, and not before", func(t *testing.T) {
		in(t, asleep, func(t *testing.T, w *world) {
			set(w, &w.applied, 5)
			waiting := contract.NewError(contract.CodeUnavailable, "the hub does not answer")
			set(w, &w.flush, func() (int64, error) { return 0, waiting })
			id := w.starts()
			w.endsNow(id)
			after(10 * time.Minute)
			if o, _ := w.s.Of(id); o.EndSeq != 0 {
				t.Fatalf("it says %d before the files are stored", o.EndSeq)
			}
			set(w, &w.flush, func() (int64, error) { return 12, nil })
			after(time.Hour)
			if o, _ := w.s.Of(id); o.EndSeq != 12 {
				t.Fatalf("it says %v", o.EndSeq)
			}
		})
	})
}

// A start that waited for a big file when its machine got the program of now ends, and says why: nobody brings that file, and a
// command never begins without a file that it was known to lack.
func TestAStartThatWaitedForABigFile(t *testing.T) {
	in(t, func(w *world) { w.missing = lacks("", 28<<30) }, func(t *testing.T, w *world) {
		id := w.starts()
		after(time.Minute)
		w.waits(id, data, "waiting for data/ (28 GB left) from MacBook Air, which has to stay on", false)
		w.end()
		w.o.Place.Said = nil
		w.begin()
		after(time.Minute)
		if n := w.note(id); n.State != ended || n.Why != data || n.Text != "a large file had not come yet when Lunafold was updated. Run it again." {
			t.Fatalf("it is %s %s %q", n.State, n.Why, n.Text)
		}
		w.ran(0)
	})
}
