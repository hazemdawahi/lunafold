package datapipe

import (
	"context"
	"io"
	"log/slog"
	"net"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Between is one side of a transfer between two computers (data-moves.md §5.8), over one tunnel of the router's that dial opens and
// that waits there for the other side. The receiver starts, as a laptop does on ssh, and the giver serves. Nobody opens a tunnel
// again: after a cut the router tells a new transfer, and what came stays.
type Between struct {
	Self   string
	Store  contract.DataStore
	Dial   func(ctx context.Context, peerID string) (net.Conn, error)
	Clock  contract.Clock // nil: the real one
	Logger *slog.Logger   // nil: none
}

// Run returns nil once the version is whole at the receiver. ctx ends it.
func (r Between) Run(ctx context.Context, t contract.DataTransfer) error {
	s := &Server{Self: r.Self, Store: r.Store, Clock: r.Clock, Logger: r.Logger,
		Transfer: func(id string) (contract.DataTransfer, bool) { return t, id == t.TransferID }}
	s.defaults()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	if t.From == r.Self {
		rwc, err := r.Dial(ctx, t.To) // the receiver comes a little later, or the router ends the transfer
		if err != nil {
			return err
		}
		return s.give(ctx, rwc)
	}
	late := s.Clock.NewTimer(openMax)
	defer late.Stop()
	opened := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-late.C():
			stop()
		case <-opened:
		case <-ctx.Done():
		}
	}()
	rwc, err := r.Dial(ctx, t.From)
	close(opened)
	<-watched
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if rwc != nil {
			rwc.Close()
		}
		return contract.NewError(contract.CodeUnavailable, "data pipe: the other computer does not come")
	}
	return r.take(ctx, rwc, t, s.Clock)
}

// take is the receiver's side.
func (r Between) take(ctx context.Context, rwc io.ReadWriteCloser, t contract.DataTransfer, clock contract.Clock) error {
	c := newConn(rwc, clock)
	c.batch = contract.DataRelayBatchBytes
	defer context.AfterFunc(ctx, func() { c.end(ctx.Err()) })()
	if err := NewPipe(PipeOptions{Self: r.Self, Store: r.Store, Clock: clock}).prove(ctx, c, t, openMax); err != nil {
		return c.fail(err)
	}
	if err := c.transfer(ctx, t, r.Self, r.Store, new(progress)); err != nil {
		return c.fail(err)
	}
	c.settle() // the giver closes once it has read that everything is here
	c.end(nil)
	return nil
}

// give is the giver's side.
func (s *Server) give(ctx context.Context, rwc io.ReadWriteCloser) error {
	c := newConn(rwc, s.Clock)
	defer c.end(nil)
	defer context.AfterFunc(ctx, func() { c.end(ctx.Err()) })()
	return s.one(ctx, c, openMax, func() {})
}
