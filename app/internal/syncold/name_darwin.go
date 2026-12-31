package sync

import (
	"bytes"
	"runtime"
	gosync "sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// pathBufs are buffers of MAXPATHLEN. They come from the heap: the call below takes their address as a number.
var pathBufs = gosync.Pool{New: func() any { return new([1024]byte) }}

// diskPathOf is the path of the open file fd as the disk spells it, "" when it does not say.
func diskPathOf(fd uintptr) string {
	buf := pathBufs.Get().(*[1024]byte)
	defer pathBufs.Put(buf)
	_, err := unix.FcntlInt(fd, unix.F_GETPATH, int(uintptr(unsafe.Pointer(buf))))
	runtime.KeepAlive(buf)
	n := bytes.IndexByte(buf[:], 0)
	if err != nil || n < 0 {
		return ""
	}
	return string(buf[:n])
}

// spelledSo reports that the disk has the file rel under this very name, and every folder on the way too. false: it has not, or it
// has other names as well, or it does not say. It reads no folder, so it costs the same in one with many files.
func (l *localFS) spelledSo(rel string) bool {
	f, _, err := l.openFile(rel)
	if err != nil {
		return false
	}
	defer f.Close()
	root := diskPathOf(uintptr(l.fd))
	return root != "" && diskPathOf(f.Fd()) == root+"/"+rel
}
