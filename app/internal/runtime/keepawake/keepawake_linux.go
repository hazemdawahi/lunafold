package keepawake

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	system "github.com/hazemdawahi/lunafold/app/internal/runtime/power"
)

// Variables for the tests.
var (
	inhibit  = "systemd-inhibit"
	supplies = "/sys/class/power_supply"
	inWSL    = system.InWSL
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

// offered: in WSL 2 a lock of this Linux means nothing to Windows, which decides about the sleep.
func offered() bool {
	_, err := exec.LookPath(inhibit)
	return err == nil && !inWSL()
}

// lock takes logind's idle lock (systemd-inhibit(1)) for a cat that ends with its input, so with this process, however that
// ends.
func lock() (release func(), over <-chan struct{}, err error) {
	if !offered() {
		return nil, nil, errors.New("not here")
	}
	return start(exec.Command(inhibit, "--what=idle", "--who=Lunafold", "--why=Lunafold runs a command here or moves files", "--mode=block", "cat"))
}
