package sync

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	gosync "sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The Windows half of the local file layer (state.md §5.4, D-421). A name is opened with
// NtCreateFile relative to its folder's handle and never through a link, as Go's os.Root does it
// (internal/syscall/windows/at_windows.go), and every open lets other programs read, write and
// delete. What an entry is, its handle says (windowsKind).

// dirHandle is an open directory.
type dirHandle = windows.Handle

// noDir is the handle that comes with an error.
const noDir = windows.InvalidHandle

const (
	shareAll  = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	dirAccess = windows.FILE_LIST_DIRECTORY | windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES
)

// ntOpen opens the entry name in d, "" for d itself, or makes it. Its errors are NT's (ntError). A
// name keeps its dots and spaces, and no name is a device's here: windowsName refused both before.
// Every handle may be asked what it is (handleInfo): that takes FILE_READ_ATTRIBUTES, which
// FILE_GENERIC_WRITE lacks and only CreateFile adds by itself
// (https://learn.microsoft.com/windows-hardware/drivers/ddi/ntifs/nf-ntifs-ntqueryinformationfile).
func ntOpen(d dirHandle, name string, access, disposition, options uint32, sd *windows.SECURITY_DESCRIPTOR) (windows.Handle, error) {
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return noDir, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: d, ObjectName: objectName,
		Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE, SecurityDescriptor: sd}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var h windows.Handle
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES, &attrs, &windows.IO_STATUS_BLOCK{}, nil,
		windows.FILE_ATTRIBUTE_NORMAL, shareAll, disposition,
		options|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_FOR_BACKUP_INTENT, 0, 0)
	if err != nil {
		return noDir, err
	}
	if last := name[strings.LastIndexByte(name, '\\')+1:]; disposition == windows.FILE_OPEN && shortName(last) && !strings.EqualFold(heldName(h), last) {
		// "GIT~1" has opened .git: past the rules for its path (D-423).
		windows.CloseHandle(h)
		return noDir, &unsafePathError{path: name, rule: "windows_short_name"}
	}
	return h, nil
}

// ntError gives an NT status the name the shared code asks for. Go has names such as EEXIST on
// Windows as values of its own only: no call returns them. Any other status stays what it is: as a
// Win32 error, "there is no such device" would read "file not found", and a disk that was pulled out
// would look like one whose files were deleted.
func ntError(err error) error {
	status, ok := err.(windows.NTStatus)
	if !ok {
		return err
	}
	switch status {
	case windows.STATUS_OBJECT_NAME_NOT_FOUND, windows.STATUS_OBJECT_PATH_NOT_FOUND, windows.STATUS_NO_SUCH_FILE:
		return syscall.ENOENT
	case windows.STATUS_OBJECT_NAME_COLLISION:
		return syscall.EEXIST
	case windows.STATUS_REPARSE_POINT_ENCOUNTERED:
		return syscall.ELOOP
	case windows.STATUS_NOT_A_DIRECTORY:
		return syscall.ENOTDIR
	case windows.STATUS_FILE_IS_A_DIRECTORY:
		return syscall.EISDIR
	case windows.STATUS_DIRECTORY_NOT_EMPTY:
		return syscall.ENOTEMPTY
	case windows.STATUS_NOT_SAME_DEVICE:
		return syscall.EXDEV
	case windows.STATUS_ACCESS_DENIED:
		return syscall.EACCES
	case windows.STATUS_MEDIA_WRITE_PROTECTED:
		return syscall.EROFS
	case windows.STATUS_DISK_FULL:
		return syscall.ENOSPC
	case windows.STATUS_QUOTA_EXCEEDED, windows.STATUS_DISK_QUOTA_EXCEEDED:
		return syscall.EDQUOT
	case windows.STATUS_OBJECT_NAME_INVALID:
		return syscall.EILSEQ
	case windows.STATUS_NAME_TOO_LONG:
		return syscall.ENAMETOOLONG
	case windows.STATUS_SHARING_VIOLATION, windows.STATUS_FILE_LOCK_CONFLICT, windows.STATUS_USER_MAPPED_FILE,
		windows.STATUS_CANNOT_DELETE, windows.STATUS_DELETE_PENDING:
		return fmt.Errorf("%w: %w", errInUse, status)
	}
	return status
}

// deniedOrHeld is the error of a rename. Windows denies one that another program is in the way of as it
// denies one without permission. The two are told apart by opening name in d with the right that the rename
// needs there: only when that is denied too is the permission missing (D-432).
func deniedOrHeld(err error, d dirHandle, name string, ask uint32) error {
	if err != syscall.EACCES {
		return err
	}
	h, asked := ntOpen(d, name, ask, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT, nil)
	if asked == nil {
		windows.CloseHandle(h)
	} else if ntError(asked) == syscall.EACCES {
		return err
	}
	return fmt.Errorf("%w: %w", errInUse, windows.STATUS_ACCESS_DENIED)
}

// winError is ntError for a call that gives a Win32 error: a write to a full disk, a symlink this
// user may not make.
func winError(err error) error {
	for code, name := range map[syscall.Errno]syscall.Errno{
		windows.ERROR_DISK_FULL: syscall.ENOSPC, windows.ERROR_HANDLE_DISK_FULL: syscall.ENOSPC,
		windows.ERROR_DISK_QUOTA_EXCEEDED: syscall.EDQUOT, windows.ERROR_PRIVILEGE_NOT_HELD: syscall.EPERM,
	} {
		if errors.Is(err, code) {
			return fmt.Errorf("%w: %w", name, err)
		}
	}
	return err
}

// The read side.

// openRoot opens the space root through any link: everything on a PC runs as the owner (strict is a
// server's).
func openRoot(root string, _ bool) (*localFS, error) {
	fd, err := openDirPath(root)
	if err != nil {
		return nil, err
	}
	real, err := finalPath(fd)
	if err != nil {
		real = filepath.Clean(root) // a volume the mount manager does not know
	}
	return &localFS{root: real, fd: fd, configured: root, windows: true}, nil
}

// finalPath is the path of an open folder without links, junctions, short names or a drive that
// stands for a folder. filepath.EvalSymlinks fails at a junction.
func finalPath(h windows.Handle) (string, error) {
	p, err := handlePath(h, 0)
	p = strings.TrimPrefix(p, `\\?\`)
	if share, ok := strings.CutPrefix(p, `UNC\`); ok {
		return `\\` + share, err
	}
	return p, err
}

// volumeNameNone is VOLUME_NAME_NONE: handlePath's path starts at the top folder of its volume.
const volumeNameNone = 4

// heldName is the name of the open entry h as its folder holds it, "" when Windows does not say.
func heldName(h windows.Handle) string {
	p, _ := handlePath(h, volumeNameNone)
	return p[strings.LastIndexByte(p, '\\')+1:]
}

// handlePath is GetFinalPathNameByHandle.
func handlePath(h windows.Handle, flags uint32) (string, error) {
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), flags)
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			return windows.UTF16ToString(buf), nil
		}
		buf = make([]uint16, n)
	}
}

// stale reports whether the root path now names another directory than the open handle.
func (l *localFS) stale() bool {
	fd, err := openDirPath(l.root)
	if err != nil {
		return true
	}
	defer closeDir(fd)
	a, aerr := statHandle(l.fd)
	b, berr := statHandle(fd)
	return aerr != nil || berr != nil || a.Ino != b.Ino || a.Dev != b.Dev
}

func (l *localFS) identity() (treeID, error) {
	info, st, err := handleInfo(l.fd)
	if err != nil {
		return treeID{}, err
	}
	return treeID{Fsid: fmt.Sprintf("%x", st.Dev), Ino: st.Ino, Birth: info.CreationTime.Nanoseconds()}, nil
}

// diskOf: a volume's serial number stays the same, so no record has to be recognized by its disk (treeID.same).
func diskOf(string) string { return "" }

// totalBytes is the size of the root's volume.
func (l *localFS) totalBytes() (int64, error) {
	root, err := windows.UTF16PtrFromString(l.root)
	if err != nil {
		return 0, err
	}
	var total uint64
	err = windows.GetDiskFreeSpaceEx(root, nil, &total, nil)
	return int64(total), err
}

// freeBytes is the space available to the user on the root's volume.
func (l *localFS) freeBytes() (int64, error) {
	root, err := windows.UTF16PtrFromString(l.root)
	if err != nil {
		return 0, err
	}
	var free uint64
	if err := windows.GetDiskFreeSpaceEx(root, &free, nil, nil); err != nil {
		return 0, err
	}
	return int64(free), nil
}

func closeDir(d dirHandle) error { return windows.CloseHandle(d) }

func dupDir(d dirHandle) (dirHandle, error) {
	dup := noDir
	self := windows.CurrentProcess()
	err := windows.DuplicateHandle(self, d, self, &dup, 0, false, windows.DUPLICATE_SAME_ACCESS)
	return dup, err
}

// openDirPath opens the directory at the path p, through links. A long path needs no prefix: Go
// turns long paths on for its programs.
func openDirPath(p string) (dirHandle, error) {
	h := noDir
	name, err := windows.UTF16PtrFromString(p)
	if err == nil {
		h, err = windows.CreateFile(name, dirAccess, shareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	}
	if err == nil {
		h, err = onlyDir(h, syscall.ENOTDIR)
	}
	if err != nil {
		return noDir, &os.PathError{Op: "open", Path: p, Err: err}
	}
	return h, nil
}

// openDirAt opens the directory name in d; a symlink, a junction or a cloud program's folder there
// is ELOOP.
func openDirAt(d dirHandle, name string) (dirHandle, error) {
	h, err := ntOpen(d, name, dirAccess, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT, nil)
	if err != nil {
		return noDir, ntError(err)
	}
	return onlyDir(h, syscall.ELOOP)
}

// onlyDir is h when it is an ordinary directory; else h is closed and the error is not.
func onlyDir(h windows.Handle, not error) (dirHandle, error) {
	st, err := statHandle(h)
	if err == nil && st.Kind != kindDir {
		err = not
	}
	if err != nil {
		closeDir(h)
		return noDir, err
	}
	return h, nil
}

// openBeneath: a cloud program's folder would let a call for many components through; openDir walks.
func openBeneath(dirHandle, string) (fd dirHandle, err error, ok bool) { return noDir, nil, false }

// openList opens d once more, for its names.
func openList(d dirHandle) (*os.File, error) {
	h, err := ntOpen(d, "", dirAccess, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE, nil)
	if err != nil {
		return nil, ntError(err)
	}
	return os.NewFile(uintptr(h), "dir"), nil
}

// reallyEmpty fails when d, which listed nothing, may be a folder whose disk went away: Go takes "file
// not found" for an empty folder, since the top folder of an empty volume answers so (os/dir_windows.go).
// Every other folder lists itself first, as "."
// (https://learn.microsoft.com/openspecs/windows_protocols/ms-fsa/fa8194e0-53ec-413b-8315-e8fa85396fd8).
func reallyEmpty(d dirHandle) error {
	p, err := handlePath(d, volumeNameNone)
	if err == nil && p != `\` {
		var h windows.Handle
		if h, err = ntOpen(d, "", dirAccess, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE, nil); err == nil {
			var first [128]uint64 // FILE_FULL_DIR_INFO, which wants this alignment
			err = windows.GetFileInformationByHandleEx(h, windows.FileFullDirectoryInfo, (*byte)(unsafe.Pointer(&first)), uint32(unsafe.Sizeof(first)))
			windows.CloseHandle(h)
		}
	}
	if err != nil {
		return fmt.Errorf("a folder lists nothing, not even itself: %v", err) // no "not found", whatever its code
	}
	return nil
}

// statHandle stats an open file or directory.
func statHandle(h dirHandle) (localStat, error) {
	_, st, err := handleInfo(h)
	return st, err
}

// handleInfo is what Windows says of an open file or directory. An error is no "not found", whatever
// its code: the entry was opened.
func handleInfo(h windows.Handle) (windows.ByHandleFileInformation, localStat, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return info, localStat{}, fmt.Errorf("reading the attributes of an open file: %v", err)
	}
	var tag struct{ attributes, reparse uint32 } // FILE_ATTRIBUTE_TAG_INFO
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		if err := windows.GetFileInformationByHandleEx(h, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&tag)), uint32(unsafe.Sizeof(tag))); err != nil {
			return info, localStat{}, fmt.Errorf("reading the reparse tag of an open file: %v", err)
		}
	}
	st := localStat{Kind: windowsKind(info.FileAttributes, tag.reparse), MtimeNs: info.LastWriteTime.Nanoseconds(), CtimeNs: changeTimeOf(h),
		Dev: uint64(info.VolumeSerialNumber), Ino: uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)}
	switch st.Kind {
	case kindFile:
		st.Size = int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	case kindSymlink:
		if _, err := readLink(h); err == errLocalTarget {
			st.Kind = kindReparse // what it stands for is on this PC only (D-425)
		}
	}
	var id struct { // FILE_ID_INFO; a file system without it keeps the 64-bit ID
		volume uint64
		file   [16]byte
	}
	if windows.GetFileInformationByHandleEx(h, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))) == nil {
		st.Dev, st.Ino = id.volume, fileID(id.file)
	}
	return info, st, nil
}

var ntQueryByName = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryInformationByName")

// statByName is what Windows says of the entry name in d without opening it (D-1182): while anybody has a file open, however
// kindly, Windows lets no program put another one in its place, and a training that saves in that very moment fails. It knows plain
// files and folders of a disk with 64-bit file IDs, as NTFS has them, and a name with nothing behind it (kindNone). For all else ok is
// false, and statAt opens the entry (https://learn.microsoft.com/windows-hardware/drivers/ddi/ntifs/nf-ntifs-ntqueryinformationbyname).
func statByName(d dirHandle, name string) (st localStat, ok bool) {
	const statInformation = 68 // FileStatInformation
	var id struct {            // FILE_ID_INFO of the folder
		volume uint64
		file   [16]byte
	}
	if shortName(name[strings.LastIndexByte(name, '\\')+1:]) || ntQueryByName.Find() != nil ||
		windows.GetFileInformationByHandleEx(d, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))) != nil ||
		[8]byte(id.file[8:]) != [8]byte{} {
		return localStat{}, false
	}
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return localStat{}, false
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: d, ObjectName: objectName, Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var info struct { // FILE_STAT_INFORMATION
		file                                uint64
		created, accessed, written, changed int64
		allocated, size                     int64
		attributes, tag, links, access      uint32
	}
	status, _, _ := ntQueryByName.Call(uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&windows.IO_STATUS_BLOCK{})),
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), statInformation)
	if none := windows.NTStatus(status); none == windows.STATUS_OBJECT_NAME_NOT_FOUND || none == windows.STATUS_DELETE_PENDING {
		return localStat{}, true
	}
	if status != 0 || info.file == 0 || info.attributes&(attrReparse|attrRecall) != 0 {
		return localStat{}, false
	}
	st = localStat{Kind: windowsKind(info.attributes, 0), MtimeNs: unixNs(info.written), CtimeNs: unixNs(info.changed), Dev: id.volume, Ino: info.file}
	if st.Kind == kindFile {
		st.Size = info.size
	}
	return st, true
}

// unixNs is a time of Windows in Unix ns; 0 when Windows does not say it.
func unixNs(t int64) int64 {
	if t == 0 {
		return 0
	}
	f := windows.Filetime{LowDateTime: uint32(t), HighDateTime: uint32(t >> 32)}
	return f.Nanoseconds()
}

// changeTimeOf is when the open entry h itself last changed, also by a move (Unix ns); 0 when Windows does not say.
func changeTimeOf(h windows.Handle) int64 {
	var info struct { // FILE_BASIC_INFO. No windows.Filetime: Windows refuses an address that is no multiple of 8
		created, accessed, written, changed int64
		attributes, _                       uint32
	}
	if windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))) != nil {
		return 0
	}
	return unixNs(info.changed)
}

// changedAt is changeTimeOf for the entry name in d; 0 when it is not there.
func changedAt(d dirHandle, name string) int64 {
	if st, ok := statByName(d, name); ok {
		return st.CtimeNs
	}
	h, err := ntOpen(d, name, windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT, nil)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	return changeTimeOf(h)
}

// attributesAt are the attributes of the entry at path, as the list of its folder has them. Nobody opens the entry itself for
// them: no program can put another file in the place of one that is open.
func attributesAt(path string) (uint32, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var found windows.Win32finddata
	h, err := windows.FindFirstFile(name, &found)
	if err != nil {
		return 0, err
	}
	return found.FileAttributes, windows.FindClose(h)
}

// isGone reports whether nothing stands at path. It opens nothing there.
func isGone(path string) bool {
	_, err := attributesAt(path)
	return errors.Is(err, os.ErrNotExist) || err == windows.ERROR_DIRECTORY // what was its folder is a file now
}

// madeAt: nobody has to ask, since a part of a file's number on NTFS counts how often it was given.
func madeAt(dirHandle, string) int64 { return 0 }

// statAt stats name in d without following it. A name whose delete waits for the last program that
// has it open counts as gone: nobody can open it any more.
func statAt(d dirHandle, name string) (localStat, error) {
	st, ok := statByName(d, name)
	if ok && st.Kind == kindNone {
		// A save that puts a new file in the place of the last one can leave the name without any for a moment. Nobody opens it to be
		// sure: that would meet the new file, and the next save fails (D-1199).
		st, ok = statByName(d, name)
	}
	if ok {
		return st, nil
	}
	return openToStat(d, name)
}

// openToStat is statOpened for statAt. A test counts what it opens.
var openToStat = statOpened

// statOpened is statAt for what Windows does not say by the name alone.
func statOpened(d dirHandle, name string) (localStat, error) {
	h, err := ntOpen(d, name, windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT, nil)
	if err == windows.STATUS_DELETE_PENDING || err == windows.STATUS_FILE_DELETED { // the second one when it goes in this very moment
		return localStat{}, nil
	}
	if err != nil {
		if err = ntError(err); err == syscall.ENOENT {
			return localStat{}, nil
		}
		return localStat{}, err
	}
	defer windows.CloseHandle(h)
	return statHandle(h)
}

// mayRead: nobody knows before the file is opened, and the look at the room opens none.
func mayRead(dirHandle, string) bool { return true }

// statBelow is statAt for an entry any number of folders below d. No link on the way is followed.
func statBelow(d dirHandle, rel string) (localStat, error) {
	return statAt(d, strings.ReplaceAll(rel, "/", `\`))
}

// openData opens the ordinary file name in d for its content, as every program does, but never through
// a link. An open fetches nothing of a cloud program's file; its handle says what it is before
// anything is read.
func openData(d dirHandle, name, rel string, access uint32) (*os.File, windows.ByHandleFileInformation, localStat, error) {
	var info windows.ByHandleFileInformation
	h, err := ntOpen(d, name, access, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE, nil)
	if err != nil {
		switch st, serr := statAt(d, name); {
		case serr != nil:
		case st.Kind == kindSymlink, st.Kind == kindReparse:
			return nil, info, st, &unsafePathError{path: rel}
		case st.Kind == kindNone:
			err = syscall.ENOENT // also when its delete still waits for another program
		}
		return nil, info, localStat{}, &os.PathError{Op: "open", Path: rel, Err: ntError(err)}
	}
	info, st, err := handleInfo(h)
	switch {
	case err != nil:
		err = &os.PathError{Op: "stat", Path: rel, Err: err}
	case st.Kind != kindFile:
		err = fmt.Errorf("%s is not a regular file", rel)
	}
	if err != nil {
		windows.CloseHandle(h)
		return nil, info, st, err
	}
	return os.NewFile(uintptr(h), rel), info, st, nil
}

func openFileAt(d dirHandle, name, rel string) (*os.File, localStat, error) {
	f, _, st, err := openData(d, name, rel, windows.FILE_GENERIC_READ)
	return f, st, err
}

// openFilePath opens the regular file at path, which may lie outside of every space.
func openFilePath(path string) (*os.File, localStat, error) {
	d, err := openDirPath(filepath.Dir(path))
	if err != nil {
		return nil, localStat{}, err
	}
	defer closeDir(d)
	return openFileAt(d, filepath.Base(path), path)
}

func readlinkAt(d dirHandle, name string) (string, error) {
	h, err := ntOpen(d, name, windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT, nil)
	if err != nil {
		return "", ntError(err)
	}
	defer windows.CloseHandle(h)
	return readLink(h)
}

// readLink is the target of the open symlink h.
func readLink(h windows.Handle) (string, error) {
	buf := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &buf[0], uint32(len(buf)), &n, nil); err != nil {
		return "", err
	}
	return linkTarget(buf[:n])
}

// volumeFolds: a PC's folder always counts as one that folds names. Windows tells names apart by case
// folder by folder, where an administrator asked for it, and neither the volume's flag nor a look at
// one folder says whether those below it do (D-423).
func volumeFolds(string) (fold, ok bool) { return true, true }

// volumeType: not asked; a disk that folds names gets the wide key (D-114).
func volumeType(string) string { return "" }

// mountsBelow: a volume mounted at a folder is a reparse point, which is never entered (D-421).
func mountsBelow(string) []volume { return nil }

// The write side.

// ownerOnly is the access list of a private folder: the user and the system, for all it will hold.
var ownerOnly = gosync.OnceValues(func() (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
})

func dirAt(p string) (dirID, bool) {
	d, err := openDirPath(p)
	if err != nil {
		return dirID{}, false
	}
	defer closeDir(d)
	st, err := statHandle(d)
	return dirID{st.Dev, st.Ino}, err == nil
}

// makeLock makes the empty file name in d, EEXIST when something is there. unlock removes it. No other program can
// keep it from going, since the right to delete it is taken from the start, and Windows removes it when this process is
// killed (D-424).
func makeLock(d dirHandle, name string) (unlock func(), err error) {
	h, err := ntOpen(d, name, windows.DELETE, windows.FILE_CREATE,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_DELETE_ON_CLOSE, nil)
	return func() {
		_ = removeAt(d, name, false) // the name is free at once, though a scanner may have the file open
		windows.CloseHandle(h)
	}, ntError(err)
}

// takeGitLock is makeLock: Windows leaves no lock of a process that is gone (D-709), so there is none to drop.
func takeGitLock(d dirHandle, name string) (unlock func(), err error) { return makeLock(d, name) }

func (e *engine) dropDeadLock(dirHandle, string, string, localStat) bool { return false }

// mkdirAt makes the directory name in d; a perm for its owner only gives it an access list like that,
// any other the list its folder hands down.
func mkdirAt(d dirHandle, name string, perm uint32) error {
	var sd *windows.SECURITY_DESCRIPTOR
	if perm&0o077 == 0 {
		var err error
		if sd, err = ownerOnly(); err != nil {
			return err
		}
	}
	h, err := ntOpen(d, name, windows.FILE_READ_ATTRIBUTES, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT, sd)
	if err != nil {
		return ntError(err)
	}
	return windows.CloseHandle(h)
}

// noPosix makes the calls with POSIX semantics fail as on a volume without them, for tests.
var noPosix bool

// setInfo sets one information class of an open file. ok is false when the volume or this Windows
// does not know the class or one of its flags.
func setInfo(h windows.Handle, class uint32, info unsafe.Pointer, size uintptr) (err error, ok bool) {
	posix := class == fileRenameInformationEx || class == windows.FileDispositionInformationEx
	if posix && noPosix {
		return windows.STATUS_NOT_SUPPORTED, false
	}
	err = windows.NtSetInformationFile(h, &windows.IO_STATUS_BLOCK{}, (*byte)(info), uint32(size), class)
	switch err {
	case windows.STATUS_INVALID_INFO_CLASS, windows.STATUS_INVALID_PARAMETER, windows.STATUS_NOT_SUPPORTED:
		return err, false
	}
	return err, true
}

// fileRenameInformationEx is the class whose flags allow POSIX semantics; x/sys has the plain one.
const fileRenameInformationEx = 65

// renameInfo is FILE_RENAME_INFORMATION. The plain class takes the first byte of flags as its
// ReplaceIfExists, which is what FILE_RENAME_REPLACE_IF_EXISTS sets.
type renameInfo struct {
	flags  uint32
	folder windows.Handle
	length uint32 // of name, in bytes
	name   [windows.MAX_PATH]uint16
}

// rename gives the open entry h the name to in the directory td.
func rename(h windows.Handle, td dirHandle, to string, class, flags uint32) (err error, ok bool) {
	name, err := windows.UTF16FromString(to)
	if err != nil {
		return err, true
	}
	info := renameInfo{flags: flags, folder: td, length: uint32(2 * (len(name) - 1))}
	if copy(info.name[:], name) < len(name) {
		return syscall.ENAMETOOLONG, true
	}
	err, ok = setInfo(h, class, unsafe.Pointer(&info), unsafe.Sizeof(info))
	if err == nil {
		if held := heldName(h); held != to && strings.EqualFold(held, to) {
			// For some seconds after a name went, NTFS gives a file that takes it the old name's case
			// (TunnelCacheEntry in
			// https://learn.microsoft.com/openspecs/windows_protocols/ms-fsa/87f86c9b-6c2a-4803-84b7-131a74a434fa),
			// once. The next scan would take that for another file, and undo a change of case elsewhere.
			_, _ = setInfo(h, class, unsafe.Pointer(&info), unsafe.Sizeof(info))
		}
	}
	return err, ok
}

// renameAt renames from to to in d and replaces what is there, also a file that another program has
// open if that program shares deletes, and a read-only one.
func renameAt(d dirHandle, from, to string) error {
	h, err := ntOpen(d, from, windows.DELETE, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT, nil)
	if err != nil {
		return ntError(err)
	}
	defer windows.CloseHandle(h)
	replace := func() error {
		err, ok := rename(h, d, to, fileRenameInformationEx,
			windows.FILE_RENAME_REPLACE_IF_EXISTS|windows.FILE_RENAME_POSIX_SEMANTICS|windows.FILE_RENAME_IGNORE_READONLY_ATTRIBUTE)
		if !ok {
			if err = clearReadOnly(d, to); err == nil {
				err, _ = rename(h, d, to, windows.FileRenameInformation, windows.FILE_RENAME_REPLACE_IF_EXISTS)
			}
		}
		return ntError(err)
	}
	err = replace()
	if err == syscall.EACCES && (folderLink(d, from) || folderLink(d, to)) {
		// Windows replaces no folder and nothing by a folder, and a symlink to one counts as one.
		if err = removeAt(d, to, false); err == nil || err == syscall.ENOENT {
			err = replace()
		}
	}
	return deniedOrHeld(err, d, to, windows.DELETE)
}

// folderLink reports whether name in d is a symlink made for a folder.
func folderLink(d dirHandle, name string) bool {
	h, err := ntOpen(d, name, windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT, nil)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	info, st, err := handleInfo(h)
	return err == nil && st.Kind == kindSymlink && info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
}

// renameNoReplace moves an entry and never replaces one: EEXIST, and EXDEV to another volume.
func renameNoReplace(fd dirHandle, from string, td dirHandle, to string) error {
	h, err := ntOpen(fd, from, windows.DELETE, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT, nil)
	if err != nil {
		return ntError(err)
	}
	defer windows.CloseHandle(h)
	err, _ = rename(h, td, to, windows.FileRenameInformation, 0)
	return deniedOrHeld(ntError(err), td, "", windows.FILE_WRITE_DATA|windows.FILE_APPEND_DATA) // to add a file or a folder
}

// swapAt: Windows has no such call (localFS.swaps).
func swapAt(dirHandle, string, string) error { return syscall.ENOTSUP }

// renameFresh is renameNoReplace: every file system of a PC has such a rename.
func renameFresh(fd dirHandle, from string, td dirHandle, to string) error {
	return renameNoReplace(fd, from, td, to)
}

// removeAt removes the file or symlink name in d, or with dir the empty directory. With POSIX
// semantics the name is free at once, though other programs still have the file open.
func removeAt(d dirHandle, name string, dir bool) error {
	h, err := ntOpen(d, name, windows.DELETE, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT, nil)
	if err != nil {
		return ntError(err)
	}
	defer windows.CloseHandle(h)
	st, err := statHandle(h)
	switch {
	case err != nil:
		return err
	case dir && st.Kind != kindDir:
		return syscall.ENOTDIR
	case !dir && st.Kind == kindDir:
		return syscall.EISDIR
	}
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	err, ok := setInfo(h, windows.FileDispositionInformationEx, unsafe.Pointer(&flags), unsafe.Sizeof(flags))
	if !ok {
		if err = clearReadOnly(d, name); err == nil {
			yes := byte(1)
			err, _ = setInfo(h, windows.FileDispositionInformation, unsafe.Pointer(&yes), unsafe.Sizeof(yes))
		}
	}
	return ntError(err)
}

// clearReadOnly takes the read-only attribute off the file name in d, if one is there: the plain
// calls neither replace nor delete such a file, and git makes its objects read-only.
func clearReadOnly(d dirHandle, name string) error {
	h, err := ntOpen(d, name, windows.FILE_WRITE_ATTRIBUTES, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT, nil)
	if err != nil {
		if err = ntError(err); err == syscall.ENOENT {
			return nil
		}
		return err
	}
	defer windows.CloseHandle(h)
	info, _, err := handleInfo(h)
	if err != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_READONLY == 0 {
		return err
	}
	basic := struct { // FILE_BASIC_INFO; a time of 0 stays as it is
		times      [4]int64
		attributes uint32
	}{attributes: info.FileAttributes&^windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_NORMAL}
	return windows.SetFileInformationByHandle(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic)))
}

// flushDir forces the entries of d to disk, as far as Windows does it for a folder (D-421): the page
// of FlushFileBuffers speaks of files only, so a folder that refuses counts as flushed.
func flushDir(d dirHandle) error {
	h, err := ntOpen(d, "", windows.FILE_GENERIC_WRITE, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE, nil)
	if err == nil {
		err = windows.FlushFileBuffers(h)
		windows.CloseHandle(h)
	}
	err = ntError(err)
	for _, refused := range []error{os.ErrPermission, errors.ErrUnsupported, windows.ERROR_INVALID_FUNCTION,
		windows.ERROR_INVALID_PARAMETER, errInUse} {
		if errors.Is(err, refused) {
			return nil
		}
	}
	return err
}

// openRWAt opens the ordinary file name in d to read and write it in place; a symlink and a file with
// other hard links are refused.
func openRWAt(d dirHandle, name, rel string) (*os.File, error) {
	f, info, _, err := openData(d, name, rel, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE)
	if err != nil {
		return nil, err
	}
	if info.NumberOfLinks != 1 {
		f.Close()
		return nil, &unsafePathError{path: rel}
	}
	return f, nil
}

// tempAccess is how a temp file is opened. With delete access held until the rename is over, no other program (a virus scanner,
// the search index) can open the new file in a way that would keep it from being renamed.
const tempAccess = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.DELETE

// openPart opens the temp file tmp that a cut download left in d (state.md §5.5). nil: there is none that serves. A virus scanner or
// the search index can have it open right after it was closed: then it stays with all that came (errInUse), and the next try goes on in it.
func openPart(d dirHandle, tmp string) (f *os.File, err error) {
	var info windows.ByHandleFileInformation
	err = whileHeld(func() (err error) {
		f, info, _, err = openData(d, tmp, tmp, tempAccess)
		return err
	})
	switch {
	case errors.Is(err, errInUse):
		return nil, err
	case err == nil && info.NumberOfLinks == 1:
		return f, nil
	case err == nil:
		f.Close()
	}
	_ = removeAt(d, tmp, false)
	return nil, nil
}

// writeTemp is writeFile with the name of the temp file, tmp. A part (isPart) that is there already is written on. stays says
// after an error whether the temp file is left for the next try. The disk has no executable bit (D-425).
func (l *localFS) writeTemp(rel, tmp string, _ bool, mtimeMs int64, write func(f *os.File) error, check func(cur localStat) error, stays func(error) bool) (localStat, error) {
	if err := l.valid(rel); err != nil || rel == "" {
		return localStat{}, &unsafePathError{path: rel}
	}
	if err := l.free(rel, false); err != nil {
		return localStat{}, err
	}
	pfd, err := l.openDir(parentOf(rel), true)
	if err != nil {
		return localStat{}, err
	}
	defer closeDir(pfd)
	var f *os.File
	if isPart(tmp) {
		if f, err = openPart(pfd, tmp); err != nil {
			return localStat{}, err
		}
	}
	if f == nil {
		h, err := ntOpen(pfd, tmp, tempAccess, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT, nil)
		if err != nil {
			return localStat{}, &os.PathError{Op: "create", Path: rel, Err: ntError(err)}
		}
		f = os.NewFile(uintptr(h), tmp)
	}
	defer f.Close()
	h := windows.Handle(f.Fd())
	cleanup := func(err error) {
		if !stays(err) {
			_ = removeAt(pfd, tmp, false)
			return
		}
		now := windows.NsecToFiletime(time.Now().UnixNano())
		_ = windows.SetFileTime(h, nil, nil, &now) // it can have the file's own time by now: downloadPartKeepS begins here
	}
	if err = write(f); err == nil {
		err = f.Sync()
	}
	var st localStat
	if err == nil {
		at := time.Now()
		if mtimeMs > 0 {
			at = time.UnixMilli(mtimeMs)
		}
		mtime := windows.NsecToFiletime(at.UnixNano())
		_ = windows.SetFileTime(h, nil, nil, &mtime)
		// The stat of what is written here: what another program changes from now on is the next scan's
		// (a virus scanner may hold up the close for a while). Nothing else done with a handle moves a
		// time that was set with it
		// (https://learn.microsoft.com/openspecs/windows_protocols/ms-fsa/75cdaba1-4401-4c53-b09c-69ba6cd50ce6).
		st, err = statHandle(h)
	}
	if err != nil {
		err = winError(err)
		cleanup(err)
		return localStat{}, err
	}
	if _, err := l.replace(pfd, tmp, rel, check, func() { cleanup(nil) }); err != nil {
		return localStat{}, err
	}
	err = f.Close()
	if now, serr := statAt(pfd, baseOf(rel)); serr == nil && now.sameFile(st) {
		st.CtimeNs = now.CtimeNs // the rename moved it (D-712)
	}
	return st, err
}

// linkRight switches on the right to make symlinks, which an administrator has and which is off in his
// token; CreateSymbolicLink does the same. A user without it needs Developer Mode.
var linkRight = gosync.OnceFunc(func() {
	var token windows.Token
	if windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token) != nil {
		return
	}
	defer token.Close()
	name, err := windows.UTF16PtrFromString("SeCreateSymbolicLinkPrivilege")
	if err != nil {
		return
	}
	on := windows.Tokenprivileges{PrivilegeCount: 1}
	on.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
	if windows.LookupPrivilegeValue(nil, name, &on.Privileges[0].Luid) == nil {
		_ = windows.AdjustTokenPrivileges(token, false, &on, 0, nil, nil)
	}
})

// writeSymlink creates or replaces rel with a symlink to target (temp name + rename). Windows makes
// a link for a file or for a folder: target is a folder's when rel's space has a folder there.
func (l *localFS) writeSymlink(rel, target string, check func(cur localStat) error) (localStat, error) {
	if err := l.valid(rel); err != nil || rel == "" {
		return localStat{}, &unsafePathError{path: rel}
	}
	if err := l.free(rel, false); err != nil {
		return localStat{}, err
	}
	data, err := linkData(target)
	if err != nil {
		return localStat{}, &os.PathError{Op: "symlink", Path: rel, Err: err}
	}
	kind := uint32(windows.FILE_NON_DIRECTORY_FILE)
	if st, err := l.lstat(path.Join(parentOf(rel), target)); err == nil && st.Kind == kindDir && target[0] != '/' {
		kind = windows.FILE_DIRECTORY_FILE
	}
	pfd, err := l.openDir(parentOf(rel), true)
	if err != nil {
		return localStat{}, err
	}
	defer closeDir(pfd)
	linkRight()
	tmp := tempName()
	h, err := ntOpen(pfd, tmp, windows.FILE_WRITE_ATTRIBUTES|windows.DELETE, windows.FILE_CREATE, kind|windows.FILE_OPEN_REPARSE_POINT, nil)
	if err != nil {
		return localStat{}, &os.PathError{Op: "symlink", Path: rel, Err: ntError(err)}
	}
	var n uint32
	err = windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &n, nil)
	windows.CloseHandle(h)
	if err != nil {
		_ = removeAt(pfd, tmp, kind == windows.FILE_DIRECTORY_FILE) // not a link yet
		return localStat{}, &os.PathError{Op: "symlink", Path: rel, Err: winError(err)}
	}
	return l.replace(pfd, tmp, rel, check, func() { _ = removeAt(pfd, tmp, false) })
}

// chownNew: only a server's runner has an owner to set.
func (l *localFS) chownNew(dirHandle, string) error { return nil }
