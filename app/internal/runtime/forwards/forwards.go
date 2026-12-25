// Package forwards is a laptop's end of forwarded ports (stream.md §12.4): it listens on loopback for every forward whose
// program runs on the machine, checks the requests of browsers, and joins what passes to the machine.
package forwards

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// API is what forwards ask of the router (routerapi.Client).
type API interface {
	CreateForward(context.Context, contract.CreateForwardRequest) (contract.Forward, error)
	DeleteForward(ctx context.Context, forwardID string) error
}

// Config configures the Forwards of a laptop.
type Config struct {
	Tunnel contract.PortTunnel
	API    API
	// Listening tells the router where this laptop listens (forward.listening) and waits for its ack.
	Listening func(context.Context, *contract.ForwardListeningMsg) error
	// Avoid are ports that a forward takes only when Open asks for it.
	Avoid  []int
	Clock  contract.Clock
	Logger *slog.Logger
}

// Forwards are the forwards of this laptop, as the router's last list has them.
type Forwards struct {
	cfg  Config
	news chan struct{} // Set got a list

	mu          sync.Mutex
	ctx         context.Context
	next        *contract.ForwardsChangedMsg // the list Run has not taken yet
	pausedUntil *int64
	all         map[string]*forward
	avoid       map[int]bool
	changed     chan struct{} // closed, and made anew, when Run took a list
	tasks       sync.WaitGroup
}

// forward is one forward of this laptop.
type forward struct {
	contract.Forward
	at        int // the port it listens on, 0: none
	listeners []net.Listener
	end       context.CancelFunc // of the connections that they took
	told      int                // the port the router knows
	telling   bool               // a message about it is on its way
	asked     bool               // a list that came meanwhile wants another one
	open      int                // connections
	used      time.Time          // when it last had one
}

// New returns the forwards of a laptop; nothing listens before Run and a list.
func New(cfg Config) *Forwards {
	if cfg.Clock == nil {
		cfg.Clock = contract.SystemClock
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	f := &Forwards{cfg: cfg, news: make(chan struct{}, 1), all: map[string]*forward{}, avoid: map[int]bool{}, changed: make(chan struct{})}
	for _, port := range cfg.Avoid {
		f.avoid[port] = true
	}
	return f
}

// Set takes the router's list of forwards (forwards.changed); it waits for nothing.
func (f *Forwards) Set(m contract.ForwardsChangedMsg) {
	f.mu.Lock()
	f.next = &m
	f.mu.Unlock()
	select {
	case f.news <- struct{}{}:
	default:
	}
}

// Run listens for the forwards until ctx ends.
func (f *Forwards) Run(ctx context.Context) error {
	f.mu.Lock()
	f.ctx = ctx
	f.mu.Unlock()
	for {
		timer := f.cfg.Clock.NewTimer(checkEvery)
		check := timer.C()
		if f.none() {
			check = nil // a laptop without forwards does not wake for them
		}
		select {
		case <-ctx.Done():
			timer.Stop()
			f.mu.Lock()
			for _, fw := range f.all {
				fw.stop()
			}
			f.mu.Unlock()
			f.tasks.Wait()
			return nil
		case <-f.news:
			f.take()
		case <-check:
			f.check()
		}
		timer.Stop()
	}
}

func (f *Forwards) none() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.all) == 0
}

// take makes the router's list the one of this laptop: a forward that is not in it is gone, one that waits listens on
// nothing, so that its port looks as if its program had stopped here (D-523).
func (f *Forwards) take() {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.next
	if f.next = nil; m == nil {
		return
	}
	f.pausedUntil = m.PausedUntil
	listed := map[string]bool{}
	for _, l := range m.Forwards {
		listed[l.ForwardID] = true
		fw := f.all[l.ForwardID]
		if fw == nil {
			fw = &forward{used: f.cfg.Clock.Now()}
			f.all[l.ForwardID] = fw
		}
		fw.Forward = l
		if l.State == contract.ForwardOpening || l.LocalPort != nil && *l.LocalPort != fw.at {
			// The router does not know where it listens, or heard an older port last. It answers every message with a list
			// that asks for all the others again: those are on their way.
			if fw.asked = fw.telling; !fw.telling {
				fw.told = 0
			}
		}
		f.listenLocked(fw)
	}
	for id, fw := range f.all {
		if !listed[id] {
			fw.stop()
			delete(f.all, id)
		}
	}
	close(f.changed)
	f.changed = make(chan struct{})
}

// check moves the forwards whose port a program of this computer took: it started without an error and would never get a
// connection. The connections from before end, or a browser would send that program's requests through them. And check
// ends the forwards that nobody used for forwardIdleCloseHours.
func (f *Forwards) check() {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.cfg.Clock.Now()
	for id, fw := range f.all {
		if fw.at != 0 && taken(fw.at) {
			fw.stop()
		}
		f.listenLocked(fw)
		if fw.open == 0 && now.Sub(fw.used) >= contract.ForwardIdleCloseHours*time.Hour {
			fw.used = now // when the router does not answer, it is asked again as late as this
			f.tasks.Go(func() { _ = f.cfg.API.DeleteForward(f.ctx, id) })
		}
	}
}

// listenLocked has fw listen when its state asks for it, else on nothing, and tells the router where.
func (f *Forwards) listenLocked(fw *forward) {
	if fw.State != contract.ForwardOpening && fw.State != contract.ForwardOpen {
		fw.stop()
		return
	}
	if fw.at == 0 {
		listeners, at, err := f.placeLocked(fw.LocalPort, fw.Port)
		if err != nil {
			f.cfg.Logger.Warn("forward does not listen", "forwardId", fw.ForwardID, "port", fw.Port, "error", err.Error())
			return
		}
		ctx, end := context.WithCancel(f.ctx)
		fw.at, fw.listeners, fw.end = at, listeners, end
		c := connection{f: f, fw: fw, ctx: ctx, machineID: fw.MachineID, port: fw.Port, at: at, web: new(atomic.Bool)}
		for _, l := range listeners {
			f.tasks.Go(func() { c.accept(l) })
		}
		f.cfg.Logger.Info("forward listens", "forwardId", fw.ForwardID, "port", fw.Port, "localPort", at)
	}
	f.tellLocked(fw)
}

// tellLocked tells the router where fw listens, one message at a time.
func (f *Forwards) tellLocked(fw *forward) {
	if fw.telling || fw.at == 0 || fw.told == fw.at {
		return
	}
	fw.told, fw.telling = fw.at, true
	msg := &contract.ForwardListeningMsg{ForwardID: fw.ForwardID, LocalPort: fw.at}
	f.tasks.Go(func() {
		err := f.cfg.Listening(f.ctx, msg)
		if err != nil {
			f.cfg.Logger.Info("forward.listening failed", "forwardId", msg.ForwardID, "code", string(contract.CodeOf(err)))
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		// Whatever fails ends with another list: after a new connection, or because the forward is gone. It may be here already.
		if err != nil && fw.asked {
			fw.told = 0
		}
		fw.telling, fw.asked = false, false
		f.tellLocked(fw) // or it listens elsewhere by now
	})
}

// stop ends the forward's listeners and connections.
func (fw *forward) stop() {
	if fw.at == 0 {
		return
	}
	for _, l := range fw.listeners {
		_ = l.Close()
	}
	fw.end()
	fw.at, fw.told = 0, 0
}

// placeLocked listens on the first port that is free here: the one from before, the machine's own, or the next higher one
// (D-524). A port that this user may not use counts as taken.
func (f *Forwards) placeLocked(before *int, port int) (listeners []net.Listener, at int, err error) {
	if before != nil && !f.avoid[*before] {
		if listeners, err = listen(*before); err == nil {
			return listeners, *before, nil
		}
	}
	for at = port; at <= 65535; at++ {
		if f.avoid[at] {
			err = syscall.EADDRINUSE
			continue
		}
		listeners, err = listen(at)
		if !errors.Is(err, syscall.EADDRINUSE) && !errors.Is(err, syscall.EACCES) {
			break
		}
	}
	return listeners, at, err
}

// listen listens on port at 127.0.0.1 and, where this computer has it, at ::1. Never at another address: that would open
// the machine's program to a network.
func listen(port int) ([]net.Listener, error) {
	if taken(port) {
		return nil, syscall.EADDRINUSE
	}
	v4, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return nil, err
	}
	v6, err := net.Listen("tcp6", "[::1]:"+strconv.Itoa(port))
	if errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT) {
		return []net.Listener{v4}, nil
	}
	if err != nil {
		_ = v4.Close()
		return nil, err
	}
	return []net.Listener{v4, v6}, nil
}

// Free tells whether a forward could listen on port here now.
func Free(port int) bool {
	listeners, err := listen(port)
	for _, l := range listeners {
		_ = l.Close()
	}
	return err == nil
}

// connection is what the connections of one forward's listeners need.
type connection struct {
	f         *Forwards
	fw        *forward
	ctx       context.Context
	machineID string
	port, at  int
	web       *atomic.Bool // its program answered a request as a web server does (checked)
}

func (c connection) accept(l net.Listener) {
	for {
		conn, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(ms(contract.ForwardAcceptRetryMs)) // no file descriptors left: the program tries again
			continue
		}
		c.f.tasks.Go(func() { c.serve(conn.(*net.TCPConn)) })
	}
}

// serve joins one connection to the machine, which is asked only once the first bytes passed the check: a refused request
// on a new connection costs the router nothing.
func (c connection) serve(conn *net.TCPConn) {
	c.f.count(c.fw, 1)
	defer c.f.count(c.fw, -1)
	defer conn.Close()
	defer context.AfterFunc(c.ctx, func() {
		_ = conn.SetLinger(0)
		_ = conn.Close()
	})()
	checked := newChecked(conn, c.at, c.web)
	if checked.first() != nil {
		return
	}
	if until, paused := c.f.paused(); paused {
		if checked.http.Load() {
			checked.answer(http.StatusServiceUnavailable, fmt.Sprintf("Lunafold paused this port until %s: the rest of today's free Cloudflare requests is for sync.",
				until.Local().Format("15:04")), fmt.Sprintf("Retry-After: %d\r\n", int(until.Sub(c.f.cfg.Clock.Now()).Seconds())+1))
		}
		return
	}
	_ = c.f.cfg.Tunnel.Connect(c.ctx, c.machineID, c.port, checked)
}

// count counts the connections of fw; one that is open counts as use.
func (f *Forwards) count(fw *forward, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fw.open += n
	fw.used = f.cfg.Clock.Now()
}

func (f *Forwards) paused() (until time.Time, paused bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pausedUntil == nil {
		return time.Time{}, false
	}
	until = time.UnixMilli(*f.pausedUntil)
	return until, f.cfg.Clock.Now().Before(until)
}

// Open opens a port of the machine here and returns the forward once this laptop listens for it, at the latest after
// ackTimeoutMs; at once while the forward waits for its program.
func (f *Forwards) Open(ctx context.Context, port int) (contract.Forward, error) {
	f.mu.Lock()
	delete(f.avoid, port)
	f.mu.Unlock()
	made, err := f.cfg.API.CreateForward(ctx, contract.CreateForwardRequest{Port: port})
	if err != nil {
		return made, err
	}
	late := f.cfg.Clock.NewTimer(ms(contract.AckTimeoutMs))
	defer late.Stop()
	for {
		f.mu.Lock()
		changed, at := f.changed, 0
		if fw := f.all[made.ForwardID]; fw != nil {
			f.toOwnPortLocked(fw)
			made, at = fw.Forward, fw.at
		}
		f.mu.Unlock()
		if at != 0 {
			made.LocalPort, made.State = &at, contract.ForwardOpen
			return made, nil
		}
		if made.State != contract.ForwardOpening && made.State != contract.ForwardOpen {
			return made, nil
		}
		select {
		case <-changed:
		case <-late.C():
			return made, nil
		case <-ctx.Done():
			return made, ctx.Err()
		}
	}
}

// toOwnPortLocked moves fw to the number that its port has on the machine when that is free by now: who stops the program
// that had it here and asks again gets it.
func (f *Forwards) toOwnPortLocked(fw *forward) {
	if fw.at == 0 || fw.at == fw.Port || !Free(fw.Port) {
		return
	}
	fw.stop()
	fw.LocalPort = nil
	f.listenLocked(fw)
}

// Close ends this laptop's forward to a port of the machine; not_found when there is none.
func (f *Forwards) Close(ctx context.Context, port int) error {
	f.mu.Lock()
	id := ""
	for _, fw := range f.all {
		if fw.Port == port {
			id = fw.ForwardID
		}
	}
	f.mu.Unlock()
	if id == "" {
		return contract.Errorf(contract.CodeNotFound, "port %d is not open", port)
	}
	if err := f.cfg.API.DeleteForward(ctx, id); err != nil && !contract.IsCode(err, contract.CodeNotFound) {
		return err
	}
	// The router's next list says the same; its port is free now.
	f.mu.Lock()
	defer f.mu.Unlock()
	if fw := f.all[id]; fw != nil {
		fw.stop()
		delete(f.all, id)
	}
	return nil
}
