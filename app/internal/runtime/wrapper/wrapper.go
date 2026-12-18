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
	// BringBack is POST /v1/sessions/{id}/bring-back with the laptop's device token (auth.md §4.3).
	BringBack func(ctx context.Context, sessionID string) error
	// Ask asks a yes/no question on the terminal; nil when there is no terminal (no).
	Ask      func(question string) bool
	In       io.Reader // a terminal *os.File is put in raw mode while claude runs
	Out, Err io.Writer
	Cwd      string
	PID      int
	Env      []string

	ExitWait       time.Duration // SIGTERM → SIGKILL (agentExitWaitMs)
	InterruptGrace time.Duration // Esc → SIGINT (2 s)
	ComeBackWait   time.Duration // bring-back → terminal lease granted (wrapperBringBackWaitMs)
	ComeBackPoll   time.Duration // lease polls meanwhile (wrapperBringBackPollMs)
	RetryEvery     time.Duration // event stream reconnects
	Clock          contract.Clock
}

func (o *Options) defaults() {
	if o.Claude == "" {
		o.Claude = "claude"
	}
	if o.ExitWait <= 0 {
		o.ExitWait = contract.AgentExitWaitMs * time.Millisecond
	}
	if o.InterruptGrace <= 0 {
		o.InterruptGrace = 2 * time.Second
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

// Guard texts (agents.md §4.4, exact).
const (
	cloudModeText     = `Lunafold is in cloud mode, so sessions run on the cloud machine. Use the web page, or run "lunafold mode auto".`
	bringBackQuestion = "This session is running on the cloud machine. Bring it back now? [Y/n] "
	cloudMachine      = "the cloud machine"
)

func elsewhereText(device, sid string) string {
	return fmt.Sprintf(`Lunafold: this session is running on %s. Exit, then run "lunafold claude --resume %s" to continue here (it asks to bring the session back).`, device, sid)
}

// leaseLostText is the lease_lost banner; device "": no device took the session (laptop mode, D-128).
func leaseLostText(device string) string {
	if device == "" {
		return "Lunafold: this terminal no longer runs this session."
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
// device ran the session since this terminal had it (laptop mode after a sleep).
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
	hello := contract.WrapperHello{PID: int64(o.PID), Cwd: o.Cwd, Argv: append([]string{"claude"}, o.Args...)}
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

// resolveHolder handles a refused local_resume lease: cloud mode ends here; a session the cloud
// machine holds is brought back (after asking) and the lease asked for again until granted.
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
	if holderOf(err) == o.DeviceID && o.DeviceID != "" {
		say(o.Err, `Lunafold: this session is busy in Lunafold on this laptop. Wait until its turn ends, then run "lunafold claude --resume `+sid+`" again.`)
		return "", exitCode(1)
	}
	if o.Ask == nil || !o.Ask(bringBackQuestion) || o.BringBack == nil {
		say(o.Err, elsewhereText(cloudMachine, sid))
		return "", exitCode(1)
	}
	if err := o.BringBack(ctx, sid); err != nil {
		say(o.Err, "Lunafold: could not bring the session back: "+describe(err))
		return "", exitCode(1)
	}
	say(o.Err, "Lunafold: bringing the session back to this laptop...")
	deadline := o.Clock.Now().Add(o.ComeBackWait)
	for {
		t := o.Clock.NewTimer(o.ComeBackPoll)
		select {
		case <-ctx.Done():
			t.Stop()
			return "", exitCode(130)
		case <-t.C():
		}
		id, err := o.Daemon.RegisterWrapper(ctx, hello)
		if err == nil {
			return id, nil
		}
		if !contract.IsCode(err, contract.CodeLeaseHeld) || !o.Clock.Now().Before(deadline) {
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
