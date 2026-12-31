//go:build !(darwin && cgo) && !windows

package sync

// startWatcher uses inotify through fsnotify (Linux; macOS builds without cgo fall back to it too).
func startWatcher(root string, skip func(string) bool, notify notifyFunc) (watcher, error) {
	return startFsnotify(root, skip, notify)
}
