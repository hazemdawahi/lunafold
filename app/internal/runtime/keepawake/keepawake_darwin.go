package keepawake

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// The system's own programs. Variables for the tests.
var (
	pmset      = "/usr/bin/pmset"
	caffeinate = "/usr/bin/caffeinate"
)

// onMains reports whether this Mac draws from the wall. A Mac without a battery always does.
func onMains(ctx context.Context) bool {
	out, err := exec.CommandContext(ctx, pmset, "-g", "batt").Output()
	return err == nil && strings.Contains(string(out), "'AC Power'")
}

func offered() bool { return true }

// lock prevents idle sleep (caffeinate(8)): -i, and -w to end with this process, however that ends.
func lock() (release func(), over <-chan struct{}, err error) {
	return start(exec.Command(caffeinate, "-i", "-w", strconv.Itoa(os.Getpid())))
}
