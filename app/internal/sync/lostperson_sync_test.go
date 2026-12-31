package sync

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path"
	"path/filepath"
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
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// Stories of a person who lost the laptop. LOSTLAP_OUT=1 takes the change out: the lists name nobody as lost, as before.

var lostOut = os.Getenv("LOSTLAP_OUT") != ""

// calmLoss: nobody is lost in the stories of repositories. The new computer comes with a yes of the old one, which is then off for good.
var calmLoss = os.Getenv("LOSTLAP_CALM") != ""

// waitsFor2 says what d still waits for, and why a full look does not end it.
func (d *device) stillWaits() string {
	var out []string
	d.inEngine(func(e *engine) {
		for p, it := range e.deferred {
			out = append(out, fmt.Sprintf("deferred %s %s tries %d refetch %v force %v", it.op, p, it.tries, it.refetch, it.force))
		}
		for p, f := range e.refetch {
			out = append(out, fmt.Sprintf("refetch %s %v", p, f))
		}
		for p := range e.noted {
			out = append(out, "noted "+p)
		}
		out = append(out, fmt.Sprintf("lost %d anew %v read %+v", len(e.lost), e.anew, e.meta.LostRead))
	})
	slices.Sort(out)
	return strings.Join(out, "\n    ")
}

// comesByCode is byCode with the lists that the program gives a new computer: only those that this code vouches for.
func (ms *machines) comesByCode(name string, lost ...string) string {
	ms.t.Helper()
	var gone []string
	for _, d := range lost {
		gone = append(gone, ms.machineID(d))
	}
	m, line := ms.w.Machine(contract.KindComputer)
	m.Hub = ms
	ms.mu.Lock()
	all := slices.Clone(ms.lists)
	ms.mu.Unlock()
	lists, err := ms.w.Code.Lists(signtest.Workspace, all)
	if err != nil {
		ms.t.Fatal(err)
	}
	next, err := ms.w.Code.SignNext(signtest.Workspace, lists[len(lists)-1], time.Now().UnixMilli(), func(l *contract.MachineList) {
		l.Machines = append(slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return slices.Contains(gone, m.ID) }), line)
		if !lostOut {
			l.Lost = gone
		}
	})
	if err != nil {
		ms.t.Fatal(err)
	}
	if err := m.Begin(signtest.Workspace, append(slices.Clone(lists), next)...); err != nil {
		ms.t.Fatal(err)
	}
	ms.sits(name, m, next)
	return "dev_" + strings.ToLower(name)
}

// sits gives the machine m, which next brought in, its place in the test, and the others the list.
func (ms *machines) sits(name string, m *signtest.Machine, next contract.Signed) {
	ms.t.Helper()
	id := "dev_" + strings.ToLower(name)
	ms.mu.Lock()
	s := &seat{id: id, name: name, m: m, kind: contract.KindComputer}
	ms.of[id], ms.by[m.ID], ms.kind[m.ID] = s, s, s.kind
	ms.lists, ms.list = append(ms.lists, next), m.List()
	var seats []*seat
	for _, s := range ms.of {
		seats = append(seats, s)
	}
	ms.mu.Unlock()
	for _, s := range seats {
		if err := s.m.Fresh(testCtx(ms.t)); err != nil {
			ms.t.Fatal(err)
		}
	}
}

func (ms *machines) indexOf(id string) int {
	m := ms.seatOf(id).m
	return slices.IndexFunc(ms.w.M, func(o *signtest.Machine) bool { return o == m })
}

// comesByYes lets a new computer in with the yes of the computer by. It follows the lists from the newest one of that computer on.
func (ms *machines) comesByYes(by, name string) string {
	ms.t.Helper()
	i := ms.indexOf(by)
	m, line := ms.w.Machine(contract.KindComputer)
	m.Hub = ms
	ms.mu.Lock()
	first := ms.lists[len(ms.lists)-1]
	ms.mu.Unlock()
	next := ms.w.Next(i, func(l *contract.MachineList) { l.Machines = append(l.Machines, line) })
	if err := m.Begin(signtest.Workspace, first, next); err != nil {
		ms.t.Fatal(err)
	}
	ms.sits(name, m, next)
	return "dev_" + strings.ToLower(name)
}

// newCode makes a new recovery code on the computer by.
func (ms *machines) newCode(by string) {
	ms.t.Helper()
	fresh, err := signing.NewCode().Keys(signtest.Workspace)
	if err != nil {
		ms.t.Fatal(err)
	}
	next, err := fresh.Cosign(signtest.Workspace, ms.w.Next(ms.indexOf(by), func(l *contract.MachineList) { l.Recovery = fresh.Public() }))
	if err != nil {
		ms.t.Fatal(err)
	}
	ms.w.Code = fresh
	s := ms.seatOf(by)
	ms.sits(s.name, s.m, next)
	ms.mu.Lock()
	ms.list = s.m.List()
	ms.mu.Unlock()
}

// foreign are the paths whose signature at the hub is of nobody on the list.
func (c *cluster) foreign() (all []string) {
	c.signs.mu.Lock()
	list := c.signs.list
	c.signs.mu.Unlock()
	on := map[string]bool{}
	for _, m := range c.signs.told(list).Machines {
		on[m.ID] = true
	}
	for opts := (contract.IndexOptions{}); ; {
		page, err := c.base.Index(context.Background(), testNS, opts)
		if err != nil {
			c.t.Fatal(err)
		}
		for _, e := range page.Entries {
			if e.Signed == nil || !on[e.Signed.By] {
				all = append(all, e.Path)
			}
		}
		for _, g := range page.Gone {
			if !on[g.Signed.By] {
				all = append(all, g.Path+" (deleted)")
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			return all
		}
		opts.Cursor = *page.NextCursor
	}
}

// sees is the folder of the hub: "/" is a folder, "-> " a link.
func (c *cluster) sees() map[string]string {
	out := map[string]string{}
	for opts := (contract.IndexOptions{}); ; {
		page, err := c.base.Index(context.Background(), testNS, opts)
		if err != nil {
			c.t.Fatal(err)
		}
		for i := range page.Entries {
			e := &page.Entries[i]
			switch e.Kind {
			case contract.EntryDir:
				out[e.Path] = "/"
			case contract.EntrySymlink:
				out[e.Path] = "-> " + e.Target
			default:
				out[e.Path] = c.textOf(e)
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			return out
		}
		opts.Cursor = *page.NextCursor
	}
}

func (d *device) sees() map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(d.root, func(p string, en fs.DirEntry, err error) error {
		if err != nil || p == d.root {
			return err
		}
		rel, _ := filepath.Rel(d.root, p)
		switch rel = filepath.ToSlash(rel); {
		case en.IsDir():
			out[rel] = "/"
		case en.Type()&fs.ModeSymlink != 0:
			to, _ := os.Readlink(p)
			out[rel] = "-> " + to
		default:
			data, _ := os.ReadFile(p)
			out[rel] = string(data)
		}
		return nil
	})
	return out
}

// restIn syncs all until nothing moves for a while, and says what still moves at the end.
func (c *cluster) restIn(limit time.Duration, devs ...*device) string {
	deadline := time.Now().Add(limit)
	for calm := 0; ; time.Sleep(25 * time.Millisecond) {
		head, why := c.base.Head(testNS), ""
		for _, d := range devs {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			if _, err := d.s.Flush(ctx, testNS); err != nil {
				why += fmt.Sprintf("; %s flush: %v", d.name, err)
			}
			if _, err := d.s.Apply(ctx, testNS); err != nil {
				why += fmt.Sprintf("; %s apply: %v", d.name, err)
			}
			cancel()
			if st := d.s.Status()[0]; st.AppliedSeq != c.base.Head(testNS) || st.PendingUploads+st.PendingDownloads > 0 {
				why += fmt.Sprintf("; %s at %d of %d, %d up, %d down", d.name, st.AppliedSeq, c.base.Head(testNS), st.PendingUploads, st.PendingDownloads)
			}
		}
		if all := c.foreign(); len(all) > 0 && why == "" {
			why = fmt.Sprintf("; %d of nobody, such as %s", len(all), all[0])
		}
		if why == "" && c.base.Head(testNS) == head {
			if calm++; calm == 3 {
				return ""
			}
			continue
		}
		if calm = 0; time.Now().After(deadline) {
			return why
		}
	}
}

func (d *device) lines() (all []string) {
	for _, w := range d.report().Warnings {
		all = append(all, string(w.Code)+": "+w.Message)
	}
	return all
}

// ---- one thing each ----

// The person makes a new recovery code on the first new computer, as one should after typing the old one somewhere, before that one had signed all.
// It breaks too.
func TestPersonLostTwiceWithANewCode(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	names := bulk(old, "work", 8)
	old.flush()
	old.stop()
	first := c.signs.comesByCode("First", old.id) // it never gets to anything
	c.signs.newCode(first)
	c.signs.comesByCode("Second", first)
	n := c.device("Second", contract.DeviceLaptop)
	n.apply()
	n.allThere(names, true)
}

// quota refuses only what signs again, as the hub does when most of the day is used up.
func (d *device) quota(on bool) {
	d.onCommit(func(req contract.CommitRequest) error {
		if on && slices.ContainsFunc(req.Changes, func(ch contract.Change) bool { return ch.Op == contract.OpSign }) {
			return contract.NewError(contract.CodePlatformQuotaExceeded, "the day is used up")
		}
		return nil
	})
}

// The day at the hub is used up, so the new computer signs nothing again yet. The person lets a second computer in with a yes. Then the first one
// goes, and it is removed on the second.
func TestPersonSecondComputerBeforeAllIsSigned(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	names := bulk(old, "work", 8)
	old.flush()
	old.stop()
	c.signs.comesByCode("Newer", old.id)
	n := c.device("Newer", contract.DeviceLaptop, func(cfg *deviceConfig) {
		cfg.storage = func(d *device, s contract.Storage) contract.Storage { d.quota(true); return s }
	})
	n.apply()
	n.allThere(names, true)
	c.signs.comesByYes(n.id, "Desk")
	desk := c.device("Desk", contract.DeviceLaptop)
	desk.apply()
	t.Logf("the second computer says: %q; has the files: %v", desk.lines(), desk.exists(names[0]))
	n.stop()
	if err := desk.s.ReadChanges(testCtx(t), testNS); err != nil { // as lunafold remove does
		t.Fatal(err)
	}
	c.signs.takeOff(desk.id, n.id)
	desk.restart()
	desk.apply()
	t.Logf("after the removal: %q", desk.lines())
	desk.allThere(names, true)
}

// The new computer is a Windows PC, which cannot hold some names. A Mac comes later with a yes.
func TestPersonWindowsAndThenAMac(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	names := []string{"work/a.txt", "work/what: a plan?.txt", "work/aux.txt", "odd./in.txt", "work/f.txt "}
	for _, p := range names {
		old.write(p, "text "+p)
	}
	old.symlink("work/link", "a.txt")
	old.symlink("work/far", "/opt/data:1")
	names = append(names, "work/link", "work/far")
	old.flush()
	old.stop()
	c.signs.comesByCode("PC", old.id)
	pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	why := c.restIn(15*time.Second, pc)
	t.Logf("the PC: %s %q", why, pc.lines())
	c.signs.comesByYes(pc.id, "Mac")
	mac := c.device("Mac", contract.DeviceLaptop)
	why = c.restIn(10*time.Second, pc, mac)
	t.Logf("the Mac: %s %q", why, mac.lines())
	for _, p := range names {
		if !mac.exists(p) {
			t.Errorf("the Mac never gets %q", p)
		}
	}
}

// A folder of the new computer cannot be written in the moment of the first copy: the person brought it back from a disk with other rights.
func TestPersonAFolderWithoutRights(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("rights")
	}
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	old.write("work/a.txt", "a")
	old.write("shut/b.txt", "b")
	old.write("shut/c.txt", "c")
	old.flush()
	old.stop()
	c.signs.comesByCode("Newer", old.id)
	n := c.device("Newer", contract.DeviceLaptop, withFiles(map[string]string{"shut/c.txt": "c"}), func(cfg *deviceConfig) {
		cfg.before = func(d *device) { d.chmod("shut", 0o555) }
	})
	t.Cleanup(func() { _ = os.Chmod(n.abs("shut"), 0o755) })
	n.apply()
	time.Sleep(500 * time.Millisecond)
	t.Logf("with the shut folder: %q; b.txt there: %v; of nobody: %q", n.lines(), n.exists("shut/b.txt"), c.foreign())
	n.chmod("shut", 0o755)
	n.restart()
	for range 5 {
		n.rescan()
		n.apply()
	}
	t.Logf("after it was opened: %q; of nobody: %q", n.lines(), c.foreign())
	n.mustRead("shut/b.txt", "b")
}

// The laptop deleted many files with a yes, shortly before it was lost. A server and another computer that were off have all of them.
func TestPersonManyDeletesBeforeTheLoss(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	desk, box := c.device("Desk", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
	names := bulk(old, "work/shop", 70)
	kept := bulk(old, "work/stays", 20)
	old.flush()
	desk.apply()
	box.apply()
	desk.stop()
	box.stop()
	old.remove("work/shop")
	old.flush()
	old.yesToDeletes(old.deletesWaiting())
	old.flush()
	if n := len(c.remotePaths("work/shop/")); n != 0 {
		t.Fatalf("the hub still has %d of them", n)
	}
	old.stop()
	c.signs.comesByCode("Newer", old.id)
	box.start()
	n := c.device("Newer", contract.DeviceLaptop)
	desk.start()
	if why := c.restIn(20*time.Second, n, desk, box); why != "" {
		t.Error(why)
	}
	for _, d := range []*device{n, desk, box} {
		d.allThere(names, false)
		d.allThere(kept, true)
	}
}

// A database with its -wal.
func TestPersonADatabase(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	old.putDB("work/a.db", "rows", "more")
	old.flush()
	old.putDB("work/a.db", "rows two", "more two")
	old.flush()
	old.stop()
	c.signs.comesByCode("Newer", old.id)
	n := c.device("Newer", contract.DeviceLaptop)
	if why := c.restIn(20*time.Second, n); why != "" {
		t.Error(why)
	}
	n.holdsDB("work/a.db", "rows two", "more two")
}

// ---- stories ----

type lostStory struct {
	t        *testing.T
	c        *cluster
	r        *rand.Rand
	who      string
	n        int
	trace    []string
	problems []string
	win      bool
	calm     bool // nobody is lost
	cutAt    int  // the first copy is cut after so many pieces; 0: as the story says
}

func (s *lostStory) say(f string, a ...any) { s.trace = append(s.trace, fmt.Sprintf(f, a...)) }
func (s *lostStory) bad(f string, a ...any) {
	s.problems = append(s.problems, fmt.Sprintf(f, a...))
}
func (s *lostStory) one(in int) bool { return s.r.Intn(in) == 0 }

func (s *lostStory) text(d *device) string {
	s.n++
	return fmt.Sprintf("%s %d of story %s", d.name, s.n, s.who)
}

func (s *lostStory) name() string {
	s.n++
	dir := []string{"", "d0/", "d1/", "d1/in/", "d2/", "d3/deep/er/"}[s.r.Intn(6)]
	stem := "f" + strconv.Itoa(s.n)
	if s.win && s.one(3) {
		stem = []string{"what: " + stem, stem + "?", stem + ". "}[s.r.Intn(3)]
		return dir + stem
	}
	return dir + stem + ".txt"
}

// changes has a person or a program change something on d, and notes each path whose state it touched.
func (s *lostStory) changes(d *device, touched map[string]bool, writesOnly bool) {
	tree := d.sees()
	var files, dirs []string
	for p, x := range tree {
		if strings.Contains(p, "(conflict from ") || p == "always" {
			continue
		}
		if x == "/" {
			dirs = append(dirs, p)
		} else if !strings.HasPrefix(x, "-> ") {
			files = append(files, p)
		}
	}
	slices.Sort(files)
	slices.Sort(dirs)
	put := func(p, text string) {
		d.write(p, text)
		touched[p] = true
		for q := path.Dir(p); q != "."; q = path.Dir(q) {
			if tree[q] == "" {
				touched[q] = true
			}
		}
	}
	free := func(p string) bool { return tree[p] == "" }
	do := s.r.Intn(12)
	if writesOnly {
		do = s.r.Intn(6)
	}
	switch {
	case do < 4 && len(files) > 0:
		p := files[s.r.Intn(len(files))]
		put(p, s.text(d))
		s.say("%s edits %q", d.name, p)
	case do < 6:
		p := s.name()
		put(p, s.text(d))
		s.say("%s makes %q", d.name, p)
	case do < 8 && len(files) > 0:
		p := files[s.r.Intn(len(files))]
		d.remove(p)
		touched[p] = true
		s.say("%s deletes %q", d.name, p)
	case do == 8 && len(files) > 0:
		p, to := files[s.r.Intn(len(files))], s.name()
		if !free(to) {
			return
		}
		d.mkdir(path.Dir(to))
		put(to, tree[p])
		d.remove(p)
		touched[p] = true
		s.say("%s renames %q to %q", d.name, p, to)
	case do == 9 && len(dirs) > 0:
		p := dirs[s.r.Intn(len(dirs))]
		to := fmt.Sprintf("moved%d", s.n)
		s.n++
		for q := range tree {
			if q == p || strings.HasPrefix(q, p+"/") {
				touched[q], touched[to+q[len(p):]] = true, true
			}
		}
		d.rename(p, to)
		s.say("%s renames the folder %q to %q", d.name, p, to)
	case do == 10 && len(dirs) > 0:
		p := dirs[s.r.Intn(len(dirs))]
		for q := range tree {
			if q == p || strings.HasPrefix(q, p+"/") {
				touched[q] = true
			}
		}
		d.remove(p)
		s.say("%s deletes the folder %q", d.name, p)
	default:
		s.n++
		p := fmt.Sprintf("empty%d", s.n)
		if s.one(2) || runtime.GOOS == "windows" {
			d.mkdir(p)
		} else {
			d.symlink(p, "to-"+strconv.Itoa(s.n))
		}
		touched[p] = true
		s.say("%s makes the folder or link %q", d.name, p)
	}
}

// want is what has to hold at the end: base is the folder that everybody knew, sent the one of the hub when the laptop was lost, own what each
// other device had on its disk when it came back, and touched the paths that these changed.
type want struct {
	base, sent map[string]string
	own        []side
	touched    map[string]bool
	over       map[string]bool // where the found laptop wrote over what it had sent
}

// side is what a device had on its disk when it came back, and what it had known there.
type side struct{ base, has map[string]string }

// aside is the line about what is in kept/files: a text is there twice, and that is no fault.
func aside(l string) bool { return strings.Contains(l, "put into") && strings.Contains(l, "took") }

func isFile(text string) bool { return text != "/" && !strings.HasPrefix(text, "-> ") }

func (s *lostStory) check(when string, w want, devs ...*device) {
	hub := s.c.sees()
	above := map[string]bool{}
	for p := range w.touched {
		for q := path.Dir(p); q != "."; q = path.Dir(q) {
			above[q] = true
		}
	}
	for p, x := range w.sent {
		if now, there := hub[p]; !w.touched[p] && (!there || now != x) {
			s.bad("%s: LOST at the hub: %q was %q, is %q (%v)", when, p, x, now, there)
		}
	}
	for p, x := range hub {
		if _, was := w.sent[p]; !was && !w.touched[p] && !above[p] && !strings.Contains(p, "(conflict from ") {
			s.bad("%s: BACK: %q %q", when, p, x)
		}
		if at := strings.Index(p, " (conflict from "); at >= 0 && isFile(x) && w.sent[p] == "" {
			stem := p[:at]
			if !slices.ContainsFunc(slicesOf(w.touched), func(q string) bool { return strings.HasPrefix(q, stem) }) {
				s.bad("%s: COPY without a reason: %q %q", when, p, x)
			}
		}
	}
	for _, d := range devs {
		here := d.sees()
		win := d.cfg.windows
		for p, x := range hub {
			if now, there := here[p]; !there || now != x {
				if _, rule := windowsName(p); win && (rule != "" || strings.HasPrefix(x, "-> ")) {
					if rule != "" && !slices.ContainsFunc(d.warnings(contract.WarnUnsafePath), func(w contract.Warning) bool {
						at, _ := w.Details["path"].(string)
						return at == p || strings.HasPrefix(p, at+"/")
					}) {
						s.bad("%s: SILENT on %s: %q is not here and nothing says so", when, d.name, p)
					}
					continue
				}
				s.bad("%s: %s has %q (%v) at %q, the hub %q", when, d.name, now, there, p, x)
			}
		}
		for p, x := range here {
			if _, there := hub[p]; !there {
				s.bad("%s: only on %s: %q %q", when, d.name, p, x)
			}
		}
		for _, l := range d.warnings(contract.WarnChangeNotUsed) {
			if !aside(l.Message) {
				s.bad("%s: SAYS %s: %s", when, d.name, l.Message)
			}
		}
		if got := d.toReview(); len(got) > 0 {
			s.bad("%s: ASKS %s: %q", when, d.name, got)
		}
	}
	seen := map[string]bool{}
	for _, x := range hub {
		seen[x] = true
	}
	for i, d := range append([]side{{w.base, w.sent}}, w.own...) {
		for p, x := range d.has {
			if isFile(x) && d.base[p] != x && !seen[x] && !(i == 0 && w.over[p]) {
				s.bad("%s: TEXT of side %d is nowhere in the folder: %q at %q", when, i, x, p)
			}
		}
	}
}

func slicesOf(m map[string]bool) (all []string) {
	for p := range m {
		all = append(all, p)
	}
	return all
}

func (s *lostStory) rests(what string, devs ...*device) {
	if why := s.c.restIn(40*time.Second, devs...); why != "" {
		s.bad("%s: NO REST%s", what, why)
	}
}

func (s *lostStory) run() {
	c, r := s.c, s.r
	c.ownList()
	s.win = s.one(5) && runtime.GOOS != "windows"
	old := c.device("Old", contract.DeviceLaptop)
	old.write("always", "here") // else the folder can become empty, and that stops the sync
	on := []*device{old}
	var desk, box *device
	if s.one(2) {
		desk = c.device("Desk", contract.DeviceLaptop)
		on = append(on, desk)
	}
	if s.one(2) {
		box = c.device("Box", contract.DeviceMachine)
		on = append(on, box)
	}
	nobody := map[string]bool{}
	for range 10 + r.Intn(12) {
		s.changes(on[r.Intn(len(on))], nobody, true)
	}
	s.rests("before", on...)
	w := want{base: c.sees(), touched: map[string]bool{}}

	// Some are off from here on.
	off := map[*device]bool{}
	for _, d := range on[1:] {
		if s.one(3) {
			continue
		}
		off[d] = true
		d.stop()
		s.say("%s is off", d.name)
	}
	boxLost := box != nil && off[box] && s.one(4)
	for range 4 + r.Intn(14) {
		if d := on[r.Intn(len(on))]; d != old && !off[d] {
			s.changes(d, nobody, false)
			var here []*device
			for _, d := range on {
				if !off[d] {
					here = append(here, d)
				}
			}
			s.rests("two at work", here...)
			continue
		}
		s.changes(old, nobody, false)
		if s.one(2) {
			old.flush()
		}
	}
	old.flush()
	old.flush()
	w.sent = c.sees()
	old.stop()
	s.say("the laptop is gone")
	if v := old.sees(); len(v) != len(w.sent) {
		s.bad("the test: the laptop had %d, the hub %d", len(v), len(w.sent))
	}
	for d := range off {
		if d == box && boxLost {
			continue
		}
		for range r.Intn(4) {
			s.changes(d, w.touched, d == box && s.one(2))
		}
	}
	unsent := map[string]bool{}
	found := s.one(3)
	if found {
		for range 1 + r.Intn(4) {
			s.changes(old, unsent, false)
		}
	}
	foundHas := old.sees()

	lost := []string{old.id}
	if boxLost {
		lost = append(lost, box.id)
		s.say("the server is lost too")
	}
	var late []*device
	for _, d := range on[1:] {
		if d == box && boxLost {
			continue
		}
		if off[d] {
			w.own = append(w.own, side{w.base, d.sees()})
		}
		if !off[d] || s.one(2) {
			if off[d] {
				d.start()
				s.say("%s is on again before the new one", d.name)
			}
			off[d] = false
			continue
		}
		late = append(late, d)
	}
	early := s.one(4)
	name := "Newer"
	if early {
		name = "First"
	}
	c.signs.comesByCode(name, lost...)
	var opts []deviceOption
	winNew := s.win && s.one(2)
	if winNew {
		opts = append(opts, onWindowsDisk())
	}
	var left atomic.Int64
	left.Store(1 << 30)
	cut := early || s.one(3)
	if cut {
		left.Store(int64(r.Intn(12)))
	}
	line := func(cfg *deviceConfig) {
		cfg.storage = func(d *device, st contract.Storage) contract.Storage {
			d.onGetBlob(func(string) error {
				if left.Add(-1) < 0 {
					return contract.NewError(contract.CodeUnavailable, "the line is cut")
				}
				return nil
			})
			if early {
				d.quota(true)
			}
			return st
		}
	}
	newer := c.device(name, contract.DeviceLaptop, append(opts, line)...)
	s.say("%s comes with the code (cut %v, a PC %v, will break %v)", name, cut, winNew, early)
	if early {
		time.Sleep(time.Duration(r.Intn(200)) * time.Millisecond)
		newer.stop()
		early = false
		c.signs.comesByCode("Newer", newer.id)
		left.Store(1 << 30)
		newer = c.device("Newer", contract.DeviceLaptop, append(opts, line)...)
		s.say("it broke, and Newer comes with the code")
	} else if cut {
		for range r.Intn(3) {
			left.Store(int64(r.Intn(12)))
			newer.restart()
		}
		left.Store(1 << 30)
		if s.one(2) {
			newer.restart()
		}
	}
	for _, d := range late {
		d.start()
		s.say("%s is on again after it", d.name)
	}
	devs := []*device{newer}
	for _, d := range on[1:] {
		if d != box || !boxLost {
			devs = append(devs, d)
		}
	}
	s.rests("after the loss", devs...)
	s.check("after the loss", w, devs...)
	if len(s.problems) > 0 {
		return
	}

	// Days later.
	for _, d := range devs {
		if s.one(3) {
			d.restart()
		}
	}
	if s.one(3) {
		d := devs[r.Intn(len(devs))]
		d.relists()
	}
	if s.one(2) {
		c.signs.comesByYes(newer.id, "Second")
		second := c.device("Second", contract.DeviceLaptop)
		devs = append(devs, second)
		s.say("a second new computer comes with a yes")
	} else if s.one(3) {
		c.signs.comesByCode("Second", newer.id)
		newer.stop()
		devs[0] = c.device("Second", contract.DeviceLaptop)
		newer = devs[0]
		s.say("the new one is lost too, days later")
	}
	s.rests("later", devs...)
	s.check("later", w, devs...)
	if !found || len(s.problems) > 0 {
		return
	}

	// The old laptop is found. It first runs as it was, then it joins as a new computer.
	if s.one(2) {
		old.start()
		time.Sleep(50 * time.Millisecond)
		old.stop()
	}
	s.rests("found, and not in", devs...)
	s.check("found, and not in", w, devs...)
	c.signs.comesByYes(newer.id, "Old2")
	c.signs.mu.Lock()
	seat := c.signs.of["dev_old2"]
	seat.name = "Old 2"
	c.signs.mu.Unlock()
	old.joinsAgain()
	s.say("the old laptop joins again")
	for p := range unsent {
		w.touched[p] = true
	}
	w.over = unsent
	w.own = append(w.own, side{w.sent, foundHas})
	devs = append(devs, old)
	s.rests("found", devs...)
	s.check("found", w, devs...)
}

func TestPersonStories(t *testing.T) {
	number := func(name string, or int) int {
		if v, err := strconv.Atoi(os.Getenv(name)); err == nil {
			return v
		}
		return or
	}
	from, seeds := number("LOSTLAP_FROM", 1), number("LOSTLAP_SEEDS", 10)
	var mu gosync.Mutex
	bad := 0
	t.Cleanup(func() { t.Logf("%d of %d stories from %d are red", bad, seeds, from) })
	for seed := from; seed < from+seeds; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			s := &lostStory{t: t, c: newCluster(t), r: rand.New(rand.NewSource(int64(seed))), who: strconv.Itoa(seed)}
			s.run()
			if len(s.problems) > 0 {
				mu.Lock()
				bad++
				mu.Unlock()
				t.Errorf("story %d:\n  %s\nwhat happened:\n  %s", seed, strings.Join(s.problems[:min(12, len(s.problems))], "\n  "), strings.Join(s.trace, "\n  "))
			}
		})
	}
}

// ---- stories with repositories ----

func (d *device) allRefs(dir string) string {
	out, err := d.tryGit(dir, "for-each-ref", "--format=%(refname) %(objectname)")
	if err != nil {
		return "error: " + err.Error() + " " + out
	}
	return out
}

func (d *device) state(dir string) string {
	head, _ := d.tryGit(dir, "symbolic-ref", "-q", "HEAD")
	at, err := d.tryGit(dir, "rev-parse", "HEAD")
	st, err2 := d.tryGit(dir, "status", "--porcelain")
	stash, _ := d.tryGit(dir, "stash", "list")
	return fmt.Sprintf("HEAD %q %s\nstatus %q\nstash %q\nerrors %v\n%s", head, at, st, stash, errors.Join(err, err2), d.allRefs(dir))
}

func (s *lostStory) repos() {
	c, r := s.c, s.r
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	var desk *device
	if s.one(2) {
		desk = c.device("Desk", contract.DeviceLaptop)
	}
	old.mkdir("proj")
	old.gitIn("proj", "init", "-q", "-b", "main")
	old.commitIn("proj", "base")
	dirs := []string{"proj"}
	branch := func() string {
		s.n++
		return []string{"side", "feature/x", "fix-", "team/ana/try"}[r.Intn(4)] + strconv.Itoa(s.n)
	}
	work := func(n int) {
		for range n {
			s.n++
			switch do := r.Intn(11); do {
			case 0, 1, 2:
				old.commitIn("proj", "c"+strconv.Itoa(s.n))
				s.say("a commit")
			case 3:
				b := branch()
				old.gitIn("proj", "branch", b)
				s.say("the branch %s", b)
			case 4:
				b := branch()
				old.gitIn("proj", "checkout", "-q", "-b", b)
				old.commitIn("proj", "on"+strconv.Itoa(s.n))
				s.say("on the new branch %s", b)
			case 5:
				old.gitIn("proj", "tag", "v"+strconv.Itoa(s.n))
				s.say("a tag")
			case 6:
				old.gitIn("proj", "pack-refs", "--all")
				s.say("packed refs")
			case 7:
				old.gitIn("proj", "gc", "-q")
				s.say("gc")
			case 8:
				old.write("proj/base.txt", "not committed "+strconv.Itoa(s.n)+"\n")
				if s.one(2) {
					old.gitIn("proj", "stash", "-q")
					s.say("a stash")
				}
			case 9:
				if !slices.Contains(dirs, "proj-tree") {
					if s.one(2) {
						old.relativePaths("proj")
					}
					old.gitIn("proj", "worktree", "add", "-q", "-b", branch(), "../proj-tree")
					old.commitIn("proj-tree", "tree"+strconv.Itoa(s.n))
					dirs = append(dirs, "proj-tree")
					s.say("a worktree")
				} else {
					old.commitIn("proj-tree", "tree"+strconv.Itoa(s.n))
				}
			case 10:
				if !slices.Contains(dirs, "proj/sub") {
					old.mkdir("lib")
					old.gitIn("lib", "init", "-q", "-b", "main")
					old.commitIn("lib", "lib")
					old.gitIn("proj", "-c", "protocol.file.allow=always", "submodule", "add", "-q", "../lib", "sub")
					old.gitIn("proj", "commit", "-q", "-m", "a submodule")
					dirs = append(dirs, "lib", "proj/sub")
					s.say("a submodule")
				} else {
					old.commitIn("proj/sub", "insub"+strconv.Itoa(s.n))
				}
			}
			if s.one(3) {
				old.flush()
			}
		}
	}
	twin := c.device("Twin", contract.DeviceLaptop)
	work(2 + r.Intn(5))
	devs := []*device{old, twin}
	var mine string
	if desk != nil {
		s.rests("before", old, desk, twin)
		desk.stop()
	}
	work(3 + r.Intn(8))
	s.rests("sent", devs...)
	was := map[string]string{}
	for _, d := range dirs { // what a second computer had of it, which is lost with the laptop
		was[d] = twin.state(d)
	}
	files := twin.sees()
	old.stop()
	twin.stop()
	s.say("the laptop is gone")
	if desk != nil && s.one(2) {
		desk.commitIn("proj", "mine-on-the-desk")
		mine = desk.gitIn("proj", "rev-parse", "HEAD")
		s.say("a commit on the desk, which was off")
	}
	if calmLoss || s.calm {
		c.signs.comesByYes(old.id, "Newer")
	} else {
		c.signs.comesByCode("Newer", old.id, twin.id)
	}
	first := s.one(2)
	if desk != nil && first {
		desk.start()
	}
	var left atomic.Int64
	left.Store(1 << 30)
	cut := s.one(3)
	if cut {
		left.Store(int64(r.Intn(20)))
	}
	if s.cutAt > 0 {
		cut = true
		left.Store(int64(s.cutAt - 1))
	}
	n := c.device("Newer", contract.DeviceLaptop, func(cfg *deviceConfig) {
		cfg.storage = func(d *device, st contract.Storage) contract.Storage {
			d.onGetBlob(func(string) error {
				if left.Add(-1) < 0 {
					return contract.NewError(contract.CodeUnavailable, "the line is cut")
				}
				return nil
			})
			return st
		}
	})
	if cut {
		left.Store(1 << 30)
		n.restart()
		s.say("the first copy was cut")
	}
	devs = []*device{n}
	if desk != nil {
		if !first {
			desk.start()
		}
		devs = append(devs, desk)
	}
	s.rests("after the loss", devs...)
	if len(s.problems) > 0 {
		for _, d := range devs {
			s.bad("%s waits for:\n    %s", d.name, d.stillWaits())
		}
		for _, d := range devs {
			d.rescan()
		}
		s.rests("after a full look", devs...)
		for _, d := range devs { // ten minutes later (gitLockMaxWaitMs)
			d.inEngine(func(e *engine) {
				for p, came := range e.gitNewer {
					have := int64(-1)
					if r := e.recs[p]; r != nil {
						have = r.Version
					}
					if d.name == "Desk" {
						s.bad("%s: git's %s is waited for as version %d, the record has %d", d.name, p, came.seq, have)
					}
					came.at = came.at.Add(-time.Hour)
					e.gitNewer[p] = came
				}
			})
			d.rescan()
		}
		n := len(s.problems)
		s.rests("ten minutes later", devs...)
		s.bad("ten minutes later: %d new problems", len(s.problems)-n)
		for _, d := range devs {
			s.bad("%s after a full look waits for:\n    %s\n    %q", d.name, d.stillWaits(), d.lines())
		}
	}
	look := func(when string, d *device) {
		if out, err := d.tryGit("proj", "fsck", "--strict", "--connectivity-only"); err != nil {
			s.bad("%s: fsck on %s: %v %s", when, d.name, err, out)
		}
		for _, dir := range dirs {
			now := d.state(dir)
			if mine == "" {
				if now != was[dir] {
					s.bad("%s: %s on %s was\n%s\nis\n%s", when, dir, d.name, was[dir], now)
				}
				continue
			}
			for _, l := range strings.Split(was[dir], "\n") { // each tip is still in the history of some ref
				ref, id, two := strings.Cut(l, " ")
				if !two || !strings.HasPrefix(ref, "refs/") || ref == "refs/stash" {
					continue
				}
				if out, err := d.tryGit(dir, "for-each-ref", "--contains", id); err != nil || out == "" {
					s.bad("%s: %s of %s is in no ref of %s: %v %s", when, l, dir, d.name, err, out)
				}
			}
		}
		if mine != "" {
			if out, err := d.tryGit("proj", "for-each-ref", "--contains", mine); err != nil || out == "" {
				s.bad("%s: the commit of the desk is in no ref of %s: %v", when, d.name, err)
			}
		}
		if ls := d.warnings(contract.WarnChangeNotUsed); slices.ContainsFunc(ls, func(l contract.Warning) bool { return !aside(l.Message) }) {
			s.bad("%s: SAYS %s: %q\n    %s", when, d.name, d.lines(), d.stillWaits())
			d.rescan()
			d.apply()
			s.bad("%s: after a full look %s says %q\n    %s", when, d.name, d.lines(), d.stillWaits())
		}
		now := d.sees()
		for p, x := range files {
			if strings.Contains(p, ".git/") || strings.HasSuffix(p, ".git") {
				continue
			}
			if now[p] != x && (mine == "" || !strings.HasPrefix(p, "proj/")) {
				s.bad("%s: %s has %q at %q, want %q", when, d.name, now[p], p, x)
			}
		}
	}
	for _, d := range devs {
		look("after the loss", d)
	}
	if len(s.problems) > 0 {
		return
	}
	c.signs.comesByYes(n.id, "Second")
	second := c.device("Second", contract.DeviceLaptop)
	s.rests("later", append(devs, second)...)
	look("later", second)
}

func TestPersonRepositories(t *testing.T) {
	number := func(name string, or int) int {
		if v, err := strconv.Atoi(os.Getenv(name)); err == nil {
			return v
		}
		return or
	}
	from, seeds := number("LOSTLAP_FROM", 1), number("LOSTLAP_REPOS", 4)
	for seed := from; seed < from+seeds; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			s := &lostStory{t: t, c: newCluster(t), r: rand.New(rand.NewSource(int64(seed) * 7919)), who: strconv.Itoa(seed)}
			s.repos()
			if len(s.problems) > 0 {
				t.Errorf("repository %d:\n  %s\nwhat happened:\n  %s", seed, strings.Join(s.problems[:min(30, len(s.problems))], "\n  "), strings.Join(s.trace, "\n  "))
			}
		})
	}
}

// The first copy of a repository with a linked worktree is cut after each piece in turn, once with a loss and once without. LOSTLAP_SEED takes
// another repository.
func TestPersonACutFirstCopy(t *testing.T) {
	seed := 51
	if v, err := strconv.Atoi(os.Getenv("LOSTLAP_SEED")); err == nil {
		seed = v
	}
	for _, calm := range []bool{false, true} {
		for at := 1; at <= 60; at += 3 {
			t.Run(fmt.Sprintf("calm=%v/%d", calm, at), func(t *testing.T) {
				t.Parallel()
				s := &lostStory{t: t, c: newCluster(t), r: rand.New(rand.NewSource(int64(seed) * 7919)), who: strconv.Itoa(seed), calm: calm, cutAt: at}
				s.repos()
				if len(s.problems) > 0 {
					t.Errorf("cut after %d pieces:\n  %s", at-1, strings.Join(s.problems[:min(30, len(s.problems))], "\n  "))
				}
			})
		}
	}
}

// A plain repository: its branch stands older in packed-refs and newer in a file of its own. The first copy of a second computer is cut when that one
// file is still on its way, and goes on after a start. Nobody is lost. The branch must not go back to the older commit on any computer.
func TestPersonABranchStillOnItsWay(t *testing.T) {
	for _, anew := range []bool{true, false} { // the program starts again, or only the line is back
		t.Run(fmt.Sprintf("restart=%v", anew), func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			old := c.device("Old", contract.DeviceLaptop)
			old.mkdir("proj")
			old.gitIn("proj", "init", "-q", "-b", "main")
			for i := range 4 {
				old.commitIn("proj", "c"+strconv.Itoa(i))
			}
			old.gitIn("proj", "pack-refs", "--all")
			old.commitIn("proj", "c4")
			old.commitIn("proj", "c5")
			old.flush()
			was := old.state("proj")
			ref, _ := old.read("proj/.git/refs/heads/main")
			c.signs.comesByYes(old.id, "Newer")
			var back atomic.Bool
			n := c.device("Newer", contract.DeviceLaptop, func(cfg *deviceConfig) {
				cfg.storage = func(d *device, st contract.Storage) contract.Storage {
					d.onGetBlob(func(sha string) error {
						if !back.Load() && sha == digestBytes([]byte(ref)).Chunks[0].SHA256 {
							return contract.NewError(contract.CodeUnavailable, "the line is cut")
						}
						return nil
					})
					return st
				}
			})
			t.Logf("cut: packed-refs %v, the branch's file %v", n.exists("proj/.git/packed-refs"), n.exists("proj/.git/refs/heads/main"))
			back.Store(true)
			if anew {
				n.restart()
			}
			s := &lostStory{t: t, c: c}
			s.rests("after the cut", old, n)
			for _, d := range []*device{old, n} {
				if now := d.state("proj"); now != was {
					s.bad("%s was\n%s\nis\n%s", d.name, was, now)
				}
			}
			if len(s.problems) > 0 {
				t.Error(strings.Join(s.problems, "\n  "))
			}
		})
	}
}

// The new laptop has a smaller disk than the lost one, and one large file never finds room. A second computer with room comes later with a yes.
func TestPersonASmallerDisk(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	names := bulk(old, "work", 4)
	big := strings.Repeat("0123456789abcdef", 1<<16)
	old.write("work/film.bin", big)
	old.flush()
	old.stop()
	c.signs.comesByCode("Newer", old.id)
	n := c.device("Newer", contract.DeviceLaptop, func(cfg *deviceConfig) {
		cfg.storage = func(d *device, st contract.Storage) contract.Storage {
			d.onGetBlob(func(sha string) error {
				if data, _ := c.base.Blob(sha); len(data) > 1000 {
					return syscall.ENOSPC
				}
				return nil
			})
			return st
		}
	})
	why := c.restIn(5*time.Second, n)
	t.Logf("the new one: %s %q of nobody %q\n%s", why, n.lines(), c.foreign(), n.stillWaits())
	n.allThere(names, true)
	n.restart()
	why = c.restIn(2*time.Second, n)
	t.Logf("again: %s %q\n%s", why, n.lines(), n.stillWaits())
	c.signs.comesByYes(n.id, "Desk")
	desk := c.device("Desk", contract.DeviceLaptop)
	why = c.restIn(5*time.Second, desk)
	t.Logf("the second: %s %q", why, desk.lines())
	desk.allThere(names, true)
	desk.mustRead("work/film.bin", big)
}

// He pressed the wrong button. What does he read, and what comes of it?
func TestPersonTheWrongButton(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	names := bulk(old, "work", 8)
	old.flush()
	old.stop()
	was := lostOut
	lostOut = true
	c.signs.comesByCode("Newer", old.id)
	lostOut = was
	n := c.device("Newer", contract.DeviceLaptop)
	n.apply()
	t.Logf("he reads: %q", n.lines())
	// He starts anew with the code: the lost one is on no list any more, so nobody can be named.
	c.signs.comesByCode("Again", n.id)
	a := c.device("Again", contract.DeviceLaptop)
	a.apply()
	t.Logf("again: %q", a.lines())
	a.allThere(names, true)
}
