package starts

import (
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// timesOf are when a file was written, and when the disk last changed it, its name or its rights, in ms: changed is 0 on a disk
// that does not say it. It opens the file for its times alone, for a moment.
func timesOf(path string) (written, changed int64, err error) {
	st, err := os.Lstat(path)
	if err != nil {
		return 0, 0, err
	}
	return st.ModTime().UnixMilli(), changedAt(path), nil
}

func changedAt(path string) int64 {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var info struct { // FILE_BASIC_INFO, in whole numbers since Windows wants it on a multiple of 8
		CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
		FileAttributes                                          uint32
		_                                                       uint32
	}
	if err := windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil || info.ChangeTime == 0 {
		return 0
	}
	at := windows.Filetime{LowDateTime: uint32(info.ChangeTime), HighDateTime: uint32(info.ChangeTime >> 32)}
	return time.Unix(0, at.Nanoseconds()).UnixMilli()
}
