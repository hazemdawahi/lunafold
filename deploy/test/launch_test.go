package deploytest

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// install.sh and its pieces as people get them (contracts/launch.md): what sleeps in this version is refused or left out,
// and what an earlier version put on a server goes. The other tests of this folder wake it.

// asPeopleGetIt are the settings that wake something only in a test: without the test hooks they count for nothing.
var asPeopleGetIt = map[string][]string{
	"no setting":              nil,
	"LUNAFOLD_AWAKE alone":    {allAwake},
	"the hooks alone":         {hooksOn},
	"the name of another one": {hooksOn, "LUNAFOLD_AWAKE=ports,powers"},
}

func TestLaunchDoors(t *testing.T) {
	doors := []struct{ name, option string }{
		{"start and stop from the app", "--at-home"},
		{"an install of a graphics driver", "--gpu"},
		{"an agent's sign-in", "--sign-in"},
	}
	run := func(t *testing.T, env []string, args ...string) (result, string) {
		t.Helper()
		home, _ := workspace(t)
		cmd := exec.Command("sh", append([]string{installScript}, args...)...)
		cmd.Env = append([]string{"PATH=" + deployDir + "/test/testdata/nosudo:/usr/bin:/bin", "HOME=" + home}, env...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		return execute(t, cmd, ""), home
	}
	for how, env := range asPeopleGetIt {
		for _, door := range doors {
			t.Run(how+"/"+door.name, func(t *testing.T) {
				r, home := run(t, env, "--router-url", router, "--enroll-code", enrollCode, "--image", image, door.option, "claude")
				if r.code != 1 || r.stdout != "" || r.stderr != "install.sh: "+door.option+": Not in this version.\n" {
					t.Errorf("%+v", r)
				}
				if left, err := os.ReadDir(home); err != nil || len(left) > 0 {
					t.Errorf("it wrote %v (%v)", left, err)
				}
			})
		}
		t.Run(how+"/the help", func(t *testing.T) {
			r, _ := run(t, env, "--help")
			if r.code != 0 || !strings.Contains(r.stdout, "\n  --install-docker ") {
				t.Errorf("%+v", r)
			}
			for _, door := range doors {
				if strings.Contains(r.stdout, "  "+door.option+" ") {
					t.Errorf("the help offers %s:\n%s", door.option, r.stdout)
				}
			}
		})
	}
}

// ofPower are the places where the helper and the settings of start and stop stand.
var ofPower = []string{"usr/local/sbin", "etc/systemd/system", "etc/systemd/network"}

func TestLaunchPowerHelper(t *testing.T) {
	for _, shell := range pieceShells() {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			s := newPieceServer(t, shell)
			s.env = []string{"LUNAFOLD_AWAKE="}
			s.write(t, "units/docker.service", "disabled\n", 0o644)
			// Empty folders of the system may stay.
			there := func() string {
				if now := s.tree(t, ofPower...); strings.Contains(now, "lunafold") {
					return now
				}
				return ""
			}
			without := func(when string) {
				t.Helper()
				if now := there(); now != "" {
					t.Errorf("%s: there is\n%s", when, now)
				}
				if env := s.read("install/machine.env"); strings.Contains(env, "LUNAFOLD_HOST_") {
					t.Errorf("%s: machine.env\n%s", when, env)
				}
				if strings.Contains(s.read("install/compose.yaml"), "lunafold-host") {
					t.Errorf("%s: the container has the control folder", when)
				}
			}
			r := s.install(t)
			without("a new server")
			if calls := s.read("calls"); r.stderr != "" || strings.Contains(calls, "systemctl") || strings.Contains(calls, "runner facts") || s.read("units/docker.service") != "disabled\n" {
				t.Errorf("a new server: it said %q and called\n%s", r.stderr, calls)
			}

			// A server of an earlier version, at home: its helper and the setting of its network card go once.
			s.env = nil
			s.atHome(t, "off")
			s.install(t, "--at-home")
			if now := there(); now == "" || !strings.Contains(s.read("install/machine.env"), "LUNAFOLD_HOST_POWEROFF=") {
				t.Fatalf("the earlier version put nothing there:\n%s", now)
			}
			s.env = []string{"LUNAFOLD_AWAKE="}
			s.install(t)
			without("an update")
			if s.read("units/docker.service") != "enabled\n" {
				t.Error("the update changed how Docker starts")
			}

			// What another piece keeps in the control folder stays from then on.
			if err := os.MkdirAll(s.at("var/lib/lunafold/lunafold-machine/control"), 0o700); err != nil {
				t.Fatal(err)
			}
			s.write(t, "var/lib/lunafold/lunafold-machine/control/gpu", "state=ready\n", 0o600)
			s.write(t, "calls", "", 0o666)
			s.install(t)
			without("the next update")
			if s.read("var/lib/lunafold/lunafold-machine/control/gpu") == "" || strings.Contains(s.read("calls"), "systemctl") {
				t.Errorf("the next update took more away:\n%s", s.read("calls"))
			}

			// An uninstall finds what an earlier version left, without an update between.
			s.env = nil
			s.install(t, "--at-home")
			s.env = []string{"LUNAFOLD_AWAKE="}
			s.uninstall(t)
			if now := there(); now != "" {
				t.Errorf("the uninstall left\n%s", now)
			}
		})
	}
}

const withoutDriver = "without a driver that works. Lunafold uses a card once its driver works, and this version installs none."

// Every server of gpu_test.go: a card whose driver works gets to the container as before, and one without gets a line.
// Nothing is installed for it, and its nouveau is left alone.
func TestLaunchGPU(t *testing.T) {
	for i, c := range gpuCases() {
		needs := strings.Contains(c.look.needs, "driver")
		if c.look.state == "unavailable" || !needs && c.setup.state != "ready" || !mine(i, 6) {
			continue
		}
		t.Run(strings.ReplaceAll(c.name, "/", " "), func(t *testing.T) {
			t.Parallel()
			s := newLunaServer(t, c.plans, func(s *gpuServer) {
				if c.edit != nil {
					c.edit(s)
				}
				s.Docker.Running = slices.DeleteFunc(s.Docker.Running, func(name string) bool { return name == "lunafold-machine" })
			})
			s.asleep = true
			r := s.installs(t)
			if strings.Contains(r.stdout+r.stderr, "--gpu") || strings.Contains(r.stdout+r.stderr, "Lunafold installs") {
				t.Errorf("the install offers a driver:\n%s%s", r.stdout, r.stderr)
			}
			if c.look.state == "none" {
				if s.report(t) != nil {
					t.Error("it says something of a card")
				}
				return
			}
			s.up(t, false, 1)
			s.change(func(s *gpuServer) { s.Did = nil })
			s.unitRuns(t)
			if needs {
				if got := s.says(t, "unavailable system_unsupported"); !strings.HasSuffix(got["line"], withoutDriver) {
					t.Errorf("the line is %q", got["line"])
				}
				if len(s.Did) > 0 {
					t.Errorf("it changed the server: %q", s.Did)
				}
				s.runs(t, false, 1)
				return
			}
			if got := s.report(t); got["state"] != "ready" {
				t.Errorf("the state is %v", got)
			}
			s.runs(t, true, 2)
		})
	}
}

// A driver that an earlier version installed after a yes stays, and an update hands the card on. One that nobody has
// agreed to is not asked for again.
func TestLaunchGPUOfAnEarlierVersion(t *testing.T) {
	for _, c := range []struct {
		name  string
		yes   []string
		state string
	}{{"installed", []string{"--gpu"}, "ready"}, {"not agreed", nil, "off not_agreed"}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newLunaServer(t, "noble-virtual-new", nil)
			s.installs(t, c.yes...)
			s.unitRuns(t)
			s.says(t, c.state)
			s.asleep = true
			s.change(func(s *gpuServer) { s.Did = nil })
			s.updates(t, lunaImage2)
			s.unitRuns(t)
			if len(s.Did) > 0 {
				t.Errorf("the update changed %q", s.Did)
			}
			if c.yes != nil {
				s.says(t, "ready")
				s.up(t, true, -1)
			} else {
				s.says(t, "unavailable system_unsupported")
				s.up(t, false, -1)
			}
			s.removes(t)
			if _, err := os.Stat(s.root(lunaHome)); err == nil || s.Luna.Enabled {
				t.Error("the unit or its files are left")
			}
		})
	}
}
