// Package tools is `lunafold mcp`, a tool server over stdio. In a run of Lunafold's own an agent lists, reads, waits for and
// ends the commands that Lunafold keeps with it (contracts/jobs.md §7); no run gets it yet. On a computer it starts commands on
// the owner's other machines (§14).
package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
)

// Options are what the tool server works with.
type Options struct {
	// There serves the four tools of a computer (jobs.md §14) in the place of those of a session; Version is all that they need
	// beside it.
	There Source

	Store contract.JobStore
	// Failure is the byte at which the first line begins that has a failure behind the byte from (store.Store.Failure).
	// nil: new output that is too long to show is shown from its first byte.
	Failure func(ctx context.Context, jobID string, from int64) (int64, error)
	Run     *jobs.RunView // the caller
	NotKept bool          // the caller's own commands have no keeper
	Words   func() store.Words
	Clock   contract.Clock // nil: the real one
	Version string
	// Sleeping are the features that this version does not have (launch.md): the words of the tools offer none of them.
	Sleeping contract.Sleeping
}

// versions are the revisions of the Model Context Protocol whose form the answers have, the newest last. A client that
// asks for another one is offered the newest (modelcontextprotocol.io/specification, "Version Negotiation").
var versions = []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25"}

const (
	kept = "Commands you run here keep running after your reply ends, and all their output is kept. Run a long one with your own " +
		"background option, never with nohup, setsid or &. Do not cut its output with tail, head or grep: jobs_read gives you any part. " +
		"Start Python with -u, or its lines come late. "
	notKept      = "Commands of this space keep running when the agent changes, and their output is kept. "
	instructions = "If your task needs the result, call jobs_wait now. If not, say what is running and end your reply. You do not hear " +
		"when it ends; the owner does, if it fails or took long. Before a long command, call jobs_list: it may be running already."

	tools = `[{"name":"jobs_list","description":"Commands of this project that run now or ended in the last 7 days, whichever agent started them.",
"inputSchema":{"type":"object","properties":{}},"annotations":{"readOnlyHint":true}},
{"name":"jobs_read","description":"Read the output of a command: its last part, the part from a byte position, or the lines that hold a text.",
"inputSchema":{"type":"object","properties":{"id":{"type":"string"},"from":{"type":"integer"},"find":{"type":"string"}},"required":["id"]},
"annotations":{"readOnlyHint":true}},
{"name":"jobs_wait","description":"Wait for a running command. Comes back at its first failure, at its end, or after an hour, with the new output. Without an id it waits for every running command of this session.",
"inputSchema":{"type":"object","properties":{"id":{"type":"string"}}},"annotations":{"readOnlyHint":true}},
{"name":"jobs_stop","description":"End a command of this session and everything it started.",
"inputSchema":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}}]`
)

// server is the tool server of one agent.
type server struct {
	Options
	ctx   context.Context // of Serve
	calls sync.WaitGroup

	writing sync.Mutex
	out     io.Writer

	mu   sync.Mutex
	open map[string]context.CancelFunc // the calls that run, by the id of their request
	// gave is when jobs_wait last came back with output, ranOut how many of its calls ran out in this reply.
	gave   time.Time
	ranOut int
	client string // the name that the agent gave
}

// Serve answers what an agent asks on in, until in ends or ctx does.
func Serve(ctx context.Context, in io.Reader, out io.Writer, o Options) error {
	if o.Clock == nil {
		o.Clock = contract.SystemClock
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &server{Options: o, ctx: ctx, out: out, open: map[string]context.CancelFunc{}}
	defer s.calls.Wait()
	defer cancel()
	lines, ended := make(chan []byte), make(chan error, 1)
	go func() {
		for r := bufio.NewReader(in); ; {
			line, err := r.ReadBytes('\n')
			if len(bytes.TrimSpace(line)) > 0 {
				select {
				case lines <- line:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				ended <- err
				return
			}
		}
	}()
	for {
		select {
		case line := <-lines:
			s.handle(line)
		case err := <-ended:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		case <-ctx.Done():
			return nil
		}
	}
}

// message is one of JSON-RPC, in or out.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *server) send(m message) {
	m.JSONRPC = "2.0"
	b, err := contract.Marshal(m)
	if err != nil {
		return // nothing of ours fails to encode, and a line of the client's that does was never valid
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	_, _ = s.out.Write(append(b, '\n')) // when nobody reads any more, in ends too
}

func (s *server) handle(line []byte) {
	var m message
	if json.Unmarshal(line, &m) != nil {
		s.send(message{ID: json.RawMessage("null"), Error: &rpcError{-32700, "Parse error"}})
		return
	}
	if len(m.ID) == 0 { // a notification
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if m.Method == "notifications/cancelled" && json.Unmarshal(m.Params, &p) == nil {
			s.mu.Lock()
			defer s.mu.Unlock()
			if stop := s.open[string(p.RequestID)]; stop != nil {
				stop()
			}
		}
		return
	}
	switch m.Method {
	case "initialize":
		s.send(message{ID: m.ID, Result: s.initialize(m.Params)})
	case "ping":
		s.send(message{ID: m.ID, Result: struct{}{}})
	case "tools/list":
		s.send(message{ID: m.ID, Result: map[string]any{"tools": json.RawMessage(s.tools())}})
	case "tools/call":
		s.call(m)
	case "": // an answer, and this server asks nothing
	default: // also server/discover, with which newer clients begin: after this answer they go on with initialize
		s.send(message{ID: m.ID, Error: &rpcError{-32601, "Method not found"}})
	}
}

func (s *server) tools() string {
	if s.There != nil {
		return inThisVersion(s.Sleeping, thereTools)
	}
	return tools
}

func (s *server) initialize(params json.RawMessage) any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
		ClientInfo      struct {
			Name string `json:"name"`
		} `json:"clientInfo"`
	}
	_ = json.Unmarshal(params, &p)
	s.mu.Lock()
	s.client = contract.HardwareText(p.ClientInfo.Name)
	s.mu.Unlock()
	if !slices.Contains(versions, p.ProtocolVersion) {
		p.ProtocolVersion = versions[len(versions)-1]
	}
	text := kept + instructions
	if s.There != nil {
		text = inThisVersion(s.Sleeping, thereInstructions)
		if t, ok := s.There.(*There); ok && !t.BigFiles {
			text = strings.NewReplacer(withData, withoutData, resultsHome, resultsPlain).Replace(text)
		}
	} else if s.NotKept {
		text = notKept + instructions
	}
	return map[string]any{"protocolVersion": p.ProtocolVersion, "capabilities": map[string]any{"tools": struct{}{}},
		"serverInfo": map[string]string{"name": "lunafold", "version": s.Version}, "instructions": text}
}

// arguments are those of all tools.
type arguments struct {
	ID   string `json:"id"`
	From *int64 `json:"from"`
	Find string `json:"find"`

	Machine    string   `json:"machine"`
	Command    string   `json:"command"`
	Folder     string   `json:"folder"`
	Results    []string `json:"results"`
	WithoutEnv bool     `json:"without_env"`
	Live       bool     `json:"live"`
	OlderFiles bool     `json:"older_files"`
	Wait       bool     `json:"wait"`
}

// call runs a tool beside the others, so that it can be cancelled.
func (s *server) call(m message) {
	var p struct {
		Name      string    `json:"name"`
		Arguments arguments `json:"arguments"`
		Meta      struct {
			ProgressToken json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
	}
	bad := json.Unmarshal(m.Params, &p)
	alive := func(waited time.Duration) {
		if len(p.Meta.ProgressToken) > 0 {
			s.send(message{Method: "notifications/progress",
				Params: fmt.Appendf(nil, `{"progressToken":%s,"progress":%d}`, p.Meta.ProgressToken, waited/time.Second)})
		}
	}
	var tool func(context.Context) (result, error)
	fits := "id and find are texts, from is a whole number."
	switch {
	case s.There != nil:
		fits = "machine, command, folder and id are texts, results is a list of texts, without_env, live, older_files and wait are true or false, from is a whole number."
		tool = s.thereTool(p.Name, p.Arguments, p.Meta.ProgressToken)
	case p.Name == "jobs_list":
		tool = s.list
	case p.Name == "jobs_read":
		tool = func(ctx context.Context) (result, error) { return s.read(ctx, p.Arguments) }
	case p.Name == "jobs_wait":
		tool = func(ctx context.Context) (result, error) { return s.wait(ctx, p.Arguments.ID, alive) }
	case p.Name == "jobs_stop":
		tool = func(ctx context.Context) (result, error) { return s.stop(ctx, p.Arguments.ID) }
	}
	if tool == nil {
		s.send(message{ID: m.ID, Error: &rpcError{-32602, "Unknown tool: " + p.Name}})
		return
	}
	if bad != nil {
		tool = func(context.Context) (result, error) { return result{}, refusal("These arguments do not fit: " + fits) }
	}

	id := string(m.ID)
	ctx, stop := context.WithCancel(s.ctx)
	s.mu.Lock()
	s.open[id] = stop
	s.mu.Unlock()
	s.calls.Go(func() {
		defer func() {
			stop()
			s.mu.Lock()
			defer s.mu.Unlock()
			delete(s.open, id)
		}()
		r, err := tool(ctx)
		if ctx.Err() != nil {
			return // nobody waits for this answer any more, so nobody has read it
		}
		answer := map[string]any{}
		if err != nil {
			r, answer["isError"] = result{text: err.Error()}, true
		}
		answer["content"] = []map[string]string{{"type": "text", "text": r.text}}
		for _, n := range r.read { // before the answer: the next call may come at once, and begins where this one ended
			_ = s.Store.Seen(ctx, n.jobID, n.sessionID, n.seen) // else the agent gets it a second time
		}
		s.send(message{ID: m.ID, Result: answer})
	})
}
