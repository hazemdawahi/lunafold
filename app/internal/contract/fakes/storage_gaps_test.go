package fakes

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// TestStorageContractGaps covers rules of state.md the fake used to skip (docs/build/A1.md issues 11
// and 22, A2.md issue 31; docs/integration/decisions-device.md).
func TestStorageContractGaps(t *testing.T) {
	ctx := context.Background()
	s := NewStorage("dev_01m2h6rpe8nq3q1hhw4qwhkr9d", "Studio MacBook", func() time.Time { return t0 })
	const ns = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz"
	const agt = "agt_claude"
	auto := true
	keyN := 0
	commitIn := func(space string, changes ...contract.Change) (contract.CommitResult, error) {
		keyN++
		return s.Commit(ctx, space, contract.CommitRequest{IdempotencyKey: fmt.Sprintf("key-%016d", keyN), Changes: changes,
			Options: &contract.CommitOptions{AutoParents: &auto}})
	}
	commit := func(changes ...contract.Change) (contract.CommitResult, error) { return commitIn(ns, changes...) }
	file := func(p string) contract.Change {
		return contract.PutFile(p, contract.BaseAbsent(), nil, "00000000", t0.UnixMilli(), false)
	}
	details := func(err error) map[string]any {
		t.Helper()
		var e *contract.Error
		if !errors.As(err, &e) {
			t.Fatalf("not a contract error: %v", err)
		}
		return e.Details
	}

	// state.md §5.1: invalid paths are refused before anything else.
	for _, p := range []string{"../evil.txt", "a//b.txt", "a/./b.txt", "/abs.txt", "dir/", "tab\there.txt", `back\slash.txt`, "é.txt"} {
		if _, err := commit(file(p)); !contract.IsCode(err, contract.CodeInvalidPath) {
			t.Errorf("path %q: %v, want invalid_path", p, err)
		}
	}

	// not_found names the path.
	del := contract.Change{Op: contract.OpDelete, Path: "missing.txt"}
	if _, err := commit(del); !contract.IsCode(err, contract.CodeNotFound) || details(err)["path"] != "missing.txt" {
		t.Errorf("delete of a missing path: %v", err)
	}

	// The entry keeps neverSyncOverride (state.md §10.3).
	over := file(".env")
	over.NeverSyncOverride = true
	if _, err := commit(over); err != nil {
		t.Fatal(err)
	}
	if e, _ := s.Entry(ns, ".env"); !e.NeverSyncOverride {
		t.Error("the stored entry lost neverSyncOverride")
	}

	// Never-synced names match case-insensitively in a case-insensitive space, and only there.
	if _, err := commit(file("app/.ENV")); !contract.IsCode(err, contract.CodeNeverSyncedPath) {
		t.Errorf("app/.ENV in a case-insensitive space: %v", err)
	}
	const cs = "spc_01m4ct3ve8hmpcbsmmqz5y9jz0"
	s.SetCaseInsensitive(cs, false)
	if _, err := commitIn(cs, file("app/.ENV")); err != nil {
		t.Errorf("app/.ENV in a case-sensitive space: %v", err)
	}
	if _, err := commitIn(cs, file("Readme.md"), file("README.md")); err != nil {
		t.Errorf("case variants in a case-sensitive space: %v", err)
	}

	// Never-synced names are refused in agent namespaces too, without overrides (state.md §14.5).
	if _, err := commitIn(agt, file("memory/.env")); !contract.IsCode(err, contract.CodeNeverSyncedPath) {
		t.Errorf("memory/.env in %s: %v", agt, err)
	}
	agentOver := file("memory/.env")
	agentOver.NeverSyncOverride = true
	if _, err := commitIn(agt, agentOver); !contract.IsCode(err, contract.CodeNeverSyncedPath) {
		t.Errorf("override in %s: %v", agt, err)
	}

	// An auto-created parent is checked for case collisions (state.md §5.3).
	if _, err := commit(file("Docs/a.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := commit(file("docs/b.txt")); !contract.IsCode(err, contract.CodeCaseConflict) || details(err)["existingPath"] != "Docs" {
		t.Errorf("auto parent docs next to Docs: %v", err)
	}

	// commitMaxAffectedEntries caps the entries one commit touches (413 too_large). The case-sensitive
	// space keeps the 10001 puts free of fold scans.
	for c := 0; c*contract.CommitMaxChanges < contract.CommitMaxAffectedEntries; c++ {
		var changes []contract.Change
		for i := range contract.CommitMaxChanges {
			changes = append(changes, file(fmt.Sprintf("big/%05d.txt", c*contract.CommitMaxChanges+i)))
		}
		if _, err := commitIn(cs, changes...); err != nil {
			t.Fatal(err)
		}
	}
	recursive := true
	_, err := commitIn(cs, contract.Change{Op: contract.OpDelete, Path: "big", Recursive: &recursive})
	if !contract.IsCode(err, contract.CodeTooLarge) || details(err)["limitName"] != "commitMaxAffectedEntries" {
		t.Errorf("recursive delete of %d entries: %v", contract.CommitMaxAffectedEntries+1, err)
	}
}
