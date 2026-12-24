/* A stand-in for Linux's driver amdgpu in the tests of deploy/gpu-check.py. Loaded with LD_PRELOAD, it answers the two
 * questions that the small run asks a device file, with the kernel's own numbers and structures: the version of
 * /dev/kfd, and the version of a render node, which has the driver's name. Every other call goes to the kernel.
 *
 *   STUB_OTHER=NAME   the render node of this name (renderD129) belongs to another driver
 *
 * Like device files that only root can open, it serves the agents' user alone: another user than 1000:1000 without
 * groups gets the error "Operation not permitted".
 */
#define _GNU_SOURCE
#include <errno.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/syscall.h>
#include <unistd.h>

#include <drm/drm.h>
#include <linux/kfd_ioctl.h>

int ioctl(int fd, unsigned long request, ...) {
  va_list more;
  va_start(more, request);
  void *answer = va_arg(more, void *);
  va_end(more);

  char link[64], file[64] = "";
  snprintf(link, sizeof link, "/proc/self/fd/%d", fd);
  if (readlink(link, file, sizeof file - 1) < 0) file[0] = 0;
  int kfd = (unsigned int)request == AMDKFD_IOC_GET_VERSION && strcmp(file, "/dev/kfd") == 0;
  int node = (unsigned int)request == DRM_IOCTL_VERSION && strncmp(file, "/dev/dri/renderD", 16) == 0;
  if (!kfd && !node) return (int)syscall(SYS_ioctl, fd, request, answer);
  if (getuid() != 1000 || getgid() != 1000 || getgroups(0, NULL) != 0) {
    errno = EPERM;
    return -1;
  }
  if (kfd) {
    struct kfd_ioctl_get_version_args *version = answer;
    version->major_version = 1;
    version->minor_version = 18;
    return 0;
  }
  struct drm_version *version = answer;
  const char *other = getenv("STUB_OTHER");
  const char *name = other != NULL && strcmp(file + 9, other) == 0 ? "i915" : "amdgpu";
  size_t length = strlen(name);
  memcpy(version->name, name, length < version->name_len ? length : version->name_len);
  version->name_len = length;
  version->version_major = 3;
  version->version_minor = 64;
  return 0;
}
