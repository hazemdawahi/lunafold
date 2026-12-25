package hoststop

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// agentUser is `luna`, whom every agent runs as (machine.md §1.2).
const agentUser = "1000"

// shells run what the owner knows by its own name. helpers start again when something needs them, and hold no work.
var (
	shells  = []string{"sh", "bash", "dash", "zsh", "fish"}
	helpers = []string{"gpg-agent", "dirmngr", "dbus-daemon"}
)

type process struct {
	parent, session int
	agent           bool // it runs as the agent user
	name            string
	ticks           int64 // its start, in hundredths of a second since the boot
}

// Programs are what an agent on this server started to go on by itself. It takes some milliseconds, and finds nothing on
// a computer without /proc. replies has the begin of each reply that runs, by the process of its agent: what the agent
// began in it belongs to the reply. told has when each agent got its first message, by its process, and the zero time for
// one that has none: what it started before is a part of it, such as OpenCode's own server. Any other child of this process
// is a command of Lunafold's, as when it asks an agent who it is, with all that it started. own are Lunafold's own
// programs, the name of each by its process: the databases of the projects, which end with it and start again when they
// are needed.
func Programs(replies, told map[int]time.Time, own map[int]string) []contract.PowerProgram {
	return programs(procRoot(), os.Getpid(), replies, told, own)
}

// programs lists what runs as the agents' user and goes on by itself (power.md §11.5), the one that runs longest first, at
// most powerProgramsMax. proc is /proc. The agents of the sessions are children of this process, self. replies, told and
// own are those of Programs. No file with arguments is read: they can hold a key.
func programs(proc string, self int, replies, told map[int]time.Time, own map[int]string) []contract.PowerProgram {
	entries, _ := os.ReadDir(proc)
	all, oldest := map[int]process{}, map[int]int{} // oldest: the first child that is left, by its parent
	for _, e := range entries {
		if pid, err := strconv.Atoi(e.Name()); err == nil && pid != self {
			if p, ok := readProcess(filepath.Join(proc, e.Name())); ok {
				all[pid] = p
			}
		}
	}
	for pid, p := range all {
		if old, ok := oldest[p.parent]; !ok || cmp.Or(cmp.Compare(p.ticks, all[old].ticks), cmp.Compare(pid, old)) < 0 {
			oldest[p.parent] = pid
		}
	}
	boot := bootSeconds(proc)
	start := func(pid int) int64 { return boot*1000 + all[pid].ticks*10 }
	part := func(agent, pid int) bool {
		first, known := told[agent]
		return !known || first.IsZero() || start(pid) < first.UnixMilli()
	}
	var found []contract.PowerProgram
	for pid, p := range all {
		since := start(pid)
		agent, apart := above(all, self, pid, part)
		if !apart || slices.Contains(helpers, p.name) || own[pid] == p.name {
			continue
		}
		if began, runs := replies[agent]; runs && since >= began.UnixMilli() {
			continue // it belongs to the reply
		}
		for at := oldest[pid]; at != 0 && slices.Contains(shells, p.name); at = oldest[at] {
			p.name = all[at].name
		}
		found = append(found, contract.PowerProgram{Name: p.name, Since: since})
	}
	slices.SortFunc(found, func(a, b contract.PowerProgram) int {
		return cmp.Or(cmp.Compare(a.Since, b.Since), cmp.Compare(a.Name, b.Name))
	})
	return found[:min(len(found), contract.PowerProgramsMax)]
}

// above returns the agent that pid is below, 0 for none, and whether pid is a program of its own. That is the topmost
// process of the agents' user which either outlived what started it, so that no agent is above it, or left the process
// session of its agent and those of the agent's parts. Of a program with children only the program itself counts.
func above(all map[int]process, self, pid int, part func(agent, pid int) bool) (agent int, apart bool) {
	var way []int // from pid up
	at := pid
	for _, ok := all[at]; ok && len(way) < len(all); _, ok = all[at] {
		way = append(way, at)
		at = all[at].parent
	}
	if at == self {
		agent = way[len(way)-1]
	}
	inner := map[int]bool{} // the process sessions of the agent
	for _, p := range way {
		inner[all[p].session] = inner[all[p].session] || agent != 0 && (p == agent || part(agent, p))
	}
	own := func(pid int) bool { return all[pid].agent && !inner[all[pid].session] }
	return agent, own(pid) && !slices.ContainsFunc(way[1:], own)
}

// readProcess reads one process; false for one that has ended, also when nobody has taken note of it yet.
func readProcess(dir string) (p process, ok bool) {
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return p, false
	}
	// "pid (name) state parent ...": the name can hold spaces and brackets.
	text := string(stat)
	open, end := strings.IndexByte(text, '('), strings.LastIndexByte(text, ')')
	if open < 0 || end < open {
		return p, false
	}
	f := strings.Fields(text[end+1:])
	if len(f) < 20 || f[0] == "Z" || f[0] == "X" {
		return p, false
	}
	p.parent, _ = strconv.Atoi(f[1])
	p.session, _ = strconv.Atoi(f[3])
	p.ticks, _ = strconv.ParseInt(f[19], 10, 64)
	p.name = cmp.Or(strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return '?'
		}
		return r
	}, text[open+1:end]), "?")
	status, err := os.ReadFile(filepath.Join(dir, "status"))
	if err != nil {
		return p, false
	}
	_, uid, _ := strings.Cut(string(status), "\nUid:")
	uids := strings.Fields(uid)
	p.agent = len(uids) > 0 && uids[0] == agentUser
	return p, true
}

// bootSeconds is when the host started, in Unix time.
func bootSeconds(proc string) int64 {
	raw, _ := os.ReadFile(filepath.Join(proc, "stat"))
	_, rest, _ := strings.Cut("\n"+string(raw), "\nbtime ")
	line, _, _ := strings.Cut(rest, "\n")
	n, _ := strconv.ParseInt(strings.TrimSpace(line), 10, 64)
	return n
}
