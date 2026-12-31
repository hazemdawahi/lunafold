package sync

import (
	"context"
	"fmt"
	"maps"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// refused fails unless Hold says no for now, and begins nothing.
func (c *jobsHere) refused(folder, why string) {
	c.d.t.Helper()
	if err := c.ask(folder); !contract.IsCode(err, contract.CodeUnavailable) {
		c.d.t.Errorf("%s: Hold answers %v", why, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.in) > 0 {
		c.d.t.Errorf("%s: it began all the same", why)
		c.in = nil
	}
}

// A command begins only on whole files: not while half of a commit is here, while git works in the project, while the disk has no room,
// or while a commit that the hub told of is not read. What waits in another project does not count.
func TestHoldBeginsOnWholeFilesOnly(t *testing.T) {
	r, a, b, cmd := jobPair(t, contract.DeviceMachine)
	a.write("proj/a.py", "one\n")
	a.write("proj/.git/HEAD", "ref: refs/heads/main\n")
	a.write("other/.git/HEAD", "ref: refs/heads/main\n")
	r.settle()
	b.st.mu.Lock()
	b.st.onGetBlob = func(sha string) error {
		if sha == digestBytes([]byte("second half\n")).Chunks[0].SHA256 {
			return contract.NewError(contract.CodeUnavailable, "the line is cut")
		}
		return nil
	}
	b.st.mu.Unlock()
	a.write("proj/a.py", "first half\n")
	a.write("proj/b.py", "second half\n")
	a.flush()
	_, _ = b.s.Apply(testCtx(t), testNS)
	cmd.refused("proj", "half of a commit")
	b.onGetBlob(nil)
	r.settle()
	b.mustRead("proj/b.py", "second half\n")

	b.write("proj/.git/index.lock", "")
	b.write("other/.git/index.lock", "")
	dev := "ref: refs/heads/dev\n"
	a.write("proj/.git/HEAD", dev)
	a.write("other/.git/HEAD", dev)
	a.flush()
	b.apply()
	cmd.refused("proj", "git works in it")
	b.remove("proj/.git/index.lock")
	eventually(t, 15*time.Second, "git's file to come", func() bool { b.apply(); got, _ := b.read("proj/.git/HEAD"); return got == dev })
	if got, _ := b.read("other/.git/HEAD"); got == dev {
		t.Fatal("nothing waits in the other project")
	}
	cmd.begin("proj") // what waits beside it is not its business
	cmd.end("proj")
	b.remove("other/.git/index.lock")
	r.settle()

	diskFull.Store(true)
	t.Cleanup(func() { diskFull.Store(false) })
	a.write("proj/c.py", "needs room\n")
	a.flush()
	_, _ = b.s.Apply(testCtx(t), testNS)
	cmd.refused("proj", "no room")
	diskFull.Store(false)
	eventually(t, 15*time.Second, "room", func() bool { _, err := b.s.Apply(testCtx(t), testNS); return err == nil })
	r.settle()
	b.mustRead("proj/c.py", "needs room\n")

	a.write("proj/d.py", "told and not read\n")
	head := a.flush()
	cut := func(err error) {
		b.st.mu.Lock()
		defer b.st.mu.Unlock()
		b.st.onAsk = func() error { return err }
	}
	tell := func() {
		cut(contract.NewError(contract.CodeUnavailable, "the line is cut"))
		b.onEngine(func(_ context.Context, e *engine) error { e.noteHead(head); return nil })
	}
	tell()
	cmd.refused("proj", "a commit is not read")
	cut(nil)
	r.settle()
	cmd.begin("proj")

	// A second command begins at once, although something waits for the first one, and it keeps the same files.
	was := b.looks("proj")
	a.write("proj/d.py", "later\n")
	a.flush()
	b.apply()
	a.write("proj/a.py", "later too\n")
	head = a.flush()
	tell()
	cmd.begin("proj/sub")
	cut(nil)
	cmd.end("proj")
	b.apply()
	b.looksLike("proj", was)
	cmd.end("proj/sub")
	r.settle()
	b.mustRead("proj/d.py", "later\n")
	b.mustRead("proj/a.py", "later too\n")
	same(t, "", a, b)
}

// Another project gets files all day, and each time that one of them is here the next one is at the hub. A command in this project waits
// for what was there when it asked for the first time, and for nothing that came later.
func TestHoldWhileAnotherProjectSyncsAllDay(t *testing.T) {
	r, a, b, cmd := jobPair(t, contract.DeviceMachine)
	a.write("proj/a.py", "one\n")
	a.write("proj/.git/HEAD", "ref: refs/heads/main\n")
	a.write("big/.git/HEAD", "ref: refs/heads/main\n")
	r.settle()
	var n atomic.Int64
	comes := func() {
		i := n.Add(1)
		b.s.OnHead(testNS, r.c.commitAs("dev_other", "Other", r.c.fileChange(fmt.Sprintf("big/f%d.bin", i), fmt.Sprint(i), contract.BaseAbsent())).Seq)
	}
	b.onGetBlob(func(string) error { comes(); return nil })
	defer b.onGetBlob(nil)
	comes()
	a.write("proj/a.py", "two\n")
	a.flush()
	comes()
	first, err := cmd.askUpTo("proj", 0)
	for no := 0; err != nil; no++ {
		if no == 20 {
			t.Fatalf("no command begins, and %d files of the other project came: %v", n.Load(), err)
		}
		if !contract.IsCode(err, contract.CodeUnavailable) || first == 0 {
			t.Fatalf("Hold reads up to %d: %v", first, err)
		}
		time.Sleep(50 * time.Millisecond)
		var again int64
		if again, err = cmd.askUpTo("proj", first); again != first {
			t.Fatalf("it reads up to %d now, and up to %d before", again, first)
		}
	}
	b.mustRead("proj/a.py", "two\n")
}

// The command's folder is named in other letters than it has. The disk finds it all the same, so it waits for what comes there.
func TestHoldInAFolderInOtherLetters(t *testing.T) {
	r, a, b, cmd := jobPair(t, contract.DeviceLaptop)
	a.write("proj/a.py", "one\n")
	a.write("proj/.git/HEAD", "ref: refs/heads/main\n")
	r.settle()
	b.write("proj/.git/index.lock", "")
	dev := "ref: refs/heads/dev\n"
	a.write("proj/a.py", "of dev\n")
	a.write("proj/.git/HEAD", dev)
	a.flush()
	b.apply()
	if _, holds := b.s.AppliedPast(testNS, "Proj"); holds != "proj/.git/HEAD" {
		t.Errorf("AppliedPast names %q", holds)
	}
	cmd.refused("Proj", "half of a checkout is here")
	b.remove("proj/.git/index.lock")
	eventually(t, 15*time.Second, "the other half to come", func() bool { b.apply(); got, _ := b.read("proj/.git/HEAD"); return got == dev })
	cmd.begin("Proj")
	a.write("proj/a.py", "later\n")
	a.flush()
	b.apply()
	b.mustRead("proj/a.py", "of dev\n")
	if got := b.s.WaitsIn(testNS, "Proj"); got != "proj/a.py" {
		t.Errorf("WaitsIn names %q", got)
	}
	cmd.end("Proj")
	r.settle()
	same(t, "", a, b)
}

// A yes to a change that waits for a review does nothing while a command keeps the project, so it is not taken: the review stays, and the
// yes counts after the end. A no writes nothing here, and counts at once.
func TestAYesToAReviewWhileACommandRuns(t *testing.T) {
	for _, yes := range []bool{true, false} {
		t.Run(fmt.Sprint("yes ", yes), func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Srv", contract.DeviceMachine), c.device("Runs", contract.DeviceLaptop)
			cmd := runs(b)
			r := &repo{t: t, c: c, devs: []*device{a, b}}
			b.write("proj/.git/HEAD", "ref: refs/heads/main\n")
			b.write("proj/.mcp.json", "{}\n")
			r.settle()
			a.write("proj/.mcp.json", `{"new": 1}`)
			a.flush()
			b.apply()
			cmd.begin("proj")
			if !yes {
				if err := b.s.RejectReview(testCtx(t), testNS, "proj/.mcp.json"); err != nil {
					t.Fatal(err)
				}
			} else if err := b.s.AcceptReview(testCtx(t), testNS, "proj/.mcp.json"); !contract.IsCode(err, contract.CodeConflict) {
				t.Errorf("the yes is answered with %v", err)
			}
			b.mustRead("proj/.mcp.json", "{}\n")
			if left := len(b.s.Reviews(testNS)); left != map[bool]int{true: 1}[yes] {
				t.Errorf("%d reviews wait", left)
			}
			cmd.end("proj")
			want := "{}\n"
			if yes {
				want = `{"new": 1}`
				if err := b.s.AcceptReview(testCtx(t), testNS, "proj/.mcp.json"); err != nil {
					t.Fatal(err)
				}
			}
			r.settle()
			a.mustRead("proj/.mcp.json", want)
			b.mustRead("proj/.mcp.json", want)
			if left := b.s.Reviews(testNS); len(left) > 0 {
				t.Errorf("it is asked again: %v", left)
			}
		})
	}
}

// Whoever asked is gone by the time that the engine comes to it: begin does nothing, and nothing stands still.
func TestHoldForSomebodyWhoLeft(t *testing.T) {
	t.Parallel()
	r, a, b, cmd := jobPair(t, contract.DeviceMachine)
	a.write("proj/a.py", "one\n")
	r.settle()
	if _, err := b.s.Hold(testCtx(t), testNS, "proj", 0, func() {}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(testCtx(t))
	cancel()
	if _, err := b.s.Hold(ctx, testNS, "proj", 0, func() { cmd.in = append(cmd.in, "proj") }); err == nil && len(cmd.in) == 0 {
		t.Error("Hold says yes and began nothing")
	}
	cmd.end("proj")
	a.write("proj/a.py", "two\n")
	a.flush()
	b.apply()
	b.mustRead("proj/a.py", "two\n")
}

// A place of the command's results is taken elsewhere: by a folder in other capitals, by a file, or by files in a folder that the command
// took away. What the hub does not take waits, all other results go, and every text is there in the end.
func TestResultsWhosePlaceIsTaken(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for name, tc := range map[string]struct {
			theirs, ours map[string]string // "": the folder is taken away
			not          string
		}{
			"other capitals": {map[string]string{"proj/outputs/x.txt": "theirs\n"}, map[string]string{"proj/Outputs/r.txt": "ours\n"}, "proj/Outputs/r.txt"},
			"a file above":   {map[string]string{"proj/out": "theirs\n"}, map[string]string{"proj/out/r.txt": "ours\n"}, "proj/out/r.txt"},
			"a folder where a file is": {map[string]string{"proj/out/x.txt": "theirs\n"}, map[string]string{"proj/out": "ours\n"},
				""},
			"a folder that is not empty": {map[string]string{"proj/old/new.txt": "theirs\n"}, map[string]string{"proj/old": "", "proj/kept.txt": "ours\n"}, ""},
		} {
			for _, pulled := range []bool{false, true} {
				t.Run(string(kind)+", "+name+map[bool]string{true: ", known", false: ", not known"}[pulled], func(t *testing.T) {
					t.Parallel()
					r, a, b, cmd := jobPair(t, kind)
					a.write("proj/old/was.txt", "was\n")
					a.write("proj/a.py", "one\n")
					a.write("beside/b.txt", "one\n")
					r.settle()
					cmd.begin("proj")
					for p, text := range tc.theirs {
						a.write(p, text)
					}
					a.flush()
					if pulled {
						b.apply()
					}
					for p, text := range tc.ours {
						if text == "" {
							b.remove(p)
						} else {
							b.write(p, text)
						}
					}
					b.write("proj/free.txt", "goes\n")
					b.write("beside/b.txt", "goes too\n")
					was := b.looks("proj")
					for range 3 {
						b.flush()
						b.apply()
					}
					b.rescan()
					b.looksLike("proj", was)
					a.apply()
					a.mustRead("proj/free.txt", "goes\n")
					a.mustRead("beside/b.txt", "goes too\n")
					if _, there := r.c.entry(tc.not); there && tc.not != "" {
						t.Errorf("%s went", tc.not)
					}
					cmd.end("proj")
					r.settleAll()
					same(t, "", a, b)
					texts := []string{"goes\n", "one\n"}
					for _, all := range []map[string]string{tc.theirs, tc.ours} {
						for text := range maps.Values(all) {
							if text != "" {
								texts = append(texts, text)
							}
						}
					}
					has(t, "proj", texts, a, b)
				})
			}
		}
	}
}
