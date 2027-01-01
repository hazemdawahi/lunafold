package sync

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What Windows answers while another program holds an entry (D-424, D-432), on a real disk. Each test logs
// the exact NT status.

// TestWindowsHelper is another program, when a test starts this one again (helper).
func TestWindowsHelper(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_HELPER") == "" {
		t.Skip("another test starts it")
	}
	if dir := os.Getenv("LUNAFOLD_TEST_LINKS"); dir != "" {
		fmt.Println(tryLinks(dir))
	}
	if dir := os.Getenv("LUNAFOLD_TEST_LOCK"); dir != "" {
		d, err := openDirPath(dir)
		if err == nil {
			_, err = makeLock(d, "main.lock")
		}
		fmt.Println("lock:", err)
	}
	fmt.Println("ready")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// helper starts the program exe, a copy of this one, in the folder dir and returns what it printed once it
// is ready. stop ends it.
func helper(t *testing.T, exe, dir string, set func(*exec.Cmd)) (printed []string, stop func()) {
	t.Helper()
	cmd := exec.Command(exe, "-test.run=^TestWindowsHelper$", "-test.v")
	cmd.Dir, cmd.Env = dir, append(os.Environ(), "LUNAFOLD_TEST_HELPER=1")
	if set != nil {
		set(cmd)
	}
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
	stopped := false
	stop = func() {
		if !stopped {
			stopped = true
			in.Close()
			_, _ = io.Copy(io.Discard, out)
			_ = cmd.Wait()
		}
	}
	t.Cleanup(stop)
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		if lines.Text() == "ready" {
			return printed, stop
		}
		printed = append(printed, lines.Text())
	}
	t.Fatalf("the other program ended: %q", printed)
	return nil, nil
}

// ownProgram is this test program.
func ownProgram(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// statusOf is err as Windows' own status.
func statusOf(err error) string {
	var status windows.NTStatus
	switch {
	case err == nil:
		return "done"
	case errors.As(err, &status):
		return fmt.Sprintf("0x%08X in use=%v", uint32(status), errors.Is(err, errInUse))
	}
	return err.Error()
}

// holders are the ways a program holds a file. Each returns how it lets go.
var holders = []struct {
	name string
	// blocks: the operations it certainly keeps from working, by the pages of CreateFile and DeleteFile.
	blocks []string
	hold   func(t *testing.T, p string) (letGo func())
}{
	{"open, all shared", nil, func(t *testing.T, p string) func() {
		return closer(holdOpen(t, p, windows.GENERIC_READ, shareAll))
	}},
	{"open without sharing deletes", []string{"replace", "delete", "rename"}, func(t *testing.T, p string) func() {
		return closer(holdOpen(t, p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE))
	}},
	{"open without sharing anything", []string{"replace", "delete", "rename", "read"}, func(t *testing.T, p string) func() {
		return closer(holdOpen(t, p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0))
	}},
	{"a running program", []string{"replace", "delete"}, func(t *testing.T, p string) func() {
		_, stop := helper(t, p, filepath.Dir(ownProgram(t)), nil)
		return stop
	}},
	{"mapped, the file closed", nil, func(t *testing.T, p string) func() { // as git has a pack
		return mapFile(t, p, true)
	}},
	{"mapped, the file open", nil, func(t *testing.T, p string) func() {
		return mapFile(t, p, false)
	}},
}

func closer(f *os.File) func() { return func() { f.Close() } }

// mapFile maps the file p to read it.
func mapFile(t *testing.T, p string, closeFile bool) (letGo func()) {
	t.Helper()
	f := holdOpen(t, p, windows.GENERIC_READ, shareAll)
	m, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READONLY, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	view, err := windows.MapViewOfFile(m, windows.FILE_MAP_READ, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	windows.CloseHandle(m)
	if closeFile {
		f.Close()
	}
	open := true
	letGo = func() {
		if open {
			open = false
			_ = windows.UnmapViewOfFile(view)
			f.Close()
		}
	}
	t.Cleanup(letGo)
	return letGo
}

func TestWindowsHeldFiles(t *testing.T) {
	program, err := os.ReadFile(ownProgram(t))
	if err != nil {
		t.Fatal(err)
	}
	ops := []struct {
		name string
		do   func(fs *localFS) error
	}{
		{"replace", func(fs *localFS) error {
			_, err := fs.writeFile("f.exe", false, 0, writeString("new"), func(localStat) error { return nil })
			return err
		}},
		{"delete", func(fs *localFS) error { return fs.remove("f.exe", false) }},
		{"rename", func(fs *localFS) error { return fs.rename("f.exe", "g.exe") }},
		{"read", func(fs *localFS) error {
			f, _, err := fs.openFile("f.exe")
			if err == nil {
				f.Close()
			}
			return err
		}},
	}
	for _, plain := range []bool{false, true} {
		for _, h := range holders {
			for _, op := range ops {
				t.Run(fmt.Sprintf("%s/%s/plain=%v", h.name, op.name, plain), func(t *testing.T) {
					noPosix = plain
					t.Cleanup(func() { noPosix = false })
					fs, _ := openTestRoot(t)
					p := filepath.Join(fs.root, "f.exe")
					if err := os.WriteFile(p, program, 0o755); err != nil {
						t.Fatal(err)
					}
					before, err := fs.lstat("f.exe")
					if err != nil {
						t.Fatal(err)
					}
					letGo := h.hold(t, p)
					err = op.do(fs)
					t.Logf("STATUS %s, %s, plain=%v: %s", h.name, op.name, plain, statusOf(err))
					if err != nil && !errors.Is(err, errInUse) {
						t.Errorf("not in use: %v", err)
					}
					if err == nil {
						if slices.Contains(h.blocks, op.name) {
							t.Error("it went through")
						}
						letGo()
						return
					}
					if now, serr := fs.lstat("f.exe"); serr != nil || !now.sameFile(before) || len(listNames(t, fs.root)) != 1 {
						t.Errorf("after it failed: %+v %v, before %+v; names %q", now, serr, before, listNames(t, fs.root))
					}
					letGo()
					// A program that ended lets go of its file a moment later.
					for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
						if err = op.do(fs); err == nil {
							return
						}
						if time.Now().After(end) {
							t.Fatalf("free, and still: %v", err)
						}
					}
				})
			}
		}
	}
}

// A folder that is a program's current one, and one in which a program has a file open.
func TestWindowsHeldFolders(t *testing.T) {
	for _, tc := range []struct {
		name string
		hold func(t *testing.T, dir string) func()
	}{
		{"a program's current folder", func(t *testing.T, dir string) func() {
			_, stop := helper(t, ownProgram(t), dir, nil)
			return stop
		}},
		{"a file in it is open, all shared", func(t *testing.T, dir string) func() {
			return closer(holdOpen(t, filepath.Join(dir, "in.txt"), windows.GENERIC_READ, shareAll))
		}},
		{"a file in it is open without sharing deletes", func(t *testing.T, dir string) func() {
			return closer(holdOpen(t, filepath.Join(dir, "in.txt"), windows.GENERIC_READ, windows.FILE_SHARE_READ))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs, _ := openTestRoot(t)
			if _, err := fs.writeFile("top/d/in.txt", false, 0, writeString("x"), nil); err != nil {
				t.Fatal(err)
			}
			letGo := tc.hold(t, filepath.Join(fs.root, "top", "d"))
			for _, from := range []string{"top/d", "top"} {
				err := fs.rename(from, "moved")
				t.Logf("STATUS %s, rename %s: %s", tc.name, from, statusOf(err))
				if err == nil {
					if err := fs.rename("moved", from); err != nil {
						t.Fatalf("back again: %v", err)
					}
				} else if !errors.Is(err, errInUse) {
					t.Errorf("rename %s, not in use: %v", from, err)
				}
			}
			rerr := fs.remove("top/d/in.txt", false)
			derr := fs.remove("top/d", true)
			t.Logf("STATUS %s, delete the file in it: %s; delete it: %s", tc.name, statusOf(rerr), statusOf(derr))
			if rerr != nil && !errors.Is(rerr, errInUse) || derr != nil && !errors.Is(derr, errInUse) && (rerr == nil || !errors.Is(derr, syscall.ENOTEMPTY)) {
				t.Errorf("the file %v, the folder %v", rerr, derr)
			}
			letGo()
			for _, p := range []string{"top/d/in.txt", "top/d"} {
				if err := fs.remove(p, p == "top/d"); err != nil {
					t.Fatalf("free, and still: %v", err)
				}
			}
		})
	}
}

// A missing permission is not taken for a program that holds the file (D-432).
func TestWindowsTellsDeniedFromHeld(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	protect := func(p, sddl string) {
		t.Helper()
		if err := setAccess(p, sddl); err != nil {
			t.Fatal(err)
		}
	}
	fs, _ := openTestRoot(t)
	for _, p := range []string{"d/f.txt", "shut/x.txt", "moves.txt"} {
		if _, err := fs.writeFile(p, false, 0, writeString("one"), nil); err != nil {
			t.Fatal(err)
		}
	}
	d, shut, f := filepath.Join(fs.root, "d"), filepath.Join(fs.root, "shut"), filepath.Join(fs.root, "d", "f.txt")
	t.Cleanup(func() {
		for _, p := range []string{d, shut, f} {
			protect(p, "D:P(A;;FA;;;"+sid+")")
		}
	})
	// All rights in d but to delete what is in it (FILE_DELETE_CHILD), and only to read f.txt; only to read shut.
	protect(d, "D:P(A;;0x1F01BF;;;"+sid+")(A;OICIIO;FA;;;"+sid+")")
	protect(f, "D:P(A;;FR;;;"+sid+")")
	protect(shut, "D:P(A;;FRFX;;;"+sid+")")
	_, werr := fs.writeFile("d/f.txt", false, 0, writeString("two"), nil)
	rerr := fs.remove("d/f.txt", false)
	_, nerr := fs.writeFile("shut/new.txt", false, 0, writeString("two"), nil)
	merr := fs.rename("moves.txt", "shut/moves.txt")
	for what, err := range map[string]error{"replace": werr, "delete": rerr, "write a new file": nerr, "move into": merr} {
		t.Logf("STATUS without permission, %s: %s", what, statusOf(err))
		if !errors.Is(err, syscall.EACCES) || errors.Is(err, errInUse) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if got := listNames(t, d); !slices.Equal(got, []string{"f.txt"}) || content(t, f) != "one" {
		t.Fatalf("names %q", got)
	}
}

// The whole way, on a real disk: a held file keeps its content and is written, or deleted, once it is free.
func TestWindowsWritesAHeldFileOnceItIsFree(t *testing.T) {
	for _, op := range []string{"changes", "deletes"} {
		t.Run("the Mac "+op+" it", func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"web/data.db": "one", "a.txt": "a"}))
			holder := holdOpen(t, r.d.abs("web/data.db"), windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
			base := contract.BaseVersion(r.c.mustEntry("web/data.db").Version)
			change := r.c.fileChange("web/data.db", "two", base)
			if op == "deletes" {
				change = contract.Delete("web", contract.BaseVersion(r.c.mustEntry("web").Version), true)
			}
			seq := r.c.commitAs("dev_mac", "Mac", change).Seq
			before, commits := r.c.remotePaths(""), len(r.d.st.requests())
			r.d.apply()
			r.advance(time.Minute, time.Second)
			r.d.rescan()
			r.d.mustRead("web/data.db", "one")
			want := []string{"web/data.db in_use"}
			if op == "deletes" {
				want = nil // it waits, and holds the applied position
			}
			if got := r.d.refusals(); !slices.Equal(got, want) {
				t.Fatalf("warnings %q", got)
			}
			if applied := r.d.s.AppliedSeq(testNS); (applied < seq) != (op == "deletes") {
				t.Fatalf("applied %d of %d", applied, seq)
			}
			if got := r.c.remotePaths(""); !slices.Equal(got, before) || len(r.d.st.requests()) != commits {
				t.Fatalf("remote paths %q, want %q; commits %+v", got, before, r.d.st.requests())
			}
			holder.Close()
			r.d.rescan()
			r.advance(5*time.Second, time.Second)
			if got, ok := r.d.read("web/data.db"); ok != (op == "changes") || ok && got != "two" {
				t.Fatalf("the file is %q (exists %v)", got, ok)
			}
			if got := r.d.refusals(); len(got) != 0 || r.d.s.AppliedSeq(testNS) < seq {
				t.Fatalf("warnings %q, applied %d of %d", got, r.d.s.AppliedSeq(testNS), seq)
			}
		})
	}
}

// Lunafold's lock on a git ref never stays: a program that has it open, as a virus scanner does, cannot keep it, and
// Windows removes it when the process that took it is killed. git would wait for it for good.
func TestWindowsGitLockNeverStays(t *testing.T) {
	const ref = ".git/refs/heads/main"
	fs, _ := openTestRoot(t)
	d, err := fs.openDir(parentOf(ref), true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir(d)
	unlock, err := gitLock(d, ref)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gitLock(d, ref); lockHeld(err) != ref+".lock" {
		t.Fatalf("taken twice: %v", err)
	}
	holdOpen(t, filepath.Join(fs.root, filepath.FromSlash(ref+".lock")), windows.GENERIC_READ, shareAll)
	unlock()
	if unlock, err = gitLock(d, ref); err != nil {
		t.Fatalf("while another program has the last lock open: %v", err)
	}
	unlock()

	dir, err := finalPath(d)
	if err != nil {
		t.Fatal(err)
	}
	var other *exec.Cmd
	printed, stop := helper(t, ownProgram(t), filepath.Dir(ownProgram(t)), func(cmd *exec.Cmd) {
		cmd.Env = append(cmd.Env, "LUNAFOLD_TEST_LOCK="+dir)
		other = cmd
	})
	if _, err := gitLock(d, ref); !slices.Contains(printed, "lock: <nil>") || lockHeld(err) == "" {
		t.Fatalf("the other program says %q, and the lock is free: %v", printed, err)
	}
	if err := other.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	stop()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if unlock, err = gitLock(d, ref); err == nil {
			unlock()
			return
		} else if time.Now().After(end) {
			t.Fatalf("the lock of a killed process: %v", err)
		}
	}
}

// tryLinks makes a link in dir with this layer's call, and one with CreateSymbolicLink, which knows
// Developer Mode, and says how each went.
func tryLinks(dir string) string {
	fs, err := openRoot(dir, false)
	if err != nil {
		return err.Error()
	}
	defer fs.Close()
	_, ours := fs.writeSymlink("ours", "f.txt", nil)
	link, err := windows.UTF16PtrFromString(filepath.Join(dir, "theirs"))
	if err != nil {
		return err.Error()
	}
	target, err := windows.UTF16PtrFromString("f.txt")
	if err != nil {
		return err.Error()
	}
	const allowUnprivileged = 2 // SYMBOLIC_LINK_FLAG_ALLOW_UNPRIVILEGED_CREATE
	theirs := windows.CreateSymbolicLink(link, target, allowUnprivileged)
	return fmt.Sprintf("ours: %v; may not: %v; CreateSymbolicLink: %v", ours, errors.Is(ours, syscall.EPERM), theirs)
}

// throwaway reports whether a test may change the settings of this machine: nobody goes on to work with it.
func throwaway() bool { return os.Getenv("LUNAFOLD_TEST_THROWAWAY") == "1" }

// A user without the right to make links, with Developer Mode off and on. The administrator can be both: a
// program with a token that lost its rights, and the switch in the registry.
func TestWindowsLinksInDeveloperMode(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() || !throwaway() {
		t.Skip("only an administrator can switch Developer Mode, and only on a machine that is thrown away")
	}
	const key = `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock`
	const value = "AllowDevelopmentWithoutDevLicense"
	reg := func(args ...string) (string, error) {
		out, err := exec.Command("reg", args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	was, err := reg("query", key, "/v", value)
	t.Logf("before: %s %v", was, err)
	set := func(v string) {
		t.Helper()
		if out, err := reg("add", key, "/v", value, "/t", "REG_DWORD", "/d", v, "/f"); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	old := "0"
	if err == nil && strings.HasSuffix(was, "0x1") {
		old = "1"
	}
	t.Cleanup(func() { set(old) })

	var restricted windows.Token
	const disableMaxPrivilege, luaToken = 1, 4
	var own windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &own); err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	if ok, _, err := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken").Call(uintptr(own),
		disableMaxPrivilege|luaToken, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&restricted))); ok == 0 {
		t.Fatalf("CreateRestrictedToken: %v", err)
	}
	defer restricted.Close()

	for _, mode := range []string{"0", "1"} {
		set(mode)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		// What an administrator makes may belong to the group, which the restricted program is not in.
		user, err := own.GetTokenUser()
		if err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("icacls", dir, "/grant", "*"+user.User.Sid.String()+":(OI)(CI)F").CombinedOutput(); err != nil {
			t.Fatalf("icacls: %s %v", out, err)
		}
		printed, stop := helper(t, ownProgram(t), dir, func(cmd *exec.Cmd) {
			cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(restricted)}
			cmd.Env = append(cmd.Env, "LUNAFOLD_TEST_LINKS="+dir)
		})
		stop()
		said := strings.Join(printed, " ")
		t.Logf("STATUS Developer Mode %s: %s", mode, said)
		if mayNot := strings.Contains(said, "may not: true"); mayNot != (mode == "0") {
			t.Errorf("Developer Mode %s: %s", mode, said)
		}
	}
}

// On a real disk, for a user who may make links and for one who may not: a link of another device is a link
// here or git's small file, and nobody uploads it as a file (D-425). With LUNAFOLD_TEST_NO_LINKS=1 this user may not.
func TestWindowsTakesALinkOfAnotherDevice(t *testing.T) {
	c := newCluster(t)
	c.commitAs("dev_mac", "Mac", contract.PutSymlink("CLAUDE.md", contract.BaseAbsent(), "AGENTS.md", 1000),
		c.fileChange("AGENTS.md", "rules\n", contract.BaseAbsent()))
	d := c.device("PC", contract.DeviceLaptop)
	st, err := d.s.engine(testNS).fs.lstat("CLAUDE.md")
	t.Logf("CLAUDE.md is kind %d here, warnings %q", st.Kind, d.refusals())
	switch {
	case err != nil:
		t.Fatal(err)
	case st.Kind == kindFile:
		d.mustRead("CLAUDE.md", "AGENTS.md")
		if got := d.refusals(); !slices.Equal(got, []string{"CLAUDE.md symlink_unsupported"}) {
			t.Fatalf("warnings %q", got)
		}
	case st.Kind == kindSymlink && os.Getenv("LUNAFOLD_TEST_NO_LINKS") != "1":
		d.mustRead("CLAUDE.md", "rules\n")
		if got := d.refusals(); len(got) != 0 {
			t.Fatalf("warnings %q", got)
		}
	default:
		t.Fatalf("CLAUDE.md is %+v", st)
	}
	d.rescan()
	d.restart()
	if got := d.st.requests(); len(got) != 0 || c.remoteLink("CLAUDE.md") != "AGENTS.md" {
		t.Fatalf("commits %+v", got)
	}
}

// A program on the PC has a file of the project open when a command starts. The start hears its name instead of running with the old text,
// and it does not hear it any more once the program let go.
func TestWindowsAStartHearsOfAHeldFile(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"shop/config.yaml": "one", "blog/a.txt": "a"}))
	holder := holdOpen(t, r.d.abs("shop/config.yaml"), windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	defer holder.Close()
	seq := r.c.commitAs("dev_mac", "Mac", r.c.fileChange("shop/config.yaml", "two", contract.BaseVersion(r.c.mustEntry("shop/config.yaml").Version))).Seq
	r.d.apply()
	r.advance(time.Minute, time.Second)
	hears := func(folder, path, rule string) {
		t.Helper()
		if p, why := r.d.s.RefusedIn(testNS, folder); p != path || why != rule {
			t.Errorf("a start in %q hears %q, %q, want %q, %q", folder, p, why, path, rule)
		}
	}
	if applied, holds := r.d.s.AppliedIn(testNS, "shop"); applied < seq || holds != "" {
		t.Fatalf("applied %d of %d, held by %q: a start waits for ever", applied, seq, holds)
	}
	hears("shop", "shop/config.yaml", "in_use")
	hears("blog", "", "")
	r.d.lacks("shop") // it is on one of the two lists, not on both
	r.d.mustRead("shop/config.yaml", "one")

	holder.Close()
	r.d.flush() // a start asks for one before it gives up
	r.advance(5*time.Second, time.Second)
	hears("shop", "", "")
	r.d.mustRead("shop/config.yaml", "two")
}
