package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

type handler struct {
	mu      sync.Mutex
	updates []json.RawMessage
	perm    func(ctx context.Context, sid string, tc contract.AcpToolCallUpdate, opts []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error)
	elicit  func(ctx context.Context, params json.RawMessage) (contract.AcpCreateElicitationResponse, error)
	asked   chan string
}

func (h *handler) SessionUpdate(sid string, u contract.AcpSessionUpdate) {
	h.mu.Lock()
	h.updates = append(h.updates, json.RawMessage(u))
	h.mu.Unlock()
}

func (h *handler) RequestPermission(ctx context.Context, sid string, tc contract.AcpToolCallUpdate, opts []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error) {
	if h.asked != nil {
		h.asked <- sid
	}
	return h.perm(ctx, sid, tc, opts)
}

func (h *handler) CreateElicitation(ctx context.Context, params json.RawMessage) (contract.AcpCreateElicitationResponse, error) {
	return h.elicit(ctx, params)
}

func (h *handler) kinds() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, u := range h.updates {
		var v struct {
			SessionUpdate string `json:"sessionUpdate"`
		}
		_ = json.Unmarshal(u, &v)
		out = append(out, v.SessionUpdate)
	}
	return out
}

func setup(t *testing.T, h *handler) (*Client, *fakes.ACPAgent, *fakes.Process, string) {
	t.Helper()
	p := fakes.NewProcess(4242)
	agent := fakes.NewACPAgent(p)
	c := New(p.Stdin(), p.Stdout(), h, nil)
	t.Cleanup(func() { _ = c.Close() })
	ctx := context.Background()
	res, err := c.Initialize(ctx, contract.NewAcpInitializeParams("0.1.0"))
	if err != nil || !strings.Contains(string(res), `"protocolVersion":1`) {
		t.Fatalf("initialize %s %v", res, err)
	}
	cwd := t.TempDir()
	sid, _, err := c.NewSession(ctx, cwd)
	if err != nil || sid == "" {
		t.Fatalf("new session %v", err)
	}
	return c, agent, p, sid
}

func text(s string) []contract.AcpContentBlock {
	return []contract.AcpContentBlock{contract.TextBlock(s)}
}

func TestPromptUpdatesInOrder(t *testing.T) {
	h := &handler{}
	c, agent, _, sid := setup(t, h)
	stop, err := c.Prompt(context.Background(), sid, text("fake:echo one two three\nfake:tool Read {\"file_path\":\"/x\"}\nfake:title T"))
	if err != nil || stop != "end_turn" {
		t.Fatalf("%q %v", stop, err)
	}
	got := strings.Join(h.kinds(), ",")
	if !strings.HasPrefix(got, "agent_message_chunk,agent_message_chunk,agent_message_chunk,tool_call,tool_call_update") || !strings.HasSuffix(got, "session_info_update") {
		t.Fatalf("updates %s", got)
	}
	if r := strings.Join(agent.Received(), ","); !strings.Contains(r, "initialize,session/new,session/prompt") {
		t.Fatalf("received %s", r)
	}
	if err := c.SetMode(context.Background(), sid, "plan"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetMode(context.Background(), sid, "nope"); err == nil {
		t.Fatal("bad mode accepted")
	}
}

func TestResumeUnknownIsResourceNotFound(t *testing.T) {
	h := &handler{}
	c, agent, _, _ := setup(t, h)
	cwd := t.TempDir()
	_, err := c.ResumeSession(context.Background(), "11111111-1111-4111-8111-111111111111", cwd)
	var ae *contract.ACPError
	if !errors.As(err, &ae) || ae.Code != contract.ACPResourceNotFound {
		t.Fatalf("err %v", err)
	}
	agent.AddSession("11111111-1111-4111-8111-111111111111", cwd)
	if _, err := c.ResumeSession(context.Background(), "11111111-1111-4111-8111-111111111111", cwd); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseSession(context.Background(), "11111111-1111-4111-8111-111111111111"); err != nil {
		t.Fatal(err)
	}
}

func TestCancelEndsTurn(t *testing.T) {
	h := &handler{}
	c, _, _, sid := setup(t, h)
	done := make(chan string, 1)
	go func() {
		stop, _ := c.Prompt(context.Background(), sid, text("fake:stream 200 20"))
		done <- stop
	}()
	time.Sleep(60 * time.Millisecond)
	if err := c.Cancel(sid); err != nil {
		t.Fatal(err)
	}
	select {
	case stop := <-done:
		if stop != "cancelled" {
			t.Fatalf("stop %q", stop)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not end")
	}
}

func TestPermissionRelaySelectedAndCancelled(t *testing.T) {
	h := &handler{asked: make(chan string, 4)}
	h.perm = func(ctx context.Context, sid string, tc contract.AcpToolCallUpdate, opts []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error) {
		if len(opts) != 3 || !strings.Contains(string(tc), "toolCallId") {
			t.Errorf("tool call %s opts %d", tc, len(opts))
		}
		return contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"allow-once"}`), nil
	}
	c, agent, _, sid := setup(t, h)
	stop, err := c.Prompt(context.Background(), sid, text("fake:permission"))
	if err != nil || stop != "end_turn" {
		t.Fatal(stop, err)
	}
	answers := agent.Answers()
	if len(answers) != 1 || !strings.Contains(string(answers[0]), `"optionId":"allow-once"`) {
		t.Fatalf("answers %s", answers)
	}
	kinds := h.kinds()
	if kinds[len(kinds)-1] != "tool_call_update" {
		t.Fatalf("kinds %v", kinds)
	}
	var last struct {
		Status string `json:"status"`
	}
	h.mu.Lock()
	_ = json.Unmarshal(h.updates[len(h.updates)-1], &last)
	h.mu.Unlock()
	if last.Status != "completed" {
		t.Fatalf("status %s", last.Status)
	}

	// A blocked request is answered cancelled when the turn is cancelled.
	h.perm = func(ctx context.Context, sid string, tc contract.AcpToolCallUpdate, opts []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan string, 1)
	go func() {
		stop, _ := c.Prompt(context.Background(), sid, text("fake:permission"))
		done <- stop
	}()
	<-h.asked
	<-h.asked
	if err := c.Cancel(sid); err != nil {
		t.Fatal(err)
	}
	if stop := <-done; stop != "cancelled" {
		t.Fatalf("stop %q", stop)
	}
	time.Sleep(20 * time.Millisecond)
	if a := agent.Answers(); len(a) != 2 || !strings.Contains(string(a[1]), `"cancelled"`) {
		t.Fatalf("answers %s", a)
	}
}

func TestElicitationRelay(t *testing.T) {
	h := &handler{}
	h.elicit = func(ctx context.Context, params json.RawMessage) (contract.AcpCreateElicitationResponse, error) {
		if !strings.Contains(string(params), `"mode":"form"`) {
			t.Errorf("params %s", params)
		}
		return contract.AcpCreateElicitationResponse(`{"action":"accept","content":{"name":"x"}}`), nil
	}
	c, _, _, sid := setup(t, h)
	if _, err := c.Prompt(context.Background(), sid, text(`fake:elicit {"type":"object","properties":{"name":{"type":"string"}}}`)); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	last := string(h.updates[len(h.updates)-1])
	h.mu.Unlock()
	if !strings.Contains(last, `accept`) {
		t.Fatalf("agent saw %s", last)
	}
}

func TestCrashFailsPendingCalls(t *testing.T) {
	h := &handler{}
	c, _, p, sid := setup(t, h)
	_, err := c.Prompt(context.Background(), sid, text("fake:crash"))
	if !contract.IsCode(err, contract.CodeAgentCrashed) {
		t.Fatalf("err %v", err)
	}
	<-c.Done()
	if !contract.IsCode(c.Err(), contract.CodeAgentCrashed) {
		t.Fatalf("Err %v", c.Err())
	}
	if _, _, err := c.NewSession(context.Background(), t.TempDir()); !contract.IsCode(err, contract.CodeAgentCrashed) {
		t.Fatalf("after crash %v", err)
	}
	if err := p.Wait(); err == nil {
		t.Fatal("process exit not reported")
	}
}

func TestHangUsesContext(t *testing.T) {
	h := &handler{}
	c, agent, _, sid := setup(t, h)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.Prompt(ctx, sid, text("fake:hang")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	_ = agent
}

func TestCloseEndsProcessAndAnswersOpenRequests(t *testing.T) {
	h := &handler{asked: make(chan string, 2)}
	h.perm = func(ctx context.Context, sid string, tc contract.AcpToolCallUpdate, opts []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	c, agent, p, sid := setup(t, h)
	go func() { _, _ = c.Prompt(context.Background(), sid, text("fake:permission")) }()
	<-h.asked
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); err != nil {
		t.Fatalf("exit %v", err)
	}
	if a := agent.Answers(); len(a) != 1 || !strings.Contains(string(a[0]), "cancelled") {
		t.Fatalf("answers %s", a)
	}
}

// rawAgent is a hand-driven peer for frames the fake agent never sends.
type rawAgent struct {
	toClient *io.PipeWriter
	fromCli  *bufio.Reader
}

func newRaw(t *testing.T, h *handler) (*Client, *rawAgent) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := New(inW, outR, h, nil)
	t.Cleanup(func() { _ = c.Close(); _ = outW.Close() })
	return c, &rawAgent{toClient: outW, fromCli: bufio.NewReader(inR)}
}

func (r *rawAgent) readLine(t *testing.T) map[string]any {
	t.Helper()
	line, err := r.fromCli.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestFsAndTerminalAreMethodNotFound(t *testing.T) {
	_, ra := newRaw(t, &handler{})
	for i, method := range []string{"fs/read_text_file", "terminal/create", "weird/thing"} {
		go func() {
			_, _ = ra.toClient.Write([]byte(`{"jsonrpc":"2.0","id":` + string(rune('1'+i)) + `,"method":"` + method + `","params":{"sessionId":"s"}}` + "\n"))
		}()
		m := ra.readLine(t)
		e, _ := m["error"].(map[string]any)
		if e == nil || e["code"].(float64) != float64(contract.ACPMethodNotFound) {
			t.Fatalf("%s: %v", method, m)
		}
	}
}

func TestLinesOver24MB(t *testing.T) {
	h := &handler{}
	c, ra := newRaw(t, h)
	big := strings.Repeat("x", 25<<20)
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		_, _ = ra.toClient.Write([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"` + big + `"},"futureField":{"kept":true}}}}` + "\n"))
	}()
	done := make(chan json.RawMessage, 1)
	go func() {
		res, err := c.Initialize(context.Background(), contract.NewAcpInitializeParams("0.1.0"))
		if err != nil {
			t.Error(err)
		}
		done <- res
	}()
	req := ra.readLine(t)
	if req["method"] != "initialize" {
		t.Fatalf("req %v", req)
	}
	go func() {
		// The update line goes first: the client handles lines in order, so the update reaches the handler
		// before the response is delivered. Without this the two writers race and the response can win.
		<-wrote
		_, _ = ra.toClient.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"blob":"` + big + `"}}` + "\n"))
	}()
	res := <-done
	if len(res) < 25<<20 {
		t.Fatalf("result %d bytes", len(res))
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.updates) != 1 || len(h.updates[0]) < 25<<20 || !strings.Contains(string(h.updates[0][len(h.updates[0])-40:]), "futureField") {
		t.Fatalf("update lost or cut: %d", len(h.updates))
	}
}

// A turn ends with one session/cancel (agents.md §2.3) when its context ends: the one Cancel sent
// (a lost lease: session/cancel, then the session's context ends), or else the one the prompt sends.
func TestAbandonedPromptGetsOneCancel(t *testing.T) {
	for _, cancelFirst := range []bool{true, false} {
		if got := afterAbandonedPrompt(t, cancelFirst); len(got) != 1 || got[0] != "session/cancel" {
			t.Fatalf("Cancel first %v: after session/prompt the agent read %v, want one session/cancel", cancelFirst, got)
		}
	}
}

// afterAbandonedPrompt sends a session/prompt the agent never answers, calls Cancel once it was
// written if cancelFirst, then ends its context; it returns the methods the agent read after it.
func afterAbandonedPrompt(t *testing.T, cancelFirst bool) []string {
	c, ra := newRaw(t, &handler{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	written := make(chan error, 1)
	done := make(chan error, 1)
	go func() {
		_, err := c.PromptNotify(ctx, "s", text("x"), func(err error) { written <- err })
		done <- err
	}()
	if m := ra.readLine(t); m["method"] != "session/prompt" {
		t.Fatalf("request %v", m)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	var methods []string
	read := make(chan struct{})
	go func() {
		defer close(read)
		for {
			line, err := ra.fromCli.ReadBytes('\n')
			if err != nil {
				return
			}
			var m struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(line, &m)
			methods = append(methods, m.Method)
		}
	}()
	if cancelFirst {
		if err := c.Cancel("s"); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("prompt: %v", err)
	}
	_ = c.Close()
	<-read
	return methods
}

// agentStdin is a real pipe for the agent's stdin; the test plays an agent that reads it, or not.
func agentStdin(t *testing.T) (r, w *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// Closing the read end also ends a write no fix bounded, so a failed run does not hang.
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	return r, w
}

// fill writes into w until a write would block: the agent has stopped reading and its pipe is full.
func fill(t *testing.T, w *os.File) {
	t.Helper()
	for _, size := range []int{4096, 1} {
		for {
			// For each write anew: a machine that stands still for a moment would end this before the pipe is full.
			if err := w.SetWriteDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(make([]byte, size)); err != nil {
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatal(err)
				}
				break
			}
		}
	}
	if err := w.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
}

// returns fails the test unless f returns within bound plus scheduling slack.
func returns(t *testing.T, bound time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(bound + 5*time.Second):
		t.Fatalf("%s still blocked after %v: a write to an agent that stopped reading has no bound", what, bound+5*time.Second)
	}
}

// An agent that stops reading its stdin until the pipe is full holds no caller (agents.md §2.3):
// Cancel returns agent_crashed within the write timeout, the turn already written fails, Stuck
// closes, later calls fail at once, and Close returns.
func TestAgentThatStopsReadingBlocksNoCaller(t *testing.T) {
	const bound = 200 * time.Millisecond
	r, w := agentStdin(t)
	outR, outW := io.Pipe()
	t.Cleanup(func() { _ = outW.Close() })
	c := New(w, outR, &handler{}, nil, WithWriteTimeout(bound))
	agentRead := make(chan struct{})
	go func() {
		defer close(agentRead)
		_, _ = bufio.NewReader(r).ReadBytes('\n') // the agent takes the prompt, then reads no more
	}()
	written, prompt := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := c.PromptNotify(context.Background(), "s", text("x"), func(err error) { written <- err })
		prompt <- err
	}()
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	<-agentRead
	fill(t, w)
	var err error
	returns(t, bound, "Cancel", func() { err = c.Cancel("s") })
	if !contract.IsCode(err, contract.CodeAgentCrashed) {
		t.Fatalf("Cancel: %v, want agent_crashed", err)
	}
	select {
	case <-c.Stuck():
	default:
		t.Fatal("Stuck not closed")
	}
	select {
	case err := <-prompt:
		if !contract.IsCode(err, contract.CodeAgentCrashed) {
			t.Fatalf("turn: %v, want agent_crashed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the turn still waits for an agent that stopped reading")
	}
	returns(t, 0, "a later Cancel", func() { err = c.Cancel("s") })
	if !contract.IsCode(err, contract.CodeAgentCrashed) {
		t.Fatalf("later Cancel: %v", err)
	}
	returns(t, 0, "Close", func() { _ = c.Close() })
}

// The bound is on progress: a prompt far larger than a pipe, which the agent takes in steadily but
// slowly (longer than the write timeout in all), goes out whole.
func TestSlowReaderGetsTheWholePrompt(t *testing.T) {
	// 64 reads of at most 16 KiB, 10 ms apart: at least 640 ms in all, about 40 ms per 64 KiB chunk.
	const bound = 500 * time.Millisecond
	r, w := agentStdin(t)
	outR, outW := io.Pipe()
	t.Cleanup(func() { _ = outW.Close() })
	c := New(w, outR, &handler{}, nil, WithWriteTimeout(bound))
	got := make(chan int, 1)
	go func() {
		buf, n := make([]byte, 16<<10), 0
		for {
			k, err := r.Read(buf)
			n += k
			if err != nil || k > 0 && buf[k-1] == '\n' {
				got <- n
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	written := make(chan error, 1)
	go func() {
		_, _ = c.PromptNotify(context.Background(), "s", text(strings.Repeat("x", 1<<20)), func(err error) { written <- err })
	}()
	start := time.Now()
	if err := <-written; err != nil {
		t.Fatalf("after %v: %v", time.Since(start), err)
	}
	if took := time.Since(start); took < bound {
		t.Fatalf("the agent read 1 MiB in %v: not slower than the write timeout", took)
	}
	if n := <-got; n < 1<<20 {
		t.Fatalf("the agent got %d bytes", n)
	}
	select {
	case <-c.Stuck():
		t.Fatal("a slow but steady reader counted as stuck")
	default:
	}
}
