// Package wrapper is `lunafold claude [args]` (agents.md §4.5, SHOULD): claude runs in a PTY,
// the wrapper registers with the daemon and follows its WrapperEvents (config.md §3).
package wrapper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// agent is the one whose terminal this is.
const agent = "claude"

// Daemon is the part of the control-socket client the wrapper uses (*control.Client).
type Daemon interface {
	RegisterWrapper(ctx context.Context, h contract.WrapperHello) (string, error)
	WrapperState(ctx context.Context, id string, r contract.WrapperStateReport) error
	UnregisterWrapper(ctx context.Context, id string) error
	Stream(ctx context.Context, path string, fn func(event string, data []byte) error) error
}

var _ Daemon = (*control.Client)(nil)

// Options configure one wrapper run. Zero durations take the contract defaults.
type Options struct {
	Args       []string // claude's arguments, verbatim
	Claude     string   // the claude executable
	Daemon     Daemon
	DeviceID   string // this laptop: lease_held by it means its own agent is busy
	DeviceName string
	// DeviceNameOf names another device for a text (GET /v1/devices with the laptop's device token);
	// nil, or "" for an unknown one: "another device".
	DeviceNameOf func(ctx context.Context, deviceID string) string
	// BringBack is POST /v1/sessions/{id}/bring-back {when} ("Switch to laptop") with the laptop's
	// device token (auth.md §4.3): the session after it; nil when the router answered changed false.
	BringBack func(ctx context.Context, sessionID, when string) (*contract.SessionSummary, error)
	// Session is GET /v1/sessions/{id} with the laptop's device token (whether the cloud machine is
	// working on a reply, whether a switch still waits for it to end); nil: never asked.
	Session func(ctx context.Context, sessionID string) (*contract.SessionSummary, error)
	// Ask asks a question on the terminal before claude starts and returns the answer line; nil when
	// there is no terminal. Once claude ran, a question is read through the wrapper's own reader, and
	// nil Ask means there is no terminal to ask on.
	Ask      func(question string) (string, error)
	In       io.Reader // a terminal *os.File is put in raw mode while claude runs
	Out, Err io.Writer
	Cwd      string
	PID      int
	Env      []string

	ExitWait     time.Duration // SIGTERM → SIGKILL (agentExitWaitMs)
	ComeBackWait time.Duration // bring-back → terminal lease granted (wrapperBringBackWaitMs); no limit while the reply ends first
	ComeBackPoll time.Duration // lease polls meanwhile (wrapperBringBackPollMs)
	RetryEvery   time.Duration // event stream reconnects
	Clock        contract.Clock
}

func (o *Options) defaults() {
	if o.Claude == "" {
		o.Claude = "claude"
	}
	if o.ExitWait <= 0 {
		o.ExitWait = contract.AgentExitWaitMs * time.Millisecond
	}
	if o.ComeBackWait <= 0 {
		o.ComeBackWait = time.Duration(contract.WrapperBringBackWaitMs) * time.Millisecond
	}
	if o.ComeBackPoll <= 0 {
		o.ComeBackPoll = time.Duration(contract.WrapperBringBackPollMs) * time.Millisecond
	}
	if o.RetryEvery <= 0 {
		o.RetryEvery = time.Second
	}
	if o.Clock == nil {
		o.Clock = contract.SystemClock
	}
}

// Guard texts and questions (agents.md §4.4, §4.5, exact).
const (
	// cloudModeText answers mode_forbids, which only a router older than D-451 sends.
	cloudModeText = `Lunafold is in cloud mode, so sessions run on the cloud machine. Use the web page, or run "lunafold mode laptop".`
	cloudMachine  = "the cloud machine"
	// resumeQuestion is `lunafold claude --resume`'s question while the cloud machine works on no
	// reply of the session: yes by default, since the owner asked to resume it.
	resumeQuestion = "This session is on the cloud machine. Switch to laptop? [Y/n] "
	// switchQuestion is the in_cloud stop's question while the cloud machine works on no reply.
	switchQuestion = "Switch to laptop now? [y/N] "
	// replyIntro and replyQuestion: either question while the cloud machine works on a reply.
	replyIntro    = "This session is on the cloud machine, which is working on a reply."
	replyQuestion = "Switch to laptop? 1 = when this reply ends, 2 = now (stops the reply there and continues it here), Enter = keep it on the cloud machine: "
	// The in_cloud stop's texts (the owner put the session on the cloud machine, D-129).
	inCloudText      = "Lunafold: this session is on the cloud machine. It stays there until you switch it to this laptop."
	inCloudReplyText = "Lunafold: this session is on the cloud machine, which is working on a reply. It stays there until you switch it to this laptop."
	staysText        = `Lunafold: the session stays on the cloud machine. "Switch to laptop" on the web page brings it back into this terminal.`
	// After a switch: at once, when the cloud machine's reply ends, or now with that reply cut.
	switchingText           = "Lunafold: switching the session to this laptop..."
	switchingAtReplyEndText = "Lunafold: switching the session to this laptop when the reply on the cloud machine ends; waiting for it..."
	switchingNowText        = "Lunafold: switching the session to this laptop; the reply stops on the cloud machine and continues here..."
	// maxAsks bounds how often a question is asked again after an answer it does not know.
	maxAsks = 5
	// replyCheckEvery: while a switch waits for the cloud machine's reply to end, the session is read
	// every this many polls (whether it still waits).
	replyCheckEvery = 5
)

// resumeStaysText answers a `lunafold claude --resume` that keeps the session on the cloud machine.
func resumeStaysText(sid string) string {
	return fmt.Sprintf(`Lunafold: the session stays on the cloud machine. To switch it to this laptop, use "Switch to laptop" on the web page or run "lunafold claude --resume %s" again.`, sid)
}

// notBackText ends an in_cloud terminal's wait when the switched session did not come back.
func notBackText(sid string) string {
	return fmt.Sprintf(`Lunafold: the session did not come back. Exit, then try again with "lunafold claude --resume %s".`, sid)
}

// choice reads an answer to a switch question: when to switch (contract.BringBackTurnEnd or
// contract.BringBackNow; "": keep the session on the cloud machine), ok false when the answer means
// nothing. While a reply runs: 1 (or y) when it ends, 2 now, Enter (or n) keeps it. Else y switches,
// n keeps it and Enter takes the default (yes for --resume); that switch still waits for a reply
// that started meanwhile (turn_end).
func choice(answer string, replying, yesByDefault bool) (when string, ok bool) {
	a := strings.ToLower(strings.TrimSpace(answer))
	if replying {
		switch a {
		case "1", "y", "yes":
			return contract.BringBackTurnEnd, true
		case "2":
			return contract.BringBackNow, true
		case "", "n", "no":
			return "", true
		}
		return "", false
	}
	switch a {
	case "y", "yes":
		return contract.BringBackTurnEnd, true
	case "n", "no":
		return "", true
	case "":
		if yesByDefault {
			return contract.BringBackTurnEnd, true
		}
		return "", true
	}
	return "", false
}

// switchingFor is the text after a switch: s is the session the router answered with; cut, the
// switch stops a reply on the cloud machine.
func switchingFor(s *contract.SessionSummary, cut bool) string {
	switch {
	case s != nil && s.SwitchesAtReplyEnd():
		return switchingAtReplyEndText
	case cut:
		return switchingNowText
	}
	return switchingText
}

// switchWait is the wait for a session after a switch to this laptop: wrapperBringBackWaitMs, with no
// limit while the cloud machine finishes its reply first (switchAtTurnEnd, read every replyCheckEvery
// polls); the limit then counts from that reply's end.
type switchWait struct {
	o        *Options
	sid      string
	replying bool
	polls    int
	deadline time.Time
}

func newSwitchWait(o *Options, sid string, s *contract.SessionSummary) *switchWait {
	return &switchWait{o: o, sid: sid, replying: s != nil && s.SwitchesAtReplyEnd(), deadline: o.Clock.Now().Add(o.ComeBackWait)}
}

// sleep waits one poll; false when ctx ended or end was closed first.
func (w *switchWait) sleep(ctx context.Context, end <-chan struct{}) bool {
	t := w.o.Clock.NewTimer(w.o.ComeBackPoll)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-end:
		return false
	case <-t.C():
		return true
	}
}

// over reports whether the wait is over after a poll.
func (w *switchWait) over(ctx context.Context) bool {
	if w.replying {
		if w.polls++; w.polls%replyCheckEvery == 0 && w.o.Session != nil {
			// A session that cannot be read (offline) still waits: the router said so last.
			if s, err := w.o.Session(ctx, w.sid); err == nil && s != nil && !s.SwitchesAtReplyEnd() {
				w.replying, w.deadline = false, w.o.Clock.Now().Add(w.o.ComeBackWait) // the reply ended
			}
		}
		return false
	}
	return !w.o.Clock.Now().Before(w.deadline)
}

func elsewhereText(device, sid string) string {
	return fmt.Sprintf(`Lunafold: this session is running on %s. Exit, then run "lunafold claude --resume %s" to continue here.`, device, sid)
}

// leaseLostText is the lease_lost banner; device "": no other device has the session, and a reply was cut (D-454).
func leaseLostText(device string) string {
	if device == "" {
		return "Lunafold: the reply stopped. This session goes on here by itself."
	}
	return "Lunafold: this session moved to " + device + "; this terminal no longer runs it."
}

// staleText names device; "" when no other device ran the session since this terminal had it.
func staleText(device, sid string) string {
	if device == "" {
		return fmt.Sprintf(`Lunafold: this terminal no longer runs this session. Exit, then run "lunafold claude --resume %s".`, sid)
	}
	return fmt.Sprintf(`Lunafold: this session continued on %s while this terminal was open, so this copy is out of date. Exit, then run "lunafold claude --resume %s".`, device, sid)
}

// returningText replaces the stale text while the session comes back into this terminal: a restart
// with the session's latest work follows by itself (stop reason "return"). device "": no other
// device ran the session since this terminal had it (after a sleep).
func returningText(device string) string {
	if device == "" {
		return "Lunafold: continuing this session here."
	}
	return fmt.Sprintf(`Lunafold: this session continued on %s; continuing here with its work.`, device)
}

// exitCode ends Run before claude starts.
type exitCode int

func (c exitCode) Error() string { return "exit " + strconv.Itoa(int(c)) }

// Run runs claude and returns the exit code to pass through.
func Run(ctx context.Context, o Options) int {
	o.defaults()
	sid := ResumeID(o.Args)
	hello := contract.WrapperHello{PID: int64(o.PID), Cwd: o.Cwd, Argv: append([]string{agent}, o.Args...)}
	if sid != "" {
		hello.SessionID = &sid
	}
	id, err := o.Daemon.RegisterWrapper(ctx, hello)
	if err != nil && sid != "" && !errors.Is(err, control.ErrDaemonDown) {
		id, err = resolveHolder(ctx, &o, hello, sid, err)
	}
	var code exitCode
	switch {
	case errors.As(err, &code):
		return int(code)
	case err != nil:
		say(o.Err, "Lunafold: the daemon is not reachable ("+describe(err)+"), so this terminal is not synced; starting claude directly.")
		return runDirect(ctx, &o)
	}
	s := newSession(&o, id, sid)
	return s.run(ctx)
}

// resolveHolder handles a refused local_resume lease: an older router's cloud mode ends here, and so
// does a session another laptop runs (named); a session on the cloud machine is switched to this laptop (after
// asking: when its reply ends or now while the machine works on one) and the lease asked for again
// until granted.
func resolveHolder(ctx context.Context, o *Options, hello contract.WrapperHello, sid string, err error) (string, error) {
	switch contract.CodeOf(err) {
	case contract.CodeModeForbids:
		say(o.Err, cloudModeText)
		return "", exitCode(1)
	case contract.CodeLeaseHeld:
	default:
		// The router could not be asked (offline): run attached anyway; the hooks ask again.
		say(o.Err, "Lunafold: could not check where this session runs ("+describe(err)+"); starting claude anyway.")
		hello.SessionID = nil
		return o.Daemon.RegisterWrapper(ctx, hello)
	}
	if guard := contract.HeldByAgent(err, agent); guard != "" {
		say(o.Err, guard)
		return "", exitCode(1)
	}
	if holderOf(err) == o.DeviceID && o.DeviceID != "" {
		say(o.Err, `Lunafold: this session is busy in Lunafold on this laptop. Wait until its reply ends, then run "lunafold claude --resume `+sid+`" again.`)
		return "", exitCode(1)
	}
	if holderKindOf(err) != string(contract.DeviceMachine) {
		// Another laptop runs it: only a session on the cloud machine is switched to this laptop.
		say(o.Err, elsewhereText(nameOf(ctx, o, holderOf(err)), sid))
		return "", exitCode(1)
	}
	if o.Ask == nil || o.BringBack == nil {
		say(o.Err, resumeStaysText(sid))
		return "", exitCode(1)
	}
	replying, legacy := false, false
	if o.Session != nil {
		if s, err := o.Session(ctx, sid); err == nil && s != nil {
			replying = s.Replying()
			// A router before 0.1.1 shows neither switch field and ignores when: it stops a running reply.
			legacy = !s.Switchable() && !s.SwitchesAtReplyEnd()
		}
	}
	question := resumeQuestion
	if replying {
		question = replyIntro + "\n" + replyQuestion
	}
	when, known := "", false
	for i := 0; i < maxAsks && !known; i++ {
		a, err := o.Ask(question)
		if err != nil {
			break
		}
		when, known = choice(a, replying, true)
	}
	if when == "" {
		say(o.Err, resumeStaysText(sid))
		return "", exitCode(1)
	}
	s, err := o.BringBack(ctx, sid, when)
	if err != nil {
		say(o.Err, "Lunafold: could not switch the session: "+describe(err))
		return "", exitCode(1)
	}
	say(o.Err, switchingFor(s, replying && (when == contract.BringBackNow || legacy)))
	w := newSwitchWait(o, sid, s)
	for {
		if !w.sleep(ctx, nil) {
			return "", exitCode(130)
		}
		id, err := o.Daemon.RegisterWrapper(ctx, hello)
		if err == nil {
			return id, nil
		}
		if !contract.IsCode(err, contract.CodeLeaseHeld) || w.over(ctx) {
			say(o.Err, `Lunafold: the session did not come back (`+describe(err)+`). Try again with "lunafold claude --resume `+sid+`".`)
			return "", exitCode(1)
		}
	}
}

func holderOf(err error) string {
	var ce *contract.Error
	if errors.As(err, &ce) {
		if v, ok := ce.Details["holderDeviceId"].(string); ok {
			return v
		}
	}
	return ""
}

// holderKindOf is lease_held's holderKind: the holder's device kind ("machine" also for a session
// that stays on the cloud machine with no lease, D-129).
func holderKindOf(err error) string {
	var ce *contract.Error
	if errors.As(err, &ce) {
		if v, ok := ce.Details["holderKind"].(string); ok {
			return v
		}
	}
	return ""
}

// nameOf names device id for a text: o.DeviceNameOf, else "another device".
func nameOf(ctx context.Context, o *Options, id string) string {
	if o.DeviceNameOf != nil && id != "" {
		if n := o.DeviceNameOf(ctx, id); n != "" {
			return n
		}
	}
	return "another device"
}

func describe(err error) string {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Message
	}
	return err.Error()
}

// ResumeID is the session id of `--resume <id>`, `--resume=<id>` or `-r <id>` ("" without one:
// a bare -r opens claude's picker).
func ResumeID(args []string) string {
	for i, a := range args {
		if v, ok := strings.CutPrefix(a, "--resume="); ok {
			return v
		}
		if (a == "--resume" || a == "-r") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			return args[i+1]
		}
	}
	return ""
}

// say prints a line for the user; \r keeps it readable while the terminal is raw.
func say(w io.Writer, text string) {
	fmt.Fprint(w, "\r\n"+text+"\r\n")
}
