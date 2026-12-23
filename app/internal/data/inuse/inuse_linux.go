package inuse

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func look(ctx context.Context, uid, gid int, root string) (open []contract.DataOpen, err error) {
	if uid < 0 {
		return read(ctx, os.Getuid(), root)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread() // for good: the thread has the agent's identity now, and ends with this goroutine
		if err = become(uid, gid); err == nil {
			open, err = read(ctx, uid, root)
		}
	}()
	<-done
	return open, err
}

// become gives this thread the file identity of another user. The calls do not say whether they worked, so it asks again.
func become(uid, gid int) error {
	unix.SetfsgidRetGid(gid)
	unix.SetfsuidRetUid(uid)
	g, _ := unix.SetfsgidRetGid(-1)
	u, _ := unix.SetfsuidRetUid(-1)
	if u != uid || g != gid {
		return contract.NewError(contract.CodeForbidden, "this process cannot look as the agent's user")
	}
	return nil
}

func read(ctx context.Context, uid int, root string) ([]contract.DataOpen, error) {
	procs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var all []contract.DataOpen
	saw, refused := false, error(nil)
	for _, p := range procs {
		if pid, err := strconv.Atoi(p.Name()); err != nil || pid == os.Getpid() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		proc := "/proc/" + p.Name()
		owner, err := ownerOf(proc)
		if ended(err) || err == nil && owner != uid {
			continue
		}
		if err != nil {
			return nil, err
		}
		open, err := held(proc, root)
		switch {
		case err == nil:
			saw = true
		case errors.Is(err, fs.ErrPermission):
			if !mute(proc, uid) {
				refused = err
			}
		case !ended(err):
			return nil, err
		}
		all = append(all, open...)
	}
	// The kernel also refuses a program of another group (ptrace(2)), such as a shell of `newgrp docker`, which stays open for
	// days. But where nothing else can be seen either, the look itself does not work, and nobody knows.
	if !saw && refused != nil {
		return nil, refused
	}
	return all, nil
}

// held is what a process holds below root.
func held(proc, root string) (open []contract.DataOpen, err error) {
	folder, err := os.Readlink(proc + "/cwd")
	if err != nil {
		return nil, err // no folder: it has ended, and only its parent does not know yet
	}
	if below(folder, root) {
		open = append(open, contract.DataOpen{Path: folder, Folder: true})
	}
	files, err := os.ReadDir(proc + "/fd")
	if err != nil {
		return open, err
	}
	for _, f := range files {
		path, err := os.Readlink(proc + "/fd/" + f.Name())
		if err == nil && below(path, root) {
			var flags uint64
			if flags, err = numberIn(proc+"/fdinfo/"+f.Name(), "flags:", 8); err == nil { // what it was opened with
				open = append(open, contract.DataOpen{Path: path, Writing: flags&unix.O_ACCMODE != unix.O_RDONLY})
			}
		}
		if err != nil && !ended(err) {
			return nil, err
		}
	}
	// A program that mapped a file into its memory may have closed it long ago. A line is "from-to rwxs offset device inode path".
	maps, err := os.ReadFile(proc + "/maps")
	if err != nil {
		return open, err
	}
	for l := range strings.Lines(string(maps)) {
		if at := strings.IndexByte(l, '/'); at >= 0 {
			path, rights := strings.ReplaceAll(strings.TrimSuffix(l[at:], "\n"), `\012`, "\n"), strings.Fields(l[:at])
			if below(path, root) {
				open = append(open, contract.DataOpen{Path: path, Writing: rights[1][1] == 'w' && rights[1][3] == 's'})
			}
		}
	}
	return open, nil
}

// ended: the process, or its file, is gone since it was listed.
func ended(err error) bool { return errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ESRCH) }

// mute reports a process that the kernel hides for what it is, and that would keep every version waiting for weeks. One lets
// nobody look, not even its own user (PR_SET_DUMPABLE, proc_pid(5)): ssh-agent, the keyrings of a desktop, or one that is just
// ending. The files in its folder are root's then. Another has a right that this thread has not (ptrace(2)): systemd gives
// CAP_WAKE_ALARM to the manager that it runs for each user. Where nobody is logged in, that can be the only other program.
func mute(proc string, uid int) bool {
	if owner, err := ownerOf(proc + "/status"); err != nil || owner != uid {
		return true
	}
	its, err := numberIn(proc+"/status", "CapPrm:", 16)
	ours, oerr := numberIn("/proc/thread-self/status", "CapEff:", 16)
	return ended(err) || err == nil && oerr == nil && its&^ours != 0
}

func ownerOf(path string) (int, error) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return int(st.Sys().(*syscall.Stat_t).Uid), nil
}

// numberIn reads a number from a file of /proc that has a line for each: a name, and the number in this base.
func numberIn(file, name string, base int) (uint64, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return 0, err
	}
	for l := range strings.Lines(string(b)) {
		if n, ok := strings.CutPrefix(l, name); ok {
			return strconv.ParseUint(strings.TrimSpace(n), base, 64)
		}
	}
	return 0, fmt.Errorf("%s has no line %s", file, name)
}
