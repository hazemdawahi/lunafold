//go:build !windows

// Package story tells contracts/jobs.md with real programs: lunafold as the wrapper, the keeper, the tool server and the
// command line, the stand-in agent in the place of two different ones, and a small suite of 500 tests. Only the engine is not
// there yet. What it will do for the process of an agent, the test does here.
package story

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/acp"
)

// The project. Each program ends by itself once the file `here` is gone.
var project = map[string]string{
	"here":    "",
	"app.txt": "500\n",
	".env":    "DATABASE_PASSWORD=" + password + "\n",
	// Test 312 is right once app.txt says 200. The suite goes on after a failure, as most do. It waits at three places, so that
	// the agents and the tests take turns in the same order on a slow computer too.
	"suite.sh": `#!/bin/sh
echo started >> starts.log
. ./.env
echo "signed in with $DATABASE_PASSWORD, key [$ANTHROPIC_API_KEY]"
i=0 failed=0
while [ $i -lt 500 ]; do
	i=$((i + 1)) gate=here
	case $i in
	301) gate=claude-is-gone ;;
	312) gate=codex-waits ;;
	401) gate=app-is-fixed ;;
	esac
	[ $gate = here ] || echo $i > at
	while [ -e here ] && ! [ -e $gate ]; do sleep 0.05; done
	if [ $i = 312 ] && ! grep -q 200 app.txt; then
		echo "test 312 FAILED: expected 200, got $(cat app.txt) (app.txt:1)"
		failed=1
	else
		echo "test $i ok"
	fi
done
echo "500 tests, $failed failed"
exit $failed
`,
	"one.sh":   "#!/bin/sh\ngrep -q 200 app.txt && echo \"test $1 ok\"\n",
	"serve.sh": "#!/bin/sh\necho serving > serving\nwhile [ -e here ]; do sleep 0.05; done\n",
}

const (
	password = "marked-password-7461"
	key      = "sk-ant-api03-marked-key-0123456789abcdefghijklmnop"
)

// TestTheTestsOutliveTheirAgent: Claude starts 500 tests and its plan reaches its limit. Its process is killed, and the tests go
// on. Codex finds them by the tools, waits, reads the failure, fixes it and reads the end. The suite was started once.
func TestTheTestsOutliveTheirAgent(t *testing.T) {
	w := newWorld(t)

	claude := w.start("claude", "")
	words := claude.ask("fake:run timeout=300 ./suite.sh")[0]
	copied := regexp.MustCompile(`written to: (\S+\.output)\. `).FindStringSubmatch(words)
	if copied == nil {
		t.Fatalf("the tests that took longer than Claude waits: %q", words)
	}
	// It reads along in that file, until its plan reaches its limit.
	along, err := claude.prompt("fake:run while [ -e here ] && ! grep 'test 300 ok' "+copied[1]+"; do sleep 0.05; done", "fake:limit")
	var limit *contract.ACPError
	if !errors.As(err, &limit) || !strings.Contains(string(limit.Data), "rate_limit") {
		t.Fatalf("Claude's reply ends with %v", err)
	}
	if !slices.Equal(along, []string{"completed: test 300 ok"}) {
		t.Errorf("Claude reads along: %q", along)
	}
	claude.kill()
	w.touch("claude-is-gone")
	w.eventually("the tests go on with no agent there", func() bool { return w.read("at") == "312" })
	suite := w.job("./suite.sh")
	w.eventually("nobody follows them any more", func() bool { return !w.look(suite).Followed })

	// Claude is started again, and its model does what models do. Then it is closed, and asks each of its commands to end, as
	// Claude Code does. Its server runs on too.
	claude = w.start("claude", claude.session)
	got := claude.ask("fake:run ./suite.sh", "fake:mcp jobs_list {}", "fake:run bg ./serve.sh",
		"fake:run while [ -e here ] && ! [ -e serving ]; do sleep 0.05; done")
	if want := "failed: Exit code 75\n[Lunafold: not started. The same command has been running here since "; !strings.HasPrefix(got[0], want) || !strings.Contains(got[0], suite) {
		t.Errorf("the same command again: %q", got[0])
	}
	if !strings.Contains(got[1], suite+": running since ") {
		t.Errorf("Claude's own list: %q", got[1])
	}
	claude.leave()
	serve := w.job("./serve.sh")
	if w.look(serve).Followed {
		t.Error("somebody still follows Claude's server")
	}

	codex := w.start("codex", claude.session)
	list := codex.ask("fake:mcp jobs_list {}")[0]
	for _, id := range []string{suite, serve} {
		if !strings.Contains(list, id+": running since ") {
			t.Errorf("%s is not in %q", id, list)
		}
	}
	waited := make(chan []string, 1)
	go func() { waited <- codex.ask("fake:mcp jobs_wait {}") }()
	w.eventually("Codex waits", func() bool { return codex.called("mcp__lunafold__jobs_wait") })
	w.touch("codex-waits")
	failure := (<-waited)[0]
	for _, want := range []string{suite + ": running since ", "first failure in line 313", "test 312 FAILED: expected 200, got 500 (app.txt:1)"} {
		if !strings.Contains(failure, want) {
			t.Errorf("the wait came back without %q: %q", want, failure)
		}
	}
	if one := codex.ask("fake:write app.txt 200", "fake:run ./one.sh 312")[1]; one != "completed: test 312 ok" {
		t.Errorf("the one test again: %q", one)
	}

	// The suite ends while Codex does something else, so the next wait has nothing to wait for.
	w.touch("app-is-fixed")
	w.eventually("the suite ends", func() bool { return w.look(suite).State == contract.JobEnded })
	end := codex.ask("fake:mcp jobs_wait {}")[0]
	for _, want := range []string{suite + ": ended at ", "exit code 1", "500 tests, 1 failed"} {
		if !strings.Contains(end, want) {
			t.Errorf("the end came without %q: %q", want, end)
		}
	}
	rest := codex.ask(`fake:mcp jobs_read {"id": "`+suite+`"}`, `fake:mcp jobs_read {"id": "`+suite+`", "find": "FAILED"}`,
		`fake:mcp jobs_stop {"id": "`+serve+`"}`)
	if !strings.Contains(rest[0], "signed in with ") || !strings.Contains(rest[0], ", key []") || !strings.Contains(rest[1], "test 312 FAILED") ||
		strings.Contains(rest[1], "test 311 ok") {
		t.Errorf("reading it again: %q\nonly the failure: %q", rest[0], rest[1])
	}
	if all := strings.Join(append(rest, list, failure, end), "\n"); strings.Contains(all, password) || strings.Contains(all, key) {
		t.Errorf("Codex reads a secret: %q", all)
	}
	codex.leave()

	if s := w.look(serve); s.State != contract.JobStopped || s.End.StoppedBy != contract.JobStopperAgent {
		t.Errorf("the server after jobs_stop: %s, %+v", s.State, s.End)
	}
	if s := w.look(suite); s.SeenBy(claude.session).End || !s.SeenBy(codex.session).End {
		t.Errorf("who has read the end: %+v", s.Seen)
	}
	// The owner reads it by its id: that needs no hub.
	owner := w.call("lunafold", "jobs", "read", suite)
	if !strings.HasPrefix(owner, suite+": ended at ") || !strings.Contains(owner, "exit code 1") || !strings.Contains(owner, "500 tests, 1 failed") {
		t.Errorf("lunafold jobs read says %q", owner)
	}
	if left, err := jobs.Unended(w.jobs); err != nil || len(left) > 0 {
		t.Errorf("still running: %v, %v", left, err)
	}
	if got := w.read("starts.log"); got != "started" {
		t.Errorf("the suite was started more than once: %q", got)
	}
}

// ---------------------------------------------------------------------------------------------
// A computer
// ---------------------------------------------------------------------------------------------

type world struct {
	t                   *testing.T
	home, project, jobs string
	programs            string // the folder with lunafold, lunafold-sh and fake-acp-agent
}

func newWorld(t *testing.T) *world {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, home: home, project: filepath.Join(home, "dev", "shop"), jobs: filepath.Join(home, ".lunafold", "jobs"),
		programs: filepath.Join(home, "programs")}
	for _, dir := range []string{filepath.Join(w.project, ".git"), w.programs, filepath.Join(home, "secrets")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range project {
		if err := os.WriteFile(filepath.Join(w.project, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"lunafold", "fake-acp-agent"} {
		to := filepath.Join(w.programs, name)
		if made := os.Getenv("LUNAFOLD_E2E_BIN_DIR"); made != "" { // as for the end to end tests: where there is no Go
			err = os.Symlink(filepath.Join(made, name), to)
		} else if out, berr := exec.Command("go", "build", "-o", to, "github.com/hazemdawahi/lunafold/app/cmd/"+name).CombinedOutput(); berr != nil {
			t.Fatalf("go build %s: %v\n%s", name, berr, out)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("lunafold", filepath.Join(w.programs, contract.JobShellName)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // also after a failure: nothing outlives the test
		_ = os.Remove(filepath.Join(w.project, "here"))
		w.call(contract.JobShellName, "__stop", w.jobs, string(contract.JobStopperMachine), "1000")
	})
	return w
}

func (w *world) touch(name string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.project, name), nil, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(w.project, name))
	return strings.TrimSpace(string(b))
}

func (w *world) eventually(what string, ok func() bool) {
	w.t.Helper()
	for range 1200 {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	w.t.Fatalf("not within a minute: %s", what)
}

// job is the id of the one job with a command.
func (w *world) job(command string) string {
	w.t.Helper()
	ids, err := jobs.All(w.jobs)
	ids = slices.DeleteFunc(ids, func(id string) bool { return w.look(id).Command != command })
	if err != nil || len(ids) != 1 {
		w.t.Fatalf("the jobs of %s: %v, %v", command, ids, err)
	}
	return ids[0]
}

// look is a job as its folder shows it, empty for one that is gone, as a short one is after its end.
func (w *world) look(id string) (j contract.Job) {
	f, err := jobs.Open(w.jobs, id)
	if err == nil {
		defer f.Close()
		j, _ = f.Look()
	}
	return j
}

// env is for a lunafold that never opens the Keychain, whatever a command of it does.
func (w *world) env() map[string]string {
	return map[string]string{"HOME": w.home, "LUNAFOLD_TEST_HOOKS": "1", "LUNAFOLD_TEST_SECRETS_DIR": filepath.Join(w.home, "secrets")}
}

// call runs one of the programs, as a person does in a terminal, and returns what it says.
func (w *world) call(program string, args ...string) string {
	w.t.Helper()
	cmd := exec.Command(filepath.Join(w.programs, program), args...)
	cmd.Env, cmd.Dir = []string{"PATH=" + os.Getenv("PATH")}, w.home
	for k, v := range w.env() {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Errorf("%s %s: %v\n%s", program, strings.Join(args, " "), err, out)
	}
	return string(out)
}

// ---------------------------------------------------------------------------------------------
// The process of an agent, and what the engine does for it
// ---------------------------------------------------------------------------------------------

// agent is one process of an agent with its run (jobs.md §2.2).
type agent struct {
	w       *world
	cmd     *exec.Cmd
	client  *acp.Client
	run     *jobs.Run
	session string

	mu      sync.Mutex
	open    map[string]bool // its tool calls that run
	calls   []string        // the names of all of them
	results []string        // what those of this reply gave back
	ended   bool
}

// start starts an agent for a conversation, "" for a new one. Claude goes on with its own session and has its commands kept
// (agents.md §2.4). Every other agent gets a session of its own, and the tools.
func (w *world) start(kind, conversation string) *agent {
	w.t.Helper()
	a := &agent{w: w, open: map[string]bool{}}
	var err error
	a.run, err = jobs.NewRun(filepath.Join(w.home, ".lunafold", "runs"), false, contract.JobRunRecord{
		RunID: contract.NewID(contract.IDPrefixRun, time.Now()), Agent: kind, Jobs: w.jobs, Cwd: w.project, Space: filepath.Dir(w.project),
		LimitMs: contract.AgentCommandMaxMs - 10000, StartedAt: time.Now().UnixMilli()})
	if err != nil {
		w.t.Fatal(err)
	}
	server := map[string]any{"type": "stdio", "command": filepath.Join(w.programs, "lunafold"), "args": []string{"mcp", "--not-kept"}, "alwaysLoad": true}
	settings := map[string]string{}
	if kind == "claude" {
		server["args"] = []string{"mcp"}
		settings = map[string]string{"CLAUDE_CODE_SHELL_PREFIX": filepath.Join(w.programs, contract.JobShellName), contract.JobRunEnv: a.run.File(), contract.JobEnv: ""}
	}
	env := w.env()
	env[contract.JobRunEnv] = a.run.File()
	server["env"] = env
	meta, err := json.Marshal(map[string]any{"claudeCode": map[string]any{"options": map[string]any{
		"mcpServers": map[string]any{"lunafold": server}, "settings": map[string]any{"env": settings}}}})
	if err != nil {
		w.t.Fatal(err)
	}

	a.cmd = exec.Command(filepath.Join(w.programs, "fake-acp-agent"))
	a.cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + w.home, "CLAUDE_CONFIG_DIR=" + filepath.Join(w.home, ".claude"),
		"CLAUDE_CODE_TMPDIR=" + filepath.Join(w.home, "tmp"), "ANTHROPIC_API_KEY=" + key}
	a.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	a.cmd.Stderr = os.Stderr
	in, err := a.cmd.StdinPipe()
	if err != nil {
		w.t.Fatal(err)
	}
	out, err := a.cmd.StdoutPipe()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := a.cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() {
		if !a.ended {
			a.kill()
		}
	})
	a.client = acp.New(in, out, a, nil, acp.WithSessionMeta(meta))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := a.client.Initialize(ctx, contract.NewAcpInitializeParams("0")); err != nil {
		w.t.Fatal(err)
	}
	if a.session = conversation; kind == "claude" && conversation != "" {
		_, err = a.client.ResumeSession(ctx, a.session, w.project)
	} else {
		a.session, _, err = a.client.NewSession(ctx, w.project)
	}
	if conversation == "" {
		conversation = a.session
	}
	if err = errors.Join(err, a.run.SetSession(a.session, conversation)); err != nil {
		w.t.Fatal(err)
	}
	return a
}

// prompt sends a prompt and returns what the tool calls of its reply gave back.
func (a *agent) prompt(lines ...string) ([]string, error) {
	a.say(contract.JobWordReply)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, err := a.client.Prompt(ctx, a.session, []contract.AcpContentBlock{contract.TextBlock(strings.Join(lines, "\n"))})
	a.say(contract.JobWordRest)
	a.mu.Lock()
	defer a.mu.Unlock()
	results := a.results
	a.results = nil
	return results, err
}

// ask is prompt with one tool call in each line.
func (a *agent) ask(lines ...string) []string {
	results, err := a.prompt(lines...)
	if err != nil || len(results) != len(lines) {
		a.w.t.Errorf("%q: %q, %v", lines, results, err)
	}
	return append(results, make([]string, len(lines))...)
}

func (a *agent) say(w contract.JobWord) {
	if err := a.run.Say(w); err != nil {
		a.w.t.Error(err)
	}
}

func (a *agent) called(tool string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Contains(a.calls, tool)
}

var behind = regexp.MustCompile(`"backgroundTaskId":"([^"]+)"`)

// SessionUpdate keeps the run's word and its commands behind, from what the agent says of its tool calls.
func (a *agent) SessionUpdate(_ string, update contract.AcpSessionUpdate) {
	var u struct {
		SessionUpdate, ToolCallID, Title, Status string
		Content                                  []struct{ Content struct{ Text string } }
	}
	_ = json.Unmarshal(update, &u) // the content of a message has another form
	a.mu.Lock()
	defer a.mu.Unlock()
	switch u.SessionUpdate {
	case "tool_call":
		a.open[u.ToolCallID], a.calls = true, append(a.calls, u.Title)
	case "tool_call_update":
		if id := behind.FindSubmatch(update); id != nil {
			if err := a.run.PutBehind(string(id[1])); err != nil {
				a.w.t.Error(err)
			}
		}
		if u.Status != "" {
			delete(a.open, u.ToolCallID)
			a.results = append(a.results, u.Status+": "+u.Content[0].Content.Text)
		}
	default:
		return
	}
	if len(a.open) > 0 {
		a.say(contract.JobWordTool)
	} else {
		a.say(contract.JobWordReply)
	}
}

func (a *agent) RequestPermission(context.Context, string, contract.AcpToolCallUpdate, []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error) {
	return nil, context.Canceled
}

func (a *agent) CreateElicitation(context.Context, json.RawMessage) (contract.AcpCreateElicitationResponse, error) {
	return nil, context.Canceled
}

// leave closes the agent, as at the end of its time on this computer.
func (a *agent) leave() {
	a.say(contract.JobWordLeave)
	_ = a.client.Close()
	a.gone()
}

// kill is a crash: no command gets a signal.
func (a *agent) kill() {
	if err := syscall.Kill(-a.cmd.Process.Pid, syscall.SIGKILL); err != nil {
		a.w.t.Error(err)
	}
	a.gone()
}

func (a *agent) gone() {
	<-a.client.Done()
	_ = a.cmd.Wait()
	a.ended = true
	a.say(contract.JobWordLeave)
	if err := a.run.Close(); err != nil {
		a.w.t.Error(err)
	}
}
