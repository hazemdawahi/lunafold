package data

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// One laptop on which programs write, delete and rename as they like, with looks at any moment. Answers of the record keeper
// are lost or come late, looks are stopped, and the process starts again. When it is quiet at last, the record keeper has every
// file exactly once, with the bytes that are on the disk, and nothing else: no change waits for a version that this very
// device made.
func TestLookRandom(t *testing.T) {
	first, _ := strconv.ParseUint(os.Getenv("LUNAFOLD_TEST_SEED"), 10, 62) // other stories than those of every push
	for run := first; run < first+40; run++ {
		t.Run(fmt.Sprint(run), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(run, 1))
			d := newLaptop(t)
			d.layer.packMin = 3
			folders := []string{"data", "runs", "p/data", "p/dataset", "q/data"}
			var log []string
			do := func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) }
			defer func() {
				if t.Failed() {
					t.Logf("run %d:\n%s", run, strings.Join(log, "\n"))
				}
			}()
			anyPath := func() string {
				return folders[rng.IntN(len(folders))] + "/" + []string{"a.txt", "b.txt", "c.txt", "s/d.txt", "s/e.txt", "f.bin", "g.bin"}[rng.IntN(7)]
			}
			aFile := func() string {
				if files := d.dataFiles(); len(files) > 0 {
					return files[rng.IntN(len(files))]
				}
				return ""
			}
			var late []func()
			n := 0
			for range 60 {
				switch op := rng.IntN(16); op {
				case 0, 1, 2, 3:
					n++
					p, size := anyPath(), rng.IntN(20)+1
					if strings.HasSuffix(p, ".bin") {
						size = int(mib) + n
					}
					if rng.IntN(4) == 0 {
						size = 3 // the same content now and then
					}
					do("write %s %d", p, size)
					d.writeAt(p, strings.Repeat("x", size), d.clock.Now().Add(-time.Duration(rng.IntN(300))*time.Second-time.Duration(n)))
				case 4:
					if p := aFile(); p != "" {
						do("remove %s", p)
						d.remove(p)
					}
				case 5, 6:
					if p, to := aFile(), anyPath(); p != "" && p != to {
						do("rename %s %s", p, to)
						d.rename(p, to)
					}
				case 7:
					from, to := folders[rng.IntN(len(folders))], folders[rng.IntN(len(folders))]
					if d.isDir(from) && !d.isDir(to) {
						do("rename folder %s %s", from, to)
						d.rename(from, to)
					}
				case 8:
					if p := aFile(); p != "" {
						at := d.clock.Now().Add(-time.Hour - time.Duration(n))
						do("touch %s", p)
						if err := os.Chtimes(d.path(p), at, at); err != nil {
							t.Fatal(err)
						}
					}
				case 9:
					if p, to := aFile(), anyPath(); p != "" && p != to {
						d.remove(to)
						do("link %s %s", p, to)
						d.dir(filepath.Dir(to))
						if err := os.Link(d.path(p), d.path(to)); err != nil {
							t.Fatal(err)
						}
					}
				case 10:
					do("restart")
					late = nil
					d.restart()
					d.layer.packMin = 3
				case 11:
					do("a look is stopped")
					ctx, stop := context.WithCancel(context.Background())
					left := rng.IntN(4)
					d.keep.before = func(string) {
						if left--; left < 0 {
							stop()
						}
					}
					if _, err := d.layer.Look(ctx, testSpace, d.tree, d.keep); err != nil && !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
					stop()
					d.keep.before = nil
				default:
					d.clock.Advance([]time.Duration{0, 30 * time.Second, settle, 3 * settle}[rng.IntN(4)])
					for _, answer := range late {
						answer()
					}
					late = nil
					l := d.look()
					do("look at %s: %q", d.clock.Now().Format("15:04:05"), changes(l))
					for i, c := range l.Changes {
						now, _ := d.hub.Say(d.id, d.kind, c)
						answer := func() {
							if err := d.layer.Answer(c, now); err != nil {
								t.Fatal(err)
							}
						}
						switch rng.IntN(4) {
						case 0:
							do("  the answer to %s is lost", changes(l)[i])
						case 1:
							do("  the answer to %s is late", changes(l)[i])
							late = append(late, answer)
						default:
							answer()
						}
					}
				}
			}
			for range 10 {
				d.clock.Advance(settle)
				l := d.look()
				do("at the end: %q, %d wait", changes(l), l.Waiting)
				if len(l.Changes)+l.Waiting == 0 {
					break
				}
				for _, c := range l.Changes {
					now, _ := d.hub.Say(d.id, d.kind, c)
					if err := d.layer.Answer(c, now); err != nil {
						t.Fatal(err)
					}
				}
			}
			d.clock.Advance(settle)
			d.quiet("at the end")
			d.agrees()
		})
	}
}

func (d *device) isDir(rel string) bool {
	info, err := os.Lstat(d.path(rel))
	return err == nil && info.IsDir()
}

// dataFiles are the files in the data folders on the disk.
func (d *device) dataFiles() []string {
	d.t.Helper()
	var out []string
	if err := filepath.WalkDir(d.root, func(p string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() && filepath.Base(p) != ".gitignore" {
			out = append(out, d.rel(p))
		}
		return err
	}); err != nil {
		d.t.Fatal(err)
	}
	return out
}

// agrees fails unless the hub's live data sets are those files, each once and with its bytes, and all are held here.
func (d *device) agrees() {
	d.t.Helper()
	at := map[string]string{} // path → content id
	for _, set := range d.hub.All(testSpace) {
		if set.DeletedAt != nil {
			continue
		}
		if held := d.hub.Holders(testSpace, set.Path); held[d.id] != set.Version {
			d.t.Errorf("%s: version %d, the device holds %d", set.Path, set.Version, held[d.id])
		}
		if here, ok := d.layer.Here(testSpace, set.Path); !ok || here != set {
			d.t.Errorf("%s: the hub has %+v, the device %+v", set.Path, set, here)
		}
		if err := d.keep.ReadManifest(set, func(f contract.DataFile) error {
			p := set.FilePath(f.Path)
			if _, twice := at[p]; twice {
				d.t.Errorf("%s is in two data sets", p)
			}
			at[p] = f.ContentID()
			return nil
		}); err != nil {
			d.t.Fatal(err)
		}
	}
	files := d.dataFiles()
	for _, p := range files {
		f, _, err := d.keep.Keep(context.Background(), testSpace, p)
		if err != nil {
			d.t.Fatal(err)
		}
		if at[p] != f.ContentID() {
			d.t.Errorf("%s: the hub has other bytes, or none", p)
		}
	}
	for p := range at {
		if !slices.Contains(files, p) {
			d.t.Errorf("the hub has %s, which is not there", p)
		}
	}
}
