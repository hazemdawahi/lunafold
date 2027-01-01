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
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// holdFile opens a file of a device as a program does that lets nobody delete or replace it; only a PC has that.
var holdFile func(t *testing.T, p string) (letGo func())

// The stories of TestCapitalsInAnyOrder against a hub that lies to one device after the other, with a server that writes and deletes, programs that
// hold files, kills, a hub that goes back and a machine that leaves the list. NAMES_B_MODES: letters of what is on (l lies, h holds, k kills, b back, m leaves).
func TestNamesBLyingHub(t *testing.T) {
	onOnePlace(t)
	seeds, first := 30, int64(1)
	if n, err := strconv.Atoi(os.Getenv("LUNAFOLD_TEST_SEEDS")); err == nil {
		seeds = n
	}
	if n, err := strconv.ParseInt(os.Getenv("LUNAFOLD_TEST_SEED"), 10, 64); err == nil {
		first = n
	}
	modes := os.Getenv("NAMES_B_MODES")
	if modes == "" {
		modes = "lhk"
	}
	var dead atomic.Bool
	saveGate = func(string) bool { return !dead.Load() }
	t.Cleanup(func() { saveGate = nil })
	for seed := first; seed < first+int64(seeds); seed++ {
		t.Run(fmt.Sprintf("s%de", seed), func(t *testing.T) {
			if !strings.Contains(modes, "k") {
				t.Parallel()
			}
			capitalLies(t, rand.New(rand.NewSource(seed)), seed%2 == 0, seed%5 == 0, modes, &dead)
		})
	}
}

func capitalLies(t *testing.T, r *rand.Rand, server, repository bool, modes string, dead *atomic.Bool) {
	on := func(m string) bool { return strings.Contains(modes, m) }
	c := newCluster(t)
	if on("m") {
		c.ownList()
	}
	clock := func() deviceOption {
		return withClock(skewed{contract.SystemClock, time.Duration(max(0, r.Intn(5)-2)) * 3 * time.Minute})
	}
	ds := []*device{c.device("Alpha", contract.DeviceLaptop, clock()), c.device("Beta", contract.DeviceLaptop, clock())}
	if server {
		ds = append(ds, c.device("Box", contract.DeviceMachine, clock()))
	}
	var leaver *device
	if on("m") {
		kind := contract.DeviceLaptop
		if r.Intn(2) == 0 {
			kind = contract.DeviceMachine
		}
		leaver = c.device("Carl", kind, clock())
		ds = append(ds, leaver)
	}
	isServer := func(d *device) bool { return d.kind == contract.DeviceMachine }
	var mu gosync.Mutex
	var told []string
	say := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		told = append(told, fmt.Sprintf(format, args...))
	}
	n, over, wrote, author := 0, map[string]bool{}, map[string]bool{}, map[string]*device{}
	replaced := func(d *device, was string) {
		if a := author[was]; a == nil || !isServer(d) || isServer(a) || a == leaver { // what a server takes from a person's text is in kept/files
			over[was] = true
		}
	}
	var texts []string
	write := func(d *device, p string) {
		n++
		text := fmt.Sprintf("text %d%s", n, strings.Repeat(".", n))
		if len(texts) > 0 && r.Intn(5) == 0 {
			text = texts[r.Intn(len(texts))] // the same as somebody else
		}
		if was, there := d.read(p); there && was != text {
			replaced(d, was)
		}
		if !wrote[text] {
			author[text] = d
			texts = append(texts, text)
		}
		wrote[text] = true
		if os.WriteFile(d.abs(p), []byte(text), 0o644) != nil { // a program holds it
			over[text] = true
			return
		}
		say("%s writes %q at %s", d.name, text, p)
	}
	files, folders := []string{"c/f0.txt", "c/d/f1.txt", "c/d/e/f2.txt"}, []string{"c", "c/d", "c/d/e"}
	ds[0].mkdir("c/d/e")
	for _, p := range files {
		write(ds[0], p)
	}
	if repository {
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
	held := map[*device]func(){}
	letGo := func(d *device) {
		if f := held[d]; f != nil {
			f()
			delete(held, d)
			say("%s: the program lets the file go", d.name)
		}
	}
	tryRename := func(d *device, p, to string) {
		for range 20 {
			if err := os.Rename(d.abs(p), d.abs(to)); err == nil {
				say("%s gives %s other capitals: %s", d.name, p, to)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		say("%s cannot rename %s", d.name, p)
	}
	step := func(d *device, what int) {
		switch {
		case what < 6:
			p := d.spelled(folders[r.Intn(len(folders))])
			if what >= 4 {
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
			tryRename(d, p, joinPath(parentOf(p), to))
		case what < 9:
			p := files[r.Intn(len(files))]
			if at := d.spelled(p); at != "" {
				p = at
			} else if dir := d.spelled(parentOf(p)); dir != "" {
				if p = joinPath(dir, baseOf(p)); r.Intn(2) == 0 { // anew, under the other spelling
					p = joinPath(dir, strings.ToUpper(baseOf(p)[:1])+baseOf(p)[1:])
				}
			} else {
				return
			}
			write(d, p)
		case what == 9:
			if p := d.spelled(files[r.Intn(len(files))]); p != "" {
				was := d.mustText(p)
				if os.Remove(d.abs(p)) == nil {
					replaced(d, was)
					say("%s deletes %s", d.name, p)
				}
			}
		}
	}
	// what the hub said before of any spelling of the files and their folders
	said := func() (items []contract.ChangeItem) {
		for _, rec := range c.base.Records(testNS, 0) {
			for _, it := range rec.Items {
				if low := strings.ToLower(it.Path); slices.Contains(files, low) || slices.Contains(folders, low) {
					items = append(items, it)
				}
			}
		}
		return items
	}
	words := func(it contract.ChangeItem) string {
		if it.Entry == nil {
			return "no " + it.Path
		}
		return fmt.Sprintf("%s v%d", it.Path, it.Entry.Version)
	}
	lie := func(d *device) {
		all := said()
		if len(all) == 0 {
			return
		}
		pick := func() contract.ChangeItem {
			if r.Intn(2) == 0 {
				return all[max(0, len(all)-1-r.Intn(6))]
			}
			return all[r.Intn(len(all))]
		}
		switch what := r.Intn(10); {
		case what < 4: // old and new ones in any order, beside something honest
			var items []contract.ChangeItem
			var said []string
			for range 1 + r.Intn(4) {
				it := pick()
				items, said = append(items, it), append(said, words(it))
			}
			stays := r.Intn(2) == 0
			d.lie(func(l *lies) {
				l.more = append(l.more, items...)
				for _, it := range items {
					if stays {
						l.instead[it.Path] = shownIn(it)
					}
				}
			})
			say("the hub will say to %s: %q, and stays with it: %v", d.name, said, stays)
			p := fmt.Sprintf("honest-%d.txt", c.base.Head(testNS))
			c.commitAs("dev_other", "Other", c.fileChange(p, p, contract.BaseAbsent()))
		case what < 7: // in the index
			it := pick()
			s := shownIn(it)
			if r.Intn(4) == 0 {
				s = shown{}
			}
			d.lie(func(l *lies) { l.instead[it.Path], l.expired = s, true })
			say("the index for %s has at %s now: %s (nothing: %v)", d.name, it.Path, words(it), s == shown{})
		case what < 8: // what comes at this name is never told
			it := pick()
			d.lie(func(l *lies) { l.instead[it.Path] = c.nowAt(it.Path) })
			say("%s hears no more of %s", d.name, it.Path)
		default:
			d.truth()
			say("the hub is honest to %s again", d.name)
		}
	}
	var was *fakes.Storage
	back, left := false, false
	for range 8 + r.Intn(18) {
		d := ds[r.Intn(len(ds))]
		if left && d == leaver {
			continue
		}
		switch what := r.Intn(36); {
		case what < 10:
			step(d, what)
		case what < 12:
			line(d, !cut[d])
			say("%s is offline: %v", d.name, cut[d])
		case what == 12:
			d.restart()
			say("%s starts again", d.name)
		case what < 19 && on("l"):
			lie(d)
		case what < 21 && on("h") && holdFile != nil:
			if held[d] != nil {
				letGo(d)
			} else if p := d.spelled(files[r.Intn(len(files))]); p != "" {
				held[d] = holdFile(t, d.abs(p))
				say("%s: a program holds %s", d.name, p)
			}
		case what < 23 && on("k"):
			at := 1 + r.Intn(6) // the questions that the hub still answers
			d.hook(func(st *testStorage) {
				st.onAsk = func() error {
					if at--; at < 0 {
						dead.Store(true)
						return contract.NewError(contract.CodeUnavailable, "the program is dead")
					}
					return nil
				}
			})
			if r.Intn(2) == 0 {
				_, _ = d.s.Flush(testCtx(t), testNS)
			} else {
				_, _ = d.s.Apply(testCtx(t), testNS)
			}
			dead.Store(true)
			d.stop()
			line(d, false)
			dead.Store(false)
			d.start()
			say("%s was killed and starts again", d.name)
		case what == 23 && on("b") && was == nil:
			was = c.base.Copy()
			say("the hub is saved")
		case what == 24 && on("b") && was != nil && !back:
			back = true
			c.goesBack(was, ds...)
			say("the hub goes back")
		case what == 25 && on("m") && !left:
			left = true
			for text, a := range author { // its own texts are nobody's here
				if a == leaver {
					over[text] = true
				}
			}
			line(leaver, true)
			c.signs.takeOff(ds[0].id, leaver.id)
			for _, o := range ds[:len(ds)-1] {
				o.s.ListsChanged()
			}
			say("Carl leaves the list")
		default:
			if o := ds[r.Intn(len(ds))]; what > 28 && o != d && !(left && o == leaver) { // another one is quicker than the commit of d
				n, times := 1+r.Intn(2), 1+r.Intn(3)
				d.onCommit(func(contract.CommitRequest) error {
					if times--; times >= 0 {
						say("%s sends, and meanwhile:", d.name)
						for range n {
							step(o, r.Intn(10))
						}
						_, _ = o.s.Flush(testCtx(t), testNS)
					}
					return nil
				})
			}
			_, err := d.s.Flush(testCtx(t), testNS)
			d.onCommit(nil)
			_, err2 := d.s.Apply(testCtx(t), testNS)
			say("%s sends and takes: %v", d.name, errors.Join(err, err2))
		}
	}
	if left {
		leaver.stop()
		ds = ds[:len(ds)-1]
	}
	gone := func(when string) { // looked at while the hub still lies, too
		all := map[string]bool{}
		for _, d := range ds {
			for text := range textsIn(t, d.root) {
				all[text] = true
			}
			for text := range d.keptTexts() {
				all[text] = true
			}
		}
		inHub := map[string]bool{}
		for _, rec := range c.base.Records(testNS, 0) {
			for _, it := range rec.Items {
				if it.Entry != nil && it.Entry.Kind == contract.EntryFile {
					inHub[c.textOf(it.Entry)] = true
				}
			}
		}
		for _, text := range texts {
			if !over[text] && !all[text] {
				t.Errorf("LOST %s: %q of %s, the hub has it in its older versions: %v", when, text, author[text].name, inHub[text])
			}
		}
	}
	for _, d := range ds {
		letGo(d)
		line(d, false)
	}
	gone("before the end")
	say("all is well again")
	state := func(d *device) (out []string) { // what the engine believes of the files and folders of the story
		d.inEngine(func(e *engine) {
			for _, p := range slices.Sorted(maps.Keys(e.recs)) {
				if r := e.recs[p]; slices.Contains(files, strings.ToLower(p)) || slices.Contains(folders, strings.ToLower(p)) {
					out = append(out, fmt.Sprintf("%s v%d here=%v", p, r.Version, r.observed()))
				}
			}
			for p := range e.deferred {
				out = append(out, "waits "+p)
			}
		})
		return out
	}
	for _, d := range ds {
		say("%s before its start: %q", d.name, state(d))
		d.restart()
		say("%s after its start, and the hub lies on: %q", d.name, state(d))
		d.truth()
		d.lie(func(l *lies) { l.expired = true })
	}
	waits, err := untilCalm(t, ds...)
	if err != nil {
		t.Errorf("STUCK: %v", err)
	}
	if len(waits) > 0 {
		t.Errorf("WAITS: %q", waits)
	}
	want := ds[0].contents()
	for _, d := range ds {
		if got := d.contents(); !maps.Equal(got, want) {
			t.Errorf("SIDES: %s has\n  %v\nand %s\n  %v", ds[0].name, want, d.name, got)
		}
	}
	gone("at the end")
	if t.Failed() {
		for _, d := range ds {
			t.Logf("%s keeps %v", d.name, slices.Sorted(maps.Keys(d.keptTexts())))
		}
		t.Logf("the hub has %q", c.remotePaths(""))
		mu.Lock()
		defer mu.Unlock()
		t.Logf("%d lines of the story:\n  %s", len(told), strings.Join(told, "\n  "))
	}
}
