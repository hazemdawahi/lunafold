package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// JSON-RPC 2.0 error codes (vendored ACP schema ErrorCode).
const (
	codeParseError     = -32700
	codeMethodNotFound = contract.ACPMethodNotFound
	codeInvalidParams  = contract.ACPInvalidParams
	codeInternalError  = contract.ACPInternalError
	codeNotFound       = contract.ACPResourceNotFound
)

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcOut struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id,omitempty"`
	Method  string    `json:"method,omitempty"`
	Params  any       `json:"params,omitempty"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func errorf(code int, format string, args ...any) *rpcError {
	return &rpcError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// agent serves one stdio connection.
type agent struct {
	in     io.Reader
	out    io.Writer
	getenv func(string) string
	cfgDir string

	wmu sync.Mutex // serializes writes to out

	programs // what fake:run and fake:mcp have started

	mu       sync.Mutex
	sessions map[string]*session
	pending  map[int64]chan rpcMessage
	nextID   int64
	hung     bool
	turns    sync.WaitGroup
	done     chan struct{} // closed when stdin ends
	exit     chan int      // fake:crash
	// afterReply runs after the current response is sent (serve goroutine only).
	afterReply func()
	other      *other // answers the requests instead (profiles.go)
}

// session is a session this process has open.
type session struct {
	id, cwd, mode string
	modes         []string // the ones it offers (sessionParams.offered)
	live          bool
	cancel        context.CancelFunc
	tr            *transcript
	ends          []string // of commands behind, not told to the model yet
}

func newAgent(in io.Reader, out io.Writer, getenv func(string) string) *agent {
	cfg := getenv("CLAUDE_CONFIG_DIR")
	if cfg == "" {
		cfg = filepath.Join(getenv("HOME"), ".claude")
	}
	return &agent{in: in, out: out, getenv: getenv, cfgDir: cfg, sessions: map[string]*session{},
		pending: map[int64]chan rpcMessage{}, done: make(chan struct{}), exit: make(chan int, 1)}
}

// serve handles input until stdin ends (exit 0: running turns and programs end first) or a fake:crash
// (exit 1). After fake:hang it ignores everything and never exits on its own.
func (a *agent) serve() int {
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		r := bufio.NewReaderSize(a.in, 1<<20)
		for {
			line, err := r.ReadBytes('\n')
			if len(strings.TrimSpace(string(line))) > 0 {
				lines <- line
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		select {
		case code := <-a.exit:
			return code
		case line, ok := <-lines:
			if !ok {
				return a.shutdown()
			}
			a.handle(line)
		}
	}
}

func (a *agent) shutdown() int {
	a.mu.Lock()
	hung := a.hung
	for _, s := range a.sessions {
		s.live = false // it starts no turn by itself any more
		if s.cancel != nil {
			s.cancel()
		}
	}
	a.mu.Unlock()
	if hung {
		select {} // stopped responding: only a signal ends the process
	}
	close(a.done)
	a.turns.Wait()
	a.endPrograms()
	return 0
}

func (a *agent) handle(line []byte) {
	var m rpcMessage
	if err := json.Unmarshal(line, &m); err != nil {
		a.send(rpcOut{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: errorf(codeParseError, "Parse error")})
		return
	}
	a.mu.Lock()
	if a.hung {
		a.mu.Unlock()
		return
	}
	if m.Method == "" { // an answer to one of our requests
		id, _ := strconv.ParseInt(string(m.ID), 10, 64)
		ch := a.pending[id]
		delete(a.pending, id)
		a.mu.Unlock()
		if ch != nil {
			ch <- m
		}
		return
	}
	a.mu.Unlock()
	isRequest := len(m.ID) > 0 && string(m.ID) != "null"
	if !isRequest {
		if m.Method == "session/cancel" {
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(m.Params, &p)
			a.cancelTurn(p.SessionID)
		}
		return
	}
	if m.Method == "session/prompt" {
		if err := a.prompt(m); err != nil {
			a.send(rpcOut{JSONRPC: "2.0", ID: m.ID, Error: err})
		}
		return
	}
	result, err := a.call(m)
	if err != nil {
		a.send(rpcOut{JSONRPC: "2.0", ID: m.ID, Error: err})
		return
	}
	a.send(rpcOut{JSONRPC: "2.0", ID: m.ID, Result: result})
	if f := a.afterReply; f != nil {
		a.afterReply = nil
		f()
	}
}

func (a *agent) send(m rpcOut) {
	a.mu.Lock()
	hung := a.hung
	a.mu.Unlock()
	if hung {
		return
	}
	b, err := contract.Marshal(m)
	if err != nil {
		b, _ = contract.Marshal(rpcOut{JSONRPC: "2.0", ID: m.ID, Error: errorf(codeInternalError, "encode: %v", err)})
	}
	a.wmu.Lock()
	defer a.wmu.Unlock()
	_, _ = a.out.Write(append(b, '\n'))
}

// notify sends session/update.
func (a *agent) notify(sid string, update map[string]any) {
	a.send(rpcOut{JSONRPC: "2.0", Method: "session/update", Params: map[string]any{"sessionId": sid, "update": update}})
}

// request sends an agent→client request and waits for the answer, the end of the turn or stdin.
func (a *agent) request(ctx context.Context, method string, params any) (json.RawMessage, bool) {
	a.mu.Lock()
	a.nextID++
	id := a.nextID
	ch := make(chan rpcMessage, 1)
	a.pending[id] = ch
	a.mu.Unlock()
	a.send(rpcOut{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	select {
	case m := <-ch:
		return m.Result, m.Error == nil
	case <-ctx.Done():
	case <-a.done:
	}
	a.mu.Lock()
	delete(a.pending, id)
	a.mu.Unlock()
	return nil, false
}

func uuidV4() string {
	var b [16]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// randomID is an Anthropic-style id: prefix + 24 hex characters.
func randomID(prefix string) string { return prefix + strings.ReplaceAll(uuidV4(), "-", "")[:24] }
