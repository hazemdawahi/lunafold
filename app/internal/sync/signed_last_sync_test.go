package sync

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// reconnects gives d the storage h over a new connection, without a restart of the program.
func (d *device) reconnects(h *fakes.Storage) {
	d.t.Helper()
	d.inEngine(func(*engine) { d.st.Storage = h.As(d.id, d.name) })
	w, _ := d.router.Welcome()
	w.ServerTime++
	d.router.SetWelcome(w)
	d.s.OnHead(testNS, h.Head(testNS))
}

// The hub's storage goes back while Gamma is off or not connected, and the others write until its numbers are past the ones that Gamma
// knows, at the one it knows, or not that far. Gamma finds it out in its first pull, and compares.
func TestTheHubWentBackWhileOneWasOff(t *testing.T) {
	for _, off := range []bool{true, false} {
		for what, past := range map[string]int64{"its number is higher again": 3, "its number is the same again": 0, "its number is lower": -2} {
			t.Run(map[bool]string{true: "off, ", false: "not connected, "}[off]+what, func(t *testing.T) {
				c, a, b := withPlan(t)
				g := c.device("Gamma", contract.DeviceLaptop, withCompare())
				g.apply()
				was := c.base.Copy()
				for i := range 8 {
					a.puts(fmt.Sprintf("work/lost%d.txt", i), "x")
				}
				b.apply()
				g.apply()
				g.mustRead("work/lost7.txt", "x")
				g.puts("work/mine.txt", "of Gamma")
				knew := c.base.Head(testNS)
				if off {
					g.stop()
				}

				c.base = was
				b.on(was)
				b.puts("work/early.txt", "early")
				b.puts(plan, "two")
				for i := 0; was.Head(testNS) < knew+past; i++ {
					b.puts(fmt.Sprintf("work/late%d.txt", i), "late")
				}
				if off {
					g.on(was)
				} else {
					g.reconnects(was)
				}
				g.apply()
				g.mustRead("work/early.txt", "early")
				g.mustRead(plan, "two")
				eventually(t, 20*time.Second, "Gamma at rest", func() bool { return g.report().State == contract.SyncIdle })
				rounds(3, g, b)
				b.mustRead("work/mine.txt", "of Gamma") // it went up again
				b.mustRead("work/lost7.txt", "x")
				g.mustRead("work/lost7.txt", "x")
			})
		}
	}
}

// Gamma sent a file and stopped before it read its own commit in the feed. Then the hub's storage went back to right before that commit.
func TestTheHubForgotTheLastCommit(t *testing.T) {
	c, a, _ := withPlan(t)
	g := c.device("Gamma", contract.DeviceLaptop)
	g.apply()
	was := c.base.Copy()
	g.st.onCommitted = func(contract.CommitRequest, contract.CommitResult) {
		g.st.Storage.FailNext("Changes", contract.NewError(contract.CodeUnavailable, ""))
	}
	g.write("work/mine.txt", "of Gamma")
	_, _ = g.s.Flush(testCtx(t), testNS)
	g.st.onCommitted = nil
	g.stop()
	c.base = was
	a.on(was)
	a.puts("work/other.txt", "other")
	a.puts("work/more.txt", "more")
	g.on(was)
	rounds(2, g, a)
	a.mustRead("work/mine.txt", "of Gamma")
}

// The hub stores what Alpha signs again of a server that left, and then its storage goes back to before that. Alpha has not read that commit
// in the feed. It finds out all the same and signs once more, so Beta, which never had the file, gets it.
func TestTheHubForgotWhatWasSignedAgain(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	a, box := c.device("Alpha", contract.DeviceLaptop), c.device("gpu-box", contract.DeviceMachine)
	a.puts("work/a.txt", "one")
	box.apply()
	box.puts("work/made.txt", "made")
	rounds(2, a)
	a.mustRead("work/made.txt", "made")
	box.stop()
	c.signs.takeOff(a.id, box.id)
	was, once := c.base.Copy(), false
	a.st.mu.Lock()
	a.st.onCommitted = func(req contract.CommitRequest, _ contract.CommitResult) {
		if !once && slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return c.Path == "work/made.txt" }) {
			once = true
			c.base.GoBack(was)
		}
	}
	a.st.mu.Unlock()
	a.signsNow(t)
	a.reconnects(c.base)
	b := c.device("Beta", contract.DeviceLaptop)
	rounds(3, a, b)
	b.mustRead("work/made.txt", "made")
	if by := c.mustEntry("work/made.txt").Signed.By; !once || by != a.id {
		t.Errorf("signed by %s at the hub (it went back: %v)", by, once)
	}
}

// The hub's storage goes back to before a change that Alpha sent, takes another one of Alpha, and then is what it was after the first. Its feed
// shows again what Alpha knows, so only the number of the second change says that this one is not there: Alpha had passed it, or the hub's
// last number is a lower one now.
func TestAChangeBetweenTwoStatesOfTheHub(t *testing.T) {
	for others, what := range map[int]string{0: "its number was given before", 2: "others wrote meanwhile"} {
		t.Run(what, func(t *testing.T) {
			c, a, b := withPlan(t)
			before := c.base.Copy()
			a.puts("work/first.txt", "first")
			after, sent := c.base.Copy(), false
			again := func() { // the connection broke, and is there again
				w, _ := a.router.Welcome()
				w.ServerTime++
				a.router.SetWelcome(w)
			}
			a.st.mu.Lock()
			a.st.onCommitCtx = func(_ context.Context, req contract.CommitRequest) error {
				if !sent && slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return c.Path == "work/second.txt" }) {
					c.base.GoBack(before)
					for i := range others {
						c.commitAs("dev_other", "Other", c.fileChange(fmt.Sprintf("work/other%d.txt", i), "other", contract.BaseAbsent()))
					}
					again()
				}
				return nil
			}
			a.st.onCommitted = func(req contract.CommitRequest, _ contract.CommitResult) {
				if !sent && slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return c.Path == "work/second.txt" }) {
					sent = true
					c.base.GoBack(after)
					again()
				}
			}
			a.st.mu.Unlock()
			a.puts("work/second.txt", "second")
			rounds(3, a, b)
			b.mustRead("work/first.txt", "first")
			b.mustRead("work/second.txt", "second")
			if !sent {
				t.Error("the hub did not go back")
			}
		})
	}
}

// The same once more, and Alpha had noticed that the hub went back before it sent the second change. Its next pull asks the hub that is what it
// was after the others' changes, and the connection to that one is not known yet. Another record has the number of the second change there.
func TestAPullBeforeTheNewConnection(t *testing.T) {
	c, a, b := withPlan(t)
	before := c.base.Copy()
	a.puts("work/first.txt", "first")
	b.apply()
	for i := range 4 {
		b.puts(fmt.Sprintf("work/other%d.txt", i), "other")
	}
	after, sent := c.base.Copy(), false
	c.base.GoBack(before)
	a.st.mu.Lock()
	a.st.onCommitted = func(req contract.CommitRequest, res contract.CommitResult) {
		if !sent && slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return c.Path == "work/second.txt" }) {
			sent = true
			if res.Seq > after.Head(testNS) {
				t.Errorf("the second change has the number %d, and the hub goes to %d", res.Seq, after.Head(testNS))
			}
			c.base.GoBack(after)
		}
	}
	a.st.mu.Unlock()
	a.write("work/second.txt", "second")
	a.reconnects(c.base)
	a.flush()
	a.apply()
	a.reconnects(c.base)
	rounds(3, a, b)
	b.mustRead("work/first.txt", "first")
	b.mustRead("work/second.txt", "second")
	if !sent {
		t.Error("the hub did not go back")
	}
}

// An ordinary start, and a new connection, ask the hub for one page of the feed that holds one change, and never for the index.
func TestWhatAnOrdinaryStartAsks(t *testing.T) {
	c, a, b := withPlan(t)
	b.puts("work/b.txt", "b")
	a.apply()
	a.stop()
	pages := 0
	a.st.onChanges = func() { pages++ }
	checked := func(e *engine) bool { return e.checkedAt.Load() == e.s.id.welcomeAt() }
	quiet := func(what string) {
		t.Helper()
		eventually(t, 20*time.Second, what, func() (ok bool) { a.inEngine(func(e *engine) { ok = checked(e) }); return ok })
		a.inEngine(func(*engine) {
			if pages != 1 {
				t.Errorf("%s: %d pages of the feed, not 1", what, pages)
			}
			pages = 0
		})
		a.st.mu.Lock()
		defer a.st.mu.Unlock()
		if a.st.indexes != 0 {
			t.Errorf("%s: %d questions for the index", what, a.st.indexes)
		}
	}
	a.st.indexes = 0
	a.begin()
	quiet("a start")
	a.reconnects(c.base)
	quiet("a new connection")
}

// The feed does not reach back to the last record any more, as in a folder where nothing changed for a month: that costs one listing, not
// one at each start.
func TestTheLastRecordIsNotKeptAnyMore(t *testing.T) {
	_, a, b := withPlan(t)
	a.stop()
	expired := func() { a.st.Storage.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "")) }
	expired()
	expired() // and right after the listing
	a.st.indexes = 0
	a.start()
	a.apply()
	if a.st.indexes == 0 {
		t.Error("the index was not listed")
	}
	a.inEngine(func(e *engine) {
		if e.meta.Last.Seq != 0 {
			t.Error("a record that the hub does not have is known", e.meta.Last)
		}
	})
	a.st.indexes = 0
	a.restart()
	if a.st.indexes != 0 {
		t.Errorf("the index was listed again at the next start, %d pages", a.st.indexes)
	}
	b.puts("work/b.txt", "b")
	a.apply()
	a.inEngine(func(e *engine) {
		if e.meta.Last.Seq == 0 {
			t.Error("the next change is not the last record")
		}
	})
}

// A branch waits for its commit, which git threw away here before the branch came. Then the feed does not reach back far enough, so the
// whole list is read, and the line breaks at a file that comes before the branch. The branch was in hand by then, and the feed does not
// bring it again.
func TestAListThatIsCutForgetsNoBranch(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Other")
	mac, other := r.devs[0], r.devs[1]
	const branch = ".git/refs/heads/main"
	id := mac.commit("work")
	away := contract.NewError(contract.CodeUnavailable, "the hub is away")
	mac.onCommit(func(req contract.CommitRequest) error {
		if slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return c.Path == branch }) {
			return away
		}
		return nil
	})
	if _, err := mac.s.Flush(testCtx(t), testNS); err == nil {
		t.Fatal("the branch went up with its commit")
	}
	mac.onCommit(nil)
	other.apply()
	if !other.exists(objectPath(id)) {
		t.Fatal("the commit did not come before its branch")
	}
	other.git("prune", "--expire=now")
	mac.flush()
	other.apply()
	other.inEngine(func(e *engine) {
		if _, waits := e.deferred[branch]; !waits {
			t.Error("the branch does not wait for its commit")
		}
	})
	mac.puts("more.txt", "more\n") // it comes before the branch, which is not reached
	other.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "the feed begins later"))
	other.st.FailNext("GetBlob", away)
	if _, err := other.s.Apply(testCtx(t), testNS); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatal("the list was read to its end:", err)
	}
	r.settle()
	r.want(map[string]string{"main": id})
	other.mustRead("more.txt", "more\n")
}

// A computer reads what a server wrote before it takes it off the list, and the hub's storage went back since its last pull: it reads that
// too, whatever the numbers say.
func TestReadChangesAfterTheHubWentBack(t *testing.T) {
	c, a, b := withPlan(t)
	was := c.base.Copy()
	for i := range 4 {
		a.puts(fmt.Sprintf("work/lost%d.txt", i), "x")
	}
	knew := c.base.Head(testNS)
	c.base = was
	b.on(was)
	b.puts("work/early.txt", "early")
	for i := 0; was.Head(testNS) <= knew; i++ {
		b.puts(fmt.Sprintf("work/late%d.txt", i), "late")
	}
	a.inEngine(func(*engine) { a.st.Storage = was.As(a.id, a.name) })
	b.stop()
	a.st.mu.Lock()
	a.st.indexes = 0
	a.st.mu.Unlock()
	if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	a.st.mu.Lock()
	asked := a.st.indexes
	a.st.mu.Unlock()
	if asked == 0 {
		t.Error("the index was not read")
	}
}

// Alpha deletes a file with its clock wrong, the hub's storage goes back a day, and Beta, which never saw the delete, goes on
// writing in that file. What Beta wrote comes to Alpha, whatever Alpha's clock says by then. The text that Alpha deleted does not.
func TestADeleteWithAWrongClock(t *testing.T) {
	for what, tc := range map[string]struct{ then, later time.Duration }{
		"a year ahead, then right": {aYear, 0}, "a year ahead for good": {aYear, aYear}, "a year behind, then right": {-aYear, 0},
		"right, then a year ahead": {0, aYear}, "right, then a year behind": {0, -aYear}, "right": {0, 0},
	} {
		for _, restarts := range []bool{false, true} {
			t.Run(what+map[bool]string{true: ", with a restart"}[restarts], func(t *testing.T) {
				c := newCluster(t)
				now := time.Now()
				clk := fakes.NewClock(now.Add(tc.then))
				a, b := c.device("Alpha", contract.DeviceLaptop, withClock(clk)), c.device("Beta", contract.DeviceLaptop)
				b.puts(plan, "one")
				one := c.mustEntry(plan)
				a.apply()
				a.mustRead(plan, "one")
				was := c.base.Copy()
				b.stop()
				a.remove(plan)
				a.flush()
				c.noEntry(plan)
				clk.Advance(tc.later - tc.then)
				if restarts {
					a.restart()
				}

				c.base = was
				a.on(was)
				a.wantNone(plan) // the hub shows the text that Alpha deleted
				b.on(was)
				b.puts(plan, "written on the train")
				rounds(4, a, b)
				a.mustRead(plan, "written on the train")
				b.mustRead(plan, "written on the train")

				a.remove(plan)
				a.flush()
				rounds(2, a, b)
				b.wantNone(plan)
				a.lie(func(l *lies) { l.instead[plan] = shown{entry: &one} })
				a.inEngine(func(e *engine) { e.askFor(plan) })
				a.apply()
				a.rescan()
				a.wantNone(plan) // its delete was made on top of what Beta wrote
			})
		}
	}
}
