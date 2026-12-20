// Package logsafe describes errors for logs at info level and above, which must not name file
// paths (machine.md §1.8, SEC-24); the full error belongs at debug.
package logsafe

import (
	"context"
	"errors"
	"io/fs"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Err returns err's operation and cause, or its contract code, without the paths it names.
func Err(err error) string {
	if err == nil {
		return ""
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Op + ": " + pe.Err.Error()
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Op + ": " + le.Err.Error()
	}
	var se *os.SyscallError
	if errors.As(err, &se) {
		return se.Error()
	}
	var ce *contract.Error
	switch {
	case errors.As(err, &ce):
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline exceeded"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return string(contract.CodeOf(err))
}
