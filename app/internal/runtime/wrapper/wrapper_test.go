package wrapper

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/term"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

const fakeEnv = "LUNAFOLD_FAKE_CLAUDE"

// TestFakeClaude is the claude the tests run: the test binary started again by a script. It
// prints its args, READY once its terminal is raw, every byte it reads, and the signals it gets.
func TestFakeClaude(t *testing.T) {
	if os.Getenv(fakeEnv) != "1" {
		t.Skip("helper process for the wrapper tests")
	}
	fmt.Printf("ARGS:%s\r\n", strings.Join(flag.Args(), " "))
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM) // before READY, after which the tests send one
	if _, err := term.MakeRaw(0); err == nil {
		fmt.Print("READY\r\n")
	}
	in := make(chan byte)
	go func() {
		b := make([]byte, 1)
		for {
			n, err := os.Stdin.Read(b)
			if n == 1 {
				in <- b[0]
			}
			if err != nil {
				close(in)
				return
			}
		}
	}()
	for {
		select {
		case s := <-sigs:
			fmt.Printf("SIG:%s\r\n", s)
			if s == syscall.SIGINT {
				os.Exit(130)
			}
			if os.Getenv("LUNAFOLD_FAKE_IGNORE_TERM") != "1" {
				os.Exit(143)
			}
		case b, ok := <-in:
			if !ok {
				os.Exit(0)
			}
			fmt.Printf("BYTE:%02x\r\n", b)
			if b == 'q' {
				os.Exit(3)
			}
		}
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type fakeDaemon struct {
	mu        sync.Mutex
	register  func(h contract.WrapperHello) (string, error)
	hellos    []contract.WrapperHello
	reports   []contract.WrapperStateReport
	ids       []string // ids of the reports
	gone      []string
	streamErr error // returned once by Stream
	events    chan [2]string
	drop      chan error // ends the open Stream with that error
}

func (d *fakeDaemon) RegisterWrapper(_ context.Context, h contract.WrapperHello) (string, error) {
	d.mu.Lock()
	d.hellos = append(d.hellos, h)
	fn := d.register
	d.mu.Unlock()
	if fn != nil {
		return fn(h)
	}
	return "wrp_1", nil
}

func (d *fakeDaemon) WrapperState(_ context.Context, id string, r contract.WrapperStateReport) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reports, d.ids = append(d.reports, r), append(d.ids, id)
	return nil
}

func (d *fakeDaemon) UnregisterWrapper(_ context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.gone = append(d.gone, id)
	return nil
}

func (d *fakeDaemon) Stream(ctx context.Context, _ string, fn func(string, []byte) error) error {
	d.mu.Lock()
	err := d.streamErr
	d.streamErr = nil
	d.mu.Unlock()
	if err != nil {
		return err
	}
	for {
		select {
		case ev := <-d.events:
			_ = fn(ev[0], []byte(ev[1]))
		case err := <-d.drop:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (d *fakeDaemon) send(name contract.WrapperEventName, data any) {
	raw, _ := json.Marshal(data)
	d.events <- [2]string{string(name), string(raw)}
}

func (d *fakeDaemon) states() []contract.WrapperStateReport {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]contract.WrapperStateReport{}, d.reports...)
}

type rig struct {
	d        *fakeDaemon
	out, err *syncBuffer
	in       *io.PipeWriter
	o        Options
}

func newRig(t *testing.T, args ...string) *rig {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "claude")
	body := "#!/bin/sh\nexec '" + exe + "' -test.run='^TestFakeClaude$' -- \"$@\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	t.Cleanup(func() { _ = inW.Close() })
	g := &rig{d: &fakeDaemon{events: make(chan [2]string, 16), drop: make(chan error, 1)}, out: &syncBuffer{}, err: &syncBuffer{}, in: inW}
	g.o = Options{Args: args, Claude: script, Daemon: g.d, DeviceID: "dev_laptop", DeviceName: "Mac", In: inR, Out: g.out, Err: g.err,
		Cwd: dir, PID: os.Getpid(), Env: append(os.Environ(), fakeEnv+"=1"), ExitWait: 5 * time.Second,
		ComeBackWait: 5 * time.Second, ComeBackPoll: 10 * time.Millisecond, RetryEvery: 10 * time.Millisecond}
	return g
}

func (g *rig) run(ctx context.Context) chan int {
	done := make(chan int, 1)
	go func() { done <- Run(ctx, g.o) }()
	return done
}

func (g *rig) type_(t *testing.T, s string) {
	t.Helper()
	if _, err := g.in.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitText(t *testing.T, b *syncBuffer, text string, n int) {
	t.Helper()
	waitFor(t, fmt.Sprintf("%q x%d in %q", text, n, b.String()), func() bool { return strings.Count(b.String(), text) >= n })
}

func exitOf(t *testing.T, done chan int) int {
	t.Helper()
	select {
	case code := <-done:
		return code
	case <-time.After(20 * time.Second):
		t.Fatal("wrapper did not exit")
		return -1
	}
}

func TestRunsClaudeOnAPTYAndPassesTheExitCode(t *testing.T) {
	g := newRig(t, "--model", "opus")
	done := g.run(context.Background())
	waitText(t, g.out, "READY", 1)
	g.type_(t, "hq")
	if code := exitOf(t, done); code != 3 {
		t.Fatalf("exit %d, output %q", code, g.out.String())
	}
	out := g.out.String()
	if !strings.Contains(out, "ARGS:--model opus") || !strings.Contains(out, "BYTE:68") {
		t.Fatalf("output %q", out)
	}
	h := g.d.hellos[0]
	if strings.Join(h.Argv, " ") != "claude --model opus" || h.SessionID != nil || h.PID != int64(os.Getpid()) || h.Cwd != g.o.Cwd {
		t.Fatalf("hello %+v", h)
	}
	st := g.d.states()
	if len(st) != 2 || st[0].State != "started" || st[0].ChildPID <= 0 || st[1].State != "exited" || *st[1].ExitCode != 3 ||
		st[1].ChildPID != st[0].ChildPID {
		t.Fatalf("states %+v", st)
	}
	if len(g.d.gone) != 1 || g.d.gone[0] != "wrp_1" {
		t.Fatalf("unregistered %v", g.d.gone)
	}
}

func TestDaemonDownRunsClaudeDirectly(t *testing.T) {
	g := newRig(t, "-p", "x")
	g.d.register = func(contract.WrapperHello) (string, error) { return "", control.ErrDaemonDown }
	g.o.In = strings.NewReader("q")
	if code := exitOf(t, g.run(context.Background())); code != 3 {
		t.Fatalf("exit %d %q %q", code, g.out.String(), g.err.String())
	}
	if !strings.Contains(g.err.String(), "not reachable") || !strings.Contains(g.out.String(), "ARGS:-p x") || len(g.d.states()) != 0 {
		t.Fatalf("direct run: %q %q", g.err.String(), g.out.String())
	}
}

func TestStopKeepsTheTerminalAndRestartResumes(t *testing.T) {
	g := newRig(t, "--resume", "ses_1")
	done := g.run(context.Background())
	waitText(t, g.out, "READY", 1)
	if h := g.d.hellos[0]; h.SessionID == nil || *h.SessionID != "ses_1" {
		t.Fatalf("hello %+v", h)
	}
	g.d.send(contract.WrapperEventBanner, contract.WrapperBannerEvent{Text: "Lunafold: hello there", Level: "info"})
	waitText(t, g.out, "Lunafold: hello there", 1)
	g.d.send(contract.WrapperEventLeaseLost, contract.WrapperLeaseLostEvent{SessionID: "ses_1", Holder: contract.DeviceMachine, HolderName: "Cloud box", Reason: "lease_lost"})
	waitText(t, g.out, "moved to Cloud box", 1)
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_1", Reason: "lease_lost"})
	waitText(t, g.err, elsewhereText("Cloud box", "ses_1"), 1)
	waitText(t, g.out, "SIG:terminated", 1)
	if st := g.d.states(); len(st) != 2 || st[1].State != "exited" || *st[1].ExitCode != 143 || *st[1].SessionID != "ses_1" {
		t.Fatalf("states after stop %+v", st)
	}
	g.type_(t, "x") // no child: dropped
	prompt := "go on"
	g.d.send(contract.WrapperEventRestart, contract.WrapperRestartEvent{SessionID: "ses_1", Args: []string{"--resume", "ses_1"}, Prompt: &prompt})
	waitText(t, g.out, "ARGS:--resume ses_1 go on", 1)
	waitText(t, g.out, "READY", 2)
	g.type_(t, "q")
	if code := exitOf(t, done); code != 3 {
		t.Fatalf("exit %d", code)
	}
	if strings.Contains(g.out.String(), "BYTE:78") {
		t.Fatal("input typed while stopped reached claude")
	}
	if st := g.d.states(); len(st) != 4 || st[2].State != "started" || st[3].State != "exited" || *st[3].ExitCode != 3 {
		t.Fatalf("states %+v", st)
	}
}

// A message that is sent again (handoff.md §11 rule 7) can begin with a dash, as a list does: claude would read it as an
// option and refuse to start.
func TestRestartWithAMessageThatBeginsWithADash(t *testing.T) {
	g := newRig(t, "--resume", "ses_1")
	done := g.run(context.Background())
	waitText(t, g.out, "READY", 1)
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_1", Reason: "return"})
	waitText(t, g.out, "SIG:terminated", 1)
	prompt := "- fix the bug"
	g.d.send(contract.WrapperEventRestart, contract.WrapperRestartEvent{SessionID: "ses_1", Args: []string{"-r", "ses_1"}, Prompt: &prompt})
	waitText(t, g.out, "ARGS:-r ses_1 -- - fix the bug", 1)
	waitText(t, g.out, "READY", 2)
	g.type_(t, "q")
	exitOf(t, done)
}

func TestStopKillsAfterExitWaitAndCancelEnds(t *testing.T) {
	g := newRig(t, "--resume", "ses_2")
	g.o.Env = append(g.o.Env, "LUNAFOLD_FAKE_IGNORE_TERM=1")
	g.o.ExitWait = 200 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := g.run(ctx)
	waitText(t, g.out, "READY", 1)
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_2", Reason: "stale"})
	waitText(t, g.err, staleText(cloudMachine, "ses_2"), 1)
	if st := g.d.states(); len(st) != 2 || *st[1].ExitCode != 128+int64(syscall.SIGKILL) {
		t.Fatalf("states %+v", st)
	}
	cancel()
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit after cancel %d", code)
	}
}

// The session comes back into this terminal (handoff.md §2.2 A5): the daemon stops claude with
// reason "return" and restarts it with the session's latest work. The terminal gets one line that
// says so, never the stale text, whose advice to exit would be wrong (agents.md §4.4).
func TestAutomaticReturnPrintsOneLineAndRestarts(t *testing.T) {
	g := newRig(t, "--resume", "ses_8")
	done := g.run(context.Background())
	waitText(t, g.out, "READY", 1)
	g.d.send(contract.WrapperEventLeaseLost, contract.WrapperLeaseLostEvent{SessionID: "ses_8", Holder: contract.DeviceMachine, HolderName: "the cloud machine", Reason: "sleep"})
	waitText(t, g.out, "moved to the cloud machine", 1)
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_8", Reason: "return"})
	waitText(t, g.out, "SIG:terminated", 1)
	prompt := "go on"
	g.d.send(contract.WrapperEventRestart, contract.WrapperRestartEvent{SessionID: "ses_8", Args: []string{"-r", "ses_8"}, Prompt: &prompt})
	waitText(t, g.out, "ARGS:-r ses_8 go on", 1)
	waitText(t, g.out, "READY", 2)
	g.type_(t, "q")
	if code := exitOf(t, done); code != 3 {
		t.Fatalf("exit %d", code)
	}
	want := "\r\nLunafold: this session continued on the cloud machine; continuing here with its work.\r\n"
	if got := g.err.String(); got != want {
		t.Fatalf("terminal text %q, want %q", got, want)
	}
	if st := g.d.states(); len(st) != 4 || st[2].State != "started" || st[3].State != "exited" {
		t.Fatalf("states %+v", st)
	}
}

// When no restart follows (the return failed after its stop), the stale text still tells the user
// to exit and resume.
func TestStaleStopWithoutRestartPrintsTheStaleText(t *testing.T) {
	g := newRig(t, "--resume", "ses_10")
	ctx, cancel := context.WithCancel(context.Background())
	done := g.run(ctx)
	waitText(t, g.out, "READY", 1)
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_10", Reason: "return"})
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_10", Reason: "stale"})
	want := "\r\nLunafold: this session continued on the cloud machine; continuing here with its work.\r\n" +
		"\r\nLunafold: this session continued on the cloud machine while this terminal was open, so this copy is out of date. " +
		"Exit, then run \"lunafold claude --resume ses_10\".\r\n"
	waitText(t, g.err, "so this copy is out of date", 1)
	if got := g.err.String(); got != want {
		t.Fatalf("terminal text %q, want %q", got, want)
	}
	cancel()
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit %d", code)
	}
	if st := g.d.states(); len(st) != 2 {
		t.Fatalf("claude started again: %+v", st)
	}
}

// After a sleep no other device ran the session: the return's stop says so (holderName ""), and the
// texts name no device instead of the cloud machine of an earlier lease_lost; a later stop without a
// name keeps that (agents.md §4.4).
func TestReturnNamesNoDeviceWhenNoneRanTheSession(t *testing.T) {
	g := newRig(t, "--resume", "ses_13")
	ctx, cancel := context.WithCancel(context.Background())
	done := g.run(ctx)
	waitText(t, g.out, "READY", 1)
	g.d.send(contract.WrapperEventLeaseLost, contract.WrapperLeaseLostEvent{SessionID: "ses_13", Holder: contract.DeviceMachine, HolderName: "the cloud machine", Reason: "sleep"})
	waitText(t, g.out, "moved to the cloud machine", 1)
	none := ""
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_13", Reason: "return", HolderName: &none})
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_13", Reason: "stale"})
	waitText(t, g.err, "no longer runs this session", 1)
	want := "\r\nLunafold: continuing this session here.\r\n" +
		"\r\nLunafold: this terminal no longer runs this session. Exit, then run \"lunafold claude --resume ses_13\".\r\n"
	if got := g.err.String(); got != want {
		t.Fatalf("terminal text %q, want %q", got, want)
	}
	cancel()
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit %d", code)
	}
}

// Closing the terminal window sends the wrapper SIGHUP: it ends claude and unregisters, so the daemon
// no longer takes the session as open in a terminal (agents.md §4.5).
func TestHangupEndsClaudeAndUnregisters(t *testing.T) {
	g := newRig(t, "--resume", "ses_4")
	done := g.run(context.Background())
	waitText(t, g.out, "READY", 1) // the wrapper listens for SIGHUP before claude starts
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit %d", code)
	}
	if st := g.d.states(); len(st) != 2 || st[1].State != "exited" {
		t.Fatalf("states %+v", st)
	}
	g.d.mu.Lock()
	gone := append([]string{}, g.d.gone...)
	g.d.mu.Unlock()
	if len(gone) != 1 || gone[0] != "wrp_1" {
		t.Fatalf("unregistered %v", gone)
	}
}

// A reply that is stopped (a sleep, a pick of another device) leaves the terminal's claude running (D-454): Esc alone,
// since claude ends on a SIGINT from outside.
func TestInterruptTypesEscAndClaudeRunsOn(t *testing.T) {
	g := newRig(t)
	done := g.run(context.Background())
	waitText(t, g.out, "READY", 1)
	g.d.send(contract.WrapperEventInterrupt, contract.WrapperInterruptEvent{SessionID: "ses_3"})
	waitText(t, g.out, "BYTE:1b", 1)
	select {
	case code := <-done:
		t.Fatalf("exit %d %q", code, g.out.String())
	case <-time.After(300 * time.Millisecond):
	}
	g.type_(t, "q")
	if code := exitOf(t, done); code != 3 || strings.Contains(g.out.String(), "SIG:") {
		t.Fatalf("exit %d %q, want claude's own exit and no signal", code, g.out.String())
	}
}

func TestDaemonRestartRegistersAgain(t *testing.T) {
	g := newRig(t)
	g.d.streamErr = contract.NewError(contract.CodeNotFound, "unknown wrapper")
	n := 0
	g.d.register = func(contract.WrapperHello) (string, error) { n++; return fmt.Sprintf("wrp_%d", n), nil }
	done := g.run(context.Background())
	waitFor(t, "second registration", func() bool {
		g.d.mu.Lock()
		defer g.d.mu.Unlock()
		return len(g.d.ids) == 2 && g.d.ids[1] == "wrp_2"
	})
	waitText(t, g.out, "READY", 1)
	g.type_(t, "q")
	if code := exitOf(t, done); code != 3 {
		t.Fatalf("exit %d", code)
	}
	if g.d.gone[0] != "wrp_2" {
		t.Fatalf("unregistered %v", g.d.gone)
	}
}

// The daemon restarts between a return's stop and its restart (agents.md §4.4): the wrapper registers
// again with the session it has open and the stop's reason, and reports no child, so the new daemon
// asks no lease and finishes the return: here the stale text, then a later restart.
func TestDaemonRestartDuringAReturnRegistersTheStoppedSession(t *testing.T) {
	g := newRig(t, "--resume", "ses_12")
	n := 0
	g.d.register = func(contract.WrapperHello) (string, error) { n++; return fmt.Sprintf("wrp_%d", n), nil }
	done := g.run(context.Background())
	waitText(t, g.out, "READY", 1)
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_12", Reason: "return"})
	waitText(t, g.err, "continuing here with its work", 1)
	g.d.drop <- contract.NewError(contract.CodeNotFound, "unknown wrapper")
	waitFor(t, "a second registration", func() bool {
		g.d.mu.Lock()
		defer g.d.mu.Unlock()
		return len(g.d.hellos) == 2
	})
	g.d.mu.Lock()
	h := g.d.hellos[1]
	g.d.mu.Unlock()
	if h.SessionID == nil || *h.SessionID != "ses_12" || h.Stopped != "return" {
		t.Fatalf("second hello %+v", h)
	}
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_12", Reason: "stale"})
	waitText(t, g.err, "so this copy is out of date", 1)
	want := "\r\n" + returningText(cloudMachine) + "\r\n\r\n" + staleText(cloudMachine, "ses_12") + "\r\n"
	if got := g.err.String(); got != want {
		t.Fatalf("terminal text %q, want %q", got, want)
	}
	if st := g.d.states(); len(st) != 2 {
		t.Fatalf("states %+v", st)
	}
	g.d.send(contract.WrapperEventRestart, contract.WrapperRestartEvent{SessionID: "ses_12", Args: []string{"-r", "ses_12"}})
	waitText(t, g.out, "READY", 2)
	g.type_(t, "q")
	if code := exitOf(t, done); code != 3 {
		t.Fatalf("exit %d", code)
	}
	g.d.mu.Lock()
	defer g.d.mu.Unlock()
	if len(g.d.reports) != 4 || g.d.reports[2].State != "started" || g.d.ids[2] != "wrp_2" {
		t.Fatalf("reports %+v for %v", g.d.reports, g.d.ids)
	}
}

// heldBy is the router's lease_held naming device; holderKind is that device's kind.
func heldBy(device string) error {
	kind := contract.DeviceLaptop
	if device == "dev_machine" {
		kind = contract.DeviceMachine
	}
	e := contract.NewError(contract.CodeLeaseHeld, "held")
	e.Details = map[string]any{"holderDeviceId": device, "holderKind": string(kind)}
	return e
}

// Another laptop holds the session: --resume names it and asks nothing, since only a session on the
// cloud machine is switched to this laptop.
func TestResumeHeldByAnotherLaptopNamesIt(t *testing.T) {
	for name, want := range map[string]string{"named": "Other Mac", "unnamed": "another device"} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t, "--resume", "ses_31")
			g.d.register = func(contract.WrapperHello) (string, error) { return "", heldBy("dev_other_mac") }
			if name == "named" {
				g.o.DeviceNameOf = func(_ context.Context, id string) string {
					if id == "dev_other_mac" {
						return "Other Mac"
					}
					return ""
				}
			}
			g.o.Ask = func(q string) (string, error) { t.Errorf("asked %q", q); return "y", nil }
			sw := &switches{}
			g.o.BringBack = sw.bringBack
			if code := exitOf(t, g.run(context.Background())); code != 1 || !strings.Contains(g.err.String(), elsewhereText(want, "ses_31")) {
				t.Fatalf("exit %d %q", code, g.err.String())
			}
			if got := sw.all(); len(got) != 0 || len(g.d.states()) != 0 {
				t.Fatalf("bring-backs %v, claude started %v", got, g.d.states())
			}
		})
	}
}

func TestResumeBringsTheSessionBack(t *testing.T) {
	g := newRig(t, "-r", "ses_9")
	var mu sync.Mutex
	broughtBack, polls := "", 0
	g.d.register = func(h contract.WrapperHello) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if broughtBack == "" || polls < 1 {
			if broughtBack != "" {
				polls++
			}
			return "", heldBy("dev_machine")
		}
		return "wrp_9", nil
	}
	var asked, when string
	g.o.Ask = func(q string) (string, error) { asked = q; return "", nil } // Enter: yes
	g.o.BringBack = func(_ context.Context, sid, w string) (*contract.SessionSummary, error) {
		mu.Lock()
		broughtBack, when = sid, w
		mu.Unlock()
		return nil, nil
	}
	done := g.run(context.Background())
	waitText(t, g.out, "READY", 1)
	g.type_(t, "q")
	if code := exitOf(t, done); code != 3 {
		t.Fatalf("exit %d %q", code, g.err.String())
	}
	if asked != resumeQuestion || broughtBack != "ses_9" || when != contract.BringBackTurnEnd || len(g.d.hellos) != 3 ||
		!strings.Contains(g.out.String(), "ARGS:-r ses_9") || !strings.Contains(g.err.String(), switchingText) {
		t.Fatalf("asked %q, brought back %q %q, hellos %d, %q", asked, broughtBack, when, len(g.d.hellos), g.err.String())
	}
	if g.d.ids[0] != "wrp_9" {
		t.Fatalf("state reported for %v", g.d.ids)
	}
}

func TestResumeRefusals(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		answer string
		want   string
	}{
		{"declined", heldBy("dev_machine"), "n", resumeStaysText("ses_5")},
		{"cloud mode", contract.NewError(contract.CodeModeForbids, "cloud"), "y", cloudModeText},
		{"own agent busy", heldBy("dev_laptop"), "y", "busy in Lunafold on this laptop"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newRig(t, "--resume=ses_5")
			g.d.register = func(contract.WrapperHello) (string, error) { return "", c.err }
			g.o.Ask = func(string) (string, error) { return c.answer, nil }
			called := false
			g.o.BringBack = func(context.Context, string, string) (*contract.SessionSummary, error) {
				called = true
				return nil, nil
			}
			if code := exitOf(t, g.run(context.Background())); code != 1 || called || !strings.Contains(g.err.String(), c.want) {
				t.Fatalf("exit %d, bring-back %v, %q", code, called, g.err.String())
			}
			if len(g.d.states()) != 0 {
				t.Fatal("claude started")
			}
		})
	}
}

func TestResumeWhileRouterOfflineRunsAnyway(t *testing.T) {
	g := newRig(t, "--resume", "ses_6")
	g.d.register = func(h contract.WrapperHello) (string, error) {
		if h.SessionID != nil {
			return "", contract.NewError(contract.CodeUnavailable, "offline")
		}
		return "wrp_6", nil
	}
	done := g.run(context.Background())
	waitText(t, g.out, "READY", 1)
	g.type_(t, "q")
	if code := exitOf(t, done); code != 3 || !strings.Contains(g.err.String(), "could not check") {
		t.Fatalf("exit %d %q", code, g.err.String())
	}
}

func TestResumeID(t *testing.T) {
	for args, want := range map[string]string{
		"--resume ses_1": "ses_1", "-r ses_2": "ses_2", "--resume=ses_3": "ses_3", "-r": "", "-r --model": "", "--model x": "",
		"-c": "", "--print --resume ses_4 hi": "ses_4",
	} {
		if got := ResumeID(strings.Fields(args)); got != want {
			t.Errorf("%q: %q, want %q", args, got, want)
		}
	}
}
