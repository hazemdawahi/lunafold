package agentstate

import (
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Device paths are reached from the adapter's directories (the Claude config dir, its temp root,
// ~/.lunafold, the home of the global config) one component at a time without following symlinks;
// files are replaced through a temp file and a rename. A symlinked component or a path outside
// those directories skips the change with warning unsafe_path (state.md §5.4, SEC-9).

var errOutsideRoots = errors.New("outside the agent's directories")

// unsafePath reports whether err refused a device path (warning unsafe_path, change skipped).
func unsafePath(err error) bool {
	return lfsync.IsUnsafePath(err) || errors.Is(err, errOutsideRoots)
}

// devRoots are the directories device paths live under, longest first.
func (s *Sync) devRoots() []string {
	var roots []string
	if r, ok := s.adapter.(DeviceRooter); ok {
		roots = r.DeviceRoots()
	} else {
		p := s.tok.Profile()
		roots = []string{p.ClaudeConfigDir, p.TmpRoot, p.Home}
	}
	out := roots[:0:0]
	for _, r := range roots {
		if filepath.IsAbs(r) {
			out = append(out, filepath.Clean(r))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// onDevice runs op on device path dp, relative to the directory it lives under. Without that directory, dp is missing.
func (s *Sync) onDevice(dp string, op func(d *lfsync.ConfinedDir, rel string) error) error {
	return s.warned(dp, s.inRoots(s.devRoots(), dp, op))
}

// writeOnDevice is onDevice for an op that writes: it makes the directory when it is missing, which no look does.
func (s *Sync) writeOnDevice(dp string, op func(d *lfsync.ConfinedDir, rel string) error) error {
	return s.warned(dp, s.writeInRoots(s.devRoots(), dp, op))
}

func (s *Sync) warned(dp string, err error) error {
	if unsafePath(err) {
		s.warn(contract.Warning{Code: contract.WarnUnsafePath, Message: "A local agent file was skipped: a symlink is in its path.",
			Details: map[string]any{"path": s.tok.TokenizeString(dp)}})
	}
	return err
}

// inRoots runs op on dp below the first of roots that holds it. It reads nothing the lock guards,
// so a config materialization hashes local files with the roots it took under the lock.
func (s *Sync) inRoots(roots []string, dp string, op func(d *lfsync.ConfinedDir, rel string) error) error {
	return s.below(lfsync.FindConfinedDir, roots, dp, op)
}

func (s *Sync) writeInRoots(roots []string, dp string, op func(d *lfsync.ConfinedDir, rel string) error) error {
	return s.below(lfsync.OpenConfinedDir, roots, dp, func(d *lfsync.ConfinedDir, rel string) error {
		s.dropTemps(d, filepath.Dir(filepath.Clean(dp)), path.Dir(rel))
		return op(d, rel)
	})
}

// dropTemps removes the temp files that an earlier process left in dir when it died in a write (state.md §5.4), before this
// one writes its first file there. No scan of the file sync goes to an agent's folders. rel is dir below d.
func (s *Sync) dropTemps(d *lfsync.ConfinedDir, dir, rel string) {
	s.dirMu.Lock()
	defer s.dirMu.Unlock() // nobody writes there before they are gone
	if s.clearedDirs[dir] {
		return
	}
	if s.clearedDirs == nil {
		s.clearedDirs = map[string]bool{}
	}
	s.clearedDirs[dir] = true
	if rel == "." {
		rel = ""
	}
	if err := d.RemoveTemps(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.logf().Warn("removing what a cut write left", "err", err)
	}
}

func (s *Sync) below(open func(string, bool, *contract.FileOwner) (*lfsync.ConfinedDir, error), roots []string, dp string,
	op func(d *lfsync.ConfinedDir, rel string) error) error {
	err := errOutsideRoots
	for _, root := range roots {
		rel, rerr := filepath.Rel(root, filepath.Clean(dp))
		if rerr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		var d *lfsync.ConfinedDir
		if d, err = open(root, s.deps.Role == contract.DeviceMachine, s.deps.Owner); err == nil {
			err = op(d, filepath.ToSlash(rel))
			s.noteChanged(root, d.Changed())
			d.Close()
		}
		break
	}
	return err
}

// noteChanged remembers the folders below root whose entries an operation changed, until save
// flushes them (flushChanged). It has its own lock: inRoots also runs with work released.
func (s *Sync) noteChanged(root string, dirs []string) {
	if len(dirs) == 0 {
		return
	}
	s.dirMu.Lock()
	defer s.dirMu.Unlock()
	if s.changedDirs == nil {
		s.changedDirs = map[string]map[string]struct{}{}
	}
	if s.changedDirs[root] == nil {
		s.changedDirs[root] = map[string]struct{}{}
	}
	for _, d := range dirs {
		s.changedDirs[root][d] = struct{}{}
	}
}

// flushChanged flushes to disk the entries of every device folder changed since the last save
// (state.md §5.4, D-323): a rename, a removal or a new folder is on disk only once its folder is,
// and the state that is saved next says they happened. A folder that is gone needs none, and one
// that cannot be flushed does not stop the save.
func (s *Sync) flushChanged() {
	s.dirMu.Lock()
	changed := s.changedDirs
	s.changedDirs = nil
	s.dirMu.Unlock()
	for _, root := range slices.Sorted(maps.Keys(changed)) {
		d, err := lfsync.FindConfinedDir(root, s.deps.Role == contract.DeviceMachine, s.deps.Owner)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				s.logf().Warn("flushing changed folders to disk", "err", err)
			}
			continue
		}
		for _, rel := range slices.Sorted(maps.Keys(changed[root])) {
			err := d.SyncDir(rel)
			switch {
			case err == nil && diskTrace != nil:
				diskTrace("syncdir", filepath.Join(root, filepath.FromSlash(rel)))
			case err != nil && !errors.Is(err, fs.ErrNotExist):
				s.logf().Warn("flushing a changed folder to disk", "err", err)
			}
		}
		d.Close()
	}
}

// devReadHead reads at most n leading bytes of the regular file dp.
func (s *Sync) devReadHead(dp string, n int) ([]byte, error) {
	f, err := s.devOpen(dp)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	got, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return buf[:got], nil
}

func (s *Sync) devLstat(dp string) (fs.FileInfo, error) {
	var info fs.FileInfo
	err := s.onDevice(dp, func(d *lfsync.ConfinedDir, rel string) (err error) {
		info, err = d.Lstat(rel)
		return err
	})
	return info, err
}

// devOpen opens the regular file dp for reading.
func (s *Sync) devOpen(dp string) (*os.File, error) {
	var f *os.File
	err := s.onDevice(dp, func(d *lfsync.ConfinedDir, rel string) (err error) {
		f, err = d.Open(rel)
		return err
	})
	return f, err
}

// devOpenRW opens the regular file dp to append to it in place (state.md §15.4).
func (s *Sync) devOpenRW(dp string) (*os.File, error) {
	var f *os.File
	err := s.onDevice(dp, func(d *lfsync.ConfinedDir, rel string) (err error) {
		f, err = d.OpenRW(rel)
		return err
	})
	return f, err
}

func (s *Sync) devReadFile(dp string) ([]byte, error) {
	f, err := s.devOpen(dp)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	data := make([]byte, st.Size())
	if _, err := f.ReadAt(data, 0); err != nil && st.Size() > 0 {
		return nil, err
	}
	return data, nil
}

func (s *Sync) devReadlink(dp string) (string, error) {
	var target string
	err := s.onDevice(dp, func(d *lfsync.ConfinedDir, rel string) (err error) {
		target, err = d.Readlink(rel)
		return err
	})
	return target, err
}

// devWrite creates or replaces dp with data (0600, 0700 with exec).
func (s *Sync) devWrite(dp string, data []byte, exec bool) error {
	return s.devWriteAt(dp, data, exec, 0)
}

// mayRun reports whether the file with info may be started. A Windows disk keeps no such bit: was says how it is elsewhere.
func mayRun(info fs.FileInfo, was bool) bool {
	return info.Mode()&0o111 != 0 || runtime.GOOS == "windows" && was
}

// devWriteAt is devWrite for a file that gets the modification time mtimeMs; 0: now.
func (s *Sync) devWriteAt(dp string, data []byte, exec bool, mtimeMs int64) error {
	return s.writeOnDevice(dp, func(d *lfsync.ConfinedDir, rel string) error { return d.WriteFileAt(rel, data, exec, mtimeMs) })
}

// devRewrite writes data over the regular file dp in place, which needs no room for a second copy: for a file that must
// not stay as it is when devWrite failed with cause. When this fails too, dp is removed and cause returned.
func (s *Sync) devRewrite(dp string, data []byte, cause error) error {
	f, err := s.devOpenRW(dp)
	if err == nil {
		if _, err = f.WriteAt(data, 0); err == nil {
			err = errors.Join(f.Truncate(int64(len(data))), f.Sync())
		}
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		return errors.Join(cause, s.devRemove(dp))
	}
	return nil
}

func (s *Sync) devSymlink(dp, target string) error {
	return s.writeOnDevice(dp, func(d *lfsync.ConfinedDir, rel string) error { return d.WriteSymlink(rel, target) })
}

// devRemove deletes the file or symlink dp; a missing dp is no error.
func (s *Sync) devRemove(dp string) error {
	err := s.onDevice(dp, func(d *lfsync.ConfinedDir, rel string) error { return d.Remove(rel) })
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// devMoveOut moves dp to the absolute path to in a directory of the syncer's own. On a machine the agent's config
// dir is in the container and the syncer's directory on the /data volume, where a rename cannot go: dp is then copied
// there (0600, synced) and removed.
func (s *Sync) devMoveOut(dp, to string) error {
	err := s.onDevice(dp, func(d *lfsync.ConfinedDir, rel string) error { return d.RenameOut(rel, to) })
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	return s.devCopyOut(dp, to)
}

// devCopyOut is devMoveOut across filesystems: a copy at to that is complete on disk before dp is removed.
func (s *Sync) devCopyOut(dp, to string) error {
	src, err := s.devOpen(dp)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if err == nil {
		err = dst.Sync()
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(to)
		return err
	}
	return s.devRemove(dp)
}
