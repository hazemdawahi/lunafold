package engine

import (
	"bufio"
	"encoding/json"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// stopsReading is an agent that answers initialize and session/resume, then reads nothing more of
// its stdin once a session/prompt came: the turn runs on, and every later write to the agent blocks
// as on a full pipe.
func stopsReading(p *fakes.Process) {
	s := &scripted{p: p}
	go func() {
		r := bufio.NewReader(p.AgentIn())
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				p.Exit(nil)
				return
			}
			var m rpcIn
			if json.Unmarshal(line, &m) != nil {
				continue
			}
			switch m.Method {
			case "initialize":
				s.reply(m.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}})
			case "session/resume":
				s.reply(m.ID, map[string]any{})
			case "session/prompt":
				return
			}
		}
	}()
}

// stuckTurn starts a turn whose agent then stops reading its stdin.
func stuckTurn(t *testing.T) (*harness, *fakes.Process) {
	t.Helper()
	h := newHarness(t, func(d *Deps) { d.Timing.AgentExitWait = 300 * time.Millisecond })
	h.script = stopsReading
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "x")
	p := h.proc(0)
	// Runs before the harness stops: ending the process also ends a write nothing bounded.
	t.Cleanup(func() { p.Exit(nil) })
	return h, p
}

// agentEnded waits for the SIGTERM an agent that stopped reading gets once a write to it made no
// progress for agentExitWaitMs (real time), then moves the fake clock to the SIGKILL that ends it.
func agentEnded(t *testing.T, h *harness, p *fakes.Process) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !slices.Contains(p.Signals(), os.Signal(syscall.SIGTERM)) {
		if time.Now().After(deadline) {
			t.Fatalf("no SIGTERM after 10s: the write to the agent that stopped reading still blocks (signals %v)", p.Signals())
		}
		time.Sleep(5 * time.Millisecond)
	}
	exited := waitDone(p)
	h.advanceUntil("agent killed", 500*time.Millisecond, 10*time.Second, func() bool {
		select {
		case <-exited:
			return true
		default:
			return false
		}
	})
	if sig := p.Signals(); sig[len(sig)-1] != os.Kill {
		t.Fatalf("signals %v, want SIGTERM, then SIGKILL", sig)
	}
}

// A self-fence cancels the turn: its session/cancel to an agent that stopped reading gives up after
// agentExitWaitMs, so the lease manager's announcement, which A1's commits wait for, ends; the
// agent is then ended.
func TestSelfFenceWithAnAgentThatStoppedReading(t *testing.T) {
	h, p := stuckTurn(t)
	fenced := make(chan struct{})
	go func() {
		h.leases.Fence(sidA)
		close(fenced)
	}()
	select {
	case <-fenced:
	case <-time.After(10 * time.Second):
		t.Fatal("the self-fence still waits for session/cancel to an agent that stopped reading")
	}
	agentEnded(t, h, p)
}

// A handoff (lease.revoke now) cuts the turn of an agent that stopped reading: the agent is ended
// (R3) and lease.release goes out.
func TestRevokeWithAnAgentThatStoppedReading(t *testing.T) {
	h, p := stuckTurn(t)
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeModeChange, When: "now", DeadlineMs: &deadline})
	agentEnded(t, h, p)
	h.advanceUntil("lease.release", 500*time.Millisecond, 60*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
}
