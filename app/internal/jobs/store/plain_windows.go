package store

import (
	"errors"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// openPlain opens a plain file to read it. Others can write and replace it meanwhile.
func openPlain(path string, flag int) (*os.File, error) {
	f, err := ownfile.Open(path, flag)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, errors.New(path + " is not a plain file")
	}
	return f, nil
}

// empty has nothing to empty: no agent's command is kept here, so no job has a reader that writes into a file.
func empty(contract.JobCopy) error { return errors.ErrUnsupported }
