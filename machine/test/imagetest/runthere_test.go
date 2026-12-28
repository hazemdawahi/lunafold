package imagetest

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/machine/test/routerfixture"
)

// A project with one small package and its lock file.
const (
	startedProject = `[project]
name = "started"
version = "0.1.0"
requires-python = ">=3.13"
dependencies = ["iniconfig==2.1.0"]
`
	startedLock = `version = 1
revision = 3
requires-python = ">=3.13"

[[package]]
name = "iniconfig"
version = "2.1.0"
source = { registry = "https://pypi.org/simple" }
sdist = { url = "https://files.pythonhosted.org/packages/f2/97/ebf4da567aa6827c909642694d71c9fcf53e5b504f2d96afea02718862f3/iniconfig-2.1.0.tar.gz", hash = "sha256:3abbd2e30b36733fee78f9c7f7308f2d0050e88f0087fd25c2645f63c773e1c7", size = 4793, upload-time = "2025-03-19T20:09:59.721Z" }
wheels = [
    { url = "https://files.pythonhosted.org/packages/2c/e1/e6716421ea10d38022b952c159d5161ca1193197fb744506875fbb87ea7b/iniconfig-2.1.0-py3-none-any.whl", hash = "sha256:9deba5723312380e77435581c6bf4935c94cbfab9b1ed33ef8d238ea168eb760", size = 6050, upload-time = "2025-03-19T20:10:01.071Z" },
]

[[package]]
name = "started"
version = "0.1.0"
source = { virtual = "." }
dependencies = [
    { name = "iniconfig" },
]

[package.metadata]
requires-dist = [{ name = "iniconfig", specifier = "==2.1.0" }]
`
	// startedScript tells what it has and what it can read, makes a big file, and waits for /tmp/<job>.end.
	startedScript = `echo began >> /tmp/$1.began
echo "user $(id -un)"
echo "path ${PATH%%:*}"
echo "package $(python -c 'import iniconfig; print(iniconfig.__file__)' 2>&1 | tail -1)"
git init -q /tmp/$1.git && git -C /tmp/$1.git commit -q --allow-empty -m one && git -C /tmp/$1.git log -1 --format='git %an <%ae> %cn <%ce>'
for f in /data/state/starts/$1.json /data/state/device-token; do cat $f > /dev/null 2>&1 && echo "it can read $f"; done
mkdir -p results && head -c 60000000 /dev/zero > results/big.bin
echo ready
while [ ! -e /tmp/$1.end ]; do sleep 0.2; done
echo over
`
)

// startServer is the server of this test, and the computer that asks it.
type startServer struct {
	name, id, token string
	router          *routerfixture.Router
	http            *http.Client
	ready           int // how many runners have been ready
}

// A computer starts a command on a server (jobs.md §13): the project gets ready first, the command runs as an agent's program
// does, and the end of the runner neither loses it nor starts it again.
func TestAComputerStartsACommandOnAServer(t *testing.T) {
	r := testRouter(t)
	withPackages := os.Getenv("LUNAFOLD_TEST_READY_PROJECTS") == "1" // Python and the package come from the public registries
	s := &startServer{router: r, http: startClient(t, r)}
	var computer struct{ Token string }
	if err := r.Call("computer", nil, &computer); err != nil {
		t.Fatal(err)
	}
	s.token = computer.Token
	// What git ignores in results goes from device to device. Another file of that size is an ordinary one, which the hub carries (data.md §2.1).
	files := map[string]string{"started/check.sh": startedScript, "started/.gitignore": "results/\n"}
	if withPackages {
		files["started/pyproject.toml"], files["started/uv.lock"] = startedProject, startedLock
	}
	for path, text := range files {
		if err := r.Call("putFile", map[string]any{"path": path, "text": text}, nil); err != nil {
			t.Fatal(err)
		}
	}
	// As on a real server Docker starts it again: only a job that runs keeps a container whose runner was killed.
	s.name = startRunner(t, runOpts{router: true, dockerArgs: []string{"--restart", "unless-stopped"}, env: map[string]string{"LUNAFOLD_PROVIDER": "own", "LUNAFOLD_TEST_DATA_QUIET_MS": "500"}})
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := docker("logs", "--tail", "60", s.name)
			t.Logf("the container's log:\n%s", logs)
		}
	})
	s.isReady(t)
	poll(t, "the server to take a start", 60*time.Second, func() (bool, error) { // a test before this one can have had the same server
		for _, d := range startDevices(t, r) {
			if d.Kind == "machine" && d.Presence == "online" && slices.Contains(d.Capabilities, "job_start") {
				s.id = d.DeviceID
			}
		}
		return s.id != "", nil
	})

	const job, mark = "job_01k00000000000000000000001", "a-word-of-the-command"
	command := "sh check.sh " + job + " " + mark
	if got := s.put(t, job, command); got.State != "waits" && got.State != "runs" {
		t.Fatalf("the server's answer: %+v", got)
	}
	if withPackages {
		// The runner is killed while uv works, and the start goes on from its note.
		s.sh(t, "0", `for i in $(seq 1200); do pgrep -x uv > /dev/null && exec pkill -KILL -f "runner work$"; sleep 0.05; done; echo "uv never ran" >&2; exit 1`)
		s.isReady(t)
	}
	s.says(t, job, "ready", 5*time.Minute)

	out := s.out(t, job)
	for _, want := range []string{"user luna", "git Ada Example <ada@example.com> Ada Example <ada@example.com>"} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("the command does not say %q:\n%s", want, out)
		}
	}
	if withPackages {
		_, path, _ := strings.Cut(out, "\npath ")
		path, _, _ = strings.Cut(path, "\n")
		if !strings.HasSuffix(path, "/started/.venv/bin") || !strings.Contains(out, "\npackage "+strings.TrimSuffix(path, "bin")+"lib/") {
			t.Errorf("the project's packages are not the first on the PATH:\n%s", out)
		}
	}
	if strings.Contains(out, "it can read") {
		t.Errorf("the command read what is not for it:\n%s", out)
	}
	for _, file := range []string{"/data/state/starts/" + job + ".json", "/data/state/device-token"} {
		s.sh(t, "0", "test -s "+file) // it is there
		if _, err := docker("exec", "-u", "1000:1000", s.name, "cat", file); err == nil {
			t.Errorf("the agents' user can read %s", file)
		}
	}

	mustDocker(t, "exec", s.name, "pkill", "-KILL", "-f", "runner work$")
	s.isReady(t)
	if got := s.put(t, job, command); got.State != "runs" || got.JobID != job {
		t.Errorf("the same start again: %+v", got)
	}
	s.once(t, job)
	if t.Failed() {
		return
	}

	s.sh(t, "0", "touch /tmp/"+job+".end")
	s.says(t, job, "over", 30*time.Second)
	poll(t, "the results to leave the server", 2*time.Minute, func() (bool, error) { return s.note(t, job).EndSeq > 0, nil })
	if n := s.sh(t, "0", "wc -l < /tmp/"+job+".began"); n != "1" {
		t.Errorf("the command began %s times", n)
	}
	if n := s.note(t, job); n.Command != "" || n.State != "started" {
		t.Errorf("the note at the end: %+v", n)
	}
	s.nowhere(t, mark)
}

// once: while the job runs, each list that the hub has of this server names it once.
func (s *startServer) once(t *testing.T, job string) {
	t.Helper()
	var last string
	defer logLast(t, &last)
	poll(t, "each list to name the job once", 90*time.Second, func() (bool, error) {
		var st struct {
			Jobs []struct {
				JobID, Waits string
				EndedAt      *int64
			}
		}
		if err := s.router.Call("status", nil, &st); err != nil {
			return false, err
		}
		jobs := 0
		for _, j := range st.Jobs {
			if j.JobID == job && j.Waits == "" && j.EndedAt == nil {
				jobs++
			}
		}
		var m struct {
			DeviceID string
			Power    struct {
				Programs []struct{ Name string }
			}
		}
		if err := s.router.Call("machine", nil, &m); err != nil {
			return false, err
		}
		if m.DeviceID != s.id {
			return false, fmt.Errorf("the card is of %s and not of %s", m.DeviceID, s.id)
		}
		var view struct {
			Lines []struct {
				Path string
				On   []string
			}
		}
		s.ask(t, http.MethodGet, "/v1/data?spaceId="+s.router.SpaceID, nil, &view)
		var data []string
		for _, l := range view.Lines {
			data = append(data, l.Path+" "+strings.Join(l.On, " "))
		}
		busy := s.busy(t)
		last = fmt.Sprintf("status %d, programs %+v, data %q, busy %q", jobs, m.Power.Programs, data, busy)
		return jobs == 1 && len(m.Power.Programs) == 1 && slices.Equal(data, []string{"started/results/big.bin " + s.id}) && slices.Equal(busy, []string{"started"}), nil
	})
}

// busy are the folders of this server's last data.report (data-moves.md §3.4), which the hub shows nobody: its own table has them.
func (s *startServer) busy(t *testing.T) (roots []string) {
	t.Helper()
	const read = `const { DatabaseSync } = require("node:sqlite"), { globSync } = require("node:fs");
for (const f of globSync(process.argv[1] + "/**/*.sqlite")) {
  const db = new DatabaseSync(f, { readOnly: true });
  if (db.prepare("SELECT 1 FROM sqlite_master WHERE name = 'data_device'").get()) for (const r of db.prepare("SELECT data FROM data_device WHERE device = ?").all(process.argv[2])) console.log(r.data);
}`
	var out, bad bytes.Buffer
	cmd := exec.Command("node", "-e", read, s.router.Dir, s.id)
	cmd.Stdout, cmd.Stderr = &out, &bad
	if err := cmd.Run(); err != nil {
		t.Fatalf("the hub's table: %v\n%s", err, bad.String())
	}
	if out.Len() == 0 {
		return nil
	}
	var report struct {
		Busy []struct{ Root string }
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("the hub's table: %v\n%s", err, out.String())
	}
	for _, b := range report.Busy {
		roots = append(roots, b.Root)
	}
	return roots
}

// nowhere: neither the server's log nor a file of the hub has a word of the command.
func (s *startServer) nowhere(t *testing.T, word string) {
	t.Helper()
	if logs := mustDocker(t, "logs", s.name); strings.Contains(logs, word) {
		t.Error("the server's log has the command")
	}
	err := filepath.WalkDir(s.router.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil // a file of the running hub that went meanwhile
		}
		if b, err := os.ReadFile(path); err == nil && bytes.Contains(b, []byte(word)) {
			t.Errorf("the hub has the command in %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func logLast(t *testing.T, last *string) {
	if t.Failed() {
		t.Logf("at the last look: %s", *last)
	}
}

type startDevice struct {
	DeviceID     string   `json:"deviceId"`
	Kind         string   `json:"kind"`
	Presence     string   `json:"presence"`
	Capabilities []string `json:"capabilities"`
}

func startDevices(t *testing.T, r *routerfixture.Router) (all []startDevice) {
	t.Helper()
	if err := r.Call("devices", nil, &all); err != nil {
		t.Fatal(err)
	}
	return all
}

func startClient(t *testing.T, r *routerfixture.Router) *http.Client {
	t.Helper()
	pem, err := os.ReadFile(r.CAFile)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pem)
	return &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
}

// ask sends a request with the computer's token.
func (s *startServer) ask(t *testing.T, method, path string, body, result any) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(method, s.router.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	res, err := s.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("%s %s: %s %v\n%s", method, path, res.Status, err, got)
	}
	if err := json.Unmarshal(got, result); err != nil {
		t.Fatalf("%s %s: %v\n%s", method, path, err, got)
	}
}

type startAnswer struct {
	State, Why, JobID, Waits string
}

// put asks for the start as a computer does whose git has the name of Ada Example in this folder.
func (s *startServer) put(t *testing.T, job, command string) (a startAnswer) {
	t.Helper()
	st, seq := status(t, s.router), int64(0)
	for _, n := range st.Sync.Namespaces {
		if n.Namespace == s.router.SpaceID {
			seq = n.HeadSeq
		}
	}
	if seq == 0 {
		t.Fatalf("the hub has no commit of the space: %+v", st)
	}
	s.ask(t, http.MethodPut, "/v1/devices/"+s.id+"/jobs/"+job, map[string]any{"spaceId": s.router.SpaceID, "cwd": "started", "command": command, "seq": seq,
		"agent": "image test", "git": map[string]string{"name": "Ada Example", "email": "ada@example.com"}}, &a)
	return a
}

type startNote struct {
	State, Command, Text string
	EndSeq               int64
}

func (s *startServer) note(t *testing.T, job string) (n startNote) {
	t.Helper()
	if err := json.Unmarshal([]byte(s.sh(t, "0", "cat /data/state/starts/"+job+".json")), &n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (s *startServer) sh(t *testing.T, user, script string) string {
	t.Helper()
	return strings.TrimSpace(mustDocker(t, "exec", "-u", user, s.name, "sh", "-c", script))
}

func (s *startServer) out(t *testing.T, job string) string {
	t.Helper()
	return s.sh(t, "1000:1000", "cat /data/jobs/luna/"+job+"/out.log 2>/dev/null || true") + "\n"
}

// says waits for a line of the job's output.
func (s *startServer) says(t *testing.T, job, line string, timeout time.Duration) {
	t.Helper()
	var last string
	defer logLast(t, &last)
	poll(t, "the command to say "+line, timeout, func() (bool, error) {
		out, n := s.out(t, job), s.note(t, job)
		last = fmt.Sprintf("%+v\n%s", n, out)
		if n.State == "ended" {
			return false, fmt.Errorf("it ended: %s", last)
		}
		return strings.Contains("\n"+out, "\n"+line+"\n"), nil
	})
}

// isReady waits for the next runner to be ready.
func (s *startServer) isReady(t *testing.T) {
	t.Helper()
	s.ready++
	poll(t, fmt.Sprintf("runner %d to be ready", s.ready), 90*time.Second, func() (bool, error) {
		out, err := docker("logs", s.name)
		return strings.Count(out, `"msg":"`+logReady+`"`) >= s.ready, err
	})
}
