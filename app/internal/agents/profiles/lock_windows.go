package profiles

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

// errDiskFull is what a write says when nothing more fits.
const errDiskFull = windows.ERROR_DISK_FULL

// tryLock takes the lock of an open file, for itself or shared. It belongs to that open file, so it orders the goroutines of
// one process too, and it ends with the process.
func tryLock(f *os.File, shared bool) (taken bool, err error) {
	how := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if !shared {
		how |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	err = windows.LockFileEx(windows.Handle(f.Fd()), how, 0, 1, 0, new(windows.Overlapped))
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return false, nil
	}
	return err == nil, err
}

// rename waits until ctx ends for whoever has a file of the folder open: the agent while it runs, or a virus scanner.
func rename(ctx context.Context, from, to string) error {
	for {
		err := os.Rename(from, to)
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// toDisk writes program to its disk. The other files follow by themselves within seconds.
func toDisk(program string) error {
	f, err := os.OpenFile(program, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func diskFree(dir string) (int64, error) {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var free uint64
	if err := windows.GetDiskFreeSpaceEx(name, &free, nil, nil); err != nil {
		return 0, err
	}
	return int64(free), nil
}

// npmCommand is npm without npm.cmd, a batch file: cmd.exe would read a % or an & in the path of the person's folder.
func npmCommand(paths string) ([]string, error) {
	node, err := programIn(paths, "node")
	if err != nil {
		return nil, err
	}
	npm, err := programIn(paths, "npm")
	if err != nil {
		return nil, err
	}
	cli := filepath.Join(filepath.Dir(npm), "node_modules", "npm", "bin", "npm-cli.js")
	if _, err := os.Stat(cli); err != nil {
		return []string{npm}, nil
	}
	return []string{node, cli}, nil
}

// npmConfigArgs keep every settings file of npm out: the person's can name another registry or a proxy with a password.
func npmConfigArgs(dir string) []string {
	return []string{"--no-update-notifier", "--userconfig", filepath.Join(dir, "none"), "--globalconfig", filepath.Join(dir, "none-global")}
}

// npmHome is dir as the home folder, and what a program needs to start at all.
func npmHome(dir string) []string {
	env := []string{"HOME=" + dir, "USERPROFILE=" + dir, "APPDATA=" + dir, "LOCALAPPDATA=" + dir, "TEMP=" + dir, "TMP=" + dir}
	for _, name := range []string{"SystemRoot", "SystemDrive", "ComSpec", "PATHEXT"} {
		env = append(env, name+"="+os.Getenv(name))
	}
	return env
}
