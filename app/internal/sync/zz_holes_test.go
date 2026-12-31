package sync

// Temporary: looks for a commit that is gone from the middle of a branch, and says what took its file away. Never to be joined.

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

type zzTrace struct {
	w    *gitWorld
	seq  int64
	at   time.Time
	last map[string]string          // refs, by device
	had  map[string]map[string]bool // files of objects, by device
	in   map[string]string          // the ids in a pack, by its name
}

func (z *zzTrace) say(f string, a ...any) {
	z.w.mu.Lock()
	defer z.w.mu.Unlock()
	z.w.log = append(z.w.log, fmt.Sprintf("%7.3f ", time.Since(z.at).Seconds())+fmt.Sprintf(f, a...))
}

func zzWalk(abs, rel string, out *[]string, text bool) {
	ents, err := os.ReadDir(abs)
	if err != nil {
		return
	}
	for _, e := range ents {
		if e.IsDir() {
			zzWalk(abs+"/"+e.Name(), rel+e.Name()+"/", out, text)
			continue
		}
		s := ""
		if text {
			b, _ := os.ReadFile(abs + "/" + e.Name())
			s = "=" + strings.TrimSpace(string(b))[:min(8, len(strings.TrimSpace(string(b))))]
		}
		*out = append(*out, rel+e.Name()+s)
	}
}

func zzRefs(d *device) string {
	head, _ := d.read(".git/HEAD")
	packed, _ := d.read(".git/packed-refs")
	var lines, files, logs []string
	for _, l := range strings.Split(strings.TrimSpace(packed), "\n") {
		if len(l) > 41 && l[0] != '#' {
			lines = append(lines, l[41:]+"="+l[:8])
		}
	}
	zzWalk(d.abs(".git/refs"), "refs/", &files, true)
	zzWalk(d.abs(".git/logs"), "", &logs, false)
	for i, l := range logs {
		b, _ := os.ReadFile(d.abs(".git/logs/" + l))
		logs[i] += fmt.Sprintf("(%d)", bytes.Count(b, []byte("\n")))
	}
	return fmt.Sprintf("HEAD %s | files %v | packed %v | logs %v", strings.TrimSpace(head), files, lines, logs)
}

func (z *zzTrace) look(what string) {
	c := z.w.c
	for {
		page, err := c.base.Changes(context.Background(), testNS, z.seq, contract.ChangesOptions{})
		if err != nil {
			z.say("feed: %v", err)
			return
		}
		for _, rec := range page.Changes {
			for _, it := range rec.Items {
				z.say("   hub %d by %s: %s %s", rec.Seq, rec.DeviceID, it.Op, it.Path)
			}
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
		var files []string
		zzWalk(d.abs(".git/objects"), ".git/objects/", &files, false)
		now := map[string]bool{}
		for _, f := range files {
			now[f] = true
			if stem, isIdx := strings.CutSuffix(f, ".idx"); isIdx && z.in[stem] == "" {
				if data, err := os.ReadFile(d.abs(f)); err == nil {
					cmd := exec.Command(gitProgram(), "show-index")
					cmd.Stdin = bytes.NewReader(data)
					out, _ := cmd.Output()
					z.in[stem] = string(out)
				}
			}
		}
		for f := range now {
			if !z.had[d.name][f] {
				z.say("   %s has %s", d.name, f)
			}
		}
		for f := range z.had[d.name] {
			if !now[f] {
				z.say("   %s LACKS %s", d.name, f)
			}
		}
		z.had[d.name] = now
	}
}

var zzLost = regexp.MustCompile(`(?:Could not read|missing blob|missing tree|missing commit|bad object|unable to read(?: tree)?(?: \()?) *([0-9a-f]{40})`)

var zzShown atomic.Int32

// tell prints the log as far as it is about the ids and the packs that held them.
func (z *zzTrace) tell(seed uint64, ids []string) {
	if zzShown.Add(1) > 4 {
		return
	}
	about := []string{}
	for _, id := range ids {
		about = append(about, objectPath(id), id)
		for stem, in := range z.in {
			if strings.Contains(in, id) {
				about = append(about, stem)
				z.say("the pack %s has %s", stem, id)
			}
		}
	}
	var out strings.Builder
	z.w.mu.Lock()
	defer z.w.mu.Unlock()
	for _, l := range z.w.log {
		object := strings.Contains(l, ".git/objects/")
		if !object || slices.ContainsFunc(about, func(s string) bool { return strings.Contains(l, s) }) {
			fmt.Fprintf(&out, "Z%d %s\n", seed, l[:min(len(l), 1400)])
		}
	}
	fmt.Print(out.String())
}

func TestZZHoles(t *testing.T) {
	var from, to uint64
	fmt.Sscanf(os.Getenv("ZZ"), "%d-%d", &from, &to)
	until := time.Now().Add(23 * time.Minute)
	for seed := from; seed <= to; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { zzStory(t, seed, until) })
	}
}

func zzStory(t *testing.T, seed uint64, until time.Time) {
	names := []string{"Mac", "Server", "Laptop"}[:2+seed%2]
	r := newRepo(t, names[seed%uint64(len(names))], names...)
	if time.Now().After(until) {
		return
	}
	w := &gitWorld{repo: r, rnd: rand.New(rand.NewPCG(seed, 13)), made: map[string]string{}, dropped: map[string]string{}, before: map[string]string{}}
	z := &zzTrace{w: w, at: time.Now(), last: map[string]string{}, had: map[string]map[string]bool{}, in: map[string]string{}}
	for _, d := range w.devs {
		zzSays.Store(d.s, func(s string) { z.say("%s: %s", d.name, s) })
		defer zzSays.Delete(d.s)
	}
	z.look("the start")
	var wg gosync.WaitGroup
	done := make(chan bool)
	for i, d := range w.devs {
		rnd := rand.New(rand.NewPCG(seed, uint64(100+i)))
		wg.Add(1)
		go func() {
			defer wg.Done()
			for step := range 40 {
				time.Sleep(time.Duration(rnd.IntN(60)) * time.Millisecond)
				switch k := rnd.IntN(12); {
				case k == 0:
					z.say("%s: pack-refs begins", d.name)
					_, err := d.tryGit("", "pack-refs", "--all")
					z.say("%s: pack-refs, %v", d.name, err)
				case k == 1:
					z.say("%s: gc begins", d.name)
					out, err := d.tryGit("", "gc", "-q")
					z.say("%s: gc, %v %.200q", d.name, err, out)
				case k == 2 && step > 5 && rnd.IntN(2) == 0 && (os.Getenv("ZZALL") != "" || d.name == "Server"):
					z.say("%s: begins anew: %v", d.name, w.beginsAnew(d))
				default:
					ref := "refs/heads/" + []string{"main", "main", "fix0", "fix1"}[rnd.IntN(4)]
					z.say("%s: a commit on %s: %.200s", d.name, ref, w.commitOn(d, ref, step))
				}
			}
		}()
	}
	go func() { wg.Wait(); close(done) }()
	for work := true; work; {
		select {
		case <-done:
			work = false
		default:
			d := w.devs[w.pick(len(w.devs))]
			what := "Flush"
			z.say("%s: a sync begins", d.name)
			if w.pick(2) == 0 {
				_, _ = d.s.Flush(testCtx(t), testNS)
			} else {
				what = "Apply"
				_, _ = d.s.Apply(testCtx(t), testNS)
			}
			z.look(d.name + "'s " + what)
		}
	}
	z.say("THE END OF THE WORK")
	deadline := time.Now().Add(20 * time.Second)
	for rest := 0; rest < 2; {
		head, waiting := w.c.base.Head(testNS), int64(0)
		for _, d := range w.devs {
			d.flush()
			z.look(d.name + "'s Flush")
			d.apply()
			z.look(d.name + "'s Apply")
			st := d.s.Status()[0]
			waiting += st.PendingUploads + st.PendingDownloads
		}
		if rest++; waiting > 0 || w.c.base.Head(testNS) != head {
			rest = 0
		}
		if time.Now().After(deadline) {
			fmt.Printf("ZZ %d norest %d\n", seed, waiting)
			break
		}
		if waiting > 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	lost := map[string]string{}
	for _, d := range w.devs {
		all, err := d.tryGit("", "rev-list", "--objects", "--all")
		for _, m := range zzLost.FindAllStringSubmatch(all, -1) {
			lost[m[1]] += d.name + " "
		}
		if err != nil && len(lost) == 0 {
			lost["?"+all[max(0, len(all)-200):]] += d.name + " "
		}
		for id := range w.made {
			if w.dropped[id] == "" && err == nil && !strings.Contains(all, id) {
				fmt.Printf("ZZ %d LOST %s made by %s: no ref of %s leads there\n", seed, id, w.made[id], d.name)
			}
		}
	}
	if len(lost) == 0 {
		fmt.Printf("ZZ %d ok\n", seed)
		return
	}
	for id, by := range lost {
		fmt.Printf("ZZ %d HOLE %s for %s made by %s dropped by %q\n", seed, id, by, w.made[id], w.dropped[id])
	}
	z.tell(seed, slices.Collect(maps.Keys(lost)))
	t.Fail()
}

// git packs the refs while somebody looks what they lead to: a tag that had a file goes into packed-refs behind the look's back.
func TestZZPackedUnderTheLook(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac := r.devs[0]
	id := mac.git("commit-tree", "-p", "main", "-m", "only a tag", "main^{tree}")
	mac.git("tag", "v1", id)
	r.settle()
	seen := false
	mac.onEngine(func(ctx context.Context, e *engine) error {
		w, err := e.walkGit(".git", map[string]bool{objectPath(id): true})
		defer w.close()
		if err != nil {
			return err
		}
		w.left = w.uncovered()
		err = w.sources(true, func(name string) error {
			data, err := w.read(name)
			w.names(name, data)
			if name == "packed-refs" {
				mac.git("pack-refs", "--all")
			}
			return err
		})
		if err == nil {
			err = w.run(ctx)
		}
		seen = w.needed[objectPath(id)]
		return err
	})
	if !seen {
		t.Errorf("the look does not see that v1 leads to %s: git packed the tag under it", id)
	}
}
