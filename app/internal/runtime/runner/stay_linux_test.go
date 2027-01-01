package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

// Whoever ends what the last runner left behind may meet a keeper in the moment of its start.
func TestAKeeperIsKnownFromItsFirstMoment(t *testing.T) {
	// Until the system has put a new program in place it looks like the one that starts it. That is the launcher (jobs.md §4), and
	// not a test: so this test starts itself once more with the launcher's word.
	if !slices.Contains(os.Args, "__launch") {
		if said, err := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "__launch").CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, said)
		}
		return
	}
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
