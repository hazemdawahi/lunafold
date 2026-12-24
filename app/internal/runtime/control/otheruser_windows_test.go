package control

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var advapi32 = windows.NewLazySystemDLL("advapi32.dll")

// How TestStrangerProgram ends.
const (
	strangerServed  = 20 // the daemon answered its hook
	strangerKeptOut = 21 // Windows did not let it connect
	strangerRefused = 22 // it connected, and the daemon hung up
)

// TestStrangerProgram is no test: it is a program of another account that calls the socket in its first argument as a
// hook does. "open" as the second has it first let everybody look at its process, but not at its token.
func TestStrangerProgram(t *testing.T) {
	if flag.NArg() != 2 {
		t.Skip("only as a program")
	}
	if flag.Arg(1) == "open" {
		sd, err := windows.SecurityDescriptorFromString("D:(A;;GA;;;WD)")
		if err != nil {
			t.Fatal(err)
		}
		dacl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.SetSecurityInfo(windows.CurrentProcess(), windows.SE_KERNEL_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
			t.Fatal(err)
		}
	}
	c, err := net.Dial("unix", flag.Arg(0))
	if errors.Is(err, windows.WSAEACCES) {
		os.Exit(strangerKeptOut)
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if _, err := NewClient(flag.Arg(0)).Hook(context.Background(), "SessionStart", []byte(`{}`)); err != nil {
		os.Exit(strangerRefused)
	}
	os.Exit(strangerServed)
}

// asStranger runs TestStrangerProgram as the other account of this machine and returns its exit status.
func asStranger(t *testing.T, sock, how string) uint32 {
	t.Helper()
	user, password := os.Getenv("LUNAFOLD_TEST_OTHER_USER"), os.Getenv("LUNAFOLD_TEST_OTHER_PASSWORD")
	if user == "" {
		t.Skip("no second account on this machine (tools/windows/tests.ps1 makes one)")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	text := func(s string) uintptr { return uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(s))) }
	line := windows.ComposeCommandLine([]string{exe, "-test.run=^TestStrangerProgram$", sock, how})
	si := windows.StartupInfo{}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if ok, _, err := advapi32.NewProc("CreateProcessWithLogonW").Call(text(user), text("."), text(password), 0, text(exe), text(line),
		windows.CREATE_NO_WINDOW, 0, text(os.Getenv("SystemRoot")), uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi))); ok == 0 {
		t.Fatalf("starting a program as the second account: %v", err)
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)
	if ev, err := windows.WaitForSingleObject(pi.Process, 60_000); err != nil || ev != windows.WAIT_OBJECT_0 {
		_ = windows.TerminateProcess(pi.Process, 1)
		t.Fatalf("the program of the second account did not end: %v", err)
	}
	var status uint32
	if err := windows.GetExitCodeProcess(pi.Process, &status); err != nil {
		t.Fatal(err)
	}
	return status
}

// Another account on the PC cannot reach the daemon: the access list of the socket's folder keeps it out, also when its
// process lets everybody look at it, which is what the daemon's look at the process would let pass (D-427).
func TestAnotherAccountIsKeptOut(t *testing.T) {
	e := start(t, false)
	for _, how := range []string{"closed", "open"} {
		if status := asStranger(t, e.sock, how); status != strangerKeptOut {
			t.Errorf("a program of another account, %s: exit status %d, want %d (Windows refuses the connection)", how, status, strangerKeptOut)
		}
	}
	e.b.mu.Lock()
	defer e.b.mu.Unlock()
	if e.b.hookEvent != "" {
		t.Fatal("a hook of another account was served")
	}
}

// The look at the process, the second lock, for itself: a socket in a folder that everybody may open still serves this
// user only.
func TestAnotherAccountIsRefusedByItsProcess(t *testing.T) {
	dir := filepath.Join(shortDir(t), "open")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "daemon.sock")
	inner, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{}, 8)
	l := &peerListener{Listener: inner, uid: os.Getuid()}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			served <- struct{}{}
			_ = c.Close()
		}
	}()
	if status := asStranger(t, sock, "closed"); status != strangerRefused || len(served) != 0 {
		t.Errorf("a program of another account: exit status %d, want %d; passed %d times", status, strangerRefused, len(served))
	}
	// No proof, as D-427 says: this one looks like the user's own program that runs as administrator.
	asStranger(t, sock, "open")
	t.Logf("a process of another account that everybody may look at passed the look %d times", len(served))
}

const plainDaemonEnv = "CONTROL_TEST_PLAIN_DAEMON"

// TestPlainDaemonProgram is no test: it is the daemon of an administrator who did not start it as one.
func TestPlainDaemonProgram(t *testing.T) {
	if os.Getenv(plainDaemonEnv) == "" {
		t.Skip("only as a program")
	}
	e := start(t, false)
	fmt.Println(windows.GetCurrentProcessToken().IsElevated())
	fmt.Println(e.sock)
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// A hook in a terminal that runs as administrator reaches the daemon, which runs without those rights, as every daemon
// does (D-427).
func TestHookOfAnElevatedProgram(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("this user has no administrator's rights that a program could run with")
	}
	token := plainToken(t)
	defer token.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestPlainDaemonProgram$")
	cmd.Env = append(os.Environ(), plainDaemonEnv+"=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(token)}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		end := time.AfterFunc(10*time.Second, func() { _ = cmd.Process.Kill() })
		_ = cmd.Wait()
		end.Stop()
	})
	r := bufio.NewReader(out)
	elevated, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("the daemon said %q: %v", elevated, err)
	}
	if strings.TrimSpace(elevated) != "false" {
		t.Skipf("Windows gives a program no lower rights here: elevated %s", elevated)
	}
	sock, err := r.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	reply, err := NewClient(strings.TrimSpace(sock)).Hook(context.Background(), "SessionStart", []byte(`{}`))
	if err != nil || reply.ExitCode != 2 {
		t.Fatalf("the hook of an elevated program: %+v %v", reply, err)
	}
}

// plainToken is this process's token as UAC filters it: the same user, without the administrator's rights.
func plainToken(t *testing.T) (plain windows.Token) {
	t.Helper()
	var own windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &own); err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	const luaToken = 0x4
	if ok, _, err := advapi32.NewProc("CreateRestrictedToken").Call(uintptr(own), luaToken, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&plain))); ok == 0 {
		t.Fatalf("CreateRestrictedToken: %v", err)
	}
	medium, err := windows.CreateWellKnownSid(windows.WinMediumLabelSid)
	if err != nil {
		t.Fatal(err)
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: medium, Attributes: windows.SE_GROUP_INTEGRITY}}
	if err := windows.SetTokenInformation(plain, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size()); err != nil {
		t.Fatalf("the integrity level: %v", err)
	}
	me, err := own.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// What the new process makes belongs to its user, not to the administrators, as with UAC.
	sd, err := windows.SecurityDescriptorFromString("D:(A;;GA;;;SY)(A;;GA;;;" + me.User.Sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetTokenInformation(plain, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&dacl)), uint32(unsafe.Sizeof(dacl))); err != nil {
		t.Fatalf("the default access list: %v", err)
	}
	return plain
}
