package sync

import (
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// dataFileAt describes the entry name of the folder d, or what d itself is for "". root is the volume of the space's folder.
// The disk knows nothing of an executable bit (D-425): who has a record of the file takes it from there. The time of birth
// counts as unknown: a file that takes a name which went a moment ago gets the birth of the old one, and no other file ever
// gets a number that is in use here
// (https://learn.microsoft.com/openspecs/windows_protocols/ms-fsa/87f86c9b-6c2a-4803-84b7-131a74a434fa).
func dataFileAt(d dirHandle, name string, root uint64) (dataFile, error) {
	st, err := localStat{}, error(nil)
	if name == "" {
		st, err = statHandle(d)
	} else {
		st, err = statAt(d, name)
	}
	if err != nil || st.Kind == kindNone {
		return dataFile{}, err
	}
	return dataFile{st.Kind, contract.DataStat{Size: st.Size, MtimeNs: st.MtimeNs, Ino: st.Ino, Mounted: st.Dev != root}}, nil
}

func dataFileByPath(p string) (dataFile, error) {
	d, err := openDirPath(filepath.Dir(p))
	if isNotExist(err) {
		return dataFile{}, syscall.ENOENT
	}
	if err != nil {
		return dataFile{}, err
	}
	defer windows.CloseHandle(d)
	return dataFileAt(d, filepath.Base(p), 0)
}
