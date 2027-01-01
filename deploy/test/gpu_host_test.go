package deploytest

import (
	"archive/tar"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"text/template"
	"time"
)

// gpuServer stands in for a rented Linux server with a GPU, for the tests of deploy/gpu.sh (contracts/machine.md §7).
// It is a folder:
//
//	root/         stands in for / (LUNAFOLD_TEST_ROOT)
//	bin/          the whole PATH. The programs that ask or change the server (apt-get, modprobe, docker, ...) are links
//	              to this test binary, which answers as the real ones do and remembers what they changed; sed, grep and
//	              the like are links to this computer's own
//	server.json   the fields below
//	calls.log     the calls of the stand-ins
//
// The words, formats and exit statuses are those of the real programs on Ubuntu 22.04, 24.04 and 26.04 with Docker 29,
// tried in containers; only nvidia-smi's come from NVIDIA's pages. What apt plans is in testdata/gpu/apt.
type gpuServer struct {
	dir    string
	lock   *os.File // held between load and save
	script string   // gpu.sh, or a copy with other numbers
	asleep bool     // its scripts run as people get them (launch_test.go)

	Data    string            // testdata/gpu/apt
	RealApt string            // or the settings (APT_CONFIG) of a real apt, which only simulates (TestGPUArchive)
	Box     bool              // the server is the container that the test runs in, with its own Docker (TestGPURealDocker)
	Numbers map[string]string // the numbers of contracts/config.md §9, in seconds or MB

	OS         string // the text of /etc/os-release
	Arch       string
	Kernel     string // the running one
	User       int
	Inside     string // what systemd-detect-virt --container names
	Free, Boot int    // MB free on / and on /boot

	Up      float64 // seconds since the server started, or below zero where that cannot be read
	Boots   int     // starts that its journal knows
	Logins  []login
	Ports   []string // lines of ss
	Startup string   // the unit of the startup script, where it has left a process

	Cards   []card
	NoBus   bool              // the cards are not on the PCI bus, as in WSL2
	Loaded  []string          // the kernel's modules
	Stuck   bool              // nouveau does not let go of the card
	Stays   bool              // nouveau takes the card again at each start, whatever a package's settings say
	Reset   bool              // nouveau leaves the card so that only a restart of the server brings it back
	Refuses string            // why the kernel does not take the module nvidia
	Lacks   map[string]string // a kernel and the module that it lacks
	Builtin map[string]string // a kernel and the module that is a part of the kernel itself there

	Plans        string // which plans of testdata/gpu/apt are apt's here
	PlanEdit     [2]string
	NoPlan       string // apt finds no way, and says so in the words of this plan
	Packages     map[string]pkg
	Locked       int    // so many more times another job holds apt's lists,
	Downloading  int    // the lock of apt's downloads,
	DpkgLocked   int    // or dpkg's own, when gpu.sh calls dpkg itself
	Held         bool   // another job never lets go of dpkg's lock, as an apt that waits for its owner's answer
	Interrupted  bool   // dpkg was cut off, so apt refuses every job until dpkg --configure -a has run
	Other        string // another job of the server brings a driver while gpu.sh waits for the lock of: lists, dpkg
	NoLists      bool   // apt knows no package yet
	NoDriver     bool   // or none of NVIDIA's
	BadSource    bool   // a source of the owner's does not work
	Offline      bool   // no download works
	Install      string // what happens to the driver's install: download, dpkg, cut, cut unpacked, wait (at work) or lock (it waits for dpkg's); "" is well
	Toolkit      string // and to the toolkit's: offline, download, dpkg, cut, cut unpacked or cut late
	ToolkitKnown bool   // apt has read NVIDIA's repository
	NoInitrd     bool   // a new kernel comes without its initrd
	NoUnattended bool   // the server does not have unattended-upgrades
	SameKernel   bool   // a restart starts the kernel that ran before, not the newest one

	Library string // the version of the driver's libraries and tools
	OnDisk  string // the version of the module nvidia in /lib/modules, where it is not the libraries' one
	Module  string // the version of the module nvidia that runs
	SMI     string // what nvidia-smi says instead of an answer; "hangs", or "dead": nothing ends it, and its output stays open
	Apps    []string

	Docker docker
	Luna   *luna // Lunafold's container and its unit, for the tests of the piece 20-gpu.sh (gpu_piece_test.go)

	Broken   map[string]string // programs that fail, and their words
	Did      []string          // what was changed, in order
	Problems []string          // calls that no gpu.sh should make
	Clock    int               // seconds slept
	Calls    int               // calls of the stand-ins
	CutAt    int               // the call at which everything is killed: before its work, or below zero after it
}

type login struct{ ID, Class, Name string }

type pkg struct {
	Status, Version, Depends string
	Again                    bool // it must be installed again: dpkg's reinstreq
}

// card is a PCI function: its ids as in sysfs, the driver that holds it, its name in lspci, its name in nvidia-smi and
// its memory.
type card struct {
	Vendor, Device, Class, Driver, PCI, Name string
	MiB                                      int
	Shared                                   bool // its memory is the computer's own, which nvidia-smi does not count
	Part                                     bool // it is a part of a GPU, as its PCI configuration says
}

// gpu says whether a PCI function is a graphics card of NVIDIA's or AMD's that a program can compute on.
func (c card) gpu() bool {
	switch c.Vendor {
	case "10de":
		return strings.HasPrefix(c.Class, "03")
	case "1002":
		return (strings.HasPrefix(c.Class, "03") || strings.HasPrefix(c.Class, "12")) &&
			c.Driver != "radeon" && c.Device != "164e" && c.Device != "13c0"
	}
	return false
}

// config is the start of the card's PCI configuration, with one vendor's capability (09): that of a whole GPU, or the one
// that NVIDIA gives a part of one. Both are from NVIDIA's own examples (k8s-device-plugin, internal/vgpu/pciutil.go).
func (c card) config() string {
	b := make([]byte, 256)
	copy(b[0xb4:], "\x09\x00\x14\x01")
	if c.Part {
		copy(b[0xb4:], "\x00\x00\x00\x00")
		copy(b[0xd0:], "\x09\x68\x1bVF\x00\x16460.16")
	}
	return string(b)
}

type docker struct {
	Kind     string // "" is Docker Engine from a package; snap, rootless, desktop, podman, down, hangs or none
	Version  string
	CDI      bool // lists CDI devices
	Late     int  // so many times it answers before it lists a new CDI device
	Stale    bool // lists the CDI device, and cannot start a container with it
	Runtimes []string
	Default  string   // the runtime of a container that names none; "" is runc
	Running  []string // names of the running containers
	Flags    []string // the options that dockerd was started with
	Deaf     bool     // a reload does not make a runtime known
	Refuses  bool     // dockerd --validate refuses the file with the runtime
	Run      string   // how the small run ends: busy, hangs, crashes, failed:WORDS, or refused:WORDS by Docker; "" is ok
}

// The modules that a new server runs, for gpu.sh's look at the next kernel.
var ubuntuModules = []string{"overlay", "br_netfilter", "bridge", "nf_tables", "ena", "igb", "multipath"}

// moduleUse is what /proc/modules and /sys/module say about the modules of the tests: how many use one, which modules do,
// its marks, whether it has a driver, and whether that drives a device here. Of the others nothing is in use.
var moduleUse = map[string]struct {
	uses                 int
	by, marks            string
	hasDriver, hasDevice bool
}{
	"overlay": {uses: 1}, "bridge": {uses: 1, by: "br_netfilter,"}, "nf_tables": {uses: 57}, "nft_counter": {uses: 14},
	"ena": {hasDriver: true, hasDevice: true}, "igb": {hasDriver: true}, "hyperv_fb": {hasDriver: true, hasDevice: true}, "nouveau": {hasDriver: true, hasDevice: true},
	"nvme_common": {uses: 1, by: "nvme_core,"}, "wireguard": {by: "[permanent],", uses: 1}, "crct10dif_pclmul": {uses: 1},
	"r8125": {marks: " (OE)"}, "floppy": {hasDriver: true, hasDevice: true}, "lkp_Ubuntu_6_8_0_136_136_generic_109": {marks: " (OEK)"},
}

// gpuPrograms are the stand-ins. A nil one must never run.
var gpuPrograms = map[string]func(*gpuServer, []string) int{
	"apt-get": (*gpuServer).aptGet, "apt-cache": (*gpuServer).aptCache, "dpkg-query": (*gpuServer).dpkgQuery,
	"apt-config": (*gpuServer).aptConfig, "dpkg-deb": (*gpuServer).dpkgDeb,
	"apt-mark": (*gpuServer).aptMark, "dpkg": (*gpuServer).dpkg, "modprobe": (*gpuServer).modprobe, "modinfo": (*gpuServer).modinfo,
	"lspci": (*gpuServer).lspci, "nvidia-smi": (*gpuServer).nvidiaSMI,
	"nvidia-ctk": (*gpuServer).nvidiaCtk, "docker": (*gpuServer).docker, "dockerd": (*gpuServer).dockerd,
	"systemctl": (*gpuServer).systemctl, "systemd-detect-virt": (*gpuServer).detectVirt,
	"loginctl": (*gpuServer).loginctl, "journalctl": (*gpuServer).journalctl, "ss": (*gpuServer).ss,
	"df": (*gpuServer).df, "id": (*gpuServer).id, "uname": (*gpuServer).uname, "hostname": (*gpuServer).hostname,
	"timeout": (*gpuServer).timeout, "flock": (*gpuServer).flock, "sleep": (*gpuServer).sleep,
	"reboot": nil, "shutdown": nil, "poweroff": nil, "halt": nil, "telinit": nil, "kexec": nil, "sudo": nil,
	"ubuntu-drivers": nil, "add-apt-repository": nil, "dkms": nil, "mokutil": nil, "rmmod": nil, "insmod": nil,
}

// basicTools are the only programs of this computer that gpu.sh finds here.
var basicTools = []string{"awk", "base64", "cat", "cp", "cut", "date", "dirname", "find", "grep", "head", "mkdir", "mv",
	"od", "readlink", "rm", "sed", "sh", "sort", "tail", "tar", "tr", "wc", "xargs"}

const smiNotLoaded = "NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver. Make sure that the latest NVIDIA driver is installed and running."

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "nvidia-container-runtime" { // Docker starts it, without this test's variables
		gpuRuntime()
	}
	addProgram(filepath.Base(os.Args[0]), os.Args[1:])
	if dir := os.Getenv("GPU_TEST_SERVER"); dir != "" {
		os.Exit(standIn(dir, filepath.Base(os.Args[0]), os.Args[1:]))
	}
	os.Exit(m.Run())
}

// standIn answers one call of a program on the server.
func standIn(dir, name string, args []string) int {
	s := &gpuServer{dir: dir}
	s.load()
	defer s.save()
	s.Calls++
	line := name
	for _, a := range args {
		if strings.ContainsAny(a, " \t\n\"'$`") || a == "" {
			a = strconv.Quote(a)
		}
		line += " " + a
	}
	f, err := os.OpenFile(s.file("calls.log"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	must(err)
	fmt.Fprintln(f, line)
	must(f.Close())

	if os.Getenv("LC_ALL") != "C" && s.Luna == nil { // install.sh leaves the language to its user
		s.problem("%s runs with LC_ALL=%q, so its words can be in another language", name, os.Getenv("LC_ALL"))
	}
	if in, err := os.Stdin.Stat(); err == nil {
		if script, err := os.Stat(s.file("stdin")); err == nil && os.SameFile(in, script) {
			s.problem("%s can read the stdin of gpu.sh, which can be the script itself", name)
		}
	}
	run := gpuPrograms[name]
	if run == nil && s.Luna != nil {
		run = piecePrograms[name]
	}
	if run == nil {
		s.problem("%s ran", line)
		return 1
	}
	if words, broken := s.Broken[name]; broken {
		fmt.Fprintln(os.Stderr, words)
		return 1
	}
	this := s.Calls
	if s.CutAt == this {
		s.cut()
	}
	code := run(s, args)
	if s.CutAt == -this {
		s.cut()
	}
	return code
}

// cut is a power cut: gpu.sh and all that it started end at once. Docker goes on.
func (s *gpuServer) cut() {
	s.CutAt = 0
	s.save()
	for _, group := range strings.Fields(os.Getenv("GPU_TEST_GROUPS")) {
		pid, err := strconv.Atoi(group)
		must(err)
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	must(syscall.Kill(0, syscall.SIGKILL))
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func (s *gpuServer) file(p string) string { return filepath.Join(s.dir, p) }
func (s *gpuServer) root(p string) string {
	if s.Box {
		return "/" + p
	}
	return filepath.Join(s.dir, "root", p)
}

func (s *gpuServer) load() {
	lock, err := os.OpenFile(s.file("server.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	must(err)
	must(syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))
	b, err := os.ReadFile(s.file("server.json"))
	must(err)
	*s = gpuServer{dir: s.dir, lock: lock, script: s.script, asleep: s.asleep}
	must(json.Unmarshal(b, s))
}

// save writes the fields in one step: a power cut (cut) can end a stand-in in the middle of it.
func (s *gpuServer) save() {
	b, err := json.MarshalIndent(s, "", " ")
	must(err)
	must(os.WriteFile(s.file("server.json.new"), b, 0o644))
	must(os.Rename(s.file("server.json.new"), s.file("server.json")))
	s.unlock()
}

func (s *gpuServer) unlock() {
	if s.lock != nil {
		must(s.lock.Close())
		s.lock = nil
	}
}

func (s *gpuServer) problem(format string, args ...any) {
	s.Problems = append(s.Problems, fmt.Sprintf(format, args...))
}

func (s *gpuServer) did(format string, args ...any) {
	what := fmt.Sprintf(format, args...)
	s.Did = append(s.Did, what)
	if s.User != 0 {
		s.problem("%s, and gpu.sh does not run as root", what)
	}
}

func (s *gpuServer) say(code int, words string) int {
	fmt.Fprintln(os.Stderr, words)
	return code
}

func (s *gpuServer) unknown(name string, args []string) int {
	s.problem("the stand-in for %s does not know: %s", name, strings.Join(args, " "))
	return 2
}

// hang is a program that never ends; the stand-ins for timeout around it stop it at once, those with a longer limit than
// its own excepted.
func (s *gpuServer) hang() int {
	s.save()
	must(os.WriteFile(s.file("hangs"), []byte(os.Getenv("GPU_TEST_LIMIT")), 0o644))
	time.Sleep(time.Minute)
	s.load()
	s.problem("a program that hangs was not stopped")
	return 1
}

// wait stops a program until the test lets it go on.
func (s *gpuServer) wait() {
	s.save()
	must(os.WriteFile(s.file("waits"), nil, 0o644))
	for {
		if _, err := os.Stat(s.file("go")); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.load()
}

// limited says that a call must run under timeout with the contract's number, and that a package job must not. The box
// has the real timeout.
func (s *gpuServer) limited(name, number string) {
	if s.Box {
		return
	}
	want := ""
	if number != "" {
		want = s.Numbers[number]
	}
	if got := os.Getenv("GPU_TEST_LIMIT"); got != want {
		s.problem("%s runs under the time limit %q, want %q", name, got, want)
	}
}

// ---- what the kernel shows ------------------------------------------------------------------------------------------

func (s *gpuServer) write(p, text string) {
	f := s.root(p)
	if b, err := os.ReadFile(f); err == nil && string(b) == text {
		return
	}
	must(os.MkdirAll(filepath.Dir(f), 0o755))
	must(os.WriteFile(f, []byte(text), 0o644))
}

func (s *gpuServer) link(target, p string) {
	f := s.root(p)
	if now, err := os.Readlink(f); err == nil && now == target {
		return
	}
	must(os.MkdirAll(filepath.Dir(f), 0o755))
	must(os.RemoveAll(f))
	must(os.Symlink(target, f))
}

// kernelFiles writes /proc and /sys as they are now.
func (s *gpuServer) kernelFiles() {
	modules := ""
	for _, m := range s.Loaded {
		use := moduleUse[m]
		if use.by == "" {
			use.by = "-"
		}
		if strings.HasPrefix(m, "lkp_") {
			s.write("sys/kernel/livepatch/"+m+"/enabled", "1\n")
		}
		if use.hasDriver {
			driver := "sys/module/" + m + "/drivers/pci:" + m + "/"
			s.write(driver+"bind", "")
			s.link("../../../../module/"+m, driver+"module")
			if use.hasDevice {
				s.link("../../../../devices/pci0000:00/0000:00:05.0", driver+"0000:00:05.0")
			}
		}
		modules += fmt.Sprintf("%s 16384 %d %s Live 0x0000000000000000%s\n", m, use.uses, use.by, use.marks)
	}
	s.write("proc/modules", modules)
	if slices.Contains(s.Loaded, "nvidia") {
		s.write("proc/driver/nvidia/version", "NVRM version: NVIDIA UNIX Open Kernel Module for x86_64  "+s.Module+"  Release Build\n")
		s.write("sys/module/nvidia/version", s.Module+"\n")
	} else {
		must(os.RemoveAll(s.root("proc/driver/nvidia")))
		must(os.RemoveAll(s.root("sys/module/nvidia")))
	}
	for i, c := range s.Cards {
		if s.NoBus {
			break
		}
		address := fmt.Sprintf("0000:00:%02x.0", i+3)
		device := "sys/devices/pci0000:00/" + address + "/"
		s.link("../../../devices/pci0000:00/"+address, "sys/bus/pci/devices/"+address)
		s.write(device+"vendor", "0x"+c.Vendor+"\n")
		s.write(device+"device", "0x"+c.Device+"\n")
		s.write(device+"class", "0x"+c.Class+"\n")
		s.write(device+"config", c.config())
		if c.Driver == "amdgpu" && c.MiB > 0 {
			s.write(device+"mem_info_vram_total", strconv.Itoa(c.MiB*1048576)+"\n")
		}
		if c.Driver == "" {
			must(os.RemoveAll(s.root(device + "driver")))
			continue
		}
		must(os.MkdirAll(s.root("sys/bus/pci/drivers/"+c.Driver), 0o755))
		s.link("../../../bus/pci/drivers/"+c.Driver, device+"driver")
	}
}

// hold gives the NVIDIA cards to a driver.
func (s *gpuServer) hold(driver string) {
	for i := range s.Cards {
		if s.Cards[i].Vendor == "10de" && s.Cards[i].gpu() {
			s.Cards[i].Driver = driver
		}
	}
}

// has says whether a kernel has a module.
func (s *gpuServer) has(kernel, module string) bool {
	if _, err := os.Stat(s.root("lib/modules/" + kernel)); err != nil || s.Lacks[kernel] == module {
		return false
	}
	switch {
	case strings.HasPrefix(module, "nvidia"):
		found, err := filepath.Glob(s.root("lib/modules/" + kernel + "/*/*/" + strings.ReplaceAll(module, "_", "-") + ".ko*"))
		must(err)
		return len(found) > 0
	case module == "nova_core": // Ubuntu builds it for no kernel yet
		return false
	case module == "nouveau":
		return strings.HasPrefix(kernel, "7.") || slices.Contains(s.Loaded, module)
	case strings.HasPrefix(module, "lkp_"): // a live patch belongs to one kernel
		return false
	}
	return true
}

func (s *gpuServer) modprobe(args []string) int {
	remove, settings, names := false, true, []string{}
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-r":
			remove = true
		case args[i] == "-C" && i+1 < len(args) && args[i+1] == "/dev/null":
			i++
			settings = false
		case strings.HasPrefix(args[i], "-"):
			return s.unknown("modprobe", args)
		default:
			names = append(names, args[i])
		}
	}
	for _, a := range names {
		loaded := slices.Contains(s.Loaded, a)
		switch {
		case settings && s.aliasedOff(a):
		// modprobe -r takes the names one by one and stops at the first that the kernel does not have.
		case remove && !s.has(s.Kernel, a):
			return s.say(1, "modprobe: FATAL: Module "+a+" not found.")
		case remove && loaded && a == "nouveau" && s.Stuck:
			return s.say(1, "modprobe: FATAL: Module nouveau is in use.")
		case remove && loaded:
			s.did("unload %s", a)
			s.Loaded = slices.DeleteFunc(s.Loaded, func(m string) bool { return m == a })
			s.hold("")
			s.kernelFiles()
			if s.Reset {
				s.SMI = "No devices were found"
			}
		case remove || loaded:
		case !s.has(s.Kernel, a):
			return s.say(1, "modprobe: FATAL: Module "+a+" not found in directory /lib/modules/"+s.Kernel)
		case strings.HasPrefix(a, "nvidia") && slices.Contains(s.Loaded, "nouveau"):
			return s.say(1, "modprobe: ERROR: could not insert 'nvidia': No such device")
		case strings.HasPrefix(a, "nvidia") && s.Refuses != "":
			return s.say(1, "modprobe: ERROR: could not insert 'nvidia': "+s.Refuses)
		default:
			s.did("load %s", a)
			s.loadModule(a)
		}
	}
	return 0
}

// aliasedOff says whether a package's settings turn a module off: then modprobe does nothing, says nothing and ends
// with 0, for a removal too.
func (s *gpuServer) aliasedOff(module string) bool {
	files, err := filepath.Glob(s.root("usr/lib/modprobe.d/*.conf"))
	must(err)
	for _, f := range files {
		b, err := os.ReadFile(f)
		must(err)
		if strings.Contains(string(b), "alias "+module+" off\n") {
			return true
		}
	}
	return false
}

func (s *gpuServer) loadModule(name string) {
	if strings.HasPrefix(name, "nvidia") && !slices.Contains(s.Loaded, "nvidia") {
		s.Loaded = append(s.Loaded, "nvidia")
		s.Module = s.onDisk()
		s.hold("nvidia")
	}
	if !slices.Contains(s.Loaded, name) {
		s.Loaded = append(s.Loaded, name)
	}
	s.kernelFiles()
}

// onDisk is the version of the module nvidia that a start of the server loads.
func (s *gpuServer) onDisk() string {
	if s.OnDisk != "" {
		return s.OnDisk
	}
	return s.Library
}

func (s *gpuServer) modinfo(args []string) int {
	version := len(args) == 5 && args[2] == "-F" && args[3] == "version" && args[4] == "nvidia"
	if len(args) != 3 && !version || args[0] != "-k" {
		return s.unknown("modinfo", args)
	}
	kernel, name := args[1], args[len(args)-1]
	if !s.has(kernel, name) {
		return s.say(1, "modinfo: ERROR: Module "+name+" not found.")
	}
	if version {
		fmt.Println(s.onDisk())
	} else {
		fmt.Printf("filename:       /lib/modules/%s/%s/%s.ko.zst\n", kernel, moduleFolder(name), name)
	}
	return 0
}

// moduleFolder is where a kernel keeps a module.
func moduleFolder(name string) string {
	folder := map[string]string{"ena": "kernel/drivers/net/ethernet/amazon/ena", "crct10dif_pclmul": "kernel/arch/x86/crypto",
		"nouveau": "kernel/drivers/gpu/drm/nouveau", "hyperv_fb": "kernel/drivers/video/fbdev", "r8125": "updates/dkms", "v4l2loopback": "updates/dkms"}[name]
	if folder == "" {
		folder = "kernel/drivers/misc"
	}
	return folder
}

func (s *gpuServer) lspci(args []string) int {
	if len(args) != 2 || args[0] != "-s" {
		return s.unknown("lspci", args)
	}
	kinds := map[string]string{"0302": "3D controller", "0300": "VGA compatible controller"}
	for i, c := range s.Cards {
		if address := fmt.Sprintf("00:%02x.0", i+3); args[1] == "0000:"+address {
			fmt.Printf("%s %s: %s (rev a1)\n", address, kinds[c.Class[:4]], c.PCI)
		}
	}
	return 0
}

func (s *gpuServer) nvidiaSMI(args []string) int {
	s.limited("nvidia-smi", "gpuQueryTimeoutS")
	switch {
	case s.SMI == "hangs":
		return s.hang()
	case s.SMI == "dead":
		stuck := exec.Command("sleep", "50")
		stuck.Stdout, stuck.Stderr, stuck.SysProcAttr = os.Stdout, os.Stderr, &syscall.SysProcAttr{Setsid: true}
		stuck.Path = "/bin/sleep"
		must(stuck.Start())
		return s.hang()
	case s.SMI != "":
		fmt.Println(s.SMI)
		return 9
	case !slices.Contains(s.Loaded, "nvidia"):
		fmt.Print(smiNotLoaded + "\n\n")
		return 9
	case s.Module != s.Library:
		fmt.Println("Failed to initialize NVML: Driver/library version mismatch\nNVML library version: " + s.Library)
		return 18
	}
	switch strings.Join(args, " ") {
	case "--query-gpu=name,memory.total,driver_version --format=csv,noheader,nounits":
		for _, c := range s.Cards {
			if c.Vendor == "10de" && c.gpu() {
				memory := strconv.Itoa(c.MiB)
				if c.Shared {
					memory = "[N/A]"
				}
				fmt.Printf("%s, %s, %s\n", c.Name, memory, s.Library)
			}
		}
	case "--query-compute-apps=pid --format=csv,noheader":
		for _, p := range s.Apps {
			fmt.Println(p)
		}
	default:
		return s.unknown("nvidia-smi", args)
	}
	return 0
}

// ---- the server -----------------------------------------------------------------------------------------------------

func (s *gpuServer) detectVirt(args []string) int {
	if !slices.Equal(args, []string{"--container"}) {
		return s.unknown("systemd-detect-virt", args)
	}
	if s.Inside == "" {
		fmt.Println("none")
		return 1
	}
	fmt.Println(s.Inside)
	return 0
}

func (s *gpuServer) id(args []string) int {
	if !slices.Equal(args, []string{"-u"}) {
		return s.unknown("id", args)
	}
	fmt.Println(s.User)
	return 0
}

func (s *gpuServer) uname(args []string) int {
	if !slices.Equal(args, []string{"-r"}) {
		return s.unknown("uname", args)
	}
	fmt.Println(s.Kernel)
	return 0
}

func (s *gpuServer) hostname([]string) int {
	fmt.Println("build-box")
	return 0
}

func (s *gpuServer) df(args []string) int {
	if len(args) < 2 || args[0] != "-Pm" {
		return s.unknown("df", args)
	}
	fmt.Println("Filesystem     1048576-blocks  Used Available Capacity Mounted on")
	for _, p := range args[1:] {
		free, on := s.Free, "/"
		if filepath.Clean(p) == s.root("boot") {
			free, on = s.Boot, "/boot"
		}
		if _, err := os.Stat(p); err != nil {
			return s.say(1, "df: "+p+": No such file or directory")
		}
		fmt.Printf("/dev/root %20d %5d %9d %7d%% %s\n", free+4000, 4000, free, 10, on)
	}
	return 0
}

func (s *gpuServer) loginctl(args []string) int {
	all := strings.Join(args, " ")
	for _, l := range s.Logins {
		switch all {
		case "list-sessions --no-legend":
			fmt.Printf("%7s 1000 %-8s -     1234 %-7s pts/0 no   -\n", l.ID, l.Name, l.Class)
		case "show-session " + l.ID + " -p Class -p Name":
			fmt.Printf("Name=%s\nClass=%s\n", l.Name, l.Class) // in systemd's own order
			return 0
		}
	}
	if all == "list-sessions --no-legend" {
		return 0
	}
	return s.unknown("loginctl", args)
}

func (s *gpuServer) journalctl(args []string) int {
	if !slices.Equal(args, []string{"--list-boots", "--no-pager", "-q"}) {
		return s.unknown("journalctl", args)
	}
	for i := s.Boots - 1; i >= 0; i-- {
		fmt.Printf("%3d %032x Mon 2026-12-21 10:0%d:00 UTC Mon 2026-12-21 10:0%d:30 UTC\n", -i, i+1, 9-i, 9-i)
	}
	return 0
}

func (s *gpuServer) ss(args []string) int {
	if !slices.Equal(args, []string{"-Hltnp"}) {
		return s.unknown("ss", args)
	}
	for _, p := range s.Ports {
		fmt.Println(p)
	}
	return 0
}

// timeout stops a program that hangs at once. Its limit goes to the program, which knows what it should be.
func (s *gpuServer) timeout(args []string) int {
	if s.Luna != nil && args[0] != "-k" {
		args = append([]string{"-k", "0"}, args...)
	}
	if len(args) < 4 || args[0] != "-k" {
		return s.unknown("timeout", args)
	}
	s.save()
	defer s.load()
	hangs := s.file("hangs")
	_ = os.Remove(hangs)
	cmd := exec.Command(args[3], args[4:]...)
	// As the real one: the command and what it starts are a group of their own, which it ends.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(), "GPU_TEST_LIMIT="+args[2], "GPU_TEST_GROUPS="+os.Getenv("GPU_TEST_GROUPS")+" "+strconv.Itoa(syscall.Getpgrp()))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	mine, err := strconv.Atoi(args[2])
	must(err)
	if err := cmd.Start(); err != nil {
		return s.say(127, "timeout: failed to run command '"+args[3]+"': No such file or directory")
	}
	done, killed := make(chan struct{}), make(chan bool, 1)
	go func() {
		defer close(killed)
		for {
			select {
			case <-done:
				return
			case <-time.After(5 * time.Millisecond):
				if b, err := os.ReadFile(hangs); err == nil {
					if limit, err := strconv.Atoi(string(b)); err == nil && mine <= limit {
						_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
						killed <- true
						return
					}
				}
			}
		}
	}()
	err = cmd.Wait()
	close(done)
	if <-killed {
		time.Sleep(100 * time.Millisecond) // until each one around it has seen it
		return 124
	}
	if err != nil {
		return cmd.ProcessState.ExitCode()
	}
	return 0
}

// flock is the real one where there is one. macOS has none: there it takes the lock itself, on the shell's open file.
func (s *gpuServer) flock(args []string) int {
	s.save()
	defer s.load()
	if _, err := os.Stat("/usr/bin/flock"); err == nil {
		must(syscall.Exec("/usr/bin/flock", append([]string{"flock"}, args...), os.Environ()))
	}
	if len(args) != 3 || args[0] != "-w" {
		return s.unknown("flock", args)
	}
	limit, err := strconv.Atoi(args[1])
	must(err)
	fd, err := strconv.Atoi(args[2])
	must(err)
	for end := time.Now().Add(time.Duration(limit) * time.Second); syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB) != nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			return 1
		}
	}
	return 0
}

func (s *gpuServer) sleep(args []string) int {
	n, err := strconv.Atoi(strings.Join(args, " "))
	if err != nil {
		return s.unknown("sleep", args)
	}
	if s.Clock += n; s.Clock > 7*24*3600 { // nobody sleeps, so a program that waits for ever would run for ever
		s.problem("it still waits after a week")
		s.cut()
	}
	if l := s.Luna; l != nil && l.At > 0 && s.Clock >= l.At {
		l.At = 0
		s.meanwhile()
	}
	return 0
}

// ---- packages -------------------------------------------------------------------------------------------------------

// aptArgs takes apt-get's options apart: the -o settings in lower case, the flags, and the words that are left.
func aptArgs(args []string) (settings map[string]string, flags, words []string) {
	settings = map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-o" && i+1 < len(args) {
			i++
			a += args[i]
		}
		switch {
		case strings.HasPrefix(a, "-o"):
			key, value, _ := strings.Cut(a[2:], "=")
			settings[strings.ToLower(key)] += value + ";"
		case strings.HasPrefix(a, "-"):
			flags = append(flags, a)
		default:
			words = append(words, a)
		}
	}
	return settings, flags, words
}

func (s *gpuServer) aptGet(args []string) int {
	settings, flags, words := aptArgs(args)
	s.limited("apt-get", "")
	for name, want := range map[string]string{"DEBIAN_FRONTEND": "noninteractive", "NEEDRESTART_SUSPEND": "1"} {
		if os.Getenv(name) != want {
			s.problem("apt-get runs with %s=%q, want %q", name, os.Getenv(name), want)
		}
	}
	for name, want := range map[string]string{"dpkg::options::": "--force-confdef;--force-confold;",
		"dpkg::lock::timeout": s.Numbers["gpuAptLockWaitS"] + ";"} {
		if settings[name] != want {
			s.problem("apt-get runs with %s %q, want %q", name, settings[name], want)
		}
	}
	if len(words) == 0 {
		return s.unknown("apt-get", args)
	}
	switch words[0] {
	case "update":
		return s.aptUpdate(settings, args)
	case "install":
	default:
		return s.unknown("apt-get", args)
	}
	set := slices.Sorted(slices.Values(words[1:]))
	if !slices.Contains(flags, "-y") || !slices.Contains(flags, "--no-install-recommends") {
		s.problem("apt-get install without -y or --no-install-recommends: %s", strings.Join(args, " "))
	}
	if slices.Contains(flags, "--reinstall") {
		return s.reinstall(set)
	}
	plan, code := s.plan(set)
	if code != 0 || slices.Contains(flags, "-s") {
		for line := range strings.Lines(plan) {
			if strings.HasPrefix(line, "E: ") {
				fmt.Fprint(os.Stderr, line)
			} else {
				fmt.Print(line)
			}
		}
		return code
	}
	if s.Held { // apt itself has waited for it, for as long as DPkg::Lock::Timeout says
		wait, err := strconv.Atoi(s.Numbers["gpuAptLockWaitS"])
		must(err)
		s.Clock += wait
		return s.say(100, "Waiting for cache lock: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 1234 (apt)...\nE: Unable to acquire the dpkg frontend lock (/var/lib/dpkg/lock-frontend), is another process using it?")
	}
	if s.Interrupted {
		return s.say(100, "E: dpkg was interrupted, you must manually run 'dpkg --configure -a' to correct the problem. ")
	}
	if s.Downloading > 0 {
		s.Downloading--
		return s.say(100, "E: Could not get lock /var/cache/apt/archives/lock. It is held by process 1234 (unattended-upgr)\nE: Unable to lock directory /var/cache/apt/archives/")
	}
	keeps, removes := slices.Contains(flags, "--no-remove"), strings.Contains("\n"+plan, "\nRemv ")
	if keeps && removes {
		return s.say(100, "E: Packages need to be removed but remove is disabled.")
	}
	if !keeps && !removes {
		s.problem("apt-get install may remove packages that its plan did not: %s", strings.Join(args, " "))
	}
	if slices.Contains(flags, "--download-only") {
		s.did("download %s", strings.Join(set, " "))
		return s.download(plan)
	}
	s.did("install %s", strings.Join(set, " "))
	if s.wantsAgain() != 0 {
		return s.say(100, "E: Sub-process /usr/bin/dpkg returned an error code (1)")
	}
	return s.install(plan, strings.TrimSuffix(settings["dpkg::pre-invoke::"], ";"))
}

// reinstall installs packages again, each in the version that it has.
func (s *gpuServer) reinstall(set []string) int {
	for _, word := range set {
		name, version, _ := strings.Cut(word, "=")
		if p := s.Packages[name]; s.Interrupted || !p.Again || p.Version != version {
			s.problem("nothing asks for %s again: %+v", word, p)
		}
		s.did("unpack %s again", name)
		fmt.Printf("Unpacking %s (%s) over (%s) ...\nSetting up %s (%s) ...\n", name, version, version, name, version)
		s.unpack(name, version)
	}
	return 0
}

func (s *gpuServer) aptUpdate(settings map[string]string, args []string) int {
	source := strings.TrimSuffix(settings["dir::etc::sourcelist"], ";")
	if s.Locked > 0 {
		if s.Locked--; s.Locked == 0 && s.Other == "lists" {
			s.otherDriver()
		}
		return s.say(100, "E: Could not get lock /var/lib/apt/lists/lock. It is held by process 1234 (apt-get)\nE: Unable to lock directory /var/lib/apt/lists/")
	}
	what := "update"
	if source != "" {
		what += " " + path.Base(source)
		if _, err := os.Stat(source); err != nil {
			s.problem("apt-get update reads %s, which is not there", source)
		}
		if settings["dir::etc::sourceparts"] != "-;" || settings["apt::get::list-cleanup"] != "0;" {
			s.problem("apt-get update for one source reads the others too, or throws their lists away: %v", settings)
		}
	}
	s.did("%s", what)
	if s.Offline || source != "" && s.Toolkit == "offline" {
		return s.say(0, "W: Failed to fetch http://archive.ubuntu.com/ubuntu/dists/noble/InRelease  Temporary failure resolving 'archive.ubuntu.com'\nW: Some index files failed to download. They have been ignored, or old ones used instead.")
	}
	if source == "" {
		s.NoLists = false
	} else {
		s.ToolkitKnown = true
	}
	if source == "" && s.BadSource {
		return s.say(100, "E: The repository 'http://ppa.launchpadcontent.net/gone/ppa/ubuntu noble Release' does not have a Release file.")
	}
	if source != "" && s.RealApt != "" { // NVIDIA's key is where its source says, in the container's own root
		const key = "usr/share/keyrings/nvidia-container-toolkit-keyring.gpg"
		b, err := os.ReadFile(s.root(key))
		must(err)
		must(os.WriteFile("/"+key, b, 0o644))
		out, code := s.realApt("apt-get", args...)
		fmt.Print(out)
		return code
	}
	fmt.Println("Reading package lists...")
	return 0
}

// realApt runs the container's own apt.
func (s *gpuServer) realApt(program string, args ...string) (string, int) {
	cmd := exec.Command("/usr/bin/"+program, args...)
	cmd.Env = append(os.Environ(), "APT_CONFIG="+s.RealApt, "PATH=/usr/sbin:/usr/bin:/sbin:/bin") // it needs gpgv
	out, _ := cmd.CombinedOutput()
	return string(out), cmd.ProcessState.ExitCode()
}

// plans are the rows of testdata/gpu/apt/index.tsv that hold on this server: a name, apt's exit status and the set.
func (s *gpuServer) plans() [][]string {
	b, err := os.ReadFile(filepath.Join(s.Data, "index.tsv"))
	must(err)
	var rows [][]string
	for line := range strings.Lines(string(b)) {
		row := strings.Split(strings.TrimSpace(line), "\t")
		if len(row) != 3 {
			panic("index.tsv: " + line)
		}
		of, _, _ := strings.Cut(row[0], ".")
		if of == s.Plans || of == "toolkit" && s.ToolkitKnown {
			rows = append(rows, row)
		}
	}
	return rows
}

// plan is what apt answers to an install of a sorted set, without the packages that are in already.
func (s *gpuServer) plan(set []string) (string, int) {
	if s.RealApt != "" {
		return s.realApt("apt-get", append([]string{"-s", "-y", "install", "--no-install-recommends"}, set...)...)
	}
	const reading = "Reading package lists...\nBuilding dependency tree...\nReading state information...\n"
	if s.NoLists {
		return reading + "E: Unable to locate package " + set[0] + "\n", 100
	}
	if s.NoPlan != "" {
		b, err := os.ReadFile(filepath.Join(s.Data, s.NoPlan+".txt"))
		must(err)
		return string(b), 100
	}
	set = s.spellOut(set)
	known := map[string]bool{}
	for _, row := range s.plans() {
		of := s.spellOut(strings.Fields(row[2]))
		for _, word := range of {
			known[word] = true
		}
		if !slices.Equal(of, set) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.Data, row[0]+".txt"))
		must(err)
		code, err := strconv.Atoi(row[1])
		must(err)
		if code != 0 {
			return string(b), code
		}
		text := string(b)
		if s.PlanEdit[0] != "" && row[0] != "toolkit" {
			if text = strings.Replace(text, s.PlanEdit[0], s.PlanEdit[1], 1); text == string(b) {
				panic("the plan " + row[0] + " has no " + s.PlanEdit[0])
			}
		}
		out := ""
		for line := range strings.Lines(text) {
			name, version := planned(line)
			if words := strings.Fields(line); strings.HasPrefix(line, "Remv ") && s.Packages[words[1]].Status == "" && s.PlanEdit[0] == "" {
				continue
			}
			if name == "" || s.Packages[name].Status != "installed" || s.Packages[name].Version != version {
				out += line
			}
		}
		return out, 0
	}
	for _, word := range set {
		if !known[word] {
			return reading + "E: Unable to locate package " + word + "\n", 100
		}
	}
	s.problem("testdata/gpu/apt has no plan of %s for: %s", s.Plans, strings.Join(set, " "))
	return "E: no such plan\n", 100
}

// spellOut is a sorted set in which a package that follows the kernel has its version: a name alone is the newest one.
func (s *gpuServer) spellOut(set []string) []string {
	set = slices.Clone(set)
	for i, word := range set {
		if versions := s.versions(word); len(versions) > 0 {
			set[i] = word + "=" + versions[0]
		}
	}
	return slices.Sorted(slices.Values(set))
}

// versions are those of a package that follows the kernel, the newest first: each that a plan has or is asked for.
func (s *gpuServer) versions(name string) []string {
	if !followsKernel.MatchString(name) {
		return nil
	}
	var versions []string
	for _, row := range s.plans() {
		b, err := os.ReadFile(filepath.Join(s.Data, row[0]+".txt"))
		must(err)
		for line := range strings.Lines(string(b)) {
			if n, v := planned(line); n == name {
				versions = append(versions, v)
			}
		}
		for _, word := range strings.Fields(row[2]) {
			if n, v, ok := strings.Cut(word, "="); ok && n == name {
				versions = append(versions, v)
			}
		}
	}
	slices.SortFunc(versions, func(a, b string) int { return abi(kernelOf(b)) - abi(kernelOf(a)) })
	return slices.Compact(versions)
}

// kernelOf is the kernel that a version of such a package is for: 6.8.0-155 for 6.8.0-155.155.
func kernelOf(version string) string {
	series, rest, _ := strings.Cut(version, "-")
	number, _, _ := strings.Cut(rest, ".")
	return series + "-" + number
}

var planLine = regexp.MustCompile(`^(?:Inst|Conf) (\S+) (?:\[\S+\] )?\((\S+) `)

// planned is the package and the version of a line of a plan.
func planned(line string) (name, version string) {
	if m := planLine.FindStringSubmatch(line); m != nil {
		return m[1], m[2]
	}
	return "", ""
}

// download puts the packages of a plan into apt's folder.
func (s *gpuServer) download(plan string) int {
	if s.Install == "download" {
		return s.noDownload()
	}
	for line := range strings.Lines(plan) {
		if name, version := planned(line); strings.HasPrefix(line, "Inst ") {
			s.write("var/cache/apt/archives/"+name+"_"+version+"_amd64.deb", "")
		}
	}
	return 0
}

func (s *gpuServer) noDownload() int {
	return s.say(100, "E: Failed to fetch http://archive.ubuntu.com/ubuntu/pool/restricted/n/nvidia.deb  Could not connect to archive.ubuntu.com:80 (185.125.190.81). - connect (111: Connection refused)\nE: Unable to fetch some archives, maybe run apt-get update or try with --fix-missing?")
}

// install does what a plan says, once apt's hook has said yes.
func (s *gpuServer) install(plan, hooks string) int {
	toolkit := strings.Contains(plan, "nvidia-container-toolkit")
	fate := s.Install
	if toolkit {
		fate = s.Toolkit
	}
	var lines, removed []string
	for line := range strings.Lines(plan) {
		if strings.HasPrefix(line, "Inst ") {
			lines = append(lines, line)
		} else if strings.HasPrefix(line, "Remv ") {
			removed = append(removed, strings.Fields(line)[1])
		}
	}
	switch fate {
	case "download":
		return s.noDownload()
	case "lock":
		s.Install = ""
		s.wait()
	}
	if s.Other == "dpkg" && !toolkit {
		s.otherDriver()
	}
	for _, hook := range strings.Split(hooks, ";") {
		if exec.Command("sh", "-c", hook).Run() != nil {
			return s.say(100, "E: Problem executing scripts DPkg::Pre-Invoke '"+hook+"'\nE: Sub-process returned an error code")
		}
	}
	if fate == "wait" {
		s.Install = ""
		s.wait()
	}
	for _, name := range removed {
		fmt.Printf("Removing %s (%s) ...\n", name, s.Packages[name].Version)
		delete(s.Packages, name)
		if m := driverModule.FindStringSubmatch(name); m != nil {
			must(os.RemoveAll(s.root("lib/modules/" + m[2] + "/kernel/nvidia-" + m[1] + "srv-open")))
		}
	}
	for i, line := range lines {
		name, version := planned(line)
		fmt.Printf("Unpacking %s (%s) ...\n", name, version)
		at := map[string]int{"cut": len(lines) / 2, "cut unpacked": len(lines) / 2, "cut late": len(lines) - 1}
		if last, ok := at[fate]; ok && i == last { // in this package; none is configured yet
			for _, before := range lines[:i] {
				n, _ := planned(before)
				p := s.Packages[n]
				p.Status = "unpacked"
				s.Packages[n] = p
			}
			status := "half-installed"
			if fate == "cut unpacked" { // at the end of its unpacking
				status = "unpacked"
			}
			s.Packages[name] = pkg{Status: status, Version: version, Again: true}
			s.Install, s.Toolkit, s.Interrupted = "", "", true
			s.cut()
		}
		if i == len(lines)/2 && fate == "dpkg" {
			s.Packages[name] = pkg{Status: "half-configured", Version: version}
			fmt.Printf("dpkg: error processing package %s (--configure):\n installed %s package post-installation script subprocess returned error exit status 1\nErrors were encountered while processing:\n %s\n", name, name, name)
			return s.say(100, "E: Sub-process /usr/bin/dpkg returned an error code (1)")
		}
		fmt.Printf("Setting up %s (%s) ...\n", name, version)
		s.unpack(name, version)
	}
	return 0
}

// otherDriver is what another job of a new server brings, such as its provider's: a newer driver by NVIDIA's own
// installer, which works.
func (s *gpuServer) otherDriver() {
	s.Other, s.Library = "", "595.91.07"
	s.write("lib/modules/"+s.Kernel+"/updates/dkms/nvidia.ko", "")
	s.program("nvidia-smi")
	s.program("nvidia-uninstall")
	s.loadModule("nvidia")
}

func (s *gpuServer) aptConfig(args []string) int {
	if strings.Join(args, " ") != "shell archives Dir::Cache::archives/d" {
		return s.unknown("apt-config", args)
	}
	fmt.Printf("archives='%s/'\n", s.root("var/cache/apt/archives"))
	return 0
}

// dpkgDeb shows what is in a package that apt has downloaded. Only the one with a kernel's modules has anything: all that
// run now, but the one that this kernel lacks; one that is a part of the kernel itself stands in modules.builtin.
func (s *gpuServer) dpkgDeb(args []string) int {
	if len(args) != 2 || args[0] != "-c" && args[0] != "--fsys-tarfile" {
		return s.unknown("dpkg-deb", args)
	}
	if _, err := os.Stat(args[1]); err != nil {
		return s.say(2, "dpkg-deb: error: failed to read archive '"+args[1]+"': No such file or directory")
	}
	name, _, _ := strings.Cut(filepath.Base(args[1]), "_")
	kernel := strings.TrimPrefix(name, "linux-modules-")
	files := map[string]string{"./usr/share/doc/" + name + "/copyright": ""}
	if kernelImage.MatchString("linux-image-" + kernel) {
		folder := "./lib/modules/" + kernel + "/"
		for _, module := range s.Loaded {
			file := moduleFolder(module) + "/" + strings.ReplaceAll(module, "_", "-") + ".ko"
			switch {
			case module == s.Lacks[kernel] || strings.HasPrefix(module, "lkp_"):
			case module == s.Builtin[kernel]:
				files[folder+"modules.builtin"] = file + "\n"
			default:
				files[folder+file+".zst"] = ""
			}
		}
	}
	if args[0] == "-c" {
		for _, file := range sortedKeys(files) {
			fmt.Printf("-rw-r--r-- root/root %9d 2026-12-21 10:00 %s\n", len(files[file]), file)
		}
		return 0
	}
	w := tar.NewWriter(os.Stdout)
	for _, file := range sortedKeys(files) {
		must(w.WriteHeader(&tar.Header{Name: file, Mode: 0o644, Size: int64(len(files[file]))}))
		_, err := w.Write([]byte(files[file]))
		must(err)
	}
	must(w.Close())
	return 0
}

var (
	kernelImage  = regexp.MustCompile(`^linux-image-([0-9].*)$`)
	driverModule = regexp.MustCompile(`^linux-modules-nvidia-([0-9]+)-server-open-([0-9].*)$`)
	// the package that brings the module of its flavour's newest kernel: its first words, and the kind of that kernel
	followsKernel = regexp.MustCompile(`^(linux-modules-nvidia-[0-9]+-server-open-)([a-z]+)(?:-hwe-[0-9.]+)?$`)
	driverTool    = regexp.MustCompile(`^nvidia-utils-([0-9]+)-server$`)
	driverCommon  = regexp.MustCompile(`^nvidia-kernel-common-[0-9]+-server$`)
	kernelMeta    = regexp.MustCompile(`^linux-image-([a-z].*)$`)
)

// unpack is what a package brings to the server.
func (s *gpuServer) unpack(name, version string) {
	p := pkg{Status: "installed", Version: version}
	if m := kernelImage.FindStringSubmatch(name); m != nil {
		s.addKernel(m[1], !s.NoInitrd)
		s.kernelAsks(m[1])
	} else if m := driverModule.FindStringSubmatch(name); m != nil {
		for _, module := range []string{"nvidia", "nvidia-uvm"} {
			s.write("lib/modules/"+m[2]+"/kernel/nvidia-"+m[1]+"srv-open/"+module+".ko", version)
		}
		s.kernelAsks(m[2])
	} else if m := driverTool.FindStringSubmatch(name); m != nil {
		s.Library, _, _ = strings.Cut(version, "-")
		s.program("nvidia-smi")
	} else if driverCommon.MatchString(name) {
		s.write("usr/lib/modprobe.d/nvidia-graphics-drivers.conf", "blacklist nouveau\nblacklist nova_core\nalias nouveau off\nalias nova_core off\n")
	} else if name == "nvidia-container-toolkit-base" {
		s.program("nvidia-ctk")
		if s.Box {
			s.link(self(), "usr/bin/nvidia-container-runtime")
		}
		s.write("usr/lib/systemd/system/nvidia-cdi-refresh.service", "[Service]\n")
	} else if kernelMeta.MatchString(name) {
		p.Depends = "linux-image-" + s.nextKernel()
	}
	s.Packages[name] = p
}

// asksForRestart is Ubuntu's request for a restart of the server, with the names of the packages that ask.
func (s *gpuServer) asksForRestart(names ...string) {
	const request = "var/run/reboot-required"
	asking, _ := os.ReadFile(s.root(request + ".pkgs"))
	for _, name := range names {
		if !strings.Contains("\n"+string(asking), "\n"+name+"\n") {
			asking = append(asking, name+"\n"...)
		}
	}
	s.write(request, "*** System restart required ***\n")
	s.write(request+".pkgs", string(asking))
}

// kernelAsks is that request by Ubuntu's scripts for a new kernel, which a driver's module runs too: the one of
// unattended-upgrades names the kernel's package, the one of update-notifier says linux-base for any kernel. Ubuntu's
// images for servers have both.
func (s *gpuServer) kernelAsks(kernel string) {
	if !s.NoUnattended {
		s.asksForRestart("linux-image-" + kernel)
	}
	s.asksForRestart("linux-base")
}

// program puts one of the stand-ins on PATH, as the package that brings it does.
func (s *gpuServer) program(name string) {
	s.write("usr/bin/"+name, "")
	if _, err := os.Lstat(s.file("bin/" + name)); err != nil {
		must(os.Symlink(self(), s.file("bin/"+name)))
	}
}

func self() string {
	exe, err := os.Executable()
	must(err)
	return exe
}

func (s *gpuServer) addKernel(version string, initrd bool) {
	s.write("boot/vmlinuz-"+version, "a kernel")
	if initrd {
		s.write("boot/initrd.img-"+version, "an initrd")
	}
	s.write("lib/modules/"+version+"/modules.dep", "")
}

// nextKernel is the newest one in /boot, which GRUB starts.
func (s *gpuServer) nextKernel() string {
	images, err := filepath.Glob(s.root("boot/vmlinuz-*"))
	must(err)
	newest := ""
	for _, f := range images {
		if v := strings.TrimPrefix(filepath.Base(f), "vmlinuz-"); newest == "" || abi(v) > abi(newest) {
			newest = v
		}
	}
	return newest
}

// abi is the number that tells the test's kernels of one server apart: 155 of 6.8.0-155-generic.
func abi(kernel string) int {
	n, err := strconv.Atoi(strings.Split(kernel, "-")[1])
	must(err)
	return n
}

func (s *gpuServer) aptCache(args []string) int {
	all := len(args) == 2 && args[0] == "show"
	if !all && (len(args) != 3 || args[0] != "show" || args[1] != "--no-all-versions") {
		return s.unknown("apt-cache", args)
	}
	name := args[len(args)-1]
	if s.RealApt != "" {
		out, code := s.realApt("apt-cache", args...)
		fmt.Print(out)
		return code
	}
	if branch, ok := strings.CutPrefix(name, "nvidia-driver-"); ok && !s.NoLists && !s.NoDriver {
		branch = strings.TrimSuffix(branch, "-server-open")
		if b, err := os.ReadFile(filepath.Join(s.Data, "driver-"+branch+".txt")); err == nil {
			fmt.Print(string(b))
			return 0
		}
		s.problem("apt-cache looks for the branch %s, which is not one of gpuDriverBranches", branch)
	}
	if !all {
		return s.say(100, "E: No packages found")
	}
	versions := s.versions(name)
	if s.NoLists || len(versions) == 0 {
		return s.say(100, "E: No packages found")
	}
	module := followsKernel.FindStringSubmatch(name)
	for _, v := range versions {
		fmt.Printf("Package: %s\nArchitecture: amd64\nVersion: %s\nPriority: optional\nDepends: %s%s-%s (= %s), nvidia-kernel-common-580-server (>= 580.196.07)\n\n",
			name, v, module[1], kernelOf(v), module[2], v)
	}
	return 0
}

func (s *gpuServer) aptMark(args []string) int {
	if len(args) != 2 || args[0] != "auto" {
		return s.unknown("apt-mark", args)
	}
	if s.Packages[args[1]].Status != "installed" {
		return s.say(100, "E: Unable to locate package "+args[1])
	}
	s.did("mark %s", strings.Join(args, " "))
	return 0
}

func (s *gpuServer) dpkgQuery(args []string) int {
	if len(args) < 3 || len(args) > 4 || args[0] != "-W" || args[1] != "-f" {
		return s.unknown("dpkg-query", args)
	}
	pattern := append(args, "*")[3]
	found := false
	for _, name := range sortedKeys(s.Packages) {
		if ok, err := path.Match(pattern, name); err != nil || !ok {
			continue
		}
		found = true
		p := s.Packages[name]
		flag := "ok"
		if p.Again {
			flag = "reinstreq"
		}
		fmt.Print(strings.NewReplacer("${db:Status-Status}", p.Status, "${db:Status-Eflag}", flag, "${Package}", name, "${Version}", p.Version,
			"${Depends}", p.Depends, `\n`, "\n").Replace(args[2]))
	}
	if !found {
		return s.say(1, "dpkg-query: no packages found matching "+pattern)
	}
	return 0
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func (s *gpuServer) dpkg(args []string) int {
	switch strings.Join(args, " ") {
	case "--print-architecture":
		fmt.Println(s.Arch)
		return 0
	case "--configure -a":
		s.limited("dpkg", "")
		if s.DpkgLocked > 0 {
			s.DpkgLocked--
			return s.say(2, "dpkg: error: dpkg frontend lock was locked by another process with pid 1234\nNote: removing the lock file is always wrong, can damage the locked area\nand the entire system. See <https://wiki.debian.org/Teams/Dpkg/FAQ#db-lock>.")
		}
		s.Interrupted = false // a package that was cut off while it was unpacked stays as it is, for apt to install again
		for _, name := range sortedKeys(s.Packages) {
			if p := s.Packages[name]; !p.Again && (p.Status == "half-configured" || p.Status == "unpacked") {
				s.did("configure %s", name)
				fmt.Printf("Setting up %s (%s) ...\n", name, p.Version)
				s.unpack(name, p.Version)
			}
		}
		return s.wantsAgain()
	}
	return s.unknown("dpkg", args)
}

// wantsAgain is what dpkg says of a package that was cut off at the end of its unpacking, in every job.
func (s *gpuServer) wantsAgain() int {
	for name, p := range s.Packages {
		if p.Again && p.Status == "unpacked" {
			return s.say(1, "dpkg: error processing package "+name+" (--configure):\n package is in a very bad inconsistent state; you should\n reinstall it before attempting configuration\nErrors were encountered while processing:\n "+name)
		}
	}
	return 0
}

// ---- Docker and the toolkit -----------------------------------------------------------------------------------------

func (s *gpuServer) hasCDI() bool {
	_, err := os.Stat(s.root("var/run/cdi/nvidia.yaml"))
	return err == nil
}

// print is docker's --format: a Go template on the fields that Docker has.
func (s *gpuServer) print(format string, data any) int {
	t, err := template.New("").Funcs(template.FuncMap{"json": func(v any) string {
		b, err := json.Marshal(v)
		must(err)
		return string(b)
	}}).Parse(format)
	if err == nil {
		err = t.Execute(os.Stdout, data)
	}
	fmt.Println()
	if err != nil {
		return s.say(1, "template: "+err.Error())
	}
	return 0
}

func (s *gpuServer) docker(args []string) int {
	d := &s.Docker
	if s.Luna != nil && !slices.Contains([]string{"podman", "down", "hangs"}, d.Kind) {
		if code, known := s.lunaDocker(args); known {
			return code
		}
	}
	if d.Kind == "podman" {
		if slices.Equal(args, []string{"--version"}) {
			fmt.Println("podman version 5.2.2")
			return 0
		}
		if args[0] == "info" || args[0] == "run" {
			return s.say(125, "Error: template: info:1:8: executing \"info\" at <.DiscoveredDevices>: can't evaluate field DiscoveredDevices in type *define.Info")
		}
		return 0
	}
	if slices.Equal(args, []string{"--version"}) {
		fmt.Println("Docker version " + d.Version + ", build a82e528")
		return 0
	}
	if d.Kind == "hangs" {
		return s.hang()
	}
	formatted := len(args) == 3 && args[1] == "--format"
	if d.Kind == "down" {
		if formatted && args[0] == "info" {
			s.print(args[2], dockerInfo{})
		}
		return s.say(1, "failed to connect to the docker API at unix:///var/run/docker.sock; check if the path is correct and if the daemon is running: dial unix /var/run/docker.sock: connect: no such file or directory")
	}
	switch {
	case formatted && args[0] == "info":
		return s.info(args[2])
	case formatted && args[0] == "ps":
		for _, name := range d.Running {
			if code := s.print(args[2], struct{ Names string }{name}); code != 0 {
				return code
			}
		}
		return 0
	case len(args) == 3 && args[0] == "rm" && args[1] == "-f":
		if i := slices.Index(d.Running, args[2]); i >= 0 {
			if args[2] != "lunafold-gpu-check" {
				s.problem("docker removes %s", args[2])
			}
			d.Running = slices.Delete(d.Running, i, i+1)
			fmt.Println(args[2])
		}
		return 0
	case args[0] == "run":
		return s.dockerRun(args[1:])
	}
	return s.unknown("docker", args)
}

type dockerInfo struct {
	ServerVersion, OperatingSystem, DockerRootDir string
	SecurityOptions                               []string
	Runtimes                                      map[string]any
	DiscoveredDevices                             []dockerDevice
}

type dockerDevice struct{ Source, ID string }

func (s *gpuServer) info(format string) int {
	d := &s.Docker
	info := dockerInfo{ServerVersion: d.Version, OperatingSystem: "Ubuntu 24.04.3 LTS", DockerRootDir: "/var/lib/docker",
		SecurityOptions: []string{"name=apparmor", "name=seccomp,profile=builtin", "name=cgroupns"}, Runtimes: map[string]any{}}
	switch d.Kind {
	case "snap":
		info.OperatingSystem, info.DockerRootDir = "Ubuntu Core 24", "/var/snap/docker/common/var-lib-docker"
	case "rootless":
		info.SecurityOptions = append(info.SecurityOptions, "name=rootless")
		info.DockerRootDir = "/home/ubuntu/.local/share/docker"
	case "desktop":
		info.OperatingSystem = "Docker Desktop"
	}
	for _, r := range d.Runtimes {
		info.Runtimes[r] = map[string]string{"path": r}
	}
	if d.CDI && s.hasCDI() {
		if d.Late > 0 {
			d.Late--
		} else {
			info.DiscoveredDevices = []dockerDevice{{"cdi", "nvidia.com/gpu=0"}, {"cdi", "nvidia.com/gpu=all"}}
		}
	}
	if d.Version < "28.2" && strings.Contains(format, "DiscoveredDevices") {
		fmt.Println()
		return s.say(1, "template: :1:7: executing \"\" at <.DiscoveredDevices>: can't evaluate field DiscoveredDevices in type system.dockerInfo")
	}
	return s.print(format, info)
}

// dockerRun is the small run, whose command is part of the contract (machine.md §7.6).
func (s *gpuServer) dockerRun(args []string) int {
	d := &s.Docker
	s.limited("the small run", "gpuCheckTimeoutS")
	all := strings.Join(args, " ")
	image, script := gpuImage, s.file("gpu-check.py")
	if s.Luna != nil {
		image, script = s.Luna.Box.Config.Image, s.root(lunaHome+"/pieces/gpu-check.py")
	}
	const front = "--rm -i --pull never --network none --name lunafold-gpu-check "
	middle := " --entrypoint /usr/bin/python3 " + image + " -I - "
	options, end, ok := strings.Cut(strings.TrimPrefix(all, front), middle)
	mode := map[string]string{
		"--device nvidia.com/gpu=all": "nvidia-cdi",
		"--runtime nvidia -e NVIDIA_VISIBLE_DEVICES=all -e NVIDIA_DRIVER_CAPABILITIES=compute,utility,video,graphics": "nvidia-runtime",
		"--device /dev/kfd --device /dev/dri": "amd-devices",
	}[options]
	maker, light, _ := strings.Cut(end, " ")
	want := "nvidia"
	if mode == "amd-devices" {
		want = "amd"
	}
	if !ok || !strings.HasPrefix(all, front) || mode == "" || maker != want || light != "" && light != "light" {
		s.problem("the small run is not the contract's: docker run %s", all)
		return 125
	}
	in, err := os.Stdin.Stat()
	check, err2 := os.Stat(script)
	if err != nil || err2 != nil || !os.SameFile(in, check) {
		s.problem("the small run does not get gpu-check.py on its stdin")
	}
	s.did("run %s", strings.TrimSpace(mode+" "+light))
	refused := func(why string) int {
		return s.say(125, "docker: Error response from daemon: "+why+"\n\nRun 'docker run --help' for more information")
	}
	switch {
	case slices.Contains(d.Running, "lunafold-gpu-check"):
		return refused(`Conflict. The container name "/lunafold-gpu-check" is already in use by container "7b1ab174c204". You have to remove (or rename) that container to be able to reuse that name.`)
	case mode == "nvidia-cdi" && !(d.CDI && s.hasCDI()):
		return refused("CDI device injection failed: unresolvable CDI devices nvidia.com/gpu=all")
	case mode == "nvidia-cdi" && d.Stale:
		return refused("CDI device injection failed: failed to stat CDI host device \"/dev/nvidia0\": no such file or directory")
	case mode == "nvidia-runtime" && !slices.Contains(d.Runtimes, "nvidia"):
		return refused("unknown or invalid runtime name: nvidia")
	case strings.HasPrefix(d.Run, "refused:"):
		return refused(strings.TrimPrefix(d.Run, "refused:"))
	case d.Run == "hangs":
		d.Running = append(d.Running, "lunafold-gpu-check")
		return s.hang()
	case d.Run == "crashes": // in the driver's library, without a word
		return 139
	}
	return s.check(maker, light)
}

// check is what gpu-check.py says in a container that has the card.
func (s *gpuServer) check(maker, light string) int {
	if words, failed := strings.CutPrefix(s.Docker.Run, "failed:"); failed {
		fmt.Printf("check=failed\ncard=\ncount=\nmemory_mb=\ncuda=\ndetail=%s\n", words)
		return 1
	}
	verdict, count, first := "ok", 0, card{}
	for _, c := range s.Cards {
		if maker == "nvidia" && c.Driver == "nvidia" || maker == "amd" && c.Driver == "amdgpu" {
			if count++; count == 1 {
				first = c
			}
		}
	}
	if light != "" || s.Docker.Run == "busy" {
		verdict = "busy"
	}
	if maker == "amd" {
		fmt.Printf("check=%s\ncard=\ncount=%d\nmemory_mb=\ncuda=\ndetail=\n", verdict, count)
		return 0
	}
	fmt.Printf("check=%s\ncard=%s\ncount=%d\nmemory_mb=%d\ncuda=13\ndetail=\n", verdict, first.Name, count, first.MiB)
	return 0
}

func (s *gpuServer) configFile() string { return s.root("etc/docker/daemon.json") }

// configured says whether the file for Docker has the runtime nvidia.
func (s *gpuServer) configured() bool {
	b, err := os.ReadFile(s.configFile())
	if err != nil {
		return false
	}
	var config struct{ Runtimes map[string]any }
	return json.Unmarshal(b, &config) == nil && config.Runtimes["nvidia"] != nil
}

// twice says what a settings file and the options that dockerd was started with both set, which dockerd refuses.
func (s *gpuServer) twice(file string) string {
	b, _ := os.ReadFile(file)
	var config struct{ Hosts []string }
	if json.Unmarshal(b, &config) != nil || config.Hosts == nil || !slices.Contains(s.Docker.Flags, "-H") {
		return ""
	}
	return "the following directives are specified both as a flag and in the configuration file: hosts: (from flag: [fd://], from file: " + fmt.Sprint(config.Hosts) + ")"
}

func (s *gpuServer) dockerd(args []string) int {
	n := len(args) - 3
	if n < 0 || args[n] != "--validate" || args[n+1] != "--config-file" {
		return s.unknown("dockerd", args)
	}
	if !slices.Equal(args[:n], s.Docker.Flags) {
		s.problem("dockerd checks a file with the options %q, and the one that runs has %q", args[:n], s.Docker.Flags)
	}
	if s.Docker.Version < "23" {
		return s.say(1, "Status: unknown flag: --validate\nSee 'dockerd --help'., Code: 125")
	}
	file := args[n+2]
	why := s.twice(file)
	if b, err := os.ReadFile(file); err != nil {
		why = "no such file or directory"
	} else if s.Docker.Refuses || !json.Valid(b) {
		why = "the following directives don't match any configuration option: runtime"
	}
	if why != "" {
		return s.say(1, "unable to configure the Docker daemon with file "+file+": "+why)
	}
	fmt.Println("configuration OK")
	return 0
}

func (s *gpuServer) nvidiaCtk(args []string) int {
	if len(args) != 5 || strings.Join(args[:4], " ") != "runtime configure --runtime=docker --config" {
		return s.unknown("nvidia-ctk", args)
	}
	file := args[4]
	config := map[string]any{}
	if b, err := os.ReadFile(file); err == nil && len(b) > 0 {
		if err := json.Unmarshal(b, &config); err != nil {
			return s.say(1, `time="2026-12-21T10:00:00Z" level=error msg="unable to load config for runtime docker: `+err.Error()+`"`)
		}
	}
	runtimes, _ := config["runtimes"].(map[string]any)
	if runtimes == nil {
		runtimes = map[string]any{}
	}
	runtimes["nvidia"] = map[string]any{"args": []string{}, "path": "nvidia-container-runtime"}
	config["runtimes"] = runtimes
	b, err := json.MarshalIndent(config, "", "    ")
	must(err)
	must(os.MkdirAll(filepath.Dir(file), 0o755))
	must(os.WriteFile(file, append(b, '\n'), 0o644))
	s.did("configure the runtime")
	return s.say(0, `time="2026-12-21T10:00:00Z" level=info msg="It is recommended that docker daemon be restarted."`)
}

func (s *gpuServer) systemctl(args []string) int {
	d := &s.Docker
	failed := func(unit string) int {
		return s.say(1, "Job for "+unit+" failed because the control process exited with error code.\nSee \"systemctl status "+unit+"\" and \"journalctl -xeu "+unit+"\" for details.")
	}
	switch strings.Join(args, " ") {
	case "restart nvidia-cdi-refresh.service", "start nvidia-cdi-refresh.service":
		if _, err := os.Stat(s.root("usr/lib/systemd/system/nvidia-cdi-refresh.service")); err != nil {
			return s.say(5, "Failed to "+args[0]+" nvidia-cdi-refresh.service: Unit nvidia-cdi-refresh.service not found.")
		}
		if !slices.Contains(s.Loaded, "nvidia") {
			return failed("nvidia-cdi-refresh.service")
		}
		s.did("write the CDI file")
		s.write("var/run/cdi/nvidia.yaml", cdiFile())
		return 0
	case "reload docker":
		if d.Kind == "down" {
			return s.say(1, "Failed to reload docker.service: Unit docker.service is not active.")
		}
		s.did("reload docker")
		if s.Box {
			signalDocker(syscall.SIGHUP)
		}
		if d.Deaf || s.twice(s.configFile()) != "" {
			return 0 // systemctl has sent the signal, and what Docker makes of it stands in Docker's log
		}
		d.Runtimes = slices.DeleteFunc(d.Runtimes, func(name string) bool { return name == "nvidia" })
		if s.configured() {
			d.Runtimes = append(d.Runtimes, "nvidia")
		}
		return 0
	}
	if s.Luna != nil {
		return s.lunaUnit(args)
	}
	return s.unknown("systemctl", args)
}

// ---- a server for a test --------------------------------------------------------------------------------------------

const (
	gpuImage    = "ghcr.io/hazemdawahi/lunafold-machine:0.2.0@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	currentBoot = "0f3c6c5e-5b0c-4f57-9d0e-1c7f7f0f0a01"
)

var (
	l4 = card{Vendor: "10de", Device: "27b8", Class: "030200", PCI: "NVIDIA Corporation AD104GL [L4]", Name: "NVIDIA L4", MiB: 23034}
	// Every server has some of these; none of them is a GPU that Lunafold sets up.
	otherCards = []card{
		{Vendor: "8086", Device: "1237", Class: "060000", PCI: "Intel Corporation 440FX - 82441FX PMC [Natoma]"},
		{Vendor: "1d0f", Device: "1111", Class: "030000", PCI: "Amazon.com, Inc. Device 1111"},
		{Vendor: "10de", Device: "22bb", Class: "040300", PCI: "NVIDIA Corporation AD104 High Definition Audio Controller"},
	}
)

func osRelease(id, version string) string {
	return "PRETTY_NAME=\"A server\"\nNAME=\"Linux\"\nVERSION_ID=\"" + version + "\"\nID=" + id + "\nID_LIKE=debian\n"
}

// newGPUServer is a new cloud server whose packages are those of a set of plans, with an NVIDIA L4 and nothing for it,
// Docker 29 from Ubuntu and Lunafold's own container; edit makes it another one.
func newGPUServer(t *testing.T, plans string, edit func(*gpuServer)) *gpuServer {
	t.Helper()
	if os.Getenv("DEPLOY_TEST_SHELL_IMAGE") != "" && os.Getenv("GPU_TEST_INSIDE") == "" {
		t.Skip("TestGPUOnUbuntu runs it, on Linux as the servers do, and much faster than a Mac starts programs")
	}
	kinds := map[string]struct{ release, kernel, flavour, beside string }{ // beside: a second kernel that is installed
		"jammy-virtual-new":      {"22.04", "5.15.0-208-generic", "virtual", ""},
		"jammy-virtual-old":      {"22.04", "5.15.0-190-generic", "virtual", ""},
		"noble-virtual-new":      {"24.04", "6.8.0-155-generic", "virtual", ""},
		"noble-virtual-old":      {"24.04", "6.8.0-136-generic", "virtual", ""},
		"noble-virtual-held":     {"24.04", "6.8.0-136-generic", "virtual", ""},
		"noble-virtual-security": {"24.04", "6.8.0-155-generic", "virtual", ""}, // security updates only: 163 is out
		"noble-virtual-pending":  {"24.04", "6.8.0-136-generic", "virtual", "6.8.0-163-generic"},
		"noble-virtual-lost":     {"24.04", "6.8.0-163-generic", "virtual", "6.8.0-149-generic"},
		"noble-aws-1018":         {"24.04", "7.0.0-1018-aws", "aws", ""},
		"noble-azure-new":        {"24.04", "7.0.0-1020-azure", "azure", ""},
		"resolute-virtual-first": {"26.04", "7.0.0-14-generic", "virtual", ""}, // the release's first kernel, whose module the archive still has
		"resolute-virtual-new":   {"26.04", "7.0.0-48-generic", "virtual", ""},
		"resolute-virtual-old":   {"26.04", "7.0.0-30-generic", "virtual", ""},
	}
	kind, ok := kinds[plans]
	if !ok {
		t.Fatalf("no server with the plans %s", plans)
	}
	s := &gpuServer{
		dir: t.TempDir(), script: gpuScript, Data: filepath.Join(deployDir, "test", "testdata", "gpu", "apt"), Numbers: gpuNumbers(t),
		OS: osRelease("ubuntu", kind.release), Arch: "amd64", Kernel: kind.kernel, Free: 27000, Boot: 27000,
		Up: 312.45, Boots: 1, Logins: []login{{"1", "user", "ubuntu"}},
		Ports: []string{
			`LISTEN 0      4096   127.0.0.53%lo:53         0.0.0.0:*    users:(("systemd-resolve",pid=601,fd=15))`,
			`LISTEN 0      4096       127.0.0.1:42793      0.0.0.0:*    users:(("containerd",pid=911,fd=9))`,
			`LISTEN 0      4096         0.0.0.0:22         0.0.0.0:*    users:(("sshd",pid=1012,fd=3),("systemd",pid=1,fd=123))`,
			`LISTEN 0      4096               *:22               *:*    users:(("sshd",pid=1012,fd=4),("systemd",pid=1,fd=124))`,
		},
		Cards: append(slices.Clone(otherCards), l4), Loaded: slices.Clone(ubuntuModules),
		Plans: plans, Packages: map[string]pkg{"libc6": {Status: "installed"}, "openssh-server": {Status: "installed"}, "docker.io": {Status: "installed"}},
		Docker: docker{Version: "29.1.3", CDI: true, Runtimes: []string{"io.containerd.runc.v2", "runc"}, Running: []string{"lunafold-machine"},
			Flags: []string{"-H", "fd://", "--containerd=/run/containerd/containerd.sock"}},
		Lacks: map[string]string{}, Builtin: map[string]string{}, Broken: map[string]string{},
	}
	for _, name := range []string{"linux-", "linux-headers-"} {
		s.Packages[name+kind.flavour] = pkg{Status: "installed"}
	}
	b, err := os.ReadFile(filepath.Join(s.Data, plans+".dpkg.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(b)) {
		words := strings.SplitN(strings.TrimSuffix(line, "\n"), " ", 3)
		s.Packages[words[1]] = pkg{Status: words[0], Depends: words[2]}
	}
	for _, d := range []string{"root/usr/lib", "root/run", "root/var/log/journal", "bin", "tmp"} {
		must(os.MkdirAll(s.file(d), 0o755))
	}
	s.link("usr/lib", "lib")
	s.link("../run", "var/run")
	s.addKernel(s.Kernel, true)
	if kind.beside != "" {
		s.addKernel(kind.beside, true)
	}
	if strings.HasPrefix(s.Kernel, "7.") && kind.flavour != "azure" { // these kernels have nouveau in their main package
		s.Loaded = append(s.Loaded, "nouveau")
		s.hold("nouveau")
	}
	if edit != nil {
		edit(s)
	}

	for name := range gpuPrograms {
		if name != "nvidia-smi" && name != "nvidia-ctk" && !(name == "docker" && s.Docker.Kind == "none") {
			must(os.Symlink(self(), s.file("bin/"+name)))
		}
	}
	for _, name := range basicTools {
		tool, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		must(os.Symlink(tool, s.file("bin/"+name)))
	}
	s.boot(currentBoot)
	must(os.WriteFile(s.file("gpu-check.py"), []byte("# what docker run must get on its stdin\n"), 0o644))
	s.save()
	return s
}

// boot writes what a start of the server leaves.
func (s *gpuServer) boot(id string) {
	s.write("etc/os-release", s.OS)
	if s.Up >= 0 {
		s.write("proc/uptime", fmt.Sprintf("%.2f 100.00\n", s.Up))
	}
	s.write("proc/version", "Linux version "+s.Kernel+"\n")
	s.write("proc/sys/kernel/osrelease", s.Kernel+"\n")
	s.write("proc/sys/kernel/random/boot_id", id+"\n")
	s.write("proc/self/cgroup", "0::/user.slice/user-1000.slice/session-1.scope\n")
	s.write("sys/fs/cgroup/system.slice/cloud-final.service/cgroup.procs", "")
	if s.Startup != "" {
		s.write("sys/fs/cgroup/system.slice/"+s.Startup+"/cgroup.procs", "1501\n")
	}
	if s.Docker.Kind == "" {
		s.write("run/docker.pid", "912")
		s.write("proc/912/cmdline", strings.Join(append([]string{"/usr/bin/dockerd"}, s.Docker.Flags...), "\x00")+"\x00")
	}
	s.kernelFiles()
}

// restart is what the owner's restart does: the newest kernel starts, nvidia loads by itself where the kernel has it,
// and the toolkit writes its file before Docker starts.
func (s *gpuServer) restart() {
	s.load()
	s.Up, s.Boots = 40, s.Boots+1
	if !s.SameKernel {
		s.Kernel = s.nextKernel()
	}
	s.Loaded, s.Module = slices.Clone(ubuntuModules), ""
	if slices.ContainsFunc(s.Cards, func(c card) bool { return c.Driver == "amdgpu" }) {
		s.Loaded = append(s.Loaded, "amdgpu")
	}
	s.hold("")
	if s.Reset {
		s.Reset, s.SMI = false, ""
	}
	must(os.RemoveAll(s.root("run")))
	must(os.MkdirAll(s.root("run"), 0o755))
	if s.Stays {
		s.Loaded = append(s.Loaded, "nouveau")
		s.hold("nouveau")
	} else if s.has(s.Kernel, "nvidia") && s.Refuses == "" {
		s.loadModule("nvidia")
		if _, err := os.Stat(s.root("usr/lib/systemd/system/nvidia-cdi-refresh.service")); err == nil {
			s.write("var/run/cdi/nvidia.yaml", cdiFile())
		}
	}
	s.boot(fmt.Sprintf("77f0c1a2-93f4-4c55-8c7e-3f1c55d2be%02d", s.Boots))
	if s.Luna != nil {
		s.Luna.Later = 0
		s.dockerStarts()
	}
	s.save()
}

// snapshot is every file of the server: its kind, mode, time and text.
func (s *gpuServer) snapshot() map[string]string {
	files := map[string]string{}
	root := s.root("")
	must(filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		must(err)
		info, err := d.Info()
		must(err)
		text := fmt.Sprint(info.Mode(), " ", info.ModTime().UnixNano(), " ")
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			must(err)
			text += string(b)
		} else if info.Mode()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			must(err)
			text += target
		}
		rel, err := filepath.Rel(root, p)
		must(err)
		files[rel] = text
		return nil
	}))
	return files
}

// changedFiles are the files that differ between two snapshots.
func changedFiles(before, after map[string]string) []string {
	var changed []string
	for p, text := range after {
		if before[p] != text {
			changed = append(changed, p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			changed = append(changed, p)
		}
	}
	slices.Sort(changed)
	return changed
}
