package deploytest

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The server of gpu_host_test.go with Lunafold on it: the real install.sh puts the real piece 20-gpu.sh and the real unit
// there (contracts/machine.md §6.9, §7.9). Docker with Lunafold's container and systemd with the unit are stand-ins.
// Their words are those of Docker 29 and systemd 255.

const (
	lunaHome   = "var/lib/lunafold/lunafold-machine"
	lunaUnit   = "lunafold-gpu-lunafold-machine.service"
	lunaImage2 = "ghcr.io/hazemdawahi/lunafold-machine:0.3.0@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

type luna struct {
	Box     *box   // the container lunafold-machine
	Made    int    // how many were made
	Refuses int    // so many more starts with the card Docker refuses; below zero all of them
	Full    int    // so many more starts of any container
	Nothing int    // and so many more times docker run makes none at all
	Blind   int    // so many more containers, with this one, have lost the card, as after a daemon-reload with an old toolkit; below zero all
	Busy    int    // so many more times the runner says that the server is not quiet; below zero for good
	Open    int    // so many more looks show a command that somebody has open in the container
	Then    string // what happens at the next question whether it is quiet
	At      int    // or, above zero, when so many seconds were slept
	Enabled bool   // the unit
	Starts  int    // starts of the unit that somebody asked for
	Later   int    // seconds until the unit's timer
	Stopped bool
	Asleep  bool // Docker does not start with the server
	Off     bool // the owner stopped Docker: a question to it starts it
	Fell    bool // the last docker run was refused with the card, and its words for the card came with the one after it
}

// box is a container as docker inspect shows it.
type box struct {
	State  struct{ Status, Error string }
	Config struct {
		Image  string
		Env    []string
		Labels map[string]string
	}
	ExecIDs    []string
	HostConfig struct {
		Runtime        string
		ShmSize        int
		DeviceRequests []dockerRequest
		Devices        []dockerNode
	}
	Mounts  []struct{ Source, Destination string }
	Options []string // the other words of docker run
}

type dockerRequest struct {
	Driver    string
	DeviceIDs []string
}

type dockerNode struct{ PathOnHost, PathInContainer string }

// piecePrograms are the stand-ins that only this server has.
var piecePrograms = map[string]func(*gpuServer, []string) int{"date": (*gpuServer).date, "stat": (*gpuServer).stat,
	"sync": (*gpuServer).sync, "systemd-run": (*gpuServer).systemdRun}

// sync writes these files to the disk. The container's settings are among them, before the container goes.
func (s *gpuServer) sync(files []string) int {
	for _, file := range files {
		if _, err := os.Stat(file); err != nil {
			s.problem("sync: %v", err)
		}
	}
	if len(files) == 0 || !strings.Contains(string(must2(os.ReadFile(files[0]))), "LUNAFOLD_ROUTER_URL="+router) || s.Luna.Box == nil {
		s.problem("sync writes %q", files)
	}
	return 0
}

func must2[T any](v T, err error) T { must(err); return v }

// systemdRun is the unit's timer. There is one at a time.
func (s *gpuServer) systemdRun(args []string) int {
	name := strings.TrimSuffix(lunaUnit, ".service") + "-later"
	after, is := strings.CutPrefix(strings.Join(args, " "), "--quiet --collect --unit="+name+" --on-active=")
	after, ok := strings.CutSuffix(after, " systemctl start --no-block "+lunaUnit)
	seconds, err := strconv.Atoi(after)
	if !is || !ok || err != nil || seconds <= 0 {
		return s.unknown("systemd-run", args)
	}
	if s.Luna.Later > 0 {
		return s.say(1, "Failed to start transient timer unit: Unit "+name+".timer was already loaded or has a fragment file.")
	}
	s.Luna.Later = seconds
	return 0
}

// date counts the seconds that somebody slept.
func (s *gpuServer) date(args []string) int {
	if slices.Equal(args, []string{"+%s"}) {
		fmt.Println(time.Now().Unix() + int64(s.Clock))
		return 0
	}
	real := exec.Command("/bin/date", args...)
	real.Stdout, real.Stderr = os.Stdout, os.Stderr
	if real.Run() != nil {
		return 1
	}
	return 0
}

func (s *gpuServer) stat(args []string) int {
	if len(args) != 3 || args[0] != "-c" || args[1] != "%i" {
		return s.unknown("stat", args)
	}
	info, err := os.Stat(args[2])
	if err != nil {
		return s.say(1, "stat: cannot statx '"+args[2]+"': No such file or directory")
	}
	fmt.Println(info.Sys().(*syscall.Stat_t).Ino)
	return 0
}

// hasCard says whether Docker was told to give the container the card. The runtime alone does nothing: it reads a variable.
func (b *box) hasCard() bool {
	return b.HostConfig.Runtime == "nvidia" && slices.Contains(b.Config.Env, "NVIDIA_VISIBLE_DEVICES=all") ||
		len(b.HostConfig.DeviceRequests) > 0 || len(b.HostConfig.Devices) > 0
}

// start is Docker's start of the container. It refuses one whose device it does not know, or does not get.
func (s *gpuServer) start() string {
	l, d := s.Luna, &s.Docker
	why := ""
	switch h := l.Box.HostConfig; {
	case l.Full != 0:
		l.Full--
		why = "failed to create task for container: failed to mount: no space left on device"
	case !l.Box.hasCard():
	case l.Refuses != 0:
		l.Refuses--
		why = "failed to create task for container: failed to create shim task: OCI runtime create failed: no card"
	case len(h.DeviceRequests) > 0 && !(d.CDI && s.hasCDI()):
		why = "CDI device injection failed: unresolvable CDI devices nvidia.com/gpu=all"
	case h.Runtime == "nvidia" && !slices.Contains(s.Loaded, "nvidia"):
		why = "failed to create task for container: nvidia-container-cli: initialization error: nvml error: driver not loaded"
	case len(h.Devices) > 0 && !slices.Contains(s.Loaded, "amdgpu"):
		why = "error gathering device information while adding custom device \"/dev/kfd\": no such file or directory"
	}
	l.Box.State.Status, l.Box.State.Error = "running", ""
	if why != "" {
		l.Box.State.Status, l.Box.State.Error = "exited", why
	}
	s.listRunning()
	return why
}

func (s *gpuServer) listRunning() {
	d := &s.Docker
	d.Running = slices.DeleteFunc(d.Running, func(name string) bool { return name == "lunafold-machine" })
	if s.Luna.Box != nil && s.Luna.Box.State.Status == "running" {
		d.Running = append(d.Running, "lunafold-machine")
	}
}

// dockerStarts is what a start of Docker does with a container that nobody stopped.
func (s *gpuServer) dockerStarts() {
	must(os.MkdirAll(s.root("run/systemd/system"), 0o755))
	if b := s.Luna.Box; b != nil && !s.Luna.Stopped {
		s.start()
	}
}

// lunaDocker answers what install.sh, the piece and the unit ask Docker; known is false for the calls of gpu.sh.
func (s *gpuServer) lunaDocker(args []string) (code int, known bool) {
	l := s.Luna
	all := strings.Join(args, " ")
	if l.Off {
		s.problem("a question starts the Docker that the owner stopped: docker %s", all)
	}
	refuse := func(why string) (int, bool) { return s.say(1, "Error response from daemon: "+why), true }
	last := args[len(args)-1]
	switch {
	case all == "info":
		return 0, true
	case all == "info --format {{.ID}}":
		fmt.Println("5f1c8f1e-55a1-4b4c-9b1f-0c4d1b0f7e11")
		return 0, true
	case all == "compose version":
		return s.say(1, "docker: unknown command: docker compose"), true
	case args[0] == "pull":
		return 0, true
	case args[0] == "create":
		fmt.Println("c0ffee")
		return 0, true
	case args[0] == "cp":
		s.save()
		out, err := exec.Command("cp", "-R", s.file("image"), last).CombinedOutput()
		s.load()
		if err != nil {
			return refuse(string(out))
		}
		return 0, true
	case args[0] == "ps" && args[1] != "--format", args[0] == "rm" && args[1] == "-fv":
		return 0, true
	case args[0] == "run" && args[1] == "-d":
		return s.lunaRun(args[2:]), true
	case args[0] == "container" && args[1] == "inspect" && last == "lunafold-machine":
		if l.Box == nil {
			return s.say(1, "Error response from daemon: No such container: lunafold-machine"), true
		}
		l.Box.ExecIDs = nil
		if strings.Contains(args[3], "ExecIDs") && l.Open != 0 {
			l.Open--
			l.Box.ExecIDs = []string{"9a3b"}
		}
		if args[3] == "{{range .Mounts}}{{println .Destination}}{{end}}" { // with the volumes, which Options has
			for _, option := range l.Box.Options {
				if volume, ok := strings.CutPrefix(option, "-v "); ok {
					fmt.Println(strings.Split(volume, ":")[1])
				}
			}
		}
		return s.print(args[3], l.Box), true
	}
	if last != "lunafold-machine" && args[0] != "exec" || !slices.Contains([]string{"start", "stop", "rm", "exec"}, args[0]) {
		return 0, false
	}
	if l.Box == nil {
		return refuse("No such container: lunafold-machine")
	}
	switch args[0] {
	case "start":
		l.Stopped = false
		if why := s.start(); why != "" {
			return refuse(why)
		}
	case "stop":
		l.Box.State.Status, l.Stopped = "exited", true
	case "rm":
		if l.Box.State.Status == "running" && !slices.Contains(args, "-f") {
			return refuse("cannot remove container \"lunafold-machine\": container is running: stop the container before removing or force remove")
		}
		l.Box = nil
	case "exec":
		if strings.HasPrefix(all, "exec lunafold-machine sh -c pgrep ") { // no job runs, and none waits
			return 1, true
		}
		maker, looks := strings.CutPrefix(all, "exec -i lunafold-machine python3 -I - ")
		if !looks && all != "exec lunafold-machine lunafold runner quiet" {
			return s.unknown("docker", args), true
		}
		if l.Box.State.Status != "running" {
			return refuse("container lunafold-machine is not running")
		}
		if looks {
			return s.looksInside(strings.TrimSuffix(maker, " light")), true
		}
		if l.Then != "" && l.At == 0 {
			s.meanwhile()
		}
		if l.Busy != 0 {
			l.Busy--
			return 1, true
		}
		return 0, true
	}
	s.listRunning()
	fmt.Println(last)
	return 0, true
}

// looksInside is the small run in Lunafold's own container.
func (s *gpuServer) looksInside(maker string) int {
	s.limited("the look inside", "gpuCheckTimeoutS")
	in, err := os.Stdin.Stat()
	check, err2 := os.Stat(s.root(lunaHome + "/pieces/gpu-check.py"))
	if err != nil || err2 != nil || !os.SameFile(in, check) {
		s.problem("the look inside does not get gpu-check.py on its stdin")
	}
	module := map[string]string{"nvidia": "nvidia", "amd": "amdgpu"}[maker]
	if !s.Luna.Box.hasCard() || s.Luna.Blind != 0 || !slices.Contains(s.Loaded, module) {
		fmt.Print("check=failed\ncard=\ncount=\nmemory_mb=\ncuda=\ndetail=no GPU shows up in the container\n")
		return 1
	}
	return s.check(maker, "light")
}

// meanwhile is what happens while the unit waits for a quiet moment.
func (s *gpuServer) meanwhile() {
	then := s.Luna.Then
	s.Luna.Then = ""
	switch then {
	case "an install asks":
		s.write(lunaHome+"/gpu.asked", "")
	case "Docker starts":
		s.dockerStarts()
	case "a login":
		s.Logins = append(s.Logins, login{"7", "user", "ada"})
	case "somebody stops it":
		s.Luna.Box.State.Status, s.Luna.Stopped = "exited", true
		s.listRunning()
	case "somebody takes it away":
		s.Luna.Box = nil
		s.listRunning()
	case "the owner stops Docker":
		s.Luna.Off = true
	case "the cards come up": // AMD's, some time after their module
		s.write("sys/class/kfd/kfd/topology/nodes/1/gpu_id", "29432\n")
	case "the package job ends":
		s.write("proc/locks", "")
	case "nvidia-smi answers":
		s.SMI = ""
	case "CUDA works":
		s.Docker.Run = ""
	default:
		s.problem("nobody knows how to do: %s", then)
	}
}

// lunaRun is docker run -d with the words of install.sh or of its script `again`.
func (s *gpuServer) lunaRun(args []string) int {
	l, b := s.Luna, &box{}
	if l.Box != nil {
		return s.say(125, `docker: Error response from daemon: Conflict. The container name "/lunafold-machine" is already in use`)
	}
	if l.Nothing != 0 {
		l.Nothing--
		l.Fell = true
		return s.say(125, `docker: Error response from daemon: connection error: desc = "transport: Error while dialing: dial unix:///run/containerd/containerd.sock: timeout"`)
	}
	b.Config.Image, args = args[len(args)-1], args[:len(args)-1]
	b.HostConfig.Runtime, b.HostConfig.ShmSize, b.Config.Labels = cmp.Or(s.Docker.Default, "runc"), 64<<20, map[string]string{}
	lines := func(file string) []string {
		raw, err := os.ReadFile(file)
		must(err)
		return strings.Fields(string(raw))
	}
	for i := 0; i < len(args); i++ {
		key, value, joined := strings.Cut(args[i], "=")
		if !joined {
			i++
			value = args[i]
		}
		switch key {
		case "--env-file":
			b.Config.Env = append(b.Config.Env, lines(value)...)
		case "--label-file":
			for _, line := range lines(value) {
				k, v, _ := strings.Cut(line, "=")
				b.Config.Labels[k] = v
			}
		case "--env":
			b.Config.Env = append(b.Config.Env, value)
		case "--volume":
			from, to, _ := strings.Cut(value, ":")
			b.Mounts = append(b.Mounts, struct{ Source, Destination string }{from, to})
		case "--runtime":
			b.HostConfig.Runtime = value
		case "--shm-size":
			b.HostConfig.ShmSize = must2(strconv.Atoi(value))
		case "--device":
			if strings.HasPrefix(value, "/") {
				b.HostConfig.Devices = append(b.HostConfig.Devices, dockerNode{value, value})
			} else {
				b.HostConfig.DeviceRequests = append(b.HostConfig.DeviceRequests, dockerRequest{"cdi", []string{value}})
			}
		default:
			b.Options = append(b.Options, key+" "+value)
		}
	}
	if !slices.Contains(b.Config.Env, "PATH=/image/bin") { // the image's own
		b.Config.Env = append(b.Config.Env, "PATH=/image/bin")
	}
	l.Box, l.Stopped, l.Blind = b, false, l.Blind-min(1, max(0, l.Blind))
	l.Made++
	fmt.Println(strings.Repeat("8d2f8c01", 8)) // also when the start fails
	why := s.start()
	l.Fell = why != "" || l.Fell && !b.hasCard() && strings.Contains(strings.Join(b.Config.Env, " "), "LUNAFOLD_GPU=")
	if why != "" {
		b.State.Status = "created"
		return s.say(125, "docker: Error response from daemon: "+why+"\n\nRun 'docker run --help' for more information")
	}
	return 0
}

// lunaUnit is systemctl for the unit.
func (s *gpuServer) lunaUnit(args []string) int {
	l := s.Luna
	file := s.root("etc/systemd/system/" + lunaUnit)
	_, err := os.Stat(file)
	there := err == nil
	switch all := strings.Join(args, " "); all {
	case "daemon-reload":
		return 0
	case "enable --quiet " + lunaUnit, "start --no-block " + lunaUnit:
		if !there {
			return s.say(5, "Failed: Unit "+lunaUnit+" not found.")
		}
		if args[0] == "enable" {
			l.Enabled = true
		} else {
			l.Starts++
		}
		return 0
	case "is-active --quiet docker.socket":
		return 0
	case "is-active --quiet docker.service":
		if l.Off {
			return 3
		}
		return 0
	case "disable " + lunaUnit, "stop --no-block " + lunaUnit + " " + strings.TrimSuffix(lunaUnit, ".service") + "-later.timer":
		if !there {
			return s.say(1, "Failed: Unit "+lunaUnit+" does not exist")
		}
		if args[0] == "disable" {
			l.Enabled = false
		}
		return 0
	case "is-enabled --quiet " + lunaUnit:
		if there && l.Enabled {
			return 0
		}
		return 1
	case "is-enabled --quiet docker.service":
		if l.Asleep {
			return 1
		}
		return 0
	}
	return s.unknown("systemctl", args)
}

// lunaPaths leads the scripts that run as root there into the server's folder. gpu.sh finds it by itself.
func (s *gpuServer) lunaPaths(script string) string {
	return strings.NewReplacer(
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \\\n", `"PATH=`+s.file("bin")+`" "GPU_TEST_SERVER=`+s.dir+`" "LUNAFOLD_TEST_ROOT=`+s.file("root")+`" \`+"\n",
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin\n", "PATH="+s.file("bin")+"\n",
		"/var/lib/", s.root("var/lib")+"/",
		"/etc/systemd/", s.root("etc/systemd")+"/",
		"/run/systemd/system", s.root("run/systemd/system"),
		"/usr/local/sbin/lunafold-host", s.root("usr/local/sbin")+"/lunafold-host",
		"/proc/", s.root("proc")+"/",
	).Replace(script)
}

// newLunaServer is a gpuServer with systemd, whose image has the piece. The helper may restart it (power.md §6).
func newLunaServer(t *testing.T, plans string, edit func(*gpuServer)) *gpuServer {
	t.Helper()
	s := newGPUServer(t, plans, func(s *gpuServer) {
		s.Docker.Running = nil
		s.Luna = &luna{}
		if edit != nil {
			edit(s)
		}
	})
	for _, dir := range []string{"root/run/systemd/system", "root/etc/systemd/system", "root/usr/local/sbin", "root/var/lib/dpkg", "image", "home"} {
		must(os.MkdirAll(s.file(dir), 0o755))
	}
	for _, name := range []string{"ls", "ln", "ps", "chmod", "mktemp", "touch", "rmdir", "fold", "tee", "stty", "env"} {
		tool, err := exec.LookPath(name)
		must(err)
		must(os.Symlink(tool, s.file("bin/"+name)))
	}
	must(os.Remove(s.file("bin/date")))
	for name := range piecePrograms {
		must(os.Symlink(self(), s.file("bin/"+name)))
	}
	if runtime.GOOS == "darwin" { // no mv -T there: "the target is this name, never a folder to put the file in"
		must(os.Remove(s.file("bin/mv")))
		must(os.WriteFile(s.file("bin/mv"), []byte("#!/bin/sh\nif [ \"$1\" = -fT ]; then\n  shift\n  [ -L \"$2\" ] || [ ! -d \"$2\" ] || exit 1\n  set -- -fh \"$@\"\nfi\nexec /bin/mv \"$@\"\n"), 0o755))
	}
	s.write("proc/meminfo", "MemTotal:       65536000 kB\nMemFree:         1250000 kB\n")
	s.write("proc/locks", "1: FLOCK  ADVISORY  WRITE 812 00:1a:1021 0 EOF\n")
	s.write("var/lib/dpkg/lock-frontend", "")
	s.write("var/lib/dpkg/lock", "")
	s.write("usr/local/sbin/lunafold-host-lunafold-machine", "allow_restart=yes\n")
	for name, file := range map[string]string{"20-gpu.sh": "host/20-gpu.sh", "gpu-unit.sh": "host/gpu-unit.sh"} {
		must(os.WriteFile(s.file("image/"+name), []byte(strings.ReplaceAll(s.lunaPaths(readFile(t, filepath.Join(deployDir, file))), "/dev/tty", s.file("terminal"))), 0o644))
	}
	for name, file := range map[string]string{"gpu.sh": s.script, "gpu-check.py": gpuCheck} {
		must(os.WriteFile(s.file("image/"+name), []byte(readFile(t, file)), 0o644))
	}
	must(os.WriteFile(s.file("install.sh"), []byte(s.lunaPaths(readFile(t, installScript))), 0o644))
	return s
}

// quicken gives the scripts of the image other numbers.
func (s *gpuServer) quicken(t *testing.T, file string, numbers ...string) {
	t.Helper()
	text := readFile(t, s.file("image/"+file))
	for _, number := range numbers {
		name, _, _ := strings.Cut(number, "=")
		before := text
		lines := strings.Split(text, "\n")
		for i, line := range lines {
			if strings.HasPrefix(line, name+"=") {
				lines[i] = number
			}
		}
		if text = strings.Join(lines, "\n"); text == before {
			t.Fatalf("%s has no number %s", file, name)
		}
	}
	must(os.WriteFile(s.file("image/"+file), []byte(text), 0o644))
}

// installs runs install.sh with these options.
func (s *gpuServer) installs(t *testing.T, more ...string) result {
	return s.updates(t, gpuImage, more...)
}

// updates does so with this image.
func (s *gpuServer) updates(t *testing.T, image string, more ...string) result {
	t.Helper()
	r := execute(t, s.installCommand(image, more...), "")
	s.read()
	if r.code != 0 || shellError.MatchString(strings.ReplaceAll(r.stderr, "docker compose is not available", "")) {
		t.Fatalf("the install ended with %d:\n%s%s", r.code, r.stdout, r.stderr)
	}
	return r
}

func (s *gpuServer) installCommand(image string, more ...string) *exec.Cmd {
	s.write("proc/self/cgroup", "0::/user.slice/user-1000.slice/session-1.scope\n")
	args := append([]string{"--image", image, "--dir", s.file("home/.lunafold"), "--router-url", router, "--enroll-code", enrollCode}, more...)
	return s.command("sh", s.file("install.sh"), args...)
}

// unitCommand is the unit's ExecStart.
func (s *gpuServer) unitCommand(t *testing.T) *exec.Cmd {
	t.Helper()
	for line := range strings.Lines(readFile(t, s.root("etc/systemd/system/"+lunaUnit))) {
		if start, ok := strings.CutPrefix(strings.TrimSpace(line), "ExecStart=/bin/sh "); ok {
			words := strings.Fields(start)
			s.write("proc/self/cgroup", "0::/system.slice/"+lunaUnit+"\n") // no login's: gpu.login says which one was the install's
			return s.command("sh", words[0], words[1:]...)
		}
	}
	t.Fatal("the unit starts nothing")
	return nil
}

// unitRuns is a run of the unit to its end, and what it says in the journal.
func (s *gpuServer) unitRuns(t *testing.T) string {
	t.Helper()
	r := execute(t, s.unitCommand(t), "")
	s.read()
	if r.code != 0 || r.stdout != "" || shellError.MatchString(r.stderr) {
		t.Fatalf("the unit ended with %d:\n%s%s", r.code, r.stdout, r.stderr)
	}
	return r.stderr
}

// timerFires is the start of the unit that it asked for itself.
func (s *gpuServer) timerFires(t *testing.T) {
	t.Helper()
	after := 0
	s.change(func(s *gpuServer) { after, s.Luna.Later, s.Clock = s.Luna.Later, 0, s.Clock+s.Luna.Later })
	if after <= 0 {
		t.Fatal("the unit has no timer")
	}
	s.unitRuns(t)
}

// helperAsks is the last question of the helper of power.md §6 before a restart that nobody tapped.
func (s *gpuServer) helperAsks(t *testing.T, reasons ...string) bool {
	t.Helper()
	return s.mayRestart(t, append([]string{"idle"}, reasons...)...)
}

// mayRestart asks for the owner's own restart too: "any".
func (s *gpuServer) mayRestart(t *testing.T, how ...string) bool {
	t.Helper()
	r := execute(t, s.command("sh", s.root(lunaHome+"/pieces/gpu-unit.sh"), append([]string{"restarts", "--name", "lunafold-machine"}, how...)...), "")
	s.read()
	if r.stdout != "" || r.stderr != "" {
		t.Errorf("the helper hears\n%s%s", r.stdout, r.stderr)
	}
	return r.code == 0
}

var reportKeys = strings.Fields("boot at state reason maker card count memory_mb driver cuda restart line")

// report is the state file of machine.md §7.11, or nil without one.
func (s *gpuServer) report(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(s.root(lunaHome + "/control/gpu"))
	if os.IsNotExist(err) {
		return nil
	}
	must(err)
	got, order := map[string]string{}, []string{}
	for line := range strings.Lines(string(raw)) {
		key, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		got[key], order = value, append(order, key)
	}
	if !slices.Equal(order, reportKeys) {
		t.Errorf("the state file has the keys %v", order)
	}
	if boot := strings.TrimSpace(readFile(t, s.root("proc/sys/kernel/random/boot_id"))); got["boot"] != boot {
		t.Errorf("the state is of the start %s, and this is %s", got["boot"], boot)
	}
	if at, err := strconv.ParseInt(got["at"], 10, 64); err != nil || at < 1e12 {
		t.Errorf("at=%s", got["at"])
	}
	if got["line"] == "" || len(got["line"]) > 700 || (got["restart"] != "") != (got["state"] == "restart") {
		t.Errorf("the state file says %v", got)
	}
	return got
}

// says checks the state file: "state reason restart", without the empty ones.
func (s *gpuServer) says(t *testing.T, want string) map[string]string {
	t.Helper()
	got := s.report(t)
	if now := strings.Join(strings.Fields(got["state"]+" "+got["reason"]+" "+got["restart"]), " "); now != want {
		t.Errorf("the state is %q, want %q: %s", now, want, got["line"])
	}
	return got
}

// runs checks what always holds at the end: Lunafold is up, and nothing of the work is left behind.
func (s *gpuServer) runs(t *testing.T, card bool, made int) {
	t.Helper()
	s.up(t, card, made)
	left, err := os.ReadDir(s.root(lunaHome))
	must(err)
	for _, f := range left {
		switch f.Name() {
		case "gpu.said", "gpu.look", "gpu.new", "gpu.hold", "gpu.asked", "again.on", "again.new", "env", "env.new", "labels", "out", "status":
			t.Errorf("left behind: %s", f.Name())
		}
	}
}

// up checks Lunafold's container: with the card or without it, with its own settings, and made so many times (or any
// number, below zero).
func (s *gpuServer) up(t *testing.T, card bool, made int) {
	t.Helper()
	b := s.Luna.Box
	if b == nil || b.State.Status != "running" {
		t.Fatalf("Lunafold does not run: %+v", b)
	}
	if b.hasCard() != card {
		t.Errorf("the container has the card: %v, want %v", b.hasCard(), card)
	}
	if made >= 0 && s.Luna.Made != made {
		t.Errorf("the container was made %d times, want %d", s.Luna.Made, made)
	}
	gpu := 0
	for _, line := range b.Config.Env {
		if strings.HasPrefix(line, "LUNAFOLD_GPU=") || strings.HasPrefix(line, "NVIDIA_") {
			gpu++
		}
	}
	if (gpu > 0) != (card || s.Luna.Fell) || !slices.Contains(b.Config.Env, "LUNAFOLD_ROUTER_URL="+router) || gpu > 3 {
		t.Errorf("the container's settings are %v", b.Config.Env)
	}
	if want := []struct{ Source, Destination string }{{s.root(lunaHome + "/control"), "/run/lunafold-host"}}; !slices.Equal(b.Mounts, want) {
		t.Errorf("the container has the folders %v", b.Mounts)
	}
	if big := 65536000 * 1024 / 2; b.HostConfig.ShmSize != big && b.HostConfig.ShmSize != 64<<20 || !card && !s.Luna.Fell && b.HostConfig.ShmSize == big {
		t.Errorf("/dev/shm has %d bytes", b.HostConfig.ShmSize)
	}
	for _, p := range s.Problems {
		t.Error(p)
	}
}

// removes runs the pieces' part of an uninstall.
func (s *gpuServer) removes(t *testing.T) result {
	t.Helper()
	script := s.file("uninstall.sh")
	must(os.WriteFile(script, []byte(strings.Replace(readFile(t, s.file("install.sh")), "if [ \"${LUNAFOLD_INSTALL_DEFER:-}\" != 1 ]; then",
		"dir='"+s.file("home/.lunafold")+"' name=lunafold-machine dry_run=0 add=0 docker_sudo='' apart='' lf_root_way=''\nlf_pieces remove\nif false; then", 1)), 0o644))
	r := execute(t, s.command("sh", script), "")
	s.read()
	if r.code != 0 || shellError.MatchString(r.stderr) {
		t.Fatalf("the uninstall ended with %d:\n%s%s", r.code, r.stdout, r.stderr)
	}
	return r
}
