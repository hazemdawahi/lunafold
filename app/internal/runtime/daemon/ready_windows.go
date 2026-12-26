package daemon

import "errors"

// freeSpace is not asked: nothing gets ready on Windows yet.
func freeSpace(string) (free, total int64, err error) { return 0, 0, errors.ErrUnsupported }
