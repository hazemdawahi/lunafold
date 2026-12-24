package daemon

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// spaceRefusal is why the linked folder at path is not synced on this computer, "" when it is
// (D-426). A folder that cannot be opened is the syncer's to report, unless its drive is a network's.
func spaceRefusal(path string) string { return windowsRefusal(lookAtFolder(path)) }

// lookAtFolder asks Windows about the folder at path.
func lookAtFolder(path string) windowsFolder {
	f := windowsFolder{path: path, real: filepath.Clean(path), remote: strings.HasPrefix(path, `\\`)}
	if drive, err := windows.UTF16PtrFromString(filepath.VolumeName(path) + `\`); err == nil && windows.GetDriveType(drive) == windows.DRIVE_REMOTE {
		f.remote = true
	}
	if p, err := windows.KnownFolderPath(windows.FOLDERID_Profile, windows.KF_FLAG_DEFAULT); err == nil {
		f.profile = p
		_ = openedFolder(p, func(h windows.Handle) { f.profile = finalPath(h, p) })
	}
	_ = openedFolder(path, func(h windows.Handle) {
		f.real = finalPath(h, f.real)
		f.remote = f.remote || strings.HasPrefix(f.real, `\\`)
		var system [windows.MAX_PATH + 1]uint16
		if windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &system[0], uint32(len(system))) == nil {
			f.system = windows.UTF16ToString(system[:])
		}
	})
	if !f.remote {
		f.cloud = cloudProgram(f.real)
	}
	return f
}

// openedFolder runs do with the folder at path open for its attributes, through links.
func openedFolder(path string, do func(windows.Handle)) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	do(h)
	return nil
}

// finalPath is where an open folder really is, or the path given when Windows does not say: a mapped
// drive is its share, a drive made with subst its folder.
func finalPath(h windows.Handle, path string) string {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil || int(n) >= len(buf) {
		return path
	}
	p := strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`)
	if share, ok := strings.CutPrefix(p, `UNC\`); ok {
		return `\\` + share
	}
	return p
}

var cfGetSyncRootInfoByPath = windows.NewLazySystemDLL("cldapi.dll").NewProc("CfGetSyncRootInfoByPath")

// cloudProgram names the program whose cloud sync folder the path p is or is in, "" for none
// (https://learn.microsoft.com/windows/win32/api/cfapi/nf-cfapi-cfgetsyncrootinfobypath).
func cloudProgram(p string) string {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil || cfGetSyncRootInfoByPath.Find() != nil {
		return ""
	}
	var info struct { // CF_SYNC_ROOT_PROVIDER_INFO
		status        uint32
		name, version [256]uint16
	}
	const providerInfo = 2 // CF_SYNC_ROOT_INFO_PROVIDER
	failed, _, _ := cfGetSyncRootInfoByPath.Call(uintptr(unsafe.Pointer(name)), providerInfo,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 0)
	if failed != 0 { // an HRESULT
		switch code := syscall.Errno(failed & 0xffff); code {
		case windows.ERROR_CLOUD_FILE_NOT_UNDER_SYNC_ROOT, windows.ERROR_NOT_A_CLOUD_FILE,
			windows.ERROR_INVALID_FUNCTION,                             // no program has such a folder on this disk
			windows.ERROR_FILE_NOT_FOUND, windows.ERROR_PATH_NOT_FOUND: // there is no folder: the syncer says so
		default:
			// Some other reason than that p is in no such folder. A file that its program took off the
			// disk is kept all the same (D-422).
			slog.Warn("Windows does not say whether a linked folder belongs to a cloud sync program", "status", fmt.Sprintf("%#x", uint32(failed)))
		}
		return ""
	}
	if program := windows.UTF16ToString(info.name[:]); program != "" {
		return program
	}
	return "a cloud sync program"
}

// guardedFolders are what controlled folder access guards unless its owner adds more
// (https://learn.microsoft.com/defender-endpoint/controlled-folder-access-overview).
func guardedFolders() []string {
	var out []string
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Documents, windows.FOLDERID_Favorites, windows.FOLDERID_Music,
		windows.FOLDERID_Pictures, windows.FOLDERID_Videos, windows.FOLDERID_PublicDocuments, windows.FOLDERID_PublicMusic,
		windows.FOLDERID_PublicPictures, windows.FOLDERID_PublicVideos} {
		if p, err := windows.KnownFolderPath(id, windows.KF_FLAG_DEFAULT); err == nil {
			_ = openedFolder(p, func(h windows.Handle) { p = finalPath(h, p) })
			out = append(out, p)
		}
	}
	return out
}

// longPaths reports whether this PC lets programs open paths of more than MAX_PATH characters
// (https://learn.microsoft.com/windows/win32/fileio/maximum-file-path-limitation).
func longPaths() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\FileSystem`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	on, _, err := k.GetIntegerValue("LongPathsEnabled")
	return err == nil && on == 1
}

// spaceWarnings are what doctor warns about the folder of s when it is synced (D-426).
func spaceWarnings(s contract.LocalSpace, longest func(spaceID string) string) []SpaceWarning {
	f := lookAtFolder(s.Path)
	if windowsRefusal(f) != "" {
		return nil
	}
	long := ""
	if longest != nil && !longPaths() {
		long = longest(s.SpaceID)
	}
	return windowsWarnings(f, guardedFolders(), long)
}
