package sync

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// Random stories: one computer and two servers, whose folders become private and open again at any moment.

type atkText struct {
	by      string          // who wrote it
	touched map[string]bool // who moved it, or wrote over it, or deleted it
	killed  string          // who meant it to go; "": nobody, so it has to be there in the end
	private string          // the id of the row under which the computer wrote it, while no server may have it
}

type atkRow struct {
	id, path string
	since    int64
}

type atkServer struct {
	*device
	lists [][]atkRow // that the hub sent, and that it did not take yet
	last  []atkRow
	heard bool
	full  bool
	cut   bool
	at    []int64 // when each list was sent
}

type atkWorld struct {
	t       *testing.T
	c       *cluster
	rnd     *rand.Rand
	a       *device
	servers []*atkServer
	rows    []atkRow
	own     []atkRow // private, and the hub never had it
	wait    []atkRow // open at the hub, and the computer could not say so yet
	texts   map[string]*atkText
	writers map[string]map[string]bool // by path: who changed it
	n       int
	log     []string
	alarms  map[string]int
	late    bool            // a server takes a list late, by its clock
	moves   bool            // a server also moves or deletes a private folder as a whole
	had     map[string]bool // the texts that the hub or a server had once
}

func (w *atkWorld) say(format string, args ...any) {
	w.log = append(w.log, fmt.Sprintf(format, args...))
}

func (w *atkWorld) fail(format string, args ...any) {
	w.t.Helper()
	w.t.Fatalf("%s\nthe story:\n  %s", fmt.Sprintf(format, args...), strings.Join(w.log, "\n  "))
}

func (w *atkWorld) wrote(d *device, p string) {
	if w.writers[p] == nil {
		w.writers[p] = map[string]bool{}
	}
	w.writers[p][d.name] = true
	if _, there := w.c.entry(p); there && !d.exists(p) {
		w.writers[p]["the hub, which it had not"] = true
	}
}

func (w *atkWorld) kill(d *device, p string) {
	if text, there := d.read(p); there && w.texts[text] != nil {
		w.texts[text].killed = d.name
		w.texts[text].touched[d.name] = true
	}
}

// closed are all folders that the computer keeps.
func (w *atkWorld) closed() []atkRow {
	return append(append(slices.Clone(w.rows), w.own...), w.wait...)
}

// rowOf is the row that keeps p private.
func (w *atkWorld) rowOf(p string) string {
	for _, r := range w.closed() {
		if isUnder(p, r.path) {
			return r.id
		}
	}
	return ""
}

func (w *atkWorld) write(d *device, p string) {
	w.kill(d, p)
	w.wrote(d, p)
	w.n++
	text := fmt.Sprintf("%s wrote %d %s", d.name, w.n, strings.Repeat("x", w.rnd.Intn(30)))
	d.write(p, text)
	x := &atkText{by: d.name, touched: map[string]bool{}}
	if d == w.a {
		x.private = w.rowOf(p)
	}
	w.texts[text] = x
	w.say("%s writes %s: %q", d.name, p, text)
}

func (w *atkWorld) under(d *device, rel string) (files []string) {
	for p := range d.texts(rel) {
		files = append(files, p)
	}
	slices.Sort(files)
	return files
}

func (w *atkWorld) remove(d *device, p string) {
	for _, f := range w.under(d, p) {
		w.kill(d, f)
		w.wrote(d, f)
	}
	d.remove(p)
	w.say("%s deletes %s", d.name, p)
}

func (w *atkWorld) move(d *device, from, to string) {
	if d.exists(to) || !d.exists(parentOf(to)) && parentOf(to) != "" {
		return
	}
	w.others(func(_, _, text string) { w.had[text] = true })
	for f, text := range d.texts(from) {
		g := to + strings.TrimPrefix(f, from)
		for who := range w.writers[f] {
			if w.writers[g] == nil {
				w.writers[g] = map[string]bool{}
			}
			w.writers[g][who] = true
		}
		w.wrote(d, f)
		w.wrote(d, g)
		if x := w.texts[text]; x != nil {
			x.touched[d.name] = true
			if d == w.a {
				if x.private = w.rowOf(g); w.had[text] || w.rowOf(f) == "" { // it was free to go a moment ago
					x.private = ""
				}
			}
		}
	}
	d.mv(from, to)
	w.say("%s moves %s to %s", d.name, from, to)
}

var atkDirs = []string{"p", "p", "p/d", "p/d", "q", "q/e", "r"}

func (w *atkWorld) file() string {
	return fmt.Sprintf("%s/f%d", atkDirs[w.rnd.Intn(len(atkDirs))], w.rnd.Intn(4))
}

// marked: a folder with a click of its own is not moved or deleted as a whole in these stories.
func (w *atkWorld) marked(d *device, p string) bool {
	for _, f := range d.kept.List() {
		if isUnder(f.Path, p) || isUnder(f.HubPath, p) {
			return true
		}
	}
	return false
}

func (w *atkWorld) change(d *device) {
	for range 1 + w.rnd.Intn(4) {
		p := w.file()
		if !d.exists(parentOf(p)) {
			if w.rnd.Intn(3) > 0 {
				continue
			}
		}
		_, there := d.read(p)
		switch k := w.rnd.Intn(12); {
		case there && k < 2:
			w.remove(d, p)
		case there && k < 5: // often over the edge of a private folder
			w.move(d, p, w.file())
		case k == 5: // a whole folder over the edge
			dir := []string{"p/d", "q/e"}[w.rnd.Intn(2)]
			to := []string{"p/d", "q/e", "q/dd", "p/ee", "r/dd"}[w.rnd.Intn(5)]
			if d.exists(dir) && !w.marked(d, dir) && !w.marked(d, to) && !isUnder(to, dir) {
				w.move(d, dir, to)
			}
		case k == 6:
			if dir := []string{"p/d", "q/e"}[w.rnd.Intn(2)]; d.exists(dir) && !w.marked(d, dir) {
				w.remove(d, dir)
			}
		default:
			w.write(d, p)
		}
	}
}

func (w *atkWorld) tell() {
	rows := slices.Clone(w.rows)
	for _, s := range w.servers {
		if !s.stopped {
			s.lists, s.at = append(s.lists, rows), append(s.at, time.Now().UnixMilli())
		}
	}
}

// hears has a server take what the hub sent, as the program does (runtime/node/keep.go: take, Goes, takeAway).
func (w *atkWorld) hears(s *atkServer, all bool) {
	for len(s.lists) > 0 {
		rows, at := s.lists[0], s.at[0]
		s.lists, s.at, s.last, s.heard = s.lists[1:], s.at[1:], rows, true
		if w.late {
			at = time.Now().UnixMilli()
		}
		for _, r := range rows {
			if slices.ContainsFunc(s.kept.List(), func(f keephere.Folder) bool { return f.ID == r.id }) {
				continue
			}
			s.entry(keephere.Folder{ID: r.id, Path: r.path, HubPath: r.path, Since: r.since, State: contract.KeepKept, At: at, By: &keephere.Holder{DeviceID: "dev_alpha", Name: "Alpha"}})
			s.take(r.path, contract.KeepKept)
			w.say("%s hears that %s is private (%s)", s.name, r.path, r.id[len(r.id)-4:])
		}
		if !all && w.rnd.Intn(2) == 0 {
			break
		}
		if w.rnd.Intn(2) == 0 {
			w.lifts(s)
		}
	}
	w.lifts(s)
}

func (w *atkWorld) lifts(s *atkServer) {
	if !s.heard {
		return
	}
	all := s.kept.List() // the copies first, as the program does
	slices.SortStableFunc(all, func(a, b keephere.Folder) int { return min(len(a.HubPath), 1) - min(len(b.HubPath), 1) })
	for _, f := range all {
		if slices.ContainsFunc(s.last, func(r atkRow) bool { return r.id == f.ID }) {
			continue
		}
		err := w.takeAway(s.device, f, false)
		w.say("%s hears that %s syncs again (%s): %v", s.name, f.Path, f.ID[len(f.ID)-4:], err)
	}
}

func (w *atkWorld) takeAway(d *device, f keephere.Folder, own bool) error {
	l := contract.Lift{Path: f.Path, HubPath: f.HubPath, Was: slices.DeleteFunc(slices.Clone(f.Was), func(p string) bool { return p == f.HubPath }), Own: own, Opened: f.HubPath}
	if f.By != nil {
		l.Theirs, l.Opened = max(f.At, 1), f.Path
		if f.HubPath != "" {
			l.Opened = f.HubPath
		}
	}
	if f.By != nil && f.HubPath == "" { // a copy goes by the folder itself, as the program does
		for _, g := range d.kept.List() {
			if g.ID == f.ID && g.HubPath != "" {
				l.Opened = g.HubPath
			}
		}
	}
	var keys []string
	for _, o := range d.kept.List() {
		if o.ID != f.ID || o.Path != f.Path {
			keys = append(keys, append([]string{o.Path, o.HubPath}, o.Was...)...)
		}
	}
	keys = slices.DeleteFunc(keys, func(p string) bool { return p == "" })
	l.Still = func(p string) bool { return underAny(p, keys) }
	l.Drop = func() error { return d.kept.Drop(f.ID, d.root, f.Path) }
	l.Accepted = f.Accepted
	l.Accept = func() error {
		_, err := d.kept.Change(f.ID, f.Path, func(f *keephere.Folder) { f.Accepted = true })
		return err
	}
	return d.s.Lift(testCtx(w.t), testNS, l)
}

// during runs fn when the server makes its n-th request from now on, or after act when it makes fewer.
func (w *atkWorld) during(s *atkServer, act func(), fn func()) {
	if s == nil || s.stopped {
		fn()
		return
	}
	left, done := w.rnd.Intn(6), false
	s.st.mu.Lock()
	s.st.onAsk = func() error {
		if left--; left < 0 && !done {
			done = true
			fn()
		}
		return nil
	}
	s.st.mu.Unlock()
	act()
	s.st.mu.Lock()
	s.st.onAsk = nil
	s.st.mu.Unlock()
	if !done {
		fn()
	}
}

func (w *atkWorld) someServer() *atkServer { return w.servers[w.rnd.Intn(len(w.servers))] }

func (w *atkWorld) syncs(s *atkServer) {
	if s.stopped {
		return
	}
	var err error
	what := "sends"
	if w.rnd.Intn(2) == 0 {
		what = "takes"
		_, err = s.s.Apply(testCtx(w.t), testNS)
	} else {
		_, err = s.s.Flush(testCtx(w.t), testNS)
	}
	w.say("%s %s: %v", s.name, what, err)
	if err != nil && !s.full && !contract.IsCode(err, contract.CodeUnavailable) {
		w.alarms[fmt.Sprintf("%s: %v", what, err)]++
	}
	if contract.IsCode(err, contract.CodeUnavailable) && len(s.lists) == 0 && s.heard && !s.full && !s.cut {
		w.fail("%s waits, and it has heard everything: %v", s.name, err)
	}
}

func (w *atkWorld) closes() {
	a := w.a
	p := []string{"p", "p", "p/d", "q/e", "q"}[w.rnd.Intn(5)]
	if a.stopped || w.rowOf(p) != "" || !a.exists(p) {
		return
	}
	if _, err := os.Stat(a.abs(p)); err != nil {
		return
	}
	id := contract.NewID(contract.IDPrefixKept, time.Now())
	f := a.entry(keephere.Folder{ID: id, Path: p, HubPath: p, Since: time.Now().UnixMilli(), State: contract.KeepStopping})
	a.take(p, contract.KeepStopping)
	if _, err := a.s.Settle(testCtx(w.t), testNS); err != nil {
		w.fail("Settle: %v", err)
	}
	if !a.s.AtRouter(testNS, p) {
		f.HubPath, f.Since, f.State = "", 0, contract.KeepKept
		a.entry(f)
		a.take(p, contract.KeepKept)
		w.own = append(w.own, atkRow{id: id, path: p})
		w.say("Alpha keeps %s, which the hub never had", p)
		w.secrets(id, p, false)
		return
	}
	head, refused := w.c.base.Head(testNS), false
	shut := func() {
		if refused = w.c.base.Head(testNS) != head; !refused {
			w.c.closes(p)
			w.rows = append(w.rows, atkRow{id: id, path: p, since: time.Now().UnixMilli()})
			w.tell()
			w.say("the hub closes %s (%s)", p, id[len(id)-4:])
		}
	}
	if s := w.someServer(); w.rnd.Intn(2) == 0 {
		w.during(s, func() {
			if w.rnd.Intn(3) == 0 {
				w.hears(s, false)
			} else {
				w.syncs(s)
			}
		}, shut)
	} else {
		shut()
	}
	if refused { // somebody changed something meanwhile: taken back as the program does after its tries
		w.say("the click on %s is taken back", p)
		f.HubPath = p
		if err := a.s.Lift(testCtx(w.t), testNS, contract.Lift{Path: p, HubPath: p, Own: true, Still: func(string) bool { return false }, Drop: func() error { return a.kept.Drop(id, a.root, p) }}); err != nil {
			w.fail("taken back: %v", err)
		}
		return
	}
	f.State = contract.KeepKept
	a.entry(f)
	a.take(p, contract.KeepKept)
	w.secrets(id, p, true)
}

// secrets: what nobody else has yet of a folder that became private is a secret from now on.
func (w *atkWorld) secrets(id, p string, _ bool) {
	w.others(func(_, _, text string) { w.had[text] = true })
	for _, text := range w.a.texts(p) {
		if x := w.texts[text]; x != nil && !w.had[text] {
			x.private = id
		}
	}
}

// others are the texts of the hub and of the servers.
func (w *atkWorld) others(fn func(who, p, text string)) {
	for p, text := range w.c.inRouter() {
		fn("the hub", p, text)
	}
	for _, s := range w.servers {
		for p, text := range s.texts("") {
			fn(s.name, p, text)
		}
	}
}

func (w *atkWorld) opens(i int) {
	a := w.a
	if a.stopped {
		return
	}
	if i < len(w.own) && w.rnd.Intn(2) == 0 || len(w.rows) == 0 {
		if len(w.own) == 0 {
			return
		}
		r := w.own[i%len(w.own)]
		w.own = slices.DeleteFunc(w.own, func(o atkRow) bool { return o.id == r.id })
		w.unsecret()
		f := a.kept.List()[slices.IndexFunc(a.kept.List(), func(f keephere.Folder) bool { return f.ID == r.id })]
		if err := w.takeAway(a, f, false); err != nil {
			w.fail("Sync again of %s: %v", r.path, err)
		}
		w.say("Alpha: %s syncs again, which the hub never had", r.path)
		return
	}
	r := w.rows[i%len(w.rows)]
	if !w.late { // it heard of the click long before the person says "Sync again"
		for _, s := range w.servers {
			if !s.stopped {
				w.hears(s, true)
			}
		}
	}
	if !w.late {
		time.Sleep(3 * time.Millisecond) // the stamps are in milliseconds, and a person needs longer
	}
	open := func() {
		w.c.opens(r.path)
		w.rows = slices.DeleteFunc(w.rows, func(o atkRow) bool { return o.id == r.id })
		w.tell()
		w.say("the hub opens %s (%s)", r.path, r.id[len(r.id)-4:])
	}
	if s := w.someServer(); w.rnd.Intn(2) == 0 {
		w.during(s, func() {
			if w.rnd.Intn(3) == 0 {
				w.hears(s, false)
			} else {
				w.syncs(s)
			}
		}, open)
	} else {
		open()
	}
	f := a.kept.List()[slices.IndexFunc(a.kept.List(), func(f keephere.Folder) bool { return f.ID == r.id })]
	if err := w.takeAway(a, f, true); contract.IsCode(err, contract.CodeLocked) && w.rowOf(r.path) != "" {
		w.say("Alpha: %s waits for the folder around it", r.path)
		w.wait = append(w.wait, r)
	} else if err != nil {
		w.fail("Sync again of %s: %v", r.path, err)
	}
	w.retry()
	w.unsecret()
}

// retry is the next minute of the computer, for the folders that could not open yet.
func (w *atkWorld) retry() {
	for _, r := range slices.Clone(w.wait) {
		i := slices.IndexFunc(w.a.kept.List(), func(f keephere.Folder) bool { return f.ID == r.id })
		if slices.ContainsFunc(w.rows, func(o atkRow) bool { return isUnder(r.path, o.path) }) {
			continue
		}
		if i >= 0 {
			if err := w.takeAway(w.a, w.a.kept.List()[i], true); err != nil {
				w.fail("Sync again of %s, which waited: %v", r.path, err)
			}
			w.say("Alpha: %s, which waited, syncs again", r.path)
		}
		w.wait = slices.DeleteFunc(w.wait, func(o atkRow) bool { return o.id == r.id })
	}
}

func (w *atkWorld) unsecret() {
	for _, x := range w.texts {
		if x.private != "" && !slices.ContainsFunc(w.closed(), func(r atkRow) bool { return r.id == x.private }) {
			x.private = ""
		}
	}
}

// noSecret: no server and not the hub have a text that the computer wrote in private.
func (w *atkWorld) noSecret() {
	w.t.Helper()
	w.others(func(who, p, text string) {
		if x := w.texts[text]; x != nil && x.private != "" {
			w.fail("%s has the private %q at %s", who, text, p)
		}
		w.had[text] = true
	})
}

func (w *atkWorld) starts(s *atkServer) {
	s.lists, s.at = [][]atkRow{slices.Clone(w.rows)}, []int64{time.Now().UnixMilli()}
	s.start()
	w.say("%s starts", s.name)
	if w.rnd.Intn(3) > 0 {
		w.hears(s, true)
	}
}

func (w *atkWorld) setFull(s *atkServer, full bool) {
	s.full = full
	s.st.mu.Lock()
	s.st.onGetBlob = nil
	if full {
		s.st.onGetBlob = func(string) error { return syscall.ENOSPC }
	}
	s.st.mu.Unlock()
	w.say("%s full: %v", s.name, full)
	if !full && !s.stopped { // the owner made room, and the next tries come
		_ = s.s.Rescan(testCtx(w.t), testNS)
	}
}

func (w *atkWorld) add(name string) {
	s := &atkServer{}
	w.say("%s is added", name)
	s.device = w.c.device(name, contract.DeviceMachine, withKeeping())
	s.lists, s.at = [][]atkRow{slices.Clone(w.rows)}, []int64{time.Now().UnixMilli()}
	w.servers = append(w.servers, s)
	if w.rnd.Intn(2) == 0 {
		w.hears(s, true)
	}
}

func atkCopies(d *device) (out []string) {
	_ = filepath.WalkDir(d.root, func(p string, e fs.DirEntry, err error) error {
		if err == nil && strings.Contains(e.Name(), " (conflict from ") {
			r, _ := filepath.Rel(d.root, p)
			out = append(out, filepath.ToSlash(r))
		}
		return nil
	})
	return out
}

func atkNumber(name string, or int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return n
	}
	return or
}

func (w *atkWorld) step() {
	s := w.someServer()
	switch k := w.rnd.Intn(26); {
	case k < 5:
		if !w.a.stopped || w.rnd.Intn(2) == 0 {
			w.change(w.a)
		}
	case k < 9:
		w.change(s.device)
	case k < 11:
		if !w.a.stopped {
			w.a.flush()
			w.a.apply()
			w.say("Alpha syncs")
		}
	case k < 14:
		w.syncs(s)
	case k < 16:
		w.closes()
	case k < 18:
		w.opens(w.rnd.Intn(4))
	case k < 20:
		if !s.stopped {
			w.hears(s, false)
		}
	case k == 20:
		if s.stopped {
			w.starts(s)
		} else if w.rnd.Intn(2) == 0 {
			s.stop()
			w.say("%s stops", s.name)
		} else {
			s.stop()
			w.starts(s)
		}
	case k == 21:
		if len(w.servers) < 2 {
			w.add("Two")
		} else if !s.stopped {
			w.setFull(s, !s.full)
		}
	case k == 22:
		if !s.stopped {
			s.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "too old"))
			w.say("%s: the feed is too old", s.name)
			w.syncs(s)
		}
	case k == 24:
		if !s.stopped { // its line is cut in the middle of what it does
			left := w.rnd.Intn(8)
			s.st.mu.Lock()
			s.st.onAsk = func() error {
				if left--; left < 0 {
					return contract.NewError(contract.CodeUnavailable, "the line is cut")
				}
				return nil
			}
			s.st.mu.Unlock()
			s.cut = true
			w.say("%s: the line will be cut", s.name)
			if w.rnd.Intn(2) == 0 {
				w.hears(s, true)
			}
			w.syncs(s)
			s.cut = false
			s.st.mu.Lock()
			s.st.onAsk = nil
			s.st.mu.Unlock()
		}
	case k == 25:
		if at := []string{"p", "p/d", "q/e"}[w.rnd.Intn(3)]; w.moves && s.exists(at) && slices.ContainsFunc(s.kept.List(), func(f keephere.Folder) bool { return f.Path == at }) {
			if w.n++; w.rnd.Intn(3) == 0 {
				w.remove(s.device, at)
			} else {
				w.move(s.device, at, fmt.Sprintf("r/moved%d", w.n))
			}
			if !s.stopped { // the watcher of the disk tells it within a second
				_ = s.s.Rescan(testCtx(w.t), testNS)
			}
		}
	case k == 23:
		if w.a.stopped {
			w.a.start()
			w.say("Alpha starts")
		} else {
			w.a.stop()
			w.say("Alpha stops")
		}
	}
	w.noSecret()
}

func atkStory(t *testing.T, seed int64, late bool) (alarms map[string]int, twice, copies int) {
	rnd := rand.New(rand.NewSource(seed))
	w := &atkWorld{t: t, c: newCluster(t), rnd: rnd, had: map[string]bool{}, moves: os.Getenv("ATTACK_MOVES") != "", texts: map[string]*atkText{}, writers: map[string]map[string]bool{}, alarms: map[string]int{}, late: late}
	w.a = w.c.device("Alpha", contract.DeviceLaptop, withKeeping())
	for _, dir := range []string{"p", "p/d", "q", "q/e", "r"} {
		for i := range 3 {
			w.write(w.a, fmt.Sprintf("%s/f%d", dir, i))
		}
	}
	w.log = nil
	w.a.flush()
	w.writers = map[string]map[string]bool{}
	w.add("One")
	if rnd.Intn(2) == 0 {
		w.add("Two")
	}
	for range 12 + rnd.Intn(24) {
		w.step()
	}
	// The end: everything is on, has room, and every folder syncs again.
	w.say("--- the end")
	if len(w.servers) < 2 {
		w.add("Two")
	}
	if w.a.stopped {
		w.a.start()
	}
	for len(w.rows)+len(w.own) > 0 {
		w.opens(0)
	}
	for _, s := range w.servers {
		if s.full {
			w.setFull(s, false)
		}
		if s.stopped {
			w.starts(s)
		}
		for range 5 { // the program tries again every minute
			w.hears(s, true)
			_ = s.s.Rescan(testCtx(w.t), testNS)
			if len(s.kept.List()) == 0 {
				break
			}
		}
		if left := s.kept.List(); len(left) > 0 {
			w.fail("%s still keeps a folder: %+v", s.name, left)
		}
	}
	w.a.flush()
	devs := []*device{w.a}
	for _, s := range w.servers {
		devs = append(devs, s.device)
	}
	func() {
		defer func() {
			if t.Failed() {
				t.Logf("the story:\n  %s", strings.Join(w.log, "\n  "))
			}
		}()
		everywhere(devs...)
		w.c.agree(w.a.onDisk(), devs...)
	}()
	have := map[string]int{}
	for _, text := range w.a.texts("") {
		have[text]++
	}
	for text, x := range w.texts {
		if x.killed == "" && have[text] == 0 {
			w.fail("%q is gone, and nobody deleted it: %v", text, slices.Sorted(maps.Keys(have)))
		}
		if x.killed == "Alpha" && len(x.touched) == 1 && x.by == "Alpha" && have[text] > 0 {
			w.fail("%q came back, which its owner alone deleted", text)
		}
		if have[text] > 1 {
			twice++
		}
	}
	for _, p := range atkCopies(w.a) {
		copies++
		name := p[:strings.Index(p, " (conflict from ")]
		if who := w.writers[name]; len(who) < 2 {
			w.fail("%s is a conflict copy, and only %v changed that file", p, who)
		}
	}
	for _, d := range devs {
		for _, warning := range d.report().Warnings {
			w.alarms[fmt.Sprintf("%s: %s %s %v", d.kind, warning.Code, warning.Message, warning.Details["reason"])]++
		}
	}
	out := map[string]int{}
	for k, n := range w.alarms {
		out[fmt.Sprintf("story %d: %s", seed, k)] = n
	}
	return out, twice, copies
}

func TestAttackStories(t *testing.T) {
	from, many := atkNumber("ATTACK_FROM", 1), atkNumber("ATTACK_MANY", 20)
	for _, how := range []string{"signed", "unsigned"} {
		if only := os.Getenv("ATTACK_ONLY"); only != "" && only != how {
			continue
		}
		t.Run(how, func(t *testing.T) {
			if how == "unsigned" {
				withoutBook(t, "a hub without a list of machines")
			}
			alarms, red, twice, copies, began := map[string]int{}, 0, 0, 0, time.Now()
			for seed := from; seed < from+many; seed++ {
				ok := t.Run(strconv.Itoa(seed), func(t *testing.T) {
					a, two, c := atkStory(t, int64(seed), os.Getenv("ATTACK_LATE") != "")
					for k, n := range a {
						alarms[k] += n
					}
					twice, copies = twice+two, copies+c
				})
				if !ok {
					red++
				}
			}
			t.Logf("ATTACK %s: %d stories, %d red, %d texts twice, %d conflict copies, %s", how, many, red, twice, copies, time.Since(began).Round(time.Second))
			for _, k := range slices.Sorted(maps.Keys(alarms)) {
				t.Logf("ATTACK alarm %dx %s", alarms[k], k)
			}
		})
	}
}

var _ = errors.New

// TestAttackOpenStops: the first try of a server after "Sync again" stops in the middle, and the next one has to go on.
func TestAttackOpenStops(t *testing.T) {
	for _, how := range []string{"full", "cut", "restart"} {
		t.Run(how, func(t *testing.T) {
			w := &atkWorld{t: t, c: newCluster(t), rnd: rand.New(rand.NewSource(1)), had: map[string]bool{}, texts: map[string]*atkText{}, writers: map[string]map[string]bool{}, alarms: map[string]int{}}
			w.a = w.c.device("Alpha", contract.DeviceLaptop, withKeeping())
			for i := range 3 {
				w.write(w.a, fmt.Sprintf("p/f%d", i))
			}
			w.a.flush()
			w.add("One")
			s := w.servers[0]
			w.hears(s, true)
			_ = s.s.Rescan(testCtx(t), testNS)
			for w.rowOf("p") == "" {
				w.closes()
			}
			w.hears(s, true)
			for i := range 3 {
				w.write(w.a, fmt.Sprintf("p/f%d", i))
			}
			time.Sleep(3 * time.Millisecond)
			w.c.opens("p")
			w.rows = nil
			w.tell()
			if err := w.takeAway(w.a, w.a.kept.List()[0], true); err != nil {
				t.Fatal(err)
			}
			w.a.flush()
			n, err := 0, error(syscall.ENOSPC)
			if how != "full" {
				err = contract.NewError(contract.CodeUnavailable, "the line is cut")
			}
			s.st.mu.Lock()
			s.st.onGetBlob = func(string) error {
				if n++; n > 1 {
					return err
				}
				return nil
			}
			s.st.mu.Unlock()
			w.hears(s, true)
			s.st.mu.Lock()
			s.st.onGetBlob = nil
			s.st.mu.Unlock()
			if how == "restart" {
				s.stop()
				w.starts(s)
			}
			for range 5 {
				w.hears(s, true)
			}
			t.Logf("the story:\n  %s", strings.Join(w.log, "\n  "))
			t.Logf("%d blobs were asked for", n)
			if left := s.kept.List(); len(left) > 0 {
				t.Fatalf("the server never has the folder again: %d left", len(left))
			}
		})
	}
}

