//go:build darwin || linux

package sync

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	gosync "sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

const (
	refMain  = "app/.git/refs/heads/main"
	mainLock = refMain + ".lock"
	idOne    = "1111111111111111111111111111111111111111\n"
)

// TestHelperDiesWithALock is no test: it is the program that takes git's lock in the folder of the variable, and is killed.
func TestHelperDiesWithALock(t *testing.T) {
	root, linkless := strings.CutSuffix(os.Getenv("LUNAFOLD_TEST_LOCK_IN"), "|no links")
	if root == "" {
		t.Skip("only as a program of its own")
	}
	if linkless {
		linkEntry = func(dirHandle, string, string) error { return unix.EPERM }
	}
	fs, err := openRoot(root, false)
	if err != nil {
		t.Fatal(err)
	}
	pfd, err := fs.openDir(parentOf(refMain), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gitLock(pfd, refMain); err != nil {
		t.Fatal(err)
	}
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	select {}
}

// diesWithALock has another process take the lock of the branch main in d's folder app, and be killed.
func (d *device) diesWithALock(how string) {
	d.t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperDiesWithALock$")
	cmd.Env = append(os.Environ(), "LUNAFOLD_TEST_LOCK_IN="+d.root+how)
	if out, err := cmd.CombinedOutput(); err == nil || !d.exists(mainLock) {
		d.t.Fatalf("the helper left no lock: %v %s", err, out)
	}
	if words, _ := d.read(mainLock); !deadWords(words) {
		d.t.Fatalf("the lock says %q", words)
	}
}

// A program that is killed while it writes a branch leaves git's lock behind. The next start takes it away, before anything
// comes from another computer, and git and the versions of others go on (state.md §12.2).
func TestAKillLeavesNoLockOfGits(t *testing.T) {
	d, two := repoOnTwo(t)
	d.stop()
	d.diesWithALock("")
	if out, err := d.tryGit("app", "commit", "-q", "--allow-empty", "-m", "refused"); err == nil {
		t.Fatalf("git does not mind the lock: %s", out)
	}
	d.start()
	if d.exists(mainLock) {
		t.Error("the lock of a program that was killed stands there after the next start")
	}
	d.commitIn("app", "two") // with nothing from another computer
	d.flush()
	two.apply()
	id := two.commitIn("app", "three")
	two.flush()
	d.apply()
	d.mustRead(refMain, id+"\n")
}

// repoOnTwo is a repository in the folder app of two laptops.
func repoOnTwo(t *testing.T) (one, two *device) {
	c := newCluster(t)
	one, two = c.device("Alpha", contract.DeviceLaptop, onlyFlushes), c.device("Beta", contract.DeviceLaptop, onlyFlushes)
	one.mkdir("app")
	one.gitIn("app", "init", "-q", "-b", "main")
	one.commitIn("app", "one")
	one.flush()
	two.apply()
	return one, two
}

// The lock is there while this device runs on: the next version of the branch takes it away itself.
func TestADeadLockIsTakenByTheNextWrite(t *testing.T) {
	for _, how := range []string{"", "|no links"} {
		t.Run("a disk"+how, func(t *testing.T) {
			d, two := repoOnTwo(t)
			d.diesWithALock(how)
			id := two.commitIn("app", "two")
			two.flush()
			d.apply()
			d.mustRead(refMain, id+"\n")
			if d.exists(mainLock) {
				t.Error("the lock is there")
			}
			d.noTemps(parentOf(refMain))
		})
	}
}

// A lock that does not say that it is Lunafold's is git's or another program's, whatever its age, and one of a Lunafold that runs is its own.
func TestALockOfGitsStays(t *testing.T) {
	other := exec.Command("sleep", "600")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	at, ok := proc.Started(other.Process.Pid)
	if !ok {
		t.Fatal("nobody says when the other process began")
	}
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	dead := fmt.Sprintf(lockWords, gone.Process.Pid, 1)
	for name, l := range map[string]struct {
		words string
		goes  bool
	}{
		"empty":               {"", false},
		"with a commit in it": {idOne, false},
		"of one that runs":    {fmt.Sprintf(lockWords, other.Process.Pid, at.UnixNano()), false},
		"of this one":         {fmt.Sprintf(lockWords, os.Getpid(), began()), false},
		"with more after it":  {dead + "x", false},
		"with a longer tail":  {dead + strings.Repeat("x", maxLockBytes), false},
		"with half its words": {strings.TrimSuffix(dead, "\n"), false},
		"of an earlier start": {fmt.Sprintf(lockWords, os.Getpid(), began()-1), true},
		"of a number that has another process now": {fmt.Sprintf(lockWords, other.Process.Pid, at.Add(-time.Hour).UnixNano()), true},
		"of one that is gone":                      {dead, true},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			d := c.device("Alpha", contract.DeviceLaptop)
			d.write(refMain, idOne)
			d.stop()
			d.write(mainLock, l.words)
			d.write("app/mine.lock", dead) // no lock of git's
			d.start()
			d.rescan()
			if d.exists(mainLock) == l.goes {
				t.Errorf("there: %v", !l.goes)
			}
			if !d.exists("app/mine.lock") {
				t.Error("a file of the person is gone")
			}
		})
	}
	t.Run("a link", func(t *testing.T) {
		c := newCluster(t)
		d := c.device("Alpha", contract.DeviceLaptop)
		d.write(refMain, idOne)
		d.write("words", dead)
		d.symlink(mainLock, d.abs("words"))
		d.rescan()
		if !d.exists(mainLock) || !d.exists("words") {
			t.Error("a link is gone")
		}
	})
}

// Many of our goroutines meet one dead lock: it goes once, and only one at a time has the lock.
func TestOneAtATimeTakesADeadLock(t *testing.T) {
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop, onlyFlushes)
	d.write(refMain, idOne)
	pfd, err := openDirPath(d.abs(parentOf(refMain)))
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir(pfd)
	for _, linkless := range []bool{false, true} {
		if linkless {
			old := linkEntry
			t.Cleanup(func() { linkEntry = old })
			linkEntry = func(dirHandle, string, string) error { return unix.ENOTSUP }
		}
		for range 15 { // each try writes a small file and flushes it
			if err := os.WriteFile(d.abs(mainLock), fmt.Appendf(nil, lockWords, os.Getpid(), began()-1), 0o600); err != nil {
				t.Fatal(err)
			}
			var holds, taken atomic.Int32
			var wg gosync.WaitGroup
			end := time.Now().Add(30 * time.Second)
			for range 8 {
				wg.Go(func() {
					for {
						unlock, err := gitLock(pfd, refMain)
						if errors.Is(err, syscall.EEXIST) && time.Now().Before(end) {
							time.Sleep(time.Millisecond)
							continue
						}
						if err != nil {
							t.Error(err)
							return
						}
						if holds.Add(1) > 1 {
							t.Error("two have the lock")
						}
						taken.Add(1)
						holds.Add(-1)
						unlock()
						return
					}
				})
			}
			wg.Wait()
			if taken.Load() != 8 || d.exists(mainLock) {
				t.Fatalf("%d had it, there still: %v", taken.Load(), d.exists(mainLock))
			}
		}
	}
	d.noTemps(parentOf(refMain))
}
