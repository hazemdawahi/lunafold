package starts

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// What the end to end tests tell a device under LUNAFOLD_TEST_HOOKS=1.
const (
	// TestKillEnv names a file with the name of a step (Options.At): the program that comes to it kills itself there.
	TestKillEnv = "LUNAFOLD_TEST_START_KILL"
	// testQuietEnv is the one of the big files (datasync.TestQuietEnv): after it the results of a job are looked at again.
	testQuietEnv = "LUNAFOLD_TEST_DATA_QUIET_MS"
)

// TestKillAt is Options.At of a program that an end to end test runs, nil for any other. The file is renamed first, so the next
// program goes on.
func TestKillAt() func(jobID, step string) {
	file := os.Getenv(TestKillEnv)
	if file == "" || os.Getenv(control.TestHooksEnv) != "1" {
		return nil
	}
	return func(_, step string) {
		if b, err := os.ReadFile(file); err != nil || strings.TrimSpace(string(b)) != step || os.Rename(file, file+".hit") != nil {
			return
		}
		if me, err := os.FindProcess(os.Getpid()); err == nil {
			_ = me.Kill()
		}
		select {} // the system takes a moment
	}
}

// settle is how long a big file stands still before the router hears of it (dataSettleMs).
func settle() time.Duration {
	if os.Getenv(control.TestHooksEnv) == "1" {
		if ms, err := strconv.Atoi(os.Getenv(testQuietEnv)); err == nil && ms > 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return contract.DataSettleMs * time.Millisecond
}
