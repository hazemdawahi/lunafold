package control

import (
	"errors"
	"fmt"
	"net"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// listenUnix listens on the socket at path. Who may connect is in the socket file's access list,
// which it inherits from its private folder: no mode to set.
func listenUnix(path string) (net.Listener, error) {
	if limit := windows.UNIX_PATH_MAX - 1; len(path) > limit {
		return nil, fmt.Errorf("the control socket's path is %d bytes long and Windows takes at most %d: %s", len(path), limit, path)
	}
	return net.Listen("unix", path)
}

// sioAFUnixGetPeerPID is SIO_AF_UNIX_GETPEERPID (afunix.h): the pid at the other end of a connection.
// It has no page at Microsoft. The length it gives back is 0 although the pid is there
// (https://github.com/microsoft/WSL/issues/4676).
const sioAFUnixGetPeerPID = 0x58000100

// peerCred reads the peer's pid and gives the peer this user's uid once its process is known to run
// as this user (D-427). Windows has no uids: os.Getuid is -1.
func peerCred(fd int) (peer, error) {
	var pid, n uint32
	if err := windows.WSAIoctl(windows.Handle(fd), sioAFUnixGetPeerPID, nil, 0, (*byte)(unsafe.Pointer(&pid)), uint32(unsafe.Sizeof(pid)), &n, nil, 0); err != nil {
		return peer{}, err
	}
	if err := checkOwnProcess(pid); err != nil {
		return peer{}, err
	}
	return peer{uid: os.Getuid(), pid: int(pid)}, nil
}

var errOtherUser = errors.New("the process runs as another user")

// checkOwnProcess fails unless pid runs as this user.
func checkOwnProcess(pid uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	self := windows.GetCurrentProcessToken()
	var token windows.Token
	err = windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) && !self.IsElevated() {
		// The user's own process, run as administrator: a program without those rights may open it, as both
		// are the same account's, and may still not read its token. Another account can make a process of
		// its own look the same, so this is no proof. What keeps other accounts out is the access list of
		// the socket's folder, which none of them can connect past.
		// https://learn.microsoft.com/en-us/windows/win32/api/processthreadsapi/nf-processthreadsapi-openprocesstoken#remarks
		return nil
	}
	if err != nil {
		return err
	}
	defer token.Close()
	theirs, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	mine, err := self.GetTokenUser()
	if err != nil {
		return err
	}
	if !theirs.User.Sid.Equals(mine.User.Sid) {
		return errOtherUser
	}
	return nil
}

func parentPID(pid int) (int, error) { return proc.Parent(pid) }
