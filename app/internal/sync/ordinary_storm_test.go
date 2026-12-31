package sync

import (
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/testfiles"
)

// The storm of storm_test.go with ordinary files beside the code: sheets, letters, photos and songs, saved in the ways of their
// programs, in the same folders and with the same faults. The same must hold at the end. One seed alone:
//
//	LUNAFOLD_SYNC_STORM_FROM=7 LUNAFOLD_SYNC_STORM_SEEDS=1 go test -run '^TestOrdinaryStorm$' ./internal/sync/
func TestOrdinaryStorm(t *testing.T) {
	number := func(name string, or int) int {
		if v, err := strconv.Atoi(os.Getenv("LUNAFOLD_SYNC_STORM_" + name)); err == nil {
			return v
		}
		return or
	}
	from, seeds, steps := number("FROM", 1), number("SEEDS", 20), number("STEPS", 80)
	sky := newStormSky(t)
	for seed := from; seed < from+seeds; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			w := newStorm(t, sky, int64(seed), false)
			beside := rand.New(rand.NewSource(int64(seed) + 7919)) // so that the storm's own steps stay those of its seed
			for range steps {
				for range beside.Intn(3) {
					w.ordinaryStep(beside)
				}
				w.step()
			}
			w.heal()
			w.check()
			if len(w.problems) > 0 {
				t.Errorf("seed %d, %d steps:\n  %s\nwhat happened:\n  %s", seed, steps, readable(w.problems), readable(w.trace))
			}
		})
	}
}

// ordinaryFiles are the documents of a storm. Their folders are among those of the code, so that a folder that is deleted or comes
// back holds both.
var ordinaryFiles = []string{"Budget 2026.xlsx", "a/Übersicht März.docx", "a/ميزانية.xlsx", "a/b/Ferien 🏖️.jpg", "c/Folien (final).pptx", "c/d/Song.mp3", "c/d/e/table.csv", "photo.png"}

// ordinaryStep is one more thing that somebody does with a document.
func (w *storm) ordinaryStep(rnd *rand.Rand) {
	d := w.ds[rnd.Intn(len(w.ds))]
	p := ordinaryFiles[rnd.Intn(len(ordinaryFiles))]
	seen := rnd.Intn(3) > 0
	switch x := rnd.Intn(10); {
	case x < 7:
		d.saveDocument(p, rnd.Intn(4), seen)
	case x < 8:
		d.delete(p, seen)
	case x < 9: // the same kind of file keeps its ending
		d.rename(p, filepath.ToSlash(filepath.Dir(p))+"/old"+filepath.Ext(p), seen)
	default:
		d.saveDocument(filepath.ToSlash(filepath.Dir(p))+"/old"+filepath.Ext(p), rnd.Intn(4), seen)
	}
}

// saveDocument is save for a real file. The way is that of a program: write into it, one rename, or two of them with a name of its
// own for the old one.
func (d *stormDevice) saveDocument(p string, way int, seen bool) {
	d.hand.Lock()
	defer d.hand.Unlock()
	p = strings.TrimPrefix(p, "./")
	d.w.mu.Lock()
	d.w.texts++
	n := d.w.texts
	d.w.mu.Unlock()
	data := testfiles.Make(testfiles.Kind(filepath.Ext(p)[1:]), int64(n), 400+7*n)
	text := string(data)
	dir := filepath.Dir(d.abs(p))
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	d.mu.Lock() // as in save: before it is there
	was := d.left[p]
	d.left[p], d.mine[text] = text, true
	delete(d.gone, stormText{p, text})
	d.mu.Unlock()
	var err error
	switch way {
	case 0:
		err = os.WriteFile(d.abs(p), data, 0o644)
	case 1:
		fresh := filepath.Join(dir, "lu"+strconv.Itoa(n)+".tmp")
		if err = os.WriteFile(fresh, data, 0o644); err == nil {
			err = os.Rename(fresh, d.abs(p))
		}
	default:
		err = replaceByTwoRenames(dir, filepath.Base(p), "~WRD"+strconv.Itoa(n)+".tmp", "~WRL"+strconv.Itoa(n)+".tmp", data)
	}
	if err != nil { // its folder went away meanwhile
		d.mu.Lock()
		if d.left[p] = was; was == "" {
			delete(d.left, p)
		}
		d.mu.Unlock()
		return
	}
	d.w.mu.Lock()
	d.w.placed[stormText{p, text}]++
	d.w.mu.Unlock()
	d.w.say(d, "saves %s = %d in the way %d at %s", p, n, way, time.Now().Format("05.000"))
	d.tell(p, seen)
}

// document is a file in a line: as it is, up to the next one in the list, or in quotes.
var document = regexp.MustCompile(`[\x00-\x08\x0e-\x1f](?s:.*?)( \| |$)|"(?:[^"\\]|\\.){200,}"`)

// readable is lines without the bytes of the documents in them.
func readable(lines []string) string {
	out := make([]string, len(lines))
	for i, line := range lines {
		line = document.ReplaceAllString(strings.ToValidUTF8(line, "\x00"), "(a document)$1")
		out[i] = line[:min(len(line), 1500)]
	}
	return strings.Join(out, "\n  ")
}
