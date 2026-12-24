//go:build darwin

package hardware

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func system(_ context.Context, o Options) contract.Hardware {
	cpus, _ := unix.SysctlUint32("hw.logicalcpu")
	memory, _ := unix.SysctlUint64("hw.memsize")
	model, _ := unix.Sysctl("machdep.cpu.brand_string")
	return contract.Hardware{
		CPUs:        number(uint64(cpus), contract.HardwareCpusMax, nil),
		CPUModel:    contract.HardwareText(model),
		MemoryBytes: number(memory, contract.HardwareBytesMax, nil),
		Xcode:       xcode(o.Root),
	}
}

// xcode looks for Xcode in its usual place and where xcode-select points, which is the command line tools on a Mac
// without it. xcodebuild and xcrun would say it too, and can open a window.
func xcode(root string) bool {
	const inside = ".app/Contents/Developer"
	chosen, _ := os.Readlink(filepath.Join(root, "var/db/xcode_select_link"))
	for _, dir := range []string{"/Applications/Xcode" + inside, chosen} {
		if strings.HasSuffix(filepath.Clean(dir), inside) {
			if _, err := os.Stat(filepath.Join(root, dir)); err == nil {
				return true
			}
		}
	}
	return false
}

func blockSize(fs *unix.Statfs_t) uint64 { return uint64(fs.Bsize) }
