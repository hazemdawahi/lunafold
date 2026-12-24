//go:build !windows

package wrapper

import (
	"context"
	"os"
	"syscall"
	"testing"
)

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
