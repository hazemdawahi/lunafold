package sync

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	gosync "sync"
	"sync/atomic"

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
	lost   chan struct{} // events were lost
	wg     gosync.WaitGroup
	// at and ids are the watched directories by identity and by path. A directory keeps its watch when it is renamed,
	// and fsnotify keeps the path it was added under: it is taken out there before it is added again (add).
	at  map[dirID]string
	ids map[string]dirID
	// looked runs between the look at a directory and its watch (tests).
	looked func(p string)
	// short: the system had no watch left for a folder (usedUp).
	short atomic.Bool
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

// addTree watches dir and its subdirectories (without following symlinks). One that this user may not read gets no watch:
// the one above it tells when that changes (loop). When the system has no watch left, those there are stay (usedUp).
func (fw *fsnotifyWatcher) addTree(dir string) error {
	return filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		shut := func(err error) bool { return p != fw.root && errors.Is(err, os.ErrPermission) }
		if err != nil {
			if p == dir && !shut(err) {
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
		err = fw.add(p)
		if fw.usedUp(err) {
			return filepath.SkipAll // the next one would get none either: a quiet look finds what changes there
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) && !shut(err) {
			return err
		}
		return nil
	})
}

// add watches the directory at p. Another one can take its place between the look at its identity and the watch, so it is
// looked at once more: that watch would keep the name p when its directory goes to another place, and be taken away there
// when the first one shows up again.
func (fw *fsnotifyWatcher) add(p string) error {
	id, there := dirAt(p)
	for there {
		if old, ok := fw.at[id]; ok && old != p {
			fw.dropTree(old)
		}
		if old, ok := fw.ids[p]; ok && old != id {
			fw.dropTree(p) // the one that was here, with what was in it
		}
		fw.at[id], fw.ids[p] = p, id
		if fw.looked != nil {
			fw.looked(p)
		}
		err := addWatch(fw.w, p)
		now, still := dirAt(p)
		if err == nil && still && now == id {
			return nil
		}
		fw.dropTree(p)
		if err != nil {
			return err
		}
		id, there = now, still
	}
	return nil // gone, or renamed meanwhile: the events tell
}

// drop forgets the directory watched at p, if there is one.
func (fw *fsnotifyWatcher) drop(p string) {
	if id, ok := fw.ids[p]; ok {
		_ = fw.w.Remove(p)
		delete(fw.at, id)
		delete(fw.ids, p)
	}
}

// dropTree forgets the directory watched at p, which moved, with all below it. They are watched at their new place when it is
// looked at, and not at all when that is out of the space.
func (fw *fsnotifyWatcher) dropTree(p string) {
	for below := range fw.ids {
		if strings.HasPrefix(below, p+"/") {
			fw.drop(below)
		}
	}
	fw.drop(p)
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
			was, had := fw.ids[ev.Name]
			if had && (ev.Has(fsnotify.Rename) || ev.Has(fsnotify.Remove)) {
				// The directory can be there all the same. Linux tells the place that a directory came to before it tells the directory that
				// it moved: the watch that it got at that place in between hears of the move too, and fsnotify drops that one alone.
				if now, there := dirAt(ev.Name); ev.Has(fsnotify.Remove) || there && now == was {
					fw.drop(ev.Name)
				} else {
					fw.dropTree(ev.Name)
				}
			}
			_, watched := fw.ids[ev.Name]
			if ev.Has(fsnotify.Create) || !watched && (had || ev.Has(fsnotify.Chmod)) {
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
