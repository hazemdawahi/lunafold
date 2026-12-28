package toolentry

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

const (
	maxBytes = contract.ToolFileMaxBytes // of a settings file that is changed
	tries    = contract.ToolFileTries    // how often a file is read again that changed while its new text was made
)

// bom is the mark that some editors on Windows put before a text.
var bom = []byte("\ufeff")

var errChanged = errors.New("the file changed")

// change puts what edit makes of the settings file at path in its place, unless that is the same text. missing: there is no
// such file. An edit that returns nil without an error removes the file. When another program writes the file meanwhile, edit
// is asked again. A link stays one: the file that it leads to is changed. An error is a clause for a person.
func change(path string, edit func(text []byte, missing bool) ([]byte, error)) error {
	for range tries {
		real, text, mode, err := readSettings(path)
		missing := errors.Is(err, fs.ErrNotExist)
		if err != nil && !missing {
			return err
		}
		bare, marked := bytes.CutPrefix(text, bom)
		next, err := edit(bare, missing)
		if err != nil || next != nil && bytes.Equal(next, bare) {
			return err
		}
		if marked && next != nil {
			next = append(bytes.Clone(bom), next...)
		}
		same := func() bool { // the last look before the new text takes its place
			_, now, _, err := readSettings(path)
			return bytes.Equal(now, text) && errors.Is(err, fs.ErrNotExist) == missing
		}
		switch {
		case next != nil:
			err = write(real, next, mode, same)
		case !same():
			err = errChanged
		default:
			err = os.Remove(real)
		}
		if err == nil {
			return nil
		} else if !errors.Is(err, errChanged) {
			return errors.New(path + " cannot be written" + cause(err))
		}
	}
	return errors.New(path + " is being written by another program")
}

// readSettings reads the regular file at path. real is its place with links followed. A file that is not there is
// fs.ErrNotExist, any other error a clause for a person.
func readSettings(path string) (real string, text []byte, mode fs.FileMode, err error) {
	real, err = filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Lstat(path); err == nil {
			return "", nil, 0, errors.New(path + " is a link that leads nowhere")
		}
		return path, nil, 0o600, fs.ErrNotExist
	}
	unread := func(err error) error { return errors.New(path + " cannot be read" + cause(err)) }
	if err != nil {
		return "", nil, 0, unread(err)
	}
	st, err := os.Stat(real)
	switch {
	case err != nil:
		return "", nil, 0, unread(err)
	case !st.Mode().IsRegular():
		return "", nil, 0, errors.New(path + " is no plain file")
	case !mine(st):
		return "", nil, 0, errors.New(path + " belongs to another user of this computer")
	}
	f, err := ownfile.Open(real, syscall.O_NONBLOCK) // a pipe put there meanwhile does not block
	if err != nil {
		return "", nil, 0, unread(err)
	}
	defer f.Close()
	if text, err = io.ReadAll(io.LimitReader(f, maxBytes+1)); err != nil {
		return "", nil, 0, unread(err)
	}
	if len(text) > maxBytes {
		return "", nil, 0, errors.New(path + " is larger than 5 MB")
	}
	return real, text, st.Mode().Perm(), nil
}

// cause is what the system says of a failed call, without the path that the sentence has already.
func cause(err error) string {
	if p, ok := errors.AsType[*fs.PathError](err); ok {
		err = p.Err
	}
	return " (" + err.Error() + ")"
}

// write puts text at path with a new file and a rename. same is asked right before the rename; nil: whatever is there goes.
func write(path string, text []byte, mode fs.FileMode, same func() bool) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // not there any more after the rename
	defer f.Close()
	if _, err = f.Write(text); err == nil {
		if err = f.Chmod(mode); err == nil {
			err = f.Sync()
		}
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if same != nil && !same() {
		return errChanged
	}
	return ownfile.Replace(f.Name(), path)
}
