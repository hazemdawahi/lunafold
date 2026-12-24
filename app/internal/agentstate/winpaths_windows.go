package agentstate

import (
	"strings"

	"golang.org/x/sys/windows"
)

// canonicalPath is path with the disk's own letters and long names, links followed; as given when it is not there or is
// on no drive.
func canonicalPath(path string) string {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return path
	}
	defer windows.CloseHandle(h)
	p, err := windowsName(func(buf *uint16, n uint32) (uint32, error) {
		return windows.GetFinalPathNameByHandle(h, buf, n, 0)
	})
	if err != nil {
		return path
	}
	if p, ok := cleanWindows(p); ok {
		return p
	}
	return path
}

// otherSpellings is where path really is, and its long and its short name. For a folder that is not there yet, the names
// of the nearest one above it that is.
func otherSpellings(path string) []string {
	path, ok := cleanWindows(path)
	if !ok {
		return nil
	}
	for dir, rest := path, ""; len(dir) > len(`C:\`); {
		name, err := windows.UTF16PtrFromString(dir)
		if err != nil {
			return nil
		}
		long, err := windowsName(func(buf *uint16, n uint32) (uint32, error) { return windows.GetLongPathName(name, buf, n) })
		if err == nil {
			out := []string{long + rest, canonicalPath(dir) + rest}
			short, err := windowsName(func(buf *uint16, n uint32) (uint32, error) { return windows.GetShortPathName(name, buf, n) })
			if err == nil {
				out = append(out, short+rest)
			}
			return out
		}
		i := strings.LastIndexByte(dir, '\\')
		dir, rest = dir[:i], dir[i:]+rest
	}
	return nil
}

// windowsName calls a function that writes a path into a buffer, and once more when it asks for a longer one.
func windowsName(get func(buf *uint16, n uint32) (uint32, error)) (string, error) {
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := get(&buf[0], uint32(len(buf)))
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			return windows.UTF16ToString(buf[:n]), nil
		}
		buf = make([]uint16, n+1)
	}
}
