package runner

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
)

// programTick is Linux's unit for the start of a program: a hundredth of a second, on every kind of processor.
const programTick = 10 * time.Millisecond

var nameEscape = strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`)

// inUse says whether a program has its working folder in a project, such as a dev server or a training that an agent left
// there. What belongs to one of agents, which wait, does not count. A program of the agents' user looks: this one is root,
// and still may not read their folders in a container.
func (p *projects) inUse(root string, agents []engine.AgentIn) bool {
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	name := nameEscape.Replace(real)
	out, _ := p.machine().Ask(p.ctx, machine.Command{Name: "programs", Dir: "/", // it fails for the programs of other users
		Args: []string{"find", p.proc, "-maxdepth", "2", "-path", p.proc + "/[0-9]*/cwd", "(", "-lname", name, "-o", "-lname", name + "/*", ")", "-print"}})
	for _, at := range strings.Split(out, "\n") {
		if pid, err := strconv.Atoi(filepath.Base(filepath.Dir(at))); err == nil && !p.partOf(pid, agents) {
			return true
		}
	}
	return false
}

// partOf says whether a program is a part of one of agents: the agent or a program of it started it, before the agent's first
// message or within a second of it. One that has ended meanwhile counts as that.
func (p *projects) partOf(pid int, agents []engine.AgentIn) bool {
	parent, age, ok := p.program(pid)
	if !ok {
		return true
	}
	for at := pid; ok && at > 1; {
		for _, a := range agents {
			if a.PID == at {
				return a.Told == 0 || age >= p.clock.Now().Sub(time.UnixMilli(a.Told))-time.Second
			}
		}
		at = parent
		parent, _, ok = p.program(at)
	}
	return false
}

// program reads the parent of a program and how long it has run.
func (p *projects) program(pid int) (parent int, age time.Duration, ok bool) {
	stat, err := os.ReadFile(filepath.Join(p.proc, strconv.Itoa(pid), "stat"))
	up, uerr := os.ReadFile(filepath.Join(p.proc, "uptime"))
	if err != nil || uerr != nil {
		return 0, 0, false
	}
	f := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:])) // the name before it can hold anything
	first, _, _ := strings.Cut(string(up), " ")
	seconds, err := strconv.ParseFloat(first, 64)
	if err != nil || len(f) < 20 {
		return 0, 0, false
	}
	parent, err = strconv.Atoi(f[1])
	began, berr := strconv.ParseInt(f[19], 10, 64)
	return parent, time.Duration(seconds*float64(time.Second)) - time.Duration(began)*programTick, err == nil && berr == nil
}
