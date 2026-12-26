//go:build darwin && cgo

package sync

/*
#include <stdint.h>
#include <stddef.h>
*/
import "C"

import (
	gosync "sync"
	"unsafe"
)

// FSEvents flag bits (CoreServices FSEvents.h).
const (
	fseMustScanSubDirs = 0x00000001
	fseUserDropped     = 0x00000002
	fseKernelDropped   = 0x00000004
	fseRootChanged     = 0x00000020
	fseUnmount         = 0x00000080 // of the folder's own disk, or of one below it
)

// fseventsLatencyS is FSEvents' own coalescing delay; the syncer then debounces with
// fileSyncDebounceMs.
const fseventsLatencyS = 0.05

type watchEntry struct {
	root   string
	notify notifyFunc
}

var watchRegistry = struct {
	mu   gosync.Mutex
	next uintptr
	m    map[uintptr]watchEntry
}{m: map[uintptr]watchEntry{}}

func registerWatch(root string, notify notifyFunc) uintptr {
	watchRegistry.mu.Lock()
	defer watchRegistry.mu.Unlock()
	watchRegistry.next++
	watchRegistry.m[watchRegistry.next] = watchEntry{root: root, notify: notify}
	return watchRegistry.next
}

func unregisterWatch(h uintptr) {
	watchRegistry.mu.Lock()
	defer watchRegistry.mu.Unlock()
	delete(watchRegistry.m, h)
}

//export lfFSEventsCallback
func lfFSEventsCallback(handle C.uintptr_t, n C.size_t, paths **C.char, flags *C.uint32_t) {
	watchRegistry.mu.Lock()
	e, ok := watchRegistry.m[uintptr(handle)]
	watchRegistry.mu.Unlock()
	if !ok || n == 0 {
		return
	}
	ps := unsafe.Slice(paths, int(n))
	fs := unsafe.Slice(flags, int(n))
	var rels []string
	all := false
	for i := range ps {
		if uint32(fs[i])&(fseMustScanSubDirs|fseUserDropped|fseKernelDropped|fseRootChanged|fseUnmount) != 0 {
			all = true
			continue
		}
		if rel, ok := relPath(e.root, C.GoString(ps[i])); ok {
			rels = append(rels, rel)
		}
	}
	e.notify(rels, all)
}
