package control

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// config.md §3 (D-427): the socket opens for this user and the system only, by the list it inherits.
func TestSocketInheritsTheAccessList(t *testing.T) {
	e := start(t, false)
	name, err := windows.UTF16PtrFromString(e.sock)
	if err != nil {
		t.Fatal(err)
	}
	// The socket is a reparse point, which only an open of the point itself reaches.
	h, err := windows.CreateFile(name, windows.READ_CONTROL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if list := sd.String(); strings.Count(list, "(") != 2 || strings.Count(list, "(A;ID;FA;;;") != 2 {
		t.Fatalf("the socket's access list is %s", list)
	}
}

func TestStaleSocketIsReplaced(t *testing.T) {
	sock := filepath.Join(shortDir(t), "run", "daemon.sock")
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	l.(*peerListener).Listener.(*net.UnixListener).SetUnlinkOnClose(false) // as when the daemon is killed
	_ = l.Close()
	if _, err := os.Lstat(sock); err != nil {
		t.Fatal(err)
	}
	if l, err = Listen(sock); err != nil {
		t.Fatalf("the socket of a dead daemon was not replaced: %v", err)
	}
	_ = l.Close()
}

func TestSocketPathLimit(t *testing.T) {
	sock := filepath.Join(shortDir(t), strings.Repeat("r", 100), "daemon.sock")
	if l, err := Listen(sock); err == nil || !strings.Contains(err.Error(), "at most 107") {
		if err == nil {
			_ = l.Close()
		}
		t.Fatalf("a path of %d bytes: %v", len(sock), err)
	}
}

// Only this user's processes pass. The System process runs as another one; a pid that nobody has
// belongs to a peer that is gone.
func TestCheckOwnProcess(t *testing.T) {
	if err := checkOwnProcess(uint32(os.Getpid())); err != nil {
		t.Fatalf("this process: %v", err)
	}
	for name, pid := range map[string]uint32{"System": 4, "nobody's": 0xfffffff0} {
		if err := checkOwnProcess(pid); err == nil {
			t.Fatalf("%s pid %d passed", name, pid)
		}
	}
}
