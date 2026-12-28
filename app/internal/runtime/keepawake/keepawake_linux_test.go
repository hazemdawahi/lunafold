package keepawake

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

var lockFile string

// power is a computer with a battery, a wireless mouse whose own battery always empties, and a stand-in for
// systemd-inhibit that notes its process while it holds and checks what it was asked.
func power(t *testing.T) (set func(mains bool)) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, text string, perm os.FileMode) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+".new", []byte(text), perm); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".new", path); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{"AC/type": "Mains", "AC/online": "1", "BAT0/type": "Battery", "BAT0/scope": "System",
		"mouse/type": "Battery", "mouse/scope": "Device", "mouse/status": "Discharging"} {
		write("supply/"+name, text+"\n", 0o644)
	}
	set = func(mains bool) {
		status := "Discharging\n"
		if mains {
			status = "Not charging\n"
		}
		write("supply/BAT0/status", status, 0o644)
	}
	set(true)
	lockFile = dir + "/holds"
	write("systemd-inhibit", "#!/bin/sh\n[ \"$1 $2 $4 $5\" = '--what=idle --who=Lunafold --mode=block cat' ] || exit 1\necho $$ > '"+lockFile+"'\ncat\n", 0o755)
	oldInhibit, oldSupplies := inhibit, supplies
	inhibit, supplies = dir+"/systemd-inhibit", dir+"/supply"
	oldWSL := inWSL
	inWSL = func() bool { return false }
	t.Cleanup(func() { inhibit, supplies, inWSL = oldInhibit, oldSupplies, oldWSL })
	return set
}

func holders(t *testing.T) []string {
	t.Helper()
	b, _ := os.ReadFile(lockFile)
	pid := strings.TrimSpace(string(b))
	if _, err := os.Stat("/proc/" + pid); pid == "" || err != nil {
		return nil
	}
	return []string{pid}
}

func kill(t *testing.T) {
	for _, pid := range holders(t) {
		var n int
		for _, c := range pid {
			n = n*10 + int(c-'0')
		}
		_ = syscall.Kill(n, syscall.SIGKILL)
	}
}

func without(*testing.T) { inhibit = "/nowhere/systemd-inhibit" }

// Windows decides about the sleep of a PC, whatever a program in its WSL 2 holds.
func TestNothingHoldsInWSL(t *testing.T) {
	power(t)
	inWSL = func() bool { return true }
	_, over := hold(t)
	<-over
	if Holds(t.Context()) || len(holders(t)) != 0 {
		t.Error("it says that it holds")
	}
}
