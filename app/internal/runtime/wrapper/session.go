package wrapper

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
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
	// The switch question after stop {reason: in_cloud} (D-129): answer gets the next line typed while
	// it asks (forwardInput, the terminal's only reader), typed collects that line; switchEnd closes
	// when a stop or restart ends the question and the wait after it. inputClosed: the input ended,
	// so a question takes its default answer.
	answer      chan string
	asking      string // the question answer waits for
	typed       []byte
	switchEnd   chan struct{}
	inputClosed bool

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
			c.resize(s.tty)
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

// banner prints between child output frames (config.md §3 banner); a pending switch question is
// asked again below it.
func (s *session) banner(text string) {
	s.outMu.Lock()
	say(s.o.Out, text)
	s.outMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.answer != nil {
		fmt.Fprint(s.o.Err, "\r\n"+s.asking)
	}
}

// forwardInput copies the terminal to the current child for the wrapper's whole life (one reader,
// so no keystroke goes to a child that is gone); while claude is stopped a line typed answers a
// pending switch question, and other input is dropped.
func (s *session) forwardInput() {
	defer s.endOfInput(true)
	if s.o.In == nil {
		return
	}
	buf := make([]byte, 4096)
	for {
		n, err := s.o.In.Read(buf)
		if n > 0 && !s.typedLine(buf[:n]) {
			if c := s.current(); c != nil {
				c.write(buf[:n])
			}
		}
		switch {
		case err == nil:
		case err == io.EOF && s.tty.isTerminal():
			// Ctrl-D while claude is stopped (the terminal is cooked): it answers a question with what
			// was typed, and the terminal stays.
			s.endOfInput(false)
			time.Sleep(100 * time.Millisecond)
		default:
			return
		}
	}
}

// typedLine gives input to a pending switch question: its first line (Enter) answers it, and the
// rest of that read is dropped. False when no question is pending.
func (s *session) typedLine(p []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.answer == nil {
		return false
	}
	for _, b := range p {
		if b == '\n' || b == '\r' {
			s.answer <- string(s.typed)
			s.answer, s.typed = nil, nil
			return true
		}
		s.typed = append(s.typed, b)
	}
	return true
}

// endOfInput answers a pending question with what was typed (Ctrl-D, or the input's end); once the
// input ended for good (closed) later questions take their default answer at once.
func (s *session) endOfInput(closed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inputClosed = s.inputClosed || closed
	if s.answer != nil {
		s.answer <- string(s.typed)
		s.answer, s.typed = nil, nil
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
	hello := contract.WrapperHello{PID: int64(s.o.PID), Cwd: s.o.Cwd, Argv: append([]string{agent}, s.o.Args...)}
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
			if ev.Holder == "" { // no other device has the session (D-454)
				holder = ""
			} else if holder == "" {
				holder = cloudMachine
			}
			s.mu.Lock()
			s.holder = &holder
			s.mu.Unlock()
			s.banner(cmp.Or(contract.GoesOnWith(agent, ev.Agent, ""), leaseLostText(holder)))
		}
	case contract.WrapperEventInterrupt:
		if c := s.current(); c != nil {
			c.write([]byte{0x1b}) // Esc, claude's interrupt key; never SIGINT, which ends claude (config.md §3)
		}
	case contract.WrapperEventStop:
		var ev contract.WrapperStopEvent
		if json.Unmarshal(data, &ev) == nil {
			s.stop(ctx, ev)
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
// here), so its text says so instead of telling the user to exit. Reason "in_cloud" (the owner put
// the session on the cloud machine, D-129) asks whether to switch it to this laptop; any later stop
// or restart ends that question.
func (s *session) stop(ctx context.Context, ev contract.WrapperStopEvent) {
	if c := s.current(); c != nil {
		c.terminate(s.o.ExitWait)
	}
	s.tty.restore() // Ctrl-C now ends the wrapper
	s.mu.Lock()
	s.endSwitchLocked()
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
	var end chan struct{}
	if ev.Reason == "in_cloud" {
		end = make(chan struct{})
		s.switchEnd = end
		s.holder = nil // the cloud machine, for the texts after this one
	}
	s.mu.Unlock()
	switch ev.Reason {
	case "in_cloud":
		if ev.Busy {
			say(s.o.Err, inCloudReplyText)
		} else {
			say(s.o.Err, inCloudText)
		}
		if s.o.Ask == nil || s.o.BringBack == nil { // no terminal to ask on
			say(s.o.Err, staysText)
			return
		}
		go s.offerSwitch(ctx, end, sid, ev.Busy)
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
		if strings.HasPrefix(*ev.Prompt, "-") {
			args = append(args, "--") // else claude reads the message as an option
		}
		args = append(args, *ev.Prompt)
	}
	s.mu.Lock()
	s.endSwitchLocked()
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

// endSwitchLocked ends a pending switch question and the wait after it: a stop or restart came (the
// session came back, or moved on).
func (s *session) endSwitchLocked() {
	if s.switchEnd != nil {
		close(s.switchEnd)
		s.switchEnd = nil
	}
	s.answer, s.typed = nil, nil
}

// offerSwitch asks whether to switch the session to this laptop after stop {reason: in_cloud}:
// while the cloud machine works on a reply when it ends or now, else now (Enter keeps it there). An
// error is printed and the question asked again. After a switch it waits for the session to come
// back into this terminal (the daemon's return stop and restart end the wait). end closes when a
// stop or restart ends all this.
func (s *session) offerSwitch(ctx context.Context, end chan struct{}, sid string, busy bool) {
	q := switchQuestion
	if busy {
		q = replyQuestion
	}
	for asks := 1; ; asks++ {
		a, ok := s.askLine(ctx, end, q)
		if !ok {
			return
		}
		when, known := choice(a, busy, false)
		if !known && asks < maxAsks {
			continue
		}
		if when == "" {
			s.sayIf(end, staysText)
			return
		}
		sum, err := s.o.BringBack(ctx, sid, when)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if !s.sayIf(end, "Lunafold: could not switch the session: "+describe(err)) {
				return
			}
			asks = 0
			continue
		}
		if !s.sayIf(end, switchingFor(sum, when == contract.BringBackNow && busy)) {
			return
		}
		w := newSwitchWait(s.o, sid, sum)
		for w.sleep(ctx, end) {
			if w.over(ctx) {
				s.sayIf(end, notBackText(sid))
				return
			}
		}
		return
	}
}

// askLine prints q and returns the next line typed; false when end closed or ctx ended first. Once
// the input ended the answer is "" (the default) at once.
func (s *session) askLine(ctx context.Context, end chan struct{}, q string) (string, bool) {
	ch := make(chan string, 1)
	s.mu.Lock()
	select {
	case <-end:
		s.mu.Unlock()
		return "", false
	default:
	}
	fmt.Fprint(s.o.Err, "\r\n"+q)
	if s.inputClosed {
		s.mu.Unlock()
		return "", true
	}
	s.answer, s.asking, s.typed = ch, q, nil
	s.mu.Unlock()
	select {
	case a := <-ch:
		return a, true
	case <-end:
		return "", false
	case <-ctx.Done():
		return "", false
	}
}

// sayIf prints text unless end closed (the session came back or moved on meanwhile); false then.
func (s *session) sayIf(end chan struct{}, text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-end:
		return false
	default:
	}
	say(s.o.Err, text)
	return true
}
