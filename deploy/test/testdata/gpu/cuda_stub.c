/* A stand-in for NVIDIA's libcuda.so.1 in the tests of deploy/gpu-check.py: the names and the argument types of
 * cuda.h, and a GPU whose memory is the program's own. It proves what the small run asks the library, not a GPU.
 *
 *   STUB_GPUS=N      so many GPUs (default 1)
 *   STUB_NAME=TEXT   their name (default NVIDIA L4)
 *   STUB_FAIL=CALL   that call answers STUB_CODE (default 999, the unknown error of cuda.h)
 *   STUB_WRONG=N     what a GPU gives back has its word N wrong
 *   STUB_SAYS=1      at the end it says on stderr what was taken from it, how many patterns it had to write, and
 *                    what was not given back
 *
 * As cuda.h has it, a call before cuInit answers 3 and memory without a context 201. Like a driver whose device file
 * only root can open, it serves the agents' user alone: cuInit answers 304 (the operating system's error of cuda.h)
 * unless the user 1000:1000 without groups loaded the library and can open /dev/nvidia0.
 */
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

typedef int CUresult;
typedef int CUdevice;
typedef void *CUcontext;
typedef unsigned long long CUdeviceptr;

static int served, started, contexts, patterns, left;
static unsigned int written[8];
static size_t bytes;
static CUcontext current;

static int number(const char *name, int otherwise) {
  const char *value = getenv(name);
  return value != NULL ? atoi(value) : otherwise;
}

/* What STUB_FAIL makes a call answer, else 0. */
static CUresult answer(const char *call) {
  const char *fail = getenv("STUB_FAIL");
  return fail != NULL && strcmp(fail, call) == 0 ? number("STUB_CODE", 999) : 0;
}

/* CALL, and what it needs: started, or a context. */
#define ASK(call, needs, otherwise) \
  do { \
    CUresult code = answer(call); \
    if (code != 0) return code; \
    if (!(needs)) return otherwise; \
  } while (0)

__attribute__((constructor)) static void loaded(void) {
  int file = open("/dev/nvidia0", O_RDWR);
  served = getuid() == 1000 && getgid() == 1000 && getgroups(0, NULL) == 0 && file >= 0;
  if (file >= 0) close(file);
}

__attribute__((destructor)) static void unloaded(void) {
  if (getenv("STUB_SAYS") != NULL)
    fprintf(stderr, "stub: %d contexts, %zu bytes, %d patterns, %d left\n", contexts, bytes, patterns, left);
}

CUresult cuInit(unsigned int flags) {
  (void)flags;
  ASK("cuInit", served, 304);
  started = 1;
  return 0;
}

CUresult cuDriverGetVersion(int *version) {
  ASK("cuDriverGetVersion", started, 3);
  *version = 13000;
  return 0;
}

CUresult cuDeviceGetCount(int *count) {
  ASK("cuDeviceGetCount", started, 3);
  *count = number("STUB_GPUS", 1);
  return 0;
}

CUresult cuDeviceGet(CUdevice *device, int ordinal) {
  ASK("cuDeviceGet", started, 3);
  if (ordinal < 0 || ordinal >= number("STUB_GPUS", 1)) return 101;
  *device = ordinal;
  return 0;
}

CUresult cuDeviceGetName(char *name, int length, CUdevice device) {
  (void)device;
  ASK("cuDeviceGetName", started, 3);
  const char *given = getenv("STUB_NAME");
  snprintf(name, (size_t)length, "%s", given != NULL ? given : "NVIDIA L4");
  return 0;
}

CUresult cuDeviceTotalMem_v2(size_t *total, CUdevice device) {
  (void)device;
  ASK("cuDeviceTotalMem_v2", started, 3);
  *total = (size_t)23034 << 20;
  return 0;
}

CUresult cuCtxCreate_v2(CUcontext *context, unsigned int flags, CUdevice device) {
  (void)flags;
  (void)device;
  ASK("cuCtxCreate_v2", started, 3);
  current = *context = malloc(1);
  contexts++;
  left++;
  return 0;
}

CUresult cuMemAlloc_v2(CUdeviceptr *memory, size_t size) {
  ASK("cuMemAlloc_v2", current != NULL, 201);
  *memory = (CUdeviceptr)(size_t)calloc(1, size);
  bytes += size;
  left++;
  return 0;
}

CUresult cuMemsetD32_v2(CUdeviceptr memory, unsigned int value, size_t count) {
  ASK("cuMemsetD32_v2", current != NULL, 201);
  unsigned int *words = (unsigned int *)(size_t)memory;
  for (size_t i = 0; i < count; i++) words[i] = value;
  int known = 0;
  for (int i = 0; i < patterns; i++) known |= written[i] == value;
  if (!known && patterns < 8) written[patterns++] = value;
  return 0;
}

CUresult cuMemcpyDtoH_v2(void *host, CUdeviceptr memory, size_t size) {
  ASK("cuMemcpyDtoH_v2", current != NULL, 201);
  memcpy(host, (void *)(size_t)memory, size);
  if (getenv("STUB_WRONG") != NULL) ((unsigned int *)host)[number("STUB_WRONG", 0)] ^= 1;
  return 0;
}

CUresult cuMemFree_v2(CUdeviceptr memory) {
  ASK("cuMemFree_v2", current != NULL, 201);
  free((void *)(size_t)memory);
  left--;
  return 0;
}

CUresult cuCtxDestroy_v2(CUcontext context) {
  ASK("cuCtxDestroy_v2", context != NULL && context == current, 201);
  free(context);
  current = NULL;
  left--;
  return 0;
}
