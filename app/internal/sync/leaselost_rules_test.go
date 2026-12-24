package sync

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A lost run that changes the rules of its folder (state.md §8.2 and §10.1). Its version is undone like all it wrote, so
// what it let in stays here: while the device looks at what the run did, and once the version before is back.

const lostRules = "private/\nbuild/\n"

// lostRun is a device with a folder proj that has rules, and a session there whose lease is lost while the router is
// away.
type lostRun struct {
	*retryRig
	rule   string
	theirs *device // the new holder
	online func()
}

// runLost has a session on a device of this kind lose its lease, and its agent do run after that. held is how long the
// agent goes on until the device hears of the loss: a device that scans meanwhile knows only the run's rules any more.
func runLost(t *testing.T, kind contract.DeviceKind, rule, writer string, held time.Duration, run func(d *device)) *lostRun {
	t.Helper()
	r := &lostRun{retryRig: newRetryRig(t, kind), rule: rule}
	r.theirs = r.c.device("Beta", contract.DeviceMachine)
	from := r.d
	if writer != r.d.name {
		from = r.theirs
	}
	from.write(rule, lostRules)
	from.write("proj/x.txt", "x")
	from.flush()
	r.d.apply()
	r.theirs.apply()
	for _, p := range reviewPaths(r.d) {
		if err := r.d.s.AcceptReview(r.ctx, testNS, p); err != nil {
			t.Fatal(err)
		}
	}
	r.d.write("proj/private/notes.txt", privateNotes)
	r.d.write("proj/build/old.bin", "old build")
	for _, p := range []string{rule, "proj/x.txt", "proj/private/notes.txt", "proj/build/old.bin"} {
		r.d.setMtime(p, time.Now().Add(-time.Hour))
	}
	r.d.flush()
	r.d.apply()                            // so that no pull is due
	r.advance(time.Minute, 10*time.Second) // and the clock of the device is past the times of the files
	pulls, lastAck := offline(r.d), tick()
	for range 5000 {
		r.d.st.Storage.FailNext("MissingBlobs", routerDown()) // it sends nothing either
	}
	r.d.onCommit(func(contract.CommitRequest) error { return routerDown() })
	run(r.d)
	r.d.write("proj/build/out.bin", "built by the run")
	if held > 0 {
		r.e.notify([]string{rule}, false)
		r.advance(held, held/10)
	}
	r.d.lose("proj", lastAck, tick())
	r.online = func() {
		pulls()
		r.d.onCommit(nil)
		for err := error(routerDown()); err != nil; {
			_, err = r.d.st.Storage.MissingBlobs(r.ctx, nil)
		}
		r.advance(time.Minute, 10*time.Second) // past the backoff
	}
	return r
}

func (r *lostRun) restart() {
	r.d.restart()
	r.e = r.d.s.engine(testNS)
}

// settled lets the device do all it does by itself, and checks what holds for each of these losses.
func (r *lostRun) settled() {
	r.t.Helper()
	r.d.flush()
	r.d.flush()
	r.d.write("proj/private/later.txt", privateNotes+", later")
	r.advance(20*time.Minute, time.Minute)
	r.d.flush()
	neverUploaded(r.c, privateNotes)
	neverUploaded(r.c, privateNotes+", later")
	neverUploaded(r.c, "built by the run")
	r.d.mustRead("proj/build/out.bin", "built by the run")
	r.d.mustRead("proj/build/old.bin", "old build")
	if got := r.d.lostPaths(); got != r.rule {
		r.t.Errorf("the warning names %q", got)
	}
}

func (r *lostRun) decide(accept bool) {
	r.t.Helper()
	decide := r.d.s.RejectReview
	if accept {
		decide = r.d.s.AcceptReview
	}
	if err := decide(r.ctx, testNS, r.rule); err != nil {
		r.t.Fatal(err)
	}
	r.advance(time.Minute, 10*time.Second)
	r.d.flush()
}

// The run lets more in, or deletes the rules: the version before is back and counts alone, on a server as well. Nobody
// is asked, and what the run built in an ignored folder is not renamed.
func TestSyncALostRunLetsNothingIn(t *testing.T) {
	const gitignore, exclude = "proj/.gitignore", "proj/.git/info/exclude"
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for name, run := range map[string]func(d *device, rule string){
			"deleted the rules": func(d *device, rule string) { d.remove(rule) },
			"wrote others":      func(d *device, rule string) { d.write(rule, "# nothing\n") },
		} {
			for when, tc := range map[string]struct {
				rule, writer string
				held         time.Duration
				restart      bool
			}{
				"just before the loss":          {rule: gitignore, writer: "Alpha"},
				"long before the loss":          {rule: gitignore, writer: "Alpha", held: 15 * time.Minute},
				"and the device starts again":   {rule: gitignore, writer: "Alpha", restart: true},
				"which another device wrote":    {rule: gitignore, writer: "Beta", held: 15 * time.Minute},
				"of another one, and a restart": {rule: gitignore, writer: "Beta", restart: true},
				"in .git":                       {rule: exclude, writer: "Alpha", held: 15 * time.Minute},
				"in .git, and a restart":        {rule: exclude, writer: "Alpha", restart: true},
			} {
				t.Run(string(kind)+" "+name+" "+when, func(t *testing.T) {
					r := runLost(t, kind, tc.rule, tc.writer, tc.held, func(d *device) { run(d, tc.rule) })
					if tc.restart {
						r.restart()
					}
					r.online()
					r.settled()
					r.d.mustRead(tc.rule, lostRules)
					if got := r.c.remoteContent(tc.rule); got != lostRules {
						t.Errorf("remote %s = %q", tc.rule, got)
					}
					if got := reviewPaths(r.d); len(got) != 0 {
						t.Errorf("reviews %q", got)
					}
					r.d.write("proj/new.txt", "new")
					r.d.flush()
					r.c.mustEntry("proj/new.txt")
				})
			}
		}
	}
}

// The run keeps more here, such as a key that it wrote and the rule for it. A laptop asks its owner before that file goes
// up, whoever wrote the version that is back.
func TestSyncWhatOnlyTheRulesOfALostRunKeep(t *testing.T) {
	for _, writer := range []string{"Alpha", "Beta"} {
		for _, restart := range []bool{false, true} {
			for _, accept := range []bool{true, false} {
				name := map[bool]string{true: "accepted", false: "rejected"}[accept] + " rules of " + writer
				if restart {
					name += " after a restart"
				}
				t.Run(name, func(t *testing.T) {
					r := runLost(t, contract.DeviceLaptop, "proj/.gitignore", writer, 0, func(d *device) {
						d.write("proj/.gitignore", lostRules+"# a key\nmine/\n")
						d.write("proj/mine/key.txt", "the key of the run")
					})
					if restart {
						r.restart()
					}
					r.online()
					r.settled()
					r.d.mustRead("proj/.gitignore", lostRules)
					neverUploaded(r.c, "the key of the run")
					if got := reviewPaths(r.d); len(got) != 1 || got[0] != "proj/.gitignore" {
						t.Fatalf("reviews %q", got)
					}
					r.decide(accept)
					want := lostRules
					if _, up := r.c.entry("proj/mine/key.txt"); accept != up {
						t.Errorf("the key is at the router: %v", up)
					}
					if !accept {
						want += "mine/\n"
					}
					if got := r.c.remoteContent("proj/.gitignore"); got != want || len(reviewPaths(r.d)) != 0 {
						t.Errorf("remote proj/.gitignore = %q, reviews %q", got, reviewPaths(r.d))
					}
					neverUploaded(r.c, privateNotes)
				})
			}
		}
	}
	t.Run("a first rule file", func(t *testing.T) {
		r := runLost(t, contract.DeviceLaptop, "proj/.gitignore", "Alpha", 0, func(d *device) {
			d.write("proj/.lunafoldignore", "mine/\n")
			d.write("proj/mine/key.txt", "the key of the run")
		})
		r.online()
		r.d.flush()
		r.advance(20*time.Minute, time.Minute)
		r.d.flush()
		neverUploaded(r.c, "the key of the run")
		r.c.noEntry("proj/.lunafoldignore")
		if err := r.d.s.AcceptReview(r.ctx, testNS, "proj/.lunafoldignore"); err != nil {
			t.Fatal(err)
		}
		r.advance(20*time.Minute, time.Minute)
		r.d.flush()
		r.c.mustEntry("proj/mine/key.txt")
	})
}

// The same, and the device is killed right after the run's rules became a conflict copy, before it saved that.
func TestSyncKilledAfterTheRulesOfALostRunWereUndone(t *testing.T) {
	for name, back := range map[string]bool{"the version before was back": true, "it was not": false} {
		t.Run(name, func(t *testing.T) {
			r := runLost(t, contract.DeviceLaptop, "proj/.gitignore", "Alpha", 0, func(d *device) {
				d.write("proj/.gitignore", "mine/\n")
				d.write("proj/mine/key.txt", "the key of the run")
			})
			db := filepath.Join(r.d.stateDir, "sync.db")
			killed, err := os.ReadFile(db)
			if err != nil {
				t.Fatal(err)
			}
			r.d.st.onCommitCtx = func(context.Context, contract.CommitRequest) error { return routerDown() }
			r.online()
			r.d.stop()
			r.d.st.onCommitCtx = nil
			if err := os.WriteFile(db, killed, 0o600); err != nil {
				t.Fatal(err)
			}
			if !back {
				r.d.remove("proj/.gitignore")
			}
			r.d.start()
			r.e = r.d.s.engine(testNS)
			r.d.flush()
			r.advance(20*time.Minute, time.Minute)
			r.d.flush()
			r.d.mustRead("proj/.gitignore", lostRules)
			neverUploaded(r.c, "the key of the run")
			neverUploaded(r.c, privateNotes)
			if got := reviewPaths(r.d); len(got) != 1 {
				t.Errorf("reviews %q", got)
			}
		})
	}
}

// The new holder changed the rules, too. A laptop goes on with its own from before the run until the review. When it does
// not know them any more, nothing new of that folder leaves.
func TestSyncRulesOfTheNewHolderAfterALostRun(t *testing.T) {
	for name, tc := range map[string]struct {
		held          time.Duration
		restart, gone bool
	}{
		"the run wrote others":                      {held: 15 * time.Minute},
		"the run deleted them":                      {held: 15 * time.Minute, gone: true},
		"the run wrote others, and a restart came":  {restart: true},
		"the run deleted them, and a restart came":  {restart: true, gone: true},
		"the run wrote others just before the loss": {},
	} {
		for _, accept := range []bool{true, false} {
			t.Run(name+map[bool]string{true: ", accepted", false: ", rejected"}[accept], func(t *testing.T) {
				r := runLost(t, contract.DeviceLaptop, "proj/.gitignore", "Alpha", tc.held, func(d *device) {
					if d.write("proj/.gitignore", "# nothing\n"); tc.gone {
						d.remove("proj/.gitignore")
					}
				})
				if tc.restart {
					r.restart()
				}
				r.theirs.write("proj/.gitignore", "# theirs\n")
				r.theirs.flush()
				r.online()
				r.settled()
				r.d.mustRead("proj/.gitignore", "# theirs\n")
				if got := reviewPaths(r.d); len(got) != 1 {
					t.Fatalf("reviews %q", got)
				}
				r.d.write("proj/new.txt", "new")
				r.d.flush()
				if _, up := r.c.entry("proj/new.txt"); up == tc.restart {
					t.Errorf("a new file is at the router: %v", up)
				}
				if accept {
					r.decide(true)
					r.c.mustEntry("proj/new.txt")
					r.c.mustEntry("proj/private/notes.txt") // the owner said yes to the new holder's rules
					return
				}
				if tc.restart {
					return // the text from before is gone, and the owner sees the run's in the conflict copy
				}
				r.decide(false)
				if got := r.c.remoteContent("proj/.gitignore"); got != lostRules {
					t.Errorf("remote proj/.gitignore = %q", got)
				}
				neverUploaded(r.c, privateNotes)
			})
		}
	}
}

// The run moves a folder with rules of its own, or makes one: what it kept out of sight there does not go up because the
// rules became a conflict copy. A rule file in a folder that only the run has stays in its place.
func TestSyncAFolderOfALostRunKeepsItsRules(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for name, run := range map[string]func(d *device){
			"moved": func(d *device) { d.mv("proj/lib", "proj/web") },
			"made": func(d *device) {
				d.write("proj/web/.gitignore", "secret/\n")
				d.write("proj/web/x.txt", "x")
				d.write("proj/web/secret/notes.txt", "a secret in the folder")
			},
		} {
			t.Run(string(kind)+" "+name, func(t *testing.T) {
				c := newCluster(t)
				a := c.device("Alpha", kind)
				for _, f := range [][2]string{{".gitignore", "secret/\n"}, {"x.txt", "x"}, {"secret/notes.txt", "a secret in the folder"}} { // the rule first
					a.write("proj/lib/"+f[0], f[1])
					a.setMtime("proj/lib/"+f[0], time.Now().Add(-time.Hour))
				}
				a.flush()
				online, lastAck := offline(a), tick()
				run(a)
				a.lose("proj", lastAck, tick())
				online()
				a.flush()
				a.rescan()
				a.rescan()
				neverUploaded(c, "a secret in the folder")
				a.mustRead("proj/web/.gitignore", "secret/\n")
				a.mustRead("proj/web/secret/notes.txt", "a secret in the folder")
				a.mustRead("proj/lib/x.txt", "x")
				if got := a.conflictCopies("proj/web", "x.txt"); len(got) != 1 {
					t.Errorf("proj/web holds %v", a.names("proj/web"))
				}
				if got := a.lostPaths(); strings.Contains(got, ".gitignore") || !strings.Contains(got, "proj/web/x.txt") {
					t.Errorf("the warning names %q", got)
				}
			})
		}
	}
}

// Another device's rules wait for the review while the run changes that file. The laptop's own copy is what it was, and
// the review still waits.
func TestSyncALostRunChangesRulesUnderReview(t *testing.T) {
	for _, restart := range []bool{false, true} {
		for name, run := range map[string]func(d *device){
			"deleted them": func(d *device) { d.remove("proj/.gitignore") },
			"wrote others": func(d *device) { d.write("proj/.gitignore", "# nothing\n") },
		} {
			t.Run(name+map[bool]string{true: ", and a restart came"}[restart], func(t *testing.T) {
				c := newCluster(t)
				a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceMachine)
				a.write("proj/.gitignore", lostRules)
				a.write("proj/private/notes.txt", privateNotes)
				a.flush()
				b.apply()
				b.write("proj/.gitignore", "# theirs\n")
				b.flush()
				a.apply()
				online, lastAck := offline(a), tick()
				run(a)
				a.write("proj/build/out.bin", "built by the run")
				a.lose("proj", lastAck, tick())
				if restart {
					a.restart()
				}
				online()
				a.flush()
				a.rescan()
				a.rescan()
				a.mustRead("proj/.gitignore", "# theirs\n")
				a.mustRead("proj/build/out.bin", "built by the run")
				neverUploaded(c, privateNotes)
				if got := reviewPaths(a); len(got) != 1 {
					t.Fatalf("reviews %q", got)
				}
				if err := a.s.RejectReview(testCtx(t), testNS, "proj/.gitignore"); err != nil {
					t.Fatal(err)
				}
				a.flush()
				if got := c.remoteContent("proj/.gitignore"); got != lostRules {
					t.Errorf("remote proj/.gitignore = %q", got)
				}
				neverUploaded(c, privateNotes)
			})
		}
	}
}
