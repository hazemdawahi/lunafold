package portproc

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/forwards"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/tunnel"
)

// start is the first line that the process reads.
type start struct {
	RouterURL string     `json:"routerUrl"`
	UserAgent string     `json:"userAgent"`
	LogLevel  slog.Level `json:"logLevel"`
	// Avoid are ports that no forward takes by itself (Ports.avoid).
	Avoid []int `json:"avoid"`
}

// ServeOptions are the parts that tests put in. HTTPClient is also that of the test switches.
type ServeOptions struct {
	HTTPClient *http.Client
	Clock      contract.Clock
	Logger     *slog.Logger // nil: lines of JSON to the standard error, which the daemon adds to its log
}

// Serve is the process: it listens for the forwards and keeps the tunnels, as the daemon says, until in or ctx ends. The
// token of this computer comes with the calls and is never an argument or in the environment, where others can read it.
func Serve(ctx context.Context, in io.Reader, out io.Writer, o ServeOptions) error {
	dec := json.NewDecoder(in)
	var s start
	if err := dec.Decode(&s); err != nil {
		return err
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: s.LogLevel}))
	}
	p := newPeer(dec, out)
	tunnels := tunnel.New(tunnel.Config{Role: contract.DeviceLaptop, RouterURL: s.RouterURL, UserAgent: s.UserAgent, HTTPClient: o.HTTPClient,
		Clock: o.Clock, Logger: o.Logger.With("component", "tunnel"),
		Token: func(ctx context.Context) (token string, err error) {
			err = p.call(ctx, "token", nil, &token)
			return token, err
		}})
	fws := forwards.New(forwards.Config{Tunnel: tunnels, API: api{p}, Avoid: s.Avoid, Clock: o.Clock, Logger: o.Logger.With("component", "forwards"),
		Listening: func(ctx context.Context, m *contract.ForwardListeningMsg) error {
			return p.call(ctx, "listening", m, nil)
		}})
	p.do = func(ctx context.Context, method string, value json.RawMessage) (any, error) {
		var list contract.ForwardsChangedMsg
		var port int
		switch method {
		case "list":
			if err := json.Unmarshal(value, &list); err != nil {
				return nil, err
			}
			tunnels.Set(list)
			fws.Set(list)
			return nil, nil
		case "drop":
			tunnels.Drop()
			return nil, nil
		case "open":
			if err := json.Unmarshal(value, &port); err != nil {
				return nil, err
			}
			return fws.Open(ctx, port)
		case "close":
			if err := json.Unmarshal(value, &port); err != nil {
				return nil, err
			}
			return nil, fws.Close(ctx, port)
		}
		return nil, contract.NewError(contract.CodeNotSupported, method)
	}
	ctx, end := context.WithCancel(ctx)
	var tasks sync.WaitGroup
	tasks.Go(func() { _ = tunnels.Run(ctx) })
	tasks.Go(func() { _ = fws.Run(ctx) })
	go func() { // a read of the standard input cannot be interrupted: after a signal the process ends without it
		_ = p.run(ctx)
		end()
	}()
	<-ctx.Done()
	tasks.Wait()
	return nil
}

// Inside runs Serve in this program, for a test of the daemon that has no program to start.
func Inside(o ServeOptions) func(context.Context) (*Process, error) {
	return func(ctx context.Context) (*Process, error) {
		in, toIn := io.Pipe()
		fromOut, out := io.Pipe()
		context.AfterFunc(ctx, func() { _ = toIn.Close() })
		go func() {
			_ = Serve(ctx, in, out, o)
			_ = out.Close()
		}()
		return &Process{In: toIn, Out: fromOut, Wait: func() bool { return false }}, nil
	}
}

// api asks the router through the daemon.
type api struct{ p *peer }

func (a api) CreateForward(ctx context.Context, r contract.CreateForwardRequest) (fw contract.Forward, err error) {
	err = a.p.call(ctx, "create", r, &fw)
	return fw, err
}

func (a api) DeleteForward(ctx context.Context, forwardID string) error {
	return a.p.call(ctx, "delete", forwardID, nil)
}
