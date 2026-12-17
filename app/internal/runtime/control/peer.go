package control

import (
	"context"
	"errors"
	"log/slog"
	"net"
)

// peer is the process at the other end of a control connection.
type peer struct {
	uid int
	pid int
}

type peerKey struct{}

type peerConn struct {
	net.Conn
	peer peer
}

// peerListener accepts only connections from processes of uid (config.md §3).
type peerListener struct {
	net.Listener
	uid int
	log *slog.Logger
}

func (l *peerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		p, err := peerOf(c)
		if err != nil || p.uid != l.uid {
			if l.log != nil {
				l.log.Warn("control socket: refused a connection from another user")
			}
			c.Close()
			continue
		}
		return &peerConn{Conn: c, peer: p}, nil
	}
}

var errNotUnix = errors.New("not a unix socket")

func peerOf(c net.Conn) (peer, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return peer{}, errNotUnix
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return peer{}, err
	}
	var p peer
	var perr error
	if err := raw.Control(func(fd uintptr) { p, perr = peerCred(int(fd)) }); err != nil {
		return peer{}, err
	}
	return p, perr
}

// tuiPID is the parent of the connected `lunafold hook` process: the terminal claude that ran
// the hook (agents.md §4.1). 0 when unknown.
func tuiPID(ctx context.Context) int64 {
	p, ok := ctx.Value(peerKey{}).(peer)
	if !ok || p.pid <= 0 {
		return 0
	}
	ppid, err := parentPID(p.pid)
	if err != nil || ppid <= 1 {
		return 0
	}
	return int64(ppid)
}
