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
