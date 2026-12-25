package wrapper

import (
	"context"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// No other device has the session (a reply cut by a sleep, D-454): the lease_lost event has no holder,
// and the banner names no device, nor do the return's texts that follow without a name.
func TestLeaseLostWithoutAHolderNamesNoDevice(t *testing.T) {
	g := newRig(t, "--resume", "ses_14")
	ctx, cancel := context.WithCancel(context.Background())
	done := g.run(ctx)
	waitText(t, g.out, "READY", 1)
	g.d.send(contract.WrapperEventLeaseLost, contract.WrapperLeaseLostEvent{SessionID: "ses_14", Reason: "sleep"})
	waitText(t, g.out, "Lunafold: the reply stopped. This session goes on here by itself.", 1)
	if out := g.out.String(); strings.Contains(out, "moved to") {
		t.Fatalf("the banner names a device: %q", out)
	}
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_14", Reason: "return"})
	waitText(t, g.err, "continuing this session here", 1)
	if got, want := g.err.String(), "\r\nLunafold: continuing this session here.\r\n"; got != want {
		t.Fatalf("terminal text %q, want %q", got, want)
	}
	cancel()
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit %d", code)
	}
}

// Another agent goes on with the session: the terminal says which one, and `--resume` too, instead of what is told of another
// device (agents.md §4.4).
func TestAnotherAgentGoesOn(t *testing.T) {
	const goesOn = "Lunafold: you picked OpenCode for this session. To write with Claude again, pick it in the app."
	g := newRig(t, "--resume", "ses_17")
	ctx, cancel := context.WithCancel(context.Background())
	done := g.run(ctx)
	waitText(t, g.out, "READY", 1)
	g.d.send(contract.WrapperEventLeaseLost, contract.WrapperLeaseLostEvent{SessionID: "ses_17", Agent: "opencode", Reason: "owner"})
	waitText(t, g.out, goesOn, 1)
	cancel()
	exitOf(t, done)

	g = newRig(t, "--resume", "ses_18")
	g.o.DeviceID = "dev_this_mac"
	g.d.register = func(contract.WrapperHello) (string, error) {
		return "", contract.NewError(contract.CodeLeaseHeld, "held").WithDetails(map[string]any{"holderDeviceId": "dev_this_mac", "holderKind": "laptop", "agent": "opencode", "sessionId": "ses_19"})
	}
	if code := exitOf(t, g.run(context.Background())); code != 1 || !strings.Contains(g.err.String(), goesOn) || strings.Contains(g.err.String(), "busy") {
		t.Fatalf("exit %d %q", code, g.err.String())
	}
}

// A stop {lease_lost} without a name after that banner names no device either (agents.md §4.4).
func TestStopAfterLeaseLostWithoutAHolderNamesNoDevice(t *testing.T) {
	g := newRig(t, "--resume", "ses_15")
	ctx, cancel := context.WithCancel(context.Background())
	done := g.run(ctx)
	waitText(t, g.out, "READY", 1)
	g.d.send(contract.WrapperEventLeaseLost, contract.WrapperLeaseLostEvent{SessionID: "ses_15", Reason: "sleep"})
	waitText(t, g.out, "Lunafold: the reply stopped. This session goes on here by itself.", 1)
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_15", Reason: "lease_lost"})
	waitText(t, g.err, "Lunafold:", 1)
	want := "\r\nLunafold: this terminal no longer runs this session. Exit, then run \"lunafold claude --resume ses_15\".\r\n"
	if got := g.err.String(); got != want {
		t.Fatalf("terminal text %q, want %q", got, want)
	}
	cancel()
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit %d", code)
	}
}

// While the laptop slept the owner put the session on the cloud machine: the in_cloud stop says so, and
// when he switches back the return's text names that machine again.
func TestReturnAfterInCloudNamesTheCloudMachine(t *testing.T) {
	g := newRig(t, "--resume", "ses_16")
	ctx, cancel := context.WithCancel(context.Background())
	done := g.run(ctx)
	waitText(t, g.out, "READY", 1)
	g.d.send(contract.WrapperEventLeaseLost, contract.WrapperLeaseLostEvent{SessionID: "ses_16", Reason: "sleep"})
	waitText(t, g.out, "goes on here by itself", 1)
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_16", Reason: "in_cloud"})
	waitText(t, g.err, inCloudText, 1)
	g.d.send(contract.WrapperEventStop, contract.WrapperStopEvent{SessionID: "ses_16", Reason: "return"})
	waitText(t, g.err, returningText(cloudMachine), 1)
	cancel()
	if code := exitOf(t, done); code != 130 {
		t.Fatalf("exit %d", code)
	}
}
