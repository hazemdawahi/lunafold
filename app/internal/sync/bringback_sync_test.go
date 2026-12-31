package sync

import (
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// An older version comes back on a computer (files-api.md §8.11), with the sync of that computer running beside it.

func (d *device) past() Past {
	return Past{Storage: d.st, NS: testNS, Root: d.root, DeviceName: d.name, Now: time.Now}
}

// at are the versions of p that have content, the oldest first.
func (c *cluster) at(p string) (list []contract.HistoryVersion) {
	c.t.Helper()
	page, err := c.base.History(testCtx(c.t), testNS, contract.HistoryOptions{Path: p})
	if err != nil {
		c.t.Fatal(err)
	}
	for _, v := range slices.Backward(page.Versions) {
		if v.Entry != nil {
			list = append(list, v)
		}
	}
	return list
}

// deleted are the paths below prefix that were deleted, as a restore takes them.
func (c *cluster) deleted(prefix string) (items []PastItem) {
	c.t.Helper()
	page, err := c.base.Deleted(testCtx(c.t), testNS, contract.DeletedOptions{Prefix: prefix})
	if err != nil {
		c.t.Fatal(err)
	}
	for _, it := range page.Items {
		items = append(items, PastItem{Entry: it.LastEntry, Seq: it.DeletedSeq - 1})
	}
	return items
}

// twoVersions is a computer with a.txt, which had the text "one" before it had "two".
func twoVersions(t *testing.T) (c *cluster, d *device, one, two contract.HistoryVersion) {
	c = newCluster(t)
	d = c.device("Mac", contract.DeviceLaptop)
	d.write("a.txt", "one")
	d.flush()
	d.write("a.txt", "two, longer")
	d.flush()
	v := c.at("a.txt")
	if len(v) != 2 {
		t.Fatalf("versions: %+v", v)
	}
	return c, d, v[0], v[1]
}

func TestAnOlderVersionComesBackAsAChangeOfThisComputer(t *testing.T) {
	c, d, one, two := twoVersions(t)
	other := c.device("PC", contract.DeviceLaptop)
	kept, same, err := d.past().File(testCtx(t), *one.Entry, one.Seq, two.Entry)
	if err != nil || kept != "" || same {
		t.Fatalf("kept %q, same %v, %v", kept, same, err)
	}
	d.mustRead("a.txt", "one")
	d.noneLeft("")
	d.flush()
	other.apply()
	other.mustRead("a.txt", "one")
	v := c.at("a.txt")
	if len(v) != 3 || v[1].Entry.ContentID != two.Entry.ContentID || v[2].DeviceID != d.id {
		t.Fatalf("what was there has to stay in the history, and the new version is this computer's: %+v", v)
	}
	if kept, same, err := d.past().File(testCtx(t), *one.Entry, one.Seq, v[2].Entry); !same || kept != "" || err != nil {
		t.Fatalf("again: kept %q, same %v, %v", kept, same, err)
	}
}

func TestWhatTheHubDoesNotHaveIsKeptBeside(t *testing.T) {
	c, d, one, two := twoVersions(t)
	if err := os.WriteFile(d.abs("b.txt"), nil, 0o644); err != nil { // so the sync is not in the way of the next line
		t.Fatal(err)
	}
	d.stop()
	d.write("a.txt", "not sent yet")
	kept, _, err := d.past().File(testCtx(t), *one.Entry, one.Seq, two.Entry)
	if err != nil || !strings.HasPrefix(kept, "a (conflict from Mac ") {
		t.Fatalf("kept %q, %v", kept, err)
	}
	d.mustRead("a.txt", "one")
	d.mustRead(kept, "not sent yet")
	d.restart()
	d.flush()
	if got := c.remoteContent(kept); got != "not sent yet" {
		t.Fatalf("the copy at the hub: %q", got)
	}
	// An older version counts as not there: it can be pruned tomorrow.
	d.stop()
	d.write("a.txt", "two, longer")
	v := c.at("a.txt")
	kept, _, err = d.past().File(testCtx(t), *one.Entry, one.Seq, v[len(v)-1].Entry)
	if err != nil || !strings.HasPrefix(kept, "a (conflict from Mac ") {
		t.Fatalf("an older version lies there: kept %q, %v", kept, err)
	}
	d.mustRead("a.txt", "one")
	d.mustRead(kept, "two, longer")
}

func TestASaveOfTheMomentOfTheWriteStays(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no swap (state.md §5.4)")
	}
	_, d, one, two := twoVersions(t)
	old := swapEntry
	t.Cleanup(func() { swapEntry = old })
	d.stop()
	saved := false
	swapEntry = func(fd dirHandle, a, b string) error {
		if !saved {
			saved = true
			d.write("a.txt", "saved right now")
		}
		return old(fd, a, b)
	}
	if _, _, err := d.past().File(testCtx(t), *one.Entry, one.Seq, two.Entry); err != nil || !saved {
		t.Fatalf("saved %v, %v", saved, err)
	}
	swapEntry = old
	d.mustRead("a.txt", "one")
	d.restart()
	d.rescan()
	copies := d.conflictCopies("", "a.txt")
	if len(copies) != 1 {
		t.Fatalf("names: %q", d.names(""))
	}
	d.mustRead(copies[0], "saved right now")
}

func TestADeletedFileComesBack(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.write("other.txt", "a folder that is suddenly empty would pause")
	d.write("dir/run.sh", "echo hi")
	if err := os.Chmod(d.abs("dir/run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	was := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	d.setMtime("dir/run.sh", was)
	d.flush()
	v := c.at("dir/run.sh")[0]
	d.remove("dir")
	d.flush()
	c.noEntry("dir/run.sh")
	if _, _, err := d.past().File(testCtx(t), *v.Entry, v.Seq, nil); err != nil {
		t.Fatal(err)
	}
	d.mustRead("dir/run.sh", "echo hi")
	st, err := os.Stat(d.abs("dir/run.sh"))
	if err != nil || !st.ModTime().Equal(was) || runtime.GOOS != "windows" && st.Mode().Perm() != 0o755 {
		t.Fatalf("%v %v, %v", st.ModTime(), st.Mode(), err)
	}
	d.flush()
	if got := c.remoteContent("dir/run.sh"); got != "echo hi" {
		t.Fatal(got)
	}
}

func TestAVersionThatCannotComeChangesNothing(t *testing.T) {
	cases := map[string]struct {
		code contract.ErrorCode
		do   func(d *device, one *contract.HistoryVersion)
	}{
		"its content is gone": {contract.CodeNotFound, func(d *device, one *contract.HistoryVersion) {
			d.c.base.DropBlob(digestBytes([]byte("one")).Chunks[0].SHA256)
		}},
		"it is another content than the list showed": {contract.CodeDigestMismatch, func(d *device, one *contract.HistoryVersion) {
			en := *one.Entry
			en.ContentID = strings.Repeat("0", 64)
			one.Entry = &en
		}},
		"no room": {contract.CodeInsufficientStorage, func(d *device, one *contract.HistoryVersion) {
			d.st.onGetBlob = func(string) error { return syscall.ENOSPC }
		}},
		"a folder has the name": {contract.CodeConflict, func(d *device, one *contract.HistoryVersion) {
			d.remove("a.txt")
			d.write("a.txt/in", "mine")
		}},
		"a program has it open": {contract.CodeLocked, func(d *device, one *contract.HistoryVersion) {
			old := openEntry
			openEntry = func(dirHandle, string, string) (*os.File, localStat, error) { return nil, localStat{}, errInUse }
			d.t.Cleanup(func() { openEntry = old })
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, d, one, two := twoVersions(t)
			d.stop()
			d.write("a.txt", "mine alone")
			d.t = t
			tc.do(d, &one)
			kept, _, err := d.past().File(testCtx(t), *one.Entry, one.Seq, two.Entry)
			if !contract.IsCode(err, tc.code) {
				t.Fatalf("want %s, got %v", tc.code, err)
			}
			if d.exists("a.txt/in") {
				d.mustRead("a.txt/in", "mine")
			} else {
				d.mustRead("a.txt", "mine alone")
			}
			if kept != "" || len(d.names("")) != 1 {
				t.Fatalf("kept %q, names %q", kept, d.names(""))
			}
		})
	}
}

func TestAParentThatIsAFileStays(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.write("other.txt", "a folder that is suddenly empty would pause")
	d.write("dir/a.txt", "one")
	d.flush()
	v := c.at("dir/a.txt")[0]
	d.remove("dir")
	d.flush()
	d.stop()
	d.write("dir", "a file")
	if _, _, err := d.past().File(testCtx(t), *v.Entry, v.Seq, nil); !contract.IsCode(err, contract.CodeParentNotDir) {
		t.Fatal(err)
	}
	d.mustRead("dir", "a file")
}

func TestARefusedNameOfAWindowsPC(t *testing.T) {
	l := &localFS{windows: true}
	if err := l.refused("logs/12:30.txt"); !contract.IsCode(err, contract.CodeInvalidPath) {
		t.Fatal(err)
	}
	if err := l.refused("logs/1230.txt"); err != nil {
		t.Fatal(err)
	}
}

func TestADatabaseComesBackWithItsWal(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	c.commitAs("dev_pc", "PC", c.fileChange("app.db", dbHeader+"one", nil), c.fileChange("app.db-wal", "rows", nil))
	v := c.at("app.db")[0]
	d.stop()
	for _, p := range []string{"app.db", "app.db-wal"} {
		if err := os.RemoveAll(d.abs(p)); err != nil {
			t.Fatal(err)
		}
	}
	// A part of it lies here: with another version of the other part it would be a broken database.
	for part, text := range map[string]string{"app.db": "mine", "app.db-wal": "my rows", "app.db-journal": "a change"} {
		d.write(part, text)
		if _, _, err := d.past().File(testCtx(t), *v.Entry, v.Seq, v.Entry); !contract.IsCode(err, contract.CodeLocked) {
			t.Fatalf("with %s here: %v", part, err)
		}
		d.mustRead(part, text)
		if n := d.names(""); len(n) != 1 {
			t.Fatalf("with %s here: %q", part, n)
		}
		d.remove(part)
	}
	if _, _, err := d.past().File(testCtx(t), *v.Entry, v.Seq, v.Entry); err != nil {
		t.Fatal(err)
	}
	d.mustRead("app.db", dbHeader+"one")
	d.mustRead("app.db-wal", "rows")
	// The same in a folder: the -wal that came with one version never lies beside another one.
	d.remove("app.db-wal")
	d.write("app.db", "mine")
	wal := c.at("app.db-wal")[0]
	left, err := d.past().Folder(testCtx(t), []PastItem{{*v.Entry, v.Seq}, {*wal.Entry, wal.Seq}})
	if err != nil || len(left) != 2 || d.exists("app.db-wal") {
		t.Fatalf("left %+v, %v, names %q", left, err, d.names(""))
	}
	d.mustRead("app.db", "mine")
}

// noneLeft: no temporary file or folder of ours is in the folder rel.
func (d *device) noneLeft(rel string) {
	d.t.Helper()
	if n := d.names(rel); slices.ContainsFunc(n, IsTemp) {
		d.t.Errorf("%q: %q", rel, n)
	}
}

// project makes a repository with one commit and sends it. It returns its files.
func project(t *testing.T, d *device) map[string]string {
	t.Helper()
	files := map[string]string{"demo/main.go": "package main\n", "demo/doc/a.md": "a"}
	for p, text := range files {
		d.write(p, text)
	}
	d.write("other.txt", "a folder that is suddenly empty would pause")
	d.mkdir("demo/empty")
	d.gitIn("demo", "init", "-q", "-b", "main")
	d.gitIn("demo", "add", ".")
	d.gitIn("demo", "commit", "-q", "-m", "first")
	files["demo/.git/refs/heads/main"] = d.gitIn("demo", "rev-parse", "HEAD") + "\n"
	d.flush()
	return files
}

func TestADeletedProjectComesBackWhole(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	other := c.device("PC", contract.DeviceLaptop)
	files := project(t, other)
	d.apply()
	d.write("demo/.git/hooks/pre-commit", "#!/bin/sh\n") // never syncs, so it stays when another computer deletes the project
	d.flush()
	other.remove("demo")
	other.flush()
	d.apply()
	if d.exists("demo/.git/HEAD") || d.exists("demo/main.go") {
		t.Fatal("the delete did not come")
	}
	left, err := d.past().Folder(testCtx(t), c.deleted("demo"))
	if err != nil || len(left) != 0 {
		t.Fatalf("left %+v, %v", left, err)
	}
	d.noneLeft("")
	d.noneLeft("demo")
	d.mustRead("demo/.git/hooks/pre-commit", "#!/bin/sh\n")
	d.flush()
	other.apply()
	for p, text := range files {
		d.mustRead(p, text)
		other.mustRead(p, text)
	}
	if !d.exists("demo/empty") || !other.exists("demo/empty") {
		t.Fatal("the empty folder is missing")
	}
	for _, on := range []*device{d, other} {
		on.gitIn("demo", "fsck", "--strict")
		if got := on.gitIn("demo", "log", "--format=%s") + on.gitIn("demo", "status", "--porcelain"); got != "first" {
			t.Fatalf("%s: %q", on.name, got)
		}
	}
}

func TestAFolderNeverTakesThePlaceOfWhatIsThere(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	project(t, d)
	d.remove("demo")
	d.flush()
	items := c.deleted("demo")
	d.stop()
	d.write("demo/main.go", "mine")
	d.write("demo/.git/HEAD", "ref: refs/heads/new\n")
	d.write("demo/doc", "a file now")
	left, err := d.past().Folder(testCtx(t), items)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, l := range left {
		if paths = append(paths, l.Path); !l.There {
			t.Errorf("%+v", l)
		}
	}
	slices.Sort(paths)
	if want := []string{"demo/.git", "demo/doc", "demo/main.go"}; !slices.Equal(paths, want) {
		t.Fatalf("left %q, want %q", paths, want)
	}
	d.mustRead("demo/main.go", "mine")
	d.mustRead("demo/.git/HEAD", "ref: refs/heads/new\n")
	d.mustRead("demo/doc", "a file now")
	if n := d.names("demo/.git"); len(n) != 1 || !d.exists("demo/empty") {
		t.Fatalf(".git: %q", n)
	}
	d.noneLeft("")
}

func TestAFolderComesWholeOrNotAtAll(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	project(t, d)
	d.remove("demo")
	d.flush()
	items := c.deleted("demo")
	d.stop()
	away := contract.NewError(contract.CodeUnavailable, "away")
	d.st.onGetBlob = func(sha string) error {
		if sha == digestBytes([]byte("a")).Chunks[0].SHA256 {
			return away
		}
		return nil
	}
	if _, err := d.past().Folder(testCtx(t), items); !errors.Is(err, away) {
		t.Fatal(err)
	}
	if n := d.names(""); len(n) != 1 || !d.exists("other.txt") {
		t.Fatalf("names: %q", n)
	}
	// One content is gone for good: that file is named, and the others come.
	d.st.onGetBlob = nil
	c.base.DropBlob(digestBytes([]byte("a")).Chunks[0].SHA256)
	left, err := d.past().Folder(testCtx(t), items)
	if err != nil || len(left) != 1 || left[0].Path != "demo/doc/a.md" || left[0].There {
		t.Fatalf("left %+v, %v", left, err)
	}
	d.mustRead("demo/main.go", "package main\n")
}

func TestTheDisksSpellingOfAName(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.write("Docs/README.md", "x")
	folds := d.exists("docs/readme.md")
	for asked, want := range map[string]string{"Docs/README.md": "Docs/README.md", "docs/readme.md": "Docs/README.md", "docs/gone.md": "Docs/gone.md", "no/where": "no/where", "": ""} {
		if !folds {
			want = asked
		}
		if got, err := d.past().Held(asked); err != nil || got != want {
			t.Errorf("%q is %q here, want %q (%v)", asked, got, want, err)
		}
	}
}
