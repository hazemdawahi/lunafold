package runner

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

type mountCall struct{ src, dst string }

// flyRig is the rig of a Fly machine whose runner is root: owners go to a recording Lchown, mounts to mount and
// unmounts to a recorder. One space gives the layout a space root under /work.
func flyRig(t *testing.T, mount func(g *rig, src, dst string) error) (g *rig, chowns func() []chownCall, unmounts func() []string) {
	t.Helper()
	g = newRig(t, func(e *Env) { e.Provider = "fly" })
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "proj", DavName: "proj"}}
	})
	var mu sync.Mutex
	var owned []chownCall
	var undone []string
	yes := true
	g.opts.Chown, g.opts.FlyDir = &yes, filepath.Join(t.TempDir(), "absent")
	g.opts.Lchown = func(p string, uid, gid int) error {
		mu.Lock()
		owned = append(owned, chownCall{p, uid, gid})
		mu.Unlock()
		return nil
	}
	g.opts.Mount = func(src, dst string) error { return mount(g, src, dst) }
	g.opts.Unmount = func(dst string) error {
		mu.Lock()
		undone = append(undone, dst)
		mu.Unlock()
		return nil
	}
	return g, func() []chownCall {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(owned)
		}, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(undone)
		}
}

// madeBelowTrees lists what the runner's makeDirs created below the trees (the Claude config dir, the space root).
func madeBelowTrees(g *rig) []string {
	var out []string
	for _, rel := range []string{filepath.Join("home", "luna", ".claude"), filepath.Join("work", "proj")} {
		if st, err := os.Stat(filepath.Join(g.root, rel)); err == nil && st.IsDir() {
			out = append(out, rel)
		}
	}
	return out
}

// machine.md §1.2, §1.3 (D-132): the runner of a Fly machine lays out /data/trees and binds its three trees to /Users,
// /work and /home/luna before it creates anything below them.
func TestFlyTreesAreBoundFromData(t *testing.T) {
	var mu sync.Mutex
	var mounts []mountCall
	var early []string
	g, chowns, unmounts := flyRig(t, func(g *rig, src, dst string) error {
		mu.Lock()
		defer mu.Unlock()
		mounts = append(mounts, mountCall{src, dst})
		early = append(early, madeBelowTrees(g)...)
		return nil
	})
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	trees := filepath.Join(g.data, "trees")
	for rel, want := range map[string]os.FileMode{".": 0o700, "Users": 0o755, "work": 0o755, "home": 0o755, "home/luna": 0o700} {
		if st, err := os.Lstat(filepath.Join(trees, rel)); err != nil || !st.IsDir() || st.Mode().Perm() != want {
			t.Errorf("trees/%s: %v %v, want a directory with mode %o", rel, st, err, want)
		}
	}
	owned := chowns()
	for _, want := range []chownCall{{trees, 0, 0}, {filepath.Join(trees, "Users"), 0, 0}, {filepath.Join(trees, "work"), 0, 0},
		{filepath.Join(trees, "home"), 0, 0}, {filepath.Join(trees, "home", "luna"), LunaUID, LunaGID}} {
		if !slices.Contains(owned, want) {
			t.Errorf("no chown %+v", want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	want := []mountCall{{filepath.Join(trees, "Users"), filepath.Join(g.root, "Users")}, {filepath.Join(trees, "work"), filepath.Join(g.root, "work")},
		{filepath.Join(trees, "home", "luna"), filepath.Join(g.root, "home", "luna")}}
	if !slices.Equal(mounts, want) {
		t.Fatalf("mounts %v, want %v", mounts, want)
	}
	if len(early) != 0 || len(madeBelowTrees(g)) != 2 {
		t.Fatalf("made below the trees before a mount: %v; after the set-up: %v", early, madeBelowTrees(g))
	}
	if u := unmounts(); len(u) != 0 {
		t.Fatalf("unmounted %v", u)
	}
	if !g.router.WaitFor(10*time.Second, func(ms []contract.Message) bool {
		return slices.ContainsFunc(ms, func(m contract.Message) bool { _, ok := m.(*contract.DeviceStatusMsg); return ok })
	}) || hasWarning(g.router.Received(), contract.WarnTreesNotPersistent) {
		t.Fatal("no device.status, or one with trees_not_persistent although every mount succeeded")
	}
}

// machine.md §1.3: a target that already is its tree is left alone (the runner started again in the same boot). A
// symlink stands in for the bind mount, which a test cannot make.
func TestTreesAlreadyMountedAreLeftAlone(t *testing.T) {
	dir := t.TempDir()
	yes := true
	var calls atomic.Int32
	count := func(string) error { calls.Add(1); return nil }
	r := &runner{data: filepath.Join(dir, "data"), log: slog.New(slog.DiscardHandler), clock: contract.SystemClock, env: Env{Provider: "fly"},
		o: Options{Chown: &yes, Lchown: func(string, int, int) error { return nil }, PathRoot: filepath.Join(dir, "root"),
			Mount: func(_, dst string) error { return count(dst) }, Unmount: count}}
	if err := r.makeDataDirs(); err != nil {
		t.Fatal(err)
	}
	for _, rel := range treePaths {
		dst := filepath.Join(r.pathRoot(), rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(r.data, "trees", rel), dst); err != nil {
			t.Fatal(err)
		}
	}
	r.mountTrees()
	if n, ws := calls.Load(), r.warnings(); n != 0 || len(ws) != 0 {
		t.Fatalf("%d mount or unmount calls, warnings %v", n, ws)
	}
	if st, err := os.Stat(filepath.Join(r.data, "trees", "Users")); err != nil || !st.IsDir() {
		t.Fatalf("the trees were moved: %v", err)
	}
}

// machine.md §1.3 (D-132): when a mount fails the runner undoes the ones it made, runs on the root filesystem as
// before, reports trees_not_persistent and moves the volume's trees aside, where they are deleted.
func TestTreesFallBackWhenMountFails(t *testing.T) {
	var calls atomic.Int32
	g, _, unmounts := flyRig(t, func(_ *rig, _, dst string) error {
		if calls.Add(1) == 2 {
			return &os.PathError{Op: "mount", Path: dst, Err: syscall.EPERM}
		}
		return nil
	})
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	if n, u := calls.Load(), unmounts(); n != 2 || !slices.Equal(u, []string{filepath.Join(g.root, "Users")}) {
		t.Fatalf("%d mounts, unmounted %v; want the first mount undone and no third", n, u)
	}
	reported := g.router.WaitFor(10*time.Second, func(ms []contract.Message) bool {
		for _, m := range ms {
			if ds, ok := m.(*contract.DeviceStatusMsg); ok {
				for _, w := range ds.Status.Warnings {
					if w.Code == contract.WarnTreesNotPersistent && w.Details["reason"] == "mount: operation not permitted" {
						return true
					}
				}
			}
		}
		return false
	})
	if !reported {
		t.Fatal("trees_not_persistent with its reason not in device.status")
	}
	eventually(t, "the volume's trees moved aside and deleted", func() bool {
		entries, err := os.ReadDir(g.data)
		return err == nil && !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), "trees") })
	})
	if made := madeBelowTrees(g); len(made) != 2 {
		t.Fatalf("on the root filesystem: %v", made)
	}
}

// machine.md §1.3: only a Fly machine mounts its trees; an own machine and the local runner keep theirs where they are.
func TestOwnAndLocalDoNotMount(t *testing.T) {
	for _, provider := range []string{"own", "local"} {
		g := newRig(t, func(e *Env) { e.Provider = provider })
		yes := true
		var mounts atomic.Int32
		g.opts.Chown, g.opts.Lchown = &yes, func(string, int, int) error { return nil }
		g.opts.Mount = func(string, string) error { mounts.Add(1); return nil }
		cancel, done := g.run(t)
		eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
		cancel()
		<-done
		if _, err := os.Lstat(filepath.Join(g.data, "trees")); mounts.Load() != 0 || !os.IsNotExist(err) {
			t.Errorf("%s: %d mounts, trees on the volume: %v", provider, mounts.Load(), err)
		}
	}
}
