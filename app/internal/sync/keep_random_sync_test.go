package sync

import (
	"fmt"
	"io/fs"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// texts are the contents below rel on the disk of d.
func (d *device) texts(rel string) map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(d.abs(rel), func(p string, e fs.DirEntry, err error) error {
		if err == nil && e.IsDir() && e.Name() == keephere.Mark {
			return filepath.SkipDir
		}
		if err == nil && e.Type().IsRegular() && !strings.HasPrefix(e.Name(), "lunafold-keep") {
			data, _ := os.ReadFile(p)
			r, _ := filepath.Rel(d.root, p)
			out[filepath.ToSlash(r)] = string(data)
		}
		return nil
	})
	return out
}

// Many ways through a click and back, in any order: a kept folder is never named, nothing of it leaves its disk but what its
// owner deletes, and in the end both computers have the same.
func TestKeepAndLiftInAnyOrder(t *testing.T) {
	for seed := int64(firstSeed()) + 1; seed <= int64(firstSeed())+40; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rnd := rand.New(rand.NewSource(seed))
			c := newCluster(t)
			files := map[string]string{"q.txt": "q"}
			for _, dir := range []string{"o/p/", "o/p/d/", "o/", "s/"} {
				for i := range 3 {
					files[fmt.Sprintf("%sf%d", dir, i)] = fmt.Sprint("first ", dir, i)
				}
			}
			a, b := c.keepPair(files)
			n := 0
			change := func(d *device, dirs ...string) {
				for range 1 + rnd.Intn(4) {
					n++
					p := fmt.Sprintf("%sf%d", dirs[rnd.Intn(len(dirs))], rnd.Intn(5))
					switch _, there := d.read(p); {
					case there && rnd.Intn(4) == 0:
						d.remove(p)
					case there && rnd.Intn(5) == 0:
						if err := renameDir(d.abs(p), d.abs(p+"r")); err != nil {
							t.Fatal(err)
						}
					case d.exists(parentOf(p)):
						d.write(p, fmt.Sprintf("%s wrote %d", d.name, n))
					}
				}
			}
			own := rnd.Intn(2) == 0
			// What the router got last before it closed the folder, which a may not have heard.
			change(b, "o/p/", "o/p/d/", "o/", "s/")
			b.flush()
			if rnd.Intn(2) == 0 {
				change(a, "o/p/", "o/p/d/", "o/")
			}
			var f keephere.Folder
			if own {
				f = a.keep("o/p")
			} else {
				f = a.closed("o/p")
			}
			a.st.mu.Lock()
			a.st.commits = nil
			a.st.mu.Unlock()
			outer, off := "o", false
			for range 2 + rnd.Intn(5) {
				switch rnd.Intn(8) {
				case 0, 1:
					change(a, outer+"/p/", outer+"/p/d/")
				case 2:
					change(a, outer+"/", "s/")
				case 3:
					b.apply()
					change(b, "s/")
					b.flush()
				case 4:
					if off = !off; off {
						a.stop()
					} else {
						a.start()
					}
				case 5:
					if !own {
						continue
					}
					n++
					to := fmt.Sprintf("o%d", n)
					if err := renameDir(a.abs(outer), a.abs(to)); err != nil {
						t.Fatal(err)
					}
					outer = to
				case 6:
					if !off {
						a.flush()
					}
				case 7:
					if !off {
						a.apply()
					}
				}
			}
			if off {
				a.start()
			}
			before := a.texts(outer + "/p")
			mine := maps.Clone(before) // but for an unchanged file, of which a newer version can come
			maps.DeleteFunc(mine, func(_, text string) bool { return !strings.HasPrefix(text, a.name) })
			a.flush()
			if after := a.texts(outer + "/p"); fmt.Sprint(before) != fmt.Sprint(after) {
				t.Fatalf("the kept folder changed:\n%v\n%v", before, after)
			}
			a.neverNamed("/p/", "/p ")
			if p := a.kept.List()[0].Path; p != outer+"/p" {
				t.Fatalf("the list says %q, not %q", p, outer+"/p")
			}
			a.mustLift(f)
			lifted := a.texts("")
			for p, text := range mine {
				if !slices.Contains(slices.Collect(maps.Values(lifted)), text) {
					t.Fatalf("%s with %q left the disk", p, text)
				}
			}
			for range 3 {
				a.flush()
				b.flush()
				b.apply()
				a.apply()
			}
			x, y := a.texts(""), b.texts("")
			if fmt.Sprint(x) != fmt.Sprint(y) {
				t.Fatalf("own %v: the two sides differ:\n%v\n%v", own, x, y)
			}
			for p, text := range mine {
				if !slices.Contains(slices.Collect(maps.Values(x)), text) {
					t.Fatalf("%s with %q was lost", p, text)
				}
			}
			eventually(t, 10*time.Second, "an idle sync", func() bool { return a.s.Status()[0].State == contract.SyncIdle })
		})
	}
}

// Two computers have the project, one of them keeps it: it works on in private, gives the folder other names and says "Sync
// again" in the end, and the other one may open it before. In any order, on or off: no text that only one disk has is lost, both
// have the same in the end, nothing comes back that the owner deleted, and the router hears of no name between.
func TestAPrivateProjectAndASecondComputer(t *testing.T) {
	for seed := int64(firstSeed()) + 1; seed <= int64(firstSeed())+40; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rnd := rand.New(rand.NewSource(seed))
			c := newCluster(t)
			files := map[string]string{"q.txt": "q"}
			for _, dir := range []string{"p/", "p/d/"} {
				for i := range 4 {
					files[fmt.Sprintf("%sf%d", dir, i)] = fmt.Sprint("first ", dir, i)
				}
			}
			a, b := c.keepPair(files)
			n, at := 0, "p" // at: where the folder is on a
			change := func(d *device, folder string) {
				for range 1 + rnd.Intn(4) {
					n++
					p := fmt.Sprintf("%s%sf%d", folder, []string{"/", "/d/"}[rnd.Intn(2)], rnd.Intn(5))
					switch _, there := d.read(p); {
					case there && rnd.Intn(3) == 0:
						d.remove(p)
					case there && rnd.Intn(4) == 0:
						d.mv(p, p+"r")
					case d.exists(parentOf(p)):
						d.write(p, fmt.Sprintf("%s wrote %d", d.name, n))
					}
				}
			}
			// work are the texts below folder that are not there as they were at the click.
			work := func(d *device, folder string) (texts []string) {
				for p, text := range d.texts(folder) {
					if files["p"+strings.TrimPrefix(p, folder)] != text {
						texts = append(texts, text)
					}
				}
				return texts
			}
			fa, fb := a.keep("p"), b.closed("p")
			opened, heard, between := false, false, map[string]bool{}
			hear := func() {
				if opened && !heard && !a.stopped {
					a.opened(fa)
					heard = true
				}
			}
			for range 4 + rnd.Intn(8) {
				switch d := []*device{a, b}[rnd.Intn(2)]; rnd.Intn(8) {
				case 0, 1:
					change(a, at)
				case 2:
					change(b, "p")
				case 3:
					if d.stopped {
						d.start()
					} else {
						d.stop()
					}
				case 4, 5:
					n++
					to := fmt.Sprintf("name%d", n)
					if at != "p" && rnd.Intn(3) == 0 {
						to = "p"
					}
					a.mv(at, to)
					between[to] = true
					at = to
				case 6:
					if !opened && !b.stopped && rnd.Intn(2) == 0 {
						b.mustLift(fb)
						opened = true
					}
				case 7:
					if !d.stopped {
						d.flush()
						d.apply()
					}
				}
				hear()
			}
			for _, d := range []*device{a, b} {
				if d.stopped {
					d.start()
				}
				d.flush()
				d.apply()
			}
			hear()
			delete(between, at)
			delete(between, "p")
			keeps := append(work(a, at), work(b, "p")...)
			a.mustLift(fa)
			a.flush()
			after := append(slices.Collect(maps.Values(a.texts(""))), work(b, "p")...)
			if !opened {
				b.mustLift(fb)
			}
			everywhere(a, b)
			c.agree(a.onDisk(), a, b)
			x := a.texts("")
			texts := slices.Collect(maps.Values(x))
			for _, text := range keeps {
				if !slices.Contains(texts, text) {
					t.Fatalf("%q was lost:\n%v", text, x)
				}
			}
			for _, text := range texts {
				if !opened && !slices.Contains(after, text) {
					t.Fatalf("%q came back:\n%v", text, x)
				}
			}
			a.st.mu.Lock()
			asked := fmt.Sprint(a.st.prefixes)
			a.st.mu.Unlock()
			for name := range between {
				if strings.Contains(a.named()+asked, name+"/") || strings.Contains(asked+" ", name+" ") {
					t.Fatalf("the router heard of %q", name)
				}
			}
			if len(a.kept.List())+len(b.kept.List()) > 0 {
				t.Fatalf("a folder is still kept: %+v %+v", a.kept.List(), b.kept.List())
			}
		})
	}
}
