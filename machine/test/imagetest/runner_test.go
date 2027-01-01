package imagetest

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/machine/test/routerfixture"
)

// Log lines of the real runner (app/internal/runtime/runner) the tests wait for: its first line (after the /data
// layout and the /.fly lock), the line once the router welcomed it and its set-up ran, an acknowledged idle exit, and
// the start of its SIGTERM drain.
const (
	logStarting = "runner starting"
	logWaits    = "this server waits for its owner: add it on a computer with npx lunafold add"
	logReady    = "runner ready"
	logIdleExit = "idle exit acknowledged"
	logStopping = "runner stopping"
)

// The entrypoint runs the runner as root under tini and not dumpable; it enrolls, and the agent it starts for a
// session runs as luna in the space root with an allowlisted environment and cannot read the device token, the state
// and log directories or the runner's environment (machine.md §1.2, §1.5, agents.md §2.2). So does a job, which gets no
// credential of an agent either, also where machine.env still has one.
func TestRunnerRootAgentLuna(t *testing.T) {
	name := startRunner(t, runOpts{router: true, env: map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": fakeOAuth, "ANTHROPIC_API_KEY": fakeAPIKey}})
	r := testRouter(t)
	waitLog(t, name, logReady, 90*time.Second)

	if got := strings.TrimSpace(mustDocker(t, "exec", name, "ps", "-o", "args=", "-p", "1")); got != "/usr/bin/tini -s -g -- lunafold runner" {
		t.Errorf("PID 1: %q", got)
	}
	if ps := runnerProcesses(t, name); !slices.Equal(ps, twoRunners) {
		t.Errorf("runner processes: %q", ps)
	}
	// Root in the container has no CAP_SYS_PTRACE, so it reads the environment of a dumpable root process but not the
	// runner's (PR_SET_DUMPABLE 0).
	out := mustDocker(t, "exec", name, "sh", "-c", `sleep 60 & d=$!
cat /proc/$d/environ > /dev/null && echo "dumpable process: readable" || echo "dumpable process: denied"
for r in $(pgrep -f '^[^ ]*lunafold runner'); do cat /proc/$r/environ > /dev/null 2>&1 && echo "runner: readable" || echo "runner: denied"; done
kill $d`)
	if !strings.Contains(out, "dumpable process: readable") || strings.Count(out, "runner: denied") != 2 || strings.Contains(out, "runner: readable") {
		t.Errorf("runner environment from root:\n%s", out)
	}

	var sid string
	var rep probeReport
	if sessionsOn {
		sid = startSession(t, r, "fake:write agent-as-luna/notes.md written by the agent\nfake:echo done")
		rep = agentReport(t, name)
	} else {
		job := runs(t, r, writing("agent-as-luna/notes.md", "written by the agent")+" && "+probeTool+
			` && for r in $(pgrep -f '^[^ ]*lunafold runner'); do cat /proc/$r/environ > /dev/null 2>&1 && echo "runner: readable" || echo "runner: denied"; done`)
		out := mustDocker(t, "exec", name, "cat", "/data/jobs/luna/"+job+"/out.log")
		report, runner, _ := strings.Cut(out, "\n")
		rep = parseProbe(t, report)
		// Its parent is luna's own shell, whose environment she may read.
		rep.ParentEnviron = "denied"
		if strings.Count(runner, "runner: denied") != 2 || strings.Contains(runner, "readable") {
			t.Errorf("runner environment from a job:\n%s", runner)
		}
	}
	if rep.UID != 1000 || rep.GID != 1000 || len(rep.Groups) != 0 {
		t.Errorf("agent uid %d gid %d groups %v, want 1000 1000 []", rep.UID, rep.GID, rep.Groups)
	}
	if want := "/work/" + r.DavName; rep.Cwd != want || rep.Home != "/home/luna" {
		t.Errorf("agent cwd %q home %q, want %q and /home/luna (rewrite mode)", rep.Cwd, rep.Home, want)
	}
	path := "/opt/lunafold/venv/bin:"
	if !allAwake {
		path = "/home/luna/.local/bin:" + path // what a command installed for its user is there for the next one (contracts/launch.md)
	}
	if !strings.HasPrefix(rep.Path, path) || !strings.HasSuffix(rep.Path, ":/data/npm-global/bin") {
		t.Errorf("agent PATH %q", rep.Path)
	}
	for _, n := range rep.EnvNames {
		if n == "LUNAFOLD_JOB" && !sessionsOn { // its own number, which each job has
			continue
		}
		if strings.HasPrefix(n, "LUNAFOLD_") || strings.HasPrefix(n, "FLY_") {
			t.Errorf("agent environment has %s", n)
		}
	}
	if slices.Contains(rep.EnvNames, "CLAUDE_CODE_OAUTH_TOKEN") != sessionsOn || slices.Contains(rep.EnvNames, "ANTHROPIC_API_KEY") {
		t.Errorf("agent credentials %v, want exactly CLAUDE_CODE_OAUTH_TOKEN for an agent and none for a job", rep.EnvNames)
	}
	for what, got := range map[string]string{
		"device token": rep.DeviceToken, "health file": rep.HealthFile, "/data/state": rep.StateDir, "/data/logs": rep.LogsDir,
		"runner environ": rep.ParentEnviron, "PID 1 environ": rep.InitEnviron,
	} {
		if got != "denied" {
			t.Errorf("agent access to %s: %q, want denied", what, got)
		}
	}
	for _, dir := range []string{"/home/luna", "/private/tmp", "/data/npm-global"} {
		if rep.Writable[dir] != "ok" {
			t.Errorf("agent cannot write %s: %q", dir, rep.Writable[dir])
		}
	}
	for _, dir := range []string{"/work", "/Users", "/data", "/data/claude", "/data/acp", "/opt/lunafold", "/opt/lunafold/venv", "/usr/local/bin", "/usr/local/lib/node", "/etc/claude-code"} {
		if rep.Writable[dir] != "denied" {
			t.Errorf("agent write to %s: %q, want denied", dir, rep.Writable[dir])
		}
	}

	if sessionsOn {
		if s := waitTurnDone(t, r, sid); s.Where != "cloud" {
			t.Errorf("session ran %q, want cloud", s.Where)
		}
	}
	waitRouterFile(t, r, "agent-as-luna/notes.md")
	space := "/work/" + r.DavName
	if got := strings.TrimSpace(mustDocker(t, "exec", name, "stat", "-c", "%n %U %a", "/work", space, space+"/agent-as-luna/notes.md")); got !=
		"/work root 755\n"+space+" luna 755\n"+space+"/agent-as-luna/notes.md luna 644" {
		t.Errorf("space on the machine:\n%s", got)
	}

	// Enrolled: the token lives only in /data/state, root's 0600.
	if got := strings.TrimSpace(mustDocker(t, "exec", name, "stat", "-c", "%U %a", "/data/state/device-token")); got != "root 600" {
		t.Errorf("device token file: %q, want root 600", got)
	}
	if out, err := docker("exec", "-u", "1000:1000", name, "cat", "/data/state/device-token"); err == nil {
		t.Errorf("luna read the device token (%d bytes)", len(out))
	}
	token := strings.TrimSpace(mustDocker(t, "exec", name, "cat", "/data/state/device-token"))
	if !strings.HasPrefix(token, "lfd_") {
		t.Errorf("the device token file does not hold a device token")
	}
	logs := mustDocker(t, "logs", name) + mustDocker(t, "exec", name, "sh", "-c", "cat /data/logs/agents/*.log 2> /dev/null; cat /data/jobs/luna/*/out.log 2> /dev/null; true")
	for what, secret := range map[string]string{"the device token": token, "the OAuth token": fakeOAuth, "the API key": fakeAPIKey, "an enrollment code": "lfe_"} {
		if strings.Contains(logs, secret) {
			t.Errorf("%s appears in the logs", what)
		}
	}
}

// Mirror mode (the default, machine.md §1.3): the agent's HOME and space root are the primary laptop's paths under
// /Users, made for luna in root's /Users, and Claude's temp root is under /private/tmp.
func TestPathModeMirror(t *testing.T) {
	testImage(t)
	r := testRouter(t)
	const home, space = "/Users/alice", "/Users/alice/Demo"
	if err := r.Call("laptopHello", map[string]any{"home": home, "spacePath": space}, nil); err != nil {
		t.Fatal(err)
	}
	name := startRunner(t, runOpts{router: true, env: map[string]string{"LUNAFOLD_PATH_MODE": "mirror"}})
	waitLog(t, name, logReady, 90*time.Second)
	folders := []string{"/Users", home, space, space + "/mirror/notes.md"}
	want := "/Users root 755\n/Users/alice luna 755\n/Users/alice/Demo luna 755\n/Users/alice/Demo/mirror/notes.md luna 644"
	if sessionsOn {
		sid := startSession(t, r, "fake:write mirror/notes.md written in mirror mode\nfake:echo done")
		rep := agentReport(t, name)
		if rep.Cwd != space || rep.Home != home || rep.TmpDir != "/private/tmp" {
			t.Errorf("agent cwd %q home %q CLAUDE_CODE_TMPDIR %q, want %q, %q and /private/tmp", rep.Cwd, rep.Home, rep.TmpDir, space, home)
		}
		waitTurnDone(t, r, sid)
		folders = append(folders, home+"/.claude")
		want += "\n/Users/alice/.claude luna 755"
	} else {
		job := runs(t, r, writing("mirror/notes.md", "written in mirror mode")+" && "+probeTool)
		if rep := parseProbe(t, mustDocker(t, "exec", name, "cat", "/data/jobs/luna/"+job+"/out.log")); rep.Cwd != space || rep.Home != home {
			t.Errorf("job cwd %q home %q, want %q and %q", rep.Cwd, rep.Home, space, home)
		}
	}
	waitRouterFile(t, r, "mirror/notes.md")
	got := strings.TrimSpace(mustDocker(t, append([]string{"exec", name, "stat", "-c", "%n %U %a"}, folders...)...))
	if got != want {
		t.Errorf("mirror paths:\n%s\nwant\n%s", got, want)
	}
	if out, err := docker("exec", name, "test", "-e", "/work/"+r.DavName); err == nil {
		t.Errorf("mirror mode also made the rewrite space root /work/%s %s", r.DavName, out)
	}
}

// What the root runner materializes from the router belongs to luna (machine.md §1.2), so the agent can use and change
// it: a second machine (fresh rootfs and /data, as a Fly machine after a stop) materializes the space files and the
// session transcript the first one wrote; its agent writes into the materialized directory, and Claude can read and
// extend the materialized transcript under its own ~/.claude. Without sessions of our own no transcript goes to a server.
func TestMaterializedFilesBelongToLuna(t *testing.T) {
	first := startRunner(t, runOpts{router: true})
	r := testRouter(t)
	waitLog(t, first, logReady, 90*time.Second)
	firstSession := writes(t, r, "materialized/first.md", "written on the first machine")
	mustDocker(t, "stop", "-t", "30", first)
	var oldest struct {
		DeviceID string `json:"deviceId"`
	}
	if err := r.Call("machine", nil, &oldest); err != nil {
		t.Fatal(err)
	}

	second := startRunner(t, runOpts{router: true})
	waitLog(t, second, logReady, 90*time.Second)
	space := "/work/" + r.DavName
	paths := []string{space + "/materialized", space + "/materialized/first.md"}
	if sessionsOn {
		projects := "/home/luna/.claude/projects"
		transcript := projects + "/" + strings.ReplaceAll(space, "/", "-") + "/" + firstSession + ".jsonl"
		paths = append(paths, projects, transcript)
	}
	last := paths[len(paths)-1]
	if !sessionsOn {
		runsIn(t, r, "materialized", "true") // with sessions of our own the whole folder comes by itself
	}
	poll(t, last+" on the second machine", 60*time.Second, func() (bool, error) {
		_, err := docker("exec", second, "test", "-f", last)
		return err == nil, nil
	})
	if sessionsOn { // those run on the oldest server of a hub alone (modes.md §2)
		if err := r.Call("removeDevice", map[string]any{"deviceId": oldest.DeviceID}, nil); err != nil {
			t.Fatal(err)
		}
	}
	writes(t, r, "materialized/second.md", "written on the second machine")
	got := strings.TrimSpace(mustDocker(t, append([]string{"exec", second, "stat", "-c", "%n %U"}, paths...)...))
	want := strings.Join(paths, " luna\n") + " luna"
	if got != want {
		t.Errorf("materialized entries:\n%s\nwant\n%s", got, want)
	}
	if out, err := docker("exec", second, "test", "-f", space+"/materialized/second.md"); err != nil {
		t.Errorf("the agent could not write into the materialized directory %s", out)
	}
}

// Fly mounts an empty volume at /data: the runner lays it out again before it reads anything (machine.md §1.2).
func TestEmptyDataVolume(t *testing.T) {
	name := startRunner(t, runOpts{dockerArgs: []string{"--tmpfs", "/data:rw,mode=1777"}})
	waitLog(t, name, logStarting, 30*time.Second)
	out := mustDocker(t, "exec", name, "stat", "-c", "%n %U %a", "/data", "/data/state", "/data/cache", "/data/cache/npm",
		"/data/claude", "/data/acp", "/data/logs", "/data/logs/agents", "/data/npm-global")
	want := "/data root 755\n/data/state root 700\n/data/cache root 700\n/data/cache/npm root 700\n/data/claude root 755\n" +
		"/data/acp root 755\n/data/logs root 700\n/data/logs/agents root 700\n/data/npm-global luna 755"
	if strings.TrimSpace(out) != want {
		t.Errorf("layout on an empty volume:\n%s\nwant\n%s", out, want)
	}
	r := parseProbe(t, mustDocker(t, "exec", "-u", "1000:1000", name, probeTool))
	if r.DeviceToken != "denied" || r.HealthFile != "denied" || r.Writable["/data/npm-global"] != "ok" || r.Writable["/data"] != "denied" {
		t.Errorf("luna on an empty volume: token %q health %q npm-global %q data %q", r.DeviceToken, r.HealthFile, r.Writable["/data/npm-global"], r.Writable["/data"])
	}
}

// Fly's init serves /.fly/api to every process; the runner makes /.fly root-only before it connects or starts an
// agent (machine.md §1.2). The socket is emulated with the probe tool's fly-api-server.
func TestFlyAPIIsRootOnly(t *testing.T) {
	serve := probeTool + ` fly-api-server /.fly/api & i=0; while [ ! -S /.fly/api ] && [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done; `

	control := startRunner(t, runOpts{script: serve + "exec sleep 600"})
	waitSocket(t, control)
	if r := parseProbe(t, mustDocker(t, "exec", "-u", "1000:1000", control, probeTool)); r.FlyAPI != "ok" {
		t.Fatalf("control: without the runner, uid 1000 reaches the emulated socket: %q", r.FlyAPI)
	}

	name := startRunner(t, runOpts{script: serve + "exec /usr/bin/tini -s -g -- lunafold runner"})
	waitLog(t, name, logStarting, 30*time.Second)
	if r := parseProbe(t, mustDocker(t, "exec", "-u", "1000:1000", name, probeTool)); r.FlyAPI != "denied" {
		t.Errorf("luna reaches /.fly/api: %q, want denied", r.FlyAPI)
	}
	if root := parseProbe(t, mustDocker(t, "exec", name, probeTool)); root.FlyAPI != "ok" {
		t.Errorf("root cannot reach /.fly/api after the lockdown: %q", root.FlyAPI)
	}
	if got := strings.TrimSpace(mustDocker(t, "exec", name, "stat", "-c", "%U %a", "/.fly")); got != "root 700" {
		t.Errorf("/.fly is %q, want root 700", got)
	}
}

func waitSocket(t *testing.T, name string) {
	t.Helper()
	for i := 0; i < 50; i++ {
		if _, err := docker("exec", name, "test", "-S", "/.fly/api"); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the emulated /.fly/api socket did not appear")
}

// `lunafold runner health` (machine.md §1.8) reads the runner's health file: healthy while connected to the router.
func TestHealthCommand(t *testing.T) {
	name := startRunner(t, runOpts{router: true})
	waitLog(t, name, logReady, 90*time.Second)
	poll(t, "health of a connected runner", 30*time.Second, func() (bool, error) {
		_, err := docker("exec", name, "lunafold", "runner", "health")
		return err == nil, nil
	})

	offline := startRunner(t, runOpts{})
	waitLog(t, offline, logStarting, 30*time.Second)
	if out, err := docker("exec", offline, "lunafold", "runner", "health"); exitCode(err) != 1 {
		t.Errorf("health without the router: exit %d %s, want 1", exitCode(err), out)
	}

	script := `
write() { printf '{"ts":%s,"state":"ready","routerConnected":true,"leases":0,"version":"0.0.0"}' "$1" > /data/state/health.json; }
lunafold runner health && echo "missing: 0" || echo "missing: $?"
write 1000; lunafold runner health && echo "stale: 0" || echo "stale: $?"
write "$(date +%s%3N)"; lunafold runner health && echo "fresh: 0" || echo "fresh: $?"
`
	out, err := sh(t, "root", script)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"missing: 1", "stale: 1", "fresh: 0"} {
		if !strings.Contains(out, want) {
			t.Errorf("health command: want %q in\n%s", want, out)
		}
	}
}

// The image's HEALTHCHECK runs `lunafold runner health`: healthy with a router connection, unhealthy without.
func TestDockerHealthcheck(t *testing.T) {
	// A zero start period would mean "use the image's" (machine.md §1.8: 90 s), so 1 s.
	fast := []string{"--health-interval=1s", "--health-start-period=1s", "--health-retries=2"}
	for _, c := range []struct {
		router bool
		want   string
	}{{true, "healthy"}, {false, "unhealthy"}} {
		name := startRunner(t, runOpts{router: c.router, dockerArgs: fast})
		var got string
		for i := 0; i < 120 && got != c.want; i++ {
			time.Sleep(500 * time.Millisecond)
			got = inspect(t, name, "{{.State.Health.Status}}")
		}
		if got != c.want {
			t.Errorf("router %v: health %q, want %q", c.router, got, c.want)
		}
	}
}

// With LUNAFOLD_IDLE_EXIT the runner asks the router to sleep once idle and exits 0 on its ack (machine.md §1.6); on
// Fly the machine then stops.
func TestIdleExit(t *testing.T) {
	name := startRunner(t, runOpts{router: true, env: map[string]string{"LUNAFOLD_IDLE_EXIT": "2"}})
	ready := waitLog(t, name, logReady, 90*time.Second)
	code, _ := waitExit(t, name, 90*time.Second)
	if code != 0 {
		t.Errorf("idle exit code %d, want 0", code)
	}
	acked := waitLog(t, name, logIdleExit, time.Second)
	// The runner's own log times: the idle count starts once it is ready.
	from, err1 := time.Parse(time.RFC3339Nano, fmt.Sprint(ready["time"]))
	to, err2 := time.Parse(time.RFC3339Nano, fmt.Sprint(acked["time"]))
	if err1 != nil || err2 != nil {
		t.Fatalf("log times: %v %v", err1, err2)
	}
	if idle := to.Sub(from); idle < 2*time.Second {
		t.Errorf("idle exit acknowledged %s after the runner was ready, before LUNAFOLD_IDLE_EXIT", idle)
	}
}

// docker stop (and Fly's stop) sends SIGTERM through tini; the runner drains and exits 0 well within the grace period.
func TestStopSignal(t *testing.T) {
	name := startRunner(t, runOpts{router: true})
	waitLog(t, name, logReady, 90*time.Second)
	start := time.Now()
	mustDocker(t, "stop", "-t", "30", name)
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("stop took %s", took)
	}
	if code := inspect(t, name, "{{.State.ExitCode}}"); code != "0" {
		t.Errorf("exit code after SIGTERM %s, want 0", code)
	}
	if l := waitLog(t, name, logStopping, time.Second); fmt.Sprint(l["reason"]) != "shutdown" {
		t.Errorf("stop reason %v, want shutdown", l["reason"])
	}
}

// The runner's line when it could not mount its trees from the volume (app/internal/runtime/runner/trees.go).
const logTreesNotMounted = "trees are not on the data volume; the next start copies them again"

// routerStatus is what the trees tests read of GET /v1/status.
type routerStatus struct {
	Warnings []struct {
		Code string `json:"code"`
	} `json:"warnings"`
	Sync struct {
		Namespaces []struct {
			Namespace string `json:"namespace"`
			HeadSeq   int64  `json:"headSeq"`
		} `json:"namespaces"`
	} `json:"sync"`
}

func status(t *testing.T, r *routerfixture.Router) routerStatus {
	t.Helper()
	var st routerStatus
	if err := r.Call("status", nil, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func (s routerStatus) treesNotPersistent() bool {
	for _, w := range s.Warnings {
		if w.Code == "trees_not_persistent" {
			return true
		}
	}
	return false
}

// dataVolume names a Docker volume for /data that outlives a container, as a Fly volume outlives a machine start. It
// is removed when the test ends, after the containers: call it before the first startRunner.
func dataVolume(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("%sdata-%d-%d", testPrefix(), os.Getpid(), containers.Add(1))
	t.Cleanup(func() { _, _ = docker("volume", "rm", "-f", name) })
	return name
}

// treeMounts checks that the runner bound its three trees from the volume: /proc/self/mountinfo names, for each mount
// point, the directory of the volume's filesystem that is mounted there.
func treeMounts(t *testing.T, name string) {
	t.Helper()
	info := mustDocker(t, "exec", name, "cat", "/proc/self/mountinfo")
	for _, tree := range []string{"/Users", "/work", "/home/luna"} {
		if !slices.ContainsFunc(strings.Split(info, "\n"), func(line string) bool {
			f := strings.Fields(line)
			return len(f) > 4 && f[4] == tree && strings.HasSuffix(f[3], "/trees"+tree)
		}) {
			t.Errorf("%s is not mounted from the volume's trees; mountinfo:\n%s", tree, info)
		}
	}
}

// On Fly the trees live on the volume (machine.md §1.3, D-132). A runner that may mount (privileged here; root in a
// Fly VM) binds /data/trees to /Users, /work and /home/luna, and the next start on that volume finds the space file
// and the session's transcript where the first left them, the same inodes: nothing is copied again.
func TestTreesSurviveARestart(t *testing.T) {
	testImage(t)
	r := testRouter(t)
	const home, space = "/Users/alice", "/Users/alice/Demo"
	if err := r.Call("laptopHello", map[string]any{"home": home, "spacePath": space}, nil); err != nil {
		t.Fatal(err)
	}
	opts := runOpts{router: true, env: map[string]string{"LUNAFOLD_PATH_MODE": "mirror"}, dockerArgs: []string{"--privileged", "-v", dataVolume(t) + ":/data"}}
	first := startRunner(t, opts)
	waitLog(t, first, logReady, 90*time.Second)
	treeMounts(t, first)
	sid := writes(t, r, "kept/notes.md", "kept across the restart")
	kept := []string{space + "/kept/notes.md"}
	if sessionsOn {
		kept = append(kept, home+"/.claude/projects/"+strings.ReplaceAll(space, "/", "-")+"/"+sid+".jsonl")
	}
	inodes := func(name string) string {
		return strings.TrimSpace(mustDocker(t, append([]string{"exec", name, "stat", "-c", "%n %i"}, kept...)...))
	}
	before := inodes(first)
	if got := strings.TrimSpace(mustDocker(t, "exec", first, "stat", "-c", "%n %U %a", "/Users", "/data/trees", "/data/trees/home/luna")); got !=
		"/Users root 755\n/data/trees root 700\n/data/trees/home/luna luna 700" {
		t.Errorf("owners and modes of the trees:\n%s", got)
	}
	if out, err := docker("exec", "-u", "1000:1000", first, "ls", "/data/trees"); err == nil {
		t.Errorf("luna entered /data/trees: %s", out)
	}
	mustDocker(t, "stop", "-t", "30", first)

	second := startRunner(t, opts)
	waitLog(t, second, logReady, 90*time.Second)
	treeMounts(t, second)
	if after := inodes(second); after != before {
		t.Errorf("the files were written again:\n%s\nbefore the restart\n%s", after, before)
	}
	poll(t, "a status of the second start without trees_not_persistent", 60*time.Second, func() (bool, error) {
		return !status(t, r).treesNotPersistent(), nil
	})
	if logs := mustDocker(t, "logs", second); strings.Contains(logs, "space root replaced") || strings.Contains(logs, logTreesNotMounted) {
		t.Errorf("the second start copied the space again or could not mount; logs:\n%s", logs)
	}
}

// machine.md §1.3, state.md §9: when the trees are gone and the runner's state is not (here /data/trees is removed
// between two starts), the next start copies the space again and commits no delete: the file is back with its
// content, and the space's head on the router has not moved. A session's transcript comes back with the session's
// next grant, as before.
func TestWipedTreesComeBack(t *testing.T) {
	img := testImage(t)
	r := testRouter(t)
	vol := dataVolume(t)
	opts := runOpts{router: true, dockerArgs: []string{"--privileged", "-v", vol + ":/data"}}
	first := startRunner(t, opts)
	waitLog(t, first, logReady, 90*time.Second)
	writes(t, r, "wiped/notes.md", "back after the wipe")
	file := "/work/" + r.DavName + "/wiped/notes.md"
	sum := func(name string) string {
		return strings.TrimSpace(mustDocker(t, "exec", name, "sha256sum", file))
	}
	head := func() int64 {
		for _, ns := range status(t, r).Sync.Namespaces {
			if ns.Namespace == r.SpaceID {
				return ns.HeadSeq
			}
		}
		t.Fatalf("the status lists no namespace %s", r.SpaceID)
		return 0
	}
	before := sum(first)
	mustDocker(t, "stop", "-t", "30", first)
	headBefore := head()
	mustDocker(t, "run", "--rm", "--name", containerName(t), "--platform", platform(t), "-v", vol+":/data", "--entrypoint", "/bin/sh", img,
		"-c", "rm -rf /data/trees && test -e /data/state/device-token")

	second := startRunner(t, opts)
	waitLog(t, second, logReady, 90*time.Second)
	treeMounts(t, second)
	poll(t, "the space file on the second start", 60*time.Second, func() (bool, error) {
		_, err := docker("exec", second, "test", "-f", file)
		return err == nil, nil
	})
	if after := sum(second); after != before {
		t.Errorf("the file came back as\n%s\nwant\n%s", after, before)
	}
	// Longer than fileSyncDebounceMs: a scan that took the wiped files for deletes would have committed by now.
	time.Sleep(5 * time.Second)
	if got := head(); got != headBefore {
		t.Errorf("the space's head moved from %d to %d: the second start committed something", headBefore, got)
	}
	var files []string
	if err := r.Call("files", nil, &files); err != nil || !slices.Contains(files, "wiped/notes.md") {
		t.Errorf("the router's index lost the file: %v %v", files, err)
	}
}

// Without the right to mount (Docker's default capabilities) a runner that is told it is a Fly machine works on the
// root filesystem as before, reports trees_not_persistent and leaves no trees on the volume (machine.md §1.3).
func TestTreesFallBackWithoutMountRights(t *testing.T) {
	name := startRunner(t, runOpts{router: true})
	r := testRouter(t)
	waitLog(t, name, logReady, 90*time.Second)
	if l := waitLog(t, name, logTreesNotMounted, time.Second); fmt.Sprint(l["reason"]) != "mount: operation not permitted" {
		t.Errorf("reason %v, want mount: operation not permitted", l["reason"])
	}
	poll(t, "trees_not_persistent in the status", 60*time.Second, func() (bool, error) {
		return status(t, r).treesNotPersistent(), nil
	})
	poll(t, "the volume's trees moved aside and deleted", 30*time.Second, func() (bool, error) {
		out, err := docker("exec", name, "sh", "-c", "ls -d /data/trees* 2>/dev/null | wc -l")
		return err == nil && strings.TrimSpace(out) == "0", nil
	})
	writes(t, r, "fallback/notes.md", "written on the root filesystem")
}

// The runner refuses to start without the settings it needs or with invalid ones (machine.md §1.4). One that only has no token
// and no code waits for its owner instead (TestAServerWaitsForItsOwner).
func TestRunnerNeedsItsEnvironment(t *testing.T) {
	for _, c := range []struct {
		what string
		env  map[string]string
	}{
		{"no router URL", map[string]string{"LUNAFOLD_ROUTER_URL": ""}},
		{"no provider", map[string]string{"LUNAFOLD_PROVIDER": ""}},
		{"no idle exit", map[string]string{"LUNAFOLD_IDLE_EXIT": ""}},
		{"a machine token that is no device token", map[string]string{"LUNAFOLD_MACHINE_TOKEN": "not-a-device-token"}},
		{"a plain http router", map[string]string{"LUNAFOLD_ROUTER_URL": "http://router.invalid"}},
	} {
		name := startRunner(t, runOpts{env: c.env})
		if code, _ := waitExit(t, name, 30*time.Second); code != 1 {
			logs, _ := docker("logs", name)
			t.Errorf("%s: exit %d, want 1\n%s", c.what, code, logs)
		}
	}
}

// A server that nobody let in yet, as an install leaves it (trust.md §17): it stays up, says once what its owner has to do, is
// well for Docker, and calls nobody, not even its hub. The add asks it for its keys then. TestAddServer lets such a server in.
func TestAServerWaitsForItsOwner(t *testing.T) {
	hub := `node -e 'require("net").createServer(s => { console.log("somebody called"); s.destroy() }).listen(8443, "127.0.0.1", () => console.log("listening"))' & ` +
		`exec /usr/bin/tini -s -g -- lunafold runner`
	start := func(token string) string {
		name := startRunner(t, runOpts{script: hub, env: map[string]string{"LUNAFOLD_ROUTER_URL": "https://127.0.0.1:8443", "LUNAFOLD_MACHINE_TOKEN": token}})
		poll(t, "the stand-in for the hub", 30*time.Second, func() (bool, error) {
			return strings.Contains(mustDocker(t, "logs", name), "listening\n"), nil
		})
		return name
	}
	known := start(fakeMachineToken)
	poll(t, "a server with a token to call its hub", 60*time.Second, func() (bool, error) {
		return strings.Contains(mustDocker(t, "logs", known), "somebody called"), nil
	})

	name := start("")
	waitLog(t, name, logWaits, 60*time.Second)
	time.Sleep(15 * time.Second) // longer than runnerHealthIntervalMs
	logs := mustDocker(t, "logs", name)
	if strings.Contains(logs, "somebody called") || strings.Count(logs, logWaits) != 1 {
		t.Errorf("a server that waits called its hub, or said more than once that it waits:\n%s", logs)
	}
	if got := inspect(t, name, "{{.State.Running}} {{.RestartCount}}"); got != "true 0" {
		t.Errorf("the container (running, starts again): %s, want true 0", got)
	}
	mustDocker(t, "exec", name, "lunafold", "runner", "health")
	if who := mustDocker(t, "exec", name, "lunafold", "runner", "who"); !strings.HasPrefix(who, "state=waits\n") {
		t.Errorf("the server says %q of itself, want state=waits", who)
	}
	if keys := mustDocker(t, "exec", name, "lunafold", "runner", "keys"); !regexp.MustCompile(`^\{"v":1,"day":"[^"]+","seal":"[^"]+","hostname":"[^"]+"\}\n$`).MatchString(keys) {
		t.Errorf("the server's keys, which an add asks for: %q, want both, a name, and no workspace", keys)
	}
	if out, err := docker("exec", "-u", "1000:1000", name, "sh", "-c", "ls /data/state"); err == nil {
		t.Errorf("luna sees the folder with the server's keys: %s", out)
	}
	if out, err := docker("exec", name, "test", "-e", "/data/state/device-token"); err == nil {
		t.Errorf("a server that waits has a token %s", out)
	}
}
