//go:build !linux && !windows && !(darwin && cgo)

package inuse

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func look(context.Context, int, int, string) ([]contract.DataOpen, error) {
	return nil, contract.NewError(contract.CodeNotSupported, "this build cannot see who uses a file")
}
