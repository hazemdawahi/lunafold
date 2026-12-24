package daemon

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// Two daemons started at the same moment (terminals restored together, each running
// `lunafold daemon start`): exactly one runs; the other ends with ErrAlreadyRunning before it
// touches the socket or the state (R3 of the review, D-187).
func TestTwoDaemonsStartedAtOnce(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan error, 2)
	var gate sync.WaitGroup
	gate.Add(1)
	for range 2 {
		go func() {
			gate.Wait()
			results <- Run(ctx, e.opts)
		}()
	}
	gate.Done()
	select {
	case err := <-results:
		if !errors.Is(err, ErrAlreadyRunning) {
			t.Fatalf("the second daemon ended with %v, want ErrAlreadyRunning", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("two daemons run")
	}
	c := control.NewClient(e.paths.Socket)
	waitFor(t, func() bool {
		st, err := c.Status(context.Background())
		return err == nil && st.Router.Connected
	})
	cancel()
	select {
	case err := <-results:
		if err != nil {
			t.Fatalf("the daemon that ran: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the daemon did not stop")
	}
	if len(e.router.Hellos()) != 1 {
		t.Fatalf("%d hellos: the second daemon reached the router", len(e.router.Hellos()))
	}
}

// holdLock is a daemon that holds its lock in dir until it is killed (TestMain).
func holdLock(dir string) {
	if _, err := lockDaemon(filepath.Join(dir, "daemon.lock")); err != nil {
		panic(err)
	}
	fmt.Println("locked")
	time.Sleep(time.Hour)
}

// The lock is free once its holder ended, however it ended; where that takes a moment, the next
// daemon waits for it (D-427).
func TestLockOfAKilledDaemon(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "lock")
	cmd.Env = append(os.Environ(), programEnv+"="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil {
		t.Fatalf("%q %v", line, err)
	}
	if _, err := lockDaemon(filepath.Join(dir, "daemon.lock")); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("a held lock: %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	release, err := lockDaemon(filepath.Join(dir, "daemon.lock"))
	if err != nil {
		t.Fatalf("the lock of a dead daemon: %v", err)
	}
	release()
}

func TestWaitLock(t *testing.T) {
	held := 3
	if err := waitLock(func() error {
		if held--; held >= 0 {
			return syscall.EWOULDBLOCK
		}
		return nil
	}, time.Minute); err != nil || held != -1 {
		t.Fatalf("a lock let go: %v", err)
	}
	const wait = 120 * time.Millisecond
	began := time.Now()
	if err := waitLock(func() error { return syscall.EWOULDBLOCK }, wait); !errors.Is(err, syscall.EWOULDBLOCK) || time.Since(began) < wait {
		t.Fatalf("a held lock: %v after %s", err, time.Since(began))
	}
	broken, tries := errors.New("broken"), 0
	if err := waitLock(func() error { tries++; return broken }, time.Minute); err != broken || tries != 1 {
		t.Fatalf("another failure: %v after %d tries", err, tries)
	}
}
