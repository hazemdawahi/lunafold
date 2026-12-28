//go:build !windows

package jobs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// errNotPlain is a name that leads to no plain file of its folder's owner with this one name (jobs.md §2.1).
var errNotPlain = errors.New("not a plain file of its folder's owner")

// dir is an open folder and the user it belongs to.
type dir struct {
	f   *os.File
	uid uint32
}

// openDir opens a folder, never through a link in its place.
func openDir(path string) (*dir, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		f.Close()
		return nil, &fs.PathError{Op: "stat", Path: path, Err: err}
	}
	return &dir{f: f, uid: st.Uid}, nil
}

func (d *dir) close() { d.f.Close() }

// privateDir is for a system on which a folder's mode does not say it.
func privateDir(string) error { return nil }

// move gives this folder another place.
func (d *dir) move(from, to string) error { return os.Rename(from, to) }

// at reports whether path still names this folder.
func (d *dir) at(path string) bool {
	here, err := d.f.Stat()
	if err != nil {
		return false
	}
	there, err := os.Lstat(path)
	return err == nil && os.SameFile(here, there)
}

// gone reports whether path names nothing any more, or something else than this folder. What the system cannot say now, as
// of a disk that went away, counts as no.
func (d *dir) gone(path string) bool {
	here, err := d.f.Stat()
	if err != nil {
		return false
	}
	there, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist) || err == nil && !os.SameFile(here, there)
}

// is reports whether name leads to this open file, and nothing else does. What the system cannot say now counts as yes.
func (d *dir) is(name string, f *os.File) bool {
	var here unix.Stat_t
	return unix.Fstat(int(f.Fd()), &here) != nil || d.leads(name, &here) != errNotPlain
}

// leads is nil when name leads to the file of here, and errNotPlain when it does not or when that file has a second name.
func (d *dir) leads(name string, here *unix.Stat_t) error {
	var there unix.Stat_t
	err := again(func() error { return unix.Fstatat(int(d.f.Fd()), name, &there, unix.AT_SYMLINK_NOFOLLOW) })
	if err == unix.ENOENT || err == nil && (there.Dev != here.Dev || there.Ino != here.Ino || there.Nlink != 1) {
		return errNotPlain
	}
	return err
}

func (d *dir) open(name string) (*os.File, error) { return d.openat(name, unix.O_RDONLY) }

// append opens a file for writing at its end.
func (d *dir) append(name string) (*os.File, error) { return d.openat(name, unix.O_RDWR|unix.O_APPEND) }

// create makes a file that is not there yet.
func (d *dir) create(name string) (*os.File, error) {
	return d.openat(name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL)
}

// openat follows no link and never waits: a named pipe in the place of a record would hold up every command of the user.
func (d *dir) openat(name string, flags int) (*os.File, error) {
	fail := func(err error) (*os.File, error) {
		return nil, &fs.PathError{Op: "open", Path: filepath.Join(d.f.Name(), name), Err: err}
	}
	for tries := 1; ; tries++ {
		var fd int
		err := again(func() (err error) {
			fd, err = unix.Openat(int(d.f.Fd()), name, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0o600)
			return err
		})
		if err == unix.ELOOP || err == unix.ENXIO || err == unix.EOPNOTSUPP { // a link; a socket, as Linux and macOS say it
			return fail(errNotPlain)
		}
		if err != nil {
			return fail(err)
		}
		var st unix.Stat_t
		if err = unix.Fstat(fd, &st); err == nil && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != d.uid || st.Nlink > 1) {
			err = errNotPlain
		} else if err == nil {
			// Looked at again by its name: a second one can come and go while the file is opened. Most often a record was only
			// written anew meanwhile, and then that one is opened.
			if err = d.leads(name, &st); err == errNotPlain && tries < 100 {
				unix.Close(fd)
				continue
			}
		}
		if err == nil {
			err = unix.SetNonblock(fd, false)
		}
		if err != nil {
			unix.Close(fd)
			return fail(err)
		}
		return os.NewFile(uintptr(fd), filepath.Join(d.f.Name(), name)), nil
	}
}

// touch gives a file the time of now; fs.ErrNotExist without the file.
func (d *dir) touch(name string) error {
	return again(func() error { return unix.UtimesNanoAt(int(d.f.Fd()), name, nil, unix.AT_SYMLINK_NOFOLLOW) })
}

func (d *dir) rename(from, to string) error {
	return again(func() error { return unix.Renameat(int(d.f.Fd()), from, int(d.f.Fd()), to) })
}

func (d *dir) remove(name string) error {
	return again(func() error { return unix.Unlinkat(int(d.f.Fd()), name, 0) })
}

func (d *dir) names() ([]string, error) {
	var fd int
	err := again(func() (err error) {
		fd, err = unix.Openat(int(d.f.Fd()), ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		return err
	})
	if err != nil {
		return nil, err
	}
	l := os.NewFile(uintptr(fd), d.f.Name())
	defer l.Close()
	return l.Readdirnames(-1)
}

// sync puts the names in the folder on the disk.
func (d *dir) sync() error { return d.f.Sync() }

// lockRecord takes the POSIX record lock on the whole file, which belongs to this process and names it.
func lockRecord(f *os.File) error {
	return unix.FcntlFlock(f.Fd(), unix.F_SETLK, &unix.Flock_t{Type: unix.F_WRLCK, Whence: io.SeekStart})
}

// recordHolder asks the kernel who holds that lock. pid is 0 for a holder that this process cannot see, as from inside a
// sandbox with process numbers of its own.
func recordHolder(f *os.File) (pid int, held bool, err error) {
	l := unix.Flock_t{Type: unix.F_WRLCK, Whence: io.SeekStart}
	if err := unix.FcntlFlock(f.Fd(), unix.F_GETLK, &l); err != nil {
		return 0, false, err
	}
	if l.Type == unix.F_UNLCK {
		return 0, false, nil
	}
	return int(l.Pid), true, nil
}

// follows: a job has a reader, whose lock on follow says that somebody follows it.
const follows = true

// flock takes the whole-file lock that goes with this open file, or fails at once.
func flock(f *os.File) error {
	return again(func() error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) })
}

// flocked reports whether somebody holds it. It takes a shared lock for a moment, so two who ask do not mislead each other.
func flocked(f *os.File) bool {
	if err := again(func() error { return unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB) }); err != nil {
		return err == unix.EWOULDBLOCK
	}
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	return false
}

// StopSignals are what a keeper ends its job at, and who wants it then (jobs.md §8). A signal says it even when nothing can be
// written, and SIGTERM is what a machine that goes down sends by itself.
var StopSignals = map[os.Signal]contract.JobStopper{
	unix.SIGUSR1: contract.JobStopperAgent, unix.SIGUSR2: contract.JobStopperOwner, unix.SIGTERM: contract.JobStopperMachine}

// signalStop tells a keeper who ends its job. One that somebody has suspended goes on first: macOS gives it no signal that
// comes before that. When its stop.json could not be written, as on a full disk, the job ends all the same, within the time
// that its keeper gives it then.
func signalStop(keeper *os.Process, by contract.JobStopper, _ error) error {
	_ = keeper.Signal(unix.SIGCONT)
	for s, who := range StopSignals {
		if who == by {
			return keeper.Signal(s)
		}
	}
	return errors.New("nobody ends a job as " + string(by))
}

// wake lets a suspended process go on.
func wake(pid int) { _ = unix.Kill(pid, unix.SIGCONT) }

// OnDisk is how many bytes of a file the disk holds: fewer than its size when it has a hole.
func OnDisk(st fs.FileInfo) int64 {
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		return sys.Blocks * 512
	}
	return st.Size()
}

// Gone is the part of an output that its keeper has given back to the disk, nil with none. It moves the file's offset.
func Gone(out *os.File) *contract.JobSpan {
	st, err := out.Stat()
	if err != nil {
		return nil
	}
	from, err := out.Seek(0, unix.SEEK_HOLE)
	if err != nil || from >= st.Size() { // where a disk knows no holes, the end is the first one
		return nil
	}
	to, err := out.Seek(from, unix.SEEK_DATA)
	if err != nil {
		to = st.Size()
	}
	return &contract.JobSpan{From: from, To: to}
}

// foreign reports whether a file belongs to another user than this process.
func foreign(f *os.File) bool {
	var st unix.Stat_t
	return unix.Fstat(int(f.Fd()), &st) == nil && int(st.Uid) != os.Geteuid()
}

func again(call func() error) error {
	for {
		if err := call(); err != unix.EINTR {
			return err
		}
	}
}
