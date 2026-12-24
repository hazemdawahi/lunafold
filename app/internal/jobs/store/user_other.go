//go:build !linux

package store

import (
	"errors"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// become is for a machine, and that is a Linux one.
func become(contract.FileOwner) error { return errors.ErrUnsupported }
