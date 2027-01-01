package imagetest

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/machine/test/routerfixture"
)

// portsStatus is what this test reads of GET /v1/status.
type portsStatus struct {
	Ports struct {
		Machines []struct {
			Online bool `json:"online"`
			Ports  []struct {
				Port    int     `json:"port"`
				Program *string `json:"program"`
				SpaceID *string `json:"spaceId"`
				Cwd     *string `json:"cwd"`
			} `json:"ports"`
		} `json:"machines"`
	} `json:"ports"`
}

// serve is an app on some free port below 32768, where the system does not give out ports itself. It writes it to
// /tmp/<$NAME>.
const serve = `const s = require("http").createServer((q, r) => r.end("hello"));
let port = 3000 + Math.floor(Math.random() * 10000);
s.on("error", () => s.listen(++port, "127.0.0.1"));
s.on("listening", () => require("fs").writeFileSync("/tmp/" + process.env.NAME, String(port)));
s.listen(port, "127.0.0.1");`

// catchHelper opens one listening socket after another, and stops the runner's helper when it comes to look at one, long
// enough to print who it is and its environment. As the same user it may.
const catchHelper = `import os, signal, socket, sys, time
keep, end = [], time.time() + 60
while time.time() < end:
    keep.append(socket.create_server(("127.0.0.1", 0)))
    turn = time.time() + 7
    while time.time() < turn:
        for p in filter(str.isdigit, os.listdir("/proc")):
            try:
                if open(f"/proc/{p}/cmdline", "rb").read().split(b"\0")[1:3] != [b"runner", b"port-labels"]: continue
                os.kill(int(p), signal.SIGSTOP)
                env = open(f"/proc/{p}/environ", "rb").read()
                who = [l.split()[1:] for l in open(f"/proc/{p}/status") if l.startswith(("Uid:", "Gid:", "Groups:"))]
                os.kill(int(p), signal.SIGCONT)
                print(who, env)
                sys.exit()
            except OSError: pass
print("no helper came")`

// The runner reports what the agents' user listens on, with program and folder, and nothing of root (machine.md §1.9). It
// is root without CAP_SYS_PTRACE, so the names come from a helper that runs as luna, whose environment is empty: the
// runner's holds the agent's credential.
func TestListeningPorts(t *testing.T) {
	needAwake(t)
	name := startRunner(t, runOpts{router: true})
	r := testRouter(t)
	waitLog(t, name, logReady, 90*time.Second)
	reported := func() (st portsStatus, ok bool) {
		if err := r.Call("status", nil, &st); err != nil {
			t.Fatal(err)
		}
		return st, len(st.Ports.Machines) == 1 && st.Ports.Machines[0].Online && st.Ports.Machines[0].Ports != nil
	}
	var st portsStatus
	poll(t, "the first list of ports", 60*time.Second, func() (ok bool, _ error) { st, ok = reported(); return ok, nil })
	if routerfixture.DockerDesktop() { // else the container has the host's network, and its programs
		if n := len(st.Ports.Machines[0].Ports); n != 0 {
			t.Errorf("%d ports in a fresh container", n)
		}
		if out := mustDocker(t, "exec", name, "sh", "-c", "cat /proc/net/tcp /proc/net/tcp6 | awk '$4 == \"0A\"'"); out != "" {
			t.Errorf("a fresh container listens:\n%s", out)
		}
	}

	dir := "/work/" + r.DavName + "/my-app/web"
	mustDocker(t, "exec", "-u", "1000:1000", name, "mkdir", "-p", dir)
	port := map[string]int{}
	for who, user := range map[string]string{"luna": "1000:1000", "root": "0:0"} {
		mustDocker(t, "exec", "-d", "-u", user, "-w", dir, "-e", "NAME="+who, name, "node", "-e", serve)
		poll(t, who+"'s server", 20*time.Second, func() (bool, error) {
			out, _ := docker("exec", name, "cat", "/tmp/"+who)
			port[who], _ = strconv.Atoi(strings.TrimSpace(out))
			return port[who] != 0, nil
		})
	}
	poll(t, "luna's server in the list", 30*time.Second, func() (bool, error) {
		st, ok := reported()
		for i := 0; ok && i < len(st.Ports.Machines[0].Ports); i++ {
			p := st.Ports.Machines[0].Ports[i]
			if p.Port == port["root"] {
				t.Errorf("root's port %d is in the list", p.Port)
			}
			if p.Port != port["luna"] || p.Program == nil {
				continue
			}
			if *p.Program != "node" || p.SpaceID == nil || *p.SpaceID != r.SpaceID || p.Cwd == nil || *p.Cwd != "my-app/web" {
				t.Errorf("luna's server is listed as %+v (%s)", p, *p.Program)
			}
			return true, nil
		}
		return false, nil
	})
	if st, _ := reported(); routerfixture.DockerDesktop() && len(st.Ports.Machines[0].Ports) != 1 {
		t.Errorf("the list: %+v", st.Ports.Machines[0].Ports)
	}

	out := strings.TrimSpace(mustDocker(t, "exec", "-u", "1000:1000", name, "python3", "-c", catchHelper))
	if want := `[['1000', '1000', '1000', '1000'], ['1000', '1000', '1000', '1000'], []] b''`; out != want {
		t.Errorf("the helper's user, group, groups and environment: %s, want %s", out, want)
	}
}
