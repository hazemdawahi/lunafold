package sync

import (
	"errors"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// at is the spelling in which d's disk has p, or "".
func (d *device) spelled(p string) string {
	var out []string
	for _, want := range strings.Split(p, "/") {
		names, err := os.ReadDir(d.abs(strings.Join(out, "/")))
		if err != nil {
			return ""
		}
		i := slices.IndexFunc(names, func(n os.DirEntry) bool { return strings.EqualFold(n.Name(), want) })
		if i < 0 {
			return ""
		}
		out = append(out, names[i].Name())
	}
	return strings.Join(out, "/")
}

// Random stories of two or three machines on disks that take two spellings of a name for one place: people give folders and files other
// capitals, save, delete, go offline and start again. Then all is well again: all have the same, in the same capitals, no text is lost that
// nobody replaced or deleted, and nothing waits.
func TestCapitalsInAnyOrder(t *testing.T) {
	onOnePlace(t)
	seeds, first := 60, int64(1)
	if n, err := strconv.Atoi(os.Getenv("LUNAFOLD_TEST_SEEDS")); err == nil {
		seeds = n
	}
	if n, err := strconv.ParseInt(os.Getenv("LUNAFOLD_TEST_SEED"), 10, 64); err == nil {
		first = n
	}
	for i := range seeds {
		seed := first + int64(i)
		name := fmt.Sprintf("s%de", seed)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewSource(seed))
			c := newCluster(t)
			ds := []*device{c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)}
			if seed%2 == 0 {
				ds = append(ds, c.device("Box", contract.DeviceMachine))
			}
			var told []string
			say := func(format string, args ...any) { told = append(told, fmt.Sprintf(format, args...)) }
			n, over, wrote := 0, map[string]bool{}, map[string]bool{}
			write := func(d *device, p string) {
				n++
				text := fmt.Sprintf("text %d%s", n, strings.Repeat(".", n))
				if was, there := d.read(p); there {
					over[was] = true
				}
				wrote[text] = true
				d.write(p, text)
				say("%s writes %q at %s", d.name, text, p)
			}
			paths, folders := []string{"c/f0.txt", "c/d/f1.txt", "c/d/e/f2.txt"}, []string{"c", "c/d", "c/d/e"}
			for _, p := range paths {
				write(ds[0], p)
			}
			if seed%3 > 0 { // a repository without any git
				id := objectID("base")
				ds[0].write("c/d/"+objectPath(id), "zlib bytes of "+id)
				for p, text := range map[string]string{"HEAD": "ref: refs/heads/main\n", "refs/heads/main": id + "\n", "refs/tags/v1": id + "\n"} {
					ds[0].write("c/d/.git/"+p, text)
				}
			}
			rounds(2, ds...)
			for _, d := range ds {
				name := d.name
				d.st.mu.Lock()
				d.st.onCommitted = func(req contract.CommitRequest, res contract.CommitResult) {
					var what []string
					for _, ch := range req.Changes {
						what = append(what, string(ch.Op)+" "+ch.Path)
					}
					say("   %s commits %d: %q", name, res.Seq, what)
				}
				d.st.mu.Unlock()
			}
			cut := map[*device]bool{}
			line := func(d *device, off bool) {
				cut[d] = off
				d.st.mu.Lock()
				defer d.st.mu.Unlock()
				if d.st.onAsk = nil; off {
					d.st.onAsk = func() error { return contract.NewError(contract.CodeUnavailable, "the line is cut") }
				}
			}
			for range 5 + r.Intn(14) {
				d := ds[r.Intn(len(ds))]
				switch what := r.Intn(20); {
				case what < 6:
					p := d.spelled(folders[r.Intn(len(folders))])
					if what == 5 {
						p = d.spelled(paths[r.Intn(len(paths))])
					}
					if p == "" {
						continue
					}
					last := baseOf(p)
					to := strings.ToUpper(last[:1]) + last[1:]
					if to == last {
						to = strings.ToLower(last[:1]) + last[1:]
					}
					d.rename(p, joinPath(parentOf(p), to))
					say("%s gives %s other capitals: %s", d.name, p, to)
				case what < 9:
					p := paths[r.Intn(len(paths))]
					if at := d.spelled(p); at != "" {
						p = at
					} else if dir := d.spelled(parentOf(p)); dir != "" {
						p = joinPath(dir, baseOf(p))
					}
					write(d, p)
				case what == 9:
					if p := d.spelled(paths[r.Intn(len(paths))]); p != "" {
						text, _ := d.read(p)
						over[text] = true
						d.remove(p)
						say("%s deletes %s", d.name, p)
					}
				case what < 13:
					line(d, !cut[d])
					say("%s is offline: %v", d.name, cut[d])
				case what == 13:
					d.restart()
					say("%s starts again", d.name)
				default:
					_, err := d.s.Flush(testCtx(t), testNS)
					_, err2 := d.s.Apply(testCtx(t), testNS)
					say("%s sends and takes: %v", d.name, errors.Join(err, err2))
				}
			}
			for _, d := range ds {
				line(d, false)
			}
			say("all is well again")
			var errs []error
			for range 6 {
				errs = nil
				for _, d := range ds {
					_, err1 := d.s.Apply(testCtx(t), testNS)
					err2 := d.s.Rescan(testCtx(t), testNS)
					_, err3 := d.s.Flush(testCtx(t), testNS)
					if err := errors.Join(err1, err2, err3); err != nil {
						errs = append(errs, fmt.Errorf("%s: %w", d.name, err))
					}
				}
			}
			for _, err := range errs {
				t.Errorf("STUCK: %v", err)
			}
			want := ds[0].contents()
			for _, d := range ds[1:] {
				if got := d.contents(); !maps.Equal(got, want) {
					t.Errorf("SIDES: %s has\n  %v\nand %s\n  %v", ds[0].name, want, d.name, got)
				}
			}
			all := map[string]bool{}
			for _, d := range ds {
				for text := range textsIn(t, d.root) {
					all[text] = true
				}
				for text := range d.keptTexts() {
					all[text] = true
				}
			}
			for _, text := range slices.Sorted(maps.Keys(wrote)) {
				if !over[text] && !all[text] {
					t.Errorf("LOST: %q", text)
				}
			}
			for _, d := range ds {
				if names := d.s.PendingPaths(testNS); len(names) > 0 {
					t.Errorf("WAITS: %s %q", d.name, names)
				}
			}
			if t.Failed() {
				t.Logf("%d lines of the story:\n  %s", len(told), strings.Join(told, "\n  "))
				t.Logf("trace:\n%s", strings.Join(zzSaid[name], "\n"))
			}
		})
	}
}
