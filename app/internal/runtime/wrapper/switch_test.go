package wrapper

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// switches records the bring-backs ("Switch to laptop") a wrapper sends; reply answers the n-th.
type switches struct {
	mu    sync.Mutex
	sent  []string
	reply func(n int, when string) (*contract.SessionSummary, error)
}

func (s *switches) bringBack(_ context.Context, sid, when string) (*contract.SessionSummary, error) {
	s.mu.Lock()
	s.sent = append(s.sent, sid+" "+when)
	n, fn := len(s.sent), s.reply
	s.mu.Unlock()
	if fn != nil {
		return fn(n, when)
	}
	return nil, nil
}

func (s *switches) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.sent...)
}

// terminalRig is `lunafold claude --resume <sid>` on a terminal; once claude ran, a question is read
// through the wrapper's own reader, never through Ask.
func terminalRig(t *testing.T, sid string, sw *switches) *rig {
	t.Helper()
	g := newRig(t, "--resume", sid)
	g.o.Ask = func(string) (string, error) { t.Error("asked through Ask once claude ran"); return "", nil }
	g.o.BringBack = sw.bringBack
	return g
}

// stopInCloud runs the wrapper and stops its claude with stop {reason: in_cloud} (D-129).
func stopInCloud(t *testing.T, g *rig, sid string, busy bool) (chan int, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := g.run(ctx)
	waitText(t, g.out, "READY", 1)
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: sid, Reason: "in_cloud", Busy: busy})
	waitText(t, g.out, "SIG:terminated", 1)
	return done, cancel
}

func running(sid string, atReplyEnd bool) *contract.SessionSummary {
	s := &contract.SessionSummary{SessionID: sid, State: contract.StateRunning}
	if atReplyEnd {
		yes := true
		s.SwitchAtTurnEnd = &yes
	}
	return s
}

// The session stays on the cloud machine: stop {in_cloud} ends claude and asks on the terminal; y
// switches it (turn_end: a reply that started meanwhile ends first), and the daemon's return brings
// it back into this terminal. The answer never reaches claude.
func TestInCloudStopAsksAndSwitches(t *testing.T) {
	sw := &switches{}
	g := terminalRig(t, "ses_20", sw)
	done, _ := stopInCloud(t, g, "ses_20", false)
	waitText(t, g.err, switchQuestion, 1)
	if st := g.d.states(); len(st) != 2 || st[1].State != "exited" {
		t.Fatalf("states %+v", st)
	}
	g.type_(t, "y\n")
	waitText(t, g.err, switchingText, 1)
	if got := sw.all(); len(got) != 1 || got[0] != "ses_20 turn_end" {
		t.Fatalf("bring-backs %v", got)
	}
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_20", Reason: "return"})
	g.d.send(contract.WrapperEventRestart, contract.WrapperRestartEvent{SessionID: "ses_20", Args: []string{"-r", "ses_20"}})
	waitText(t, g.out, "READY", 2)
	g.type_(t, "q")
	if code := exitOf(t, done); code != 3 {
		t.Fatalf("exit %d", code)
	}
	want := "\r\n" + inCloudText + "\r\n" + "\r\n" + switchQuestion + "\r\n" + switchingText + "\r\n" + "\r\n" + returningText(cloudMachine) + "\r\n"
	if got := g.err.String(); got != want {
		t.Fatalf("terminal text %q, want %q", got, want)
	}
	if strings.Contains(g.out.String(), "BYTE:79") {
		t.Fatal("the answer reached claude")
	}
}

// Enter keeps the session on the cloud machine: no bring-back, and the terminal says how to switch.
// A banner while it asks (the lease_lost of the wake) is followed by the question again.
func TestInCloudStopEnterLeavesItInTheCloud(t *testing.T) {
	sw := &switches{}
	g := terminalRig(t, "ses_21", sw)
	done, cancel := stopInCloud(t, g, "ses_21", false)
	waitText(t, g.err, switchQuestion, 1)
	g.d.send(contract.WrapperEventLeaseLost, contract.WrapperLeaseLostEvent{SessionID: "ses_21", Holder: contract.DeviceMachine, HolderName: "the cloud machine", Reason: "sleep"})
	waitText(t, g.out, "moved to the cloud machine", 1)
	waitText(t, g.err, switchQuestion, 2)
	g.type_(t, "\n")
	waitText(t, g.err, staysText, 1)
	cancel()
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit %d", code)
	}
	if got := sw.all(); len(got) != 0 {
		t.Fatalf("bring-backs %v", got)
	}
	if st := g.d.states(); len(st) != 2 {
		t.Fatalf("claude started again: %+v", st)
	}
}

// Without a terminal to ask on, the wrapper only says where the session is.
func TestInCloudStopWithoutATerminalOnlySaysSo(t *testing.T) {
	sw := &switches{}
	g := newRig(t, "--resume", "ses_22")
	g.o.BringBack = sw.bringBack
	done, cancel := stopInCloud(t, g, "ses_22", true)
	waitText(t, g.err, staysText, 1)
	g.type_(t, "1\n") // no question: dropped
	cancel()
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit %d", code)
	}
	if want := "\r\n" + inCloudReplyText + "\r\n" + "\r\n" + staysText + "\r\n"; g.err.String() != want {
		t.Fatalf("terminal text %q, want %q", g.err.String(), want)
	}
	if got := sw.all(); len(got) != 0 {
		t.Fatalf("bring-backs %v", got)
	}
}

// Once the input ended, the question takes its default answer (keep it on the cloud machine).
func TestInCloudStopAfterTheInputEndedKeepsIt(t *testing.T) {
	sw := &switches{}
	g := terminalRig(t, "ses_29", sw)
	g.o.In = strings.NewReader("")
	done, cancel := stopInCloud(t, g, "ses_29", false)
	waitText(t, g.err, staysText, 1)
	cancel()
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit %d", code)
	}
	if want := "\r\n" + inCloudText + "\r\n" + "\r\n" + switchQuestion + "\r\n" + staysText + "\r\n"; g.err.String() != want {
		t.Fatalf("terminal text %q, want %q", g.err.String(), want)
	}
}

// The owner switches the session to this laptop somewhere else, such as on the web page: the daemon's
// return brings it back into the terminal that asks, the question ends, and what is typed next goes
// to claude.
func TestRestartEndsTheSwitchQuestion(t *testing.T) {
	sw := &switches{}
	g := terminalRig(t, "ses_23", sw)
	done, _ := stopInCloud(t, g, "ses_23", true)
	waitText(t, g.err, replyQuestion, 1)
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_23", Reason: "return"})
	g.d.send(contract.WrapperEventRestart, contract.WrapperRestartEvent{SessionID: "ses_23", Args: []string{"-r", "ses_23"}})
	waitText(t, g.out, "READY", 2)
	g.type_(t, "1")
	waitText(t, g.out, "BYTE:31", 1)
	g.type_(t, "q")
	if code := exitOf(t, done); code != 3 {
		t.Fatalf("exit %d", code)
	}
	want := "\r\n" + inCloudReplyText + "\r\n" + "\r\n" + replyQuestion + "\r\n" + returningText(cloudMachine) + "\r\n"
	if got := g.err.String(); got != want {
		t.Fatalf("terminal text %q, want %q", got, want)
	}
	if got := sw.all(); len(got) != 0 {
		t.Fatalf("bring-backs %v", got)
	}
}

// A switch whose session does not come back within wrapperBringBackWaitMs says so.
func TestSwitchThatNeverComesBackSaysSo(t *testing.T) {
	sw := &switches{}
	g := terminalRig(t, "ses_24", sw)
	g.o.ComeBackWait = 200 * time.Millisecond
	done, cancel := stopInCloud(t, g, "ses_24", false)
	waitText(t, g.err, switchQuestion, 1)
	g.type_(t, "y\n")
	waitText(t, g.err, notBackText("ses_24"), 1)
	cancel()
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit %d", code)
	}
}

// While the cloud machine works on a reply: 1 switches when it ends, 2 now (that reply stops there
// and continues here); an answer the question does not know asks again.
func TestInCloudStopWhileTheCloudMachineReplies(t *testing.T) {
	for _, c := range []struct {
		answer, when, text string
		atReplyEnd         bool
	}{
		{"1", contract.BringBackTurnEnd, switchingAtReplyEndText, true},
		{"2", contract.BringBackNow, switchingNowText, false},
	} {
		t.Run(c.when, func(t *testing.T) {
			sw := &switches{reply: func(int, string) (*contract.SessionSummary, error) { return running("ses_25", c.atReplyEnd), nil }}
			g := terminalRig(t, "ses_25", sw)
			done, cancel := stopInCloud(t, g, "ses_25", true)
			waitText(t, g.err, replyQuestion, 1)
			g.type_(t, "maybe\n")
			waitText(t, g.err, replyQuestion, 2)
			g.type_(t, c.answer+"\n")
			waitText(t, g.err, c.text, 1)
			if got := sw.all(); len(got) != 1 || got[0] != "ses_25 "+c.when {
				t.Fatalf("bring-backs %v", got)
			}
			cancel()
			if code := exitOf(t, done); code != 130 {
				t.Fatalf("exit %d", code)
			}
			if strings.Contains(g.err.String(), "did not come back") {
				t.Fatalf("terminal text %q", g.err.String())
			}
		})
	}
}

// A bring-back that fails prints the error and asks again.
func TestSwitchErrorAsksAgain(t *testing.T) {
	sw := &switches{reply: func(n int, _ string) (*contract.SessionSummary, error) {
		if n == 1 {
			return nil, errors.New("the home laptop is not present")
		}
		return nil, nil
	}}
	g := terminalRig(t, "ses_26", sw)
	done, cancel := stopInCloud(t, g, "ses_26", false)
	waitText(t, g.err, switchQuestion, 1)
	g.type_(t, "y\n")
	waitText(t, g.err, "Lunafold: could not switch the session: the home laptop is not present", 1)
	waitText(t, g.err, switchQuestion, 2)
	g.type_(t, "y\n")
	waitText(t, g.err, switchingText, 1)
	cancel()
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit %d", code)
	}
	if got := sw.all(); len(got) != 2 {
		t.Fatalf("bring-backs %v", got)
	}
}

// A daemon restart while the terminal asks: the wrapper registers again with stopped "in_cloud", so
// the new daemon asks no lease and keeps it as a terminal that has the session open; the question
// stays.
func TestDaemonRestartWhileAskingRegistersInCloud(t *testing.T) {
	sw := &switches{}
	g := terminalRig(t, "ses_30", sw)
	n := 0
	g.d.register = func(contract.WrapperHello) (string, error) { n++; return fmt.Sprintf("wrp_%d", n), nil }
	done, cancel := stopInCloud(t, g, "ses_30", false)
	waitText(t, g.err, switchQuestion, 1)
	g.d.drop <- contract.NewError(contract.CodeNotFound, "unknown wrapper")
	waitFor(t, "a second registration", func() bool {
		g.d.mu.Lock()
		defer g.d.mu.Unlock()
		return len(g.d.hellos) == 2
	})
	g.d.mu.Lock()
	h := g.d.hellos[1]
	g.d.mu.Unlock()
	if h.SessionID == nil || *h.SessionID != "ses_30" || h.Stopped != "in_cloud" {
		t.Fatalf("second hello %+v", h)
	}
	g.type_(t, "n\n")
	waitText(t, g.err, staysText, 1)
	cancel()
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit %d", code)
	}
}

// `lunafold claude --resume` while the cloud machine works on a reply offers the same choices: 2
// switches now and claude starts here; Enter keeps the session on the cloud machine.
func TestResumeWhileTheCloudMachineReplies(t *testing.T) {
	question := replyIntro + "\n" + replyQuestion
	t.Run("now", func(t *testing.T) {
		g := newRig(t, "-r", "ses_28")
		sw := &switches{reply: func(int, string) (*contract.SessionSummary, error) { return running("ses_28", false), nil }}
		g.d.register = func(contract.WrapperHello) (string, error) {
			if len(sw.all()) == 0 {
				return "", heldBy("dev_machine")
			}
			return "wrp_28", nil
		}
		g.o.Session = func(context.Context, string) (*contract.SessionSummary, error) { return running("ses_28", false), nil }
		var asked string
		g.o.Ask = func(q string) (string, error) { asked = q; return "2", nil }
		g.o.BringBack = sw.bringBack
		done := g.run(context.Background())
		waitText(t, g.out, "READY", 1)
		g.type_(t, "q")
		if code := exitOf(t, done); code != 3 {
			t.Fatalf("exit %d %q", code, g.err.String())
		}
		if got := sw.all(); asked != question || len(got) != 1 || got[0] != "ses_28 now" || !strings.Contains(g.err.String(), switchingNowText) {
			t.Fatalf("asked %q, bring-backs %v, %q", asked, got, g.err.String())
		}
	})
	t.Run("keep", func(t *testing.T) {
		g := newRig(t, "-r", "ses_28")
		sw := &switches{}
		g.d.register = func(contract.WrapperHello) (string, error) { return "", heldBy("dev_machine") }
		g.o.Session = func(context.Context, string) (*contract.SessionSummary, error) { return running("ses_28", false), nil }
		g.o.Ask = func(string) (string, error) { return "", nil }
		g.o.BringBack = sw.bringBack
		if code := exitOf(t, g.run(context.Background())); code != 1 || !strings.Contains(g.err.String(), resumeStaysText("ses_28")) {
			t.Fatalf("exit %d %q", code, g.err.String())
		}
		if got := sw.all(); len(got) != 0 {
			t.Fatalf("bring-backs %v", got)
		}
	})
}

// A switch that waits for the cloud machine's reply to end has no wrapperBringBackWaitMs limit: the
// limit counts from that reply's end (D-129).
func TestSwitchAtReplyEndWaitsWithoutALimit(t *testing.T) {
	g := newRig(t, "--resume", "ses_27")
	clk := &timerCount{Clock: fakes.NewClock(time.UnixMilli(1_800_000_000_000))}
	start := clk.Now()
	g.o.Clock, g.o.ComeBackWait, g.o.ComeBackPoll = clk, 0, 0
	replyEnds := 300 * time.Second
	reading := func() *contract.SessionSummary {
		if clk.Now().Sub(start) < replyEnds {
			return running("ses_27", true)
		}
		return &contract.SessionSummary{SessionID: "ses_27", State: contract.StateIdle}
	}
	var mu sync.Mutex
	var last time.Duration
	g.d.register = func(contract.WrapperHello) (string, error) {
		mu.Lock()
		last = clk.Now().Sub(start)
		mu.Unlock()
		return "", heldBy("dev_machine")
	}
	g.o.Session = func(context.Context, string) (*contract.SessionSummary, error) { return reading(), nil }
	var asked, when string
	g.o.Ask = func(q string) (string, error) { asked = q; return "1", nil }
	g.o.BringBack = func(_ context.Context, _, w string) (*contract.SessionSummary, error) {
		when = w
		return reading(), nil
	}
	done := g.run(context.Background())
	for i := int32(1); len(done) == 0; i++ {
		waitFor(t, "the poll timer", func() bool { return clk.timers.Load() >= i || len(done) > 0 })
		clk.Advance(time.Second)
	}
	if code := exitOf(t, done); code != 1 || !strings.Contains(g.err.String(), switchingAtReplyEndText) || !strings.Contains(g.err.String(), "did not come back") {
		t.Fatalf("exit %d %q", code, g.err.String())
	}
	if asked != replyIntro+"\n"+replyQuestion || when != contract.BringBackTurnEnd {
		t.Fatalf("asked %q, when %q", asked, when)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := replyEnds + time.Duration(contract.WrapperBringBackWaitMs)*time.Millisecond; last != want {
		t.Fatalf("last registration at %s, want %s", last, want)
	}
}

// "1" (when this reply ends) through a router before 0.1.1, which shows neither switch field and
// ignores when: the reply stops there, and the text says so. Through a 0.1.1 router whose answer has
// no switchAtTurnEnd, the reply ended meanwhile: nothing stopped.
func TestResumeAtReplyEndSaysWhenTheRouterStopsTheReply(t *testing.T) {
	yes := true
	for name, c := range map[string]struct {
		read      *contract.SessionSummary
		want, not string
	}{
		"0.1.0 router": {running("ses_32", false), switchingNowText, switchingText + "\r\n"},
		"0.1.1 router": {&contract.SessionSummary{SessionID: "ses_32", State: contract.StateRunning, CanSwitchToLaptop: &yes}, switchingText + "\r\n", switchingNowText},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t, "-r", "ses_32")
			moved := &contract.SessionSummary{SessionID: "ses_32", State: contract.StateHandoff}
			sw := &switches{reply: func(int, string) (*contract.SessionSummary, error) { return moved, nil }}
			g.d.register = func(contract.WrapperHello) (string, error) {
				if len(sw.all()) == 0 {
					return "", heldBy("dev_machine")
				}
				return "wrp_32", nil
			}
			g.o.Session = func(context.Context, string) (*contract.SessionSummary, error) { return c.read, nil }
			g.o.Ask = func(string) (string, error) { return "1", nil }
			g.o.BringBack = sw.bringBack
			done := g.run(context.Background())
			waitText(t, g.out, "READY", 1)
			g.type_(t, "q")
			if code := exitOf(t, done); code != 3 {
				t.Fatalf("exit %d %q", code, g.err.String())
			}
			if got, out := sw.all(), g.err.String(); len(got) != 1 || got[0] != "ses_32 turn_end" || !strings.Contains(out, c.want) || strings.Contains(out, c.not) {
				t.Fatalf("bring-backs %v, %q", got, out)
			}
		})
	}
}
