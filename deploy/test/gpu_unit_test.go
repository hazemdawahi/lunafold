package deploytest

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The unit gpu-unit.sh (contracts/machine.md §7.9 to §7.11), on the server of gpu_luna_test.go.

// installed is a server after its install with the owner's yes; then says what is different from now on.
func installed(t *testing.T, plans string, edit, then func(*gpuServer)) *gpuServer {
	t.Helper()
	s := newLunaServer(t, plans, edit)
	s.installs(t, "--gpu")
	if then != nil {
		s.change(then)
	}
	return s
}

// ready is a server whose container has the card.
func ready(t *testing.T, plans string) *gpuServer {
	t.Helper()
	s := installed(t, plans, nil, nil)
	s.unitRuns(t)
	s.says(t, "ready")
	s.runs(t, true, 2)
	s.change(func(s *gpuServer) { s.Did, s.Clock = nil, 0 })
	return s
}

// withoutCard takes the card out of the server.
func (s *gpuServer) withoutCard() {
	s.Cards = slices.Clone(otherCards)
	must(os.RemoveAll(s.root("sys/bus/pci/devices")))
	s.kernelFiles()
}

func (s *gpuServer) kept(name string) bool {
	_, err := os.Stat(s.root(lunaHome + "/" + name))
	return err == nil
}

// The container is there before the setup starts. It gets the card once, when it is quiet, and is else the one that it
// was; a start of the server or of Docker changes nothing then, and tries nothing.
func TestGPUUnitGivesTheCard(t *testing.T) {
	t.Parallel()
	s := installed(t, "noble-virtual-new", nil, nil)
	s.up(t, false, 1)
	before := *s.Luna.Box
	s.change(func(s *gpuServer) { s.Luna.Busy = 3 })
	s.unitRuns(t)
	s.runs(t, true, 2)
	got := s.says(t, "ready")
	want := map[string]string{"maker": "nvidia", "card": "NVIDIA L4", "count": "1", "memory_mb": "23034", "driver": "580.196.07", "cuda": "13",
		"line": "The GPU on build-box is ready: NVIDIA L4, 23 GB, driver 580.196.07, runs CUDA 13 and older."}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s=%q, want %q", key, got[key], value)
		}
	}
	after := s.Luna.Box
	env := slices.DeleteFunc(slices.Clone(after.Config.Env), func(e string) bool { return e == "LUNAFOLD_GPU=nvidia" })
	if !slices.Equal(env, before.Config.Env) || after.Config.Image != before.Config.Image || !slices.Equal(after.Options[2:], before.Options[2:]) {
		t.Errorf("the container was\n%+v\nand is\n%+v", before, after)
	}
	if s.Clock != 30 {
		t.Errorf("it waited %d s for three questions, want 30", s.Clock)
	}

	s.change(func(s *gpuServer) { s.Did = nil })
	s.unitRuns(t) // Docker started again
	s.restart()
	s.unitRuns(t)
	s.runs(t, true, 2)
	if now := s.says(t, "ready"); now["line"] != got["line"] || now["at"] != got["at"] || now["cuda"] != "13" {
		t.Errorf("after two starts it says %v, before %v", now, got)
	}
	s.checkDid(t, nil)
}

// What it says while it waits, and what can happen in that time.
func TestGPUUnitWaitsForQuiet(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(*gpuServer)
		end  string
		card bool
		made int
	}{
		{"Docker's own look at the container's health", func(s *gpuServer) { s.Luna.Open = 1 }, "ready", true, 2},
		{"a command that somebody opened", func(s *gpuServer) { s.Luna.Open = 4 }, "ready", true, 2},
		{"an install asks", func(s *gpuServer) { s.Luna.Busy, s.Luna.Then = 1, "an install asks" }, "ready", true, 2},
		{"Docker starts again, and the container has no card yet", func(s *gpuServer) { s.Luna.Busy, s.Luna.Then = 2, "Docker starts" }, "ready", true, 2},
		{"somebody takes the container away", func(s *gpuServer) { s.Luna.Busy, s.Luna.Then = 1, "somebody takes it away" }, "setting_up waits_for_quiet", false, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := installed(t, "noble-virtual-new", nil, c.edit)
			s.unitRuns(t)
			got := s.says(t, c.end)
			if c.end == "ready" {
				s.runs(t, c.card, c.made)
				return
			}
			if s.Luna.Box != nil || got["line"] != "The GPU on build-box works: NVIDIA L4. Sessions get it as soon as nothing runs there." {
				t.Errorf("the container %+v; it says %s", s.Luna.Box, got["line"])
			}
		})
	}

	// One that somebody stopped stays stopped, for as long as he likes.
	t.Run("somebody stops the container", func(t *testing.T) {
		t.Parallel()
		s := installed(t, "noble-virtual-new", nil, func(s *gpuServer) { s.Luna.Busy, s.Luna.Then = 1, "somebody stops it" })
		unit := s.unitCommand(t)
		must(unit.Start())
		s.waitsForCalls(t, "sleep 10", 5)
		s.read()
		if s.Luna.Box.State.Status != "exited" || s.Luna.Made != 1 {
			t.Errorf("the container that somebody stopped: %+v, made %d times", s.Luna.Box.State, s.Luna.Made)
		}
		s.change(func(s *gpuServer) { s.Luna.Stopped = false; s.start() })
		must(unit.Wait())
		s.read()
		s.runs(t, true, 2)
	})
}

// A container that Docker does not start with the card runs without it, at once and before anything else is tried.
func TestGPUUnitServerFirst(t *testing.T) {
	withoutDevice := func(s *gpuServer) { must(os.Remove(s.root("var/run/cdi/nvidia.yaml"))) }
	for _, c := range []struct {
		name  string
		edit  func(*gpuServer) // the server is as its restart left it
		first string           // the first thing that the unit changes
		end   string
		card  bool
		made  int
	}{
		{"the device was late", func(s *gpuServer) {
			s.Luna.Box.State.Status, s.Luna.Box.State.Error = "exited", "CDI device injection failed"
		}, "", "ready", true, 2},
		{"the toolkit has not written its list yet", func(s *gpuServer) { withoutDevice(s); s.dockerStarts() }, "write the CDI file", "ready", true, 2},
		{"Docker refuses the card two times", func(s *gpuServer) { s.Luna.Refuses = 2; s.dockerStarts() }, "", "ready", true, 4},
		{"it was made, and nothing could start then", func(s *gpuServer) {
			s.Luna.Box.State.Status, s.Luna.Box.State.Error = "created", "failed to mount: no space left on device"
		}, "", "ready", true, 2},
		{"the driver does not start any more", func(s *gpuServer) {
			withoutDevice(s)
			s.Loaded, s.Refuses, s.SMI = slices.DeleteFunc(s.Loaded, func(m string) bool { return strings.HasPrefix(m, "nvidia") }), "No such device", smiNotLoaded
			s.dockerStarts()
		}, "", "unavailable driver_failed", false, 3},
		{"the card is gone", func(s *gpuServer) { withoutDevice(s); s.withoutCard(); s.dockerStarts() }, "", "", false, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := ready(t, "noble-virtual-new")
			s.restart()
			s.change(func(s *gpuServer) { s.Clock = 7200; c.edit(s) }) // the last setup was long ago
			s.unitRuns(t)
			s.runs(t, c.card, c.made)
			s.says(t, c.end)
			if first := strings.Join(s.Did, " "); !strings.HasPrefix(first, c.first) {
				t.Errorf("it changed %q", s.Did)
			}
		})
	}

	// The start of Docker runs the unit again, and that run waits for no hour to be over.
	t.Run("Docker does not start", func(t *testing.T) {
		t.Parallel()
		s := ready(t, "noble-virtual-new")
		s.restart()
		s.change(func(s *gpuServer) { s.Clock, s.Docker.Kind = 7200, "down" })
		s.unitRuns(t)
		s.says(t, "unavailable docker_missing")
		s.change(func(s *gpuServer) {
			s.Docker.Kind = ""
			must(os.Remove(s.root("var/run/cdi/nvidia.yaml")))
			s.dockerStarts()
		})
		s.unitRuns(t)
		s.says(t, "ready")
		s.runs(t, true, 2)
		if s.Clock != 7200 {
			t.Errorf("it waited %d s", s.Clock-7200)
		}
	})

	// Somebody stopped it before the restart: Docker does not start it, and neither does the unit.
	t.Run("somebody stopped it", func(t *testing.T) {
		t.Parallel()
		s := ready(t, "noble-virtual-new")
		s.change(func(s *gpuServer) { s.Luna.Box.State.Status, s.Luna.Stopped = "exited", true })
		s.restart()
		s.unitRuns(t)
		s.says(t, "ready")
		if s.Luna.Box.State.Status != "exited" || s.Luna.Made != 2 {
			t.Errorf("it is %+v, made %d times", s.Luna.Box.State, s.Luna.Made)
		}
	})
}

// A start with the card that Docker refuses costs the server a moment and not more. By itself the unit tries it a second
// time and no third time; an install does.
func TestGPUUnitStartFails(t *testing.T) {
	t.Parallel()
	s := installed(t, "noble-virtual-new", nil, func(s *gpuServer) { s.Luna.Refuses = -1 })
	s.unitRuns(t)
	s.runs(t, false, 3) // the first one, the one that did not start, and the one without the card
	got := s.says(t, "unavailable start_failed")
	if want := "Lunafold did not start on build-box with the GPU, so it runs without it: failed to create task for container: failed to create shim task: OCI runtime create failed: no card."; got["line"] != want {
		t.Errorf("it says %s", got["line"])
	}
	s.timerFires(t)
	s.runs(t, false, 5)
	if s.Luna.Later != 0 {
		t.Errorf("a third time comes in %d s", s.Luna.Later)
	}
	for range 2 {
		s.change(func(s *gpuServer) { s.Clock += 7200 })
		s.unitRuns(t)
		s.runs(t, false, 5)
		if again := s.says(t, "unavailable start_failed"); again["line"] != got["line"] {
			t.Errorf("it says %s", again["line"])
		}
	}
	// An install does not give the card at the first start, since it never worked.
	s.change(func(s *gpuServer) { s.Luna.Refuses = 0 })
	s.installs(t)
	s.up(t, false, 6)
	s.unitRuns(t)
	s.runs(t, true, 7)
	s.says(t, "ready")
}

// By itself the unit runs a setup at most once an hour, except after a start of the server, after an install, and where one
// was cut off. It holds no program for that hour. One that takes the server down with it ends after the second time.
func TestGPUUnitSetsUpOnceAnHour(t *testing.T) {
	setups := func(s *gpuServer) (n int) {
		calls, _ := os.ReadFile(s.file("calls.log"))
		return strings.Count(string(calls), "\nflock -w "+s.Numbers["gpuAptLockWaitS"]+" 9\n")
	}
	t.Run("an hour", func(t *testing.T) {
		t.Parallel()
		s := installed(t, "noble-virtual-new", func(s *gpuServer) { s.Offline = true }, nil)
		s.unitRuns(t)
		s.says(t, "unavailable no_network")
		s.change(func(s *gpuServer) { s.Clock, s.Offline = s.Clock+600, false })
		s.unitRuns(t) // Docker starts again
		s.says(t, "unavailable no_network")
		if n, later := setups(s), s.Luna.Later; n != 1 || later < 2700 || later > 3000 {
			t.Errorf("%d setups within the hour, and the next look in %d s", n, later)
		}
		s.timerFires(t)
		s.says(t, "ready")
		s.runs(t, true, 2)
		if n := setups(s); n != 2 || s.Luna.Later != 0 {
			t.Errorf("%d setups, and one more look in %d s", n, s.Luna.Later)
		}
	})
	t.Run("the server starts in that hour", func(t *testing.T) {
		t.Parallel()
		s := installed(t, "noble-virtual-new", func(s *gpuServer) { s.Offline = true }, nil)
		s.unitRuns(t)
		s.restart()
		s.change(func(s *gpuServer) { s.Clock, s.Offline = 0, false })
		s.unitRuns(t)
		s.says(t, "ready")
		s.runs(t, true, 2)
		if s.Clock > 60 || s.Luna.Later != 0 {
			t.Errorf("it waited %d s, and looks again in %d s", s.Clock, s.Luna.Later)
		}
	})
	t.Run("an install asks in that hour", func(t *testing.T) {
		t.Parallel()
		s := installed(t, "noble-virtual-new", func(s *gpuServer) { s.Offline = true }, nil)
		s.unitRuns(t)
		s.change(func(s *gpuServer) { s.Clock, s.Offline = 0, false })
		s.installs(t)
		s.unitRuns(t)
		s.says(t, "ready")
		if s.Clock > 60 {
			t.Errorf("it waited %d s", s.Clock)
		}
	})
	t.Run("the server goes down each time", func(t *testing.T) {
		t.Parallel()
		s := installed(t, "noble-virtual-new", nil, nil)
		for i := range 4 {
			before := setups(s)
			unit := s.unitCommand(t)
			must(unit.Start())
			if i < 2 {
				s.waitsForCalls(t, "flock -w "+s.Numbers["gpuAptLockWaitS"]+" 9", i+1)
				must(syscall.Kill(-unit.Process.Pid, syscall.SIGKILL))
				_ = unit.Wait()
				s.restart()
				continue
			}
			must(unit.Wait())
			s.read()
			if got := s.says(t, "unavailable install_failed"); setups(s) != before || got["line"] != "Installing what the GPU on build-box needs stopped: it was cut off 2 times." {
				t.Errorf("%d setups more; it says %s", setups(s)-before, got["line"])
			}
			s.runs(t, false, 1)
			s.restart()
		}
	})
}

// A driver that needs a restart, on a server that is new: once, when nothing runs, and after a last look.
func TestGPUUnitRestarts(t *testing.T) {
	restartNow := "NVIDIA's driver is installed on build-box and starts with a restart. build-box is new and nothing else runs there, so Lunafold can restart it now."
	t.Run("a new server", func(t *testing.T) {
		t.Parallel()
		s := installed(t, "noble-virtual-old", nil, func(s *gpuServer) { s.Luna.Busy = 2 })
		s.unitRuns(t)
		if got := s.says(t, "restart now"); got["line"] != restartNow || s.Clock != 20 {
			t.Errorf("after %d s it says %s", s.Clock, got["line"])
		}
		s.runs(t, false, 1)
		if !s.helperAsks(t) {
			t.Error("the helper may not restart it")
		}
		s.says(t, "restarting")
		s.restart()
		s.unitRuns(t)
		s.says(t, "ready")
		s.runs(t, true, 2)
	})
	t.Run("Ubuntu updates itself meanwhile", func(t *testing.T) {
		t.Parallel()
		s := installed(t, "noble-virtual-old", nil, func(s *gpuServer) {
			s.locksDpkg("/system.slice/apt-daily-upgrade.service")
			s.Luna.Then, s.Luna.At = "the package job ends", 60
		})
		s.unitRuns(t)
		if s.says(t, "restart now"); s.Clock != 60 {
			t.Errorf("it is told after %d s, and the package job ended after 60", s.Clock)
		}
	})
	t.Run("the restart does not come", func(t *testing.T) {
		t.Parallel()
		s := installed(t, "noble-virtual-old", nil, nil)
		s.unitRuns(t)
		if !s.helperAsks(t) || s.helperAsks(t, "late") {
			t.Error("the helper hears the wrong thing")
		}
		s.says(t, "restart owner")
		if s.helperAsks(t) {
			t.Error("the helper may restart it a second time")
		}
		s.unitRuns(t) // Docker starts again
		s.says(t, "restart owner")
		s.installs(t) // no second restart that nobody tapped
		s.unitRuns(t)
		s.says(t, "restart owner")
		s.restart()
		s.unitRuns(t)
		s.says(t, "ready")
		s.runs(t, true, 3)
	})

	in := "NVIDIA's driver is installed on build-box and starts at its next restart. Lunafold does not restart a server in use (%s). When it suits you, on build-box: sudo reboot"
	// Before it asks for the restart: it is the owner's.
	for name, c := range map[string]struct {
		seen string
		edit func(*gpuServer)
	}{
		"another container":             {"container postgres", func(s *gpuServer) { s.Docker.Running = append(s.Docker.Running, "postgres") }},
		"a login while it waits":        {"login ada", func(s *gpuServer) { s.Luna.Busy, s.Luna.Then = 1, "a login" }},
		"not quiet for an hour":         {"up 2 hours", func(s *gpuServer) { s.Luna.Busy = -1; s.write("proc/uptime", "7205.10 100.00\n") }},
		"the helper may not restart it": {"not known: whether it starts again", func(s *gpuServer) { s.write("usr/local/sbin/lunafold-host-lunafold-machine", "allow_restart=no\n") }},
		"no helper":                     {"not known: whether it starts again", func(s *gpuServer) { must(os.Remove(s.root("usr/local/sbin/lunafold-host-lunafold-machine"))) }},
		"a login with the number of an install before the restart": {"login ubuntu", func(s *gpuServer) { s.write(lunaHome+"/gpu.login", "1 another-start\n") }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := installed(t, "noble-virtual-old", nil, c.edit)
			s.unitRuns(t)
			if got := s.says(t, "restart owner"); got["line"] != strings.Replace(in, "%s", c.seen, 1) {
				t.Errorf("it says %s", got["line"])
			}
			s.runs(t, false, 1)
			if s.helperAsks(t) {
				t.Error("the helper may restart it")
			}
		})
	}
	// In the last moment: nothing restarts, and it is the owner's from then on.
	for name, c := range map[string]struct {
		seen    string
		reasons []string
		edit    func(*gpuServer)
	}{
		"a login":                         {"login ada", nil, func(s *gpuServer) { s.Logins = append(s.Logins, login{"7", "user", "ada"}) }},
		"a package job":                   {"package job", nil, func(s *gpuServer) { s.locksDpkg("/system.slice/apt-daily-upgrade.service") }},
		"Docker does not start by itself": {"not known: whether it starts again", nil, func(s *gpuServer) { s.Luna.Asleep = true }},
		"nor does the unit":               {"not known: whether it starts again", nil, func(s *gpuServer) { s.Luna.Enabled = false }},
		"the look does not end":           {"not known: what runs there", nil, func(s *gpuServer) { s.Docker.Kind = "hangs" }},
		"the helper found a package job":  {"package job", []string{"shutdown_lock"}, nil},
		"the helper found something else": {"not known: what runs there", []string{"check_failed"}, nil},
	} {
		t.Run("in the last moment, "+name, func(t *testing.T) {
			t.Parallel()
			s := installed(t, "noble-virtual-old", nil, nil)
			s.unitRuns(t)
			at := s.says(t, "restart now")["at"]
			s.change(func(s *gpuServer) {
				s.Clock += 5
				if c.edit != nil {
					c.edit(s)
				}
			})
			if s.helperAsks(t, c.reasons...) {
				t.Error("the helper may restart it")
			}
			if got := s.says(t, "restart owner"); got["line"] != strings.Replace(in, "%s", c.seen, 1) || got["at"] == at || got["card"] != "NVIDIA GPU" && got["card"] != "NVIDIA L4" && !strings.Contains(got["card"], "AD104GL") {
				t.Errorf("it says %v", got)
			}
		})
	}
}

// A restart that the owner asked for is held back only by a next kernel that is not whole, on the day of the offer and
// long after it.
func TestGPUUnitTheOwnersRestart(t *testing.T) {
	initrd := "boot/initrd.img-6.8.0-155-generic"
	for name, edit := range map[string]func(*gpuServer){
		"a new server": nil,
		"in use, for long": func(s *gpuServer) {
			s.Docker.Running, s.Logins = append(s.Docker.Running, "postgres"), append(s.Logins, login{"7", "user", "ada"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := installed(t, "noble-virtual-old", nil, edit)
			s.unitRuns(t)
			offer := "restart now"
			if edit != nil {
				offer = "restart owner"
			}
			line := s.says(t, offer)["line"]
			whole := readFile(t, s.root(initrd))
			must(os.Remove(s.root(initrd))) // an update of Ubuntu's, and /boot was full
			for range 2 {
				if s.mayRestart(t, "any") {
					t.Error("it may start a kernel that is not whole")
				}
				if got := s.says(t, "unavailable next_kernel_incomplete"); !strings.HasPrefix(got["line"], "Do not restart build-box yet") {
					t.Errorf("it says %s", got["line"])
				}
			}
			if s.helperAsks(t) {
				t.Error("nobody tapped, and it may restart")
			}
			s.write(initrd, whole) // the owner made it whole
			if !s.mayRestart(t, "any") {
				t.Error("the owner may not restart a server whose next kernel is whole")
			}
			s.unitRuns(t)
			if got := s.says(t, offer); got["line"] != line {
				t.Errorf("it says %s", got["line"])
			}
			s.change(func(s *gpuServer) { s.Docker.Kind = "hangs" })
			if !s.mayRestart(t, "any") {
				t.Error("a look that does not end holds the owner's restart back")
			}
			s.runs(t, false, 1)
		})
	}

	// A driver that somebody installed: an update of it waits for a restart.
	mismatch := func(s *gpuServer) { withDriver(s); withToolkit(s); s.Module = "580.173.02" }
	for _, c := range []struct {
		name string
		yes  []string
		edit func(*gpuServer)
		end  string
		line string
	}{
		{"somebody's driver was updated, and he said yes", []string{"--gpu"}, nil, "restart now", "is new and nothing else runs there"},
		{"somebody's driver was updated, and nobody was asked", nil, nil, "restart owner", "(nobody agreed to it)"},
		{"the next kernel has no initrd", []string{"--gpu"}, func(s *gpuServer) { must(os.Remove(s.root("boot/initrd.img-" + s.Kernel))) },
			"unavailable next_kernel_incomplete", "Do not restart build-box yet"},
		{"a system whose kernels nobody can check", []string{"--gpu"}, func(s *gpuServer) { s.OS = osRelease("debian", "13"); s.write("etc/os-release", s.OS) },
			"restart owner", "(not known: what starts next)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newLunaServer(t, "noble-virtual-new", mismatch)
			s.installs(t, c.yes...)
			if c.edit != nil {
				s.change(c.edit)
			}
			s.unitRuns(t)
			if got := s.says(t, c.end); !strings.Contains(got["line"], c.line) {
				t.Errorf("it says %s", got["line"])
			}
			s.runs(t, false, 1)
		})
	}
}

// locksDpkg is a package job at work, as /proc shows it, in this control group.
func (s *gpuServer) locksDpkg(group string) {
	info, err := os.Stat(s.root("var/lib/dpkg/lock-frontend"))
	must(err)
	s.write("proc/locks", "1: FLOCK  ADVISORY  WRITE 812 00:1a:1021 0 EOF\n2: POSIX  ADVISORY  WRITE 4711 08:01:"+
		strconv.FormatUint(uint64(info.Sys().(*syscall.Stat_t).Ino), 10)+" 0 EOF\n")
	s.write("proc/4711/cgroup", "0::"+group+"\n")
}

// settles waits until what a test started has asked no stand-in for two seconds: it has come to its end, or never does.
func (s *gpuServer) settles() {
	size, since := int64(-1), time.Now()
	for time.Since(since) < 2*time.Second {
		if now := must2(os.Stat(s.file("calls.log"))).Size(); now != size {
			size, since = now, time.Now()
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A stop of the unit, as at a restart of the server, ends no package job half way, and lets no setup go on after it.
func TestGPUUnitStop(t *testing.T) {
	// ends is a unit that was told to stop, and what it does at the next start of the server.
	ends := func(t *testing.T, s *gpuServer, unit *exec.Cmd, end string) {
		t.Helper()
		must(unit.Wait())
		must(os.WriteFile(s.file("go"), nil, 0o644))
		s.settles()
		s.change(func(s *gpuServer) { s.write("proc/locks", "") })
		if slices.ContainsFunc(s.Did, func(d string) bool { return strings.HasPrefix(d, "run ") }) {
			t.Errorf("the setup went on after the stop: %q", s.Did)
		}
		s.up(t, false, 1)
		s.restart()
		s.unitRuns(t)
		s.says(t, end)
	}
	t.Run("its own package job is at work", func(t *testing.T) {
		t.Parallel()
		s := installed(t, "noble-virtual-new", nil, func(s *gpuServer) { s.Install = "wait" })
		unit := s.unitCommand(t)
		must(unit.Start())
		s.waitsFor(t, "waits")
		s.change(func(s *gpuServer) { s.locksDpkg("/system.slice/" + lunaUnit) })
		must(unit.Process.Signal(syscall.SIGTERM))
		s.waitsForCalls(t, "sleep 1", 5)
		if err := syscall.Kill(unit.Process.Pid, 0); err != nil {
			t.Errorf("the unit did not wait for dpkg: %v", err)
		}
		must(os.WriteFile(s.file("go"), nil, 0o644))
		s.change(func(s *gpuServer) { s.write("proc/locks", "") })
		ends(t, s, unit, "ready")
		s.runs(t, true, 2)
	})
	// Ubuntu's own update restarts services at its end, this unit too, and holds the lock while it waits for that.
	t.Run("it waits for somebody else's", func(t *testing.T) {
		t.Parallel()
		s := installed(t, "noble-virtual-new", nil, func(s *gpuServer) { s.Install = "lock" })
		unit := s.unitCommand(t)
		must(unit.Start())
		s.waitsFor(t, "waits")
		s.change(func(s *gpuServer) { s.locksDpkg("/system.slice/apt-daily-upgrade.service") })
		had := len(s.Packages)
		must(unit.Process.Signal(syscall.SIGTERM))
		ends(t, s, unit, "ready")
		if len(s.Packages) == had {
			t.Error("the next start of the server installed nothing")
		}
		s.runs(t, true, 2)
	})
	t.Run("the card is dead", func(t *testing.T) {
		t.Parallel()
		s := ready(t, "noble-virtual-new")
		s.change(func(s *gpuServer) { s.SMI = "dead" })
		asked := "nvidia-smi --query-gpu=name,memory.total,driver_version --format=csv,noheader,nounits"
		before := strings.Count(readFile(t, s.file("calls.log")), "\n"+asked+"\n")
		unit := s.unitCommand(t)
		must(unit.Start())
		s.waitsForCalls(t, asked, before+1)
		started := time.Now()
		must(unit.Process.Signal(syscall.SIGTERM))
		must(unit.Wait())
		if took := time.Since(started); took > 30*time.Second { // the dead one holds on for 50
			t.Errorf("the unit went on for %s", took)
		}
		s.settles()
		s.read()
		s.up(t, true, 2)
	})
}

// A card that worked is late at a start: the container keeps it, and nobody hears of it. After ten minutes the container
// goes on without it, and from then on the unit looks once an hour.
func TestGPUUnitLateCard(t *testing.T) {
	noCards := func(s *gpuServer) { must(os.Remove(s.root("sys/class/kfd/kfd/topology/nodes/1/gpu_id"))) }
	for _, c := range []struct {
		name string
		amd  bool
		edit func(*gpuServer)
		then string
	}{
		{"AMD's cards come after their module", true, noCards, "the cards come up"},
		{"nvidia-smi is slow", false, func(s *gpuServer) { s.SMI = "hangs" }, "nvidia-smi answers"},
		{"the driver says no at first", false, func(s *gpuServer) {
			s.SMI = "Unable to determine the device handle for GPU0: 0000:01:00.0: Unknown Error"
		}, "nvidia-smi answers"},
		{"no program can compute yet", false, func(s *gpuServer) { s.Docker.Run = "failed:802 system not yet initialized" }, "CUDA works"},
	} {
		start := func(t *testing.T) *gpuServer {
			t.Helper()
			t.Parallel()
			s := newLunaServer(t, "noble-virtual-new", func(s *gpuServer) {
				if c.amd {
					withAMD(s, "amdgpu")
				}
			})
			s.installs(t, "--gpu")
			s.unitRuns(t)
			s.says(t, "ready")
			s.runs(t, true, 2)
			s.restart()
			return s
		}
		t.Run(c.name, func(t *testing.T) {
			s := start(t)
			s.change(func(s *gpuServer) { c.edit(s); s.Did, s.Clock, s.Luna.Then, s.Luna.At = nil, 0, c.then, 200 })
			s.unitRuns(t)
			s.says(t, "ready")
			s.runs(t, true, 2)
			if s.Clock < 200 || s.Clock > 300 || s.Luna.Later != 0 {
				t.Errorf("it came after %d s, and there is a look in %d s", s.Clock, s.Luna.Later)
			}
		})
		t.Run(c.name+", for an hour", func(t *testing.T) {
			s := start(t)
			started := time.Now().UnixMilli()
			s.change(func(s *gpuServer) { c.edit(s); s.Clock = 0 })
			s.unitRuns(t)
			got := s.report(t)
			if at := must2(strconv.ParseInt(got["at"], 10, 64)) - started; got["state"] != "unavailable" || at < 599_000 || s.Clock > 610 {
				t.Errorf("after %d ms it says %v", at, got)
			}
			s.runs(t, false, 3)
			if s.SMI == "hangs" { // each look would leave one more of them there
				if s.Luna.Later != 0 {
					t.Errorf("it asks a card that hangs again, in %d s", s.Luna.Later)
				}
				return
			}
			s.change(func(s *gpuServer) { s.Luna.Then = c.then; s.meanwhile() })
			s.timerFires(t)
			s.says(t, "ready")
			s.runs(t, true, 4)
		})
	}
}

// A card that breaks while the server runs: a new container does not help, but a restart can. The container keeps it.
func TestGPUUnitLostCard(t *testing.T) {
	broken := "Unable to determine the device handle for GPU0: 0000:01:00.0: Unknown Error"
	for smi, looksAgain := range map[string]bool{broken: true, "hangs": false} {
		t.Run(smi, func(t *testing.T) {
			t.Parallel()
			s := ready(t, "noble-virtual-new")
			s.change(func(s *gpuServer) { s.SMI = smi })
			lost := func() {
				t.Helper()
				got := s.says(t, "restart lost owner")
				if want := "The GPU on build-box does not answer any more: NVIDIA L4. A restart of build-box can bring it back."; got["line"] != want {
					t.Errorf("it says %s", got["line"])
				}
				s.runs(t, true, 2)
			}
			s.unitRuns(t)
			lost()
			if waited := s.Clock; waited < 200 || waited > 610 || (s.Luna.Later != 0) != looksAgain {
				t.Errorf("it waited %d s, and looks again in %d s", waited, s.Luna.Later)
			}
			before := s.Clock
			s.unitRuns(t) // Docker starts again
			if lost(); s.Clock != before {
				t.Errorf("it waited %d s more", s.Clock-before)
			}
			if !s.mayRestart(t, "any") || s.helperAsks(t) {
				t.Error("the owner may restart it, and nobody else")
			}
			if looksAgain {
				s.change(func(s *gpuServer) { s.SMI = "" })
				s.timerFires(t)
				s.says(t, "ready")
				s.change(func(s *gpuServer) { s.SMI = smi })
				s.unitRuns(t)
				lost()
			}
			s.change(func(s *gpuServer) { s.SMI = "" })
			s.restart()
			s.unitRuns(t)
			s.says(t, "ready")
			s.runs(t, true, 2)
		})
	}
}

// The container lost the card while it ran, as a daemon-reload with an older toolkit makes it: it is made again.
func TestGPUUnitTheCardGoesFromTheContainer(t *testing.T) {
	t.Parallel()
	s := ready(t, "noble-virtual-new")
	s.change(func(s *gpuServer) { s.Luna.Blind, s.Luna.Busy = 1, 3 })
	s.unitRuns(t)
	s.says(t, "ready")
	s.runs(t, true, 3)
	if s.Clock != 30 {
		t.Errorf("it waited %d s for a quiet moment, want 30", s.Clock)
	}
	// Where each new one has none, it goes on without the card after the second.
	s.change(func(s *gpuServer) { s.Luna.Blind = -1 })
	for i := range 3 {
		s.unitRuns(t)
		if got := s.says(t, "unavailable start_failed"); !strings.HasSuffix(got["line"], "so it runs without it: no GPU shows up in the container.") {
			t.Errorf("it says %s", got["line"])
		}
		s.runs(t, false, []int{5, 7, 7}[i])
	}
}

// Docker can make no container for a while, as when containerd or the disk is not there. The unit does not end before
// Lunafold is back, and that says nothing about the card.
func TestGPUUnitNothingStarts(t *testing.T) {
	for name, edit := range map[string]func(*gpuServer){
		"Docker makes no container":        func(s *gpuServer) { s.Luna.Nothing = 9 },
		"Docker makes one and starts none": func(s *gpuServer) { s.Luna.Full = 9 },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := installed(t, "noble-virtual-new", nil, edit)
			s.unitRuns(t)
			s.says(t, "ready")
			s.runs(t, true, -1)
			if s.Luna.Nothing != 0 || s.Luna.Full != 0 {
				t.Errorf("the unit ended before Docker was well: %+v", s.Luna)
			}
		})
	}
	t.Run("only the first time", func(t *testing.T) {
		t.Parallel()
		s := installed(t, "noble-virtual-new", nil, func(s *gpuServer) { s.Luna.Nothing = 1 })
		s.unitRuns(t)
		s.says(t, "unavailable start_failed") // nobody can tell that from a card that does not work
		s.runs(t, false, 2)
		s.timerFires(t)
		s.says(t, "ready")
		s.runs(t, true, 3)
	})
	t.Run("the server starts in that time", func(t *testing.T) {
		t.Parallel()
		s := installed(t, "noble-virtual-new", nil, func(s *gpuServer) { s.Luna.Nothing = -1 })
		unit := s.unitCommand(t)
		must(unit.Start())
		s.waitsForCalls(t, "sleep 10", 5)
		must(syscall.Kill(-unit.Process.Pid, syscall.SIGKILL))
		_ = unit.Wait()
		s.change(func(s *gpuServer) { s.Luna.Nothing = 0 })
		s.restart()
		s.unitRuns(t)
		s.says(t, "ready")
		s.runs(t, true, -1)
	})
}

// An update without root rights leaves the script of root's as it was, with the older image. The container keeps its own.
func TestGPUUnitKeepsTheImage(t *testing.T) {
	t.Parallel()
	s := ready(t, "noble-virtual-new")
	s.change(func(s *gpuServer) { s.Luna.Box.Config.Image, s.Luna.Refuses = lunaImage2, 2; s.dockerStarts() })
	s.unitRuns(t) // Docker refuses the card, so the container is made again without it, and then with it
	s.says(t, "ready")
	s.runs(t, true, 4)
	if s.Luna.Box.Config.Image != lunaImage2 {
		t.Errorf("the container has the image %s", s.Luna.Box.Config.Image)
	}
}

// Where NVIDIA's runtime is Docker's default, each container has it, and none has the card for that.
func TestGPUUnitDefaultRuntime(t *testing.T) {
	t.Parallel()
	s := newLunaServer(t, "noble-virtual-new", func(s *gpuServer) {
		withDriver(s)
		withToolkit(s)
		s.write("run/cdi/nvidia.yaml", "")
		s.Docker.Default, s.Docker.Runtimes = "nvidia", append(s.Docker.Runtimes, "nvidia")
	})
	s.installs(t)
	s.unitRuns(t)
	s.says(t, "ready")
	s.runs(t, true, 2)
	s.installs(t, "--no-gpu")
	made := s.Luna.Made
	for range 3 {
		s.unitRuns(t)
		s.says(t, "off turned_off")
		s.runs(t, false, made)
		s.restart()
	}
}

// The runner in the container can write where its copy of the state lies, and root there too. The unit only puts files in
// that place, and what it finds there changes nothing.
func TestGPUUnitNeverReadsTheCopy(t *testing.T) {
	for name, put := range map[string]func(string){
		"a pipe":           func(file string) { must(syscall.Mkfifo(file, 0o666)) },
		"a link":           func(file string) { must(os.Symlink("../gpu.state", file)) },
		"a link to a pipe": func(file string) { must(syscall.Mkfifo(file+"0", 0o666)); must(os.Symlink("gpu0", file)) },
		"other words": func(file string) {
			must(os.WriteFile(file, []byte("boot=x\nstate=restart\nrestart=now\nserver=$(touch bad)\n"), 0o666))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := ready(t, "noble-virtual-new")
			own, file := readFile(t, s.root(lunaHome+"/gpu.state")), s.root(lunaHome+"/control/gpu")
			must(os.Remove(file))
			put(file)
			if s.helperAsks(t) {
				t.Error("the helper may restart it")
			}
			s.unitRuns(t)
			s.says(t, "ready")
			if info := must2(os.Lstat(file)); !info.Mode().IsRegular() || own != readFile(t, s.root(lunaHome+"/gpu.state")) {
				t.Errorf("the copy is %s, and the state was changed", info.Mode())
			}
			s.runs(t, true, 2)
		})
	}
	t.Run("a folder", func(t *testing.T) {
		t.Parallel()
		s := ready(t, "noble-virtual-new")
		file := s.root(lunaHome + "/control/gpu")
		must(os.Remove(file))
		must(os.Mkdir(file, 0o777))
		if r := execute(t, s.unitCommand(t), ""); r.code != 0 {
			t.Errorf("the unit ended with %d: %s", r.code, r.stderr)
		}
		s.read()
		s.up(t, true, 2)
		if inside := must2(os.ReadDir(file)); len(inside) != 0 {
			t.Errorf("the folder has %v", inside)
		}
	})
}

// A question to a Docker that its owner stopped would start it again.
func TestGPUUnitTheOwnerStopsDocker(t *testing.T) {
	t.Parallel()
	s := installed(t, "noble-virtual-new", nil, func(s *gpuServer) { s.Luna.Busy, s.Luna.Then = -1, "the owner stops Docker" })
	s.unitRuns(t)
	s.up(t, false, 1)
	s.change(func(s *gpuServer) { s.Luna.Off, s.Luna.Busy = false, 0; s.dockerStarts() })
	s.unitRuns(t)
	s.says(t, "ready")
	s.runs(t, true, 2)
}

// A card of NVIDIA's comes beside AMD's: what is missing for the one takes nothing away from the other.
func TestGPUUnitASecondMaker(t *testing.T) {
	t.Parallel()
	s := newLunaServer(t, "noble-virtual-new", func(s *gpuServer) { withAMD(s, "amdgpu") })
	s.installs(t)
	s.unitRuns(t)
	s.says(t, "ready")
	s.runs(t, true, 2)
	s.change(func(s *gpuServer) { s.Cards = append(s.Cards, l4); s.kernelFiles() })
	s.restart()
	s.unitRuns(t)
	if got := s.says(t, "off not_agreed"); got["maker"] != "nvidia" {
		t.Errorf("it says %v", got)
	}
	s.runs(t, true, 2)
}

// Ubuntu's own update brings a kernel without Lunafold's driver, and the server starts it: the driver comes again.
func TestGPUUnitNewKernel(t *testing.T) {
	t.Parallel()
	s := installed(t, "noble-virtual-lost", lostDriver, nil)
	s.unitRuns(t)
	s.says(t, "ready")
	s.runs(t, true, 2)
}
