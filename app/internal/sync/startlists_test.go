package sync

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// callerNames reports whether anything that a start asks this device for names p, or a folder with p in it: what waits here, what stays here.
func (d *device) callerNames(folder, p string) bool {
	d.t.Helper()
	names := func(q string) bool { q = strings.TrimSuffix(q, "/"); return q == p || isUnder(p, q) }
	files, _, _ := contract.StaysHere(d.s, testNS) // what the flush before a start reads
	for q := range files {
		if names(q) {
			return true
		}
	}
	return slices.ContainsFunc(d.s.AtHome(testNS, folder), func(h contract.HomeFiles) bool { return slices.ContainsFunc(h.Files, names) })
}

// targetNames reports whether anything that a start asks its target for names p.
func (d *device) targetNames(folder, p string) bool {
	d.t.Helper()
	if q, _ := d.s.RefusedIn(testNS, folder); q == p {
		return true
	}
	return slices.ContainsFunc(d.s.NotHereIn(testNS, folder), func(n contract.NotHere) bool { return n.Path == p || isUnder(p, n.Path) })
}

// Many files were deleted here, as by a change of the branch. The deletes wait for the person, so the target has the old files still.
func TestAStartHearsOfManyDeletes(t *testing.T) {
	for name, before := range map[string]func(c *cluster, a *device, names []string){
		"sent since this program began": func(*cluster, *device, []string) {},
		"sent before a restart":         func(_ *cluster, a *device, _ []string) { a.restart() },
	} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			names := bulk(a, "work/shop/tests", 60)
			a.write("work/shop/main.py", "1")
			a.flush()
			b := c.device("Box", contract.DeviceMachine)
			b.allThere(names, true)
			before(c, a, names)
			if err := os.RemoveAll(a.abs("work/shop/tests")); err != nil {
				t.Fatal(err)
			}
			a.write("work/shop/main.py", "2")
			seq := a.flush()
			b.apply()
			at, holds := b.s.AppliedPast(testNS, "work/shop")
			files, _, whole := contract.StaysHere(a.s, testNS)
			t.Logf("the start would name %d, the target has %d, holds %q; %s is there: %v; %d wait here (%v); line %q", seq, at, holds, names[0], b.exists(names[0]), len(files), whole, a.signedLine(reasonDeletes))
			b.mustRead("work/shop/main.py", "2")
			if at >= seq && b.exists(names[0]) && !a.callerNames("work/shop", names[0]) && !b.targetNames("work/shop", names[0]) {
				t.Errorf("%d deleted files are on the target still, and no list of a start names one", len(names))
			}
		})
	}
	t.Run("made by another computer", func(t *testing.T) {
		c := newCluster(t)
		first := c.device("Beta", contract.DeviceLaptop)
		names := bulk(first, "work/shop/tests", 60)
		first.write("work/shop/main.py", "1")
		first.flush()
		a := c.device("Alpha", contract.DeviceLaptop)
		a.allThere(names, true)
		if err := os.RemoveAll(a.abs("work/shop/tests")); err != nil {
			t.Fatal(err)
		}
		a.write("work/shop/main.py", "2")
		a.flush()
		b := c.device("Box", contract.DeviceMachine)
		t.Logf("%s on the target: %v, line %q", names[0], b.exists(names[0]), a.signedLine(reasonDeletes))
		if b.exists(names[0]) && !a.callerNames("work/shop", names[0]) && !b.targetNames("work/shop", names[0]) {
			t.Errorf("%d deleted files are on the target still, and no list of a start names one", len(names))
		}
	})
}

// The other way round: many files are gone on the target alone, by a command there. A start there hears of them until they are back.
func TestDeletedHereNamesWhatIsGoneOnTheTargetAlone(t *testing.T) {
	c := newCluster(t)
	mac := c.device("Alpha", contract.DeviceLaptop)
	names := bulk(mac, "work/shop", 60)
	mac.write("other/a.txt", "a")
	mac.flush()
	box := c.device("gpu-box", contract.DeviceMachine)
	box.allThere(names, true)
	if got := box.s.DeletedHere(testNS, ""); len(got) != 0 {
		t.Fatalf("nothing is gone: %q", got)
	}
	if err := os.RemoveAll(box.abs("work/shop")); err != nil {
		t.Fatal(err)
	}
	box.flush()
	mac.write("work/new.txt", "newest")
	mac.flush()
	box.apply()
	for folder, want := range map[string][]string{"": names, "work": names, "work/shop": names, "other": nil} {
		if got := box.s.DeletedHere(testNS, folder); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", folder, got, want)
		}
	}
	box.write(names[0], "written anew")
	if got := box.s.DeletedHere(testNS, "work"); !slices.Equal(got, names[1:]) {
		t.Errorf("one is there again: %q", got)
	}
	if _, err := box.s.RejectDeletes(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	box.apply()
	box.allThere(names, true)
	if got := box.s.DeletedHere(testNS, ""); len(got) != 0 {
		t.Errorf("all are back: %q", got)
	}
}

// A file with a private name that the owner let sync (allow-secret) goes to his computers and to no server.
func TestAnAllowedNameIsSaidToStayOffAServer(t *testing.T) {
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop, withOverrides("Talk.key"))
	a.write("shop/Talk.key", "slides")
	a.write("shop/main.py", "1")
	a.flush()
	box, pc := c.device("Box", contract.DeviceMachine), c.device("PC", contract.DeviceLaptop)
	pc.mustRead("shop/Talk.key", "slides")
	box.mustRead("shop/main.py", "1")
	if box.exists("shop/Talk.key") {
		t.Fatal("it is there")
	}
	if !a.callerNames("shop", "shop/Talk.key") && !box.targetNames("shop", "shop/Talk.key") {
		t.Errorf("the server does not have shop/Talk.key, and no list names it: at home %+v, not here %+v, warnings %+v", a.s.AtHome(testNS, "shop"), box.s.NotHereIn(testNS, "shop"), box.report().Warnings)
	}
}

// Links of the project that stay inside of the linked folder, and lead to what does not go.
func TestLinksToWhatStaysHere(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links")
	}
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop, withKeeping())
	a.write(".lunafoldignore", "datasets/\n")
	a.write("datasets/train.csv", "1")
	a.write("keys/id.pem", "k")
	a.write("diary/day.txt", "secret")
	a.write("diary/.git/HEAD", "ref: refs/heads/main\n")
	a.write("shop/main.py", "1")
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "x.csv"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.mkdir("lib")
	a.symlink("lib/big", outside)
	a.symlink("shop/data", "../datasets")
	a.symlink("shop/cert", "../keys/id.pem")
	a.symlink("shop/twice", "../lib/big")
	a.symlink("shop/diary", "../diary")
	a.flush()
	a.keep("diary")
	a.flush()
	box := c.device("Box", contract.DeviceMachine)
	for _, p := range []string{"shop/data", "shop/cert", "shop/twice", "shop/diary"} {
		if _, err := os.Stat(a.abs(p)); err != nil {
			t.Errorf("%s leads to nothing here: %v", p, err)
			continue
		}
		_, err := os.Stat(box.abs(p))
		if p == "shop/twice" { // both devices of this test share one disk, so there the whole path leads to the same folder
			err = os.ErrNotExist
		}
		if err != nil && !a.callerNames(p, p) { // each asked for itself: a list has three names
			t.Errorf("nothing is behind %s on the server, and no list names it: %+v", p, a.s.AtHome(testNS, "shop"))
		}
	}
}

// A worktree whose repository lies outside of the linked folder.
func TestAWorktreeWithoutItsRepositoryIsSaid(t *testing.T) {
	needsGit(t)
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	repo := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@b"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v %s", args, err, out)
		}
	}
	run(repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "main.py"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", ".")
	run(repo, "commit", "-q", "-m", "one")
	run(repo, "worktree", "add", "-q", a.abs("feature"))
	a.flush()
	box := c.device("Box", contract.DeviceMachine)
	box.mustRead("feature/main.py", "1")
	t.Logf(".git on the server: %v; here all lists: at home %+v, warnings here %+v, there %+v", box.exists("feature/.git"), a.s.AtHome(testNS, ""), a.report().Warnings, box.report().Warnings)
	if !box.exists("feature/.git") && !a.callerNames("feature", "feature/.git") && !box.targetNames("feature", "feature/.git") && len(a.report().Warnings) == 0 {
		t.Error("on the server the worktree has no git, and nobody says it")
	}
}

// What git on the caller's computer writes without anything new for a command.
func TestGitWritesWithoutACommitDoNotWait(t *testing.T) {
	needsGit(t)
	for name, does := range map[string]func(a *device){
		"git fetch without news": func(a *device) { a.gitIn("proj", "fetch", "-q", a.abs("proj")) },
		"git status after a save of the same text": func(a *device) {
			a.setMtime("proj/new.py", time.Now().Add(-time.Hour))
			a.gitIn("proj", "status")
		},
		"git add": func(a *device) { a.write("proj/.gitignore", "*.tmp\n"); a.gitIn("proj", "add", ".") },
	} {
		t.Run(name, func(t *testing.T) {
			r, a, b, cmd := jobPair(t, contract.DeviceMachine)
			a.write("proj/new.py", "one\n")
			a.write("proj/.gitignore", "*.tmp\n")
			a.gitIn("proj", "init", "-q", "-b", "main")
			a.commitIn("proj", "base")
			r.settle()
			cmd.begin("proj")
			head := a.gitIn("proj", "rev-parse", "HEAD")
			does(a)
			a.flush()
			b.apply()
			waits := b.s.WaitingIn(testNS, "proj")
			t.Logf("waits: %q", waits)
			if len(waits) > 0 && a.gitIn("proj", "rev-parse", "HEAD") == head {
				t.Errorf("no file and no commit is new, and %q wait: a second command is told that the newest commits wait", waits)
			}
			cmd.end("proj")
		})
	}
}

// A tool made .venv a link to where it keeps its environments. A folder .venv never goes along, so nothing says that it would.
func TestALinkedVenvIsNotSaidToStay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links")
	}
	a := newCluster(t).device("Mac", contract.DeviceLaptop)
	a.write("shop/main.py", "1")
	outside := t.TempDir()
	for _, p := range []string{"shop/.venv", "shop/node_modules", "shop/data"} {
		a.symlink(p, outside)
	}
	a.flush()
	if got := a.s.AtHome(testNS, "shop"); len(got) != 1 || !slices.Equal(got[0].Files, []string{"shop/data"}) {
		t.Errorf("%+v", got)
	}
}
