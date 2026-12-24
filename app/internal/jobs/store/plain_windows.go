package store

import (
	"errors"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func openPlain(string, int) (*os.File, error) { return nil, errors.ErrUnsupported }

func empty(contract.JobCopy) error { return errors.ErrUnsupported }
