// Package acp is the hand-written ACP client (agents.md §2.4): newline-delimited JSON-RPC 2.0
// over the adapter's stdio, with no line-length limit.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	methodInitialize        = "initialize"
	methodSessionNew        = "session/new"
	methodSessionResume     = "session/resume"
	methodSessionPrompt     = "session/prompt"
	methodSessionCancel     = "session/cancel"
	methodSessionSetMode    = "session/set_mode"
	methodSessionClose      = "session/close"
	methodSessionUpdate     = "session/update"
	methodRequestPermission = "session/request_permission"
	methodElicitationCreate = "elicitation/create"
)

var (
	cancelledPermission  = json.RawMessage(`{"outcome":"cancelled"}`)
	cancelledElicitation = json.RawMessage(`{"action":"cancel"}`)
)

// message is one JSON-RPC frame in either direction.
type message struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  json.RawMessage  `json:"result,omitempty"`
	Error   *rpcError        `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type response struct {
	result json.RawMessage
	err    error
}

// openRequest is an agent→client request being answered.
type openRequest struct {
	id        json.RawMessage
	method    string
	sessionID string
	cancel    context.CancelFunc
}

// Client is a contract.ACPClient for one adapter process.
type Client struct {
	in      io.WriteCloser
	handler contract.ACPHandler
	log     *slog.Logger

	writeMu sync.Mutex

	mu       sync.Mutex
	nextID   int64
	pending  map[int64]chan response
	open     map[string]*openRequest // key: raw JSON id of the agent request
	prompts  map[string]*runningPrompt
	closed   bool
	dead     error // set when stdout ends
	done     chan struct{}
	inflight sync.WaitGroup
}

var _ contract.ACPClient = (*Client)(nil)

// runningPrompt is a session/prompt written to the agent that has not returned yet (key: session id).
type runningPrompt struct {
	cancelled bool // Cancel sent session/cancel after it was written
}

// New starts reading out; h serves the agent's requests and notifications.
func New(in io.WriteCloser, out io.Reader, h contract.ACPHandler, log *slog.Logger) *Client {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	c := &Client{in: in, handler: h, log: log, pending: map[int64]chan response{}, open: map[string]*openRequest{},
		prompts: map[string]*runningPrompt{}, done: make(chan struct{})}
	go c.read(out)
	return c
}

// Done is closed when the agent's stdout ended; Err tells why.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err is agent_crashed (or nil while running).
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dead
}

func (c *Client) read(out io.Reader) {
	r := bufio.NewReaderSize(out, 1<<20)
	var readErr error
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 { // no string copy: lines can be 24 MB+
			c.handleLine(line)
		}
		if err != nil {
			readErr = err
			break
		}
	}
	msg := "agent process ended"
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		msg += ": " + readErr.Error()
	}
	dead := contract.NewError(contract.CodeAgentCrashed, msg)
	c.mu.Lock()
	c.dead = dead
	pend := c.pending
	c.pending = map[int64]chan response{}
	opens := c.open
	c.open = map[string]*openRequest{}
	c.mu.Unlock()
	for _, ch := range pend {
		ch <- response{err: dead}
	}
	for _, o := range opens {
		o.cancel()
	}
	close(c.done)
}

func (c *Client) handleLine(line []byte) {
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		c.log.Warn("acp: unparsable line from agent", "bytes", len(line))
		return
	}
	switch {
	case m.Method != "" && m.ID != nil:
		c.serveRequest(m)
	case m.Method != "":
		c.serveNotification(m)
	case m.ID != nil:
		var id int64
		if err := json.Unmarshal(*m.ID, &id); err != nil {
			return
		}
		c.mu.Lock()
		ch, ok := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if !ok {
			return
		}
		if m.Error != nil {
			ch <- response{err: &contract.ACPError{Code: m.Error.Code, Message: m.Error.Message, Data: m.Error.Data}}
			return
		}
		ch <- response{result: m.Result}
	}
}

func (c *Client) serveNotification(m message) {
	if m.Method != methodSessionUpdate {
		return
	}
	var p struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil || len(p.Update) == 0 {
		return
	}
	c.handler.SessionUpdate(p.SessionID, contract.AcpSessionUpdate(p.Update))
}

func (c *Client) serveRequest(m message) {
	id := *m.ID
	switch m.Method {
	case methodRequestPermission, methodElicitationCreate:
	default:
		// fs/*, terminal/* and anything else: not offered (agents.md §2.4).
		c.writeError(id, contract.ACPMethodNotFound, "Method not found: "+m.Method)
		return
	}
	var p struct {
		SessionID string                         `json:"sessionId"`
		ToolCall  json.RawMessage                `json:"toolCall"`
		Options   []contract.AcpPermissionOption `json:"options"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		c.writeError(id, contract.ACPInvalidParams, err.Error())
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	key := string(id)
	c.mu.Lock()
	if c.closed || c.dead != nil {
		c.mu.Unlock()
		cancel()
		c.answerCancelled(id, m.Method)
		return
	}
	c.open[key] = &openRequest{id: id, method: m.Method, sessionID: p.SessionID, cancel: cancel}
	c.inflight.Add(1)
	c.mu.Unlock()
	go func() {
		defer c.inflight.Done()
		defer cancel()
		var result json.RawMessage
		var err error
		if m.Method == methodRequestPermission {
			var outcome contract.AcpRequestPermissionOutcome
			outcome, err = c.handler.RequestPermission(ctx, p.SessionID, contract.AcpToolCallUpdate(p.ToolCall), p.Options)
			if err == nil && ctx.Err() == nil && len(outcome) > 0 {
				result, err = contract.Marshal(map[string]json.RawMessage{"outcome": json.RawMessage(outcome)})
			}
		} else {
			var resp contract.AcpCreateElicitationResponse
			resp, err = c.handler.CreateElicitation(ctx, m.Params)
			if err == nil && ctx.Err() == nil && len(resp) > 0 {
				result = json.RawMessage(resp)
			}
		}
		c.mu.Lock()
		_, stillOpen := c.open[key]
		delete(c.open, key)
		c.mu.Unlock()
		if !stillOpen {
			return // answered cancelled by Cancel or Close already
		}
		if result == nil {
			c.answerCancelled(id, m.Method)
			return
		}
		c.writeResult(id, result)
	}()
}

func (c *Client) answerCancelled(id json.RawMessage, method string) {
	if method == methodRequestPermission {
		c.writeResult(id, json.RawMessage(`{"outcome":`+string(cancelledPermission)+`}`))
		return
	}
	c.writeResult(id, cancelledElicitation)
}

// cancelOpen answers the open agent requests of sessionID ("" = all) cancelled.
func (c *Client) cancelOpen(sessionID string) {
	c.mu.Lock()
	var cancelled []*openRequest
	for k, o := range c.open {
		if sessionID == "" || o.sessionID == sessionID {
			cancelled = append(cancelled, o)
			delete(c.open, k)
		}
	}
	c.mu.Unlock()
	for _, o := range cancelled {
		o.cancel()
		c.answerCancelled(o.id, o.method)
	}
}

func (c *Client) writeResult(id json.RawMessage, result json.RawMessage) {
	_ = c.write(message{JSONRPC: "2.0", ID: &id, Result: result})
}

func (c *Client) writeError(id json.RawMessage, code int, msg string) {
	_ = c.write(message{JSONRPC: "2.0", ID: &id, Error: &rpcError{Code: code, Message: msg}})
}

func (c *Client) write(m message) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := c.in.Write(data); err != nil {
		return contract.NewError(contract.CodeAgentCrashed, "write to agent failed: "+err.Error())
	}
	return nil
}

// call sends a request and waits for the response.
func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.callNotify(ctx, method, params, nil)
}

// callNotify is call with a hook that runs once the request was written.
func (c *Client) callNotify(ctx context.Context, method string, params any, written func(error)) (json.RawMessage, error) {
	notify := func(err error) {
		if written != nil {
			written(err)
			written = nil
		}
	}
	raw, err := contract.Marshal(params)
	if err != nil {
		notify(err)
		return nil, err
	}
	c.mu.Lock()
	if c.dead != nil {
		err := c.dead
		c.mu.Unlock()
		notify(err)
		return nil, err
	}
	if c.closed {
		c.mu.Unlock()
		err := contract.NewError(contract.CodeAgentCrashed, "acp client closed")
		notify(err)
		return nil, err
	}
	c.nextID++
	id := c.nextID
	ch := make(chan response, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	idRaw := json.RawMessage(fmt.Sprint(id))
	if err := c.write(message{JSONRPC: "2.0", ID: &idRaw, Method: method, Params: raw}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		notify(err)
		return nil, err
	}
	notify(nil)
	select {
	case r := <-ch:
		return r.result, r.err
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *Client) notify(method string, params any) error {
	raw, err := contract.Marshal(params)
	if err != nil {
		return err
	}
	if e := c.Err(); e != nil {
		return e
	}
	return c.write(message{JSONRPC: "2.0", Method: method, Params: raw})
}

// Initialize sends initialize with the contract's params.
func (c *Client) Initialize(ctx context.Context, params contract.AcpInitializeParams) (json.RawMessage, error) {
	return c.call(ctx, methodInitialize, params)
}

type sessionParams struct {
	SessionID  string            `json:"sessionId,omitempty"`
	Cwd        string            `json:"cwd"`
	McpServers []json.RawMessage `json:"mcpServers"`
}

// NewSession is session/new {cwd, mcpServers: []}.
func (c *Client) NewSession(ctx context.Context, cwd string) (string, json.RawMessage, error) {
	res, err := c.call(ctx, methodSessionNew, sessionParams{Cwd: cwd, McpServers: []json.RawMessage{}})
	if err != nil {
		return "", nil, err
	}
	var out struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(res, &out); err != nil || out.SessionID == "" {
		return "", res, contract.NewError(contract.CodeAgentStartFailed, "session/new returned no sessionId")
	}
	return out.SessionID, res, nil
}

// ResumeSession is session/resume {sessionId, cwd, mcpServers: []}.
func (c *Client) ResumeSession(ctx context.Context, sessionID, cwd string) (json.RawMessage, error) {
	return c.call(ctx, methodSessionResume, sessionParams{SessionID: sessionID, Cwd: cwd, McpServers: []json.RawMessage{}})
}

// Prompt runs one turn. If ctx ends first, session/cancel is sent (unless Cancel already sent one
// for this turn: one per turn, agents.md §2.3) and ctx's error returned.
func (c *Client) Prompt(ctx context.Context, sessionID string, content []contract.AcpContentBlock) (string, error) {
	return c.PromptNotify(ctx, sessionID, content, nil)
}

// PromptNotify is Prompt; written runs once session/prompt was written to the agent (the
// session.prompt ack point, stream.md §5) or failed to be.
func (c *Client) PromptNotify(ctx context.Context, sessionID string, content []contract.AcpContentBlock, written func(error)) (string, error) {
	if content == nil {
		content = []contract.AcpContentBlock{}
	}
	run := &runningPrompt{}
	res, err := c.callNotify(ctx, methodSessionPrompt, map[string]any{"sessionId": sessionID, "prompt": content}, func(err error) {
		if err == nil {
			// Only now: a Cancel written before the prompt does not cancel this turn.
			c.mu.Lock()
			c.prompts[sessionID] = run
			c.mu.Unlock()
		}
		if written != nil {
			written(err)
		}
	})
	c.mu.Lock()
	if c.prompts[sessionID] == run {
		delete(c.prompts, sessionID)
	}
	cancelled := run.cancelled
	c.mu.Unlock()
	if err != nil {
		if ctx.Err() != nil && !cancelled {
			_ = c.Cancel(sessionID)
		}
		return "", err
	}
	var out struct {
		StopReason string `json:"stopReason"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return "", contract.NewError(contract.CodeInternal, "session/prompt result: "+err.Error())
	}
	return out.StopReason, nil
}

// Cancel sends session/cancel and answers the session's open requests cancelled (ACP MUST).
func (c *Client) Cancel(sessionID string) error {
	c.mu.Lock()
	if run := c.prompts[sessionID]; run != nil {
		run.cancelled = true
	}
	c.mu.Unlock()
	err := c.notify(methodSessionCancel, map[string]string{"sessionId": sessionID})
	c.cancelOpen(sessionID)
	return err
}

// SetMode is session/set_mode.
func (c *Client) SetMode(ctx context.Context, sessionID, modeID string) error {
	_, err := c.call(ctx, methodSessionSetMode, map[string]string{"sessionId": sessionID, "modeId": modeID})
	return err
}

// CloseSession is session/close.
func (c *Client) CloseSession(ctx context.Context, sessionID string) error {
	_, err := c.call(ctx, methodSessionClose, map[string]string{"sessionId": sessionID})
	return err
}

// Close answers open agent requests cancelled and closes the agent's stdin.
func (c *Client) Close() error {
	c.cancelOpen("")
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.in.Close()
}
