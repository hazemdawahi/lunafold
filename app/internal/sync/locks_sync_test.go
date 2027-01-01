package sync

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestSyncLockedPathsWait(t *testing.T) {
	withoutBook(t, "with one no lock moves a file (TestHubLocksAFileForAYear)")
	c, a, _ := syncedPair(t, map[string]string{"locked.txt": "v0", "free.txt": "v0"})
	other := c.base.As("dev_other", "Other")
	ctx := context.Background()
	l, err := other.AcquireLock(ctx, testNS, contract.CreateLockRequest{Path: "locked.txt", Reason: contract.LockReasonUser})
	if err != nil {
		t.Fatal(err)
	}
	a.write("locked.txt", "alpha edit")
	a.write("free.txt", "alpha edit")
	a.rescan()
	if c.remoteContent("free.txt") != "alpha edit" || c.remoteContent("locked.txt") != "v0" {
		t.Fatal("a lock must hold only the locked path (state.md §11)")
	}
	if st := a.s.Status()[0]; st.PendingUploads != 1 {
		t.Fatalf("status %+v", st)
	}
	if got := a.s.PendingPaths(testNS); !slices.Equal(got, []string{"locked.txt"}) {
		t.Fatalf("pending %v", got)
	}
	// Nothing is retried until the lock goes away.
	n := len(a.st.requests())
	a.rescan()
	if len(a.st.requests()) != n {
		t.Fatal("a commit was retried against a known lock")
	}
	if err := other.ReleaseLock(ctx, testNS, l.LockID, false); err != nil {
		t.Fatal(err)
	}
	a.s.OnLockChanged(contract.LockChangedMsg{Namespace: testNS, Path: "locked.txt"})
	eventually(t, 10*time.Second, "the unlocked change to be committed", func() bool {
		return c.remoteContent("locked.txt") == "alpha edit"
	})
	// The router holds the commit before the engine publishes the status of the round that sent it.
	eventually(t, 10*time.Second, "no pending upload in the status once the change is committed", func() bool {
		return a.s.Status()[0].PendingUploads == 0
	})

	// A flush turns a lock-blocked change into a conflict copy listed in pendingPaths (CR-16).
	if _, err := other.AcquireLock(ctx, testNS, contract.CreateLockRequest{Path: "locked.txt", Reason: contract.LockReasonUser}); err != nil {
		t.Fatal(err)
	}
	a.write("locked.txt", "edit at handoff")
	a.flush()
	cp, content := c.conflictCopy("locked.txt", "Alpha")
	if content != "edit at handoff" {
		t.Fatalf("copy %q", content)
	}
	a.mustRead("locked.txt", "alpha edit")
	if got := a.s.PendingPaths(testNS); !slices.Contains(got, cp) {
		t.Fatalf("pending %v, want the copy %s", got, cp)
	}
}

func TestSyncOfficeOwnerFilesTakeLocks(t *testing.T) {
	c, a, _ := syncedPair(t, map[string]string{"report.docx": "doc", "sheet.ods": "ods"})
	a.write("~$report.docx", "owner")
	a.write(".~lock.sheet.ods#", "owner")
	a.flush()
	c.noEntry("~$report.docx")
	locks, err := c.base.Locks(context.Background(), testNS, "")
	if err != nil {
		t.Fatal(err)
	}
	var held []string
	for _, l := range locks {
		if l.Holder.ID == "dev_alpha" && l.Reason == contract.LockReasonOpenInApp {
			held = append(held, l.Path)
		}
	}
	slices.Sort(held)
	if !slices.Equal(held, []string{"report.docx", "sheet.ods"}) {
		t.Fatalf("locks %+v", locks)
	}
	// The holder's own commits pass its lock.
	a.write("report.docx", "saved by the app")
	a.flush()
	if c.remoteContent("report.docx") != "saved by the app" {
		t.Fatal("own lock blocked the commit")
	}
	a.remove("~$report.docx")
	a.remove(".~lock.sheet.ods#")
	a.flush()
	locks, _ = c.base.Locks(context.Background(), testNS, "")
	for _, l := range locks {
		if strings.HasPrefix(l.Holder.ID, "dev_alpha") {
			t.Fatalf("lock not released: %+v", l)
		}
	}
}
