//go:build darwin || linux

package sync

import (
	"encoding/json"
	"os"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the data layer asks a disk about its files and folders (data.md §2.4, §4.3, §5.4): more than the syncer compares.

// dataFile is an entry of a folder. The zero value: nothing is there.
type dataFile struct {
	kind fileKind
	stat contract.DataStat
}

func newDataFile(st *unix.Stat_t, birthNs int64, locked bool, root uint64) dataFile {
	l := toLocalStat(st)
	return dataFile{l.Kind, contract.DataStat{Size: l.Size, MtimeNs: l.MtimeNs, Ino: l.Ino, BirthNs: birthNs, Mounted: l.Dev != root,
		Exec: l.exec(), Locked: locked}}
}

// DataStatOf describes an open file, DataStatAt a file of the caller's own by its path, as SpaceDir.Stat does those of a space.
// The caller knows which disk they are on.
func DataStatOf(f *os.File) (contract.DataStat, error) { return ownDataStat(int(f.Fd()), "") }
func DataStatAt(p string) (contract.DataStat, error)   { return ownDataStat(unix.AT_FDCWD, p) }

func ownDataStat(fd int, p string) (contract.DataStat, error) {
	d, err := dataFileAt(fd, p, 0)
	if err == nil && d.kind == kindNone {
		err = unix.ENOENT
	}
	if err != nil {
		return contract.DataStat{}, &os.PathError{Op: "stat", Path: p, Err: err}
	}
	d.stat.Mounted = false
	return d.stat, nil
}

// dataTree names the tree of a space's folder (state.md §9), by the volume it is on where the disk's number does not last.
func (l *localFS) dataTree() (string, error) {
	id, err := l.identity()
	if err != nil {
		return "", err
	}
	if v := volumeID(l.fd); v != "" {
		id.Fsid = v
	}
	b, err := json.Marshal(id)
	return string(b), err
}
