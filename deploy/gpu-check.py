"""The small run of deploy/gpu.sh: in a container, it shows that a program can use the server's GPU
(contracts/machine.md §7.6).

Usage: python3 -I - nvidia|amd [light] < gpu-check.py   (as root, in a container that got the GPU)

It opens the GPU's device files of the container to everyone, becomes the agents' user and only then asks the GPU.
It prints check=ok|busy|failed, card, count, memory_mb, cuda and detail as key=value lines. Its exit status is 0 for
ok and busy, 1 for failed and 2 for wrong arguments. It needs Python's standard library only.
"""

import ctypes
import fcntl
import glob
import os
import struct
import sys

gpuCheckBytes = 16777216
gpuTextMaxChars = 160
AGENT = 1000  # the agents' user and group (machine.md §1.2)
DEVICE_FILES = ("/dev/nvidia*", "/dev/kfd", "/dev/dri/renderD*")
SAFE = set("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789 ._()/+:-")
PATTERNS = (0x4C464C46, 0x0BADF00D)  # what a GPU writes into the two halves of the memory it gets
SENTENCES = {  # the errors of cuda.h whose cause is known
    100: "no GPU shows up in the container",
    802: "NVIDIA Fabric Manager does not run on the server",
    803: "the driver was updated and waits for a restart of the server",
}
BUSY = (2, 46)  # cuda.h: no free memory, and a GPU that one program holds for itself
KFD_GET_VERSION = 0x80084B01  # AMDKFD_IOC_GET_VERSION of linux/kfd_ioctl.h
DRM_VERSION = 0xC0406400  # DRM_IOCTL_VERSION of drm/drm.h


class Failed(Exception):
    """The GPU cannot be used, and the words say why."""


class Busy(Exception):
    """The GPU works, and other programs have it."""


def clean(text):
    """A value as gpu.sh cleans it (machine.md §7.1): one line, and no character that means something to a shell."""
    text = "".join(c for c in str(text).translate({9: " ", 10: " ", 13: " "}) if c in SAFE)
    return " ".join(text.split())[:gpuTextMaxChars].rstrip()


def finish(check, detail="", **values):
    """Prints the six lines and ends the run."""
    lines = {"check": check, "card": "", "count": "", "memory_mb": "", "cuda": "", **values, "detail": detail}
    for key, value in lines.items():
        print(f"{key}={clean(value)}")
    sys.exit(1 if check == "failed" else 0)


def become_agent():
    """Opens the GPU's device files of this container to everyone, then gives up root for good."""
    for pattern in DEVICE_FILES:
        for path in glob.glob(pattern):
            if not os.path.isdir(path):
                try:
                    os.chmod(path, 0o666)
                except OSError:
                    pass  # a file that the server shares with the container stays as it is
    os.setgroups([])
    os.setgid(AGENT)
    os.setuid(AGENT)


def nvidia(light):
    """Counts the GPUs through the driver's own library. Unless light, each one fills memory and gives it back."""
    try:
        cuda = ctypes.CDLL("libcuda.so.1")
    except OSError:
        finish("failed", "libcuda.so.1 of the NVIDIA driver does not load in the container")
    size, pointer = ctypes.c_size_t, ctypes.c_ulonglong  # cuda.h: size_t and CUdeviceptr
    cuda.cuMemAlloc_v2.argtypes = [ctypes.POINTER(pointer), size]
    cuda.cuMemsetD32_v2.argtypes = [pointer, ctypes.c_uint, size]
    cuda.cuMemcpyDtoH_v2.argtypes = [ctypes.c_void_p, pointer, size]
    cuda.cuMemFree_v2.argtypes = [pointer]
    cuda.cuCtxDestroy_v2.argtypes = [ctypes.c_void_p]

    def call(name, *args, takes=False):
        """Calls the library. takes: the call takes the GPU or its memory, which other programs can have."""
        code = getattr(cuda, name)(*args)
        if takes and code in BUSY:
            raise Busy
        if code:
            raise Failed(SENTENCES.get(code, f"the driver answered error {code} to {name.partition('_')[0]}"))

    def fill(device):
        context, memory, half = ctypes.c_void_p(), pointer(), gpuCheckBytes // 2
        try:
            call("cuCtxCreate_v2", ctypes.byref(context), 0, device, takes=True)
            call("cuMemAlloc_v2", ctypes.byref(memory), gpuCheckBytes, takes=True)
            for i, pattern in enumerate(PATTERNS):
                call("cuMemsetD32_v2", memory.value + i * half, pattern, half // 4)
            back = ctypes.create_string_buffer(gpuCheckBytes)
            call("cuMemcpyDtoH_v2", back, memory, gpuCheckBytes)
            if back.raw != b"".join(pattern.to_bytes(4, "little") * (half // 4) for pattern in PATTERNS):
                raise Failed("a GPU gave back other data than it wrote into its memory")
        finally:
            if memory.value:
                cuda.cuMemFree_v2(memory)
            if context.value:
                cuda.cuCtxDestroy_v2(context)

    values, busy = {}, light
    try:
        call("cuInit", 0)
        version, count = ctypes.c_int(), ctypes.c_int()
        call("cuDriverGetVersion", ctypes.byref(version))
        call("cuDeviceGetCount", ctypes.byref(count))
        if not count.value:
            raise Failed(SENTENCES[100])
        values = {"count": count.value, "cuda": version.value // 1000}
        for ordinal in range(count.value):
            device = ctypes.c_int()
            call("cuDeviceGet", ctypes.byref(device), ordinal)
            if ordinal == 0:
                name, total = ctypes.create_string_buffer(128), size()
                call("cuDeviceGetName", name, len(name), device)
                call("cuDeviceTotalMem_v2", ctypes.byref(total), device)
                values |= {"card": name.value.decode(errors="replace"), "memory_mb": total.value // 1048576}
            if not light:
                try:
                    fill(device)
                except Busy:
                    busy = True
    except Failed as e:
        finish("failed", e, **values)
    finish("busy" if busy else "ok", **values)


def amd(_light):
    """Asks the driver for its version, through /dev/kfd and through each render node. The card computes nothing."""
    cards = 0
    try:
        path = "/dev/kfd"
        with open(path, "r+b", buffering=0) as kfd:
            fcntl.ioctl(kfd, KFD_GET_VERSION, bytes(8))
        for path in glob.glob("/dev/dri/renderD*"):
            with open(path, "r+b", buffering=0) as node:
                name = ctypes.create_string_buffer(16)
                # struct drm_version: three numbers, then the length and the place of its name, date and description
                version = struct.pack("iiiNPNPNP", 0, 0, 0, len(name) - 1, ctypes.addressof(name), 0, 0, 0, 0)
                fcntl.ioctl(node, DRM_VERSION, version)
                cards += name.value == b"amdgpu"
    except OSError as e:
        finish("failed", f"{path}: {e.strerror}")
    if not cards:
        finish("failed", "no render node of an AMD GPU is in the container")
    finish("ok", count=cards)


def main(args):
    if not args or args[0] not in ("nvidia", "amd") or args[1:] not in ([], ["light"]):
        print("usage: gpu-check.py nvidia|amd [light]", file=sys.stderr)
        sys.exit(2)
    try:
        become_agent()
        {"nvidia": nvidia, "amd": amd}[args[0]](args[1:] == ["light"])
    except Exception as e:  # whatever else goes wrong is an answer too, with all six lines
        finish("failed", f"{type(e).__name__}: {e}")


if __name__ == "__main__":
    main(sys.argv[1:])
