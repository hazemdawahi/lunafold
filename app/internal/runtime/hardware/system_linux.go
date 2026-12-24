package hardware

import (
	"cmp"
	"context"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func system(ctx context.Context, o Options) contract.Hardware { return readLinux(ctx, o) }

// blockSize is the unit of the numbers of blocks. Bsize is the best size for one read, which some network disks and
// shared folders give another value.
func blockSize(fs *unix.Statfs_t) uint64 { return uint64(cmp.Or(fs.Frsize, fs.Bsize)) }
