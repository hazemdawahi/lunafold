package sync

import (
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// git for real on two or three computers whose router is full now and then: large and small commits, packs, other branches, restarts and lost
// answers. After each quiet moment no computer has a branch without its commits, and once there is room for all, each commit that nobody
// dropped is on a branch of every computer.
func TestAttackGitStoriesWithoutRoom(t *testing.T) {
	first, last := uint64(1), uint64(12)
	if v := os.Getenv("LUNAFOLD_GIT_TEST_SEEDS"); v != "" {
		if _, err := fmt.Sscanf(v, "%d-%d", &first, &last); err != nil {
			t.Fatal(err)
		}
	}
	tiny(t, 20_000, 1<<40)
	t.Cleanup(func() {
		t.Logf("a .git waited for room at %d looks, another file at %d", gitWaited.Load(), fileWaited.Load())
	})
	for seed := first; seed <= last; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { gitRoomStory(t, seed, os.Getenv("ATTACK_ROOMY") != "") })
	}
}

// gitWaited counts the looks at which a .git, or a file beside it, waited for room.
var gitWaited, fileWaited atomic.Int64

func gitRoomStory(t *testing.T, seed uint64, roomy bool) {
	names := []string{"Mac", "Server", "Laptop"}[:2+seed%2]
	clk := fakes.NewClock(time.Now())
	w := &gitWorld{repo: newRepoWith(t, names[seed%uint64(len(names))], []deviceOption{withClock(clk)}, names...), rnd: rand.New(rand.NewPCG(seed, 77)),
		made: map[string]string{}, dropped: map[string]string{}}
	say := func(f string, a ...any) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.log = append(w.log, fmt.Sprintf(f, a...))
	}
	defer func() {
		if t.Failed() {
			_ = os.WriteFile(fmt.Sprintf("/tmp/red-%d.txt", seed), []byte(strings.Join(w.log, "\n")), 0o600)
			t.Log(strings.Join(w.log, "\n"))
		}
	}()
	h := w.c.full(1<<40, 0, clk)
	noise := rand.NewChaCha8([32]byte{byte(seed), byte(seed >> 8)})
	big := func(d *device, n int) {
		b := make([]byte, n)
		_, _ = noise.Read(b)
		name := fmt.Sprintf("n%d.bin", w.pick(6))
		d.write(name, string(b))
		if out, err := d.tryGit("", "add", name); err != nil {
			say("%s: git add %s: %v %.80q", d.name, name, err, out)
			return
		}
		out, err := d.tryGit("", "commit", "-q", "-m", fmt.Sprint("large ", n))
		id, _ := d.tryGit("", "rev-parse", "HEAD")
		say("%s: a commit with %d bytes of %s: %.8s %v %.80q", d.name, n, name, id, err, out)
		if err != nil {
			return
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.made[id] = "on a branch"; true {
			if head, _ := d.read(".git/HEAD"); !strings.HasPrefix(head, "ref:") {
				w.made[id] = "without a branch"
			}
		}
	}
	whole := func(d *device, when string) {
		if out, err := d.tryGit("", "rev-list", "--objects", "--branches", "--count"); err != nil {
			t.Errorf("%s has a branch without its commits, %s: %.200s", d.name, when, out)
		}
	}
	trace := os.Getenv("ATTACK_TRACE") != ""
	seen := map[string]string{}
	look := func(step int) {
		for _, d := range w.devs {
			refs, _ := d.tryGit("", "for-each-ref", "--format=%(refname:lstrip=1)=%(objectname:short=8)")
			head, _ := d.read(".git/HEAD")
			if now := strings.ReplaceAll(refs, "\n", " ") + " HEAD " + strings.TrimSpace(head); now != seen[d.name] {
				seen[d.name] = now
				say("   %d. %s: %s", step, d.name, now)
			}
		}
	}
	for step := range 36 {
		if trace {
			look(step)
		}
		d := w.devs[w.pick(len(w.devs))]
		switch k := w.pick(10); {
		case k < 3:
			w.act(d)
		case k < 5:
			big(d, []int{300, 4000, 25_000, 60_000}[w.pick(4)])
		case k < 6: // roomy: the same story of the same seed, and there is always room
			free := []int64{0, 3000, 30_000, 1 << 30}[w.pick(4)]
			if !roomy {
				h.change(func() { h.budget = h.used + free; h.tell() })
			}
			say("the router has room for %d", free)
		case k < 7:
			by := []time.Duration{time.Second, time.Minute, 20 * time.Minute}[w.pick(3)]
			clk.Advance(by)
			say("%v pass", by)
		case k < 8:
			w.sync(d, false)
		default:
			_, ferr := d.s.Flush(testCtx(t), testNS)
			_, aerr := d.s.Apply(testCtx(t), testNS)
			say("%s: flush %v, apply %v", d.name, ferr, aerr)
			for _, x := range d.warnings(contract.WarnInvalidName) {
				if x.Details["rule"] == ruleNoRoom {
					if _, git := x.Details["project"]; git {
						gitWaited.Add(1)
					} else {
						fileWaited.Add(1)
					}
					say("%s says %v", d.name, x.Details)
				}
			}
			if ferr == nil && aerr == nil {
				whole(d, fmt.Sprint("at step ", step))
			}
		}
	}
	h.change(func() { h.budget = 1 << 40; h.tell() })
	say("there is room for all")
	for rest, deadline := 0, time.Now().Add(2*time.Minute); rest < 3; {
		clk.Advance(11 * time.Minute)
		head, waiting := w.c.base.Head(testNS), int64(0)
		for _, d := range w.devs {
			_, ferr := d.s.Flush(testCtx(t), testNS)
			_, aerr := d.s.Apply(testCtx(t), testNS)
			st := d.s.Status()[0]
			waiting += st.PendingUploads + st.PendingDownloads
			if ferr != nil || aerr != nil {
				waiting++
			}
		}
		if rest++; waiting > 0 || w.c.base.Head(testNS) != head {
			rest = 0
			time.Sleep(50 * time.Millisecond)
		}
		if time.Now().After(deadline) {
			for _, d := range w.devs {
				t.Logf("%s: %+v", d.name, d.s.Status()[0])
			}
			t.Fatalf("the computers do not come to rest: %d changes wait", waiting)
		}
	}
	refs := map[string]bool{}
	for _, d := range w.devs {
		if out, err := d.fsck(d.root); err != nil {
			t.Errorf("%s: the repository is not whole: %v\n%s", d.name, err, out)
		}
		out := d.git("for-each-ref", "--format=%(refname) %(objectname)")
		head, _ := d.read(".git/HEAD")
		refs[out+"\nHEAD "+head] = true
		has, tagged := w.has(d), w.has(d, "--tags")
		for id, how := range w.made {
			if w.dropped[id] == "" && !has[id] && !(how == "without a branch" && tagged[id]) {
				t.Errorf("%s lost %s, made %s", d.name, id, how)
				kind, _ := d.tryGit("", "cat-file", "-t", id)
				kept, _ := d.tryGit("", "for-each-ref", "--contains", id)
				logs, _ := exec.Command("grep", "-rl", id, d.abs(".git/logs"), d.stateDir).CombinedOutput()
				t.Logf("%s: the object of %.8s is there: %q; refs with it: %q; files with its name: %.600q; conflicts it names: %v", d.name, id, kind, kept, logs, d.warnings(contract.WarnConflictBranch))
			}
		}
		for p, b := range w.devs[0].textsOf() {
			if !strings.HasPrefix(p, ".git/") && d.textsOf()[p] != b {
				t.Errorf("%s: %s is not that of %s", d.name, p, w.devs[0].name)
			}
		}
	}
	if len(refs) != 1 {
		t.Errorf("the computers differ: %v", refs)
	}
}
