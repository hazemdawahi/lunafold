package fakes

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestStorageRules(t *testing.T) {
	ctx := context.Background()
	const laptopID, machineID = "dev_01m2h6rpe8nq3q1hhw4qwhkr9d", "dev_01m2h6rpe8nq3q1hhw4qwhkr9e"
	laptop := NewStorage(laptopID, "Studio MacBook", func() time.Time { return t0 })
	machine := laptop.As(machineID, "Cloud")
	const ns = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz"
	auto := true
	keyN := 0
	commit := func(s *Storage, changes ...contract.Change) (contract.CommitResult, error) {
		keyN++
		return s.Commit(ctx, ns, contract.CommitRequest{IdempotencyKey: fmt.Sprintf("key-%016d", keyN), Changes: changes,
			Options: &contract.CommitOptions{AutoParents: &auto}})
	}
	file := func(p string) contract.Change {
		return contract.PutFile(p, contract.BaseAbsent(), nil, "00000000", t0.UnixMilli(), false)
	}

	// Shared state and another device's lock.
	if _, err := commit(laptop, file("Readme.md")); err != nil {
		t.Fatal(err)
	}
	if _, ok := machine.Entry(ns, "Readme.md"); !ok {
		t.Fatal("the As view does not share entries")
	}
	if _, err := machine.AcquireLock(ctx, ns, contract.CreateLockRequest{Path: "Readme.md", Reason: contract.LockReasonUser}); err != nil {
		t.Fatal(err)
	}
	overwrite := contract.PutFile("Readme.md", contract.BaseAny(), nil, "00000000", t0.UnixMilli(), false)
	if _, err := commit(laptop, overwrite); !contract.IsCode(err, contract.CodeLocked) {
		t.Errorf("another device's lock: %v", err)
	}

	// Case folding, parent_not_dir, never-synced paths.
	if _, err := commit(laptop, file("README.md")); !contract.IsCode(err, contract.CodeCaseConflict) {
		t.Errorf("case_conflict: %v", err)
	}
	if _, err := commit(laptop, file("Readme.md/x.txt")); !contract.IsCode(err, contract.CodeParentNotDir) {
		t.Errorf("parent_not_dir: %v", err)
	}
	for p, want := range map[string]bool{".env": true, "app/.env.local": true, ".env.example": false, "sub/.aws/config": true,
		"x/.git/hooks/pre-commit": true, "notes/task-sk.md": false} {
		_, err := commit(laptop, file(p))
		if got := contract.IsCode(err, contract.CodeNeverSyncedPath); got != want {
			t.Errorf("never synced %s: %v", p, err)
		}
	}
	override := file(".env")
	override.NeverSyncOverride = true
	if _, err := commit(laptop, override); err != nil {
		t.Errorf("neverSyncOverride: %v", err)
	}

	// Idempotency records are per writer (SEC-26).
	same := contract.CommitRequest{IdempotencyKey: "key-shared-000000001", Changes: []contract.Change{file("l.txt")}}
	if _, err := laptop.Commit(ctx, ns, same); err != nil {
		t.Fatal(err)
	}
	same.Changes = []contract.Change{file("m.txt")}
	if _, err := machine.Commit(ctx, ns, same); err != nil {
		t.Errorf("same key, other writer: %v", err)
	}

	// The mass-delete guard sums one writer's deletes over the window.
	var puts, firstDeletes, moreDeletes []contract.Change
	for i := range 60 {
		p := fmt.Sprintf("bulk/f%02d.txt", i)
		puts = append(puts, file(p))
		if i < 40 {
			firstDeletes = append(firstDeletes, contract.Delete(p, contract.BaseAny(), false))
		} else {
			moreDeletes = append(moreDeletes, contract.Delete(p, contract.BaseAny(), false))
		}
	}
	if _, err := commit(laptop, puts...); err != nil {
		t.Fatal(err)
	}
	if _, err := commit(machine, firstDeletes...); err != nil {
		t.Fatalf("40 deletes: %v", err)
	}
	held := contract.CommitRequest{IdempotencyKey: "key-held-0000000001", Changes: moreDeletes}
	_, err := machine.Commit(ctx, ns, held)
	_, again := machine.Commit(ctx, ns, held)
	guards := laptop.Guards()
	if !contract.IsCode(err, contract.CodeMassDeleteGuard) || !contract.IsCode(again, contract.CodeMassDeleteGuard) || len(guards) != 1 ||
		guards[0].DeleteCount != 60 || guards[0].Reason != contract.GuardServerThreshold {
		t.Fatalf("guard: %v %v %+v", err, again, guards)
	}
	conf, err := laptop.ResolveGuard(guards[0].ConfirmationID, true)
	if _, left := laptop.Entry(ns, "bulk/f59.txt"); err != nil || conf.State != contract.GuardConfirmed || conf.ResolvedSeq == nil || left {
		t.Errorf("resolve: %+v %v", conf, err)
	}

	// Agent layout and epoch fencing (modes.md §5.3).
	const ans, sid, fresh = "agt_claude", "0f8c2b9e-3a4d-4c5e-9f60-718293a4b5c6", "1f8c2b9e-3a4d-4c5e-9f60-718293a4b5c6"
	agent := func(s *Storage, p string, epoch int64) error {
		keyN++
		_, err := s.Commit(ctx, ans, contract.CommitRequest{IdempotencyKey: fmt.Sprintf("key-%016d", keyN),
			Changes: []contract.Change{file(p)}, Epochs: map[string]int64{p[9:45]: epoch}, Options: &contract.CommitOptions{AutoParents: &auto}})
		return err
	}
	if _, err := laptop.Commit(ctx, ans, contract.CommitRequest{IdempotencyKey: "key-agent-path-0001",
		Changes: []contract.Change{file("projects/x.jsonl")}}); !contract.IsCode(err, contract.CodeInvalidAgentPath) {
		t.Errorf("invalid_agent_path: %v", err)
	}
	laptop.SetSessionLease(sid, 3, machineID, laptopID, "")
	if err := agent(laptop, "sessions/"+sid+"/transcript.jsonl", 3); !contract.IsCode(err, contract.CodeStaleEpoch) {
		t.Errorf("non-holder: %v", err)
	}
	if err := agent(machine, "sessions/"+sid+"/transcript.jsonl", 2); !contract.IsCode(err, contract.CodeStaleEpoch) {
		t.Errorf("old epoch: %v", err)
	}
	if err := agent(machine, "sessions/"+sid+"/transcript.jsonl", 3); err != nil {
		t.Errorf("holder: %v", err)
	}
	laptop.SetSessionLease(fresh, 0, "", "", laptopID)
	if err := agent(laptop, "sessions/"+fresh+"/transcript.jsonl", 0); err != nil {
		t.Errorf("registrar at epoch 0: %v", err)
	}
	if err := agent(machine, "sessions/"+fresh+"/transcript.jsonl", 0); !contract.IsCode(err, contract.CodeStaleEpoch) {
		t.Errorf("not the registrar: %v", err)
	}
}
