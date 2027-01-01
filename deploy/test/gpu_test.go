package deploytest

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The tests of deploy/gpu.sh (contracts/machine.md §7) on the stand-in servers of gpu_host_test.go. Where Docker may be
// used (DEPLOY_TEST_SHELL_IMAGE), TestGPUOnUbuntu runs them inside Ubuntu 22.04, 24.04 and 26.04; else they run here.

var (
	gpuScript = filepath.Join(deployDir, "gpu.sh")
	gpuCheck  = filepath.Join(deployDir, "gpu-check.py")
	contracts = filepath.Join(deployDir, "..", "contracts")
)

// gpuKeys are the keys of gpu.sh's answer in their order (machine.md §7.1).
var gpuKeys = strings.Fields(`gpu_state gpu_reason gpu_maker gpu_card gpu_count gpu_memory_mb gpu_driver gpu_cuda gpu_needs
	gpu_mode gpu_kernel gpu_restart gpu_seen gpu_detail gpu_line`)

// outcome is what gpu.sh decided. A detail that ends with "…" is only a part of the words. What gpu.sh says about the
// card itself is checked in every run (gpuServer.facts).
type outcome struct {
	state, reason, needs, mode, kernel, restart, seen, detail string
	busy                                                      bool
}

func contractFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(contracts, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// gpuNumbers are the numbers of the scope gpu in config.md §9.
func gpuNumbers(t *testing.T) map[string]string {
	t.Helper()
	numbers := map[string]string{}
	for _, m := range regexp.MustCompile("(?m)^\\| gpu \\| `(gpu\\w+)` \\| ([^|]+) \\|").FindAllStringSubmatch(contractFile(t, "config.md"), -1) {
		numbers[m[1]] = strings.NewReplacer("[", "", "]", "", ",", "").Replace(strings.TrimSpace(m[2]))
	}
	if len(numbers) != 22 {
		t.Fatalf("config.md §9 has %d numbers of the scope gpu, want 22", len(numbers))
	}
	return numbers
}

// gpuLines are the two tables of machine.md §7.2: a state with what stands beside it, or a reason, and its line.
func gpuLines(t *testing.T) (states, reasons map[string]string) {
	t.Helper()
	_, text, _ := strings.Cut(contractFile(t, "machine.md"), "### 7.2 Outcomes")
	text, _, _ = strings.Cut(text, "\n### ")
	first, second, ok := strings.Cut(text, "| Reason | Line |")
	if !ok {
		t.Fatal("machine.md §7.2 has no table of reasons")
	}
	rows := func(table string) map[string]string {
		lines := map[string]string{}
		for _, m := range regexp.MustCompile("(?m)^\\| (`.*?) \\| (.*) \\|$").FindAllStringSubmatch(table, -1) {
			lines[strings.ReplaceAll(m[1], "`", "")] = m[2]
		}
		return lines
	}
	states, reasons = rows(first), rows(second)
	delete(states, "unavailable")
	if len(states) != 7 || len(reasons) != 22 {
		t.Fatalf("machine.md §7.2 has %d states and %d reasons, want 7 and 22", len(states), len(reasons))
	}
	return states, reasons
}

// gpuLine is the contract's line for an answer.
func gpuLine(t *testing.T, name string, got map[string]string, busy bool) string {
	t.Helper()
	states, reasons := gpuLines(t)
	line := reasons[got["gpu_reason"]]
	if got["gpu_state"] != "unavailable" {
		key := got["gpu_state"]
		switch {
		case key == "found" && strings.Contains(got["gpu_needs"], "driver"):
			key += ", needs driver"
		case key == "found" && got["gpu_needs"] != "":
			key += ", needs " + got["gpu_needs"]
		case key == "found":
			key += ", needs nothing"
		case key == "restart":
			key += ", " + got["gpu_restart"]
		}
		line = states[key]
	}
	if line == "" {
		t.Errorf("machine.md §7.2 has no line for %v", got)
	}
	for part, applies := range map[string]bool{
		"[ and NVIDIA's Container Toolkit]":               strings.Contains(got["gpu_needs"], "toolkit"),
		"[, driver {driver}, runs CUDA {cuda} and older]": got["gpu_maker"] == "nvidia",
		"[ Other programs use it now.]":                   busy,
	} {
		words := ""
		if applies {
			words = strings.Trim(part, "[]")
		}
		line = strings.Replace(line, part, words, 1)
	}
	card, memory := got["gpu_card"], ""
	if mb, err := strconv.Atoi(got["gpu_memory_mb"]); err == nil {
		memory = fmt.Sprintf("%d GB", (mb+1023)/1024)
	} else {
		line = strings.Replace(line, ", {memory}", "", 1)
	}
	if n := got["gpu_count"]; n != "" && n != "1" {
		card, memory = n+" x "+card, memory+" each"
	}
	return strings.NewReplacer("{name}", name, "{card}", card, "{memory}", memory, "{driver}", got["gpu_driver"], "{cuda}", got["gpu_cuda"],
		"{kernel}", got["gpu_kernel"], "{seen}", got["gpu_seen"], "{detail}", got["gpu_detail"]).Replace(line)
}

// gpuShells are the shells that gpu.sh is tried with: the sh of this computer, and in one of the containers, where that is
// dash, also bash, which is the sh of Red Hat's systems.
func gpuShells(t *testing.T) []string {
	t.Helper()
	if os.Getenv("GPU_TEST_INSIDE") == "26.04" {
		return []string{"sh", "bash"}
	}
	return []string{"sh"}
}

// command is gpu.sh on this server, in a session of its own, as over SSH without a terminal.
func (s *gpuServer) command(shell, script string, args ...string) *exec.Cmd {
	shell, err := exec.LookPath(shell)
	must(err)
	cmd := exec.Command(shell, append([]string{script}, args...)...)
	cmd.Args[0] = "sh" // so bash does what POSIX says
	cmd.Env = []string{"PATH=" + s.file("bin"), "HOME=" + s.file("home"), "TMPDIR=" + s.file("tmp"), "LANG=tr_TR.UTF-8", "GPU_TEST_SERVER=" + s.dir}
	if !s.asleep {
		cmd.Env = append(cmd.Env, hooksOn, allAwake)
	}
	if !s.Box {
		cmd.Env = append(cmd.Env, "LUNAFOLD_TEST_ROOT="+s.file("root"))
	}
	cmd.Dir = s.dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

// read gives the stand-ins' memory to the test.
func (s *gpuServer) read() {
	s.load()
	s.unlock()
}

func (s *gpuServer) change(edit func(*gpuServer)) {
	s.load()
	edit(s)
	s.save()
}

// gpu runs gpu.sh and checks what holds for every outcome: the keys, the line, the facts, and what no run may do.
func (s *gpuServer) gpu(t *testing.T, shell string, busy bool, args ...string) map[string]string {
	t.Helper()
	cmd := s.command(shell, s.script, args...)
	must(os.WriteFile(s.file("stdin"), []byte("not for gpu.sh\n"), 0o644))
	in, err := os.Open(s.file("stdin"))
	must(err)
	defer in.Close()
	var out, errOut bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, &out, &errOut
	err = cmd.Run()
	s.read()
	if err != nil {
		t.Fatalf("gpu.sh %v: %v\n%s\n%s", args, err, out.String(), errOut.String())
	}
	if args[0] == "setup" && s.Interrupted {
		t.Error("apt still refuses every job on this server")
	}
	return s.answer(t, out.String(), errOut.String(), busy)
}

var (
	cleanValue = regexp.MustCompile(`^[A-Za-z0-9 ._()/+:,-]*$`)
	shellError = regexp.MustCompile(`(?i)not found|syntax error|unbound|not set|bad |no such file|cannot|can't|denied|illegal|usage:`)
)

func (s *gpuServer) answer(t *testing.T, out, errOut string, busy bool) map[string]string {
	t.Helper()
	got, order := map[string]string{}, []string{}
	for line := range strings.Lines(out) {
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		if !ok {
			t.Errorf("a line without a key on stdout: %q", line)
		}
		got[key] = value
		order = append(order, key)
	}
	if !slices.Equal(order, gpuKeys) {
		t.Errorf("the keys are %v, want %v", order, gpuKeys)
	}
	max, _ := strconv.Atoi(s.Numbers["gpuTextMaxChars"])
	for _, key := range gpuKeys[:len(gpuKeys)-1] {
		if !cleanValue.MatchString(got[key]) || key != "gpu_seen" && len(got[key]) > max {
			t.Errorf("%s is not clean: %q", key, got[key])
		}
	}
	name := "build-box"
	if want := gpuLine(t, name, got, busy); got["gpu_line"] != want {
		t.Errorf("the line is\n%s\nwant\n%s", got["gpu_line"], want)
	}
	if shellError.MatchString(errOut) {
		t.Errorf("stderr: %s", errOut)
	}
	for _, p := range s.Problems {
		t.Error(p)
	}
	if left, err := os.ReadDir(s.file("tmp")); err != nil || len(left) > 0 {
		t.Errorf("temporary files are left: %v %v", left, err)
	}
	if got["gpu_state"] != "found" && slices.Contains(s.Docker.Running, "lunafold-gpu-check") {
		t.Error("the container of the small run is left")
	}
	s.facts(t, got)
	return got
}

// facts checks what gpu.sh says about the card against the server itself.
func (s *gpuServer) facts(t *testing.T, got map[string]string) {
	t.Helper()
	cards := map[string][]card{}
	for _, c := range s.Cards {
		if c.gpu() {
			cards[c.Vendor] = append(cards[c.Vendor], c)
		}
	}
	want := map[string]string{"gpu_maker": "", "gpu_count": "", "gpu_memory_mb": "", "gpu_driver": "", "gpu_cuda": ""}
	if all := cards["10de"]; len(all) > 0 { // with both makers, NVIDIA's counts
		want["gpu_maker"], want["gpu_count"] = "nvidia", strconv.Itoa(len(all))
		if _, err := os.Lstat(s.file("bin/nvidia-smi")); err == nil && all[0].Driver == "nvidia" && s.SMI == "" && s.Module == s.Library {
			want["gpu_memory_mb"], want["gpu_driver"] = strconv.Itoa(all[0].MiB), s.Library
			if all[0].Shared && got["gpu_state"] != "ready" { // the small run asks the card itself
				want["gpu_memory_mb"] = ""
			}
			if cleanValue.MatchString(all[0].Name) {
				want["gpu_card"] = all[0].Name
			}
		}
		if got["gpu_state"] == "ready" {
			want["gpu_cuda"] = "13"
		}
	} else if all := cards["1002"]; len(all) > 0 {
		want["gpu_maker"], want["gpu_count"] = "amd", strconv.Itoa(len(all))
		if !strings.HasPrefix(got["gpu_reason"], "amd_") && got["gpu_reason"] != "in_container" && all[0].MiB > 0 { // the driver knows it
			want["gpu_memory_mb"] = strconv.Itoa(all[0].MiB)
		}
	} else {
		want["gpu_card"] = ""
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s=%q, want %q", key, got[key], value)
		}
	}
}

func (o outcome) check(t *testing.T, got map[string]string) {
	t.Helper()
	for key, want := range map[string]string{"gpu_state": o.state, "gpu_reason": o.reason, "gpu_needs": o.needs, "gpu_mode": o.mode,
		"gpu_kernel": o.kernel, "gpu_restart": o.restart, "gpu_seen": o.seen, "gpu_detail": o.detail} {
		start, open := strings.CutSuffix(want, "…")
		if got[key] != want && !(open && strings.Contains(got[key], start) && got[key] != "") {
			t.Errorf("%s=%q, want %q", key, got[key], want)
		}
	}
}

// checkDid compares what the stand-ins changed with a list, where @NAME stands for the set of packages of a plan.
func (s *gpuServer) checkDid(t *testing.T, want []string) {
	t.Helper()
	sets := map[string]string{}
	b, err := os.ReadFile(filepath.Join(s.Data, "index.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(b)) {
		row := strings.Split(strings.TrimSpace(line), "\t")
		for _, what := range []string{"install ", "download "} {
			sets[what+"@"+row[0]] = what + strings.Join(slices.Sorted(slices.Values(strings.Fields(row[2]))), " ")
		}
	}
	var full []string
	for _, w := range want {
		if set, ok := sets[w]; ok {
			w = set
		} else if strings.Contains(w, "@") {
			t.Fatalf("no plan %s", w)
		}
		full = append(full, w)
	}
	if !slices.Equal(s.Did, full) {
		t.Errorf("it changed:\n\t%s\nwant:\n\t%s", strings.Join(s.Did, "\n\t"), strings.Join(full, "\n\t"))
	}
}

func setupArgs(s *gpuServer) []string {
	return []string{"setup", "--image", gpuImage, "--check", s.file("gpu-check.py")}
}

// What the steps of a setup change, in order.
var (
	loads   = []string{"load nvidia", "load nvidia_uvm"}
	auto    = "mark auto linux-modules-nvidia-580-server-open-" // the running kernel's module goes when its kernel goes
	adds    = []string{"update nvidia-container-toolkit.list", "install @toolkit"}
	proves  = []string{"write the CDI file", "run nvidia-cdi"}
	allNew  = steps([]string{"update", "install @noble-virtual-new.running", auto + "6.8.0-155-generic"}, loads, adds, proves)
	foundL4 = outcome{state: "found", needs: "driver toolkit", restart: "now"}
	readyL4 = outcome{state: "ready", mode: "nvidia-cdi"}
)

func steps(parts ...[]string) []string { return slices.Concat(parts...) }

// newKernel are the steps of a plan that brings a kernel: it is looked into before it is installed.
func newKernel(plan string) []string {
	return []string{"update", "download @" + plan, "install @" + plan}
}

// withDriver gives the server a driver that works, from Ubuntu's packages.
func withDriver(s *gpuServer) {
	s.Library = "580.196.07"
	s.write("lib/modules/"+s.Kernel+"/kernel/nvidia-580srv-open/nvidia.ko", "")
	s.write("lib/modules/"+s.Kernel+"/kernel/nvidia-580srv-open/nvidia-uvm.ko", "")
	s.Packages["nvidia-utils-580-server"] = pkg{Status: "installed", Version: "580.196.07-0ubuntu0.24.04.1"}
	s.Loaded = slices.DeleteFunc(s.Loaded, func(m string) bool { return m == "nouveau" })
	s.loadModule("nvidia")
	s.program("nvidia-smi")
}

func withToolkit(s *gpuServer) {
	s.Packages["nvidia-container-toolkit"] = pkg{Status: "installed", Version: "1.18.1-1"}
	s.unpack("nvidia-container-toolkit-base", "1.18.1-1")
}

// onlyKernel gives the server a kernel that no package of Ubuntu's brought.
func (s *gpuServer) onlyKernel(version string) {
	for _, d := range []string{"boot", "usr/lib/modules"} {
		must(os.RemoveAll(s.root(d)))
	}
	for name := range s.Packages {
		if strings.HasPrefix(name, "linux-image-") {
			delete(s.Packages, name)
		}
	}
	s.Kernel = version
	s.addKernel(version, true)
}

func withAMD(s *gpuServer, driver string) {
	s.Cards = append(slices.Clone(otherCards), card{Vendor: "1002", Device: "744c", Class: "030000", Driver: driver, MiB: 24560,
		PCI: "Advanced Micro Devices, Inc. [AMD/ATI] Navi 31 [Radeon RX 7900 XT/7900 XTX/7900 GRE/7900M]"})
	if driver != "" {
		s.Loaded = append(s.Loaded, driver)
	}
	if driver == "amdgpu" {
		s.write("dev/kfd", "")
		s.write("dev/dri/renderD128", "")
		s.write("sys/class/kfd/kfd/topology/nodes/0/gpu_id", "0\n")
		s.write("sys/class/kfd/kfd/topology/nodes/1/gpu_id", "29432\n")
	}
}

type gpuCase struct {
	name        string
	plans       string
	edit        func(*gpuServer)
	look, setup outcome
	did         []string // what setup changed; look never changes anything
}

// refused is a server where look and setup say the same and nothing is changed.
func refused(name, reason, detail string, edit func(*gpuServer)) gpuCase {
	o := outcome{state: "unavailable", reason: reason, detail: detail}
	return gpuCase{name, "noble-virtual-new", edit, o, o, nil}
}

func gpuCases() []gpuCase {
	none := outcome{state: "none"}
	unavailable := func(reason, detail string) outcome {
		return outcome{state: "unavailable", reason: reason, detail: detail}
	}
	works := outcome{state: "found", needs: "toolkit", restart: "now"}
	both := outcome{state: "found", restart: "now"}
	mismatch := outcome{state: "restart", restart: "now"}
	halfKernel := outcome{state: "unavailable", reason: "next_kernel_incomplete", kernel: "6.8.0-155-generic", detail: "its file initrd.img in /boot"}
	behind := outcome{state: "restart", restart: "now", kernel: "6.8.0-155-generic"}
	cases := []gpuCase{
		{"no GPU", "noble-virtual-new", func(s *gpuServer) { s.Cards = otherCards }, none, none, nil},

		// The driver, on servers whose packages are up to date.
		{"Ubuntu 24.04", "noble-virtual-new", nil, foundL4, readyL4, allNew},
		{"Ubuntu 22.04", "jammy-virtual-new", nil, foundL4, readyL4,
			steps([]string{"update", "install @jammy-virtual-new.running", auto + "5.15.0-208-generic"}, loads, adds, proves)},
		{"Ubuntu 26.04, where nouveau has the card", "resolute-virtual-new", nil, foundL4, readyL4,
			steps([]string{"update", "install @resolute-virtual-new.running", auto + "7.0.0-48-generic", "unload nouveau"}, loads, adds, proves)},
		{"Azure's kernel", "noble-azure-new", nil, foundL4, readyL4,
			steps([]string{"update", "install @noble-azure-new.running", auto + "7.0.0-1020-azure"}, loads, adds, proves)},
		{"two cards", "noble-virtual-new", func(s *gpuServer) { s.Cards = append(s.Cards, l4) }, foundL4, readyL4, allNew},
		{"a card that only the second branch lists", "noble-virtual-new", func(s *gpuServer) {
			s.Cards[3] = card{Vendor: "10de", Device: "2c3a", Class: "030200", PCI: "NVIDIA Corporation Device 2c3a", Name: "NVIDIA RTX PRO 4500 Blackwell Server Edition", MiB: 32623}
		}, foundL4, readyL4, steps([]string{"update", "install @noble-virtual-new.620", strings.Replace(auto, "580", "620", 1) + "6.8.0-155-generic"}, loads, adds, proves)},
		{"the toolkit alone is no driver", "noble-virtual-new", func(s *gpuServer) {
			withToolkit(s)
			s.Packages["nvidia-cuda-toolkit"] = pkg{Status: "installed"}
			s.Packages["nvidia-driver-535-server"] = pkg{Status: "config-files"}
		}, outcome{state: "found", needs: "driver", restart: "now"}, readyL4, steps([]string{"update", "install @noble-virtual-new.running", auto + "6.8.0-155-generic"}, loads, proves)},

		// Servers with an older kernel. A new one comes only where Ubuntu has no driver for the kernel that is there.
		{"a newer kernel is out, which security updates do not bring", "noble-virtual-security", nil, foundL4, readyL4,
			steps([]string{"update", "install @noble-virtual-security.fits", auto + "6.8.0-155-generic"}, loads, adds, proves)},
		{"a newer kernel is in and waits for a restart", "noble-virtual-pending", nil,
			outcome{state: "found", needs: "driver toolkit", restart: "now", kernel: "6.8.0-163-generic"},
			outcome{state: "restart", restart: "now", kernel: "6.8.0-163-generic"}, steps([]string{"update", "install @noble-virtual-pending.base"}, adds)},
		{"one kernel behind, with a module for it", "noble-aws-1018", nil, foundL4,
			outcome{state: "ready", mode: "nvidia-cdi", kernel: "7.0.0-1021-aws"},
			steps(newKernel("noble-aws-1018.running-kernel"), []string{auto + "7.0.0-1018-aws", "unload nouveau"}, loads, adds, proves)},
		{"further behind, 24.04", "noble-virtual-old", nil, foundL4, behind, steps(newKernel("noble-virtual-old.kernel"), adds)},
		{"further behind, 22.04", "jammy-virtual-old", nil, foundL4, outcome{state: "restart", restart: "now", kernel: "5.15.0-208-generic"},
			steps(newKernel("jammy-virtual-old.kernel"), adds)},
		{"further behind, 26.04", "resolute-virtual-old", nil, foundL4, outcome{state: "restart", restart: "now", kernel: "7.0.0-48-generic"},
			steps(newKernel("resolute-virtual-old.kernel"), adds)},
		{"the archive has a module for the kernel that is here, and it takes only an older driver", "resolute-virtual-first", nil, foundL4,
			outcome{state: "restart", restart: "now", kernel: "7.0.0-56-generic"}, steps(newKernel("resolute-virtual-first.kernel"), adds)},
		{"the next kernel comes without its initrd", "noble-virtual-old", func(s *gpuServer) { s.NoInitrd = true }, foundL4,
			outcome{state: "unavailable", reason: "next_kernel_incomplete", kernel: "6.8.0-155-generic", detail: "its file initrd.img in /boot"},
			steps(newKernel("noble-virtual-old.kernel"), adds)},
		{"the install stops after the next kernel came by half", "noble-virtual-old", func(s *gpuServer) { s.NoInitrd, s.Install = true, "dpkg" }, foundL4,
			outcome{state: "unavailable", reason: "next_kernel_incomplete", kernel: "6.8.0-155-generic", detail: "its file initrd.img in /boot"},
			newKernel("noble-virtual-old.kernel")},
		{"the install stops after the next kernel came whole", "noble-virtual-old", func(s *gpuServer) { s.Install = "dpkg" }, foundL4,
			outcome{state: "unavailable", reason: "install_failed", kernel: "6.8.0-155-generic", detail: "dpkg: error processing package…"},
			newKernel("noble-virtual-old.kernel")},
		{"the next kernel lacks nvidia", "noble-virtual-old", func(s *gpuServer) { s.Lacks["6.8.0-155-generic"] = "nvidia" }, foundL4,
			outcome{state: "unavailable", reason: "next_kernel_incomplete", kernel: "6.8.0-155-generic", detail: "the module nvidia"},
			steps(newKernel("noble-virtual-old.kernel"), adds)},
		{"a kernel that somebody installed before lacks a module in use", "noble-virtual-pending", func(s *gpuServer) { s.Lacks["6.8.0-163-generic"] = "ena" },
			outcome{state: "found", needs: "driver toolkit", restart: "now", kernel: "6.8.0-163-generic"},
			outcome{state: "unavailable", reason: "next_kernel_incomplete", kernel: "6.8.0-163-generic", detail: "the module ena"},
			steps([]string{"update", "install @noble-virtual-pending.base"}, adds)},
		{"a module in use is a part of the next kernel itself", "noble-virtual-old", func(s *gpuServer) { s.Builtin["6.8.0-155-generic"] = "ena" }, foundL4, behind,
			steps(newKernel("noble-virtual-old.kernel"), adds)},
		{"a module that was built here for this kernel", "noble-virtual-old", func(s *gpuServer) {
			s.write("lib/modules/"+s.Kernel+"/updates/dkms/v4l2loopback.ko.zst", "")
		}, foundL4, unavailable("packages_conflict", "it needs Linux 6.8.0-155-generic, which lacks the module v4l2loopback"),
			[]string{"update", "download @noble-virtual-old.kernel"}},
		{"Ubuntu has no driver for the newest kernel yet", "noble-virtual-old", func(s *gpuServer) {
			s.onlyKernel("6.8.0-156-generic")
			s.Packages["linux-image-virtual"] = pkg{Status: "installed", Depends: "linux-image-6.8.0-156-generic"}
			s.Packages["linux-image-6.8.0-156-generic"] = pkg{Status: "installed"}
		}, foundL4, unavailable("packages_conflict", "Ubuntu has no driver for Linux 6.8.0-156-generic yet"), []string{"update"}},
		{"only an unsigned kernel would come", "noble-virtual-old", func(s *gpuServer) {
			s.PlanEdit = [2]string{"\nInst linux-image-6.8.0-155-generic ", "\nInst linux-image-unsigned-6.8.0-155-generic "}
		}, foundL4, unavailable("packages_conflict", "linux-image-unsigned-6.8.0-155-generic is not signed"), []string{"update"}},
		{"the download of a new kernel fails", "noble-virtual-old", func(s *gpuServer) { s.Install = "download" }, foundL4,
			unavailable("no_network", "Failed to fetch…"), []string{"update", "download @noble-virtual-old.kernel"}},

		// nouveau.
		{"nouveau on a kernel from before nova_core", "noble-virtual-new", func(s *gpuServer) { s.Loaded = append(s.Loaded, "nouveau"); s.hold("nouveau") }, foundL4, readyL4,
			steps([]string{"update", "install @noble-virtual-new.running", auto + "6.8.0-155-generic", "unload nouveau"}, loads, adds, proves)},
		{"nouveau does not let go", "resolute-virtual-new", func(s *gpuServer) { s.Stuck = true }, foundL4,
			outcome{state: "restart", restart: "now"}, steps([]string{"update", "install @resolute-virtual-new.running", auto + "7.0.0-48-generic"}, adds)},
		{"nouveau lets go of a card that only a restart brings back", "resolute-virtual-new", func(s *gpuServer) { s.Reset = true }, foundL4,
			outcome{state: "restart", restart: "now"},
			steps([]string{"update", "install @resolute-virtual-new.running", auto + "7.0.0-48-generic", "unload nouveau"}, loads, adds)},
		{"nouveau lets go and the kernel refuses the driver", "resolute-virtual-new", func(s *gpuServer) { s.Refuses = "Key was rejected by service" }, foundL4,
			unavailable("driver_failed", "Key was rejected by service…"), []string{"update", "install @resolute-virtual-new.running", auto + "7.0.0-48-generic", "unload nouveau"}},
		{"the driver finds no device", "noble-virtual-new", func(s *gpuServer) { s.Refuses = "No such device" }, foundL4,
			unavailable("driver_failed", "No such device…"), []string{"update", "install @noble-virtual-new.running", auto + "6.8.0-155-generic"}},

		// Servers where no driver is installed, each for one reason.
		refused("in LXC", "in_container", "", func(s *gpuServer) { s.Inside = "lxc" }),
		refused("in WSL2", "in_container", "", func(s *gpuServer) { s.onlyKernel("6.6.87.2-microsoft-standard-WSL2") }),
		refused("Debian", "system_unsupported", "", func(s *gpuServer) { s.OS = osRelease("debian", "13") }),
		refused("Ubuntu 20.04", "system_unsupported", "", func(s *gpuServer) { s.OS = osRelease("ubuntu", "20.04") }),
		refused("another processor", "system_unsupported", "", func(s *gpuServer) { s.Arch = "riscv64" }),
		refused("a kernel that no package of Ubuntu brought", "system_unsupported", "", func(s *gpuServer) { s.onlyKernel("6.12.9-custom") }),
		refused("a kernel built by hand", "system_unsupported", "", func(s *gpuServer) { s.onlyKernel("6.8.12+") }),
		refused("a mainline kernel from Ubuntu", "system_unsupported", "", func(s *gpuServer) {
			s.Kernel = "7.1.2-070102-generic" // beside Ubuntu's own
			s.addKernel(s.Kernel, true)
			s.Packages["linux-image-unsigned-7.1.2-070102-generic"] = pkg{Status: "installed", Depends: "linux-modules-7.1.2-070102-generic"}
		}),
		refused("set aside for a virtual machine", "passed_through", "", func(s *gpuServer) { s.hold("vfio-pci") }),
		refused("set aside in the way of older guides", "passed_through", "", func(s *gpuServer) { s.hold("pci-stub") }),
		refused("the second card is a virtual machine's, which is off", "passed_through", "", func(s *gpuServer) {
			s.Cards = append(s.Cards, l4) // at 0000:00:07.0
			s.write("etc/libvirt/qemu/windows.xml", "<domain type='kvm'><devices><hostdev mode='subsystem' type='pci' managed='yes'>\n"+
				"  <source>\n    <address domain='0x0000' bus='0x00' slot='0x07' function='0x0'/>\n  </source>\n</hostdev></devices></domain>\n")
		}),
		refused("modprobe's settings give the card to a virtual machine", "passed_through", "", func(s *gpuServer) {
			s.write("etc/modprobe.d/vfio.conf", "options vfio-pci ids=10de:27b8,10de:22bb\n")
		}),
		refused("the kernel's options give the card to a virtual machine", "passed_through", "", func(s *gpuServer) {
			s.write("proc/cmdline", "BOOT_IMAGE=/vmlinuz root=/dev/vda1 ro intel_iommu=on vfio-pci.ids=10de:27b8\n")
		}),
		{"virtual machines without the card", "noble-virtual-new", func(s *gpuServer) {
			s.write("etc/libvirt/qemu/web.xml", "<domain type='kvm'><devices><interface type='network'>\n"+ // its own bus has such an address too
				"  <address type='pci' domain='0x0000' bus='0x00' slot='0x06' function='0x0'/>\n</interface></devices></domain>\n")
			s.write("etc/modprobe.d/vfio.conf", "#options vfio-pci ids=10de:27b8\noptions vfio-pci ids=8086:1572\n")
			s.write("proc/cmdline", "BOOT_IMAGE=/vmlinuz root=/dev/vda1 ro intel_iommu=on\n")
		}, foundL4, readyL4, allNew},
		refused("a part of a GPU", "shared_gpu", "", func(s *gpuServer) { s.Cards[3].Part = true }),
		refused("GPUs behind a switch", "needs_fabric_manager", "", func(s *gpuServer) {
			s.Cards = append(s.Cards, card{Vendor: "10de", Device: "22a3", Class: "068000", PCI: "NVIDIA Corporation GH100 [H100 NVSwitch]"})
		}),
		{"an old board's network chip is no switch", "noble-virtual-new", func(s *gpuServer) {
			s.Cards = append(s.Cards, card{Vendor: "10de", Device: "0373", Class: "068000", Driver: "forcedeth", PCI: "NVIDIA Corporation MCP55 Ethernet"})
		}, foundL4, readyL4, allNew},
		{"a card that NVIDIA's list forgets", "noble-virtual-new", func(s *gpuServer) {
			s.Cards[3] = card{Vendor: "10de", Device: "1eb4", Class: "030200", PCI: "NVIDIA Corporation TU104GL [T4G]", Name: "NVIDIA T4G", MiB: 16384}
		}, foundL4, readyL4, allNew},
		refused("eight GPUs", "needs_fabric_manager", "", func(s *gpuServer) { s.Cards = append(s.Cards, l4, l4, l4, l4, l4, l4, l4) }),
		refused("a card from before Turing", "card_unsupported", "", func(s *gpuServer) { s.Cards[3] = v100("1df6", "Tesla V100S PCIe 32GB") }),
		refused("a card that the list of 620 has by mistake", "card_unsupported", "", func(s *gpuServer) { s.Cards[3] = v100("1db2", "Tesla V100-DGXS-32GB") }),
		refused("an old card beside a new one", "card_unsupported", "", func(s *gpuServer) { s.Cards = append(s.Cards, v100("1db4", "Tesla V100-PCIE-16GB")) }),
		refused("a desktop", "has_desktop", "", func(s *gpuServer) { s.write("etc/X11/default-display-manager", "/usr/sbin/gdm3\n") }),
		refused("a desktop that only systemd knows", "has_desktop", "", func(s *gpuServer) {
			s.link("/usr/lib/systemd/system/gdm.service", "etc/systemd/system/display-manager.service")
		}),
		refused("little room", "low_disk", "2047 MB free on / and 2048 MB needed", func(s *gpuServer) { s.Free = 2047 }),
		refused("no room", "low_disk", "0 MB free on / and 2048 MB needed", func(s *gpuServer) { s.Free = 0 }),
		refused("little room for a kernel", "low_disk", "299 MB free on /boot and 300 MB needed", func(s *gpuServer) { s.Boot = 299 }),
		{"just enough room", "noble-virtual-new", func(s *gpuServer) { s.Free, s.Boot = 2048, 300 }, foundL4, readyL4, allNew},
		{"seven GPUs", "noble-virtual-new", func(s *gpuServer) { s.Cards = append(s.Cards, l4, l4, l4, l4, l4, l4) }, foundL4, readyL4, allNew},
		{"a card that no branch lists", "noble-virtual-new", func(s *gpuServer) { s.Cards[3].Device = "1e00" }, foundL4,
			unavailable("card_unsupported", ""), []string{"update"}},

		// apt says no.
		{"a held package", "noble-virtual-held", nil, foundL4, unavailable("packages_conflict", "Held packages would change: linux-image-virtual"), []string{"update"}},
		{"packages that do not fit together", "noble-virtual-new", func(s *gpuServer) { s.NoPlan = "noble-virtual-old.running" }, foundL4,
			unavailable("packages_conflict", "linux-modules-nvidia-580-server-open-6.8.0-136-generic : Depends: nvidia-kernel-common-580-server…"), []string{"update"}},
		{"a package would go", "noble-virtual-new", func(s *gpuServer) {
			s.PlanEdit = [2]string{"\nInst libpciaccess0", "\nRemv pocl-opencl-icd [5.0-2.1build3]\nInst libpciaccess0"}
		}, foundL4, unavailable("packages_conflict", "it would remove pocl-opencl-icd"), []string{"update"}},
		{"a package from elsewhere", "noble-virtual-new", func(s *gpuServer) {
			s.PlanEdit = [2]string{"Inst libpciaccess0 (0.17-3ubuntu0.24.04.3 Ubuntu:24.04/noble-updates", "Inst libpciaccess0 (0.18.1-1 LP-PPA-kisak-kisak-mesa:24.04/noble"}
		}, foundL4, unavailable("packages_conflict", "libpciaccess0 does not come from Ubuntu"), []string{"update"}},
		{"a package from Ubuntu Pro", "noble-virtual-new", func(s *gpuServer) {
			s.PlanEdit = [2]string{"Inst libpciaccess0 (0.17-3ubuntu0.24.04.3 Ubuntu:24.04/noble-updates", "Inst libpciaccess0 (0.17-3ubuntu0.24.04.3+esm1 UbuntuESM:24.04/noble-infra-security"}
		}, foundL4, readyL4, allNew},
		{"a kernel that Ubuntu builds no driver for", "noble-virtual-new", func(s *gpuServer) {
			s.onlyKernel("6.8.0-1031-raspi")
			s.Packages["linux-image-raspi"] = pkg{Status: "installed", Depends: "linux-image-6.8.0-1031-raspi, linux-firmware-raspi"}
		}, foundL4, unavailable("packages_conflict", "Unable to locate package linux-modules-nvidia-580-server-open-raspi"), []string{"update"}},
		{"apt does not know the driver", "noble-virtual-new", func(s *gpuServer) { s.NoDriver = true }, foundL4,
			unavailable("packages_conflict", "apt knows no package nvidia-driver-580-server-open"), []string{"update"}},
		{"a source of the owner's that does not work", "noble-virtual-new", func(s *gpuServer) { s.BadSource = true }, foundL4, readyL4, allNew},
		{"no package lists and no network", "noble-virtual-new", func(s *gpuServer) { s.NoLists, s.Offline = true, true }, foundL4,
			unavailable("no_network", "…"), []string{"update"}},
		{"the download fails", "noble-virtual-new", func(s *gpuServer) { s.Install = "download" }, foundL4,
			unavailable("no_network", "Failed to fetch…"), []string{"update", "install @noble-virtual-new.running"}},
		{"a package does not install", "noble-virtual-new", func(s *gpuServer) { s.Install = "dpkg" }, foundL4,
			unavailable("install_failed", "…"), []string{"update", "install @noble-virtual-new.running"}},

		// A driver that is there.
		{"it works, the toolkit is missing", "noble-virtual-new", withDriver, works, readyL4, steps(adds, proves)},
		{"it works, and nvidia-smi does not know the memory", "noble-virtual-new", func(s *gpuServer) { s.Cards[3].Shared = true; withDriver(s) }, works, readyL4, steps(adds, proves)},
		{"it works, on GPUs that gpu.sh installs none for", "noble-virtual-new", func(s *gpuServer) {
			s.Cards = append(slices.Clone(otherCards), slices.Repeat([]card{v100("1db5", "Tesla V100-SXM2-32GB")}, 8)...)
			withDriver(s)
		}, works, readyL4, steps(adds, proves)},
		{"it works in WSL2, where no card is on the bus", "noble-virtual-new", func(s *gpuServer) {
			s.onlyKernel("6.6.87.2-microsoft-standard-WSL2")
			s.Cards, s.NoBus = []card{l4}, true
			withDriver(s)
		}, works, readyL4, steps(adds, proves)},
		{"it works on a system that gpu.sh does not know", "noble-virtual-new", func(s *gpuServer) {
			withDriver(s)
			s.OS = osRelease("arch", "20261201")
			s.write("boot/vmlinuz-linux", "a kernel without its version in the name")
		}, unavailable("toolkit_unsupported", ""), unavailable("toolkit_unsupported", ""), nil},
		refused("a package of it, and it does not run", "driver_broken", "NVIDIA-SMI has failed because it couldnt communicate with the NVIDIA driver…", func(s *gpuServer) {
			withDriver(s)
			s.Packages["nvidia-driver-535-server"] = pkg{Status: "installed"}
			s.SMI = smiNotLoaded
		}),
		refused("half installed", "driver_broken", "…", func(s *gpuServer) { s.Packages["nvidia-dkms-535"] = pkg{Status: "half-configured"} }),
		refused("built for the kernel by hand", "driver_broken", "…", func(s *gpuServer) { s.write("lib/modules/"+s.Kernel+"/updates/dkms/nvidia.ko.zst", "") }),
		refused("from NVIDIA's own installer", "driver_broken", "…", func(s *gpuServer) { s.program("nvidia-uninstall") }),
		refused("loaded, without its tools", "driver_broken", "…", func(s *gpuServer) { s.Library = "550.90.07"; s.loadModule("nvidia") }),
		refused("nvidia-smi does not answer", "driver_broken", "…", func(s *gpuServer) { withDriver(s); s.SMI = "hangs" }),
		refused("the card is dead, and nothing ends nvidia-smi", "driver_broken", "nvidia-smi did not answer within 60 seconds", func(s *gpuServer) { withDriver(s); s.SMI = "dead" }),
		{"it was updated and waits for a restart", "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Module = "580.173.02" },
			mismatch, mismatch, nil},
		refused("it was updated by half, and a restart starts the same module again", "driver_broken", "Failed to initialize NVML: Driver/library version mismatch",
			func(s *gpuServer) { withDriver(s); s.Module, s.OnDisk = "580.173.02", "580.173.02" }),
		refused("it was updated, in LXC", "in_container", "", func(s *gpuServer) { withDriver(s); s.Module = "580.173.02"; s.Inside = "lxc" }),
		{"it was updated, and the kernel that starts next has no initrd", "noble-virtual-new", func(s *gpuServer) {
			withDriver(s)
			s.Module = "580.173.02"
			must(os.Remove(s.root("boot/initrd.img-" + s.Kernel)))
		}, halfKernel, halfKernel, nil},
		{"it was updated, on a system whose kernels gpu.sh does not know", "noble-virtual-new", func(s *gpuServer) {
			withDriver(s)
			s.Module, s.OS = "580.173.02", osRelease("debian", "13")
		}, outcome{state: "restart", restart: "owner", seen: "not known: what starts next"},
			outcome{state: "restart", restart: "owner", seen: "not known: what starts next"}, nil},

		// The toolkit.
		{"NVIDIA's repository does not answer", "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Toolkit = "offline" }, works,
			unavailable("no_network", "…"), []string{"update nvidia-container-toolkit.list"}},
		{"the toolkit's download fails", "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Toolkit = "download" }, works,
			unavailable("no_network", "Failed to fetch…"), adds},
		{"the toolkit does not install", "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Toolkit = "dpkg" }, works,
			unavailable("install_failed", "…"), adds},
		{"an older toolkit, which writes no device file", "noble-virtual-new", func(s *gpuServer) {
			withDriver(s)
			withToolkit(s)
			must(os.Remove(s.root("usr/lib/systemd/system/nvidia-cdi-refresh.service")))
		}, both, outcome{state: "ready", mode: "nvidia-runtime"}, []string{"configure the runtime", "reload docker", "run nvidia-runtime"}},

		// Docker.
		{"a container has the GPU already", "noble-virtual-new", func(s *gpuServer) { withDriver(s); withToolkit(s); s.write("run/cdi/nvidia.yaml", "") }, both,
			readyL4, []string{"run nvidia-cdi"}},
		{"by the runtime nvidia already", "noble-virtual-new", func(s *gpuServer) {
			withDriver(s)
			withToolkit(s)
			s.Docker.Version, s.Docker.CDI, s.Docker.Runtimes = "27.5.1", false, []string{"io.containerd.runc.v2", "nvidia", "runc"}
		}, both, outcome{state: "ready", mode: "nvidia-runtime"}, []string{"run nvidia-runtime"}},
		{"Docker lists a device that is not there any more", "noble-virtual-new", func(s *gpuServer) {
			withDriver(s)
			withToolkit(s)
			s.write("run/cdi/nvidia.yaml", "")
			s.Docker.Stale, s.Docker.Runtimes = true, []string{"nvidia", "runc"}
		}, both, outcome{state: "ready", mode: "nvidia-runtime"}, []string{"run nvidia-cdi", "run nvidia-runtime"}},
		{"Docker lists the device a little later", "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Docker.Late = 5 }, works, readyL4, steps(adds, proves)},
		{"an older Docker", "noble-virtual-new", func(s *gpuServer) {
			withDriver(s)
			s.Docker.Version, s.Docker.CDI = "27.5.1", false
			s.Docker.Running = append(s.Docker.Running, "postgres")
		}, outcome{state: "found", needs: "toolkit", restart: "owner", seen: "container postgres"},
			outcome{state: "ready", mode: "nvidia-runtime"}, steps(adds, []string{"write the CDI file", "configure the runtime", "reload docker", "run nvidia-runtime"})},
		{"a Docker that cannot check its settings", "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Docker.Version, s.Docker.CDI = "20.10.24", false }, works,
			outcome{state: "ready", mode: "nvidia-runtime"}, steps(adds, []string{"write the CDI file", "configure the runtime", "reload docker", "run nvidia-runtime"})},
		{"a new Docker without CDI", "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Docker.CDI = false }, works,
			outcome{state: "ready", mode: "nvidia-runtime"}, steps(adds, []string{"write the CDI file", "configure the runtime", "reload docker", "run nvidia-runtime"})},
		{"Docker refuses the new settings", "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Docker.CDI, s.Docker.Refuses = false, true }, works,
			unavailable("docker_failed", "…"), steps(adds, []string{"write the CDI file", "configure the runtime"})},
		{"a reload does not make the new settings known", "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Docker.CDI, s.Docker.Deaf = false, true }, works,
			unavailable("docker_failed", "it does not list the runtime nvidia"), steps(adds, []string{"write the CDI file", "configure the runtime", "reload docker", "reload docker"})},
		{"Docker's settings say what its options say too", "noble-virtual-new", func(s *gpuServer) {
			withDriver(s)
			s.Docker.CDI = false
			s.write("etc/docker/daemon.json", "{\"hosts\": [\"unix:///var/run/docker.sock\"]}\n")
		}, works, unavailable("docker_failed", "the following directives are specified both as a flag and in the configuration file: hosts: (from flag: fd:// from file: unix:///var/run/docker.sock)"),
			steps(adds, []string{"write the CDI file", "configure the runtime"})},
		{"Docker's settings are a folder", "noble-virtual-new", func(s *gpuServer) { // as Docker makes one for a file to share that is not there
			withDriver(s)
			s.Docker.CDI = false
			s.write("etc/docker/daemon.json/x", "")
		}, works, unavailable("docker_failed", "its settings could not be copied"), steps(adds, []string{"write the CDI file"})},
		{"the owner's settings have the runtime, and Docker does not know it", "noble-virtual-new", func(s *gpuServer) {
			withDriver(s)
			withToolkit(s)
			s.Docker.CDI, s.Docker.Deaf = false, true
			s.write("etc/docker/daemon.json", "{\"runtimes\": {\"nvidia\": {\"path\": \"nvidia-container-runtime\"}}}\n")
		}, both, unavailable("docker_failed", "it does not list the runtime nvidia"), []string{"write the CDI file", "reload docker"}},
		{"Docker hangs", "noble-virtual-new", func(s *gpuServer) { withDriver(s); withToolkit(s); s.Docker.Kind = "hangs" },
			outcome{state: "found", restart: "owner", seen: "not known: containers"}, unavailable("docker_missing", "no answer within 60 seconds"), nil},
		{"Docker is not there", "noble-virtual-new", func(s *gpuServer) { withDriver(s); withToolkit(s); s.Docker.Kind = "none" }, both,
			unavailable("docker_missing", "it is not installed"), nil},
		{"Docker does not run", "noble-virtual-new", func(s *gpuServer) { withDriver(s); withToolkit(s); s.Docker.Kind = "down" },
			outcome{state: "found", restart: "owner", seen: "not known: containers"}, unavailable("docker_missing", "…"), nil},

		// The small run.
		{"the small run fails", "noble-virtual-new", func(s *gpuServer) {
			s.Docker.Run = "failed:the driver was updated and waits for a restart of the server"
		}, foundL4,
			unavailable("check_failed", "the driver was updated and waits for a restart of the server"), allNew},
		{"the small run hangs", "noble-virtual-new", func(s *gpuServer) { s.Docker.Run = "hangs" }, foundL4, unavailable("check_failed", "…"), allNew},
		{"the small run crashes", "noble-virtual-new", func(s *gpuServer) { s.Docker.Run = "crashes" }, foundL4, unavailable("check_failed", "it ended with 139"), allNew},
		{"the small run cannot start", "noble-virtual-new", func(s *gpuServer) { s.Docker.Run = "refused:No such image: " + gpuImage }, foundL4, unavailable("check_failed", "No such image…"), allNew},
		{"the runtime cannot start the small run", "noble-virtual-new", func(s *gpuServer) {
			withDriver(s)
			s.Docker.CDI = false
			s.Docker.Run = `refused:failed to create task for container: failed to create shim task: OCI runtime create failed: could not apply required modification to OCI specification: ` +
				`error modifying OCI spec: failed to create the automatic CDI modifier: failed to generate CDI spec for mode "auto": failed to construct device spec generators: ` +
				`failed to initialize NVML: ERROR_LIBRARY_NOT_FOUND`
		}, works, unavailable("check_failed", "failed to generate CDI spec for mode auto: failed to construct device spec generators: failed to initialize NVML: ERROR_LIBRARY_NOT_FOUND"),
			steps(adds, []string{"write the CDI file", "configure the runtime", "reload docker", "run nvidia-runtime"})},
		{"an earlier small run is left", "noble-virtual-new", func(s *gpuServer) { s.Docker.Running = append(s.Docker.Running, "lunafold-gpu-check") }, foundL4, readyL4, allNew},
		{"a program computes on the GPU", "noble-virtual-new", func(s *gpuServer) {
			withDriver(s)
			withToolkit(s)
			s.write("run/cdi/nvidia.yaml", "")
			s.Apps = []string{"4321"}
		}, both,
			outcome{state: "ready", reason: "in_use", mode: "nvidia-cdi", busy: true}, []string{"run nvidia-cdi light"}},
		{"the GPU has no room", "noble-virtual-new", func(s *gpuServer) {
			withDriver(s)
			withToolkit(s)
			s.write("run/cdi/nvidia.yaml", "")
			s.Docker.Run = "busy"
		}, both,
			outcome{state: "ready", reason: "in_use", mode: "nvidia-cdi", busy: true}, []string{"run nvidia-cdi"}},

		// AMD.
		{"AMD", "noble-virtual-new", func(s *gpuServer) { withAMD(s, "amdgpu") }, both, outcome{state: "ready", mode: "amd-devices"}, []string{"run amd-devices"}},
		{"AMD, and the small run cannot start", "noble-virtual-new", func(s *gpuServer) {
			withAMD(s, "amdgpu")
			s.Docker.Run = `refused:error gathering device information while adding custom device "/dev/kfd": no such file or directory`
		}, both, unavailable("check_failed", "error gathering device information while adding custom device /dev/kfd: no such file or directory"), []string{"run amd-devices"}},
		{"AMD whose memory nobody knows", "noble-virtual-new", func(s *gpuServer) { withAMD(s, "amdgpu"); s.Cards[3].MiB = 0 }, both,
			outcome{state: "ready", mode: "amd-devices"}, []string{"run amd-devices"}},
		refused("AMD without a driver", "amd_driver_missing", "Linux 6.8.0-155-generic has no module amdgpu", func(s *gpuServer) { withAMD(s, ""); s.Lacks[s.Kernel] = "amdgpu" }),
		refused("AMD whose driver is not loaded", "amd_driver_missing", "the module amdgpu is there and not loaded", func(s *gpuServer) { withAMD(s, "") }),
		refused("AMD without its firmware", "amd_driver_missing", "the module amdgpu did not start the card: its firmware can be missing (the package linux-firmware)",
			func(s *gpuServer) { withAMD(s, ""); s.Loaded = append(s.Loaded, "amdgpu") }),
		refused("AMD set aside for a virtual machine", "amd_driver_missing", "vfio-pci holds the card", func(s *gpuServer) { withAMD(s, "vfio-pci") }),
		refused("AMD without /dev/kfd", "amd_no_compute", "", func(s *gpuServer) { withAMD(s, "amdgpu"); must(os.Remove(s.root("dev/kfd"))) }),
		refused("AMD that computes nothing", "amd_no_compute", "", func(s *gpuServer) { withAMD(s, "amdgpu"); s.write("sys/class/kfd/kfd/topology/nodes/1/gpu_id", "0\n") }),
		refused("AMD in LXC, without the card's files", "in_container", "", func(s *gpuServer) { withAMD(s, "amdgpu"); must(os.Remove(s.root("dev/kfd"))); s.Inside = "lxc" }),
		{"AMD in LXC, with the card's files", "noble-virtual-new", func(s *gpuServer) { withAMD(s, "amdgpu"); s.Inside = "lxc" }, both,
			outcome{state: "ready", mode: "amd-devices"}, []string{"run amd-devices"}},
		{"AMD beside NVIDIA", "noble-virtual-new", func(s *gpuServer) { withAMD(s, "amdgpu"); s.Cards = append(s.Cards, l4) }, foundL4, readyL4, allNew},
		{"an old chip for the server's screen", "noble-virtual-new", func(s *gpuServer) { withAMD(s, "radeon") }, none, none, nil},
	}
	for _, device := range []string{"164e", "13c0"} {
		cases = append(cases, gpuCase{"the graphics inside a processor, " + device, "noble-virtual-new", func(s *gpuServer) { withAMD(s, "amdgpu"); s.Cards[3].Device = device }, none, none, nil})
	}
	// What the next kernel may lack: modules that nothing here uses (multipath, igb), helpers of others, what stands in the
	// kernel under another name, and what only a screen or a floppy disk needs.
	for _, module := range []string{"multipath", "igb", "nvme_common", "crct10dif_pclmul", "nft_counter", "hyperv_fb", "floppy", "nouveau", "lkp_Ubuntu_6_8_0_136_136_generic_109"} {
		cases = append(cases, gpuCase{"the next kernel can do without " + module, "noble-virtual-old", func(s *gpuServer) {
			s.Lacks["6.8.0-155-generic"] = module
			if !slices.Contains(s.Loaded, module) {
				s.Loaded = append(s.Loaded, module)
			}
		}, foundL4, behind, steps(newKernel("noble-virtual-old.kernel"), adds)})
	}
	// And what it may not: the driver of a device (ena), a module that a program uses, and one from outside Linux.
	for _, module := range []string{"ena", "overlay", "wireguard", "r8125"} {
		cases = append(cases, gpuCase{"the next kernel lacks " + module, "noble-virtual-old", func(s *gpuServer) {
			s.Lacks["6.8.0-155-generic"] = module
			if !slices.Contains(s.Loaded, module) {
				s.Loaded = append(s.Loaded, module)
			}
		}, foundL4, unavailable("packages_conflict", "it needs Linux 6.8.0-155-generic, which lacks the module "+module),
			[]string{"update", "download @noble-virtual-old.kernel"}})
	}
	// apt would finish somebody else's package too, which can restart his service.
	for _, status := range []string{"half-installed", "unpacked", "half-configured"} {
		half := unavailable("packages_conflict", "lab-db is only half installed")
		cases = append(cases,
			gpuCase{"somebody else's package is " + status, "noble-virtual-new", func(s *gpuServer) { s.Packages["lab-db"] = pkg{Status: status} }, foundL4, half, []string{"update"}},
			gpuCase{"it works, and somebody else's package is " + status, "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Packages["lab-db"] = pkg{Status: status} }, works, half, nil})
	}
	for _, kind := range []string{"snap", "rootless", "desktop", "podman"} {
		cases = append(cases, gpuCase{"Docker is " + kind, "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Docker.Kind = kind; s.Docker.CDI = false }, works,
			unavailable("docker_unsupported", "…"), nil})
	}
	return cases
}

func v100(device, name string) card {
	return card{Vendor: "10de", Device: device, Class: "030200", PCI: "NVIDIA Corporation GV100GL [" + name + "]", Name: name, MiB: 32768}
}

// Every outcome of the contract, each from the server that leads to it: look first, which must not change a byte, then
// setup, then setup and look again. After ready and restart they change nothing. After a failure setup tries again and
// ends where it ended before.
func TestGPUOutcomes(t *testing.T) {
	for _, c := range gpuCases() {
		for _, shell := range gpuShells(t) {
			t.Run(strings.ReplaceAll(c.name, "/", " ")+"/"+shell, func(t *testing.T) {
				t.Parallel()
				s := newGPUServer(t, c.plans, c.edit)
				before := s.snapshot()
				c.look.check(t, s.gpu(t, shell, false, "look"))
				if changed := changedFiles(before, s.snapshot()); len(changed) > 0 || len(s.Did) > 0 {
					t.Fatalf("look changed %v %v", changed, s.Did)
				}

				c.setup.check(t, s.gpu(t, shell, c.setup.busy, setupArgs(s)...))
				s.checkDid(t, c.did)
				after := s.snapshot()
				runs := slices.DeleteFunc(slices.Clone(c.did), func(d string) bool { return !strings.HasPrefix(d, "run ") })
				if len(c.did) == len(runs) { // nothing was changed on the server
					if changed := changedFiles(before, after); len(changed) > 0 {
						t.Errorf("setup changed %v", changed)
					}
				}
				// Ubuntu asks for a restart of the server only where one is of use.
				installed := slices.ContainsFunc(c.did, func(d string) bool { return strings.HasPrefix(d, "install @") && d != "install @toolkit" })
				ofUse := c.setup.state == "restart" || c.setup.kernel != "" && c.setup.reason != "next_kernel_incomplete"
				if _, err := os.Stat(s.root("var/run/reboot-required")); installed && (err == nil) != ofUse {
					t.Errorf("Ubuntu asks for a restart: %v, want %v", err == nil, ofUse)
				}
				if c.setup.state == "unavailable" {
					c.setup.check(t, s.gpu(t, shell, c.setup.busy, setupArgs(s)...))
					if got := s.gpu(t, shell, false, "look"); got["gpu_state"] != c.look.state && got["gpu_reason"] != c.setup.reason {
						t.Errorf("after %s look says %s %s", c.setup.reason, got["gpu_state"], got["gpu_reason"])
					}
					return
				}
				s.change(func(s *gpuServer) { s.Did = nil })
				c.setup.check(t, s.gpu(t, shell, c.setup.busy, setupArgs(s)...))
				now := c.setup
				if now.state == "ready" {
					now = outcome{state: "found", kernel: c.setup.kernel, restart: c.look.restart, seen: c.look.seen}
				}
				now.check(t, s.gpu(t, shell, false, "look"))
				s.checkDid(t, runs)
				if changed := changedFiles(after, s.snapshot()); len(changed) > 0 {
					t.Errorf("a second setup or look changed %v", changed)
				}
			})
		}
	}
}

// Every row of the contract's two tables has a server above, so no outcome is there without a test.
func TestGPUEveryLineHasAServer(t *testing.T) {
	states, reasons := gpuLines(t)
	for _, c := range gpuCases() {
		for _, o := range []outcome{c.look, c.setup} {
			delete(reasons, o.reason)
			switch key := o.state; key {
			case "found":
				delete(states, "found, needs "+map[string]string{"": "nothing", "toolkit": "toolkit", "driver": "driver", "driver toolkit": "driver"}[o.needs])
			case "restart":
				delete(states, "restart, "+o.restart)
			default:
				delete(states, key)
			}
		}
	}
	delete(reasons, "needs_root")    // TestGPUWithoutRoot
	delete(states, "restart, owner") // TestGPUNewAndUnused
	if len(states)+len(reasons) > 0 {
		t.Errorf("no server leads to %v %v", sortedKeys(states), sortedKeys(reasons))
	}
}

// Without a driver the card's name is lspci's: the one in brackets, else what follows the maker.
func TestGPUNames(t *testing.T) {
	for words, want := range map[string]string{
		"NVIDIA Corporation AD104GL [L4]":       "NVIDIA L4",
		"NVIDIA Corporation TU104GL [Tesla T4]": "NVIDIA Tesla T4",
		"NVIDIA Corporation GH100":              "NVIDIA GH100",
		"NVIDIA Corporation Device 2c3a":        "NVIDIA GPU",
		"":                                      "NVIDIA GPU",
		"Advanced Micro Devices, Inc. [AMD/ATI] Navi 31 [Radeon RX 7900 XT/7900 XTX/7900 GRE/7900M]": "AMD Radeon RX 7900 XT/7900 XTX/7900 GRE/7900M",
		"Advanced Micro Devices, Inc. [AMD/ATI] Aqua Vanjaram [Instinct MI300X]":                     "AMD Instinct MI300X",
		"Advanced Micro Devices, Inc. [AMD/ATI] Device 75a0":                                         "AMD GPU",
	} {
		s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) {
			if strings.HasPrefix(words, "Advanced") {
				withAMD(s, "amdgpu")
			}
			if s.Cards[3].PCI = words; words == "" {
				s.Broken["lspci"] = "lspci: Cannot open /proc/bus/pci"
			}
		})
		if got := s.gpu(t, "sh", false, "look")["gpu_card"]; got != want {
			t.Errorf("%q is %q, want %q", words, got, want)
		}
	}
}

func TestGPUWithoutRoot(t *testing.T) {
	for _, shell := range gpuShells(t) {
		t.Run(shell, func(t *testing.T) {
			s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.User = 1000 })
			before := s.snapshot()
			outcome{state: "found", needs: "driver toolkit", restart: "owner", seen: "not known without root"}.check(t, s.gpu(t, shell, false, "look"))
			outcome{state: "unavailable", reason: "needs_root"}.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			if changed := changedFiles(before, s.snapshot()); len(changed) > 0 || len(s.Did) > 0 {
				t.Errorf("changed %v %v", changed, s.Did)
			}
			s = newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.User, s.Cards = 1000, otherCards })
			outcome{state: "none"}.check(t, s.gpu(t, shell, false, setupArgs(s)...))
		})
	}
}

// Each package that brings a driver, or a part of one, shows that a driver is there; the packages that only use one do
// not (machine.md §7.3).
func TestGPUPackagesOfADriver(t *testing.T) {
	for name, driver := range map[string]bool{
		"nvidia-driver-535": true, "nvidia-headless-535-server": true, "nvidia-utils-470": true, "nvidia-kernel-common-550": true,
		"nvidia-dkms-550-open": true, "nvidia-open-590": true, "libnvidia-compute-535": true, "cuda-drivers": true, "cuda-drivers-580": true,
		"linux-modules-nvidia-535-server-generic": true, "linux-objects-nvidia-535-server-6.8.0-155-generic": true,
		"nvidia-container-toolkit": false, "libnvidia-container1": false, "nvidia-cuda-toolkit": false, "nvidia-cuda-dev": false, "nvidia-prime": false,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.Packages[name] = pkg{Status: "installed"} })
			if got := s.gpu(t, "sh", false, "look"); (got["gpu_reason"] == "driver_broken") != driver {
				t.Errorf("%s: %s %s", name, got["gpu_state"], got["gpu_reason"])
			}
		})
	}
}

// Without a GPU nothing asks apt or Docker (machine.md §7.1).
func TestGPUNoneAsksNobody(t *testing.T) {
	s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.Cards = otherCards })
	s.gpu(t, "sh", false, setupArgs(s)...)
	calls, err := os.ReadFile(s.file("calls.log"))
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`(?m)^(apt|docker|nvidia-ctk|modprobe|systemctl)`).Match(calls) {
		t.Errorf("without a GPU gpu.sh ran:\n%s", calls)
	}
}

// Who may restart the server (machine.md §7.3): Lunafold only where it is new and nobody uses it.
func TestGPUNewAndUnused(t *testing.T) {
	nginx := `LISTEN 0      511          0.0.0.0:80         0.0.0.0:*    users:(("nginx",pid=2101,fd=6),("nginx",pid=2100,fd=6))`
	for _, c := range []struct {
		name, seen string
		args       []string
		edit       func(*gpuServer)
	}{
		{"new and unused", "", nil, nil},
		{"up for an hour", "", nil, func(s *gpuServer) { s.Up = 3600.9 }},
		{"up for more than an hour", "up 61 minutes", nil, func(s *gpuServer) { s.Up = 61*60 + 5 }},
		{"up for hours", "up 5 hours", nil, func(s *gpuServer) { s.Up = 5*3600 + 100 }},
		{"up for days", "up 12 days", nil, func(s *gpuServer) { s.Up = 12*86400 + 4000 }},
		{"started before", "restarted before", nil, func(s *gpuServer) { s.Boots = 3 }},
		{"nobody knows since when", "not known: how long it is up", nil, func(s *gpuServer) { s.Up = -1 }},
		{"no journal", "not known: earlier starts", nil, func(s *gpuServer) { s.Broken["journalctl"] = "No journal files were found." }},
		{"a journal that a start forgets", "not known: earlier starts", nil, func(s *gpuServer) { must(os.Remove(s.root("var/log/journal"))) }},
		{"a container", "container postgres", nil, func(s *gpuServer) { s.Docker.Running = append(s.Docker.Running, "postgres") }},
		{"Lunafold's own container has another name", "", []string{"--container", "luna"}, func(s *gpuServer) { s.Docker.Running = []string{"luna"} }},
		{"Lunafold's own container has work in it", "container lunafold-machine", []string{"--container", ""}, nil},
		{"Docker does not answer", "not known: containers", nil, func(s *gpuServer) { s.Docker.Kind = "down" }},
		{"another login", "login ada", nil, func(s *gpuServer) { s.Logins = append(s.Logins, login{"7", "user", "ada"}) }},
		{"the login of an install that ended since", "", []string{"--login", "7"}, func(s *gpuServer) { s.Logins = append(s.Logins, login{"7", "user", "ada"}) }},
		{"another login beside that one", "login ada", []string{"--login", "9"}, func(s *gpuServer) { s.Logins = append(s.Logins, login{"7", "user", "ada"}) }},
		{"systemd's own session", "", nil, func(s *gpuServer) { s.Logins = append(s.Logins, login{"8", "manager", "ubuntu"}) }},
		{"logind does not answer", "not known: logins", nil, func(s *gpuServer) { s.Broken["loginctl"] = "Failed to connect to bus: No such file or directory" }},
		{"a program on a port", "nginx on port 80", nil, func(s *gpuServer) {
			s.Ports = append(s.Ports, nginx, strings.Replace(nginx, "0.0.0.0:80 ", "[::]:80", 1))
		}},
		{"a port that no program has", "a program on port 2049", nil, func(s *gpuServer) {
			s.Ports = append(s.Ports, "LISTEN 0      64           0.0.0.0:2049       0.0.0.0:*")
		}},
		{"ss does not answer", "not known: open ports", nil, func(s *gpuServer) { s.Broken["ss"] = "Cannot open netlink socket" }},
		{"the startup script has left a program", "startup script", nil, func(s *gpuServer) { s.Startup = "cloud-final.service" }},
		{"the startup script of 26.04 has", "startup script", nil, func(s *gpuServer) { s.Startup = "cloud-init-main.service" }},
		{"Google's startup script still runs", "startup script", nil, func(s *gpuServer) { s.Startup = "google-startup-scripts.service" }},
		{"all of it", "up 2 days, restarted before, container postgres, login ada, nginx on port 80, startup script", nil, func(s *gpuServer) {
			s.Up, s.Boots, s.Startup = 2*86400, 4, "cloud-final.service"
			s.Docker.Running, s.Logins, s.Ports = append(s.Docker.Running, "postgres"), append(s.Logins, login{"7", "user", "ada"}), append(s.Ports, nginx)
		}},
	} {
		for _, shell := range gpuShells(t) {
			t.Run(c.name+"/"+shell, func(t *testing.T) {
				t.Parallel()
				s := newGPUServer(t, "noble-virtual-old", c.edit)
				who := "now"
				if c.seen != "" {
					who = "owner"
				}
				outcome{state: "found", needs: "driver toolkit", restart: who, seen: c.seen}.check(t, s.gpu(t, shell, false, append([]string{"look"}, c.args...)...))
				outcome{state: "restart", restart: who, seen: c.seen, kernel: "6.8.0-155-generic"}.check(t, s.gpu(t, shell, false, append(setupArgs(s), c.args...)...))
			})
		}
	}
}

// After the owner's restart setup goes on where it stopped, and a driver that still does not run asks for no other one.
func TestGPUGoesOnAfterTheRestart(t *testing.T) {
	for _, shell := range gpuShells(t) {
		t.Run(shell, func(t *testing.T) {
			for _, plans := range []string{"jammy-virtual-old", "noble-virtual-old", "resolute-virtual-old"} {
				s := newGPUServer(t, plans, nil)
				if got := s.gpu(t, shell, false, setupArgs(s)...); got["gpu_state"] != "restart" {
					t.Fatalf("%s: %v", plans, got)
				}
				s.restart()
				s.change(func(s *gpuServer) { s.Did = nil })
				readyL4.check(t, s.gpu(t, shell, false, setupArgs(s)...))
				s.checkDid(t, []string{"run nvidia-cdi"})
			}
			// The toolkit does not come before the restart, and does after it.
			s := newGPUServer(t, "noble-virtual-old", func(s *gpuServer) { s.Toolkit = "offline" })
			outcome{state: "restart", restart: "now", kernel: "6.8.0-155-generic"}.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			s.restart()
			s.change(func(s *gpuServer) { s.Toolkit, s.Did = "", nil })
			readyL4.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			s.checkDid(t, steps(adds, proves))

			// Ubuntu updates Lunafold's own driver: its libraries are new and the old module still runs.
			s = newGPUServer(t, "noble-virtual-new", nil)
			readyL4.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			s.change(func(s *gpuServer) { s.Library, s.Did = "580.201.03", nil })
			for _, args := range [][]string{{"look"}, setupArgs(s), {"look"}} {
				outcome{state: "restart", restart: "now"}.check(t, s.gpu(t, shell, false, args...))
			}
			s.checkDid(t, nil)
			s.restart()
			readyL4.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			// Only the libraries are new: a restart would start the same module again, so none is asked for.
			s.change(func(s *gpuServer) { s.Library, s.OnDisk = "580.205.01", s.Module })
			for _, args := range [][]string{{"look"}, setupArgs(s), {"look"}} {
				outcome{state: "unavailable", reason: "driver_failed", detail: "Failed to initialize NVML: Driver/library version mismatch"}.check(t, s.gpu(t, shell, false, args...))
			}

			// nouveau left the card so that only a restart brings it back.
			s = newGPUServer(t, "resolute-virtual-new", func(s *gpuServer) { s.Reset = true })
			outcome{state: "restart", restart: "now"}.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			s.restart()
			s.change(func(s *gpuServer) { s.Did = nil })
			readyL4.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			s.checkDid(t, []string{"run nvidia-cdi"})

			for _, c := range []struct {
				detail, kernel string
				edit           func(*gpuServer)
			}{
				{"No such device…", "", func(s *gpuServer) { s.Refuses = "No such device" }},
				{"nouveau does not let go of the GPU", "", func(s *gpuServer) { s.Stuck, s.Stays = true, true }},
				{"Linux 6.8.0-136-generic has no module nvidia", "6.8.0-155-generic", func(s *gpuServer) { s.SameKernel = true }},
			} {
				s = newGPUServer(t, "noble-virtual-old", c.edit)
				if got := s.gpu(t, shell, false, setupArgs(s)...); got["gpu_state"] != "restart" {
					t.Fatalf("before the restart: %v", got)
				}
				s.restart()
				s.change(func(s *gpuServer) { s.Did = nil })
				for range 2 {
					outcome{state: "unavailable", reason: "driver_failed", detail: "…", kernel: c.kernel}.check(t, s.gpu(t, shell, false, "look"))
					outcome{state: "unavailable", reason: "driver_failed", detail: c.detail, kernel: c.kernel}.check(t, s.gpu(t, shell, false, setupArgs(s)...))
				}
				s.checkDid(t, nil)
			}
		})
	}
}

// An install that was cut off, as by a power cut, is finished with the same packages by the next setup, and with new ones
// where the archive does not have them any more. A package that was cut at the end of its unpacking is installed again
// first: dpkg does not finish it, and until then every job of apt's on the server fails.
func TestGPUFinishesACutInstall(t *testing.T) {
	for _, shell := range gpuShells(t) {
		for _, c := range [][2]string{{"6.8.0-155-generic", "cut"}, {"6.8.0-155-generic", "cut unpacked"}, {"6.8.0-154-generic", "cut"}} {
			asked, fate := c[0], c[1]
			t.Run(shell+"/"+asked+", "+fate, func(t *testing.T) {
				s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.Install = fate })
				if err := s.command(shell, gpuScript, setupArgs(s)...).Run(); err == nil {
					t.Fatal("the first setup was not cut off")
				}
				s.read()
				s.checkDid(t, []string{"update", "install @noble-virtual-new.running"})
				state := s.root("var/lib/lunafold/gpu/state")
				b, err := os.ReadFile(state)
				must(err)
				must(os.WriteFile(state, []byte(strings.Replace(string(b), s.Kernel, asked, 1)), 0o644))
				outcome{state: "found", needs: "driver toolkit", restart: "now"}.check(t, s.gpu(t, shell, false, "look"))
				readyL4.check(t, s.gpu(t, shell, false, setupArgs(s)...))
				if installs := strings.Count(strings.Join(s.Did, "\n"), "install linux-modules-nvidia-580-server-open-6.8.0-155-generic"); installs != 2 {
					t.Errorf("the second setup did not finish the first one's install: %v", s.Did)
				}
				s.wholePackages(t, fate)
			})
		}
		// With a new kernel all of its packages come, as in the setup that nothing cut.
		t.Run(shell+"/a new kernel", func(t *testing.T) {
			want := outcome{state: "restart", restart: "now", kernel: "6.8.0-155-generic"}
			whole := newGPUServer(t, "noble-virtual-old", nil)
			want.check(t, whole.gpu(t, shell, false, setupArgs(whole)...))
			s := newGPUServer(t, "noble-virtual-old", func(s *gpuServer) { s.Install = "cut" })
			if err := s.command(shell, gpuScript, setupArgs(s)...).Run(); err == nil {
				t.Fatal("the first setup was not cut off")
			}
			want.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			if !reflect.DeepEqual(s.Packages, whole.Packages) {
				t.Errorf("the packages are %v, want %v", s.Packages, whole.Packages)
			}
		})
		// The toolkit's too: until dpkg has ended the cut job, apt refuses every other one, the owner's as well. dpkg waits
		// for no lock by itself.
		for _, fate := range []string{"cut", "cut unpacked", "cut late"} { // late: nvidia-ctk is there, and the last package is not
			t.Run(shell+"/the toolkit, "+fate, func(t *testing.T) {
				s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Toolkit, s.DpkgLocked = fate, 3 })
				if err := s.command(shell, gpuScript, setupArgs(s)...).Run(); err == nil {
					t.Fatal("the first setup was not cut off")
				}
				s.read()
				s.checkDid(t, adds)
				if !s.Interrupted {
					t.Fatal("dpkg was not cut off")
				}
				readyL4.check(t, s.gpu(t, shell, false, setupArgs(s)...))
				s.wholePackages(t, fate)
				if s.Packages["nvidia-container-toolkit"].Status != "installed" || s.Clock < 3 {
					t.Errorf("the toolkit's last package is %q, after a wait of %d s", s.Packages["nvidia-container-toolkit"].Status, s.Clock)
				}
			})
		}
	}
}

// wholePackages checks that a setup finished every package, and installed one again only where dpkg wanted that.
func (s *gpuServer) wholePackages(t *testing.T, fate string) {
	t.Helper()
	for name, p := range s.Packages {
		if strings.HasPrefix(p.Status, "half") || p.Status == "unpacked" {
			t.Errorf("%s is still %s", name, p.Status)
		}
	}
	want := 0
	if fate == "cut unpacked" {
		want = 1
	}
	if again := strings.Count(strings.Join(s.Did, "\n")+"\n", " again\n"); again != want {
		t.Errorf("%d packages were installed again, want %d: %v", again, want, s.Did)
	}
}

// An update of Ubuntu's brought a kernel without Lunafold's driver, and the server has started it: the module package of
// the old kernel takes no newer driver, so apt kept the driver back (D-531). The next setup brings it back, also when the
// first try fails, and takes out that one package.
func TestGPUAfterAnUpdateWithoutTheDriver(t *testing.T) {
	for _, shell := range gpuShells(t) {
		t.Run(shell, func(t *testing.T) {
			s := newGPUServer(t, "noble-virtual-lost", func(s *gpuServer) { lostDriver(s); s.Install = "download" })
			found := outcome{state: "found", needs: "driver", restart: "now"}
			found.check(t, s.gpu(t, shell, false, "look"))
			outcome{state: "unavailable", reason: "no_network", detail: "Failed to fetch…"}.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			s.change(func(s *gpuServer) { s.Install, s.Did = "", nil })
			found.check(t, s.gpu(t, shell, false, "look"))
			readyL4.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			s.checkDid(t, steps([]string{"update", "install @noble-virtual-lost.again", auto + "6.8.0-163-generic"}, loads, proves))
			if p, ok := s.Packages["linux-modules-nvidia-580-server-open-6.8.0-149-generic"]; ok {
				t.Errorf("the module package that held the driver back is still %s", p.Status)
			}
			if _, err := os.Stat(s.root("var/run/reboot-required")); err == nil {
				t.Error("Ubuntu asks for a restart, and the driver runs without one")
			}
		})
	}
}

// lostDriver gives a server the driver that an earlier setup installed for a kernel that does not run any more.
func lostDriver(s *gpuServer) {
	withToolkit(s)
	s.Library = "580.178.04"
	s.program("nvidia-smi")
	for _, name := range strings.Fields("libnvidia-cfg1-580-server libnvidia-compute-580-server nvidia-compute-utils-580-server nvidia-headless-no-dkms-580-server-open nvidia-kernel-common-580-server nvidia-kernel-source-580-server-open nvidia-utils-580-server") {
		s.Packages[name] = pkg{Status: "installed", Version: "580.178.04-0ubuntu0.24.04.1"}
	}
	const modules, version = "linux-modules-nvidia-580-server-open-", "6.8.0-149.149"
	s.Packages[modules+"generic"] = pkg{Status: "installed", Version: version}
	s.unpack(modules+"6.8.0-149-generic", version)
	s.write("var/lib/lunafold/gpu/state", "packages="+modules+"generic="+version+" "+modules+"6.8.0-149-generic nvidia-headless-no-dkms-580-server-open nvidia-utils-580-server\n"+
		"in=yes\nasked=5f1c0f6e-1111-4c6e-9d4e-2b8f3c1d0a77\ntoolkit=\ndocker=\n")
	must(os.RemoveAll(s.root("run"))) // the server has started again since
	must(os.MkdirAll(s.root("run"), 0o755))
}

// Another job of a new server, such as its provider's, brings a driver while setup waits for apt's lists or for dpkg. That
// one stays the only driver (D-531).
func TestGPUAnotherJobBringsADriver(t *testing.T) {
	for _, shell := range gpuShells(t) {
		for lock, did := range map[string][]string{"lists": {"update"}, "dpkg": {"update", "install @noble-virtual-new.running"}} {
			for says, want := range map[string]outcome{"": readyL4, smiNotLoaded: {state: "unavailable", reason: "driver_broken", detail: "NVIDIA-SMI has failed…"}} {
				t.Run(shell+"/"+lock+"/"+want.state, func(t *testing.T) {
					s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.Other, s.Locked, s.SMI = lock, 2, says })
					foundL4.check(t, s.gpu(t, shell, false, "look"))
					want.check(t, s.gpu(t, shell, false, setupArgs(s)...))
					if want.state == "ready" {
						s.checkDid(t, steps(did, adds, proves))
					} else {
						s.checkDid(t, did)
					}
					if s.Packages["nvidia-utils-580-server"].Status != "" {
						t.Error("Ubuntu's driver was installed over the one that came")
					}
					if state, _ := os.ReadFile(s.root("var/lib/lunafold/gpu/state")); strings.Contains(string(state), "nvidia-utils") {
						t.Errorf("Lunafold takes the driver that came for its own:\n%s", state)
					}
				})
			}
		}
	}
}

// An update that needs a restart keeps asking for it: one that was there before, one that another job brings while setup
// waits, and a new kernel where only linux-base asks for it.
func TestGPUKeepsAnothersRestart(t *testing.T) {
	asks := func(s *gpuServer) {
		t.Helper()
		if _, err := os.Stat(s.root("var/run/reboot-required")); err != nil {
			t.Errorf("Ubuntu does not ask for the restart any more: %v", err)
		}
	}
	s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.kernelAsks(s.Kernel) })
	readyL4.check(t, s.gpu(t, "sh", false, setupArgs(s)...))
	asks(s)

	s = newGPUServer(t, "noble-aws-1018", func(s *gpuServer) { s.NoUnattended = true })
	outcome{state: "ready", mode: "nvidia-cdi", kernel: "7.0.0-1021-aws"}.check(t, s.gpu(t, "sh", false, setupArgs(s)...))
	asks(s)

	s = newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.Install = "wait" })
	setup := s.command("sh", gpuScript, setupArgs(s)...)
	must(setup.Start())
	s.waitsFor(t, "waits")
	s.asksForRestart("libc6")
	must(os.WriteFile(s.file("go"), nil, 0o644))
	must(setup.Wait())
	asks(s)
}

// A setup that does not end does not hold the next one for ever.
func TestGPUAnotherSetupThatDoesNotEnd(t *testing.T) {
	s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.Install = "wait" })
	first := s.command("sh", gpuScript, setupArgs(s)...)
	must(first.Start())
	s.waitsFor(t, "waits")
	s.script = quicker(t, "gpuAptLockWaitS=1")
	outcome{state: "unavailable", reason: "install_failed", detail: "another setup of it does not end"}.check(t, s.gpu(t, "sh", false, setupArgs(s)...))
	must(os.WriteFile(s.file("go"), nil, 0o644))
	must(first.Wait())
}

// A lost connection does not stop the package job: it ends, and the next setup finds the driver there.
func TestGPULosesItsConnection(t *testing.T) {
	for _, shell := range gpuShells(t) {
		t.Run(shell, func(t *testing.T) {
			s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.Install = "wait" })
			cmd := s.command(shell, gpuScript, setupArgs(s)...)
			out, err := cmd.StdoutPipe()
			must(err)
			errOut, err := cmd.StderrPipe()
			must(err)
			must(cmd.Start())
			s.waitsFor(t, "waits")
			must(out.Close())
			must(errOut.Close())
			must(syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP))
			must(os.WriteFile(s.file("go"), nil, 0o644))
			_ = cmd.Wait()
			for deadline := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
				s.read()
				if s.Packages["nvidia-utils-580-server"].Status == "installed" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the lost connection stopped the package job: %v", s.Packages)
				}
			}
			readyL4.check(t, s.gpu(t, shell, false, setupArgs(s)...))
		})
	}
}

// waitsForCalls waits until a stand-in was called so many times with a line.
func (s *gpuServer) waitsForCalls(t *testing.T, line string, times int) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(5 * time.Millisecond) {
		calls, err := os.ReadFile(s.file("calls.log"))
		if err == nil && strings.Count("\n"+string(calls), "\n"+line+"\n") >= times {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("not %d times %s after two minutes; the calls:\n%s", times, line, calls)
		}
	}
}

func (s *gpuServer) waitsFor(t *testing.T, file string) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(s.file(file)); err == nil {
			return
		}
		if time.Now().After(deadline) {
			calls, _ := os.ReadFile(s.file("calls.log"))
			t.Fatalf("no %s after two minutes; the calls:\n%s", file, calls)
		}
	}
}

// quicker is a copy of gpu.sh with other numbers.
func quicker(t *testing.T, numbers ...string) string {
	t.Helper()
	b, err := os.ReadFile(gpuScript)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, number := range numbers {
		name, _, _ := strings.Cut(number, "=")
		text = regexp.MustCompile("(?m)^"+name+"=.*$").ReplaceAllString(text, number)
	}
	script := filepath.Join(t.TempDir(), "gpu.sh")
	must(os.WriteFile(script, []byte(text), 0o644))
	return script
}

// A setup that is killed at any of its calls, before or after the call has done its work, is finished by the next one:
// the outcome, the packages and Docker's settings are those of a setup that nothing cut. On Ubuntu 24.04 each different
// call is tried, elsewhere some.
func TestGPUCutAnywhere(t *testing.T) {
	oldDocker := func(s *gpuServer) {
		withDriver(s)
		s.write("etc/docker/daemon.json", "{\"log-driver\": \"local\"}\n")
		s.Docker.Version, s.Docker.CDI = "27.5.1", false
	}
	every := 7
	if os.Getenv("GPU_TEST_INSIDE") == "24.04" {
		every = 1
	}
	script := quicker(t, "gpuDockerWaitS=2")
	for _, c := range []struct {
		name, plans string
		edit        func(*gpuServer)
		end         outcome
	}{
		{"the driver and the toolkit", "resolute-virtual-new", nil, readyL4},
		{"a new kernel", "noble-virtual-old", nil, outcome{state: "restart", restart: "now", kernel: "6.8.0-155-generic"}},
		{"a card that only a restart brings back", "resolute-virtual-new", func(s *gpuServer) { s.Reset = true }, outcome{state: "restart", restart: "now"}},
		{"a kernel that came without the driver", "noble-virtual-lost", lostDriver, readyL4},
		{"Docker's settings", "noble-virtual-new", oldDocker, outcome{state: "ready", mode: "nvidia-runtime"}},
		{"Docker's settings, which it does not take", "noble-virtual-new", func(s *gpuServer) { oldDocker(s); s.Docker.Deaf = true },
			outcome{state: "unavailable", reason: "docker_failed", detail: "it does not list the runtime nvidia"}},
	} {
		server := func(t *testing.T, cut int) *gpuServer {
			s := newGPUServer(t, c.plans, func(s *gpuServer) {
				if c.edit != nil {
					c.edit(s)
				}
				s.CutAt = cut
			})
			s.script = script
			return s
		}
		t.Run(c.name, func(t *testing.T) {
			whole := server(t, 0)
			c.end.check(t, whole.gpu(t, "sh", false, setupArgs(whole)...))
			settings, _ := os.ReadFile(whole.root("etc/docker/daemon.json"))
			calls, err := os.ReadFile(whole.file("calls.log"))
			must(err)
			different := map[string]bool{}
			for i, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
				if different[line] {
					continue
				}
				if different[line] = true; len(different)%every != 0 {
					continue
				}
				for _, cut := range []int{i + 1, -i - 1} {
					t.Run(strconv.Itoa(cut), func(t *testing.T) {
						t.Parallel()
						s := server(t, cut)
						_ = s.command("sh", script, setupArgs(s)...).Run()
						c.end.check(t, s.gpu(t, "sh", false, setupArgs(s)...))
						if !reflect.DeepEqual(s.Packages, whole.Packages) {
							t.Errorf("the packages are %v, want %v", s.Packages, whole.Packages)
						}
						if got, _ := os.ReadFile(s.root("etc/docker/daemon.json")); string(got) != string(settings) || s.Docker.Kind != "" {
							t.Errorf("daemon.json is %q, want %q; Docker is %q", got, settings, s.Docker.Kind)
						}
						if t.Failed() {
							calls, _ := os.ReadFile(s.file("calls.log"))
							t.Logf("cut at %s\n%s\n%s", line, strings.Join(s.Did, "\n"), calls)
						}
					})
				}
			}
		})
	}
}

// apt can outlive a setup that was killed. The next setup waits for it, and then takes what it brought.
func TestGPUAptOutlivesASetup(t *testing.T) {
	s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.Install = "wait" })
	first := s.command("sh", gpuScript, setupArgs(s)...)
	must(first.Start())
	s.waitsFor(t, "waits")
	must(first.Process.Kill())
	_ = first.Wait()
	second := s.command("sh", gpuScript, setupArgs(s)...)
	var out, errOut bytes.Buffer
	second.Stdout, second.Stderr = &out, &errOut
	must(second.Start())
	s.waitsForCalls(t, "flock -w 1800 9", 2)
	must(os.WriteFile(s.file("go"), nil, 0o644))
	if err := second.Wait(); err != nil {
		t.Fatalf("%v: %s", err, errOut.String())
	}
	s.read()
	readyL4.check(t, s.answer(t, out.String(), errOut.String(), false))
}

// Another package job, as a new server's first update, is waited for; one that never ends is not waited for longer than
// gpuAptLockWaitS, and then the lists that are there decide.
func TestGPUWaitsForAPackageJob(t *testing.T) {
	for _, shell := range gpuShells(t) {
		t.Run(shell, func(t *testing.T) {
			s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.Locked, s.Downloading = 7, 3 })
			readyL4.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			s.checkDid(t, allNew)
			if s.Clock < 10 {
				t.Errorf("it waited %d s for ten locks", s.Clock)
			}
			s = newGPUServer(t, "noble-virtual-old", func(s *gpuServer) { s.Downloading, s.Numbers["gpuAptLockWaitS"] = 9, "5" })
			s.script = quicker(t, "gpuAptLockWaitS=5")
			outcome{state: "unavailable", reason: "install_failed", detail: "Could not get lock /var/cache/apt/archives/lock…"}.check(t, s.gpu(t, shell, false, setupArgs(s)...))

			// Somebody's apt waits for an answer and keeps dpkg's lock. apt waits for that lock itself, so it is asked once.
			s = newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.Held, s.Numbers["gpuAptLockWaitS"] = true, "5" })
			s.script = quicker(t, "gpuAptLockWaitS=5")
			outcome{state: "unavailable", reason: "install_failed", detail: "Unable to acquire the dpkg frontend lock (/var/lib/dpkg/lock-frontend) is another process using it"}.
				check(t, s.gpu(t, shell, false, setupArgs(s)...))
			if s.Clock != 5 {
				t.Errorf("it waited %d s for a lock that nobody lets go of, want 5", s.Clock)
			}

			for _, noLists := range []bool{false, true} {
				s = newGPUServer(t, "noble-virtual-new", func(s *gpuServer) {
					s.Locked, s.NoLists, s.Numbers["gpuAptLockWaitS"] = 6, noLists, "5" // once, and after each of five seconds
				})
				s.script = quicker(t, "gpuAptLockWaitS=5")
				want := readyL4
				if noLists {
					want = outcome{state: "unavailable", reason: "no_network", detail: "Could not get lock…"}
				}
				want.check(t, s.gpu(t, shell, false, setupArgs(s)...))
				if s.Clock != 5 || s.Locked != 0 {
					t.Errorf("it waited %d s, want 5, and %d of the locks are left", s.Clock, s.Locked)
				}
			}
		})
	}
}

// Two setups at once: the second waits for the first and changes nothing.
func TestGPUTwoAtOnce(t *testing.T) {
	for _, shell := range gpuShells(t) {
		t.Run(shell, func(t *testing.T) {
			s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { s.Install = "wait" })
			type end struct {
				out, err bytes.Buffer
				cmd      *exec.Cmd
			}
			start := func() *end {
				e := &end{cmd: s.command(shell, gpuScript, setupArgs(s)...)}
				e.cmd.Stdout, e.cmd.Stderr = &e.out, &e.err
				must(e.cmd.Start())
				return e
			}
			first := start()
			s.waitsFor(t, "waits")
			second := start()
			s.waitsForCalls(t, "flock -w 1800 9", 2)
			must(os.WriteFile(s.file("go"), nil, 0o644))
			for _, e := range []*end{first, second} {
				if err := e.cmd.Wait(); err != nil {
					t.Fatalf("%v: %s", err, e.err.String())
				}
			}
			s.read()
			readyL4.check(t, s.answer(t, first.out.String(), first.err.String(), false))
			readyL4.check(t, s.answer(t, second.out.String(), second.err.String(), false))
			s.checkDid(t, append(slices.Clone(allNew), "run nvidia-cdi"))
		})
	}
}

// NVIDIA's repository: the files of NVIDIA's own guide, with the key that is part of gpu.sh; a source that is there
// stays the only one; and the files go again when the packages do not come (machine.md §7.5).
func TestGPUToolkitRepository(t *testing.T) {
	const list, key = "etc/apt/sources.list.d/nvidia-container-toolkit.list", "usr/share/keyrings/nvidia-container-toolkit-keyring.gpg"
	const source = "deb [signed-by=/usr/share/keyrings/nvidia-container-toolkit-keyring.gpg] https://nvidia.github.io/libnvidia-container/stable/deb/$(ARCH) /\n"
	read := func(s *gpuServer, p string) string {
		b, err := os.ReadFile(s.root(p))
		if err != nil {
			return ""
		}
		return string(b)
	}
	for _, shell := range gpuShells(t) {
		t.Run(shell, func(t *testing.T) {
			s := newGPUServer(t, "noble-virtual-new", withDriver)
			readyL4.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			if got := strings.ReplaceAll(read(s, list), s.file("root"), ""); got != source {
				t.Errorf("%s:\n%s\nwant\n%s", list, got, source)
			}
			if got := keyFingerprints(t, []byte(read(s, key))); !reflect.DeepEqual(got, []string{"C95B321B61E88C1809C4F759DDCAE044F796ECB0"}) {
				t.Errorf("the key file has the keys %v", got)
			}
			for _, p := range []string{list, key} {
				if m := mode(t, s.root(p)); m != 0o644 {
					t.Errorf("%s has the mode %o", p, m)
				}
			}

			for _, fate := range []string{"offline", "download", "dpkg"} {
				s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) { withDriver(s); s.Toolkit = fate })
				s.gpu(t, shell, false, setupArgs(s)...)
				if read(s, list)+read(s, key) != "" {
					t.Errorf("%s: the files of NVIDIA's repository are left", fate)
				}
			}

			for _, there := range []string{"etc/apt/sources.list.d/nvidia.sources", "etc/apt/sources.list"} {
				own := "Types: deb\nURIs: https://nvidia.github.io/libnvidia-container/stable/deb/amd64\nSuites: /\nSigned-By: /etc/apt/keyrings/nvidia.gpg\n"
				s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) {
					withDriver(s)
					s.write(there, own)
					s.ToolkitKnown = true
				})
				readyL4.check(t, s.gpu(t, shell, false, setupArgs(s)...))
				if read(s, list)+read(s, key) != "" || read(s, there) != own {
					t.Errorf("%s is there, and gpu.sh added a source of its own", there)
				}
			}

			// A list or a key of that name that names another place is the owner's: a mirror, the experimental packages, or
			// NVIDIA's own guide of 2022. It is used, and never written or removed.
			for _, own := range []string{
				"deb [signed-by=/" + key + "] https://mirror.lab.example/libnvidia-container/stable/deb/$(ARCH) /\n",
				"#deb [signed-by=/" + key + "] https://nvidia.github.io/libnvidia-container/stable/deb/$(ARCH) /\ndeb [signed-by=/" + key + "] https://nvidia.github.io/libnvidia-container/experimental/deb/$(ARCH) /\n",
				"deb [signed-by=/" + key + "] https://nvidia.github.io/libnvidia-container/stable/ubuntu18.04/$(ARCH) /\n",
				"", // only the key
			} {
				for _, fate := range []string{"", "download", "offline"} {
					s := newGPUServer(t, "noble-virtual-new", func(s *gpuServer) {
						withDriver(s)
						s.Toolkit = fate
						s.write(key, "the owner's key")
						if own != "" {
							s.write(list, own)
						}
					})
					got := s.gpu(t, shell, false, setupArgs(s)...)
					if (got["gpu_state"] == "ready") != (fate == "") {
						t.Errorf("%q, %q: %s %s", own, fate, got["gpu_state"], got["gpu_detail"])
					}
					if read(s, key) != "the owner's key" || own != "" && read(s, list) != own || own == "" && fate != "" && read(s, list) != "" {
						t.Errorf("%q, %q: the owner's list is now %q and his key %q", own, fate, read(s, list), read(s, key))
					}
				}
			}
		})
	}
}

// keyFingerprints are the fingerprints of the primary keys in a file of OpenPGP packets (RFC 4880, version 4 keys).
func keyFingerprints(t *testing.T, b []byte) []string {
	t.Helper()
	var keys []string
	for len(b) > 0 {
		if b[0]&0x80 == 0 {
			t.Fatalf("not an OpenPGP packet: %x", b[0])
		}
		var tag, size, header int
		if b[0]&0x40 == 0 { // the old format, which NVIDIA's key has
			tag = int(b[0]>>2) & 15
			switch b[0] & 3 {
			case 0:
				size, header = int(b[1]), 2
			case 1:
				size, header = int(binary.BigEndian.Uint16(b[1:])), 3
			case 2:
				size, header = int(binary.BigEndian.Uint32(b[1:])), 5
			default:
				t.Fatal("a packet without a length")
			}
		} else {
			t.Fatal("a packet in the new format, which NVIDIA's key does not use")
		}
		body := b[header : header+size]
		if tag == 6 {
			sum := sha1.Sum(append(binary.BigEndian.AppendUint16([]byte{0x99}, uint16(len(body))), body...))
			keys = append(keys, strings.ToUpper(hex.EncodeToString(sum[:])))
		}
		b = b[header+size:]
	}
	return keys
}

// An older Docker's settings: the owner's stay, a copy is kept, and they are back when Docker refuses the new ones.
func TestGPUDockerSettings(t *testing.T) {
	const file = "etc/docker/daemon.json"
	const own = "{\n  \"log-driver\": \"local\"\n}\n"
	old := func(edit func(*gpuServer)) func(*gpuServer) {
		return func(s *gpuServer) {
			withDriver(s)
			s.Docker.Version, s.Docker.CDI = "27.5.1", false
			edit(s)
		}
	}
	for _, shell := range gpuShells(t) {
		t.Run(shell, func(t *testing.T) {
			s := newGPUServer(t, "noble-virtual-new", old(func(s *gpuServer) {
				s.write("etc/docker/own.json", own)
				s.link("own.json", file)
			}))
			outcome{state: "ready", mode: "nvidia-runtime"}.check(t, s.gpu(t, shell, false, setupArgs(s)...))
			if s.Clock > 0 {
				t.Errorf("it waited %d s for a list that this Docker does not have", s.Clock)
			}
			if to, err := os.Readlink(s.root(file)); to != "own.json" {
				t.Errorf("daemon.json does not lead to own.json any more: %q %v", to, err)
			}
			b, err := os.ReadFile(s.root(file))
			if err != nil || !s.configured() || !strings.Contains(string(b), `"log-driver": "local"`) || strings.Contains(string(b), "default-runtime") {
				t.Errorf("daemon.json: %s %v", b, err)
			}
			if b, err := os.ReadFile(s.root("var/lib/lunafold/gpu/daemon.json.before")); string(b) != own {
				t.Errorf("the copy of daemon.json: %q %v", b, err)
			}
			refuses := func(s *gpuServer) { s.Docker.Refuses = true }
			deaf := func(s *gpuServer) { s.Docker.Deaf = true }
			for i, c := range []struct {
				before, detail string
				edit           func(*gpuServer)
			}{
				{own, "the following directives dont match any configuration option…", refuses}, {"", "the following directives dont match any configuration option…", refuses},
				{own, "it does not list the runtime nvidia", deaf}, {"", "it does not list the runtime nvidia", deaf},
				{"{ not JSON\n", "unable to load config for runtime docker…", func(*gpuServer) {}},
			} {
				s := newGPUServer(t, "noble-virtual-new", old(func(s *gpuServer) {
					c.edit(s)
					if c.before != "" {
						s.write(file, c.before)
					}
				}))
				outcome{state: "unavailable", reason: "docker_failed", detail: c.detail}.check(t, s.gpu(t, shell, false, setupArgs(s)...))
				if b, err := os.ReadFile(s.root(file)); string(b) != c.before || c.before == "" && !os.IsNotExist(err) {
					t.Errorf("%d: daemon.json is %q %v, want %q", i, b, err, c.before)
				}
				if left, _ := filepath.Glob(s.root("etc/docker/*.lunafold")); len(left) > 0 {
					t.Errorf("%d: a copy of the settings is left: %v", i, left)
				}
			}
		})
	}
}

// What gpu.sh leaves (machine.md §7.8).
func TestGPULeaves(t *testing.T) {
	s := newGPUServer(t, "noble-virtual-old", func(s *gpuServer) { s.Docker.CDI = false })
	s.gpu(t, "sh", false, setupArgs(s)...)
	s.restart()
	s.gpu(t, "sh", false, setupArgs(s)...)
	folder := s.root("var/lib/lunafold/gpu")
	if m := mode(t, folder); m != 0o755 {
		t.Errorf("the folder has the mode %o", m)
	}
	files, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !slices.Contains([]string{"state", "changes.txt", "setup.log", "daemon.json.before", "lock"}, f.Name()) {
			t.Errorf("a file that the contract does not name: %s", f.Name())
		}
	}
	changes, err := os.ReadFile(filepath.Join(folder, "changes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"nvidia-utils-580-server", "nvidia-container-toolkit", "daemon.json", "nvidia-container-toolkit.list"} {
		if !strings.Contains(string(changes), want) {
			t.Errorf("changes.txt does not name %s:\n%s", want, changes)
		}
	}
	if log, err := os.ReadFile(filepath.Join(folder, "setup.log")); err != nil || !strings.Contains(string(log), "Setting up nvidia-utils-580-server") {
		t.Errorf("setup.log: %v\n%s", err, log)
	}
}

// A fault of gpu.sh's own, and a server on which it cannot write, end with an answer too (machine.md §7.1).
func TestGPUAlwaysAnswers(t *testing.T) {
	for detail, edit := range map[string]func(*gpuServer){
		"gpu.sh stopped by mistake": func(s *gpuServer) {
			b, err := os.ReadFile(gpuScript)
			must(err)
			s.script = s.file("gpu.sh")
			must(os.WriteFile(s.script, []byte(strings.Replace(string(b), "\n  recall\n", "\n  recall \"$nosuch\"\n", 1)), 0o644))
		},
		"cannot write /var/lib/lunafold/gpu": func(s *gpuServer) { s.write("var/lib/lunafold", "") },
	} {
		for _, shell := range gpuShells(t) {
			t.Run(detail+"/"+shell, func(t *testing.T) {
				s := newGPUServer(t, "noble-virtual-new", edit)
				out, err := s.command(shell, s.script, setupArgs(s)...).Output()
				if err != nil || !strings.Contains(string(out), "gpu_reason=install_failed\n") || !strings.Contains(string(out), "gpu_detail="+detail+"\n") {
					t.Errorf("%v\n%s", err, out)
				}
				s.read()
				if strings.Contains(strings.Join(s.Did, "\n"), "install") {
					t.Errorf("it changed %v", s.Did)
				}
			})
		}
	}
}

// Wrong arguments end with status 2, ask nobody and answer nothing (machine.md §7.1).
func TestGPUArguments(t *testing.T) {
	check := "--check=" // no such form
	for _, shell := range gpuShells(t) {
		s := newGPUServer(t, "noble-virtual-new", nil)
		for _, args := range [][]string{{}, {"install"}, {"look", "extra"}, {"look", "--image", gpuImage}, {"look", "--server"}, {"look", "--server", ""}, {"look", "--server", "-x"},
			{"look", "--server", "a b"}, {"look", "--server", "x;reboot"}, {"look", "--server", "$(reboot)"}, {"look", "--server", "a\nb"},
			{"look", "--container", "a/b"}, {"look", "--login"}, {"look", "--login", ""}, {"look", "--login", "a b"}, {"look", "--nosuch"}, {"look", check}, {"setup"}, {"setup", "--image"}, {"setup", "--image", ""},
			{"setup", "--image", "a b"}, {"setup", "--image", "a'b"}, {"setup", "--image", gpuImage, "--check", s.file("nosuch.py")}} {
			t.Run(shell+"/"+strings.Join(args, " "), func(t *testing.T) {
				cmd := s.command(shell, gpuScript, args...)
				var out, errOut bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &errOut
				_ = cmd.Run()
				if code := cmd.ProcessState.ExitCode(); code != 2 || out.Len() > 0 || errOut.Len() == 0 {
					t.Errorf("status %d, stdout %q, stderr %q", code, out.String(), errOut.String())
				}
			})
		}
		if calls, err := os.ReadFile(s.file("calls.log")); err == nil {
			t.Errorf("wrong arguments ran:\n%s", calls)
		}
	}
}

// Without --check the small run is the gpu-check.py beside gpu.sh.
func TestGPUCheckBesideIt(t *testing.T) {
	s := newGPUServer(t, "noble-virtual-new", withDriver)
	b, err := os.ReadFile(gpuScript)
	if err != nil {
		t.Fatal(err)
	}
	s.script = s.file("gpu.sh")
	must(os.WriteFile(s.script, b, 0o644))
	readyL4.check(t, s.gpu(t, "sh", false, "setup", "--image", gpuImage))
}

// Names that a server, a container or a program gives itself can carry quotes, line breaks and commands.
func TestGPUHostileNames(t *testing.T) {
	const evil = "x$(reboot)`reboot`\";reboot;'\\n%s\t*|&<>"
	for _, shell := range gpuShells(t) {
		t.Run(shell, func(t *testing.T) {
			s := newGPUServer(t, "noble-virtual-old", func(s *gpuServer) {
				s.Cards[3].PCI = "NVIDIA Corporation AD104GL [" + evil + strings.Repeat("long", 100) + "]"
				s.Cards[3].Name = evil + strings.Repeat("long", 100)
				s.Docker.Running = append(s.Docker.Running, evil)
				s.Logins = append(s.Logins, login{"7", "user", evil})
				s.Ports = append(s.Ports, `LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("`+strings.ReplaceAll(evil, "\"", "")+`",pid=2101,fd=6))`)
			})
			for _, args := range [][]string{{"look"}, setupArgs(s)} {
				got := s.gpu(t, shell, false, args...)
				if !strings.Contains(got["gpu_seen"], "reboot") || !strings.Contains(got["gpu_card"], "reboot") {
					t.Errorf("%v", got)
				}
			}
			s.restart()
			s.change(func(s *gpuServer) { s.Docker.Run = "failed:" + evil })
			outcome{state: "unavailable", reason: "check_failed", detail: "reboot…"}.check(t, s.gpu(t, shell, false, setupArgs(s)...))
		})
	}
}

// gpu.sh also runs as a stream, whole or not at all: a stream that a lost connection cuts off runs no program.
func TestGPUStream(t *testing.T) {
	script, err := os.ReadFile(gpuScript)
	if err != nil {
		t.Fatal(err)
	}
	for _, shell := range gpuShells(t) {
		t.Run(shell, func(t *testing.T) {
			s := newGPUServer(t, "noble-virtual-new", nil)
			stream := func(text string, args ...string) (string, string, error) {
				cmd := s.command(shell, "-s", append([]string{"--"}, args...)...)
				cmd.Stdin = strings.NewReader(text)
				var out, errOut bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &errOut
				err := cmd.Run()
				return out.String(), errOut.String(), err
			}
			lines := strings.SplitAfter(strings.TrimRight(string(script), "\n"), "\n")
			step := max(1, len(lines)/40)
			for i := 1; i < len(lines); i += step {
				_, _, _ = stream(strings.Join(lines[:i], ""), setupArgs(s)...)
			}
			whole := strings.Join(lines, "")
			_, _, _ = stream(strings.TrimSuffix(whole, lines[len(lines)-1]), setupArgs(s)...)
			if calls, err := os.ReadFile(s.file("calls.log")); err == nil {
				t.Fatalf("a stream that was cut off ran:\n%s", calls)
			}
			for _, c := range []struct {
				args []string
				want outcome
			}{{[]string{"look"}, foundL4}, {setupArgs(s), readyL4}} {
				out, errOut, err := stream(string(script), c.args...)
				if err != nil {
					t.Fatalf("%v: %s", err, errOut)
				}
				s.read()
				c.want.check(t, s.answer(t, out, errOut, false))
			}
		})
	}
}

// Each number of config.md §9 stands once, at the start of a line, in gpu.sh or in gpu-check.py (machine.md §7).
func TestGPUNumbers(t *testing.T) {
	want := gpuNumbers(t)
	for file, only := range map[string][]string{
		gpuScript: {"gpuDriverBranches", "gpuPciIdMin", "gpuFabricMinCount", "gpuToolkitVersion", "gpuDiskMinMb", "gpuBootDiskMinMb", "gpuAptLockWaitS",
			"gpuQueryTimeoutS", "gpuDockerWaitS", "gpuCheckTimeoutS", "gpuNewServerMaxS", "gpuTextMaxChars"},
		gpuCheck: {"gpuCheckBytes", "gpuTextMaxChars"},
		filepath.Join(deployDir, "host/gpu-unit.sh"): {"gpuUnitMinGapMs", "gpuQuietEveryS", "gpuLookAgainTimeoutS", "gpuNewServerMaxS", "gpuLateMaxS",
			"gpuTriesMax", "gpuCheckTimeoutS", "gpuSharedMemoryPercent", "gpuTextMaxChars"},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, m := range regexp.MustCompile(`(?m)^(gpu[A-Z]\w+) ?= ?(.*)$`).FindAllStringSubmatch(string(b), -1) {
			if _, twice := got[m[1]]; twice {
				t.Errorf("%s sets %s twice", filepath.Base(file), m[1])
			}
			value, _, _ := strings.Cut(m[2], " #")
			got[m[1]] = strings.Trim(value, `'"`)
		}
		for name, value := range want {
			if slices.Contains(only, name) && got[name] != value {
				t.Errorf("%s: %s is %q, want %q", filepath.Base(file), name, got[name], value)
			}
			delete(got, name)
		}
		if len(got) > 0 {
			t.Errorf("%s has numbers that config.md §9 does not know: %v", filepath.Base(file), got)
		}
	}
}
