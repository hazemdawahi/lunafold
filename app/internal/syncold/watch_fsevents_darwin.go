//go:build darwin && cgo

package sync

/*
#cgo LDFLAGS: -framework CoreServices
#include <CoreServices/CoreServices.h>
#include <dispatch/dispatch.h>
#include <stdlib.h>

extern void lfFSEventsCallback(uintptr_t handle, size_t n, char **paths, uint32_t *flags);

static void lf_fsevents_cb(ConstFSEventStreamRef ref, void *info, size_t n, void *paths,
		const FSEventStreamEventFlags flags[], const FSEventStreamEventId ids[]) {
	lfFSEventsCallback((uintptr_t)info, n, (char **)paths, (uint32_t *)flags);
}

typedef struct {
	FSEventStreamRef stream;
	dispatch_queue_t queue;
} lf_watch;

static lf_watch *lf_watch_start(const char *path, uintptr_t handle, double latency) {
	CFStringRef p = CFStringCreateWithCString(NULL, path, kCFStringEncodingUTF8);
	if (p == NULL) return NULL;
	CFArrayRef paths = CFArrayCreate(NULL, (const void **)&p, 1, &kCFTypeArrayCallBacks);
	FSEventStreamContext ctx = {0, (void *)handle, NULL, NULL, NULL};
	FSEventStreamRef s = FSEventStreamCreate(NULL, lf_fsevents_cb, &ctx, paths, kFSEventStreamEventIdSinceNow,
		latency, kFSEventStreamCreateFlagFileEvents | kFSEventStreamCreateFlagNoDefer | kFSEventStreamCreateFlagWatchRoot);
	CFRelease(paths);
	CFRelease(p);
	if (s == NULL) return NULL;
	lf_watch *w = malloc(sizeof(lf_watch));
	w->stream = s;
	w->queue = dispatch_queue_create("lunafold.fsevents", DISPATCH_QUEUE_SERIAL);
	FSEventStreamSetDispatchQueue(s, w->queue);
	if (!FSEventStreamStart(s)) {
		FSEventStreamInvalidate(s);
		FSEventStreamRelease(s);
		dispatch_release(w->queue);
		free(w);
		return NULL;
	}
	return w;
}

static void lf_noop(void *ctx) {}

static void lf_watch_stop(lf_watch *w) {
	FSEventStreamStop(w->stream);
	FSEventStreamInvalidate(w->stream);
	// Drain callbacks already queued, so none runs after the Go side forgot the handle.
	dispatch_sync_f(w->queue, NULL, lf_noop);
	FSEventStreamRelease(w->stream);
	dispatch_release(w->queue);
	free(w);
}
*/
import "C"

import (
	"unsafe"
)

// fseventsWatcher watches a space with one FSEvents stream (file-level events, no per-file
// descriptors, so large trees cost nothing extra).
type fseventsWatcher struct {
	w      *C.lf_watch
	handle uintptr
}

// startWatcher starts FSEvents on macOS; it falls back to fsnotify when the stream cannot start.
func startWatcher(root string, skip func(string) bool, notify notifyFunc) (watcher, error) {
	handle := registerWatch(root, notify)
	cpath := C.CString(root)
	defer C.free(unsafe.Pointer(cpath))
	w := C.lf_watch_start(cpath, C.uintptr_t(handle), C.double(fseventsLatencyS))
	if w == nil {
		unregisterWatch(handle)
		return startFsnotify(root, skip, notify)
	}
	return &fseventsWatcher{w: w, handle: handle}, nil
}

func (f *fseventsWatcher) Close() error {
	C.lf_watch_stop(f.w)
	unregisterWatch(f.handle)
	return nil
}
