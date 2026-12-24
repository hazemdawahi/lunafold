//go:build unix

package portpicture

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const supported = true

// asUser gives cmd a process group of its own and makes it run as u, without any other group. nil: as the caller.
func asUser(cmd *exec.Cmd, u *User) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if u != nil {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: u.UID, Gid: u.GID}
	}
}

func giveTo(dir string, u *User) error {
	if u == nil {
		return nil
	}
	return os.Chown(dir, int(u.UID), int(u.GID))
}

// killGroup ends cmd and all that it started, and waits until they are gone. cmd is not waited for before, so its number
// cannot be another program's by now.
func killGroup(cmd *exec.Cmd) {
	pid := cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = cmd.Wait()
	// What a container's first process does not collect stays in the group for ever: so not without an end.
	for end := time.Now().Add(cmd.WaitDelay); time.Now().Before(end) && syscall.Kill(-pid, syscall.SIGKILL) == nil; {
		time.Sleep(2 * time.Millisecond)
	}
}

// endUser ends every process of the browser's own user: one that left the browser's group, too.
func endUser(u *User) {
	if u == nil || u.UID == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second) // such a process can stop this one
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "kill -KILL -1")
	cmd.Dir, cmd.Env = "/", []string{}
	asUser(cmd, u)
	_ = cmd.Run()
}

func freeBytes(dir string) (uint64, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		return 0, err
	}
	return uint64(fs.Bavail) * uint64(fs.Bsize), nil
}
