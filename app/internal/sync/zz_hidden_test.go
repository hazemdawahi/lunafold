package sync

import (
	"cmp"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestZZHidden(t *testing.T) {
	want := os.Getenv("ZZ_WORK")
	for _, w := range hiddenWorks {
		if w.name != want {
			continue
		}
		order := orders["the authority is first"]
		r := signedRepo(t)
		if w.before != nil {
			w.before(r.devs[0])
			r.settle()
		}
		made := map[string]string{}
		r.hides(order[:], func() {
			for i, do := range []func(d *device) []string{w.first, w.second} {
				for n, id := range do(r.devs[i]) {
					made[r.devs[i].name+" "+string(rune('1'+n))] = id
				}
			}
			fmt.Fprintln(os.Stderr, "ZZ the work is done; all is shown soon", made)
		})
		r.keptIn(cmp.Or(w.in, "proj"), made)
		if !t.Failed() {
			fmt.Fprintln(os.Stderr, "ZZ GREEN")
		} else {
			fmt.Fprintln(os.Stderr, "ZZ RED")
		}
		for _, d := range r.devs {
			refs, _ := d.tryGit("proj", "for-each-ref")
			packed, _ := d.read("proj/.git/packed-refs")
			fmt.Fprintf(os.Stderr, "ZZ %s refs:\n%s\nZZ %s packed:\n%s\n", d.name, refs, d.name, packed)
			for _, p := range []string{"proj/.git/refs/heads/old", "proj/.git/refs/heads/main", "proj/.git/HEAD"} {
				k := d.knows(p)
				fmt.Fprintf(os.Stderr, "ZZ %s knows %s: %+v\n", d.name, p, k)
			}
			for p, rec := range map[string]string{} {
				_ = p
				_ = rec
			}
		}
		for _, p := range r.c.remotePaths("proj/.git") {
			if strings.Contains(p, "/objects/") || strings.Contains(p, "/hooks/") {
				continue
			}
			en := r.c.mustEntry(p)
			s := ""
			if en.Signed != nil {
				s = fmt.Sprintf("stamp %d before %d by %s", en.Signed.Stamp, en.Signed.Before, en.Signed.By)
			}
			fmt.Fprintf(os.Stderr, "ZZ hub %s v%d %s\n", p, en.Version, s)
		}
	}
}
