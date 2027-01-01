package deploytest

import (
	"bytes"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// An add looks at a server first (contracts/machine.md §6.1 to §6.6). These tests run it on a stand-in server with every
// kind of sh that servers have, and take the words, the keys, the packages and the numbers from the contract itself.

const (
	hub      = "lunafold-router.invalid"
	otherHub = "lunafold.somebody-else.invalid"
	addHost  = "build-box"
)

// An addShell is one of the shells that a server's sh can be.
type addShell struct {
	name string
	argv []string
}

// addShells are those that this computer has: its sh, and the others where they are another program. Where TestLinux has
// the others, it is only its sh, since a Mac takes long to start the thousands of small programs of these tests.
func addShells(t *testing.T) []addShell {
	t.Helper()
	var list []addShell
	seen := map[string]bool{}
	all := [][]string{{"sh"}, {"dash"}, {"bash", "--posix"}, {"busybox", "sh"}}
	if runtime.GOOS != "linux" && os.Getenv("DEPLOY_TEST_SHELL_IMAGE") != "" {
		all = all[:1]
	}
	for _, argv := range all {
		path, err := exec.LookPath(argv[0])
		if err != nil || argv[0] == "busybox" && standsAlone(path) {
			continue
		}
		program := path
		if argv[0] == "sh" && runtime.GOOS == "darwin" {
			program = "/private/var/select/sh" // the shell that a Mac's /bin/sh starts
		}
		if program, err = filepath.EvalSymlinks(program); err != nil {
			t.Fatal(err)
		}
		if !seen[program] {
			seen[program] = true
			list = append(list, addShell{argv[0], append([]string{path}, argv[1:]...)})
		}
	}
	return list
}

// standsAlone reports whether this busybox takes its own commands before those of PATH, as Ubuntu's does, which is made
// for a computer that does not start. No server has such a sh, and the stand-ins of a test do not reach it.
func standsAlone(busybox string) bool {
	cmd := exec.Command(busybox, "sh", "-c", "ls /")
	cmd.Env = []string{"PATH=/nowhere"}
	return cmd.Run() == nil
}

// eachShell runs a test once with each shell, all at the same time.
func eachShell(t *testing.T, test func(t *testing.T, sh addShell)) {
	t.Parallel()
	for _, sh := range addShells(t) {
		t.Run(sh.name, func(t *testing.T) {
			t.Parallel()
			test(t, sh)
		})
	}
}

// These tests, whose names all start with TestAdd, run once more inside another Linux: in the image that
// DEPLOY_TEST_BUSYBOX_IMAGE names (such as alpine:3), whose tools are all busybox, and on another system than Linux in that
// of DEPLOY_TEST_SHELL_IMAGE, with GNU's tools.
func TestLinux(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"DEPLOY_TEST_SHELL_IMAGE", "DEPLOY_TEST_BUSYBOX_IMAGE"} {
		t.Run(name, func(t *testing.T) {
			img := os.Getenv(name)
			if img == "" {
				t.Skip(name + " is not set")
			}
			if runtime.GOOS == "linux" && name == "DEPLOY_TEST_SHELL_IMAGE" {
				t.Skip("they run with GNU's tools already")
			}
			t.Parallel()
			program := filepath.Join(t.TempDir(), "deploy.test")
			build := exec.Command("go", "test", "-c", "-o", program, ".")
			build.Env = append(os.Environ(), "GOOS=linux", "CGO_ENABLED=0")
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			source := filepath.Dir(deployDir)
			r := execute(t, exec.Command("docker", "run", "--rm", "--init", "--name", fmt.Sprintf("%sadd-%d-%d", namePrefix(), os.Getpid(), dashRuns.Add(1)),
				"--user", "1000:1000", "-v", source+":/lunafold:ro", "-v", program+":/deploy.test:ro", "-w", "/lunafold/deploy/test",
				"--entrypoint", "/deploy.test", img, "-test.run", "^TestAdd", "-test.timeout", "8m"), "")
			if r.code != 0 {
				t.Errorf("in %s: status %d\n%s%s", img, r.code, r.stdout, r.stderr)
			}
		})
	}
}

// each runs a part of a test for each of these names, at the same time.
func each[T any](t *testing.T, all map[string]T, test func(t *testing.T, name string, one T)) {
	for name, one := range all {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, name, one)
		})
	}
}

// A server is a stand-in for one that somebody adds: a home, a folder whose files are its state, another in the place of
// / for what install.sh reads there, and a PATH with nothing but the programs of testdata/server and the few real tools
// that install.sh needs. So no test reaches this computer's own sudo, Docker or network.
type server struct {
	t      *testing.T
	sh     addShell
	root   string
	home   string
	env    []string
	script string // its install.sh
}

// What Docker says of its storage: the images are in the folder of containerd, as in a new one, or in its own folder.
const (
	containerd = `|[["driver-type","io.containerd.snapshotter.v1"]]`
	overlay2   = `|[["Backing Filesystem","extfs"],["Supports d_type","true"]]`
)

// The real tools that install.sh uses. Those in changing change files, so testdata/server/tool stands before them.
var (
	tools    = []string{"cat", "cut", "date", "env", "grep", "head", "mktemp", "ps", "sed", "sh", "stty", "tr", "true", "wc"}
	changing = []string{"chmod", "ln", "mkdir", "mv", "rm", "rmdir"}
)

// newServer is a usual one: Ubuntu 24.04 at a big cloud with 2 processors, 4 GB of memory and 71 GB free, whose user may
// use sudo without a password. Docker runs, the hub and the image's registry answer, and there is no Lunafold yet.
func newServer(t *testing.T, sh addShell) *server {
	t.Helper()
	s := &server{t: t, sh: sh, root: t.TempDir(), script: installScript}
	s.home = filepath.Join(s.root, "home")
	for _, dir := range []string{"home", "bin/stock", "server/docker/images", "server/docker/containers",
		"server/docker/volumes", "server/net", "server/apt/packages", "server/dpkg", "slash/run/systemd/system"} {
		if err := os.MkdirAll(filepath.Join(s.root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	programs, err := os.ReadDir("testdata/server")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range programs {
		names := map[string][]string{"tool": changing, "docker": {"docker", "stock/docker", "dockerd"}, "systemctl": {"systemctl", "service"}}[p.Name()]
		if names == nil {
			names = []string{p.Name()}
		}
		for _, name := range names {
			if err := os.Symlink(filepath.Join(deployDir, "test/testdata/server", p.Name()), s.bin(name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	s.started("download")
	for _, name := range tools {
		target := "/usr/bin/" + name
		if name == "sh" {
			target = sh.argv[0]
		} else if _, err := os.Stat(target); err != nil {
			target = "/bin/" + name
		}
		if err := os.Symlink(target, s.bin(name)); err != nil {
			t.Fatal(err)
		}
	}

	for name, text := range map[string]string{
		"os": "Linux", "machine": "x86_64", "bits": "64", "hostname": addHost + ".internal.example", "cpus": "2", "uid": "1000",
		"disk_kb": "74583780", "sudo": "free", "hangs": "", "timeout_status": "124", "login": "0",
		"who":              "old", // its image is one from before the question, so that nothing waits for an answer
		"net/line":         "204",
		"net/https-" + hub: "200", "net/http-" + hub: "301", "net/https-ghcr.io": "401", "net/http-ghcr.io": "301",
		"net/date":      time.Now().UTC().Format("Mon, 02 Jan 2006 15:04:05 GMT"),
		"docker/daemon": "running", "docker/version": "Docker version 29.1.3, build 29.1.3-0ubuntu3~24.04.2", "docker/compose": "",
		"docker/info":   `/var/lib/docker|Ubuntu 24.04.4 LTS|["name=apparmor","name=seccomp,profile=builtin","name=cgroupns"]` + containerd,
		"docker/socket": "", "docker/context": "unix:///var/run/docker.sock",
		"docker/last_words": "lunafold runner: the hub does not answer",
	} {
		s.write(name, text+"\n")
	}
	s.packages("docker.io=29.1.3-0ubuntu3~24.04.2", "docker-compose-v2=2.40.3+ds1-0ubuntu1~24.04.1",
		"docker-compose=1.29.2-6ubuntu1")
	s.slash("etc/os-release", "PRETTY_NAME=\"Ubuntu 24.04.4 LTS\"\nNAME=\"Ubuntu\"\nVERSION_ID=\"24.04\"\nID=ubuntu\nID_LIKE=debian\n")
	s.slash("proc/meminfo", "MemTotal:        3911480 kB\nMemFree:          212480 kB\n")
	s.slash("proc/self/status", "Name:\tsed\nCapEff:\t0000000000000000\nCapBnd:\t000001ffffffffff\n")
	s.slash("proc/1/comm", "systemd\n")
	s.slash("proc/812/comm", "dockerd\n")
	s.slash("sys/module/apparmor/parameters/enabled", "Y\n")
	if err := os.Symlink("true", s.bin("apparmor_parser")); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *server) bin(name string) string { return filepath.Join(s.root, "bin", name) }

func (s *server) dir() string { return filepath.Join(s.home, ".lunafold") }

// write sets a file of the server's state, slash one of the system's own files.
func (s *server) write(name, text string) { s.file(filepath.Join("server", name), text) }

func (s *server) slash(name, text string) { s.file(filepath.Join("slash", name), text) }

func (s *server) file(name, text string) {
	s.t.Helper()
	path := filepath.Join(s.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *server) read(name string) string {
	text, err := os.ReadFile(filepath.Join(s.root, name))
	if err != nil {
		return ""
	}
	return string(text)
}

// without takes programs, or files of the state, away.
func (s *server) without(names ...string) {
	s.t.Helper()
	for _, name := range names {
		if err := os.RemoveAll(filepath.Join(s.root, name)); err != nil {
			s.t.Fatal(err)
		}
	}
}

func (s *server) packages(list ...string) {
	s.without("server/apt/packages")
	for _, p := range append(list, "ca-certificates=20260223", "apparmor=4.0.1really4.0.1-0ubuntu0.24.04.4") {
		name, version, _ := strings.Cut(p, "=")
		s.write("apt/packages/"+name, version+"\n")
	}
}

// Docker as a new server has it: not there.
func (s *server) noDocker() {
	s.without("bin/docker", "bin/dockerd", "slash/proc/812")
	s.write("docker/daemon", "not installed\n")
}

func (s *server) stoppedDocker() {
	s.without("slash/proc/812")
	s.write("docker/daemon", "stopped\n")
}

// atHome gives the server this address behind a router, on one of two cards.
func (s *server) atHome(address string) {
	s.write("route", "default via 192.168.1.1 dev enp5s0 proto dhcp src "+address+" metric 100 \ndefault via 10.9.9.1 dev wlp4s0 proto dhcp metric 600 \n")
	s.write("address", "2: enp5s0    inet "+address+" brd 192.168.1.255 scope global dynamic enp5s0\\       valid_lft 86022sec preferred_lft 86022sec\n"+
		"3: wlp4s0    inet 10.9.9.7/24 brd 10.9.9.255 scope global wlp4s0\\       valid_lft forever preferred_lft forever\n")
	s.slash("proc/net/arp", "IP address       HW type     Flags       HW address            Mask     Device\n"+
		"192.168.1.1      0x1         0x2         aa:aa:aa:aa:aa:aa     *        wlp4s0\n"+
		"192.168.1.1      0x1         0x2         9c:3d:cf:01:02:03     *        enp5s0\n"+
		"192.168.1.9      0x1         0x2         bb:bb:bb:bb:bb:bb     *        enp5s0\n")
}

func (s *server) hasImage(ref string) {
	s.write("docker/images/"+strings.NewReplacer("/", "_", ":", "_", "@", "_").Replace(ref), "")
}

// lunafold puts an earlier Lunafold on the server: its container, its four volumes, and with files the folder in this
// user's home.
func (s *server) lunafold(status, ref, hubThere string, files bool) {
	env := "LUNAFOLD_ROUTER_URL=https://" + hubThere + "\nLUNAFOLD_ENROLL_CODE=lfe_" + strings.Repeat("Older", 8) + "_-1\nLUNAFOLD_PROVIDER=own\nLUNAFOLD_IDLE_EXIT=0\n"
	container := "docker/containers/lunafold-machine/"
	s.write(container+"status", status+"\n")
	s.write(container+"image", ref+"\n")
	s.write(container+"env", env)
	s.write(container+"project", "lunafold-machine\n")
	s.write(container+"folders", "/data\n/home/luna\n/Users\n/work\n")
	s.hasImage(ref)
	s.volumes()
	if files {
		s.file("home/.lunafold/machine.env", env)
		s.file("home/.lunafold/compose.yaml", "name: lunafold-machine\nservices:\n  lunafold-machine:\n    image: "+ref+
			"\n    volumes:\n      - lunafold-data:/data\n")
	}
}

func (s *server) volumes() {
	for _, v := range volumes("lunafold-data") {
		s.without("server/docker/volumes/" + v)
		if err := os.Mkdir(filepath.Join(s.root, "server/docker/volumes", v), 0o755); err != nil {
			s.t.Fatal(err)
		}
	}
}

// number changes a number of install.sh for this server: what takes an hour there must not take one here.
func (s *server) number(name, value string) {
	s.t.Helper()
	s.file("install.sh", regexp.MustCompile("(?m)^"+name+"=.*$").ReplaceAllString(readFile(s.t, installScript), name+"="+value))
	s.script = filepath.Join(s.root, "install.sh")
}

// command is a run of the server's shell.
func (s *server) command(args ...string) *exec.Cmd {
	cmd := exec.Command(s.sh.argv[0], append(slices.Clone(s.sh.argv[1:]), args...)...)
	cmd.Env = append([]string{"PATH=" + filepath.Join(s.root, "bin"), "HOME=" + s.home, "SERVER=" + filepath.Join(s.root, "server"),
		"LUNAFOLD_TEST_ROOT=" + filepath.Join(s.root, "slash"), "TOOLS=" + os.Getenv("PATH"), "TMPDIR=" + s.root, hooksOn, allAwake}, s.env...)
	cmd.Dir = s.root
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

func (s *server) run(stdin string, args ...string) result {
	s.t.Helper()
	return execute(s.t, s.command(append([]string{s.script}, args...)...), stdin)
}

// check runs the look.
func (s *server) check() result {
	s.t.Helper()
	return s.run("", "--check", "--router-url", router, "--image", image)
}

// report runs an add as the command on the owner's computer does, once the owner agreed to Docker.
func (s *server) report(more ...string) result {
	s.t.Helper()
	return s.run(envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode), append([]string{"--image", image, "--env-stdin",
		"--report", "--install-docker"}, more...)...)
}

// line runs an add as the pasted line does, without a terminal that could answer something.
func (s *server) line() result {
	s.t.Helper()
	s.env = append(s.env, "LUNAFOLD_ENROLL_CODE="+enrollCode)
	return s.run("", "--router-url", router, "--image", image, "--install-docker")
}

func (s *server) calls() string { return s.read("server.calls") }

// facts reads the answer of a look: its keys in their order, and their values.
func facts(t *testing.T, out string) ([]string, map[string]string) {
	t.Helper()
	var keys []string
	values := map[string]string{}
	for line := range strings.Lines(out) {
		key, value, found := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		if !found {
			t.Fatalf("no key=value line: %q", line)
		}
		keys = append(keys, key)
		values[key] = value
	}
	return keys, values
}

// snapshot is every file of the server with its kind, rights and content.
func (s *server) snapshot() map[string]string {
	s.t.Helper()
	all := map[string]string{}
	for _, part := range []string{"home", "server", "slash", "bin"} {
		err := filepath.WalkDir(filepath.Join(s.root, part), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			content := ""
			if info.Mode().IsRegular() {
				b, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				content = string(b)
			}
			rel, err := filepath.Rel(s.root, path)
			all[rel] = info.Mode().String() + " " + content
			return err
		})
		if err != nil {
			s.t.Fatal(err)
		}
	}
	return all
}

func sameServer(t *testing.T, before, after map[string]string) {
	t.Helper()
	for path, was := range before {
		if is, there := after[path]; !there {
			t.Errorf("%s is gone", path)
		} else if is != was {
			t.Errorf("%s changed from %q to %q", path, was, is)
		}
	}
	for path := range after {
		if _, there := before[path]; !there {
			t.Errorf("%s is new", path)
		}
	}
}

// contractTable reads a table of contracts/machine.md, found by its section and its head.
func contractTable(t *testing.T, section string, head ...string) [][]string {
	t.Helper()
	text := readFile(t, filepath.Join(deployDir, "../contracts/machine.md"))
	_, text, found := strings.Cut(text, "\n### "+section+" ")
	if !found {
		t.Fatalf("contracts/machine.md has no section %s", section)
	}
	text, _, _ = strings.Cut(text, "\n### ")
	var rows [][]string
	inside := false
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			if inside && len(rows) > 0 {
				return rows
			}
			inside = false
			continue
		}
		var cells []string
		for _, cell := range regexp.MustCompile(`(?:[^|\\]|\\.)*`).FindAllString(strings.Trim(line, "|"), -1) {
			cells = append(cells, strings.ReplaceAll(strings.TrimSpace(cell), `\|`, "|"))
		}
		if slices.Equal(cells, head) {
			inside = true
		} else if inside && !strings.HasPrefix(cells[0], "---") {
			rows = append(rows, cells)
		}
	}
	if len(rows) == 0 {
		t.Fatalf("contracts/machine.md §%s has no table with the head %q", section, head)
	}
	return rows
}

// inBackticks is what a cell of the contract has between backticks.
func inBackticks(cell string) []string {
	var words []string
	for _, m := range regexp.MustCompile("`([^`]*)`").FindAllStringSubmatch(cell, -1) {
		words = append(words, m[1])
	}
	return words
}

// numbers are the constants of config.md §9 that install.sh holds, each on a line of its own.
func numbers(t *testing.T) map[string]string {
	t.Helper()
	found := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^([a-z][A-Za-z]*)=([0-9]+)$`).FindAllStringSubmatch(readFile(t, installScript), -1) {
		if _, twice := found[m[1]]; twice {
			t.Errorf("install.sh sets %s twice", m[1])
		}
		found[m[1]] = m[2]
	}
	return found
}

func TestAddNumbers(t *testing.T) {
	config := readFile(t, filepath.Join(deployDir, "../contracts/config.md"))
	mine := numbers(t)
	for name, value := range mine {
		row := regexp.MustCompile("(?m)^\\| [a-z]+ \\| `" + name + "` \\| ([0-9]+) \\|").FindStringSubmatch(config)
		if row == nil {
			t.Errorf("config.md §9 has no %s", name)
		} else if row[1] != value {
			t.Errorf("%s is %s in install.sh and %s in config.md §9", name, value, row[1])
		}
	}
	for _, name := range []string{"serverDiskMinMb", "serverDiskLowMb", "serverMemoryLowMb", "serverCheckTimeoutS", "serverClockOffMaxS",
		"serverTextMaxChars", "dockerStartWaitS", "dockerAgainS", "aptWaitS", "aptAgainS", "installFollowS", "installLockTries", "sudoAgainS",
		"enrollAskIntervalMs", "enrollmentCodeTtlMs", "deviceNameMaxChars", "serverJoinWaitS", "setupOwnMachineOnlineMs"} {
		if mine[name] == "" {
			t.Errorf("install.sh does not have %s", name)
		}
	}
}

// The states of a server, one for each outcome that a look can have (contracts/machine.md §6.3).
var looks = map[string]func(s *server){
	"not_linux": func(s *server) { s.write("os", "Darwin\n") },
	"wrong_cpu": func(s *server) { s.write("bits", "32\n") },
	"busy":      func(s *server) { s.working() },
	"other_hub": func(s *server) { s.lunafold("running", image, otherHub, true) },
	"connected": func(s *server) {
		s.lunafold("running", image, hub, true)
		s.file("home/.lunafold/machine.env", machineEnv())
		s.write("who", "connected - dev_0a1b2c3d4e5f6071\n")
	},
	"docker_impossible": func(s *server) {
		s.noDocker()
		s.slash("proc/self/status", "Name:\tsed\nCapBnd:\t00000000a80425fb\n")
	},
	"docker_snap": func(s *server) {
		s.write("docker/info", `/var/snap/docker/common/var-lib-docker|Ubuntu Core 24|["name=seccomp,profile=builtin"]`+overlay2+"\n")
	},
	"docker_rootless": func(s *server) {
		s.write("docker/open", "")
		s.write("docker/info", `/home/sam/.local/share/docker|Ubuntu 24.04.4 LTS|["name=seccomp,profile=builtin","name=rootless"]`+overlay2+"\n")
	},
	"docker_podman": func(s *server) { s.write("docker/version", "podman version 4.9.3\n") },
	"docker_desktop": func(s *server) {
		s.write("docker/open", "")
		s.write("docker/info", `/var/lib/docker|Docker Desktop|["name=seccomp,profile=unconfined"]`+containerd+"\n")
	},
	"no_root": func(s *server) {
		s.noDocker()
		s.without("bin/sudo")
	},
	"clock_wrong": func(s *server) {
		s.without("server/net/https-"+hub, "server/net/https-ghcr.io")
		s.write("net/date", time.Now().Add(-26*time.Hour).UTC().Format("Mon, 02 Jan 2006 15:04:05 GMT")+"\n")
	},
	"no_hub":         func(s *server) { s.without("server/net/https-"+hub, "server/net/http-"+hub) },
	"no_registry":    func(s *server) { s.without("server/net/https-ghcr.io", "server/net/http-ghcr.io") },
	"disk_full":      func(s *server) { s.write("disk_kb", "7340032\n") },
	"other_user":     func(s *server) { s.lunafold("running", image, hub, false) },
	"leftover":       func(s *server) { s.volumes() },
	"docker_missing": func(s *server) { s.noDocker() },
	"docker_by_hand": func(s *server) {
		s.noDocker()
		s.without("bin/apt-get", "bin/dpkg")
		s.slash("etc/os-release", "NAME=\"Fedora Linux\"\nVERSION_ID=44\nID=fedora\n")
	},
	"docker_stopped":  func(s *server) { s.stoppedDocker() },
	"docker_password": func(s *server) { s.write("sudo", "opensesame\n") },
	"older": func(s *server) {
		s.lunafold("running", strings.Replace(image, ":0.1.0@", ":0.0.9@", 1), hub, true)
	},
	"stopped":       func(s *server) { s.lunafold("exited", image, hub, true) },
	"not_connected": func(s *server) { s.lunafold("running", image, hub, true) },
	"ready":         func(s *server) {},
}

// The states that make a note.
var notes = map[string]func(s *server){
	"low_disk":   func(s *server) { s.write("disk_kb", "12582912\n") },
	"low_memory": func(s *server) { s.slash("proc/meminfo", "MemTotal:        2014204 kB\n") },
	"sudo_password": func(s *server) {
		s.stoppedDocker()
		s.write("sudo", "opensesame\n")
	},
	"docker_at_boot": func(s *server) {
		s.env = append(s.env, "LUNAFOLD_AWAKE=gpu_driver") // awake, power has Docker start with the server
		s.write("docker/at_boot", "disabled\n")
	},
}

// working puts the lock of an add on the server whose process, this test, still works.
func (s *server) working() {
	s.t.Helper()
	pid := strconv.Itoa(os.Getpid())
	started := execute(s.t, s.command("-c", `LUNAFOLD_INSTALL_DEFER=1; . "$1"; lf_started "$2"`, "sh", installScript, pid), "")
	if started.code != 0 || strings.TrimSpace(started.stdout) == "" {
		s.t.Fatalf("the start of process %s: %+v", pid, started)
	}
	s.file("home/.lunafold/install.lock/process", pid+" "+started.stdout)
	s.file("home/.lunafold/install.lock/log", "")
	s.file("home/.lunafold/install.log", "step=image\n> 0.1.0: Pulling from hazemdawahi/lunafold-machine\n")
}

// A look answers with every key of the contract, in its order, as short plain text, for each outcome and each note of
// the contract. It needs no terminal and changes nothing on the server, not a byte; no secret of machine.env or of the
// container is in what it says.
func TestAddCheck(t *testing.T) {
	keys := contractTable(t, "6.2", "Key", "Values", "What it says")
	all := map[string]func(s *server){}
	for _, row := range contractTable(t, "6.3", "Outcome", "When", "Line", "Command", "Next") {
		name := inBackticks(row[0])[0]
		all[name] = looks[name]
	}
	for _, row := range contractTable(t, "6.3", "Note", "When", "Line") {
		name := inBackticks(row[0])[0]
		all[name] = notes[name]
	}
	maps.Copy(all, moreLooks)

	eachShell(t, func(t *testing.T, sh addShell) {
		var mu sync.Mutex
		seen := map[string]bool{}
		t.Cleanup(func() {
			for _, row := range keys {
				for _, value := range inBackticks(row[1]) {
					if fact := inBackticks(row[0])[0] + "=" + value; !seen[fact] {
						t.Errorf("no server of this test had %s", fact)
					}
				}
			}
		})
		each(t, all, func(t *testing.T, name string, prepare func(s *server)) {
			if prepare == nil {
				t.Fatal("no server for this")
			}
			s := newServer(t, sh)
			prepare(s)
			before := s.snapshot()
			r := s.check()
			if r.code != 0 || r.stderr != "" {
				t.Fatalf("%+v", r)
			}
			sameServer(t, before, s.snapshot())
			for call := range strings.Lines(s.calls()) {
				if program, _, _ := strings.Cut(strings.TrimSpace(call), " "); slices.Contains(changing, program) {
					t.Errorf("the look called %s", call)
				}
			}
			noSecrets(t, r)

			got, values := facts(t, r.stdout)
			if len(got) != len(keys) {
				t.Fatalf("%d keys, and the contract has %d", len(got), len(keys))
			}
			for i, row := range keys {
				key := inBackticks(row[0])[0]
				if got[i] != key {
					t.Fatalf("the keys are %q; the contract has %s at %d", got, key, i)
				}
				value := values[key]
				mu.Lock()
				seen[key+"="+value] = true
				mu.Unlock()
				if !regexp.MustCompile(`^[A-Za-z0-9 ._()/+:@-]{0,160}$`).MatchString(value) {
					t.Errorf("%s=%q", key, value)
				}
				if allowed := inBackticks(row[1]); len(allowed) > 0 && value != "" && !slices.Contains(allowed, value) {
					t.Errorf("%s=%s, which the contract does not know", key, value)
				}
				form := map[string]string{"number": `^[0-9]*$`, "name": `^[A-Za-z0-9_-]{0,32}$`, "address": `^[A-Za-z0-9._:/-]*$`}[row[1]]
				if !regexp.MustCompile(form).MatchString(value) {
					t.Errorf("%s=%s is no %s", key, value, row[1])
				}
			}
			if key, want, single := strings.Cut(name, "="); single {
				if want, _, _ = strings.Cut(want, ","); values[key] != want {
					t.Errorf("%s=%s", key, values[key])
				}
			} else if notes[name] != nil {
				if !slices.Contains(strings.Fields(values["notes"]), name) {
					t.Errorf("notes=%s", values["notes"])
				}
			} else if values["outcome"] != name {
				t.Errorf("outcome=%s\n%s", values["outcome"], r.stdout)
			}
		})
	})
}

// The outcome is the first row of the contract's table that applies, and the notes are those that apply. This compares
// install.sh with the conditions of that table, once more in Go, for many mixed servers.
func TestAddDecidesByTheTable(t *testing.T) {
	type look map[string]string
	type rule struct {
		name    string
		applies func(l look) bool
	}
	limits := numbers(t)
	limit := func(name string) int { return atoi(t, limits[name]) }
	is := func(l look, key string, one ...string) bool { return slices.Contains(one, l[key]) }
	under := func(l look, key string, limit int) bool {
		n, err := strconv.Atoi(l[key])
		return err == nil && n < limit
	}
	noImage := func(l look) bool { return !is(l, "image", "yes") && !is(l, "container", "older") }
	rows := []rule{
		{"not_linux", func(l look) bool { return !is(l, "os", "linux") }},
		{"wrong_cpu", func(l look) bool { return is(l, "arch", "other") }},
		{"busy", func(l look) bool { return is(l, "busy", "yes") }},
		{"other_hub", func(l look) bool { return !is(l, "hub_there", "", hub) }},
		{"connected", func(l look) bool {
			return is(l, "container", "running") && is(l, "who", "connected") && !is(l, "hub", "no")
		}},
		{"docker_impossible", func(l look) bool { return is(l, "docker", "impossible") }},
		{"docker_snap", func(l look) bool { return is(l, "docker", "snap") }},
		{"docker_rootless", func(l look) bool { return is(l, "docker", "rootless") }},
		{"docker_podman", func(l look) bool { return is(l, "docker", "podman") }},
		{"docker_desktop", func(l look) bool { return is(l, "docker", "desktop") }},
		{"no_root", func(l look) bool {
			return is(l, "docker", "missing", "stopped") && is(l, "root", "no") || is(l, "docker", "refused") && !is(l, "root", "password")
		}},
		{"clock_wrong", func(l look) bool {
			return !(is(l, "hub", "yes") && is(l, "registry", "yes")) && !is(l, "clock_off_s", "") && !under(l, "clock_off_s", limit("serverClockOffMaxS")+1)
		}},
		{"no_hub", func(l look) bool { return is(l, "hub", "no") }},
		{"no_registry", func(l look) bool { return is(l, "registry", "no") && !is(l, "image", "yes") }},
		{"disk_full", func(l look) bool { return under(l, "disk_free_mb", limit("serverDiskMinMb")) && noImage(l) }},
		{"other_user", func(l look) bool { return is(l, "container", "running", "older", "stopped") && is(l, "files", "no") }},
		{"leftover", func(l look) bool {
			return is(l, "volumes", "yes") && is(l, "container", "none") && is(l, "files", "no")
		}},
		{"docker_missing", func(l look) bool { return is(l, "docker", "missing") && is(l, "family", "apt") }},
		{"docker_by_hand", func(l look) bool { return is(l, "docker", "missing") }},
		{"docker_stopped", func(l look) bool { return is(l, "docker", "stopped") }},
		{"docker_password", func(l look) bool { return is(l, "docker", "refused") }},
		{"older", func(l look) bool { return is(l, "container", "older") }},
		{"stopped", func(l look) bool { return is(l, "container", "stopped") }},
		{"not_connected", func(l look) bool { return is(l, "container", "running") || is(l, "files", "yes") }},
		{"ready", func(l look) bool { return true }},
		{"low_disk", func(l look) bool { return under(l, "disk_free_mb", limit("serverDiskLowMb")) && noImage(l) }},
		{"low_memory", func(l look) bool { return under(l, "memory_mb", limit("serverMemoryLowMb")) }},
		{"sudo_password", func(l look) bool { return is(l, "root", "password") && is(l, "docker", "missing", "stopped") }},
		{"docker_at_boot", func(l look) bool { return false }}, // only while power sleeps, and here all is awake
	}
	table := contractTable(t, "6.3", "Outcome", "When", "Line", "Command", "Next")
	outcomes := len(table)
	table = append(table, contractTable(t, "6.3", "Note", "When", "Line")...)
	for i, row := range table {
		if len(rows) != len(table) || rows[i].name != inBackticks(row[0])[0] {
			t.Fatalf("this test has other rows than the contract, or another order, at %s", row[0])
		}
	}

	// Just under a limit, and right at it.
	around := func(name string) []string { return []string{fmt.Sprint(limit(name) - 1), fmt.Sprint(limit(name))} }
	values := map[string][]string{
		"os":           {"linux", "linux", "linux", "linux", "darwin"},
		"arch":         {"amd64", "amd64", "arm64", "arm64", "other"},
		"family":       {"apt", "fedora"},
		"memory_mb":    append(around("serverMemoryLowMb"), ""),
		"disk_free_mb": slices.Concat(around("serverDiskMinMb"), around("serverDiskLowMb"), []string{""}),
		"root":         {"yes", "sudo", "password", "no"},
		"docker":       {"ok", "ok", "sudo", "sudo", "refused", "stopped", "missing", "impossible", "snap", "rootless", "podman", "desktop"},
		"hub":          {"yes", "yes", "no", "unknown"},
		"registry":     {"yes", "yes", "no", "unknown"},
		"clock_off_s":  {"", limits["serverClockOffMaxS"], fmt.Sprint(limit("serverClockOffMaxS") + 1)},
		"image":        {"yes", "no", "unknown"},
		"container":    {"running", "older", "stopped", "none", "unknown"},
		"files":        {"yes", "no"},
		"volumes":      {"yes", "no", "unknown"},
		"hub_there":    {"", "", hub, hub, otherHub},
		"who":          {"", "asks", "connected"},
		"busy":         {"no", "no", "no", "yes"},
	}
	keys := slices.Sorted(maps.Keys(values))
	random := rand.New(rand.NewPCG(1, 2))
	var input, want strings.Builder
	for range 4000 {
		l := look{}
		for _, key := range keys {
			l[key] = values[key][random.IntN(len(values[key]))]
			input.WriteString(l[key] + "|")
		}
		input.WriteString("\n")
		first := slices.IndexFunc(rows, func(r rule) bool { return r.applies(l) })
		want.WriteString(rows[first].name)
		for _, note := range rows[outcomes:] {
			if first > 0 && note.applies(l) {
				want.WriteString(" " + note.name)
			}
		}
		want.WriteString("\n")
	}
	script := "LUNAFOLD_INSTALL_DEFER=1; . \"$1\"; hub=$2; while IFS='|' read -r fact_" + strings.Join(keys, " fact_") +
		` rest; do lf_decide; echo "$fact_outcome${fact_notes:+ $fact_notes}"; done`
	eachShell(t, func(t *testing.T, sh addShell) {
		r := execute(t, newServer(t, sh).command("-c", script, "sh", installScript, hub), input.String())
		got, expected, looks := strings.Split(r.stdout, "\n"), strings.Split(want.String(), "\n"), strings.Split(input.String(), "\n")
		if r.code != 0 || len(got) != len(expected) {
			t.Fatalf("status %d, %d answers: %s", r.code, len(got), r.stderr)
		}
		for i := range expected {
			if got[i] != expected[i] {
				t.Errorf("%s: %s, and the contract has %s", looks[i], got[i], expected[i])
			}
		}
	})
}

// Servers for single values: <key>=<value>, and after a comma what tells two of them apart.
var moreLooks = map[string]func(s *server){
	"arch=arm64": func(s *server) { s.write("machine", "aarch64\n") },
	"arch=other": func(s *server) { s.write("machine", "riscv64\n") },
	"family=amazon": func(s *server) {
		s.other("NAME=\"Amazon Linux\"\nVERSION_ID=\"2023\"\nID=\"amzn\"\nID_LIKE=\"fedora\"\n")
	},
	"family=redhat": func(s *server) {
		s.other("NAME=\"Rocky Linux\"\nVERSION_ID=\"9.6\"\nID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"\n")
	},
	"family=suse": func(s *server) {
		s.other("NAME=\"openSUSE Leap\"\nVERSION_ID=\"16.0\"\nID=\"opensuse-leap\"\nID_LIKE=\"suse opensuse\"\n")
	},
	"family=arch":   func(s *server) { s.other("NAME='Arch Linux'\nID=arch\n") },
	"family=alpine": func(s *server) { s.other("NAME=\"Alpine Linux\"\nVERSION_ID=3.24.2\nID=alpine\n") },
	"family=other":  func(s *server) { s.other("NAME=\"Void\"\nID=\"void\"\n") },
	"system=Debian 13": func(s *server) {
		s.slash("etc/os-release", "NAME=\"Debian GNU/Linux\"\nVERSION_ID=\"13\"\nID=debian\n")
	},
	"hostname=" + strings.Repeat("a", 12) + "-" + strings.Repeat("b", 19): func(s *server) {
		s.write("hostname", strings.Repeat("a", 12)+"é"[:1]+strings.Repeat("b", 40)+".example\n")
	},
	"home_ip=192.168.1.20/24":        func(s *server) { s.atHome("192.168.1.20/24") },
	"home_gateway=9c:3d:cf:01:02:03": func(s *server) { s.atHome("192.168.1.20/24") },
	"home_ip=172.31.255.7/20":        func(s *server) { s.atHome("172.31.255.7/20") },
	"home_ip=,a public one":          func(s *server) { s.atHome("172.32.0.7/20") },
	"home_gateway=,nobody answers": func(s *server) {
		s.atHome("10.0.0.7/8")
		s.slash("proc/net/arp", "192.168.1.1      0x1         0x0         00:00:00:00:00:00     *        enp5s0\n")
	},
	"at_home=yes": func(s *server) {
		s.slash("var/lib/lunafold/lunafold-machine/options", " --no-gpu --at-home\n")
	},
	"at_home=no,other options": func(s *server) { s.slash("var/lib/lunafold/lunafold-machine/options", " --no-gpu\n") },

	"root=yes":          func(s *server) { s.write("uid", "0\n") },
	"root=password":     func(s *server) { s.write("sudo", "opensesame\n") },
	"docker=ok":         func(s *server) { s.write("docker/open", "") },
	"docker=ok,root":    func(s *server) { s.write("uid", "0\n") },
	"docker=refused":    func(s *server) { s.write("sudo", "opensesame\n") },
	"docker=stopped":    func(s *server) { s.stoppedDocker(); s.write("sudo", "opensesame\n") },
	"docker=impossible": func(s *server) { s.stoppedDocker(); s.slash("proc/self/status", "CapBnd:\t00000000a80425fb\n") },
	// A question would start this one, with the containers that its owner stopped.
	"docker=stopped,open to all": func(s *server) { s.stoppedDocker(); s.write("docker/open", "") },
	// The command docker, for a Docker elsewhere.
	"docker=missing": func(s *server) {
		s.stoppedDocker()
		s.without("bin/dockerd", "server/docker/socket")
		s.write("docker/context", "ssh://sam@build.invalid\n")
	},
	"docker=ok,a context for another machine": func(s *server) {
		s.write("docker/open", "")
		s.write("docker/context", "tcp://build.invalid:2376\n")
	},
	"docker=ok,DOCKER_HOST": func(s *server) {
		s.write("docker/open", "")
		s.env = append(s.env, "DOCKER_HOST=ssh://sam@build.invalid")
	},
	"docker=sudo": func(s *server) { s.write("docker/context", "tcp://build.invalid:2376\n") },
	// 71 GB where Docker has its folder, and 7 GB where it keeps the images.
	"disk_free_mb=7168": func(s *server) { s.write("containerd_kb", "7340032\n") },
	"disk_free_mb=7168,no Docker yet": func(s *server) {
		s.noDocker()
		s.write("containerd_kb", "7340032\n")
	},
	"disk_free_mb=72835": func(s *server) {
		s.write("containerd_kb", "7340032\n")
		s.write("docker/info", `/var/lib/docker|Debian GNU/Linux 12 (bookworm)|["name=apparmor"]`+overlay2+"\n")
	},
	"hub=unknown":        func(s *server) { s.without("server/net/https-" + hub) },
	"hub=unknown,404":    func(s *server) { s.write("net/https-"+hub, "404\n") },
	"hub=unknown,nobody": func(s *server) { s.without("bin/curl", "bin/wget") },
	"hub=yes,wget":       func(s *server) { s.without("bin/curl") },
	"hub=no,wget":        func(s *server) { s.without("bin/curl", "server/net/https-"+hub, "server/net/http-"+hub) },
	"registry=unknown":   func(s *server) { s.without("server/net/https-ghcr.io") },
	"registry=yes,wget":  func(s *server) { s.without("bin/curl") },
	"image=yes":          func(s *server) { s.hasImage(image) },
	"image=unknown":      func(s *server) { s.stoppedDocker() },
	"container=running,newer": func(s *server) {
		s.lunafold("running", strings.Replace(image, ":0.1.0@", ":0.12.0@", 1), hub, true)
	},
	"container=older,rc": func(s *server) {
		s.lunafold("running", strings.Replace(image, ":0.1.0@", ":0.1.0-rc.1@", 1), hub, true)
	},
	"container=older,no version":  func(s *server) { s.lunafold("running", "lunafold-machine:test", hub, true) },
	"container=stopped,restarts":  func(s *server) { s.lunafold("restarting", image, hub, true) },
	"version=0.0.9":               looks["older"],
	"volumes=unknown":             func(s *server) { s.noDocker() },
	"hub_there=" + hub:            looks["not_connected"],
	"hub_there=" + otherHub:       func(s *server) { s.lunafold("exited", image, otherHub, false) },
	"who=connecting":              func(s *server) { s.lunafold("running", image, hub, true); s.write("who", "connecting - -\n") },
	"who=waits":                   func(s *server) { s.lunafold("running", image, hub, true); s.write("who", "waits - -\n") },
	"who=asks":                    func(s *server) { s.lunafold("running", image, hub, true); s.write("who", "asks K7QM -\n") },
	"who=refused":                 func(s *server) { s.lunafold("running", image, hub, true); s.write("who", "refused - -\n") },
	"who=expired":                 func(s *server) { s.lunafold("running", image, hub, true); s.write("who", "expired - -\n") },
	"who=,an image from before":   func(s *server) { s.lunafold("running", image, hub, true); s.write("who", "old\n") },
	"device=dev_0a1b2c3d4e5f6071": looks["connected"],
}

func (s *server) other(osRelease string) {
	s.without("bin/apt-get", "bin/dpkg")
	s.slash("etc/os-release", osRelease)
}

// A question that Docker leaves open ends at its limit, and Docker is asked nothing more. busybox's timeout says so with
// another status than GNU's.
func TestAddCheckWithADockerThatHangs(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		for _, status := range []string{"124", "143"} {
			s := newServer(t, sh)
			s.write("hangs", "docker\n")
			s.write("docker/open", "")
			s.write("timeout_status", status+"\n")
			r := s.check()
			_, values := facts(t, r.stdout)
			if r.code != 0 || values["docker"] != "stopped" || values["outcome"] != "docker_stopped" || values["image"] != "unknown" {
				t.Errorf("%s: %+v", status, r)
			}
			if n := strings.Count(s.calls(), "\ntimeout 10 docker "); n != 1 {
				t.Errorf("%s: asked Docker %d times after it left a question open:\n%s", status, n, s.calls())
			}
		}
	})
}

// The order of two versions, as an add has it that finds another one on the server: the newer one stays there. Of two test
// versions the number at the end says it, and of two with other words nobody can tell, so what is there stays.
func TestAddWhichVersionIsNewer(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		for _, v := range []struct {
			there, here string
			stays       bool
		}{
			{"0.2.0-rc.2", "0.2.0-rc.1", true}, {"0.2.0-rc.1", "0.2.0-rc.2", false}, {"0.2.0-rc.10", "0.2.0-rc.9", true}, {"0.2.0-rc.9", "0.2.0-rc.10", false},
			{"0.2.0-rc.1", "0.2.0-rc.1", false}, {"0.2.0", "0.2.0-rc.3", true}, {"0.2.0-rc.3", "0.2.0", false}, {"0.2.0-rc.1", "0.1.3", true}, {"0.1.3", "0.2.0-rc.1", false},
			{"0.10.0", "0.9.9", true}, {"0.2.0-beta", "0.2.0-rc.1", true}, {"0.2.0-beta.2", "0.2.0-rc.1", true}, {"test", "0.2.0", false},
		} {
			ref := func(version string) string { return strings.Replace(image, ":0.1.0@", ":"+version+"@", 1) }
			s := newServer(t, sh)
			other := strings.Replace(ref(v.there), "@sha256:", "@sha256:0", 1)
			s.lunafold("running", other[:len(other)-1], hub, true)
			r := s.run("", "--check", "--router-url", router, "--image", ref(v.here))
			_, values := facts(t, r.stdout)
			if want := map[bool]string{true: "running", false: "older"}[v.stays]; r.code != 0 || values["container"] != want {
				t.Errorf("%s there, %s here: container=%s, want %s\n%s", v.there, v.here, values["container"], want, r.stderr)
			}
		}
	})
}

// A value from the server is data: whatever its name, its system or an earlier Lunafold says, no line, no control
// character and no command comes out of it.
func TestAddCheckCleansWhatAServerSays(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		evil := "$(touch owned) `touch owned`; \x1b[2J\x07 outcome=ready * '\"&|<>"
		s.write("hostname", evil+"\n")
		s.slash("etc/os-release", "NAME=\""+evil+"\"\nVERSION_ID=\""+strings.Repeat("9", 400)+"\"\nID=$(touch owned)\n")
		s.lunafold("running", strings.Replace(image, ":0.1.0@", ":"+evil+"@", 1), hub, true)
		s.file("home/.lunafold/machine.env", "LUNAFOLD_ROUTER_URL=https://"+evil+"\n")
		s.write("who", "connected $(touch) $(touch)\n")
		r := s.check()
		if r.code != 0 || r.stderr != "" {
			t.Fatalf("%+v", r)
		}
		keys, values := facts(t, r.stdout)
		if len(keys) != len(contractTable(t, "6.2", "Key", "Values", "What it says")) || values["outcome"] != "other_hub" {
			t.Errorf("%q", r.stdout)
		}
		for key, value := range values {
			if !regexp.MustCompile(`^[A-Za-z0-9 ._()/+:@-]{0,160}$`).MatchString(value) {
				t.Errorf("%s=%q", key, value)
			}
		}
		if _, err := os.Stat(filepath.Join(s.root, "owned")); err == nil {
			t.Error("a value ran as a command")
		}
	})
}

// A look works for a user without a home and without HOME, and with a home that it cannot write.
func TestAddCheckWithoutAHome(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.env = []string{"HOME="}
		if _, values := facts(t, s.check().stdout); values["outcome"] != "ready" || values["files"] != "no" {
			t.Errorf("without HOME: %v", values)
		}
		s = newServer(t, sh)
		if err := os.Chmod(s.home, 0o500); err != nil {
			t.Fatal(err)
		}
		if _, values := facts(t, s.check().stdout); values["outcome"] != "ready" {
			t.Errorf("a home that is read only: %v", values)
		}
	})
}

// What an outcome says on the console, from the contract: its line, for somebody who pasted one, and its command for this
// server.
func (s *server) words(row []string, reason string) (line, command string) {
	if inBackticks(row[0])[0] == "image_failed" {
		reason = reason[strings.LastIndex(": "+reason, ": "):]
	}
	fill := strings.NewReplacer("{hub}", hub, "{hub_there}", otherHub, "{registry}", "ghcr.io", "{disk}", "7", "{min}", "8",
		"{memory}", "2", "{reason}", reason, "{dir}", s.dir(), "{container}", "lunafold-machine",
		"{volumes}", strings.Join(volumes("lunafold-data"), " "))
	line = strings.NewReplacer("Add the server again", "Paste the same line again", "add the server again", "paste the same line again",
		"add it again", "paste the same line again", "Add the server with ", "Paste the same line as ", ", or with a user", ", or as a user").Replace(fill.Replace(row[2]))
	if len(row) > 3 {
		command = fill.Replace(strings.Trim(row[3], "`"))
	}
	if s.read("server/uid") == "0\n" {
		command = strings.ReplaceAll(command, "sudo ", "")
	} else if _, err := os.Stat(filepath.Join(s.root, "server/docker/open")); err == nil {
		command = strings.ReplaceAll(command, "sudo docker ", "docker ")
	}
	return line, command
}

// folded is what the console shows for a text behind a mark: at most 80 columns, folded at blanks.
func folded(mark, text string) string {
	var out strings.Builder
	row := fmt.Sprintf("%-3s", mark)
	for word := range strings.FieldsSeq(text) {
		if len(row)+1+len(word) > 80 {
			out.WriteString(row + "\n")
			row = "   "
		}
		row += " " + word
	}
	return out.String() + row + "\n"
}

// plain checks what a console shows: ASCII alone, and no line over 80 columns but a command and a word that is longer.
func plain(t *testing.T, console string, commands ...string) {
	t.Helper()
	for line := range strings.Lines(strings.ReplaceAll(console, "\r\n", "\n")) {
		line = strings.TrimSuffix(line, "\n")
		if strings.IndexFunc(line, func(r rune) bool { return r < ' ' || r > '~' }) >= 0 {
			t.Errorf("the console shows %q", line)
		}
		if len(line) > 80 && !slices.Contains(commands, line) && len(strings.Fields(line)) > 1 {
			t.Errorf("a line of %d columns: %s", len(line), line)
		}
	}
}

// An add stops where the contract says so, with the contract's line and its command, before anything has changed: on the
// console in plain ASCII behind an x, for a program as outcome=<word>. The status is 1.
func TestAddStopsAtTheLook(t *testing.T) {
	stops := map[string][]string{}
	for _, row := range contractTable(t, "6.3", "Outcome", "When", "Line", "Command", "Next") {
		if name := inBackticks(row[0])[0]; row[4] == "stop" || name == "docker_by_hand" {
			stops[name] = row
		}
	}
	eachShell(t, func(t *testing.T, sh addShell) {
		each(t, stops, func(t *testing.T, name string, row []string) {
			s := newServer(t, sh)
			looks[name](s)
			before := s.snapshot()
			line, command := s.words(row, "")
			if name == "docker_by_hand" {
				command = "sudo dnf install -y moby-engine && sudo systemctl enable --now docker"
			}
			r := s.line()
			if r.code != 1 || r.stderr != "" {
				t.Errorf("%s: %+v", name, r)
			}
			plain(t, r.stdout, command)
			want := folded("x", line)
			if command != "" {
				want += command + "\n"
			}
			if name == "docker_by_hand" {
				want += "    Then paste the same line again. It works until its hour is over.\n"
			}
			if !strings.HasSuffix(r.stdout, "\n"+want) {
				t.Errorf("%s: the console does not end with\n%s\nbut shows\n%s", name, want, r.stdout)
			}

			r = s.report()
			if r.code != 1 || r.stdout != "step=look\noutcome="+name+"\n" || r.stderr != "" {
				t.Errorf("%s for a program: %+v", name, r)
			}
			sameServer(t, before, s.snapshot())
		})
	})
}

// Where an add goes on, the contract's line stands behind what the server is, in one line on the console.
func TestAddSaysWhatItFound(t *testing.T) {
	found := map[string][]string{}
	for _, row := range contractTable(t, "6.3", "Outcome", "When", "Line", "Command", "Next") {
		if name := inBackticks(row[0])[0]; row[4] != "stop" && name != "docker_by_hand" {
			found[name] = row
		}
	}
	eachShell(t, func(t *testing.T, sh addShell) {
		each(t, found, func(t *testing.T, name string, row []string) {
			s := newServer(t, sh)
			s.write("who", "old\n")
			looks[name](s)
			if name == "busy" {
				s.file("home/.lunafold/install.log", "step=image\noutcome=docker_dead\n")
			}
			line, _ := s.words(row, "")
			want := "    Looking at this server.\n" + folded("ok", addHost+": Ubuntu 24.04, 2 CPUs, 4 GB memory. "+line)
			if r := s.line(); !strings.HasPrefix(r.stdout, want) || r.stderr != "" {
				t.Errorf("%+v, instead of\n%s", r, want)
			}
		})
	})
}

// The command that installs Docker is the contract's for each system that it names.
func TestAddDockerByHand(t *testing.T) {
	t.Parallel()
	for _, row := range contractTable(t, "6.4", "Family", "Names", "Command") {
		ids := inBackticks(row[1])
		if len(ids) == 0 {
			ids = []string{"void"}
		}
		for _, id := range ids {
			t.Run(id, func(t *testing.T) {
				t.Parallel()
				s := newServer(t, addShells(t)[0])
				s.noDocker()
				s.other("NAME=\"Some Linux\"\nVERSION_ID=\"1\"\nID=\"" + id + "\"\n")
				r := s.line()
				if want := "\n" + strings.Trim(row[2], "`") + "\n"; r.code != 1 || !strings.Contains(r.stdout, want) {
					t.Errorf("%+v", r)
				}
				if _, values := facts(t, s.check().stdout); values["family"] != inBackticks(row[0])[0] {
					t.Errorf("family=%s", values["family"])
				}
			})
		}
	}
}

// Without a program that can ask the hub, or with old settings that nobody can read, a look still answers.
func TestAddCheckKnowsItsArguments(t *testing.T) {
	t.Parallel()
	s := newServer(t, addShells(t)[0])
	for _, args := range [][]string{
		{"--check", "--image", image},
		{"--check", "--router-url", router},
		{"--check", "--router-url", "http://" + hub, "--image", image},
	} {
		if r := s.run("", args...); r.code != 1 || r.stdout != "" || !strings.HasPrefix(r.stderr, "install.sh: ") {
			t.Errorf("%q: %+v", args, r)
		}
	}
	// It reads the names of an earlier install, and none of its settings.
	s.lunafold("running", image, hub, true)
	s.file("home/.lunafold/compose.yaml", "name: other-name\n    volumes:\n      - other-data:/data\n")
	if _, values := facts(t, s.check().stdout); values["container"] != "none" || values["volumes"] != "no" || values["files"] != "yes" {
		t.Errorf("%v", values)
	}
	if out := s.read("server.environments"); bytes.Contains([]byte(out), []byte("lfe_")) {
		t.Error("the look read the code of an earlier install")
	}
}
