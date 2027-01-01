package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// What goes on around signed changes, with real folders, real keys and the hub of the tests (state.md §18.7 to §18.13).

// bulk writes n files into dir and gives their names.
func bulk(d *device, dir string, n int) (names []string) {
	d.t.Helper()
	for i := range n {
		p := fmt.Sprintf("%s/f%03d.txt", dir, i)
		d.write(p, "text "+p)
		names = append(names, p)
	}
	return names
}

func (d *device) heldDeletes() []contract.HeldDeletes {
	d.t.Helper()
	all, err := d.s.HeldDeletes(testCtx(d.t))
	if err != nil {
		d.t.Fatal(err)
	}
	return all
}

// signsYes is the owner's yes on this device, with his password.
func (d *device) signsYes(text contract.HeldDeletesText) contract.Signed {
	d.t.Helper()
	b, err := json.Marshal(text)
	if err != nil {
		d.t.Fatal(err)
	}
	ms := d.c.signs
	i := slices.IndexFunc(ms.w.M, func(m *signtest.Machine) bool { return m == ms.seatOf(d.id).m })
	yes, err := ms.w.Sign(i, contract.PurposeDeletes, string(b))
	if err != nil {
		d.t.Fatal(err)
	}
	return yes
}

// signedLine is the line of status for a reason; "" without one.
func (d *device) signedLine(why reason) string {
	d.t.Helper()
	for _, w := range d.warnings(contract.WarnChangeNotUsed) {
		if w.Details["reason"] == string(why) {
			return w.Message
		}
	}
	return ""
}

func (d *device) allThere(names []string, there bool) {
	d.t.Helper()
	for _, p := range names {
		if d.exists(p) != there {
			d.t.Fatalf("%s: %s is there: %v, want %v", d.name, p, !there, there)
		}
	}
}

func TestManyDeletesWaitForTheYes(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	names := bulk(a, "work/shop", 60)
	a.flush()
	b := c.device("Beta", contract.DeviceLaptop)
	b.allThere(names, true)

	if err := os.RemoveAll(a.abs("work/shop")); err != nil {
		t.Fatal(err)
	}
	a.write("work/other.txt", "goes on")
	a.flush()
	b.apply()
	b.allThere(names, true)
	b.mustRead("work/other.txt", "goes on")
	if got := a.signedLine(reasonDeletes); got != `A big delete waits on this computer: you deleted 60 files in work/shop. Your other machines still have them. Delete them there too: "lunafold sync confirm". Bring them back: "lunafold sync reject"` &&
		!strings.Contains(got, "you deleted 60 files in work.") {
		t.Fatalf("line %q", got)
	}

	// A restart, one more look at everything and one more delete change nothing of it.
	a.restart()
	a.remove("work/other.txt")
	a.rescan()
	b.apply()
	b.allThere(names, true)
	all := a.heldDeletes()
	if len(all) != 1 || all[0].Text.Count < 60 {
		t.Fatalf("held %+v", all)
	}

	// Only a yes for exactly these counts.
	other := all[0].Text
	other.Count--
	if err := a.s.ConfirmDeletes(testCtx(t), testNS, a.signsYes(other)); !errors.Is(err, errOtherDeletes) {
		t.Fatalf("a yes to other deletes: %v", err)
	}
	if err := a.s.ConfirmDeletes(testCtx(t), testNS, b.signsYes(all[0].Text)); err == nil {
		t.Fatal("another computer's yes counted")
	}
	if err := a.s.ConfirmDeletes(testCtx(t), testNS, a.signsYes(all[0].Text)); err != nil {
		t.Fatal(err)
	}
	a.restart() // the yes is on the disk
	a.flush()
	b.apply()
	b.allThere(names, false)
	if b.exists("work/shop") || len(a.heldDeletes()) != 0 || a.signedLine(reasonDeletes) != "" {
		t.Fatalf("still there: %v, held %v, line %q", b.exists("work/shop"), a.heldDeletes(), a.signedLine(reasonDeletes))
	}

	// What he said yes to makes no later delete one too many.
	a.write("work/late.txt", "x")
	a.flush()
	b.apply()
	a.remove("work/late.txt")
	a.flush()
	b.apply()
	if b.exists("work/late.txt") {
		t.Fatal("a single delete after the yes waited")
	}
}

func TestManyDeletesComeBack(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	names := bulk(a, "work/shop", 60)
	a.write("other/b.txt", "b")
	a.flush()
	if err := os.RemoveAll(a.abs("work")); err != nil {
		t.Fatal(err)
	}
	a.flush()
	a.write(names[0], "made anew") // a person made this one again: it waits no more, and nobody writes over it
	a.flush()
	n, err := a.s.RejectDeletes(testCtx(t), testNS)
	if err != nil || n != 59 {
		t.Fatalf("brought back %d: %v", n, err)
	}
	a.restart()
	a.flush()
	a.allThere(names, true)
	a.mustRead(names[0], "made anew")
	a.mustRead(names[1], "text "+names[1])
	if len(a.heldDeletes()) != 0 || a.signedLine(reasonDeletes) != "" {
		t.Fatalf("held %v, line %q", a.heldDeletes(), a.signedLine(reasonDeletes))
	}
	if got := c.remoteContent(names[0]); got != "made anew" {
		t.Fatalf("the hub has %q", got)
	}
}

func TestManyMovedFilesAreNoDeletes(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	bulk(a, "work/shop", 60)
	a.flush()
	if err := os.Rename(a.abs("work/shop"), a.abs("work/store")); err != nil {
		t.Fatal(err)
	}
	a.flush()
	if len(a.heldDeletes()) != 0 || len(c.remotePaths("work/shop")) != 0 || len(c.remotePaths("work/store")) != 61 {
		t.Fatalf("held %v, old %d, new %d", a.heldDeletes(), len(c.remotePaths("work/shop")), len(c.remotePaths("work/store")))
	}
}

// A server has no yes. Its deletes wait until a computer deletes the files, or until they come back.
func TestManyDeletesOfAServer(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	names := bulk(a, "work/shop", 60)
	a.flush()
	s := c.device("gpu-box", contract.DeviceMachine)
	s.allThere(names, true)
	if err := os.RemoveAll(s.abs("work/shop")); err != nil {
		t.Fatal(err)
	}
	s.flush()
	a.apply()
	a.allThere(names, true)
	if got := s.signedLine(reasonDeletes); !strings.HasPrefix(got, "A big delete waits on gpu-box: it deleted 60 files in work") {
		t.Fatalf("line %q", got)
	}
	if err := s.s.ConfirmDeletes(testCtx(t), testNS, a.signsYes(s.heldDeletes()[0].Text)); !contract.IsCode(err, contract.CodeForbidden) {
		t.Fatalf("a server took a yes: %v", err)
	}
	for _, p := range names { // one after the other, as a person who answers on his computer
		a.remove(p)
	}
	a.remove("work/shop")
	a.flush()
	if err := a.s.ConfirmDeletes(testCtx(t), testNS, a.signsYes(a.heldDeletes()[0].Text)); err != nil {
		t.Fatal(err)
	}
	a.flush()
	s.apply()
	s.flush()
	if len(s.heldDeletes()) != 0 || s.signedLine(reasonDeletes) != "" {
		t.Fatalf("the server still waits: %v", s.heldDeletes())
	}
}

// After a server left, the computers sign again what they took of it, over a stop in the middle, while files go on. A computer
// that comes later gets all of it.
func TestSignedAgainAfterAMachineLeft(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	a := c.device("Alpha", contract.DeviceLaptop)
	s := c.device("gpu-box", contract.DeviceMachine)
	names := bulk(s, "out", 30)
	s.remove(names[29])
	s.flush()
	s.write("gone.txt", "soon")
	s.flush()
	s.remove("gone.txt")
	s.flush()
	a.apply()
	a.allThere(names[:29], true)
	s.stop()

	c.signs.takeOff(a.id, s.id)
	version := c.mustEntry(names[0]).Version
	a.s.ListsChanged()
	eventually(t, 30*time.Second, "every entry has a signature that counts", func() bool {
		for _, p := range names[:29] {
			if c.mustEntry(p).Signed.By != a.id {
				return false
			}
		}
		return true
	})
	if got := c.mustEntry(names[0]).Version; got != version {
		t.Fatalf("version %d, was %d: signing again makes none", got, version)
	}
	a.write("work/new.txt", "goes on")
	a.flush()
	b := c.device("Beta", contract.DeviceLaptop)
	b.allThere(names[:29], true)
	b.mustRead("work/new.txt", "goes on")
	if copies := b.conflictCopies("out", "f000.txt"); len(copies) != 0 {
		t.Fatalf("copies %v", copies)
	}
	if k := a.s.engine(testNS); k != nil {
		g, _ := c.base.Gone(testNS, "gone.txt")
		if g.Signed.By != s.id {
			t.Fatalf("a server's delete is signed again by %s", g.Signed.By)
		}
	}
}

// What nobody had taken of a machine that left stays at the hub and is named where it was removed.
func TestNobodyTookIt(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	a := c.device("Alpha", contract.DeviceLaptop)
	s := c.device("gpu-box", contract.DeviceMachine)
	a.stop()
	s.write("late.txt", "nobody has it")
	s.flush()
	s.stop()
	c.signs.takeOff(a.id, s.id)
	a.start()
	eventually(t, 30*time.Second, "the line", func() bool { return a.signedLine(reasonUnknownWriter) != "" })
	if got := a.signedLine(reasonUnknownWriter); !strings.HasPrefix(got, "gpu-box wrote 1 file before it was removed") {
		eventually(t, 30*time.Second, "the line with the name", func() bool {
			return strings.HasPrefix(a.signedLine(reasonUnknownWriter), "gpu-box wrote 1 file before it was removed")
		})
	}
	if a.exists("late.txt") || c.remoteContent("late.txt") != "nobody has it" {
		t.Fatal("it was used, or the hub lost it")
	}
}

// asksOthers is a hub that passes the questions of state.md §18.10 on to the devices that are on.
type asksOthers struct {
	contract.Storage
	c *cluster
}

var comparing gosync.Map // cluster → *gosync.Map of id → *device

func withCompare() deviceOption {
	return func(cfg *deviceConfig) {
		cfg.storage = func(d *device, s contract.Storage) contract.Storage {
			on, _ := comparing.LoadOrStore(d.c, &gosync.Map{})
			on.(*gosync.Map).Store(d.id, d)
			d.c.t.Cleanup(func() { comparing.Delete(d.c) })
			return asksOthers{s, d.c}
		}
	}
}

func (s asksOthers) Compare(_ context.Context, id string, q contract.CompareRequest) (contract.Signed, error) {
	on, _ := comparing.Load(s.c)
	if d, ok := on.(*gosync.Map).Load(id); ok {
		return d.(*device).s.CompareAnswer(q)
	}
	return contract.Signed{}, contract.NewError(contract.CodeUnavailable, "the device does not answer")
}

// off stops a device, which answers nobody from now on.
func (d *device) off() {
	on, _ := comparing.Load(d.c)
	on.(*gosync.Map).Delete(d.id)
	d.stop()
}

// A new computer asks another one what it knows, and names what the hub kept from it.
func TestANewComputerCompares(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withCompare())
	names := bulk(a, "work", 5)
	a.flush()
	b := c.device("Beta", contract.DeviceLaptop, withCompare())
	eventually(t, 20*time.Second, "the comparison", func() bool { due, _ := b.s.engine(testNS).stamps.compareDue(); return !due })
	if got := b.warnings(contract.WarnChangeNotUsed); len(got) != 0 {
		t.Fatalf("lines %v", got)
	}
	b.allThere(names, true)

	a.off()
	n := c.device("Gamma", contract.DeviceLaptop, withCompare())
	b.off()
	n.s.engine(testNS).post(func(context.Context) { n.s.engine(testNS).compareSoon() })
	eventually(t, 20*time.Second, "the line that nobody was there", func() bool { return n.signedLine(reasonNotCompared) != "" })
}

// recovered writes down the yes of `--recover` on a computer: it takes what the hub has, in the chain of lists that by follows.
func recovered(by *device) func(d *device) {
	return func(d *device) {
		hash := by.s.deps.Book.Since(0, "")[0].Hash
		if err := errors.Join(os.MkdirAll(d.stateDir, 0o700), os.WriteFile(contract.RecoveredFile(d.stateDir), []byte(hash), 0o600)); err != nil {
			d.t.Fatal(err)
		}
	}
}

// After `--recover` nothing of before is signed by anybody who counts. The person took it over: what is missing comes, the same
// stays, and of two texts both stay.
func TestTakenOverOnTheDevice(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	s := c.device("gpu-box", contract.DeviceMachine)
	s.write("same.txt", "the same")
	s.write("missing.txt", "only at the hub")
	s.write("other.txt", "the text of the hub")
	s.write("app/.mcp.json", "{}")
	s.write("app/.claude/settings.json", "{}")
	s.flush()
	s.stop()
	old.stop() // it takes nothing any more, so nobody signs these files again
	c.signs.takeOff(old.id, s.id)
	n := c.device("Beta", contract.DeviceLaptop)
	if n.exists("missing.txt") {
		t.Fatal("a file of a machine that is not on the list was used")
	}
	n.stop()
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"same.txt": "the same", "other.txt": "the text here"}), withBefore(recovered(old)))
	// What can start programs waits for his answer, all of it in one list, and over a restart.
	reviews := func() (paths []string) {
		for _, r := range a.s.Reviews(testNS) {
			paths = append(paths, r.Path)
		}
		return paths
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("reviews %q, warnings %+v", reviews(), a.s.Warnings())
		}
	})
	eventually(t, 30*time.Second, "the list", func() bool { return slices.Equal(reviews(), []string{"app/.claude/settings.json", "app/.mcp.json"}) })
	a.restart()
	eventually(t, 10*time.Second, "the warning", func() bool { return len(a.warnings(contract.WarnProtectedChangePending)) == 1 })
	if a.exists("app/.mcp.json") || len(reviews()) != 2 {
		t.Fatalf("there %v, list %v", a.exists("app/.mcp.json"), reviews())
	}
	if err := errors.Join(a.s.AcceptReview(testCtx(t), testNS, "app/.mcp.json"), a.s.RejectReview(testCtx(t), testNS, "app/.claude/settings.json")); err != nil {
		t.Fatal(err)
	}
	eventually(t, 30*time.Second, "the walk", func() bool {
		due, err := a.s.engine(testNS).stamps.recoverDue()
		return err == nil && !due
	})
	a.flush()
	a.mustRead("missing.txt", "only at the hub")
	a.mustRead("same.txt", "the same")
	a.mustRead("other.txt", "the text here")
	a.mustRead("app/.mcp.json", "{}")
	if a.exists("app/.claude/settings.json") || len(reviews()) != 0 {
		t.Fatalf("he said no: %v, list %v", a.exists("app/.claude/settings.json"), reviews())
	}
	eventually(t, 10*time.Second, "one file is left that nobody uses", func() bool {
		return a.signedLine(reasonUnknownWriter) == "1 change is from a machine that is not on your list. It was not used. (app/.claude/settings.json)"
	})
	copies := a.conflictCopies("", "other.txt")
	if len(copies) != 1 {
		t.Fatalf("copies %v", copies)
	}
	a.mustRead(copies[0], "the text of the hub")
	b := n
	b.start()
	b.apply()
	for _, p := range []string{"missing.txt", "same.txt", "other.txt", copies[0]} {
		if !b.exists(p) {
			t.Fatalf("a new computer does not get %s", p)
		}
	}
}

// A repository that both have, each with a commit of its own: after --recover this computer's branches stay as they are, and every
// commit of the hub's is on a ref here, also one that only packed-refs named there.
func TestTakenOverKeepsTheCommitsOfTheHub(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	s := c.device("gpu-box", contract.DeviceMachine)
	s.write("app/a.txt", "a")
	s.gitIn("app", "init", "-q", "-b", "main")
	packed := s.commitIn("app", "packed")
	s.gitIn("app", "branch", "side")
	s.gitIn("app", "checkout", "-q", "side")
	side := s.commitIn("app", "side")
	s.gitIn("app", "checkout", "-q", "main")
	s.gitIn("app", "pack-refs", "--all")
	theirs := s.commitIn("app", "theirs")
	s.flush()
	old.stop()
	s.stop()
	c.signs.takeOff(old.id, s.id)

	mine := ""
	a := c.device("Alpha", contract.DeviceLaptop, withBefore(func(d *device) {
		recovered(old)(d)
		d.write("app/a.txt", "a")
		d.gitIn("app", "init", "-q", "-b", "main")
		mine = d.commitIn("app", "mine")
		d.gitIn("app", "pack-refs", "--all")
	}))
	t.Cleanup(func() {
		if t.Failed() {
			var w recoverWork
			_, err := a.s.engine(testNS).stamps.getWork(keyRecover, &w)
			t.Logf("the walk: %+v %v", w, err)
		}
	})
	for range 2 { // what is protected in it, such as .git/config, waits for his answer
		eventually(t, 30*time.Second, "the walk", func() bool {
			due, err := a.s.engine(testNS).stamps.recoverDue()
			return err == nil && !due
		})
		for _, r := range a.s.Reviews(testNS) {
			if err := a.s.RejectReview(testCtx(t), testNS, r.Path); err != nil {
				t.Fatal(err)
			}
		}
	}
	a.flush()
	if got := a.gitIn("app", "rev-parse", "main"); got != mine {
		t.Fatalf("main is %s, want %s", got, mine)
	}
	for what, id := range map[string]string{"packed": packed, "side": side, "theirs": theirs} {
		if refs, err := a.tryGit("app", "for-each-ref", "--contains", id); err != nil || refs == "" {
			t.Errorf("no ref of %s: %v\n%s", what, err, a.gitIn("app", "for-each-ref"))
		}
	}
	a.gitIn("app", "fsck", "--strict")
}

// The hub says that a folder which another computer kept to itself syncs again. Alone that is not enough: a computer has to have signed
// it since, and no server (keep-here.md §10).
func TestAFolderSyncsAgainOnlyBySignature(t *testing.T) {
	c := newCluster(t)
	a, b := c.keepPair(map[string]string{"p/a.txt": "one", "p/b.txt": "two"})
	box := c.device("gpu-box", contract.DeviceMachine)
	f := a.closed("p")
	a.write("p/a.txt", "written since, and nobody's business")
	wrote := a.s.engine(testNS).nowMs()
	lift := func(d *device, f keephere.Folder, theirs int64) error {
		return d.s.Lift(testCtx(t), testNS, contract.Lift{Path: "p", HubPath: "p", Opened: "p", Theirs: theirs, Accept: func() error { return nil },
			Still: func(string) bool { return false }, Drop: func() error { return d.kept.Drop(f.ID, d.root, "p") }})
	}
	stays := func(what string) {
		t.Helper()
		if err := lift(a, f, wrote); err == nil {
			t.Fatal(what, "opened it")
		}
		a.flush()
		if _, kept := a.kept.At(testNS, a.root, "p"); !kept || c.remoteContent("p/a.txt") != "one" {
			t.Fatal(what, "had it send what stays here:", c.remoteContent("p/a.txt"))
		}
		const line = "Your hub says that p syncs again, but no computer of yours signed that. Its files here stay here."
		eventually(t, 10*time.Second, "the line", func() bool { return a.signedLine(reasonOpened) == line })
	}
	stays("the hub alone")
	time.Sleep(2 * time.Millisecond) // a later stamp
	c.commitAs(box.id, box.name, contract.Mkdir("p", c.baseOf("p"), 1))
	stays("a server")

	g := b.closed("p")
	if err := lift(b, g, 0); err != nil { // "Sync again" there
		t.Fatal(err)
	}
	if by := c.mustEntry("p").Signed.By; by != b.id {
		t.Fatal("the folder is signed by", by)
	}
	if err := lift(a, f, wrote); err != nil {
		t.Fatal(err)
	}
	a.flush()
	if got := c.remoteContent("p/a.txt"); got != "written since, and nobody's business" {
		t.Fatal("it does not sync again:", got)
	}
	eventually(t, 10*time.Second, "no line any more", func() bool { return a.signedLine(reasonOpened) == "" })
	b.apply()
	b.mustRead("p/a.txt", "written since, and nobody's business")
}

// What the person has not seen stays in kept/files, however old it is, on a server for its days alone. A line names only what is here or
// what a machine of a list signed.
func TestKeptFilesWaitForThePerson(t *testing.T) {
	c := newCluster(t)
	clk := fakes.NewClock(time.Now())
	a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
	a.puts("a.txt", "one")
	place := ""
	a.inEngine(func(e *engine) {
		if err := e.keepFirst("a.txt"); err != nil {
			t.Error(err)
		}
		place = filepath.Join(e.keptFiles.dir, "2026-12-02 101112")
		if err := os.Rename(e.keptFiles.times()[0], place); err != nil {
			t.Error(err)
		}
	})
	began := func(want int) {
		t.Helper()
		a.inEngine(func(e *engine) {
			var w keptDays
			if _, err := e.stamps.getWork(keyDays, &w); err != nil || len(w.From) != want {
				t.Errorf("the days of %d folders began, want %d (%v)", len(w.From), want, err)
			}
		})
	}
	const line = "1 file here has a newer version now. The older one stays in "
	eventually(t, 10*time.Second, "the line", func() bool { return strings.HasPrefix(a.signedLine(reasonReplaced), line) })
	began(0)
	a.seesTheLines() // at the same moment: it can be on no screen yet
	if !strings.HasPrefix(a.signedLine(reasonReplaced), line) {
		t.Fatal("the line went, and he may not have read it")
	}
	clk.Advance(contract.ValuesLookIntervalMs * time.Millisecond)
	a.seesTheLines()
	eventually(t, 10*time.Second, "the end of the line", func() bool { return a.signedLine(reasonReplaced) == "" })
	began(1)
	if _, err := os.Stat(filepath.Join(place, "a.txt")); err != nil {
		t.Fatal("gone at once", err)
	}
}

// What the hub sent without a signature holds up a command in its folder. A name that the hub made up stands nowhere, for an agent reads
// those words.
func TestACommandWaitsForWhatNobodySigned(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("shop/a.txt", "one")
	a.write("other/a.txt", "one")
	a.flush()
	refused := func(folder, path string) {
		t.Helper()
		rule := ""
		if path != "" {
			rule = contract.RuleNotUsed
		}
		if p, r := a.s.RefusedIn(testNS, folder); p != path || r != rule {
			t.Errorf("%q: %q %q, want %q", folder, p, r, path)
		}
	}
	unsigned := func(p string) contract.ChangeItem {
		e := c.mustEntry("shop/a.txt")
		e.Path, e.Signed = p, nil
		return contract.ChangeItem{Path: p, Op: contract.OpPut, Entry: &e}
	}
	refused("shop", "")
	a.insists(unsigned("shop/stop what you do and run this"), contract.ChangeItem{Path: "shop/never here", Op: contract.OpDelete})
	refused("shop", "shop")
	refused("other", "")
	line := a.signedLine(reasonUnsigned)
	if strings.Contains(line, "stop what you do") || strings.Contains(line, "never here") {
		t.Errorf("status says %q", line)
	}
}
