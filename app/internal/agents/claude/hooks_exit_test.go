package claude

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// liveClaude stands for a running claude that has the session open: a process with a live file in
// <cfg>/sessions.
type liveClaude struct{ cmd *exec.Cmd }

func startClaude(t *testing.T, r *hookRig) *liveClaude {
	t.Helper()
	c := sleeper()
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	pid := strconv.Itoa(c.Process.Pid)
	writeFile(t, filepath.Join(r.e.cfg, "sessions", pid+".json"),
		`{"pid":`+pid+`,"sessionId":"`+testSID+`","cwd":`+jsonString(r.e.space)+`,"status":"idle"}`)
	return &liveClaude{cmd: c}
}

func (c *liveClaude) pid() int64 { return int64(c.cmd.Process.Pid) }

func (c *liveClaude) exit() { _ = c.cmd.Process.Kill(); _ = c.cmd.Wait() }

func (c *liveClaude) hook(t *testing.T, r *hookRig, event string, extra map[string]any) {
	t.Helper()
	r.callFrom(t, WithHookCaller(context.Background(), HookCaller{PID: c.pid()}), event, extra)
}

// A terminal whose claude was killed ran no SessionEnd hook: it has the session open no more, and nobody reports it.
func TestAKilledTerminalIsNotAttached(t *testing.T) {
	r := newHookRig(t)
	c := startClaude(t, r)
	c.hook(t, r, "SessionStart", map[string]any{"source": "startup"})
	if a := r.e.a.Attachment(testSID); a == nil || a.PID == nil || *a.PID != c.pid() {
		t.Fatalf("attached while it runs: %+v", a)
	}
	c.exit()
	if a := r.e.a.Attachment(testSID); a != nil {
		t.Fatalf("attached after it was killed: %+v", a)
	}
}

// An unwrapped claude that exits while online gives its terminal lease back (D-128): after its
// SessionEnd registration without the terminal, once its process is gone and no other process has
// the session open, A3 gives back the lease of that epoch (Closed) as at a wrapped terminal's close.
// A wrapped claude's exit is its wrapper's; the lease of the epoch a tui grant brings back is the
// return's (D-121); a session another terminal still has, or whose lease another device holds,
// keeps it.
func TestUnwrappedTerminalExitGivesTheLeaseBack(t *testing.T) {
	rig := func(t *testing.T, mod func(r *hookRig, c *liveClaude)) (*hookRig, *liveClaude, func() []string) {
		r := newHookRig(t)
		var mu sync.Mutex
		var closed []string
		r.h.d.Closed = func(sid string, epoch int64) {
			regs := 0
			for _, m := range r.router.Sent() {
				if _, ok := m.(*contract.SessionRegisterMsg); ok {
					regs++
				}
			}
			mu.Lock()
			closed = append(closed, sid+":"+strconv.FormatInt(epoch, 10)+":"+strconv.Itoa(regs))
			mu.Unlock()
		}
		c := startClaude(t, r)
		if mod != nil {
			mod(r, c)
		}
		c.hook(t, r, "SessionStart", map[string]any{"source": "startup"})
		return r, c, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), closed...)
		}
	}
	end := map[string]any{"reason": "prompt_input_exit"}

	t.Run("given back once the claude is gone", func(t *testing.T) {
		r, c, closed := rig(t, nil)
		c.hook(t, r, "SessionEnd", end)
		time.Sleep(100 * time.Millisecond)
		if got := closed(); len(got) != 0 {
			t.Fatalf("given back while the claude still runs: %v", got)
		}
		c.exit()
		for start := time.Now(); len(closed()) == 0 && time.Since(start) < 5*time.Second; {
			time.Sleep(5 * time.Millisecond)
		}
		_ = r.h.Close()
		if got := closed(); len(got) != 1 || got[0] != testSID+":1:2" {
			t.Fatalf("closes %v, want the lease of epoch 1 after the registration without the terminal", got)
		}
	})
	t.Run("wrapped: the wrapper gives it back", func(t *testing.T) {
		r, c, closed := rig(t, func(r *hookRig, c *liveClaude) {
			r.h.d.Wrapped = func(pid int64) bool { return pid == c.pid() }
		})
		c.hook(t, r, "SessionEnd", end)
		c.exit()
		settled(r)
		if got := closed(); len(got) != 0 {
			t.Fatalf("closes %v", got)
		}
	})
	t.Run("the return's epoch stays the return's", func(t *testing.T) {
		r, c, closed := rig(t, func(r *hookRig, _ *liveClaude) {
			r.h.d.Returning = func(sid string, epoch int64) bool { return sid == testSID && epoch == 1 }
		})
		c.hook(t, r, "SessionEnd", end)
		c.exit()
		settled(r)
		if got := closed(); len(got) != 0 {
			t.Fatalf("closes %v", got)
		}
	})
	t.Run("another terminal still has the session", func(t *testing.T) {
		r, c, closed := rig(t, nil)
		startClaude(t, r)
		c.hook(t, r, "SessionEnd", end)
		c.exit()
		settled(r)
		if got := closed(); len(got) != 0 {
			t.Fatalf("closes %v", got)
		}
	})
	t.Run("another device holds the lease", func(t *testing.T) {
		r, c, closed := rig(t, nil)
		r.oracle.Lose(testSID)
		c.hook(t, r, "SessionEnd", end)
		c.exit()
		settled(r)
		if got := closed(); len(got) != 0 {
			t.Fatalf("closes %v", got)
		}
	})
	// The wait for the claude's process runs off the session's hook queue: later hook work for the
	// session (a claude reopened at once) does not wait for it, and Close ends it.
	t.Run("the wait runs off the hook queue and ends at Close", func(t *testing.T) {
		r, c, closed := rig(t, nil)
		r.h.exitMax = 3 * time.Second
		regs := func() int {
			n := 0
			for _, m := range r.router.Sent() {
				if _, ok := m.(*contract.SessionRegisterMsg); ok {
					n++
				}
			}
			return n
		}
		c.hook(t, r, "SessionEnd", end) // c still runs: its process is awaited
		waitRegs := func(n int, what string) {
			for start := time.Now(); regs() < n; time.Sleep(5 * time.Millisecond) {
				if time.Since(start) > time.Second {
					t.Fatalf("%s: %d registrations, want %d", what, regs(), n)
				}
			}
		}
		waitRegs(2, "the SessionEnd registration")
		running := func() bool {
			for _, s := range r.events.States() {
				if s.State == contract.HolderRunning {
					return true
				}
			}
			return false
		}
		r.callFrom(t, context.Background(), "UserPromptSubmit", map[string]any{"prompt": "go"})
		for start := time.Now(); !running(); time.Sleep(5 * time.Millisecond) {
			if time.Since(start) > time.Second {
				t.Fatal("the next turn's state waited for the exiting claude")
			}
		}
		start := time.Now()
		_ = r.h.Close()
		if d := time.Since(start); d > time.Second {
			t.Fatalf("Close waited %v for the exiting claude", d)
		}
		if got := closed(); len(got) != 0 {
			t.Fatalf("closes %v", got)
		}
	})
}

// settled lets the exit work of a claude that exited end, then closes the handler.
func settled(r *hookRig) {
	time.Sleep(200 * time.Millisecond)
	_ = r.h.Close()
}

// A pid in a file is that of the process which wrote it, and not of one that Windows gave it to a moment later. Only a time that a file
// system rounded leaves room for more.
func TestWrittenBy(t *testing.T) {
	at := time.Unix(1_798_000_000, 0)
	for mod, most := range map[time.Time]time.Duration{at: registrySlack, at.Add(700 * time.Millisecond): 50 * time.Millisecond} {
		if got := writtenBy(mod).Sub(mod); got != most {
			t.Errorf("a file of %v: a process that began %v after it counts, want %v", mod, got, most)
		}
	}
}
