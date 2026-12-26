package firstlook

import (
	"io/fs"

	"golang.org/x/sys/windows"
)

// plainFile opens a link itself and not what it leads to, which is then no regular file.
const plainFile = windows.O_FILE_FLAG_OPEN_REPARSE_POINT

// opened opens the file or folder p with only these rights; 0 when Windows says no.
func opened(p string, rights uint32) windows.Handle {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return 0
	}
	h, err := windows.CreateFile(name, rights, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0
	}
	return h
}

// usable reports whether this user may list the folder p, enter it, and make files and folders in it.
func usable(p string) bool {
	// Of a folder the two rights to write mean a new file and a new folder.
	h := opened(p, windows.FILE_LIST_DIRECTORY|windows.FILE_TRAVERSE|windows.FILE_WRITE_DATA|windows.FILE_APPEND_DATA)
	if h == 0 {
		return false
	}
	windows.CloseHandle(h)
	return true
}

// ownedBy reports whether p belongs to this user, or to the administrators: what one of them makes with all his rights is
// theirs. The number is of other systems.
func ownedBy(p string, _ fs.FileInfo, _ uint32) bool {
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && owner.Equals(me.User.Sid) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)
}

// disk is the serial number of the volume that p is on, 0 when Windows does not say.
func disk(p string, _ fs.FileInfo) uint64 {
	h := opened(p, windows.FILE_READ_ATTRIBUTES)
	if h == 0 {
		return 0
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil {
		return 0
	}
	return uint64(info.VolumeSerialNumber)
}
