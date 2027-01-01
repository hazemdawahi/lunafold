package sync

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// signedRequests are the commits of d since n, each looked at as the hub gets it: one path a change, all of them signed by d.
func signedRequests(d *device, n int) []contract.CommitRequest {
	d.t.Helper()
	reqs := d.st.requests()[n:]
	for _, req := range reqs {
		if o := req.Options; o != nil && (o.AutoParents != nil && *o.AutoParents) {
			d.t.Errorf("a commit asks for more than its signatures: %+v", o)
		}
		for _, c := range req.Changes {
			if c.Signed == nil || c.Signed.By != d.id || c.Signed.Stamp <= c.Signed.Before || c.Recursive != nil && *c.Recursive {
				d.t.Errorf("%s %s goes up without a good signature of its own: %+v", c.Op, c.Path, c)
			}
		}
	}
	return reqs
}

func steps(reqs []contract.CommitRequest) (out []string) {
	for _, req := range reqs {
		for _, c := range req.Changes {
			out = append(out, string(c.Op)+" "+c.Path)
		}
	}
	return out
}

// Each change has a signature of its own: a new folder, also one that no file of the round names, and each entry of a deleted one, the
// deepest first. A file that moved is there under its new name before the old one goes.
func TestSignedEachPathByItself(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	n := len(a.st.requests())
	a.write("shop/src/lib/a.txt", "a")
	a.write("shop/src/b.txt", "b")
	a.flush()
	for _, p := range []string{"shop", "shop/src", "shop/src/lib", "shop/src/lib/a.txt", "shop/src/b.txt"} {
		if en := c.mustEntry(p); en.Signed == nil {
			t.Errorf("%s has no signature", p)
		}
	}
	signedRequests(a, n)

	n = len(a.st.requests())
	if err := os.Rename(a.abs("shop/src/b.txt"), a.abs("shop/a-new-name.txt")); err != nil {
		t.Fatal(err)
	}
	a.flush()
	if got, want := steps(signedRequests(a, n)), []string{"put shop/a-new-name.txt", "delete shop/src/b.txt"}; !slices.Equal(got, want) {
		t.Errorf("a renamed file went as %q, want %q", got, want)
	}

	n = len(a.st.requests())
	a.remove("shop/src")
	a.flush()
	want := []string{"delete shop/src/lib/a.txt", "delete shop/src/lib", "delete shop/src"}
	if got := steps(signedRequests(a, n)); !slices.Equal(got, want) {
		t.Errorf("a folder went as %q, want %q", got, want)
	}
	if g, ok := c.base.Gone(testNS, "shop/src/lib/a.txt"); !ok || g.Signed.By != a.id {
		t.Errorf("the hub keeps %+v of the delete", g)
	}
}

// A name that differs only in case: the old one has to go first, or the hub refuses the new one.
func TestSignedDeleteThatFreesAName(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	e := a.s.engine(testNS)
	list := []change{
		{path: "new", op: contract.OpMkdir, phase: phaseMain}, {path: "new/x", op: contract.OpPut, phase: phaseMain},
		{path: "New/x", op: contract.OpDelete, phase: phaseMain}, {path: "New", op: contract.OpDelete, kind: contract.EntryDir, phase: phaseMain},
		{path: "old.txt", op: contract.OpDelete, phase: phaseMain},
	}
	if err := e.call(testCtx(t), func(context.Context) error { e.newNamesFirst(list); return nil }); err != nil {
		t.Fatal(err)
	}
	sortChanges(list)
	var got []string
	for _, c := range list {
		got = append(got, string(c.op)+" "+c.path)
	}
	if want := []string{"delete New/x", "delete New", "mkdir new", "put new/x", "delete old.txt"}; !slices.Equal(got, want) {
		t.Errorf("sent as %q, want %q", got, want)
	}
}

// The hub stored a commit, and the device died before it could write that down. What was written since goes on top of its own change:
// no conflict copy with itself.
func TestSignedOwnChangeAfterAKill(t *testing.T) {
	for _, tc := range []struct {
		name string
		then func(d *device)
		want string // "": the file is gone
	}{
		{"nothing since", func(*device) {}, "two"},
		{"written again", func(d *device) { d.write("shop/a.txt", "three, on top of two") }, "three, on top of two"},
		{"deleted", func(d *device) { d.remove("shop/a.txt") }, ""},
		{"another computer went on top of it", func(d *device) {
			d.c.commitAs("dev_beta", "Beta", d.c.fileChange("shop/a.txt", "of beta", contract.BaseVersion(d.c.mustEntry("shop/a.txt").Version)))
		}, "of beta"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dead atomic.Bool
			saveGate = func(string) bool { return !dead.Load() } // before any engine runs, and taken away after the last one stopped
			t.Cleanup(func() { saveGate = nil })
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			a.write("shop/a.txt", "one")
			a.flush()
			a.st.mu.Lock()
			a.st.onCommitted = func(contract.CommitRequest, contract.CommitResult) { dead.Store(true) }
			a.st.mu.Unlock()
			a.write("shop/a.txt", "two")
			a.flush()
			a.stop()
			died := dead.Swap(false)
			a.st.mu.Lock()
			a.st.onCommitted = nil
			a.st.mu.Unlock()
			if !died || c.remoteContent("shop/a.txt") != "two" {
				t.Fatal("the hub has not stored the second text")
			}
			tc.then(a)
			a.start()
			a.flush()
			if got := a.conflictCopies("shop", "a.txt"); len(got) != 0 {
				t.Errorf("a conflict copy with itself: %q", got)
			}
			if tc.want == "" {
				c.noEntry("shop/a.txt")
				if a.exists("shop/a.txt") {
					t.Error("the deleted file is back")
				}
				return
			}
			a.mustRead("shop/a.txt", tc.want)
			if got := c.remoteContent("shop/a.txt"); got != tc.want {
				t.Errorf("the hub has %q, want %q", got, tc.want)
			}
		})
	}
}

// A commit that got no answer goes again as the very same bytes: the same key and the same signatures.
func TestSignedSameBytesAgain(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	var tries int
	r.d.hook(func(st *testStorage) {
		st.onCommit = func(contract.CommitRequest) error {
			if tries++; tries <= 2 {
				return routerDown()
			}
			return nil
		}
	})
	n := len(r.d.st.requests())
	r.d.write("shop/a.txt", "a")
	for range 3 {
		_, _ = r.d.s.Flush(r.ctx, testNS)
	}
	reqs := signedRequests(r.d, n)
	if len(reqs) != 3 {
		t.Fatalf("%d commits, want 3", len(reqs))
	}
	first, _ := contract.Marshal(reqs[0])
	for _, req := range reqs[1:] {
		if again, _ := contract.Marshal(req); string(again) != string(first) {
			t.Errorf("sent again as\n%s\nand first as\n%s", again, first)
		}
	}
	if got := r.c.remoteContent("shop/a.txt"); got != "a" {
		t.Errorf("the hub has %q", got)
	}
}

// Two machines wrote the same text: only K moves, on the one that came second, and its next change goes on top of it.
func TestSignedSameTextOnTwoMachines(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	a.write("shop/a.txt", "the same")
	b.write("shop/a.txt", "the same")
	a.flush()
	b.flush()
	if got := b.conflictCopies("shop", "a.txt"); len(got) != 0 {
		t.Fatalf("the same text made copies: %q", got)
	}
	n := len(b.st.requests())
	b.write("shop/a.txt", "next")
	b.flush()
	reqs := signedRequests(b, n)
	if len(reqs) != 1 {
		t.Errorf("the next change took %d commits", len(reqs))
	}
	if got := c.remoteContent("shop/a.txt"); got != "next" {
		t.Errorf("the hub has %q", got)
	}
}

// What nobody of the list signed is no conflict with anything: the change goes again on top of it.
func TestSignedOnTopOfWhatNobodySigned(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("shop/a.txt", "one")
	a.flush()
	was := c.mustEntry("shop/a.txt")
	c.base.SetUnchecked(true)
	if _, err := c.base.As("dev_nobody", "Nobody").Commit(testCtx(t), testNS, contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()),
		Changes: []contract.Change{c.fileChange("shop/a.txt", "from nobody", contract.BaseVersion(was.Version))}}); err != nil {
		t.Fatal(err)
	}
	c.base.SetUnchecked(false)
	a.write("shop/a.txt", "two")
	a.flush()
	if got := a.conflictCopies("shop", "a.txt"); len(got) != 0 {
		t.Errorf("copies: %q", got)
	}
	a.mustRead("shop/a.txt", "two")
	if got := c.remoteContent("shop/a.txt"); got != "two" {
		t.Errorf("the hub has %q", got)
	}
}

// Nothing is signed on top of what this version cannot read (state.md §18.12): the edit waits here and counts as not sent, also over
// a restart, and everything else goes on.
func TestSignedNothingOnTopOfTheUnread(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("shop/a.txt", "one")
	a.write("shop/b.txt", "one")
	a.flush()
	newer := c.mustEntry("shop/a.txt")
	sg := *newer.Signed
	sg.Format, sg.Before, sg.Stamp = sg.Format+1, sg.Stamp, sg.Stamp+1
	newer.Signed, newer.Version = &sg, newer.Version+1
	a.shows("shop/a.txt", shown{entry: &newer})
	a.wantNot("shop/a.txt", reasonFormat)
	a.restart()
	a.write("shop/a.txt", "two")
	a.write("shop/b.txt", "two")
	n := len(a.st.requests())
	_, _ = a.s.Flush(testCtx(t), testNS)
	if got := steps(signedRequests(a, n)); !slices.Equal(got, []string{"put shop/b.txt"}) {
		t.Errorf("sent: %q", got)
	}
	if got := a.s.UnsentPaths(testNS); !slices.Contains(got, "shop/a.txt") {
		t.Errorf("not sent: %q", got)
	}
	a.mustRead("shop/a.txt", "two")
}

// Alpha deletes a file that Beta wrote anew, and Beta hears it when its text goes up, so that stays. The line breaks before the hub has it, and
// Beta's person puts the older text back. That one is no older than the delete: it goes up, and Alpha has the file again.
func TestSignedOldTextAfterADeleteThatDidNotCount(t *testing.T) {
	for _, over := range []struct {
		name string
		then func(b *device)
	}{{"at once", func(*device) {}}, {"after a new start", func(b *device) { b.restart() }}} {
		t.Run(over.name, func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
			a.write("shop/a.txt", "one")
			a.write("shop/b.txt", "stays")
			rounds(2, a, b)
			b.write("shop/a.txt", "two")
			asked := 0
			b.onCommit(func(contract.CommitRequest) error {
				if asked++; asked > 1 {
					return contract.NewError(contract.CodeUnavailable, "the line is cut")
				}
				a.remove("shop/a.txt") // after Beta's pull, so the hub's answer to this very commit says it
				a.flush()
				return nil
			})
			if _, err := b.s.Flush(testCtx(t), testNS); err == nil || asked < 2 {
				t.Fatalf("Beta asked %d times, and says %v", asked, err)
			}
			b.onCommit(nil)
			over.then(b)
			b.write("shop/a.txt", "one")
			rounds(2, b, a)
			if got := c.remoteContent("shop/a.txt"); got != "one" {
				t.Errorf("the hub has %q", got)
			}
			for _, d := range []*device{a, b} {
				d.mustRead("shop/a.txt", "one")
				if got := d.conflictCopies("shop", "a.txt"); len(got) != 0 {
					t.Errorf("%s has copies: %q", d.name, got)
				}
			}
		})
	}
}

// More deletes than one commit takes, and more folders than are named: single deletes, cut where the hub's limit is.
func TestSignedFolderOfManyCommits(t *testing.T) {
	if testing.Short() {
		t.Skip("1,300 files")
	}
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	for i := range 1300 {
		a.write(fmt.Sprintf("shop/d%02d/f%04d.txt", i%40, i), fmt.Sprint(i))
	}
	n := len(a.st.requests())
	a.flush()
	made := 0
	for _, req := range signedRequests(a, n) {
		if len(req.Changes) > contract.CommitMaxChanges {
			t.Errorf("a commit of %d changes", len(req.Changes))
		}
		made += len(req.Changes)
	}
	if want := 1300 + 40 + 1; made != want {
		t.Errorf("%d changes for %d entries", made, want)
	}
}

// A database and its -wal have one stamp, also when only one of the two files changed.
func TestSignedDatabaseHasOneStamp(t *testing.T) {
	c, a, _ := two(t, nil)
	same := func(when string) {
		t.Helper()
		db, wal := c.mustEntry("shop/app.db"), c.mustEntry("shop/app.db-wal")
		if db.Signed == nil || wal.Signed == nil || db.Signed.Stamp != wal.Signed.Stamp || db.Signed.By != wal.Signed.By {
			t.Errorf("%s: the stamps are %+v and %+v", when, db.Signed, wal.Signed)
		}
	}
	a.putDB("shop/app.db", "1", "2")
	a.flush()
	same("new")
	a.write("shop/app.db-wal", walText("1", "2, 3"))
	a.flush()
	same("the -wal changed")
	if err := os.Truncate(a.abs("shop/app.db-wal"), 0); err != nil {
		t.Fatal(err)
	}
	n := len(a.st.requests())
	a.flush()
	got := steps(signedRequests(a, n))
	slices.Sort(got)
	if want := "delete shop/app.db-wal, put shop/app.db"; strings.Join(got, ", ") != want {
		t.Errorf("an emptied -wal went as %q, want %q", got, want)
	}
}

// Another computer adds a file to the folder and changes one in it right before the deletes arrive: both stay everywhere, the rest goes,
// and the person is told. A second delete of the folder, which saw them, takes them too.
func TestSignedFolderDeleteKeepsWhatItNeverSaw(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"d/a.txt": "a0", "d/b.txt": "b0", "d/sub/c.txt": "c0", "other.txt": "o"})
	var once gosync.Once
	b.st.onCommit = func(contract.CommitRequest) error {
		once.Do(func() {
			c.commitAs("dev_gamma", "Gamma", c.fileChange("d/new.txt", "gamma new", contract.BaseAbsent()),
				c.fileChange("d/a.txt", "gamma edit", contract.BaseAny()))
		})
		return nil
	}
	n := len(b.st.requests())
	b.remove("d")
	b.flush()
	signedRequests(b, n)
	b.flush()
	a.apply()
	if got, want := c.remotePaths("d"), []string{"d", "d/a.txt", "d/new.txt"}; !slices.Equal(got, want) {
		t.Fatalf("the hub has %q, want %q", got, want)
	}
	for _, d := range []*device{a, b} {
		d.mustRead("d/new.txt", "gamma new")
		d.mustRead("d/a.txt", "gamma edit")
		if d.exists("d/b.txt") || d.exists("d/sub") {
			t.Errorf("%s: what was deleted of d is still there: %v", d.name, d.names("d"))
		}
	}
	if _, told := keptWarn(b, "d/a.txt"); !told {
		t.Errorf("nobody is told that d/a.txt is back: %+v", b.report().Warnings)
	}
	if st := b.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Errorf("status %+v", st)
	}

	b.remove("d")
	b.flush()
	a.apply()
	if got := c.remotePaths("d"); len(got) != 0 || a.exists("d") {
		t.Errorf("after the second delete the hub has %q, and it is at Alpha: %v", got, a.exists("d"))
	}
	if w, told := keptWarn(b, "d/a.txt"); told {
		t.Errorf("the warning stayed: %+v", w)
	}
}

// The hub refuses the delete of a folder that got a file meanwhile, and names nothing: once that file is here, the warning has its name.
func TestSignedFolderDeleteNamesWhatKeptIt(t *testing.T) {
	c, _, b := syncedPair(t, map[string]string{"d/b.txt": "b0", "other.txt": "o"})
	var once gosync.Once
	b.st.onCommit = func(contract.CommitRequest) error {
		once.Do(func() {
			c.commitAs("dev_gamma", "Gamma", c.fileChange("d/new.txt", "gamma new", contract.BaseAbsent()))
		})
		return nil
	}
	b.remove("d")
	b.flush()
	b.flush()
	b.mustRead("d/new.txt", "gamma new")
	if b.exists("d/b.txt") {
		t.Error("d/b.txt was deleted, and is here")
	}
	if kept, told := keptWarning(b, "d"); !told || !slices.Equal(kept, []string{"d/new.txt"}) {
		t.Errorf("d stays for d/new.txt, and the warning has %q (%v): %+v", kept, told, b.report().Warnings)
	}
}

// Another computer writes into a folder whose deletes wait for the yes: its file stays after the yes, on all of them.
func TestSignedHeldFolderDeleteKeepsWhatCameLater(t *testing.T) {
	c, a, b := syncedPair(t, bulkFiles("bulk", 60))
	a.remove("bulk")
	a.flush()
	c.commitAs("dev_gamma", "Gamma", c.fileChange("bulk/late.txt", "late", contract.BaseAbsent()))
	a.flush()
	held := a.heldDeletes()
	if len(held) != 1 || held[0].Text.Count != 60 {
		t.Fatalf("held: %+v", held)
	}
	c.mustEntry("bulk/f00.txt")
	if err := a.s.ConfirmDeletes(testCtx(t), testNS, a.signsYes(held[0].Text)); err != nil {
		t.Fatal(err)
	}
	a.flush()
	b.apply()
	if got, want := c.remotePaths("bulk"), []string{"bulk", "bulk/late.txt"}; !slices.Equal(got, want) {
		t.Fatalf("the hub has %q, want %q", got, want)
	}
	for _, d := range []*device{a, b} {
		d.mustRead("bulk/late.txt", "late")
		if n := d.names("bulk"); len(n) != 1 {
			t.Errorf("%s: bulk holds %v, want late.txt only", d.name, n)
		}
	}
}

// A server that is taken off had deleted a file. A computer that was off then has the file still: it goes up once more, and it is there
// again on the computer that had taken the delete.
func TestSignedDeleteOfAServerThatLeft(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	s := c.device("gpu-box", contract.DeviceMachine)
	a.write("d/a.txt", "of Alpha")
	a.write("d/b.txt", "stays")
	a.flush()
	b.apply()
	s.apply()
	b.stop()
	s.remove("d/a.txt")
	s.flush()
	a.apply()
	if a.exists("d/a.txt") {
		t.Fatal("the delete did not come while the server was on the list")
	}
	s.stop()
	c.signs.takeOff(a.id, s.id)
	a.s.ListsChanged()
	eventually(t, 30*time.Second, "the delete counts for nothing", func() bool {
		k, err := a.s.engine(testNS).stamps.at("d/a.txt")
		return err == nil && !k.is()
	})
	b.start()
	eventually(t, 30*time.Second, "the file is back", func() bool {
		b.flush()
		a.apply()
		return a.exists("d/a.txt")
	})
	for _, d := range []*device{a, b} {
		d.mustRead("d/a.txt", "of Alpha")
		d.wantTexts("d", map[string]int{"of Alpha": 1, "stays": 1})
	}
}

// What a machine wrote that is taken off now, and nobody took: a server with an older text, or with a change of its own, sends nothing over it. A
// computer keeps the other text first and sends its own, and then the server's change goes up too.
func TestSignedServerSendsNothingOverAMachineThatLeft(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	a := c.device("Alpha", contract.DeviceLaptop)
	old := c.device("old-box", contract.DeviceMachine)
	s := c.device("gpu-box", contract.DeviceMachine)
	for _, p := range []string{"d/a.txt", "d/b.txt"} {
		a.write(p, "first of "+p)
	}
	a.flush()
	old.apply()
	s.apply()
	a.stop()
	s.stop()
	for _, p := range []string{"d/a.txt", "d/b.txt"} {
		old.write(p, "late in "+p)
	}
	old.flush()
	old.stop()
	c.signs.takeOff(a.id, old.id)

	s.start()
	s.apply()
	s.write("d/b.txt", "the server's own")
	s.write("d/new.txt", "goes on")
	for range 3 {
		s.flush()
		s.rescan()
	}
	for _, p := range []string{"d/a.txt", "d/b.txt"} {
		if got := c.remoteContent(p); got != "late in "+p {
			t.Errorf("the server wrote %q over %s of a machine that left", got, p)
		}
	}
	s.mustRead("d/a.txt", "first of d/a.txt")
	s.mustRead("d/b.txt", "the server's own")
	if got := c.remoteContent("d/new.txt"); got != "goes on" {
		t.Errorf("another file waits with it: %q", got)
	}

	a.start()
	eventually(t, 60*time.Second, "a computer's text is there, then the server's", func() bool {
		a.flush()
		s.flush()
		a.apply()
		return c.remoteContent("d/a.txt") == "first of d/a.txt" && textsIn(t, a.abs("d"))["the server's own"] > 0
	})
	kept := a.keptIn()
	for _, p := range []string{"d/a.txt", "d/b.txt"} {
		if kept["late in "+p] == 0 {
			t.Errorf("the late text of %s is not kept: %v", p, kept)
		}
	}
}

// BenchmarkFirstCopyUp is the first copy of 20,000 small files up to a hub in this process, with signatures and without. The network,
// which takes most of the time of a real one, is not in it.
func BenchmarkFirstCopyUp(b *testing.B) {
	for _, name := range []string{"unsigned", "signed"} {
		b.Run(name, func(b *testing.B) {
			if name == "unsigned" {
				withoutBook(b, "what the signatures cost")
			}
			for b.Loop() {
				b.StopTimer()
				c := newCluster(b)
				a := c.device("Alpha", contract.DeviceLaptop)
				for i := range 20_000 {
					a.write(fmt.Sprintf("shop/dir%03d/file%05d.txt", i%200, i), fmt.Sprintf("the text of file %d\n", i))
				}
				b.StartTimer()
				a.flush()
				b.StopTimer()
				if n := len(c.remotePaths("shop")); n < 20_200 {
					b.Fatalf("the hub has %d of it", n)
				}
				a.stop()
				b.StartTimer()
			}
		})
	}
}
