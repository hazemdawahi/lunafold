package sync

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// scene is a laptop and a server with a folder proj, where a session ran that lost its lease.
type scene struct {
	c     *cluster
	a, b  *device
	drive *insideDrive // proj/drive
}

var copyTime = regexp.MustCompile(`\((conflict from \w+)[^)]*\)`)

// outcome is all that the laptop, the server and the router have in the end, and what the laptop tells its owner.
func (s *scene) outcome() string {
	s.a.t.Helper()
	var b strings.Builder
	line := func(format string, args ...any) {
		b.WriteString(copyTime.ReplaceAllString(fmt.Sprintf(format, args...), "($1)") + "\n")
	}
	for _, d := range []*device{s.a, s.b} {
		line("%s", d.name)
		err := filepath.WalkDir(d.root, func(p string, e os.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(d.root, p)
			text, _ := d.read(rel)
			line("  %s %q", rel, text)
			return nil
		})
		if err != nil {
			d.t.Fatal(err)
		}
	}
	line("router")
	for _, p := range s.c.remotePaths("") {
		if en, _ := s.c.entry(p); en.Kind == contract.EntryFile {
			line("  %s %q", p, s.c.remoteContent(p))
		}
	}
	for _, w := range s.a.report().Warnings {
		line("warning %s %v", w.Code, w.Details["paths"])
	}
	line("reviews %v", reviewPaths(s.a))
	return b.String()
}

// A session that stayed here leaves an ordinary folder (state.md §8.2 step 3). Whatever happens to its disk, its rules or its
// settings while nobody knows that yet, it all ends as if no lease had been lost.
func TestSyncAKeptSessionIsAsIfNoLeaseWasLost(t *testing.T) {
	swap := func(s *scene) { s.drive.now(func(*engine) { s.drive.swap() }) }
	for name, tc := range map[string]struct {
		files map[string]string
		first func(s *scene) // before the lease is lost
		run   func(s *scene)
		then  func(s *scene, restart func(then func())) // after the loss, before anybody knows who had the session
		after func(s *scene)
	}{
		"nothing else": {},
		"a drive goes": {first: driveIn(true), then: func(s *scene, restart func(func())) {
			swap(s)
			restart(nil)
		}},
		"a drive goes and comes back": {first: driveIn(true), then: func(s *scene, restart func(func())) {
			swap(s)
			restart(nil)
			swap(s)
		}},
		"a drive goes, and comes back later": {first: driveIn(true), then: func(s *scene, restart func(func())) {
			swap(s)
			restart(nil)
		}, after: swap},
		"a drive comes": {first: driveIn(false), then: func(s *scene, restart func(func())) {
			restart(nil)
			swap(s)
		}},
		"a drive comes and goes": {first: driveIn(false), then: func(s *scene, restart func(func())) {
			swap(s)
			swap(s)
			restart(nil)
		}},
		"a power cut": {then: powerCut},
		"the run let more in": {
			files: map[string]string{"proj/.gitignore": "private/\n", "proj/private/notes.txt": "mine"},
			run:   func(s *scene) { s.a.write("proj/.gitignore", "# nothing\n") },
		},
		"the run let more in, and a power cut": {
			files: map[string]string{"proj/.gitignore": "private/\n", "proj/private/notes.txt": "mine"},
			run:   func(s *scene) { s.a.write("proj/.gitignore", "# nothing\n") },
			then:  powerCut,
		},
		"the run kept more here": {
			files: map[string]string{"proj/.gitignore": "private/\n"},
			run: func(s *scene) {
				s.a.write("proj/.gitignore", "private/\nkeys/\n")
				s.a.write("proj/keys/key.txt", "a key")
			},
		},
		"the run kept more here, and a power cut": {
			files: map[string]string{"proj/.gitignore": "private/\n"},
			run: func(s *scene) {
				s.a.write("proj/.gitignore", "private/\nkeys/\n")
				s.a.write("proj/keys/key.txt", "a key")
			},
			then: powerCut,
		},
		"the run deleted the rules": {
			files: map[string]string{"proj/.gitignore": "private/\n", "proj/private/notes.txt": "mine"},
			run:   func(s *scene) { s.a.remove("proj/.gitignore") },
		},
		"the machine's rules wait for a review": {
			files: map[string]string{"proj/.gitignore": "private/\n", "proj/private/notes.txt": "mine"},
			first: func(s *scene) {
				s.b.write("proj/.gitignore", "# nothing\n")
				s.b.flush()
				s.a.apply()
			},
			then: powerCut,
		},
		"settings under review got a rule": {
			files: map[string]string{projRules: allowing(ls, rm)},
			first: machineAllows,
			run:   func(s *scene) { s.a.write(projRules, allowing(ls, rm, makeRule)) },
		},
		"settings under review lost a rule": {
			files: map[string]string{projRules: allowing(ls, rm)},
			first: machineAllows,
			run:   func(s *scene) { s.a.write(projRules, allowing(ls)) },
		},
		"settings under review are gone": {
			files: map[string]string{projRules: allowing(ls, rm)},
			first: machineAllows,
			run:   func(s *scene) { s.a.remove(projRules) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			end := func(t *testing.T, how string, lost bool) string {
				r := newRetryRig(t, contract.DeviceLaptop)
				s := &scene{c: r.c, a: r.d, b: r.c.device("Beta", contract.DeviceMachine)}
				files := map[string]string{"proj/x.txt": "v0", "proj/dropped.txt": "v0", "proj/forgot.txt": "v0", "proj/dir/c.txt": "v0"}
				maps.Copy(files, tc.files)
				for p, text := range files {
					s.a.write(p, text)
					s.a.setMtime(p, time.Now().Add(-time.Hour))
				}
				s.a.flush()
				s.b.apply()
				if tc.first != nil {
					tc.first(s)
				}
				online := offline(s.a)
				s.a.onCommit(func(contract.CommitRequest) error { return routerDown() })
				l := contract.LostLease{SessionID: "s1", Epoch: 4, SpaceID: testNS, Cwd: "proj", LastAck: tick()}
				tell := func() {
					if lost {
						s.a.s.OnLeaseLost(l)
					}
				}
				answer := func() { // as the engine of the runtime does at each connection
					for _, l := range s.a.s.OpenLosses() {
						s.a.s.SettleLoss(l.SessionID, l.Epoch, true)
					}
					s.a.onEngine(func(context.Context, *engine) error { return nil })
				}
				restart := func(then func()) { // for an ordinary one only where the case has it
					if then == nil && how != "after a restart" && how != "killed" {
						return
					}
					s.a.stop()
					if then != nil {
						then()
					}
					s.a.start()
					if s.drive != nil {
						s.drive.now(func(e *engine) { e.volumes = s.drive.list })
					}
				}
				tell()
				s.a.write("proj/x.txt", "agent")
				s.a.write("proj/made.txt", "agent")
				s.a.remove("proj/dropped.txt")
				s.a.mv("proj/dir", "proj/moved")
				if tc.run != nil {
					tc.run(s)
				}
				if l.Until = tick(); how != "killed" {
					tell()
				}
				if how == "at once" {
					answer()
				}
				if tc.then != nil {
					tc.then(s, restart)
				} else {
					restart(nil)
				}
				s.a.write("proj/hand.txt", "by hand")
				s.a.onCommit(nil)
				online()
				if how != "at once" {
					s.a.flush()
				}
				answer()
				if open := s.a.s.OpenLosses(); len(open) != 0 {
					t.Fatalf("%s: open losses %+v", how, open)
				}
				s.a.flush()
				r.e = s.a.s.engine(testNS)
				r.advance(20*time.Minute, 30*time.Second) // past the time that a deleted rule file still counts
				for range 2 {
					s.a.flush()
					s.b.flush()
				}
				if tc.after != nil {
					tc.after(s)
					s.a.flush()
				}
				s.b.apply()
				return s.outcome()
			}
			for _, how := range []string{"at once", "late", "after a restart", "killed"} {
				if got, want := end(t, how, true), end(t, how, false); got != want {
					t.Errorf("settled %s:\n%swithout a loss:\n%s", how, got, want)
				}
			}
		})
	}
}

// driveIn mounts a drive in the folder, or has one that comes later over what is there.
func driveIn(there bool) func(s *scene) {
	return func(s *scene) {
		if err := os.Mkdir(s.a.root+".proj", 0o755); err != nil {
			s.a.t.Fatal(err)
		}
		s.drive = newInsideDrive(s.a, "proj/drive", there)
		s.a.write("proj/drive/b.txt", "b")
		s.a.flush()
		s.b.apply()
	}
}

// powerCut has the disk forget one file, and the program starts again.
func powerCut(s *scene, restart func(then func())) {
	restart(func() {
		s.a.remove("proj/forgot.txt")
		s.a.editRecords(func(_ *treeID, recs map[string]*record) {
			recs["proj/forgot.txt"].Local.CtimeNs = time.Now().Add(time.Hour).UnixNano()
		})
	})
}

const projRules = "proj/.claude/settings.local.json"

// machineAllows has the server allow one more command, which waits for the owner's review on the laptop.
func machineAllows(s *scene) {
	s.b.write(projRules, allowing(ls, rm, npm))
	s.b.flush()
	s.a.apply()
	s.a.held(1)
}

// While nobody knows who had a lost session, its folder stays as it is, and a change that waits for the owner there is not
// decided: a reject would send what the lost run wrote, and an accept would bring back a permission that he took back
// meanwhile (state.md §8.2 and §10.4). Once it is known both work, and his word about the permission has gone out.
func TestSyncAReviewWaitsForWhatBecomesOfALostRun(t *testing.T) {
	for _, kept := range []bool{true, false} {
		for _, accept := range []bool{true, false} {
			for _, until := range []bool{true, false} { // the agent is gone
				t.Run(fmt.Sprintf("kept %v, accept %v, the agent is gone %v", kept, accept, until), func(t *testing.T) {
					putBack(t, func(t *testing.T, book bool, own func(rules ...string) []string) {
						c, l, m := shop(t, npm)
						loss := contract.LostLease{SessionID: "s1", Epoch: 4, SpaceID: testNS, Cwd: "shop", LastAck: tick()}
						l.s.OnLeaseLost(loss)
						l.write("shop/main.go", "package main // by the run")
						loss.Until = tick()
						if until {
							l.s.OnLeaseLost(loss)
						}
						l.write(shopRules, allowing(ls)) // he takes a permission back
						decide := l.s.RejectReview
						if accept {
							decide = l.s.AcceptReview
						}
						if err := decide(testCtx(t), testNS, shopRules); !contract.IsCode(err, contract.CodeConflict) {
							t.Fatalf("a decision while the folder waits: %v", err)
						}
						l.held(1)
						l.mustRead(shopRules, allowing(ls))
						if got := c.remoteContent(shopRules); got != allowing(ls, rm, npm) {
							t.Fatalf("the router has %q", got)
						}
						l.s.SettleLoss("s1", 4, kept)
						if !until {
							l.s.OnLeaseLost(loss)
						}
						l.flush()
						if err := decide(testCtx(t), testNS, shopRules); !contract.IsCode(err, contract.CodeNotFound) {
							t.Errorf("a decision after his word went out: %v", err)
						}
						m.apply()
						m.mustRead(shopRules, allowingToo(own(npm), ls))
						l.mustRead(shopRules, allowing(ls))
						m.flush()
						l.apply()
						if book { // the server put nothing back (state.md §18.14), so nothing waits
							l.held(0)
							m.wantKept(allowing(ls, rm, npm))
							return
						}
						l.held(1) // what the server had added itself
						if err := decide(testCtx(t), testNS, shopRules); err != nil {
							t.Fatal(err)
						}
						want := allowing(ls)
						if accept {
							want = allowing(ls, npm)
						}
						m.apply()
						for _, d := range []*device{l, m} {
							d.mustRead(shopRules, want)
						}
					})
				})
			}
		}
	}
	t.Run("one that nobody waits for", func(t *testing.T) {
		_, l, _ := shop(t, npm)
		l.s.OnLeaseLost(contract.LostLease{SessionID: "s1", Epoch: 4, SpaceID: testNS, Cwd: "shop", LastAck: tick()})
		if err := l.s.AcceptReview(testCtx(t), testNS, "shop/main.go"); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("no change waits there: %v", err)
		}
		l.s.OnLeaseLost(contract.LostLease{SessionID: "s1", Epoch: 4, SpaceID: testNS, Cwd: "shop", LastAck: tick(), Until: time.Now()})
	})
}

// Two sessions ran in one folder when the lid closed. He picked one onto the server meanwhile, and the other stayed. Time
// cannot tell what each of them wrote (state.md §8.2), so all of that is set aside, whoever is answered for first. Nothing
// is lost, the folder waits no longer, and what the one that stayed writes from then on is ordinary.
func TestSyncTwoLostSessionsInOneFolder(t *testing.T) {
	for _, order := range [][]bool{{true, false}, {false, true}} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("answers %v, restarted between them %v", order, restart), func(t *testing.T) {
				c, a, b := syncedPair(t, map[string]string{"proj/a.txt": "v0", "proj/b.txt": "v0", "proj/gone.txt": "v0"})
				lastAck := tick()
				report := func(until time.Time) {
					for i, id := range []string{"moved", "stayed"} {
						a.s.OnLeaseLost(contract.LostLease{SessionID: id, Epoch: int64(4 + i), SpaceID: testNS, Cwd: "proj", LastAck: lastAck, Until: until})
					}
				}
				report(time.Time{})
				a.write("proj/a.txt", "by the one that moved")
				a.write("proj/b.txt", "by the one that stayed")
				a.remove("proj/gone.txt")
				report(tick())
				b.write("proj/a.txt", "on the server")
				b.flush()
				sent := len(a.st.requests())
				for i, kept := range order {
					if id := map[bool]string{true: "stayed", false: "moved"}[kept]; kept {
						a.s.SettleLoss(id, 5, true)
					} else {
						a.s.SettleLoss(id, 4, false)
					}
					a.onEngine(func(context.Context, *engine) error { return nil })
					if i == 0 {
						a.write("proj/after.txt", "by the one that stayed, later")
						a.flush()
						if n := len(a.st.requests()); n != sent {
							t.Fatalf("%d commits while one answer is missing", n-sent)
						}
						if restart {
							a.restart()
							if open := a.s.OpenLosses(); len(open) != 1 {
								t.Fatalf("open losses %+v", open)
							}
						}
					}
				}
				for range 2 {
					a.flush()
				}
				for p, want := range map[string]string{"proj/a.txt": "on the server", "proj/b.txt": "v0", "proj/gone.txt": "v0", "proj/after.txt": "by the one that stayed, later"} {
					a.mustRead(p, want)
					if got := c.remoteContent(p); got != want {
						t.Errorf("remote %s = %q", p, got)
					}
				}
				for p, want := range map[string]string{"proj/a.txt": "by the one that moved", "proj/b.txt": "by the one that stayed"} {
					if _, got := c.conflictCopy(p, "Alpha"); got != want {
						t.Errorf("the conflict copy of %s holds %q", p, got)
					}
				}
				if got := a.lostPaths(); got != "proj/a.txt,proj/b.txt,proj/gone.txt" {
					t.Errorf("the warning names %q", got)
				}
				a.write("proj/b.txt", "by the one that stayed, on its next prompt")
				a.flush()
				if got := c.remoteContent("proj/b.txt"); got != "by the one that stayed, on its next prompt" {
					t.Errorf("remote proj/b.txt = %q", got)
				}
			})
		}
	}
}

// Another session of the workspace starts here meanwhile: it waits for the server's newest files (handoff.md §2.2 A1), and
// those of the folder that waits are among them. The answer is all that it waits for: no other round has to come.
func TestSyncAnotherSessionWaitsOnlyForTheAnswer(t *testing.T) {
	for _, kept := range []bool{true, false} {
		t.Run(fmt.Sprintf("kept %v", kept), func(t *testing.T) {
			_, a, b := syncedPair(t, map[string]string{"proj/a.txt": "v0", "proj/b.txt": "v0", "other/c.txt": "v0"})
			l := contract.LostLease{SessionID: "s1", Epoch: 4, SpaceID: testNS, Cwd: "proj", LastAck: tick()}
			a.s.OnLeaseLost(l)
			a.write("proj/a.txt", "agent")
			l.Until = tick()
			a.s.OnLeaseLost(l)
			b.write("proj/b.txt", "elsewhere")
			b.write("other/c.txt", "elsewhere")
			head := b.flush()
			there := make(chan error, 1)
			go func() { there <- a.s.WaitApplied(testCtx(t), testNS, head) }()
			eventually(t, 10*time.Second, "the other project's file", func() bool { s, _ := a.read("other/c.txt"); return s == "elsewhere" })
			select {
			case err := <-there:
				t.Fatalf("the files of the folder that waits count as there: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			a.s.SettleLoss("s1", 4, kept)
			select {
			case err := <-there:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("it still waits after the answer")
			}
			a.mustRead("proj/b.txt", "elsewhere")
		})
	}
}
