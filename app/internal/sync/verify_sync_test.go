package sync

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Edge cases added by the verification of A1's work (docs/build/A1.md "Verification").

// The client guard uses the router's threshold: trackedFiles counts every file and symlink entry
// of the namespace, .git included (state.md §1, §9). Only the deletes leave .git out.
func TestVerifyGuardThresholdCountsGitFiles(t *testing.T) {
	files := bulkFiles("bulk", 60)
	for i := 0; i < 200; i++ {
		files[objectPath(objectID(fmt.Sprint("object ", i)))] = "zlib"
	}
	c, a, _ := syncedPair(t, files)
	// 55 deletes: above massDeleteMinFiles, below ceil(30% of 261 tracked) = 79.
	for i := 0; i < 55; i++ {
		a.remove(fmt.Sprintf("bulk/f%02d.txt", i))
	}
	a.flush()
	if gs := c.base.Guards(); len(gs) != 0 {
		t.Fatalf("guards %+v; the threshold must count the .git entries", gs)
	}
	c.noEntry("bulk/f00.txt")
	for _, r := range a.st.requests() {
		if r.Options == nil {
			continue
		}
		if _, ok := r.Options.ClientGuard.Get(); ok {
			t.Fatalf("a commit carried clientGuard: %+v", r.Options)
		}
	}
}

// A deleted directory whose subtree exceeds commitMaxAffectedEntries is never sent as one recursive
// delete (the router refuses it with 413 too_large, state.md §4.2 step 7), and no commit the
// planner builds affects more entries than the cap.
func TestVerifyHugeDirectoryDeleteStaysUnderAffectedCap(t *testing.T) {
	// The device has pulled the commit (version 1) its records come from.
	e := &engine{recs: map[string]*record{}, feedPos: 1}
	observed := localStat{Kind: kindFile, Size: 1, MtimeNs: 1, Ino: 1}
	addDir := func(p string) {
		e.recs[p] = &record{Kind: contract.EntryDir, Version: 1, Local: localStat{Kind: kindDir, Ino: 2}}
	}
	addDir("big")
	addDir("small")
	n := contract.CommitMaxAffectedEntries + 5
	for i := 0; i < n; i++ {
		e.recs[fmt.Sprintf("big/f%05d", i)] = &record{Kind: contract.EntryFile, Version: 1, ContentID: "x", Local: observed}
	}
	for i := 0; i < 10; i++ {
		e.recs[fmt.Sprintf("small/f%d", i)] = &record{Kind: contract.EntryFile, Version: 1, ContentID: "x", Local: observed}
	}
	var deletes []change
	for p, r := range e.recs {
		deletes = append(deletes, deleteChange(p, r, phaseMain))
	}
	shaped := e.shapeDeletes(deletes)
	var smallRecursive bool
	for _, c := range shaped {
		if c.path == "big" && c.recursive {
			t.Fatalf("big (%d entries) became one recursive delete", n+1)
		}
		if c.path == "small" && c.recursive {
			smallRecursive = true
		}
	}
	if !smallRecursive {
		t.Fatal("a small deleted directory should still collapse into one recursive delete")
	}
	var counted int64
	for _, c := range shaped {
		counted += c.counted
	}
	if counted != int64(n+10) {
		t.Fatalf("counted %d file deletes, want %d", counted, n+10)
	}
	sortChanges(shaped)
	for i, b := range splitBatches(shaped) {
		affected := 0
		for _, c := range b {
			affected += c.affectedEntries()
		}
		if affected > contract.CommitMaxAffectedEntries || len(b) > contract.CommitMaxChanges {
			t.Fatalf("batch %d: %d changes affecting %d entries", i, len(b), affected)
		}
	}
}

// A change blocked by a depth-infinity lock below the lock root is committed once lock.changed
// reports the release, without waiting for the next full rescan (state.md §11.3).
func TestVerifyInfinityLockReleaseRetriesDeepChanges(t *testing.T) {
	c, a, _ := syncedPair(t, map[string]string{"dir/sub/deep.txt": "v0", "dir/top.txt": "v0"})
	other := c.base.As("dev_other", "Other")
	ctx := context.Background()
	l, err := other.AcquireLock(ctx, testNS, contract.CreateLockRequest{Path: "dir", Depth: contract.DepthInfinity, Reason: contract.LockReasonUser})
	if err != nil {
		t.Fatal(err)
	}
	a.write("dir/sub/deep.txt", "deep edit")
	a.write("dir/top.txt", "top edit")
	a.rescan()
	if c.remoteContent("dir/sub/deep.txt") != "v0" || c.remoteContent("dir/top.txt") != "v0" {
		t.Fatal("a locked subtree was committed")
	}
	if err := other.ReleaseLock(ctx, testNS, l.LockID, false); err != nil {
		t.Fatal(err)
	}
	a.s.OnLockChanged(contract.LockChangedMsg{Namespace: testNS, Path: "dir"})
	eventually(t, 10*time.Second, "the unlocked changes to be committed", func() bool {
		return c.remoteContent("dir/sub/deep.txt") == "deep edit" && c.remoteContent("dir/top.txt") == "top edit"
	})
}

// idempotency_expired: the commit is rebuilt and sent under a new key (files-api.md §1, CR-39).
func TestVerifyIdempotencyExpiredUsesANewKey(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	var once gosync.Once
	a.st.onCommit = func(req contract.CommitRequest) (err error) {
		once.Do(func() { err = contract.NewError(contract.CodeIdempotencyExpired, "key too old") })
		return err
	}
	a.write("doc.txt", "v1")
	a.flush()
	if got := c.remoteContent("doc.txt"); got != "v1" {
		t.Fatalf("remote %q", got)
	}
	reqs := a.st.requests()
	if len(reqs) != 2 || reqs[0].IdempotencyKey == reqs[1].IdempotencyKey {
		t.Fatalf("%d requests; the retry after idempotency_expired must use a new key", len(reqs))
	}
}

// A commit that landed although its answer was lost is recognised on the next attempt: the 409
// conflict shows the device's own content, which counts as done (CR-39) — no conflict copy, no
// second version.
func TestVerifyLostCommitAnswerIsAdopted(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	var once gosync.Once
	a.st.onCommit = func(req contract.CommitRequest) (err error) {
		once.Do(func() {
			if _, cerr := a.st.Storage.Commit(context.Background(), testNS, req); cerr != nil {
				t.Errorf("underlying commit: %v", cerr)
			}
			err = contract.NewError(contract.CodeUnavailable, "the answer was lost")
		})
		return err
	}
	a.write("doc.txt", "v1")
	if _, err := a.s.Flush(testCtx(t), testNS); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("first Flush: %v", err)
	}
	version := c.mustEntry("doc.txt").Version
	a.flush()
	if e := c.mustEntry("doc.txt"); e.Version != version {
		t.Fatalf("doc.txt committed again (version %d → %d)", version, e.Version)
	}
	if copies := a.conflictCopies("", "doc.txt"); len(copies) != 0 {
		t.Fatalf("conflict copies %v", copies)
	}
	n := len(a.st.requests())
	a.flush()
	if len(a.st.requests()) != n {
		t.Fatal("the adopted file was committed again")
	}
}

// noConflictNamesInGit fails when a conflict copy name appears inside .git, locally or remotely
// (state.md §12.3: conflicts inside .git make no conflict copies).
func noConflictNamesInGit(t *testing.T, c *cluster, devs ...*device) {
	t.Helper()
	for _, p := range c.remotePaths(".git/") {
		if strings.Contains(p, "(conflict from ") {
			t.Fatalf("remote conflict copy inside .git: %s", p)
		}
	}
	for _, d := range devs {
		for _, dir := range []string{".git/objects", ".git/refs/heads"} {
			if !d.exists(dir) {
				continue
			}
			var walk func(rel string)
			walk = func(rel string) {
				for _, n := range d.names(rel) {
					if strings.Contains(n, "(conflict from ") {
						t.Fatalf("%s: local conflict copy inside .git: %s/%s", d.name, rel, n)
					}
					if fi, err := os.Lstat(d.abs(rel + "/" + n)); err == nil && fi.IsDir() {
						walk(rel + "/" + n)
					}
				}
			}
			walk(dir)
		}
	}
}

// Loose git objects are content-addressed: two devices that wrote the same object (with different
// compression) never make conflict copies of it, whichever side meets the other's version first.
func TestVerifyGitObjectRacesMakeNoConflictCopies(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	x := objectID("x")
	a.gitRepo(x)
	a.flush()
	b.apply()

	// Apply side: Beta holds its own bytes of the object Alpha commits.
	y := objectID("same object")
	b.write(objectPath(y), "beta zlib bytes")
	a.write(objectPath(y), "alpha zlib bytes")
	a.flush()
	b.flush()
	noConflictNamesInGit(t, c, a, b)
	if !b.exists(objectPath(y)) {
		t.Fatal("Beta lost the object")
	}

	// Commit side: the object lands remotely between Beta's pull and Beta's commit.
	z := objectID("raced object")
	var once gosync.Once
	b.st.onCommit = func(req contract.CommitRequest) error {
		once.Do(func() {
			c.commitAs("dev_alpha", "Alpha", c.fileChange(objectPath(z), "alpha bytes", contract.BaseAbsent()))
		})
		return nil
	}
	b.write(objectPath(z), "beta bytes")
	b.flush()
	b.flush()
	noConflictNamesInGit(t, c, a, b)
	if !b.exists(objectPath(z)) {
		t.Fatal("Beta lost the raced object")
	}
	n := len(b.st.requests())
	b.flush()
	if len(b.st.requests()) != n {
		t.Fatal("the object keeps being committed")
	}
}

// Edits inside .git after an involuntary lease loss follow the .git rules (state.md §8.2, §12.3):
// a ref's value becomes a conflict branch, not a conflict copy; new objects commit normally.
func TestVerifyLeaseLostGitEditsUseConflictBranches(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	x := objectID("x")
	a.gitRepo(x)
	a.flush()
	b.apply()
	lastAck := time.Now().Add(-time.Second)
	// The new holder (Beta) moves main; the stale agent on Alpha commits too.
	y := objectID("beta work")
	b.writeObject(y)
	b.write(".git/refs/heads/main", y+"\n")
	b.flush()
	w := objectID("stale alpha work")
	a.writeObject(w)
	a.write(".git/refs/heads/main", w+"\n")
	a.s.OnLeaseLost(testNS, "", lastAck)
	a.flush()
	a.flush()
	noConflictNamesInGit(t, c, a)
	if got := c.remoteContent(".git/refs/heads/main"); got != y+"\n" {
		t.Fatalf("remote main %q, want the new holder's", got)
	}
	a.mustRead(".git/refs/heads/main", y+"\n")
	var branch string
	for _, p := range c.remotePaths(".git/refs/lunafold/conflicts/Alpha/") {
		if strings.HasSuffix(p, "/refs/heads/main") {
			branch = p
		}
	}
	if branch == "" || c.remoteContent(branch) != w+"\n" {
		t.Fatalf("no conflict branch for the stale ref: %v", c.remotePaths(".git/refs/"))
	}
	c.mustEntry(objectPath(w)) // the stale commits stay reachable
	if ws := a.warnings(contract.WarnLeaseLostEdits); len(ws) != 1 {
		t.Fatalf("warnings %+v", a.report().Warnings)
	} else if paths, _ := ws[0].Details["paths"].([]string); !slices.Contains(paths, ".git/refs/heads/main") {
		t.Fatalf("lease_lost_edits paths %v", ws[0].Details["paths"])
	}
}

// A flush turns lock-blocked puts into conflict copies (CR-16), but never inside .git (state.md
// §12.3): a locked ref stays pending and is committed once the lock goes away.
func TestVerifyFlushKeepsLockedGitRefsPending(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	x := objectID("x")
	a.gitRepo(x)
	a.flush()
	other := c.base.As("dev_other", "Other")
	ctx := context.Background()
	l, err := other.AcquireLock(ctx, testNS, contract.CreateLockRequest{Path: ".git/refs/heads/main", Reason: contract.LockReasonUser})
	if err != nil {
		t.Fatal(err)
	}
	w := objectID("work at handoff")
	a.writeObject(w)
	a.write(".git/refs/heads/main", w+"\n")
	a.flush()
	noConflictNamesInGit(t, c, a)
	c.mustEntry(objectPath(w))
	a.mustRead(".git/refs/heads/main", w+"\n")
	if got := c.remoteContent(".git/refs/heads/main"); got != x+"\n" {
		t.Fatalf("remote main %q while locked", got)
	}
	if got := a.s.PendingPaths(testNS); !slices.Contains(got, ".git/refs/heads/main") {
		t.Fatalf("pending %v", got)
	}
	// The lock is known now: the next flush meets it before committing.
	w2 := objectID("more work at handoff")
	a.writeObject(w2)
	a.write(".git/refs/heads/main", w2+"\n")
	a.flush()
	noConflictNamesInGit(t, c, a)
	if got := a.s.PendingPaths(testNS); !slices.Contains(got, ".git/refs/heads/main") {
		t.Fatalf("pending %v", got)
	}
	if err := other.ReleaseLock(ctx, testNS, l.LockID, false); err != nil {
		t.Fatal(err)
	}
	a.s.OnLockChanged(contract.LockChangedMsg{Namespace: testNS, Path: ".git/refs/heads/main"})
	eventually(t, 10*time.Second, "the unlocked ref to be committed", func() bool {
		return c.remoteContent(".git/refs/heads/main") == w2+"\n"
	})
}

// A local directory replaced by a file of the same name (and back): the router refuses a non-empty
// directory delete without recursive (state.md §3, §4.2), so the subtree must go before the put.
func TestVerifyDirAndFileSwapKinds(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"d/a.txt": "one", "d/sub/b.txt": "two", "keep.txt": "k"})
	a.remove("d")
	a.write("d", "now a file")
	a.flush()
	if e := c.mustEntry("d"); e.Kind != contract.EntryFile || c.remoteContent("d") != "now a file" {
		t.Fatalf("remote d %+v", e)
	}
	if left := c.remotePaths("d/"); len(left) != 0 {
		t.Fatalf("remote entries left below the file d: %v", left)
	}
	b.flush()
	b.mustRead("d", "now a file")
	if copies := b.conflictCopies("", "d"); len(copies) != 0 {
		t.Fatalf("copies on Beta %v", copies)
	}
	b.remove("d")
	b.write("d/c.txt", "a dir again")
	b.flush()
	if e := c.mustEntry("d"); e.Kind != contract.EntryDir || c.remoteContent("d/c.txt") != "a dir again" {
		t.Fatalf("remote d %+v", e)
	}
	a.flush()
	a.mustRead("d/c.txt", "a dir again")
	n := len(a.st.requests())
	a.flush()
	if len(a.st.requests()) != n {
		t.Fatal("Alpha keeps committing after the swap")
	}
}

// The same swap seen by the watcher: its partial scan lists the parent only, not the old subtree.
func TestVerifyDirToFileSwapByWatcher(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(200*time.Millisecond))
	a.write("d/a.txt", "one")
	a.write("d/sub/b.txt", "two")
	a.flush()
	time.Sleep(300 * time.Millisecond) // let the watcher start
	a.remove("d")
	a.write("d", "now a file")
	eventually(t, 15*time.Second, "the watcher to commit the file d", func() bool {
		e, ok := c.entry("d")
		return ok && e.Kind == contract.EntryFile && len(c.remotePaths("d/")) == 0
	})
}

// A remote directory where the device has a file of the same name, and a remote file below a path
// that is a local directory: the local versions become conflict copies, nothing is lost.
func TestVerifyKindClashesKeepLocalData(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"seed.txt": "s"})
	b.write("x", "beta file named x")
	a.write("x/inner.txt", "alpha dir x")
	a.flush()
	b.flush()
	b.flush()
	b.mustRead("x/inner.txt", "alpha dir x")
	if copies := b.conflictCopies("", "x"); len(copies) != 1 {
		t.Fatalf("Beta's file x: copies %v", copies)
	} else {
		b.mustRead(copies[0], "beta file named x")
	}
	if e := c.mustEntry("x"); e.Kind != contract.EntryDir {
		t.Fatalf("remote x %+v", e)
	}

	// The other way round: the router answers parent_not_dir for Beta's commit below a remote file.
	var once gosync.Once
	b.st.onCommit = func(req contract.CommitRequest) error {
		once.Do(func() { c.commitAs("wss_web", "Web", c.fileChange("y", "web file named y", contract.BaseAbsent())) })
		return nil
	}
	b.write("y/inner.txt", "beta dir y")
	b.flush()
	b.flush()
	b.flush()
	b.mustRead("y", "web file named y")
	if copies := b.conflictCopies("", "y"); len(copies) != 1 {
		t.Fatalf("Beta's dir y: copies %v (names %v)", copies, b.names(""))
	} else {
		b.mustRead(copies[0]+"/inner.txt", "beta dir y")
		if got := c.remoteContent(copies[0] + "/inner.txt"); got != "beta dir y" {
			t.Fatalf("remote copy of y/inner.txt %q", got)
		}
	}
}
