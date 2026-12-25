package keepawake

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Variables for the tests.
var (
	inhibit  = "systemd-inhibit"
	supplies = "/sys/class/power_supply"
)

// onMains reports that no battery of this computer empties. The battery of a mouse is a supply too, of the scope Device.
func onMains(context.Context) bool {
	found, _ := filepath.Glob(filepath.Join(supplies, "*"))
	for _, dir := range found {
		says := func(name string) string {
			b, _ := os.ReadFile(filepath.Join(dir, name))
			return strings.TrimSpace(string(b))
		}
		if says("type") == "Battery" && says("scope") != "Device" && says("status") == "Discharging" {
			return false
		}
	}
	return true
}

// lock takes logind's idle lock (systemd-inhibit(1)) for a cat that ends with its input, so with this process, however that
// ends.
func lock() (release func(), over <-chan struct{}, err error) {
	return start(exec.Command(inhibit, "--what=idle", "--who=Lunafold", "--why=A server waits for files from this computer", "--mode=block", "cat"))
}
