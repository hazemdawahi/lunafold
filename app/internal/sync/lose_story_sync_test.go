package sync

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Random stories: two or three computers with one repository below a folder. People give folders, files, branches and tags other capitals,
// commit, stage, stash, pack and prune, are off for a while, and the program is killed at any change of the disk (Mac). No text, no commit
// and nothing that stays on one computer may be lost, and all have the same names at the end.
// LOSE_FROM, LOSE_SEEDS, LOSE_STEPS.

type loseDev struct {
	*device
	real string // its folder as the disk spells it
	mu   gosync.Mutex
	ops  int
	dead bool
	db   []byte
	off  bool
}

func (l *loseDev) dbFile() string { return filepath.Join(l.stateDir, "sync.db") }

// touch is asked before each change of the disk: from the one on at which the program is killed nothing changes any more.
func (l *loseDev) touch() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dead {
		return syscall.EIO
	}
	if l.ops == 0 {
		return nil
	}
	if l.ops--; l.ops > 0 {
		return nil
	}
	l.db, _ = os.ReadFile(l.dbFile())
	l.dead = true
	return syscall.EIO
}

func (l *loseDev) isDead() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.dead
}

type loseSky struct {
	mu gosync.Mutex
	by map[string]*loseDev
}

func (s *loseSky) touch(h dirHandle) error {
	p := losePath(h)
	if p == "" {
		return nil
	}
	s.mu.Lock()
	var at *loseDev
	for root, l := range s.by {
		if p == root || strings.HasPrefix(p, root+"/") {
			at = l
		}
	}
	s.mu.Unlock()
	if at == nil {
		return nil
	}
	return at.touch()
}

func newLoseSky(t *testing.T) *loseSky {
	sky := &loseSky{by: map[string]*loseDev{}}
	remove, replace, swap, move := removeEntry, replaceEntry, swapEntry, moveEntry
	removeEntry = func(h dirHandle, n string, dir bool) error {
		if err := sky.touch(h); err != nil {
			return err
		}
		return remove(h, n, dir)
	}
	replaceEntry = func(h dirHandle, a, b string) error {
		if err := sky.touch(h); err != nil {
			return err
		}
		return replace(h, a, b)
	}
	swapEntry = func(h dirHandle, a, b string) error {
		if err := sky.touch(h); err != nil {
			return err
		}
		return swap(h, a, b)
	}
	moveEntry = func(h dirHandle, a string, to dirHandle, b string) error {
		if err := sky.touch(h); err != nil {
			return err
		}
		return move(h, a, to, b)
	}
	t.Cleanup(func() { removeEntry, replaceEntry, swapEntry, moveEntry = remove, replace, swap, move })
	return sky
}

type loseWorld struct {
	t      *testing.T
	r      *repo
	rnd    *rand.Rand
	ds     []*loseDev
	texts  map[string]string // a text that nobody replaced or deleted → where
	made   map[string]string // commits
	stash  map[string]string
	own    map[string]map[string]string // device → text that never syncs → where
	n      int
	log    []string
	counts map[string]int
}

func (w *loseWorld) say(f string, a ...any) { w.log = append(w.log, fmt.Sprintf(f, a...)) }

func loseOwn(p string) bool {
	return strings.Contains("/"+p, "/build/") || strings.Contains("/"+p, "/node_modules/") || baseOf(p) == ".env"
}

// disk are the files and the folders of d; repos the folders with a repository.
func (l *loseDev) disk() (files map[string]string, dirs, repos []string) {
	files = map[string]string{}
	_ = filepath.WalkDir(l.root, func(p string, en fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(l.root, p)
		rel = filepath.ToSlash(rel)
		switch {
		case rel == ".":
		case en.IsDir() && en.Name() == ".git":
			if _, err := os.Stat(filepath.Join(p, "HEAD")); err == nil {
				repos = append(repos, parentOf(rel))
			}
			return fs.SkipDir
		case en.IsDir():
			dirs = append(dirs, rel)
		default:
			files[nfc(rel)], _ = l.read(rel)
		}
		return nil
	})
	return files, dirs, repos
}

func (w *loseWorld) commits(l *loseDev) map[string]bool {
	ids := map[string]bool{}
	_, _, repos := l.disk()
	for _, repo := range repos {
		out, _ := l.tryGit(repo, "rev-list", "--all", "HEAD")
		if strings.Contains(out, "fatal") {
			out, _ = l.tryGit(repo, "rev-list", "--all")
		}
		for _, id := range strings.Fields(out) {
			ids[id] = true
		}
		out, _ = l.tryGit(repo, "log", "-g", "--format=%H", "refs/stash", "--")
		for _, id := range strings.Fields(out) {
			ids[id] = true
		}
	}
	return ids
}

func (w *loseWorld) save(l *loseDev, p string) {
	old, had := l.read(p)
	w.n++
	text := fmt.Sprintf("text %d of %s\n", w.n, l.name)
	if err := os.MkdirAll(filepath.Dir(l.abs(p)), 0o755); err != nil {
		return
	}
	if err := os.WriteFile(l.abs(p), []byte(text), 0o644); err != nil {
		return
	}
	if had {
		delete(w.texts, old)
	}
	w.texts[text] = p
	w.say("%s saves %s: %q for %q", l.name, p, text, old)
}

func otherCapitals(rnd *rand.Rand, n string) string {
	if n == "" || n[0] == '.' {
		return n
	}
	if rnd.IntN(3) == 0 {
		return strings.ToUpper(n[:len(n)-len(filepath.Ext(n))]) + filepath.Ext(n)
	}
	if up := strings.ToUpper(n[:1]) + n[1:]; up != n {
		return up
	}
	return strings.ToLower(n)
}

func loseOne[T any](rnd *rand.Rand, l []T) (v T) {
	if len(l) > 0 {
		v = l[rnd.IntN(len(l))]
	}
	return v
}

func (w *loseWorld) act(l *loseDev) {
	files, dirs, repos := l.disk()
	slices.Sort(dirs)
	repo := loseOne(w.rnd, repos)
	var synced []string
	for p := range files {
		if !loseOwn(p) && baseOf(p) != ".gitignore" {
			synced = append(synced, p)
		}
	}
	slices.Sort(synced)
	do := func(args ...string) {
		if repo == "" {
			return
		}
		out, err := l.tryGit(repo, args...)
		w.say("%s: git %v in %s: %v %.90q", l.name, args, repo, err, out)
	}
	commit := func() {
		if repo == "" {
			return
		}
		w.save(l, joinPath(repo, fmt.Sprintf("new%d.txt", w.n+1)))
		do("add", "-A")
		do("commit", "-q", "-m", fmt.Sprint("c", w.n))
		if id, err := l.tryGit(repo, "rev-parse", "HEAD"); err == nil {
			w.made[id] = fmt.Sprintf("%s, %d", l.name, w.n)
		}
	}
	rename := func(p string) {
		if p == "" {
			return
		}
		to := joinPath(parentOf(p), otherCapitals(w.rnd, baseOf(p)))
		if !loseFolds(l) {
			if _, err := os.Lstat(l.abs(to)); err == nil {
				return
			}
		}
		if to != p {
			w.say("%s: %s is %s now: %v", l.name, p, to, os.Rename(l.abs(p), l.abs(to)))
			w.counts["recased"]++
		}
	}
	switch w.rnd.IntN(20) {
	case 0, 1:
		if p := loseOne(w.rnd, synced); p != "" {
			w.save(l, p)
		}
	case 2, 3:
		commit()
	case 4, 5, 6:
		var up []string
		for _, d := range dirs {
			if !loseOwn(d+"/x") || strings.Count(d, "/") < 2 {
				up = append(up, d)
			}
		}
		rename(loseOne(w.rnd, up))
	case 7:
		rename(loseOne(w.rnd, synced))
	case 8, 9:
		out, _ := l.tryGit(repo, "for-each-ref", "--format=%(refname:short)", "refs/heads")
		if b := loseOne(w.rnd, strings.Fields(out)); b != "" && repo != "" && !strings.Contains(b, "conflict") {
			to := joinPath(parentOf(b), otherCapitals(w.rnd, baseOf(b)))
			if up := parentOf(b); up != "" && w.rnd.IntN(2) == 0 {
				to = joinPath(otherCapitals(w.rnd, up), baseOf(b))
			}
			do("branch", "-M", b, to)
		}
	case 10:
		do("branch", loseOne(w.rnd, []string{"fix/a", "Fix/a", "fix/b", "side", "Side"})) // fails when it is there
	case 11:
		if p := loseOne(w.rnd, synced); p != "" && repo != "" && isUnder(p, repo) {
			w.save(l, p)
			do("add", "-A")
		}
	case 12:
		do("gc", "-q", "--prune=now")
	case 13:
		do("pack-refs", "--all")
	case 14:
		if repo != "" && len(w.stash) == 0 {
			p := joinPath(repo, "base.txt")
			if old, had := l.read(p); had {
				w.n++
				_ = os.WriteFile(l.abs(p), []byte(fmt.Sprintf("aside %d\n", w.n)), 0o644)
				out, err := l.tryGit(repo, "stash", "push", "-q", "--", "base.txt")
				now, _ := l.read(p)
				if id, e := l.tryGit(repo, "rev-parse", "-q", "--verify", "refs/stash"); e == nil {
					w.stash[id] = l.name
				}
				if now != old { // what git has there is older than what was saved
					delete(w.texts, old)
					if _, know := w.texts[now]; !know && strings.HasPrefix(now, "text") {
						w.texts[now] = p
					}
				}
				w.say("%s: git stash in %s: %v %.90q", l.name, repo, err, out)
			}
		}
	case 15, 16:
		if repo != "" {
			w.n++
			p := joinPath(repo, loseOne(w.rnd, []string{"build/out.bin", "node_modules/x/i.js", ".env", "src/in/build/o.o"}))
			text := fmt.Sprintf("own %d of %s", w.n, l.name)
			old, _ := l.read(p)
			if err := errors.Join(os.MkdirAll(filepath.Dir(l.abs(p)), 0o755), os.WriteFile(l.abs(p), []byte(text), 0o644)); err == nil {
				delete(w.own[l.name], old)
				w.own[l.name][text] = p
				w.say("%s has %s for itself: %q for %q", l.name, p, text, old)
			}
		}
	case 17:
		do("status", "--porcelain")
	case 18:
		if p := loseOne(w.rnd, synced); p != "" {
			old, _ := l.read(p)
			if os.Remove(l.abs(p)) == nil {
				delete(w.texts, old)
				w.say("%s deletes %s: %q", l.name, p, old)
			}
		}
	case 19:
		if p := loseOne(w.rnd, dirs); p != "" && !loseOwn(p+"/x") {
			w.save(l, joinPath(p, fmt.Sprintf("n%d.txt", w.n+1)))
		}
	}
}

func loseFolds(l *loseDev) bool {
	a, err := os.Stat(l.root)
	b, err2 := os.Stat(filepath.Join(filepath.Dir(l.root), strings.ToUpper(filepath.Base(l.root))))
	return err == nil && err2 == nil && os.SameFile(a, b)
}

func (w *loseWorld) sync(l *loseDev) {
	if l.off {
		if w.rnd.IntN(2) == 0 {
			l.start()
			l.off = false
			w.say("%s is on again", l.name)
		}
		return
	}
	how, after := w.rnd.IntN(11), w.rnd.IntN(6)
	var err error
	round := func() error {
		if w.rnd.IntN(2) == 0 {
			_, err := l.s.Apply(testCtx(w.t), testNS)
			return err
		}
		_, err := l.s.Flush(testCtx(w.t), testNS)
		return err
	}
	switch how {
	case 0, 1:
		_, err = l.s.Apply(testCtx(w.t), testNS)
	case 2:
		l.restart()
	case 3:
		at := after
		l.onCommit(func(req contract.CommitRequest) error { // the answer is lost
			if at--; at != -1 {
				return nil
			}
			if _, err := l.st.Storage.Commit(testCtx(w.t), testNS, req); err == nil {
				return contract.NewError(contract.CodeUnavailable, "the answer was lost")
			}
			return nil
		})
		_, err = l.s.Flush(testCtx(w.t), testNS)
		l.onCommit(nil)
	case 4:
		err = l.s.Rescan(testCtx(w.t), testNS)
	case 5, 6: // it goes away after some commits
		at := after
		l.onCommit(func(contract.CommitRequest) error {
			if at--; at < 0 {
				return contract.NewError(contract.CodeUnavailable, "it is away")
			}
			return nil
		})
		ctx := testCtx(w.t)
		done := make(chan struct{})
		go func() { _, err = l.s.Flush(ctx, testNS); close(done) }()
		select {
		case <-done:
		case <-time.After(1500 * time.Millisecond):
		}
		if l.stop(); w.rnd.IntN(2) == 0 {
			l.off = true
		}
		<-done
		l.onCommit(nil)
		if !l.off {
			l.start()
		}
		w.counts["went away"]++
	case 7, 8: // it is killed at a change of the disk
		l.mu.Lock()
		l.ops = 1 + w.rnd.IntN(30)
		l.mu.Unlock()
		l.onCommit(func(contract.CommitRequest) error {
			if l.isDead() {
				return contract.NewError(contract.CodeUnavailable, "it is dead")
			}
			return nil
		})
		done := make(chan struct{})
		go func() { err = round(); close(done) }()
		for wait := true; wait; {
			select {
			case <-done:
				wait = false
			case <-time.After(300 * time.Millisecond):
				wait = !l.isDead()
			}
		}
		l.stop()
		<-done
		l.mu.Lock()
		if l.dead {
			if err := os.WriteFile(l.dbFile(), l.db, 0o600); err != nil {
				w.t.Error(err)
			}
			w.counts["killed"]++
			w.say("%s was killed", l.name)
		}
		l.dead, l.ops, l.db = false, 0, nil
		l.mu.Unlock()
		l.onCommit(nil)
		l.start()
	default:
		_, err = l.s.Flush(testCtx(w.t), testNS)
	}
	w.say("%s syncs, kind %d (%d): %v", l.name, how, after, err)
}

// settle goes on through flushes that fail, for 90 s, and says how often one failed.
// tries is a flush that may fail: settle goes on.
func (l *loseDev) tries() {
	if _, err := l.s.Flush(testCtx(l.t), testNS); err != nil {
		l.t.Logf("%s: the first flush of %s: %v", l.t.Name(), l.name, err)
	}
}

func (w *loseWorld) settle() {
	w.t.Helper()
	failed, last, deadline := 0, "", time.Now().Add(25*time.Second)
	for rest := 0; rest < 3; {
		head, waiting, wrong := w.r.c.base.Head(testNS), int64(0), 0
		for _, l := range w.ds {
			if _, err := l.s.Flush(testCtx(w.t), testNS); err != nil {
				wrong++
				last = l.name + " flush: " + err.Error()
			}
			if _, err := l.s.Apply(testCtx(w.t), testNS); err != nil {
				wrong++
				last = l.name + " apply: " + err.Error()
			}
			for _, it := range l.s.Reviews(testNS) {
				rest = -1
				if err := l.s.AcceptReview(testCtx(w.t), testNS, it.Path); err != nil {
					last = l.name + " accept: " + err.Error()
				}
			}
			st := l.s.Status()[0]
			waiting += st.PendingUploads + st.PendingDownloads
		}
		failed += wrong
		if rest++; waiting > 0 || wrong > 0 || w.r.c.base.Head(testNS) != head {
			rest = 0
		}
		if time.Now().After(deadline) {
			for _, l := range w.ds {
				w.bad("NO REST: %s: %d of its flushes failed, last %q; %+v", l.name, failed, last, l.s.Status()[0])
				w.bad("NO REST: %s waits with %q", l.name, l.s.PendingPaths(testNS))
			}
			return
		}
		if waiting > 0 || wrong > 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if failed > 0 {
		w.counts["failed flushes"] += failed
		w.t.Logf("%s: FAILED FLUSH: %d times until it went on, last %q", w.t.Name(), failed, last)
		if os.Getenv("LOSE_STRICT") != "" {
			w.bad("FAILED FLUSH: %d times until it went on, last %q", failed, last)
		}
	}
}

func (w *loseWorld) bad(f string, a ...any) {
	w.t.Helper()
	w.t.Errorf("%s: "+f, append([]any{w.t.Name()}, a...)...)
}

func (w *loseWorld) check() {
	names := map[string][]string{}
	for _, l := range w.ds {
		files, _, repos := l.disk()
		all := slices.Collect(maps.Values(files))
		for text, p := range w.texts {
			if !slices.Contains(all, text) {
				w.bad("LOST text %q of %s, on %s", text, p, l.name)
			}
		}
		for text, p := range w.own[l.name] {
			if !slices.Contains(all, text) {
				w.bad("LOST what stays there: %q of %s, on %s", text, p, l.name)
			}
		}
		has := w.commits(l)
		for id, by := range w.made {
			if !has[id] {
				w.bad("LOST commit %.10s of %s, on %s", id, by, l.name)
			}
		}
		for id, by := range w.stash {
			if !has[id] {
				w.bad("LOST stash %.10s of %s, on %s", id, by, l.name)
			}
		}
		out := ""
		for _, repo := range repos {
			if o, err := l.tryGit(repo, "-c", "core.commitGraph=false", "fsck", "--strict", "--no-dangling"); err != nil {
				w.bad("%s: %s is not whole: %v %s", l.name, repo, err, o)
			}
			o, _ := l.tryGit(repo, "for-each-ref", "--format=%(refname) %(objectname)")
			head, _ := l.read(repo + "/.git/HEAD")
			out += repo + ": " + o + " HEAD " + head + "\n"
		}
		if len(repos) == 0 {
			w.bad("%s has no repository", l.name)
		}
		names[out] = append(names[out], l.name)
		maps.DeleteFunc(files, func(p, _ string) bool { return loseOwn(p) })
		out = ""
		for _, p := range slices.Sorted(maps.Keys(files)) {
			out += fmt.Sprintf("%s=%q ", p, files[p])
		}
		names[out] = append(names[out], l.name)
		var hub []string
		for _, p := range w.r.c.remotePaths("") {
			if en, _ := w.r.c.entry(p); en.Kind != contract.EntryDir && !inGit(p) {
				hub = append(hub, p)
			}
		}
		slices.Sort(hub)
		if here := slices.Sorted(maps.Keys(files)); !slices.Equal(here, hub) {
			w.bad("DIFFER: %s has %q, the hub %q; warnings %+v", l.name, here, hub, loseWarns(l))
		}
	}
	if len(names) != 2 {
		for k, by := range names {
			w.bad("DIFFER: %v: %s", by, k)
		}
	}
}

// loseWarns are the warnings of l in short.
func loseWarns(l *loseDev) (out []string) {
	for _, w := range l.report().Warnings {
		out = append(out, fmt.Sprintf("%s %v %.60s", w.Code, w.Details, w.Message))
	}
	return out
}

func loseNumber(name string, or int) int {
	v := or
	if s := os.Getenv("LOSE_" + name); s != "" {
		_, _ = fmt.Sscan(s, &v)
	}
	return v
}

func gitStaysQuiet(t *testing.T) {
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "maintenance.autoDetach")
	t.Setenv("GIT_CONFIG_VALUE_0", "false")
	t.Setenv("GIT_CONFIG_KEY_1", "gc.autoDetach")
	t.Setenv("GIT_CONFIG_VALUE_1", "false")
}

func TestLoseStory(t *testing.T) {
	needsGit(t)
	gitStaysQuiet(t)
	sky, linux := newLoseSky(t), newLinuxDisk(t)
	from, seeds, steps := loseNumber("FROM", 500000), loseNumber("SEEDS", 6), loseNumber("STEPS", 45)
	var mu gosync.Mutex
	total := map[string]int{}
	t.Cleanup(func() { t.Logf("%d stories from %d: %v", seeds, from, total) })
	for seed := from; seed < from+seeds; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			c := newCluster(t)
			c.gitAuth = loseOne(rand.New(rand.NewPCG(uint64(seed), 3)), []string{"dev_mac", "dev_other"})
			w := &loseWorld{t: t, r: &repo{t: t, c: c}, rnd: rand.New(rand.NewPCG(uint64(seed), 11)), texts: map[string]string{}, made: map[string]string{},
				stash: map[string]string{}, own: map[string]map[string]string{}, counts: map[string]int{}}
			add := func(name string, kind contract.DeviceKind, opts ...deviceOption) {
				d := c.device(name, kind, opts...)
				real, err := filepath.EvalSymlinks(d.root)
				if err != nil {
					t.Fatal(err)
				}
				l := &loseDev{device: d, real: real}
				sky.mu.Lock()
				sky.by[real] = l
				sky.mu.Unlock()
				t.Cleanup(func() { sky.mu.Lock(); delete(sky.by, real); sky.mu.Unlock() })
				w.ds, w.r.devs, w.own[name] = append(w.ds, l), append(w.r.devs, d), map[string]string{}
			}
			add("Mac", contract.DeviceLaptop)
			add("Other", contract.DeviceLaptop)
			if seed%3 == 0 && linux != "" {
				root := filepath.Join(linux, fmt.Sprint("s", seed))
				add("Linux", contract.DeviceMachine, withRoot(root))
				t.Cleanup(func() { _ = os.RemoveAll(root) })
			}
			defer func() {
				if t.Failed() {
					t.Log(t.Name() + "\n" + strings.Join(w.log, "\n"))
				}
			}()
			a := w.ds[0]
			a.write("work/notes.txt", "text notes\n")
			a.write("work/proj/.gitignore", "build/\nnode_modules/\n.env\n")
			a.write("work/proj/src/in/x.txt", "text x\n")
			a.write("work/proj/src/in/y.txt", "text y\n")
			a.gitIn("work/proj", "init", "-q", "-b", "main")
			w.made[a.commitIn("work/proj", "base")] = "base"
			w.texts["text notes\n"], w.texts["text x\n"], w.texts["text y\n"] = "work/notes.txt", "work/proj/src/in/x.txt", "work/proj/src/in/y.txt"
			a.gitIn("work/proj", "branch", "fix/a")
			a.gitIn("work/proj", "tag", "v1")
			w.r.settle()
			for range steps {
				if w.rnd.IntN(5) < 3 {
					w.act(loseOne(w.rnd, w.ds))
				} else {
					w.sync(loseOne(w.rnd, w.ds))
				}
			}
			for _, l := range w.ds {
				if l.off {
					l.start()
				}
			}
			w.settle()
			w.check()
			mu.Lock()
			for k, n := range w.counts {
				total[k] += n
			}
			mu.Unlock()
		})
	}
}
