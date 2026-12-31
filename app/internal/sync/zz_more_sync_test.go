//go:build darwin || linux

package sync

import (
	"bytes"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// A reviewer's stories: does a server have more than its owner agreed to, or say that all is well while it lacks something?

// hasWords are the files below dir that have one of the words in them or in their name.
func hasWords(t *testing.T, dir string, words ...string) (found []string) {
	t.Helper()
	filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		text, _ := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		for _, w := range words {
			if strings.Contains(rel, w) || bytes.Contains(text, []byte(w)) {
				found = append(found, rel+" has "+w)
			}
		}
		return nil
	})
	return found
}

// A project was in sync, then it was made private, then a server is added.
func TestMoreANewServerAndAPrivateProject(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withKeeping(), withFiles(map[string]string{"client/acme-offer.txt": "the price is nine", "client/.git/HEAD": "ref: refs/heads/acme-branch\n", "work/a.txt": "a"}))
	a.flush()
	a.keep("client")
	a.write("client/after-the-click.txt", "written later")
	a.flush()
	b := c.device("Box", contract.DeviceMachine, withKeeping(), withBefore(func(d *device) {
		d.entry(keephere.Folder{Path: "client", HubPath: "client", State: contract.KeepKept, By: &keephere.Holder{DeviceID: "dev_alpha", Name: "Alpha"}})
	}))
	b.apply()
	b.restart()
	b.apply()
	b.stop()
	t.Logf("SEEN on the disk of the server: %q", b.texts("."))
	if got := hasWords(t, b.root, "the price is nine", "acme-offer", "acme-branch", "after-the-click", "written later"); len(got) > 0 {
		t.Errorf("the folder of the server has %q", got)
	}
	t.Logf("SEEN in the state of the server: %q", hasWords(t, filepath.Dir(b.stateDir), "the price is nine", "acme-offer", "acme-branch", "after-the-click", "written later"))
}

// Copies of a .env with the names that other programs and other languages give them.
func TestMoreCopiesOfAnEnvFile(t *testing.T) {
	c := newCluster(t)
	names := []string{".env", ".env copy", ".env - Copy", ".env (1)", ".env.bak", ".env~", ".env Kopie", ".env - Kopie", ".env copie", ".env - Copie", ".env copia", ".env - copia", ".env のコピー", " - Copy.env", ".env-prod", ".env_prod", ".env-local", ".envprod", "prod.env", "env.production", "env", ".flaskenv"}
	files := map[string]string{}
	for _, n := range names {
		files["shop/"+n] = "KEY=" + n
	}
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(files))
	a.flush()
	b := c.device("Box", contract.DeviceMachine)
	b.apply()
	for _, n := range names {
		text, there := b.read("shop/" + n)
		t.Logf("SEEN %q on the server: %v %q", n, there, text)
	}
}

// Random stories of a server whose disk is full for a while: whenever its report counts as "in sync" at the hub, it has every file of the hub,
// or it names what it lacks.
func TestMoreHealthyWhileItLacks(t *testing.T) {
	stories := 60
	if s := os.Getenv("LF_ATK_N"); s != "" {
		fmt.Sscan(s, &stories)
	}
	first := int64(1)
	if s := os.Getenv("LF_ATK_SEED"); s != "" {
		fmt.Sscan(s, &first)
	}
	healthy, looks, full := 0, 0, 0
	for seed := first; seed < first+int64(stories); seed++ {
		ok := t.Run(fmt.Sprint(seed), func(t *testing.T) {
			h, l, f := lacksStory(t, seed)
			healthy, looks, full = healthy+h, looks+l, full+f
		})
		if !ok && os.Getenv("LF_ATK_ALL") == "" {
			break
		}
	}
	t.Logf("SEEN %d looks, %d of them in sync, %d with a full disk", looks, healthy, full)
}

func lacksStory(t *testing.T, seed int64) (healthy, looks, fulls int) {
	rnd := rand.New(rand.NewSource(seed))
	c := newCluster(t)
	w := &wholeRig{}
	objects := os.Getenv("LF_ATK_OBJ") != ""  // the commits that the branches name are at the hub
	never := os.Getenv("LF_ATK_NOFULL") != "" // the control: the same steps, and the disk is never full
	w.free.Store(1 << 40)
	old := diskFree
	diskFree = func(*localFS) (int64, error) { return w.free.Load(), nil }
	defer func() { diskFree = old; diskFull.Store(false) }()
	names := []string{"a.txt", "p/a.txt", "p/b.txt", "p/d/c.txt", "q/one.txt", "q/two.txt", ".gitignore", "p/.gitignore", "app/main.txt", "app/.git/HEAD", "app/.git/config", "app/.git/index",
		"app/.git/refs/heads/main", wholeGitdir[0], wholeCommon[0], wholeOrig[0], wholeNotes + "HEAD", wholeNotes + "index"}
	put := func(n int) (said []string) {
		var changes []contract.Change
		for range n {
			p := names[rnd.Intn(len(names))]
			if slices.Contains(said, p) {
				continue
			}
			text := fmt.Sprintf("%s %d\n", p, rnd.Intn(1000))
			switch p {
			case ".gitignore", "p/.gitignore":
				text = []string{"out/\n", "out/\n*.tmp\n"}[rnd.Intn(2)]
			case wholeGitdir[0], wholeCommon[0]:
				text = map[string]string{wholeGitdir[0]: wholeGitdir[1], wholeCommon[0]: wholeCommon[1]}[p]
			case "app/.git/HEAD", wholeNotes + "HEAD":
				text = "ref: refs/heads/main\n"
			case "app/.git/config":
				text = wholeRepo[1]
			case "app/.git/refs/heads/main", wholeOrig[0]:
				id := fmt.Sprintf("%040d", rnd.Intn(1000))
				if text = id + "\n"; objects { // git puts the object first, and a branch never names one that is nowhere
					if _, there := c.entry("app/.git/" + objectPath(id)); !there && !slices.Contains(said, "app/"+objectPath(id)) {
						changes = append(changes, c.fileChange("app/"+objectPath(id), "zlib bytes of "+id, contract.BaseAbsent()))
						said = append(said, "app/"+objectPath(id))
					}
				}
			}
			base := contract.BaseAbsent()
			if en, there := c.entry(p); there {
				if rnd.Intn(5) == 0 {
					changes, said = append(changes, contract.Delete(p, contract.BaseVersion(en.Version), false)), append(said, p)
					continue
				}
				base = contract.BaseVersion(en.Version)
			}
			changes, said = append(changes, c.fileChange(p, text, base)), append(said, p)
		}
		c.commitAs("dev_ada", "Ada", changes...)
		return said
	}
	steps := []string{fmt.Sprint("put ", put(1+rnd.Intn(8)))}
	if rnd.Intn(3) == 0 {
		diskFull.Store(!never)
		if rnd.Intn(2) == 0 && !never {
			w.free.Store(0)
		}
		steps = append(steps, "full before the first copy")
	}
	w.retryRig = newRetryRigIn(t, c, "Box", contract.DeviceMachine)
	defer w.d.stop()
	look := func() {
		w.settle()
		for try := 0; ; try++ {
			looks++
			st := w.d.s.Status()[0]
			if diskFull.Load() {
				fulls++
			}
			if st.State != contract.SyncIdle || st.PendingDownloads != 0 || st.PendingUploads != 0 || st.AppliedSeq < c.base.Head(testNS) {
				return // the hub does not call that "in sync"
			}
			healthy++
			var lacks []string
			for _, p := range names {
				en, there := c.entry(p)
				if !there || leadsNowhere(c, p) {
					continue
				}
				if got, here := w.d.read(p); !here || got != c.remoteContent(p) {
					lacks = append(lacks, fmt.Sprintf("%s (version %d; there: %v, %q)", p, en.Version, here, got))
				}
			}
			if len(lacks) == 0 {
				return
			}
			if try < 3 {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			var warns []string
			for _, r := range w.d.s.Report() {
				for _, x := range r.Warnings {
					warns = append(warns, fmt.Sprint(x.Code, x.Details))
				}
			}
			t.Fatalf("LF_ATK_SEED=%d: the server says %s, nothing to come, at %d of %d, and lacks\n  %s\nwarnings: %q\nsteps:\n  %s", seed, st.State, st.AppliedSeq, c.base.Head(testNS),
				strings.Join(lacks, "\n  "), warns, strings.Join(steps, "\n  "))
		}
	}
	look()
	for range 10 + rnd.Intn(20) {
		step := ""
		switch rnd.Intn(10) {
		case 0, 1, 2:
			step = fmt.Sprint("put ", put(1+rnd.Intn(4)))
		case 3:
			diskFull.Store(!never)
			if step = "full"; rnd.Intn(2) == 0 {
				if !never {
					w.free.Store(0)
				}
				step = "full, and it says so"
			}
		case 4:
			diskFull.Store(false)
			w.free.Store(1 << 40)
			step = "room"
		case 5:
			step = "restart"
			w.d.stop()
			w.d.start()
			w.e = w.d.s.engine(testNS)
		case 6:
			step = "flush"
			_, _ = w.d.s.Flush(w.ctx, testNS)
		case 7:
			step = "rescan"
			_ = w.d.s.Rescan(w.ctx, testNS)
		case 8:
			by := []time.Duration{time.Second, 10 * time.Second, time.Minute, 20 * time.Minute}[rnd.Intn(4)]
			step = "wait " + by.String()
			w.advance(by, max(by/4, time.Second))
		case 9:
			step = "apply"
			_, _ = w.d.s.Apply(w.ctx, testNS)
		}
		steps = append(steps, step)
		look()
	}
	// With room again all of it comes, without a person.
	diskFull.Store(false)
	w.free.Store(1 << 40)
	steps = append(steps, "room at the end, and two hours")
	w.advance(2*time.Hour, 10*time.Minute)
	_, _ = w.d.s.Apply(w.ctx, testNS)
	w.advance(time.Minute, 10*time.Second)
	for _, p := range names {
		if _, there := c.entry(p); there && !leadsNowhere(c, p) {
			if got, here := w.d.read(p); !here || got != c.remoteContent(p) {
				st := w.d.s.Status()[0]
				_, head := c.entry("app/.git/HEAD")
				t.Errorf("LF_ATK_SEED=%d: two hours after the disk has room %s is not there (there: %v, %q; hub %q; HEAD at the hub %v; it says %s, %d to come, %d to go, at %d of %d)", seed, p, here, strings.TrimSpace(got),
					strings.TrimSpace(c.remoteContent(p)), head, st.State, st.PendingDownloads, st.PendingUploads, st.AppliedSeq, c.base.Head(testNS))
				if it, waits := w.e.deferred[p]; waits {
					t.Logf("DETAIL %d waits: tries %d, need %d, next in %v", seed, it.tries, it.need, it.next.Sub(w.e.clock().Now()))
				}
				if r := w.e.recs[p]; r != nil {
					t.Logf("DETAIL %d record: %+v", seed, *r)
				}
				for _, r := range w.d.s.Report() {
					for _, x := range r.Warnings {
						t.Logf("DETAIL %d warning: %s %v", seed, x.Code, x.Details)
					}
				}
				t.Logf("DETAIL %d steps: %s", seed, strings.Join(steps, "; "))
			}
		}
	}
	look()
	return healthy, looks, fulls
}

// leadsNowhere: git's notes of a worktree without their file gitdir at the hub are the rest of notes that somebody took away, and no device writes them.
func leadsNowhere(c *cluster, p string) bool {
	_, there := c.entry(wholeGitdir[0])
	return strings.HasPrefix(p, wholeNotes) && !there
}
