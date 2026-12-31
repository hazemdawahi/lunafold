package sync

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// strangers starts a cluster with a server and a second computer, and the laptop that the test looks at.
func strangers(t *testing.T) (*cluster, *device) {
	c := newCluster(t)
	c.mu.Lock()
	c.kinds["dev_mach"], c.kinds["dev_other"] = contract.DeviceMachine, contract.DeviceLaptop
	c.mu.Unlock()
	return c, c.device("Old", contract.DeviceLaptop)
}

func (d *device) filesOf(folder string) map[string]contract.ProjectFile {
	d.t.Helper()
	files, known := d.s.ProjectFiles(testCtx(d.t), testNS, folder, 0)
	if !known {
		d.t.Fatal("the index was read")
	}
	out := map[string]contract.ProjectFile{}
	for _, f := range files {
		out[f.Path] = f
	}
	return out
}

func (d *device) strange(folder string) (paths []string) {
	d.t.Helper()
	for p, f := range d.filesOf(folder) {
		if f.Strange {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return paths
}

// Whose bytes lie in a project, by the index (environment.md §11.3).
func TestSyncKnowsWhoseBytesLieInAProject(t *testing.T) {
	withoutBook(t, "the page and a file app write")
	c, old := strangers(t)
	for _, p := range []string{"shop/package.json", "shop/a.js", "shop/b.js", "shop/.git/HEAD", "shop/.mcp.json", "shopper/a.js"} {
		old.write(p, "1 "+p)
	}
	old.flush()
	if got := old.strange(""); got != nil {
		t.Fatalf("a computer wrote all of it, got %q", got)
	}
	change := func(p string) contract.Change { return c.fileChange(p, "2 "+p, contract.BaseAny()) }
	c.commitAs("dev_mach", "Mach", change("shop/a.js"), change("shop/new/c.js"), change("shop/.git/index"), change("shop/.mcp.json"), change("shopper/a.js"))
	c.commitAs("dev_other", "Other", change("shop/b.js"))
	c.commitAs("wss_web", "Web", change("shop/web.js"))
	last := c.commitAs("apw_disk", "Disk", change("shop/disk.js")).Seq
	old.apply()
	// The change of .mcp.json waits for the owner's review, so the computer's own version is still on the disk.
	if got := old.strange("shop"); !slices.Equal(got, []string{"shop/a.js", "shop/disk.js", "shop/new/c.js", "shop/web.js"}) {
		t.Errorf("strange are %q", got)
	}
	files := old.filesOf("shop")
	if len(files) != 7 || files["shop/.git/HEAD"].Path != "" {
		t.Errorf("a project's files are %v", files)
	}
	for p, f := range files {
		if e := c.mustEntry(p); p != "shop/.mcp.json" && (f.Version != e.Version || f.ContentID != e.ContentID || f.Size != e.Size || f.Name != p) {
			t.Errorf("%+v, the entry is %+v", f, e)
		}
	}
	// Nobody knows this device: not one of the owner's.
	c.commitAs("dev_gone", "Gone", change("shop/package.json"))
	old.apply()
	if got := old.strange("shop"); !slices.Contains(got, "shop/package.json") {
		t.Errorf("an unknown device wrote it, strange are %q", got)
	}
	if _, known := old.s.ProjectFiles(testCtx(t), testNS, "shop", last+100); known {
		t.Error("an index that is older than what is asked says nothing")
	}
	if _, known := old.s.ProjectFiles(testCtx(t), "spc_none", "", 0); known {
		t.Error("a space that is not here says nothing")
	}
}

// A computer that renames, copies or touches a file does not make its bytes the owner's (state.md §4.1).
func TestSyncKeepsWhoseBytesAFileHas(t *testing.T) {
	c, old := strangers(t)
	old.write("shop/mine.js", "mine")
	old.write("shop/empty.js", "")
	old.flush()
	c.commitAs("dev_mach", "Mach", c.fileChange("shop/evil.js", "from the server", contract.BaseAbsent()),
		c.fileChange("shop/twin.js", "mine", contract.BaseAbsent()), c.fileChange("shop/void.js", "", contract.BaseAbsent()),
		c.fileChange("shop/kept.js", "kept as it is", contract.BaseAbsent()))
	c.commitAs("dev_other", "Other", c.fileChange("shop/other.js", "from the other computer", contract.BaseAbsent()))
	old.apply()
	old.write("shop/copy.js", "from the server")
	old.mv("shop/evil.js", "shop/good.js")
	old.mv("shop/twin.js", "shop/also-mine.js")
	old.mv("shop/other.js", "shop/still-other.js")
	old.write("shop/new-empty.js", "")
	old.write("shop/written.js", "written here")
	if err := os.Chmod(old.abs("shop/kept.js"), 0o700); err != nil {
		t.Fatal(err)
	}
	old.flush()
	from := map[string]string{"shop/copy.js": "dev_mach", "shop/good.js": "dev_mach", "shop/kept.js": "dev_mach", "shop/still-other.js": "dev_other",
		"shop/also-mine.js": "", "shop/new-empty.js": "", "shop/written.js": "", "shop/mine.js": ""}
	if runtime.GOOS == "windows" { // no disk there has a mode, so the server's own version of kept.js stays the newest
		delete(from, "shop/kept.js")
	}
	for p, want := range from {
		if e := c.mustEntry(p); e.BytesFrom != want || e.DeviceID != old.id {
			t.Errorf("%s: %s wrote it with the bytes of %q, want %q", p, e.DeviceID, e.BytesFrom, want)
		}
	}
	want := []string{"shop/copy.js", "shop/good.js", "shop/kept.js", "shop/void.js"}
	if got := old.strange("shop"); !slices.Equal(got, want) {
		t.Errorf("strange are %q, want %q", got, want)
	}
	// Another computer hears it, and it holds through a second rename and a start.
	next := c.device("Next", contract.DeviceLaptop)
	next.apply()
	if got := next.strange("shop"); !slices.Equal(got, want) {
		t.Errorf("strange on the next computer are %q, want %q", got, want)
	}
	next.mv("shop/good.js", "shop/better.js")
	next.restart()
	next.flush()
	if e := c.mustEntry("shop/better.js"); e.DeviceID != next.id || e.BytesFrom != "dev_mach" {
		t.Errorf("%s wrote it with the bytes of %q", e.DeviceID, e.BytesFrom)
	}
	// The owner writes something of his own in it: his.
	next.write("shop/better.js", "his own")
	next.setMtime("shop/better.js", time.Now().Add(-time.Hour))
	next.flush()
	if e := c.mustEntry("shop/better.js"); e.BytesFrom != "" {
		t.Errorf("his own words are of %q", e.BytesFrom)
	}
}

// A copy of a project has exactly the bytes that the index names, or there is none (environment.md §11.3).
func TestSyncCopiesFilesExactly(t *testing.T) {
	_, d := strangers(t)
	d.write("work/shop/package.json", "{}")
	d.write("work/shop/src/a.js", "a")
	d.write("work/other.js", "not of the project")
	d.symlink("work/shop/link", "src/a.js")
	d.flush()
	files, known := d.s.ProjectFiles(testCtx(t), testNS, "work/shop", 0)
	if !known || len(files) != 3 {
		t.Fatalf("%v, %v", files, known)
	}
	into := t.TempDir()
	if err := d.s.CopyFiles(testCtx(t), testNS, "work/shop", into, files); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(into, "src", "a.js")); err != nil || string(b) != "a" {
		t.Errorf("%q, %v", b, err)
	}
	if to, err := os.Readlink(filepath.Join(into, "link")); err != nil || filepath.ToSlash(to) != "src/a.js" {
		t.Errorf("%q, %v", to, err)
	}
	if left, _ := os.ReadDir(into); len(left) != 3 {
		t.Errorf("the copy has %v", left)
	}
	d.write("work/shop/src/a.js", "b")
	if err := d.s.CopyFiles(testCtx(t), testNS, "work/shop", t.TempDir(), files); err == nil {
		t.Error("a file that changed was copied")
	}
	d.remove("work/shop/src/a.js")
	d.symlink("work/shop/src/a.js", filepath.Join(d.root, "work", "other.js"))
	if err := d.s.CopyFiles(testCtx(t), testNS, "work/shop", t.TempDir(), files); err == nil {
		t.Error("a link was followed")
	}
}

// A project is found by its name on this disk, as the disk compares names, and the files behind a link have other names
// (environment.md §11.3).
func TestSyncFindsAProjectAsTheDiskDoes(t *testing.T) {
	c, d := strangers(t)
	d.write("work/shop/package.json", "{}")
	d.symlink("work/link", "shop")
	d.flush()
	c.commitAs("dev_mach", "Mach", c.fileChange("work/shop/a.js", "a", contract.BaseAbsent()))
	d.apply()
	_, err := os.Stat(d.abs("Work/SHOP"))
	if got := d.strange("Work/SHOP"); slices.Equal(got, []string{"work/shop/a.js"}) != (err == nil) {
		t.Errorf("strange are %q, and the disk says %v", got, err)
	}
	for _, folder := range []string{"work/link", "work/link/src", "work/shop/a.js"} {
		if files, known := d.s.ProjectFiles(testCtx(t), testNS, folder, 0); known {
			t.Errorf("%s has %v", folder, files)
		}
	}
	if _, known := d.s.ProjectFiles(testCtx(t), testNS, "work/none", 0); !known {
		t.Error("a folder without files was not known")
	}
}

// The owner's yes puts packages in the place of a link that a server made there. They stay, and no line says any more that a
// server changed the folder (environment.md §11.3). The link stays in the index: nobody deleted it.
func TestSyncLeavesPackagesInThePlaceOfALink(t *testing.T) {
	c, d := strangers(t)
	d.write("shop/package.json", "{}")
	d.flush()
	c.commitAs("dev_mach", "Mach", contract.PutSymlink("shop/node_modules", contract.BaseAbsent(), "lib", time.Now().UnixMilli()))
	d.apply()
	if got := d.strange("shop"); !slices.Equal(got, []string{"shop/node_modules"}) {
		t.Fatalf("strange are %q", got)
	}
	d.remove("shop/node_modules")
	d.write("shop/node_modules/a/index.js", "x")
	d.flush()
	c.commitAs("dev_mach", "Mach", c.fileChange("shop/a.js", "x", contract.BaseAbsent()))
	d.apply()
	d.restart()
	d.flush()
	if got := d.strange("shop"); !slices.Equal(got, []string{"shop/a.js"}) {
		t.Errorf("strange are %q", got)
	}
	if text, _ := d.read("shop/node_modules/a/index.js"); text != "x" {
		t.Error("the packages are gone")
	}
}
