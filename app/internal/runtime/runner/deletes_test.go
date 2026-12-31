package runner

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// holds is a Syncer in which deletes wait.
type holds struct {
	contract.Syncer
	back atomic.Int32
}

func (h *holds) HeldDeletes(context.Context) ([]contract.HeldDeletes, error) {
	if h.back.Load() > 0 {
		return nil, nil
	}
	return []contract.HeldDeletes{{Text: contract.HeldDeletesText{SpaceID: "spc_1", Count: 60}}}, nil
}

func (h *holds) ConfirmDeletes(context.Context, string, contract.Signed) error {
	panic("a server has no yes")
}

func (h *holds) RejectDeletes(_ context.Context, ns string) (int64, error) {
	if ns == "spc_1" {
		h.back.Add(1)
	}
	return 60, nil
}

// `lunafold sync reject` on a server leaves a file, and the runner brings the files back once (state.md §18.7).
func TestTheRunnerBringsDeletedFilesBack(t *testing.T) {
	g := newRig(t, nil)
	h := &holds{Syncer: g.syncer}
	g.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) { return h, nil }
	g.run(t)
	file := contract.BringBackFile(g.opts.Env.Home)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the file is gone", func() bool { _, err := os.Lstat(file); return os.IsNotExist(err) })
	if n := h.back.Load(); n != 1 {
		t.Fatalf("brought back %d times", n)
	}
}
