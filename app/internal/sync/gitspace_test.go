package sync

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// dataSpace is a space's folder with real git repositories in it.
type dataSpace struct {
	t    *testing.T
	root string
	o    DataTreeOptions
	// known are the files that are data already.
	known []string
}

func newDataSpace(t *testing.T) *dataSpace {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &dataSpace{t: t, root: root, o: DataTreeOptions{Root: root, Leaves: func(string, int64) bool { return true }}}
}

func (d *dataSpace) path(rel string) string { return filepath.Join(d.root, filepath.FromSlash(rel)) }

// file makes a file of a size, or gives it another one.
func (d *dataSpace) file(rel string, size int64) {
	d.t.Helper()
	d.dir(parentOf(rel))
	f, err := os.OpenFile(d.path(rel), os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		err = f.Truncate(size)
	}
	if err != nil {
		d.t.Fatal(err)
	}
	f.Close()
}

func (d *dataSpace) dir(rel string) {
	d.t.Helper()
	if err := os.MkdirAll(d.path(rel), 0o755); err != nil {
		d.t.Fatal(err)
	}
}

func (d *dataSpace) write(rel, text string) {
	d.t.Helper()
	d.dir(parentOf(rel))
	if err := os.WriteFile(d.path(rel), []byte(text), 0o644); err != nil {
		d.t.Fatal(err)
	}
}

// git runs the real git in a folder of the space, without any configuration of the person who runs the test. The filter of
// Git LFS is TestGitLFSStandIn.
func (d *dataSpace) git(dir string, args ...string) {
	d.t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		d.t.Skip("git is not installed")
	}
	d.dir(dir)
	standIn := "LUNAFOLD_TEST_LFS=1 '" + os.Args[0] + "' -test.run='^TestGitLFSStandIn$'"
	args = append([]string{"-c", "user.name=Ada", "-c", "user.email=ada@example.invalid", "-c", "init.defaultBranch=main",
		"-c", "core.longpaths=true", "-c", "protocol.file.allow=always", "-c", "filter.lfs.clean=" + standIn, "-c", "filter.lfs.smudge=cat"}, args...)
	cmd := exec.Command("git", args...)
	cmd.Dir = d.path(dir)
	cmd.Env = append(os.Environ(), "HOME="+d.root, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CEILING_DIRECTORIES="+filepath.Dir(d.root))
	if out, err := cmd.CombinedOutput(); err != nil {
		d.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}
