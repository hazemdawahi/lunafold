package cli

import (
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/hosthelper"
)

// `lunafold runner helper` prints one file for the installer, needs no token and no setting, and says yes to a power-off
// or a restart only when it is told so in full (power.md §6.2). `lunafold runner` alone is still the runner (TestRunnerHealthCommand).
func TestRunnerHelperCommand(t *testing.T) {
	notOnAPC(t, runsOnAServer)
	r := newRig(t, false)
	for _, c := range []struct {
		args     string
		kind     string
		poweroff string
		restart  bool
	}{
		{"script --name box --poweroff yes", "script", "yes", false},
		{"script --name box --poweroff wakes:enp5s0 --restart yes", "script", "wakes:enp5s0", true},
		{"script --name=box --poweroff=no --restart=no", "script", "no", false},
		{"script --name box --restart yes", "script", "no", true},
		{"script --name box", "script", "no", false},
		{"path --name box", "path", "no", false},
		{"service --name box", "service", "no", false},
	} {
		want, err := hosthelper.File(c.kind, "box", c.poweroff, c.restart)
		if err != nil {
			t.Fatal(err)
		}
		code, out, errOut := r.run(t, "", append([]string{"runner", "helper"}, strings.Fields(c.args)...)...)
		if code != exitOK || out != want || errOut != "" {
			t.Errorf("%s: exit %d, %d bytes, want %d, stderr %q", c.args, code, len(out), len(want), errOut)
		}
	}
	for _, args := range []string{"", "--name box", "script", "script --name", "script path --name box", "timer --name box", "script --name Box",
		"script --name box --poweroff", "script --name box --poweroff maybe", "script --name box --poweroff=", "script --name box --force",
		"script --name box --poweroff wakes:", "script --name box --poweroff wakes:$(id)",
		"script --name box --restart", "script --name box --restart=", "script --name box --restart always"} {
		code, out, errOut := r.run(t, "", append([]string{"runner", "helper"}, strings.Fields(args)...)...)
		if code != exitUsage || out != "" || errOut == "" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
}
