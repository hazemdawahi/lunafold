//go:build darwin || linux

package datasync

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// What the end to end tests tell a device under LUNAFOLD_TEST_HOOKS=1.
const (
	// TestDiskEnv names a file with "<free> <total>": what the device believes of its disk at that moment, in bytes. So a test
	// has a full disk, or room for forty gigabytes, and fills no real one.
	TestDiskEnv = "LUNAFOLD_TEST_DATA_DISK"
	// TestQuietEnv is how many milliseconds a file and a workspace stand still before they count.
	TestQuietEnv = "LUNAFOLD_TEST_DATA_QUIET_MS"
)

// ForTests are the options with what an end to end test says. The caller knows that this is one.
func (o DeviceOptions) ForTests() DeviceOptions {
	if ms, err := strconv.Atoi(os.Getenv(TestQuietEnv)); err == nil {
		o.Quiet = time.Duration(ms) * time.Millisecond
	}
	if file := os.Getenv(TestDiskEnv); file != "" {
		o.Disk = func(string) (free, total int64, err error) {
			said, err := os.ReadFile(file)
			if err == nil {
				_, err = fmt.Sscan(string(said), &free, &total)
			}
			return free, total, err
		}
	}
	return o
}
