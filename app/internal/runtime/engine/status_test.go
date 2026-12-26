package engine

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// lateWarnSyncer is fakes.Syncer as A1 behaves on a lost lease: OnLeaseLost only queues the
// conflict copies, and their lease_lost_edits warning comes later, from A1's own goroutine
// (state.md §8.2), with no call into the engine.
type lateWarnSyncer struct {
	*fakes.Syncer
	lost     chan struct{}
	mu       sync.Mutex
	warnings []contract.Warning
}

func withLateWarnSyncer(ls **lateWarnSyncer) func(*Deps) {
	return func(d *Deps) {
		*ls = &lateWarnSyncer{Syncer: d.Syncer.(*fakes.Syncer), lost: make(chan struct{}, 1)}
		d.Syncer = *ls
	}
}

func (s *lateWarnSyncer) OnLeaseLost(contract.LostLease) {
	select {
	case s.lost <- struct{}{}:
	default:
	}
}

func (s *lateWarnSyncer) Warnings() []contract.Warning {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]contract.Warning(nil), s.warnings...)
}

// copiesMade is A1 done with the conflict copies: it raises lease_lost_edits.
func (s *lateWarnSyncer) copiesMade(t *testing.T) {
	t.Helper()
	select {
	case <-s.lost:
	case <-time.After(waitMax):
		t.Fatal("Syncer.OnLeaseLost not called")
	}
	s.mu.Lock()
	s.warnings = append(s.warnings, contract.Warning{Code: contract.WarnLeaseLostEdits,
		Message: "edits made after the session lease was lost were kept as conflict copies",
		Details: map[string]any{"spaceId": spaceID, "cwd": "proj", "paths": []string{"proj/late.md"}}})
	s.mu.Unlock()
}

// statusQuiet lets every device.status already kicked go out: a burst of kicks sends one at once
// and one more after deviceStatusMinIntervalMs. Behind it the next kick sends at once: a slow computer sends the first one
// late, and the clock goes on until its interval is over.
func statusQuiet(h *harness) {
	h.t.Helper()
	const gap = contract.DeviceStatusMinIntervalMs*time.Millisecond + statusGapMargin
	h.advance(2*gap-time.Second, 100*time.Millisecond)
	settle()
	h.advanceUntil("the end of the last device.status's interval", 100*time.Millisecond, 2*gap, func() bool {
		h.e.mu.Lock()
		defer h.e.mu.Unlock()
		return h.e.now().Sub(h.e.lastStat) >= gap
	})
}

// routerHasWarning reports whether the last device.status the router got lists code.
func routerHasWarning(h *harness, code contract.WarningCode) bool {
	sts := testrouter.OfType[*contract.DeviceStatusMsg](h.r)
	return len(sts) > 0 && slices.ContainsFunc(sts[len(sts)-1].Status.Warnings, func(w contract.Warning) bool { return w.Code == code })
}

// expectWarningSent fails unless a device.status with lease_lost_edits reaches the router within
// deviceStatusMinIntervalMs (fake time, plus the steps' slack), long before the next StatusEvery tick.
func expectWarningSent(t *testing.T, h *harness) {
	t.Helper()
	if routerHasWarning(h, contract.WarnLeaseLostEdits) {
		t.Fatal("lease_lost_edits sent before A1 raised it")
	}
	h.advanceUntil("a device.status with lease_lost_edits", 250*time.Millisecond,
		time.Duration(contract.DeviceStatusMinIntervalMs)*time.Millisecond+2*time.Second, func() bool {
			return routerHasWarning(h, contract.WarnLeaseLostEdits)
		})
}

// The router drops a device.status it reads sooner than deviceStatusMinIntervalMs after the last
// one it took (router control/ws.ts), and it can read that one late, so the device keeps a margin.
// Sent exactly deviceStatusMinIntervalMs apart, the device.status with a lost lease's
// lease_lost_edits reached the router 5001 ms after the one before it in chaos S1b, and was dropped
// once the router read the earlier one a few ms later (CI run 50208712256).
func TestDeviceStatusKeepsAMarginOverTheRoutersGap(t *testing.T) {
	h := newHarness(t)
	statusQuiet(h)
	n := countType[*contract.DeviceStatusMsg](h)
	h.e.RefreshStatus()
	h.waitFor("a device.status", func([]contract.Message) bool { return countType[*contract.DeviceStatusMsg](h) == n+1 })
	h.e.RefreshStatus()
	minGap := time.Duration(contract.DeviceStatusMinIntervalMs) * time.Millisecond
	took := h.advanceUntil("the next device.status", 100*time.Millisecond, 4*minGap, func() bool {
		return countType[*contract.DeviceStatusMsg](h) == n+2
	})
	if took < minGap+500*time.Millisecond {
		t.Fatalf("the next device.status went out %v after the one before it; the router drops one it reads sooner than %v after the last", took, minGap)
	}
}

// agents.md §3.6: the web page lists the device's warnings and shows no code of an agent's status, so
// agent_login_expiring goes out as both, with the date and the command. It is no reason of its own to send another
// device.status.
func TestDeviceStatusWarnsBeforeALoginEnds(t *testing.T) {
	h := newHarness(t)
	end := h.clk.Now().Add(9 * 24 * time.Hour)
	set := func(at time.Time, ws ...contract.WarningCode) {
		ms := at.UnixMilli()
		h.adapter.Auth = contract.AgentAuthStatus{Agent: "claude", OK: true, LoginExpiresAt: &ms, Warnings: ws}
	}
	send := func() []contract.Warning {
		t.Helper()
		n := countType[*contract.DeviceStatusMsg](h)
		h.e.RefreshStatus()
		h.advanceUntil("a device.status", 100*time.Millisecond, 10*time.Second, func() bool { return countType[*contract.DeviceStatusMsg](h) > n })
		sts := testrouter.OfType[*contract.DeviceStatusMsg](h.r)
		return sts[len(sts)-1].Status.Warnings
	}
	statusQuiet(h)
	set(end)
	if ws := send(); len(ws) != 0 {
		t.Fatalf("warnings %+v before the adapter warns", ws)
	}
	for _, c := range []struct {
		at   time.Time
		says string
	}{{end, " ends on " + end.UTC().Format("Jan 2, 2006") + " at the latest. "}, {end.AddDate(0, -1, 0), " ended on " + end.UTC().AddDate(0, -1, 0).Format("Jan 2, 2006") + ". "}} {
		statusQuiet(h)
		set(c.at, contract.WarnAgentLoginExpiring)
		ws := send()
		if len(ws) != 1 || ws[0].Code != contract.WarnAgentLoginExpiring || ws[0].Details["agent"] != "claude" || ws[0].Details["loginExpiresAt"] != c.at.UnixMilli() ||
			!strings.Contains(ws[0].Message, c.says) || !strings.HasSuffix(ws[0].Message, ": lunafold agent login claude --on <server>") {
			t.Fatalf("warnings %+v, want one that says %q", ws, c.says)
		}
	}
	statusQuiet(h)
	if h.e.reportDue() {
		t.Fatal("the warning counts as one that was not sent")
	}
}

// The lease change kicks device.status, but A1 raises lease_lost_edits after those statuses went
// out, and nothing kicks again: the warning must still reach the router within
// deviceStatusMinIntervalMs, not with the StatusEvery tick up to a minute later (CI run
// 50208712256, chaos S1b: the thawed machine's warning came after the test's 30 s wait).
func TestDeviceStatusSendsAWarningRaisedAfterTheLeaseLoss(t *testing.T) {
	var ls *lateWarnSyncer
	h := newHarness(t, withLateWarnSyncer(&ls))
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	statusQuiet(h)
	h.mustAck(&contract.LeaseLostMsg{SessionID: sidA, Epoch: 2, Reason: "superseded"})
	h.waitGone(sidA)
	statusQuiet(h)
	ls.copiesMade(t)
	expectWarningSent(t, h)
}

// The welcome that tells a reconnecting device its lease is gone is handled before its socket is
// ready (wsclient: OnWelcome, then ConnReady), so the statuses the loss and the welcome kick can
// find no ready socket and send nothing. Once it is ready, the warning raised meanwhile must reach
// the router within deviceStatusMinIntervalMs.
func TestDeviceStatusSendsAWarningWhoseKicksFoundNoSocket(t *testing.T) {
	var ls *lateWarnSyncer
	h := newHarness(t, withLateWarnSyncer(&ls))
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	statusQuiet(h)
	h.r.SetState(contract.ConnDisconnected)
	h.e.OnDisconnect()
	h.r.SetState(contract.ConnConnecting)
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{}})
	h.waitGone(sidA)
	ls.copiesMade(t)
	settle()
	h.r.SetState(contract.ConnReady)
	expectWarningSent(t, h)
}
