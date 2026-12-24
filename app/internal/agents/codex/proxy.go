package codex

import (
	"cmp"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/agents/rpc"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// proxy is a running codex-acp (contract.AgentProcess). To the runner it is an agent like every other: what it changes of
// the messages is the table of agents.md §8.3 (D-573), and everything else goes on as it came.
//
// Of its two loops, the one that reads the runner never writes to the runner, and the one that reads codex-acp never writes
// to codex-acp. Each side may be slow to read, and must not hold up the loop that it is read by.
type proxy struct {
	a     *Adapter
	cmd   *exec.Cmd
	tree  *tree
	log   *os.File
	stdin io.WriteCloser // codex-acp's

	in, out           *io.PipeReader // in: what the runner writes; out: what it reads
	inW, outW         *io.PipeWriter
	agentMu, runnerMu sync.Mutex // one message at a time to each

	mu       sync.Mutex // guards what follows
	last     int        // number of the adapter's own requests
	waiting  map[string]func(proxyMessage)
	outputs  map[string]*proxyOutput // of running commands, by tool call
	untitled bool                    // a new session that has no name yet
	nameless string                  // the id of a message that codex-acp sent without one, while it goes on
	turn     *proxyTurn              // the running reply
	held     *proxyMessage           // the answer that waits for Codex's end

	gone chan struct{} // closed when codex-acp says nothing more
	done chan struct{} // closed when codex-acp and all that it started have ended
	err  error
}

// proxyTurn is a reply from its prompt to its answer.
type proxyTurn struct {
	said      *cutReply
	calls     map[string]bool // the tool calls of this reply that began and did not end
	cancelled bool
}

// startProxy runs cmd, codex-acp, behind a proxy.
func (a *Adapter) startProxy(cmd *exec.Cmd, log *os.File) (*proxy, error) {
	p := &proxy{a: a, cmd: cmd, log: log, waiting: map[string]func(proxyMessage){}, outputs: map[string]*proxyOutput{},
		gone: make(chan struct{}), done: make(chan struct{})}
	p.in, p.inW = io.Pipe()
	p.out, p.outW = io.Pipe()
	agent, stdout := io.Pipe()
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = stdout, log, a.exitWait
	var err error
	if p.stdin, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p.tree = &tree{root: cmd.Process.Pid}
	go func() {
		rpc.Read(agent, p.fromAgent)
		close(p.gone)
	}()
	go func() {
		rpc.Read(p.in, p.fromRunner)
		p.closeInput()
	}()
	go func() {
		p.err = cmd.Wait() // all that codex-acp printed is in stdout by now
		_ = stdout.Close()
		<-p.gone
		p.tree.end(a.exitWait) // Codex writes its last lines, and its lock is free after it
		p.end()
	}()
	return p, nil
}

func (p *proxy) Stdin() io.WriteCloser { return p.inW }
func (p *proxy) Stdout() io.ReadCloser { return p.out }
func (p *proxy) Pid() int              { return p.cmd.Process.Pid }
func (p *proxy) Kill() error           { return p.Signal(syscall.SIGKILL) }

func (p *proxy) Wait() error {
	<-p.done
	return p.err
}

// Signal reaches codex-acp and everything below it.
func (p *proxy) Signal(sig os.Signal) error {
	s, ok := sig.(syscall.Signal)
	if !ok {
		return contract.Errorf(contract.CodeInvalidRequest, "unsupported signal %v", sig)
	}
	select {
	case <-p.done:
	default:
		p.tree.signal(s, true)
	}
	return nil
}

// closeInput makes codex-acp end, and Codex with it. What runs now is looked for once more at the end.
func (p *proxy) closeInput() {
	p.tree.look()
	_ = p.stdin.Close()
}

func (p *proxy) end() {
	p.a.runs.ended(p)
	p.mu.Lock()
	turn, held := p.turn, p.held
	p.mu.Unlock()
	if turn != nil {
		p.a.runs.over(turn.said, cutStopped)
	}
	if held != nil {
		p.toRunner(*held)
	}
	_ = p.outW.Close()
	_ = p.in.Close()
	_ = p.log.Close()
	close(p.done)
}

// ---- messages ----

type (
	proxyMessage = rpc.Message
	proxyError   = rpc.Error
)

func proxyJSON(v any) json.RawMessage {
	raw, _ := contract.Marshal(v) // of texts, and of JSON that came in
	return raw
}

// proxyPiece is the most that one write hands to codex-acp at once, a pipe's buffer (agents.md §2.3).
const proxyPiece = 64 << 10

// toAgent sends codex-acp a message. A codex-acp that does not take a piece of it within agentExitWaitMs is stuck and ends;
// with one that has ended, the runner's next write fails.
func (p *proxy) toAgent(m proxyMessage) {
	p.agentMu.Lock()
	defer p.agentMu.Unlock()
	for line := m.Bytes(); len(line) > 0; {
		n := min(len(line), proxyPiece)
		stuck := time.AfterFunc(p.a.exitWait, func() {
			p.a.o.Logger.Warn("codex-acp takes no input any more; ending it", "pid", p.Pid())
			_ = p.Kill()
		})
		_, err := p.stdin.Write(line[:n])
		stuck.Stop()
		if err != nil {
			_ = p.in.CloseWithError(err)
			return
		}
		line = line[n:]
	}
}

func (p *proxy) toRunner(m proxyMessage) {
	p.runnerMu.Lock()
	defer p.runnerMu.Unlock()
	_, _ = p.outW.Write(m.Bytes()) // a runner that is gone reads nothing more
}

// expect calls then with the answer of codex-acp to request id. It runs in the loop that reads codex-acp.
func (p *proxy) expect(id json.RawMessage, then func(proxyMessage)) {
	p.mu.Lock()
	p.waiting[string(id)] = then
	p.mu.Unlock()
}

// request sends codex-acp a request of the adapter's own, whose answer the runner never sees.
func (p *proxy) request(method string, params any, then func(proxyMessage)) {
	p.mu.Lock()
	p.last++
	id := json.RawMessage(strconv.Quote("lunafold-" + strconv.Itoa(p.last))) // the runner's own are numbers
	p.mu.Unlock()
	p.expect(id, then)
	p.toAgent(proxyMessage{ID: id, Method: method, Params: proxyJSON(params)})
}

// ---- from the runner ----

func (p *proxy) fromRunner(m proxyMessage) {
	var req struct {
		SessionID string
		Prompt    []json.RawMessage
	}
	switch m.Method {
	case "session/new", "session/resume", "session/prompt":
		_ = json.Unmarshal(m.Params, &req)
	}
	switch m.Method {
	case "session/new":
		p.expect(m.ID, func(answer proxyMessage) {
			var r struct{ SessionID string }
			if _ = json.Unmarshal(answer.Result, &r); r.SessionID == "" {
				p.toRunner(proxyPlainError(answer))
				return
			}
			p.a.runs.started(r.SessionID, p)
			p.mu.Lock()
			p.untitled = true
			p.mu.Unlock()
			// A name alone gives a session its file: it is there when the runner hears of the session, without a prompt.
			go p.request("session/set_title", map[string]string{"sessionId": r.SessionID, "title": proxyNewTitle}, func(proxyMessage) { p.toRunner(answer) })
		})
	case "session/resume":
		if !p.resume(m, req.SessionID) {
			return
		}
	case "session/prompt":
		if !p.prompt(m, req.SessionID, req.Prompt) {
			return
		}
	case "session/cancel":
		p.mu.Lock()
		if p.turn != nil {
			p.turn.cancelled = true
		}
		p.mu.Unlock()
	}
	p.toAgent(m)
}

// resume looks for the session's file before Codex is asked, which can say that all is well without one. It returns whether
// the request goes on.
func (p *proxy) resume(m proxyMessage, sid string) bool {
	c, found := p.a.disk.find(sid)
	refuse := func(code int, why string) bool {
		go p.toRunner(proxyMessage{ID: m.ID, Error: &proxyError{Code: code, Message: why}})
		return false
	}
	if !found {
		return refuse(contract.ACPResourceNotFound, "this device has no file of the session")
	}
	if why := c.stays(); why != "" {
		return refuse(contract.ACPInternalError, why)
	}
	p.a.runs.started(sid, p)
	p.expect(m.ID, func(answer proxyMessage) {
		if answer.Error != nil {
			p.a.runs.left(sid, p)
			p.toRunner(proxyPlainError(answer))
			return
		}
		go p.resumed(answer, sid, c)
	})
	return true
}

// resumed sets the mode that codex-acp reports: it can report one that asks for a session that never does. The answer goes
// to the runner only after that, so no prompt comes before. It also gives the session its name, which does not move with it.
func (p *proxy) resumed(answer proxyMessage, sid string, c chat) {
	var r struct {
		Modes struct{ CurrentModeID string }
	}
	_ = json.Unmarshal(answer.Result, &r)
	if c.Title == "" { // no prompt yet
		p.mu.Lock()
		p.untitled = true
		p.mu.Unlock()
	} else if c.Name == "" || c.Name == proxyNewTitle {
		p.request("session/set_title", map[string]string{"sessionId": sid, "title": c.Title}, func(proxyMessage) {})
	}
	if r.Modes.CurrentModeID == "" {
		p.toRunner(answer)
		return
	}
	p.request("session/set_mode", map[string]string{"sessionId": sid, "modeId": r.Modes.CurrentModeID}, func(set proxyMessage) {
		if set.Error != nil {
			answer = proxyMessage{ID: answer.ID, Error: set.Error}
		}
		p.toRunner(answer)
	})
}

// prompt begins a reply. It returns whether the prompt goes on to codex-acp.
func (p *proxy) prompt(m proxyMessage, sid string, blocks []json.RawMessage) bool {
	turn := &proxyTurn{said: p.a.runs.prompted(sid, p), calls: map[string]bool{}}
	command := proxyCommand(blocks)
	if line := proxyRefused[command]; line != "" {
		id := contract.NewULID(p.a.o.Clock.Now())
		p.a.runs.heard(turn.said, id, true, line)
		p.a.runs.over(turn.said, cutWell)
		go func() {
			p.toRunner(proxyMessage{Method: "session/update", Params: proxyJSON(map[string]any{"sessionId": sid,
				"update": map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": id, "content": contract.TextBlock(line)}})})
			p.toRunner(proxyMessage{ID: m.ID, Result: json.RawMessage(`{"stopReason":"end_turn"}`)})
		}()
		return false
	}
	title := proxyTitle(blocks)
	p.mu.Lock()
	p.turn, p.nameless = turn, ""
	name := p.untitled && title != "" && !proxyCommands[command]
	if name {
		p.untitled = false
	}
	p.mu.Unlock()
	if name { // else codex-acp asks a model for one
		p.request("session/set_title", map[string]string{"sessionId": sid, "title": title}, func(proxyMessage) {})
	}
	p.expect(m.ID, func(answer proxyMessage) { p.answered(turn, answer) })
	return true
}

// answered ends a reply. After a stop Codex answers at once and lets a command run on. Then the runner gets the answer when
// Codex and the command have ended, so that no queued prompt finds an agent that is ending (agents.md §8.3).
func (p *proxy) answered(turn *proxyTurn, answer proxyMessage) {
	var r struct{ StopReason string }
	_ = json.Unmarshal(answer.Result, &r)
	how := cutWell
	switch {
	case answer.Error != nil:
		how = cutFailed
	case r.StopReason == "cancelled":
		how = cutStopped
	}
	p.a.runs.over(turn.said, how)
	p.mu.Lock()
	p.turn = nil
	stop := how == cutStopped && turn.cancelled && len(turn.calls) > 0
	if stop {
		p.held = &answer // end sends it
	}
	p.mu.Unlock()
	if !stop {
		p.toRunner(proxyPlainError(answer))
		return
	}
	p.a.o.Logger.Info("ending Codex: a command runs on after a stop", "pid", p.Pid())
	p.closeInput()
	p.tree.signal(syscall.SIGTERM, false) // the command: Codex itself needs two seconds to end, and writes down how it ended
	time.AfterFunc(p.a.exitWait, func() { _ = p.Kill() })
}

// proxyPlainError makes an error of Codex's one that the runner and the owner can use. Over ACP v1 all of them are an
// "Internal error" with the reason behind it. That of a session that Codex does not know gets the code for it.
func proxyPlainError(m proxyMessage) proxyMessage {
	if m.Error == nil {
		return m
	}
	e := *m.Error
	var data struct{ Details, Message string }
	_ = json.Unmarshal(e.Data, &data)
	if reason := cmp.Or(data.Details, data.Message); reason != "" && e.Message == "Internal error" {
		e.Message = reason
	}
	if strings.Contains(e.Message, "no rollout found for thread id") || strings.Contains(e.Message, "thread not found:") {
		e.Code = contract.ACPResourceNotFound
	}
	return proxyMessage{ID: m.ID, Error: &e}
}

// proxyCommands are the commands that codex-acp takes itself (its AvailableCommands.ts). They give a session no name.
var proxyCommands = map[string]bool{"compact": true, "goal": true, "logout": true, "mcp": true, "plan": true, "rename": true,
	"review": true, "review-branch": true, "review-commit": true, "skills": true, "status": true}

// proxyRefused are the answers to the commands that Codex never gets: it would work on after its reply, sign the device out,
// or run commands without a question in a mode that asks. A review gets no mode from codex-acp, and Codex runs it with the
// sandbox of the prompt before.
var proxyRefused = map[string]string{
	"goal":          "Goals are off in Lunafold: Codex would keep working after its reply has ended. Write the task as a message instead.",
	"logout":        "You stay signed in. To sign out of Codex, run codex logout in a terminal on the computer or server where this session runs.",
	"review":        proxyReview,
	"review-branch": proxyReview,
	"review-commit": proxyReview,
}

const proxyReview = "This command is off in Lunafold: Codex would review without asking, whatever mode you picked. Ask in a message instead, " +
	"such as: Review my last changes."

// proxySpace is what codex-acp, which is JavaScript, takes for a space (\s).
func proxySpace(r rune) bool { return r == '\uFEFF' || r != '\u0085' && unicode.IsSpace(r) }

// proxyCommand is the command that codex-acp reads in a prompt, in small letters; "" when it is none.
func proxyCommand(prompt []json.RawMessage) string {
	var first struct{ Type, Text string }
	if len(prompt) == 0 || json.Unmarshal(prompt[0], &first) != nil || first.Type != "text" {
		return ""
	}
	text, ok := strings.CutPrefix(strings.TrimFunc(first.Text, proxySpace), "/")
	if !ok {
		return ""
	}
	text = strings.TrimLeftFunc(text, proxySpace)
	if i := strings.IndexFunc(text, proxySpace); i >= 0 {
		text = text[:i]
	}
	return strings.ToLower(text)
}

// proxyNewTitle is the name of a new session until its first prompt. It goes to no screen.
const proxyNewTitle = "New session"

// proxyTitle is the first line of the owner's own text in a prompt, by the rule that the session's file is read with.
func proxyTitle(prompt []json.RawMessage) string {
	for _, raw := range prompt {
		var b struct {
			Type, Text  string
			Annotations struct{ Audience []string }
		}
		if json.Unmarshal(raw, &b) != nil || b.Type != "text" || slices.Equal(b.Annotations.Audience, []string{"assistant"}) {
			continue
		}
		if title := rolloutTitle(b.Text); title != "" {
			return title
		}
	}
	return ""
}

// ---- from codex-acp ----

func (p *proxy) fromAgent(m proxyMessage) {
	switch {
	case m.Method == "session/update":
		p.update(m)
	case m.Method != "":
		p.toRunner(m)
	default:
		p.mu.Lock()
		then := p.waiting[string(m.ID)]
		delete(p.waiting, string(m.ID))
		p.mu.Unlock()
		if then == nil {
			then = p.toRunner
		}
		then(m)
	}
}

// proxyUpdate is the update of a session/update, by field.
type proxyUpdate map[string]json.RawMessage

// text is the field name as a text, "" when it is none.
func (u proxyUpdate) text(name string) (s string) {
	_ = json.Unmarshal(u[name], &s)
	return s
}

func (p *proxy) update(m proxyMessage) {
	var params map[string]json.RawMessage
	var u proxyUpdate
	_ = json.Unmarshal(m.Params, &params)
	_ = json.Unmarshal(params["update"], &u)
	pass, changed := true, false
	switch u.text("sessionUpdate") {
	case "agent_message_chunk", "agent_thought_chunk":
		changed = p.chunk(u)
	case "tool_call":
		changed = p.callBegins(u)
	case "tool_call_update":
		pass, changed = p.callGoesOn(u, params["sessionId"])
	case "session_info_update":
		pass, changed = p.info(u)
	case "available_commands_update":
		changed = true
		var offered []json.RawMessage
		_ = json.Unmarshal(u["availableCommands"], &offered)
		u["availableCommands"] = proxyJSON(slices.DeleteFunc(offered, func(raw json.RawMessage) bool {
			var c struct{ Name string }
			_ = json.Unmarshal(raw, &c)
			return proxyRefused[c.Name] != ""
		}))
	}
	if changed {
		params["update"] = proxyJSON(u)
		m = proxyMessage{Method: m.Method, Params: proxyJSON(params)}
	}
	if pass {
		p.toRunner(m)
	}
}

// chunk notes what is said, and gives a text without an id one of the adapter's.
func (p *proxy) chunk(u proxyUpdate) (changed bool) {
	id := u.text("messageId")
	p.mu.Lock()
	defer p.mu.Unlock()
	if changed = id == ""; changed {
		if p.nameless == "" {
			p.nameless = contract.NewULID(p.a.o.Clock.Now())
		}
		id = p.nameless
		u["messageId"] = proxyJSON(id)
	} else {
		p.nameless = ""
	}
	if p.turn != nil && u.text("sessionUpdate") == "agent_message_chunk" {
		var content struct{ Text string }
		_ = json.Unmarshal(u["content"], &content)
		p.a.runs.heard(p.turn.said, id, changed, content.Text)
	}
	return changed
}

func proxyEnded(status string) bool { return status == "completed" || status == "failed" }

// callBegins notes a tool call, but for an edit: Codex makes that one itself, and says nothing when the owner refuses it. A
// terminal of codex-acp's is taken out of the call: Lunafold cannot look into it.
func (p *proxy) callBegins(u proxyUpdate) (changed bool) {
	p.mu.Lock()
	if p.turn != nil && !proxyEnded(u.text("status")) && u.text("kind") != "edit" {
		p.turn.calls[u.text("toolCallId")] = true
	}
	p.mu.Unlock()
	var content []json.RawMessage
	_ = json.Unmarshal(u["content"], &content)
	rest := slices.DeleteFunc(slices.Clone(content), func(raw json.RawMessage) bool {
		var c struct{ Type string }
		_ = json.Unmarshal(raw, &c)
		return c.Type == "terminal"
	})
	if len(rest) == len(content) {
		return false
	}
	u["content"] = proxyJSON(rest)
	return true
}

// proxyOutput is what a running command has printed.
type proxyOutput struct {
	text  string // the end of it
	fresh bool   // it has more than was sent
	busy  bool   // later is running
	over  bool
}

func (o *proxyOutput) content() json.RawMessage {
	return proxyJSON([]any{map[string]any{"type": "content", "content": contract.TextBlock(o.text)}})
}

// callGoesOn turns the output of a command, which codex-acp sends in pieces of a form of its own, into the text of its tool
// call: the end of all of it so far, at most once per ephemeralFlushIntervalMs.
func (p *proxy) callGoesOn(u proxyUpdate, sid json.RawMessage) (pass, changed bool) {
	id, ended := u.text("toolCallId"), proxyEnded(u.text("status"))
	var meta map[string]json.RawMessage
	var piece struct{ Data string }
	_ = json.Unmarshal(u["_meta"], &meta)
	if raw, ok := meta["terminal_output_delta"]; ok {
		_ = json.Unmarshal(raw, &piece)
		changed = true
		if delete(meta, "terminal_output_delta"); len(meta) == 0 {
			delete(u, "_meta")
		} else {
			u["_meta"] = proxyJSON(meta)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if ended && p.turn != nil {
		delete(p.turn.calls, id)
	}
	o := p.outputs[id]
	if o == nil {
		if piece.Data == "" {
			return len(u) > 2 || !changed, changed // an empty piece says nothing
		}
		o = &proxyOutput{}
		p.outputs[id] = o
	}
	o.text = proxyTail(o.text+piece.Data, contract.LiveOutputMaxBytes)
	switch {
	case ended:
		o.over = true
		delete(p.outputs, id)
	case o.busy && len(u) == 2: // nothing but the piece
		o.fresh = true
		return false, true
	case !o.busy:
		o.busy = true
		go p.later(sid, id, o)
	}
	u["content"] = o.content()
	return true, true
}

// later sends what a command has printed since, until it prints nothing for a while or is over.
func (p *proxy) later(sid json.RawMessage, id string, o *proxyOutput) {
	for {
		select {
		case <-p.gone:
			return
		case <-time.After(contract.EphemeralFlushIntervalMs * time.Millisecond):
		}
		// The end of the call goes out after this: whoever sends has runnerMu before it looks.
		p.runnerMu.Lock()
		p.mu.Lock()
		more := o.fresh && !o.over
		o.fresh, o.busy = false, more
		m := proxyMessage{Method: "session/update", Params: proxyJSON(map[string]any{"sessionId": sid,
			"update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "content": o.content()}})}
		p.mu.Unlock()
		if more {
			_, _ = p.outW.Write(m.Bytes())
		}
		p.runnerMu.Unlock()
		if !more {
			return
		}
	}
}

// proxyTail is the end of text, at most n bytes of it.
func proxyTail(text string, n int) string {
	if len(text) <= n {
		return text
	}
	start := len(text) - n
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}

// info passes on only a title. An error that Codex tries again after, such as a lost network, becomes a notice.
func (p *proxy) info(u proxyUpdate) (pass, changed bool) {
	switch u.text("title") {
	case proxyNewTitle:
		return false, false
	case "":
	default:
		p.mu.Lock()
		p.untitled = false
		p.mu.Unlock()
		return true, false
	}
	var meta struct {
		Codex struct {
			Error struct {
				Message   string
				WillRetry bool
			}
		}
	}
	_ = json.Unmarshal(u["_meta"], &meta)
	e := meta.Codex.Error
	if !e.WillRetry || e.Message == "" {
		return false, false
	}
	clear(u)
	u["sessionUpdate"], u["severity"], u["title"] = proxyJSON("notice"), proxyJSON("warning"), proxyJSON(e.Message)
	return true, true
}
