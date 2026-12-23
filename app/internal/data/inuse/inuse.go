// Package inuse tells who uses what is below a folder: the processes that have their working folder there, or a file open or in
// their memory (data.md §5.7). Not switched on: only tests call it.
package inuse

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Look is the DataUse of this device. On a machine uid and gid are the agent's: the runner is root, and the kernel lets only
// a thread with the agent's identity see what the agent's processes hold. -1, -1: this user's own processes.
func Look(uid, gid int) contract.DataUse {
	return func(ctx context.Context, root string) ([]contract.DataOpen, error) {
		root, err := filepath.EvalSymlinks(root)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil // what is not there is used by nobody
		}
		if err != nil {
			return nil, err
		}
		return look(ctx, uid, gid, root)
	}
}

// below reports whether a path, as the kernel names it, is root or inside it.
func below(path, root string) bool {
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}
