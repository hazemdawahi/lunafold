// Package portproc keeps a laptop's forwarded ports in a process of their own (stream.md §12.4, D-524). Whoever wants a port
// for a program of his kills what has it, and agents do that all day: it must never hit the daemon, which syncs the files and
// runs the sessions of this computer. The daemon starts the process for the first forward and talks to it over its standard
// input and output, a line of JSON for each message.
package portproc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/forwards"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// Config configures the daemon's end.
type Config struct {
	// Start starts the process; it ends with ctx.
	Start                func(ctx context.Context) (*Process, error)
	RouterURL, UserAgent string
	LogLevel             slog.Level
	// Token, API and Listening are what the process asks the daemon for, which alone has the token and the connection to
	// the router (forwards.Config).
	Token     func(context.Context) (string, error)
	API       forwards.API
	Listening func(context.Context, *contract.ForwardListeningMsg) error
	Clock     contract.Clock
	Logger    *slog.Logger
}

// Process is one that runs.
type Process struct {
	PID int // 0: it runs inside this program
	In  io.Writer
	Out io.Reader // ends with the process
	// Wait tells, once Out has ended, whether somebody ended the process: it did not fail by itself.
	Wait func() (killed bool)
}

// Command starts `<program> daemon ports`. Its log goes to log.
func Command(program string, log io.Writer) func(context.Context) (*Process, error) {
	return func(ctx context.Context) (*Process, error) {
		cmd := proc.Command(ctx, program, "daemon", "ports")
		cmd.Stderr = log
		in, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		cmd.Cancel = in.Close // it ends with its input
		cmd.WaitDelay = contract.PortProcessStopMs * time.Millisecond
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return &Process{PID: cmd.Process.Pid, In: in, Out: out, Wait: func() bool {
			_ = cmd.Wait()
			return cmd.ProcessState.ExitCode() <= 0 // a signal that it did not catch, or one that it did
		}}, nil
	}
}

// Ports are the forwarded ports of this laptop as the daemon sees them.
type Ports struct {
	cfg    Config
	wanted chan struct{} // somebody needs the process

	mu      sync.Mutex
	list    contract.ForwardsChangedMsg // the router's last list
	dropped bool                        // the connection that brought it ended
	peer    *peer                       // the process, nil: none runs
	end     context.CancelFunc          // of it
	started chan struct{}               // closed, and made anew, when one does
	at      map[string]int              // where it listens, by forward
	// avoid are the ports that the process had when somebody killed it: he wants one of them, and nobody can tell which. The
	// forwards take other ones until the owner opens them again.
	avoid map[int]bool
}

// New returns the ports of a laptop; no process runs before Run and a list with a forward, or Open.
func New(cfg Config) *Ports {
	if cfg.Clock == nil {
		cfg.Clock = contract.SystemClock
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &Ports{cfg: cfg, wanted: make(chan struct{}, 1), started: make(chan struct{}), at: map[string]int{}, avoid: map[int]bool{}}
}

// Set takes the router's list of forwards (forwards.changed).
func (h *Ports) Set(m contract.ForwardsChangedMsg) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.list, h.dropped = m, false
	h.tellLocked()
}

// Drop says that this device's connection to the router ended, and its tunnels with it.
func (h *Ports) Drop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dropped = true
	h.sayLocked("drop", nil)
}

// tellLocked gives the process the last list, or has one started for it.
func (h *Ports) tellLocked() {
	if h.peer == nil && len(h.list.Forwards) > 0 {
		h.want()
	}
	h.sayLocked("list", h.list)
}

// sayLocked tells the process something, if one runs. One that is stuck ends, and the next one gets the last list. Any other
// error says that it is gone already: Run hears that by itself, and that it was not this program that ended it.
func (h *Ports) sayLocked(method string, value any) {
	if h.peer != nil && errors.Is(h.peer.send(frame{Method: method}, value), os.ErrDeadlineExceeded) {
		h.end()
	}
}

func (h *Ports) want() {
	select {
	case h.wanted <- struct{}{}:
	default:
	}
}

// Run keeps the process, once it is needed, until ctx ends.
func (h *Ports) Run(ctx context.Context) error {
	for attempt := 0; ; attempt++ {
		select {
		case <-ctx.Done():
			return nil
		case <-h.wanted:
		}
		since := h.cfg.Clock.Now()
		killed, err := h.process(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if killed || h.cfg.Clock.Now().Sub(since) >= time.Minute {
			attempt = 0
		}
		h.cfg.Logger.Warn("the process that holds the ports ended", "killed", killed, "error", err)
		h.mu.Lock()
		for _, f := range h.list.Forwards {
			if at := h.at[f.ForwardID]; killed && at != 0 && f.State != contract.ForwardWaiting {
				h.avoid[at] = true
			}
		}
		clear(h.at)
		h.tellLocked()
		h.mu.Unlock()
		pause := h.cfg.Clock.NewTimer(wsclient.Backoff(attempt))
		select {
		case <-ctx.Done():
		case <-pause.C():
		}
		pause.Stop()
	}
}

// process runs one until it ends.
func (h *Ports) process(ctx context.Context) (killed bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	run, err := h.cfg.Start(ctx)
	if err != nil {
		return false, err
	}
	h.cfg.Logger.Info("a process holds the ports", "pid", run.PID)
	p := newPeer(json.NewDecoder(run.Out), run.In)
	p.do = h.do
	h.mu.Lock()
	line, _ := json.Marshal(start{RouterURL: h.cfg.RouterURL, UserAgent: h.cfg.UserAgent, LogLevel: h.cfg.LogLevel, Avoid: slices.Sorted(maps.Keys(h.avoid))})
	_, _ = run.In.Write(append(line, '\n'))
	h.peer, h.end = p, cancel
	h.tellLocked()
	if h.dropped {
		h.sayLocked("drop", nil)
	}
	close(h.started)
	h.started = make(chan struct{})
	h.mu.Unlock()
	_ = p.run(ctx)
	h.mu.Lock()
	h.peer = nil
	h.mu.Unlock()
	return run.Wait() && ctx.Err() == nil, nil
}

// do is what the process asks for.
func (h *Ports) do(ctx context.Context, method string, value json.RawMessage) (any, error) {
	switch method {
	case "token":
		return h.cfg.Token(ctx)
	case "listening":
		m := new(contract.ForwardListeningMsg)
		if err := json.Unmarshal(value, m); err != nil {
			return nil, err
		}
		h.listens(m.ForwardID, m.LocalPort)
		return nil, h.cfg.Listening(ctx, m)
	case "create":
		var r contract.CreateForwardRequest
		if err := json.Unmarshal(value, &r); err != nil {
			return nil, err
		}
		return h.cfg.API.CreateForward(ctx, r)
	case "delete":
		var id string
		if err := json.Unmarshal(value, &id); err != nil {
			return nil, err
		}
		return nil, h.cfg.API.DeleteForward(ctx, id)
	}
	return nil, contract.NewError(contract.CodeNotSupported, method)
}

func (h *Ports) listens(forwardID string, at int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.at[forwardID] = at
}

// Open is forwards.Forwards.Open.
func (h *Ports) Open(ctx context.Context, port int) (fw contract.Forward, err error) {
	h.mu.Lock()
	delete(h.avoid, port)
	h.mu.Unlock()
	if err = h.call(ctx, "open", port, &fw); err == nil && fw.LocalPort != nil {
		h.listens(fw.ForwardID, *fw.LocalPort)
	}
	return fw, err
}

// Close is forwards.Forwards.Close.
func (h *Ports) Close(ctx context.Context, port int) error {
	h.mu.Lock()
	none := h.peer == nil && len(h.list.Forwards) == 0
	h.mu.Unlock()
	if none {
		return contract.Errorf(contract.CodeNotFound, "port %d is not open", port)
	}
	return h.call(ctx, "close", port, nil)
}

// call asks the process, which starts for it when none runs.
func (h *Ports) call(ctx context.Context, method string, value, result any) error {
	late := h.cfg.Clock.NewTimer(contract.AckTimeoutMs * time.Millisecond)
	defer late.Stop()
	for {
		h.mu.Lock()
		p, started := h.peer, h.started
		h.mu.Unlock()
		if p != nil {
			return p.call(ctx, method, value, result)
		}
		h.want()
		select {
		case <-started:
		case <-late.C():
			return errGone
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
