package sync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const marker = "MARKER of the hub"

// plants has the hub invent a file that nobody signed.
func (c *cluster) plants(p string) {
	c.t.Helper()
	c.base.SetUnchecked(true)
	defer c.base.SetUnchecked(false)
	c.commitAs("wss_owner", "Hub", c.fileChange(p, marker, contract.BaseAny()))
}

func (d *device) walked() bool {
	due, err := d.s.engine(testNS).stamps.recoverDue()
	return err == nil && !due
}

// afterRecovery is a computer that began a new first list with `--recover`, and whose walk over the hub went through once.
func afterRecovery(t *testing.T, protected bool) (c *cluster, a, n *device) {
	c = newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	s := c.device("gpu-box", contract.DeviceMachine)
	s.write("app/main.go", "of before")
	if protected {
		s.write("app/.mcp.json", "{}")
	}
	s.flush()
	s.stop()
	old.stop()
	c.signs.takeOff(old.id, s.id)
	n = c.device("Beta", contract.DeviceLaptop)
	a = c.device("Alpha", contract.DeviceLaptop, withBefore(recovered(old)))
	eventually(t, 30*time.Second, "the first walk", func() bool { return a.exists("app/main.go") && a.walked() })
	a.flush()
	return c, a, n
}

func (d *device) wantNothingOfTheHub(p string) {
	d.t.Helper()
	d.apply()
	d.rescan()
	d.flush()
	if got, there := d.read(p); there {
		d.t.Errorf("SILENT: %s is on %s with %q, and no machine of the list made it", p, d.name, got)
	}
	if e, ok := d.c.entry(p); ok && e.Signed != nil {
		d.t.Errorf("%s of the hub is signed by %s now", p, e.Signed.By)
	}
}

// The person's answer to one protected file, days later, is a yes to this file and to nothing that the hub invented meanwhile.
func TestAttackAfterTheReview(t *testing.T) {
	c, a, b := afterRecovery(t, true)
	if n := len(a.s.Reviews(testNS)); n != 1 {
		t.Fatalf("%d wait for review", n)
	}
	c.plants("app/build.sh")
	a.wantNothingOfTheHub("app/build.sh") // the control: before the answer the door holds
	if t.Failed() {
		t.Fatal("not by the walk")
	}
	if err := a.s.AcceptReview(testCtx(t), testNS, "app/.mcp.json"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 30*time.Second, "his file", func() bool { return a.exists("app/.mcp.json") && a.walked() })
	a.wantNothingOfTheHub("app/build.sh")
	b.apply()
	b.wantNothingOfTheHub("app/build.sh")
}

// The yes to a protected file is for what the hub had when the person took it over, not for what it shows there after his yes.
func TestAttackAnotherTextAfterTheYes(t *testing.T) {
	c, a, _ := afterRecovery(t, true)
	r := a.s.Reviews(testNS)
	if len(r) != 1 {
		t.Fatalf("%d wait for review", len(r))
	}
	c.plants("app/.mcp.json")
	c.plants("app/main.go")
	a.apply()
	if copies := a.conflictCopies("app", "main.go"); len(copies) > 0 {
		t.Fatalf("not by the walk: %q", copies)
	}
	if err := a.s.AcceptReviewOf(testCtx(t), r[0]); err != nil {
		t.Logf("the yes: %v", err)
	}
	eventually(t, 30*time.Second, "the walk", a.walked)
	a.apply()
	a.flush()
	if got, _ := a.read("app/.mcp.json"); got == marker {
		t.Errorf("SILENT: the protected file has the text that the hub made up after the person was asked")
	}
	if got, _ := a.read("app/main.go"); got != "of before" {
		t.Errorf("main.go is %q", got)
	}
	for _, p := range a.conflictCopies("app", "main.go") {
		got, _ := a.read(p)
		t.Errorf("SILENT: %s is in the folder with %q", p, got)
	}
}

// A server's protected file waits for a yes, and the server left the list before it came.
func TestAttackAYesAfterTheSignerLeft(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	a, s := c.device("Alpha", contract.DeviceLaptop), c.device("gpu-box", contract.DeviceMachine)
	a.write("app/main.go", "mine")
	a.flush()
	s.apply()
	s.write("app/.mcp.json", "{}")
	s.flush()
	a.apply()
	if len(a.s.Reviews(testNS)) != 1 {
		t.Fatalf("reviews %+v", a.s.Reviews(testNS))
	}
	s.stop()
	c.signs.takeOff(a.id, s.id)
	err := a.s.AcceptReview(testCtx(t), testNS, "app/.mcp.json")
	t.Logf("the yes: %v, there %v, still asked %d, noted %q", err, a.exists("app/.mcp.json"), len(a.s.Reviews(testNS)), a.whyNot("app/.mcp.json"))
	if err == nil && !a.exists("app/.mcp.json") {
		t.Error("SILENT: his yes went well, and nothing came")
	}
}

// A piece that the hub does not give keeps the walk open for as long as the hub likes.
func TestAttackWhileOnePathIsStuck(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	s := c.device("gpu-box", contract.DeviceMachine)
	s.write("app/main.go", "of before")
	s.write("app/held.txt", "a text whose piece the hub holds back")
	s.flush()
	s.stop()
	old.stop()
	c.signs.takeOff(old.id, s.id)
	sha := c.mustEntry("app/held.txt").Chunks[0].SHA256
	a := c.device("Alpha", contract.DeviceLaptop)
	a.stop()
	recovered(old)(a)
	a.lie(func(l *lies) {
		l.piece = func(id string, b []byte) []byte {
			if id == sha {
				return []byte(strings.Repeat("x", len(b)))
			}
			return b
		}
	})
	a.start()
	eventually(t, 30*time.Second, "the end of the first walk", func() bool {
		var w recoverWork
		a.inEngine(func(e *engine) { _, _ = e.stamps.getWork(keyRecover, &w) })
		return a.exists("app/main.go") && w.Stuck
	})
	t.Logf("held.txt here %v, due %v", a.exists("app/held.txt"), !a.walked())
	c.plants("app/build.sh")
	for range 5 {
		_, _ = a.s.Apply(testCtx(t), testNS)
		_ = a.s.Rescan(testCtx(t), testNS)
		a.inEngine(func(e *engine) { e.keeps.at = time.Time{} })
		time.Sleep(200 * time.Millisecond)
	}
	if got, there := a.read("app/build.sh"); there {
		t.Errorf("SILENT: app/build.sh is on %s with %q", a.name, got)
	}
}

// The word of `--recover` stays on the disk for good: a sync state that begins anew takes all that the hub has on that day.
func TestAttackAfterTheSyncStateWasLost(t *testing.T) {
	c, a, _ := afterRecovery(t, false)
	c.plants("app/build.sh")
	a.wantNothingOfTheHub("app/build.sh")
	if t.Failed() {
		t.Fatal("not by the walk")
	}
	a.stop()
	if err := os.Remove(filepath.Join(a.stateDir, "sync.db")); err != nil {
		t.Fatal(err)
	}
	a.start()
	eventually(t, 30*time.Second, "the walk", a.walked)
	a.wantNothingOfTheHub("app/build.sh")
}

// walOf the hub: a storage whose answer for the -wal at one number is another one.
type otherWal struct {
	contract.Storage
	wal  string
	says func() (contract.Entry, error)
}

func (o otherWal) EntryAt(ctx context.Context, ns, p string, seq int64) (contract.Entry, error) {
	if p == o.wal {
		return o.says()
	}
	return o.Storage.EntryAt(ctx, ns, p, seq)
}

// A database whose signed change says that it has a -wal never comes back without a word about it.
func TestAttackARestoreWithoutTheWal(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.putDB(shopDB, "1", "2")
	a.flush()
	v := c.at(shopDB)[0]
	if !v.Entry.Wal {
		t.Fatal("its change does not say that it has a -wal")
	}
	a.stop()
	for _, p := range []string{shopDB, shopWal, shopDB + "-shm"} {
		_ = os.Remove(a.abs(p))
	}
	p := a.past()
	p.Storage = otherWal{a.st, shopWal, func() (contract.Entry, error) {
		return contract.Entry{}, contract.NewError(contract.CodeNotFound, "none")
	}}
	_, _, err := p.File(testCtx(t), shopDB, *v.Entry, v.Seq, nil)
	if err == nil && a.exists(shopDB) && !a.exists(shopWal) {
		t.Error("SILENT: File says that it is back, and its last rows are missing")
	}
	_ = os.Remove(a.abs(shopDB))
	left, err := p.Folder(testCtx(t), []PastItem{{*v.Entry, v.Seq}})
	if err == nil && len(left) == 0 && a.exists(shopDB) && !a.exists(shopWal) {
		t.Error("SILENT: Folder says that all is back, and its last rows are missing")
	}
}

// An older signed -wal with the number of the newer database.
func TestAttackARestoreWithAnotherWal(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.putDB(shopDB, "1", "2")
	a.flush()
	a.putDB(shopDB, "3", "4")
	a.flush()
	dbs, wals := c.at(shopDB), c.at(shopWal)
	if len(dbs) != 2 || len(wals) != 2 {
		t.Fatalf("%d and %d versions", len(dbs), len(wals))
	}
	a.stop()
	gone := func() {
		for _, p := range []string{shopDB, shopWal, shopDB + "-shm"} {
			_ = os.Remove(a.abs(p))
		}
	}
	gone()
	old, err := c.base.EntryAt(testCtx(t), testNS, shopWal, wals[0].Seq) // a list names no pieces
	if err != nil {
		t.Fatal(err)
	}
	old.Version = dbs[1].Entry.Version
	p := a.past()
	p.Storage = otherWal{a.st, shopWal, func() (contract.Entry, error) { return old, nil }}
	mixed := func(how string, err error) {
		x, _ := a.read(shopDB)
		w, _ := a.read(shopWal)
		t.Logf("%s: %v, the newer database %v, the older -wal %v", how, err, x == dbText("3"), w == walText("1", "2"))
		if x == dbText("3") && w == walText("1", "2") {
			t.Errorf("SILENT: %s put the rows of an older version beside the database", how)
		}
		if x == "" && w != "" {
			t.Errorf("%s left a -wal without its database", how)
		}
	}
	_, _, err = p.File(testCtx(t), shopDB, *dbs[1].Entry, dbs[1].Seq, nil)
	mixed("File", err)
	gone()
	left, err := p.Folder(testCtx(t), []PastItem{{*dbs[1].Entry, dbs[1].Seq}, {old, dbs[1].Seq}})
	mixed("Folder", errors.Join(err, leftErr(left)))
}

func leftErr(left []PastLeft) (err error) {
	for _, l := range left {
		err = errors.Join(err, l.Err)
	}
	return err
}
