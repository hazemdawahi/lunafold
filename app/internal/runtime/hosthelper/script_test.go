//go:build !windows

package hosthelper

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// standIns are the programs of a server that the helper asks, first on its PATH. Each notes its call and answers from
// the files in say/. The clock says the first line of say/clock once, then the second.
var standIns = map[string]string{
	"systemctl": ``,
	"sleep":     ``,
	"date":      `{ read -r now; read -r later; } < say/clock; echo "${later:-$now}" > say/clock; echo "$now"`,
	"who":       `cat say/who`,
	"docker": `[ "$*" = "ps --format {{.Names}}" ] && cat say/containers && exit
echo "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?" >&2; exit 1`,
	"loginctl": `[ -e say/sessions ] || { echo "Failed to connect to bus: No such file or directory" >&2; exit 1; }
case "$*" in
  "list-sessions --no-legend") cat say/sessions ;;
  "show-session -p BlockInhibited") echo "BlockInhibited=$(cat say/lock)" ;;
  "show-session $2 -p Class") echo "Class=$(grep "^$2 " say/classes | cut -d " " -f 2)" ;;
  *) exit 1 ;;
esac`,
}

const (
	nvidiaSmi = `[ "$*" = "--query-gpu=utilization.gpu --format=csv,noheader,nounits" ] && cat say/gpu && ! [ -e say/gpu-fails ]`
	// macOS has no mv -T, "the target is this name, never a folder to put the file in".
	macMv = `shift 2; [ -d "$2" ] && [ ! -L "$2" ] && { echo "mv: cannot overwrite directory '$2'" >&2; exit 1; }
exec /bin/mv -fh "$1" "$2"`
)

// tools are the real programs the script may use; nothing else of this computer is on its PATH, so a test can neither
// ask nor power off the computer it runs on.
var tools = []string{"sh", "rm", "mv", "head", "grep", "awk", "tr", "cat", "cut"}

// at is the time on the stand-in clock.
const at = 1797800000

// host is a server of stand-ins, quiet and with the container "box" on it. Its folder stands for the root of the disk.
type host struct {
	t   *testing.T
	dir string
}

func newHost(t *testing.T) *host {
	t.Helper()
	h := &host{t, t.TempDir()}
	for _, d := range []string{"lunafold/box/control", "bin", "tools", "say", "drm"} {
		if err := os.MkdirAll(h.path(d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range standIns {
		h.program(name, body)
	}
	for _, name := range tools {
		if name == "mv" && runtime.GOOS == "darwin" {
			h.program(name, macMv)
			continue
		}
		real, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, h.path("tools/"+name)); err != nil {
			t.Fatal(err)
		}
	}
	h.write("calls", "")
	h.write("loadavg", "0.05 0.03 0.01 1/150 4242\n")
	h.write("say/clock", fmt.Sprintln(at))
	h.write("say/sessions", "")
	h.write("say/lock", "")
	h.write("say/containers", "box\n")
	return h
}

func (h *host) path(rel string) string { return filepath.Join(h.dir, filepath.FromSlash(rel)) }

func (h *host) write(rel, text string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(h.path(rel)), 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.path(rel), []byte(text), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) read(rel string) string {
	raw, _ := os.ReadFile(h.path(rel))
	return string(raw)
}

func (h *host) remove(rel string) {
	h.t.Helper()
	if err := os.Remove(h.path(rel)); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) program(name, body string) {
	h.t.Helper()
	text := "#!/bin/sh\necho \"" + name + " $*\" >> calls\n" + body + "\n"
	if err := os.WriteFile(h.path("bin/"+name), []byte(text), 0o700); err != nil {
		h.t.Fatal(err)
	}
}

// sessions lists what loginctl prints and says each session's class ("ID CLASS" lines).
func (h *host) sessions(list, classes string) {
	h.write("say/sessions", list)
	h.write("say/classes", classes)
}

func (h *host) amd(card, percent, status string) {
	h.write("drm/"+card+"/device/gpu_busy_percent", percent)
	h.write("drm/"+card+"/device/power/runtime_status", status)
}

// ethtool answers for the card enp5s0, as version 6.7 does, with these letters as its setting for waking the server.
func (h *host) ethtool(letters string) {
	h.program("ethtool", `[ "$*" = enp5s0 ] && cat say/ethtool`)
	h.write("say/ethtool", "Settings for enp5s0:\n\tSpeed: 1000Mb/s\n\tSupports Wake-on: pumbg\n\tWake-on: "+letters+"\n\tLink detected: yes\n")
}

// install puts the printed script in place, its paths pointed at this folder.
func (h *host) install(poweroff string, restart bool) {
	h.t.Helper()
	text, err := File("script", "box", poweroff, restart)
	if err != nil {
		h.t.Fatal(err)
	}
	for from, to := range map[string]string{
		"/var/lib/lunafold/": "lunafold/", "/proc/loadavg": "loadavg", "/proc/[0-9]": "proc/[0-9]", "/sys/class/drm/": "drm/", "/sys/class/net/": "net/",
	} {
		if strings.Count(text, from) != 1 {
			h.t.Fatalf("the script names %s %d times", from, strings.Count(text, from))
		}
		text = strings.Replace(text, from, h.dir+"/"+to, 1)
	}
	h.write("helper", text)
}

// start runs the installed script once, as systemd does: with no arguments and no terminal. It returns what it said.
func (h *host) start() string {
	cmd := exec.Command("sh", h.path("helper"))
	cmd.Dir = h.dir
	cmd.Env = []string{"PATH=" + h.path("bin") + ":" + h.path("tools")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		h.t.Errorf("the script failed: %v\n%s", err, out)
	}
	return string(out)
}

// calls are the notes of the stand-ins, without the clock's.
func (h *host) calls() []string {
	return slices.DeleteFunc(strings.Split(strings.TrimSpace(h.read("calls")), "\n"), func(c string) bool {
		return c == "" || strings.HasPrefix(c, "date ") || strings.HasPrefix(c, "mv ")
	})
}

// The helper against every kind of request and of host (power.md §6.3). Whatever lay at the request's path is gone
// after one run, nothing else is left beside the control folder, and systemctl powers the host off or restarts it only
// where that is wanted.
func TestScript(t *testing.T) {
	const loggedIn = "3 1000 ubuntu  pts/0\n"
	request := func(verb string, when int64, id, how string) string {
		return fmt.Sprintf("%s %d %s %s\n", verb, when, id, how)
	}
	check, idle, owner := request("check", at, "ord_1", "idle"), request("poweroff", at, "ord_1", "idle"), request("poweroff", at, "ord_1", "any")
	restart := request("restart", at, "ord_1", "any")
	for _, c := range []struct {
		name    string
		request string
		host    func(h *host)
		rule    string // of the host for a power-off from inside; "" for yes
		stays   bool   // no restart from inside
		want    string // the answer; "" for none
		off     bool
		again   bool // it restarts
		said    string
	}{
		{name: "nothing"},
		{name: "a folder", host: func(h *host) { h.write("lunafold/box/control/request/x", owner) }, said: "ignored"},
		{name: "a link to a good request", host: func(h *host) {
			h.write("elsewhere", owner)
			if err := os.Symlink(h.path("elsewhere"), h.path("lunafold/box/control/request")); err != nil {
				h.t.Fatal(err)
			}
		}, said: "ignored"},
		{name: "a pipe", host: func(h *host) {
			if err := syscall.Mkfifo(h.path("lunafold/box/control/request"), 0o600); err != nil {
				h.t.Fatal(err)
			}
		}, said: "ignored"},
		{name: "an empty file", request: "\n", said: "ignored"},
		{name: "ten minutes old", request: request("poweroff", at-600, "ord_1", "any"), said: "ignored request ord_1: its age is 600 s"},
		{name: "as old as a request may be", request: request("poweroff", at-maxAgeS, "ord_1", "any"), want: "off ord_1", off: true},
		{name: "one second older", request: request("poweroff", at-maxAgeS-1, "ord_1", "any"), said: "ignored request ord_1"},
		{name: "in the future", request: request("poweroff", at+600, "ord_1", "any"), said: "ignored request ord_1: its age is -600 s"},
		{name: "no id", request: fmt.Sprintf("poweroff %d any\n", at), said: "ignored"},
		{name: "a 20-digit time", request: "poweroff 99999999999999999999 ord_1 any\n", said: "ignored"},
		{name: "a time in base eight", request: "poweroff 0129 ord_1 any\n", said: "ignored"},
		{name: "a pattern as id", request: request("poweroff", at, "*", "any"), said: "ignored"},
		{name: "a command as id", request: request("poweroff", at, "$(systemctl)", "any"), said: "ignored"},
		{name: "an id of 40 characters", request: request("check", at, strings.Repeat("a", 40), "any"), want: "idle " + strings.Repeat("a", 40)},
		{name: "an id of 41 characters", request: request("check", at, strings.Repeat("a", 41), "any"), said: "ignored"},
		{name: "another verb", request: request("reboot", at, "ord_1", "any"), said: "ignored"},
		{name: "another when", request: request("poweroff", at, "ord_1", "later"), said: "ignored"},
		{name: "a fifth word", request: fmt.Sprintf("poweroff %d ord_1 any --force\n", at), said: "ignored"},

		{name: "check, a quiet host", request: check, want: "idle ord_1"},
		{name: "check, an SSH session", request: check, host: func(h *host) { h.sessions(loggedIn, "3 user\n") }, want: "busy ord_1 login_session"},
		// ssh host 'nohup python train.py &': logind keeps the session until the program ends.
		{name: "check, a program that a login left running", request: check, host: func(h *host) {
			h.sessions("1123 1000 ubuntu\n", "1123 user\n")
		}, want: "busy ord_1 login_session"},
		{name: "check, a cron job with a session", request: check, host: func(h *host) {
			h.sessions("c5 1000 ubuntu - 181 background-light - no -\n", "c5 background-light\n")
		}, want: "busy ord_1 login_session"},
		{name: "check, only a greeter", request: check, host: func(h *host) { h.sessions("1 120 gdm seat0 tty1\n", "1 greeter\n") }, want: "idle ord_1"},
		// From systemd 256 on, the manager of a user's services is a session too, and stays with lingering.
		{name: "check, only managers of users' services", request: check, host: func(h *host) {
			h.sessions("c3    0 root      - 119 manager-early - no -\nc4 1001 ubuntu - 120 manager       - no -\n", "c3 manager-early\nc4 manager\n")
		}, want: "idle ord_1"},
		{name: "check, a greeter and then an SSH session", request: check, host: func(h *host) {
			h.sessions("1 120 gdm seat0 tty1\n"+loggedIn, "1 greeter\n3 user\n")
		}, want: "busy ord_1 login_session"},
		{name: "check, a session without a class", request: check, host: func(h *host) { h.sessions(loggedIn, "") }, want: "busy ord_1 login_session"},
		{name: "check, somebody there but no logind", request: check, host: func(h *host) {
			h.remove("say/sessions")
			h.write("say/who", "ubuntu   pts/0        2026-01-02 03:04 (192.0.2.7)\n")
		}, want: "busy ord_1 login_session"},
		{name: "check, nobody there and no logind", request: check, host: func(h *host) {
			h.remove("say/sessions")
			h.write("say/who", "")
		}, want: "idle ord_1"},
		{name: "check, neither loginctl nor who", request: check, host: func(h *host) { h.remove("say/sessions") }, want: "busy ord_1 check_failed", said: "the check for logins failed"},
		{name: "check, one busy core of many", request: check, host: func(h *host) { h.write("loadavg", "1.00 1.00 1.00 2/150 4242\n") }, want: "busy ord_1 cpu_load"},
		{name: "check, a job of the last minute", request: check, host: func(h *host) { h.write("loadavg", "0.80 0.20 0.05 2/150 4242\n") }, want: "busy ord_1 cpu_load"},
		{name: "check, a job that just ended", request: check, host: func(h *host) { h.write("loadavg", "0.10 0.60 0.50 2/150 4242\n") }, want: "busy ord_1 cpu_load"},
		{name: "check, a load just under a half", request: check, host: func(h *host) { h.write("loadavg", "0.49 0.90 0.49 1/150 4242\n") }, want: "idle ord_1"},
		{name: "check, no load file", request: check, host: func(h *host) { h.remove("loadavg") }, want: "busy ord_1 check_failed", said: "the check of the load failed"},
		{name: "check, two NVIDIA GPUs, one just at the limit", request: check, host: func(h *host) {
			h.program("nvidia-smi", nvidiaSmi)
			h.write("say/gpu", "0\n5\n")
		}, want: "idle ord_1"},
		{name: "check, nvidia-smi knows no number", request: check, host: func(h *host) {
			h.program("nvidia-smi", nvidiaSmi)
			h.write("say/gpu", "[N/A]\n")
		}, want: "busy ord_1 check_failed", said: "the check of the NVIDIA GPU failed"},
		{name: "check, nvidia-smi loses one of two GPUs", request: check, host: func(h *host) {
			h.program("nvidia-smi", nvidiaSmi)
			h.write("say/gpu", "0\n")
			h.write("say/gpu-fails", "")
		}, want: "busy ord_1 check_failed"},
		{name: "check, an AMD card at work", request: check, host: func(h *host) {
			h.amd("card0", "0\n", "active\n")
			h.amd("card1", "87\n", "active\n")
		}, want: "busy ord_1 gpu_use"},
		{name: "check, an AMD card that rests", request: check, host: func(h *host) { h.amd("card0", "3\n", "active\n") }, want: "idle ord_1"},
		// Linux answers EPERM for the use of a card that sleeps; an empty file stands for it.
		{name: "check, an AMD card that sleeps", request: check, host: func(h *host) { h.amd("card0", "", "suspended\n") }, want: "idle ord_1"},
		{name: "check, an AMD card without an answer", request: check, host: func(h *host) { h.amd("card0", "", "active\n") }, want: "busy ord_1 check_failed", said: "the check of the AMD GPU failed"},
		{name: "check, a virtual machine of libvirt", request: check, host: func(h *host) {
			h.write("proc/1/comm", "systemd\n")
			h.write("proc/4242/comm", "qemu-system-x86\n")
		}, want: "busy ord_1 virtual_machine"},
		{name: "check, a virtual machine of Proxmox", request: check, host: func(h *host) { h.write("proc/4242/comm", "kvm\n") }, want: "busy ord_1 virtual_machine"},
		// A thread of the kernel, there as soon as it can run virtual machines.
		{name: "check, no virtual machine", request: check, host: func(h *host) { h.write("proc/77/comm", "kvm-irqfd-clean\n") }, want: "idle ord_1"},
		{name: "check, everything at once", request: check, rule: "wakes:enp5s0", host: func(h *host) {
			h.sessions(loggedIn+"4 1000 ubuntu  pts/1\n", "3 user\n4 user\n")
			h.write("say/lock", "shutdown:sleep")
			h.write("say/containers", "postgres\nbox\nredis\n")
			h.write("proc/4242/comm", "vmware-vmx\n")
			h.write("loadavg", "96.00 95.00 94.00 9/300 4242\n")
			h.amd("card0", "100\n", "active\n")
		}, want: "busy ord_1 login_session other_container virtual_machine cpu_load gpu_use shutdown_lock wake_off"},
		{name: "check, checks that take too long", request: check, host: func(h *host) {
			h.write("say/clock", fmt.Sprintf("%d\n%d\n", at, at+maxAgeS+1))
		}, want: "busy ord_1 check_failed", said: "an answer in time failed"},

		{name: "idle, a quiet host", request: idle, want: "off ord_1", off: true},
		{name: "idle, another container", request: idle, host: func(h *host) { h.write("say/containers", "box\npostgres\n") }, want: "busy ord_1 other_container"},
		{name: "idle, a load of 94", request: idle, host: func(h *host) { h.write("loadavg", "96.00 95.00 94.00 9/300 4242\n") }, want: "busy ord_1 cpu_load"},
		{name: "idle, an NVIDIA GPU at work", request: idle, host: func(h *host) {
			h.program("nvidia-smi", nvidiaSmi)
			h.write("say/gpu", "0\n87\n")
		}, want: "busy ord_1 gpu_use"},
		{name: "idle, docker ps fails", request: idle, host: func(h *host) { h.remove("say/containers") }, want: "busy ord_1 check_failed", said: "the check for containers failed"},
		{name: "idle, nvidia-smi fails", request: idle, host: func(h *host) {
			h.program("nvidia-smi", nvidiaSmi)
			h.write("say/gpu", "Failed to initialize NVML: Driver/library version mismatch\n")
			h.write("say/gpu-fails", "")
		}, want: "busy ord_1 check_failed"},
		{name: "idle, checks that take too long", request: idle, host: func(h *host) {
			h.write("say/clock", fmt.Sprintf("%d\n%d\n", at, at+maxAgeS+1))
		}, want: "busy ord_1 check_failed"},
		{name: "idle, not allowed here", request: idle, rule: "no", want: "refused ord_1"},

		{name: "the owner, an SSH session", request: owner, host: func(h *host) { h.sessions(loggedIn, "3 user\n") }, want: "off ord_1", off: true},
		{name: "the owner, a virtual machine", request: owner, host: func(h *host) { h.write("proc/4242/comm", "qemu-kvm\n") }, want: "off ord_1", off: true},
		{name: "the owner, not allowed here", request: owner, rule: "no", want: "refused ord_1"},
		// At home the server goes down only while its card is armed for the magic packet ("g"), whoever asks.
		{name: "at home, an armed card", request: owner, rule: "wakes:enp5s0", host: func(h *host) { h.ethtool("g") }, want: "off ord_1", off: true},
		{name: "at home, armed for more", request: idle, rule: "wakes:enp5s0", host: func(h *host) { h.ethtool("ug") }, want: "off ord_1", off: true},
		{name: "at home, a card that is off", request: owner, rule: "wakes:enp5s0", host: func(h *host) { h.ethtool("d") }, want: "busy ord_1 wake_off"},
		{name: "at home, armed for something else", request: owner, rule: "wakes:enp5s0", host: func(h *host) { h.ethtool("pu") }, want: "busy ord_1 wake_off"},
		{name: "at home, another card", request: owner, rule: "wakes:eth0", host: func(h *host) { h.ethtool("g") }, want: "busy ord_1 wake_off"},
		{name: "at home, a check tells it before", request: request("check", at, "ord_1", "any"), rule: "wakes:enp5s0", host: func(h *host) { h.ethtool("d") }, want: "busy ord_1 wake_off"},
		{name: "at home, armed, without ethtool", request: owner, rule: "wakes:enp5s0", host: func(h *host) {
			h.write("net/enp5s0/device/power/wakeup", "enabled\n")
		}, want: "off ord_1", off: true},
		{name: "at home, not armed, without ethtool", request: owner, rule: "wakes:enp5s0", host: func(h *host) {
			h.write("net/enp5s0/device/power/wakeup", "disabled\n")
		}, want: "busy ord_1 wake_off"},
		{name: "at home, nothing says it", request: owner, rule: "wakes:enp5s0", want: "busy ord_1 wake_off"},
		{name: "the owner, no logind", request: owner, host: func(h *host) { h.remove("say/sessions") }, want: "off ord_1", off: true},
		// apt while it installs; a video player holds only the locks for sleep and idle.
		{name: "the owner, packages being installed", request: owner, host: func(h *host) { h.write("say/lock", "shutdown") }, want: "busy ord_1 shutdown_lock"},
		{name: "the owner, a video that plays", request: owner, host: func(h *host) { h.write("say/lock", "sleep:idle") }, want: "off ord_1", off: true},

		// A restart has a rule of its own and needs no packet; everything else is as for a power-off.
		{name: "restart", request: restart, want: "restarting ord_1", again: true},
		{name: "restart, where no power-off is allowed", request: restart, rule: "no", want: "restarting ord_1", again: true},
		{name: "restart, not allowed here", request: restart, stays: true, want: "refused ord_1"},
		{name: "a power-off where no restart is allowed", request: owner, stays: true, want: "off ord_1", off: true},
		{name: "restart, a card that is off", request: restart, rule: "wakes:enp5s0", host: func(h *host) { h.ethtool("d") }, want: "restarting ord_1", again: true},
		{name: "restart, packages being installed", request: restart, host: func(h *host) { h.write("say/lock", "shutdown") }, want: "busy ord_1 shutdown_lock"},
		{name: "restart, an SSH session", request: restart, host: func(h *host) { h.sessions(loggedIn, "3 user\n") }, want: "restarting ord_1", again: true},
		{name: "restart when idle, an SSH session", request: request("restart", at, "ord_1", "idle"), host: func(h *host) { h.sessions(loggedIn, "3 user\n") }, want: "busy ord_1 login_session"},
		{name: "restart, as old as a request may be", request: request("restart", at-maxAgeS, "ord_1", "any"), want: "restarting ord_1", again: true},
		{name: "restart, one second older", request: request("restart", at-maxAgeS-1, "ord_1", "any"), said: "ignored request ord_1"},
		{name: "restart, checks that take too long", request: restart, host: func(h *host) {
			h.write("say/clock", fmt.Sprintf("%d\n%d\n", at, at+maxAgeS+1))
		}, want: "busy ord_1 check_failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			if c.request != "" {
				h.write("lunafold/box/control/request", c.request)
			}
			if c.host != nil {
				c.host(h)
			}
			h.install(cmp.Or(c.rule, "yes"), !c.stays)
			said := h.start()
			if got := strings.TrimSpace(h.read("lunafold/box/control/result")); got != c.want {
				t.Errorf("answer %q, want %q; it said:\n%s", got, c.want, said)
			}
			if off := slices.Contains(h.calls(), "systemctl poweroff"); off != c.off {
				t.Errorf("powered off: %v, want %v; it said:\n%s", off, c.off, said)
			}
			if again := slices.Contains(h.calls(), "systemctl reboot"); again != c.again {
				t.Errorf("restarted: %v, want %v; it said:\n%s", again, c.again, said)
			}
			if !strings.Contains(said, c.said) {
				t.Errorf("it said %q, want %q in it", said, c.said)
			}
			if _, err := os.Lstat(h.path("lunafold/box/control/request")); !os.IsNotExist(err) {
				t.Errorf("the request is still there: %v", err)
			}
			left, err := os.ReadDir(h.path("lunafold/box"))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range left {
				if e.Name() != "control" {
					t.Errorf("left behind: %s", e.Name())
				}
			}
		})
	}
}

// The owner's Stop asks logind for the lock and nothing else: a Docker daemon or a GPU driver that hangs cannot hold it
// up. The answer is there before the power-off begins.
func TestOwnersPowerOffChecksNothingElse(t *testing.T) {
	h := newHost(t)
	h.program("nvidia-smi", nvidiaSmi)
	h.program("systemctl", `cat lunafold/box/control/result >> calls`)
	h.write("lunafold/box/control/request", fmt.Sprintf("poweroff %d ord_1 any\n", at))
	h.install("yes", true)
	h.start()
	if want := []string{"loginctl show-session -p BlockInhibited", "systemctl poweroff", "off ord_1"}; !slices.Equal(h.calls(), want) {
		t.Errorf("calls %q, want %q", h.calls(), want)
	}
}

// On a server with a graphics card the card's unit has the last word on a restart (machine.md §7.10): on one that nobody
// tapped in place of the checks here, and it hears when that one does not come after all; on the owner's own only about the
// kernel that would start. It is asked for nothing else.
func TestRestartOfAServerWithAGraphicsCard(t *testing.T) {
	const idle, late, any = "unit restarts --name box idle", "unit restarts --name box idle late", "unit restarts --name box any"
	for _, c := range []struct {
		name, request string
		old           bool // the pieces are of a version without the unit
		says          int
		lock          string
		clock         int // the time at the end
		want          string
		calls         []string
	}{
		{name: "nobody tapped, and it may", request: "restart idle", want: "restarting ord_1", calls: []string{idle, "systemctl reboot"}},
		{name: "nobody tapped, and it may not", request: "restart idle", says: 1, want: "busy ord_1 check_failed", calls: []string{idle}},
		{name: "nobody tapped, packages being installed", request: "restart idle", lock: "shutdown", says: 1, want: "busy ord_1 shutdown_lock check_failed", calls: []string{idle + " shutdown_lock"}},
		{name: "nobody tapped, and it took too long", request: "restart idle", clock: at + maxAgeS + 1, want: "busy ord_1 check_failed", calls: []string{idle, late}},
		{name: "the owner, and a good kernel", request: "restart any", want: "restarting ord_1", calls: []string{any, "systemctl reboot"}},
		{name: "the owner, and a kernel that is not whole", request: "restart any", says: 1, want: "busy ord_1 next_kernel", calls: []string{any}},
		{name: "the owner, packages being installed", request: "restart any", lock: "shutdown", want: "busy ord_1 shutdown_lock"},
		{name: "the owner, and it took too long", request: "restart any", clock: at + maxAgeS + 1, want: "busy ord_1 check_failed", calls: []string{any}},
		{name: "an older version is here again", request: "restart any", old: true, want: "restarting ord_1", calls: []string{"systemctl reboot"}},
		{name: "a power-off", request: "poweroff any", says: 1, want: "off ord_1", calls: []string{"systemctl poweroff"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			verb, when, _ := strings.Cut(c.request, " ")
			h.write("lunafold/box/control/request", fmt.Sprintf("%s %d ord_1 %s\n", verb, at, when))
			h.write("say/lock", c.lock)
			h.sessions("3 1000 ubuntu pts/0\n", "3 user\n") // the unit knows whose login this is
			if c.clock != 0 {
				h.write("say/clock", fmt.Sprintf("%d\n%d\n", at, c.clock))
			}
			if !c.old {
				h.write("lunafold/box/pieces/gpu-unit.sh", fmt.Sprintf("echo \"unit $*\" >> calls\nexit %d\n", c.says))
			}
			h.install("yes", true)
			said := h.start()
			if got := strings.TrimSpace(h.read("lunafold/box/control/result")); got != c.want {
				t.Errorf("answer %q, want %q; it said:\n%s", got, c.want, said)
			}
			if got := h.calls(); !slices.Equal(got, append([]string{"loginctl show-session -p BlockInhibited"}, c.calls...)) {
				t.Errorf("calls %q, want %q after the lock", got, c.calls)
			}
		})
	}
}

// The runner has lost sight of the card: the card's unit looks. A server that may neither go off nor restart does that too.
func TestLookAtTheGraphicsCard(t *testing.T) {
	for want, body := range map[string]string{"asked ord_1": "", "refused ord_1": "exit 5"} {
		h := newHost(t)
		h.program("systemctl", body)
		h.write("lunafold/box/control/request", fmt.Sprintf("gpu %d ord_1 any\n", at))
		h.install("no", false)
		h.start()
		if got := strings.TrimSpace(h.read("lunafold/box/control/result")); got != want {
			t.Errorf("answer %q, want %q", got, want)
		}
		if got := h.calls(); !slices.Equal(got, []string{"systemctl start --no-block lunafold-gpu-box.service"}) {
			t.Errorf("calls %q", got)
		}
	}
}

// An answer that cannot be left (here a folder is in its place) powers nothing off and restarts nothing: the runner would
// think that the host stays on.
func TestNoPowerOffWithoutAnAnswer(t *testing.T) {
	for verb, word := range map[string]string{"poweroff": "off", "restart": "restarting"} {
		h := newHost(t)
		h.write("lunafold/box/control/result/x", "")
		h.write("lunafold/box/control/request", fmt.Sprintf("%s %d ord_1 any\n", verb, at))
		h.install("yes", true)
		said := h.start()
		if slices.ContainsFunc(h.calls(), func(c string) bool { return strings.HasPrefix(c, "systemctl") }) || !strings.Contains(said, word+" ord_1") {
			t.Errorf("calls %q; it said:\n%s", h.calls(), said)
		}
	}
}

// On a disk that takes no change the request cannot be taken: nothing happens, and the pause keeps systemd, which starts
// the script again while the request is there, from doing so without end.
func TestNothingWithoutTakingTheRequest(t *testing.T) {
	h := newHost(t)
	h.program("mv", `echo "mv: cannot move: Read-only file system" >&2; exit 1`)
	h.write("lunafold/box/control/request", fmt.Sprintf("poweroff %d ord_1 any\n", at))
	h.install("yes", true)
	h.start()
	if want := []string{"sleep 1"}; !slices.Equal(h.calls(), want) {
		t.Errorf("calls %q, want %q", h.calls(), want)
	}
}

// A link at the answer's place is replaced and never followed, whether it leads to a file or to a folder; so is what an
// earlier run that was cut off left behind.
func TestAnswerFollowsNoLink(t *testing.T) {
	h := newHost(t)
	h.write("file", "keep")
	h.write("folder/x", "")
	h.write("lunafold/box/result", "off ord_0\n")
	h.write("lunafold/box/request/x", "")
	h.install("no", false)
	for i, target := range []string{"file", "folder"} {
		result := h.path("lunafold/box/control/result")
		_ = os.Remove(result)
		if err := os.Symlink(h.path(target), result); err != nil {
			t.Fatal(err)
		}
		h.write("lunafold/box/control/request", fmt.Sprintf("check %d ord_%d idle\n", at, i))
		h.start()
		if fi, err := os.Lstat(result); err != nil || !fi.Mode().IsRegular() {
			t.Fatalf("a link to a %s at the answer's place: %v %v", target, fi, err)
		}
		if got, want := h.read("lunafold/box/control/result"), fmt.Sprintf("idle ord_%d\n", i); got != want {
			t.Errorf("answer %q, want %q", got, want)
		}
	}
	if in, err := os.ReadDir(h.path("folder")); err != nil || len(in) != 1 || h.read("file") != "keep" {
		t.Errorf("the links' targets changed: %v %v, %q", in, err, h.read("file"))
	}
}

// systemd stands in for the path unit and its service: while a request lies there, it runs the script, one run at a
// time. The function it returns ends it after the run in progress.
func (h *host) systemd(poweroff string, restart bool) (stop func()) {
	h.t.Helper()
	h.install(poweroff, restart)
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, err := os.Lstat(h.path("lunafold/box/control/request")); err == nil {
				h.start()
			}
			select {
			case <-quit:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	return func() { close(quit); <-done }
}

// The runner's side and the host's together, on the real clock: every answer reaches Ask, and each yes counts once.
func TestAskThroughTheScript(t *testing.T) {
	h := newHost(t)
	h.remove("bin/date")
	real, err := exec.LookPath("date")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, h.path("tools/date")); err != nil {
		t.Fatal(err)
	}
	control := h.path("lunafold/box/control")
	ask := func(verb, when, want string) {
		t.Helper()
		a, err := Ask(t.Context(), control, verb, when)
		if got := strings.TrimSpace(a.Word + " " + strings.Join(a.Reasons, " ")); err != nil || got != want {
			t.Errorf("%s %s: %q %v, want %q", verb, when, got, err, want)
		}
	}

	stop := h.systemd("no", false)
	ask("check", "idle", "idle")
	ask("poweroff", "any", "refused")
	ask("restart", "any", "refused")
	stop()
	h.write("say/containers", "box\npostgres\n")
	h.sessions("3 1000 ubuntu  pts/0\n", "3 user\n")
	stop = h.systemd("yes", true)
	ask("check", "idle", "busy login_session other_container")
	ask("check", "any", "idle")
	ask("poweroff", "idle", "busy login_session other_container")
	ask("restart", "any", "restarting")
	ask("poweroff", "any", "off")
	stop()
	if n := len(slices.DeleteFunc(h.calls(), func(c string) bool { return !strings.HasPrefix(c, "systemctl ") })); n != 2 {
		t.Errorf("systemctl ran %d times, want 2: %q", n, h.calls())
	}
	if left, err := os.ReadDir(control); err != nil || len(left) != 0 {
		t.Errorf("left in the control folder: %v %v", left, err)
	}
}

// The agent's user cannot enter the control folder, and a request that is not root's does nothing even where the folder
// stands open by mistake. So only the runner, which is root in its container, can ask (power.md §6.2).
func TestOnlyRootCanAsk(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: run the test binary in a Linux container")
	}
	h := newHost(t)
	for d := h.dir; len(d) > len(os.TempDir()); d = filepath.Dir(d) {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"lunafold", "lunafold/box"} { // open here, as /run is in the container
		if err := os.Chmod(h.path(d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	asLuna := func(script string) (string, error) {
		cmd := exec.Command("sh", "-c", script)
		cmd.Dir = h.path("lunafold/box")
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 1000, Gid: 1000}}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := asLuna("ls -ld control && ls /"); err != nil {
		t.Fatalf("luna does not even get to the folder: %v %s", err, out)
	}
	for _, try := range []string{"ls control", "cat control/request", "echo x > control/request", "ln -s /etc/passwd control/result",
		"cd control", "chmod 777 control", "mv control elsewhere", "rmdir control"} {
		if out, err := asLuna(try); err == nil {
			t.Errorf("luna may %q: %s", try, out)
		}
	}

	if err := os.Chmod(h.path("lunafold/box/control"), 0o777); err != nil {
		t.Fatal(err)
	}
	if out, err := asLuna(fmt.Sprintf("echo 'poweroff %d ord_1 any' > control/request", at)); err != nil {
		t.Fatalf("luna's request: %v %s", err, out)
	}
	h.install("yes", true)
	said := h.start()
	if !strings.Contains(said, "ignored") || h.read("lunafold/box/control/result") != "" || slices.Contains(h.calls(), "systemctl poweroff") {
		t.Errorf("luna's request was taken: %s, calls %q", said, h.calls())
	}
}
