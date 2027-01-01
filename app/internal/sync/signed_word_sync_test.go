package sync

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// What a hub says beside the signed entries (state.md §18.5): it renames, moves, copies, gives back and takes away no file.

// goesRound is a round of d that may fail.
func (d *device) goesRound() {
	d.t.Helper()
	_, _ = d.s.Apply(testCtx(d.t), testNS)
	_ = d.s.Rescan(testCtx(d.t), testNS)
	_, _ = d.s.Flush(testCtx(d.t), testNS)
}

// honestAgain ends the lies and lets the devices come to rest.
func honestAgain(devs ...*device) {
	for range 3 {
		for _, d := range devs {
			d.truth()
			d.rescan()
			d.flush()
			d.apply()
		}
	}
}

// says gives every commit of d that has changes the answer no.
func (d *device) says(no error) {
	d.lie(func(l *lies) {
		l.answer = func(req contract.CommitRequest) (contract.CommitResult, error, bool) {
			return contract.CommitResult{}, no, len(req.Changes) > 0
		}
	})
}

// refusals are the answers that a hub can give to a change of p, besides the one of its guard, and with none of them a signature.
func refusals(p string) map[string]error {
	no := func(code contract.ErrorCode, d map[string]any) error {
		d["path"] = p
		return contract.NewError(code, "x").WithDetails(d)
	}
	return map[string]error{
		"case_conflict":      no(contract.CodeCaseConflict, map[string]any{"existingPath": strings.ToUpper(p)}),
		"dir_not_empty":      no(contract.CodeDirNotEmpty, map[string]any{}),
		"parent_not_dir":     no(contract.CodeParentNotDir, map[string]any{"blockingPath": parentOf(p)}),
		"parent_missing":     no(contract.CodeParentMissing, map[string]any{}),
		"locked":             no(contract.CodeLocked, map[string]any{"lock": contract.Lock{Path: p, Depth: contract.DepthZero, ExpiresAt: 1}}),
		"not_found":          no(contract.CodeNotFound, map[string]any{}),
		"not_git_authority":  no(contract.CodeNotGitAuthority, map[string]any{}),
		"mass_delete_guard":  no(contract.CodeMassDeleteGuard, map[string]any{"confirmationId": "cnf_1", "namespace": testNS, "reason": "mass_delete"}),
		"conflict, no entry": conflictWith(p, nil, nil, nil),
	}
}

// The op of the feed is not signed. The entry beside it is, and it is there.
func TestHubSaysDeleteBesideASignedEntry(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for name, text := range map[string]string{"a newer text": "two", "the same text, signed again": "one"} {
			t.Run(string(kind)+"/"+name, func(t *testing.T) {
				c := newCluster(t)
				a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", kind)
				a.puts(plan, "one")
				b.apply()
				c.commitAs("dev_other", "Other", c.fileChange(plan, text, contract.BaseVersion(c.mustEntry(plan).Version)))
				it := c.nowAt(plan).item(plan)
				it.Op = contract.OpDelete
				b.insists(it)
				b.mustRead(plan, text)
				honestAgain(b, a)
				b.mustRead(plan, text)
				a.mustRead(plan, text)
			})
		}
	}
}

// Whatever a hub answers to a new text, the file keeps its name and its text, waits, and goes up when the hub is honest again.
func TestHubRefusesATextAndNothingMoves(t *testing.T) {
	for name, no := range refusals(plan) {
		for _, edit := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "/an edit", false: "/a new file"}[edit], func(t *testing.T) {
				_, a, b := withPlan(t)
				if !edit {
					a.remove(plan)
					a.flush()
					b.apply()
				}
				b.says(no)
				b.write(plan, "mine")
				for range 3 {
					b.goesRound()
				}
				b.mustRead(plan, "mine")
				if n := b.names("work"); !slices.Equal(n, []string{"plan.txt"}) {
					t.Errorf("the folder has %q", n)
				}
				if n := b.s.Status()[0].PendingUploads; n == 0 {
					t.Error("nothing says that the text is only here")
				}
				honestAgain(b, a)
				for _, d := range []*device{a, b} {
					d.mustRead(plan, "mine")
					if n := d.names("work"); !slices.Equal(n, []string{"plan.txt"}) {
						t.Errorf("%s has %q", d.name, n)
					}
				}
			})
		}
	}
}

// Whatever a hub answers to a delete, the file does not come back here, and it goes elsewhere when the hub is honest again.
func TestHubRefusesADelete(t *testing.T) {
	for name, no := range refusals(plan) {
		t.Run(name, func(t *testing.T) {
			_, a, b := withPlan(t)
			a.puts("work/other.txt", "stays")
			b.apply()
			b.says(no)
			b.remove(plan)
			for range 3 {
				b.goesRound()
				b.wantNone(plan)
			}
			honestAgain(b, a)
			b.wantNone(plan)
			a.wantNone(plan)
			a.mustRead("work/other.txt", "stays")
		})
	}
}

// The hub refuses the line that hides a new file from it. The line counts here, so the file stays here too.
func TestHubRefusesRulesThatHideAFile(t *testing.T) {
	for name, no := range refusals(".gitignore") {
		t.Run(name, func(t *testing.T) {
			c, a, b := withPlan(t)
			a.puts(".gitignore", "old.txt\n")
			b.apply()
			b.says(no)
			b.write(".gitignore", "old.txt\nsecret.txt\n")
			b.write("work/secret.txt", "PRIVATE")
			b.goesRound()
			b.goesRound()
			b.mustRead(".gitignore", "old.txt\nsecret.txt\n")
			honestAgain(b, a)
			a.mustRead(".gitignore", "old.txt\nsecret.txt\n")
			for _, p := range c.remotePaths("") {
				if e := c.mustEntry(p); e.Kind == contract.EntryFile && c.remoteContent(p) == "PRIVATE" {
					t.Errorf("the hidden file went up as %q", p)
				}
			}
		})
	}
}

// A refusal that names something else than what was sent: a folder, the repository, a private folder.
func TestHubRefusesAndNamesAnotherPath(t *testing.T) {
	for _, named := range []string{"work", "work/deep/a.txt", ".git", "mine", ".gitignore"} {
		t.Run(strings.ReplaceAll(named, "/", " "), func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{plan: "one", "work/deep/a.txt": "a", ".gitignore": "secret.txt\n"}))
			a.git("init", "-q", "-b", "main")
			a.commit("first")
			a.flush()
			b := c.device("Beta", contract.DeviceLaptop, withKeeping())
			b.apply()
			b.write("mine/own.txt", "own")
			b.write("work/secret.txt", "secret")
			b.keep("mine")
			b.flush()
			a.apply()
			before := slices.Concat(b.names("."), b.names("work"), b.names("work/deep"))
			b.says(refusals(named)["case_conflict"])
			b.write("new.txt", "new")
			b.goesRound()
			b.goesRound()
			b.remove("new.txt")
			if now := slices.Concat(b.names("."), b.names("work"), b.names("work/deep")); !slices.Equal(now, before) {
				t.Errorf("Beta has %q, had %q", now, before)
			}
			honestAgain(b, a)
			for _, p := range []string{plan, "work/deep/a.txt", ".git/HEAD", ".gitignore"} {
				if !a.exists(p) {
					t.Errorf("Alpha lost %s: %q", p, a.names("."))
				}
			}
			for _, p := range c.remotePaths("") {
				if strings.Contains(p, "secret") || strings.Contains(p, "own.txt") {
					t.Errorf("%s went up", p)
				}
			}
		})
	}
}

// A lock for a year holds a file up for an hour at most, and a flush meanwhile makes no copy of it.
func TestHubLocksAFileForAYear(t *testing.T) {
	c := newCluster(t)
	clk := fakes.NewClock(time.Now())
	a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
	a.puts(plan, "one")
	l := contract.Lock{LockID: "lck_1", Path: plan, ExpiresAt: clk.Now().Add(365 * 24 * time.Hour).UnixMilli()}
	a.s.OnLockChanged(contract.LockChangedMsg{Namespace: testNS, Path: plan, Lock: &l})
	a.write(plan, "two")
	a.goesRound()
	a.mustRead(plan, "two")
	if n := a.names("work"); len(n) != 1 || c.remoteContent(plan) != "one" {
		t.Fatalf("the folder has %q, the hub %q", n, c.remoteContent(plan))
	}
	clk.Advance((contract.FileLockMaxTtlS + 60) * time.Second)
	a.goesRound()
	a.goesRound()
	if got := c.remoteContent(plan); got != "two" {
		t.Errorf("an hour later the hub has %q", got)
	}
}

// The hub holds an edit of a server as if many files were deleted, and says "confirmed" without having stored it.
func TestHubConfirmsWhatItDidNotStore(t *testing.T) {
	c := newCluster(t)
	s := c.device("gpu-box", contract.DeviceMachine)
	s.puts(plan, "one")
	s.says(refusals(plan)["mass_delete_guard"])
	s.write(plan, "mine")
	_, _ = s.s.Flush(testCtx(t), testNS)
	s.truth()
	seq := c.base.Head(testNS)
	s.s.OnGuardResolved(contract.GuardResolvedMsg{ConfirmationID: "cnf_1", Namespace: testNS, Decision: string(contract.GuardConfirmed), Seq: &seq})
	eventually(t, 10*time.Second, "the edit to go up", func() bool { return c.remoteContent(plan) == "mine" })
}

// isNow has the hub's welcome say that this device is id.
func (d *device) isNow(id string) {
	w, _ := d.router.Welcome()
	w.DeviceID, w.ServerTime = id, w.ServerTime+1
	d.router.SetWelcome(w)
}

// Who a device is stands on its list and not in the welcome: a delete that nobody has heard of stays one.
func TestHubSaysThatThisIsAnotherMachine(t *testing.T) {
	for _, id := range []string{"dev_alpha", "dev_nobody"} {
		t.Run(id, func(t *testing.T) {
			_, a, b := withPlan(t)
			b.remove(plan)
			b.isNow(id)
			b.flush()
			b.wantNone(plan)
			b.isNow("dev_beta")
			honestAgain(b, a)
			b.wantNone(plan)
			a.wantNone(plan)
		})
	}
}

// The rules of a server count on a computer after a look of its person, also when the hub says that the computer is that server.
func TestHubSaysThatThisIsTheServer(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{".gitignore": "secret.txt\n", "secret.txt": "secret"}))
	a.flush()
	s := c.device("Box", contract.DeviceMachine)
	s.apply()
	a.isNow("dev_box")
	a.apply()
	s.write(".gitignore", "# all\n")
	s.flush()
	for range 3 {
		a.apply()
		a.rescan()
		a.flush()
	}
	c.noEntry("secret.txt")
}

// An object of git goes with a signed delete alone. One that the index leaves out stays.
func TestIndexLeavesAnObjectOut(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
		t.Run(string(kind), func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			a.git("init", "-q", "-b", "main")
			a.commit("base")
			a.write("junk", "staged once, in no commit")
			junk := a.git("hash-object", "-w", "junk")
			a.remove("junk")
			a.flush()
			b := c.device("Beta", kind)
			b.apply()
			b.shows(".git/objects/"+junk[:2]+"/"+junk[2:], shown{})
			b.apply()
			honestAgain(b, a)
			if _, err := b.tryGit("", "cat-file", "-e", junk); err != nil {
				t.Error("the object went without a signed delete")
			}
		})
	}
}

// Two files whose names differ only in case keep them, whatever the hub says of the space later, also after a new start.
func TestHubFoldsNamesFromNowOn(t *testing.T) {
	both := []string{"Notes.txt", "notes.txt"}
	c := newCluster(t)
	c.base.SetCaseInsensitive(testNS, false)
	a := c.device("Alpha", contract.DeviceLaptop, withCaseSensitiveSpace(), withFiles(map[string]string{"work/Notes.txt": "big", "work/notes.txt": "small"}))
	if len(a.names("work")) < 2 {
		t.Skip("this disk folds names")
	}
	a.flush()
	b := c.device("Beta", contract.DeviceLaptop, withCaseSensitiveSpace())
	b.apply()
	w, _ := b.router.Welcome()
	w.ServerTime, w.Spaces = w.ServerTime+1, []contract.Space{{SpaceID: testNS, Name: "test", CaseInsensitive: true}}
	b.router.SetWelcome(w)
	b.goesRound()
	b.restart()
	b.relists()
	b.goesRound()
	if got := b.names("work"); !slices.Equal(got, both) {
		t.Errorf("Beta has %q", got)
	}
	honestAgain(b, a)
	if got := a.names("work"); !slices.Equal(got, both) {
		t.Errorf("Alpha has %q", got)
	}
}

// The 409 names a file where this computer made a folder, and the index says that nothing is there. Each round takes the folder out, and
// the file in it brings it back. It ends, another file goes up, and no text is lost.
func TestACommitThatMeetsTheSameConflictEnds(t *testing.T) {
	c := newCluster(t)
	a, g := c.device("Alpha", contract.DeviceLaptop), c.device("Gamma", contract.DeviceLaptop)
	a.puts(plan, "one")
	g.apply()
	a.puts("work/deep", "a file of Alpha")
	g.lie(func(l *lies) { l.instead["work/deep"] = shown{} })
	g.apply()
	var sent atomic.Int32
	g.onCommit(func(contract.CommitRequest) error { sent.Add(1); return nil })
	g.write("work/deep/d.txt", "of Gamma")
	g.write("work/other.txt", "of Gamma too")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := g.s.Flush(ctx, testNS)
	if n := sent.Load(); n > 60 {
		t.Errorf("%d commits in one flush: %v", n, err)
	}
	if _, ok := c.entry("work/other.txt"); !ok {
		t.Error("the other file did not go up")
	}
	honestAgain(g, a)
	for _, d := range []*device{g, a} {
		all := slices.Concat(slices.Collect(maps.Values(d.texts(""))), slices.Collect(maps.Keys(d.keptTexts())))
		for _, text := range []string{"a file of Alpha", "of Gamma", "of Gamma too"} {
			if !slices.Contains(all, text) {
				t.Errorf("%s has no %q: %q", d.name, text, all)
			}
		}
	}
}

// The hub names no authority for a repository, and takes no change of a branch without one. No branch goes over another one unseen, and
// all commits have a name in the end.
func TestHubNamesNoAuthorityForGit(t *testing.T) {
	r := newRepo(t, "Alpha", "Alpha", "Beta")
	r.c.mu.Lock()
	r.c.gitAuth, r.c.oldHub = "", true
	r.c.mu.Unlock()
	a, b := r.devs[0], r.devs[1]
	for _, d := range r.devs {
		d.onCommit(func(req contract.CommitRequest) error {
			for _, ch := range req.Changes {
				if ch.Base != nil && ch.Base.Any {
					t.Errorf("%s: %s goes over whatever is there", d.name, ch.Path)
				}
			}
			return nil
		})
	}
	x, y := a.commit("of Alpha"), b.commit("of Beta")
	b.says(refusals(".git/refs/heads/main")["not_git_authority"])
	for range 3 {
		b.goesRound()
		a.goesRound()
	}
	if got := b.git("rev-parse", "main"); got != y {
		t.Errorf("main of Beta is %s, want %s", got, y)
	}
	honestAgain(b, a)
	for _, d := range r.devs {
		for _, id := range []string{x, y} {
			if refs := d.git("for-each-ref", "--contains", id); refs == "" {
				t.Errorf("%s has no branch with the commit %s", d.name, id)
			}
		}
	}
}
