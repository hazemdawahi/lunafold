package sync

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// setWritable gives this user the right to change the folder p and what is in it, or takes it. A folder's
// read-only attribute keeps nobody from anything on Windows: its access list does.
func setWritable(p string, on bool) error {
	rights := "FRFX"
	if on {
		rights = "FA"
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	return setAccess(p, "D:P(A;OICI;"+rights+";;;"+user.User.Sid.String()+")")
}

// setClosed takes from everybody the right to look into the folder p, or gives it back to this user. That there is a folder
// stays plain, as in a mode of 0 elsewhere: a new entry that cannot even be asked what it is stays out without a word (D-422).
func setClosed(p string, closed bool) error {
	if !closed {
		return setWritable(p, true)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	rights := windows.READ_CONTROL | windows.WRITE_DAC | windows.DELETE | windows.SYNCHRONIZE | windows.FILE_READ_ATTRIBUTES
	if err := setAccess(p, fmt.Sprintf("D:P(A;;%#x;;;%s)", rights, user.User.Sid)); err != nil {
		return err
	}
	if _, err := os.ReadDir(p); !errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("%s is not closed: %v", p, err)
	}
	return nil
}

// setAccess gives p the access list sddl, and only that. A list without an entry would let everybody in.
func setAccess(p, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		return errors.New("an access list without an entry")
	}
	return windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// grow gives the file p a size and takes no room for it: NTFS does so only for a file that is marked as sparse.
func grow(p string, size int64) error {
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	var n uint32
	if err := windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &n, nil); err != nil {
		return err
	}
	return f.Truncate(size)
}

// createShared makes the empty file p and keeps it open for a program's save. It lets others replace and delete the
// file meanwhile, as Node does and the editors built on it. Go's os.Create does not: such a file is in use (D-424).
func createShared(p string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, shareAll, nil, windows.CREATE_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), p), nil
}
