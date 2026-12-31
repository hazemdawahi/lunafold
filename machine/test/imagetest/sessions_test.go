package imagetest

import (
	"crypto/sha256"
	"fmt"
	"hash/crc32"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/machine/test/routerfixture"
)

// sessionsOn: with LUNAFOLD_TEST_SESSIONS=on the package tests servers that run sessions of our own (config.md §3): their
// agent, its software and its sign-in. Without it every server, computer and hub is as people get it, and what a session
// does in the other position a job does here. The hub follows the same variable (routerfixture).
var sessionsOn = os.Getenv(routerfixture.SessionsVariable) == "on"

// bigFilesOn: with LUNAFOLD_TEST_BIG_FILES=on the separate way for very large files is awake, which people do not get (config.md §3).
var bigFilesOn = os.Getenv(routerfixture.BigFilesVariable) == "on"

// allAwake: what else sleeps in this version (contracts/launch.md) is awake, together with the sessions, or alone with the
// value awake. The hub follows the same variable.
var allAwake = sessionsOn || os.Getenv(routerfixture.SessionsVariable) == "awake"

// sessionsEnv is what each program of Lunafold gets of all three.
func sessionsEnv() []string {
	var env []string
	if sessionsOn {
		env = append(env, "LUNAFOLD_SESSIONS=on")
	}
	if bigFilesOn {
		env = append(env, "LUNAFOLD_BIG_FILES=on")
	}
	if allAwake {
		env = append(env, "LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_AWAKE=all")
	}
	return env
}

// needAwake is for a test that is only about what sleeps in this version. It runs every night (D-1394).
func needAwake(t *testing.T) {
	t.Helper()
	if !allAwake {
		t.Skip("about what sleeps in this version; " + routerfixture.SessionsVariable + "=on or awake runs this test")
	}
}

func needSessions(t *testing.T) {
	t.Helper()
	if !sessionsOn {
		t.Skip("about sessions of our own; " + routerfixture.SessionsVariable + "=on runs this test")
	}
}

// writes has a server write a file into the linked folder, and waits until the hub has it: a session of our own, whose id
// it returns, or a job.
func writes(t *testing.T, r *routerfixture.Router, path, text string) (session string) {
	t.Helper()
	if sessionsOn {
		session = startSession(t, r, "fake:write "+path+" "+text+"\nfake:echo done")
		waitTurnDone(t, r, session)
	} else {
		runs(t, r, writing(path, text))
	}
	waitRouterFile(t, r, path)
	return session
}

// writing is the command that writes a file with text, which has no quote in it.
func writing(path, text string) string {
	return "mkdir -p \"$(dirname '" + path + "')\" && printf %s '" + text + "' > '" + path + "'"
}

// runs starts command on the hub's server as a computer of the owner does (jobs.md §13), in the linked folder itself, and
// returns the job's id once it ended well and the hub has what it wrote.
func runs(t *testing.T, r *routerfixture.Router, command string) string {
	t.Helper()
	return runsIn(t, r, "", command)
}

// runsIn is runs in this folder of the linked folder. A server has only the projects that ran there, and the first command in
// one brings it; one in the linked folder itself brings everything (contracts/server-projects.md §3).
func runsIn(t *testing.T, r *routerfixture.Router, folder, command string) string {
	t.Helper()
	id := beginsIn(t, r, folder, command)
	var last serverJob
	defer func() {
		if t.Failed() {
			t.Logf("the job at the last look: %+v", last)
		}
	}()
	poll(t, "the end of the job "+command, 2*time.Minute, func() (bool, error) {
		last = findJob(t, r, id)
		if last.Failed {
			return false, fmt.Errorf("it failed: %+v", last)
		}
		return last.EndSeq != nil, nil
	})
	return id
}

// begins is runs up to the server's word that the job is there.
func begins(t *testing.T, r *routerfixture.Router, command string) string {
	t.Helper()
	return beginsIn(t, r, "", command)
}

func beginsIn(t *testing.T, r *routerfixture.Router, folder, command string) string {
	t.Helper()
	s := asComputer(t, r)
	s.takes(t)
	id := fmt.Sprintf("job_01k%023d", 1000+containers.Add(1))
	if a := s.start(t, id, folder, command); a.State != "waits" && a.State != "runs" {
		t.Fatalf("the server's answer to the job %s: %+v", command, a)
	}
	return id
}

// talks puts a conversation with words, which have no quote in them, into the hub, as a computer does on which somebody
// typed them in Claude Code. A hub as people get it has to refuse them: conversations sleep there (contracts/launch.md §1).
// `seen` says that nothing was stored before (state.md §4.1): so a hub takes it only while it has no sessions of our own.
func talks(t *testing.T, r *routerfixture.Router, words string) {
	t.Helper()
	s := asComputer(t, r)
	id := fmt.Sprintf("5e550000-0000-4000-8000-%012d", containers.Add(1))
	text := `{"type":"user","sessionId":"` + id + `","message":{"role":"user","content":"` + words + "\"}}\n"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	req, err := http.NewRequest(http.MethodPut, r.URL+"/v1/blobs/"+sum, strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := s.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("the hub does not store the words of a conversation: %s", res.Status)
	}
	status, answer := s.answer(t, http.MethodPost, "/v1/ns/agt_claude/commit", map[string]any{
		"idempotencyKey": "image-test-" + id,
		"changes": []any{map[string]any{
			"op": "put", "path": "sessions/" + id + "/transcript.jsonl", "base": map[string]bool{"absent": true}, "kind": "file",
			"size": len(text), "chunks": []any{map[string]any{"sha256": sum, "size": len(text)}}, "crc32": fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte(text))),
			"contentId": fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "lf1\n%s %d\n", sum, len(text)))), "mtimeMs": time.Now().UnixMilli(),
		}},
		"seen":    map[string]int{id: 0},
		"options": map[string]bool{"autoParents": true},
	})
	if !allAwake {
		if status != http.StatusNotImplemented || !strings.Contains(string(answer), `"feature":"agent_state"`) {
			t.Errorf("a hub as people get it answers to a conversation: %d %s", status, answer)
		}
	} else if status != http.StatusOK {
		t.Fatalf("the hub does not store a conversation: %d %s", status, answer)
	}
}

// asComputer is a computer of the owner that asks the hub's server.
func asComputer(t *testing.T, r *routerfixture.Router) *startServer {
	t.Helper()
	var computer struct{ Token string }
	if err := r.Call("computer", nil, &computer); err != nil {
		t.Fatal(err)
	}
	return &startServer{router: r, http: startClient(t, r), token: computer.Token}
}

// takes waits until the hub's server takes a start. It can be the device of an earlier test: that server has the same name.
func (s *startServer) takes(t *testing.T) {
	t.Helper()
	poll(t, "the server to take a start", 90*time.Second, func() (bool, error) {
		var m machineView
		if err := s.router.Call("machine", nil, &m); err != nil {
			return false, err
		}
		s.id = m.DeviceID
		return m.State == "ready" && slices.ContainsFunc(startDevices(t, s.router), func(d startDevice) bool {
			return d.DeviceID == m.DeviceID && slices.Contains(d.Capabilities, "job_start")
		}), nil
	})
}

// serverJob is what these tests read of a job in GET /v1/status.
type serverJob struct {
	JobID, Name string
	Failed      bool
	StoppedBy   string
	EndedAt     *int64
	EndSeq      *int64
}

func findJob(t *testing.T, r *routerfixture.Router, id string) serverJob {
	t.Helper()
	var st struct{ Jobs []serverJob }
	if err := r.Call("status", nil, &st); err != nil {
		t.Fatal(err)
	}
	for _, j := range st.Jobs {
		if j.JobID == id {
			return j
		}
	}
	return serverJob{}
}

// start asks for the start as a computer does whose git has the name of Ada Example in this folder: signed by that computer, and the
// answer is the server's own (jobs.md §15).
func (s *startServer) start(t *testing.T, job, cwd, command string) (a startAnswer) {
	t.Helper()
	if err := s.router.Call("start", map[string]any{"job": job, "to": s.id, "cwd": cwd, "command": command, "seq": s.head(t),
		"agent": "image test", "git": map[string]string{"name": "Ada Example", "email": "ada@example.com"}}, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// head is the hub's last commit of the linked folder.
func (s *startServer) head(t *testing.T) int64 {
	t.Helper()
	for _, n := range status(t, s.router).Sync.Namespaces {
		if n.Namespace == s.router.SpaceID {
			return n.HeadSeq
		}
	}
	return 0
}

// agentCalls is where standIn notes who was called.
const agentCalls = "/tmp/lunafold-calls"

// standIn is a npm and a claude that write each call down and fail.
const standIn = "#!/bin/sh\necho \"${0##*/} $*\" >> " + agentCalls + "\nexit 1\n"

// noAgent looks for anything of an agent on a server that runs no sessions of our own (machine.md §1.10): a call of the
// stand-ins, software, a login or a conversation on its volumes, a program that runs, or a word about an install in its log.
// in runs a script as root in the server's container, and logs are what the container wrote.
func noAgent(t *testing.T, when string, in func(script string) string, logs string) {
	t.Helper()
	if out := in("head -c 12 $(command -v npm) $(command -v claude) | grep -c '^#!/bin/sh'"); out != "2" {
		t.Errorf("%s: the stand-ins for npm and claude are not first on PATH: %s", when, out)
	}
	if out := in("cat " + agentCalls + " 2> /dev/null || true"); out != "" {
		t.Errorf("%s: the server called\n%s", when, out)
	}
	if out := in("find /data/claude /data/acp /data/agents /data/agent-records /data/npm-global -mindepth 1; " +
		"find /home/luna/.claude /home/luna/.claude.json /home/luna/.codex /Users/*/.claude /Users/*/.claude.json /Users/*/.codex /usr/local/bin/claude ! -type d 2> /dev/null || true"); out != "" {
		t.Errorf("%s: of an agent there is\n%s", when, out)
	}
	if out := in("tr '\\0' '\\n' < /proc/1/environ | grep -e '^LUNAFOLD_ACP_AGENT_COMMAND=.' -e '^LUNAFOLD_SESSIONS=.' || true"); out != "" {
		t.Errorf("%s: the test itself keeps the server from fetching an agent: %s", when, out)
	}
	if out := in("ps -eo args= | grep -iE '[c]laude|[c]odex|[a]cp' || true"); out != "" {
		t.Errorf("%s: of an agent there runs\n%s", when, out)
	}
	for _, word := range []string{"tool_install_failed", "machine_setup_failed", "claude_version_skew", "registry.npmjs.org"} {
		if strings.Contains(logs, word) {
			t.Errorf("%s: the runner's log says %s:\n%s", when, word, lastLines(logs, 40))
		}
	}
}

// noAgent is noAgent for the server that the product's installer set up, whose image has the stand-ins (serverImageDockerfile).
func (w *serverWorld) noAgent(t *testing.T, when string) {
	t.Helper()
	noAgent(t, when, func(script string) string {
		cmd := exec.Command("docker", "exec", "-i", w.server, "docker", "exec", "-i", "lunafold-machine", "sh", "-s")
		cmd.Stdin = strings.NewReader(script)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Errorf("%s: %s: %v", when, script, err)
		}
		return strings.TrimSpace(string(out))
	}, w.mustConsole(t, w.server, "root", "docker logs lunafold-machine 2>&1"))
}
