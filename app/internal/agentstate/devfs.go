package agentstate

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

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

// onDevice runs op on device path dp, relative to the directory it lives under.
func (s *Sync) onDevice(dp string, op func(d *lfsync.ConfinedDir, rel string) error) error {
	err := s.inRoots(s.devRoots(), dp, op)
	if unsafePath(err) {
		s.warn(contract.Warning{Code: contract.WarnUnsafePath, Message: "A local agent file was skipped: a symlink is in its path.",
			Details: map[string]any{"path": s.tok.TokenizeString(dp)}})
	}
	return err
}

// inRoots runs op on dp below the first of roots that holds it. It reads nothing the lock guards,
// so a config materialization hashes local files with the roots it took under the lock.
func (s *Sync) inRoots(roots []string, dp string, op func(d *lfsync.ConfinedDir, rel string) error) error {
	err := errOutsideRoots
	for _, root := range roots {
		rel, rerr := filepath.Rel(root, filepath.Clean(dp))
		if rerr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		var d *lfsync.ConfinedDir
		if d, err = lfsync.OpenConfinedDir(root, s.deps.Role == contract.DeviceMachine, s.deps.Owner); err == nil {
			err = op(d, filepath.ToSlash(rel))
			d.Close()
		}
		break
	}
	return err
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
	return s.onDevice(dp, func(d *lfsync.ConfinedDir, rel string) error { return d.WriteFile(rel, data, exec) })
}

func (s *Sync) devSymlink(dp, target string) error {
	return s.onDevice(dp, func(d *lfsync.ConfinedDir, rel string) error { return d.WriteSymlink(rel, target) })
}

// devRemove deletes the file or symlink dp; a missing dp is no error.
func (s *Sync) devRemove(dp string) error {
	return s.onDevice(dp, func(d *lfsync.ConfinedDir, rel string) error { return d.Remove(rel) })
}

// devMoveOut moves dp to the absolute path to in a directory of the syncer's own.
func (s *Sync) devMoveOut(dp, to string) error {
	return s.onDevice(dp, func(d *lfsync.ConfinedDir, rel string) error { return d.RenameOut(rel, to) })
}
