package imagetest

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/machine/test/routerfixture"
)

// readyProjects are four of the projects of machine/test/projects (their README.md says what each one is), with what the
// agent's shell must find by itself: node, python and go in the project's version.
var readyProjects = []struct{ name, tools string }{
	{"express", `v22\.\d+\.\d+ .*`},
	{"fastapi", `.* Python 3\.1[4-9]\.\d+ .*`},
	{"go", `.* go1\.27\.\d+`},
	{"two", `v\d+\.\d+\.\d+ Python 3\.1[23]\.\d+ .*`},
}

// A server makes a project ready by itself (environment.md §10), in the real image with the real runner: from empty
// volumes to a page that answers 200 with a row of the project's own database, by the owner's first message, for four
// projects of one space. The rows are still there after the container was stopped and started, and after it was made anew
// from another image with the same volumes. No program listens beyond loopback, and the container ends in time with the
// databases up and an agent at work. It fetches from npm, PyPI, nodejs.org, go.dev and GitHub, so it runs only with
// LUNAFOLD_TEST_READY_PROJECTS=1 (run.sh --projects).
func TestProjectsAreReady(t *testing.T) {
	needSessions(t)
	img := testImage(t)
	if os.Getenv("LUNAFOLD_TEST_READY_PROJECTS") != "1" {
		t.Skip("run.sh --projects runs it")
	}
	r := testRouter(t)
	const home, space = "/Users/alice", "/Users/alice/Demo"
	if err := r.Call("laptopHello", map[string]any{"home": home, "spacePath": space}, nil); err != nil {
		t.Fatal(err)
	}
	opts := runOpts{router: true, env: map[string]string{"LUNAFOLD_PATH_MODE": "mirror", "LUNAFOLD_PROVIDER": "own", "FLY_APP_NAME": "", "FLY_MACHINE_ID": "",
		"LUNAFOLD_TEST_IDLE_PULL_MS": "1000"}, // an idle server looks for new files once a minute
		dockerArgs: []string{"-v", dataVolume(t) + ":/data", "-v", dataVolume(t) + ":/home/luna", "-v", dataVolume(t) + ":/Users"}}
	name := startRunner(t, opts)
	waitLog(t, name, logReady, 90*time.Second)
	t.Logf("idle: %s", memory(t, name))
	if out := mustDocker(t, "exec", name, "ps", "-eo", "comm"); strings.Contains(out, "postgres") || strings.Contains(out, "redis") {
		t.Errorf("a database runs in an idle container:\n%s", out)
	}

	for _, p := range readyProjects {
		env := putProject(t, r, p.name)
		for path, text := range env {
			// The .env never goes through the hub in the clear: it stands here as the owner's yes to its values leaves it.
			full := space + "/" + path
			poll(t, "the folder of "+path, 90*time.Second, func() (bool, error) {
				_, err := docker("exec", name, "test", "-d", filepath.Dir(full))
				return err == nil, nil
			})
			mustDocker(t, "exec", "-u", "luna", "-e", "TEXT="+text, name, "sh", "-c", `printf %s "$TEXT" > "$0"`, full)
		}
	}
	const project = "bash " + toolsMount + "/project.sh"
	ids := map[string]string{}
	for _, p := range readyProjects {
		began := time.Now()
		id := startProject(t, r, p.name, `fake:run timeout=600000 `+project+` first && `+project+` start && echo "page $((20*10)): $(node -v) $(python --version) $(go version 2>/dev/null | cut -d' ' -f3)"`)
		ids[p.name] = id
		said := waitPage(t, r, id, 1)
		if !regexp.MustCompile(`page 200: ` + p.tools).MatchString(said[0]) {
			t.Errorf("%s: the agent's shell says %q, want %s", p.name, said[0], p.tools)
		}
		if lines := readyNotes(t, r, id); len(lines) != 2 || lines[0] != "Getting "+p.name+" ready" || lines[1] != p.name+" is ready" {
			t.Errorf("%s: the chat says %q", p.name, lines)
		}
		t.Logf("%s: from the owner's message to the agent's first command %s, to its page %s", p.name, firstCommand(t, r, id, began), time.Since(began).Round(100*time.Millisecond))
	}
	t.Logf("four projects ready: %s", memory(t, name))
	pages := func(when string, n int) {
		t.Helper()
		for _, p := range readyProjects {
			began := time.Now()
			if err := r.Call("prompt", map[string]any{"sessionId": ids[p.name], "text": "fake:run timeout=600000 " + project + ` start && echo "page $((20*10)):"`}, nil); err != nil {
				t.Fatal(err)
			}
			waitPage(t, r, ids[p.name], n)
			t.Logf("%s: %s: from the owner's message to the agent's first command %s, to its page %s", when, p.name, firstCommand(t, r, ids[p.name], began), time.Since(began).Round(100*time.Millisecond))
		}
		loopbackOnly(t, name, when)
	}
	loopbackOnly(t, name, "with four projects")

	// An agent at work and three database servers when the stop comes.
	busy := startProject(t, r, "go", "fake:sleep 600000")
	poll(t, "the reply that a stop cuts", 60*time.Second, func() (bool, error) {
		var s sessionSummary
		err := r.Call("session", map[string]any{"sessionId": busy}, &s)
		return s.State == "running", err
	})
	if n := strings.Count(mustDocker(t, "exec", name, "ps", "-eo", "args"), "/bin/postgres -D"); n < 2 {
		t.Errorf("%d database servers run before the stop, want 2 or more", n)
	}
	stop := func() {
		t.Helper()
		began := time.Now()
		mustDocker(t, "stop", "-t", "60", name)
		took := time.Since(began)
		t.Logf("the stop took %s", took.Round(100*time.Millisecond))
		if code := inspect(t, name, "{{.State.ExitCode}}"); took >= 30*time.Second || code != "0" {
			t.Errorf("the stop took %s with exit code %s, want less than 30 s and 0", took, code)
		}
	}
	stop()
	mustDocker(t, "start", name)
	leftRunning(t, r, name, space, "express")
	pages("after a stop and a start", 2)
	stop()

	mustDocker(t, "rm", name)
	opts.image = relabeled(t, img, "0.0.2-test")
	name = startRunner(t, opts)
	pages("in a new container from another image", 3)
	if out, _ := docker("exec", name, "grep", "-rl", "not properly shut down", "/data/logs", "/data/services"); out != "" {
		t.Errorf("a database was not ended in order, says %s", out)
	}
	for id, lines := range map[string][]string{ids["express"]: readyNotes(t, r, ids["express"]), ids["two"]: readyNotes(t, r, ids["two"])} {
		if strings.Contains(strings.Join(lines, "\n"), "but for") {
			t.Errorf("session %s: %q", id, lines)
		}
	}
}

// leftRunning checks that what an agent left running in a project keeps its packages when the owner changes the lock file.
// No other agent is there yet, and only root's runner and luna's own programs know of it. The next container makes them anew.
func leftRunning(t *testing.T, r *routerfixture.Router, name, space, project string) {
	t.Helper()
	id := startProject(t, r, project, `fake:run setsid sleep 86400 >/dev/null 2>&1 & echo "page $((20*10)): left"`)
	waitPage(t, r, id, 1)
	lock, err := os.ReadFile(filepath.Join("..", "projects", project, "package-lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Call("putFile", map[string]any{"path": project + "/package-lock.json", "text": string(lock) + "\n"}, nil); err != nil {
		t.Fatal(err)
	}
	poll(t, "the changed lock file", 90*time.Second, func() (bool, error) {
		size, err := docker("exec", name, "stat", "-c", "%s", space+"/"+project+"/package-lock.json")
		return err == nil && strings.TrimSpace(size) == strconv.Itoa(len(lock)+1), nil
	})
	if err := r.Call("prompt", map[string]any{"sessionId": id, "text": `fake:run echo "page $((20*10)): again"`}, nil); err != nil {
		t.Fatal(err)
	}
	waitPage(t, r, id, 2)
	if note := mustDocker(t, "exec", name, "cat", "/run/lunafold/project.md"); !strings.Contains(note, "It is made again when nothing runs in the project.") {
		t.Errorf("the note does not say that the packages stay while a program runs there:\n%s", note)
	}
}

// putProject puts the files of a project of machine/test/projects into the space, as a computer does, and returns its
// environment files, which no file sync carries: path in the space and content.
func putProject(t *testing.T, r *routerfixture.Router, name string) map[string]string {
	t.Helper()
	dir, env := filepath.Join("..", "projects"), map[string]string{}
	err := filepath.WalkDir(filepath.Join(dir, name), func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		text, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		path, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		path = filepath.ToSlash(path)
		if to, ok := strings.CutSuffix(path, "dot.env"); ok {
			env[to+".env"] = string(text)
			return nil
		}
		return r.Call("putFile", map[string]any{"path": path, "text": string(text)}, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	return env
}

// startProject starts a session in a project's folder. The first one there waits for the owner's yes to its packages.
func startProject(t *testing.T, r *routerfixture.Router, cwd, prompt string) string {
	t.Helper()
	if err := r.Call("setMode", map[string]any{"mode": "cloud"}, nil); err != nil {
		t.Fatal(err)
	}
	var req sessionRequest
	if err := r.Call("createSession", map[string]any{"prompt": prompt, "cwd": cwd}, &req); err != nil {
		t.Fatal(err)
	}
	id, trusted := req.RequestID, false
	poll(t, "the session in "+cwd, 90*time.Second, func() (bool, error) {
		if err := r.Call("sessionRequest", map[string]any{"requestId": id}, &req); err != nil {
			return false, err
		}
		if req.State == "failed" || req.State == "cancelled" {
			return false, fmt.Errorf("state %s, error %+v", req.State, req.Error)
		}
		if req.PausedReason != nil && *req.PausedReason == "trust_needed" && !trusted {
			var groups []struct{ Group string }
			if err := r.Call("trustRequest", map[string]any{"requestId": id}, &groups); err != nil {
				return false, err
			}
			if trusted = true; len(groups) != 1 || groups[0].Group != "setup" {
				return false, fmt.Errorf("the card asks for %+v, want only setup", groups)
			}
		}
		return req.State == "created", nil
	})
	return *req.SessionID
}

type chatEvent struct {
	EventKey string          `json:"eventKey"`
	TS       int64           `json:"ts"`
	Data     json.RawMessage `json:"data"`
}

// firstCommand is how long after at the agent of a session began a command.
func firstCommand(t *testing.T, r *routerfixture.Router, sessionID string, at time.Time) time.Duration {
	t.Helper()
	for _, e := range chat(t, r, sessionID) {
		if strings.HasPrefix(e.EventKey, "tool:") && e.TS >= at.UnixMilli() {
			return time.UnixMilli(e.TS).Sub(at).Round(100 * time.Millisecond)
		}
	}
	t.Error("the agent began no command")
	return 0
}

func chat(t *testing.T, r *routerfixture.Router, sessionID string) []chatEvent {
	t.Helper()
	var events []chatEvent
	if err := r.Call("events", map[string]any{"sessionId": sessionID}, &events); err != nil {
		t.Fatal(err)
	}
	return events
}

var pageLine = regexp.MustCompile(`page 200:[^"\\]*`)

// waitPage waits until n commands of the session said that the project's page answers 200, and returns their lines.
func waitPage(t *testing.T, r *routerfixture.Router, sessionID string, n int) []string {
	t.Helper()
	var said []string
	deadline := time.Now().Add(10 * time.Minute)
	for {
		events := chat(t, r, sessionID)
		said = nil
		for _, e := range events {
			// A command's output can come in more than one event of the same call: one line for each call.
			if line := pageLine.FindString(string(e.Data)); line != "" && strings.HasPrefix(e.EventKey, "tool:") {
				said = append(said, line)
			}
		}
		if len(said) >= n {
			return said
		}
		if time.Now().After(deadline) {
			var tail strings.Builder
			for _, e := range events[max(0, len(events)-8):] {
				fmt.Fprintf(&tail, "%s %.1500s\n", e.EventKey, e.Data)
			}
			t.Fatalf("session %s: %d pages, want %d; its last events:\n%s", sessionID, len(said), n, &tail)
		}
		time.Sleep(time.Second)
	}
}

// readyNotes are the titles of the runner's lines about the project, in the order of the chat.
func readyNotes(t *testing.T, r *routerfixture.Router, sessionID string) []string {
	t.Helper()
	var titles []string
	for _, e := range chat(t, r, sessionID) {
		var d struct{ Update struct{ Title string } }
		if strings.HasPrefix(e.EventKey, "notice:ready:") && json.Unmarshal(e.Data, &d) == nil {
			titles = append(titles, d.Update.Title)
		}
	}
	return titles
}

// loopbackOnly checks every listening TCP socket of the container. In /proc/net/tcp 0A is LISTEN, and an address is
// written in the order of the machine's bytes.
func loopbackOnly(t *testing.T, name, when string) {
	t.Helper()
	out := mustDocker(t, "exec", name, "awk", `$4 == "0A" {print $2}`, "/proc/net/tcp", "/proc/net/tcp6")
	sockets := strings.Fields(out)
	if len(sockets) < 3 {
		t.Errorf("%s: only %q listen", when, sockets)
	}
	for _, s := range sockets {
		if addr, _, _ := strings.Cut(s, ":"); addr != "0100007F" && addr != "00000000000000000000000001000000" {
			t.Errorf("%s: a program listens beyond loopback: %s", when, s)
		}
	}
}

func memory(t *testing.T, name string) string {
	t.Helper()
	return strings.TrimSpace(mustDocker(t, "stats", "--no-stream", "--format", "{{.MemUsage}}, {{.PIDs}} processes and threads", name))
}
