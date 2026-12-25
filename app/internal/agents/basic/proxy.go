package basic

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"uuid"

	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/agents/rpc"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// proxy stands between the runtime's ACP client and the agent (agent-profiles.md §6). To the client it is an agent that
// has Lunafold's session ids and always resumes; it writes the record as it goes. One process has one session.
type proxy struct {
	a       *Adapter
	cmd     *exec.Cmd
	family  *profiles.Family
	log     *os.File
	checked string         // the version that Spawn looked at; "" for an agent that does not say one
	stdin   io.WriteCloser // the agent's

	in, out           *io.PipeReader // in: what the client writes; out: what it reads
	inW, outW         *io.PipeWriter
	agentMu, clientMu sync.Mutex // one frame at a time to each

	mu             sync.Mutex // guards what follows, and the session
	last           int64
	waiting        map[int64]func(json.RawMessage, *rpcError) // the answers the agent owes
	gone           bool
	ended          *rpcError // why Lunafold ended the agent itself
	version        string    // the agent's
	resumes, loads bool      // what it can do
	takesImages    bool
	s              *session

	done chan struct{} // closed once the agent is gone and the record has all it sent
	err  error         // of its exit
}

type (
	message  = rpc.Message
	rpcError = rpc.Error
)

func failure(code int, format string, args ...any) *rpcError {
	return &rpcError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// acpAuthRequired is ACP's error of an agent that is not signed in.
const acpAuthRequired = profiles.AuthRequired

// errGone is the answer to what waits for an agent that ended.
var errGone = failure(contract.ACPInternalError, "the agent ended")

// startProxy runs cmd, the agent as an ACP agent, behind a proxy.
func (a *Adapter) startProxy(cmd *exec.Cmd, log *os.File, checked string) (*proxy, error) {
	p := &proxy{a: a, cmd: cmd, log: log, checked: checked, waiting: map[int64]func(json.RawMessage, *rpcError){}, done: make(chan struct{})}
	p.in, p.inW = io.Pipe()
	p.out, p.outW = io.Pipe()
	agent, stdout := io.Pipe()
	cmd.Stdout, cmd.Stderr = stdout, &errorLog{file: log, left: contract.LogMaxBytes}
	var err error
	if p.stdin, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	p.family = &profiles.Family{Agent: cmd.Process.Pid}
	gone := p.family.Note(RunningDir(a.o.StateDir))
	read := make(chan struct{})
	go func() {
		if err := p.frames(agent, contract.AgentLineMaxBytes, p.fromAgent); err != nil {
			p.tooMuch()
			_ = agent.CloseWithError(err)
		}
		close(read)
	}()
	go func() {
		_ = p.frames(p.in, math.MaxInt, p.fromClient)
		p.family.Look()
		_ = p.stdin.Close()
	}()
	go func() {
		p.err = cmd.Wait() // all it printed went into stdout by now
		_ = stdout.Close()
		<-read
		p.family.End()
		gone()
		p.end()
		close(p.done)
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

func (p *proxy) Signal(sig os.Signal) error {
	s, ok := sig.(syscall.Signal)
	if !ok {
		return contract.Errorf(contract.CodeInvalidRequest, "unsupported signal %v", sig)
	}
	p.family.Look()
	if err := signalGroup(p.Pid(), s); err != nil {
		return contract.Errorf(contract.CodeInternal, "signal process group: %v", err)
	}
	return nil
}

// end runs when the agent is gone. A reply that ran gets no end line: it was cut.
func (p *proxy) end() {
	p.mu.Lock()
	p.gone = true
	waiting, why := p.waiting, cmp.Or(p.ended, errGone)
	p.waiting = map[int64]func(json.RawMessage, *rpcError){}
	if p.s != nil {
		p.s.flush()
		p.s.save()
	}
	p.mu.Unlock()
	for _, then := range waiting {
		then(nil, why)
	}
	_ = p.outW.Close()
	_ = p.in.Close()
	_ = p.log.Close()
}

// tooMuch ends an agent that sends more at once than Lunafold holds in its memory, which all sessions share.
func (p *proxy) tooMuch() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ended != nil {
		return
	}
	p.ended = failure(contract.ACPInternalError, "%s sent more than %d MB at once, so Lunafold ended it.", p.a.o.Profile.Name, contract.AgentLineMaxBytes>>20)
	p.a.o.Logger.Warn("ended an agent that sent too much at once", "agent", p.a.Kind(), "limit", contract.AgentLineMaxBytes)
	_ = p.Kill()
}

// errorLog takes what one process of an agent prints as errors, up to contract.LogMaxBytes.
type errorLog struct {
	file *os.File
	left int
}

func (l *errorLog) Write(b []byte) (int, error) {
	if n := min(len(b), l.left); n > 0 {
		_, _ = l.file.Write(b[:n]) // a log that cannot be written stops no agent
		if l.left -= n; l.left == 0 {
			_, _ = l.file.WriteString("\n=== the rest is left out\n")
		}
	}
	return len(b), nil
}

// ---- frames ----

// frames calls fn with each JSON-RPC message of r, of at most so many bytes.
func (p *proxy) frames(r io.Reader, most int, fn func(message)) error {
	return rpc.ReadUpTo(r, most, func(m message) {
		if m.Method == "" && m.ID == nil {
			p.a.o.Logger.Warn("dropped a line that is no JSON-RPC frame", "agent", p.a.Kind(), "bytes", len(m.Line))
			return
		}
		m.Line = nil // it is written anew: the session has another id for the agent
		fn(m)
	})
}

func send(mu *sync.Mutex, w io.Writer, m message) error {
	mu.Lock()
	defer mu.Unlock()
	_, err := w.Write(m.Bytes())
	return err
}

// toAgent sends the agent a frame. An agent that takes none is gone: the client's next write fails then, as with an agent
// that it writes to itself, and no frame is taken from it and dropped before the agent's end is known.
func (p *proxy) toAgent(m message) {
	if err := send(&p.agentMu, p.stdin, m); err != nil {
		_ = p.in.CloseWithError(err)
	}
}

func (p *proxy) toClient(m message) { _ = send(&p.clientMu, p.outW, m) } // a client that is gone shows where it is read from

func (p *proxy) reply(id json.RawMessage, res any, err *rpcError) {
	if err != nil {
		p.toClient(message{ID: id, Error: err})
		return
	}
	raw, _ := contract.Marshal(res)
	p.toClient(message{ID: id, Result: raw})
}

// call sends the agent a request. then runs before the agent's next frame is read, so it never waits for the agent.
func (p *proxy) call(method string, params any, then func(json.RawMessage, *rpcError)) {
	raw, _ := contract.Marshal(params)
	p.mu.Lock()
	gone, why := p.gone, cmp.Or(p.ended, errGone)
	p.last++
	id := p.last
	p.waiting[id] = then
	p.mu.Unlock()
	if gone {
		then(nil, why)
		return
	}
	p.toAgent(message{ID: strconv.AppendInt(nil, id, 10), Method: method, Params: raw})
}

// ---- from the agent ----

func (p *proxy) fromAgent(m message) {
	switch {
	case m.Method == "session/update":
		p.update(m)
	case m.Method != "" && m.ID != nil: // a permission, a form, or one that the client refuses itself
		var params map[string]json.RawMessage
		p.mu.Lock()
		if json.Unmarshal(m.Params, &params) == nil && params != nil && p.s != nil {
			p.s.asks(params)
			m.Params, _ = contract.Marshal(params)
		}
		p.mu.Unlock()
		p.toClient(m)
	case m.Method == "":
		id, _ := strconv.ParseInt(string(m.ID), 10, 64)
		p.mu.Lock()
		then := p.waiting[id]
		delete(p.waiting, id)
		p.mu.Unlock()
		if then != nil {
			then(m.Result, m.Error)
		}
	}
}

func (p *proxy) update(m message) {
	var n struct {
		SessionID string
		Update    map[string]json.RawMessage
	}
	if json.Unmarshal(m.Params, &n) != nil || n.Update == nil {
		return
	}
	p.mu.Lock()
	var u map[string]json.RawMessage
	tooMuch := false
	if p.s != nil && p.s.agent == n.SessionID {
		u = p.s.take(n.Update)
		tooMuch = p.s.tooMuch
	}
	if u != nil {
		m.Params, _ = contract.Marshal(map[string]any{"sessionId": p.s.id, "update": u})
	}
	p.mu.Unlock()
	if u != nil {
		p.toClient(m)
	}
	if tooMuch {
		p.tooMuch()
	}
}

// ---- from the client ----

func (p *proxy) fromClient(m message) {
	var req struct {
		SessionID, Cwd, ModeID string
		Prompt                 []json.RawMessage
	}
	_ = json.Unmarshal(m.Params, &req)
	switch m.Method {
	case "": // the answer to a question
		p.toAgent(m)
	case "initialize":
		p.call(m.Method, m.Params, func(res json.RawMessage, err *rpcError) {
			if err == nil {
				err = p.initialized(res)
			}
			p.reply(m.ID, res, err)
		})
	case "session/new", "session/resume":
		go func() {
			res, err := p.begin(req.SessionID, req.Cwd)
			p.reply(m.ID, res, signIn(err))
		}()
	case "session/prompt", "session/set_mode", "session/cancel":
		p.mu.Lock()
		s := p.s
		known := s != nil && s.ready && s.id == req.SessionID
		p.mu.Unlock()
		switch {
		case m.Method == "session/cancel" && known:
			m.Params, _ = contract.Marshal(map[string]string{"sessionId": s.agent})
			p.toAgent(m)
		case m.ID == nil:
		case !known:
			p.reply(m.ID, nil, failure(contract.ACPResourceNotFound, "this process does not have the session %s", req.SessionID))
		case m.Method == "session/prompt":
			p.prompt(m.ID, s, req.Prompt)
		default:
			p.setMode(m.ID, s, req.ModeID)
		}
	default:
		if m.ID != nil {
			p.reply(m.ID, nil, failure(contract.ACPMethodNotFound, "Method not found: %s", m.Method))
		}
	}
}

func (p *proxy) initialized(res json.RawMessage) *rpcError {
	var r struct {
		ProtocolVersion   int
		AgentCapabilities struct {
			LoadSession         bool
			PromptCapabilities  struct{ Image bool }
			SessionCapabilities struct{ Resume json.RawMessage }
		}
		AgentInfo struct{ Version string }
	}
	_ = json.Unmarshal(res, &r)
	if r.ProtocolVersion != contract.AcpProtocolVersion {
		return failure(contract.ACPInternalError, "%s speaks version %d of ACP, Lunafold version %d.", p.a.o.Profile.Name, r.ProtocolVersion, contract.AcpProtocolVersion)
	}
	if l := p.a.o.Profile.Listed; l != nil && l.OtherVersion(r.AgentInfo.Version) != "" {
		return failure(contract.ACPInternalError, "%s does not start: "+otherVersion+".", l.Name, l.OtherVersion(r.AgentInfo.Version), l.Version)
	}
	// Behind a version manager's link the program can be another one while its file stays the same. Its settings were not
	// looked at then.
	if v := versionNumber.FindString(r.AgentInfo.Version); p.checked != "" && v != "" && v != p.checked {
		p.a.mu.Lock()
		clear(p.a.versions)
		p.a.mu.Unlock()
		return failure(contract.ACPInternalError, "%s is version %s now, and Lunafold checked version %s. Try again: it checks the new one first.", p.a.o.Profile.Name, v, p.checked)
	}
	go p.family.Look() // what it runs beside itself from now on, so that also a crash finds it
	p.mu.Lock()
	defer p.mu.Unlock()
	can := r.AgentCapabilities
	p.version = contract.OneLine(r.AgentInfo.Version, contract.DisplayNameMaxChars)
	p.resumes, p.loads, p.takesImages = !contract.RawIsNull(can.SessionCapabilities.Resume), can.LoadSession, can.PromptCapabilities.Image
	return nil
}

// begin starts session sid in this process, a new one for "", and returns the client's answer.
func (p *proxy) begin(sid, cwd string) (any, *rpcError) {
	s := &session{a: p.a, id: sid, cwd: cwd, used: map[string]bool{}, calls: map[string]*call{}, compactions: map[string]*words{}}
	if sid == "" {
		s.id, s.unsaved = uuid.NewV4().String(), true
	} else if found, err := s.load(); err != nil {
		return nil, unreadable(err)
	} else if !found {
		return nil, failure(contract.ACPResourceNotFound, "no record of the session %s", sid)
	}
	p.mu.Lock()
	taken := p.s != nil
	if !taken {
		s.version, s.takesImages = p.version, p.takesImages
		p.s = s
	}
	p.mu.Unlock()
	if taken {
		return nil, failure(contract.ACPInvalidParams, "this process has a session")
	}
	err := p.open(s)
	if out := err != nil && signIn(err).Code == acpAuthRequired; out || err == nil {
		p.a.wantsSignIn(out)
	}
	if err == nil && p.a.o.Profile.Listed != nil {
		err = p.settle(s)
	}
	if err != nil {
		p.mu.Lock()
		p.s = nil
		p.mu.Unlock()
		return nil, err
	}
	res := map[string]any{"modes": s.state()}
	if sid == "" {
		res["sessionId"] = s.id
	}
	return res, nil
}

// settle sees to it that an agent of the list never works in a mode that is not offered: it goes to its first one when it
// starts in another. One that has no modes in the list gets its record now, since no device sets a mode for it.
func (p *proxy) settle(s *session) *rpcError {
	p.mu.Lock()
	good := len(s.modes) == 0 || s.offers(s.mode)
	p.mu.Unlock()
	if !good {
		answer := make(chan *rpcError, 1)
		p.change(s, s.modes[0].ID, func(err *rpcError) { answer <- err })
		if err := <-answer; err != nil {
			return err
		}
	}
	if p.a.o.Profile.WithoutModes() {
		p.mu.Lock()
		s.inMode(s.mode)
		p.mu.Unlock()
	}
	return nil
}

func unreadable(err error) *rpcError {
	return failure(contract.ACPInternalError, "the session's record cannot be read: %s", cause(err))
}

// open goes on with the agent's own session, or starts one that gets the conversation with its first prompt
// (agent-profiles.md §6.1).
func (p *proxy) open(s *session) *rpcError {
	f, _ := p.a.scan(s.id) // a new session has no record
	s.cut = f.cut()
	p.a.mu.Lock()
	kept, known := p.a.known[s.id]
	p.a.mu.Unlock()
	if known {
		err := p.goOn(s, kept)
		if err == nil || err == errGone || signIn(err).Code == acpAuthRequired {
			return err
		}
		p.a.o.Logger.Info("the agent's own session does not go on; a new one gets the conversation as text", "agent", p.a.Kind(), "sessionId", s.id, "code", err.Code)
	}
	all, _, err := s.from(contract.TailCheckpoint{}, false)
	if err != nil {
		return unreadable(err)
	}
	s.missing, s.moved = all, len(all) > 0
	return p.start(s, "session/new", "", func(res json.RawMessage) *rpcError {
		var r struct{ SessionID string }
		if _ = json.Unmarshal(res, &r); r.SessionID == "" {
			return failure(contract.ACPInternalError, "session/new returned no session id")
		}
		s.agent = r.SessionID
		return s.opened(res)
	})
}

// goOn resumes the agent's own session, or loads it when the replay is this conversation.
func (p *proxy) goOn(s *session, kept agentSession) *rpcError {
	news, same, err := s.from(kept.Known, true)
	if err != nil {
		return unreadable(err)
	}
	if !same {
		return failure(0, "the record took another way than the agent's session")
	}
	failed := failure(0, "the agent can neither resume nor load a session")
	if p.resumes {
		failed = p.start(s, "session/resume", kept.Agent, s.opened)
	}
	if failed != nil && failed != errGone && p.loads && signIn(failed).Code != acpAuthRequired {
		failed = p.start(s, "session/load", kept.Agent, func(res json.RawMessage) *rpcError {
			if !s.replayedIts(kept.Known) {
				return failure(0, "the agent replayed another conversation")
			}
			return s.opened(res)
		})
	}
	if failed == nil {
		p.mu.Lock()
		s.missing, s.since, s.has = news, true, len(news) == 0
		s.at, s.moved, s.noted = kept.Known, kept.Moved, kept.Note
		p.mu.Unlock()
	}
	return failed
}

// start asks the agent for its session own, "" for a new one, and waits for the answer, which good reads. What the agent
// sends before that is no news.
func (p *proxy) start(s *session, method, own string, good func(json.RawMessage) *rpcError) *rpcError {
	p.mu.Lock()
	s.agent, s.ready, s.after = own, false, false
	s.replay.Reset()
	p.mu.Unlock()
	params := map[string]any{"cwd": s.cwd, "mcpServers": []any{}}
	if own != "" {
		params["sessionId"] = own
	}
	answer := make(chan *rpcError, 1)
	p.call(method, params, func(res json.RawMessage, err *rpcError) {
		if err == nil {
			p.mu.Lock()
			err = good(res)
			p.mu.Unlock()
		}
		answer <- err
	})
	return <-answer
}

func (p *proxy) prompt(id json.RawMessage, s *session, blocks []json.RawMessage) {
	p.mu.Lock()
	content, err := s.compose(blocks)
	p.mu.Unlock()
	if err != nil {
		p.reply(id, nil, err)
		return
	}
	p.call("session/prompt", map[string]any{"sessionId": s.agent, "prompt": content}, func(res json.RawMessage, err *rpcError) {
		if err == errGone {
			return // the client sees that the agent ended
		}
		var r struct{ StopReason string }
		_ = json.Unmarshal(res, &r)
		over := err != nil && spoilt(err)
		p.mu.Lock()
		if over {
			s.drop()
		}
		if s.end(r.StopReason) { // Cline does so when its model refuses
			err = failure(contract.ACPInternalError, "%s ended its reply without a word.", p.a.o.Profile.Name)
		}
		p.mu.Unlock()
		if over { // the next prompt starts the agent again, with a new session of its own
			_ = p.Signal(syscall.SIGTERM)
		}
		p.reply(id, res, signIn(err))
	})
}

func (p *proxy) setMode(id json.RawMessage, s *session, mode string) {
	p.mu.Lock()
	offered := s.offers(mode)
	p.mu.Unlock()
	if !offered {
		p.reply(id, nil, failure(contract.ACPInvalidParams, "%s does not offer the mode %q here.", p.a.o.Profile.Name, mode))
		return
	}
	p.change(s, mode, func(err *rpcError) { p.reply(id, struct{}{}, err) })
}

// change puts the agent into a mode that it offers.
func (p *proxy) change(s *session, mode string, then func(*rpcError)) {
	p.mu.Lock()
	s.asked = mode
	option, was := s.option, s.mode
	p.mu.Unlock()
	done := func(_ json.RawMessage, err *rpcError) {
		p.mu.Lock()
		if s.asked = ""; err == nil {
			s.inMode(mode)
		}
		went := err != nil && s.mode == mode && mode != was
		p.mu.Unlock()
		if went { // it said so, and refuses all the same: the client has to know where it is
			u, _ := contract.Marshal(map[string]any{"sessionId": s.id, "update": map[string]string{"sessionUpdate": "current_mode_update", "currentModeId": mode}})
			p.toClient(message{Method: "session/update", Params: u})
		}
		then(err)
	}
	p.call("session/set_mode", map[string]string{"sessionId": s.agent, "modeId": mode}, func(res json.RawMessage, err *rpcError) {
		if err != nil && err.Code == contract.ACPMethodNotFound && option != "" {
			go p.call("session/set_config_option", map[string]string{"sessionId": s.agent, "configId": option, "value": mode}, done)
			return
		}
		done(res, err)
	})
}

// signIn turns an agent's own word for "no provider is set up" or for a refused key into ACP's sign-in error, which the
// runtime knows.
func signIn(err *rpcError) *rpcError {
	if err != nil && (noProvider(err) || noGooseProvider(err) || wrongKey(err)) {
		return failure(acpAuthRequired, "%s", err.Message)
	}
	return err
}
