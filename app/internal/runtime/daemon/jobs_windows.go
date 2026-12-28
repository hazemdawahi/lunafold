package daemon

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// apart gives a console without a window. The keeper that comes of it leaves the daemon's job object itself (jobs.md §4).
func apart() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// talks is lunafold.exe beside a lunafoldw.exe: that one has no console, and through a console a command hears of a Stop.
func talks(program string) string {
	if dir, name := filepath.Split(program); strings.EqualFold(name, "lunafoldw.exe") {
		return dir + "lunafold.exe"
	}
	return program
}

// lifeID is the same for as long as a start may wait: until the next sign-in (jobs.md §13.3). When Windows does not say which
// one this is, it is another one each time: no command begins in a sign-in of which nobody knows that it is the same.
func lifeID() string {
	if id := node.BootID(contract.DeviceLaptop); id != "" { // a test's
		return id
	}
	id, err := signIn()
	if err != nil {
		id = rand.Text()
	}
	return contract.SHA256Hex([]byte(id))[:32]
}

var (
	secur32                    = windows.NewLazySystemDLL("secur32.dll")
	procLsaGetLogonSessionData = secur32.NewProc("LsaGetLogonSessionData")
	procLsaFreeReturnBuffer    = secur32.NewProc("LsaFreeReturnBuffer")
)

// signIn is the number of this sign-in with its time: the number alone can come again after a restart.
// https://learn.microsoft.com/en-us/windows/win32/api/securitybaseapi/nf-securitybaseapi-allocatelocallyuniqueid
func signIn() (string, error) {
	var token struct { // TOKEN_STATISTICS
		tokenID, authenticationID windows.LUID
		_                         int64
		_                         [6]uint32
		_                         windows.LUID
	}
	if err := aboutMe(windows.TokenStatistics, unsafe.Pointer(&token), unsafe.Sizeof(token)); err != nil {
		return "", err
	}
	if err := cmp.Or(procLsaGetLogonSessionData.Find(), procLsaFreeReturnBuffer.Find()); err != nil {
		return "", err
	}
	var session *struct { // SECURITY_LOGON_SESSION_DATA, its beginning
		_         uint32
		_         windows.LUID
		_         [3]windows.NTUnicodeString
		_, _      uint32
		_         *windows.SID
		logonTime int64
	}
	status, _, _ := procLsaGetLogonSessionData.Call(uintptr(unsafe.Pointer(&token.authenticationID)), uintptr(unsafe.Pointer(&session)))
	if status != 0 {
		return "", windows.NTStatus(status)
	}
	if session == nil {
		return "", errors.New("Windows knows no such sign-in")
	}
	at := session.logonTime
	_, _, _ = procLsaFreeReturnBuffer.Call(uintptr(unsafe.Pointer(session)))
	return fmt.Sprintf("%x:%x %d", token.authenticationID.HighPart, token.authenticationID.LowPart, at), nil
}

// fullRights reports whether this program has an administrator's rights where the same person's programs normally have fewer
// (TokenElevationTypeFull). An ordinary user, the built-in administrator and a PC without UAC have one kind only.
func fullRights() (bool, error) {
	kind, err := elevationType()
	return kind == elevationFull, err
}

const elevationFull = 2 // of TOKEN_ELEVATION_TYPE; 1 is the default, 3 is limited

func elevationType() (kind uint32, err error) {
	err = aboutMe(windows.TokenElevationType, unsafe.Pointer(&kind), unsafe.Sizeof(kind))
	return kind, err
}

// aboutMe asks for something of this process's token.
func aboutMe(what uint32, into unsafe.Pointer, size uintptr) error {
	var got uint32
	return windows.GetTokenInformation(windows.GetCurrentProcessToken(), what, (*byte)(into), uint32(size), &got)
}
