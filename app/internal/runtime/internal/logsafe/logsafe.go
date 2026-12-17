// Package logsafe describes errors for logs at info level and above, which must not name file
// paths (machine.md §1.8, SEC-24); the full error belongs at debug.
package logsafe

import (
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
	return string(contract.CodeOf(err))
}
