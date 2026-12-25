package runner

import (
	"errors"
	"os"
)

// A server runs Linux: `lunafold runner` refuses to start on Windows.

func flock(*os.File) error { return errors.ErrUnsupported }

func ofRoot(os.FileInfo) bool { return false }

func syncDisks() {}

func freeSpace(string) (free, total int64, err error) { return 0, 0, errors.ErrUnsupported }
