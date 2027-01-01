package sync

import (
	"context"
	"fmt"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// putsNothingAway fails when d put a text of before into kept/files, or has a line that says so.
func (d *device) putsNothingAway() {
	d.t.Helper()
	if got := d.keptIn(); len(got) > 0 {
		d.t.Errorf("%s put %v into kept/files", d.name, got)
	}
	if s := d.signedLine(reasonReplaced); s != "" {
		d.t.Errorf("%s says %q", d.name, s)
	}
}

// A person goes on and commits while a command runs elsewhere. That machine was shown each step, so what it had before is no text that
// somebody may not have known: nothing is put away, and nobody reads a line about it (state.md §18.5).
func TestTheStepsThatWaitedForACommandWereShown(t *testing.T) {
	needsGit(t)
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, how := range []string{"one at a time", "all at once", "a restart between", "the last one at the end", "off at the end"} {
			t.Run(string(kind)+", "+how, func(t *testing.T) {
				t.Parallel()
				r, a, b, cmd := jobPair(t, kind)
				a.write("proj/train.py", "one\n")
				a.write("proj/old.py", "old\n")
				a.gitIn("proj", "init", "-q", "-b", "main")
				a.commitIn("proj", "base")
				r.settle()
				cmd.begin("proj")
				id := ""
				for i := range 3 {
					a.write("proj/train.py", fmt.Sprintf("edit %d\n", i))
					switch i {
					case 0:
						a.remove("proj/old.py")
					case 1:
						a.write("proj/old.py", "new\n")
					}
					id = a.commitIn("proj", fmt.Sprint("edit ", i))
					a.flush()
					switch {
					case how == "all at once", how == "the last one at the end" && i == 2, how == "off at the end" && i > 0:
					case how == "a restart between" && i == 1:
						b.apply()
						b.restart()
					default:
						b.apply()
					}
				}
				if how == "all at once" {
					b.apply()
				}
				b.mustRead("proj/train.py", "one\n")
				if how == "off at the end" { // two of the three steps come only after it
					b.stop()
					cmd.end("proj")
					b.start()
				} else {
					cmd.end("proj")
				}
				b.apply()
				r.settleAll()
				same(t, "", a, b)
				b.mustRead("proj/train.py", "edit 2\n")
				b.mustRead("proj/old.py", "new\n")
				if got := b.gitIn("proj", "rev-parse", "main"); got != id {
					t.Errorf("main is %s, want %s", got, id)
				}
				b.putsNothingAway()
				a.putsNothingAway()
			})
		}
	}
}

// Two commands one after the other: what waited for the first has landed, and the steps that wait for the second begin there.
func TestTheStepsThatWaitedForTheNextCommandWereShown(t *testing.T) {
	needsGit(t)
	for _, restarts := range []bool{false, true} {
		t.Run(fmt.Sprint("a restart: ", restarts), func(t *testing.T) {
			t.Parallel()
			r, a, b, cmd := jobPair(t, contract.DeviceMachine)
			a.write("proj/train.py", "one\n")
			a.gitIn("proj", "init", "-q", "-b", "main")
			a.commitIn("proj", "base")
			r.settle()
			for i := range 6 {
				if i%2 == 0 {
					cmd.begin("proj")
				}
				a.write("proj/train.py", fmt.Sprintf("edit %d\n", i))
				id := a.commitIn("proj", fmt.Sprint("edit ", i))
				a.flush()
				b.apply()
				if i%2 == 0 {
					continue
				}
				cmd.end("proj")
				b.apply()
				eventually(t, 20*time.Second, "what waited for the command", func() bool {
					text, _ := b.read("proj/.git/refs/heads/main")
					return text == id+"\n"
				})
				if restarts {
					b.restart()
				}
			}
			r.settleAll()
			same(t, "", a, b)
			b.mustRead("proj/train.py", "edit 5\n")
			b.putsNothingAway()
			a.putsNothingAway()
		})
	}
}

// The same for what waits for another reason: git works there, a full disk, and a database.
func TestTheStepsThatWaitedWereShown(t *testing.T) {
	needsGit(t)
	for _, tc := range []struct {
		name  string
		waits func(b *device, on bool)
	}{
		{"git works there", func(b *device, on bool) {
			if on {
				b.write("proj/.git/index.lock", "")
			} else {
				b.remove("proj/.git/index.lock")
			}
		}},
		{"a full disk", func(b *device, on bool) {
			b.st.mu.Lock()
			defer b.st.mu.Unlock()
			if b.st.onGetBlob = nil; on {
				b.st.onGetBlob = func(string) error { return syscall.ENOSPC }
			}
		}},
	} {
		for _, restarts := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, a restart: %v", tc.name, restarts), func(t *testing.T) {
				t.Parallel()
				r, a, b, _ := jobPair(t, contract.DeviceLaptop)
				a.write("proj/a.txt", "one\n")
				git := tc.name == "git works there"
				if git {
					a.gitIn("proj", "init", "-q", "-b", "main")
					a.commitIn("proj", "base")
				}
				r.settle()
				tc.waits(b, true)
				first := int64(0)
				for i := range 3 {
					a.write("proj/a.txt", fmt.Sprintf("edit %d\n", i))
					if git {
						a.commitIn("proj", fmt.Sprint("edit ", i))
					}
					if seq := a.flush(); i == 0 {
						first = seq
					}
					_, _ = b.s.Apply(testCtx(t), testNS) // on a full disk it says so
					if seq, holds := b.s.AppliedPast(testNS, "proj"); seq >= first || holds == "" {
						t.Errorf("after edit %d the folder counts as up to %d, and %q waits since %d", i, seq, holds, first)
					}
				}
				if restarts {
					b.restart()
					_, _ = b.s.Apply(testCtx(t), testNS)
				}
				tc.waits(b, false)
				eventually(t, 30*time.Second, "what waited", func() bool {
					text, _ := b.read("proj/a.txt")
					_, holds := b.s.AppliedPast(testNS, "proj")
					return text == "edit 2\n" && holds == ""
				})
				r.settleAll()
				same(t, "", a, b)
				b.putsNothingAway()
			})
		}
	}
	t.Run("a database", func(t *testing.T) {
		t.Parallel()
		r, a, b, cmd := jobPair(t, contract.DeviceMachine)
		a.putDB("run/x.db", "rows", "more")
		r.settle()
		cmd.begin("run")
		for i := range 3 {
			a.putDB("run/x.db", fmt.Sprint("rows ", i), fmt.Sprint("more ", i))
			a.flush()
			b.apply()
		}
		b.holdsDB("run/x.db", "rows", "more")
		cmd.end("run")
		b.apply()
		r.settleAll()
		b.holdsDB("run/x.db", "rows 2", "more 2")
		b.putsNothingAway()
	})
}

// The command commits itself, the answer of the hub gets lost with the program, and the person goes on from that commit: what comes on top of it
// begins there, and not at what was here before it.
func TestWhatCameAfterItsOwnCommitWasShown(t *testing.T) {
	needsGit(t)
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			r, a, b, cmd := jobPair(t, kind)
			a.write("proj/train.py", "one\n")
			a.gitIn("proj", "init", "-q", "-b", "main")
			a.commitIn("proj", "base")
			r.settle()
			cmd.begin("proj")
			b.write("proj/train.py", "of the command\n")
			id := b.commitIn("proj", "of the command")
			b.onCommit(func(req contract.CommitRequest) error {
				if _, err := b.st.Storage.Commit(testCtx(t), testNS, req); err != nil {
					return nil
				}
				return contract.NewError(contract.CodeUnavailable, "the answer was lost")
			})
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			for r.c.remoteContent("proj/.git/refs/heads/main") != id+"\n" || r.c.remoteContent("proj/train.py") != "of the command\n" {
				if _, err := b.s.Flush(ctx, testNS); ctx.Err() != nil {
					t.Fatal(err)
				}
			}
			b.stop()
			b.onCommit(nil)
			for i := range 3 {
				a.apply()
				if i == 0 {
					a.mustRead("proj/train.py", "of the command\n")
				}
				a.write("proj/train.py", fmt.Sprintf("edit %d\n", i))
				id = a.commitIn("proj", fmt.Sprint("edit ", i))
				a.flush()
				if i == 0 {
					b.start()
				}
				b.apply()
			}
			b.mustRead("proj/train.py", "of the command\n")
			cmd.end("proj")
			b.apply()
			r.settleAll()
			same(t, "", a, b)
			b.mustRead("proj/train.py", "edit 2\n")
			if got := b.gitIn("proj", "rev-parse", "main"); got != id {
				t.Errorf("main is %s, want %s", got, id)
			}
			b.putsNothingAway()
			if kind == contract.DeviceLaptop { // what a server writes over a text of a computer is put away there, and said
				a.putsNothingAway()
			}
		})
	}
}

// A command on a server makes its results anew while another command runs here in the same project: the deletes of the server were shown too.
func TestWhatAServerMadeAnewWasShown(t *testing.T) {
	t.Parallel()
	r, a, b, cmd := jobPair(t, contract.DeviceLaptop)
	s := r.c.device("Server", contract.DeviceMachine)
	r.devs = append(r.devs, s)
	s.write("proj/out/a.txt", "one")
	r.settle()
	cmd.begin("proj")
	for i := range 2 {
		s.remove("proj/out/a.txt")
		s.flush()
		b.apply()
		s.write("proj/out/a.txt", fmt.Sprint("result ", i))
		s.flush()
		b.apply()
	}
	b.mustRead("proj/out/a.txt", "one")
	cmd.end("proj")
	b.apply()
	r.settleAll()
	b.mustRead("proj/out/a.txt", "result 1")
	b.putsNothingAway()
	a.putsNothingAway()
}

// A step that the hub kept back is hidden also when the others waited for a command: what is here is put away first.
func TestAHiddenStepStaysHiddenBehindACommand(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	a, b := c.device("Mac", contract.DeviceLaptop, withFiles(map[string]string{"work/a": "one"})), c.device("Runs", contract.DeviceMachine)
	a.flush()
	cmd := runs(b)
	b.apply()
	hidden := c.base.Copy() // what the person's computer is shown from now on has nothing of the server
	a.on(hidden)
	b.write("work/a", "of the server")
	b.flush()
	cmd.begin("work")
	time.Sleep(time.Until(time.UnixMilli(b.knows("work/a").Stamp + 1)))
	for _, text := range []string{"first", "second", "third"} {
		a.write("work/a", text)
		a.flush()
		if text == "first" {
			continue // the server never hears of it
		}
		brings(t, hidden, c.base, "work/a")
		b.apply()
	}
	b.mustRead("work/a", "of the server")
	cmd.end("work")
	rounds(2, b)
	b.mustRead("work/a", "third")
	if got := b.keptIn(); got["of the server"] != 1 {
		t.Errorf("kept/files has %v", got)
	}
}
