package sync

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// App/.gitignore leaves private.txt out on Beta. A server (or Alpha) gives App other capitals. Nobody has said yes to anything yet.
func TestNamesDWhatARuleLeavesOut(t *testing.T) {
	onOnePlace(t)
	for _, kind := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
		for _, rename := range []string{"app", "other", "app, and Beta says yes"} {
			t.Run(fmt.Sprintf("%s renames App to %s", kind, rename), func(t *testing.T) {
				rename, yes := strings.CutSuffix(rename, ", and Beta says yes")
				t.Parallel()
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"App/.gitignore": "private.txt\n", "App/main.py": "main"}))
				a.flush()
				b, box := c.device("Beta", contract.DeviceLaptop), c.device("Box", kind)
				rounds(2, b, box, a)
				b.write("App/private.txt", "nobody else may read this")
				b.rescan()
				b.flush()
				box.rename("App", rename)
				box.flush()
				for i := range 4 {
					_, err1 := b.s.Apply(testCtx(t), testNS)
					err2 := b.s.Rescan(testCtx(t), testNS)
					_, err3 := b.s.Flush(testCtx(t), testNS)
					t.Logf("STATE round %d: %v %v %v, Beta waits for a yes to %q, the hub has %q", i, err1, err2, err3, reviewPaths(b), c.remotePaths(""))
				}
				for i := 0; yes && i < 4; i++ {
					for _, p := range reviewPaths(b) {
						t.Logf("STATE Beta says yes to %s: %v", p, b.s.AcceptReview(testCtx(t), testNS, p))
						_ = b.s.Rescan(testCtx(t), testNS)
						_, _ = b.s.Flush(testCtx(t), testNS)
					}
				}
				for _, p := range c.remotePaths("") {
					if c.mustEntry(p).Kind == contract.EntryFile && c.remoteContent(p) == "nobody else may read this" {
						t.Errorf("LEAK: the hub has %s, which .gitignore left out", p)
					}
				}
				_, _ = box.s.Apply(testCtx(t), testNS)
				if n := textsIn(t, box.root)["nobody else may read this"]; n > 0 {
					t.Errorf("LEAK: the other machine has it %d times", n)
				}
				if textsIn(t, b.root)["nobody else may read this"] != 1 {
					t.Errorf("LOST: Beta has %v", b.contents())
				}
			})
		}
	}
}

// As TestNamesCAServerThatLeft, without an end at the first error, and with what each round says.
func TestNamesDAServerThatLeft(t *testing.T) {
	onOnePlace(t)
	for _, folder := range []bool{false, true} {
		for _, now := range []string{"work/notes", "work/other"} {
			t.Run(fmt.Sprintf("folder=%v/to %s", folder, now), func(t *testing.T) {
				t.Parallel()
				c := newCluster(t)
				c.ownList()
				a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
				box := c.device("Box", contract.DeviceMachine)
				file := ""
				if folder {
					file = "/one.txt"
				}
				a.puts("work/Notes"+file, "one")
				rounds(2, box, b, a)
				b.stop()
				box.rename("work/Notes", now)
				box.flush()
				rounds(2, a)
				box.stop()
				c.signs.takeOff(a.id, box.id)
				b.start()
				round := func(what string) {
					_, err1 := b.s.Apply(testCtx(t), testNS)
					_, err2 := b.s.Flush(testCtx(t), testNS)
					t.Logf("STATE %s: %v, %v; Beta waits %q not here %q, the hub has %q", what, err1, err2, b.s.PendingPaths(testNS), b.notHere(""), c.remotePaths(""))
				}
				round("before Alpha signs 1")
				round("before Alpha signs 2")
				a.signsNow(t)
				for i := range 4 {
					round(fmt.Sprint("after ", i))
					_, _ = a.s.Apply(testCtx(t), testNS)
				}
				wellC(t, c, []string{"one"}, b, a)
				t.Log(stateOfC(c, a, b))
			})
		}
	}
}

// What Beta asks the hub at rest while the delete stays hidden for good.
func TestNamesDQuestionsAtRest(t *testing.T) {
	onOnePlace(t)
	for _, hides := range []string{"nothing", "the delete", "the delete, with no other spelling"} {
		t.Run(hides, func(t *testing.T) {
			c, a, b := two(t, map[string]string{"work/Notes.txt": "notes", "work/b.txt": "b"})
			was := map[string]shown{"work/Notes.txt": c.nowAt("work/Notes.txt")}
			now := "work/notes.txt"
			if hides == "the delete, with no other spelling" {
				now = "work/other.txt"
			}
			a.rename("work/Notes.txt", now)
			a.flush()
			if hides != "nothing" {
				b.lie(func(l *lies) { maps.Copy(l.instead, was) })
			}
			b.apply()
			b.relists()
			b.flush()
			for i := range 6 {
				asked := b.st.indexCalls()
				_, err1 := b.s.Apply(testCtx(t), testNS)
				one := b.st.indexCalls() - asked
				_, err2 := b.s.Flush(testCtx(t), testNS)
				two := b.st.indexCalls() - asked - one
				err3 := b.s.Rescan(testCtx(t), testNS)
				three := b.st.indexCalls() - asked - one - two
				t.Logf("STATE round %d: Apply asks %d, Flush %d, a full look %d (%v %v %v); last asked for %q", i, one, two, three, err1, err2, err3, last(b.st, 4))
			}
			t.Log(stateOfC(c, a, b))
		})
	}
}

func last(s *testStorage, n int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.prefixes[max(0, len(s.prefixes)-n):]...)
}
