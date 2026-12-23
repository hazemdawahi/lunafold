package sync

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	gosync "sync"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sys/unix"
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
	lost   chan struct{} // events were lost
	wg     gosync.WaitGroup
	// at and ids are the watched directories by identity and by path. A directory keeps its watch when it is renamed,
	// and fsnotify keeps the path it was added under: it is taken out there before it is added again (add).
	at  map[dirID]string
	ids map[string]dirID
}

type dirID struct{ dev, ino uint64 }

func startFsnotify(root string, skip func(string) bool, notify notifyFunc) (watcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	fw := &fsnotifyWatcher{w: w, root: root, skip: skip, notify: notify, done: make(chan struct{}),
		lost: make(chan struct{}, 1), at: map[dirID]string{}, ids: map[string]dirID{}}
	if err := fw.addTree(root); err != nil {
		w.Close()
		return nil, err
	}
	fw.wg.Add(2)
	go fw.errors()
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
		var st unix.Stat_t
		if unix.Lstat(p, &st) != nil {
			return nil // gone, or renamed meanwhile: the events tell
		}
		if err := fw.add(p, dirID{uint64(st.Dev), st.Ino}); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
}

func (fw *fsnotifyWatcher) add(p string, id dirID) error {
	if old, ok := fw.at[id]; ok && old != p {
		fw.drop(old)
	}
	if old, ok := fw.ids[p]; ok && old != id {
		delete(fw.at, old)
	}
	fw.at[id], fw.ids[p] = p, id
	return fw.w.Add(p)
}

// drop forgets the directory watched at p, if there is one.
func (fw *fsnotifyWatcher) drop(p string) {
	if id, ok := fw.ids[p]; ok {
		_ = fw.w.Remove(p)
		delete(fw.at, id)
		delete(fw.ids, p)
	}
}

// errors reads fsnotify's errors apart from the loop: fsnotify can hold its lock until one is read (a directory that was
// renamed and deleted at once), and the loop waits for that lock to add and drop directories.
func (fw *fsnotifyWatcher) errors() {
	defer fw.wg.Done()
	for err := range fw.w.Errors {
		if errors.Is(err, fsnotify.ErrEventOverflow) {
			select {
			case fw.lost <- struct{}{}:
			default:
			}
		}
	}
}

func (fw *fsnotifyWatcher) loop() {
	defer fw.wg.Done()
	for {
		select {
		case <-fw.done:
			return
		case <-fw.lost:
			_ = fw.addTree(fw.root) // the lost events may have told of new directories
			fw.notify(nil, true)
		case ev, ok := <-fw.w.Events:
			if !ok {
				return
			}
			rel, ok := relPath(fw.root, ev.Name)
			if !ok {
				continue
			}
			if _, ok := fw.ids[ev.Name]; ok && ev.Has(fsnotify.Rename) { // it may be out of the space now
				for p := range fw.ids {
					if strings.HasPrefix(p, ev.Name+"/") {
						fw.drop(p)
					}
				}
			}
			if ev.Has(fsnotify.Rename) || ev.Has(fsnotify.Remove) {
				fw.drop(ev.Name)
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
