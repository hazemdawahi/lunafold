package sync

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	gosync "sync"

	"github.com/fsnotify/fsnotify"
)

// watcher reports local changes below a space root. notify gets space-relative local paths, or
// all=true when events were lost and a full rescan is needed (FSEvents drops, inotify overflow).
type watcher interface {
	Close() error
}

type notifyFunc func(rel []string, all bool)

// relPath converts an absolute event path under root to a space-relative path ("" = root).
func relPath(root, abs string) (string, bool) {
	if abs == root {
		return "", true
	}
	if !strings.HasPrefix(abs, root+"/") {
		return "", false
	}
	return abs[len(root)+1:], true
}

// fsnotifyWatcher is the inotify (Linux) watcher: fsnotify watches directories one by one, so
// every directory is added, new ones as they appear; skip leaves out ignored directories.
type fsnotifyWatcher struct {
	w      *fsnotify.Watcher
	root   string
	skip   func(rel string) bool
	notify notifyFunc
	done   chan struct{}
	wg     gosync.WaitGroup
}

func startFsnotify(root string, skip func(string) bool, notify notifyFunc) (watcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	fw := &fsnotifyWatcher{w: w, root: root, skip: skip, notify: notify, done: make(chan struct{})}
	if err := fw.addTree(root); err != nil {
		w.Close()
		return nil, err
	}
	fw.wg.Add(1)
	go fw.loop()
	return fw, nil
}

// addTree watches dir and its subdirectories (without following symlinks).
func (fw *fsnotifyWatcher) addTree(dir string) error {
	return filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if p == dir {
				return err
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if rel, ok := relPath(fw.root, p); ok && rel != "" && fw.skip != nil && fw.skip(rel) {
			return filepath.SkipDir
		}
		if err := fw.w.Add(p); err != nil {
			return err
		}
		return nil
	})
}

func (fw *fsnotifyWatcher) loop() {
	defer fw.wg.Done()
	for {
		select {
		case <-fw.done:
			return
		case err, ok := <-fw.w.Errors:
			if !ok {
				return
			}
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				fw.notify(nil, true)
			}
		case ev, ok := <-fw.w.Events:
			if !ok {
				return
			}
			rel, ok := relPath(fw.root, ev.Name)
			if !ok {
				continue
			}
			if ev.Has(fsnotify.Create) {
				if st, err := os.Lstat(ev.Name); err == nil && st.IsDir() {
					if err := fw.addTree(ev.Name); err != nil {
						fw.notify(nil, true)
						continue
					}
				}
			}
			fw.notify([]string{rel}, false)
		}
	}
}

func (fw *fsnotifyWatcher) Close() error {
	close(fw.done)
	err := fw.w.Close()
	fw.wg.Wait()
	return err
}
