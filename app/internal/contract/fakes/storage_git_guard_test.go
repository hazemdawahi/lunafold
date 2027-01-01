package fakes

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The hub's own guard, for a server that does not ask: the files in a .git count neither among the deletes nor in what the share is of.
func TestTheGuardLeavesOutGitFiles(t *testing.T) {
	computer := NewStorage("dev_01m2h6rpe8nq3q1hhw4qwhkr9d", "MacBook", func() time.Time { return t0 })
	server := computer.As("dev_01m2h6rpe8nq3q1hhw4qwhkr9e", "gpu-box")
	const ns = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz"
	auto, n := true, 0
	commit := func(s *Storage, changes []contract.Change) error {
		n++
		_, err := s.Commit(context.Background(), ns, contract.CommitRequest{IdempotencyKey: fmt.Sprintf("key-%016d", n), Changes: changes,
			Options: &contract.CommitOptions{AutoParents: &auto}})
		return err
	}
	var puts, deletes []contract.Change
	for i := range 4000 {
		p := fmt.Sprintf("work/f%04d.txt", i)
		if i >= 1000 {
			p = fmt.Sprintf("work/.git/objects/%02x/%04d", i%256, i)
		} else if i < 301 {
			deletes = append(deletes, contract.Delete(p, contract.BaseAny(), false))
		}
		puts = append(puts, contract.PutFile(p, contract.BaseAbsent(), nil, "00000000", t0.UnixMilli(), false))
	}
	for part := range slices.Chunk(puts, contract.CommitMaxChanges) {
		if err := commit(computer, part); err != nil {
			t.Fatal(err)
		}
	}
	if err := commit(server, deletes[:300]); err != nil {
		t.Errorf("30 %% of the 1,000 files: %v", err)
	}
	err := commit(server, deletes[300:])
	if g := computer.Guards(); !contract.IsCode(err, contract.CodeMassDeleteGuard) || len(g) != 1 || g[0].DeleteCount != 301 || g[0].TrackedCount != 700 {
		t.Errorf("one more: %v, %+v", err, g)
	}
}
