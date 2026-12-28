package jobs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// errNotPlain is a name that leads to no plain file with this one name (jobs.md §2.1).
var errNotPlain = errors.New("not a plain file of its folder")

// dir is a folder by its path. Nothing holds it open: Windows gives no folder another name while something in it is open
// (jobs.md §2.1), and the folder of a job gets its name while its reader and its keeper have it.
type dir struct {
	path string
	id   fileID
}

// fileID says which file or folder it is, whatever its name.
type fileID struct{ volume, high, low uint32 }

func openDir(path string) (*dir, error) {
	id, err := folderID(path)
	if err != nil {
		return nil, err
	}
	return &dir{path: path, id: id}, nil
}

// folderID is the folder at path, never one behind a link or a junction.
func folderID(path string) (fileID, error) {
	h, st, err := openPath(path, 0, shareAll, windows.OPEN_EXISTING)
	if err != nil {
		return fileID{}, err
	}
	defer windows.CloseHandle(h)
	if st.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != windows.FILE_ATTRIBUTE_DIRECTORY {
		return fileID{}, &fs.PathError{Op: "open", Path: path, Err: errors.New("not a folder")}
	}
	return fileID{st.VolumeSerialNumber, st.FileIndexHigh, st.FileIndexLow}, nil
}

func (d *dir) close() {}

// at reports whether path names this folder, and follows it there: its keeper gives it its name while its reader has it.
func (d *dir) at(path string) bool {
	id, err := folderID(path)
	if err != nil || id != d.id {
		return false
	}
	d.path = path
	return true
}

// gone has nothing to say here: while a job runs its keeper holds the output open, and so nobody takes the folder away.
func (*dir) gone(string) bool { return false }

// is reports whether name still leads to the open file f. alive is closed since the start, and has no lock that could go
// out of sight.
func (d *dir) is(name string, f *os.File) bool {
	st, err := f.Stat()
	if err != nil {
		return true
	}
	there, err := os.Lstat(filepath.Join(d.path, name))
	return err == nil && os.SameFile(st, there)
}

// privateDir makes the folder of all jobs, for this user and the system alone.
func privateDir(jobs string) error { return config.PrivateDir(jobs) }

// move gives this folder another place. It waits for a program that has a file in it open for a moment, as a virus scanner.
func (d *dir) move(from, to string) error {
	if err := ownfile.Replace(from, to); err != nil {
		return err
	}
	d.path = to
	return nil
}

// While a file is open with shareAll, others can still write, replace and delete it. With shareNoDelete they cannot take it
// away.
const (
	shareNoDelete = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
	shareAll      = shareNoDelete | windows.FILE_SHARE_DELETE
)

func (d *dir) open(name string) (*os.File, error) {
	return d.openFile(name, windows.GENERIC_READ, shareAll, windows.OPEN_EXISTING)
}

// append opens a file for writing at its end. Every write goes there, also after somebody has emptied the file, and for as
// long as it is open nobody can take the file or its folder away.
func (d *dir) append(name string) (*os.File, error) {
	return d.openFile(name, windows.FILE_GENERIC_WRITE&^windows.FILE_WRITE_DATA, shareNoDelete, windows.OPEN_EXISTING)
}

// create makes a file that is not there yet.
func (d *dir) create(name string) (*os.File, error) {
	return d.openFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, shareAll, windows.CREATE_NEW)
}

func (d *dir) openFile(name string, access, share, how uint32) (*os.File, error) {
	path := filepath.Join(d.path, name)
	h, st, err := openPath(path, access, share, how)
	if err != nil {
		return nil, err
	}
	if st.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || st.NumberOfLinks > 1 {
		_ = windows.CloseHandle(h)
		return nil, &fs.PathError{Op: "open", Path: path, Err: errNotPlain}
	}
	return os.NewFile(uintptr(h), path), nil
}

// openPath opens a file or a folder and says what it is, a link or a junction itself and not what is behind it. While a
// program shares it with nobody it tries again for windowsReplaceWaitMs: a record that cannot be read counts as not there.
func openPath(path string, access, share, how uint32) (h windows.Handle, st windows.ByHandleFileInformation, err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, st, err
	}
	wait, end := contract.WindowsReplaceRetryMs*time.Millisecond, time.Now().Add(contract.WindowsReplaceWaitMs*time.Millisecond)
	for {
		h, err = windows.CreateFile(name, access, share, nil, how,
			windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0) // the second opens a folder too
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || time.Now().Add(wait).After(end) {
			break
		}
		time.Sleep(wait)
		wait *= 2
	}
	if err == nil {
		if err = windows.GetFileInformationByHandle(h, &st); err != nil {
			_ = windows.CloseHandle(h)
		}
	}
	if err != nil {
		return 0, st, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return h, st, nil
}

// touch gives a file the time of now; fs.ErrNotExist without the file.
func (d *dir) touch(name string) error {
	f, err := d.openFile(name, windows.FILE_WRITE_ATTRIBUTES, shareAll, windows.OPEN_EXISTING)
	if err != nil {
		return err
	}
	now := windows.NsecToFiletime(time.Now().UnixNano())
	return errors.Join(windows.SetFileTime(windows.Handle(f.Fd()), nil, nil, &now), f.Close())
}

func (d *dir) rename(from, to string) error {
	return ownfile.Replace(filepath.Join(d.path, from), filepath.Join(d.path, to))
}

func (d *dir) remove(name string) error { return os.Remove(filepath.Join(d.path, name)) }

func (d *dir) names() ([]string, error) {
	entries, err := os.ReadDir(d.path)
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names, err
}

// sync has nothing to do: Windows writes the names of a folder down by itself, and has no call for it.
func (*dir) sync() error { return nil }

// lockRecord says in alive who keeps the job, and closes the file: nothing in the folder is open when it gets its name.
func lockRecord(f *os.File) error {
	pid, began, err := proc.Myself()
	if err == nil {
		_, err = fmt.Fprintf(f, "%d %d\n", pid, began)
	}
	return errors.Join(err, f.Close())
}

// recordHolder looks whether that very process still runs. An error of the system says nothing, and the caller asks again.
func recordHolder(f *os.File) (pid int, held bool, err error) {
	b, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil {
		return 0, false, err
	}
	var began uint64
	if _, err := fmt.Sscanf(string(b), "%d %d\n", &pid, &began); err != nil {
		return 0, false, nil
	}
	if held, err = proc.Runs(pid, began); !held {
		pid = 0
	}
	return pid, held, err
}

// follows: a job has no reader here. An agent's commands are not kept, so there is no run either (jobs.md §2.2).
const follows = false

func flock(*os.File) error  { return errors.ErrUnsupported }
func flocked(*os.File) bool { return false }
func foreign(*os.File) bool { return false }

func wake(int) {}

// signalStop has nothing to send: a keeper finds stop.json by itself. On a full disk nobody can write that, and so the keeper
// itself is ended, which takes its command along: a job that is lost, and not one that nobody can stop.
func signalStop(keeper *os.Process, _ contract.JobStopper, noted error) error {
	for _, full := range []error{windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL, windows.ERROR_DISK_QUOTA_EXCEEDED} {
		if errors.Is(noted, full) {
			return keeper.Kill()
		}
	}
	return noted
}

// OnDisk is how many bytes of a file the disk holds: no output has a hole here.
func OnDisk(st fs.FileInfo) int64 { return st.Size() }

// Gone is the part of an output that was given back to the disk: here none ever is.
func Gone(*os.File) *contract.JobSpan { return nil }
