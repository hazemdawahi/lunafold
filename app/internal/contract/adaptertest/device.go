package adaptertest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/acp"
)

// wait bounds everything the suite waits for; nothing in it takes long on a computer with time to spare.
const wait = time.Minute

// spaceID is the space that holds the session folder of every Device.
const spaceID = "spc_test"

// BuildFakeAgent builds cmd/fake-acp-agent into dir and returns the program's path.
func BuildFakeAgent(dir string) (string, error) {
	bin := filepath.Join(dir, "fake-acp-agent")
	out, err := exec.Command("go", "build", "-o", bin, "github.com/hazemdawahi/lunafold/app/cmd/fake-acp-agent").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("build the fake agent: %v\n%s", err, out)
	}
	return bin, nil
}

// Open returns the adapter of a device whose home folder is home, with the fake agent as the agent's program. The suite
// calls it again with the same home for a restart, and with another home for another device.
type Open func(t *testing.T, home string) contract.AgentAdapter

// Device is a computer with one space and one session folder in it, Cwd.
type Device struct {
	Home, Space, Cwd string
	Adapter          contract.AgentAdapter
	Tokens           *agentstate.Tokenizer

	t    *testing.T
	open Open
}

// NewDevice makes a device; space is the path of its space below its home folder.
func NewDevice(t *testing.T, open Open, space string) *Device {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &Device{Home: home, Space: filepath.Join(home, space), t: t, open: open}
	d.Cwd = filepath.Join(d.Space, "app")
	if err := os.MkdirAll(d.Cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	d.Tokens, err = agentstate.NewTokenizer(contract.PathProfile{Home: home, Spaces: map[string]string{spaceID: d.Space}, TmpRoot: filepath.Join(home, "tmp"), UID: 501})
	if err != nil {
		t.Fatal(err)
	}
	d.Restart()
	return d
}

// Restart replaces the adapter, as a new daemon does.
func (d *Device) Restart() {
	d.t.Helper()
	d.Adapter = d.open(d.t, d.Home)
}

// Write puts a file below the session folder.
func (d *Device) Write(rel, content string) {
	d.t.Helper()
	p := filepath.Join(d.Cwd, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		d.t.Fatal(err)
	}
}

// Logical is a session's transcript as it is stored: with path tokens.
func (d *Device) Logical(sid string) []byte {
	d.t.Helper()
	files, err := d.Adapter.Locate(d.t.Context(), sid)
	if err != nil {
		d.t.Fatalf("Locate: %v", err)
	}
	raw, err := os.ReadFile(files.Transcript)
	if err != nil {
		d.t.Fatal(err)
	}
	raw = raw[:bytes.LastIndexByte(raw, '\n')+1]
	out, err := d.Tokens.TokenizeFile("sessions/"+sid+"/transcript.jsonl", raw)
	if err != nil {
		d.t.Fatal(err)
	}
	return out
}

// Events are the canonical events of a session's whole transcript.
func (d *Device) Events(sid string) []contract.CanonicalEventInput {
	d.t.Helper()
	raw := d.Logical(sid)
	res, err := d.Adapter.Tail(bytes.NewReader(raw), int64(len(raw)), contract.TailCheckpoint{})
	if err != nil {
		d.t.Fatalf("Tail: %v", err)
	}
	return res.Events
}

// Turn is what the transcript says of the last reply.
func (d *Device) Turn(sid string) contract.TurnState {
	d.t.Helper()
	ts, err := d.Adapter.TurnState(d.t.Context(), sid)
	if err != nil {
		d.t.Fatalf("TurnState: %v", err)
	}
	return ts
}

// MoveTo gives the session's files to another device as the agent state sync does: with path tokens in between, and each
// file where the other adapter places it.
func (d *Device) MoveTo(to *Device, sid string) {
	d.t.Helper()
	placer, ok := to.Adapter.(agentstate.Placer)
	if !ok {
		d.t.Fatal("the adapter places no files: a session cannot go to its device")
	}
	files, err := d.Adapter.StateMap(d.t.Context(), sid)
	if err != nil {
		d.t.Fatalf("StateMap: %v", err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f.DevicePath)
		if err != nil {
			d.t.Fatal(err)
		}
		if f.Tokenize {
			if raw, err = d.Tokens.TokenizeFile(f.LogicalPath, raw); err == nil {
				raw, err = to.Tokens.DetokenizeFile(f.LogicalPath, raw)
			}
			if err != nil {
				d.t.Fatal(err)
			}
		}
		rest := strings.TrimPrefix(f.LogicalPath, "sessions/"+sid+"/")
		p, ok := placer.SessionDevicePath(sid, to.Cwd, rest)
		if !ok {
			d.t.Fatalf("the adapter has no place for %s", rest)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			d.t.Fatal(err)
		}
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			d.t.Fatal(err)
		}
	}
}

// Agent is a running agent, with the runtime's own ACP client.
type Agent struct {
	*acp.Client
	Process contract.AgentProcess
	// Asked gets every question of the agent; it waits until Answer was called.
	Asked chan *Question
	d     *Device
	gone  chan struct{}

	mu      sync.Mutex
	updates []Update
}

// Update is one session/update as the client got it.
type Update struct {
	SessionID string
	Fields    map[string]any
}

// Kind is the update's sessionUpdate.
func (u Update) Kind() string { s, _ := u.Fields["sessionUpdate"].(string); return s }

// Question is a permission question (Options) or a form (Params).
type Question struct {
	SessionID string
	ToolCall  map[string]any
	Options   []map[string]string
	Params    map[string]any
	answer    chan json.RawMessage
}

// Answer sends a raw outcome or response.
func (q *Question) Answer(raw string) { q.answer <- json.RawMessage(raw) }

// Pick answers a permission question with the first option of a kind.
func (q *Question) Pick(t *testing.T, kind string) {
	t.Helper()
	for _, o := range q.Options {
		if o["kind"] == kind {
			q.Answer(`{"outcome":"selected","optionId":"` + o["optionId"] + `"}`)
			return
		}
	}
	t.Fatalf("no option of kind %s among %v", kind, q.Options)
}

// Start starts an agent process in the session folder and initializes it.
func (d *Device) Start() *Agent {
	d.t.Helper()
	p, err := d.Adapter.Spawn(d.t.Context(), contract.SpawnOptions{Cwd: d.Cwd, LogDir: filepath.Join(d.Home, "logs"), ExtraEnv: d.Adapter.ContinuationEnv()})
	if err != nil {
		d.t.Fatalf("Spawn: %v", err)
	}
	a := &Agent{Process: p, Asked: make(chan *Question, 16), d: d, gone: make(chan struct{})}
	a.Client = acp.New(p.Stdin(), p.Stdout(), a, nil, acp.WithSessionMeta(d.Adapter.SessionMeta("")))
	go func() { _ = p.Wait(); close(a.gone) }()
	d.t.Cleanup(func() { a.Stop() })
	if _, err := a.Initialize(d.ctx(), contract.NewAcpInitializeParams("0.0.0")); err != nil {
		d.t.Fatalf("initialize: %v\n%s", err, d.logs())
	}
	return a
}

func (d *Device) ctx() context.Context {
	ctx, cancel := context.WithTimeout(d.t.Context(), wait)
	d.t.Cleanup(cancel)
	return ctx
}

func (d *Device) logs() string {
	var out []string
	names, _ := filepath.Glob(filepath.Join(d.Home, "logs", "*"))
	for _, n := range names {
		raw, _ := os.ReadFile(n)
		out = append(out, string(raw))
	}
	return strings.Join(out, "")
}

// New is session/new; it returns the session id and the modes.
func (a *Agent) New() (string, Modes) {
	a.d.t.Helper()
	sid, res, err := a.NewSession(a.d.ctx(), a.d.Cwd)
	if err != nil {
		a.d.t.Fatalf("session/new: %v\n%s", err, a.d.logs())
	}
	return sid, modesOf(a.d.t, res)
}

// Resume is session/resume. When the agent goes on with a cut reply by itself, it returns once that ended.
func (a *Agent) Resume(sid string) Modes {
	a.d.t.Helper()
	res, err := a.ResumeSession(a.d.ctx(), sid, a.d.Cwd)
	if err != nil {
		a.d.t.Fatalf("session/resume: %v\n%s", err, a.d.logs())
	}
	if a.d.Adapter.Capabilities().BuiltInContinuation {
		a.d.Until("the reply that the agent goes on with ended", func() bool { return a.d.Turn(sid) == contract.TurnIdle })
	}
	return modesOf(a.d.t, res)
}

// Modes are the SessionModeState of a start.
type Modes struct {
	CurrentModeID  string
	AvailableModes []struct{ ID, Name string }
}

func modesOf(t *testing.T, res json.RawMessage) Modes {
	t.Helper()
	var r struct{ Modes Modes }
	if err := json.Unmarshal(res, &r); err != nil {
		t.Fatalf("the answer to a start %s: %v", res, err)
	}
	return r.Modes
}

// Say prompts the agent with lines and returns how the reply ended.
func (a *Agent) Say(sid string, lines ...string) string {
	a.d.t.Helper()
	stop, err := a.Prompt(a.d.ctx(), sid, []contract.AcpContentBlock{contract.AcpContentBlock(contract.TextBlock(strings.Join(lines, "\n")))})
	if err != nil {
		a.d.t.Fatalf("session/prompt %q: %v\n%s", lines, err, a.d.logs())
	}
	return stop
}

// Ask is Say; it returns what the agent answered.
func (a *Agent) Ask(sid string, lines ...string) string {
	a.d.t.Helper()
	before := len(a.Updates())
	a.Say(sid, lines...)
	return text(a.Updates()[before:], "agent_message_chunk")
}

// Go is Say without waiting; the channel gets how the reply ended, or the error.
func (a *Agent) Go(sid string, lines ...string) <-chan string {
	ended := make(chan string, 1)
	ctx := a.d.ctx()
	go func() {
		stop, err := a.Prompt(ctx, sid, []contract.AcpContentBlock{contract.AcpContentBlock(contract.TextBlock(strings.Join(lines, "\n")))})
		if err != nil {
			stop = "error: " + string(contract.CodeOf(err))
		}
		ended <- stop
	}()
	return ended
}

// Updates are the updates so far.
func (a *Agent) Updates() []Update {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Update(nil), a.updates...)
}

// Stop ends the agent as the runtime does: its input closes, then SIGTERM, then SIGKILL. It reports whether the last one
// was needed.
func (a *Agent) Stop() (killed bool) {
	_ = a.Close()
	for _, step := range []struct {
		wait time.Duration
		sig  syscall.Signal
	}{{300 * time.Millisecond, syscall.SIGTERM}, {wait, syscall.SIGKILL}} {
		select {
		case <-a.gone:
			return false
		case <-time.After(step.wait):
			_ = a.Process.Signal(step.sig)
		}
	}
	<-a.gone
	return true
}

// Kill ends the agent as a crash of the computer does.
func (a *Agent) Kill() {
	_ = a.Process.Kill()
	<-a.gone
}

// SessionUpdate is contract.ACPHandler's.
func (a *Agent) SessionUpdate(sid string, u contract.AcpSessionUpdate) {
	up := Update{SessionID: sid}
	_ = json.Unmarshal(u, &up.Fields)
	a.mu.Lock()
	a.updates = append(a.updates, up)
	a.mu.Unlock()
}

// RequestPermission is contract.ACPHandler's.
func (a *Agent) RequestPermission(ctx context.Context, sid string, tc contract.AcpToolCallUpdate, options []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error) {
	q := &Question{SessionID: sid, answer: make(chan json.RawMessage, 1)}
	_ = json.Unmarshal(tc, &q.ToolCall)
	for _, o := range options {
		var m map[string]string
		_ = json.Unmarshal(o, &m)
		q.Options = append(q.Options, m)
	}
	raw, err := a.wait(ctx, q)
	return contract.AcpRequestPermissionOutcome(raw), err
}

// CreateElicitation is contract.ACPHandler's.
func (a *Agent) CreateElicitation(ctx context.Context, params json.RawMessage) (contract.AcpCreateElicitationResponse, error) {
	q := &Question{answer: make(chan json.RawMessage, 1)}
	_ = json.Unmarshal(params, &q.Params)
	q.SessionID, _ = q.Params["sessionId"].(string)
	raw, err := a.wait(ctx, q)
	return contract.AcpCreateElicitationResponse(raw), err
}

func (a *Agent) wait(ctx context.Context, q *Question) (json.RawMessage, error) {
	a.Asked <- q
	select {
	case raw := <-q.answer:
		return raw, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// question waits for the agent's next question.
func (a *Agent) question() *Question {
	a.d.t.Helper()
	select {
	case q := <-a.Asked:
		return q
	case <-time.After(wait):
		a.d.t.Fatalf("the agent asked nothing\n%s", a.d.logs())
		return nil
	}
}

// Until waits for something that comes without an answer of its own.
func (d *Device) Until(what string, ok func() bool) {
	d.t.Helper()
	for end := time.Now().Add(wait); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			d.t.Fatalf("waited %v: %s\n%s", wait, what, d.logs())
		}
	}
}

// text joins the text of the updates of one kind.
func text(us []Update, kind string) string {
	var b strings.Builder
	for _, u := range us {
		if u.Kind() == kind {
			c, _ := u.Fields["content"].(map[string]any)
			s, _ := c["text"].(string)
			b.WriteString(s)
		}
	}
	return b.String()
}
