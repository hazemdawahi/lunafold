package runner

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// Whoever ends what the last runner left behind may meet a keeper in the moment of its start.
func TestAKeeperIsKnownFromItsFirstMoment(t *testing.T) {
	keeper := func() *exec.Cmd {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-c", "read x; :", "__keep")
		if _, err := cmd.StdinPipe(); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	for i := range 200 {
		cmd := keeper()
		known := isKeeper(cmd.Process.Pid)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if !known {
			t.Fatalf("start %d: this keeper would have been ended", i)
		}
	}
	cmd := keeper()
	defer func() { _ = cmd.Wait() }()
	_ = cmd.Process.Kill()
	for end := time.Now().Add(10 * time.Second); !hasEnded(filepath.Join("/proc", strconv.Itoa(cmd.Process.Pid))); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it did not end")
		}
	}
	if isKeeper(cmd.Process.Pid) {
		t.Error("one that ended")
	}
}
