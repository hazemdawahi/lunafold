package hoststop

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

type fakeProcess struct {
	pid, parent int
	uid         string
	name        string
	state       string
	ticks       int
	session     int // 7, the one of this process, when it is 0
}

func fakeProc(t *testing.T, list ...fakeProcess) string {
	t.Helper()
	proc := t.TempDir()
	write := func(name, text string) {
		path := filepath.Join(proc, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("stat", "cpu  1 2 3\nbtime 1700000000\nprocesses 5\n")
	write("sys/kernel/x", "")
	for _, p := range list {
		if p.state == "" {
			p.state = "S"
		}
		if p.session == 0 {
			p.session = 7
		}
		dir := strconv.Itoa(p.pid) + "/"
		write(dir+"stat", fmt.Sprintf("%d (%s) %s %d 9 %d 0 -1 4194560 1 2 3 4 5 6 7 8 20 0 1 0 %d 1000 200 1844 1\n",
			p.pid, p.name, p.state, p.parent, p.session, p.ticks))
		write(dir+"status", fmt.Sprintf("Name:\t%s\nUmask:\t0022\nPPid:\t%d\nUid:\t%s\t%s\t%s\t%s\nGid:\t0\t0\t0\t0\n", p.name, p.parent, p.uid, p.uid, p.uid, p.uid))
		write(dir+"cmdline", "train.py\x00--key\x00sk-secret\x00")
	}
	return proc
}

// A program counts when it runs as the agents' user and is above every session, or left the process session of its agent.
// Of a program and its children only the program counts, and of a shell the name of what it runs. The databases that Lunafold
// started for the projects do not count, one that an agent started does. What an agent started before its first message is a
// part of it, also in a process session of its own: OpenCode has its server there, and its commands have one more. So is
// all that a command of Lunafold's started, while that one runs.
func TestPrograms(t *testing.T) {
	const self = 7
	proc := fakeProc(t,
		fakeProcess{pid: 1, uid: "0", name: "tini", session: 1},
		fakeProcess{pid: self, parent: 1, uid: "0", name: "lunafold"},
		fakeProcess{pid: 20, parent: self, uid: "1000", name: "claude", ticks: 100},                      // an agent
		fakeProcess{pid: 21, parent: 20, uid: "1000", name: "bash", ticks: 200},                          // its tool
		fakeProcess{pid: 22, parent: 21, uid: "0", name: "sudo", ticks: 210},                             // and what that started
		fakeProcess{pid: 23, parent: 22, uid: "1000", name: "make", ticks: 220},                          //
		fakeProcess{pid: 24, parent: 20, uid: "1000", name: "bash", ticks: 300, session: 24},             // what it left running
		fakeProcess{pid: 25, parent: 24, uid: "1000", name: "sleep", ticks: 302, session: 24},            //
		fakeProcess{pid: 26, parent: 24, uid: "1000", name: "train.sh", ticks: 301, session: 24},         //
		fakeProcess{pid: 27, parent: 26, uid: "1000", name: "python3", ticks: 303, session: 27},          //
		fakeProcess{pid: 30, parent: 1, uid: "1000", name: "python3", ticks: 90000, session: 30},         // a training run
		fakeProcess{pid: 31, parent: 30, uid: "1000", name: "pt_data_worker", ticks: 90010, session: 30}, //
		fakeProcess{pid: 40, parent: 1, uid: "1000", name: "my (old) srv\x1b", ticks: 500, session: 40},  // a name with brackets
		fakeProcess{pid: 50, parent: 1, uid: "1000", name: "sleep", state: "Z", ticks: 1, session: 50},   // one that ended
		fakeProcess{pid: 60, parent: 1, uid: "0", name: "sshd", ticks: 2, session: 60},                   // not an agent's
		fakeProcess{pid: 70, parent: 0, uid: "1000", name: "bash", ticks: 95000, session: 70},            // docker exec
		fakeProcess{pid: 80, parent: 4242, uid: "1000", name: "node", ticks: 96000, session: 80},         // its parent just ended
		fakeProcess{pid: 90, parent: 1, uid: "1000", name: "gpg-agent", ticks: 97000, session: 90},       // git signed with it
		fakeProcess{pid: 200, parent: self, uid: "1000", name: "codex", ticks: 100},                      // an agent whose reply runs
		fakeProcess{pid: 201, parent: 200, uid: "1000", name: "vite", ticks: 1999, session: 201},         // from the reply before
		fakeProcess{pid: 202, parent: 200, uid: "1000", name: "cargo", ticks: 2000, session: 202},        // a tool of this one
		fakeProcess{pid: 203, parent: 1, uid: "1000", name: "http-server", ticks: 2100, session: 203},    // it goes on without the agent
		fakeProcess{pid: 210, parent: self, uid: "1000", name: "opencode", ticks: 2500},                  // an agent that rests
		fakeProcess{pid: 211, parent: 210, uid: "1000", name: "opencode", ticks: 2510, session: 211},     // its server
		fakeProcess{pid: 212, parent: 211, uid: "1000", name: "gopls", ticks: 2900, session: 211},        // what the server needs
		fakeProcess{pid: 213, parent: 211, uid: "1000", name: "bash", ticks: 2901, session: 213},         // what a reply left running
		fakeProcess{pid: 214, parent: 213, uid: "1000", name: "train.py", ticks: 2902, session: 213},     //
		fakeProcess{pid: 215, parent: 210, uid: "1000", name: "watchman", ticks: 2903, session: 215},     // started since, by the agent
		fakeProcess{pid: 220, parent: self, uid: "1000", name: "opencode", ticks: 3000},                  // an agent without a message
		fakeProcess{pid: 221, parent: 220, uid: "1000", name: "opencode", ticks: 3010, session: 221},     // its server
		fakeProcess{pid: 230, parent: self, uid: "1000", name: "opencode", ticks: 3100},                  // Lunafold asks it who it is
		fakeProcess{pid: 231, parent: 230, uid: "1000", name: "opencode", ticks: 3110, session: 231},     // its server
		fakeProcess{pid: 300, parent: 1, uid: "1000", name: "postgres", ticks: 5000, session: 300},       // a project's database
		fakeProcess{pid: 301, parent: 300, uid: "1000", name: "postgres", ticks: 5001, session: 301},     //
		fakeProcess{pid: 302, parent: 1, uid: "1000", name: "redis-server", ticks: 5002, session: 302},   //
		fakeProcess{pid: 303, parent: 1, uid: "1000", name: "postgres", ticks: 5003, session: 303},       // an agent's own
		fakeProcess{pid: 304, parent: 1, uid: "1000", name: "caddy", ticks: 5004, session: 304},          // it has the number of a database that is gone
		fakeProcess{pid: 310, parent: self, uid: "1000", name: "npm", ticks: 6000},                       // a project's install
		fakeProcess{pid: 311, parent: 310, uid: "1000", name: "node", ticks: 6001},                       //
	)
	own := map[int]string{300: "postgres", 302: "redis-server", 304: "postgres"}
	replies := map[int]time.Time{200: time.Unix(1700000020, 0)}
	told := map[int]time.Time{20: time.Unix(1700000002, 0), 200: time.Unix(1700000015, 0), 210: time.Unix(1700000026, 0), 220: {}}
	want := "[{train.sh 1700000003000} {my (old) srv? 1700000005000} {vite 1700000019990} {http-server 1700000021000} " +
		"{train.py 1700000029010} {watchman 1700000029030} " +
		"{postgres 1700000050030} {caddy 1700000050040} {python3 1700000900000} {bash 1700000950000} {node 1700000960000}]"
	if got := fmt.Sprint(programs(proc, self, replies, told, own)); got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
	if got := fmt.Sprint(programs(proc, self, nil, told, own)); !strings.Contains(got, "cargo") {
		t.Errorf("no reply runs: %s", got)
	}
	if got := programs(filepath.Join(proc, "none"), self, nil, nil, nil); got != nil {
		t.Errorf("without /proc: %v", got)
	}

	var many []fakeProcess
	for i := range 50 {
		many = append(many, fakeProcess{pid: 100 + i, parent: 1, uid: "1000", name: "p" + strconv.Itoa(i), ticks: 1000 - i})
	}
	if got := programs(fakeProc(t, many...), self, nil, nil, nil); len(got) != contract.PowerProgramsMax || got[0].Name != "p49" || strings.Contains(fmt.Sprint(got), "secret") {
		t.Errorf("%d programs, first %+v", len(got), got[0])
	}
}
