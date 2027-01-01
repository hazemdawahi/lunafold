package sync

import (
	"fmt"
	"io/fs"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Random stories with names that a disk cannot hold beside ordinary ones: a Linux computer (its commits), a Windows PC and a second
// computer with the test's own disk. Quiet stories sync after each step, so the hub has to be exactly what the people made. In the
// others up to four steps meet each other, and no text may be lost that nobody replaced or deleted.
//
//	LUNAFOLD_NAMES_FROM=17 LUNAFOLD_NAMES_SEEDS=1 go test -run '^TestStoriesOfNames$' ./internal/sync/
func TestStoriesOfNames(t *testing.T) {
	number := func(name string, or int) int {
		if v, err := strconv.Atoi(os.Getenv("LUNAFOLD_NAMES_" + name)); err == nil {
			return v
		}
		return or
	}
	from, seeds, steps := number("FROM", 1), number("SEEDS", 12), number("STEPS", 25)
	folds := diskOpens(t, "a", "A")
	odd := diskRefuses(t, "ref\u0378.txt")
	for seed := from; seed < from+seeds; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			w := newNames(t, int64(seed), folds, odd)
			for i := range steps {
				w.at = i
				n := 1
				if !w.quiet {
					n = 1 + w.r.Intn(4)
				}
				w.dead = map[string]bool{}
				before := w.texts()
				for range n {
					w.step()
				}
				w.settle()
				w.check(before)
				if number("SHOW", 0) > 0 {
					w.show()
				}
				if len(w.bad) > 0 {
					break
				}
			}
			t.Logf("COUNTS %v", w.counts)
			if len(w.bad) > 0 {
				t.Errorf("seed %d (quiet %v, twins %v):\n  %s\nthe story:\n  %s", seed, w.quiet, w.twins, strings.Join(w.bad, "\n  "), strings.Join(w.trace, "\n  "))
			}
		})
	}
}

type names struct {
	t                        *testing.T
	r                        *rand.Rand
	c                        *cluster
	pc, other                *device
	quiet, twins, folds, odd bool
	loose                    bool              // after a step whose outcome is not one thing: only the texts count
	files                    map[string]string // what the hub has to have
	dead                     map[string]bool   // texts that somebody replaced or deleted where he saw them
	made                     map[string]string // text → where it was written, of this round
	gone                     []string          // paths that were deleted, for bringing them back
	was                      map[string]string
	n, at                    int
	bad, trace               []string
	counts                   map[string]int
	stale                    map[string]bool
	seen                     map[*device]int
}

func newNames(t *testing.T, seed int64, folds, odd bool) *names {
	w := &names{t: t, r: rand.New(rand.NewSource(seed)), c: newCluster(t), folds: folds, odd: odd, files: map[string]string{}, was: map[string]string{},
		dead: map[string]bool{}, made: map[string]string{}, counts: map[string]int{}, stale: map[string]bool{}, seen: map[*device]int{}}
	w.quiet, w.twins = seed%3 != 0, seed%4 != 0
	opts := []deviceOption{}
	if w.twins {
		w.c.base.SetCaseInsensitive(testNS, false)
		opts = append(opts, withCaseSensitiveSpace())
	}
	w.linux(map[string]string{"src/ok.c": w.text(), "a.py": w.text(), "stays.txt": w.text()}, nil)
	w.pc = w.c.device("PC", contract.DeviceLaptop, append(opts, onWindowsDisk())...)
	w.other = w.c.device("Other", contract.DeviceLaptop, opts...)
	w.settle()
	w.check(nil)
	return w
}

func (w *names) say(format string, args ...any) {
	w.trace = append(w.trace, fmt.Sprintf("%2d ", w.at)+fmt.Sprintf(format, args...))
}
func (w *names) fail(format string, args ...any) {
	if len(w.bad) < 12 {
		w.bad = append(w.bad, fmt.Sprintf("step %d: ", w.at)+fmt.Sprintf(format, args...))
	}
}
func (w *names) text() string { w.n++; return fmt.Sprintf("text %d", w.n) }

func (w *names) texts() map[string]bool {
	out := map[string]bool{}
	for _, s := range w.hub() {
		out[s] = true
	}
	return out
}

// hub are the files of the hub with their texts.
func (w *names) hub() map[string]string {
	out := map[string]string{}
	for _, p := range w.c.remotePaths("") {
		if e := w.c.mustEntry(p); e.Kind == contract.EntryFile {
			out[p] = w.c.remoteContent(p)
		}
	}
	return out
}

var (
	goodNames = []string{"a.py", "b.txt", "notes.md", "lib/x.py", "src/ok.c", "src/more.c", "src/deep/z.txt"}
	twinNames = []string{"README.md", "readme.md", "Readme.md", "src/Main.c", "src/main.c", "Docs/one.md", "docs/two.md", "docs/one.md", "LIB/x.py", "lib/X.py"}
	badNames  = []string{"nul", "src/aux.c", "a:b.txt", "end.", "sp ", "con/deep/f.txt", "con/g.txt", "src/COM1.log", "what?.md", "src/deep/PRN", "docs/aux.md", "lib/tail. "}
)

func (w *names) pick() string {
	pools := [][]string{goodNames, badNames, badNames}
	if w.twins {
		pools = append(pools, twinNames, twinNames, twinNames, twinNames[:3])
	}
	if w.odd { // the same story on every system
		pools = append(pools, []string{"ref\u0378.txt", "src/ref\u0378.c"})
	} else {
		pools = append(pools, badNames[:2])
	}
	pool := pools[w.r.Intn(len(pools))]
	return pool[w.r.Intn(len(pool))]
}

// fits reports whether the hub can have a file p beside what it has: no file where a folder has to be.
func (w *names) fits(p string) bool {
	hub := w.hub()
	for q := range hub {
		if q != p && (isUnder(p, q) || isUnder(q, p)) {
			return false
		}
		if !w.twins && q != p && strings.EqualFold(q, p) {
			return false
		}
	}
	if !w.twins { // a folder in other letters is a conflict there too
		for _, q := range w.c.remotePaths("") {
			for a := p; a != ""; a = parentOf(a) {
				if q != a && strings.EqualFold(q, a) {
					return false
				}
			}
		}
	}
	return true
}

// linux commits what a Linux computer has: put and gone at once, as one look at its disk sends them.
func (w *names) linux(put map[string]string, gone []string) {
	var changes []contract.Change
	hub := w.hub()
	for _, p := range gone {
		changes = append(changes, contract.Delete(p, contract.BaseVersion(w.c.mustEntry(p).Version), false))
		w.dead[hub[p]] = true
	}
	for _, p := range slices.Sorted(maps.Keys(put)) {
		base := contract.BaseAbsent()
		if e, ok := w.c.entry(p); ok {
			base = contract.BaseVersion(e.Version)
			w.dead[hub[p]] = true
		}
		changes = append(changes, w.c.fileChange(p, put[p], base))
	}
	for _, s := range put {
		delete(w.dead, s)
	}
	w.c.commitAs("dev_linux", "Linux", changes...)
	for _, p := range gone {
		w.was[p] = w.files[p]
		w.gone = append(w.gone, p)
		delete(w.files, p)
	}
	maps.Copy(w.files, put)
}

func (w *names) some(m map[string]string) string {
	all := slices.DeleteFunc(slices.Sorted(maps.Keys(m)), func(p string) bool { return p == "stays.txt" })
	if len(all) == 0 {
		return ""
	}
	return all[w.r.Intn(len(all))]
}

func (w *names) step() {
	k := w.r.Intn(20)
	hub := w.hub()
	switch {
	case k < 5: // Linux writes a file, a new one or a new version
		p := w.pick()
		if !w.fits(p) {
			return
		}
		s := w.text()
		if q := w.twinOf(p, hub); q != "" && w.r.Intn(3) == 0 && hub[p] == "" {
			s = hub[q] // the same text under both names
			w.say("Linux: %q with the text of %q", p, q)
			w.counts["same text"]++
		} else {
			w.say("Linux: %q = %s", p, s)
		}
		w.counts["write"]++
		w.linux(map[string]string{p: s}, nil)
	case k < 8: // Linux renames
		p, to := w.some(hub), w.pick()
		if p == "" || p == to || hub[to] != "" {
			return
		}
		s := hub[p]
		if q, _, _ := strings.Cut(p, "/"); isUnder(to, p) || isUnder(p, to) || q == to || !w.fits(to) {
			return
		}
		w.say("Linux: %q becomes %q", p, to)
		w.counts["rename"]++
		if w.r.Intn(2) == 0 {
			w.linux(map[string]string{to: s}, []string{p})
			return
		}
		w.linux(map[string]string{to: s}, nil) // in two parts
		w.linux(nil, []string{p})
		delete(w.dead, s)
	case k < 10: // Linux deletes
		if p := w.some(hub); p != "" && len(hub) > 2 {
			w.say("Linux deletes %q", p)
			w.counts["delete"]++
			w.linux(nil, []string{p})
		}
	case k < 11: // and brings back
		if len(w.gone) > 0 {
			p := w.gone[w.r.Intn(len(w.gone))]
			if hub[p] == "" && w.fits(p) && w.was[p] != "" {
				w.say("Linux brings %q back", p)
				w.counts["back"]++
				w.linux(map[string]string{p: w.was[p]}, nil)
			}
		}
	case k < 14: // twins swap: the texts, as two renames over a third name end
		for p := range hub {
			if q := w.twinOf(p, hub); q != "" && hub[p] != hub[q] {
				w.say("Linux swaps %q and %q", p, q)
				w.counts["swap"]++
				a, b := hub[p], hub[q]
				w.linux(map[string]string{p: b, q: a}, nil)
				delete(w.dead, a)
				delete(w.dead, b)
				return
			}
		}
	case k < 19:
		w.person([]*device{w.pc, w.other}[w.r.Intn(2)])
	default:
		d := []*device{w.pc, w.other}[w.r.Intn(2)]
		w.say("%s starts again", d.name)
		d.restart()
	}
}

func (w *names) twinOf(p string, m map[string]string) string {
	for _, q := range slices.Sorted(maps.Keys(m)) {
		if q != p && strings.EqualFold(p, q) {
			return q
		}
	}
	return ""
}

// disk are the files of a device by the names that its disk gives them.
func (w *names) disk(d *device) map[string]string {
	out := map[string]string{}
	err := filepath.WalkDir(d.root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.Type().IsRegular() {
			rel, _ := filepath.Rel(d.root, p)
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[filepath.ToSlash(rel)] = string(b)
		}
		return nil
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

// person does something on the disk of a computer.
func (w *names) person(d *device) {
	disk := w.disk(d)
	p := w.some(disk)
	if p == "" {
		return
	}
	free := func(q string) bool { return !d.exists(q) && w.fits(q) }
	switch w.r.Intn(6) {
	case 0, 1:
		s := w.text()
		w.say("%s edits %q = %s", d.name, p, s)
		w.counts["edit"]++
		w.dead[disk[p]] = true
		d.write(p, s)
		w.files[p] = s
	case 2:
		if len(disk) < 3 {
			return
		}
		w.say("%s deletes %q", d.name, p)
		w.counts["delete on a computer"]++
		w.dead[disk[p]] = true
		d.remove(p)
		w.was[p], w.gone = disk[p], append(w.gone, p)
		delete(w.files, p)
	case 3:
		to := goodNames[w.r.Intn(len(goodNames))]
		if !free(to) || isUnder(to, p) || w.files[to] != "" {
			return
		}
		w.say("%s renames %q to %q", d.name, p, to)
		w.counts["rename on a computer"]++
		if err := os.MkdirAll(filepath.Dir(d.abs(to)), 0o755); err != nil {
			w.t.Fatal(err)
		}
		if err := renameDir(d.abs(p), d.abs(to)); err != nil {
			w.t.Fatal(err)
		}
		delete(w.files, p)
		for q, s := range w.disk(d) { // a folder in other letters can stand there
			if s == disk[p] && strings.EqualFold(q, to) {
				to = q
			}
		}
		w.files[to] = disk[p]
	case 4: // other letters only
		if !w.folds || !w.twins {
			return
		}
		for _, to := range twinNames {
			if to != p && strings.EqualFold(p, to) && parentOf(to) == parentOf(p) {
				w.say("%s renames %q to %q, which it does not have", d.name, p, to)
				w.counts["other letters"]++
				if err := renameDir(d.abs(p), d.abs(to)); err != nil {
					w.t.Fatal(err)
				}
				if w.files[to] != "" { // it meets another file of that name: both texts stay, the names are not told
					w.loose = true
					w.counts["other letters over a twin"]++
					w.files[to+" of before"] = w.files[to] // it can be the text of a third file too
				}
				delete(w.files, p)
				w.files[to] = disk[p]
				return
			}
		}
	case 5: // a folder goes, or gets another name
		dir := parentOf(p)
		if dir == "" {
			return
		}
		if w.r.Intn(2) == 0 {
			w.say("%s deletes the folder %q", d.name, dir)
			w.counts["folder deleted"]++
			for q, s := range disk {
				if isUnder(q, dir) {
					w.dead[s] = true
					delete(w.files, q)
				}
			}
			d.remove(dir)
			return
		}
		to := "moved" + strconv.Itoa(w.n)
		w.n++
		w.say("%s renames the folder %q to %q", d.name, dir, to)
		w.counts["folder renamed"]++
		if err := renameDir(d.abs(dir), d.abs(to)); err != nil {
			w.t.Fatal(err)
		}
		w.loose = true // what the computer does not have stays at the old place or goes along
	}
}

func (w *names) settle() {
	last := ""
	for range 8 {
		for _, d := range []*device{w.pc, w.other} {
			d.rescan()
			d.flush()
			d.apply()
		}
		now := fmt.Sprint(w.hub(), w.disk(w.pc), w.disk(w.other))
		if now == last {
			return
		}
		last = now
	}
	w.fail("it never comes to rest")
}

func (w *names) check(before map[string]bool) {
	hub := w.hub()
	for _, d := range []*device{w.pc, w.other} {
		all := d.st.requests()
		if w.seen[d] > len(all) {
			w.seen[d] = 0
		}
		for _, req := range all[w.seen[d]:] {
			for _, ch := range req.Changes {
				w.say("   %s sends %s %q%s", d.name, ch.Op, ch.Path, map[bool]string{true: " after version " + fmt.Sprint(baseOfChange(ch))}[ch.Base != nil])
			}
		}
		w.seen[d] = len(all)
	}
	have := map[string]int{}
	for p, s := range hub {
		have[s]++
		if s == "" {
			w.fail("EMPTY %q in the hub", p)
		}
	}
	if w.quiet && !w.loose {
		for p, s := range w.files {
			if got, ok := hub[p]; !ok {
				w.fail("LOST %q (%s) is not in the hub", p, s)
			} else if got != s {
				w.fail("OLD %q has %q in the hub, want %s", p, got, s)
			}
		}
		for p, s := range hub {
			if _, ok := w.files[p]; !ok {
				w.fail("MORE %q (%s) in the hub", p, s)
			}
		}
	}
	for s := range before {
		if !w.dead[s] && have[s] == 0 {
			w.fail("LOST the text %s of before", s)
		}
	}
	for p, s := range w.files {
		if !w.dead[s] && have[s] == 0 {
			w.fail("LOST the text %s, written into %q", s, p)
		}
	}
	if w.loose && w.quiet { // the folder that moved, or the file that met its twin: nothing twice
		for s, n := range have {
			if want := w.times(s); n > max(want, 1) {
				w.fail("TWICE %s: %d times", s, n)
			}
		}
	}
	w.files, w.loose = hub, false
	for _, d := range []*device{w.pc, w.other} {
		w.checkDisk(d, hub)
	}
}

func baseOfChange(ch contract.Change) any {
	if ch.Base.Version != nil {
		return *ch.Base.Version
	}
	return "none"
}

func (w *names) times(s string) (n int) {
	for _, x := range w.files {
		if x == s {
			n++
		}
	}
	return n
}

func (w *names) checkDisk(d *device, hub map[string]string) {
	disk := w.disk(d)
	windows := d == w.pc || runtime.GOOS == "windows"
	named := map[string]string{}
	for _, n := range d.s.NotHereIn(testNS, "") {
		named[n.Path] = n.Rule
	}
	above := func(p string) (string, string) {
		for a := p; a != ""; a = parentOf(a) {
			if rule, ok := named[a]; ok {
				return a, rule
			}
		}
		return "", ""
	}
	for p, s := range hub {
		got, here := disk[p]
		at, rule := above(p)
		_, never := windowsName(p)
		never = map[bool]string{true: never}[windows]
		if w.odd && strings.Contains(p, "\u0378") {
			never = "disk_refused"
		}
		switch {
		case here && got != s:
			w.fail("%s has %q in %q, the hub %q", d.name, got, p, s)
		case here && rule != "":
			w.fail("%s has %q and still names it (%s, %s)", d.name, p, at, rule)
		case !here && rule == "":
			w.fail("SILENT %s does not have %q and does not name it", d.name, p)
		case !here && never != "" && rule != never && rule != "name_collision":
			w.fail("%s names %q with %s, want %s", d.name, p, rule, never)
		case !here && never == "" && rule != "name_collision":
			w.fail("%s does not have %q: %s", d.name, p, rule)
		case !here && never == "" && w.freePlace(d, disk, p):
			w.fail("STUCK %s does not have %q (%s), although nothing on its disk is in the way", d.name, p, rule)
		}
		if !here {
			w.counts["missing "+rule]++
		}
	}
	for p, s := range disk {
		if _, ok := hub[p]; !ok {
			w.fail("%s has %q (%s), which the hub does not have", d.name, p, s)
		}
	}
	for p, rule := range named {
		if !slices.ContainsFunc(slices.Collect(maps.Keys(hub)), func(q string) bool { return isUnder(q, p) }) {
			if _, folder := w.c.entry(p); !folder {
				w.counts["STALE "+rule]++
				if !w.stale[d.name+p] {
					w.stale[d.name+p] = true
					w.say("STALE %s names %q (%s), which nobody has any more", d.name, p, rule)
					d.restart()
					d.rescan()
					if slices.ContainsFunc(d.s.NotHereIn(testNS, ""), func(n contract.NotHere) bool { return n.Path == p }) {
						w.counts["STALE after a restart too "+rule]++
					}
				}
			}
		}
	}
}

// under is the folder that the disk opens at p, "" for none.
func (w *names) under(d *device, p string) string {
	if st, err := os.Stat(d.abs(p)); err != nil || !st.IsDir() {
		return ""
	}
	return p
}

// freePlace reports whether no entry of the disk stands in the way of p under other letters.
func (w *names) freePlace(d *device, disk map[string]string, p string) bool {
	if !w.folds {
		return true
	}
	for a := p; a != ""; a = parentOf(a) { // an empty folder too
		for _, n := range d.names(w.under(d, parentOf(a))) {
			if n != baseOf(a) && strings.EqualFold(n, baseOf(a)) {
				return false
			}
		}
	}
	return !slices.ContainsFunc(slices.Collect(maps.Keys(disk)), func(q string) bool {
		if strings.EqualFold(p, q) {
			return true
		}
		for a, b := parentOf(p), parentOf(q); a != "" && b != ""; { // a folder on the way in other letters
			pa, qa := strings.Split(p, "/"), strings.Split(q, "/")
			for i := 0; i < min(len(pa), len(qa))-1; i++ {
				if !strings.EqualFold(pa[i], qa[i]) {
					return false
				}
				if pa[i] != qa[i] {
					return true
				}
			}
			return false
		}
		return false
	})
}

// The story of a loss that was seen once on a PC, step by step.
func TestReplayOfALoss(t *testing.T) {
	if !diskOpens(t, "a", "A") {
		t.Skip("this disk tells the two names apart")
	}
	w := newNames(t, 5, true, false) // 5: quiet and twins
	w.quiet = false
	if !w.twins {
		t.Fatal("no twins")
	}
	put := func(p string) { s := w.text(); w.say("Linux %q = %s", p, s); w.linux(map[string]string{p: s}, nil) }
	move := func(p, to string) {
		w.say("Linux %q becomes %q", p, to)
		w.linux(map[string]string{to: w.hub()[p]}, []string{p})
	}
	swap := func() {
		h := w.hub()
		a, b := h["Readme.md"], h["readme.md"]
		w.say("Linux swaps: Readme.md = %s, readme.md = %s", b, a)
		w.linux(map[string]string{"Readme.md": b, "readme.md": a}, nil)
		delete(w.dead, a)
		delete(w.dead, b)
	}
	edit := func(d *device, p string) {
		s := w.text()
		w.say("%s edits %q = %s", d.name, p, s)
		w.dead[w.disk(d)[p]] = true
		d.write(p, s)
		w.files[p] = s
	}
	for i, do := range []func(){
		func() { put("con/deep/f.txt"); move("src/ok.c", "con/g.txt") },
		func() { put("lib/x.py") },
		func() { w.linux(nil, []string{"lib/x.py"}); w.other.restart(); move("con/deep/f.txt", "sp ") },
		func() { edit(w.other, "a.py"); put("nul"); move("nul", "src/aux.c") },
		func() { move("src/aux.c", "Readme.md") },
		func() { put("readme.md"); put("con/g.txt"); put("readme.md") },
		func() { w.other.restart(); put("lib/tail. "); put("src/Main.c") },
		swap,
		func() {
			for p, s := range w.disk(w.pc) {
				if strings.EqualFold(p, "readme.md") {
					w.say("PC deletes %q (%s)", p, s)
					w.dead[s] = true
					w.pc.remove(p)
				}
			}
			edit(w.other, "a.py")
			swap()
		},
		func() { put("src/COM1.log") },
		func() { edit(w.pc, "src/Main.c"); put("lib/x.py") },
		func() { put("Docs/one.md") },
		func() { put("src/deep/z.txt"); edit(w.pc, "src/Main.c") },
		func() { swap(); edit(w.pc, "src/Main.c") },
		func() { swap(); edit(w.pc, "src/Main.c") },
		func() { swap(); edit(w.other, "src/Main.c") },
	} {
		w.at, w.dead = i, map[string]bool{}
		before := w.texts()
		do()
		w.settle()
		for _, d := range []*device{w.pc, w.other} {
			w.say("   %s has %v, lacks %q", d.name, slices.Sorted(maps.Keys(w.disk(d))), d.notHere(""))
		}
		w.check(before)
		h := w.hub()
		if i >= 5 && (h["Readme.md"] == "" || h["readme.md"] == "") {
			w.fail("a twin is gone from the hub: Readme.md %q, readme.md %q", h["Readme.md"], h["readme.md"])
		}
		if len(w.bad) > 0 {
			t.Fatalf("%s\n  %s", strings.Join(w.bad, "\n  "), strings.Join(w.trace, "\n  "))
		}
	}
}

// show writes what each side has of the names that have twins, and what a computer's records say of them.
func (w *names) show() {
	twin := func(p string) bool {
		return slices.ContainsFunc(twinNames, func(q string) bool { return strings.EqualFold(p, q) })
	}
	line := func(m map[string]string) (out []string) {
		for _, p := range slices.Sorted(maps.Keys(m)) {
			if twin(p) {
				out = append(out, p+"="+strings.TrimPrefix(m[p], "text "))
			}
		}
		return out
	}
	w.say("   = hub %v", line(w.hub()))
	for _, d := range []*device{w.pc, w.other} {
		recs := []string{}
		all := d.s.engine(testNS).recs // nothing moves now
		for _, p := range slices.Sorted(maps.Keys(all)) {
			if r := all[p]; twin(p) {
				recs = append(recs, fmt.Sprintf("%s v%d observed %v", p, r.Version, r.observed()))
			}
		}
		w.say("   = %s has %v, lacks %q, records %q", d.name, line(w.disk(d)), d.notHere(""), recs)
	}
}
