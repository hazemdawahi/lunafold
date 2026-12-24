//go:build !windows

package codex

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/acp"
)

// The stand-ins of these tests are this test binary itself. TESTPROC_AS says what it plays: codex-acp, the Codex that this
// one starts, a command of Codex's, or somebody who holds Codex's locks. TESTPROC_DO are the faults it has.
func init() {
	switch os.Getenv("TESTPROC_AS") {
	case "":
		return
	case "codex-acp":
		testProcAcp()
	case "codex":
		testProcCodex()
	case "command":
		testProcCommand()
	case "spawner": // starts a command in a session of its own, or in the group TESTPROC_GROUP, says its number and stays
		cmd := testProcSelf("command")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if group, err := strconv.Atoi(os.Getenv("TESTPROC_GROUP")); err == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: group}
		}
		if err := cmd.Start(); err != nil {
			panic(err)
		}
		fmt.Println(cmd.Process.Pid)
		testProcCommand()
	case "holder":
		testProcHolder()
	case "opener":
		testProcOpener()
	}
	os.Exit(0)
}

const testProcSid = "01900000-0000-7000-8000-000000000001"

func testProcDoes(fault string) bool {
	return slices.Contains(strings.Fields(os.Getenv("TESTPROC_DO")), fault)
}

func testProcSelf(as string, env ...string) *exec.Cmd {
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(append(os.Environ(), "TESTPROC_AS="+as), env...)
	cmd.Stderr = os.Stderr
	return cmd
}

func testProcAppend(file, line string) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		panic(err)
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		panic(err)
	}
}

func testProcFile(home, sid string) string { return filepath.Join(home, "sessions", sid+".jsonl") }

// ---- Codex's locks, as codex-rs/rollout/src/writer_lock.rs takes them ----

func testProcFlock(name string, how int) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		panic(err)
	}
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		panic(err)
	}
	if err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func testProcFirst(home string) string {
	return filepath.Join(home, "thread-writer-locks", ".coordination.lock")
}

func testProcSecond(home, sid string) string {
	return filepath.Join(home, "thread-writer-locks", sid+".lock")
}

// testProcOpen opens a session: the first lock shared, for at most 30 s, and then the session's alone. nil: another has it.
func testProcOpen(home, sid string) *os.File {
	until := time.Now().Add(30 * time.Second)
	first, err := testProcFlock(testProcFirst(home), syscall.LOCK_SH)
	for ; err != nil; first, err = testProcFlock(testProcFirst(home), syscall.LOCK_SH) {
		if time.Now().After(until) {
			panic("timed out waiting for the first lock")
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer first.Close()
	f, err := testProcFlock(testProcSecond(home, sid), syscall.LOCK_EX)
	if err != nil {
		return nil
	}
	return f
}

// testProcLeave closes a session. Its lock file goes when the first lock can be had alone at once.
func testProcLeave(home, sid string, f *os.File) {
	first, err := testProcFlock(testProcFirst(home), syscall.LOCK_EX)
	f.Close()
	if err == nil {
		_ = os.Remove(testProcSecond(home, sid))
		first.Close()
	}
}

// testProcHolder takes what TESTPROC_DO names, says so, and keeps it until its input ends.
func testProcHolder() {
	home, sid := os.Getenv("TESTPROC_HOME"), testProcSid
	if testProcDoes("first") {
		f, err := testProcFlock(testProcFirst(home), syscall.LOCK_EX)
		if err != nil {
			panic(err)
		}
		defer f.Close()
	} else {
		f := testProcOpen(home, sid)
		if f == nil {
			panic("somebody has the session")
		}
		defer testProcLeave(home, sid, f)
	}
	fmt.Println("held")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// testProcOpener opens and closes the session at least 100 times and until its input ends, and says how often it could not.
func testProcOpener() {
	home, failed, times := os.Getenv("TESTPROC_HOME"), 0, 0
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(ended)
	}()
	fmt.Println("opening")
	for more := true; more; times++ {
		if f := testProcOpen(home, testProcSid); f == nil {
			failed++
		} else {
			time.Sleep(time.Millisecond)
			testProcLeave(home, testProcSid, f)
		}
		select {
		case <-ended:
			more = times < 100
		default:
		}
	}
	fmt.Printf("failed %d of %d\n", failed, times)
}

// ---- Codex ----

// testProcCodex has the session of TESTPROC_SID open until its input ends. Each line of that is written to the session's
// file, but "run", which starts a command in a session of its own.
func testProcCodex() {
	home, sid := os.Getenv("TESTPROC_HOME"), os.Getenv("TESTPROC_SID")
	lock := testProcOpen(home, sid)
	if lock == nil {
		fmt.Println("busy")
		return
	}
	fmt.Println("open")
	var commands []*exec.Cmd
	for in := bufio.NewScanner(os.Stdin); in.Scan(); fmt.Println("ok") {
		if in.Text() != "run" {
			testProcAppend(testProcFile(home, sid), in.Text())
			continue
		}
		cmd := testProcSelf("command")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			panic(err)
		}
		commands = append(commands, cmd)
		testProcAppend(filepath.Join(home, "commands"), strconv.Itoa(cmd.Process.Pid))
	}
	end := 100 * time.Millisecond // it needs a moment for its end, as the real one does
	if testProcDoes("ends-slowly") {
		end = 3 * time.Second
	}
	time.Sleep(end)
	testProcAppend(testProcFile(home, sid), `{"ending":true}`)
	for _, cmd := range commands {
		if testProcDoes("leaves-command") {
			break
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}
	testProcAppend(testProcFile(home, sid), `{"last":true}`)
	testProcLeave(home, sid, lock)
}

// testProcCommand runs until it is killed. With the fault "breeds" it starts others all the time.
func testProcCommand() {
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if testProcDoes("breeds") {
			cmd := exec.Command("/bin/sleep", "60")
			if cmd.Start() == nil {
				testProcAppend(filepath.Join(os.Getenv("TESTPROC_HOME"), "commands"), strconv.Itoa(cmd.Process.Pid))
			}
		}
	}
}

// ---- codex-acp ----

type testProcServer struct {
	home, sid string
	codex     *exec.Cmd
	codexIn   io.WriteCloser
	codexOut  *bufio.Scanner
	outMu     sync.Mutex
	cancel    chan struct{}
	messages  int
}

func testProcAcp() {
	home := cmp.Or(os.Getenv("CODEX_HOME"), filepath.Join(os.Getenv("HOME"), ".codex"))
	s := &testProcServer{home: home}
	fmt.Fprintln(os.Stderr, "codex-acp started")
	for in := bufio.NewReaderSize(os.Stdin, 1<<16); ; {
		if testProcDoes("reads-nothing") && s.sid != "" {
			time.Sleep(time.Minute)
		}
		line, err := in.ReadBytes('\n')
		if err != nil {
			break
		}
		s.take(line)
	}
	if s.codex != nil {
		_ = s.codexIn.Close()
		_ = s.codex.Wait()
	}
}

func (s *testProcServer) send(v any) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	raw, _ := contract.Marshal(v)
	_, _ = os.Stdout.Write(append(raw, '\n'))
}

func (s *testProcServer) answer(id json.RawMessage, result any) {
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *testProcServer) fail(id json.RawMessage, code int, details string) {
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": "Internal error", "data": map[string]string{"details": details}}})
}

func (s *testProcServer) update(update map[string]any) {
	s.send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": s.sid, "update": update}})
}

func (s *testProcServer) say(id, text string) {
	u := map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text}}
	if id != "" {
		u["messageId"] = id
	}
	s.update(u)
}

// tell sends Codex a line and waits until it is done.
func (s *testProcServer) tell(line string) {
	fmt.Fprintln(s.codexIn, line)
	s.codexOut.Scan()
}

// open starts Codex with the session; false: another one has it.
func (s *testProcServer) open(sid string) bool {
	s.sid = sid
	s.codex = testProcSelf("codex", "TESTPROC_HOME="+s.home, "TESTPROC_SID="+sid)
	s.codexIn, _ = s.codex.StdinPipe()
	out, _ := s.codex.StdoutPipe()
	if err := s.codex.Start(); err != nil {
		panic(err)
	}
	s.codexOut = bufio.NewScanner(out)
	return s.codexOut.Scan() && s.codexOut.Text() == "open"
}

func (s *testProcServer) take(line []byte) {
	testProcAppend(filepath.Join(s.home, "received"), string(bytes.TrimSpace(line)))
	var m struct {
		ID     json.RawMessage
		Method string
		Params struct {
			SessionID, ModeID, Title string
			Prompt                   []struct{ Type, Text string }
		}
	}
	if err := json.Unmarshal(line, &m); err != nil {
		panic(err)
	}
	modes := map[string]any{"currentModeId": "workspace-write", "availableModes": []any{}}
	switch m.Method {
	case "initialize":
		s.answer(m.ID, map[string]any{"protocolVersion": 1})
	case "session/new":
		s.open(testProcSid)
		s.answer(m.ID, map[string]any{"sessionId": testProcSid, "modes": modes})
	case "session/resume":
		switch {
		case testProcDoes("no-rollout"):
			s.fail(m.ID, -32603, "no rollout found for thread id "+m.Params.SessionID)
		case testProcDoes("no-thread"):
			s.fail(m.ID, -32603, "thread not found: "+m.Params.SessionID)
		case !s.open(m.Params.SessionID):
			s.fail(m.ID, -32600, "thread_active_writer")
		default:
			s.answer(m.ID, map[string]any{"modes": modes})
		}
	case "session/set_mode":
		if testProcDoes("no-mode") {
			s.fail(m.ID, -32602, "no such mode")
			return
		}
		s.answer(m.ID, map[string]any{})
	case "session/set_title":
		s.answer(m.ID, map[string]string{"title": m.Params.Title})
		s.update(map[string]any{"sessionUpdate": "session_info_update", "title": m.Params.Title})
	case "session/prompt":
		s.cancel = make(chan struct{})
		go s.prompt(m.ID, m.Params.Prompt[len(m.Params.Prompt)-1].Text, s.cancel)
	case "session/cancel":
		close(s.cancel)
	}
}

// prompt does what the lines of the prompt say, as the real codex-acp and Codex do it.
func (s *testProcServer) prompt(id json.RawMessage, text string, cancelled chan struct{}) {
	if text == "/status" || text == "/rename lemon" {
		if text == "/status" {
			s.say("", "all is well\n\n")
			s.say("", "and quiet")
		} else {
			s.update(map[string]any{"sessionUpdate": "session_info_update", "title": "lemon"})
		}
		s.answer(id, map[string]string{"stopReason": "end_turn"})
		return
	}
	s.tell(`{"began":true}`)
	stop := map[string]string{"stopReason": "end_turn"}
	for _, line := range strings.Split(text, "\n") {
		what, rest, _ := strings.Cut(line, " ")
		s.messages++
		message := fmt.Sprintf("msg_%d_%d", os.Getpid(), s.messages)
		switch what {
		case "say": // a message, whole
			s.say(message, rest[:len(rest)/2])
			s.say(message, rest[len(rest)/2:])
			if !testProcDoes("writes-late") {
				s.tell(`{"message":"` + message + `"}`)
			}
		case "begin": // a message that is never finished
			s.say(message, rest)
		case "wait": // for the owner's stop
			<-cancelled
			stop["stopReason"] = "cancelled"
		case "run": // a command that runs on after a stop
			s.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_1", "kind": "execute", "title": "sleep 60", "status": "in_progress",
				"content": []any{map[string]string{"type": "terminal", "terminalId": "call_1"}}})
			s.tell("run")
		case "ran": // a command that has ended
			s.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_2", "kind": "execute", "title": "ls", "status": "in_progress"})
			s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_2", "status": "completed"})
		case "print": // a command with much output
			s.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_3", "kind": "execute", "title": "make", "status": "in_progress"})
			n, _ := strconv.Atoi(rest)
			for i := range n {
				s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_3", "_meta": map[string]any{
					"terminal_output_delta": map[string]string{"data": fmt.Sprintf("line ü %d\n", i), "terminal_id": "call_3"}}})
			}
			s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_3", "status": "completed",
				"_meta": map[string]any{"terminal_exit": map[string]any{"exit_code": 0}}})
		case "send": // an update of the test's own
			var u map[string]any
			if err := json.Unmarshal([]byte(rest), &u); err != nil {
				panic(err)
			}
			s.update(u)
		case "fail":
			s.say("", "The model said no.\n\n")
			s.tell(`{"ended":true}`)
			s.fail(id, -32603, rest)
			return
		case "die": // codex-acp alone; Codex sees that its input ends
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
	}
	end := func() { s.tell(`{"ended":true}`) }
	switch {
	case testProcDoes("never-ends"):
	case testProcDoes("ends-late"):
		time.AfterFunc(300*time.Millisecond, end)
	default:
		end()
	}
	s.answer(id, stop)
}

// ---- the tests' side ----

// testProcDisk is what the adapter asks about the session files (proxyDisk), for the short form that the stand-in writes.
type testProcDisk struct {
	home string
	name string // of the session on this device
}

func (d testProcDisk) find(sid string) (chat, bool) {
	file := testProcFile(d.home, sid)
	_, err := os.Stat(file)
	return chat{ID: sid, Path: file, Name: d.name, Title: cmp.Or(d.name, "the first line"), Chain: strings.HasPrefix(sid, "c")}, err == nil
}

func (d testProcDisk) holds(sid, messageID string) bool {
	raw, _ := os.ReadFile(testProcFile(d.home, sid))
	return bytes.Contains(raw, []byte(`{"message":"`+messageID+`"}`))
}

func (d testProcDisk) ended(sid string) bool {
	raw, err := os.ReadFile(testProcFile(d.home, sid))
	return err == nil && bytes.LastIndex(raw, []byte(`{"began":true}`)) <= bytes.LastIndex(raw, []byte(`{"ended":true}`))
}

// testProcRig is an adapter on a computer of its own, whose codex-acp is the stand-in with the faults do.
type testProcRig struct {
	*testing.T
	a         *Adapter
	home, cwd string // CODEX_HOME, and the session's folder
	logs      string
}

func testProcNew(t *testing.T, do ...string) *testProcRig {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &testProcRig{T: t, home: filepath.Join(dir, ".codex"), cwd: filepath.Join(dir, "dev", "app"), logs: filepath.Join(dir, "logs")}
	for _, d := range []string{r.home, r.cwd} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argv, _ := json.Marshal([]string{self})
	env := []string{"PATH=" + os.Getenv("PATH"), "TESTPROC_AS=codex-acp", "TESTPROC_DO=" + strings.Join(do, " "), "TESTPROC_HOME=" + r.home,
		spawnTestCommand + "=" + string(argv)}
	r.a, err = New(Options{Role: contract.DeviceLaptop, Home: dir, Executable: self, Environ: func() []string { return env }})
	if err != nil {
		t.Fatal(err)
	}
	r.a.disk = testProcDisk{home: r.home}
	return r
}

// received are the requests and notifications that reached codex-acp, by their method and what else counts.
func (r *testProcRig) received() []string {
	raw, _ := os.ReadFile(filepath.Join(r.home, "received"))
	var out []string
	for line := range bytes.Lines(raw) {
		var m struct {
			Method string
			Params struct{ ModeID, Title string }
		}
		if err := json.Unmarshal(line, &m); err != nil {
			r.Fatal(err)
		}
		if m.Method != "" && m.Method != "initialize" {
			out = append(out, strings.TrimSpace(m.Method+" "+m.Params.ModeID+m.Params.Title))
		}
	}
	return out
}

// commands are the processes that the stand-in's Codex started.
func (r *testProcRig) commands() (all, alive []int) {
	raw, _ := os.ReadFile(filepath.Join(r.home, "commands"))
	list := treeList()
	for f := range strings.FieldsSeq(string(raw)) {
		pid, _ := strconv.Atoi(f)
		if all = append(all, pid); list[pid].began != 0 {
			alive = append(alive, pid)
		}
	}
	return all, alive
}

// eventually waits until ok holds.
func (r *testProcRig) eventually(what string, ok func() bool) {
	r.Helper()
	for until := time.Now().Add(20 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(until) {
			r.Fatalf("%s: not within 20 s", what)
		}
	}
}

// start runs as with TESTPROC_AS=as beside the adapter, and returns what it prints first and how to end it.
func (r *testProcRig) start(as string, do ...string) (cmd *exec.Cmd, in io.Closer, out *bufio.Scanner) {
	r.Helper()
	cmd = testProcSelf(as, "TESTPROC_HOME="+r.home, "TESTPROC_DO="+strings.Join(do, " "))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		r.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		r.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		r.Fatal(err)
	}
	r.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	return cmd, stdin, bufio.NewScanner(stdout)
}

// testProcRun is one codex-acp of the rig with the runner's own ACP client at it.
type testProcRun struct {
	*testProcRig
	contract.AgentProcess
	*acp.Client
	mu      sync.Mutex
	updates []map[string]any
	exited  chan struct{}
}

func (r *testProcRig) spawn() *testProcRun {
	r.Helper()
	p, err := r.a.Spawn(r.Context(), contract.SpawnOptions{Cwd: r.cwd, LogDir: r.logs})
	if err != nil {
		r.Fatal(err)
	}
	run := &testProcRun{testProcRig: r, AgentProcess: p, exited: make(chan struct{})}
	run.Client = acp.New(p.Stdin(), p.Stdout(), run, nil, acp.WithWriteTimeout(time.Minute))
	go func() {
		_ = p.Wait()
		close(run.exited)
	}()
	r.Cleanup(func() {
		_ = p.Kill()
		<-run.exited
	})
	return run
}

// begin starts the session in a new process and returns its run.
func (r *testProcRig) begin() *testProcRun {
	r.Helper()
	run := r.spawn()
	if _, _, err := run.NewSession(r.Context(), r.cwd); err != nil {
		r.Fatal(err)
	}
	return run
}

func (run *testProcRun) SessionUpdate(_ string, u contract.AcpSessionUpdate) {
	var m map[string]any
	_ = json.Unmarshal(u, &m)
	run.mu.Lock()
	run.updates = append(run.updates, m)
	run.mu.Unlock()
}

func (run *testProcRun) RequestPermission(context.Context, string, contract.AcpToolCallUpdate, []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error) {
	return contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"allow_once"}`), nil
}

func (run *testProcRun) CreateElicitation(context.Context, json.RawMessage) (contract.AcpCreateElicitationResponse, error) {
	return nil, context.Canceled
}

// seen are the updates of a kind so far.
func (run *testProcRun) seen(kind string) (out []map[string]any) {
	run.mu.Lock()
	defer run.mu.Unlock()
	for _, u := range run.updates {
		if u["sessionUpdate"] == kind {
			out = append(out, u)
		}
	}
	return out
}

func testProcText(update map[string]any) string {
	content, _ := update["content"].(map[string]any)
	text, _ := content["text"].(string)
	return text
}

// said is all text that reached the runner.
func (run *testProcRun) said() (text string) {
	for _, u := range run.seen("agent_message_chunk") {
		text += testProcText(u)
	}
	return text
}

// ask sends a prompt of these lines and returns how the reply ended.
func (run *testProcRun) ask(lines ...string) (string, error) {
	return run.Prompt(run.Context(), testProcSid, []contract.AcpContentBlock{contract.AcpContentBlock(contract.TextBlock(strings.Join(lines, "\n")))})
}

func (run *testProcRun) mustAsk(want string, lines ...string) {
	run.Helper()
	if stop, err := run.ask(lines...); err != nil || stop != want {
		run.Fatalf("%q: %q %v, want %q", lines, stop, err, want)
	}
}

// askAndStop sends a prompt and stops the reply once a part of it was seen.
func (run *testProcRun) askAndStop(when func() bool, lines ...string) {
	run.Helper()
	type end struct {
		stop string
		err  error
	}
	ended := make(chan end, 1)
	go func() {
		stop, err := run.ask(lines...)
		ended <- end{stop, err}
	}()
	run.eventually("the reply", when)
	if err := run.Cancel(testProcSid); err != nil {
		run.Fatal(err)
	}
	if e := <-ended; e.err != nil || e.stop != "cancelled" {
		run.Fatalf("after the stop: %q %v", e.stop, e.err)
	}
}
