//go:build linux || darwin

package hardware

// A Mac builds this file for its tests, and for disk.

import (
	"bufio"
	"cmp"
	"context"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func readLinux(ctx context.Context, o Options) contract.Hardware {
	h := contract.Hardware{CPUModel: contract.HardwareText(o.field("proc/cpuinfo", "model name"))} // an ARM processor has none
	kib, _, _ := strings.Cut(o.field("proc/meminfo", "MemTotal"), " ")
	cpus, memory := o.limits()
	h.CPUs, h.MemoryBytes = cpus, number(parse(kib)*1024, contract.HardwareBytesMax, memory)
	h.GPUs = o.gpus(ctx, o.others)
	return h
}

// limits are the smallest ones of the control groups that this process is in, from its own up to the top one that it
// sees; nil without one. Half a CPU counts as a whole one.
func (o Options) limits() (cpus, memory *int64) {
	least := func(limit **int64, n uint64) {
		if n > 0 && n <= contract.HardwareBytesMax { // version 1 says "no limit" with a huge number
			*limit = number(n, contract.HardwareBytesMax, *limit)
		}
	}
	share := func(quota, period string) {
		if q, p := parse(quota), parse(period); p > 0 {
			least(&cpus, q/p+min(q%p, 1))
		}
	}
	for line := range strings.Lines(o.read("proc/self/cgroup")) { // "0::/a/b", or "4:cpu,cpuacct:/a/b" in version 1
		_, rest, _ := strings.Cut(strings.TrimSpace(line), ":")
		controllers, group, _ := strings.Cut(rest, ":")
		// A container can see its own group as the top one and still have the host's name for it: that folder is not there.
		for dir := path.Clean("/" + group); ; dir = path.Dir(dir) {
			for _, controller := range strings.Split(controllers, ",") {
				at := func(name string) string { return strings.TrimSpace(o.read("sys/fs/cgroup", controller, dir, name)) }
				switch controller {
				case "":
					quota, period, _ := strings.Cut(at("cpu.max"), " ")
					share(quota, period)
					least(&memory, parse(at("memory.max")))
				case "cpu":
					share(at("cpu.cfs_quota_us"), at("cpu.cfs_period_us"))
				case "memory":
					least(&memory, parse(at("memory.limit_in_bytes")))
				}
			}
			if dir == "/" {
				break
			}
		}
	}
	return cpus, memory
}

// nvidia runs the driver's own tool, from the system's folders only and never from PATH: a runner is root, and a folder
// on PATH can belong to the agent's user.
func (o Options) nvidia(ctx context.Context) []contract.HardwareGPU {
	for _, dir := range []string{"usr/bin", "usr/lib/wsl/lib"} {
		file := filepath.Join(o.Root, dir, "nvidia-smi")
		if _, err := os.Stat(file); err != nil {
			continue
		}
		return cardsIn(o.run(ctx, file, askCards...))
	}
	return nil
}

// others are the cards of AMD and Intel (D-1165). A container sees the files of its host's cards too, and has a card only
// with the device file that a program opens: its render node.
func (o Options) others() (list []found) {
	devices, _ := filepath.Glob(filepath.Join(o.Root, "sys/bus/pci/devices/*"))
	computing := o.computing()
	for _, dir := range devices {
		at := func(name string) string {
			raw, _ := os.ReadFile(filepath.Join(dir, name))
			return strings.TrimSpace(string(raw))
		}
		id := func(name string) string { return strings.TrimPrefix(at(name), "0x") }
		class, vendor, device := id("class"), id("vendor"), id("device")
		link, _ := os.Readlink(filepath.Join(dir, "driver"))
		driver, display := filepath.Base(link), strings.HasPrefix(class, "03")
		hasNode := func(which func(name string) bool) bool {
			nodes, _ := filepath.Glob(filepath.Join(dir, "drm/renderD*"))
			return slices.ContainsFunc(nodes, func(path string) bool { return which(filepath.Base(path)) })
		}
		switch {
		case vendor == "1002" && driver == "amdgpu" && (display || strings.HasPrefix(class, "1200")): // some server cards are 1200
			name := cmp.Or(at("product_name"), o.amdName(device, id("revision")), o.pciName(vendor, device))
			usable := hasNode(func(node string) bool { return slices.Contains(computing, node) })
			list = append(list, found{0x1002, name, parse(at("mem_info_vram_total")), usable})
		case vendor == "8086" && (driver == "i915" || driver == "xe") && display && !strings.HasPrefix(filepath.Base(dir), "0000:00:"): // there sits the built-in one
			usable := hasNode(func(node string) bool { return o.has("dev/dri", node) })
			list = append(list, found{0x8086, o.pciName(vendor, device), 0, usable}) // no file says its memory
		}
	}
	return list
}

// computing are the render nodes of AMD's cards that a program here can compute on, by the rules of ROCm's own library:
// /dev/kfd and the node are here, and the kernel's list of what computes has the card. It leaves some out, such as one in a
// slot without PCIe atomics, and a container cannot read there of a card that it was not given.
func (o Options) computing() (nodes []string) {
	if !o.has("dev/kfd") {
		return nil
	}
	const list = "sys/class/kfd/kfd/topology/nodes"
	dirs, _ := os.ReadDir(filepath.Join(o.Root, list))
	for _, dir := range dirs {
		for line := range strings.Lines(o.read(list, dir.Name(), "properties")) {
			minor, ok := strings.CutPrefix(strings.TrimSpace(line), "drm_render_minor ") // 0 for the processor
			if node := "renderD" + minor; ok && o.has("dev/dri", node) {
				nodes = append(nodes, node)
			}
		}
	}
	return nodes
}

// amdName is the name in libdrm's list, whose lines are "744C,	C8,	AMD Radeon RX 7900 XTX".
func (o Options) amdName(device, revision string) (name string) {
	o.lines("usr/share/libdrm/amdgpu.ids", func(line string) bool {
		f := strings.SplitN(line, ",", 3)
		if len(f) == 3 && strings.EqualFold(strings.TrimSpace(f[0]), device) && strings.EqualFold(strings.TrimSpace(f[1]), revision) {
			name = strings.TrimSpace(f[2])
		}
		return name == ""
	})
	return name
}

// pciName is what the list of all PCI devices has in square brackets: "<tab>56a0  DG2 [Arc A770]", below the line of its
// maker. Other makers have a device of the same number, and a line with two tabs is a board.
func (o Options) pciName(vendor, device string) (name string) {
	for _, file := range []string{"usr/share/misc/pci.ids", "usr/share/hwdata/pci.ids"} {
		inside := false
		o.lines(file, func(line string) bool {
			if line == "" || line[0] == '#' {
				return true
			}
			if line[0] != '\t' {
				ended := inside
				inside = hasID(line, vendor)
				return !ended
			}
			if !inside || !hasID(line[1:], device) {
				return true
			}
			if from, to := strings.LastIndex(line, "["), strings.LastIndex(line, "]"); from >= 0 && from < to {
				name = strings.TrimSpace(line[from+1 : to])
			}
			return false
		})
		if name != "" {
			break
		}
	}
	return name
}

// hasID reports whether a line of pci.ids is the one of a number.
func hasID(line, id string) bool {
	first, _, _ := strings.Cut(line, " ")
	return id != "" && strings.EqualFold(first, id)
}

// lines gives each line of a file below Root to f until that returns false.
func (o Options) lines(file string, f func(string) bool) {
	r, err := os.Open(filepath.Join(o.Root, file))
	if err != nil {
		return
	}
	defer r.Close()
	for lines := bufio.NewScanner(r); lines.Scan() && f(lines.Text()); {
	}
}

// has reports whether there is a file below Root.
func (o Options) has(name ...string) bool {
	_, err := os.Stat(filepath.Join(append([]string{o.Root}, name...)...))
	return err == nil
}

const killGrace = time.Second // for a tool that is over and whose children keep its output open

// run is what a tool printed, whatever its status; nothing when it took longer than the limit. Its children end with it.
func (o Options) run(ctx context.Context, file string, args ...string) string {
	limited, end := context.WithTimeout(ctx, o.limit)
	defer end()
	// A tool that waits for a broken driver does not even end when it is killed: then it is left alone.
	last, stop := context.WithTimeout(context.WithoutCancel(ctx), o.limit+2*killGrace)
	defer stop()
	return within(last, func() string {
		var out output
		cmd := exec.CommandContext(limited, file, args...)
		cmd.Dir, cmd.Env, cmd.Stdout = "/", []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}, &out
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if o.User != nil {
			cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(o.User.UID), Gid: uint32(o.User.GID)}
		}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = killGrace
		_ = cmd.Run()
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // what it left behind
		}
		if limited.Err() != nil {
			return "" // its last line can be half a number
		}
		return string(out)
	})
}

// output keeps the first 64 KiB, far more than a line for each card.
type output []byte

func (o *output) Write(p []byte) (int, error) {
	*o = append(*o, p[:min(len(p), 64<<10-len(*o))]...)
	return len(p), nil
}

// read is a file below Root, "" when it cannot be read.
func (o Options) read(name ...string) string {
	raw, _ := os.ReadFile(filepath.Join(append([]string{o.Root}, name...)...))
	return string(raw)
}

// field is the value of a file's first line "name : value".
func (o Options) field(file, name string) (value string) {
	o.lines(file, func(line string) bool {
		key, text, _ := strings.Cut(line, ":")
		if strings.TrimSpace(key) != name {
			return true
		}
		value = strings.TrimSpace(text)
		return false
	})
	return value
}

// parse is a whole number, 0 for anything else ("max", "-1", "[N/A]").
func parse(s string) uint64 {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func disk(path string) space {
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil {
		return space{}
	}
	return blocks(fs.Blocks, fs.Bavail, blockSize(&fs))
}
