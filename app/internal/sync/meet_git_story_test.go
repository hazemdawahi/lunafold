package sync

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Git where the parts of the file sync meet: 2 or 3 machines, the real git, a hub that is away or goes back, a computer that leaves or is lost, a
// command that keeps the project. STORY_SEEDS=<from>-<to>; STORY_ONLY=<words of the kind>; STORY_SAY=1 prints each step at once.

type meetKind struct{ alone, anew, caps, sub, wt, hold, back, leave, lost, npm, ignore bool }

func (k meetKind) String() string {
	var out []string
	for name, on := range map[string]bool{"alone": k.alone, "anew": k.anew, "caps": k.caps, "sub": k.sub, "wt": k.wt, "hold": k.hold, "back": k.back, "leave": k.leave,
		"lost": k.lost, "npm": k.npm, "ignore": k.ignore} {
		if on {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return strings.Join(out, "+")
}

// aheadClock is the clock of this computer, and a while later when a story asks for that.
type aheadClock struct {
	contract.Clock
	by atomic.Int64
}

func (c *aheadClock) Now() time.Time { return c.Clock.Now().Add(time.Duration(c.by.Load())) }

type meetGit struct {
	*repo
	clock         *aheadClock
	kind          meetKind
	rnd           *rand.Rand
	made, dropped map[string]string // commit → by whom
	loose         map[string]string // commit → who took a name from it, while another one still led there
	stashed       map[string]string
	popped        map[string]bool   // by the person, so it may go from every machine, also from one that only hears of the stash later
	alive         map[string]string // text → where and by whom
	took          map[string]string // device and path → the text that an act took away there last
	inside        *device           // the device in whose commit an act of its own runs: its engine waits for that
	cmd           *jobsHere
	held          bool
	off           map[string]int // device → how many of its syncs still find no hub
	yesterday     func()
	gone          []*device
	n             int
	log           []string
	server        bool // one of the machines is a server, whose changes keep more (state.md §18.11)
	red           []string
}

func (w *meetGit) say(f string, a ...any) {
	line := fmt.Sprintf(f, a...)
	if os.Getenv("STORY_SAY") != "" {
		fmt.Fprintln(os.Stderr, "SAY", time.Now().Format("05.000"), line)
	}
	if os.Getenv("STORY_REFS") != "" {
		for _, d := range w.devs {
			out, _ := d.tryGit("proj", "for-each-ref", "--format=%(refname:short)=%(objectname:short=7)")
			head, _ := d.read("proj/.git/HEAD")
			line += fmt.Sprintf("\n          %s: HEAD %.30s %s", d.name, strings.TrimSpace(strings.TrimPrefix(head, "ref: refs/heads/")), strings.ReplaceAll(out, "\n", " "))
		}
	}
	w.log = append(w.log, line)
}

func (w *meetGit) bad(f string, a ...any) {
	line := fmt.Sprintf(f, a...)
	w.red = append(w.red, line)
	w.t.Error(line)
}

func (w *meetGit) repos(d *device) (in []string) {
	for _, p := range []string{"proj", "proj/lib/sub", "cl"} {
		if d.exists(p+"/.git") && !(p == "proj/lib/sub" && !d.exists("proj/.git/modules/lib/sub/HEAD")) { // with .git somebody threw its repository away
			in = append(in, p)
		}
	}
	return in
}

// reach is what each ref, and each HEAD without a branch, of d leads to.
func (w *meetGit) reach(d *device, in string) map[string][]string {
	out := map[string][]string{}
	heads := map[string]string{}
	refs, _ := d.tryGit(in, "for-each-ref", "--format=%(refname) %(objectname)")
	for l := range strings.Lines(refs) {
		if name, id, ok := strings.Cut(strings.TrimSpace(l), " "); ok && isObjectID(id) {
			heads[name] = id
		}
	}
	trees, _ := d.tryGit(in, "worktree", "list", "--porcelain")
	at := ""
	for l := range strings.Lines(trees) {
		l = strings.TrimSpace(l)
		if id, ok := strings.CutPrefix(l, "HEAD "); ok {
			at = id
		}
		if l == "detached" && at != strings.Repeat("0", 40) {
			heads["detached "+at] = at
		}
	}
	for name, id := range heads {
		if ids, err := d.tryGit(in, "rev-list", id); err == nil {
			out[name] = strings.Fields(ids)
		}
	}
	return out
}

func union(of map[string][]string) map[string]bool {
	out := map[string]bool{}
	for _, ids := range of {
		for _, id := range ids {
			out[id] = true
		}
	}
	return out
}

func (w *meetGit) stashes(d *device) []string {
	out, err := d.tryGit("proj", "log", "-g", "--format=%H", "refs/stash", "--")
	if err != nil {
		return nil
	}
	return strings.Fields(out)
}

type meetSnap struct {
	reach   map[string]map[string][]string
	files   map[string]string
	stashes []string
}

// filesNow is d.files(""), also while the sync there is still at work: then a file goes and comes between two looks, and it looks until two are the same.
func filesNow(d *device) map[string]string {
	d.t.Helper()
	var was map[string]string
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		now, whole := map[string]string{}, true
		_ = filepath.WalkDir(d.root, func(p string, en os.DirEntry, err error) error {
			rel, _ := filepath.Rel(d.root, p)
			if rel = filepath.ToSlash(rel); err == nil && en.Type().IsRegular() && !inGit(rel) && !strings.Contains(rel, tmpPrefix) { // what the sync sets aside for a moment is no file of a person
				var data []byte
				data, err = os.ReadFile(p)
				now[rel] = string(data)
			}
			whole = whole && err == nil
			return nil
		})
		if whole && maps.Equal(was, now) {
			return now
		}
		was = now
	}
	d.t.Fatal("the files never rest on " + d.name)
	return nil
}

func (w *meetGit) snap(d *device) meetSnap {
	s := meetSnap{map[string]map[string][]string{}, filesNow(d), w.stashes(d)}
	for _, in := range []string{"proj", "proj/lib/sub", "cl"} {
		if d.exists(in + "/.git") {
			s.reach[in] = w.reach(d, in)
		}
	}
	return s
}

// theirs is what names of a person lead to. Lunafold's own marks for the HEAD of each worktree go with the worktree.
func theirs(of map[string][]string) map[string]bool {
	of = maps.Clone(of)
	maps.DeleteFunc(of, func(ref string, _ []string) bool { return strings.HasPrefix(ref, "refs/lunafold/worktrees/") })
	return union(of)
}

// synced says whether text is what the sync knows of p on d, and whether it came from another device.
func (w *meetGit) synced(d *device, p, text string) (known, came bool) {
	id := digestBytes([]byte(text)).ContentID
	if d == w.inside {
		e, there := w.c.entry(p)
		return there && e.ContentID == id, there && e.ContentID == id && e.DeviceID != d.id
	}
	d.inEngine(func(e *engine) {
		if r := e.recs[p]; r != nil && r.ContentID == id {
			known, came = true, r.Writer != d.id
		}
	})
	return known, came
}

// over takes out what the sync put on d in the middle of the act and the act then wrote over. Nobody can know that a program which saves a file has not looked at
// what came some milliseconds before. So that save counts, and what came is among the older versions at the hub (state.md §5.4).
func (w *meetGit) over(d *device, was, now meetSnap) {
	if d == w.inside {
		return // its sync waits for the act
	}
	d.inEngine(func(e *engine) {
		for text, by := range w.alive {
			p, _, _ := strings.Cut(by, " by ")
			r := e.recs[p]
			if r == nil || r.Writer == d.id || was.files[p] == text || now.files[p] == text || r.ContentID != digestBytes([]byte(text)).ContentID {
				continue
			}
			// What stands there has to be younger than what the sync says that it put there.
			if st, err := e.lstatPath(p); err == nil && (st.Kind == kindNone || max(st.MtimeNs, st.CtimeNs) >= max(r.Local.MtimeNs, r.Local.CtimeNs)) {
				delete(w.alive, text)
			}
		}
	})
}

// notes compares what d had before one act with what it has now.
func (w *meetGit) notes(d *device, was meetSnap, what string) {
	now := w.snap(d)
	for _, in := range []string{"proj", "proj/lib/sub", "cl"} {
		before, after := theirs(was.reach[in]), theirs(now.reach[in])
		for id := range after {
			if _, known := w.made[id]; !known {
				w.made[id] = in + " " + what
				ids, _ := d.tryGit(in, "rev-list", id)
				for _, id := range strings.Fields(ids) { // what it stands on lives with it. A branch that lands in the middle of an act gives nothing back that a person took away
					delete(w.dropped, id)
				}
			}
		}
		for id := range before {
			if !after[id] {
				w.dropped[id] = what
			}
		}
		for ref, ids := range was.reach[in] {
			left := map[string]bool{}
			for _, id := range now.reach[in][ref] {
				left[id] = true
			}
			for _, id := range ids {
				if !left[id] {
					w.loose[id] = ref + " by " + what
				}
			}
		}
	}
	// Nobody wrote what the sync itself put here in the middle of the act. And after git stash push and pop with no look in between nobody
	// wrote for the sync either, so a newer text of another one goes over it.
	back := map[string]bool{}
	for p, text := range now.files {
		if was.files[p] != text {
			known, came := w.synced(d, p, text)
			back[p] = came || known && w.took[d.name+" "+p] == text
		}
	}
	for p, text := range was.files {
		if now.files[p] != text {
			delete(w.alive, text)
			w.took[d.name+" "+p] = text
		}
	}
	for p, text := range now.files {
		if was.files[p] != text && text != "" && !back[p] && !strings.HasPrefix(text, "gitdir: ") {
			w.alive[text] = p + " by " + what
		}
	}
	w.over(d, was, now)
	for _, id := range now.stashes {
		if !slices.Contains(was.stashes, id) && !w.popped[id] {
			w.stashed[id] = what
		}
	}
	for _, id := range was.stashes {
		if !slices.Contains(now.stashes, id) {
			delete(w.stashed, id)
		}
	}
}

func (w *meetGit) act(d *device) {
	w.n++
	n := fmt.Sprintf("%d-%s", w.n, d.name)
	was := w.snap(d)
	var said []string
	do := func(in string, args ...string) bool {
		out, err := d.tryGit(in, args...)
		said = append(said, fmt.Sprintf("git %s: %v %.110q", strings.Join(args, " "), err, out))
		return err == nil
	}
	branches := func(in string) []string {
		out, _ := d.tryGit(in, "for-each-ref", "--format=%(refname:short)", "refs/heads")
		return strings.Fields(out)
	}
	one := func(all []string) string {
		if len(all) == 0 {
			return "main"
		}
		return all[w.rnd.IntN(len(all))]
	}
	shared := "proj/" + []string{"a.txt", "b.txt", "sub dir/c.txt"}[w.rnd.IntN(3)]
	if !d.exists("proj") {
		w.say("%s: no proj", d.name)
		return
	}
	commit := func(in string) { do(in, "commit", "-q", "-m", n) }
	abort := func(what string) {
		if w.rnd.IntN(3) > 0 {
			do("proj", what, "--abort")
		}
	}
	switch k := w.rnd.IntN(40); k {
	case 0, 1, 2, 3:
		d.write(shared, "text "+n+"\n")
		do("proj", "add", "-A")
		commit("proj")
	case 4, 5, 6:
		d.write("proj/f"+n+".txt", "new "+n+"\n")
		do("proj", "add", "-A")
		commit("proj")
	case 7:
		d.write(shared, "only saved "+n+"\n")
	case 8: // stops in the middle
		d.write(shared, "only staged "+n+"\n")
		do("proj", "add", "-A")
	case 9:
		commit("proj")
	case 10, 11:
		d.write("proj/f"+n+".txt", "amended "+n+"\n")
		do("proj", "add", "-A")
		do("proj", "commit", "-q", "--amend", "-m", n)
	case 12, 13:
		if !do("proj", "rebase", "-q", one(branches("proj"))) {
			abort("rebase")
		}
	case 14:
		if w.rnd.IntN(2) == 0 {
			do("proj", "rebase", "--abort")
		} else {
			do("proj", "merge", "--abort")
		}
	case 15, 16:
		if !do("proj", "merge", "-q", "-m", n, one(branches("proj"))) {
			abort("merge")
		}
	case 17:
		do("proj", "reset", "-q", "--hard", []string{"HEAD~1", "HEAD", one(branches("proj"))}[w.rnd.IntN(3)])
	case 18:
		do("proj", "reset", "-q", []string{"--soft", "--mixed"}[w.rnd.IntN(2)], "HEAD~1")
	case 19, 20:
		do("proj", "switch", "-q", one(branches("proj")))
	case 21:
		do("proj", "switch", "-q", "-c", fmt.Sprint("side", w.rnd.IntN(4)))
	case 22:
		if w.rnd.IntN(2) == 0 {
			do("proj", "switch", "-q", "--detach")
		} else {
			do("proj", "switch", "-q", "main")
		}
	case 23, 24:
		d.write(shared, "stashed "+n+"\n")
		do("proj", "stash", "push", "-q", "-m", n)
	case 25:
		top, _ := d.tryGit("proj", "rev-parse", "-q", "--verify", "refs/stash")
		if do("proj", "stash", "pop", "-q") {
			w.popped[strings.TrimSpace(top)] = true
		}
	case 26:
		do("proj", "branch", []string{"-d", "-D"}[w.rnd.IntN(2)], one(branches("proj")))
	case 27:
		if w.kind.caps {
			do("proj", "branch", []string{"fix", "Fix", "FIX", "Main"}[w.rnd.IntN(4)])
		} else {
			do("proj", "branch", fmt.Sprint("fix", w.rnd.IntN(3)))
		}
	case 28:
		switch w.rnd.IntN(3) {
		case 0:
			do("proj", "tag", "-f", "v1")
		case 1:
			do("proj", "tag", "-a", "-m", n, "t"+n)
		default:
			do("proj", "tag", "-d", "v1")
		}
	case 29:
		do("proj", "gc", "-q", "--prune=now")
	case 30:
		do("proj", "pack-refs", "--all")
	case 31:
		do("proj", "repack", "-q", "-a", "-d")
	case 32, 33:
		if !w.kind.wt {
			break
		}
		there := slices.DeleteFunc([]string{"wt0", "wt1", "wt2"}, func(p string) bool { return !d.exists(p + "/.git") })
		switch what := w.rnd.IntN(6); {
		case len(there) == 0 || what == 0:
			p := fmt.Sprint("wt", w.rnd.IntN(3))
			if w.rnd.IntN(3) == 0 {
				do("proj", "worktree", "add", "-q", "--detach", "../"+p)
			} else {
				do("proj", "worktree", "add", "-q", "-b", p+"-"+fmt.Sprint(w.n), "../"+p)
			}
		case what == 1:
			do("proj", "worktree", "move", "../"+one(there), "../"+fmt.Sprint("wt", w.rnd.IntN(3)))
		case what == 2:
			do("proj", "worktree", "remove", "--force", "../"+one(there))
		default:
			p := one(there)
			d.write(p+"/g"+n+".txt", "in a worktree "+n+"\n")
			do(p, "add", "-A")
			commit(p)
		}
	case 34, 35:
		if !w.kind.sub || !d.exists("proj/lib/sub/.git") {
			break
		}
		switch w.rnd.IntN(5) {
		case 0:
			do("proj/lib/sub", "gc", "-q", "--prune=now")
		case 1:
			do("proj/lib/sub", "switch", "-q", "-C", "main")
		case 2:
			do("proj/lib/sub", "commit", "-q", "--allow-empty", "--amend", "-m", n)
		default:
			d.write("proj/lib/sub/s"+n+".txt", "in the submodule "+n+"\n")
			do("proj/lib/sub", "add", "-A")
			commit("proj/lib/sub")
			if w.rnd.IntN(2) == 0 {
				do("proj", "add", "lib/sub")
				commit("proj")
			}
		}
	case 36:
		if !d.exists("cl") && w.rnd.IntN(2) == 0 {
			do("", "clone", "-q", "--no-local", d.abs("proj"), "cl")
		} else if d.exists("cl/.git") {
			d.write("cl/h"+n+".txt", "in the clone "+n+"\n")
			do("cl", "add", "-A")
			commit("cl")
			if w.rnd.IntN(3) == 0 {
				do("cl", "gc", "-q", "--prune=now")
			}
		}
	case 37:
		if w.kind.npm {
			d.write("proj/.npmrc", "//registry/"+n+"\n")
			do("proj", "add", "-f", ".npmrc")
			commit("proj")
		}
	case 38:
		if w.kind.ignore {
			if files := strings.Fields(d.tracked()); len(files) > 0 {
				p := one(files)
				old, _ := d.read("proj/.gitignore")
				do("proj", "rm", "-q", "--cached", p)
				d.write("proj/.gitignore", old+"/"+p+"\n")
				do("proj", "add", ".gitignore")
				commit("proj")
			}
		}
	case 39:
		if w.kind.anew {
			d.rmRepo("proj/.git")
			do("proj", "init", "-q", "-b", "main")
			do("proj", "config", "gc.auto", "0")
			do("proj", "config", "worktree.useRelativePaths", "true")
			do("proj", "add", "-A")
			commit("proj")
		}
	}
	w.notes(d, was, d.name+" in step "+fmt.Sprint(w.n))
	if len(said) == 0 {
		said = []string{"nothing of git"}
	}
	head, _ := d.tryGit("proj", "log", "-1", "--format=%h %D")
	w.say("%d %s: %s; now %.60s", w.n, d.name, strings.Join(said, "; "), head)
}

// tracked are the ordinary files of git in proj that somebody could take out of it.
func (d *device) tracked() string {
	out, _ := d.tryGit("proj", "ls-files", "f*.txt", "a.txt")
	return out
}

func (w *meetGit) sync(d *device) {
	if w.off[d.name] > 0 {
		w.off[d.name]--
		w.say("%s finds no hub", d.name)
		return
	}
	how, at := w.rnd.IntN(12), w.rnd.IntN(3)
	other := w.devs[w.rnd.IntN(len(w.devs))]
	var err error
	hook := func(fn func(contract.CommitRequest) error) {
		d.onCommit(func(req contract.CommitRequest) error {
			if at--; at != -1 {
				return nil
			}
			return fn(req)
		})
		_, err = d.s.Flush(testCtx(w.t), testNS)
		d.onCommit(nil)
	}
	switch how {
	case 0, 1:
		_, err = d.s.Apply(testCtx(w.t), testNS)
	case 2:
		d.restart()
	case 3:
		hook(func(req contract.CommitRequest) error { // the answer is lost
			if _, err := d.st.Storage.Commit(testCtx(w.t), testNS, req); err == nil {
				return contract.NewError(contract.CodeUnavailable, "the answer was lost")
			}
			return nil
		})
	case 4:
		hook(func(contract.CommitRequest) error {
			return contract.NewError(contract.CodeUnavailable, "the hub is away")
		})
		w.off[d.name] = w.rnd.IntN(4)
	case 5:
		if !w.kind.alone {
			hook(func(contract.CommitRequest) error {
				w.inside = d
				defer func() { w.inside = nil }()
				w.act(d)
				return nil
			})
		}
	case 6:
		if other != d && !w.kind.alone && w.off[other.name] == 0 {
			hook(func(contract.CommitRequest) error {
				w.act(other)
				_, _ = other.s.Flush(testCtx(w.t), testNS)
				return nil
			})
		}
	case 7:
		d.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "too old"))
		_, err = d.s.Apply(testCtx(w.t), testNS)
	case 8: // the line breaks while files come, and the program starts again
		d.st.FailNext("GetBlob", contract.NewError(contract.CodeUnavailable, "the hub is away"))
		_, err = d.s.Apply(testCtx(w.t), testNS)
		if at == 0 {
			d.restart()
		}
	case 9:
		d.write("proj/.git/index.lock", "")
		_, err = d.s.Flush(testCtx(w.t), testNS)
		d.remove("proj/.git/index.lock")
	default:
		_, err = d.s.Flush(testCtx(w.t), testNS)
	}
	w.say("%s syncs, kind %d: %v", d.name, how, err)
}

func (w *meetGit) rest(when string) bool {
	began, late := time.Now(), 0
	for rest := 0; rest < 2; {
		head, waiting := w.c.base.Head(testNS), int64(0)
		for _, d := range w.devs {
			_, err1 := d.s.Flush(testCtx(w.t), testNS)
			_, err2 := d.s.Apply(testCtx(w.t), testNS)
			if err1 != nil || err2 != nil {
				waiting++
			}
			st := d.s.Status()[0]
			waiting += st.PendingUploads + st.PendingDownloads
			for _, it := range d.s.Reviews(testNS) {
				waiting++
				if err := d.s.AcceptReview(testCtx(w.t), testNS, it.Path); err != nil {
					w.say("%s: accept %s: %v", d.name, it.Path, err)
				}
			}
		}
		if rest++; waiting > 0 || w.c.base.Head(testNS) != head {
			rest = 0
		}
		for i, ahead := range []time.Duration{11 * time.Minute, time.Hour, 7 * time.Hour} { // what waits for the walk after a machine left (signAgainWaitMs)
			if after := time.Duration(15+15*i) * time.Second; time.Since(began) > after && late == i {
				late++
				w.clock.by.Add(int64(ahead))
				w.say("no rest %s after %s: it is %s later now", when, after, ahead)
			}
		}
		if time.Since(began) > 75*time.Second {
			w.bad("NO REST %s: %d changes wait\n%s", when, waiting, (&gitWorld{repo: w.repo}).waits())
			return false
		}
		if waiting > 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if d := time.Since(began); d > 25*time.Second {
		w.say("SLOW to rest %s: %s", when, d.Round(time.Second))
	}
	return true
}

func (d *device) hasKept(text string) bool {
	found := false
	for _, dir := range []string{filepath.Join(d.stateDir, "kept"), filepath.Join(filepath.Dir(d.stateDir), "kept")} {
		_ = filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
			if err == nil && e.Type().IsRegular() {
				if b, _ := os.ReadFile(p); string(b) == text {
					found = true
				}
			}
			return nil
		})
	}
	return found
}

var (
	meetKept   = regexp.MustCompile(`-from-|refs/lunafold/`)
	meetIgnore = regexp.MustCompile(`/\.npmrc$`)
)

func (w *meetGit) ignored(p string) bool {
	if meetIgnore.MatchString(p) {
		return true
	}
	for _, d := range w.devs {
		for _, f := range []string{"proj/.gitignore", "cl/.gitignore"} {
			rules, _ := d.read(f)
			for l := range strings.Lines(rules) {
				if "proj"+strings.TrimSpace(l) == p {
					return true
				}
			}
		}
	}
	return false
}

// spelledApart names the branches, in small letters, that stand in other capitals on another machine. On a disk that folds names no git
// can have both: each machine keeps its own, and each commit gets a name of its own beside them (D-1567).
func (w *meetGit) spelledApart() map[string]bool {
	as, apart := map[string]string{}, map[string]bool{}
	for _, d := range w.devs {
		for _, in := range w.repos(d) {
			out, _ := d.tryGit(in, "for-each-ref", "--format=%(refname)", "refs/heads")
			for name := range strings.Lines(out) {
				name = strings.TrimSpace(name)
				low := in + " " + strings.ToLower(name)
				if was := as[low]; was != "" && was != name && !meetKept.MatchString(name) {
					apart[low] = true
				}
				as[low] = name
			}
		}
	}
	return apart
}

// alike are the lines of refs without those that each machine has its own way, and the names that Lunafold made for their commits.
func alike(in string, lines []string, apart map[string]bool) []string {
	return slices.DeleteFunc(slices.Clone(lines), func(l string) bool {
		name, _, _ := strings.Cut(l, " ")
		name, _, _ = strings.Cut(name, "-from-")
		return apart[in+" "+strings.ToLower(name)]
	})
}

func (w *meetGit) check(when string) {
	refs := map[string]string{}
	capitals, apart, onApart := map[string]bool{}, w.spelledApart(), false
	status := map[string]string{}
	haves := map[string]map[string]bool{}
	for _, d := range w.devs {
		have := map[string]bool{}
		blobs := ""
		for _, in := range w.repos(d) {
			if out, err := d.tryGit(in, "-c", "core.commitGraph=false", "fsck", "--strict", "--no-dangling", "--no-reflogs"); err != nil {
				w.bad("FSCK %s, %s, %s: %v %.400s", when, d.name, in, err, out)
			} else if out, err := d.tryGit(in, "-c", "core.commitGraph=false", "fsck", "--no-dangling"); err != nil {
				w.bad("REFLOG %s, %s, %s: %v %.300s", when, d.name, in, err, out)
			}
			out, _ := d.tryGit(in, "for-each-ref", "--format=%(refname) %(objectname)")
			head, _ := d.read(in + "/.git/HEAD")
			names := map[string]bool{}
			var lines []string
			for l := range strings.Lines(out) {
				name, _, _ := strings.Cut(strings.TrimSpace(l), " ")
				if low := strings.ToLower(name); names[low] {
					capitals[low] = true
				} else {
					names[low] = true
				}
				lines = append(lines, strings.TrimSpace(l))
			}
			refs[d.name] += in + "\n" + strings.Join(alike(in, lines, apart), "\n") + "\nHEAD " + head
			onApart = onApart || apart[in+" "+strings.ToLower(strings.TrimSpace(strings.TrimPrefix(head, "ref: ")))]
			maps.Copy(have, union(w.reach(d, in)))
			all, _ := d.tryGit(in, "rev-list", "--all", "--objects")
			blobs += all
			if in == "proj" && w.kind.alone && !w.kind.wt && !w.server && meetKept.MatchString(out) {
				w.bad("KEPT after ordinary moves, %s, %s: %s", when, d.name, out)
			}
			st, _ := d.tryGit(in, "--no-optional-locks", "status", "--porcelain", "--untracked-files=all")
			status[d.name] += in + "\n" + st + "\n"
		}
		for _, p := range []string{"wt0", "wt1", "wt2"} {
			if d.exists(p) {
				if _, err := d.tryGit(p, "rev-parse", "HEAD"); err != nil && d.exists(p+"/.git") {
					w.bad("WORKTREE %s, %s: %s has no HEAD: %v", when, d.name, p, err)
				}
				st, _ := d.tryGit(p, "--no-optional-locks", "status", "--porcelain", "--untracked-files=all")
				status[d.name] += p + "\n" + st + "\n"
			}
		}
		list := w.stashes(d)
		for _, id := range list {
			ids, _ := d.tryGit("proj", "rev-list", id)
			for _, id := range strings.Fields(ids) {
				have[id] = true
			}
		}
		haves[d.name] = have
		for id, by := range w.stashed {
			if !slices.Contains(list, id) && !have[id] {
				w.bad("LOST stash %s of %s, %s, on %s; %s", id[:8], by, when, d.name, w.where(d, id))
			}
		}
		for _, x := range d.report().Warnings {
			if r, _ := x.Details["rule"].(string); x.Code == contract.WarnGitLocked || r == "commit_missing" || r == "git_locked" {
				w.bad("SAYS %s, %s: %s %s %v", when, d.name, x.Code, x.Message, x.Details["path"])
			}
		}
		w.texts(d, when, blobs)
	}
	for _, d := range w.devs {
		have := haves[d.name]
		for id, by := range w.made {
			if w.dropped[id] == "" && !have[id] {
				if len(capitals) > 0 && slices.ContainsFunc(w.devs, func(x *device) bool { return haves[x.name][id] }) {
					continue
				}
				if l := w.loose[id]; l != "" {
					w.bad("LOST? commit %s of %s, %s, on %s; its name went: %s; %s", id[:8], by, when, d.name, l, w.where(d, id))
				} else {
					w.bad("LOST commit %s of %s, %s, on %s; %s", id[:8], by, when, d.name, w.where(d, id))
				}
			}
		}
	}
	for _, in := range []string{"proj", "wt0", "wt1", "wt2"} {
		says := map[string]string{}
		for _, d := range w.devs {
			if d.exists(in + "/.git") {
				says[d.name], _ = d.tryGit(in, "--no-optional-locks", "status", "--porcelain", "--", ".npmrc")
			}
		}
		if some := slices.Compact(slices.Sorted(maps.Values(says))); len(some) > 1 {
			w.bad("NPMRC %s, %s: %q", when, in, says)
		}
	}
	if len(capitals) == 0 && len(slices.Compact(slices.Sorted(maps.Values(refs)))) != 1 {
		w.bad("DIFFER in refs, %s:\n%s", when, show(refs))
	}
	first := w.devs[0]
	for _, d := range w.devs[1:] {
		a, b := first.files(""), d.files("")
		for p := range a {
			if b[p] != a[p] && !w.ignored(p) {
				w.bad("DIFFER %s: %s is %q on %s and %q on %s", when, p, a[p], first.name, b[p], d.name)
			}
		}
		for p := range b {
			if _, there := a[p]; !there && !w.ignored(p) {
				w.bad("DIFFER %s: %s is only on %s: %q", when, p, d.name, b[p])
			}
		}
	}
	if len(capitals) == 0 && !onApart && len(slices.Compact(slices.Sorted(maps.Values(status)))) != 1 && !w.kind.ignore && !w.kind.npm {
		w.bad("STATUS %s:\n%s", when, show(status))
	}
}

func show(of map[string]string) (out string) {
	for _, k := range slices.Sorted(maps.Keys(of)) {
		out += "== " + k + "\n" + of[k] + "\n"
	}
	return out
}

func (w *meetGit) texts(d *device, when, blobs string) {
	here := map[string]bool{}
	for _, text := range d.files("") {
		here[text] = true
	}
	for text, by := range w.alive {
		if here[text] {
			continue
		}
		p, _, _ := strings.Cut(by, " by ")
		if slices.ContainsFunc(w.devs, func(x *device) bool { return x.hasKept(text) }) {
			continue
		}
		cmd := exec.Command(gitProgram(), "hash-object", "--stdin")
		cmd.Stdin = strings.NewReader(text)
		id, _ := cmd.Output()
		if strings.Contains(blobs, strings.TrimSpace(string(id))) {
			continue
		}
		if w.ignored(p) && slices.ContainsFunc(w.devs, func(x *device) bool { return slices.Contains(slices.Collect(maps.Values(x.files(""))), text) }) {
			continue
		}
		w.bad("LOST text %q at %s, %s, on %s", text, by, when, d.name)
	}
}

func (w *meetGit) where(d *device, id string) string {
	var out []string
	for _, in := range w.repos(d) {
		kind, _ := d.tryGit(in, "cat-file", "-t", id)
		by, _ := d.tryGit(in, "for-each-ref", "--contains", id, "--format=%(refname)")
		logs, _ := exec.Command("grep", "-rl", id, d.abs(in+"/.git"), "--include=*", "--exclude-dir=objects").Output()
		out = append(out, fmt.Sprintf("%s has it as %.20q, refs that lead to it %q, files that name it %q", in, kind, by, strings.ReplaceAll(string(logs), d.root, "")))
	}
	return strings.Join(out, "; ")
}

// leaves takes d off the list. What nobody else and no hub has by then goes with it.
func (w *meetGit) leaves(d *device) {
	var err error
	full := false
	if w.rnd.IntN(3) > 0 { // most computers say goodbye after a last sync, and some in the middle of one
		if w.rnd.IntN(3) == 0 {
			at := w.rnd.IntN(4)
			d.onCommit(func(contract.CommitRequest) error {
				if at--; at < 0 {
					return contract.NewError(contract.CodeUnavailable, "the lid is closed")
				}
				return nil
			})
		}
		for range 3 {
			_, err = d.s.Flush(testCtx(w.t), testNS)
			_, _ = d.s.Apply(testCtx(w.t), testNS)
		}
		d.onCommit(nil)
		st := d.s.Status()[0]
		full = err == nil && st.PendingUploads+st.PendingDownloads == 0 && len(d.s.Reviews(testNS)) == 0
	}
	d.stop()
	rest := slices.DeleteFunc(slices.Clone(w.devs), func(x *device) bool { return x == d })
	if !full {
		has := map[string]bool{}
		for _, x := range rest {
			for _, in := range w.repos(x) {
				maps.Copy(has, union(w.reach(x, in)))
			}
			for _, id := range w.stashes(x) {
				has[id] = true
			}
		}
		for id := range w.made {
			if !has[id] {
				w.dropped[id] = "left with " + d.name
			}
		}
		for id := range w.stashed {
			if !has[id] {
				delete(w.stashed, id)
			}
		}
		own := slices.Collect(maps.Values(d.files("")))
		for text := range w.alive {
			if slices.Contains(own, text) && !slices.ContainsFunc(rest, func(x *device) bool { return slices.Contains(slices.Collect(maps.Values(x.files(""))), text) }) {
				delete(w.alive, text)
			}
		}
	}
	for p, text := range d.files("") { // what git ignores never went up: it goes with the computer, also when all else was at the hub
		if w.ignored(p) && !slices.ContainsFunc(rest, func(x *device) bool { return slices.Contains(slices.Collect(maps.Values(x.files(""))), text) }) {
			delete(w.alive, text)
		}
	}
	w.say("%s leaves, all of it was at the hub: %v (%v), lost: %v", d.name, full, err, w.kind.lost)
	if w.devs = rest; w.kind.lost {
		w.c.signs.byCode("Newer", []string{d.id}, nil)
		w.devs = append(w.devs, w.c.device("Newer", contract.DeviceLaptop, withClock(w.clock)))
	} else {
		by := w.devs[slices.IndexFunc(w.devs, func(x *device) bool { return x.kind == contract.DeviceLaptop })]
		if err := by.s.ReadChanges(testCtx(w.t), testNS); err != nil { // as the program does before it asks the person
			w.bad("ReadChanges of %s: %v", by.name, err)
		}
		w.c.signs.takeOff(by.id, d.id)
	}
	for _, x := range w.devs {
		x.s.ListsChanged()
	}
	w.c.mu.Lock()
	if w.c.gitAuth == d.id {
		w.c.gitAuth = w.devs[slices.IndexFunc(w.devs, func(x *device) bool { return x.kind == contract.DeviceLaptop })].id
	}
	w.c.mu.Unlock()
}

func meetStory(t *testing.T, seed uint64, kind meetKind) {
	c := newCluster(t)
	c.ownList()
	clk := &aheadClock{Clock: contract.SystemClock}
	w := &meetGit{repo: &repo{t: t, c: c}, clock: clk, kind: kind, rnd: rand.New(rand.NewPCG(seed, 23)), made: map[string]string{}, dropped: map[string]string{}, loose: map[string]string{},
		stashed: map[string]string{}, popped: map[string]bool{}, alive: map[string]string{}, took: map[string]string{}, off: map[string]int{}}
	a, b := c.device("Mac", contract.DeviceLaptop, withClock(clk)), c.device("Other", contract.DeviceLaptop, withClock(clk))
	w.devs = []*device{a, b}
	if seed%4 != 1 {
		w.server = true
		w.devs = append(w.devs, c.device("Server", contract.DeviceMachine, withClock(clk)))
	} else {
		w.devs = append(w.devs, c.device("Third", contract.DeviceLaptop, withClock(clk)))
	}
	last := w.devs[2]
	w.cmd = runs(last)
	c.mu.Lock()
	c.gitAuth = []string{a.id, a.id, a.id, b.id}[w.rnd.IntN(4)]
	c.mu.Unlock()
	defer func() {
		if t.Failed() || os.Getenv("STORY_LOG") != "" {
			t.Logf("the authority was %s\n%s", c.gitAuth, strings.Join(w.log, "\n"))
		}
		if len(w.red) > 0 {
			line, _, _ := strings.Cut(w.red[0], "\n")
			fmt.Fprintf(os.Stderr, "STORY %d %s: %.420s\n", seed, kind, line)
		}
	}()
	a.write("proj/a.txt", "a\n")
	a.write("proj/b.txt", "b\n")
	a.write("proj/sub dir/c.txt", "c\n")
	a.gitIn("proj", "init", "-q", "-b", "main")
	a.relativePaths("proj")
	a.gitIn("proj", "config", "gc.auto", "0")
	if kind.npm {
		a.write("proj/.npmrc", "//registry/base\n")
		a.gitIn("proj", "add", "-f", ".npmrc")
	}
	a.commitIn("proj", "base")
	if kind.sub {
		a.mkdir("../src")
		a.gitIn("../src", "init", "-q", "-b", "main")
		a.commitIn("../src", "src")
		a.gitIn("proj", "-c", "protocol.file.allow=always", "submodule", "add", "-q", a.abs("../src"), "lib/sub")
		a.commitIn("proj", "with a submodule")
	}
	w.notes(a, meetSnap{}, "the beginning")
	if !w.rest("at the beginning") {
		return
	}
	steps := 20 + w.rnd.IntN(22)
	leaveAt, backAt, backFrom := 8+w.rnd.IntN(steps-8), 0, 0
	if kind.back {
		backFrom = w.rnd.IntN(steps - 4)
		backAt = backFrom + 2 + w.rnd.IntN(steps-backFrom-2)
		if kind.leave || kind.lost { // the hub forgets nothing that only a computer that left had
			backAt = min(backAt, leaveAt-1)
			backFrom = min(backFrom, backAt)
		}
	}
	yesterday := c.base
	for i := range steps {
		if kind.back && i == backFrom {
			yesterday = c.base.Copy()
			w.say("the hub's day before")
		}
		if kind.back && i == backAt && yesterday != c.base {
			c.base = yesterday
			again := w.rnd.IntN(2) == 0
			for _, d := range w.devs {
				if again {
					d.on(c.base)
				} else {
					d.reconnects(c.base)
				}
			}
			w.say("the hub went back, with new starts: %v", again)
		}
		if (kind.leave || kind.lost) && i == leaveAt {
			w.leaves([]*device{a, b}[w.rnd.IntN(2)])
		}
		d := w.devs[w.rnd.IntN(len(w.devs))]
		switch {
		case kind.hold && w.rnd.IntN(8) == 0:
			if w.held = !w.held; w.held {
				if err := w.cmd.ask("proj"); err != nil {
					w.held = false
					w.say("no command in proj: %v", err)
				} else {
					w.say("%s: a command begins in proj", last.name)
				}
			} else {
				w.cmd.end("proj")
				w.say("%s: the command ends", last.name)
			}
		case kind.alone:
			if w.off[d.name] = 0; !w.rest("before " + d.name + " works") {
				return
			}
			w.act(d)
			w.act(d)
			w.sync(d)
		case w.rnd.IntN(5) < 3:
			w.act(d)
		default:
			w.sync(d)
		}
	}
	if w.held {
		w.cmd.end("proj")
	}
	if !w.rest("at the end") {
		return
	}
	if kind.leave { // the branch of who was removed has its commit everywhere before that walk signs the rest (D-1737)
		clk.by.Add(int64(11 * time.Minute))
		if !w.rest("eleven minutes later") {
			return
		}
		for _, d := range w.devs {
			for _, in := range w.repos(d) {
				out, err := d.tryGit(in, "-c", "core.commitGraph=false", "fsck", "--no-dangling", "--no-reflogs")
				lines := slices.DeleteFunc(strings.Split(out, "\n"), func(l string) bool { // a name that leads to a branch which still waits for that walk
					return strings.HasSuffix(l, "invalid sha1 pointer "+strings.Repeat("0", 40))
				})
				if err != nil && len(lines) > 0 {
					w.bad("FSCK eleven minutes later, %s, %s: %v %.400q", d.name, in, err, lines)
				}
			}
		}
	}
	if kind.leave || kind.lost { // what waits for another look at all that the machine left (fullRescanIntervalS)
		clk.by.Add(int64(70 * time.Minute))
		if !w.rest("an hour later") {
			return
		}
	}
	w.check("at the end")
	head := c.base.Head(testNS)
	for range 3 {
		for _, d := range w.devs {
			d.flush()
			d.apply()
			d.rescan()
		}
	}
	if now := c.base.Head(testNS); now != head {
		var paths []string
		page, _ := c.base.As(a.id, a.name).Changes(context.Background(), testNS, head, contract.ChangesOptions{})
		for _, ch := range page.Changes {
			for _, it := range ch.Items {
				paths = append(paths, string(it.Op)+" "+it.Path)
			}
		}
		w.bad("GOES ON: %d new changes at rest: %.300q", now-head, paths)
	}
	w.devs = append(w.devs, c.device("Late", contract.DeviceLaptop, withClock(clk)))
	if w.rest("with a new computer") {
		w.check("with a new computer")
	}
}

func meetKindOf(seed uint64) meetKind {
	rnd := rand.New(rand.NewPCG(seed, 5))
	on := func(in int) bool { return rnd.IntN(in) == 0 }
	k := meetKind{alone: on(7), anew: on(9), caps: on(7), sub: on(4), wt: on(3), hold: on(4), back: on(5), leave: on(5), npm: on(4), ignore: on(6)}
	k.lost = !k.leave && on(5)
	k.hold = k.hold && !k.alone
	return k
}

func TestMeetGitStory(t *testing.T) {
	needsGit(t)
	t.Setenv("GIT_CONFIG_COUNT", "4")
	for i, kv := range [][2]string{{"maintenance.autoDetach", "false"}, {"gc.autoDetach", "false"}, {"gc.auto", "0"},
		// A server does not get that line of the config. With a full path, git on one device would read the repository of another one: here they share a disk.
		{"worktree.useRelativePaths", "true"}} {
		t.Setenv(fmt.Sprint("GIT_CONFIG_KEY_", i), kv[0])
		t.Setenv(fmt.Sprint("GIT_CONFIG_VALUE_", i), kv[1])
	}
	first, last := uint64(1), uint64(20)
	if v := os.Getenv("STORY_SEEDS"); v != "" {
		if _, err := fmt.Sscanf(v, "%d-%d", &first, &last); err != nil {
			t.Fatal(err)
		}
	}
	for seed := first; seed <= last; seed++ {
		kind := meetKindOf(seed)
		if only := os.Getenv("STORY_ONLY"); only != "" && !strings.Contains(kind.String(), only) {
			continue
		}
		if not := os.Getenv("STORY_NOT"); not != "" && strings.Contains(kind.String(), not) {
			continue
		}
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			meetStory(t, seed, kind)
		})
	}
}
