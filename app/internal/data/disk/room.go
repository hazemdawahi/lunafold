//go:build darwin || linux

package disk

import (
	"context"
	"math"
	"os"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Room is the disk of a space as Lunafold sees it (data.md §5.5).
type Room struct {
	Free, Total int64
	Promised    int64 // to versions on their way
	Reserve     int64 // the part of Total that Lunafold leaves free
	Trash       int64 // what the trash would give back
}

// Room looks at the disk that a space is on.
func (s *Store) Room(spaceID string) (r Room, err error) {
	sp, err := s.space(spaceID)
	if err != nil {
		return r, err
	}
	defer sp.Close()
	s.ledger.Lock()
	defer s.ledger.Unlock()
	if r.Free, r.Total, err = s.disk(sp.f.path); err != nil {
		return r, err
	}
	r.Reserve = reserve(r.Total)
	spare, err := s.spare(sp.f, "")
	if err != nil {
		return r, err
	}
	r.Promised = r.Free - r.Reserve - spare
	b, err := s.look(context.Background())
	if err != nil {
		return r, err
	}
	rows, gains, err := b.weigh(sp.f)
	for i, g := range gains {
		if rows[i].order != onTheWay {
			r.Trash += g
		}
	}
	return r, err
}

// disk is the free and the whole space of the disk that dir is on.
func (s *Store) disk(dir string) (free, total int64, err error) {
	if s.o.Disk != nil {
		return s.o.Disk(dir)
	}
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		return 0, 0, &os.PathError{Op: "statfs", Path: dir, Err: err}
	}
	return int64(fs.Bavail) * int64(fs.Bsize), int64(fs.Blocks) * int64(fs.Bsize), nil
}

// oneDisk reports whether the data folder at path takes its room from f's disk. It does on the same file system, and on another
// one that says the same of its disk: a Docker volume beside the container's own file system, or two volumes of one APFS
// container. Somebody can write between the two looks.
func (s *Store) oneDisk(f *folder, path string) bool {
	st, err := lstat(path)
	if err != nil || st.Dev == f.id.Dev {
		return err == nil
	}
	free, total, err := s.disk(f.path)
	other, size, oerr := s.disk(path)
	return err == nil && oerr == nil && total == size && max(free-other, other-free) < contract.DataBatchBytes
}

func reserve(total int64) int64 { return total / 100 * contract.DiskReservePercent }

// names is how many more files may be made on the disk of dir. One whose number of files is fixed (ext4) keeps the reserve of
// them too: without any left, git, the agent and the system stop like on a full disk.
func (s *Store) names(dir string) (int64, error) {
	free, total, err := inodes(dir)
	if s.inodes != nil {
		free, total, err = s.inodes(dir)
	}
	if err != nil || total <= 0 {
		return math.MaxInt64, err
	}
	return free - reserve(total), nil
}

// canHold refuses a version that is bigger than the whole disk, or has more files than the disk can have, before its manifest is
// asked for: the text grows with the size, and a record can say any.
func (s *Store) canHold(f *folder, set contract.DataSet) error {
	_, total, err := s.disk(f.path)
	if err != nil {
		return err
	}
	_, files, err := inodes(f.path)
	if err == nil && (set.Size > total || files > 0 && set.Files > files) {
		err = noRoom()
	}
	return err
}

// spare is what may still be written on f's disk: the free bytes without the reserve and without what is promised, but for
// the promise of key. A version that brought nothing for a day has none any more. The caller holds s.ledger.
func (s *Store) spare(f *folder, key string) (int64, error) {
	free, total, err := s.disk(f.path)
	if err != nil {
		return 0, err
	}
	rows, err := loadAll[coming](s, onItsWay)
	if err != nil {
		return 0, err
	}
	left := map[string]int64{} // by data folder
	for k, row := range rows {
		if k != key && row.Left != 0 && s.now()-row.At <= contract.DataShortLivedMs {
			left[row.Folder] += row.Left
		}
	}
	spare := free - reserve(total)
	for path, n := range left {
		if s.oneDisk(f, path) {
			spare -= n
		}
	}
	return spare, nil
}

// promise checks that need bytes fit beside every other promise, and lets the trash give way for them. What cannot be cleaned
// up, on this disk or on another one, is no reason to refuse what fits. The caller holds s.ledger and saves the promise.
func (s *Store) promise(ctx context.Context, f *folder, key string, need int64) error {
	if need == 0 {
		return nil
	}
	spare, err := s.spare(f, key)
	if err != nil || spare >= need {
		return err
	}
	if err := s.clean(ctx, &want{f: f, key: key, bytes: need}); err != nil {
		s.warn("the clean-up of big files did not get through", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if spare, err = s.spare(f, key); err == nil && spare < need {
		err = noRoom()
	}
	return err
}

// stillFits looks again whether left bytes that are still to be written fit above the reserve, and a file of them.
func (s *Store) stillFits(ctx context.Context, f *folder, left int64) error {
	fits := func() (bool, error) {
		free, total, err := s.disk(f.path)
		if left <= 0 || err != nil || free-reserve(total) < left {
			return left <= 0, err
		}
		names, err := s.names(f.path)
		return names > 0, err
	}
	if ok, err := fits(); ok || err != nil {
		return err
	}
	s.ledger.Lock()
	defer s.ledger.Unlock()
	if err := s.clean(ctx, nil); err != nil {
		s.warn("the clean-up of big files did not get through", err)
	}
	ok, err := fits()
	if err == nil && !ok {
		err = noRoom()
	}
	return err
}
