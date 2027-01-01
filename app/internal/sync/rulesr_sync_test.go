package sync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The server changed the rules before, and the question waits when the folder gets its new name.
func TestRulesRAsked(t *testing.T) {
	onOnePlace(t)
	for _, k := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
		for _, in := range []string{"", "/Sub"} {
			for _, steps := range []bool{false, true} {
				for _, no := range []bool{false, true} {
					for _, file := range []string{".gitignore", ".lunafoldignore"} {
						t.Run(fmt.Sprintf("%s in%s steps=%t no=%t %s", k, in, steps, no, file), func(t *testing.T) {
							t.Parallel()
							qStory{kind: k, file: file, in: in, hops: [][2]string{{"App", "app"}}, asked: "build/\n", after: "=", steps: steps, no: no}.play(t)
						})
					}
				}
			}
		}
	}
}

// A folder that cannot get its name now, and the one in it can: a folder above may not be written. Later it may.
func TestRulesRHeld(t *testing.T) {
	onOnePlace(t)
	for _, after := range []string{"build/\n", "", qText} {
		for _, both := range []bool{false, true} {
			for _, k := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
				t.Run(fmt.Sprintf("after=%q both=%t %s", after, both, k), func(t *testing.T) {
					t.Parallel()
					c := newCluster(t)
					a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"top/App/Sub/.gitignore": qText, "top/App/Sub/main.py": "main", "top/App/z.txt": "z", "top/t.txt": "t"}))
					a.flush()
					b, box := c.device("Beta", contract.DeviceLaptop), c.device("Box", k)
					rounds(2, b, box, a)
					b.write("top/App/Sub/private.txt", qPrivate)
					b.rescan()
					b.flush()
					look := func(when string) {
						_, err1 := b.s.Apply(testCtx(t), testNS)
						err2 := b.s.Rescan(testCtx(t), testNS)
						_, err3 := b.s.Flush(testCtx(t), testNS)
						if err := errors.Join(err1, err2, err3); err != nil {
							t.Logf("%s: %v", when, err)
						}
						for _, p := range c.remotePaths("") {
							if c.mustEntry(p).Kind == contract.EntryFile && c.remoteContent(p) == qPrivate {
								t.Errorf("LEAK %s the hub has %s", when, p)
							}
						}
					}
					if err := os.Chmod(b.abs("top"), 0o555); err != nil {
						t.Fatal(err)
					}
					defer os.Chmod(b.abs("top"), 0o755)
					end := "top/app/Sub"
					box.rename("top/App", "top/app")
					if both {
						box.rename("top/app/Sub", "top/app/sub")
						end = "top/app/sub"
					}
					if after == "" {
						box.remove(end + "/.gitignore")
					} else {
						box.write(end+"/.gitignore", after)
					}
					box.flush()
					for i := range 3 {
						look(fmt.Sprint("held ", i))
						b.write(b.spelled(end)+"/private2.txt", "two") // no rule names it
					}
					t.Logf("STATE held: spelled %q; asks %q; notes %v; left %d; own %v; hub %q", b.spelled(end), reviewPaths(b), qNotes(b), qLeft(b), qOwn(b), c.remotePaths(""))
					if err := os.Chmod(b.abs("top"), 0o755); err != nil {
						t.Fatal(err)
					}
					for i := range 4 {
						b.restart()
						look(fmt.Sprint("free ", i))
					}
					t.Logf("STATE free: spelled %q; asks %q; notes %v; left %d; own %v; hub %q", b.spelled(end), reviewPaths(b), qNotes(b), qLeft(b), qOwn(b), c.remotePaths(""))
					for _, p := range reviewPaths(b) {
						if !strings.HasPrefix(p, end) {
							t.Errorf("NAME Beta is asked about %s", p)
						}
						if err := b.s.AcceptReview(testCtx(t), testNS, p); err != nil {
							t.Errorf("ANSWER %v", err)
						}
					}
					look("after the yes")
					look("after the yes")
					if got := reviewPaths(b); len(got) > 0 {
						t.Errorf("STILL asks %q", got)
					}
					if got, _ := b.read(end + "/private.txt"); got != qPrivate {
						t.Errorf("LOST %q", got)
					}
					if got := b.spelled(end); got != end {
						t.Errorf("SPELL %q", got)
					}
				})
			}
		}
	}
}

// Lunafold is killed while the rest of the change is still on its way: the folder has its new name, and what was saved last is from before it.
func TestRulesRKilled(t *testing.T) {
	onOnePlace(t)
	for _, after := range []string{"build/\n", "", qText} {
		for _, no := range []bool{false, true} {
			t.Run(fmt.Sprintf("after=%q no=%t", after, no), func(t *testing.T) {
				t.Parallel()
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"App/.gitignore": qText, "App/main.py": "main", "App/z.txt": "z"}))
				a.flush()
				b, box := c.device("Beta", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
				rounds(2, b, box, a)
				b.write("App/private.txt", qPrivate)
				b.rescan()
				b.flush()
				box.rename("App", "app")
				if after == "" {
					box.remove("app/.gitignore")
				} else {
					box.write("app/.gitignore", after)
				}
				box.write("app/z.txt", strings.Repeat("a new text of the server ", 400))
				box.flush()
				saved, cut := filepath.Join(t.TempDir(), "sync.db"), false
				b.onGetBlob(func(string) error {
					if b.spelled("app") == "app" && !cut {
						cut = true
						data, err := os.ReadFile(filepath.Join(b.stateDir, "sync.db"))
						if err = errors.Join(err, os.WriteFile(saved, data, 0o600)); err != nil {
							t.Error(err)
						}
					}
					if cut {
						return contract.NewError(contract.CodeUnavailable, "killed")
					}
					return nil
				})
				_, err := b.s.Apply(testCtx(t), testNS)
				if !cut {
					t.Fatalf("the cut did not happen: %v, %q", err, b.spelled("app"))
				}
				t.Logf("STATE at the cut: on disk %q", b.names("app"))
				b.stop()
				data, err := os.ReadFile(saved)
				if err = errors.Join(err, os.WriteFile(filepath.Join(b.stateDir, "sync.db"), data, 0o600)); err != nil {
					t.Fatal(err)
				}
				b.onGetBlob(nil)
				b.start()
				t.Logf("STATE after the start: asks %q; notes %v; left %d; own %v", reviewPaths(b), qNotes(b), qLeft(b), qOwn(b))
				look := func(when string) {
					_, err1 := b.s.Apply(testCtx(t), testNS)
					err2 := b.s.Rescan(testCtx(t), testNS)
					_, err3 := b.s.Flush(testCtx(t), testNS)
					if err := errors.Join(err1, err2, err3); err != nil {
						t.Logf("%s: %v", when, err)
					}
					if _, there := c.entry("app/private.txt"); there {
						t.Errorf("LEAK %s", when)
					}
				}
				for range 3 {
					look("before an answer")
				}
				asks := reviewPaths(b)
				t.Logf("STATE at rest: asks %q; notes %v; left %d; own %v", asks, qNotes(b), qLeft(b), qOwn(b))
				if len(asks) > 1 || strings.HasPrefix(strings.Join(asks, ""), "App") {
					t.Errorf("NAME Beta is asked about %q", asks)
				}
				for _, p := range asks {
					if no {
						err = b.s.RejectReview(testCtx(t), testNS, p)
					} else {
						err = b.s.AcceptReview(testCtx(t), testNS, p)
					}
					if err != nil {
						t.Errorf("ANSWER %v", err)
					}
				}
				for range 3 {
					look("after the answer")
				}
				t.Logf("END asks %q; notes %v; left %d; own %v; hub %q", reviewPaths(b), qNotes(b), qLeft(b), qOwn(b), c.remotePaths(""))
				if own := qOwn(b); len(own) > 0 {
					t.Errorf("OWN stays without a question: %v", own)
				}
				if got, _ := b.read("app/.gitignore"); no && got != qText {
					t.Errorf("NO the rule file says %q", got)
				}
				if got, _ := b.read("app/private.txt"); got != qPrivate {
					t.Errorf("LOST %q", got)
				}
			})
		}
	}
}

// Beta sends a file into the folder after the old name went and before it heard of the new one, and gives the folder the hub's name itself (takesName).
func TestRulesRTakesName(t *testing.T) {
	onOnePlace(t)
	for _, signed := range []bool{true, false} {
		t.Run(fmt.Sprintf("signed=%t", signed), func(t *testing.T) {
			if !signed {
				withoutBook(t, "the same without signatures")
			}
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"App/Sub/.gitignore": qText, "App/Sub/main.py": "main", "App/z.txt": "z"}))
			a.flush()
			b := c.device("Beta", contract.DeviceLaptop)
			rounds(2, b, a)
			b.write("App/Sub/private.txt", qPrivate)
			b.rescan()
			b.flush()
			for _, p := range []string{"App/Sub/main.py", "App/Sub/.gitignore", "App/Sub", "App/z.txt", "App"} {
				c.commitAs(a.id, "Alpha", c.del(p))
			}
			b.apply()
			b.rescan()
			t.Logf("STATE after the deletes: left %d, notes %v", qLeft(b), qNotes(b))
			now := time.Now().UnixMilli()
			c.commitAs(a.id, "Alpha", contract.Mkdir("app", contract.BaseAbsent(), now), c.put("app/z.txt", "z"))
			b.write("App/new.txt", "new")
			_, err := b.s.Flush(testCtx(t), testNS) // before it hears of app
			t.Logf("STATE after the flush: %v; spelled %q; left %d, notes %v; hub %q", err, b.spelled("app"), qLeft(b), qNotes(b), c.remotePaths(""))
			for range 3 {
				b.apply()
				b.rescan()
				b.flush()
			}
			for _, p := range c.remotePaths("") {
				if c.mustEntry(p).Kind == contract.EntryFile && c.remoteContent(p) == qPrivate {
					t.Errorf("LEAK the hub has %s", p)
				}
			}
			t.Logf("END left %d, notes %v; hub %q", qLeft(b), qNotes(b), c.remotePaths(""))
		})
	}
}

var _ = context.Background
