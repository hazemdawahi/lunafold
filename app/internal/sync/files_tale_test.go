package sync

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// The tale of files and folders: two computers and a Linux server (or three computers), 20 to 40 steps, then all at rest. Of a thousand seeds
// about twenty are still red: mostly an empty folder that stays on one machine, or a change that waits beside the line that names it.
//
//	LUNAFOLD_TALE_FROM=17 LUNAFOLD_TALE_SEEDS=1 go test -run '^TestTaleOfFiles$' ./internal/sync/
//	LUNAFOLD_TALE_FOLD=/mnt/fold  a folder on a disk that folds names: the computers live there, the server does not
//	LUNAFOLD_TALE_NOT=swap,ignore,...  kinds of steps that are left out
func TestTaleOfFiles(t *testing.T) {
	number := func(name string, or int64) int64 {
		if n, err := strconv.ParseInt(os.Getenv(name), 10, 64); err == nil {
			return n
		}
		return or
	}
	from, seeds := number("LUNAFOLD_TALE_FROM", 50001), number("LUNAFOLD_TALE_SEEDS", 20)
	var end time.Time
	if d, err := time.ParseDuration(os.Getenv("LUNAFOLD_TALE_TIME")); err == nil {
		end, seeds = time.Now().Add(d), 1<<40
	}
	sky := newStormSky(t)
	full := diskFree
	diskFree = func(l *localFS) (int64, error) {
		if n, ok := taleDisks.Load(l.root); ok && n.(*atomic.Bool).Load() {
			return 0, nil
		}
		return full(l)
	}
	t.Cleanup(func() { diskFree = full })
	var next, red atomic.Int64
	var mu gosync.Mutex
	met := map[string]int{}
	t.Cleanup(func() { t.Logf("TALES %d from %d on, %d red: %v", next.Load(), from, red.Load(), met) })
	most, shown := number("LUNAFOLD_TALE_RED", 12), map[string]int{}
	for worker := range min(12, 3*runtime.GOMAXPROCS(0)) {
		t.Run(fmt.Sprint("part ", worker), func(t *testing.T) {
			t.Parallel()
			for red.Load() < most {
				i := next.Add(1) - 1
				if i >= seeds || !end.IsZero() && time.Now().After(end) {
					next.Add(-1)
					return
				}
				skip := map[int]bool{}
				for _, n := range strings.Split(os.Getenv("LUNAFOLD_TALE_SKIP"), ",") {
					if k, err := strconv.Atoi(n); err == nil {
						skip[k] = true
					}
				}
				w := play(t, sky, from+i, skip)
				if kind := w.kind(); kind != "" {
					mu.Lock()
					shown[kind]++
					n := shown[kind]
					mu.Unlock()
					if n <= int(number("LUNAFOLD_TALE_SHORT", 4)) {
						w = shorter(t, sky, w)
					} else {
						w.trace = []string{"(not shortened)"}
					}
				}
				mu.Lock()
				for what, n := range w.met {
					met[what] += n
				}
				if len(w.problems) > 0 {
					red.Add(1)
					met["RED "+w.kind()]++
					t.Errorf("LUNAFOLD_TALE_FROM=%d (%s)\n  %s\nwhat happened:\n  %s\nhow it stands:\n  %s\nENDTALE", w.seed, w.how, strings.Join(w.problems, "\n  "),
						strings.Join(w.trace, "\n  "), strings.Join(w.stands(), "\n  "))
				}
				mu.Unlock()
				w.ends()
			}
		})
	}
}

// Stories that were red once: an edit of a file that got other capitals elsewhere stayed on its machine (D-1736).
func TestTalesThatWereRed(t *testing.T) {
	sky := newStormSky(t)
	for seed, without := range map[int64][]int{
		30164: {0, 2, 4, 5, 6, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22},
		20580: {1, 5, 7, 9, 10, 15, 16, 17, 18, 20, 21, 22, 24, 26},
	} {
		skip := map[int]bool{}
		for _, n := range without {
			skip[n] = true
		}
		w := play(t, sky, seed, skip)
		if len(w.problems) > 0 {
			t.Errorf("seed %d:\n  %s\nwhat happened:\n  %s", seed, strings.Join(w.problems, "\n  "), strings.Join(w.trace, "\n  "))
		}
		w.ends()
	}
}

var taleDisks gosync.Map

type taleRow struct {
	path string
	by   *taleDevice
	at   int64
}

type tale struct {
	*storm
	sky     *stormSky
	seed    int64
	how     string
	skip    map[int]bool
	did     int
	tales   []*taleDevice
	n       int
	not     map[string]bool
	over    map[string]string // the texts that somebody replaced or deleted, having them on the disk, and how
	written map[string]string
	secret  map[string]secretText
	days    []*fakes.Storage
	back    bool // the hub went back
	left    bool // a computer was taken off the list once
	met     map[string]int
	clock   *fakes.Clock
	caps    bool
	private map[string]*taleDevice // the folders that are private now, and whose
	loose   map[string]bool        // the lines that a person took out of a .gitignore once: what they named may go from then on
}

type secretText struct{ line, on string }

type taleDevice struct {
	*stormDevice
	w        *tale
	folds    bool
	out      bool // it is off the list
	full     *atomic.Bool
	got      atomic.Int64
	locked   map[string]string // the files that nobody can read now, with their text
	lockedAs map[string]os.FileInfo
	kept     *keephere.Store
	rows     []taleRow // of other computers, not heard yet
	turn     int
}

var taleToken = regexp.MustCompile(`\bt\d+\b`)

func toks(s string) []string { return taleToken.FindAllString(s, -1) }

// kind is the worst thing that is wrong.
func (w *tale) kind() string {
	all := strings.Join(w.problems, "\n") + strings.Join(w.trace, "\n")
	for _, k := range []string{"LOST:", "ONLYOLD:", "LEAK:", "ASIDE:", "a commit kept failing", "MOVES:", "LINE:", "TEMP:", "SIDES:", "WAITS:", "DIRS:", "CLICK:"} {
		if strings.Contains(strings.Join(w.problems, "\n"), k) {
			if k == "SIDES:" && strings.Contains(all, "goes back") {
				return k + " back"
			}
			return k
		}
	}
	return ""
}

// play is one story, without the steps of skip.
func play(t *testing.T, sky *stormSky, seed int64, skip map[int]bool) *tale {
	w := newTale(t, sky, seed)
	w.skip = skip
	w.runs()
	return w
}

// shorter leaves out steps as long as the same thing goes wrong.
func shorter(t *testing.T, sky *stormSky, w *tale) *tale {
	skip, kind, end := map[int]bool{}, w.kind(), time.Now().Add(75*time.Second)
	for size := 8; size > 0; size /= 2 {
		for i := 0; i < w.did && time.Now().Before(end); i += size {
			try := maps.Clone(skip)
			for j := i; j < i+size; j++ {
				try[j] = true
			}
			if len(try) == len(skip) {
				continue
			}
			if s := play(t, sky, w.seed, try); s.kind() == kind {
				w.ends()
				w, skip = s, try
			} else {
				s.ends()
			}
		}
	}
	var left []string
	for i := range w.did {
		if skip[i] {
			left = append(left, strconv.Itoa(i))
		}
	}
	w.how += ", LUNAFOLD_TALE_SKIP=" + strings.Join(left, ",")
	return w
}

func newTale(t *testing.T, sky *stormSky, seed int64) *tale {
	w := &tale{storm: &storm{t: t, c: newCluster(t), rnd: rand.New(rand.NewSource(seed)), placed: map[stormText]int{}, counts: map[string]int{},
		unanswered: map[stormText]bool{}}, sky: sky, seed: seed, over: map[string]string{}, written: map[string]string{}, secret: map[string]secretText{}, met: map[string]int{},
		clock: fakes.NewClock(time.Now()), loose: map[string]bool{}, private: map[string]*taleDevice{}, not: map[string]bool{}}
	for _, k := range strings.Split(os.Getenv("LUNAFOLD_TALE_NOT"), ",") {
		w.not[k] = true
	}
	w.c.ownList()
	w.caps = seed%2 == 0
	third := contract.DeviceMachine
	if seed%4 == 1 {
		third = contract.DeviceLaptop
	}
	for i, name := range []string{"Ada", "Bob", "Srv"} {
		kind := contract.DeviceLaptop
		if i == 2 {
			kind = third
		}
		w.tales = append(w.tales, w.device(name, kind, i))
	}
	w.how = fmt.Sprintf("third %s, capitals %v, private %v", third, w.caps, seed%5 == 0)
	a := w.tales[0]
	for _, p := range []string{"proj/a.txt", "proj/src/b.txt", "proj/src/deep/a.txt", "lib/a.txt", "lib/docs/b.txt", "top.txt"} {
		w.puts(a, p, w.text(a, p, ""))
	}
	a.write("proj/.gitignore", "node_modules/\n")
	w.wrote(a, "proj/.gitignore")
	for _, d := range w.tales {
		w.boots(d)
		_ = d.run(time.Minute, d.flush)
		_ = d.run(time.Minute, d.pull)
	}
	return w
}

func (w *tale) device(name string, kind contract.DeviceKind, i int) *taleDevice {
	d := &taleDevice{stormDevice: &stormDevice{device: &device{t: w.t, c: w.c, id: "dev_" + strings.ToLower(name), name: name, kind: kind, stateDir: filepath.Join(w.t.TempDir(), "state"), stopped: true},
		w: w.storm, ns: fmt.Sprintf("spc_tale_%d_%s", w.seed, name), clk: w.clock, thaw: make(chan struct{}),
		left: map[string]string{}, gone: map[stormText]bool{}, mine: map[string]bool{}, sent: map[stormText]bool{},
		unknown: map[stormText]bool{}, known: map[stormText]bool{}, folders: map[string]int64{}}, w: w, full: &atomic.Bool{}, locked: map[string]string{}, lockedAs: map[string]os.FileInfo{}}
	w.c.mu.Lock()
	w.c.kinds[d.id] = kind
	w.c.mu.Unlock()
	dir := w.t.TempDir()
	if f := os.Getenv("LUNAFOLD_TALE_FOLD"); f != "" && kind == contract.DeviceLaptop {
		var err error
		if dir, err = os.MkdirTemp(f, "d"); err != nil {
			w.t.Fatal(err)
		}
	}
	d.root = filepath.Join(dir, name)
	d.write("keep-"+name+".txt", "this folder is never empty")
	d.folds = diskOpens(w.t, "a", "A")
	if f := os.Getenv("LUNAFOLD_TALE_FOLD"); f != "" {
		d.folds = kind == contract.DeviceLaptop
	}
	taleDisks.Store(d.root, d.full)
	s, err := keephere.Open(filepath.Join(w.t.TempDir(), "own"))
	if err != nil {
		w.t.Fatal(err)
	}
	d.kept = s
	d.connects(i)
	w.sky.mu.Lock()
	w.sky.by[d.ns] = d.stormDevice
	w.sky.mu.Unlock()
	return d
}

func (d *taleDevice) connects(i int) {
	w := d.w
	d.st = &testStorage{Storage: w.c.base.As(d.id, d.name), c: w.c, id: d.id}
	d.st.onGetBlob = func(string) error {
		d.got.Add(1)
		if d.full.Load() {
			return syscall.ENOSPC
		}
		return nil
	}
	d.store = &stormStore{testStorage: d.st, d: d.stormDevice, rnd: rand.New(rand.NewSource(w.seed*1000 + int64(i))), share: 0.1, page: 1 + int(w.seed+int64(i))%7}
	d.router = fakes.NewRouter()
	d.router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: d.id, DeviceName: d.name, Kind: d.kind, ServerTime: time.Now().UnixMilli(),
		Spaces: []contract.Space{{SpaceID: d.ns, Name: "test", CaseInsensitive: true}}})
}

func (w *tale) ends() {
	for _, d := range w.tales {
		d.end()
		taleDisks.Delete(d.root)
		_ = os.RemoveAll(d.root)
		w.sky.mu.Lock()
		delete(w.sky.by, d.ns)
		w.sky.mu.Unlock()
	}
}

func (w *tale) problem(kind, f string, a ...any) {
	if text := kind + ": " + fmt.Sprintf(f, a...); !slices.Contains(w.problems, text) {
		w.problems = append(w.problems, text)
	}
}

func (w *tale) tells(d *taleDevice, f string, a ...any) { w.say(d.stormDevice, f, a...) }

// boots starts the program of d: as the storm does, with the list of private folders.
func (w *tale) boots(d *taleDevice) {
	if err := os.MkdirAll(d.stateDir, 0o700); err != nil {
		d.t.Fatal(err)
	}
	space := contract.LocalSpace{SpaceID: d.ns, Path: d.root, Name: "test", Kept: d.kept}
	opts := Options{FileSyncDebounce: 20 * time.Millisecond, FullRescanInterval: time.Hour, NoWatcher: true}
	if os.Getenv("LUNAFOLD_SYNC_TEST_LOG") != "" {
		opts.Logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})).With("device", d.name)
	}
	book := oneFolder{w.c.book(d.id, d.name, d.kind)}
	s, err := NewWithOptions(contract.SyncDeps{Storage: d.store, Router: d.router, Clock: d.clk, Role: d.kind, StateDir: d.stateDir, Rules: allowLists{},
		Book:     book,
		Settings: func() contract.Settings { return contract.Settings{MassDeleteMinFiles: 100000, MassDeletePercent: 100} },
		Held:     func(string) []string { return d.commandsIn() },
		Spaces:   func() []contract.LocalSpace { return []contract.LocalSpace{space} },
	}, opts)
	if err != nil {
		d.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.mu.Lock()
	frozen := d.frozen
	d.mu.Unlock()
	go func() {
		select {
		case <-frozen:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := s.Start(ctx, []contract.LocalSpace{space}, contract.PathProfile{}); err != nil && ctx.Err() == nil {
		d.t.Fatal(err)
	}
	d.s, d.stopped = s, false
}

// acts has a person or a program do something in the folder of d, between two things that the file sync does.
func (d *taleDevice) acts(fn func()) {
	if d.up() {
		if err := d.s.engine(d.ns).call(context.Background(), func(context.Context) error { d.tick(); fn(); return nil }); err == nil {
			return
		}
	}
	d.tick()
	fn()
}

func (d *taleDevice) files() map[string]string {
	all := d.tree()
	for was, text := range d.locked {
		for p := range all { // the file sync may have moved it
			if st, err := os.Lstat(d.abs(p)); err == nil && st.Mode().IsRegular() && st.Mode().Perm() == 0 && os.SameFile(st, d.lockedAs[was]) {
				all[p] = text
			}
		}
	}
	return all
}

func taleSame(fold bool, a, b string) bool { return a == b || fold && strings.EqualFold(a, b) }

// lineOf is the line of a .gitignore on this disk that names p.
func lineOf(all map[string]string, p string, fold bool) string {
	segs := strings.Split(p, "/")
	above := segs[:len(segs)-1]
	if _, dir := all[p+"/"]; dir {
		above = segs
	}
	if slices.ContainsFunc(above, func(s string) bool { return taleSame(fold, s, "node_modules") }) {
		return "(built in) node_modules/"
	}
	for at := range segs {
		dir := strings.Join(segs[:at], "/")
		if dir != "" {
			dir += "/"
		}
		for _, line := range strings.Split(all[dir+".gitignore"], "\n") {
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			below := segs[at:]
			if name, is := strings.CutSuffix(line, "/"); is {
				if slices.ContainsFunc(below[:len(below)-1], func(s string) bool { return taleSame(fold, s, name) }) {
					return line
				}
			} else if end, is := strings.CutPrefix(line, "*"); is {
				if slices.ContainsFunc(below, func(s string) bool { return len(s) >= len(end) && taleSame(fold, s[len(s)-len(end):], end) }) {
					return line
				}
			} else if slices.ContainsFunc(below, func(s string) bool { return taleSame(fold, s, line) }) {
				return line
			}
		}
	}
	return ""
}

func (w *tale) text(d *taleDevice, p, before string) string {
	w.n++
	if before != "" {
		before += "\n"
	}
	return before + fmt.Sprintf("t%d %s", w.n, strings.Repeat("x", w.n%50))
}

// wrote books the texts of p after a person wrote them on d.
func (w *tale) wrote(d *taleDevice, p string) {
	all := d.files()
	line := lineOf(all, p, d.folds)
	priv := w.isPrivate(d, p)
	if w.private[priv] != d {
		priv = ""
	}
	for _, k := range toks(all[p]) {
		if _, known := w.written[k]; !known {
			w.written[k] = d.name + " at " + p
			if line != "" {
				if !w.loose[line] {
					w.secret[k] = secretText{line, d.name}
				}
			} else if priv != "" {
				w.secret[k] = secretText{"private " + priv, d.name}
			}
		}
	}
}

func (w *tale) isPrivate(d *taleDevice, p string) string {
	for f := range w.private {
		if isUnder(p, f) {
			return f
		}
	}
	return ""
}

func (w *tale) overs(text, how string) {
	for _, k := range toks(text) {
		if _, is := w.over[k]; !is {
			w.over[k] = how
		}
	}
}

// puts writes text at p, and takes what is in the way.
func (w *tale) puts(d *taleDevice, p, text string) bool {
	return w.acting(d, func() bool {
		if os.MkdirAll(filepath.Dir(d.abs(p)), 0o755) != nil {
			return false
		}
		return os.WriteFile(d.abs(p), []byte(text), 0o644) == nil
	}, "writes "+p)
}

// acting does fn and books what is gone from the disk by it: that is over. What a line named before and none does now is the person's wish.
func (w *tale) acting(d *taleDevice, fn func() bool, how string) bool {
	before := d.files()
	if !fn() {
		return false
	}
	after := d.files()
	here := map[string]string{}
	for p, text := range after {
		for _, k := range toks(text) {
			here[k] = p
		}
	}
	for p, text := range before {
		for _, k := range toks(text) {
			at, still := here[k]
			if !still {
				w.overs(k, d.name+" "+how)
				continue
			}
			if twin := before[at]; at != p && slices.Contains(toks(twin), k) && !slices.Contains(toks(after[p]), k) {
				w.overs(k, d.name+" "+how+" (one of two places here)")
				w.met["a text that stood twice, and a person took one"]++
			}
			if s, is := w.secret[k]; is && s.on == d.name && at != p && lineOf(after, at, d.folds) == "" {
				delete(w.secret, k)
			}
			if s, is := w.secret[k]; is && strings.HasPrefix(s.line, "private ") && w.isPrivate(d, at) == "" {
				delete(w.secret, k)
			}
		}
		// a line less: what it named may go
		_, stands := after[parentOf(p)+"/"]
		if (stands || parentOf(p) == "") && (baseOf(p) == ".gitignore" || strings.HasPrefix(baseOf(p), ".gitignore (")) { // one that goes with its folder is no wish (D-1665)
			for _, line := range strings.Split(text, "\n") {
				if line != "" && !slices.Contains(strings.Split(after[p], "\n"), line) {
					w.loose[line] = true
					for k, s := range w.secret {
						if s.line == line {
							delete(w.secret, k)
						}
					}
				}
			}
		}
	}
	for p, text := range after {
		if before[p] != text {
			w.wrote(d, p)
		}
	}
	return true
}

var (
	taleTops  = []string{"proj", "lib", "work"}
	taleDirs  = []string{"src", "out", "docs", "node_modules", "deep"}
	taleFiles = []string{"a.txt", "b.txt", "c.txt", "x.log"}
	taleCaps  = map[string][]string{"proj": {"Proj"}, "lib": {"LIB", "Lib"}, "work": {"Work"}, "src": {"Src"}, "docs": {"Docs"}, "deep": {"\u0130d", "id"}, "a.txt": {"A.txt"},
		"b.txt": {"\u0130.txt", "i\u0307.txt", "i.txt"}, "out": {"Out"}}
)

func (w *tale) name(from []string) string {
	n := from[w.rnd.Intn(len(from))]
	if more := taleCaps[n]; w.caps && len(more) > 0 && w.rnd.Intn(5) == 0 {
		n = more[w.rnd.Intn(len(more))]
	}
	return n
}

func (w *tale) path() string {
	p := ""
	for i := range w.rnd.Intn(4) {
		p = joinPath(p, w.name([][]string{taleTops, taleDirs, taleDirs}[i]))
	}
	return joinPath(p, w.name(taleFiles))
}

// picks a file (or a folder) that d has; "" for none.
func (w *tale) picks(all map[string]string, dir bool) string {
	var names []string
	for p := range all {
		if strings.HasSuffix(p, "/") == dir && !strings.HasPrefix(p, "keep-") && !strings.Contains(p, tmpPrefix) && baseOf(p) != ".gitignore" && !strings.Contains(p, "lunafold-keep") && !strings.Contains(p, keephere.Mark) {
			names = append(names, strings.TrimSuffix(p, "/"))
		}
	}
	if len(names) == 0 {
		return ""
	}
	slices.Sort(names)
	return names[w.rnd.Intn(len(names))]
}

// person does one thing in the folder of d.
func (w *tale) person(d *taleDevice, x int) {
	rnd := w.rnd
	did := []string{}
	d.acts(func() {
		all := d.files()
		file, dir := w.picks(all, false), w.picks(all, true)
		if d.locked[file] != "" {
			file = ""
		}
		usable := func(p string) bool {
			for q := range d.locked {
				if isUnder(q, p) || isUnder(p, q) {
					return false
				}
			}
			for f := range w.private { // whoever has a private folder gives it no other name here
				if isUnder(f, p) {
					return false
				}
			}
			return p != ""
		}
		switch {
		case x < 22: // a file, a new one or a new text
			p := file
			if p == "" || rnd.Intn(2) == 0 {
				p = w.path()
			}
			if st, err := os.Lstat(d.abs(p)); err == nil && st.IsDir() {
				return
			}
			if w.puts(d, p, w.text(d, p, "")) {
				w.tells(d, "writes %q = t%d over %q", p, w.n, all[p])
				did = append(did, p)
			}
		case x < 30:
			if file != "" {
				if w.puts(d, file, w.text(d, file, all[file])) {
					w.tells(d, "appends t%d to %q", w.n, file)
					did = append(did, file)
				}
			}
		case x < 32:
			if file != "" {
				if w.puts(d, file, "") {
					w.tells(d, "empties %q (%.20q)", file, all[file])
					did = append(did, file)
				}
			}
		case x < 38:
			if usable(file) {
				w.acting(d, func() bool { return os.Remove(d.abs(file)) == nil }, "deletes "+file)
				w.tells(d, "deletes %q (%.20q)", file, all[file])
				did = append(did, file)
			}
		case x < 42:
			if usable(dir) {
				w.acting(d, func() bool { return os.RemoveAll(d.abs(dir)) == nil }, "deletes "+dir)
				w.tells(d, "deletes the folder %q", dir)
				did = append(did, dir)
			}
		case x < 48, x < 60: // another name or place
			from := file
			to := w.path()
			if x >= 48 && dir != "" {
				from = dir
				to = w.name([]string{"proj", "lib", "work", "work", "new", "new2"})
				if rnd.Intn(2) == 0 {
					to = joinPath(to, w.name(taleDirs))
				}
			}
			if !usable(from) || from == to || isUnder(to, from) || isUnder(from, to) {
				return
			}
			if st, err := os.Lstat(d.abs(to)); err == nil && (st.IsDir() || from == dir) {
				return
			}
			w.moves(d, from, to, &did)
		case x < 70: // other capitals
			if w.not["caps"] || !w.caps {
				return
			}
			from := file
			if rnd.Intn(3) > 0 {
				from = dir
			}
			if !usable(from) {
				return
			}
			n := baseOf(from)
			to := strings.ToUpper(n[:1]) + n[1:]
			if to == n {
				to = strings.ToLower(n[:1]) + n[1:]
			}
			for _, pair := range [][2]string{{"\u0130d", "id"}, {"id", "\u0130d"}, {"\u0130.txt", "i\u0307.txt"}, {"i\u0307.txt", "i.txt"}, {"i.txt", "\u0130.txt"}} {
				if n == pair[0] {
					to = pair[1]
				}
			}
			if to = joinPath(parentOf(from), to); to == from {
				return
			}
			if a, err := os.Lstat(d.abs(to)); err == nil {
				if b, err := os.Lstat(d.abs(from)); err != nil || !os.SameFile(a, b) {
					return
				}
			}
			w.moves(d, from, to, &did)
		case x < 75: // a file where a folder was, or the other way round
			if w.not["swap"] {
				return
			}
			if rnd.Intn(2) == 0 {
				if !usable(dir) {
					return
				}
				text := w.text(d, dir, "")
				w.acting(d, func() bool {
					return os.RemoveAll(d.abs(dir)) == nil && os.WriteFile(d.abs(dir), []byte(text), 0o644) == nil
				}, "makes a file of "+dir)
				w.tells(d, "makes a file of the folder %q: t%d", dir, w.n)
				did = append(did, dir)
				return
			}
			if !usable(file) {
				return
			}
			in := joinPath(file, "a.txt")
			text := w.text(d, in, "")
			w.acting(d, func() bool {
				return os.Remove(d.abs(file)) == nil && os.Mkdir(d.abs(file), 0o755) == nil && os.WriteFile(d.abs(in), []byte(text), 0o644) == nil
			}, "makes a folder of "+file)
			w.tells(d, "makes a folder of the file %q (%.20q), with %q = t%d", file, all[file], in, w.n)
			did = append(did, file, in)
		case x < 88: // the rules
			if w.not["ignore"] || d.kind == contract.DeviceMachine {
				return
			}
			w.rules(d, all, &did)
		default: // a build
			if w.not["build"] {
				return
			}
			in := w.picks(all, true)
			if in == "" {
				return
			}
			for _, p := range []string{"node_modules/m/" + w.name(taleFiles), "out/" + w.name(taleFiles), "x.log"}[:1+rnd.Intn(3)] {
				if w.puts(d, joinPath(in, p), w.text(d, p, "")) {
					w.tells(d, "builds %q = t%d (ignored by %q)", joinPath(in, p), w.n, lineOf(d.files(), joinPath(in, p), d.folds))
					did = append(did, joinPath(in, p))
				}
			}
		}
	})
	for _, p := range did {
		d.tell(p, rnd.Intn(3) > 0)
	}
}

func (w *tale) moves(d *taleDevice, from, to string, did *[]string) {
	if w.acting(d, func() bool {
		return os.MkdirAll(filepath.Dir(d.abs(to)), 0o755) == nil && os.Rename(d.abs(from), d.abs(to)) == nil
	}, "renames "+from+" to "+to) {
		w.tells(d, "renames %q to %q", from, to)
		*did = append(*did, from, to)
	}
}

func (w *tale) rules(d *taleDevice, all map[string]string, did *[]string) {
	rnd := w.rnd
	var have []string
	for p := range all {
		if baseOf(p) == ".gitignore" {
			have = append(have, p)
		}
	}
	slices.Sort(have)
	p := joinPath(taleTops[rnd.Intn(3)], ".gitignore")
	if len(have) > 0 && rnd.Intn(4) > 0 {
		p = have[rnd.Intn(len(have))]
	}
	if d.locked[p] != "" {
		return
	}
	if dir := parentOf(p); dir != "" {
		if st, err := os.Lstat(d.abs(dir)); err != nil || !st.IsDir() {
			return
		}
	}
	lines := strings.Fields(all[p])
	switch y := rnd.Intn(10); {
	case y < 5 || len(lines) == 0:
		line := []string{"node_modules/", "*.log", "out/", "b.txt", "docs/", "src/"}[rnd.Intn(6)]
		if slices.Contains(lines, line) {
			return
		}
		if w.puts(d, p, strings.Join(append(lines, line), "\n")+"\n") {
			w.tells(d, "adds the line %q to %q", line, p)
		}
	case y < 7:
		i := rnd.Intn(len(lines))
		gone := lines[i]
		if w.puts(d, p, strings.Join(slices.Delete(lines, i, i+1), "\n")+"\n") {
			w.tells(d, "takes the line %q out of %q", gone, p)
		}
	case y < 9:
		w.acting(d, func() bool { return os.Remove(d.abs(p)) == nil }, "deletes "+p)
		w.tells(d, "deletes %q (%q)", p, all[p])
	default:
		to := joinPath(taleTops[rnd.Intn(3)], ".gitignore")
		if st, err := os.Lstat(d.abs(parentOf(to))); err != nil || !st.IsDir() || to == p || all[to] != "" {
			return
		}
		w.moves(d, p, to, did)
	}
	*did = append(*did, p)
}

// looks looks for what must never happen, after each step.
func (w *tale) looks(when string) {
	look := func() (missing, leaks []string) {
		has := map[string]bool{}
		for _, d := range w.tales {
			for p, text := range d.files() {
				for _, k := range toks(text) {
					has[k] = true
					if s, is := w.secret[k]; is && s.on != d.name && !strings.HasPrefix(s.line, "private") {
						leaks = append(leaks, fmt.Sprintf("%s of %s (%s, named by %q) is on %s at %q", k, s.on, w.written[k], s.line, d.name, p))
					}
				}
			}
			dir := d.keptDir()
			_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
				if err == nil && e.Type().IsRegular() {
					b, _ := os.ReadFile(p)
					for _, k := range toks(string(b)) {
						has[k] = true
					}
				}
				return nil
			})
		}
		for _, p := range w.c.remotePaths("") {
			en, there := w.c.entry(p)
			if !there || en.Kind != contract.EntryFile {
				continue
			}
			for _, k := range toks(w.storm.text(en.Chunks)) {
				has[k] = true
				if s, is := w.secret[k]; is {
					leaks = append(leaks, fmt.Sprintf("%s of %s (%s, named by %q) is at the hub at %q", k, s.on, w.written[k], s.line, p))
				}
			}
		}
		for _, k := range slices.Sorted(maps.Keys(w.written)) {
			if _, is := w.over[k]; !is && !has[k] {
				missing = append(missing, k)
			}
		}
		return missing, leaks
	}
	missing, leaks := look()
	for try := 0; (len(missing) > 0 || len(leaks) > 0) && try < 4; try++ {
		time.Sleep(5 * time.Millisecond)
		missing, leaks = look()
	}
	for _, k := range missing {
		how := "LOST"
		if w.inHistory(k) {
			how = "ONLYOLD"
		}
		w.problem(how, "%s (%s) is on no disk (%s)", k, w.written[k], when)
		w.over[k] = "reported"
	}
	for _, l := range leaks {
		w.problem("LEAK", "%s (%s)", l, when)
	}
}

func (w *tale) inHistory(k string) bool {
	for since, head := int64(0), w.c.base.Head(testNS); since < head; {
		page, err := w.c.base.Changes(context.Background(), testNS, since, contract.ChangesOptions{})
		if err != nil || page.NextSince <= since {
			return false
		}
		for _, rec := range page.Changes {
			for _, it := range rec.Items {
				if it.Entry != nil && it.Entry.Kind == contract.EntryFile && slices.Contains(toks(w.storm.text(it.Entry.Chunks)), k) {
					return true
				}
			}
		}
		since = page.NextSince
	}
	return false
}

func (d *taleDevice) keptDir() string {
	if d.kind == contract.DeviceMachine {
		return filepath.Join(d.stateDir, "kept")
	}
	return filepath.Join(filepath.Dir(d.stateDir), "kept")
}

func (w *tale) step(i int) {
	rnd := w.rnd
	d := w.tales[rnd.Intn(len(w.tales))]
	switch x := rnd.Intn(100); {
	case x < 46:
		w.person(d, rnd.Intn(100))
		if rnd.Intn(4) == 0 { // two machines in the same minute
			w.person(w.tales[rnd.Intn(len(w.tales))], rnd.Intn(100))
		}
	case x < 49:
		d.store.set(0.1, true)
		w.tells(d, "goes offline")
	case x < 53:
		d.store.set(0.1, false)
		w.tells(d, "comes back")
	case x < 56 && !w.not["command"]:
		w.command(d)
	case x < 59 && !w.not["full"]:
		d.full.Store(!d.full.Load())
		w.tells(d, "has a full disk: %v", d.full.Load())
	case x < 62 && !w.not["lock"] && os.Getuid() != 0 && runtime.GOOS != "windows":
		w.locks(d)
	case x < 64:
		w.days = append(w.days, w.c.base.Copy())
	case x < 66 && w.seed%3 == 0 && !w.not["back"]:
		w.goesBack()
	case x < 69 && w.seed%3 == 1 && !w.not["left"]:
		w.leaves()
	case x < 74 && w.seed%5 == 0 && !w.not["private"]:
		w.clicks(d)
	default:
		w.works(d)
	}
	w.looks(fmt.Sprint("after step ", i))
}

func (w *tale) command(d *taleDevice) {
	if in := d.commandsIn(); len(in) > 0 {
		d.setHeld(nil)
		w.tells(d, "a command in %q ends", in)
		return
	}
	if !d.up() {
		return
	}
	folder := taleTops[w.rnd.Intn(3)]
	err := d.run(300*time.Millisecond, func(ctx context.Context) error {
		_, err := d.s.Hold(ctx, d.ns, folder, 0, func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			if ctx.Err() == nil {
				d.held = append(d.held, folder)
			}
		})
		return err
	})
	w.tells(d, "a command begins in %q: %v", folder, err)
}

func (w *tale) locks(d *taleDevice) {
	if len(d.locked) > 0 {
		for p := range d.tree() {
			if st, err := os.Lstat(d.abs(p)); err == nil && st.Mode().IsRegular() && st.Mode().Perm() == 0 {
				_ = os.Chmod(d.abs(p), 0o644)
				w.tells(d, "can read %q again", p)
			}
		}
		clear(d.locked)
		return
	}
	d.acts(func() {
		all := d.files()
		p := w.picks(all, false)
		if p == "" || all[p] == "" || os.Chmod(d.abs(p), 0) != nil {
			return
		}
		d.lockedAs[p], _ = os.Lstat(d.abs(p))
		d.locked[p] = all[p]
		w.tells(d, "cannot read %q any more", p)
	})
}

func (w *tale) goesBack() {
	if len(w.days) == 0 || len(w.private) > 0 {
		return
	}
	at := w.rnd.Intn(len(w.days))
	was := w.c.base.Head(testNS)
	w.c.base.GoBack(w.days[at])
	w.days, w.back = w.days[:at], true
	w.met["the hub went back"]++
	w.tells(w.tales[0], "and all others: the hub goes back from %d to %d", was, w.c.base.Head(testNS))
	for _, d := range w.tales {
		wel, _ := d.router.Welcome()
		wel.ServerTime++
		if d.router.SetWelcome(wel); d.up() {
			d.s.OnHead(d.ns, w.c.base.Head(testNS))
		}
	}
}

// leaves takes Bob off the list, or brings him back as a new computer with the same folder.
func (w *tale) leaves() {
	a, b := w.tales[0], w.tales[1]
	if !b.out {
		b.stop()
		w.c.signs.takeOff(a.id, b.id)
		b.out, w.left = true, true
		w.met["removals"]++
		w.tells(a, "takes %s off the list", b.name)
		for _, d := range w.tales {
			if d.up() {
				d.s.ListsChanged()
			}
		}
		return
	}
	w.joins(b)
}

func (w *tale) joins(b *taleDevice) {
	a := w.tales[0]
	b.turn++
	name := fmt.Sprintf("Bob%d", b.turn+1)
	b.id = w.c.signs.byYes(a.id, name)
	old := b.name
	b.name = name
	for k, s := range w.secret {
		if s.on == old {
			w.secret[k] = secretText{s.line, name}
		}
	}
	w.c.mu.Lock()
	w.c.kinds[b.id] = b.kind
	w.c.mu.Unlock()
	b.connects(1 + 10*b.turn)
	wel, _ := b.router.Welcome()
	b.router = fakes.NewRouter()
	b.out = false
	w.boots(b)
	b.router.SetWelcome(wel)
	w.tells(b, "joins again with the folder of %s", old)
	for _, d := range w.tales {
		if d.up() {
			d.s.ListsChanged()
		}
	}
}

// clicks keeps a folder of d private, or says "Sync again" for one.
func (w *tale) clicks(d *taleDevice) {
	if !d.up() || d.kind != contract.DeviceLaptop || len(d.locked) > 0 {
		return
	}
	for f, by := range w.private {
		if by == d && w.rnd.Intn(2) == 0 {
			w.opens(d, f)
			return
		}
	}
	p := w.picks(d.files(), true)
	if p == "" || lineOf(d.files(), p+"/x", d.folds) != "" {
		return
	}
	for f, by := range w.private {
		if isUnder(p, f) || isUnder(f, p) && by != d {
			return
		}
	}
	d.store.set(0, false)
	full := d.full.Swap(false)
	defer d.full.Store(full)
	f, err := d.kept.Keep(d.root, keephere.Folder{SpaceID: d.ns, Path: p, HubPath: p, Since: time.Now().UnixMilli(), State: contract.KeepStopping})
	if err != nil {
		w.tells(d, "cannot keep %q: %v", p, err)
		return
	}
	err = d.run(time.Minute, func(ctx context.Context) error {
		if err := d.s.Keep(ctx, d.ns, p, contract.KeepStopping); err != nil {
			return err
		}
		_, err := d.s.Settle(ctx, d.ns)
		return err
	})
	if err != nil {
		w.tells(d, "keeps %q, and it does not settle: %v", p, err)
		_ = d.kept.Drop(f.ID, d.root, p)
		_ = d.run(time.Minute, func(ctx context.Context) error { return d.s.Rescan(ctx, d.ns) })
		return
	}
	at := d.s.AtRouter(d.ns, p)
	if !at {
		f.HubPath, f.Since = "", 0
	}
	f.State = contract.KeepKept
	if f, err = d.kept.Keep(d.root, f); err != nil {
		w.t.Fatal(err)
	}
	if err := d.run(time.Minute, func(ctx context.Context) error { return d.s.Keep(ctx, d.ns, p, contract.KeepKept) }); err != nil {
		w.problem("CLICK", "%s keeps %q: %v", d.name, p, err)
	}
	w.private[p] = d
	w.met["private"]++
	w.tells(d, "keeps %q private (at the hub: %v)", p, at)
	if at {
		w.c.closes(p)
		for _, o := range w.tales {
			if o != d {
				o.rows = append(o.rows, taleRow{p, d, time.Now().UnixMilli()})
			}
		}
	}
	time.Sleep(3 * time.Millisecond)
	w.hears()
}

// hears gives the machines that are on and have a line the rows of other computers.
func (w *tale) hears() {
	for _, o := range w.tales {
		if !o.up() || o.out || o.store.isCut() {
			continue
		}
		for _, r := range o.rows {
			if _, err := o.kept.Keep(o.root, keephere.Folder{SpaceID: o.ns, Path: r.path, HubPath: r.path, State: contract.KeepKept, At: r.at, By: &keephere.Holder{DeviceID: r.by.id, Name: r.by.name}}); err != nil {
				w.t.Fatal(err)
			}
			err := o.run(time.Minute, func(ctx context.Context) error { return o.s.Keep(ctx, o.ns, r.path, contract.KeepKept) })
			w.tells(o, "hears that %q is private: %v", r.path, err)
		}
		o.rows = nil
		for _, f := range o.kept.List() {
			if f.By != nil && w.private[f.HubPath] == nil {
				err := w.lifts(o, f, f.HubPath)
				w.tells(o, "hears that %q syncs again: %v", f.HubPath, err)
			}
		}
	}
}

func (s *stormStore) isCut() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.cut }

func (w *tale) lifts(d *taleDevice, f keephere.Folder, opened string) error {
	l := contract.Lift{Path: f.Path, HubPath: f.HubPath, Was: f.Was, Own: f.By == nil && f.HubPath != "", Opened: opened, Accepted: f.Accepted,
		Still: func(p string) bool {
			return slices.ContainsFunc(d.kept.List(), func(o keephere.Folder) bool {
				return o.ID != f.ID && slices.ContainsFunc(append([]string{o.Path, o.HubPath}, o.Was...), func(q string) bool { return q != "" && isUnder(p, q) })
			})
		},
		Drop: func() error { return d.kept.Drop(f.ID, d.root, f.Path) }}
	if f.By != nil {
		l.Theirs = max(f.At, 1)
		l.Accept = func() error {
			_, err := d.kept.Change(f.ID, f.Path, func(f *keephere.Folder) { f.Accepted = true })
			return err
		}
	}
	return d.run(time.Minute, func(ctx context.Context) error { return d.s.Lift(ctx, d.ns, l) })
}

func (w *tale) opens(d *taleDevice, p string) {
	i := slices.IndexFunc(d.kept.List(), func(f keephere.Folder) bool { return f.By == nil && f.Path == p })
	if i < 0 {
		w.problem("CLICK", "%s has no entry of %q: %+v", d.name, p, d.kept.List())
		return
	}
	d.store.set(0, false)
	full := d.full.Swap(false)
	defer d.full.Store(full)
	f := d.kept.List()[i]
	w.c.opens(p)
	if err := w.lifts(d, f, f.HubPath); err != nil {
		w.tells(d, "cannot sync %q again: %v", p, err)
		w.c.closes(p)
		return
	}
	delete(w.private, p)
	w.met["sync again"]++
	w.tells(d, "syncs %q again", p)
	for k, s := range w.secret { // but what a line names
		if s.line == "private "+p {
			delete(w.secret, k)
		}
	}
	for _, o := range w.tales {
		o.rows = slices.DeleteFunc(o.rows, func(r taleRow) bool { return r.path == p })
	}
	w.hears()
}

// works has the program of d work for a while. It can be killed in it.
func (w *tale) works(d *taleDevice) {
	rnd := w.rnd
	if d.out {
		return
	}
	kill := 0
	if rnd.Intn(7) == 0 && !w.not["kill"] && runtime.GOOS != "windows" {
		kill = 1 + rnd.Intn(6)
		d.killAt(kill)
	}
	if !d.up() {
		if kill == 0 && rnd.Intn(3) == 0 {
			return
		}
		w.tells(d, "starts")
		w.boots(d)
	}
	if kill == 0 {
		w.hears()
	}
	switch rnd.Intn(5) {
	case 0, 1:
		w.tells(d, "flush: %v", d.run(2*time.Second, d.flush))
	case 2, 3:
		w.tells(d, "pull: %v", d.run(2*time.Second, d.pull))
	default:
		w.tells(d, "time passes: %v", d.passes(1+rnd.Intn(5), rnd))
	}
	switch {
	case kill > 0 && d.disarm():
		was := d.keptDir()
		d.die()
		at := filepath.Join(w.t.TempDir(), "state")
		if err := os.Rename(d.stateDir, at); err != nil {
			w.t.Fatal(err)
		}
		d.stateDir = at
		if err := os.Rename(was, d.keptDir()); err != nil && !os.IsNotExist(err) {
			w.t.Fatal(err)
		}
		w.tells(d, "is killed at save %d", kill)
		w.met["kills"]++
	case kill > 0 || rnd.Intn(6) == 0:
		d.stop()
		w.tells(d, "stops")
	}
}

// wrong is what is not as it has to be when all is done.
func (w *tale) wrong() (out []string) {
	hub := map[string]string{}
	for _, p := range w.c.remotePaths("") {
		if en := w.c.mustEntry(p); en.Kind == contract.EntryDir {
			hub[p+"/"] = ""
		} else {
			hub[p] = w.storm.text(en.Chunks)
		}
	}
	for _, d := range w.tales {
		tree := d.files()
		var named []string // what the status names
		said := map[string]string{}
		for _, n := range d.s.NotHereIn(d.ns, "") {
			named = append(named, n.Path)
			said[n.Path] = n.Rule
		}
		for _, r := range d.s.Report() {
			for _, m := range r.Warnings {
				if p, is := m.Details["path"].(string); is {
					named = append(named, p)
					said[p] = fmt.Sprint(m.Code, " ", m.Details["rule"])
				}
			}
		}
		for p, why := range said {
			w.met["said "+why]++
			_ = p
		}
		leftOut := map[string]bool{}
		_ = d.s.engine(d.ns).call(context.Background(), func(context.Context) error {
			for p := range d.s.engine(d.ns).meta.LeftOut {
				leftOut[p] = true
			}
			for p := range d.s.engine(d.ns).meta.LeftRules {
				leftOut[parentOf(p)+"/"] = true
			}
			return nil
		})
		out = append(out, d.waitsFor()...)
		ruled := maps.Clone(tree) // while a .gitignore waits for a yes, both versions count (D-590)
		for _, r := range d.s.Reviews(d.ns) {
			if first := conflictPart.ReplaceAllString(r.Path, ""); baseOf(first) == ".gitignore" {
				w.met["a .gitignore waits for a yes"]++
				for p, text := range tree {
					if p != first && conflictPart.ReplaceAllString(p, "") == first {
						ruled[first] += "\n" + text
					}
				}
			}
		}
		stays := func(p string) bool {
			p = strings.TrimSuffix(p, "/")
			if first := conflictPart.ReplaceAllString(p, ""); lineOf(ruled, p, d.folds) != "" || first != p && lineOf(ruled, first, d.folds) != "" {
				return true
			}
			if lineOf(tree, p, d.folds) != "" || lineOf(tree, p+"/x", d.folds) != "" && strings.Contains(p, "/") || w.isPrivate(d, p) != "" {
				return true
			}
			for q := range leftOut {
				if isUnder(p, strings.TrimSuffix(q, "/")) {
					return true
				}
			}
			return slices.ContainsFunc(named, func(q string) bool { return isUnder(p, q) })
		}
		holds := func(dir string) bool { // a folder that has only what stays
			files := false
			for q := range tree {
				if strings.HasPrefix(q, dir) && q != dir {
					files = true
					if !strings.HasSuffix(q, "/") && !stays(q) {
						return false
					}
				}
			}
			return files
		}
		for _, p := range slices.Sorted(maps.Keys(tree)) {
			if strings.Contains(p, tmpPrefix) {
				out = append(out, fmt.Sprintf("TEMP: %s has %q", d.name, p))
				continue
			}
			if strings.Contains(p, keephere.Mark) || strings.Contains(p, "lunafold-keep") {
				continue
			}
			if at, there := hub[p]; !there && !stays(p) && !(strings.HasSuffix(p, "/") && holds(p)) {
				kind := "SIDES"
				if strings.HasSuffix(p, "/") {
					kind = "DIRS"
					if slices.ContainsFunc(slices.Collect(maps.Keys(hub)), func(q string) bool { return strings.EqualFold(p, q) }) {
						w.met["an empty folder in old capitals"]++
						continue
					}
				}
				out = append(out, fmt.Sprintf("%s: %s has %q %q, which the hub has not", kind, d.name, p, toks(tree[p])))
			} else if there && at != tree[p] && !stays(p) {
				out = append(out, fmt.Sprintf("SIDES: %s has %q with %q, the hub with %q", d.name, p, toks(tree[p]), toks(at)))
			}
		}
		for _, p := range slices.Sorted(maps.Keys(hub)) {
			if _, here := tree[p]; !here && !stays(p) {
				if (&signedDevice{stormDevice: d.stormDevice}).excused(p, w.signer(strings.TrimSuffix(p, "/"))) {
					w.met["excused: an old text, or one of a removed computer"]++
					continue
				}
				kind := "SIDES"
				if strings.HasSuffix(p, "/") {
					kind = "DIRS"
				}
				out = append(out, fmt.Sprintf("%s: %s has no %q %q, which the hub has", kind, d.name, p, toks(hub[p])))
			}
		}
	}
	return out
}

func (w *tale) signer(p string) string {
	if e, there := w.c.entry(p); there && e.Signed != nil {
		return e.Signed.By
	}
	return ""
}

func (d *taleDevice) waitsFor() (out []string) {
	for _, r := range d.s.Report() {
		if r.SpaceID == d.ns && (r.State != contract.SyncIdle || r.PendingUploads != 0 || r.PendingDownloads != 0) {
			out = append(out, fmt.Sprintf("WAITS: %s is %s, %d up, %d down, %+v", d.name, r.State, r.PendingUploads, r.PendingDownloads, r.LastError))
		}
	}
	return out
}

func (w *tale) runs() {
	w.did = 20 + w.rnd.Intn(21)
	for i := range w.did {
		if w.skip[i] {
			continue
		}
		w.rnd = rand.New(rand.NewSource(w.seed<<12 + int64(i)))
		if w.step(i); len(w.problems) > 0 {
			return
		}
	}
	w.rnd = rand.New(rand.NewSource(w.seed<<12 + 4000))
	w.tells(w.tales[0], "and all others heal")
	for _, d := range w.tales {
		if len(d.locked) > 0 {
			w.locks(d)
		}
		d.full.Store(false)
		d.setHeld(nil)
		d.store.set(0, false)
		if d.out {
			w.joins(d)
			d.store.set(0, false)
		} else if !d.up() {
			w.boots(d)
		}
	}
	w.hears()
	if w.rnd.Intn(2) == 0 {
		for len(w.private) > 0 {
			for _, p := range slices.Sorted(maps.Keys(w.private)) {
				if w.opens(w.private[p], p); w.private[p] != nil {
					w.problem("CLICK", "%q cannot sync again", p)
					return
				}
			}
		}
	}
	errs := map[string]bool{}
	round := func(late bool) {
		w.clock.Advance(11 * time.Minute)
		if late {
			w.clock.Advance(7 * time.Hour)
		}
		for _, d := range w.tales {
			for _, do := range []struct {
				what string
				fn   func(context.Context) error
			}{{"time passes", func(context.Context) error { return d.passes(2, w.rnd) }}, {"scan", func(ctx context.Context) error { return d.s.Rescan(ctx, d.ns) }}, {"flush", d.flush}, {"pull", d.pull}} {
				if err := d.run(time.Minute, do.fn); err != nil {
					w.tells(d, "healed, %s: %v", do.what, err)
					if late {
						errs[fmt.Sprintf("%s %s: %v", d.name, do.what, err)] = true
					}
				}
			}
		}
		w.hears()
		w.looks("when all heal")
	}
	calm := 0
	for i := 0; i < 14 && calm < 2; i++ {
		head := w.c.base.Head(testNS)
		if round(i > 2); w.c.base.Head(testNS) == head && w.wrong() == nil {
			calm++
		} else {
			calm = 0
		}
	}
	if wrong := w.wrong(); wrong != nil {
		w.problems = append(w.problems, wrong...)
		for e := range errs {
			w.problem("FAILS", "%s", e)
		}
	}
	// at rest nothing moves any more: what does still, gets more days
	for more := 0; ; more++ {
		head, up, down := w.c.base.Head(testNS), int64(0), int64(0)
		for _, d := range w.tales {
			up -= d.st.uploaded()
			down -= d.got.Load()
		}
		for range 3 {
			round(true)
		}
		for _, d := range w.tales {
			up += d.st.uploaded()
			down += d.got.Load()
		}
		now := w.c.base.Head(testNS)
		if now == head && up == 0 && down == 0 {
			break
		}
		if more < 4 {
			w.met["it came to rest late"]++
			continue
		}
		if now != head {
			w.problem("MOVES", "the hub still gets changes: %d, then %d: %v", head, now, w.since(head))
		}
		if up != 0 || down != 0 {
			w.problem("LINE", "three more rounds sent %d bytes and read %d pieces", up, down)
		}
		break
	}
	// in no folder: only an older version, or kept/files, has it
	has := map[string]bool{}
	for _, d := range w.tales {
		for _, text := range d.files() {
			for _, k := range toks(text) {
				has[k] = true
			}
		}
	}
	for k, at := range w.written {
		if _, is := w.over[k]; !is && !has[k] {
			if w.back || w.left {
				w.met["only kept/files has it, the hub went back or a computer left"]++
				continue
			}
			w.problem("ASIDE", "%s (%s) is in no folder any more", k, at)
		}
	}
	w.met["tales"]++
	w.met["texts"] += len(w.written)
	w.met["secrets"] += len(w.secret)
	for _, p := range w.c.remotePaths("") {
		if strings.Contains(p, "(conflict from") {
			w.met["conflict copies"]++
		}
	}
}

func (w *tale) since(head int64) (out []string) {
	page, err := w.c.base.Changes(context.Background(), testNS, head, contract.ChangesOptions{})
	if err != nil {
		return []string{err.Error()}
	}
	for _, rec := range page.Changes {
		for _, it := range rec.Items {
			out = append(out, fmt.Sprintf("%d %s %s %q", rec.Seq, rec.DeviceID, map[bool]string{true: "deletes", false: "puts"}[it.Entry == nil], it.Path))
		}
	}
	return out[:min(len(out), 12)]
}

func (w *tale) stands() (out []string) {
	hub := []string{}
	for _, p := range w.c.remotePaths("") {
		en, there := w.c.entry(p)
		if !there || strings.HasPrefix(p, "keep-") {
			continue
		}
		by := ""
		if en.Signed != nil {
			by = en.Signed.By[:min(6, len(en.Signed.By))]
		}
		hub = append(hub, fmt.Sprintf("%q %s v%d %s", p, toks(w.storm.text(en.Chunks)), en.Version, by))
	}
	out = append(out, "the hub: "+strings.Join(hub, " | "))
	for _, d := range w.tales {
		var here []string
		for p, text := range d.files() {
			if !strings.HasPrefix(p, "keep-") {
				if baseOf(p) == ".gitignore" {
					text = strings.ReplaceAll(text, "\n", ";")
				} else {
					text = fmt.Sprint(toks(text))
				}
				here = append(here, fmt.Sprintf("%q %s", p, text))
			}
		}
		slices.Sort(here)
		out = append(out, d.name+": "+strings.Join(here, " | "))
		if d.up() {
			for _, r := range d.s.Report() {
				for _, m := range r.Warnings {
					out = append(out, fmt.Sprintf("   %s says %s %q %v", d.name, m.Code, m.Details["path"], m.Details["rule"]))
				}
			}
			_ = d.s.engine(d.ns).call(context.Background(), func(context.Context) error {
				e := d.s.engine(d.ns)
				if len(e.meta.LeftOut)+len(e.meta.LeftRules) > 0 {
					out = append(out, fmt.Sprintf("   %s left out %q, by rules of %q", d.name, slices.Sorted(maps.Keys(e.meta.LeftOut)), slices.Sorted(maps.Keys(e.meta.LeftRules))))
				}
				return nil
			})
		}
	}
	return out
}

var errTale = errors.New("no")
