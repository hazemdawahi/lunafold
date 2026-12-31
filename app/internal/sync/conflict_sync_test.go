package sync

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// syncedPair returns two laptops that both hold files (path → content).
func syncedPair(t *testing.T, files map[string]string) (*cluster, *device, *device) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	for p, s := range files {
		a.write(p, s)
	}
	a.flush()
	b.apply()
	for p, s := range files {
		b.mustRead(p, s)
	}
	return c, a, b
}

// conflictCopy returns the single remote conflict copy of orig made by device, with its content.
func (c *cluster) conflictCopy(orig, device string) (string, string) {
	c.t.Helper()
	stem, _ := splitExt(baseOf(orig))
	prefix := joinPath(parentOf(orig), stem+" (conflict from "+device+" ")
	var found []string
	for _, p := range c.remotePaths("") {
		if strings.HasPrefix(p, prefix) {
			found = append(found, p)
		}
	}
	if len(found) != 1 {
		c.t.Fatalf("conflict copies of %s by %s: %v (remote %v)", orig, device, found, c.remotePaths(""))
	}
	e := c.mustEntry(found[0])
	if e.ConflictOf == nil || e.ConflictOf.Path != orig || e.ConflictOf.DeviceName != device {
		c.t.Fatalf("%s: conflictOf %+v", found[0], e.ConflictOf)
	}
	return found[0], c.remoteContent(found[0])
}

func TestSyncConflictOnCommit(t *testing.T) { asThePage(t, testSyncConflictOnCommit) }

func testSyncConflictOnCommit(t *testing.T, web string) {
	c, _, b := syncedPair(t, map[string]string{"doc.txt": "v0"})
	// Another writer commits between Beta's pull and Beta's commit: Beta gets 409 conflict.
	var once gosync.Once
	b.st.onCommit = func(req contract.CommitRequest) error {
		once.Do(func() { c.commitAs(web, "Web", c.fileChange("doc.txt", "web edit", contract.BaseAny())) })
		return nil
	}
	b.write("doc.txt", "beta edit")
	b.flush()
	if got := c.remoteContent("doc.txt"); got != "web edit" {
		t.Fatalf("remote doc.txt %q", got)
	}
	cp, content := c.conflictCopy("doc.txt", "Beta")
	if content != "beta edit" {
		t.Fatalf("conflict copy %q", content)
	}
	b.mustRead("doc.txt", "web edit")
	b.mustRead(cp, "beta edit")
	if st := b.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}
}

func TestSyncConflictOnApply(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"notes/plan.md": "v0"})
	a.write("notes/plan.md", "alpha edit")
	a.flush()
	b.write("notes/plan.md", "beta edit")
	b.apply()
	b.mustRead("notes/plan.md", "alpha edit")
	b.flush()
	cp, content := c.conflictCopy("notes/plan.md", "Beta")
	if content != "beta edit" || !strings.HasSuffix(cp, ").md") {
		t.Fatalf("copy %s = %q", cp, content)
	}
	a.apply()
	a.mustRead(cp, "beta edit")
	a.mustRead("notes/plan.md", "alpha edit")
}

// A flush can find another device's newer version in the hub: that one has the name then. Whoever starts a command elsewhere with
// this folder can ask which versions from here lost theirs.
func TestConflictsNamesTheVersionFromHere(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"shop/train.py": "lr = 1", "shop/eval.py": "one"})
	want := func(d *device, all ...contract.FlushConflict) {
		t.Helper()
		if got := d.s.Conflicts(testNS); !slices.Equal(got, all) {
			t.Errorf("%s: %+v, want %+v", d.name, got, all)
		}
	}
	want(a)
	var all []contract.FlushConflict
	for _, p := range []string{"shop/train.py", "shop/eval.py"} {
		b.write(p, "from Beta")
		b.flush()
		a.write(p, "from Alpha")
		a.flush()
		a.mustRead(p, "from Beta")
		copied, _ := c.conflictCopy(p, "Alpha")
		all = append([]contract.FlushConflict{{Path: p, Copy: copied}}, all...) // the newest first
		want(a, all...)
	}
	b.apply()
	want(b) // its versions have the names, and the copies are not its own
	if got := a.s.Conflicts("spc_other"); len(got) != 0 {
		t.Errorf("a space that is not here: %+v", got)
	}
}

func TestSyncDeleteAndEditRaces(t *testing.T) { asThePage(t, testSyncDeleteAndEditRaces) }

func testSyncDeleteAndEditRaces(t *testing.T, web string) {
	c, a, b := syncedPair(t, map[string]string{"keep.txt": "v0", "x.txt": "v0", "y.txt": "v0"})

	// A remote delete of a locally changed file keeps it and commits it again (state.md §8.1).
	a.remove("keep.txt")
	a.flush()
	c.noEntry("keep.txt")
	b.write("keep.txt", "beta still needs this")
	b.apply()
	b.mustRead("keep.txt", "beta still needs this")
	b.flush()
	if got := c.remoteContent("keep.txt"); got != "beta still needs this" {
		t.Fatalf("remote keep.txt %q", got)
	}
	a.apply()
	a.mustRead("keep.txt", "beta still needs this")

	// A local delete loses against a remote edit made before it was committed.
	a.write("x.txt", "alpha edit")
	a.flush()
	b.remove("x.txt")
	b.flush()
	b.mustRead("x.txt", "alpha edit")
	if got := c.remoteContent("x.txt"); got != "alpha edit" {
		t.Fatalf("remote x.txt %q", got)
	}

	// Same race on the commit itself: the delete's base fails and the file comes back.
	var once gosync.Once
	b.st.onCommit = func(req contract.CommitRequest) error {
		once.Do(func() { c.commitAs(web, "Web", c.fileChange("y.txt", "web edit", contract.BaseAny())) })
		return nil
	}
	b.remove("y.txt")
	b.flush()
	b.mustRead("y.txt", "web edit")
	if got := c.remoteContent("y.txt"); got != "web edit" {
		t.Fatalf("remote y.txt %q", got)
	}
}

func TestSyncEditDuringApply(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"doc.txt": "v0"})
	a.write("doc.txt", "alpha v1")
	a.flush()
	target := c.mustEntry("doc.txt").Chunks[0].SHA256
	var once gosync.Once
	b.st.onGetBlob = func(sha string) error {
		if sha == target {
			once.Do(func() {
				if err := os.WriteFile(b.abs("doc.txt"), []byte("edited while downloading"), 0o644); err != nil {
					t.Error(err)
				}
			})
		}
		return nil
	}
	b.apply()
	b.mustRead("doc.txt", "alpha v1")
	b.flush()
	cp, content := c.conflictCopy("doc.txt", "Beta")
	if content != "edited while downloading" {
		t.Fatalf("copy %q", content)
	}
	b.mustRead(cp, "edited while downloading")
	for _, n := range b.names("") {
		if strings.HasPrefix(n, tmpPrefix) {
			t.Fatalf("temp file left: %s", n)
		}
	}
}

func TestSyncFeedExpiredRelists(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"f1.txt": "1", "f2.txt": "2", "f3.txt": "3", "d/f4.txt": "4"})
	a.remove("f1.txt")
	a.remove("d")
	a.write("f2.txt", "2 changed")
	a.write("new/f6.txt", "6")
	head := a.flush()
	b.write("f3.txt", "3 local edit")
	b.write("local-only.txt", "not yet synced")
	b.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "the feed is older than the retained log").
		WithDetails(map[string]any{"oldestSeq": head}))
	if got := b.apply(); got != head {
		t.Fatalf("applied %d, want %d", got, head)
	}
	if b.exists("f1.txt") || b.exists("d") {
		t.Fatal("deletes missed by the relist")
	}
	b.mustRead("f2.txt", "2 changed")
	b.mustRead("new/f6.txt", "6")
	b.mustRead("f3.txt", "3 local edit")
	b.mustRead("local-only.txt", "not yet synced")
	b.flush()
	if c.remoteContent("f3.txt") != "3 local edit" || c.remoteContent("local-only.txt") != "not yet synced" {
		t.Fatal("local changes lost by the relist")
	}
}

func TestSyncLeaseLostEdits(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"proj/a.txt": "v0", "proj/b.txt": "v0", "other/c.txt": "v0"})
	// The session's lease moved from Alpha to Beta. Space commits carry no session epoch, so the
	// store does not fence Alpha's late writes: the syncer does (state.md §8.2).
	c.base.SetSessionLease("6f1c2a9e-7d3b-4c2b-8f00-5a6b7c8d9e0f", 2, b.id, a.id, a.id)
	lastAck := time.Now().Add(-time.Second)
	// The new holder (Beta) writes after the lease moved.
	b.write("proj/a.txt", "new holder")
	b.flush()
	// Alpha's edits: one before the last acknowledged renew, the rest after.
	a.write("proj/b.txt", "edited before the loss")
	a.setMtime("proj/b.txt", lastAck.Add(-time.Minute))
	a.write("proj/a.txt", "edited after the loss")
	a.write("proj/new.txt", "created after the loss")
	a.write("other/c.txt", "outside the session folder")
	a.lost("proj", lastAck, time.Now())
	a.flush()

	if got := c.remoteContent("proj/a.txt"); got != "new holder" {
		t.Fatalf("remote proj/a.txt %q", got)
	}
	a.mustRead("proj/a.txt", "new holder")
	if _, content := c.conflictCopy("proj/a.txt", "Alpha"); content != "edited after the loss" {
		t.Fatalf("copy %q", content)
	}
	c.noEntry("proj/new.txt")
	if _, content := c.conflictCopy("proj/new.txt", "Alpha"); content != "created after the loss" {
		t.Fatalf("copy %q", content)
	}
	if c.remoteContent("proj/b.txt") != "edited before the loss" || c.remoteContent("other/c.txt") != "outside the session folder" {
		t.Fatal("edits outside the lost lease were not committed normally")
	}
	w := a.warnings(contract.WarnLeaseLostEdits)
	if len(w) != 1 {
		t.Fatalf("warnings %+v", a.report().Warnings)
	}
	if paths, _ := w[0].Details["paths"].([]string); strings.Join(paths, ",") != "proj/a.txt,proj/new.txt" {
		t.Fatalf("warning paths %v", w[0].Details["paths"])
	}
}

// No other device had the session since its lease was lost (state.md §8.2, D-450): its edits wait until that is known,
// then they are ordinary commits at their paths.
func TestSyncKeptSessionCommitsItsEdits(t *testing.T) {
	c, a, _ := syncedPair(t, map[string]string{"proj/a.txt": "v0", "proj/gone.txt": "v0"})
	a.s.OnLeaseLost(contract.LostLease{SessionID: "s1", Epoch: 3, SpaceID: testNS, Cwd: "proj", LastAck: time.Now().Add(-time.Second), Until: time.Now()})
	a.write("proj/a.txt", "the reply wrote on")
	a.write("proj/new.txt", "the owner's own, offline")
	a.remove("proj/gone.txt")
	_ = a.s.Rescan(testCtx(t), testNS) // its commit waits
	c.noEntry("proj/new.txt")
	if got := c.remoteContent("proj/a.txt"); got != "v0" {
		t.Fatalf("remote proj/a.txt %q before the loss was settled", got)
	}

	a.s.SettleLoss("s1", 3, true)
	a.flush()
	if a, n := c.remoteContent("proj/a.txt"), c.remoteContent("proj/new.txt"); a != "the reply wrote on" || n != "the owner's own, offline" {
		t.Fatalf("remote proj/a.txt %q, proj/new.txt %q", a, n)
	}
	c.noEntry("proj/gone.txt")
	if p := c.remotePaths("proj/"); strings.Contains(strings.Join(p, "\n"), "(conflict from") || len(a.report().Warnings) != 0 {
		t.Fatalf("remote %v, warnings %+v; want no conflict copy", p, a.report().Warnings)
	}
}

func TestSyncSymlinkEscapeAttempts(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"docs/readme.md": "hi"})
	outside := t.TempDir()
	// Beta's user replaces docs/ by a symlink to a folder outside the space, then a remote file
	// lands in docs/ before Beta scans: the write must not follow the link (state.md §5.4).
	b.remove("docs")
	b.symlink("docs", outside)
	a.write("docs/evil.txt", "must not leave the space")
	a.flush()
	b.apply()
	if _, err := os.Stat(outside + "/evil.txt"); err == nil {
		t.Fatal("a remote file was written through a symlinked directory")
	}
	w := b.warnings(contract.WarnUnsafePath)
	if len(w) == 0 || w[0].Details["path"] != "docs/evil.txt" {
		t.Fatalf("warnings %+v", b.report().Warnings)
	}
	// Symlinks themselves sync as links; their targets are never followed or rewritten.
	a.symlink("escape", "../../../../etc")
	a.flush()
	b.apply()
	if target, err := os.Readlink(b.abs("escape")); err != nil || filepath.ToSlash(target) != "../../../../etc" {
		t.Fatalf("symlink %q %v", target, err)
	}
	if e := c.mustEntry("escape"); e.Kind != contract.EntrySymlink {
		t.Fatalf("entry %+v", e)
	}
}
