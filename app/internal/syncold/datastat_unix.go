//go:build darwin || linux

package sync

import (
	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func newDataFile(st *unix.Stat_t, birthNs int64, locked bool, root uint64) dataFile {
	l := toLocalStat(st)
	return dataFile{l.Kind, contract.DataStat{Size: l.Size, MtimeNs: l.MtimeNs, Ino: l.Ino, BirthNs: birthNs, Mounted: l.Dev != root,
		Exec: l.exec(), Locked: locked}}
}

func dataFileByPath(p string) (dataFile, error) { return dataFileAt(unix.AT_FDCWD, p, 0) }
