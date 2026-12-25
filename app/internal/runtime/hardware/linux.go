//go:build linux || darwin

package hardware

// A Mac builds this file for its tests, and for disk.

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path"
	"path/filepath"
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
	if h.GPUs = o.nvidia(ctx); h.GPUs == nil {
		h.GPUs = o.amd()
	}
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
func (o Options) nvidia(ctx context.Context) (cards []contract.HardwareGPU) {
	for _, dir := range []string{"usr/bin", "usr/lib/wsl/lib"} {
		file := filepath.Join(o.Root, dir, "nvidia-smi")
		if _, err := os.Stat(file); err != nil {
			continue
		}
		for line := range strings.Lines(o.run(ctx, file, "--query-gpu=name,memory.total", "--format=csv,noheader,nounits")) {
			// What is no card is an error: the tool prints some with status 0. "[N/A]" is a card with no memory of its own.
			line = strings.TrimSpace(line)
			i := strings.LastIndex(line, ", ")
			if i < 0 || strings.HasPrefix(line, "[") {
				continue
			}
			const most = contract.HardwareBytesMax>>20 + 1 // one more than there can be, so that card leaves it out
			if mib, err := strconv.ParseUint(line[i+2:], 10, 64); err == nil || strings.HasPrefix(line[i+2:], "[") {
				cards = card(cards, line[:i], min(mib, most)<<20)
			}
		}
		return cards
	}
	return nil
}

// amd reads the driver's files. A container sees them without having the card, and has it only with /dev/kfd.
func (o Options) amd() (cards []contract.HardwareGPU) {
	if _, err := os.Stat(filepath.Join(o.Root, "dev/kfd")); err != nil {
		return nil
	}
	found, _ := filepath.Glob(filepath.Join(o.Root, "sys/class/drm/card*/device/product_name"))
	for _, file := range found {
		dir, _ := filepath.Rel(o.Root, filepath.Dir(file))
		cards = card(cards, o.read(dir, "product_name"), parse(strings.TrimSpace(o.read(dir, "mem_info_vram_total"))))
	}
	return cards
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
func (o Options) field(file, name string) string {
	f, err := os.Open(filepath.Join(o.Root, file))
	if err != nil {
		return ""
	}
	defer f.Close()
	for lines := bufio.NewScanner(f); lines.Scan(); {
		if key, value, _ := strings.Cut(lines.Text(), ":"); strings.TrimSpace(key) == name {
			return strings.TrimSpace(value)
		}
	}
	return ""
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
