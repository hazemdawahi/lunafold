// Package inuse tells who uses what is below a folder: the processes that have their working folder there, or a file open or in
// their memory (data.md §5.7).
package inuse

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Look is the DataUse of this device. On a machine uid and gid are the agent's: the runner is root, and the kernel lets only
// a thread with the agent's identity see what the agent's processes hold. -1, -1: this user's own processes. On Windows nobody
// can list them: there root is a file, and the answer says whether a program holds it.
func Look(uid, gid int) contract.DataUse {
	return Within(contract.DataUseMaxMs*time.Millisecond, func(ctx context.Context, root string) ([]contract.DataOpen, error) {
		return lookBelow(ctx, uid, gid, root)
	})
}

// Within is a use that answers after limit at the latest, with unavailable, however long look takes.
func Within(limit time.Duration, look contract.DataUse) contract.DataUse {
	var a asker
	return func(ctx context.Context, root string) ([]contract.DataOpen, error) {
		return a.ask(ctx, limit, func() ([]contract.DataOpen, error) { return look(ctx, root) })
	}
}

// asker asks the kernel. It can keep a question for ever: a process that hangs in it, such as at a network disk that is gone, holds
// up everyone who asks what that process has open.
type asker struct{ late atomic.Int32 }

var errLate = contract.NewError(contract.CodeUnavailable, "the system does not say who uses the files")

// ask is what look says, or errLate after limit. The question stays behind then, and until it is answered no other one is asked.
func (a *asker) ask(ctx context.Context, limit time.Duration, look func() ([]contract.DataOpen, error)) ([]contract.DataOpen, error) {
	if a.late.Load() > 0 {
		return nil, errLate
	}
	type answer struct {
		open []contract.DataOpen
		err  error
	}
	said := make(chan answer, 1)
	go func() {
		late := time.AfterFunc(limit, func() { a.late.Add(1) })
		open, err := look()
		if !late.Stop() {
			a.late.Add(-1)
		}
		said <- answer{open, err}
	}()
	over := time.NewTimer(limit)
	defer over.Stop()
	select {
	case s := <-said:
		return s.open, s.err
	case <-over.C:
		return nil, errLate
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func lookBelow(ctx context.Context, uid, gid int, root string) ([]contract.DataOpen, error) {
	root, err := realPath(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil // what is not there is used by nobody
	}
	if err != nil {
		return nil, err
	}
	return look(ctx, uid, gid, root)
}

// below reports whether a path, as the kernel names it, is root or inside it.
func below(path, root string) bool {
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}
