package sync

import (
	"errors"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The data layer runs on no Windows PC yet: nothing starts it, and what it asks the disk is refused.

type dataFile struct {
	kind fileKind
	stat contract.DataStat
}

func dataFileAt(dirHandle, string, uint64) (dataFile, error) {
	return dataFile{}, errors.ErrUnsupported
}

// DataStatAt describes a file of the caller's own by its path.
func DataStatAt(string) (contract.DataStat, error) { return contract.DataStat{}, errors.ErrUnsupported }

func (l *localFS) dataTree() (string, error) { return "", errors.ErrUnsupported }
