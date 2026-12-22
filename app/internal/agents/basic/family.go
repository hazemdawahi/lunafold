package basic

import (
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// family is an agent's process with all that it started and those started. A signal to the agent's process group does not
// reach all of them: OpenCode's server has a group of its own, and its commands have one more. They end by themselves once
// the agent is gone, but some seconds later.
type family struct {
	agent int
	mu    sync.Mutex
	began map[int]string // by process number, with when it began: a number can belong to another process later
}

// look takes in what started since, and takes out what is gone. Whose parent ended is not found any more, so the first look
// comes before the agent's end.
func (f *family) look() {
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
		f.began = map[int]string{f.agent: began[f.agent]}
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
func (f *family) left() (out []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for pid := range f.began {
		if pid != f.agent {
			out = append(out, pid)
		}
	}
	return out
}

// end returns once all that the agent, which ended, had started is gone. After agentExitWaitMs it kills the rest: a session
// that moves takes its files along, and no command may still write them.
func (f *family) end() {
	gone := func() bool {
		for deadline := time.Now().Add(contract.AgentExitWaitMs * time.Millisecond); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if len(f.left()) == 0 {
				return true
			}
			f.look()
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
