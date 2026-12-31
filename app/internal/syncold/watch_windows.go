package sync

import (
	"os"
	"path/filepath"
	"runtime"
	gosync "sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// treeWatcher watches a folder and all below it with one handle and ReadDirectoryChangesW (D-426). Its rules are in
// winevents.go.
type treeWatcher struct {
	root   string
	buf    []byte
	skip   func(rel string) bool
	notify notifyFunc

	mu      gosync.Mutex // held to close h and to cancel its read
	h       windows.Handle
	ov      windows.Overlapped
	closing atomic.Bool
	over    atomic.Bool // the watch ended by itself
	done    chan struct{}
}

// startWatcher watches the space with a buffer of windowsWatchBufferBytes.
func startWatcher(root string, skip func(string) bool, notify notifyFunc) (watcher, error) {
	w, err := watchTree(root, contract.WindowsWatchBufferBytes, skip, notify)
	if err != nil {
		return nil, err
	}
	return w, nil
}

// watchTree starts the watcher: what changes after it returned is told. All others may read, write, delete and rename the
// folder meanwhile.
func watchTree(root string, buffer int, skip func(string) bool, notify notifyFunc) (*treeWatcher, error) {
	name, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY, shareAll, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, &os.PathError{Op: "watch", Path: root, Err: err}
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	words := make([]uint32, buffer/4) // Windows wants the buffer at a multiple of four
	w := &treeWatcher{root: root, buf: unsafe.Slice((*byte)(unsafe.Pointer(&words[0])), 4*len(words)), skip: skip, notify: notify,
		h: h, ov: windows.Overlapped{HEvent: event}, done: make(chan struct{})}
	started := make(chan error)
	go w.loop(started)
	if err := <-started; err != nil {
		<-w.done
		return nil, &os.PathError{Op: "watch", Path: root, Err: err}
	}
	return w, nil
}

// read asks for the next changes. From the first call on Windows keeps those that come between two calls.
func (w *treeWatcher) read() error {
	err := windows.ReadDirectoryChanges(w.h, &w.buf[0], uint32(len(w.buf)), true,
		windows.FILE_NOTIFY_CHANGE_FILE_NAME|windows.FILE_NOTIFY_CHANGE_DIR_NAME|windows.FILE_NOTIFY_CHANGE_SIZE|windows.FILE_NOTIFY_CHANGE_LAST_WRITE,
		nil, &w.ov, 0)
	if err == nil && w.closing.Load() { // Close found nothing to cancel
		_ = windows.CancelIoEx(w.h, &w.ov)
	}
	return err
}

func (w *treeWatcher) loop(started chan<- error) {
	runtime.LockOSThread() // a read ends with the thread that asked for it
	defer runtime.UnlockOSThread()
	defer close(w.done)
	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		windows.CloseHandle(w.h)
		windows.CloseHandle(w.ov.HEvent)
		w.h = windows.InvalidHandle
	}()
	err := w.read()
	started <- err
	for failed := false; err == nil; {
		var n uint32
		got := windows.GetOverlappedResult(w.h, &w.ov, &n, true)
		if w.closing.Load() {
			return
		}
		// No bytes and ERROR_NOTIFY_ENUM_DIR say that there were more changes than the buffer holds.
		var events []changedName
		if got == nil {
			events = changedNames(w.buf[:n])
		}
		broken := got != nil && got != windows.ERROR_NOTIFY_ENUM_DIR
		if broken && failed {
			err = got // the folder went away
		} else {
			err = w.read()
		}
		failed = broken
		w.over.Store(err != nil) // before notify: the engine asks right after it
		if err != nil || len(events) == 0 {
			w.notify(nil, true)
		} else if told := toldPaths(events, w.long, w.isDir, w.skip); len(told) > 0 {
			w.notify(told, false)
		}
	}
}

func (w *treeWatcher) ended() bool { return w.over.Load() }

// long asks the disk for the long form of p, a path below the root.
func (w *treeWatcher) long(p string) (string, bool) {
	name, err := windows.UTF16PtrFromString(filepath.Join(w.root, p))
	if err != nil {
		return "", false
	}
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetLongPathName(name, &buf[0], uint32(len(buf)))
		if err != nil {
			return "", false
		}
		if int(n) < len(buf) {
			return lastNames(windows.UTF16ToString(buf), p), true
		}
		buf = make([]uint16, n)
	}
}

// isDir opens nothing at p: a program may be about to save over it.
func (w *treeWatcher) isDir(p string) bool {
	attrs, err := attributesAt(filepath.Join(w.root, p))
	return err == nil && attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0
}

// Close ends the watch. After it nothing is told, and the folder has no handle left.
func (w *treeWatcher) Close() error {
	w.closing.Store(true)
	w.mu.Lock()
	if w.h != windows.InvalidHandle {
		_ = windows.CancelIoEx(w.h, &w.ov) // the read may have ended already
	}
	w.mu.Unlock()
	<-w.done
	return nil
}
