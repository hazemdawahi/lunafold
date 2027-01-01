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
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Two spellings of one name within one pull, on a disk that takes them for one place (state.md §5.3, D-1761).

// Beta did not hear of anything for a while, and its person worked on a file. Alpha wrote the same file and gave it, or the folder above it, other
// capitals. So both names come in one pull. In the end both have the file under the new name with Alpha's last text, and what Beta wrote beside it.
func TestBothNamesOfAFileComeAtOnce(t *testing.T) {
	onOnePlace(t)
	const file, other = "work/notes.txt", "work/Notes.txt"
	for _, tc := range []struct {
		name        string
		alpha, beta func(d *device)
		at          string         // the file in the end
		want        map[string]int // all texts in the end
	}{
		{"both wrote it", func(a *device) {
			a.write(file, "alpha")
			a.flush()
			a.rename(file, other)
		}, func(b *device) { b.write(file, "beta") }, other, map[string]int{"alpha": 1, "beta": 1}},
		{"both wrote it, and the name came with the text", func(a *device) {
			a.write(file, "alpha")
			a.rename(file, other)
		}, func(b *device) { b.write(file, "beta") }, other, map[string]int{"alpha": 1, "beta": 1}},
		{"both wrote the same", func(a *device) {
			a.write(file, "alpha")
			a.flush()
			a.rename(file, other)
		}, func(b *device) { b.write(file, "alpha") }, other, map[string]int{"alpha": 1}},
		{"both wrote the same, and the name came with the text", func(a *device) {
			a.write(file, "alpha")
			a.rename(file, other)
		}, func(b *device) { b.write(file, "alpha") }, other, map[string]int{"alpha": 1}},
		{"Alpha wrote it twice", func(a *device) {
			a.write(file, "alpha")
			a.flush()
			a.write(file, "alpha again")
			a.rename(file, other)
		}, func(b *device) { b.write(file, "beta") }, other, map[string]int{"alpha again": 1, "beta": 1}},
		{"there and back", func(a *device) {
			a.write(file, "alpha")
			a.flush()
			a.rename(file, other)
			a.flush()
			a.rename(other, file)
		}, func(b *device) { b.write(file, "beta") }, file, map[string]int{"alpha": 1, "beta": 1}},
		{"there and back, with another text each time", func(a *device) {
			a.write(file, "alpha")
			a.flush()
			a.write(file, "alpha 2")
			a.rename(file, other)
			a.flush()
			a.write(other, "alpha 3")
			a.rename(other, file)
		}, func(b *device) { b.write(file, "beta") }, file, map[string]int{"alpha 3": 1, "beta": 1}},
		{"its folder got other capitals too", func(a *device) {
			a.write(file, "alpha")
			a.flush()
			a.rename("work", "Work")
			a.flush()
			a.rename("Work/notes.txt", "Work/Notes.txt")
		}, func(b *device) { b.write(file, "beta") }, "Work/Notes.txt", map[string]int{"alpha": 1, "beta": 1}},
		{"Beta gave it other capitals", func(a *device) {
			a.write(file, "alpha")
			a.flush()
			a.rename("work", "Work")
			a.flush()
			a.rename("Work/notes.txt", "Work/NOTES.txt")
		}, func(b *device) { b.rename(file, other) }, "Work/NOTES.txt", map[string]int{"alpha": 1, "one": 1}},
	} {
		bothWays(t, func(t *testing.T, index bool) {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				c, a, b := two(t, map[string]string{file: "one"})
				tc.beta(b)
				tc.alpha(a)
				if a.flush(); index {
					b.relists()
				}
				b.apply()
				waits, err := untilCalm(t, b, a)
				if len(waits) > 0 || err != nil {
					t.Errorf("it never comes to rest: %q still waits, %v", waits, err)
				}
				if en, ok := c.entry(tc.at); !ok || c.textOf(&en) != a.mustText(tc.at) {
					t.Errorf("the hub has %q, want %s with the last text", c.remotePaths(""), tc.at)
				}
				for _, d := range []*device{a, b} {
					d.wantTexts("", tc.want)
					if got := d.spelled(tc.at); got != tc.at {
						t.Errorf("%s has the file as %q, want %q", d.name, got, tc.at)
					}
				}
				if t.Failed() {
					t.Logf("the hub has %q\nAlpha %q\nBeta %q", c.remotePaths(""), a.contents(), b.contents())
				}
			})
		})
	}
}

// whileItSends has other do something and send it at the moment when the next commit of d is on its way, so d hears of it by the hub's answer.
func (d *device) whileItSends(other *device, then func()) {
	done := false
	d.onCommit(func(contract.CommitRequest) error {
		if !done {
			done = true
			then()
			_, _ = other.s.Flush(testCtx(other.t), testNS)
		}
		return nil
	})
}

// Beta's clock is ahead. Both give a name the same capitals, and Alpha is a moment quicker. So the delete of the old name by Beta finds nothing at the
// hub, and Beta keeps it as its own, with a late number. Then Alpha takes the old capitals back, and Beta chooses new ones at the same time. What the
// hub has under the old name comes to Beta then, although the disk opens its own file there, and both end with the same name.
func TestTheHubHasANameThatIsAnotherOneHere(t *testing.T) {
	onOnePlace(t)
	for _, tc := range []struct{ name, old, both, mine, back string }{
		{"a file", "work/notes.txt", "work/Notes.txt", "work/Notes.txt", "work/NOTES.txt"},
		{"a folder", "work/plan", "work/Plan", "work/Plan", "work/PLAN"},
		{"a folder, and then the one above it", "work/plan", "work/Plan", "work", "Work"},
	} {
		bothWays(t, func(t *testing.T, index bool) {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				c := newCluster(t)
				files := map[string]string{"work/notes.txt": "notes", "work/plan/one.txt": "one", "work/plan/below/two.txt": "two"}
				a := c.device("Alpha", contract.DeviceLaptop, withFiles(files))
				b := c.device("Beta", contract.DeviceLaptop, withClock(skewed{contract.SystemClock, 5 * time.Minute}))
				rounds(2, a, b)
				b.rename(tc.old, tc.both)
				b.whileItSends(a, func() { a.rename(tc.old, tc.both) })
				b.flush()
				a.apply()
				b.rename(tc.mine, tc.back)
				b.whileItSends(a, func() { a.rename(tc.both, tc.old) })
				_, _ = b.s.Flush(testCtx(t), testNS)
				b.onCommit(nil)
				if index {
					b.relists()
				}
				if waits, err := untilCalm(t, b, a); len(waits) > 0 || err != nil {
					t.Errorf("it never comes to rest: %q still waits, %v", waits, err)
				}
				if x, y := a.contents(), b.contents(); !maps.Equal(x, y) {
					t.Errorf("Alpha has %v\nand Beta has %v", x, y)
				}
				for _, d := range []*device{a, b} {
					d.wantTexts("", map[string]int{"notes": 1, "one": 1, "two": 1})
				}
				if t.Failed() {
					t.Logf("the hub has %q", c.remotePaths(""))
				}
			})
		})
	}
}

// untilCalm has the machines go on until nothing waits on any of them, for half a minute at most: what the hub refused is tried again a moment later,
// once the pull has brought what it meant. It gives what still waits then, and the errors of the last round.
func untilCalm(t *testing.T, ds ...*device) (waits []string, err error) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		for range 3 {
			waits, err = nil, nil
			for _, d := range ds {
				_, err1 := d.s.Apply(testCtx(t), testNS)
				err2 := d.s.Rescan(testCtx(t), testNS)
				_, err3 := d.s.Flush(testCtx(t), testNS)
				if one := errors.Join(err1, err2, err3); one != nil {
					err = errors.Join(err, fmt.Errorf("%s: %w", d.name, one))
				}
				for _, p := range d.s.PendingPaths(testNS) {
					waits = append(waits, d.name+" "+p)
				}
			}
		}
		if len(waits) == 0 && err == nil || time.Now().After(end) {
			return waits, err
		}
	}
}

// mustText is what d has at p, "" when there is nothing.
func (d *device) mustText(p string) string {
	text, _ := d.read(p)
	return text
}

// spelled is how d's disk spells p, "" when nothing is there.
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

// Random stories of two or three machines on disks that take two spellings of a name for one place, some with a clock that is ahead: people give folders
// and files other capitals, save, delete, go offline and start again. Then all is well again: all have the same under the same names, no text is
// gone that nobody replaced or deleted, and nothing waits. LUNAFOLD_TEST_SEED is the first story, LUNAFOLD_TEST_SEEDS how many there are.
func TestCapitalsInAnyOrder(t *testing.T) {
	onOnePlace(t)
	seeds, first := 40, int64(1)
	if n, err := strconv.Atoi(os.Getenv("LUNAFOLD_TEST_SEEDS")); err == nil {
		seeds = n
	}
	if n, err := strconv.ParseInt(os.Getenv("LUNAFOLD_TEST_SEED"), 10, 64); err == nil {
		first = n
	}
	for seed := first; seed < first+int64(seeds); seed++ {
		t.Run(fmt.Sprintf("s%de", seed), func(t *testing.T) {
			t.Parallel()
			capitalStory(t, rand.New(rand.NewSource(seed)), seed%2 == 0, seed%3 > 0)
		})
	}
}

func capitalStory(t *testing.T, r *rand.Rand, server, repository bool) {
	c := newCluster(t)
	clock := func() deviceOption {
		return withClock(skewed{contract.SystemClock, time.Duration(max(0, r.Intn(5)-2)) * 3 * time.Minute})
	}
	ds := []*device{c.device("Alpha", contract.DeviceLaptop, clock()), c.device("Beta", contract.DeviceLaptop, clock())}
	if server {
		ds = append(ds, c.device("Box", contract.DeviceMachine, clock()))
	}
	var mu gosync.Mutex
	var told []string
	say := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		told = append(told, fmt.Sprintf(format, args...))
	}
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
	files, folders := []string{"c/f0.txt", "c/d/f1.txt", "c/d/e/f2.txt"}, []string{"c", "c/d", "c/d/e"}
	for _, p := range files {
		write(ds[0], p)
	}
	if repository { // without any git: only its files
		id := objectID("base")
		ds[0].write("c/d/"+objectPath(id), "zlib bytes of "+id)
		for p, text := range map[string]string{"HEAD": "ref: refs/heads/main\n", "refs/heads/main": id + "\n", "refs/tags/v1": id + "\n"} {
			ds[0].write("c/d/.git/"+p, text)
		}
	}
	rounds(2, ds...)
	for _, d := range ds {
		d.hook(func(st *testStorage) {
			st.onCommitted = func(req contract.CommitRequest, res contract.CommitResult) {
				var what []string
				for _, ch := range req.Changes {
					what = append(what, string(ch.Op)+" "+ch.Path)
				}
				say("   %s commits %d: %q", d.name, res.Seq, what)
			}
		})
	}
	cut := map[*device]bool{}
	line := func(d *device, off bool) {
		cut[d] = off
		d.hook(func(st *testStorage) {
			if st.onAsk = nil; off {
				st.onAsk = func() error { return contract.NewError(contract.CodeUnavailable, "the line is cut") }
			}
		})
	}
	step := func(d *device, what int) { // what a person does in the folder of d: below 10
		switch {
		case what < 6:
			p := d.spelled(folders[r.Intn(len(folders))])
			if what == 5 {
				p = d.spelled(files[r.Intn(len(files))])
			}
			if p == "" {
				return
			}
			last := baseOf(p)
			to := strings.ToUpper(last[:1]) + last[1:]
			if to == last {
				to = strings.ToLower(last[:1]) + last[1:]
			}
			d.rename(p, joinPath(parentOf(p), to))
			say("%s gives %s other capitals: %s", d.name, p, to)
		case what < 9:
			p := files[r.Intn(len(files))]
			if at := d.spelled(p); at != "" {
				p = at
			} else if dir := d.spelled(parentOf(p)); dir != "" {
				p = joinPath(dir, baseOf(p))
			}
			write(d, p)
		case what == 9:
			if p := d.spelled(files[r.Intn(len(files))]); p != "" {
				over[d.mustText(p)] = true
				d.remove(p)
				say("%s deletes %s", d.name, p)
			}
		}
	}
	for range 5 + r.Intn(14) {
		d := ds[r.Intn(len(ds))]
		switch what := r.Intn(24); {
		case what < 10:
			step(d, what)
		case what < 13:
			line(d, !cut[d])
			say("%s is offline: %v", d.name, cut[d])
		case what == 13:
			d.restart()
			say("%s starts again", d.name)
		default:
			if o := ds[r.Intn(len(ds))]; what > 18 && o != d { // another one is quicker than the commit of d
				n := 1 + r.Intn(2)
				d.whileItSends(o, func() {
					say("%s sends, and meanwhile:", d.name)
					for range n {
						step(o, r.Intn(10))
					}
				})
			}
			_, err := d.s.Flush(testCtx(t), testNS)
			d.onCommit(nil)
			_, err2 := d.s.Apply(testCtx(t), testNS)
			say("%s sends and takes: %v", d.name, errors.Join(err, err2))
		}
	}
	for _, d := range ds {
		line(d, false)
	}
	say("all is well again")
	waits, err := untilCalm(t, ds...)
	if err != nil {
		t.Errorf("STUCK: %v", err)
	}
	if len(waits) > 0 {
		t.Errorf("WAITS: %q", waits)
	}
	want, all := ds[0].contents(), map[string]bool{}
	for _, d := range ds {
		if got := d.contents(); !maps.Equal(got, want) {
			t.Errorf("SIDES: %s has\n  %v\nand %s\n  %v", ds[0].name, want, d.name, got)
		}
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
	if t.Failed() {
		mu.Lock()
		defer mu.Unlock()
		t.Logf("%d lines of the story:\n  %s", len(told), strings.Join(told, "\n  "))
	}
}
