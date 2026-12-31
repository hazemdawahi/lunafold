package sync

import (
	"fmt"
	"os"
	"runtime"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// machineIsQuicker has a server change these rule files right before the laptop's next commit reaches the router.
func (c *cluster) machineIsQuicker(l *device, rules ...string) (saved func()) {
	done := make(chan struct{})
	var once gosync.Once
	l.st.onCommit = func(contract.CommitRequest) error {
		<-done
		once.Do(func() {
			for _, p := range rules {
				c.commitAs("dev_mach", "Mach", c.fileChange(p, "# nothing\n", contract.BaseVersion(c.mustEntry(p).Version)))
			}
		})
		return nil
	}
	return func() { close(done) }
}

// The owner's rules became a conflict copy. Later the owner tidies up there: takes the lines out of the copy to put them back into the
// rule file. That is an edit of a file like any other, and the rules stay as they were, also when a rule keeps the copy on this
// laptop.
func TestOwnerTidiesUpTheConflictCopyOfTheRules(t *testing.T) {
	for name, mine := range map[string]string{"the copy syncs": "", "a rule leaves the copy out": "*conflict*\n"} {
		t.Run(name, func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceLaptop)
			c, l := r.c, r.d
			c.device("Mach", contract.DeviceMachine)
			l.write(".gitignore", "private/\n"+mine)
			l.flush()
			r.advance(time.Minute, time.Second)
			saved := c.machineIsQuicker(l, ".gitignore")
			l.write(".gitignore", "private/\nother/\n"+mine)
			saved()
			l.flush()
			r.advance(contract.GitLockMaxWaitMs*time.Millisecond, time.Minute)
			l.flush()
			l.mustRead(".gitignore", "# nothing\n")
			copies := l.conflictCopies("", ".gitignore")
			if len(copies) != 1 {
				t.Fatalf("copies %q", copies)
			}
			l.write("private/notes.txt", privateNotes)
			l.write("other/notes.txt", privateNotes)
			l.flush()
			l.write(copies[0], "# moved\n")
			l.flush()
			r.advance(time.Minute, time.Second)
			l.flush()
			neverUploaded(c, privateNotes)
		})
	}
}

// A server changed the rules twice, and the owner takes the text of its first change back, as with an undo in the editor: that is the
// owner's own save, and it counts for what goes up with it.
func TestOwnerTakesAnEarlierVersionOfTheRulesBack(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write(".gitignore", "private/\n")
	l.write("other/there.txt", "there")
	l.flush()
	l.settle()
	for _, text := range []string{"private/\nother/\n", "# nothing\n"} {
		c.commitAs("dev_mach", "Mach", c.fileChange(".gitignore", text, contract.BaseVersion(c.mustEntry(".gitignore").Version)))
		l.apply()
		l.mustRead(".gitignore", text)
	}
	l.settle()
	l.write(".gitignore", "private/\nother/\n")
	l.write("other/notes.txt", privateNotes)
	l.flush()
	neverUploaded(c, privateNotes)
}

// A rule file that is a protected one too has an own copy, since another laptop changed it. Then a server changes it, and the owner
// accepts that version: it counts for what goes up from then on, whether it leaves out more or less.
func TestAcceptedRulesCountForUploads(t *testing.T) {
	for _, rule := range []string{"repo/.git/info/exclude", ".vscode/.gitignore"} {
		for _, again := range []bool{false, true} {
			t.Run(fmt.Sprint(rule, " restart ", again), func(t *testing.T) {
				c := newCluster(t)
				a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
				c.device("Mach", contract.DeviceMachine)
				dir := parentOf(rule)
				if dir != ".vscode" {
					dir = "repo"
					a.write("repo/.git/HEAD", "ref: refs/heads/main\n")
				}
				a.write(rule, "big/\n")
				a.write(dir+"/secret/there.md", "there")
				a.flush()
				b.apply()
				b.settle()
				a.write(rule, "big/\n# alpha\n")
				a.flush()
				b.apply()
				b.settle()
				b.mustRead(rule, "big/\n# alpha\n")
				c.commitAs("dev_mach", "Mach", c.fileChange(rule, "secret/\n", contract.BaseVersion(c.mustEntry(rule).Version)))
				b.apply()
				b.settle()
				if again {
					b.restart()
				}
				if err := b.s.AcceptReview(testCtx(t), testNS, rule); err != nil {
					t.Fatal(err)
				}
				b.settle()
				b.mustRead(rule, "secret/\n")
				b.write(dir+"/secret/notes.md", privateNotes)
				b.write(dir+"/big/model.txt", "weights")
				b.flush()
				eventually(t, 20*time.Second, "big/ to go up", func() bool { _, ok := c.entry(dir + "/big/model.txt"); return ok })
				neverUploaded(c, privateNotes)
			})
		}
	}
}

// The owner saves a rule for one of the files of a request that is on its way. That file stays here, the others go up, and the flush
// says that all is done.
func TestARuleSavedWhileARequestGoesOut(t *testing.T) {
	for _, n := range []int{1, 20} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			c := newCluster(t)
			l := c.device("Laptop", contract.DeviceLaptop)
			l.write("first.txt", "first")
			l.flush()
			l.settle()
			var armed, done atomic.Bool
			l.st.onMissing = func() { armed.Store(true) }
			l.st.onAsk = func() error {
				if armed.Load() && done.CompareAndSwap(false, true) {
					l.write(".lunafoldignore", "private/\n")
				}
				return nil
			}
			for i := range n {
				l.write(fmt.Sprintf("a/%03d.txt", i), fmt.Sprint("text ", i))
			}
			l.write("private/notes.txt", privateNotes)
			l.flush()
			neverUploaded(c, privateNotes)
			for i := range n {
				c.mustEntry(fmt.Sprintf("a/%03d.txt", i))
			}
		})
	}
}

// The owner saves two rule files at once, a server was quicker with both, and Lunafold stops before the server's versions are here.
func TestTwoRuleFilesInOneSave(t *testing.T) {
	for _, rules := range [][2]string{{".gitignore", ".lunafoldignore"}, {".gitignore", "app/.gitignore"}, {"App/.gitignore", "App/.lunafoldignore"}} {
		for _, stops := range []bool{false, true} {
			t.Run(fmt.Sprint(rules, " stops ", stops), func(t *testing.T) {
				c := newCluster(t)
				l := c.device("Laptop", contract.DeviceLaptop)
				c.device("Mach", contract.DeviceMachine)
				l.write(rules[0], "a/\n")
				l.write(rules[1], "b/\n")
				l.flush()
				l.settle()
				saved := c.machineIsQuicker(l, rules[:]...)
				var away atomic.Bool
				if stops {
					l.st.onAsk = func() error {
						if _, err := os.Lstat(l.abs(rules[1])); err != nil {
							away.Store(true)
						}
						if away.Load() {
							return routerDown()
						}
						return nil
					}
				}
				l.write(rules[0], "a/\nx/\n")
				l.write(rules[1], "b/\ny/\n")
				saved()
				_, _ = l.s.Flush(testCtx(t), testNS) // it fails when the router is away
				l.st.mu.Lock()
				l.st.onAsk = nil
				l.st.mu.Unlock()
				if stops {
					l.restart()
				}
				l.settle()
				for i, folders := range [][]string{{"a", "x"}, {"b", "y"}} {
					for _, d := range folders {
						l.write(joinPath(parentOf(rules[i]), d+"/notes.txt"), privateNotes)
					}
				}
				l.flush()
				neverUploaded(c, privateNotes)
			})
		}
	}
}

// Lunafold cannot put the owner's rule file aside, as in a folder where nobody may write for a moment. The file is still there and
// speaks for itself, so no copy of its lines governs after it: not when the owner takes the file away later.
func TestRulesThatCannotBePutAsideSpeakForThemselves(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a folder without the right to write keeps nobody from it here")
	}
	r := newRetryRig(t, contract.DeviceLaptop)
	c, l := r.c, r.d
	c.device("Mach", contract.DeviceMachine)
	l.write("app/.gitignore", "private/\n")
	l.flush()
	r.advance(time.Minute, time.Second)
	saved := c.machineIsQuicker(l, "app/.gitignore")
	l.write("app/.gitignore", "private/\nother/\n")
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ok(os.Chmod(l.abs("app"), 0o555))
	defer os.Chmod(l.abs("app"), 0o755)
	saved()
	_, _ = l.s.Flush(testCtx(t), testNS)
	l.mustRead("app/.gitignore", "private/\nother/\n")
	if own := l.savedOwnRule("app/.gitignore"); own != (ownRule{}) {
		t.Errorf("a copy of lines that the file still has: %+v", own)
	}
	ok(os.Chmod(l.abs("app"), 0o755))
	r.advance(time.Hour, time.Minute)
	l.flush()
	l.mustRead("app/.gitignore", "# nothing\n")
	l.write("app/other/notes.txt", privateNotes)
	l.flush()
	neverUploaded(c, privateNotes)
}
