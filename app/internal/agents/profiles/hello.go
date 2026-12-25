package profiles

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// AuthRequired is ACP's error of an agent that is not signed in.
const AuthRequired = -32000

// HelloOptions are how an agent is started for its hello, and for a sign-in through ACP.
type HelloOptions struct {
	// Argv is the whole command line, the agent's arguments for ACP included.
	Argv []string
	// Env is its environment, with HOME. A runner that is root starts it as the owner of that folder.
	Env []string
	// Version is Lunafold's own, for ACP's clientInfo.
	Version string
	// Log gets what the agent prints besides its answers; nil: nobody does.
	Log io.Writer
}

// HelloResult is what an agent says of itself (agent-profiles.md §11.4).
type HelloResult struct {
	Protocol int
	Version  string // of its agentInfo
	// Modes are those of its first session, the one it starts in first; without Asks.
	Modes []contract.ListedMode
	// SignIn are the ways to sign in that it named, but for one that Lunafold never uses.
	SignIn []contract.ListedSignIn
	// Opened: a first session opened. NeedsSignIn: the agent answered auth_required. An agent works when one of them is true:
	// initialize alone proves nothing, since a loader can answer it before the agent is there.
	Opened, NeedsSignIn bool
}

// Hello starts the agent in an empty folder, says hello, asks for a first session and stops it with all that it started. It
// sends no prompt and no authenticate, and takes at most agentHelloTimeoutMs. With an error the result has what the agent
// said before.
func Hello(ctx context.Context, o HelloOptions) (r HelloResult, err error) {
	ctx, cancel := context.WithTimeout(ctx, contract.AgentHelloTimeoutMs*time.Millisecond)
	defer cancel()
	c, err := connect(ctx, o)
	if err != nil {
		return r, err
	}
	defer c.close(false)
	if err := c.initialize(o.Version, &r); err != nil {
		return r, err
	}
	res, err := c.call("session/new", map[string]any{"cwd": c.cmd.Dir, "mcpServers": []any{}})
	if no, ok := errors.AsType[*contract.ACPError](err); ok && no.Code == AuthRequired {
		r.NeedsSignIn = true
		return r, nil
	}
	var session struct{ SessionID string }
	if _ = json.Unmarshal(res, &session); err == nil && session.SessionID == "" {
		err = errors.New("session/new returned no session id")
	}
	r.Opened, r.Modes = err == nil, ModesOf(res)
	return r, err
}

// ModesOf are the modes that an agent named in its answer to a start, as modes or as the config option for them, the one
// that the session is in first.
func ModesOf(res json.RawMessage) (modes []contract.ListedMode) {
	type value struct{ Value, Name string }
	var r struct {
		Modes struct {
			CurrentModeID  string
			AvailableModes []struct{ ID, Name string }
		}
		ConfigOptions []struct {
			ID, Category string
			CurrentValue any
			Options      []struct {
				value
				Options []value // of a group
			}
		}
	}
	_ = json.Unmarshal(res, &r) // a field of another shape counts as one the agent did not send
	current := r.Modes.CurrentModeID
	add := func(id, name string) {
		if id != "" {
			modes = append(modes, contract.ListedMode{ID: id, Name: cmp.Or(contract.OneLine(name, contract.DisplayNameMaxChars), id)})
		}
	}
	for _, m := range r.Modes.AvailableModes {
		add(m.ID, m.Name)
	}
	for _, o := range r.ConfigOptions {
		if len(r.Modes.AvailableModes) > 0 || o.Category != "mode" && (o.Category != "" || o.ID != "mode") {
			continue
		}
		current, _ = o.CurrentValue.(string)
		for _, v := range o.Options {
			add(v.Value, v.Name)
			for _, in := range v.Options {
				add(in.Value, in.Name)
			}
		}
	}
	if i := slices.IndexFunc(modes, func(m contract.ListedMode) bool { return m.ID == current }); i > 0 {
		first := modes[i]
		modes = slices.Insert(slices.Delete(modes, i, i+1), 0, first)
	}
	return modes
}

// UsableSignIn reports whether Lunafold can use a way to sign in.
func UsableSignIn(w contract.ListedSignIn) bool {
	for name := range w.Env {
		if contract.MovesTheProgram(name) {
			return false
		}
	}
	return w.ID != "" && slices.Contains([]string{contract.SignInAgent, contract.SignInTerminal, contract.SignInCommand}, w.Type)
}

// conn is a short connection to an agent, with one request at a time.
type conn struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   *bufio.Reader
	log   io.Writer
	ctx   context.Context
	kill  context.CancelFunc
	is    *running
	noise int
	last  int64
}

// running is an agent that startAgent started.
type running struct {
	look func()           // takes note of what it started; the last time is just before it is asked to end
	ask  func()           // asks it to end, as agents.md §2.3 says
	rest func(leave bool) // after its end: returns once nothing that it started is left, or with leave at once
}

// connect starts the agent in an empty folder, where no project has a say. close must follow.
func connect(ctx context.Context, o HelloOptions) (*conn, error) {
	dir, err := os.MkdirTemp("", "lunafold-hello-")
	if err != nil {
		return nil, fmt.Errorf("an empty folder: %w", err)
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	c := &conn{log: io.Discard}
	c.ctx, c.kill = context.WithCancel(ctx)
	c.cmd = exec.CommandContext(c.ctx, o.Argv[0], o.Argv[1:]...)
	c.cmd.Dir, c.cmd.Env = dir, append(slices.Clone(o.Env), "PWD="+dir)
	c.cmd.WaitDelay = contract.AgentExitWaitMs * time.Millisecond
	if o.Log != nil {
		c.log = &oneAtATime{w: o.Log}
		c.cmd.Stderr = c.log
	}
	var out io.ReadCloser
	if c.in, err = c.cmd.StdinPipe(); err == nil {
		out, err = c.cmd.StdoutPipe()
	}
	if err == nil {
		c.is, err = startAgent(c.cmd)
	}
	if err != nil {
		c.kill()
		_ = os.RemoveAll(dir)
		return nil, cause(err)
	}
	c.out = bufio.NewReader(io.LimitReader(out, contract.AgentHelloMaxBytes))
	context.AfterFunc(c.ctx, func() { _ = out.Close() }) // a child of the agent's can hold it open
	return c, nil
}

// close stops the agent as agents.md §2.3 says, with all that it started. With leave that may stay: a sign-in can have
// started the person's browser.
func (c *conn) close(leave bool) {
	defer os.RemoveAll(c.cmd.Dir)
	defer c.kill()
	c.is.look()
	_ = c.in.Close()
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, c.out) // it can still write, and would wait for a reader
	}()
	go func() {
		_ = c.cmd.Wait()
		close(ended)
	}()
	for _, step := range []struct {
		wait time.Duration
		then func()
	}{{contract.AgentExitWaitMs * time.Millisecond, c.is.ask}, {2 * time.Second, c.kill}} {
		select {
		case <-ended:
		case <-time.After(step.wait):
			step.then()
		}
	}
	<-ended
	c.is.rest(leave)
}

// call sends a request and reads until its answer. What the agent asks meanwhile is refused.
func (c *conn) call(method string, params any) (json.RawMessage, error) {
	c.last++
	id := c.last
	if err := c.send(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return nil, c.gone(method, err)
	}
	for {
		line, err := c.out.ReadBytes('\n')
		var m struct {
			JSONRPC, Method string
			ID              json.RawMessage
			Result          json.RawMessage
			Error           *contract.ACPError
		}
		frame := line[max(0, bytes.IndexByte(line, '{')):] // the end of a banner or a colour code can stand before it
		switch {
		case json.Unmarshal(frame, &m) != nil || m.JSONRPC != "2.0":
			_, _ = c.log.Write(line)
			if c.noise += len(line); c.noise > contract.AgentHelloNoiseMaxBytes {
				return nil, fmt.Errorf("%s: it prints other things than answers", method)
			}
		case m.Method != "" && m.ID != nil:
			_ = c.send(map[string]any{"id": m.ID, "error": map[string]any{"code": contract.ACPMethodNotFound, "message": "Method not found: " + m.Method}})
		case m.Method == "" && string(m.ID) == strconv.FormatInt(id, 10):
			if m.Error != nil && len(m.Error.Data) > 0 {
				return nil, fmt.Errorf("%w %.300s", m.Error, m.Error.Data) // many agents say only there what is wrong
			}
			if m.Error != nil {
				return nil, m.Error
			}
			return m.Result, nil
		}
		if err != nil {
			return nil, c.gone(method, err)
		}
	}
}

func (c *conn) send(m map[string]any) error {
	m["jsonrpc"] = "2.0"
	line, err := contract.Marshal(m)
	if err == nil {
		_, err = c.in.Write(append(line, '\n'))
	}
	return err
}

// gone says why no answer to method came.
func (c *conn) gone(method string, err error) error {
	switch {
	case errors.Is(c.ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("%s: no answer in time", method)
	case c.ctx.Err() != nil:
		return fmt.Errorf("%s: %w", method, c.ctx.Err())
	case errors.Is(err, io.EOF):
		return fmt.Errorf("%s: it ended without an answer", method)
	}
	return fmt.Errorf("%s: %w", method, cause(err))
}

// initialize says hello, as a client that has a terminal for a sign-in.
func (c *conn) initialize(version string, r *HelloResult) error {
	params := contract.NewAcpInitializeParams(version)
	params.ClientCapabilities.Auth.Terminal = true
	res, err := c.call("initialize", params)
	if err != nil {
		return err
	}
	var is struct {
		ProtocolVersion int
		AgentInfo       struct{ Version string }
		AuthMethods     []contract.ListedSignIn
	}
	_ = json.Unmarshal(res, &is) // a field of another shape counts as one the agent did not send
	r.Protocol, r.Version = is.ProtocolVersion, contract.OneLine(is.AgentInfo.Version, contract.DisplayNameMaxChars)
	if r.Protocol != contract.AcpProtocolVersion {
		return fmt.Errorf("it speaks version %d of ACP, Lunafold version %d", r.Protocol, contract.AcpProtocolVersion)
	}
	for _, w := range is.AuthMethods {
		w.Type, w.Name = cmp.Or(w.Type, contract.SignInAgent), cmp.Or(contract.OneLine(w.Name, contract.DisplayNameMaxChars), w.ID)
		if w.Type == contract.SignInAgent {
			w.Args, w.Env = nil, nil
		}
		if w.Type != contract.SignInCommand && UsableSignIn(w) { // that one is Lunafold's own word
			r.SignIn = append(r.SignIn, w)
		}
	}
	return nil
}

// oneAtATime is a writer for an agent's two outputs.
type oneAtATime struct {
	mu sync.Mutex
	w  io.Writer
}

func (o *oneAtATime) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.w.Write(p)
}
