package sync

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A lost lease, and a disk that goes away or forgets at the same time (state.md §8.2 and §9): a closed lid, a pulled
// drive or a power cut is the ordinary cause of both. What is out of sight or forgotten is no delete of the lost run.

// A drive that is mounted in the folder of the lost run goes, or one comes over a folder there: nothing of what is out of
// sight counts as the run's, nothing is written in its place, and it is all there when the drive goes back.
func TestSyncADriveInTheFolderOfALostRun(t *testing.T) {
	for name, tc := range map[string]struct{ there, back bool }{
		"it went": {there: true},
		"it went, and is back before the router is": {there: true, back: true},
		"it came": {},
		"it came, and goes before the router is back": {back: true},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
			if err := os.Mkdir(a.root+".proj", 0o755); err != nil {
				t.Fatal(err)
			}
			drive := newInsideDrive(a, "proj/drive", tc.there)
			files := map[string]string{"proj/x.txt": "v0", "proj/dropped.txt": "v0", "proj/drive/b.txt": "b", "proj/drive/sub/c.txt": "c"}
			for p, text := range files {
				a.write(p, text)
				a.setMtime(p, time.Now().Add(-time.Hour))
			}
			a.flush()
			b.apply()
			sent, online, lastAck := len(a.st.requests()), offline(a), tick()
			a.write("proj/x.txt", "agent")
			a.remove("proj/dropped.txt")
			drive.now(func(*engine) { // before the next round, which a drive that comes starts at once
				drive.swap()
				a.s.OnLeaseLost(testNS, "proj", lastAck, tick())
			})
			if tc.back {
				drive.now(func(*engine) { drive.swap() })
			}
			online()
			for range 2 {
				a.flush()
			}
			if got := a.lostPaths(); got != "proj/dropped.txt,proj/x.txt" {
				t.Errorf("the warning names %q", got)
			}
			if !tc.back {
				if got := a.names("proj/drive"); len(got) != 0 {
					t.Errorf("in the place of what is out of sight stands %v", got)
				}
				drive.now(func(*engine) { drive.swap() })
				a.flush()
				a.flush()
			}
			b.apply()
			for _, d := range []*device{a, b} {
				for p, text := range files {
					d.mustRead(p, text)
				}
				if got := d.names("proj/drive"); !slices.Equal(got, []string{"b.txt", "sub"}) {
					t.Errorf("%s has %v on the drive", d.name, got)
				}
			}
			if n := countDeletes(a.st.requests()[sent:]); n != 0 {
				t.Errorf("%d deletes sent", n)
			}
		})
	}
}

// The drive goes after the pull began, and before the device looks at what the run did. That look says nothing (§9): what
// the run deleted on the drive is not written into the folder below it.
func TestSyncADriveGoesBeforeTheLookAtALostRun(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	drive := newInsideDrive(a, "drive", true)
	for _, p := range []string{"drive/b.txt", "drive/c.txt", "x.txt"} {
		a.write(p, "v0")
	}
	a.flush()
	online, lastAck := offline(a), tick()
	a.remove("drive/b.txt")
	a.write("x.txt", "agent")
	a.lose("", lastAck, tick())
	online()
	drive.now(func(e *engine) {
		drive.next = drive.swap // the engine asks right before the round
		if _, err := e.flush(testCtx(t), nil); !errors.Is(err, errRootMissing) {
			t.Errorf("the round that a drive ran away from said %v", err)
		}
	})
	a.flush()
	if got := a.names("drive"); len(got) != 0 {
		t.Errorf("in the place of the drive stands %v", got)
	}
	a.mustRead("x.txt", "v0")
	if got := a.lostPaths(); got != "x.txt" {
		t.Errorf("the warning names %q", got)
	}
}

// The power goes while an agent works, and the lease is lost. The disk forgot what had not reached it, so the folder is
// filled again from the router (D-712), and the loss is handled in it as ever: what the disk forgot and what the run
// deleted is back, what the run wrote is a conflict copy, and nothing else is one.
func TestSyncAPowerCutInTheFolderOfALostRun(t *testing.T) {
	for name, noted := range map[string]bool{"the agent could still write": false, "its agent was gone": true} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceMachine)
			for _, p := range []string{"other.txt", "proj/agent.txt", "proj/dropped.txt", "proj/forgot.txt", "proj/kept.txt", "proj/src/kept.txt"} {
				a.write(p, "v0")
				a.setMtime(p, time.Now().Add(-time.Hour))
			}
			a.flush()
			b.apply()
			a.write("proj/sent.txt", "agent, in time")
			a.flush()
			a.write("proj/src/hand.txt", "by hand, not sent yet")
			online, lastAck, until := offline(a), tick(), time.Time{}
			a.write("proj/sent.txt", "agent, in time") // saved again
			a.write("proj/agent.txt", "agent")
			a.write("proj/src/made.txt", "agent")
			a.remove("proj/dropped.txt")
			if noted {
				until = tick()
			}
			a.lose("proj", lastAck, until)
			a.stop()
			a.remove("proj/forgot.txt")
			a.editRecords(func(_ *treeID, recs map[string]*record) {
				recs["proj/forgot.txt"].Local.CtimeNs = time.Now().Add(time.Hour).UnixNano()
			})
			b.write("proj/agent.txt", "the new holder")
			b.flush()
			online()
			sent := len(a.st.requests())
			a.start()
			a.flush()
			a.flush()
			b.apply()
			for _, d := range []*device{a, b} {
				for p, text := range map[string]string{"other.txt": "v0", "proj/agent.txt": "the new holder", "proj/dropped.txt": "v0", "proj/forgot.txt": "v0",
					"proj/kept.txt": "v0", "proj/sent.txt": "agent, in time", "proj/src/hand.txt": "by hand, not sent yet", "proj/src/kept.txt": "v0"} {
					d.mustRead(p, text)
				}
				if got := d.names("proj"); len(got) != 7 || len(d.conflictCopies("proj", "agent.txt")) != 1 {
					t.Errorf("%s has %v", d.name, got)
				}
				if got := d.names("proj/src"); len(got) != 3 || len(d.conflictCopies("proj/src", "made.txt")) != 1 {
					t.Errorf("%s has %v", d.name, got)
				}
			}
			if n := countDeletes(a.st.requests()[sent:]); n != 0 {
				t.Errorf("%d deletes sent", n)
			}
			if got := a.lostPaths(); got != "proj/agent.txt,proj/src/made.txt" {
				t.Errorf("the warning names %q", got)
			}
		})
	}
}

// The same power cut in a repository. The branch that the new holder went on with stays his, also where this computer
// is the git authority, and the commit of the lost run is kept on a branch of its own.
func TestGitAPowerCutInTheFolderOfALostRun(t *testing.T) {
	r := newRepo(t, "Alpha", "Alpha", "Beta")
	a, b := r.devs[0], r.devs[1]
	a.write("forgot.txt", "v0")
	r.settle()
	theirs := b.commit("theirs")
	online, lastAck := offline(a), tick()
	mine := a.commit("mine")
	a.lose("", lastAck, tick())
	a.stop()
	b.flush()
	online()
	a.remove("forgot.txt")
	a.editRecords(func(_ *treeID, recs map[string]*record) {
		recs["forgot.txt"].Local.CtimeNs = time.Now().Add(time.Hour).UnixNano()
	})
	a.start()
	r.settle()
	r.want(map[string]string{"main": theirs, from("main", "Alpha", mine): mine})
	a.mustRead("forgot.txt", "v0")
	a.mustRead("theirs.txt", "theirs\n")
}

// The device is killed while it undoes what the run did, before it saved that: at its next start it finds its own
// conflict copies there, copies none of them again, and what they are copies of is no delete.
func TestSyncKilledAfterALossWasHandled(t *testing.T) {
	for name, back := range map[string]bool{"the router's versions were back": true, "they were not": false} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			for _, p := range []string{"proj/agent.txt", "proj/dropped.txt"} {
				a.write(p, "v0")
			}
			a.flush()
			sent, online, lastAck := len(a.st.requests()), offline(a), tick()
			a.write("proj/agent.txt", "agent")
			a.write("proj/made.txt", "agent")
			a.remove("proj/dropped.txt")
			a.lose("proj", lastAck, tick())
			db := filepath.Join(a.stateDir, "sync.db")
			killed, err := os.ReadFile(db)
			if err != nil {
				t.Fatal(err)
			}
			online()
			a.onCommit(func(contract.CommitRequest) error {
				return contract.NewError(contract.CodeUnavailable, "the router is away")
			})
			_, _ = a.s.Flush(testCtx(t), testNS)
			a.stop()
			if err := os.WriteFile(db, killed, 0o600); err != nil {
				t.Fatal(err)
			}
			if !back {
				a.remove("proj/agent.txt")
				a.remove("proj/dropped.txt")
			}
			a.onCommit(nil)
			a.start()
			a.flush()
			if got := a.names("proj"); len(got) != 4 || len(a.conflictCopies("proj", "agent.txt")) != 1 || len(a.conflictCopies("proj", "made.txt")) != 1 {
				t.Errorf("the folder holds %v", got)
			}
			for _, p := range []string{"proj/agent.txt", "proj/made.txt"} {
				if _, content := c.conflictCopy(p, "Alpha"); content != "agent" {
					t.Errorf("the conflict copy of %s holds %q", p, content)
				}
			}
			a.mustRead("proj/agent.txt", "v0")
			a.mustRead("proj/dropped.txt", "v0")
			if n := countDeletes(a.st.requests()[sent:]); n != 0 {
				t.Errorf("%d deletes sent", n)
			}
		})
	}
}

// A project moves while the router is away, and a restart finds the folder of the workspace another one, or back in an
// older state: the move that waited is forgotten with all that was known. The project is back at its place with its id,
// the folder at the new one is another project, and no delete goes up; so too when a lost run waits for the router.
func TestMovedThenTheFolderIsAnotherOne(t *testing.T) {
	for name, edit := range map[string]func(id *treeID, recs map[string]*record){
		"another folder": func(id *treeID, _ map[string]*record) { id.Ino++ },
		"an older state": func(_ *treeID, recs map[string]*record) {
			recs["team/ui/README.md"].Local.CtimeNs = time.Now().Add(time.Hour).UnixNano()
		},
	} {
		for _, lost := range []string{"no loss", "a loss that waits", "a loss whose agent could still write"} {
			t.Run(name+", "+lost, func(t *testing.T) {
				t.Parallel()
				mac, server, h, before := twoProjects(t)
				online, lastAck := offline(mac), tick()
				switch lost {
				case "a loss that waits":
					mac.write("team/ui/who.txt", "agent")
					mac.lose("team/ui", lastAck, tick())
				case "a loss whose agent could still write":
					mac.write("team/ui/who.txt", "agent")
					mac.lose("team/ui", lastAck, time.Time{})
				}
				tick()
				mac.away(true)
				mac.mv("team/foo", "team/bar")
				_, _ = mac.s.Flush(testCtx(t), testNS)
				mac.stop()
				mac.remove("team/ui/README.md")
				mac.editRecords(edit)
				mac.away(false)
				online()
				sent := len(mac.st.requests())
				mac.start()
				for range 2 {
					mac.flush()
					server.flush()
				}
				h.want(t, before, nil, map[string]string{"team/foo": "team/foo", "team/ui": "team/ui", "team/bar": ""})
				if n := countDeletes(mac.st.requests()[sent:]); n != 0 {
					t.Errorf("%d deletes sent", n)
				}
				for _, d := range []*device{mac, server} {
					d.mustRead("team/foo/who.txt", "team/foo")
					d.mustRead("team/foo/only.txt", "team/foo")
					d.mustRead("team/bar/only.txt", "team/foo")
					d.mustRead("team/ui/who.txt", "team/ui")
					d.mustRead("team/ui/README.md", "read me\n")
					if n := len(d.conflictCopies("team/ui", "who.txt")); (n == 1) != (lost != "no loss") {
						t.Errorf("%s has %v", d.name, d.names("team/ui"))
					}
				}
			})
		}
	}
}
