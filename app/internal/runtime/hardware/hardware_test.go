//go:build linux || darwin

package hardware

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const gib = 1 << 30

func text(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// As Read does it on Linux, on this system too.
func onLinux(ctx context.Context, o Options, cpus int) contract.Hardware {
	if o.limit == 0 {
		o.limit = time.Minute
	}
	h := readLinux(ctx, o)
	h.CPUs = number(uint64(cpus), contract.HardwareCpusMax, h.CPUs)
	return h
}

func TestLinux(t *testing.T) {
	const memory = `"memoryBytes":67336343552` // 65758148 KiB
	for _, c := range []struct{ root, want string }{
		{"container", `{"cpus":2,"cpuModel":"Intel(R) Xeon(R) Platinum 8259CL CPU @ 2.50GHz","memoryBytes":2147483648}`},
		{"no-limit", `{"cpus":32,` + memory + `}`},
		{"nested", `{"cpus":1,"memoryBytes":8589934592}`}, // half a CPU further up, and the memory of the group between
		{"above", `{"cpus":32,` + memory + `}`},
		{"version-1", `{"cpus":3,"memoryBytes":4294967296}`},
		{"version-1-no-limit", `{"cpus":32,` + memory + `}`},
		{"nonsense", `{"cpus":32}`},
		{"amd", `{"cpus":32,"gpus":[{"model":"AMD Instinct MI210","vramBytes":68702699520},{"model":"AMD Instinct MI210"}]}`},
		{"not there", `{"cpus":32}`},
	} {
		if got := text(t, onLinux(t.Context(), Options{Root: filepath.Join("testdata", c.root)}, 32)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.root, got, c.want)
		}
	}
}

func TestAMDCardThatAContainerDoesNotHave(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("testdata/amd")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "dev/kfd")); err != nil {
		t.Fatal(err)
	}
	if got := onLinux(t.Context(), Options{Root: root}, 1); got.GPUs != nil {
		t.Errorf("cards: %s", text(t, got.GPUs))
	}
}

// smi makes a root with an nvidia-smi that runs script. It runs once before, since a Mac looks at a new program first.
func smi(t *testing.T, dir, script string) Options {
	t.Helper()
	root := t.TempDir()
	file := filepath.Join(root, dir, "nvidia-smi")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("#!/bin/sh\n[ \"$1\" = first ] && exit\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	o := Options{Root: root, limit: time.Minute}
	o.run(t.Context(), file, "first")
	return o
}

func TestNvidia(t *testing.T) {
	long := strings.Repeat("N", 200)
	for _, c := range []struct{ name, out, want string }{
		{"one", "NVIDIA GeForce RTX 4090, 24564\n", `[{"model":"NVIDIA GeForce RTX 4090","vramBytes":25757220864}]`},
		{"eight", strings.Repeat("NVIDIA H100 80GB HBM3, 81559\n", 8),
			"[" + strings.Repeat(`,{"model":"NVIDIA H100 80GB HBM3","vramBytes":85520809984}`, 8)[1:] + "]"},
		{"a long name", long + ", 1024\n", `[{"model":"` + long[:contract.HardwareTextMaxChars] + `","vramBytes":1073741824}]`},
		{"a line break in a name", "NVIDIA\nL4\r\x1b[31m, 23034\n", `[{"model":"L4 [31m","vramBytes":24152899584}]`},
		{"a comma in a name", "NVIDIA L4, new, 23034\n", `[{"model":"NVIDIA L4, new","vramBytes":24152899584}]`},
		{"no memory of its own", "NVIDIA GH200 480GB, [N/A]\n", `[{"model":"NVIDIA GH200 480GB"}]`},
		{"no name", "[N/A], [N/A]\n[Unknown Error], 23034\n, 5\n", `null`},
		{"more memory than there is", "NVIDIA L4, 17592186044421\nNVIDIA L4, 99999999999999999999\n", `[{"model":"NVIDIA L4"}]`},
		{"no card", "No devices were found\n", `null`},
		{"no driver", "NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver. Make sure that the latest NVIDIA driver is installed and running.\n\n", `null`},
		{"another driver", "Failed to initialize NVML: Driver/library version mismatch\nNVML library version: 580.95\n", `null`},
		{"one of two is lost", "Unable to determine the device handle for GPU0: 0000:01:00.0: Unknown Error\nNVIDIA L4, 23034\n", `[{"model":"NVIDIA L4","vramBytes":24152899584}]`},
		{"nothing", "", `null`},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := smi(t, "usr/bin", "cat <<'EOF'\n"+c.out+"EOF\n")
			if got := text(t, o.nvidia(t.Context())); got != c.want {
				t.Errorf("\n got %s\nwant %s", got, c.want)
			}
		})
	}
}

func TestNvidiaIsAskedAsPromised(t *testing.T) {
	t.Setenv("LD_PRELOAD_OF_THE_TEST", "x")
	o := smi(t, "usr/lib/wsl/lib", `[ "$*" = "--query-gpu=name,memory.total --format=csv,noheader,nounits" ] || exit 2
[ -z "$LD_PRELOAD_OF_THE_TEST" ] || exit 2
for i in $(seq 20); do echo "NVIDIA L4, 23034"; done
exit 9
`)
	if got := o.nvidia(t.Context()); len(got) != contract.HardwareGpusMax {
		t.Errorf("%d cards, want the first %d", len(got), contract.HardwareGpusMax)
	}
	t.Setenv("PATH", filepath.Join(o.Root, "usr/lib/wsl/lib"))
	if got := (Options{Root: t.TempDir(), limit: time.Minute}).nvidia(t.Context()); got != nil {
		t.Errorf("a tool on PATH was asked: %s", text(t, got))
	}
}

// child is the process whose number script wrote.
func child(t *testing.T, o Options) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(o.Root, "child"))
	if err != nil {
		t.Fatalf("the tool did not get as far as its child: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func wantGone(t *testing.T, pid int) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("the tool's child is still there")
		}
	}
}

// startsChild starts a child that keeps the tool's output open and does not end when it is asked to.
const startsChild = "sh -c 'trap \"\" TERM HUP; sleep 600; sleep 600' &\necho $! > \"${0%/usr/bin/*}/child\"\necho 'NVIDIA L4, 23034'\n"

func TestNvidiaThatHangsWithAChild(t *testing.T) {
	o := smi(t, "usr/bin", startsChild+"printf 'NVIDIA L4, 230'\nwait\n")
	o.limit = 2 * time.Second
	began := time.Now()
	if got := o.nvidia(t.Context()); got != nil {
		t.Errorf("cards of a tool that did not end: %s", text(t, got))
	}
	if took := time.Since(began); took > o.limit+3*killGrace {
		t.Errorf("it took %s", took)
	}
	wantGone(t, child(t, o))
}

func TestNvidiaThatLeavesAChild(t *testing.T) {
	o := smi(t, "usr/bin", startsChild)
	if got := text(t, o.nvidia(t.Context())); got != `[{"model":"NVIDIA L4","vramBytes":24152899584}]` {
		t.Errorf("cards: %s", got)
	}
	wantGone(t, child(t, o))
}

func TestReadEndsWithItsContext(t *testing.T) {
	o := smi(t, "usr/bin", "sleep 600\n")
	ctx, end := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, end)
	began := time.Now()
	if got := o.nvidia(ctx); got != nil || time.Since(began) > 30*time.Second {
		t.Errorf("%s after %s", text(t, got), time.Since(began))
	}
	Read(ctx, Options{Folder: "."}) // and one that starts too late
}

func TestReadOfThisSystem(t *testing.T) {
	folder := t.TempDir()
	h := Read(t.Context(), Options{Folder: folder})
	if h.CPUs == nil || h.MemoryBytes == nil || *h.MemoryBytes < gib/4 || h.DiskBytes == nil {
		t.Fatalf("read %s", text(t, h))
	}
	free := FreeDisk(folder)
	if free == nil || *free > *h.DiskBytes {
		t.Errorf("free %s of %d", text(t, free), *h.DiskBytes)
	}
	if h := Read(t.Context(), Options{Root: t.TempDir(), Folder: filepath.Join(folder, "gone"), cpus: func() int { return 9000 }}); h.DiskBytes != nil {
		t.Errorf("a folder that is not there: %s", text(t, h))
	}
	if free := FreeDisk(filepath.Join(folder, "gone")); free != nil {
		t.Errorf("free %d in a folder that is not there", *free)
	}
}

func TestBounds(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	for _, c := range []struct {
		n, most     uint64
		limit, want *int64
	}{
		{0, 8, nil, nil}, {8, 8, nil, n(8)}, {9, 8, nil, nil}, {8, 8, n(3), n(3)}, {2, 8, n(3), n(2)}, {0, 8, n(3), n(3)}, {9, 8, n(3), n(3)},
	} {
		if got := number(c.n, c.most, c.limit); !reflect.DeepEqual(got, c.want) {
			t.Errorf("number(%d, %d, %s) = %s", c.n, c.most, text(t, c.limit), text(t, got))
		}
	}
	for _, c := range []struct{ size, free, bytes, wantSize, wantFree uint64 }{
		{100, 0, 4096, 409600, 0}, // full
		{1 << 60, 1, 4096, 0, 0},  // some network disks say so
		{100, 1 << 63, 4096, 0, 0},
		{100, 50, 0, 0, 0},
	} {
		if got := blocks(c.size, c.free, c.bytes); got != (space{c.wantSize, c.wantFree}) {
			t.Errorf("blocks(%d, %d, %d) = %v", c.size, c.free, c.bytes, got)
		}
	}
}

// A disk that never answers: each question ends with its context, and only so many threads are lost to it.
func TestDiskThatDoesNotAnswer(t *testing.T) {
	block := make(chan struct{})
	for range cap(asking) {
		asking <- struct{}{}
	}
	ctx, end := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer end()
	if got := askDisk(ctx, "."); got != (space{}) {
		t.Errorf("an answer without a place: %v", got)
	}
	for range cap(asking) {
		<-asking
	}
	if got := within(ctx, func() int { <-block; return 1 }); got != 0 {
		t.Errorf("an answer that never came: %d", got)
	}
	close(block)
	if got := askDisk(t.Context(), "."); got.size == 0 {
		t.Error("no answer afterwards")
	}
}
