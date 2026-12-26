package envfile

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Tracked reports whether git tracks the file at this path of the space: whether the index of the closest repository at or
// above it, inside the space, holds it (values.md §4.1). What cannot be told counts as tracked.
func Tracked(space *os.Root, file string) bool {
	is, err := TrackedNow(space, file)
	return is || err != nil
}

// TrackedNow is Tracked with an error for what cannot be told now and may be later: a repository's folder or index that
// cannot be read, or the folder that a .git file names and that is not there.
func TrackedNow(space *os.Root, file string) (bool, error) {
	dir, err := onDisk(space, parent(file))
	if err != nil {
		return false, err
	}
	return tracked(space, dir, path.Base(file))
}

// Placed reports whether the file sync has brought what a file of the project at root needs before it is written: its folder,
// spelled as in the space (a disk that folds names shows another project's `Blog` for `blog`), and the git folder that a .git
// file names. repository: there is a .git for sure, so its place is not there without one.
func Placed(space *os.Root, root, file string, repository bool) bool {
	folder := parent(join(root, file))
	disk, err := onDisk(space, folder)
	if err != nil || nfc(disk) != nfc(folder) {
		return false
	}
	at, err := onDisk(space, root)
	if err != nil {
		return false
	}
	top, err := openPath(space, at)
	if err != nil {
		return false
	}
	defer top.Close()
	git, err := gitDir(space, top, at)
	if err == nil {
		git.Close()
	}
	return err == nil || errors.Is(err, errOutside) || errors.Is(err, errNoRepository) && !repository
}

// tracked is TrackedNow for the file name in a folder spelled as the disk spells it.
func tracked(space *os.Root, dir, name string) (bool, error) {
	for repo := dir; ; repo = parent(repo) {
		top, err := openPath(space, repo)
		if err != nil {
			return false, err
		}
		git, err := gitDir(space, top, repo)
		top.Close()
		switch {
		case err == nil:
			defer git.Close()
			return indexHolds(git, nfc(strings.TrimPrefix(join(dir, name)[len(repo):], "/")))
		case errors.Is(err, errOutside):
			return true, nil // nobody can ever tell
		case !errors.Is(err, errNoRepository):
			return false, err
		case repo == "":
			return false, nil
		}
	}
}

var (
	errNoRepository = errors.New("no .git here")
	errOutside      = errors.New("the repository's folder is outside the space")
)

// gitDir opens the git folder of the repository whose top folder is open as top, at the path repo of the space. A
// worktree and a submodule have a file .git that names it.
func gitDir(space, top *os.Root, repo string) (*os.Root, error) {
	st, err := top.Lstat(".git")
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, errNoRepository
	case err != nil:
		return nil, err
	case st.IsDir():
		return openDir(top, ".git")
	}
	data, _, _, err := readFile(top, ".git", contract.TrustFileMaxBytes)
	if err != nil {
		return nil, err
	}
	to, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok {
		return nil, errors.New("a .git file without a gitdir")
	}
	if !filepath.IsAbs(to) {
		to = path.Join(repo, to)
	} else {
		// git writes the real path of a worktree's folder.
		real, err := filepath.EvalSymlinks(space.Name())
		if err != nil {
			return nil, err
		}
		if to, err = filepath.Rel(real, to); err != nil {
			return nil, errOutside // on another drive
		}
		to = filepath.ToSlash(to)
	}
	if to == ".." || strings.HasPrefix(to, "../") {
		return nil, errOutside
	}
	return openPath(space, to)
}

// indexHolds reports whether a repository's index holds the file. Without an index nothing was ever added, and one of an
// unknown form holds every file.
func indexHolds(git *os.Root, file string) (bool, error) {
	f, err := openFile(git, "index")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	for _, idLen := range []int64{20, 32} { // SHA-1 and SHA-256
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return false, err
		}
		if holds, ok := scanIndex(bufio.NewReader(f), st.Size()-idLen, int(idLen), []byte(file)); ok {
			return holds, nil
		}
	}
	return true, nil
}

// scanIndex looks for the file in a git index of version 2, 3 or 4 whose object ids have idLen bytes (git's
// index-format). size is the index without the checksum at its end. ok is false when the bytes do not add up to such an
// index; an index that keeps entries elsewhere or in a way unknown here holds every file.
func scanIndex(r *bufio.Reader, size int64, idLen int, file []byte) (holds, ok bool) {
	var fail error
	buf := make([]byte, 42+idLen)
	take := func(n int) []byte { // good until the next call
		if _, err := io.ReadFull(r, buf[:n]); err != nil {
			fail = err
		}
		size -= int64(n)
		return buf[:n]
	}
	num := binary.BigEndian.Uint32
	h := take(12)
	version := num(h[4:])
	if fail != nil || string(h[:4]) != "DIRC" || version < 2 || version > 4 {
		return false, false
	}
	var name []byte
	for range num(h[8:]) {
		e := take(42 + idLen)
		mode, n := num(e[24:]), len(e)
		if e[40+idLen]&0x40 != 0 { // more flags
			take(2)
			n += 2
		}
		keep := 0
		if version == 4 { // the name without what it shares with the one before
			drop, more := 0, true
			for i := 0; more && i < 4; i++ {
				b := int(take(1)[0])
				if more = b&0x80 != 0; i > 0 {
					drop++
				}
				drop = drop<<7 | b&0x7f
			}
			if keep = len(name) - drop; keep < 0 || more {
				return false, false
			}
		}
		rest, err := r.ReadSlice(0)
		if fail != nil || err != nil {
			return false, false
		}
		size -= int64(len(rest))
		name = append(name[:keep], rest[:len(rest)-1]...)
		if version < 4 { // zero bytes up to a multiple of eight
			n += len(rest)
			if len(bytes.Trim(take(-n&7), "\x00")) > 0 {
				return false, false
			}
		}
		if fail != nil || len(name) == 0 || size < 0 {
			return false, false
		}
		is := norm.NFC.Bytes(name)
		if bytes.EqualFold(is, file) || mode&0o170000 == 0o040000 && len(file) >= len(is) && bytes.EqualFold(file[:len(is)], is) {
			return true, true // the file, or a folder of a sparse index that holds it
		}
	}
	for size > 0 {
		x := take(8)
		if fail != nil {
			return false, false
		}
		if x[0] < 'A' || x[0] > 'Z' { // needed to read the index: "link" keeps entries in another file
			if string(x[:4]) != "sdir" {
				return true, string(x[:4]) == "link"
			}
		}
		n, err := io.CopyN(io.Discard, r, int64(num(x[4:])))
		if size -= n; err != nil {
			return false, false
		}
	}
	return false, size == 0
}
