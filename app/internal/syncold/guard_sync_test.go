package sync

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func bulkFiles(dir string, n int) map[string]string {
	files := map[string]string{"other.txt": "o"}
	for i := 0; i < n; i++ {
		files[fmt.Sprintf("%s/f%02d.txt", dir, i)] = fmt.Sprintf("content %d", i)
	}
	return files
}

func countDeletes(reqs []contract.CommitRequest) int {
	n := 0
	for _, r := range reqs {
		for _, ch := range r.Changes {
			if ch.Op == contract.OpDelete {
				n++
			}
		}
	}
	return n
}

// deletesWaiting is what waits for the owner's yes to the deletes of d: with a Book on d itself, and nothing at the hub (state.md §18.7), else at the
// hub.
func (d *device) deletesWaiting() (all []any) {
	d.t.Helper()
	gs := d.c.base.Guards()
	if !hasBook(d.t) {
		for _, g := range gs {
			if g.State == contract.GuardPending {
				all = append(all, g)
			}
		}
		return all
	}
	if len(gs) != 0 {
		d.t.Fatalf("the hub holds %+v", gs)
	}
	for _, h := range d.heldDeletes() {
		all = append(all, h)
	}
	return all
}

// yesToDeletes is his yes to each of them.
func (d *device) yesToDeletes(waiting []any) {
	d.t.Helper()
	for _, w := range waiting {
		if h, ok := w.(contract.HeldDeletes); ok {
			if err := d.s.ConfirmDeletes(testCtx(d.t), testNS, d.signsYes(h.Text)); err != nil {
				d.t.Fatal(err)
			}
			continue
		}
		yes, err := d.c.base.ResolveGuard(w.(contract.GuardConfirmation).ConfirmationID, true)
		if err != nil || yes.State != contract.GuardConfirmed {
			d.t.Fatalf("his yes to the held delete: %+v, %v", yes, err)
		}
		d.s.OnGuardResolved(contract.GuardResolvedMsg{ConfirmationID: yes.ConfirmationID, Namespace: testNS, Decision: "confirmed", Seq: yes.ResolvedSeq})
	}
}

// bothGuards runs a test of many deletes with the hub's guard, and with a Book, where they wait on the device before it signs them
// (state.md §18.7). held is how many of d wait.
func bothGuards(t *testing.T, test func(t *testing.T, held func(c *cluster, d *device) int)) {
	t.Run("at the hub", func(t *testing.T) {
		withoutBook(t, "with a Book the hub's guard decides nothing")
		test(t, func(c *cluster, d *device) (n int) {
			for _, g := range c.base.Guards() {
				if g.Reason != contract.GuardClientBatchThreshold || g.State != contract.GuardPending {
					t.Fatalf("guard %+v", g)
				}
				n += int(g.DeleteCount)
			}
			return n
		})
	})
	t.Run("on the device", func(t *testing.T) {
		test(t, func(c *cluster, d *device) (n int) {
			if gs := c.base.Guards(); len(gs) != 0 {
				t.Fatalf("the hub holds %+v", gs)
			}
			for _, h := range d.heldDeletes() {
				n += int(h.Text.Count)
			}
			return n
		})
	})
}

func TestSyncMassDeleteGuardConfirmed(t *testing.T) {
	withoutBook(t, "with a Book no hub confirms deletes: TestManyDeletesWaitForTheYes")
	c, a, b := syncedPair(t, bulkFiles("bulk", 60))
	for i := 0; i < 55; i++ {
		a.remove(fmt.Sprintf("bulk/f%02d.txt", i))
	}
	a.flush()
	c.mustEntry("bulk/f00.txt")
	gs := c.base.Guards()
	if len(gs) != 1 || gs[0].Reason != contract.GuardClientBatchThreshold || gs[0].DeleteCount != 55 || gs[0].State != contract.GuardPending {
		t.Fatalf("guards %+v", gs)
	}
	rep := a.report()
	// The router holds it, so the guard keeps the router's reason (A1-6), not batch_threshold.
	if rep.State != contract.SyncGuardPending || len(rep.Guards) != 1 || rep.Guards[0].Reason != string(contract.GuardClientBatchThreshold) ||
		rep.Guards[0].ConfirmationID == nil || *rep.Guards[0].ConfirmationID != gs[0].ConfirmationID || rep.Guards[0].DeleteCount != 55 {
		t.Fatalf("report %+v", rep)
	}
	// Other changes still sync; held deletes are not sent again.
	sent := countDeletes(a.st.requests())
	a.write("other.txt", "changed while the guard waits")
	a.flush()
	a.flush()
	if c.remoteContent("other.txt") != "changed while the guard waits" || countDeletes(a.st.requests()) != sent {
		t.Fatalf("deletes re-sent while held (%d → %d)", sent, countDeletes(a.st.requests()))
	}

	conf, err := c.base.ResolveGuard(gs[0].ConfirmationID, true)
	if err != nil || conf.ResolvedSeq == nil {
		t.Fatalf("confirm: %+v %v", conf, err)
	}
	a.s.OnGuardResolved(contract.GuardResolvedMsg{ConfirmationID: conf.ConfirmationID, Namespace: testNS, Decision: "confirmed", Seq: conf.ResolvedSeq})
	if err := a.s.WaitApplied(testCtx(t), testNS, *conf.ResolvedSeq); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "nothing waits any more", func() bool { return a.report().PendingUploads == 0 })
	a.flush()
	if rep := a.report(); rep.State != contract.SyncIdle || len(rep.Guards) != 0 {
		t.Fatalf("after confirmation: %+v", rep)
	}
	c.noEntry("bulk/f00.txt")
	c.mustEntry("bulk/f59.txt")
	b.apply()
	if b.exists("bulk/f00.txt") || !b.exists("bulk/f59.txt") {
		t.Fatal("confirmed deletes not applied on Beta")
	}
	if a.exists("bulk/f00.txt") {
		t.Fatal("a confirmed delete came back")
	}
}

func TestSyncMassDeleteGuardRejectedRestores(t *testing.T) {
	withoutBook(t, "with a Book no hub rejects deletes: TestManyDeletesComeBack")
	c, a, _ := syncedPair(t, bulkFiles("bulk", 60))
	a.remove("bulk")
	a.flush()
	gs := c.base.Guards()
	if len(gs) != 1 || gs[0].DeleteCount != 60 {
		t.Fatalf("guards %+v", gs)
	}
	if a.exists("bulk") {
		t.Fatal("held paths must stay as they are locally while pending")
	}
	conf, err := c.base.ResolveGuard(gs[0].ConfirmationID, false)
	if err != nil {
		t.Fatal(err)
	}
	a.s.OnGuardResolved(contract.GuardResolvedMsg{ConfirmationID: conf.ConfirmationID, Namespace: testNS, Decision: string(conf.State)})
	a.flush()
	for i := 0; i < 60; i++ {
		a.mustRead(fmt.Sprintf("bulk/f%02d.txt", i), fmt.Sprintf("content %d", i))
	}
	c.mustEntry("bulk/f00.txt")
	if rep := a.report(); len(rep.Guards) != 0 || rep.State != contract.SyncIdle {
		t.Fatalf("report %+v", rep)
	}
}

// Folders removed while the watcher runs: its partial scan lists the parent only, and a folder's
// recorded subtree goes with it in one recursive delete, not in a delete of the folder alone that
// the router refuses (dir_not_empty) and the device undoes by restoring the files. A folder above
// the threshold trips the client guard and stays deleted locally while the guard waits.
func TestSyncFolderDeletesSeenByTheWatcher(t *testing.T) {
	bothGuards(t, func(t *testing.T, held func(c *cluster, d *device) int) {
		c := newCluster(t)
		files := bulkFiles("bulk", 60)
		for i := 0; i < 3; i++ {
			files[fmt.Sprintf("small/s%d.txt", i)] = fmt.Sprintf("small %d", i)
		}
		a := c.device("Alpha", contract.DeviceLaptop, withWatcher(200*time.Millisecond), withFiles(files))
		a.flush()
		c.mustEntry("small/s2.txt")
		time.Sleep(300 * time.Millisecond) // let the watcher start
		a.remove("small")
		eventually(t, 15*time.Second, "the watcher to delete the folder small", func() bool {
			_, ok := c.entry("small")
			return !ok
		})
		var deletes []string
		for _, r := range a.st.requests() {
			for _, ch := range r.Changes {
				if ch.Op == contract.OpDelete {
					deletes = append(deletes, fmt.Sprintf("%s recursive=%v", ch.Path, ch.Recursive != nil && *ch.Recursive))
				}
			}
		}
		want := []string{"small recursive=true"}
		if hasBook(t) { // each path has a signature of its own
			want = []string{"small/s0.txt recursive=false", "small/s1.txt recursive=false", "small/s2.txt recursive=false", "small recursive=false"}
		}
		if !slices.Equal(deletes, want) {
			t.Fatalf("deletes sent %v, want %v", deletes, want)
		}
		a.flush()
		if a.exists("small") || len(c.remotePaths("small/")) != 0 {
			t.Fatalf("small came back (local %v, remote %v)", a.exists("small"), c.remotePaths("small/"))
		}

		a.remove("bulk")
		eventually(t, 15*time.Second, "the watcher to see that bulk is gone, and its deletes to wait", func() bool { return held(c, a) > 0 })
		// 63: the 60 files of bulk and the 3 of small, deleted within massDeleteWindowMs. On the device only those of bulk still wait.
		if n := held(c, a); n != 63 && !(hasBook(t) && n == 60) {
			t.Fatalf("%d wait", n)
		}
		c.mustEntry("bulk/f00.txt")
		a.flush()
		if a.exists("bulk") {
			t.Fatal("held paths must stay as they are locally while pending")
		}
	})
}

// A folder renamed on the device is a move (CR-35): its deletes pair with the puts of the same
// content, so neither the rename nor a later delete within massDeleteWindowMs is held.
func TestSyncMovesStayOutOfTheDeleteWindow(t *testing.T) {
	c, a, _ := syncedPair(t, bulkFiles("bulk", 60))
	if err := renameDir(a.abs("bulk"), a.abs("moved")); err != nil {
		t.Fatal(err)
	}
	a.flush()
	c.mustEntry("moved/f59.txt")
	c.noEntry("bulk/f00.txt")
	a.remove("other.txt")
	a.flush()
	c.noEntry("other.txt")
	if gs := c.base.Guards(); len(gs) != 0 {
		t.Fatalf("a move and one delete after it were held: %+v", gs)
	}
}

func TestSyncWindowedDeletesTripTheGuard(t *testing.T) {
	bothGuards(t, func(t *testing.T, held func(c *cluster, d *device) int) {
		c, a, _ := syncedPair(t, bulkFiles("bulk", 80))
		for i := 0; i < 30; i++ {
			a.remove(fmt.Sprintf("bulk/f%02d.txt", i))
		}
		a.flush()
		c.noEntry("bulk/f00.txt") // 30 ≤ 50: committed
		for i := 30; i < 55; i++ {
			a.remove(fmt.Sprintf("bulk/f%02d.txt", i))
		}
		a.flush()
		c.mustEntry("bulk/f30.txt") // 30 + 25 within massDeleteWindowMs > 50: held
		if held(c, a) == 0 {
			t.Fatal("nothing waits")
		}
	})
}

func TestSyncRootSuddenlyEmptyOrMissing(t *testing.T) {
	bothGuards(t, func(t *testing.T, held func(c *cluster, d *device) int) {
		c, a, _ := syncedPair(t, map[string]string{"a.txt": "a", "d/b.txt": "b"})
		a.remove("a.txt")
		a.remove("d")
		if _, err := a.s.Flush(testCtx(t), testNS); !contract.IsCode(err, contract.CodeInvalidState) {
			t.Fatalf("Flush of a suddenly empty root: %v", err)
		}
		if rep := a.report(); rep.State != contract.SyncPausedRootMissing || len(rep.Guards) != 1 || rep.Guards[0].Reason != "root_missing" {
			t.Fatalf("report %+v", rep)
		}
		c.mustEntry("a.txt")
		c.mustEntry("d/b.txt")
		if countDeletes(a.st.requests()) != 0 {
			t.Fatal("deletes committed for an empty root")
		}
		// An explicit rescan lifts the pause; the deletes are held.
		a.rescan()
		if held(c, a) == 0 {
			t.Fatal("nothing waits")
		}
		c.mustEntry("a.txt")

		// A missing root pauses everything until it is back.
		c2, x, _ := syncedPair(t, map[string]string{"keep.txt": "k"})
		moved := x.root + ".moved"
		if err := renameDir(x.root, moved); err != nil {
			t.Fatal(err)
		}
		if _, err := x.s.Flush(testCtx(t), testNS); !contract.IsCode(err, contract.CodeInvalidState) {
			t.Fatalf("Flush of a missing root: %v", err)
		}
		if rep := x.report(); rep.State != contract.SyncPausedRootMissing {
			t.Fatalf("report %+v", rep)
		}
		if err := renameDir(moved, x.root); err != nil {
			t.Fatal(err)
		}
		x.flush()
		c2.mustEntry("keep.txt")
		if rep := x.report(); rep.State != contract.SyncIdle {
			t.Fatalf("report after the root came back %+v", rep)
		}
	})
}

func TestSyncTreeIdentityChange(t *testing.T) {
	c, a, _ := syncedPair(t, map[string]string{"a.txt": "a", "d/b.txt": "b", "c.txt": "c"})
	// The folder is replaced by another one (restored from a backup, re-cloned): nothing in it is
	// taken as a delete, it is materialized again (state.md §9, CR-1).
	if err := renameDir(a.root, a.root+".old"); err != nil {
		t.Fatal(err)
	}
	a.mkdir("")
	a.write("c.txt", "different local content")
	a.flush()
	if countDeletes(a.st.requests()) != 0 {
		t.Fatal("deletes inferred across a tree identity change")
	}
	a.mustRead("a.txt", "a")
	a.mustRead("d/b.txt", "b")
	c.mustEntry("a.txt")
	if got := c.remoteContent("c.txt"); got != "c" {
		t.Fatalf("remote c.txt %q", got)
	}
	if _, content := c.conflictCopy("c.txt", "Alpha"); content != "different local content" {
		t.Fatalf("copy %q", content)
	}
}

func TestSyncPauseResume(t *testing.T) {
	c, a, _ := syncedPair(t, map[string]string{"a.txt": "a"})
	a.s.Pause(testNS, "user", time.Time{})
	if _, err := a.s.Flush(testCtx(t), testNS); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("Flush while paused: %v", err)
	}
	if rep := a.report(); rep.State != contract.SyncPaused {
		t.Fatalf("state %s", rep.State)
	}
	a.write("a.txt", "edited while paused")
	a.s.Resume(testNS)
	a.flush()
	if c.remoteContent("a.txt") != "edited while paused" {
		t.Fatal("not synced after resume")
	}
}

// A folder that already holds files when it is first linked (state.md §9): nothing is deleted on
// either side, equal files are adopted, different ones become conflict copies, extras upload.
func TestSyncInitialMaterializationKeepsLocalFiles(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("same.txt", "same")
	a.write("differs.txt", "remote version")
	a.write("only-remote.txt", "r")
	a.flush()
	b := c.device("Beta", contract.DeviceLaptop, withFiles(map[string]string{
		"same.txt": "same", "differs.txt": "local version", "only-local.txt": "l"}))
	b.flush()
	b.mustRead("same.txt", "same")
	b.mustRead("differs.txt", "remote version")
	b.mustRead("only-remote.txt", "r")
	b.mustRead("only-local.txt", "l")
	if got := c.remoteContent("only-local.txt"); got != "l" {
		t.Fatalf("only-local.txt %q", got)
	}
	cp, content := c.conflictCopy("differs.txt", "Beta")
	if content != "local version" {
		t.Fatalf("conflict copy %q", content)
	}
	b.mustRead(cp, "local version")
	if c.remoteContent("differs.txt") != "remote version" || c.mustEntry("same.txt").DeviceID != a.id {
		t.Fatal("Beta replaced remote versions")
	}
	if n := countDeletes(b.st.requests()); n != 0 {
		t.Fatalf("Beta committed %d deletes", n)
	}
	for _, p := range b.st.committedPaths() {
		if p == "same.txt" || p == "differs.txt" {
			t.Fatalf("Beta committed %s", p)
		}
	}
	a.apply()
	a.mustRead("only-local.txt", "l")
	a.mustRead(cp, "local version")
}

// A machine does not materialize a space larger than machineSpaceMaxPercent of its free space: the
// space pauses with space_too_large and explicit calls fail with insufficient_storage.
func TestSyncMachineSpaceTooLarge(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("big.bin", fmt.Sprintf("%01000d", 7))
	a.flush()
	var free atomic.Int64
	free.Store(1000 * 100 / contract.MachineSpaceMaxPercent / 2)
	old := diskFree
	diskFree = func(*localFS) (int64, error) { return free.Load(), nil }
	t.Cleanup(func() { diskFree = old })
	m := c.device("Mach", contract.DeviceMachine)
	_, err := m.s.Flush(testCtx(t), testNS)
	if !contract.IsCode(err, contract.CodeInsufficientStorage) {
		t.Fatalf("Flush: %v", err)
	}
	if _, err := m.s.Apply(testCtx(t), testNS); !contract.IsCode(err, contract.CodeInsufficientStorage) {
		t.Fatalf("Apply: %v", err)
	}
	if m.exists("big.bin") {
		t.Fatal("materialized despite the free space")
	}
	if st := m.s.Status()[0]; st.LastError == nil || st.LastError.Code != contract.CodeInsufficientStorage {
		t.Fatalf("status %+v", st)
	}
	// It looks at its disk again and again, and asks nobody while that is still too full.
	asked := m.st.indexCalls()
	look := func() (reason string) {
		m.onEngine(func(_ context.Context, e *engine) error {
			if wait := e.nextWake().Sub(e.clock().Now()); wait > contract.RootLookIntervalMs*time.Millisecond {
				t.Errorf("the next look is in %v", wait)
			}
			e.lookForRoom()
			reason = e.pausedReason()
			return nil
		})
		return reason
	}
	if got := look(); got != string(contract.PausedSpaceTooLarge) || m.st.indexCalls() != asked {
		t.Fatalf("without room: paused %q, and the hub was asked %d times", got, m.st.indexCalls()-asked)
	}
	// Room again: it takes the folder by itself.
	free.Store(1 << 40)
	if got := look(); got != "" {
		t.Fatalf("with room: still paused, %q", got)
	}
	m.flush()
	m.mustRead("big.bin", fmt.Sprintf("%01000d", 7))
	// Laptops never check.
	free.Store(1)
	l := c.device("Lap", contract.DeviceLaptop)
	l.flush()
	l.mustRead("big.bin", fmt.Sprintf("%01000d", 7))
}
