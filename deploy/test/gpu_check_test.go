package deploytest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// gpuStubs builds the stand-ins of testdata/gpu into a folder, for the containers of the local Docker: libcuda.so.1 is
// NVIDIA's library, amd_stub.so answers for AMD's driver.
func gpuStubs(t *testing.T, folder string) {
	t.Helper()
	build := exec.Command("docker", "buildx", "build", "--quiet", "--output", "type=local,dest="+folder, "-f", "-", filepath.Join("testdata", "gpu"))
	build.Stdin = strings.NewReader("FROM " + ubuntuImages["24.04"] + " AS build\n" +
		"RUN apt-get update && apt-get install -y --no-install-recommends gcc libc6-dev\nCOPY cuda_stub.c amd_stub.c /\n" +
		"RUN gcc -shared -fPIC -Wall -Wextra -Werror -o /libcuda.so.1 /cuda_stub.c\n" +
		"RUN gcc -shared -fPIC -Wall -Wextra -Werror -o /amd_stub.so /amd_stub.c\n" +
		"FROM scratch\nCOPY --from=build /libcuda.so.1 /amd_stub.so /\n")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", build.Args, err, out)
	}
}

// deploy/gpu-check.py (contracts/machine.md §7.6), each time in a new container of the machine image that starts as gpu.sh
// starts it, with device files that only root can open. The stand-ins serve the agents' user alone, so every run that
// passes has opened the files and given up root before it asked for the GPU.
func TestGPUSmallRun(t *testing.T) {
	image := os.Getenv("DEPLOY_TEST_SHELL_IMAGE")
	if image == "" || os.Getenv("GPU_TEST_INSIDE") != "" {
		t.Skip("DEPLOY_TEST_SHELL_IMAGE is not set")
	}
	t.Parallel()
	stubs := t.TempDir()
	gpuStubs(t, stubs)
	program, err := os.ReadFile(gpuCheck)
	must(err)
	run := func(t *testing.T, command string) result {
		t.Helper()
		name := fmt.Sprintf("%sgpu-%d-%d", namePrefix(), os.Getpid(), dashRuns.Add(1))
		return execute(t, exec.Command("docker", "run", "--rm", "-i", "--pull", "never", "--network", "none", "--name", name,
			"-v", stubs+":/stubs:ro", "--entrypoint", "/bin/sh", image, "-c", command), string(program))
	}
	// answer is what the run prints for its six values, given with "|" between them.
	answer := func(values string) string {
		text := ""
		for i, value := range strings.Split(values, "|") {
			text += []string{"check", "card", "count", "memory_mb", "cuda", "detail"}[i] + "=" + value + "\n"
		}
		return text
	}

	const (
		card   = "mknod -m 0600 /dev/nvidia0 c 1 3"
		kfd    = "mknod -m 0660 /dev/kfd c 1 3"
		node   = "mkdir /dev/dri && mknod -m 0660 /dev/dri/renderD128 c 1 3"
		amd    = kfd + " && " + node
		amds   = amd + " && mknod -m 0660 /dev/dri/renderD129 c 1 3"
		cuda   = "LD_LIBRARY_PATH=/stubs STUB_SAYS=1 "
		amdgpu = "LD_PRELOAD=/stubs/amd_stub.so "

		noGPU   = "failed|||||no GPU shows up in the container"
		noNode  = "failed|||||no render node of an AMD GPU is in the container"
		badData = "failed|NVIDIA L4|1|23034|13|a GPU gave back other data than it wrote into its memory"
	)
	size, err := strconv.Atoi(gpuNumbers(t)["gpuCheckBytes"])
	must(err)
	// says is what the stand-in for NVIDIA's library counted; at the end it always has all of it back.
	says := func(contexts, filled, patterns int) string {
		return fmt.Sprintf("stub: %d contexts, %d bytes, %d patterns, 0 left\n", contexts, filled*size, patterns)
	}
	long := strings.Repeat("long", 50)
	type smallRun struct{ name, files, env, args, want, says string }
	runs := []smallRun{
		{"one GPU", card, cuda, "nvidia", "ok|NVIDIA L4|1|23034|13|", says(1, 1, 2)},
		{"two GPUs", card, cuda + "STUB_GPUS=2", "nvidia", "ok|NVIDIA L4|2|23034|13|", says(2, 2, 2)},
		{"three GPUs", card, cuda + "STUB_GPUS=3", "nvidia", "ok|NVIDIA L4|3|23034|13|", says(3, 3, 2)},
		{"programs compute there", card, cuda + "STUB_GPUS=2", "nvidia light", "busy|NVIDIA L4|2|23034|13|", says(0, 0, 0)},
		{"no free memory", card, cuda + "STUB_FAIL=cuMemAlloc_v2 STUB_CODE=2", "nvidia", "busy|NVIDIA L4|1|23034|13|", says(1, 0, 0)},
		{"one program holds it for itself", card, cuda + "STUB_FAIL=cuCtxCreate_v2 STUB_CODE=46", "nvidia", "busy|NVIDIA L4|1|23034|13|", says(0, 0, 0)},
		{"no library", card, "", "nvidia", "failed|||||libcuda.so.1 of the NVIDIA driver does not load in the container", ""},
		{"no GPU", card, cuda + "STUB_FAIL=cuInit STUB_CODE=100", "nvidia", noGPU, says(0, 0, 0)},
		{"a library that counts none", card, cuda + "STUB_GPUS=0", "nvidia", noGPU, says(0, 0, 0)},
		{"no Fabric Manager", card, cuda + "STUB_FAIL=cuInit STUB_CODE=802", "nvidia", "failed|||||NVIDIA Fabric Manager does not run on the server", says(0, 0, 0)},
		{"the driver waits for a restart", card, cuda + "STUB_FAIL=cuInit STUB_CODE=803", "nvidia", "failed|||||the driver was updated and waits for a restart of the server", says(0, 0, 0)},
		{"no memory for the driver itself", card, cuda + "STUB_FAIL=cuInit STUB_CODE=2", "nvidia", "failed|||||the driver answered error 2 to cuInit", says(0, 0, 0)},
		{"the first word comes back wrong", card, cuda + "STUB_WRONG=0", "nvidia", badData, says(1, 1, 2)},
		{"the last word comes back wrong", card, cuda + "STUB_WRONG=" + strconv.Itoa(size/4-1), "nvidia", badData, says(1, 1, 2)},
		{"a name with commands in it", card + ` && export STUB_NAME="$(printf '\377Tesla \047T4\047, $(reboot); "a" | b & <c>\t\ncheck=failed\n\303\251 16GB')"`, cuda, "nvidia",
			"ok|Tesla T4 (reboot) a b c checkfailed 16GB|1|23034|13|", says(1, 1, 2)},
		{"another library of that name", card + " && mkdir /other && ln -s /stubs/amd_stub.so /other/libcuda.so.1", "LD_LIBRARY_PATH=/other", "nvidia",
			"failed|||||AttributeError: /other/libcuda.so.1: undefined symbol: cuMemAlloc_v2", ""},
		{"many words", card + " && mkdir /" + long + " && ln -s /stubs/amd_stub.so /" + long + "/libcuda.so.1", "LD_LIBRARY_PATH=/" + long, "nvidia",
			"failed|||||" + ("AttributeError: /" + long)[:160], ""},

		{"AMD", amd, amdgpu, "amd", "ok||1|||", ""},
		{"two AMD cards", amds, amdgpu, "amd light", "ok||2|||", ""},
		{"AMD beside another maker's card", amds, amdgpu + "STUB_OTHER=renderD129", "amd", "ok||1|||", ""},
		{"only another maker's card", amd, amdgpu + "STUB_OTHER=renderD128", "amd", noNode, ""},
		{"no render node", kfd, amdgpu, "amd", noNode, ""},
		{"no /dev/kfd", node, amdgpu, "amd", "failed|||||/dev/kfd: No such file or directory", ""},
		{"another driver behind the files", amd, "", "amd", "failed|||||/dev/kfd: Inappropriate ioctl for device", ""},
		// As where Docker runs without root: the files are the server's own, and the container cannot open them.
		{"files that stay closed", amd + " && chown 5 /dev/kfd", amdgpu + "setpriv --bounding-set=-fowner", "amd", "failed|||||/dev/kfd: Permission denied", ""},
	}
	for _, c := range []struct{ call, known, says string }{
		{"cuInit", "|||", says(0, 0, 0)}, {"cuDriverGetVersion", "|||", says(0, 0, 0)}, {"cuDeviceGetCount", "|||", says(0, 0, 0)},
		{"cuDeviceGet", "|1||13", says(0, 0, 0)}, {"cuDeviceGetName", "|1||13", says(0, 0, 0)}, {"cuDeviceTotalMem_v2", "|1||13", says(0, 0, 0)},
		{"cuCtxCreate_v2", "NVIDIA L4|1|23034|13", says(0, 0, 0)}, {"cuMemAlloc_v2", "NVIDIA L4|1|23034|13", says(1, 0, 0)},
		{"cuMemsetD32_v2", "NVIDIA L4|1|23034|13", says(1, 1, 0)}, {"cuMemcpyDtoH_v2", "NVIDIA L4|1|23034|13", says(1, 1, 2)},
	} {
		runs = append(runs, smallRun{"an error of " + c.call, card, cuda + "STUB_FAIL=" + c.call, "nvidia",
			"failed|" + c.known + "|the driver answered error 999 to " + strings.TrimSuffix(c.call, "_v2"), c.says})
	}
	for _, c := range runs {
		t.Run(strings.ReplaceAll(c.name, "/", " "), func(t *testing.T) {
			got := run(t, c.files+" && "+c.env+" /usr/bin/python3 -I - "+c.args)
			code := 0
			if strings.HasPrefix(c.want, "failed") {
				code = 1
			}
			if want := (result{answer(c.want), c.says, code}); got != want {
				t.Errorf("got %+v\nwant %+v", got, want)
			}
		})
	}

	t.Run("it opens the GPU's device files and nothing else", func(t *testing.T) {
		files := card + " && mknod -m 0600 /dev/nvidiactl c 1 3 && mkdir /dev/nvidia-caps && " + amd + " && mknod -m 0660 /dev/dri/card0 c 1 3"
		got := run(t, files+" && "+cuda+"/usr/bin/python3 -I - nvidia && stat -c '%a %n' /dev/nvidia* /dev/kfd /dev/dri/*")
		want := answer("ok|NVIDIA L4|1|23034|13|") + "755 /dev/nvidia-caps\n666 /dev/nvidia0\n666 /dev/nvidiactl\n666 /dev/kfd\n660 /dev/dri/card0\n666 /dev/dri/renderD128\n"
		if got.stdout != want {
			t.Errorf("got\n%s\nwant\n%s", got.stdout, want)
		}
	})

	for _, args := range []string{"", "intel", "light", "nvidia heavy", "amd light light"} {
		t.Run("wrong arguments "+args, func(t *testing.T) {
			if got, want := run(t, "/usr/bin/python3 -I - "+args), (result{"", "usage: gpu-check.py nvidia|amd [light]\n", 2}); got != want {
				t.Errorf("got %+v\nwant %+v", got, want)
			}
		})
	}
}
