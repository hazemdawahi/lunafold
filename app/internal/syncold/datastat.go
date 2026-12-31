package sync

import (
	"os"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the data layer asks a disk about its files and folders (data.md §2.4, §4.3, §5.4): more than the syncer compares.

// dataFile is an entry of a folder. The zero value: nothing is there.
type dataFile struct {
	kind fileKind
	stat contract.DataStat
}

// DataStatOf describes an open file, DataStatAt a file of the caller's own by its path, as SpaceDir.Stat does those of a space.
// The caller knows which disk they are on.
func DataStatOf(f *os.File) (contract.DataStat, error) {
	d, err := dataFileAt(dirHandle(f.Fd()), "", 0)
	return ownDataStat(d, err, "")
}

func DataStatAt(p string) (contract.DataStat, error) {
	d, err := dataFileByPath(p)
	return ownDataStat(d, err, p)
}

func ownDataStat(d dataFile, err error, p string) (contract.DataStat, error) {
	if err == nil && d.kind == kindNone {
		err = syscall.ENOENT
	}
	if err != nil {
		return contract.DataStat{}, &os.PathError{Op: "stat", Path: p, Err: err}
	}
	d.stat.Mounted = false
	return d.stat, nil
}

// Seen is one look at an open file. Two are equal when nothing wrote, renamed or replaced it between them.
type Seen struct {
	dev, ino               uint64
	size, written, changed int64
}

// SeenOf looks at an open file.
func SeenOf(f *os.File) (Seen, error) {
	st, err := statHandle(dirHandle(f.Fd()))
	return Seen{st.Dev, st.Ino, st.Size, st.MtimeNs, st.CtimeNs}, err
}

// dataTree names the tree of a space's folder for SameTree.
func (l *localFS) dataTree() (string, error) {
	id, err := l.identity()
	return id.lasting().String(), err
}
