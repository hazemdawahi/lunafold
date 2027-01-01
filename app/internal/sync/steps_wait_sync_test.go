package sync

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The text of a person, over which a server wrote or which it deleted, and on that a computer goes on. In one pull it is put away first. It has
// to be so as well when the change waits here in between (state.md §18.5).
func TestHubAServerStepBetween(t *testing.T) {
	for _, how := range []string{"at once", "a command", "a command, one by one", "a command and a restart", "no room", "no room, one by one"} {
		for _, gone := range []bool{false, true} {
			for _, db := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, a delete: %v, a database: %v", how, gone, db), func(t *testing.T) {
					t.Parallel()
					p, at := "work/a.txt", "work/a.txt" // at: where the text is
					put := func(d *device, text string) { d.write(p, text) }
					text := func(s string) string { return s }
					if db {
						p, at = "work/a.db", "work/a.db-wal"
						put = func(d *device, text string) { d.putDB(p, "base", text) }
						text = func(s string) string { return walText("base", s) }
					}
					c := newCluster(t)
					b := c.device("Mac", contract.DeviceLaptop)
					put(b, "of the person")
					b.flush()
					cmd := runs(b)
					s := c.device("Box", contract.DeviceMachine)
					s.apply()
					s.mustRead(at, text("of the person"))
					switch {
					case strings.HasPrefix(how, "a command"):
						cmd.begin("work")
					case strings.HasPrefix(how, "no room"):
						b.onGetBlob(func(string) error { return syscall.ENOSPC })
					}
					if s.tick(); gone {
						s.remove(p)
						_, _ = os.Remove(s.abs(p+"-wal")), os.Remove(s.abs(p+"-shm"))
					} else {
						put(s, "of the server")
					}
					s.flush()
					if strings.HasSuffix(how, "one by one") {
						_, _ = b.s.Apply(testCtx(t), testNS)
					}
					n := c.device("New", contract.DeviceLaptop)
					n.apply()
					n.tick()
					put(n, "of the new one")
					n.flush()
					_, _ = b.s.Apply(testCtx(t), testNS)
					if strings.HasSuffix(how, "restart") {
						b.restart()
						_, _ = b.s.Apply(testCtx(t), testNS)
					}
					if strings.HasPrefix(how, "a command") {
						cmd.end("work")
					}
					b.onGetBlob(nil)
					eventually(t, 30*time.Second, "the newest text", func() bool {
						_, _ = b.s.Apply(testCtx(t), testNS) // on a full disk it says so
						got, _ := b.read(at)
						return got == text("of the new one")
					})
					rounds(2, b, s, n)
					all := 0
					for _, d := range []*device{b, s, n} {
						all += textsIn(t, d.root)[text("of the person")] + d.keptIn()[text("of the person")]
					}
					if got := b.keptIn(); got[text("of the person")] != 1 {
						t.Errorf("kept/files of the Mac has %v; the text of the person is in %d places of all machines", got, all)
					}
				})
			}
		}
	}
}

// The half of a database that is asked for by its name says the same: a server wrote it on top of one that waits here, and what comes on top of it
// later has to put the rows of the person away.
func TestHubAHalfOfAServerIsNoWay(t *testing.T) {
	const p = "work/a.db"
	c := newCluster(t)
	b := c.device("Mac", contract.DeviceLaptop)
	b.putDB(p, "base", "of the person")
	b.flush()
	n, s := c.device("New", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
	n.apply()
	n.putDB(p, "base", "of the new one")
	n.flush()
	b.onGetBlob(func(string) error { return syscall.ENOSPC })
	_, _ = b.s.Apply(testCtx(t), testNS) // it waits for room
	s.apply()
	s.putDB(p, "base", "of the server")
	s.flush()
	b.inEngine(func(e *engine) {
		if old := e.deferred[walOf(p)]; old.from == 0 {
			t.Errorf("what waits here is %+v", old.k)
		}
		half, _, err := e.askHalf(testCtx(t), walOf(p), known{})
		if err != nil || half == nil {
			t.Errorf("the half is %v: %v", half, err)
		} else if !half.keep || half.from != 0 {
			t.Errorf("what is here is put away for it: %v, and the way begins at %d", half.keep, half.from)
		}
	})
}

// The plan alone: a lost machine cannot have seen what is here, whatever it signs. What comes on top of it by itself later has not seen it either.
func TestHubAStepOfALostMachineIsNoWay(t *testing.T) {
	const p = "work/a.txt"
	rules := signedRules{}
	en := func(text string) *contract.Entry {
		return &contract.Entry{Path: p, Kind: contract.EntryFile, ContentID: digestBytes([]byte(text)).ContentID}
	}
	change := func(text string, before, stamp int64) checked {
		s := &contract.ChangeSigned{By: "m", Before: before, Stamp: stamp}
		return checked{incoming: incoming{Path: p, Entry: en(text), Signed: s}, By: contract.Machine{ID: "m", Kind: contract.KindComputer},
			K: known{Stamp: stamp, By: "m", Sum: text, Saw: before}, Saw: before}
	}
	h := here{Is: standsTaken, K: known{Stamp: 100, By: "a", Sum: "here"}, Content: contentOf(*en("here"))}
	thief, later := change("of the thief", 100, 200).ofLost(50), change("later", 200, 300)
	both := rules.plan(h, []checked{thief, later}, false)
	if n := len(both.Steps); n == 0 || both.Steps[n-1].Do != deedBoth {
		t.Fatalf("in one pull: %+v", both.Steps)
	}
	first := rules.plan(h, []checked{thief}, false)
	later.From = first.Steps[0].In.From // as the work "ahead" keeps it (countAhead, shownFrom)
	alone := rules.plan(h, []checked{later}, true)
	if s := alone.Steps[len(alone.Steps)-1]; s.Do != deedBoth && !s.Keep {
		t.Errorf("by its name alone: %v, and nothing is kept: the way begins at %d", s.Do, later.From)
	}
}

// down counts from n-1 on, for what several goroutines ask.
func down(n int) func() int {
	var left atomic.Int64
	left.Store(int64(n))
	return func() int { return int(left.Add(-1)) }
}

// A change waits here, the next one comes, and the line breaks before that one is here: the next pull still knows the steps between (state.md §18.5).
func TestTheLineBreaksWhileAStepWaits(t *testing.T) {
	needsGit(t)
	for _, why := range []string{"git works there", "a full disk"} {
		for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
			for at := range 6 {
				t.Run(fmt.Sprintf("%s, %s, after %d requests", why, kind, at), func(t *testing.T) {
					t.Parallel()
					r, a, b, _ := jobPair(t, kind)
					git := why == "git works there"
					a.write("proj/a.txt", "one\n")
					if git {
						a.gitIn("proj", "init", "-q", "-b", "main")
						a.commitIn("proj", "base")
					}
					r.settle()
					save := func(i int) {
						a.write("proj/a.txt", fmt.Sprintf("edit %d\n", i))
						if git {
							a.commitIn("proj", fmt.Sprint("edit ", i))
						}
						a.flush()
					}
					if git {
						b.write("proj/.git/index.lock", "")
					} else {
						b.onGetBlob(func(string) error { return syscall.ENOSPC })
					}
					save(0)
					_, _ = b.s.Apply(testCtx(t), testNS)
					if git {
						b.remove("proj/.git/index.lock")
					}
					b.onGetBlob(nil)
					save(1)
					left := down(at)
					b.st.mu.Lock()
					b.st.onAsk = func() error {
						if left() < 0 {
							return contract.NewError(contract.CodeUnavailable, "the line broke")
						}
						return nil
					}
					b.st.mu.Unlock()
					_, err := b.s.Apply(testCtx(t), testNS)
					b.st.mu.Lock()
					b.st.onAsk = nil
					b.st.mu.Unlock()
					t.Logf("the pull that broke: %v", err)
					r.settleAll()
					same(t, "", a, b)
					b.mustRead("proj/a.txt", "edit 1\n")
					b.putsNothingAway()
					a.putsNothingAway()
				})
			}
		}
	}
}

// A command ends, one step was seen while it ran and two were not, and the line breaks in the round that lets all in: the next round still asks the feed before
// anything counts as hidden (state.md §18.5).
func TestTheLineBreaksWhenACommandEnds(t *testing.T) {
	needsGit(t)
	for _, git := range []bool{false, true} {
		for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
			for at := range 10 {
				t.Run(fmt.Sprintf("git %v, %s, after %d requests", git, kind, at), func(t *testing.T) {
					t.Parallel()
					r, a, b, cmd := jobPair(t, kind)
					a.write("proj/a.txt", "one\n")
					a.write("proj/b.txt", "one\n")
					if git {
						a.gitIn("proj", "init", "-q", "-b", "main")
						a.commitIn("proj", "base")
					}
					r.settle()
					cmd.begin("proj")
					for i := range 3 {
						a.write("proj/a.txt", fmt.Sprintf("edit %d\n", i))
						if i == 0 {
							a.write("proj/b.txt", "two\n")
						}
						if git {
							a.commitIn("proj", fmt.Sprint("edit ", i))
						}
						a.flush()
						if i == 0 {
							b.apply()
						}
					}
					left := down(at)
					b.st.mu.Lock()
					b.st.onAsk = func() error {
						if left() < 0 {
							return contract.NewError(contract.CodeUnavailable, "the line broke")
						}
						return nil
					}
					b.st.mu.Unlock()
					cmd.end("proj")
					_, err := b.s.Apply(testCtx(t), testNS)
					b.st.mu.Lock()
					b.st.onAsk = nil
					b.st.mu.Unlock()
					t.Logf("the round that broke: %v", err)
					r.settleAll()
					same(t, "", a, b)
					b.mustRead("proj/a.txt", "edit 2\n")
					b.putsNothingAway()
					a.putsNothingAway()
				})
			}
		}
	}
}

// A listing of the index, and a question for a name when a command ended, show the newest version alone. While that one waits here, nobody
// hears that the folder has what came before it: a command would run on old files (state.md §6, §18.5).
func TestHowFarAFolderIsWhileItsNewestWaits(t *testing.T) {
	needsGit(t)
	for _, how := range []string{"the feed", "the index", "after a command"} {
		for _, why := range []string{"git works there", "a full disk"} {
			t.Run(how+", "+why, func(t *testing.T) {
				t.Parallel()
				r, a, b, cmd := jobPair(t, contract.DeviceMachine)
				a.write("proj/a.txt", "one\n")
				a.gitIn("proj", "init", "-q", "-b", "main")
				one, two := a.commitIn("proj", "one"), a.commitIn("proj", "two")
				a.gitIn("proj", "branch", "topic")
				r.settle()
				if how == "after a command" {
					cmd.begin("proj")
				}
				a.gitIn("proj", "branch", "-f", "topic", one) // with objects that are here already: they would hold the folder by themselves
				second := a.flush()
				if how == "after a command" {
					b.apply()
				}
				a.gitIn("proj", "branch", "-f", "topic", two)
				a.flush()
				if why == "git works there" {
					b.write("proj/.git/index.lock", "")
				} else {
					b.onGetBlob(func(string) error { return syscall.ENOSPC })
				}
				switch how {
				case "the index":
					b.lie(func(l *lies) { l.expired = true })
				case "after a command":
					b.apply()
					cmd.end("proj")
				}
				for range 2 {
					_, _ = b.s.Apply(testCtx(t), testNS) // on a full disk it says so
					if seq, holds := b.s.AppliedPast(testNS, "proj"); seq >= second {
						t.Errorf("the folder is up to %d, and %q waits: the change %d never came", seq, holds, second)
					}
				}
				b.truth()
				if why == "git works there" {
					b.remove("proj/.git/index.lock")
				}
				b.onGetBlob(nil)
				eventually(t, 30*time.Second, "what waited", func() bool {
					_, err := b.s.Apply(testCtx(t), testNS)
					seq, holds := b.s.AppliedPast(testNS, "proj")
					return err == nil && seq > second && holds == ""
				})
				r.settleAll()
				same(t, "", a, b)
				if got := b.gitIn("proj", "rev-parse", "topic"); got != two {
					t.Errorf("topic is %s, want %s", got, two)
				}
			})
		}
	}
}
