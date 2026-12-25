package runner

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hosthelper"
)

// As root, with device files of the kernel and another user's file.
func TestTheRealDeviceFilesAndRootsFile(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	g := newRig(t, func(e *Env) { e.Provider = "own" })
	yes := true
	g.opts.Chown = &yes
	r := &runner{o: g.opts, env: g.opts.Env, log: g.opts.Logger, clock: contract.SystemClock}
	c := r.newCard()
	dev := filepath.Join(g.root, "dev")
	if err := os.MkdirAll(filepath.Join(dev, "dri"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nvidia0", "nvidia-uvm", "kfd", "dri/renderD128", "sda"} { // each is /dev/null
		if err := unix.Mknod(filepath.Join(dev, name), unix.S_IFCHR|0o600, int(unix.Mkdev(1, 3))); err != nil {
			t.Skipf("no device files here: %v", err)
		}
	}
	writeTestFile(t, filepath.Join(dev, "nvidia1"), "a plain file")
	if err := os.Chmod(filepath.Join(dev, "nvidia1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sda", filepath.Join(dev, "nvidia2")); err != nil {
		t.Fatal(err)
	}
	c.open()
	for name, want := range map[string]os.FileMode{"nvidia0": 0o666, "kfd": 0o666, "dri/renderD128": 0o666, "sda": 0o600, "nvidia1": 0o600} {
		if st, err := os.Lstat(filepath.Join(dev, name)); err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %o", name, st.Mode(), err, want)
		}
	}
	if !c.has("nvidia") || !c.has("amd") {
		t.Error("the cards are not seen")
	}

	path := filepath.Join(g.root, hosthelper.Dir, "gpu")
	writeTestFile(t, path, gpuFile())
	if _, got := c.file(); got == nil {
		t.Error("root's file does not count")
	}
	if err := os.Lchown(path, LunaUID, LunaGID); err != nil {
		t.Fatal(err)
	}
	if _, got := c.file(); got != nil {
		t.Error("the agents' own file counts")
	}
}
