//go:build linux

package runner

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Run as root with the right to mount (a privileged Linux container): the bound target is the tree itself, what is
// made through it lies in the tree, and the kernel names a directory below the target by the target's path, which a
// symlink would not (machine.md §1.3, D-132). Unmounted, the target is its own directory again.
func TestBindMountIsTheTree(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: run the test binary in a privileged Linux container")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src, dst := filepath.Join(dir, "trees", "Users"), filepath.Join(dir, "Users")
	for _, d := range []string{src, dst} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := bindMount(src, dst); errors.Is(err, syscall.EPERM) {
		t.Skip("no right to mount: run the container privileged")
	} else if err != nil {
		t.Fatal(err)
	}
	mounted := true
	defer func() {
		if mounted {
			_ = unbindMount(dst)
		}
	}()
	sub := filepath.Join(dst, "alice", "proj")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(src, "alice", "proj")); err != nil || !st.IsDir() || !sameDir(src, dst) {
		t.Fatalf("the target is not the tree: %v", err)
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(sub); err != nil {
		t.Fatal(err)
	}
	wd, err := syscall.Getwd()
	if cerr := os.Chdir(old); cerr != nil {
		t.Fatal(cerr)
	}
	if err != nil || wd != sub {
		t.Fatalf("getcwd below the target: %q %v, want %q", wd, err, sub)
	}
	if err := unbindMount(dst); err != nil {
		t.Fatal(err)
	}
	mounted = false
	if _, err := os.Stat(filepath.Join(dst, "alice")); sameDir(src, dst) || !os.IsNotExist(err) {
		t.Fatalf("after the unmount the target still is the tree: %v", err)
	}
}

func TestNotDumpable(t *testing.T) {
	if err := setNotDumpable(); err != nil {
		t.Fatal(err)
	}
	if v, err := dumpable(); err != nil || v != 0 {
		t.Fatalf("PR_GET_DUMPABLE = %d, %v", v, err)
	}
}

// machine.md §1.2: no program the runner starts can write a core file, and none can raise the limit again.
func TestNoCoreDumps(t *testing.T) {
	if err := setNoCoreDumps(); err != nil {
		t.Fatal(err)
	}
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_CORE, &lim); err != nil || lim.Cur != 0 || lim.Max != 0 {
		t.Fatalf("RLIMIT_CORE = %+v, %v", lim, err)
	}
}

// mountsAt counts the mounts on path in this process's mount namespace.
func mountsAt(t *testing.T, path string) int {
	t.Helper()
	info, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(string(info), "\n") {
		if f := strings.Fields(line); len(f) > 4 && f[4] == path {
			n++
		}
	}
	return n
}

// Run as root with the right to mount: the runner of a Fly machine binds its trees with mount(2), so what it creates
// for the agent lies on the volume under the agent's paths, with luna's home luna's, and a second start in the same
// boot finds the mounts and makes no second one (machine.md §1.2, §1.3, D-132).
func TestRunnerKeepsItsTreesOnTheVolume(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: run the test binary in a privileged Linux container")
	}
	g := newRig(t, func(e *Env) { e.Provider = "fly" })
	root, err := filepath.EvalSymlinks(filepath.Dir(g.root))
	if err != nil {
		t.Fatal(err)
	}
	g.root = filepath.Join(root, filepath.Base(g.root))
	yes := true
	g.opts.Chown, g.opts.PathRoot, g.opts.FlyDir = &yes, g.root, filepath.Join(t.TempDir(), "absent")
	t.Cleanup(func() {
		for _, rel := range slices.Backward(treePaths) {
			_ = unbindMount(filepath.Join(g.root, rel))
		}
	})
	for start := 1; start <= 2; start++ {
		cancel, done := g.run(t)
		eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
		cancel()
		<-done
		if _, err := os.Lstat(filepath.Join(g.data, "trees")); start == 1 && os.IsNotExist(err) {
			t.Skip("no right to mount (the runner fell back): run the container privileged")
		}
		for _, rel := range treePaths {
			if dst := filepath.Join(g.root, rel); mountsAt(t, dst) != 1 || !sameDir(filepath.Join(g.data, "trees", rel), dst) {
				t.Fatalf("start %d: %d mounts on %s, want its tree bound once", start, mountsAt(t, dst), dst)
			}
		}
		for rel, uid := range map[string]uint32{"trees": 0, "trees/Users": 0, "trees/home/luna": LunaUID, "trees/home/luna/.claude": LunaUID} {
			st, err := os.Stat(filepath.Join(g.data, rel))
			if err != nil {
				t.Fatalf("start %d: %v", start, err)
			}
			if sys := st.Sys().(*syscall.Stat_t); sys.Uid != uid {
				t.Fatalf("start %d: %s owned by %d, want %d", start, rel, sys.Uid, uid)
			}
		}
	}
}

// Run as root in a Linux container: HOME, the config dir and the space roots belong to luna
// (uid/gid 1000), also one that was only a parent at an earlier start; the parents the runner
// creates and the existing parent stay root's.
func TestMirrorDirsBelongToLuna(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: run the test binary in a Linux container")
	}
	root := t.TempDir()
	for _, start := range []struct {
		home, space string
		want        map[string]uint32
	}{
		{lunaHome, "/Users/sam/dev/app", map[string]uint32{"home": 0, "home/luna": LunaUID, "Users": 0, "Users/sam": 0, "Users/sam/dev": 0, "Users/sam/dev/app": LunaUID}},
		{"/Users/sam", "/Users/sam/dev", map[string]uint32{"home": 0, "Users": 0, "Users/sam": LunaUID, "Users/sam/.claude": LunaUID, "Users/sam/dev": LunaUID}},
	} {
		l := computeLayout(contract.PathModeMirror, &contract.PathProfile{Home: start.home, Spaces: map[string]string{"spc_1": start.space}},
			[]contract.Space{{SpaceID: "spc_1", DavName: "p"}}, machineBase())
		if err := makeDirs(l, root, os.Lchown); err != nil {
			t.Fatal(err)
		}
		for d, uid := range start.want {
			st, err := os.Stat(filepath.Join(root, d))
			if err != nil {
				t.Fatal(err)
			}
			if sys := st.Sys().(*syscall.Stat_t); sys.Uid != uid || sys.Gid != uid {
				t.Errorf("home %s, space %s: %s owned by %d:%d", start.home, start.space, d, sys.Uid, sys.Gid)
			}
		}
	}
	st, _ := os.Stat(root)
	if st.Sys().(*syscall.Stat_t).Uid != 0 {
		t.Fatal("the existing parent was chowned")
	}
}
