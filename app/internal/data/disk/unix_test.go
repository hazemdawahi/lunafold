//go:build darwin || linux

package disk

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What only a system with owners, modes and pipes has.

// isOpen reports whether this process has the file at p open.
func isOpen(t *testing.T, p string) bool {
	t.Helper()
	at, err := lstat(p)
	must(t, err)
	for fd := range 1024 {
		var st unix.Stat_t
		if unix.Fstat(fd, &st) == nil && uint64(st.Ino) == at.ino && uint64(st.Dev) == at.dev {
			return true
		}
	}
	return false
}

// openShared opens a file to write it, as a program that lets others rename it meanwhile.
func openShared(p string) (*os.File, error) { return os.OpenFile(p, os.O_RDWR, 0) }

// A path that is too long for this system, with the folder where files are made, is refused before a byte comes, with the file.
func TestAPathThatIsTooLong(t *testing.T) {
	if longest > 2*contract.PathMaxBytes {
		t.Skip("a path of a space gets there only where the space itself is 3,000 letters deep")
	}
	src, d := newDevice(t, "lap-a", laptop, 0), newDevice(t, "lap-c", laptop, 0)
	name := strings.Repeat("a", 200)
	long := "data"
	for len(filepath.Join(d.root, long)) < longest-40 {
		long += "/" + name[:min(len(name), longest-10-len(filepath.Join(d.root, long)))]
	}
	src.write("x", []byte("x"))
	f, _, err := src.s.Keep(ctx, spaceID, "x")
	must(t, err)
	f.Path = strings.TrimPrefix(long, "data/")
	m, err := src.s.SaveManifest(func(yield func(contract.DataFile, error) bool) { yield(f, nil) })
	must(t, err)
	v := contract.DataSet{SpaceID: spaceID, Path: "data", Kind: contract.DataPack, Version: 1, ManifestID: m.ID, Size: m.Size, Files: 1, Origin: src.id, Home: src.id, GoneIn: 1}
	var text bytes.Buffer
	_, err = contract.WriteDataManifest(&text, func(yield func(contract.DataFile, error) bool) { yield(f, nil) })
	must(t, err)
	k, err := d.s.Sink(ctx, contract.DataTransfer{Set: v})
	must(t, err)
	defer k.Close()
	if err = k.TakeManifest(ctx, &text); err == nil {
		_, _, err = k.Next(ctx)
	}
	var why *contract.Error
	if !errors.As(err, &why) || why.Code != contract.CodeInvalidPath || why.Details["path"] != long {
		t.Errorf("%d letters: %v", len(long), err)
	}
}

// A machine gives every file and folder it places the agent's user, and keeps its own folder closed.
func TestPlacedFilesHaveTheirOwner(t *testing.T) {
	src := newDevice(t, "lap-a", laptop, 0)
	src.write("data/sub/a", []byte("a"))
	v := src.settle("data", 1, "data/sub/a")
	d := newDevice(t, "mac-b", machine, 0)
	owner := &contract.FileOwner{UID: os.Geteuid(), GID: os.Getegid()}
	if owner.UID == 0 {
		owner.UID, owner.GID = 1000, 1000
	}
	d.s.o.Owner = owner
	d.get(src, v)
	for _, p := range []string{"data", "data/sub", "data/sub/a"} {
		var st unix.Stat_t
		if err := unix.Lstat(d.abs(p), &st); err != nil || int(st.Uid) != owner.UID || int(st.Gid) != owner.GID {
			t.Errorf("%s belongs to %d:%d, %v", p, st.Uid, st.Gid, err)
		}
	}
	var st unix.Stat_t
	if err := unix.Lstat(d.o.Folder, &st); err != nil || st.Mode&0o777 != 0o700 || int(st.Uid) != os.Geteuid() {
		t.Errorf("the data folder: %o, %d, %v", st.Mode, st.Uid, err)
	}
}

// A link that is made from a space can be anything by the time it is read: a pipe is not waited for, and a symlink not followed.
func TestKeptNamesThatAreNoFiles(t *testing.T) {
	dir := t.TempDir()
	must(t, unix.Mkfifo(filepath.Join(dir, "pipe"), 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "secret"), []byte("key"), 0o600))
	must(t, os.Symlink("secret", filepath.Join(dir, "link")))
	for _, name := range []string{"pipe", "link", "."} {
		done := make(chan error, 1)
		go func() {
			f, err := openFile(filepath.Join(dir, name))
			if err == nil {
				f.Close()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s was opened", name)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s holds the store", name)
		}
	}
}
