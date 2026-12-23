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
	for _, p := range procs {
		if pid, err := strconv.Atoi(p.Name()); err != nil || pid == os.Getpid() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		open, err := held("/proc/"+p.Name(), uid, root)
		if errors.Is(err, fs.ErrPermission) && mute("/proc/"+p.Name(), uid) {
			continue
		}
		if err != nil && !ended(err) {
			return nil, err
		}
		all = append(all, open...)
	}
	return all, nil
}

// held is what one process of uid holds below root.
func held(proc string, uid int, root string) (open []contract.DataOpen, err error) {
	if owner, err := ownerOf(proc); err != nil || owner != uid {
		return nil, err
	}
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
			var flags int
			if flags, err = flagsOf(proc + "/fdinfo/" + f.Name()); err == nil {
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

// mute reports a process that lets nobody look, not even its own user (PR_SET_DUMPABLE, proc_pid(5)): ssh-agent, the keyrings
// of a desktop, or one that is just ending. The kernel then gives the files in its folder to root. Such a program holds no
// data of a project, and counting it would keep every version waiting while it runs. When the files are the user's own, the
// look itself does not work, and nobody knows.
func mute(proc string, uid int) bool {
	owner, err := ownerOf(proc + "/status")
	return err != nil || owner != uid
}

func ownerOf(path string) (int, error) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return int(st.Sys().(*syscall.Stat_t).Uid), nil
}

// flagsOf reads what a file was opened with: the line "flags:" and a number in octal.
func flagsOf(info string) (int, error) {
	b, err := os.ReadFile(info)
	if err != nil {
		return 0, err
	}
	for l := range strings.Lines(string(b)) {
		if n, ok := strings.CutPrefix(l, "flags:"); ok {
			flags, err := strconv.ParseInt(strings.TrimSpace(n), 8, 64)
			return int(flags), err
		}
	}
	return 0, fmt.Errorf("%s has no flags", info)
}
