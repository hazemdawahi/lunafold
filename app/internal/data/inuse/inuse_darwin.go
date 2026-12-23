//go:build darwin && cgo

package inuse

/*
#include <errno.h>
#include <fcntl.h>
#include <libproc.h>
#include <mach/vm_inherit.h>
#include <mach/vm_prot.h>
#include <stdlib.h>
#include <sys/param.h>
#include <sys/proc_info.h>
#include <sys/stat.h>
#include <unistd.h>

// lf_name writes the name the kernel has for path, in the disk's own upper and lower case.
static int lf_name(const char *path, char *name) {
	int fd = open(path, O_EVTONLY | O_CLOEXEC);
	if (fd < 0) return -1;
	int r = fcntl(fd, F_GETPATH, name);
	close(fd);
	return r;
}
*/
import "C"

import (
	"context"
	"errors"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// look asks the kernel for each process of this user (libproc.h, sys/proc_info.h). A laptop has no other user to look as.
func look(ctx context.Context, _, _ int, root string) ([]contract.DataOpen, error) {
	path, name := C.CString(root), [C.MAXPATHLEN]C.char{}
	defer C.free(unsafe.Pointer(path))
	if r, err := C.lf_name(path, &name[0]); r < 0 {
		return nil, err
	}
	root = C.GoString(&name[0])

	pids := make([]C.int, 1024)
	for {
		n, err := C.proc_listpids(C.PROC_UID_ONLY, C.uint32_t(os.Getuid()), unsafe.Pointer(&pids[0]), C.int(len(pids)*C.sizeof_int))
		if n <= 0 {
			return nil, err
		}
		if n := int(n) / C.sizeof_int; n < len(pids) {
			pids = pids[:n]
			break
		}
		pids = make([]C.int, 2*len(pids))
	}
	var all []contract.DataOpen
	for _, pid := range pids {
		if pid == 0 || int(pid) == os.Getpid() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		open, err := held(pid, root)
		if err != nil {
			return nil, err
		}
		all = append(all, open...)
	}
	return all, nil
}

// held is what one process holds below root; nothing for one that has ended.
func held(pid C.int, root string) (open []contract.DataOpen, err error) {
	var folder C.struct_proc_vnodepathinfo
	if n, err := C.proc_pidinfo(pid, C.PROC_PIDVNODEPATHINFO, 0, unsafe.Pointer(&folder), C.sizeof_struct_proc_vnodepathinfo); n <= 0 {
		return nil, unlessGone(pid, err)
	}
	if path := C.GoString(&folder.pvi_cdir.vip_path[0]); below(path, root) {
		open = append(open, contract.DataOpen{Path: path, Folder: true})
	}
	files := make([]C.struct_proc_fdinfo, 256)
	for {
		n, err := C.proc_pidinfo(pid, C.PROC_PIDLISTFDS, 0, unsafe.Pointer(&files[0]), C.int(len(files)*C.sizeof_struct_proc_fdinfo))
		if n <= 0 {
			return open, unlessGone(pid, err)
		}
		if n := int(n) / C.sizeof_struct_proc_fdinfo; n < len(files) {
			files = files[:n]
			break
		}
		files = make([]C.struct_proc_fdinfo, 2*len(files))
	}
	for _, f := range files {
		if f.proc_fdtype != C.PROX_FDTYPE_VNODE {
			continue
		}
		var file C.struct_vnode_fdinfowithpath
		if n, _ := C.proc_pidfdinfo(pid, f.proc_fd, C.PROC_PIDFDVNODEPATHINFO, unsafe.Pointer(&file), C.sizeof_struct_vnode_fdinfowithpath); n <= 0 {
			continue // closed since it was listed
		}
		// Finder and others watch a folder, or a file, through a descriptor that reads nothing. That is no use of it.
		if file.pvip.vip_vi.vi_stat.vst_mode&C.S_IFMT != C.S_IFREG || file.pfi.fi_openflags&C.O_EVTONLY != 0 {
			continue
		}
		if path := C.GoString(&file.pvip.vip_path[0]); below(path, root) {
			open = append(open, contract.DataOpen{Path: path, Writing: file.pfi.fi_openflags&C.FWRITE != 0})
		}
	}
	// A program that mapped a file into its memory may have closed it long ago. mmap marks the memory of MAP_SHARED as one that a child
	// shares: what is written there is written to the file.
	for m := (C.struct_proc_regionwithpathinfo{}); nextMap(pid, maps(), &m); {
		if path := C.GoString(&m.prp_vip.vip_path[0]); below(path, root) {
			open = append(open, contract.DataOpen{Path: path, Writing: m.prp_prinfo.pri_protection&C.VM_PROT_WRITE != 0 && m.prp_prinfo.pri_inheritance == C.VM_INHERIT_SHARE})
		}
	}
	return open, nil
}

// nextMap goes to the next part of a process's memory after m; false: there is none.
func nextMap(pid, flavor C.int, m *C.struct_proc_regionwithpathinfo) bool {
	n, _ := C.proc_pidinfo(pid, flavor, m.prp_prinfo.pri_address+m.prp_prinfo.pri_size, unsafe.Pointer(m), C.sizeof_struct_proc_regionwithpathinfo)
	return n > 0
}

// maps is how the kernel is asked for the files in a process's memory. PROC_PIDREGIONPATHINFO2 steps from file to file, as the
// system's own proc_listpidspath does. It is only in Apple's source (xnu, bsd/sys/proc_info.h), not in the header here. A kernel that
// does not know it any more is asked for each part of the memory, which takes ten times as long.
var maps = sync.OnceValue(func() C.int {
	const toTheNextFile = 22
	if nextMap(C.int(os.Getpid()), toTheNextFile, new(C.struct_proc_regionwithpathinfo)) {
		return toTheNextFile
	}
	return C.PROC_PIDREGIONPATHINFO
})

// unlessGone is err, but nil when the process has ended since it was listed, or runs a program of root's by now (ps, sudo): it is
// not this user's any more then, and the kernel shows nobody else what it holds.
func unlessGone(pid C.int, err error) error {
	if errors.Is(err, unix.EPERM) {
		var now C.struct_proc_bsdshortinfo
		if n, _ := C.proc_pidinfo(pid, C.PROC_PIDT_SHORTBSDINFO, 0, unsafe.Pointer(&now), C.sizeof_struct_proc_bsdshortinfo); n <= 0 || int(now.pbsi_uid) != os.Getuid() {
			return nil
		}
	}
	if errors.Is(err, unix.ESRCH) {
		return nil
	}
	return err
}
