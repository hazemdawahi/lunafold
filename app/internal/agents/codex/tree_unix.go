//go:build !windows

package codex

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// treeReady says whether Lunafold can end all that Codex starts on this system.
func treeReady() error { return nil }

// treeCommand is argv as a command in a session of its own, as the agent's user and never as root. Its number is that of its
// process group too, and nothing it starts can join a group of the runner's.
func treeCommand(ctx context.Context, owner *contract.FileOwner, argv ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if owner != nil && os.Geteuid() == 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(owner.UID), Gid: uint32(owner.GID)}
	}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd
}

// tree is a program with all that it started, and what those started. Its process group is only a part of that: Codex
// starts each command and each MCP server in a group of its own, and on macOS they outlive it.
type tree struct {
	root int
	mu   sync.Mutex
	seen map[int]treeProcess // what look found, by process number
}

// treeProcess is one running process.
type treeProcess struct {
	parent, group int
	began         int64 // a number belongs to another process later
	led           bool  // the process that made its group is or was in the tree
}

// look takes in what runs below the root now and takes out what has ended. It returns how many are left, and how many of
// them are in the program's own group. What lost its parent since the last look is still known by its group, when that group
// is one of the tree's: a process can join any group of its session.
func (t *tree) look() (all, own int) {
	list := treeList()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen == nil {
		t.seen = map[int]treeProcess{}
	}
	groups := map[int]bool{t.root: true}
	for pid, p := range t.seen {
		groups[p.group] = groups[p.group] || p.led
		if list[pid].began != p.began {
			delete(t.seen, pid)
		}
	}
	for more := true; more; {
		more = false
		for pid, p := range list {
			_, known := t.seen[pid]
			_, child := t.seen[p.parent]
			if !known && (child || groups[p.group]) {
				t.seen[pid], more = p, true
				groups[pid] = groups[pid] || pid == p.group
			}
		}
	}
	for pid, p := range t.seen {
		p.led = groups[p.group]
		t.seen[pid] = p
		if p.group == t.root {
			own++
		}
	}
	return len(t.seen), own
}

// signal reaches what is left of the tree, and what it starts meanwhile: all of it, or only what is outside of the program's
// own group.
func (t *tree) signal(s syscall.Signal, all bool) {
	told := map[int]int64{}
	for fresh, round := true, 0; fresh && round < 50; round++ {
		fresh = false
		t.look()
		t.mu.Lock()
		for pid, p := range t.seen {
			if told[pid] != p.began && (all || p.group != t.root) {
				told[pid], fresh = p.began, true
				_ = syscall.Kill(pid, s)
			}
		}
		t.mu.Unlock()
	}
}

// end returns when nothing of the tree is left. The program's own group has d for its last lines. What is left then, and what
// it leaves behind when it ends sooner, is ended.
func (t *tree) end(d time.Duration) {
	own := func() int { _, n := t.look(); return n }
	all := func() int { n, _ := t.look(); return n }
	treeGone(d, own)
	for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if treeGone(0, all) {
			return
		}
		t.signal(s, true)
		treeGone(time.Second, all)
	}
}

// treeGone waits until left counts nothing more, for at most d.
func treeGone(d time.Duration, left func() int) bool {
	for until := time.Now().Add(d); left() > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(until) {
			return false
		}
	}
	return true
}
