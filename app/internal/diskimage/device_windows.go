package diskimage

import "os"

func device(os.FileInfo) uint64 { return 0 }

func alone() (done func(), err error) { return func() {}, nil }
