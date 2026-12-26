//go:build !windows

package proc

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// Alive reports whether pid still runs (EPERM: it runs as another user).
func Alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// AliveSince is Alive for a pid that was written down at a time. Only Windows, which gives a pid out
// again soon, looks at the time (D-428).
func AliveSince(pid int, _ time.Time) bool { return Alive(pid) }

// Command is exec.CommandContext for a program that shows nothing; on Windows it gets no window
// (D-428).
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}

// EndWithThis does nothing here: only a PC has the supervisor that asks for it (D-869).
func EndWithThis(int) (done func(), err error) { return func() {}, nil }

// Output runs a program without input and returns what it wrote to its standard output. The end of ctx ends it with all
// that it started; one of those that left its process group and keeps the output open is waited for grace at most.
func Output(ctx context.Context, grace time.Duration, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = grace
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.Bytes(), err
}
