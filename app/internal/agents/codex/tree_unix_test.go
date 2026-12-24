//go:build !windows

package codex

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestTreeList(t *testing.T) {
	list := treeList()
	me := list[os.Getpid()]
	if me.parent != os.Getppid() || me.group != syscall.Getpgrp() || me.began == 0 {
		t.Fatalf("this process: %+v, want parent %d and group %d", me, os.Getppid(), syscall.Getpgrp())
	}
	// one that has ended and that its parent did not look after yet is no running process
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_, _ = out.Read(make([]byte, 1)) // its end closes the pipe
	for until := time.Now().Add(10 * time.Second); treeList()[cmd.Process.Pid].began != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("a process that has ended is listed")
		}
	}
	_ = cmd.Wait()
}

// testProcTree starts argv as Codex is started, and returns its tree and the process number that it prints.
func testProcTree(t *testing.T, argv ...string) (*tree, *exec.Cmd, int) {
	t.Helper()
	cmd := treeCommand(t.Context(), nil, argv...)
	cmd.Env = append(os.Environ(), "TESTPROC_AS=spawner")
	tr, child := testProcTreeOf(t, cmd)
	return tr, cmd, child
}

func testProcTreeOf(t *testing.T, cmd *exec.Cmd) (*tree, int) {
	t.Helper()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	tr := &tree{root: cmd.Process.Pid}
	t.Cleanup(func() { tr.signal(syscall.SIGKILL, true) })
	buf := make([]byte, 32)
	n, _ := out.Read(buf)
	pid, err := strconv.Atoi(string(buf[:max(n-1, 0)]))
	if err != nil {
		t.Fatalf("it printed %q", buf[:n])
	}
	return tr, pid
}

// A process whose parent has ended belongs to the tree as long as it is in the group, and gets its time to end. One that was
// seen before belongs to it in a group of its own too, and is ended at once.
func TestTreeEnds(t *testing.T) {
	tr, cmd, child := testProcTree(t, "/bin/sh", "-c", "(sleep 60 >/dev/null & echo $!)")
	_ = cmd.Wait()
	if treeList()[child].began == 0 {
		t.Fatal("the child is gone already")
	}
	start := time.Now()
	tr.end(50 * time.Millisecond)
	if took := time.Since(start); treeList()[child].began != 0 || took < 50*time.Millisecond {
		t.Fatalf("after %v: %+v", took, treeList()[child])
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tr, cmd, child = testProcTree(t, self) // it plays the spawner
	if g := treeList()[child].group; g == tr.root || g == 0 {
		t.Fatalf("the child is in group %d", g)
	}
	if all, own := tr.look(); all != 2 || own != 1 {
		t.Fatalf("%d in the tree, %d in the group", all, own)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	tr.end(time.Hour)
	if treeList()[child].began != 0 {
		t.Fatal("a child in a group of its own outlived its tree")
	}
}

// A process can join any group of its session. A group that a stranger made is not taken with the one that joined it, and what
// Codex starts is never in a session with the runner.
func TestTreeLeavesStrangersAlone(t *testing.T) {
	stranger := testProcSelf("command")
	stranger.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := stranger.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stranger.Process.Kill(); _ = stranger.Wait() })
	cmd := testProcSelf("spawner", "TESTPROC_GROUP="+strconv.Itoa(stranger.Process.Pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // not as Codex is started: else the child could not join
	tr, child := testProcTreeOf(t, cmd)
	if g := treeList()[child].group; g != stranger.Process.Pid {
		t.Fatalf("the child is in group %d", g)
	}
	if all, own := tr.look(); all != 2 || own != 1 {
		t.Fatalf("%d in the tree, %d in the group", all, own)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	tr.end(0)
	if list := treeList(); list[child].began != 0 || list[stranger.Process.Pid].began == 0 {
		t.Fatalf("after its end: the child %+v, the stranger %+v", list[child], list[stranger.Process.Pid])
	}

	tr, _, _ = testProcTree(t, "/bin/sh", "-c", "echo $$; sleep 60")
	if session, err := unix.Getsid(tr.root); err != nil || session != tr.root {
		t.Fatalf("Codex is in the session %d (%v)", session, err)
	}
}
