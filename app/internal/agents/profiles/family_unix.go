//go:build unix

package profiles

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Family is an agent's process with all that it started and those started. A signal to the agent's process group does not
// reach all of them: OpenCode's server has a group of its own, and its commands have one more. They end by themselves once
// the agent is gone, but some seconds later.
type Family struct {
	Agent int // its process number
	mu    sync.Mutex
	began map[int]string // by process number, with when it began: a number can belong to another process later
}

// Look takes in what started since, and takes out what is gone. Whose parent ended is not found any more, so the first look
// comes before the agent's end.
func (f *Family) Look() {
	f.mu.Lock()
	defer f.mu.Unlock()
	out, err := exec.Command("/bin/ps", "-axo", "pid=,ppid=,stat=,lstart=").Output()
	if err != nil {
		return // then only the agent's process group can be ended
	}
	began, parent := map[int]string{}, map[int]int{}
	for line := range strings.Lines(string(out)) {
		field := strings.Fields(line)
		if len(field) < 4 || strings.HasPrefix(field[2], "Z") { // a zombie has ended
			continue
		}
		pid, _ := strconv.Atoi(field[0])
		parent[pid], _ = strconv.Atoi(field[1])
		began[pid] = strings.Join(field[3:], " ")
	}
	if f.began == nil {
		f.began = map[int]string{f.Agent: began[f.Agent]}
	}
	for pid, at := range f.began {
		if at == "" || began[pid] != at {
			delete(f.began, pid)
		}
	}
	for more := true; more; {
		more = false
		for pid, by := range parent {
			if f.began[by] != "" && f.began[pid] == "" {
				f.began[pid], more = began[pid], true
			}
		}
	}
}

// left are the processes besides the agent itself.
func (f *Family) left() (out []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for pid := range f.began {
		if pid != f.Agent {
			out = append(out, pid)
		}
	}
	return out
}

// End returns once all that the agent, which ended, had started is gone. After agentExitWaitMs it kills the rest: a session
// that moves takes its files along, and no command may still write them.
func (f *Family) End() {
	gone := func() bool {
		for deadline := time.Now().Add(contract.AgentExitWaitMs * time.Millisecond); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if len(f.left()) == 0 {
				return true
			}
			f.Look()
		}
		return false
	}
	if !gone() {
		for _, pid := range f.left() {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		gone()
	}
}

// Note writes down in dir that the agent runs. gone takes the note away once it and all that it started have ended: one that
// is still there was left by a Lunafold that ended hard (EndLeft).
func (f *Family) Note(dir string) (gone func()) {
	f.Look()
	f.mu.Lock()
	began := f.began[f.Agent]
	f.mu.Unlock()
	note := filepath.Join(dir, strconv.Itoa(f.Agent))
	if began == "" || os.MkdirAll(dir, 0o700) != nil || os.WriteFile(note, []byte(began), 0o600) != nil {
		return func() {}
	}
	return func() { _ = os.Remove(note) }
}

// EndLeft ends the agents that have a note in dir, with all that they started. Some live on after their input closed, and two
// agents never work on one conversation. Nothing of this process may run there yet.
func EndLeft(dir string) {
	notes, _ := os.ReadDir(dir) // none: nothing was left
	for _, n := range notes {
		note := filepath.Join(dir, n.Name())
		began, _ := os.ReadFile(note)
		if pid, err := strconv.Atoi(n.Name()); err == nil && pid > 1 {
			f := &Family{Agent: pid}
			f.Look()
			if at := f.began[pid]; at != "" && at == string(began) { // else the number belongs to another program now
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				_ = syscall.Kill(pid, syscall.SIGKILL)
				f.End()
			}
		}
		_ = os.Remove(note)
	}
}

// startAgent starts cmd, which has a context, as the owner of its home. The end of the context kills it. Every
// agentFamilyLookMs it looks at what the agent started: what started and lost its parent in between is not found.
func startAgent(cmd *exec.Cmd) (*running, error) {
	inOwnGroup(cmd)
	if err := asOwnerOfHome(cmd); err != nil {
		return nil, err
	}
	if who := cmd.SysProcAttr.Credential; who != nil {
		if err := os.Chown(cmd.Dir, int(who.Uid), int(who.Gid)); err != nil {
			return nil, err
		}
	}
	f := &Family{}
	signal := func(sig syscall.Signal) error {
		f.Look()
		return syscall.Kill(-cmd.Process.Pid, sig)
	}
	started := make(chan struct{})
	cmd.Cancel = func() error { <-started; return signal(syscall.SIGKILL) }
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	f.Agent = cmd.Process.Pid
	close(started)
	ended := make(chan struct{})
	go func() {
		for tick := time.NewTicker(contract.AgentFamilyLookMs * time.Millisecond); ; {
			f.Look()
			select {
			case <-tick.C:
			case <-ended:
				tick.Stop()
				return
			}
		}
	}()
	return &running{look: f.Look, ask: func() { _ = signal(syscall.SIGTERM) }, rest: func(leave bool) {
		if close(ended); !leave {
			f.End()
		}
	}}, nil
}
