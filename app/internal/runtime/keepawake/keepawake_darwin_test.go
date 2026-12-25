package keepawake

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// power makes the stand-in for pmset say where the power comes from.
func power(t *testing.T) (set func(mains bool)) {
	t.Helper()
	dir := t.TempDir()
	set = func(mains bool) {
		from := "Battery Power"
		if mains {
			from = "AC Power"
		}
		if err := os.WriteFile(dir+"/new", []byte("Now drawing from '"+from+"'\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(dir+"/new", dir+"/says"); err != nil {
			t.Fatal(err)
		}
	}
	set(true)
	if err := os.WriteFile(dir+"/pmset", []byte("#!/bin/sh\ncat '"+dir+"/says'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := pmset
	pmset = dir + "/pmset"
	t.Cleanup(func() { pmset = old })
	return set
}

// holders are the caffeinates that this process started and that macOS says hold the Mac awake.
func holders(t *testing.T) (pids []string) {
	t.Helper()
	children, _ := exec.Command("/usr/bin/pgrep", "-P", fmt.Sprint(os.Getpid()), "-x", "caffeinate").Output()
	out, err := exec.Command("/usr/bin/pmset", "-g", "assertions").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, pid := range strings.Fields(string(children)) {
		for line := range strings.Lines(string(out)) {
			if strings.Contains(line, "pid "+pid+"(caffeinate)") && strings.Contains(line, "PreventUserIdleSystemSleep") {
				pids = append(pids, pid)
			}
		}
	}
	return pids
}

// kill ends what holds, as somebody else would.
func kill(t *testing.T) {
	for _, pid := range holders(t) {
		_ = exec.Command("/bin/kill", pid).Run()
	}
}

func without(t *testing.T) {
	old := caffeinate
	caffeinate = "/nowhere/caffeinate"
	t.Cleanup(func() { caffeinate = old })
}

// The real pmset knows this Mac's answer.
func TestOnMainsAsksTheSystem(t *testing.T) {
	out, err := exec.Command("/usr/bin/pmset", "-g", "batt").Output()
	if err != nil || !strings.Contains(string(out), "Now drawing from '") {
		t.Fatalf("pmset says %q, %v", out, err)
	}
	if onMains(context.Background()) != strings.Contains(string(out), "AC Power") {
		t.Errorf("onMains differs from %q", out)
	}
}
