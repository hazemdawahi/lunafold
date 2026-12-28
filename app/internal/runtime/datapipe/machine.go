package datapipe

import (
	"context"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// socketName is the runner's socket for the data pipe, in its state directory.
const socketName = "data.sock"

// Listen opens the socket on which the runner serves the pipe. As on the control socket, only the runner's own user gets in.
func Listen(stateDir string) (net.Listener, error) {
	return control.Listen(filepath.Join(stateDir, socketName))
}

// Server is the machine's end, inside the runner.
type Server struct {
	Self     string // this machine's deviceId
	Store    contract.DataStore
	Transfer func(id string) (contract.DataTransfer, bool) // what the router told this machine
	Clock    contract.Clock                                // nil: the real one
	Logger   *slog.Logger                                  // nil: none
}

func (s *Server) defaults() {
	if s.Clock == nil {
		s.Clock = contract.SystemClock
	}
	if s.Logger == nil {
		s.Logger = slog.New(slog.DiscardHandler)
	}
}

// Serve serves l until ctx ends, and returns when every transfer has saved what came.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	s.defaults()
	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	context.AfterFunc(ctx, func() { l.Close() })
	unproven := make(chan struct{}, contract.DataPipeUnprovenMax)
	for {
		nc, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case unproven <- struct{}{}:
			wg.Go(func() { s.serve(ctx, nc, sync.OnceFunc(func() { <-unproven })) })
		default:
			nc.Close() // whoever has a transfer proves it at once, and comes again
		}
	}
}

// serve does one transfer after another on a connection. It calls proven after the first proof, or when there is none.
func (s *Server) serve(ctx context.Context, rwc io.ReadWriteCloser, proven func()) {
	defer proven()
	c := newConn(rwc, s.Clock)
	defer c.end(nil)
	defer context.AfterFunc(ctx, func() { c.end(ctx.Err()) })()
	for within := openMax; s.one(ctx, c, within, proven) == nil; within = idleMax {
	}
}

// one does the next transfer on a connection, which begins within that time. After an error the connection is over.
func (s *Server) one(ctx context.Context, c *conn, within time.Duration, proven func()) error {
	var t contract.DataTransfer
	m, err := c.message(within)
	if err == nil {
		t, err = s.prove(c, m)
	}
	if err != nil {
		s.Logger.Debug("data pipe: no transfer", "code", contract.CodeOf(err)) // anybody with the key can say anything here
		return c.fail(err)
	}
	proven()
	err = c.transfer(ctx, t, s.Self, s.Store, new(progress))
	s.Logger.Info("data pipe: a transfer ended", "transferId", t.TransferID, "code", contract.CodeOf(err))
	if err != nil {
		return c.fail(err)
	}
	return nil
}

// prove answers a hello: the transfer it names, once the laptop has proven itself too.
func (s *Server) prove(c *conn, hello *contract.DataPipeMessage) (t contract.DataTransfer, err error) {
	if hello.Type != contract.DataPipeHello || hello.V == nil {
		return t, broken("a message before the hello")
	}
	if *hello.V != 1 {
		return t, contract.NewError(contract.CodeUnsupportedVersion, "data pipe: a later version")
	}
	t, ok := s.Transfer(hello.TransferID)
	if !ok || (t.From == s.Self) == (t.To == s.Self) {
		return t, contract.NewError(contract.CodeNotFound, "data pipe: no such transfer")
	}
	mine := newChallenge()
	mac, err := contract.DataPipeMAC(t.Secret, contract.DeviceMachine, t.TransferID, hello.Challenge, mine)
	if err != nil {
		return t, err
	}
	if err := c.send(contract.DataPipeMessage{Type: contract.DataPipeProof, Challenge: mine, Mac: mac}); err != nil {
		return t, err
	}
	m, err := c.message(openMax)
	if err != nil {
		return t, err
	}
	if mac, err = contract.DataPipeMAC(t.Secret, contract.DeviceLaptop, t.TransferID, hello.Challenge, mine); err != nil {
		return t, err
	}
	if err := checkProof(m, mac); err != nil {
		return t, err
	}
	c.prove()
	return t, nil
}

// Relay is `lunafold runner data-pipe`, which a laptop's key runs in the container: it copies its input to the runner's
// socket and the socket's bytes to its output, both unread, and ends with either.
func Relay(ctx context.Context, stateDir string, in io.Reader, out io.Writer) error {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", filepath.Join(stateDir, socketName))
	if err != nil {
		return contract.NewError(contract.CodeUnavailable, "the runner does not serve the data pipe")
	}
	defer c.Close()
	ended := make(chan error, 2)
	go func() {
		_, err := io.Copy(c, in)
		ended <- err
	}()
	go func() {
		_, err := io.Copy(out, c)
		ended <- err
	}()
	select {
	case err := <-ended:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
