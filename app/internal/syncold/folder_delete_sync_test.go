package sync

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// keptWarn returns device d's delete_kept warning for p (state.md §4.1), and whether it has one.
func keptWarn(d *device, p string) (contract.Warning, bool) {
	for _, w := range d.warnings(contract.WarnDeleteKept) {
		if w.Details["path"] == p {
			return w, true
		}
	}
	return contract.Warning{}, false
}

// keptWarning returns the paths device d's delete_kept warning for p lists, and whether it has one.
func keptWarning(d *device, p string) ([]string, bool) {
	w, ok := keptWarn(d, p)
	kept, _ := w.Details["kept"].([]string)
	return kept, ok
}

// toldWhy checks what the owner reads on the status page, the warning's message: the folder, the
// entries that stayed and why (details.reason, files-api.md §3.2).
func toldWhy(t *testing.T, d *device, p, reason string, says ...string) {
	t.Helper()
	w, ok := keptWarn(d, p)
	if !ok || w.Details["reason"] != reason {
		t.Fatalf("%s: delete_kept for %s with reason %q: %+v", d.name, p, reason, w)
	}
	for _, s := range append([]string{"Deleting " + p + " "}, says...) {
		if !strings.Contains(w.Message, s) {
			t.Fatalf("%s: the delete_kept message for %s does not say %q: %s", d.name, p, s, w.Message)
		}
	}
}

// deletesSent lists the deletes of the commit requests a device sent, as "path", "path recursive"
// or "path recursive seen=<seq>".
func deletesSent(d *device) [][]string {
	var out [][]string
	for _, r := range d.st.requests() {
		var dels []string
		for _, ch := range r.Changes {
			switch {
			case ch.Op != contract.OpDelete:
			case ch.Recursive != nil && *ch.Recursive && ch.SeenSeq != nil:
				dels = append(dels, fmt.Sprintf("%s recursive seen=%d", ch.Path, *ch.SeenSeq))
			case ch.Recursive != nil && *ch.Recursive:
				dels = append(dels, ch.Path+" recursive")
			default:
				dels = append(dels, ch.Path)
			}
		}
		if len(dels) > 0 {
			out = append(out, dels)
		}
	}
	return out
}

// A folder delete removes what its writer saw (state.md §4.1, D-327). Another writer adds a file to
// the folder and edits one in it between Beta's scan and Beta's commit: both stay, on the router and
// on every device, the rest of the folder goes, and Beta's owner is told.
func TestSyncFolderDeleteKeepsWhatItNeverSaw(t *testing.T) {
	withoutBook(t, "with a Book no delete takes a folder with all that is in it: TestSignedFolderDeleteKeepsWhatItNeverSaw")
	c, a, b := syncedPair(t, map[string]string{"d/a.txt": "a0", "d/b.txt": "b0", "d/sub/c.txt": "c0", "other.txt": "o"})
	seen := b.s.AppliedSeq(testNS)
	var once gosync.Once
	b.st.onCommit = func(req contract.CommitRequest) error {
		once.Do(func() {
			c.commitAs("dev_gamma", "Gamma", c.fileChange("d/new.txt", "gamma new", contract.BaseAbsent()),
				c.fileChange("d/a.txt", "gamma edit", contract.BaseAny()))
		})
		return nil
	}
	b.remove("d")
	b.flush()

	if got := c.remoteContent("d/new.txt"); got != "gamma new" {
		t.Fatalf("remote d/new.txt %q", got)
	}
	if got := c.remoteContent("d/a.txt"); got != "gamma edit" {
		t.Fatalf("remote d/a.txt %q", got)
	}
	for _, p := range []string{"d/b.txt", "d/sub/c.txt", "d/sub"} {
		c.noEntry(p)
	}
	// One recursive delete that names the feed position Beta had applied.
	if got, want := deletesSent(b), [][]string{{fmt.Sprintf("d recursive seen=%d", seen)}}; !slices.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Fatalf("deletes sent %v, want %v", got, want)
	}
	if kept, ok := keptWarning(b, "d"); !ok || !slices.Equal(kept, []string{"d/a.txt", "d/new.txt"}) {
		t.Fatalf("delete_kept warning for d: %v %v (warnings %+v)", kept, ok, b.report().Warnings)
	}
	toldWhy(t, b, "d", "newer", "2 entries", "d/a.txt, d/new.txt", "another device wrote", "delete it again")
	b.flush()
	a.apply()
	for _, d := range []*device{a, b} {
		d.mustRead("d/new.txt", "gamma new")
		d.mustRead("d/a.txt", "gamma edit")
		if d.exists("d/b.txt") || d.exists("d/sub") {
			t.Fatalf("%s: the deleted part of d is still there: %v", d.name, d.names("d"))
		}
	}
	if st := b.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}

	// Beta has seen the two files now: the same delete takes them, and the warning goes.
	b.remove("d")
	b.flush()
	if got := c.remotePaths("d"); len(got) != 0 {
		t.Fatalf("remote d after the second delete: %v", got)
	}
	if _, ok := keptWarning(b, "d"); ok {
		t.Fatalf("the delete_kept warning stayed after d was deleted: %+v", b.report().Warnings)
	}
}

// A held folder delete is applied to what its writer saw too (state.md §9): a file another device
// writes into the folder while the delete waits for the owner stays when the owner confirms.
func TestSyncConfirmedFolderDeleteKeepsWhatCameLater(t *testing.T) {
	withoutBook(t, "with a Book no hub confirms deletes: TestSignedHeldFolderDeleteKeepsWhatCameLater")
	c, a, b := syncedPair(t, bulkFiles("bulk", 60))
	a.remove("bulk")
	a.flush()
	gs := c.base.Guards()
	if len(gs) != 1 || gs[0].DeleteCount != 60 || gs[0].State != contract.GuardPending {
		t.Fatalf("guards %+v", gs)
	}
	c.commitAs("dev_gamma", "Gamma", c.fileChange("bulk/late.txt", "late", contract.BaseAbsent()))
	a.flush()

	conf, err := c.base.ResolveGuard(gs[0].ConfirmationID, true)
	if err != nil || conf.ResolvedSeq == nil {
		t.Fatalf("confirm: %+v %v", conf, err)
	}
	if got := c.remoteContent("bulk/late.txt"); got != "late" {
		t.Fatalf("remote bulk/late.txt %q", got)
	}
	c.noEntry("bulk/f00.txt")
	c.noEntry("bulk/f59.txt")
	a.s.OnGuardResolved(contract.GuardResolvedMsg{ConfirmationID: conf.ConfirmationID, Namespace: testNS, Decision: "confirmed", Seq: conf.ResolvedSeq})
	if err := a.s.WaitApplied(testCtx(t), testNS, *conf.ResolvedSeq); err != nil {
		t.Fatal(err)
	}
	a.flush()
	b.apply()
	for _, d := range []*device{a, b} {
		d.mustRead("bulk/late.txt", "late")
		if n := d.names("bulk"); len(n) != 1 {
			t.Fatalf("%s: bulk holds %v, want late.txt only", d.name, n)
		}
	}
	if got := c.remoteContent("bulk/late.txt"); got != "late" {
		t.Fatalf("remote bulk/late.txt after the devices synced %q", got)
	}
	if rep := a.report(); rep.State != contract.SyncIdle || len(rep.Guards) != 0 {
		t.Fatalf("after confirmation: %+v", rep)
	}
	// Alpha's owner is told what the confirmed delete left.
	if kept, ok := keptWarning(a, "bulk"); !ok || !slices.Equal(kept, []string{"bulk/late.txt"}) {
		t.Fatalf("delete_kept warning for bulk: %v %v (warnings %+v)", kept, ok, a.report().Warnings)
	}
}

// The careful form of a folder delete (state.md §4.1): a folder that holds an entry this device does
// not keep on disk is not folded into one recursive delete. Its known entries and the folder go as
// separate deletes in one commit; the router takes the entries and answers dir_not_empty for the
// folder, the rest of the commit goes up, and the owner is told why the folder is back.
func TestSyncFolderDeleteLeavesWhatThisDeviceDoesNotSync(t *testing.T) {
	asThePage(t, testSyncFolderDeleteLeavesWhatThisDeviceDoesNotSync)
}

func testSyncFolderDeleteLeavesWhatThisDeviceDoesNotSync(t *testing.T, web string) {
	c, a, b := syncedPair(t, map[string]string{"pkg/a.txt": "a", "pkg/dist/app.js": "built", "other.txt": "o"})
	b.write(".gitignore", "dist/\n")
	b.flush()
	b.rescan() // the full scan that new rules ask for: in the background it could see pkg half deleted
	b.remove("pkg")
	b.write("unrelated.txt", "u")
	b.flush()

	dels := deletesSent(b)
	if len(dels) == 0 || !slices.Equal(dels[0], []string{"pkg/a.txt", "pkg"}) {
		t.Fatalf("deletes sent %v, want pkg/a.txt and a plain delete of pkg in one commit first", dels)
	}
	c.noEntry("pkg/a.txt")
	if got := c.remoteContent("pkg/dist/app.js"); got != "built" {
		t.Fatalf("remote pkg/dist/app.js %q", got)
	}
	if got := c.remoteContent("unrelated.txt"); got != "u" {
		t.Fatalf("remote unrelated.txt %q", got)
	}
	if kept, ok := keptWarning(b, "pkg"); !ok || !slices.Equal(kept, []string{"pkg/dist/app.js"}) {
		t.Fatalf("delete_kept warning for pkg: %v %v (warnings %+v)", kept, ok, b.report().Warnings)
	}
	toldWhy(t, b, "pkg", "not_synced", "1 entry", "does not sync", "pkg/dist/app.js", "on the web page")
	b.flush()
	if st := b.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}
	// The folder is back on Beta, without the file it deleted and without what it ignores.
	if n := b.names("pkg"); len(n) != 0 {
		t.Fatalf("Beta's pkg holds %v, want an empty folder", n)
	}
	toldWhy(t, b, "pkg", "not_synced", "pkg/dist/app.js")
	sent := len(b.st.requests())
	b.flush()
	if got := len(b.st.requests()); got != sent {
		t.Fatalf("Beta sent %d more commits for a folder that stays", got-sent)
	}
	a.apply()
	a.mustRead("pkg/dist/app.js", "built")
	if a.exists("pkg/a.txt") {
		t.Fatal("Alpha kept pkg/a.txt")
	}
	// The owner deletes the folder on the web page, for the rule counts on Alpha too (D-708): once Beta has pulled that, the
	// warning goes.
	c.commitAs(web, "Web", contract.Change{Op: contract.OpDelete, Path: "pkg", Recursive: new(true), Base: contract.BaseVersion(c.mustEntry("pkg").Version)})
	c.noEntry("pkg")
	b.apply()
	if w, ok := keptWarn(b, "pkg"); ok {
		t.Fatalf("Beta still warns about pkg, which is gone everywhere: %+v", w)
	}
}

// Another device deletes or renames folders. They go from this disk, a .git as a whole too, but one that holds something
// that does not sync stays here, and here alone: made again for everyone it would be an empty folder at the place that a
// project left (state.md §8.1).
func TestSyncFolderDeletedElsewhereStaysHereAlone(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"other.txt": "o"})
	for _, p := range []string{"app", "lib", "busy", "web"} {
		a.repo(p)
	}
	a.write("app/.git/hooks/pre-commit", "#!/bin/sh")
	a.write("app/node_modules/x/index.js", "x")
	a.write("web/node_modules/x/index.js", "x")
	a.flush()
	b.apply()
	sent := len(a.st.requests())
	a.write("busy/.git/index.lock", "") // git works in it
	b.mv("app", "work")
	for _, p := range []string{"lib", "busy", "web"} {
		b.remove(p)
	}
	head := b.flush()
	a.apply()
	a.mustRead("busy/.git/HEAD", "ref: refs/heads/main\n")
	a.remove("busy/.git/index.lock")
	if err := a.s.WaitApplied(testCtx(t), testNS, head); err != nil {
		t.Fatal(err)
	}
	a.rescan()
	a.restart()
	if got := a.st.requests()[sent:]; len(got) > 0 {
		t.Errorf("Alpha sent %+v", got)
	}
	for dir, want := range map[string][]string{"": {"app", "other.txt", "web", "work"}, "app": {".git", "node_modules"},
		"app/.git": {"hooks"}, "web": {"node_modules"}, "work": {".git", "README.md", "src"}} {
		if got := a.names(dir); !slices.Equal(got, want) {
			t.Errorf("Alpha's %q holds %v, want %v", dir, got, want)
		}
	}

	// What syncs in such a folder makes it again for everyone. The folder itself goes without a word.
	a.write("app/notes.md", "n")
	a.remove("web")
	a.flush()
	c.noEntry("app/.git")
	a.write("app/.git/HEAD", "ref: refs/heads/main\n")
	a.flush()
	b.apply()
	b.mustRead("app/notes.md", "n")
	b.mustRead("app/.git/HEAD", "ref: refs/heads/main\n")
	c.noEntry("web")
	if got := deletesSent(a); len(got) > 0 {
		t.Errorf("Alpha sent deletes: %v", got)
	}
}

// A device that knows it is behind the feed does not fold a folder either (state.md §4.1). Another
// writer's new file and edit land after Beta's pull, and Beta hears of the commit before it scans:
// the delete goes entry by entry, each with its own base, in the commit that also carries an
// unrelated file. The edited file and the new file stay, the rest goes up.
func TestSyncFolderDeleteBehindTheFeed(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"d/a.txt": "a0", "d/b.txt": "b0", "other.txt": "o"})
	var once gosync.Once
	b.st.onChanges = func() {
		once.Do(func() {
			res := c.commitAs("dev_gamma", "Gamma", c.fileChange("d/new.txt", "gamma new", contract.BaseAbsent()),
				c.fileChange("d/a.txt", "gamma edit", contract.BaseAny()))
			b.s.OnHead(testNS, res.Seq)
		})
	}
	b.remove("d")
	b.write("unrelated.txt", "u")
	b.flush()

	dels := deletesSent(b)
	if len(dels) == 0 || !slices.Equal(dels[0], []string{"d/a.txt", "d/b.txt", "d"}) {
		t.Fatalf("deletes sent %v, want the entries and a plain delete of d in one commit first", dels)
	}
	if got := c.remoteContent("unrelated.txt"); got != "u" {
		t.Fatalf("remote unrelated.txt %q", got)
	}
	c.noEntry("d/b.txt")
	for _, p := range []string{"d", "d/a.txt"} {
		if _, ok := keptWarning(b, p); !ok {
			t.Fatalf("no delete_kept warning for %s: %+v", p, b.report().Warnings)
		}
	}
	toldWhy(t, b, "d/a.txt", "changed", "another device changed it", "newer version is back")
	b.flush()
	// The pull brought what Gamma added: the warning for d names it now.
	if kept, _ := keptWarning(b, "d"); !slices.Equal(kept, []string{"d/a.txt", "d/new.txt"}) {
		t.Fatalf("delete_kept for d after the pull lists %v, want d/a.txt and d/new.txt (warnings %+v)", kept, b.report().Warnings)
	}
	toldWhy(t, b, "d", "newer", "2 entries", "d/a.txt, d/new.txt")
	a.apply()
	for _, d := range []*device{a, b} {
		d.mustRead("d/new.txt", "gamma new")
		d.mustRead("d/a.txt", "gamma edit")
		if d.exists("d/b.txt") {
			t.Fatalf("%s kept d/b.txt", d.name)
		}
	}
	if got := c.remoteContent("d/a.txt"); got != "gamma edit" {
		t.Fatalf("remote d/a.txt %q", got)
	}
	if st := b.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}
}

// A file this device holds at a version newer than its feed position: its own put met another
// writer's equal file, and it took that entry without pulling the commit that wrote it (state.md
// §8, CR-39). Its owner then deletes the folder. One recursive delete naming the feed position would
// leave that file on the router, though this device had it on its disk, and bring it back here: the
// folder goes entry by entry, each with its own base, and nothing of it stays (state.md §4.1).
func TestSyncFolderDeleteRemovesWhatItHeldPastItsFeed(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop, withWatcher(200*time.Millisecond))
	a.write("d/a.txt", "a0")
	a.write("other.txt", "o")
	a.flush()
	b.apply()
	b.mustRead("d/a.txt", "a0")
	time.Sleep(300 * time.Millisecond) // let the watcher start
	g := c.commitAs("dev_gamma", "Gamma", c.fileChange("d/x.txt", "same", contract.BaseAbsent()))
	b.write("d/x.txt", "same")
	eventually(t, 15*time.Second, "Beta to send its put of d/x.txt and take Gamma's equal entry", func() bool {
		return slices.ContainsFunc(b.st.requests(), func(r contract.CommitRequest) bool {
			return slices.ContainsFunc(r.Changes, func(ch contract.Change) bool { return ch.Op == contract.OpPut && ch.Path == "d/x.txt" })
		})
	})
	if applied := b.s.AppliedSeq(testNS); applied >= g.Seq {
		t.Fatalf("Beta pulled Gamma's commit %d (applied %d): no record past the feed position", g.Seq, applied)
	}
	b.remove("d")
	eventually(t, 15*time.Second, "Beta's delete of d to reach the router", func() bool {
		_, ok := c.entry("d")
		return !ok
	})
	for _, dels := range deletesSent(b) {
		for _, d := range dels {
			if strings.HasPrefix(d, "d recursive") {
				t.Fatalf("Beta folded d although it held d/x.txt past its feed position: %v", deletesSent(b))
			}
		}
	}
	b.apply()
	if b.exists("d") {
		t.Fatalf("d is back on Beta: %v", b.names("d"))
	}
	a.apply()
	if a.exists("d") {
		t.Fatalf("d is still on Alpha: %v", a.names("d"))
	}
}

// A remote file that Beta has pulled but could not write yet is not on its disk: a delete of the
// folder around it must not name it as seen. The folder is not folded, and the file stays.
func TestSyncFolderDeleteLeavesARemoteFileThatStillWaits(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"d/a.txt": "a0", "other.txt": "o"})
	a.write("d/new.txt", "alpha new")
	a.flush()
	target := c.mustEntry("d/new.txt").Chunks[0].SHA256
	var mu gosync.Mutex
	failing := true
	b.st.onGetBlob = func(sha string) error {
		mu.Lock()
		defer mu.Unlock()
		if failing && sha == target {
			return contract.NewError(contract.CodeInternal, "the write failed")
		}
		return nil
	}
	b.apply()
	if b.exists("d/new.txt") {
		t.Fatal("d/new.txt was written although its download failed")
	}
	b.remove("d")
	b.flush()
	if got := c.remoteContent("d/new.txt"); got != "alpha new" {
		t.Fatalf("remote d/new.txt %q", got)
	}
	c.noEntry("d/a.txt")
	if dels := deletesSent(b); len(dels) == 0 || !slices.Equal(dels[0], []string{"d/a.txt", "d"}) {
		t.Fatalf("deletes sent %v, want d/a.txt and a plain delete of d in one commit first", dels)
	}
	mu.Lock()
	failing = false
	mu.Unlock()
	eventually(t, 15*time.Second, "Beta to write d/new.txt once its download works", func() bool {
		got, ok := b.read("d/new.txt")
		return ok && got == "alpha new"
	})
	b.flush()
	if got := c.remoteContent("d/new.txt"); got != "alpha new" {
		t.Fatalf("remote d/new.txt after Beta caught up %q", got)
	}
}

// A folder replaced by a file of the same name while another writer adds to the folder: the folder
// stays with the new file, and Beta's file becomes a conflict copy beside it.
func TestSyncFolderReplacedByAFileKeepsWhatItNeverSaw(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"d/a.txt": "a0", "other.txt": "o"})
	var once gosync.Once
	b.st.onCommit = func(req contract.CommitRequest) error {
		once.Do(func() {
			c.commitAs("dev_gamma", "Gamma", c.fileChange("d/new.txt", "gamma new", contract.BaseAbsent()))
		})
		return nil
	}
	b.remove("d")
	b.write("d", "now a file")
	b.flush()
	b.flush()

	if got := c.remoteContent("d/new.txt"); got != "gamma new" {
		t.Fatalf("remote d/new.txt %q", got)
	}
	c.noEntry("d/a.txt")
	cp, content := c.conflictCopy("d", "Beta")
	if content != "now a file" {
		t.Fatalf("conflict copy %s = %q", cp, content)
	}
	a.apply()
	for _, d := range []*device{a, b} {
		d.mustRead("d/new.txt", "gamma new")
		d.mustRead(cp, "now a file")
	}
	if st := b.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}
}

// The owner takes a deleted folder back while its delete is on the way (an undo in the file
// manager puts the same files back), and another writer adds a file to the folder in that time.
// The router applies the delete to what Beta saw and keeps the new file. Beta's own files are on
// its disk again: they are new local files now and go up again. Beta's own delete, when it comes
// back through the feed, must not remove them (D-331).
func TestSyncFolderDeleteTakenBackKeepsTheLocalFiles(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"d/a.txt": "a0", "d/sub/c.txt": "c0", "other.txt": "o"})
	trash := filepath.Join(filepath.Dir(b.root), "trash-d")
	if err := renameDir(b.abs("d"), trash); err != nil {
		t.Fatal(err)
	}
	var once gosync.Once
	b.st.onCommit = func(req contract.CommitRequest) error {
		once.Do(func() {
			c.commitAs("dev_gamma", "Gamma", c.fileChange("d/new.txt", "gamma new", contract.BaseAbsent()))
			if err := renameDir(trash, b.abs("d")); err != nil {
				t.Error(err)
			}
		})
		return nil
	}
	b.flush()
	if hasBook(t) { // the hub refused the folder's own delete, and the feed says what keeps it
		b.flush()
	}
	if kept, ok := keptWarning(b, "d"); !ok || !slices.Equal(kept, []string{"d/new.txt"}) {
		t.Fatalf("delete_kept warning for d: %v %v (warnings %+v)", kept, ok, b.report().Warnings)
	}
	b.flush()
	want := map[string]string{"d/a.txt": "a0", "d/sub/c.txt": "c0", "d/new.txt": "gamma new"}
	for p, s := range want {
		b.mustRead(p, s)
		if got := c.remoteContent(p); got != s {
			t.Fatalf("remote %s %q, want %q", p, got, s)
		}
	}
	if st := b.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}
	a.apply()
	for p, s := range want {
		a.mustRead(p, s)
	}
}

// The router refuses the delete of a folder that still holds something (dir_not_empty). The device
// takes the folder back and sends the other deletes of the commit again. When that commit fails
// for a while (the router is away, or its daily budget is spent), the files the owner deleted
// stay deleted on the device and go once the router answers. They are not fetched back (D-331).
func TestSyncFolderDeleteRefusedKeepsItsOtherDeletes(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"pkg/a.txt": "a", "pkg/dist/app.js": "built", "other.txt": "o"})
	b.write(".gitignore", "dist/\n")
	b.flush()
	b.settle() // the round after the rule file scans everything again: let it end before the delete
	b.remove("pkg")
	var mu gosync.Mutex
	sent := 0
	b.st.onCommit = func(req contract.CommitRequest) error {
		mu.Lock()
		defer mu.Unlock()
		if sent++; sent == 2 {
			return contract.NewError(contract.CodeUnavailable, "the router is away")
		}
		return nil
	}
	if _, err := b.s.Flush(testCtx(t), testNS); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("flush: %v, want unavailable from the commit that was sent again", err)
	}
	c.mustEntry("pkg/a.txt")
	b.flush()
	if b.exists("pkg/a.txt") {
		t.Fatal("Beta fetched pkg/a.txt back, which its owner deleted")
	}
	c.noEntry("pkg/a.txt")
	if got := c.remoteContent("pkg/dist/app.js"); got != "built" {
		t.Fatalf("remote pkg/dist/app.js %q", got)
	}
	if kept, ok := keptWarning(b, "pkg"); !ok || !slices.Equal(kept, []string{"pkg/dist/app.js"}) {
		t.Fatalf("delete_kept warning for pkg: %v %v (warnings %+v)", kept, ok, b.report().Warnings)
	}
	if n := b.names("pkg"); len(n) != 0 {
		t.Fatalf("Beta's pkg holds %v, want an empty folder", n)
	}
	if st := b.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}
	a.apply()
	if a.exists("pkg/a.txt") {
		t.Fatal("Alpha kept pkg/a.txt")
	}
}

// A remote file this disk refused to write (unsafe_path: its folder is a symlink here) is not on
// Beta's disk. A delete of the folder above it must not name it as seen: the folder is not folded,
// the file stays for every device, and Beta's owner is told what kept the folder.
func TestSyncFolderDeleteLeavesWhatThisDiskRefused(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"top/docs/readme.md": "hi", "top/a.txt": "a", "other.txt": "o"})
	outside := t.TempDir()
	b.remove("top/docs")
	b.symlink("top/docs", outside)
	a.write("top/docs/new.txt", "alpha new")
	a.flush()
	b.apply()
	if w := b.warnings(contract.WarnUnsafePath); len(w) != 1 || w[0].Details["path"] != "top/docs/new.txt" {
		t.Fatalf("unsafe_path warnings %+v", b.report().Warnings)
	}
	b.remove("top")
	b.flush()

	if got := c.remoteContent("top/docs/new.txt"); got != "alpha new" {
		t.Fatalf("remote top/docs/new.txt %q", got)
	}
	c.noEntry("top/a.txt")
	c.noEntry("top/docs/readme.md")
	if dels := deletesSent(b); len(dels) == 0 || !slices.Equal(dels[0], []string{"top/docs/readme.md", "top/a.txt", "top/docs", "top"}) {
		t.Fatalf("deletes sent %v, want the entries and plain deletes of the folders in one commit first", dels)
	}
	if kept, ok := keptWarning(b, "top/docs"); !ok || !slices.Equal(kept, []string{"top/docs/new.txt"}) {
		t.Fatalf("delete_kept warning for top/docs: %v %v (warnings %+v)", kept, ok, b.report().Warnings)
	}
	// The folder is a folder again on Beta, so the file can be written there now.
	b.flush()
	a.apply()
	for _, d := range []*device{a, b} {
		d.mustRead("top/docs/new.txt", "alpha new")
		if d.exists("top/a.txt") || d.exists("top/docs/readme.md") {
			t.Fatalf("%s: the deleted part of top is still there", d.name)
		}
	}
	if st := b.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}
}

// A machine's new protected file waits for review on a laptop (state.md §10.4): it is not on the
// laptop's disk. A delete of the folder around it must not name it as seen: the file stays, the
// review stays, and the owner is told what kept the folder.
func TestSyncFolderDeleteLeavesAChangeHeldForReview(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write("proj/a.txt", "a")
	l.write("other.txt", "o")
	l.flush()
	c.commitAs("dev_mach", "Mach", c.fileChange("proj/.mcp.json", "machine mcp config", contract.BaseAbsent()))
	l.apply()
	if got := reviewPaths(l); !slices.Equal(got, []string{"proj/.mcp.json"}) || l.exists("proj/.mcp.json") {
		t.Fatalf("held for review: %v (on disk %v)", got, l.exists("proj/.mcp.json"))
	}
	l.remove("proj")
	l.flush()

	if got := c.remoteContent("proj/.mcp.json"); got != "machine mcp config" {
		t.Fatalf("remote proj/.mcp.json %q", got)
	}
	c.noEntry("proj/a.txt")
	if got := reviewPaths(l); !slices.Equal(got, []string{"proj/.mcp.json"}) {
		t.Fatalf("held for review after the delete: %v", got)
	}
	if kept, ok := keptWarning(l, "proj"); !ok || !slices.Equal(kept, []string{"proj/.mcp.json"}) {
		t.Fatalf("delete_kept warning for proj: %v %v (warnings %+v)", kept, ok, l.report().Warnings)
	}
	l.flush()
	if n := l.names("proj"); len(n) != 0 {
		t.Fatalf("the laptop's proj holds %v, want an empty folder", n)
	}
	if st := l.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}
}

// One answer of the router may name up to commitMaxChanges deletes that lost to newer versions,
// and the router drops a device.status over 256 KiB. The owner gets a delete_kept warning per entry
// up to KeptPathsMax, and the last of them names the rest (files-api.md §3.2).
func TestSyncLostDeletesAreWarnedWithinALimit(t *testing.T) {
	const n = 25
	name := func(i int) string { return fmt.Sprintf("d/f%02d.txt", i) }
	files := map[string]string{"other.txt": "o"}
	for i := 0; i < n; i++ {
		files[name(i)] = "old"
	}
	c, _, b := syncedPair(t, files)
	var once gosync.Once
	b.st.onCommit = func(req contract.CommitRequest) error {
		once.Do(func() {
			var edits []contract.Change
			for i := 0; i < n; i++ {
				edits = append(edits, c.fileChange(name(i), "gamma edit", contract.BaseAny()))
			}
			c.commitAs("dev_gamma", "Gamma", edits...)
		})
		return nil
	}
	for i := 0; i < n; i++ {
		b.remove(name(i))
	}
	b.flush()

	if ws := b.warnings(contract.WarnDeleteKept); len(ws) != contract.KeptPathsMax {
		t.Fatalf("%d delete_kept warnings, want %d: %+v", len(ws), contract.KeptPathsMax, ws)
	}
	toldWhy(t, b, name(0), "changed", "another device changed it")
	last := name(contract.KeptPathsMax - 1)
	w, _ := keptWarn(b, last)
	kept, _ := w.Details["kept"].([]string)
	if rest := n - contract.KeptPathsMax + 1; w.Details["reason"] != "changed" || w.Details["count"] != int64(rest) || len(kept) != rest ||
		!strings.Contains(w.Message, "Deleting "+last+", ") || !strings.Contains(w.Message, "and 1 more did not go through") {
		t.Fatalf("the warning that names the rest: %+v", w)
	}
	b.flush()
	for i := 0; i < n; i++ {
		b.mustRead(name(i), "gamma edit")
	}
	if st := b.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}
}

// A router from before D-328 takes every delete as covering its subtree, so it refuses a folder's
// entries and the folder as plain deletes in one commit (422 overlapping_changes, gap 37). Beta
// sends that form for a folder with an entry it does not keep on disk. The entries and the rest of
// the commit go up, the folder goes by itself in a later round, and the owner is told what kept it.
func TestSyncFolderDeleteOnAnOlderRouter(t *testing.T) {
	c, _, b := syncedPair(t, map[string]string{"pkg/a.txt": "a", "pkg/dist/app.js": "built", "other.txt": "o"})
	b.write(".gitignore", "dist/\n")
	b.flush()
	b.settle()
	b.st.onCommit = func(req contract.CommitRequest) error {
		for _, del := range req.Changes {
			for _, o := range req.Changes {
				if del.Op == contract.OpDelete && strings.HasPrefix(o.Path, del.Path+"/") {
					return contract.NewError(contract.CodeInvalidRequest, "invalid commit: changes overlapping_changes").
						WithDetails(map[string]any{"field": "changes", "reason": "overlapping_changes"})
				}
			}
		}
		return nil
	}
	b.remove("pkg")
	b.write("unrelated.txt", "u")
	if _, err := b.s.Flush(testCtx(t), testNS); err != nil {
		t.Fatalf("flush: %v (deletes sent %v)", err, deletesSent(b))
	}
	c.noEntry("pkg/a.txt")
	if got := c.remoteContent("unrelated.txt"); got != "u" {
		t.Fatalf("remote unrelated.txt %q", got)
	}
	eventually(t, 15*time.Second, "Beta to delete pkg by itself and take it back for what it does not sync", func() bool {
		_, ok := keptWarning(b, "pkg")
		return ok && b.exists("pkg")
	})
	if got := deletesSent(b); !slices.ContainsFunc(got, func(d []string) bool { return slices.Equal(d, []string{"pkg"}) }) {
		t.Fatalf("deletes sent %v, want pkg by itself", got)
	}
	toldWhy(t, b, "pkg", "not_synced", "pkg/dist/app.js")
	if got := c.remoteContent("pkg/dist/app.js"); got != "built" {
		t.Fatalf("remote pkg/dist/app.js %q", got)
	}
	b.flush()
	if n := b.names("pkg"); len(n) != 0 {
		t.Fatalf("Beta's pkg holds %v, want an empty folder", n)
	}
	if st := b.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}
}
