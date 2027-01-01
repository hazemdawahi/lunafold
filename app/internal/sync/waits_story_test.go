package sync

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What waits on an ordinary machine: a laptop on which a person goes on, a PC and a server on which commands begin and end, git's lock, a full
// disk, a file that a program holds, restarts also at the moment in which a command ends, a hub that is away, worktrees that come in pieces. The
// hub is honest. At rest all have the same, no text is lost, and nobody put anything into kept/files but what a server wrote over or deleted of a
// computer (state.md §18.5). WAITS_SEEDS=<from>-<to>; WAITS_ONLY=<words of the kind>; STORY_SAY=1 prints each step at once.

type waitsKind struct{ expired, oneCmd, noCmd, noFault bool }

type waitsStory struct {
	*meetGit
	wk      waitsKind
	cmds    map[string]*jobsHere
	running map[string][]string // device → folders of commands
	lock    map[string]int      // steps left
	full    map[string]int
	holds   map[string]func()
	kept    map[string]bool // files of kept/files that were looked at
	legit   map[string]int  // device → files of it that a server's change explains
	counts  map[string]int
}

type feedStep struct {
	seq    int64
	server bool
	id     string // of the content; "" a delete
	stamp  int64
	by     string
}

func (w *waitsStory) feed() map[string][]feedStep {
	out := map[string][]feedStep{}
	st := w.c.base.As(w.devs[0].id, w.devs[0].name)
	for since, more := int64(0), true; more; {
		page, err := st.Changes(context.Background(), testNS, since, contract.ChangesOptions{Limit: contract.PageMax})
		if err != nil {
			w.t.Fatal(err)
		}
		for _, rec := range page.Changes {
			for _, it := range rec.Items {
				s := feedStep{seq: rec.Seq, server: w.c.kinds[rec.DeviceID] == contract.DeviceMachine, by: rec.DeviceID}
				if it.Entry != nil {
					s.id = it.Entry.ContentID
					if it.Entry.Signed != nil {
						s.stamp = it.Entry.Signed.Stamp
					}
				} else if it.Signed != nil {
					s.stamp = it.Signed.Stamp
				}
				out[it.Path] = append(out[it.Path], s)
			}
		}
		more, since = page.HasMore && page.NextSince > since, max(since, page.NextSince)
	}
	return out
}

// putAway looks at what came into kept/files of d since the last look, and whether a server explains it.
func (w *waitsStory) putAway(d *device, after string) {
	var dir string
	stamps := map[string]int64{}
	d.inEngine(func(e *engine) { dir = e.keptFiles.dir })
	type one struct{ p, text string }
	var fresh []one
	_ = filepath.WalkDir(dir, func(name string, en fs.DirEntry, err error) error {
		if err != nil || en.IsDir() || strings.Contains(en.Name(), tmpPrefix) { // it is written just now
			return nil
		}
		rel, _ := filepath.Rel(dir, name)
		rel = filepath.ToSlash(rel)
		if w.kept[d.name+" "+rel] {
			return nil
		}
		w.kept[d.name+" "+rel] = true
		_, p, _ := strings.Cut(rel, "/")
		b, _ := os.ReadFile(name)
		fresh = append(fresh, one{p, string(b)})
		return nil
	})
	if len(fresh) == 0 {
		return
	}
	d.inEngine(func(e *engine) {
		for _, f := range fresh {
			k, _ := e.stamps.at(f.p)
			stamps[f.p] = k.Stamp
		}
	})
	feed := w.feed()
	for _, f := range fresh {
		if path.Base(f.p) == ".npmrc" || strings.HasSuffix(f.p, ".npmrc") { // the index gives these (state.md §12.2)
			w.counts["npmrc given"]++
			continue
		}
		steps, id := feed[f.p], digestBytes([]byte(f.text)).ContentID
		landed := len(steps) - 1
		for i, s := range steps {
			if s.stamp == stamps[f.p] {
				landed = i
			}
		}
		from, ofComputer := -1, false
		for i, s := range steps[:max(landed, 0)] {
			if s.id == id {
				from, ofComputer = i, ofComputer || !s.server
			}
		}
		server := false
		for _, s := range steps[from+1 : landed+1] {
			server = server || s.server
		}
		why := ""
		switch {
		case d.kind == contract.DeviceMachine:
			why = "a server puts nothing away"
		case from < 0 && !server:
			why = "it was never at the hub, and no server wrote there"
		case !server:
			why = "no server wrote there since"
		case from >= 0 && !ofComputer:
			why = "a server had written it"
		}
		if why == "" {
			w.legit[d.name]++
			w.counts["put away for a server"]++
			w.counts["  "+classOf(f.p)]++
			if from >= 0 && !steps[from+1].server {
				w.counts["  of them a computer wrote over it first"]++
			}
			continue
		}
		line := fmt.Sprintf("KEPT %s, %s: %s %.60q: %s; landed %d, the steps are %s", after, d.name, f.p, f.text, why, landed, w.steps(steps, id))
		if w.wk.expired {
			w.counts["kept after a listing"]++
			w.say("%s", line)
			continue
		}
		w.bad("%s", line)
	}
}

func classOf(p string) string {
	_, inner, git := gitDirOf(p)
	switch {
	case !git:
		return "an ordinary file"
	case strings.HasPrefix(inner, "refs/"):
		return ".git/refs"
	case strings.HasPrefix(inner, "logs/"):
		return ".git/logs"
	case strings.HasPrefix(inner, "worktrees/"):
		return ".git/worktrees/*/" + path.Base(inner)
	}
	return ".git/" + path.Base(inner)
}

// claims: whoever asks how far the folder is gets no number above a change that is not here (state.md §18.5). A name that waits for a command is told apart.
func (w *waitsStory) claims(d *device, after string) {
	feed := w.feed()
	d.inEngine(func(e *engine) {
		for _, folder := range []string{"proj", "plain"} {
			seq, holds := d.s.AppliedPast(testNS, folder)
			for p, steps := range feed {
				if !isUnder(p, folder) || namedByContent(p) {
					continue
				}
				last := -1
				for i, s := range steps {
					if s.seq <= seq {
						last = i
					}
				}
				if last < 0 {
					continue
				}
				_, still := e.stand.still[p]
				_, again := e.refetch[p]
				k, _ := e.stamps.at(p)
				if h, _ := e.hereAt(p, k); h.Is == standsOwn { // changed here too: the two meet when it goes up
					continue
				}
				if _, _, git := gitDirOf(p); git && slices.ContainsFunc(slices.Collect(maps.Keys(e.meta.Reviews)), func(q string) bool { return inGit(q) || path.Base(q) == ".git" }) {
					continue // the person is asked about a file of git that a server wrote, and what belongs to it waits for that
				}
				if s := steps[last]; k.Stamp < s.stamp && !still && !again {
					w.bad("CLAIMS %s, %s: %s is up to %d (holds %q), and %s has not come: here is the change %d, the steps are %s", after, d.name, folder, seq, holds, p, k.Stamp, w.steps(steps, ""))
				}
				w.counts["claims looked at"]++
			}
		}
	})
}

func (w *waitsStory) steps(steps []feedStep, id string) (out string) {
	for i, s := range steps {
		mark := ""
		if s.id == id {
			mark = "*"
		}
		if s.id == "" {
			mark = "-"
		}
		out += fmt.Sprintf(" %d:%s%s@%d", i, strings.TrimPrefix(s.by, "dev_"), mark, s.seq)
	}
	return out
}

// simple is what a person does all day without git, and the plainest of git.
func (w *waitsStory) simple(d *device) {
	w.n++
	n := fmt.Sprintf("%d-%s", w.n, d.name)
	was := w.snap(d)
	said := ""
	git := func(args ...string) {
		out, err := d.tryGit("proj", args...)
		said += fmt.Sprintf("git %s: %v %.80q; ", strings.Join(args, " "), err, out)
	}
	files := func(in string) (all []string) {
		for p := range was.files {
			if strings.HasPrefix(p, in+"/") && !strings.Contains(p, "/.") && !strings.Contains(p, ".db") && !strings.HasPrefix(p, "proj/lib/") {
				all = append(all, p)
			}
		}
		slices.Sort(all)
		return all
	}
	one := func(all []string) string { return all[w.rnd.IntN(len(all))] }
	in := "proj"
	if w.rnd.IntN(3) == 0 {
		in = "plain"
	}
	if d == w.devs[0] && w.rnd.IntN(3) == 0 {
		d.putDB("plain/run.db", "rows "+n, "more "+n)
		d.remove("plain/run.db-shm") // it stays on its machine
		said += "writes plain/run.db; "
	}
	all := files(in)
	for i := range 1 + w.rnd.IntN(3) {
		if all = files(in); len(all) == 0 || w.rnd.IntN(6) == 0 {
			p := fmt.Sprintf("%s/new%d.txt", in, w.rnd.IntN(4))
			d.write(p, fmt.Sprintf("new %s %d\n", n, i))
			said += "writes " + p + "; "
		} else {
			p := one(all)
			switch w.rnd.IntN(7) {
			case 0:
				said += fmt.Sprintf("deletes %s: %v; ", p, os.Remove(d.abs(p))) // a program can hold it
			case 1:
				to := fmt.Sprintf("%s/moved%d/%s", in, w.rnd.IntN(2), path.Base(p))
				_ = os.MkdirAll(filepath.Dir(d.abs(to)), 0o755)
				err := os.Rename(d.abs(p), d.abs(to))
				said += fmt.Sprintf("renames %s to %s: %v; ", p, to, err)
			default:
				d.write(p, fmt.Sprintf("edit %s %d\n", n, i))
				said += "writes " + p + "; "
			}
		}
		if in == "proj" && w.rnd.IntN(4) > 0 {
			git("add", "-A")
			git("commit", "-q", "-m", fmt.Sprint(n, " ", i))
		}
		if w.rnd.IntN(3) == 0 && w.off[d.name] == 0 && d != w.inside && w.inside == nil {
			_, err := d.s.Flush(testCtx(w.t), testNS)
			said += fmt.Sprintf("flush: %v; ", err)
			w.notes(d, was, d.name+" in step "+fmt.Sprint(w.n))
			was = w.snap(d)
		}
	}
	w.notes(d, was, d.name+" in step "+fmt.Sprint(w.n))
	w.say("%d %s: %s", w.n, d.name, said)
}

func (w *waitsStory) works(d *device) {
	if w.rnd.IntN(5) < 2 {
		w.act(d)
	} else {
		w.simple(d)
	}
}

// diskOf sets what the line and the disk of d do now.
func (w *waitsStory) diskOf(d *device) {
	full := w.full[d.name] > 0
	d.onGetBlob(nil)
	if full {
		d.onGetBlob(func(string) error { return syscall.ENOSPC })
	}
}

func (w *waitsStory) round(d *device) {
	if w.off[d.name] > 0 {
		w.off[d.name]--
		away := contract.NewError(contract.CodeUnavailable, "the hub is away")
		w.onAsk(d, func() error { return away })
		_, err := d.s.Flush(testCtx(w.t), testNS)
		w.onAsk(d, nil)
		w.say("%s syncs without the hub: %v", d.name, err)
		return
	}
	how := w.rnd.IntN(20)
	if w.wk.noFault && how >= 9 {
		how %= 9
	}
	at := w.rnd.IntN(8)
	var err error
	what := ""
	switch how {
	case 0, 1, 2, 3, 4:
		what = "flush"
		_, err = d.s.Flush(testCtx(w.t), testNS)
	case 5, 6, 7:
		what = "apply"
		_, err = d.s.Apply(testCtx(w.t), testNS)
	case 8:
		what = "restart"
		d.restart()
	case 9:
		what = "the answer is lost, then a restart"
		at %= 3
		d.onCommit(func(req contract.CommitRequest) error {
			if at--; at != -1 {
				return nil
			}
			if _, err := d.st.Storage.Commit(testCtx(w.t), testNS, req); err == nil {
				return contract.NewError(contract.CodeUnavailable, "the answer was lost")
			}
			return nil
		})
		_, err = d.s.Flush(testCtx(w.t), testNS)
		if w.rnd.IntN(2) == 0 {
			d.stop()
			d.onCommit(nil)
			d.start()
		}
		d.onCommit(nil)
	case 10, 11, 12: // the line breaks after some requests: a worktree, a commit or a page comes in pieces
		what = fmt.Sprintf("the line breaks after %d requests", at)
		cut := contract.NewError(contract.CodeUnavailable, "the line broke")
		w.onAsk(d, func() error {
			if at--; at < 0 {
				return cut
			}
			return nil
		})
		if how == 12 {
			_, err = d.s.Flush(testCtx(w.t), testNS)
		} else {
			_, err = d.s.Apply(testCtx(w.t), testNS)
		}
		again := w.rnd.IntN(3) == 0
		if again {
			d.stop()
		}
		w.onAsk(d, nil)
		if again {
			d.start()
			what += ", and a restart"
		}
	case 13: // files come, and then the line breaks
		what = fmt.Sprintf("the line breaks after %d files", at)
		cut := contract.NewError(contract.CodeUnavailable, "the line broke")
		d.onGetBlob(func(string) error {
			if at--; at < 0 {
				return cut
			}
			return nil
		})
		_, err = d.s.Apply(testCtx(w.t), testNS)
		again := w.rnd.IntN(3) == 0
		if again {
			d.stop()
		}
		w.diskOf(d)
		if again {
			d.start()
			what += ", and a restart"
		}
	case 14: // a command ends in the middle of the round
		if len(w.running[d.name]) == 0 {
			break
		}
		f := w.running[d.name][0]
		w.running[d.name] = w.running[d.name][1:]
		what = fmt.Sprintf("the command in %s ends after %d requests", f, at)
		ended := false
		w.onAsk(d, func() error {
			if at--; at < 0 && !ended {
				ended = true
				w.cmds[d.name].end(f)
			}
			return nil
		})
		_, err = d.s.Flush(testCtx(w.t), testNS)
		w.onAsk(d, nil)
		if !ended {
			w.cmds[d.name].end(f)
		}
	case 15:
		what = "off for a while"
		w.off[d.name] = 1 + w.rnd.IntN(4)
	case 16:
		if w.wk.expired {
			what = fmt.Sprintf("the feed goes back no further, and the line breaks after %d files", at)
			d.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "too old"))
			cut := contract.NewError(contract.CodeUnavailable, "the line broke")
			d.onGetBlob(func(string) error {
				if at--; at < 0 {
					return cut
				}
				return nil
			})
			_, err = d.s.Apply(testCtx(w.t), testNS)
			w.diskOf(d)
			break
		}
		fallthrough
	case 17: // somebody works in the middle of a commit of d
		x := w.devs[w.rnd.IntN(len(w.devs))]
		if x == d {
			break
		}
		what = x.name + " works in the middle of a commit"
		at %= 2
		d.onCommit(func(contract.CommitRequest) error {
			if at--; at == -1 {
				w.works(x)
				if w.off[x.name] == 0 {
					_, _ = x.s.Flush(testCtx(w.t), testNS)
				}
			}
			return nil
		})
		_, err = d.s.Flush(testCtx(w.t), testNS)
		d.onCommit(nil)
	case 18: // somebody saves twice in the middle of a pull of d
		x := w.devs[w.rnd.IntN(len(w.devs))]
		if x == d || w.off[x.name] > 0 {
			break
		}
		what = fmt.Sprintf("%s works in the middle of a pull, at request %d", x.name, at)
		w.onAsk(d, func() error {
			if at--; at == -1 {
				for range 1 + w.rnd.IntN(3) {
					w.works(x)
					_, _ = x.s.Flush(testCtx(w.t), testNS)
				}
			}
			return nil
		})
		_, err = d.s.Apply(testCtx(w.t), testNS)
		w.onAsk(d, nil)
	default:
		what = "flush and apply"
		_, err = d.s.Flush(testCtx(w.t), testNS)
		_, _ = d.s.Apply(testCtx(w.t), testNS)
	}
	w.say("%s, %s: %v", d.name, what, err)
}

func (w *waitsStory) onAsk(d *device, fn func() error) {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	d.st.onAsk = fn
}

func (w *waitsStory) command(d *device) {
	if in := w.running[d.name]; len(in) > 0 && w.rnd.IntN(2) == 0 {
		f := in[0]
		how := w.rnd.IntN(4)
		w.running[d.name] = in[1:]
		switch how {
		case 0: // off when it ends
			d.stop()
			w.cmds[d.name].end(f)
			d.start()
		case 1: // a restart right after it
			w.cmds[d.name].end(f)
			d.restart()
		case 2: // the next one begins at once
			w.cmds[d.name].end(f)
			if err := w.cmds[d.name].ask(f); err == nil {
				w.running[d.name] = append(w.running[d.name], f)
				w.counts["commands right after another"]++
			}
		default:
			w.cmds[d.name].end(f)
		}
		w.say("%s: the command in %s ends, kind %d", d.name, f, how)
		return
	}
	if w.wk.oneCmd && len(w.running["PC"])+len(w.running["Server"]) > 0 {
		return
	}
	f := []string{"proj", "proj", "proj", "plain", "proj/moved0"}[w.rnd.IntN(5)]
	if d.exists("wt0/.git") && w.rnd.IntN(3) == 0 {
		f = "wt0"
	}
	err := w.cmds[d.name].ask(f)
	if err == nil {
		w.running[d.name] = append(w.running[d.name], f)
		w.counts["commands"]++
	}
	w.say("%s: a command begins in %s: %v", d.name, f, err)
}

// waits begins or ends a wait of another kind.
func (w *waitsStory) wait(d *device) {
	switch k := w.rnd.IntN(3); {
	case k == 0 && w.lock[d.name] == 0 && d.exists("proj/.git") && !d.exists("proj/.git/index.lock"):
		w.lock[d.name] = 2 + w.rnd.IntN(8)
		d.write("proj/.git/index.lock", "")
		w.say("%s: git works there", d.name)
	case k == 1 && w.full[d.name] == 0:
		w.full[d.name] = 2 + w.rnd.IntN(8)
		w.diskOf(d)
		w.say("%s: the disk is full", d.name)
	case k == 2 && runtime.GOOS == "windows" && w.holds[d.name] == nil:
		all := slices.Sorted(maps.Keys(filesNow(d)))
		for _, p := range []string{"HEAD", "index", "refs/heads/main"} {
			all = append(all, "proj/.git/"+p)
		}
		p := all[w.rnd.IntN(len(all))]
		if f, err := os.Open(d.abs(p)); err == nil {
			w.holds[d.name] = func() { f.Close() }
			w.say("%s: a program holds %s", d.name, p)
		}
	}
}

// goesOn lets the waits come to their end.
func (w *waitsStory) goesOn(now bool) {
	for _, d := range w.devs {
		if w.lock[d.name] > 0 {
			if w.lock[d.name]--; w.lock[d.name] == 0 || now {
				w.lock[d.name] = 0
				_ = os.Remove(d.abs("proj/.git/index.lock"))
				w.say("%s: git is done there", d.name)
			}
		}
		if w.full[d.name] > 0 {
			if w.full[d.name]--; w.full[d.name] == 0 || now {
				w.full[d.name] = 0
				w.diskOf(d)
				w.say("%s: the disk has room", d.name)
			}
		}
		if f := w.holds[d.name]; f != nil && (now || w.rnd.IntN(6) == 0) {
			f()
			w.holds[d.name] = nil
			w.say("%s: the program lets go", d.name)
		}
	}
}

func (w *waitsStory) lines() {
	for _, d := range w.devs {
		for _, x := range d.report().Warnings {
			r, _ := x.Details["rule"].(string)
			if s, _ := x.Details["reason"].(string); r == "" {
				r = s
			}
			w.counts["line "+string(x.Code)+" "+r]++
			if r == string(reasonReplaced) && w.legit[d.name] == 0 && !w.wk.expired {
				w.bad("LINE %s: %q, and no server explains it", d.name, x.Message)
			}
			if r != string(reasonReplaced) {
				w.say("LINE %s: %s %s %v", d.name, x.Code, x.Message, x.Details)
				if os.Getenv("WAITS_LINES") != "" {
					fmt.Fprintf(os.Stderr, "LINE %s: %s %.200s %.200v\n", d.name, x.Code, x.Message, x.Details)
				}
			}
		}
		d.inEngine(func(e *engine) {
			w.counts["names still in ahead"] += len(e.loadAhead())
			if n := len(e.stand.still) + len(e.stand.unread) + len(e.stand.barred) + len(e.stand.wrote); n > 0 {
				w.bad("STAND %s: %d names are left of commands that ended: %v %v %v", d.name, n, e.stand.still, e.stand.unread, e.stand.barred)
			}
		})
	}
}

func waitsOne(t *testing.T, seed uint64, totals func(map[string]int)) {
	c := newCluster(t)
	c.ownList()
	clk := &aheadClock{Clock: contract.SystemClock}
	rk := rand.New(rand.NewPCG(seed, 7))
	kind := meetKind{wt: rk.IntN(2) == 0, sub: rk.IntN(8) == 0, npm: rk.IntN(4) == 0}
	wk := waitsKind{expired: rk.IntN(6) == 0, oneCmd: rk.IntN(3) == 0, noFault: rk.IntN(4) == 0, noCmd: rk.IntN(8) == 0}
	m := &meetGit{repo: &repo{t: t, c: c}, clock: clk, kind: kind, rnd: rand.New(rand.NewPCG(seed, 23)), made: map[string]string{}, dropped: map[string]string{}, loose: map[string]string{},
		stashed: map[string]string{}, popped: map[string]bool{}, alive: map[string]string{}, took: map[string]string{}, off: map[string]int{}, server: true}
	w := &waitsStory{meetGit: m, wk: wk, cmds: map[string]*jobsHere{}, running: map[string][]string{}, lock: map[string]int{}, full: map[string]int{}, holds: map[string]func(){},
		kept: map[string]bool{}, legit: map[string]int{}, counts: map[string]int{"stories": 1}}
	name := fmt.Sprintf("%s %+v", kind, wk)
	if only := os.Getenv("WAITS_ONLY"); only != "" && !strings.Contains(name, only) {
		t.Skip()
	}
	opts := []deviceOption{withClock(clk)}
	a, pc, srv := c.device("Mac", contract.DeviceLaptop, opts...), c.device("PC", contract.DeviceLaptop, opts...), c.device("Server", contract.DeviceMachine, opts...)
	w.devs = []*device{a, pc, srv}
	w.cmds["PC"], w.cmds["Server"] = runs(pc), runs(srv)
	c.mu.Lock()
	c.gitAuth = []string{a.id, a.id, pc.id}[w.rnd.IntN(3)]
	c.mu.Unlock()
	defer func() {
		for _, f := range w.holds {
			if f != nil {
				f()
			}
		}
		if t.Failed() || os.Getenv("STORY_LOG") != "" {
			t.Logf("the authority was %s\n%s", c.gitAuth, strings.Join(w.log, "\n"))
		}
		if len(w.red) > 0 {
			line, _, _ := strings.Cut(w.red[0], "\n")
			fmt.Fprintf(os.Stderr, "STORY %d %s: %.420s\n", seed, name, line)
			w.counts["RED "+strings.Fields(w.red[0])[0]]++
		}
		totals(w.counts)
	}()
	for _, p := range []string{"proj/a.txt", "proj/b.txt", "proj/sub dir/c.txt", "plain/x.txt", "plain/y.txt", "plain/dir/z.txt"} {
		a.write(p, "first "+p+"\n")
	}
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
	steps := 15 + w.rnd.IntN(25)
	for i := range steps {
		d := w.devs[[]int{0, 0, 0, 1, 1, 2, 2}[w.rnd.IntN(7)]]
		box := w.devs[1+w.rnd.IntN(2)]
		switch k := w.rnd.IntN(20); {
		case k < 3 && !wk.noCmd:
			w.command(box)
		case k == 3 && !wk.noFault:
			w.wait(w.devs[w.rnd.IntN(3)])
		case k < 11:
			w.works(d)
			if w.rnd.IntN(3) > 0 && w.off[d.name] == 0 {
				_, _ = d.s.Flush(testCtx(t), testNS)
			}
			if w.rnd.IntN(2) == 0 && w.off[box.name] == 0 {
				_, err := box.s.Apply(testCtx(t), testNS)
				w.say("%s applies: %v", box.name, err)
			}
		default:
			w.round(w.devs[w.rnd.IntN(3)])
		}
		for _, d := range w.devs {
			w.putAway(d, fmt.Sprintf("after step %d of %d", i, steps))
		}
		w.claims(w.devs[w.rnd.IntN(3)], fmt.Sprintf("after step %d of %d", i, steps))
		if len(w.red) > 0 {
			return
		}
		w.goesOn(false)
	}
	w.goesOn(true)
	for _, n := range []string{"PC", "Server"} {
		for _, f := range w.running[n] {
			w.cmds[n].end(f)
		}
	}
	clear(w.off)
	for _, d := range w.devs {
		if err := d.s.Rescan(testCtx(t), testNS); err != nil {
			w.say("%s: the last look: %v", d.name, err)
		}
	}
	if !w.rest("at the end") {
		return
	}
	for _, d := range w.devs {
		w.putAway(d, "at the end")
	}
	w.check("at the end")
	for _, d := range w.devs {
		w.claims(d, "at the end")
	}
	w.lines()
	head := c.base.Head(testNS)
	for range 3 {
		for _, d := range w.devs {
			d.flush()
			d.apply()
			d.rescan()
		}
	}
	if now := c.base.Head(testNS); now != head {
		w.bad("GOES ON: %d new changes at rest", now-head)
	}
	for _, d := range w.devs {
		w.putAway(d, "at rest")
	}
}

func TestWaitsStory(t *testing.T) {
	needsGit(t)
	t.Setenv("GIT_CONFIG_COUNT", "4")
	for i, kv := range [][2]string{{"maintenance.autoDetach", "false"}, {"gc.autoDetach", "false"}, {"gc.auto", "0"}, {"worktree.useRelativePaths", "true"}} {
		t.Setenv(fmt.Sprint("GIT_CONFIG_KEY_", i), kv[0])
		t.Setenv(fmt.Sprint("GIT_CONFIG_VALUE_", i), kv[1])
	}
	first, last, again := uint64(1), uint64(20), 1
	if v := os.Getenv("WAITS_SEEDS"); v != "" {
		if _, err := fmt.Sscanf(v, "%d-%d", &first, &last); err != nil {
			t.Fatal(err)
		}
	}
	if v := os.Getenv("WAITS_AGAIN"); v != "" {
		_, _ = fmt.Sscan(v, &again)
	}
	stop := time.Now().Add(time.Hour)
	if v := os.Getenv("WAITS_MINUTES"); v != "" {
		n := 0
		_, _ = fmt.Sscan(v, &n)
		stop = time.Now().Add(time.Duration(n) * time.Minute)
	}
	all := map[string]int{}
	lock := make(chan struct{}, 1)
	t.Cleanup(func() {
		for _, k := range slices.Sorted(maps.Keys(all)) {
			fmt.Fprintf(os.Stderr, "TOTAL %6d %s\n", all[k], k)
		}
	})
	for seed := first; seed <= last; seed++ {
		for i := range again {
			t.Run(fmt.Sprint(seed, "-", i), func(t *testing.T) {
				t.Parallel()
				if time.Now().After(stop) {
					t.Skip("no time is left")
				}
				waitsOne(t, seed, func(n map[string]int) {
					lock <- struct{}{}
					defer func() { <-lock }()
					for k, v := range n {
						all[k] += v
					}
				})
			})
		}
	}
}
