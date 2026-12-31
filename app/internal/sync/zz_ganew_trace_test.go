package sync

// Temporary: traces the random stories of git_keep_sync_test.go. Not part of the change.

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

type zzTrace struct {
	w    *gitWorld
	seq  int64
	at   time.Time
	objs bool
	last map[string]string
}

func (z *zzTrace) say(f string, a ...any) {
	z.w.mu.Lock()
	defer z.w.mu.Unlock()
	z.w.log = append(z.w.log, fmt.Sprintf("%6.2f ", time.Since(z.at).Seconds())+fmt.Sprintf(f, a...))
}

func zzRefs(d *device) string {
	out, _ := d.tryGit("", "for-each-ref", "--format=%(refname:short)=%(objectname:short=8)")
	head, _ := d.read(".git/HEAD")
	packed, _ := d.read(".git/packed-refs")
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(packed), "\n") {
		if len(l) > 41 && l[0] != '#' {
			lines = append(lines, l[41:]+"="+l[:8])
		}
	}
	var files []string
	_ = zzWalk(d.abs(".git/refs"), "refs", &files)
	return fmt.Sprintf("HEAD %s | git %s | files %v | packed %v", strings.TrimSpace(head), strings.ReplaceAll(out, "\n", " "), files, lines)
}

func zzWalk(abs, rel string, out *[]string) error {
	ents, err := os.ReadDir(abs)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if e.IsDir() {
			_ = zzWalk(abs+"/"+e.Name(), rel+"/"+e.Name(), out)
		} else {
			b, _ := os.ReadFile(abs + "/" + e.Name())
			s := strings.TrimSpace(string(b))
			*out = append(*out, rel+"/"+e.Name()+"="+s[:min(8, len(s))])
		}
	}
	return nil
}

// feed says what the hub took since the last look, and the devices whose refs are others now.
func (z *zzTrace) feed(what string) {
	c := z.w.c
	for {
		page, err := c.base.Changes(context.Background(), testNS, z.seq, contract.ChangesOptions{})
		if err != nil {
			z.say("feed: %v", err)
			return
		}
		for _, rec := range page.Changes {
			var items []string
			for _, it := range rec.Items {
				meta := gitMeta(it.Path) && !strings.Contains(it.Path, "/hooks") && !strings.Contains(it.Path, "/info")
				if !meta && !z.objs {
					continue
				}
				s := string(it.Op) + " " + strings.TrimPrefix(it.Path, ".git/")
				if it.Entry != nil && it.Entry.Kind == contract.EntryFile && it.Entry.Size < 100 && meta {
					s += "=" + strings.TrimPrefix(z.blob(it.Entry), "ref: ")
				}
				items = append(items, s)
			}
			z.say("   hub %d by %s: %s", rec.Seq, rec.DeviceID, strings.Join(items, "; "))
			z.seq = rec.Seq
		}
		if len(page.Changes) == 0 || !page.HasMore {
			break
		}
	}
	for _, d := range z.w.devs {
		if s := zzRefs(d); s != z.last[d.name] {
			z.last[d.name] = s
			z.say("   %s after %s: %s", d.name, what, s)
		}
	}
}

func (z *zzTrace) blob(en *contract.Entry) string {
	var out strings.Builder
	for _, ch := range en.Chunks {
		r, err := z.w.c.base.GetBlob(context.Background(), ch.SHA256, nil)
		if err != nil {
			return "?"
		}
		b := make([]byte, 100)
		n, _ := r.Read(b)
		_ = r.Close()
		out.Write(b[:n])
	}
	s := strings.TrimSpace(out.String())
	return s[:min(len(s), 24)]
}

func (z *zzTrace) waits() {
	for _, d := range z.w.devs {
		st := d.s.Status()[0]
		if st.PendingUploads+st.PendingDownloads == 0 {
			continue
		}
		z.say("   %s waits: up %d, down %d", d.name, st.PendingUploads, st.PendingDownloads)
		d.onEngine(func(_ context.Context, e *engine) error {
			for p, it := range e.deferred {
				z.say("      deferred %s %s seq %d by %s tries %d since %.1f next %.1f", it.op, p, it.seq, it.writer, it.tries, time.Since(it.since).Seconds(), time.Until(it.next).Seconds())
			}
			z.say("      refetch %v", slices.Sorted(maps.Keys(e.refetch)))
			z.say("      left %v urgentLater %v", slices.Sorted(maps.Keys(e.left)), slices.Sorted(maps.Keys(e.urgentLater)))
			for _, c := range e.pending {
				z.say("      pending %s %s phase %v", c.op, c.path, c.phase)
			}
			for repo, m := range e.gitMissing {
				z.say("      missing in %s since %.1f: %v", repo, time.Since(m.since).Seconds(), m.files)
			}
			z.say("      awaits %v newer %v stays %v", e.gitAwaits, e.gitNewer, e.meta.Stays)
			return nil
		})
	}
}

func (z *zzTrace) settle() bool {
	r := z.w.repo
	deadline := time.Now().Add(time.Minute)
	for rest, n := 0, 0; rest < 2; n++ {
		head, waiting := r.c.base.Head(testNS), int64(0)
		for _, d := range r.devs {
			d.flush()
			z.feed("flush of " + d.name)
			d.apply()
			z.feed("apply of " + d.name)
			st := d.s.Status()[0]
			waiting += st.PendingUploads + st.PendingDownloads
		}
		if rest++; waiting > 0 || r.c.base.Head(testNS) != head {
			rest = 0
		}
		if time.Now().After(deadline) {
			z.waits()
			z.w.t.Errorf("the devices do not come to rest: %d changes wait", waiting)
			return false
		}
		if waiting > 0 {
			if n%50 == 20 {
				z.waits()
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return true
}

// TestZZTrace is gitStory with a trace: ZZ_SEEDS=1100021:false,1100007:true
func TestZZTrace(t *testing.T) {
	if os.Getenv("ZZ_SEEDS") == "" {
		t.Skip("a tool")
	}
	for _, s := range strings.Split(os.Getenv("ZZ_SEEDS"), ",") {
		var seed uint64
		var alone bool
		if _, err := fmt.Sscanf(strings.Replace(s, ":", " ", 1), "%d %t", &seed, &alone); err != nil {
			t.Fatal(err)
		}
		t.Run(s, func(t *testing.T) { zzStory(t, seed, alone) })
	}
}

func zzStory(t *testing.T, seed uint64, alone bool) {
	names := []string{"Mac", "Server", "Laptop"}[:2+seed%2]
	w := &gitWorld{repo: newRepo(t, names[seed%uint64(len(names))], names...), rnd: rand.New(rand.NewPCG(seed, 0)),
		made: map[string]string{}, dropped: map[string]string{}, anew: true}
	z := &zzTrace{w: w, at: time.Now(), objs: os.Getenv("ZZ_OBJECTS") != "", last: map[string]string{}}
	defer func() {
		if t.Failed() || os.Getenv("ZZ_ALL") != "" {
			var b strings.Builder
			for _, l := range w.log {
				b.WriteString(l + "\n")
			}
			t.Log("authority " + names[seed%uint64(len(names))] + "\n" + b.String())
		}
	}()
	z.feed("start")
	for range 14 {
		d := w.devs[w.pick(len(w.devs))]
		switch {
		case alone:
			w.catchUp(d)
			z.feed("catch up of " + d.name)
			w.act(d)
			w.act(d)
			w.sync(d, alone)
			z.feed("sync of " + d.name)
			w.catchUp(d)
			z.feed("catch up of " + d.name)
		case w.pick(3) < 2:
			w.act(d)
			z.feed("act of " + d.name)
		default:
			w.sync(d, alone)
			z.feed("sync of " + d.name)
		}
	}
	z.say("--- settle")
	if !z.settle() {
		return
	}
	w.devs = append(w.devs, w.c.device("Late", contract.DeviceLaptop))
	z.settle()
	for _, d := range w.devs {
		has, tagged := w.has(d), w.has(d, "--tags")
		for id, how := range w.made {
			if w.dropped[id] == "" && !has[id] && !(how == "without a branch" && tagged[id]) {
				t.Errorf("%s lost %s, made %s", d.name, id, how)
			}
		}
	}
}

// TestZZHard is gitStory with git at work in every gap of every sync: before each commit, each upload of contents and after each page of
// changes. ZZ_HARD=<from>-<to>
func TestZZHard(t *testing.T) {
	var first, last uint64
	if _, err := fmt.Sscanf(os.Getenv("ZZ_HARD"), "%d-%d", &first, &last); err != nil {
		t.Skip("a tool")
	}
	for seed := first; seed <= last; seed++ {
		for _, anew := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d anew %v", seed, anew), func(t *testing.T) { zzHard(t, seed, anew) })
		}
	}
}

func zzHard(t *testing.T, seed uint64, anew bool) {
	names := []string{"Mac", "Server", "Laptop"}[:2+seed%2]
	w := &gitWorld{repo: newRepo(t, names[seed%uint64(len(names))], names...), rnd: rand.New(rand.NewPCG(seed, 7)),
		made: map[string]string{}, dropped: map[string]string{}, anew: anew}
	z := &zzTrace{w: w, at: time.Now(), last: map[string]string{}}
	defer func() {
		if t.Failed() {
			t.Log("authority " + names[seed%uint64(len(names))] + "\n" + strings.Join(w.log, "\n"))
		}
	}()
	z.feed("start")
	for range 12 {
		d := w.devs[w.pick(len(w.devs))]
		w.act(d)
		z.feed("act of " + d.name)
		if w.pick(3) == 0 {
			continue
		}
		left := 1 + w.pick(4)
		gap := func() {
			if left > 0 && w.pick(2) == 0 {
				left--
				w.act(d)
			}
		}
		d.onCommit(func(contract.CommitRequest) error { gap(); return nil })
		d.st.mu.Lock()
		d.st.onChanges = gap
		d.st.onMissing = gap
		d.st.mu.Unlock()
		if w.pick(2) == 0 {
			_, _ = d.s.Flush(testCtx(t), testNS)
		} else {
			_, _ = d.s.Apply(testCtx(t), testNS)
		}
		d.onCommit(nil)
		d.st.mu.Lock()
		d.st.onChanges, d.st.onMissing = nil, nil
		d.st.mu.Unlock()
		z.say("%s: hard sync", d.name)
		z.feed("sync of " + d.name)
	}
	z.say("--- settle")
	if !z.settle() {
		return
	}
	w.devs = append(w.devs, w.c.device("Late", contract.DeviceLaptop))
	z.settle()
	refs := map[string]bool{}
	for _, d := range w.devs {
		if out, err := d.fsck(d.root); err != nil {
			t.Errorf("%s: the repository is not whole: %v\n%s", d.name, err, out)
		}
		head, _ := d.read(".git/HEAD")
		refs[d.git("for-each-ref", "--format=%(refname) %(objectname)")+"\nHEAD "+head] = true
		has, tagged := w.has(d), w.has(d, "--tags")
		for id, how := range w.made {
			if w.dropped[id] == "" && !has[id] && !(how == "without a branch" && tagged[id]) {
				t.Errorf("%s lost %s, made %s", d.name, id, how)
			}
		}
	}
	if len(refs) != 1 {
		t.Errorf("the devices differ: %v", refs)
	}
}

// TestZZMatrix: Mac changes the last commit and git packs; then git packs again at one moment of the sync (or from then on), while the other
// device moved the same branch before, in the same moment, or not. In a repository and in a submodule. ZZ_MATRIX=1
func TestZZMatrix(t *testing.T) {
	if os.Getenv("ZZ_MATRIX") == "" {
		t.Skip("a tool")
	}
	for _, in := range []string{"", "proj/lib/sub"} {
		for _, auth := range []string{"Mac", "Other"} {
			for _, oth := range []string{"rests", "was first", "same moment"} {
				for _, pack := range [][]string{{"pack-refs", "--all"}, {"gc", "-q"}} {
					for _, when := range []string{"commit 1", "commit 2", "commit 3", "commit 4", "missing 1", "missing 2", "changes 1", "changes 2"} {
						for _, always := range []bool{false, true} {
							t.Run(fmt.Sprintf("in %q auth %s other %s %s at %s always %v", in, auth, oth, pack[0], when, always), func(t *testing.T) {
								zzMatrix(t, in, auth, oth, pack, when, always)
							})
						}
					}
				}
			}
		}
	}
}

func zzMatrix(t *testing.T, in, auth, oth string, pack []string, when string, always bool) {
	var r *repo
	if in == "" {
		r = newRepo(t, auth, "Mac", "Other")
	} else {
		r = newSubRepo(t, contract.DeviceLaptop, auth, in, true)
	}
	mac, other := r.devs[0], r.devs[1]
	ids := map[string]string{}
	if oth == "was first" {
		ids["Other"] = other.commitIn(in, "of Other")
		other.flush()
	}
	mac.gitIn(in, "commit", "-q", "--allow-empty", "--amend", "-m", "amended")
	ids["Mac"] = mac.gitIn(in, "rev-parse", "HEAD")
	mac.gitIn(in, pack...)
	var mu gosync.Mutex
	seen := map[string]int{}
	at := func(what string) {
		mu.Lock()
		seen[what]++
		n := seen[what]
		mu.Unlock()
		var k int
		var w string
		fmt.Sscanf(when, "%s %d", &w, &k)
		if w != what || n < k || n > k && !always || n > k+6 {
			return
		}
		mac.gitIn(in, pack...)
		if oth == "same moment" && n == k {
			mu.Lock()
			ids["Other"] = other.commitIn(in, "of Other")
			mu.Unlock()
			_, _ = other.s.Flush(testCtx(t), testNS)
		}
	}
	mac.onCommit(func(contract.CommitRequest) error { at("commit"); return nil })
	mac.st.mu.Lock()
	mac.st.onMissing, mac.st.onChanges = func() { at("missing") }, func() { at("changes") }
	mac.st.mu.Unlock()
	_, _ = mac.s.Flush(testCtx(t), testNS)
	mac.onCommit(nil)
	mac.st.mu.Lock()
	mac.st.onMissing, mac.st.onChanges = nil, nil
	mac.st.mu.Unlock()
	r.settleAll()
	r.keptIn(in, ids)
	ids["next"] = other.commitIn(in, "next")
	r.settleAll()
	r.keptIn(in, ids)
	mac.gitIn(in, "gc", "-q")
	ids["last"] = mac.commitIn(in, "last")
	mac.gitIn(in, "gc", "-q")
	r.settleAll()
	r.keptIn(in, ids)
}
