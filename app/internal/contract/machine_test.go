package contract

import (
	"slices"
	"testing"
)

func TestMachineNpmConfigArgs(t *testing.T) {
	args := MachineNpmConfigArgs()
	user := args[slices.Index(args, "--userconfig")+1]
	global := args[slices.Index(args, "--globalconfig")+1]
	if user != "/dev/null" || global != MachineEmptyNpmrc {
		t.Fatalf("npm config flags %q: want --userconfig /dev/null --globalconfig %s", args, MachineEmptyNpmrc)
	}
	// npm exits 1 ("double-loading config") when both name the same file.
	if user == global {
		t.Fatalf("user and global npm config are the same file %q", user)
	}
	args[1] = "changed"
	if MachineNpmConfigArgs()[1] != "/dev/null" {
		t.Fatal("MachineNpmConfigArgs returns a shared slice")
	}
}
