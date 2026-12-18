package wrapper

import (
	"context"
	"encoding/json"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// session is one registered wrapper: the current claude child, the daemon's event stream and the
// terminal.
type session struct {
	o    *Options
	tty  *terminal
	exit chan int // claude ended on its own: the wrapper's exit code

	mu     sync.Mutex
	id     string
	sid    string
	holder *string // the device the last lease_lost or return's stop named ("": none ran it); nil: none named
	cur    *child
	// stopped is the reason of the stop that ended claude ("" while it runs, or until a restart):
	// a registration again sends it, so its daemon asks no lease and finishes a return (reregister).
	stopped string

	outMu sync.Mutex // child output and banners
}

func newSession(o *Options, id, sid string) *session {
	return &session{o: o, id: id, sid: sid, tty: newTerminal(o.In), exit: make(chan int, 1)}
}

func (s *session) run(ctx context.Context) int {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer onHangup(cancel)()
	defer s.unregister()
	s.tty.raw()
	defer s.tty.restore()
	stopResize := s.tty.onResize(func() {
		if c := s.current(); c != nil {
			s.tty.resize(c.pty)
		}
	})
	defer stopResize()
	go s.forwardInput()
	if err := s.start(s.o.Args); err != nil {
		s.tty.restore()
		say(s.o.Err, "Lunafold: cannot start claude: "+err.Error())
		return 127
	}
	go s.follow(ctx)
	select {
	case code := <-s.exit:
		return code
	case <-ctx.Done():
		if c := s.current(); c != nil {
			c.terminate(s.o.ExitWait)
		}
		return 130
	}
}

// onHangup cancels the wrapper when its terminal closes (SIGHUP; the default action would end it at
// once): it then ends claude and unregisters, so the daemon no longer takes the session as open in
// this terminal. A wrapper started with SIGHUP ignored (nohup) keeps ignoring it. The returned func
// stops listening; it runs after the unregister, so a second SIGHUP cannot cut that short.
func onHangup(cancel context.CancelFunc) func() {
	if signal.Ignored(syscall.SIGHUP) {
		return func() {}
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		select {
		case <-ch:
			cancel()
		case <-done:
		}
	}()
	return func() {
		signal.Stop(ch)
		close(done)
	}
}

func (s *session) current() *child {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

func (s *session) start(args []string) error {
	c, err := startChild(s.o, args, s.tty.size(), s.output, s.exited)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cur = c
	s.mu.Unlock()
	s.report("started", c)
	close(c.reported)
	return nil
}

// exited runs once claude ended; one the wrapper did not end makes the wrapper exit.
func (s *session) exited(c *child) {
	<-c.reported
	s.report("exited", c)
	s.mu.Lock()
	if s.cur == c {
		s.cur = nil
	}
	s.mu.Unlock()
	if !c.ending.Load() {
		select {
		case s.exit <- c.code:
		default:
		}
	}
}

func (s *session) report(state string, c *child) {
	r := contract.WrapperStateReport{ChildPID: int64(c.pid()), State: state}
	s.mu.Lock()
	id := s.id
	if s.sid != "" {
		sid := s.sid
		r.SessionID = &sid
	}
	s.mu.Unlock()
	if state == "exited" {
		code := int64(c.code)
		r.ExitCode = &code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.o.Daemon.WrapperState(ctx, id, r)
}

func (s *session) unregister() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s.mu.Lock()
	id := s.id
	s.mu.Unlock()
	_ = s.o.Daemon.UnregisterWrapper(ctx, id)
}

func (s *session) output(p []byte) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	_, _ = s.o.Out.Write(p)
}

// banner prints between child output frames (config.md §3 banner).
func (s *session) banner(text string) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	say(s.o.Out, text)
}

// forwardInput copies the terminal to the current child for the wrapper's whole life (one reader,
// so no keystroke goes to a child that is gone); input while no child runs is dropped.
func (s *session) forwardInput() {
	if s.o.In == nil {
		return
	}
	buf := make([]byte, 4096)
	for {
		n, err := s.o.In.Read(buf)
		if n > 0 {
			if c := s.current(); c != nil {
				c.write(buf[:n])
			}
		}
		if err != nil {
			return
		}
	}
}

// follow reads the wrapper's events, reconnecting on EOF; a daemon that forgot the wrapper (it
// restarted) gets a new registration.
func (s *session) follow(ctx context.Context) {
	for {
		s.mu.Lock()
		id := s.id
		s.mu.Unlock()
		err := s.o.Daemon.Stream(ctx, "/v1/wrapper/"+id+"/events", func(event string, data []byte) error {
			s.handle(ctx, contract.WrapperEventName(event), data)
			return nil
		})
		if ctx.Err() != nil {
			return
		}
		if contract.IsCode(err, contract.CodeNotFound) {
			s.reregister(ctx)
		}
		t := time.NewTimer(s.o.RetryEvery)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

func (s *session) reregister(ctx context.Context) {
	hello := contract.WrapperHello{PID: int64(s.o.PID), Cwd: s.o.Cwd, Argv: append([]string{"claude"}, s.o.Args...)}
	s.mu.Lock()
	if s.stopped != "" && s.sid != "" {
		// A stop ended claude: the terminal still has the session open, and the new daemon restarts it
		// or gives it the stale text when that stop was a return's (config.md §3 WrapperHello).
		sid := s.sid
		hello.SessionID, hello.Stopped = &sid, s.stopped
	}
	s.mu.Unlock()
	id, err := s.o.Daemon.RegisterWrapper(ctx, hello)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.id = id
	c := s.cur
	s.mu.Unlock()
	if c != nil {
		s.report("started", c)
	}
}

func (s *session) handle(ctx context.Context, name contract.WrapperEventName, data []byte) {
	switch name {
	case contract.WrapperEventSession:
		var ev contract.WrapperSessionEvent
		if json.Unmarshal(data, &ev) == nil && ev.SessionID != "" {
			s.mu.Lock()
			s.sid = ev.SessionID
			s.mu.Unlock()
		}
	case contract.WrapperEventBanner:
		var ev contract.WrapperBannerEvent
		if json.Unmarshal(data, &ev) == nil && ev.Text != "" {
			s.banner(ev.Text)
		}
	case contract.WrapperEventLeaseLost:
		var ev contract.WrapperLeaseLostEvent
		if json.Unmarshal(data, &ev) == nil {
			holder := ev.HolderName
			if ev.Holder == "" { // no device took the session (laptop mode, D-128)
				holder = ""
			} else if holder == "" {
				holder = cloudMachine
			}
			s.mu.Lock()
			s.holder = &holder
			s.mu.Unlock()
			s.banner(leaseLostText(holder))
		}
	case contract.WrapperEventInterrupt:
		if c := s.current(); c != nil {
			c.interrupt(ctx, s.o.InterruptGrace)
		}
	case contract.WrapperEventStop:
		var ev contract.WrapperStopEvent
		if json.Unmarshal(data, &ev) == nil {
			s.stop(ev)
		}
	case contract.WrapperEventRestart:
		var ev contract.WrapperRestartEvent
		if json.Unmarshal(data, &ev) == nil {
			s.restart(ev)
		}
	}
	// inject_prompt is a COULD item and is not implemented; unknown events are ignored.
}

// stop ends claude and keeps the terminal with the guard text (CR-5, agents.md §4.4); a later
// restart starts claude again. Reason "return" announces that restart (the session comes back
// here), so its text says so instead of telling the user to exit.
func (s *session) stop(ev contract.WrapperStopEvent) {
	if c := s.current(); c != nil {
		c.terminate(s.o.ExitWait)
	}
	s.tty.restore() // Ctrl-C now ends the wrapper
	s.mu.Lock()
	if ev.SessionID != "" {
		s.sid = ev.SessionID
	}
	s.stopped = ev.Reason
	if s.stopped == "" {
		s.stopped = "lease_lost"
	}
	if ev.HolderName != nil { // who ran the session since this terminal had it ("": nobody else)
		name := *ev.HolderName
		s.holder = &name
	}
	sid, holder := s.sid, cloudMachine
	if s.holder != nil {
		holder = *s.holder
	}
	s.mu.Unlock()
	switch ev.Reason {
	case "return":
		say(s.o.Err, returningText(holder))
	case "stale":
		say(s.o.Err, staleText(holder, sid))
	case "kind_switch":
		here := s.o.DeviceName
		if here == "" {
			here = "this laptop"
		}
		say(s.o.Err, elsewhereText(here, sid))
	default:
		if holder == "" { // no device took the session (D-128): name none
			say(s.o.Err, staleText("", sid))
		} else {
			say(s.o.Err, elsewhereText(holder, sid))
		}
	}
}

// restart ends claude and starts `claude <args> ["<prompt>"]` (always --resume <id>).
func (s *session) restart(ev contract.WrapperRestartEvent) {
	if c := s.current(); c != nil {
		c.terminate(s.o.ExitWait)
	}
	args := append([]string{}, ev.Args...)
	if len(args) == 0 && ev.SessionID != "" {
		args = []string{"--resume", ev.SessionID}
	}
	if ev.Prompt != nil {
		args = append(args, *ev.Prompt)
	}
	s.mu.Lock()
	if ev.SessionID != "" {
		s.sid = ev.SessionID
	}
	s.stopped = ""
	s.mu.Unlock()
	s.tty.raw()
	if err := s.start(args); err != nil {
		s.tty.restore()
		say(s.o.Err, "Lunafold: cannot restart claude: "+err.Error())
		select {
		case s.exit <- 127:
		default:
		}
	}
}
