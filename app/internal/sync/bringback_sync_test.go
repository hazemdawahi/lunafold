package sync

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/data/inuse"
)

// An older version comes back on a computer (files-api.md §8.11), with the sync of that computer running beside it.

func (d *device) past() Past {
	return Past{Book: d.s.deps.Book, StateDir: d.s.deps.StateDir, Storage: d.st, NS: testNS, Root: d.root, DeviceName: d.name, Now: time.Now}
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
	kept, same, err := d.past().File(testCtx(t), one.Entry.Path, *one.Entry, one.Seq, two.Entry)
	if err != nil || (kept != "") != hasBook(t) || same {
		t.Fatalf("kept %q, same %v, %v", kept, same, err)
	}
	if kept != "" { // the hub alone says that it has it
		if text, err := os.ReadFile(kept); err != nil || string(text) != "two, longer" || !strings.HasPrefix(kept, filepath.Join(filepath.Dir(d.stateDir), "kept", "files")) {
			t.Fatalf("%s has %q, %v", kept, text, err)
		}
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
	if kept, same, err := d.past().File(testCtx(t), one.Entry.Path, *one.Entry, one.Seq, v[2].Entry); !same || kept != "" || err != nil {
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
	kept, _, err := d.past().File(testCtx(t), one.Entry.Path, *one.Entry, one.Seq, two.Entry)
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
	kept, _, err = d.past().File(testCtx(t), one.Entry.Path, *one.Entry, one.Seq, v[len(v)-1].Entry)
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
	if _, _, err := d.past().File(testCtx(t), one.Entry.Path, *one.Entry, one.Seq, two.Entry); err != nil || !saved {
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
	if _, _, err := d.past().File(testCtx(t), v.Entry.Path, *v.Entry, v.Seq, nil); err != nil {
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
			kept, _, err := d.past().File(testCtx(t), one.Entry.Path, *one.Entry, one.Seq, two.Entry)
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
	if _, _, err := d.past().File(testCtx(t), v.Entry.Path, *v.Entry, v.Seq, nil); !contract.IsCode(err, contract.CodeParentNotDir) {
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
		if _, _, err := d.past().File(testCtx(t), v.Entry.Path, *v.Entry, v.Seq, v.Entry); !contract.IsCode(err, contract.CodeLocked) {
			t.Fatalf("with %s here: %v", part, err)
		}
		d.mustRead(part, text)
		if n := d.names(""); len(n) != 1 {
			t.Fatalf("with %s here: %q", part, n)
		}
		d.remove(part)
	}
	if _, _, err := d.past().File(testCtx(t), v.Entry.Path, *v.Entry, v.Seq, v.Entry); err != nil {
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

// A program closed its database: its rows went into app.db, and the -wal was deleted. Then the database changed again.
func TestAnOldWalNeverLiesBesideItsDatabase(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.stop()
	c.commitAs("dev_pc", "PC", c.fileChange("demo/app.db", dbHeader+"one", nil), c.fileChange("demo/app.db-wal", "rows", nil), c.fileChange("demo/notes", "text", nil))
	c.commitAs("dev_pc", "PC", c.fileChange("demo/app.db", dbHeader+"one and rows", contract.BaseAny()), contract.Change{Op: contract.OpDelete, Path: "demo/app.db-wal"})
	c.commitAs("dev_pc", "PC", c.fileChange("demo/notes-wal", "a text of a person", nil))
	d.write("demo/app.db", dbHeader+"one and rows, and one that is not sent")
	d.write("demo/notes", "text")
	wal := c.at("demo/app.db-wal")[0]
	if _, _, err := d.past().File(testCtx(t), "demo/app.db-wal", *wal.Entry, wal.Seq, nil); !contract.IsCode(err, contract.CodeLocked) || d.exists("demo/app.db-wal") {
		t.Fatalf("%v, names %q", err, d.names("demo"))
	}
	if !d.past().RowsHere("demo/app.db-wal") || d.past().RowsHere("demo/notes-wal") || d.past().RowsHere("demo/app.db") {
		t.Error("the -wal of a database that is here, and only that, has its rows")
	}
	text := c.at("demo/notes-wal")[0] // only its name is that of a -wal
	if _, _, err := d.past().File(testCtx(t), "demo/notes-wal", *text.Entry, text.Seq, nil); err != nil {
		t.Fatal(err)
	}
	d.mustRead("demo/notes-wal", "a text of a person")

	// The whole folder went, a few minutes after the -wal.
	all := true
	c.commitAs("dev_pc", "PC", contract.Change{Op: contract.OpDelete, Path: "demo", Recursive: &all})
	d.remove("demo")
	left, err := d.past().Folder(testCtx(t), c.deleted("demo"))
	if err != nil || len(left) != 1 || left[0].Path != "demo/app.db-wal" || !contract.IsCode(left[0].Err, contract.CodeLocked) {
		t.Fatalf("left %+v, %v", left, err)
	}
	d.mustRead("demo/app.db", dbHeader+"one and rows")
	if d.exists("demo/app.db-wal") {
		t.Fatal("the old rows lie beside the newer database")
	}
}

func TestTheSameDatabaseWithOtherRowsIsNotTheSame(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.stop()
	c.commitAs("dev_pc", "PC", c.fileChange("app.db", dbHeader+"one", nil), c.fileChange("app.db-wal", "rows of monday", nil))
	d.write("app.db", dbHeader+"one")
	d.write("app.db-wal", "rows of friday")
	v := c.at("app.db")[0]
	if _, same, err := d.past().File(testCtx(t), "app.db", *v.Entry, v.Seq, v.Entry); same || !contract.IsCode(err, contract.CodeLocked) {
		t.Fatalf("same %v, %v", same, err)
	}
	d.mustRead("app.db-wal", "rows of friday")
}

// otherFile is a router that answers with the entry of another path.
type otherFile struct {
	contract.Storage
	path string
}

func (o otherFile) EntryAt(ctx context.Context, ns, _ string, seq int64) (contract.Entry, error) {
	return o.Storage.EntryAt(ctx, ns, o.path, seq)
}

func TestOnlyTheFileThatWasAskedForIsWritten(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.stop()
	c.commitAs("dev_pc", "PC", c.fileChange("a.txt", "one", nil), c.fileChange("build.sh", "one", nil), c.fileChange("x", "MARKER", nil))
	d.write("build.sh", "mine")
	a, b, x := c.at("a.txt")[0], c.at("build.sh")[0], c.at("x")[0]
	if _, _, err := d.past().File(testCtx(t), "a.txt", *b.Entry, b.Seq, b.Entry); !contract.IsCode(err, contract.CodeForbidden) {
		t.Errorf("the entry of another file: %v", err)
	}
	p := d.past()
	p.Storage = otherFile{d.st, "build.sh"} // the same content, so only the path tells
	if _, _, err := p.File(testCtx(t), "a.txt", *a.Entry, a.Seq, nil); !contract.IsCode(err, contract.CodeDigestMismatch) {
		t.Errorf("the chunks of another file: %v", err)
	}
	for _, at := range []string{"demo/.env", "demo/.git/hooks/pre-commit"} {
		en := *x.Entry
		en.Path = at
		if _, _, err := d.past().File(testCtx(t), at, en, x.Seq, nil); !contract.IsCode(err, contract.CodeForbidden) {
			t.Errorf("%s, which never syncs: %v", at, err)
		}
		p.Storage = otherFile{d.st, "x"}
		if left, err := p.Folder(testCtx(t), []PastItem{{en, x.Seq}}); err != nil || len(left) != 1 || !contract.IsCode(left[0].Err, contract.CodeForbidden) {
			t.Errorf("%s in a folder: %+v, %v", at, left, err)
		}
	}
	if n := d.names(""); !slices.Equal(n, []string{"build.sh"}) {
		t.Errorf("names %q", n)
	}
	d.mustRead("build.sh", "mine")
}

func TestTwoSpellingsOfOneNameBothComeBack(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.stop()
	all := true
	c.commitAs("dev_pc", "PC", c.fileChange("demo/Readme.md", "the older text", nil), c.fileChange("demo/.git/refs/heads/Fix", "older", nil))
	c.commitAs("dev_pc", "PC", contract.Change{Op: contract.OpDelete, Path: "demo/Readme.md"}, contract.Change{Op: contract.OpDelete, Path: "demo/.git/refs/heads/Fix"})
	c.commitAs("dev_pc", "PC", c.fileChange("demo/README.md", "the newest text", nil), c.fileChange("demo/.git/refs/heads/fix", "newest", nil))
	c.commitAs("dev_pc", "PC", contract.Change{Op: contract.OpDelete, Path: "demo", Recursive: &all})
	d.write("Probe", "")
	folds := d.exists("pROBE")
	for range 10 {
		left, err := d.past().Folder(testCtx(t), c.deleted("demo"))
		if err != nil {
			t.Fatal(err)
		}
		d.mustRead("demo/README.md", "the newest text")
		d.mustRead("demo/.git/refs/heads/fix", "newest")
		if !folds {
			if len(left) != 0 {
				t.Fatalf("this disk has both, left %+v", left)
			}
			d.mustRead("demo/Readme.md", "the older text")
		} else {
			i := slices.IndexFunc(left, func(l PastLeft) bool {
				return l.Path == "demo/Readme.md" && strings.HasPrefix(l.As, "demo/Readme (conflict from Mac ")
			})
			if i < 0 || len(left) != 2 || !slices.ContainsFunc(left, func(l PastLeft) bool { return l.Path == "demo/.git/refs/heads/Fix" && l.There }) {
				t.Fatalf("left %+v", left)
			}
			d.mustRead(left[i].As, "the older text")
			if n := d.names("demo/.git/refs/heads"); len(n) != 1 {
				t.Fatalf("a copy among the branches of git: %q", n)
			}
		}
		d.remove("demo")
	}
}

// A file and a folder had one name, one after the other: what cannot have its place is named, and the rest comes.
func TestAFileAndAFolderOfOneName(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.stop()
	all := true
	c.commitAs("dev_pc", "PC", c.fileChange("demo/x/in.txt", "in the folder", nil), c.fileChange("demo/a.txt", "one", nil))
	c.commitAs("dev_pc", "PC", contract.Change{Op: contract.OpDelete, Path: "demo/x", Recursive: &all})
	c.commitAs("dev_pc", "PC", c.fileChange("demo/x", "a file now", nil))
	c.commitAs("dev_pc", "PC", contract.Change{Op: contract.OpDelete, Path: "demo", Recursive: &all})
	for range 10 {
		left, err := d.past().Folder(testCtx(t), c.deleted("demo"))
		if err != nil || len(left) != 1 {
			t.Fatalf("left %+v, %v", left, err)
		}
		d.mustRead("demo/a.txt", "one")
		if left[0].As != "" {
			d.mustRead(left[0].As, "a file now")
			d.mustRead("demo/x/in.txt", "in the folder")
		} else {
			d.mustRead("demo/x", "a file now")
		}
		d.remove("demo")
	}
}

func TestASaveWhileTheFileIsComparedStays(t *testing.T) {
	for _, swaps := range []bool{true, false} { // exFAT, some shares and every Windows PC have no swap
		t.Run(fmt.Sprint("swaps=", swaps), func(t *testing.T) {
			_, d, one, two := twoVersions(t)
			d.stop()
			oldOpen, oldSwap := openEntry, swapEntry
			t.Cleanup(func() { openEntry, swapEntry = oldOpen, oldSwap })
			if !swaps {
				swapEntry = func(dirHandle, string, string) error { return syscall.ENOTSUP }
			}
			saved := false
			openEntry = func(fd dirHandle, name, rel string) (*os.File, localStat, error) {
				f, st, err := oldOpen(fd, name, rel)
				if rel == "a.txt" && !saved { // an editor saves while its last text is read here
					saved = true
					d.write("a.txt.new", "saved right now")
					if err := os.Rename(d.abs("a.txt.new"), d.abs("a.txt")); err != nil && runtime.GOOS != "windows" {
						t.Error(err)
					}
				}
				return f, st, err
			}
			_, _, err := d.past().File(testCtx(t), "a.txt", *one.Entry, one.Seq, two.Entry)
			openEntry, swapEntry = oldOpen, oldSwap
			if !saved || runtime.GOOS == "windows" && d.exists("a.txt.new") {
				t.Skip("this system lets nobody save while the file is read")
			}
			if !contract.IsCode(err, contract.CodeConflict) {
				t.Errorf("%v", err)
			}
			d.mustRead("a.txt", "saved right now")
		})
	}
}

func TestAFileThatAProgramWritesInStays(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Windows PC refuses the write itself")
	}
	_, d, one, two := twoVersions(t)
	d.stop()
	p := d.past()
	p.InUse = inuse.Look(-1, -1)
	if _, err := p.InUse(testCtx(t), d.root); contract.IsCode(err, contract.CodeNotSupported) {
		t.Skip(err)
	}
	for how, writes := range map[string]bool{"<": false, "<>": true, ">>": true} {
		cmd := exec.Command("/bin/sh", "-c", `exec 3`+how+`"$0"; echo open; read x; if [ -n "$1" ]; then echo more >&3; fi`, d.abs("a.txt"), map[bool]string{true: "w"}[writes])
		in, _ := cmd.StdinPipe()
		out, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if line, err := bufio.NewReader(out).ReadString('\n'); err != nil {
			t.Fatal(line, err)
		}
		_, _, err := p.File(testCtx(t), "a.txt", *one.Entry, one.Seq, two.Entry)
		_ = in.Close()
		if werr := cmd.Wait(); werr != nil {
			t.Error(werr)
		}
		if writes != contract.IsCode(err, contract.CodeLocked) || !writes && err != nil {
			t.Errorf("open with %s: %v", how, err)
		}
		b, _ := os.ReadFile(d.abs("a.txt"))
		if writes && !strings.Contains(string(b), "more") {
			t.Errorf("open with %s: what the program wrote after that is not in the file: %q", how, b)
		}
		d.write("a.txt", "two, longer")
	}
	p.InUse = func(context.Context, string) ([]contract.DataOpen, error) { return nil, errors.New("nobody can say") }
	if _, _, err := p.File(testCtx(t), "a.txt", *one.Entry, one.Seq, two.Entry); !contract.IsCode(err, contract.CodeLocked) {
		t.Error(err)
	}
	d.mustRead("a.txt", "two, longer")
}

func TestWhatAKilledRestoreLeftGoes(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.write("a.txt", "x")
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	dead, runs := fmt.Sprint(stagePrefix, cmd.Process.Pid, "-0123456789abcdef"), fmt.Sprint(stagePrefix, os.Getpid(), "-0123456789abcdef")
	other := stagePrefix + "0123456789abcdef"
	for _, n := range []string{dead, runs, other} {
		d.write(n+"/demo/a.txt", "a copy")
	}
	d.rescan()
	d.flush()
	if d.exists(dead) || !d.exists(runs+"/demo/a.txt") || !d.exists(other) {
		t.Errorf("names %q: the first of %q has to go, and only that", d.names(""), []string{dead, runs, other})
	}
	d.mustRead("a.txt", "x")
}
