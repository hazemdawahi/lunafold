//go:build !windows

package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// machine.md §1.7: two starts at once (goroutines here; runners sharing the volume take the same flock) install a
// tree once; an install waits while someone else holds the lock, and its context ends the wait.
func TestInstallTreeLock(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	ready := readyFile("index.js")
	var fills atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := installTree(ctx, root, "0.118.1", "k", time.Minute, func(_ context.Context, staging string) error {
				fills.Add(1)
				time.Sleep(50 * time.Millisecond)
				return os.WriteFile(filepath.Join(staging, "index.js"), []byte("x"), 0o644)
			}, ready)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := fills.Load(); n != 1 {
		t.Fatalf("8 concurrent installs ran %d fills, want 1", n)
	}

	f, err := os.OpenFile(filepath.Join(root, ".lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	fill := func(_ context.Context, staging string) error {
		return os.WriteFile(filepath.Join(staging, "index.js"), []byte("y"), 0o644)
	}
	cctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	_, err = installTree(cctx, root, "0.118.2", "k", time.Minute, fill, ready)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting for a held lock: %v, want the context's deadline", err)
	}
	_, err = installTree(ctx, root, "0.118.2", "k", 300*time.Millisecond, fill, ready)
	if err == nil || err.Error() != "waiting for another install: timed out" {
		t.Fatalf("waiting longer than the install timeout: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := installTree(ctx, root, "0.118.2", "k", time.Minute, fill, ready)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("installed while another holder had the lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil || treeKey(filepath.Join(root, "0.118.2")) != "k" {
			t.Fatalf("after the lock was released: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the install did not take the released lock")
	}
}
