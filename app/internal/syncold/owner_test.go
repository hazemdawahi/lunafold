//go:build darwin || linux

package sync

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// testOwner is an owner this process may give files: as root the agent user (uid/gid 1000),
// otherwise its own uid with a supplementary group that dir's new entries would not get anyway.
func testOwner(t *testing.T, dir string) *contract.FileOwner {
	t.Helper()
	if os.Geteuid() == 0 {
		return &contract.FileOwner{UID: 1000, GID: 1000}
	}
	var st unix.Stat_t
	if err := unix.Stat(dir, &st); err != nil {
		t.Fatal(err)
	}
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g != int(st.Gid) && g != os.Getegid() {
			return &contract.FileOwner{UID: os.Geteuid(), GID: g}
		}
	}
	t.Skip("needs root or a supplementary group")
	return nil
}

func ownerOf(t *testing.T, p string) contract.FileOwner {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(p, &st); err != nil {
		t.Fatal(err)
	}
	return contract.FileOwner{UID: int(st.Uid), GID: int(st.Gid)}
}

// machine.md §1.2: what a root runner materializes belongs to the agent user. Every file, symlink
// and directory the handle creates gets the owner; a directory that was already there keeps its own.
func TestCreatedEntriesGetTheOwner(t *testing.T) {
	fs, _ := openTestRoot(t)
	o := testOwner(t, fs.root)
	if err := os.Mkdir(filepath.Join(fs.root, "old"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := ownerOf(t, filepath.Join(fs.root, "old"))
	fs.owner = o
	if _, err := fs.writeFile("old/new/f.txt", false, 0, writeString("x"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.writeSymlink("old/new/link", "f.txt", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.mkdir("d1/d2"); err != nil {
		t.Fatal(err)
	}
	if err := fs.rename("old/new/f.txt", "m1/m2/f.txt"); err != nil {
		t.Fatal(err)
	}
	// Directly in the directory that was already there: macOS gives new entries the directory's
	// group, so only these show the chown of the file and the link themselves.
	if _, err := fs.writeFile("old/f2.txt", false, 0, writeString("y"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.writeSymlink("old/link2", "f2.txt", nil); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"old/new", "old/new/link", "d1", "d1/d2", "m1", "m1/m2", "m1/m2/f.txt", "old/f2.txt", "old/link2"} {
		if got := ownerOf(t, filepath.Join(fs.root, rel)); got != *o {
			t.Errorf("%s: owner %+v, want %+v", rel, got, *o)
		}
	}
	if got := ownerOf(t, filepath.Join(fs.root, "old")); got != before {
		t.Errorf("old: owner %+v, want it kept as %+v", got, before)
	}
}

// Agent state (ConfinedDir) creates its root and the root's missing parents with the owner too, through
// handles, still 0700.
func TestConfinedDirGivesItsEntriesTheOwner(t *testing.T) {
	dir := t.TempDir()
	o := testOwner(t, dir)
	root := filepath.Join(dir, "home", ".claude")
	d, err := OpenConfinedDir(root, false, o)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.WriteFile("projects/-work-app/s.jsonl", []byte("{}\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := d.WriteSymlink("projects/latest", "-work-app"); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"home", "home/.claude", "home/.claude/projects", "home/.claude/projects/-work-app",
		"home/.claude/projects/-work-app/s.jsonl", "home/.claude/projects/latest"} {
		p := filepath.Join(dir, rel)
		if got := ownerOf(t, p); got != *o {
			t.Errorf("%s: owner %+v, want %+v", rel, got, *o)
		}
		if info, _ := os.Lstat(p); info.IsDir() && info.Mode().Perm() != 0o700 {
			t.Errorf("%s: mode %v, want 0700", rel, info.Mode().Perm())
		}
	}
	// A root that exists already keeps its owner; what is written into it gets the new one.
	existing := filepath.Join(dir, "existing")
	if err := os.Mkdir(existing, 0o700); err != nil {
		t.Fatal(err)
	}
	before := ownerOf(t, existing)
	e, err := OpenConfinedDir(existing, false, o)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.WriteFile("top.json", []byte("{}"), false); err != nil {
		t.Fatal(err)
	}
	if err := e.WriteSymlink("top.link", "top.json"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"top.json", "top.link"} {
		if got := ownerOf(t, filepath.Join(existing, name)); got != *o {
			t.Errorf("existing/%s: owner %+v, want %+v", name, got, *o)
		}
	}
	if got := ownerOf(t, existing); got != before {
		t.Errorf("existing: owner %+v, want it kept as %+v", got, before)
	}
}

// A symlink is chowned only while it is still the link just created: an entry put in its place is
// refused, not chowned.
func TestNewSymlinkCheckRefusesAnotherEntry(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("file", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	dfd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dfd)
	o := &contract.FileOwner{UID: os.Geteuid(), GID: os.Getegid()}
	if err := chownNewSymlink(dfd, "file", "file", o); !IsUnsafePath(err) {
		t.Errorf("a regular file in the link's place: %v, want unsafe path", err)
	}
	// A second hard link to the symlink itself (linkat without AT_SYMLINK_FOLLOW).
	if err := unix.Linkat(dfd, "link", dfd, "second", 0); err != nil {
		t.Fatal(err)
	}
	if err := chownNewSymlink(dfd, "link", "link", o); !IsUnsafePath(err) {
		t.Errorf("a symlink with two links: %v, want unsafe path", err)
	}
	if err := unix.Unlinkat(dfd, "second", 0); err != nil {
		t.Fatal(err)
	}
	if err := chownNewSymlink(dfd, "link", "link", o); err != nil {
		t.Errorf("the lone new link: %v", err)
	}
}

// SyncDeps.Owner reaches the engine: a machine Syncer gives the files and directories it
// materializes from the store to the owner.
func TestMachineMaterializesForTheOwner(t *testing.T) {
	c := newCluster(t)
	o := testOwner(t, t.TempDir())
	m := c.device("Mach", contract.DeviceMachine, withOwner(o))
	c.commitAs("dev_laptop", "Laptop", c.fileChange("notes/today.md", "hello\n", contract.BaseAbsent()))
	m.apply()
	m.mustRead("notes/today.md", "hello\n")
	for _, rel := range []string{"notes", "notes/today.md"} {
		if got := ownerOf(t, filepath.Join(m.root, rel)); got != *o {
			t.Errorf("%s: owner %+v, want %+v", rel, got, *o)
		}
	}
}
