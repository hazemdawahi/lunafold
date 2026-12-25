package deploytest

import (
	"encoding/json"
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

// The tests of deploy/gpu.sh that need Docker. Each runs a part of this package again in a container, as the test
// program itself, built for Linux: GPU_TEST_INSIDE says which part.

// ubuntuImages are the releases that gpu.sh installs a driver on.
var ubuntuImages = map[string]string{
	"22.04": "ubuntu:22.04@sha256:f8094bc50f643efc04935a4bc01e4050c7e117cfaefc6653c8215aa876f7762f",
	"24.04": "ubuntu:24.04@sha256:b70dd3c4c01054b2d52f59986b17a9b070612a0a8eee1bc8a8dde885bd120e18",
	"26.04": "ubuntu:26.04@sha256:a8417def3fc37c2d8cf513fe69ef871d415a45a27847779fae461c5047710edd",
}

// linuxTests builds this package's tests for the containers of the local Docker.
func linuxTests(t *testing.T) string {
	t.Helper()
	arch, err := exec.Command("docker", "version", "--format", "{{.Server.Arch}}").Output()
	if err != nil {
		t.Fatalf("docker version: %v", err)
	}
	dir := t.TempDir()
	build := exec.Command("go", "test", "-c", "-o", filepath.Join(dir, "deploy.test"), ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+strings.TrimSpace(string(arch)))
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the tests for Linux: %v\n%s", err, out)
	}
	return dir
}

// inside runs the tests of a part in a new container, from a copy: a Mac's shared folders are slow.
func inside(t *testing.T, tests, image, part, pattern string, options ...string) {
	t.Helper()
	name := fmt.Sprintf("%sgpu-%d-%d", namePrefix(), os.Getpid(), dashRuns.Add(1))
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", name).Run() })
	argv := append([]string{"run", "--rm", "--name", name, "-v", deployDir + ":/from/deploy:ro", "-v", contracts + ":/from/contracts:ro",
		"-v", tests + ":/from/tests:ro", "-e", "GPU_TEST_INSIDE=" + part}, options...)
	argv = append(argv, image, "sh", "-c", `cp -r /from /repo && cd /repo/deploy/test && exec /repo/tests/deploy.test "$@"`, "sh",
		"-test.run", pattern, "-test.parallel", "4", "-test.timeout", "30m")
	if testing.Verbose() {
		argv = append(argv, "-test.v")
	}
	out, err := exec.Command("docker", argv...).CombinedOutput()
	if err != nil || strings.Contains(string(out), "no tests to run") {
		t.Errorf("%v\n%s", err, out)
	} else {
		t.Logf("%s", out)
	}
}

// Every test of gpu_test.go on the three releases, with their own dash, bash, sed, awk, sort, flock and base64.
func TestGPUOnUbuntu(t *testing.T) {
	if os.Getenv("DEPLOY_TEST_SHELL_IMAGE") == "" || os.Getenv("GPU_TEST_INSIDE") != "" {
		t.Skip("DEPLOY_TEST_SHELL_IMAGE is not set")
	}
	t.Parallel()
	tests := linuxTests(t)
	for release, image := range ubuntuImages {
		t.Run(release, func(t *testing.T) {
			t.Parallel()
			inside(t, tests, image, release, "^TestGPU")
		})
	}
}

// With DEPLOY_TEST_GPU_ARCHIVE=1: gpu.sh plans the driver and the toolkit with each release's real apt, from the package
// lists that Ubuntu and NVIDIA publish today. The servers have the packages of Ubuntu's cloud kernels, up to date, twenty
// updates behind and those of the release's first day, on amd64 and arm64. apt only simulates, so nothing is installed.
// It proves that the names and the key in gpu.sh still hold; the archives change daily, so it is not a part of make test.
func TestGPUArchive(t *testing.T) {
	if os.Getenv("DEPLOY_TEST_GPU_ARCHIVE") == "" {
		t.Skip("DEPLOY_TEST_GPU_ARCHIVE is not set")
	}
	tests := linuxTests(t)
	for release, image := range ubuntuImages {
		t.Run(release, func(t *testing.T) {
			t.Parallel()
			inside(t, tests, image, "archive", "^TestGPUInTheArchive$", "-e", "GPU_TEST_RELEASE="+release)
		})
	}
}

func TestGPUInTheArchive(t *testing.T) {
	if os.Getenv("GPU_TEST_INSIDE") != "archive" {
		t.Skip("it runs in the containers of TestGPUArchive")
	}
	release := os.Getenv("GPU_TEST_RELEASE")
	run := func(conf, name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Env = append(os.Environ(), "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive", "APT_CONFIG="+conf)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	run("", "apt-get", "update")
	run("", "apt-get", "install", "-y", "--no-install-recommends", "ca-certificates") // for NVIDIA's https
	codename := map[string]string{"22.04": "jammy", "24.04": "noble", "26.04": "resolute"}[release]
	for _, arch := range []string{"amd64", "arm64"} {
		// The lists of this processor, whatever the container's own is.
		mirror := "http://archive.ubuntu.com/ubuntu"
		if arch == "arm64" && release != "26.04" {
			mirror = "http://ports.ubuntu.com/ubuntu-ports"
		}
		// lists reads the lists of some pockets. It gives apt's settings for a server whose packages stand in a status file.
		lists := func(pockets ...string) func(status, parts string) string {
			dir := t.TempDir()
			sources := ""
			for _, pocket := range pockets {
				sources += fmt.Sprintf("deb [arch=%s] %s %s%s main restricted universe\n", arch, mirror, codename, pocket)
			}
			must(os.WriteFile(filepath.Join(dir, "sources.list"), []byte(sources), 0o644))
			must(os.MkdirAll(filepath.Join(dir, "lists", "partial"), 0o755))
			return func(status, parts string) string {
				f := status + ".conf"
				must(os.WriteFile(f, []byte(fmt.Sprintf("APT::Architecture \"%s\";\nAPT::Architectures { \"%s\"; };\nDir::Etc::sourcelist \"%s/sources.list\";\n"+
					"Dir::Etc::sourceparts \"%s\";\nDir::State::lists \"%s/lists\";\nDir::State::status \"%s\";\n", arch, arch, dir, parts, dir, status)), 0o644))
				return f
			}
		}
		empty := func(name string, conf func(status, parts string) string) string {
			none := filepath.Join(t.TempDir(), name)
			must(os.WriteFile(none, nil, 0o644))
			run(conf(none, "-"), "apt-get", "update")
			return none + ".conf"
		}
		conf := lists("", "-updates", "-security")
		today, firstDay := empty("today", conf), empty("first-day", lists(""))

		flavours := []string{"virtual", "aws", "azure", "gcp", "oracle"}
		if release != "26.04" { // the newer kernels of the release, which its installer offers
			flavours = append(flavours, "generic-hwe-"+release)
		}
		for _, flavour := range flavours {
			// The packages of a server with this kernel are those that apt would install on an empty one.
			server := func(empty string) (kernel, stanzas string) {
				var names []string
				for line := range strings.Lines(run(empty, "apt-get", "-s", "install", "--no-install-recommends", "linux-"+flavour)) {
					if name, _ := planned(line); strings.HasPrefix(line, "Inst ") {
						names = append(names, name)
						if m := kernelImage.FindStringSubmatch(name); m != nil {
							kernel = m[1]
						}
					}
				}
				return kernel, run(empty, "apt-cache", append([]string{"show", "--no-all-versions"}, names...)...)
			}
			type state struct {
				name, device, empty string
				behind              int
			}
			states := []state{{"up to date", l4.Device, today, 0}, {"behind", l4.Device, today, 20}, {"the first kernel", l4.Device, firstDay, 0}}
			if flavour == "virtual" {
				states = append(states, state{"a card of the second branch", "2c3a", today, 0})
			}
			for _, state := range states {
				t.Run(strings.Join([]string{arch, flavour, state.name}, "/"), func(t *testing.T) {
					kernel, stanzas := server(state.empty)
					series := kernel[:strings.LastIndex(kernel, "-")] // 6.8.0-155
					older := fmt.Sprintf("%s-%d", series[:strings.LastIndex(series, "-")], abi(kernel)-state.behind)
					was := strings.NewReplacer(series, older, strings.ReplaceAll(series, "-", "."), strings.ReplaceAll(older, "-", ".")).Replace(stanzas)
					s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) {
						s.OS, s.Arch = osRelease("ubuntu", release), arch
						s.Cards[3].Device = state.device
						s.onlyKernel(strings.Replace(kernel, series, older, 1))
						s.Packages = map[string]pkg{}
						for _, stanza := range strings.Split(was, "\n\n") {
							p := pkg{Status: "installed"}
							name := ""
							for line := range strings.Lines(stanza) {
								key, value, _ := strings.Cut(strings.TrimSpace(line), ": ")
								switch key {
								case "Package":
									name = value
								case "Version":
									p.Version = value
								case "Depends":
									p.Depends = value
								}
							}
							s.Packages[name] = p
						}
						status := s.file("status")
						must(os.WriteFile(status, []byte(strings.ReplaceAll("\n"+was, "\nPackage: ", "\nStatus: install ok installed\nPackage: ")), 0o644))
						s.RealApt = conf(status, s.root("etc/apt/sources.list.d"))
					})
					must(os.MkdirAll(s.root("etc/apt/sources.list.d"), 0o755))
					got := s.gpu(t, "sh", false, setupArgs(s)...)
					if got["gpu_state"] != "ready" && (state.empty == today && state.behind == 0 || got["gpu_state"] != "restart") {
						log, _ := os.ReadFile(s.root("var/lib/lunafold/gpu/setup.log"))
						t.Errorf("%s\n%s\n%s", got["gpu_line"], strings.Join(s.Did, "\n"), log)
					}
					t.Logf("Linux %s: %s, next %s\n%s", s.Kernel, got["gpu_state"], got["gpu_kernel"], strings.Join(s.Did, "\n"))
				})
			}
		}
	}
}

// A real Docker: the server in a box of the own-server test (machine/test/serverbox) has Ubuntu's Docker 29 with a daemon
// of its own. The card, its driver and NVIDIA's packages are stand-ins; the rest is real: the CDI device, Docker's
// settings, their check and the reload, the small run in the machine image, and Compose.
func TestGPURealDocker(t *testing.T) {
	image := os.Getenv("DEPLOY_TEST_SHELL_IMAGE")
	if image == "" || os.Getenv("GPU_TEST_INSIDE") != "" {
		t.Skip("DEPLOY_TEST_SHELL_IMAGE is not set")
	}
	t.Parallel()
	run := func(cmd *exec.Cmd) {
		t.Helper()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", cmd.Args, err, out)
		}
	}
	tests := linuxTests(t)
	gpuStubs(t, tests)
	box := namePrefix() + "serverbox:docker" // as machine/test/imagetest names it
	run(exec.Command("docker", "buildx", "build", "--quiet", "--target", "docker", "-t", box, filepath.Join(deployDir, "..", "machine", "test", "serverbox")))
	name := fmt.Sprintf("%sgpu-box-%d", namePrefix(), os.Getpid())
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", name).Run() })
	run(exec.Command("docker", "run", "-d", "--privileged", "--name", name, "-e", "SERVERBOX_AUTHORIZED_KEY=ssh-ed25519 nobody",
		"-e", "GPU_TEST_INSIDE=box", "-e", "GPU_TEST_IMAGE="+image, "-w", "/repo/deploy/test",
		"-v", deployDir+":/repo/deploy:ro", "-v", contracts+":/repo/contracts:ro", "-v", tests+":/tests:ro", box))
	// The box says this when its control groups are made. A docker exec that joins them before that ends the box.
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		said, err := exec.Command("docker", "logs", name).CombinedOutput()
		if strings.Contains(string(said), "Server listening") {
			break
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("the box does not start: %v\n%s", err, said)
		}
	}
	run(exec.Command("docker", "exec", name, "timeout", "120", "sh", "-c", "until docker info; do sleep 1; done > /dev/null 2>&1"))
	run(exec.Command("sh", "-c", `docker save "$1" | docker exec -i "$2" docker load`, "sh", image, name))
	out, err := exec.Command("docker", "exec", name, "/tests/deploy.test", "-test.run", "^TestGPUInTheBox$", "-test.v").CombinedOutput()
	if err != nil || strings.Contains(string(out), "no tests to run") {
		t.Errorf("%v\n%s", err, out)
	}
}

// boxServer is the box as a server whose driver works and that has no toolkit yet.
func boxServer(t *testing.T) *gpuServer {
	t.Helper()
	gpu := l4
	gpu.Driver = "nvidia"
	s := &gpuServer{dir: t.TempDir(), script: gpuScript, Box: true, Data: filepath.Join(deployDir, "test", "testdata", "gpu", "apt"), Numbers: gpuNumbers(t),
		Arch: "amd64", Kernel: "6.8.0-155-generic", Cards: []card{gpu}, Loaded: []string{"nvidia"}, Library: "580.196.07", Module: "580.196.07",
		Packages: map[string]pkg{"nvidia-utils-580-server": {Status: "installed"}}, Broken: map[string]string{}}
	for _, d := range []string{"bin", "tmp"} {
		must(os.MkdirAll(s.file(d), 0o755))
	}
	for name := range gpuPrograms {
		if name != "nvidia-ctk" && !slices.Contains(boxTools, name) {
			must(os.Symlink(self(), s.file("bin/"+name)))
		}
	}
	for _, name := range append(slices.Clone(basicTools), boxTools...) {
		tool, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		must(os.Symlink(tool, s.file("bin/"+name)))
	}
	s.save()
	return s
}

// boxTools are the programs that are real in the box: those with a stand-in elsewhere, and what dockerd looks for.
var boxTools = []string{"docker", "dockerd", "docker-proxy", "timeout", "flock", "sleep"}

func signalDocker(signal syscall.Signal) {
	b, err := os.ReadFile("/var/run/docker.pid")
	must(err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	must(err)
	must(syscall.Kill(pid, signal))
}

// cudaInContainer is where the machine image looks for a library.
func cudaInContainer() string {
	return "/usr/lib/" + map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH] + "-linux-gnu/libcuda.so.1"
}

// cdiFile is what NVIDIA's toolkit writes for Docker, cut down to one device file and one library.
func cdiFile() string {
	return `cdiVersion: "0.5.0"
kind: nvidia.com/gpu
devices:
  - name: all
    containerEdits:
      deviceNodes:
        - path: /dev/nvidia0
containerEdits:
  mounts:
    - hostPath: /tests/libcuda.so.1
      containerPath: ` + cudaInContainer() + `
      options: [ro, nosuid, nodev, rbind, rprivate]
`
}

// gpuRuntime stands in for NVIDIA's own runtime: it gives the container the same things, where the two variables ask
// for them, and leaves the rest to runc.
func gpuRuntime() {
	bundle := ""
	for i, a := range os.Args {
		if a == "--bundle" {
			bundle = os.Args[i+1]
		}
	}
	if slices.Contains(os.Args, "create") {
		file := filepath.Join(bundle, "config.json")
		b, err := os.ReadFile(file)
		must(err)
		var spec map[string]any
		must(json.Unmarshal(b, &spec))
		if strings.Contains(string(b), `"NVIDIA_VISIBLE_DEVICES=all"`) && strings.Contains(string(b), `"NVIDIA_DRIVER_CAPABILITIES=compute,utility,video,graphics"`) {
			spec["mounts"] = append(spec["mounts"].([]any), map[string]any{"destination": cudaInContainer(), "source": "/tests/libcuda.so.1", "type": "bind",
				"options": []string{"ro", "nosuid", "nodev", "rbind", "rprivate"}})
			linux := spec["linux"].(map[string]any)
			devices, _ := linux["devices"].([]any)
			linux["devices"] = append(devices, map[string]any{"path": "/dev/nvidia0", "type": "c", "major": 1, "minor": 3, "fileMode": 0o600, "uid": 0, "gid": 0})
			b, err = json.Marshal(spec)
			must(err)
			must(os.WriteFile(file, b, 0o600))
		}
	}
	must(syscall.Exec("/usr/bin/runc", append([]string{"runc"}, os.Args[1:]...), os.Environ()))
}

func TestGPUInTheBox(t *testing.T) {
	if os.Getenv("GPU_TEST_INSIDE") != "box" {
		t.Skip("it runs in the box of TestGPURealDocker")
	}
	const settings = "/etc/docker/daemon.json"
	image := os.Getenv("GPU_TEST_IMAGE")
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	read := func() string {
		b, err := os.ReadFile(settings)
		must(err)
		return string(b)
	}
	other := func() string {
		return run("docker", "inspect", "--format", "{{.State.Pid}} {{.State.StartedAt}}", "other")
	}
	// Compose starts a service with the form of the contract, and the small run passes in it (machine.md §7.5).
	compose := func(t *testing.T, form string) {
		t.Helper()
		if !strings.Contains(contractFile(t, "machine.md"), "`"+strings.SplitN(form, "\n", 2)[0]+"`") {
			t.Fatalf("machine.md §7.5 does not have the Compose form %s", form)
		}
		file := filepath.Join(t.TempDir(), "compose.yaml")
		must(os.WriteFile(file, []byte("services:\n  gpu:\n    image: "+image+"\n    network_mode: none\n    volumes: [\""+gpuCheck+":/gpu-check.py:ro\"]\n"+
			"    entrypoint: [\"/usr/bin/python3\", \"-I\", \"/gpu-check.py\", \"nvidia\"]\n    "+strings.ReplaceAll(form, "\n", "\n    ")+"\n"), 0o644))
		if out := run("docker", "compose", "-p", "gpu", "-f", file, "run", "--rm", "gpu"); !strings.Contains(out, "check=ok") {
			t.Errorf("Compose's service: %s", out)
		}
	}
	noneLeft := func(t *testing.T) {
		t.Helper()
		if names := run("docker", "ps", "-a", "--format", "{{.Names}}"); names != "other" {
			t.Errorf("containers are left: %s", names)
		}
	}
	run("mknod", "-m", "0600", "/dev/nvidia0", "c", "1", "3") // only root may open it, as an AMD card's files on Ubuntu
	run("docker", "run", "-d", "--restart", "always", "--network", "none", "--name", "other", "--entrypoint", "sleep", image, "infinity")

	t.Run("a new Docker takes the CDI device at once", func(t *testing.T) {
		before, file := other(), read()
		s := boxServer(t)
		readyL4.check(t, s.gpu(t, "sh", false, "setup", "--image", image, "--check", gpuCheck))
		s.checkDid(t, steps(adds, []string{"write the CDI file"}))
		if after := other(); after != before || read() != file {
			t.Errorf("the other container was %s and is %s; daemon.json was %s and is %s", before, after, file, read())
		}
		noneLeft(t)
		compose(t, `devices: ["nvidia.com/gpu=all"]`)
	})

	t.Run("a run that hangs or fails leaves no container", func(t *testing.T) {
		for text, detail := range map[string]string{
			"import time; time.sleep(3600)":                              "it did not end within 5 seconds",
			"print('check=failed\\ndetail=no GPU'); raise SystemExit(1)": "no GPU",
			"raise MemoryError('nothing left')":                          "MemoryError: nothing left",
		} {
			check := filepath.Join(t.TempDir(), "check.py")
			must(os.WriteFile(check, []byte(text), 0o644))
			script := gpuScript
			if strings.Contains(text, "sleep") {
				script = quicker(t, "gpuCheckTimeoutS=5")
			}
			cmd := boxServer(t).command("sh", script, "setup", "--image", image, "--check", check)
			out, err := cmd.Output()
			if err != nil || !strings.Contains(string(out), "\ngpu_reason=check_failed\n") || !strings.Contains(string(out), "\ngpu_detail="+detail+"\n") {
				t.Errorf("%s: %v\n%s", text, err, out)
			}
			noneLeft(t)
		}
	})

	// restart starts the box's Docker again, with other settings and options.
	restart := func(file string, options ...string) {
		t.Helper()
		signalDocker(syscall.SIGTERM)
		run("sh", "-c", "while [ -e /var/run/docker.pid ]; do sleep 0.2; done")
		must(os.WriteFile(settings, []byte(file), 0o644))
		must(os.Chmod(settings, 0o600))
		daemon := exec.Command("dockerd", options...)
		daemon.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		must(daemon.Start())
		run("sh", "-c", "until docker info; do sleep 1; done > /dev/null 2>&1")
	}
	noCDI := strings.Replace(read(), "{", "{\"features\": {\"cdi\": false}, ", 1)

	t.Run("a Docker without CDI takes the runtime with a reload", func(t *testing.T) {
		file := noCDI
		for _, f := range []string{"/etc/apt/sources.list.d/nvidia-container-toolkit.list", "/usr/share/keyrings/nvidia-container-toolkit-keyring.gpg"} {
			must(os.Remove(f))
		}
		restart(file)
		before := other()
		s := boxServer(t)
		s.script = quicker(t, "gpuDockerWaitS=20") // so long it waits for a CDI device that does not come
		outcome{state: "ready", mode: "nvidia-runtime"}.check(t, s.gpu(t, "sh", false, "setup", "--image", image, "--check", gpuCheck))
		s.checkDid(t, steps(adds, []string{"write the CDI file", "configure the runtime", "reload docker"}))
		if after := other(); after != before {
			t.Errorf("the other container was %s and is %s", before, after)
		}
		if now := read(); !strings.Contains(now, `"dns"`) || !s.configured() || mode(t, settings) != 0o600 {
			t.Errorf("daemon.json: %v %s", mode(t, settings), now)
		}
		if kept, err := os.ReadFile("/var/lib/lunafold/gpu/daemon.json.before"); string(kept) != file {
			t.Errorf("the copy of daemon.json: %v %s", err, kept)
		}
		noneLeft(t)
		compose(t, "runtime: nvidia\nenvironment: {NVIDIA_VISIBLE_DEVICES: all, NVIDIA_DRIVER_CAPABILITIES: \"compute,utility,video,graphics\"}")
	})

	// Somebody put "hosts" into the settings of a Docker that got -H from its unit, and has not restarted it: its next
	// start will fail. gpu.sh says so, changes nothing and does not make that start happen.
	t.Run("settings that contradict the options of dockerd", func(t *testing.T) {
		restart(noCDI, "-H", "unix:///var/run/docker.sock")
		before := other()
		file := strings.Replace(noCDI, "{", "{\"hosts\": [\"unix:///var/run/docker.sock\"], ", 1)
		must(os.WriteFile(settings, []byte(file), 0o600))
		s := boxServer(t)
		s.script = quicker(t, "gpuDockerWaitS=5")
		outcome{state: "unavailable", reason: "docker_failed", detail: "the following directives are specified both as a flag and in the configuration file: hosts…"}.
			check(t, s.gpu(t, "sh", false, "setup", "--image", image, "--check", gpuCheck))
		if after := other(); after != before || read() != file {
			t.Errorf("the other container was %s and is %s; daemon.json is %s", before, after, read())
		}
		noneLeft(t)
	})
}
