package keeper

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// tellsAll: the keeper takes over what the command leaves behind, so it hears how each of it ends.
const tellsAll = true

// nameProcess changes the name that the system has for this process.
func nameProcess(name string) { _ = os.WriteFile("/proc/self/comm", []byte(name), 0) }

// threads makes the threads that this process will ever need. Go makes them when it needs them and dies when the system has
// none left, as beside a job that uses up all of them. Where too few are left now it makes none: the command alone needs
// fewer.
func threads() error {
	const many = 12
	most, limited := count("pids.max")
	if now, _ := count("pids.current"); limited && most-now < 2*many {
		return errors.New("too few processes are left")
	}
	runtime.GOMAXPROCS(2)
	var there, done sync.WaitGroup
	done.Add(1)
	for range many {
		there.Add(1)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			there.Done()
			done.Wait()
		}()
	}
	there.Wait()
	done.Done()
	return nil
}

// score is this process's own memory score, open since before private.
var score *os.File

// private gives the keeper the memory score that process 1 has, which is the container's own, keeps its environment and memory
// from the other programs of its user, and makes it the parent of what the command leaves behind. In this order: the files of
// a process that is not dumpable belong to root.
func private() {
	if score, _ = os.OpenFile("/proc/self/oom_score_adj", os.O_RDWR, 0); score != nil {
		if first, err := os.ReadFile("/proc/1/oom_score_adj"); err == nil {
			_, _ = score.Write(first)
		}
	}
	_ = unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0)
	_ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0)
}

// startLower starts the command with its memory score, contract.JobMemoryScore: when the memory runs out the job goes first,
// before the agents, and long before its keeper. On a machine it gets a limit on processes too. The keeper takes both on
// itself for that moment: set from outside, they would come too late for what the command starts first.
func startLower(c *exec.Cmd, onMachine bool) error {
	if score != nil {
		own := make([]byte, 16)
		if n, err := score.ReadAt(own, 0); err == nil || n > 0 {
			_, _ = score.WriteString(strconv.Itoa(contract.JobMemoryScore))
			defer score.Write(own[:n])
		}
	}
	var own unix.Rlimit
	if !onMachine || os.Getuid() == 0 || unix.Getrlimit(unix.RLIMIT_NPROC, &own) != nil {
		return c.Start()
	}
	defer unix.Setrlimit(unix.RLIMIT_NPROC, &own)
	more := processesMax
	if n, limited := count("pids.max"); limited {
		now, _ := count("pids.current")
		more = min(more, uint64(max(n-now, 0))/4*3)
	}
	if most := inUse(own) + more; most < own.Cur {
		_ = unix.Setrlimit(unix.RLIMIT_NPROC, &unix.Rlimit{Cur: most, Max: own.Max})
		first := *c // a Cmd starts only once
		err := first.Start()
		if err == nil { // the hard limit as well, which the keeper itself could not take back
			_ = unix.Prlimit(first.Process.Pid, unix.RLIMIT_NPROC, &unix.Rlimit{Cur: most, Max: most}, nil)
		}
		if c.Process = first.Process; !errors.Is(err, unix.EAGAIN) {
			return err
		}
	}
	_ = unix.Setrlimit(unix.RLIMIT_NPROC, &own) // others came in between: better without our limit than not at all
	return c.Start()
}

// inUse is how many processes and threads this process's user has, at most 16 too many. The system counts them on the whole
// host, in every container, and tells it to nobody. So the keeper tries: with a limit below that number it starts nothing. That
// takes a few milliseconds, and a thread that Go itself needs meanwhile is tried again for 0.2 s.
func inUse(own unix.Rlimit) uint64 {
	room := func(limit uint64) bool {
		_ = unix.Setrlimit(unix.RLIMIT_NPROC, &unix.Rlimit{Cur: limit, Max: own.Max})
		_, err := syscall.ForkExec("", nil, nil) // no program has this name, so nothing ever runs
		return err != unix.EAGAIN
	}
	top := min(own.Cur, 1<<22) // no system has more numbers for processes
	few, enough := uint64(0), min(16, top)
	for !room(enough) {
		if enough == top {
			return top
		}
		few, enough = enough, min(2*enough, top)
	}
	for enough-few > 16 {
		if half := (few + enough) / 2; room(half) {
			enough = half
		} else {
			few = half
		}
	}
	return enough
}

// ofGroup is a file of this process's control group, "" without it. On a computer the group has a folder of its own; in a
// container it is the first one.
func ofGroup(name string) string {
	own, _ := os.ReadFile("/proc/self/cgroup")
	_, group, _ := strings.Cut(string(own), "0::")
	group, _, _ = strings.Cut(group, "\n")
	for _, dir := range []string{group, "/"} {
		if b, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", dir, name)); err == nil {
			return string(b)
		}
	}
	return ""
}

// count is what one of those files says, false when it holds no number: a limit that is none is "max".
func count(name string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(ofGroup(name)))
	return n, err == nil
}

// oomKills is how many programs of this process's memory group the kernel has ended because the memory ran out.
func oomKills() int {
	for line := range strings.Lines(ofGroup("memory.events")) {
		if n, ok := strings.CutPrefix(line, "oom_kill "); ok {
			kills, _ := strconv.Atoi(strings.TrimSpace(n))
			return kills
		}
	}
	return 0
}

// process is one line of /proc.
type process struct {
	parent, session int
	cpu             time.Duration // its own and that of its children that have ended
}

// lookAt is a process that has not ended.
func lookAt(pid int) (p process, ok bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return p, false
	}
	line := string(b)
	f := strings.Fields(line[strings.LastIndexByte(line, ')')+1:]) // the name in front of that can hold anything
	if len(f) < 15 || f[0] == "Z" || f[0] == "X" {
		return p, false
	}
	n := func(field int) int { v, _ := strconv.Atoi(f[field-3]); return v } // as proc(5) counts them
	return process{parent: n(4), session: n(6), cpu: time.Duration(n(14)+n(15)+n(16)+n(17)) * 10 * time.Millisecond}, true
}

func parent(pid int) int {
	p, _ := lookAt(pid)
	return p.parent
}

// processes are those of the command's session, and those below the keeper in other ones: what the command started has made a
// session of its own.
func processes(sid int) (session, below []int) {
	entries, _ := os.ReadDir("/proc")
	all, children := map[int]process{}, map[int][]int{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if p, ok := lookAt(pid); ok {
			all[pid], children[p.parent] = p, append(children[p.parent], pid)
			if p.session == sid {
				session = append(session, pid)
			}
		}
	}
	for next := children[os.Getpid()]; len(next) > 0; next = next[1:] {
		next = append(next, children[next[0]]...)
		if all[next[0]].session != sid {
			below = append(below, next[0])
		}
	}
	return session, below
}

// cpuTime is the processor time that these processes, and the children that the keeper has taken over, have used.
func cpuTime(pids []int) (sum time.Duration) {
	var ended unix.Rusage
	if unix.Getrusage(unix.RUSAGE_CHILDREN, &ended) == nil {
		sum = time.Duration(ended.Utime.Nano() + ended.Stime.Nano())
	}
	for _, pid := range pids {
		p, _ := lookAt(pid)
		sum += p.cpu
	}
	return sum
}

// names are the names of the programs' files.
func names(pids []int) (names []string) {
	for _, pid := range pids {
		dir := "/proc/" + strconv.Itoa(pid)
		if file, err := os.Readlink(dir + "/exe"); err == nil {
			names = append(names, filepath.Base(strings.TrimSuffix(file, " (deleted)")))
		} else if name, err := os.ReadFile(dir + "/comm"); err == nil {
			names = append(names, strings.TrimSpace(string(name)))
		}
	}
	return names
}

// punch gives a part of a file back to the disk. Everything behind it keeps its position.
func punch(f *os.File, from, length int64) error {
	return unix.Fallocate(int(f.Fd()), unix.FALLOC_FL_PUNCH_HOLE|unix.FALLOC_FL_KEEP_SIZE, from, length)
}

// pathOf is the path of an open file.
func pathOf(f *os.File) string {
	path, _ := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd())))
	return path
}
