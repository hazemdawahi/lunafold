package imagetest

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/machine/test/routerfixture"
)

// proxyJS stands between the runner and the real router, in the same container: it notes every request in /tmp/asked, and while
// /tmp/blocked is there it answers each one itself with a 403, as a company's proxy does, and cuts what is open.
const proxyJS = `const http = require("http"), https = require("https"), fs = require("fs");
const hub = new URL(process.env.HUB), ca = fs.readFileSync(process.env.LUNAFOLD_TEST_CA_FILE), open = new Set();
const blocked = () => fs.existsSync("/tmp/blocked");
const note = (q) => fs.appendFileSync("/tmp/asked", q.method + " " + q.url + "\n");
const ask = (q) => https.request({ host: hub.hostname, port: hub.port, path: q.url, method: q.method, headers: { ...q.headers, host: hub.host }, ca });
const page = "<h1>Blocked by your company</h1>";
const server = http.createServer((q, a) => {
  note(q);
  if (blocked()) return void a.writeHead(403, { "content-type": "text/html" }).end(page);
  q.pipe(ask(q).on("response", (r) => { a.writeHead(r.statusCode, r.headers); r.pipe(a); }).on("error", () => a.destroy()));
});
server.on("upgrade", (q, near) => {
  note(q);
  near.on("error", () => near.destroy());
  if (blocked()) return void near.end("HTTP/1.1 403 Forbidden\r\ncontent-type: text/html\r\nconnection: close\r\n\r\n" + page);
  const up = ask(q);
  up.on("upgrade", (r, far, first) => {
    const lines = [];
    for (let i = 0; i < r.rawHeaders.length; i += 2) lines.push(r.rawHeaders[i] + ": " + r.rawHeaders[i + 1]);
    near.write("HTTP/1.1 101 Switching Protocols\r\n" + lines.join("\r\n") + "\r\n\r\n");
    near.write(first);
    open.add(near);
    const end = () => { open.delete(near); near.destroy(); far.destroy(); };
    near.on("close", end).pipe(far);
    far.on("close", end).on("error", end).pipe(near);
  });
  up.on("response", (r) => {
    near.write("HTTP/1.1 " + r.statusCode + " No\r\ncontent-type: " + r.headers["content-type"] + "\r\nconnection: close\r\n\r\n");
    r.pipe(near);
  });
  up.on("error", () => near.destroy());
  up.end();
});
server.listen(Number(process.env.PROXY_PORT), "127.0.0.1");
setInterval(() => { if (blocked()) for (const s of open) s.destroy(); }, 100);`

// jobsServer is one server for all cases: its container is stopped, killed and started again, its data stays.
type jobsServer struct {
	name   string
	router *routerfixture.Router
	ready  int // how many runners have been ready
}

// A server keeps its jobs (machine.md §1.5, jobs.md §8): `lunafold runner` is two processes, and the outer one keeps the
// container while a job runs. Without a job everything is as if there was one process.
func TestAServerKeepsItsJobs(t *testing.T) {
	r := testRouter(t)
	s := &jobsServer{router: r}
	s.name = startRunner(t, behindProxy(t, r, runOpts{router: true}))
	s.isReady(t)
	saves := `trap "echo saving; sleep 3; echo saved; exit 0" TERM; echo began; while :; do sleep 0.2; done`

	step := func(name string, run func(t *testing.T)) {
		t.Helper()
		if !t.Run(name, run) {
			logs, _ := docker("logs", "--tail", "60", s.name)
			t.Fatalf("the rest needs this case. The container's log:\n%s", logs)
		}
	}

	step("without a job it stops and ends as ever", func(t *testing.T) {
		if ps := runnerProcesses(t, s.name); !slices.Equal(ps, twoRunners) {
			t.Errorf("the processes: %q", ps)
		}
		t.Logf("the memory of both: %s", s.memory(t))
		if took := s.stop(t); took > 10*time.Second {
			t.Errorf("the stop took %s", took)
		}
		s.start(t)
		s.kill(t)
		if code, took := waitExit(t, s.name, 20*time.Second); code != 137 {
			t.Errorf("after the runner was killed the container ended with %d in %s, want 137", code, took)
		}
	})

	step("a runner that is killed ends neither the server nor its job", func(t *testing.T) {
		s.start(t)
		began := inspect(t, s.name, "{{.State.StartedAt}}")
		id := s.job(t, saves)
		s.kill(t)
		s.isReady(t)
		if again := inspect(t, s.name, "{{.State.StartedAt}}"); again != began || s.state(t, id) != "running" {
			t.Fatalf("the container started at %s, then at %s, and the job is %s", began, again, s.state(t, id))
		}
		s.listed(t, id, "running")

		// Such a page is not the router's word (modes.md §5.5): to the runner it is a lost connection.
		t.Run("nor does a proxy that says 403", func(t *testing.T) {
			runner, asked := s.sh(t, "0", "pgrep -f 'runner work$'"), s.asked(t)
			s.sh(t, "0", "touch /tmp/blocked")
			poll(t, "the proxy to say it three times", 60*time.Second, func() (bool, error) { return s.asked(t) >= asked+3, nil })
			s.seen(t, false)
			s.sh(t, "0", "rm /tmp/blocked")
			s.seen(t, true) // only the hub's own word ends the connection for good (D-1103)
			s.listed(t, s.job(t, "sleep 1000"), "running")
			if again := inspect(t, s.name, "{{.State.StartedAt}}"); again != began || s.state(t, id) != "running" {
				t.Errorf("the container started at %s, then at %s, and the job is %s", began, again, s.state(t, id))
			}
			if now := s.sh(t, "0", "pgrep -f 'runner work$'"); now != runner {
				t.Errorf("the runner was %s and is %s", runner, now)
			}
			if s.sh(t, "0", "test -s /data/state/device-token && echo kept") != "kept" {
				t.Error("the proxy cost the server its token")
			}
		})

		took := s.stop(t)
		if took < 3*time.Second || took > 29*time.Second {
			t.Errorf("the stop took %s, and the job needs 3 s to save", took)
		}
		s.start(t)
		if out, by := s.file(t, id, "out.log"), s.end(t, id).StoppedBy; !strings.HasSuffix(out, "saving\nsaved") || by != "machine" {
			t.Errorf("the job wrote %q and was ended by %q", out, by)
		}
		s.listed(t, id, "stopped by machine")
	})

	step("a job that ignores the signal holds a stop up for its time and no longer", func(t *testing.T) {
		id := s.job(t, `trap "" TERM; while :; do sleep 0.2; done`)
		if took := s.stop(t); took < 14*time.Second || took > 29*time.Second {
			t.Errorf("the stop took %s, want the 15 s of a job", took)
		}
		s.start(t)
		if end := s.end(t, id); end.StoppedBy != "machine" || end.Signal != 9 {
			t.Errorf("the job's end: %+v", end)
		}
	})

	step("a stop while no runner is there", func(t *testing.T) {
		id := s.job(t, saves)
		s.kill(t)
		s.waitInner(t) // after a second; the next one comes after five
		s.kill(t)
		if took := s.stop(t); took < 3*time.Second || took > 29*time.Second {
			t.Errorf("the stop took %s, and the job needs 3 s to save", took)
		}
		s.start(t)
		if out, by := s.file(t, id, "out.log"), s.end(t, id).StoppedBy; !strings.HasSuffix(out, "saving\nsaved") || by != "machine" {
			t.Errorf("the job wrote %q and was ended by %q", out, by)
		}
	})

	step("a server that is killed has lost its job", func(t *testing.T) {
		id := s.job(t, saves)
		mustDocker(t, "kill", s.name)
		s.start(t)
		if got := s.state(t, id); got != "lost" {
			t.Errorf("the job is %q, want lost", got)
		}
		s.listed(t, id, "lost")
	})

	// The token of this server signs for its proxy's address, so the hub cannot prove to it that a list took it off (trust.md §10.2). That
	// is a hub which only says that it does not know the server: it takes nothing away.
	step("a hub that knows the server no more ends no job, and is asked once an hour", func(t *testing.T) {
		id := s.job(t, saves)
		s.removed(t)
		poll(t, "the server to hear that", 60*time.Second, func() (bool, error) {
			out, err := docker("logs", s.name)
			return strings.Contains(out, "no token from the hub; asking again later"), err
		})
		asked := s.asked(t)
		time.Sleep(time.Minute)
		if later := s.asked(t); later != asked {
			t.Errorf("it asked the hub again: %d requests, then %d", asked, later)
		}
		if ps := runnerProcesses(t, s.name); !slices.Equal(ps, twoRunners) || s.state(t, id) != "running" {
			t.Errorf("the processes: %q, and the job is %s", ps, s.state(t, id))
		}
		if s.sh(t, "0", "test -s /data/state/device-token && echo kept") != "kept" {
			t.Error("the hub cost the server its token")
		}
		s.stop(t)
	})

	// trust.md §18: the commands that run go on, and the server waits for its owner.
	step("a server that a computer took off its list keeps its job and waits", func(t *testing.T) {
		s = &jobsServer{router: r, name: startRunner(t, runOpts{router: true})}
		s.isReady(t)
		id := s.job(t, saves)
		s.removed(t)
		poll(t, "the server to wait for its owner", 60*time.Second, func() (bool, error) {
			out, err := docker("exec", s.name, "lunafold", "runner", "who")
			return strings.HasPrefix(out, "state=waits\n"), err
		})
		time.Sleep(5 * time.Second)
		if got := s.state(t, id); got != "running" || inspect(t, s.name, "{{.State.Running}} {{.RestartCount}}") != "true 0" {
			t.Errorf("the job is %s, or the server ended", got)
		}
		if left := s.sh(t, "0", "ls /data/state | grep -x device-token || true"); left != "" {
			t.Error("a server that was taken off the list still has its token")
		}
		if took := s.stop(t); took < 3*time.Second || took > 29*time.Second {
			t.Errorf("the stop took %s, and the job needs 3 s to save", took)
		}
	})

	// A server from before the lists, which the hub alone let in, believes the hub alone: machine.md §1.5, status 3.
	step("a server without a list that was removed stops its jobs and asks nobody", func(t *testing.T) {
		hub := hubOfItsOwn(t)
		s = &jobsServer{router: hub, name: startRunner(t, behindProxy(t, hub, runOpts{hub: hub}))}
		s.isReady(t)
		id := s.job(t, saves)
		s.removed(t)
		poll(t, "the job to end", 60*time.Second, func() (bool, error) { return s.state(t, id) == "stopped", nil })
		if out := s.file(t, id, "out.log"); !strings.HasSuffix(out, "saving\nsaved") {
			t.Errorf("the job wrote %q", out)
		}
		asked := s.asked(t)
		time.Sleep(time.Minute)
		if later := s.asked(t); later != asked {
			t.Errorf("it asked the router again: %d requests, then %d", asked, later)
		}
		t.Logf("the memory of the outer one alone: %s", s.memory(t))
		if ps := s.sh(t, "0", "pgrep -f 'runner work$' || true"); ps != "" || inspect(t, s.name, "{{.State.Running}} {{.RestartCount}}") != "true 0" {
			t.Errorf("a runner is there (%q), or the server ended", ps)
		}
		if took := s.stop(t); took > 5*time.Second {
			t.Errorf("the stop took %s", took)
		}
	})
}

// behindProxy is a server whose way to the hub is proxyJS.
func behindProxy(t *testing.T, r *routerfixture.Router, o runOpts) runOpts {
	t.Helper()
	hub, _ := r.ForContainers()
	proxy := strconv.Itoa(routerPort(t) + 7) // on a Linux computer the container shares its ports
	o.script = `node -e "$PROXY" & exec /usr/bin/tini -s -g -- lunafold runner`
	o.env = map[string]string{"PROXY": proxyJS, "PROXY_PORT": proxy, "HUB": hub, "LUNAFOLD_ROUTER_URL": "http://127.0.0.1:" + proxy}
	return o
}

// removed takes the server off its hub: with a list on a computer, else on the page.
func (s *jobsServer) removed(t *testing.T) {
	t.Helper()
	var who struct {
		Device string `json:"device"`
	}
	if err := json.Unmarshal([]byte(s.sh(t, "0", "cat /data/state/who")), &who); err != nil || who.Device == "" {
		t.Fatalf("the server's id: %+v %v", who, err)
	}
	if err := s.router.Call("removeDevice", map[string]any{"deviceId": who.Device}, nil); err != nil {
		t.Fatal(err)
	}
}

// twoRunners are the outer and the inner process of a server's runner, as runnerProcesses tells them.
var twoRunners = []string{"root lunafold runner", "root /usr/local/bin/lunafold runner work"}

func runnerProcesses(t *testing.T, name string) (all []string) {
	t.Helper()
	for line := range strings.Lines(mustDocker(t, "exec", name, "ps", "-o", "user=,args=", "--sort", "pid", "-C", "lunafold")) {
		if one := strings.Join(strings.Fields(line), " "); strings.Contains(one, "lunafold runner") {
			all = append(all, one)
		}
	}
	return all
}

// sh runs a script in the container as the user, and returns what it printed.
func (s *jobsServer) sh(t *testing.T, user, script string) string {
	t.Helper()
	return strings.TrimSpace(mustDocker(t, "exec", "-u", user, s.name, "sh", "-c", script))
}

// asked is how many requests the runner sent through the proxy.
func (s *jobsServer) asked(t *testing.T) int {
	t.Helper()
	n, err := strconv.Atoi(s.sh(t, "0", "wc -l < /tmp/asked"))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// memory is what each process of the runner holds, the outer one first.
func (s *jobsServer) memory(t *testing.T) string {
	t.Helper()
	return s.sh(t, "0", `for r in $(pgrep -f '^[^ ]*lunafold runner'); do grep -E "^(VmRSS|RssAnon|RssFile)" /proc/$r/status; done | tr -s "\t\n " " "`)
}

// isReady waits for the next runner to be ready.
func (s *jobsServer) isReady(t *testing.T) {
	t.Helper()
	s.ready++
	poll(t, fmt.Sprintf("runner %d to be ready", s.ready), 90*time.Second, func() (bool, error) {
		out, err := docker("logs", s.name)
		return strings.Count(out, `"msg":"`+logReady+`"`) >= s.ready, err
	})
}

func (s *jobsServer) start(t *testing.T) {
	t.Helper()
	mustDocker(t, "start", s.name)
	s.isReady(t)
}

// stop is `docker stop` with the time that the installer gives a server. The container has to end by itself, with 0.
func (s *jobsServer) stop(t *testing.T) time.Duration {
	t.Helper()
	began := time.Now()
	mustDocker(t, "stop", "-t", "30", s.name)
	took := time.Since(began)
	t.Logf("the stop took %s", took.Round(10*time.Millisecond))
	if code := inspect(t, s.name, "{{.State.ExitCode}}"); code != "0" {
		t.Errorf("the container ended with %s, want 0", code)
	}
	return took
}

// waitInner waits for the inner process.
func (s *jobsServer) waitInner(t *testing.T) {
	t.Helper()
	poll(t, "the next runner", 30*time.Second, func() (bool, error) { return s.sh(t, "0", "pgrep -f 'runner work$' || true") != "", nil })
}

// kill ends the inner process as the system does when the memory is full.
func (s *jobsServer) kill(t *testing.T) {
	t.Helper()
	mustDocker(t, "exec", s.name, "pkill", "-KILL", "-f", "runner work$")
}

const jobsFolder = "/data/jobs/luna"

// job starts a command as an agent's shell does, through lunafold-sh and as the agents' user, and returns the job's id. The run
// that it names is over, so nobody follows the job and it goes on alone.
func (s *jobsServer) job(t *testing.T, command string) string {
	t.Helper()
	const run = "/run/lunafold/runs/run_01K00000000000000000000000"
	space := s.sh(t, "0", "ls -d /work/*/ | head -1")
	rec, err := json.Marshal(map[string]any{"v": 1, "runId": run[strings.LastIndex(run, "/")+1:], "sessionId": nil, "conversationId": nil, "agent": "claude",
		"jobs": jobsFolder, "cwd": space, "space": space, "limitMs": 0, "startedAt": time.Now().UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	s.sh(t, "0", fmt.Sprintf("install -d -m 0755 /run/lunafold /run/lunafold/runs && printf '%%-8s%%-8s\\n%%s\\n' reply '' '%s' > %s", rec, run))
	// Its reader leaves at once, as after a signal, and says where the command goes on.
	out, err := docker("exec", "-u", "1000:1000", "-w", space, "-e", "HOME=/home/luna", "-e", "LUNAFOLD_RUN="+run, s.name, "lunafold-sh", ": && eval '"+command+"'")
	id := regexp.MustCompile(`goes on as (job_[0-9a-z]+)`).FindStringSubmatch(out)
	if id == nil {
		t.Fatalf("no job began: %v %s", err, out)
	}
	return id[1]
}

func (s *jobsServer) file(t *testing.T, id, name string) string {
	t.Helper()
	return s.sh(t, "1000:1000", "cat "+jobsFolder+"/"+id+"/"+name)
}

type jobEnd struct {
	StoppedBy string `json:"stoppedBy"`
	Signal    int    `json:"signal"`
}

func (s *jobsServer) end(t *testing.T, id string) (end jobEnd) {
	t.Helper()
	if err := json.Unmarshal([]byte(s.file(t, id, "end.json")), &end); err != nil {
		t.Fatal(err)
	}
	return end
}

// state is what the helper of the jobs says of one, as the runner asks it (jobs.md §6).
func (s *jobsServer) state(t *testing.T, id string) string {
	t.Helper()
	out := s.sh(t, "1000:1000", `(printf '{"v":1,"secrets":[],"spaces":[]}\n{"id":1,"op":"List"}\n'; sleep 1) | lunafold-sh __help `+jobsFolder)
	for line := range strings.Lines(out) {
		var a struct {
			Jobs []struct {
				JobID string `json:"jobId"`
				State string
			} `json:"jobs"`
		}
		if json.Unmarshal([]byte(line), &a) == nil {
			for _, j := range a.Jobs {
				if j.JobID == id {
					return j.State
				}
			}
		}
	}
	t.Fatalf("the helper does not know %s: %s", id, out)
	return ""
}

// seen waits until the router's status shows this server online, or not online.
func (s *jobsServer) seen(t *testing.T, online bool) {
	t.Helper()
	poll(t, fmt.Sprintf("the server to be online: %t", online), 90*time.Second, func() (bool, error) {
		var st struct {
			Devices []struct {
				Kind     string `json:"kind"`
				Presence string `json:"presence"`
			} `json:"devices"`
		}
		err := s.router.Call("status", nil, &st)
		for _, d := range st.Devices {
			if d.Kind == "machine" && (d.Presence == "online") == online {
				return true, err
			}
		}
		return false, err
	})
}

// listed waits until the router's status has the job in this state: this server's runner has told it (jobs.md §10).
func (s *jobsServer) listed(t *testing.T, id, state string) {
	t.Helper()
	var last string
	poll(t, "the router to list the job as "+state, 60*time.Second, func() (bool, error) {
		var st struct {
			Jobs []struct {
				JobID     string `json:"jobId"`
				EndedAt   *int64 `json:"endedAt"`
				StoppedBy string `json:"stoppedBy"`
				Lost      bool   `json:"lost"`
			} `json:"jobs"`
		}
		err := s.router.Call("status", nil, &st)
		last = ""
		for _, j := range st.Jobs {
			switch {
			case j.JobID != id:
			case j.EndedAt == nil:
				last = "running"
			case j.Lost:
				last = "lost"
			case j.StoppedBy != "":
				last = "stopped by " + j.StoppedBy
			default:
				last = "ended"
			}
		}
		return last == state, err
	})
}
