package fakes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// TestStorageFolderDeletes: the fake answers folder deletes as the router does (state.md §4.1,
// §4.3; router/test/folder-delete.test.ts runs the same cases against the router).
func TestStorageFolderDeletes(t *testing.T) {
	ctx := context.Background()
	s := NewStorage("dev_01m2h6rpe8nq3q1hhw4qwhkr9d", "Studio MacBook", func() time.Time { return t0 })
	other := s.As("dev_01m3f0e8y8fyaaajtar921sh8d", "cloud")
	const ns = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz"
	auto := true
	keyN := 0
	commitAs := func(st *Storage, changes ...contract.Change) (contract.CommitResult, error) {
		keyN++
		return st.Commit(ctx, ns, contract.CommitRequest{IdempotencyKey: fmt.Sprintf("key-%016d", keyN), Changes: changes,
			Options: &contract.CommitOptions{AutoParents: &auto}})
	}
	commit := func(changes ...contract.Change) (contract.CommitResult, error) { return commitAs(s, changes...) }
	must := func(res contract.CommitResult, err error) contract.CommitResult {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	file := func(p string, base *contract.Base) contract.Change {
		return contract.PutFile(p, base, nil, "00000000", t0.UnixMilli(), false)
	}
	exists := func(p string) bool { _, ok := s.Entry(ns, p); return ok }
	overlap := func(err error) bool {
		var e *contract.Error
		return errors.As(err, &e) && e.Code == contract.CodeInvalidRequest && e.Details["reason"] == "overlapping_changes"
	}

	// A directory's entries and then the directory, as plain deletes in one commit.
	must(commit(file("pkg/a.txt", contract.BaseAbsent()), file("pkg/dist/app.js", contract.BaseAbsent())))
	if _, err := commit(contract.Delete("pkg/a.txt", contract.BaseAny(), false), contract.Delete("pkg", contract.BaseAny(), false)); !contract.IsCode(err, contract.CodeDirNotEmpty) {
		t.Fatalf("pkg with an entry the writer did not name: %v, want dir_not_empty", err)
	}
	if !exists("pkg/a.txt") {
		t.Fatal("a refused commit removed pkg/a.txt")
	}
	must(commit(contract.Delete("pkg/dist/app.js", contract.BaseAny(), false), contract.Delete("pkg/a.txt", contract.BaseAny(), false),
		contract.Delete("pkg/dist", contract.BaseAny(), false), contract.Delete("pkg", contract.BaseAny(), false)))
	if exists("pkg") {
		t.Fatal("pkg is still there")
	}

	// A recursive subtree holds no other change, and a path appears once.
	must(commit(file("pkg/a.txt", contract.BaseAbsent())))
	if _, err := commit(contract.Delete("pkg", contract.BaseAny(), true), contract.Delete("pkg/a.txt", contract.BaseAny(), false)); !overlap(err) {
		t.Errorf("a delete below a recursive delete: %v", err)
	}
	if _, err := commit(contract.Delete("pkg/a.txt", contract.BaseAny(), false), contract.Delete("pkg/a.txt", contract.BaseAny(), false)); !overlap(err) {
		t.Errorf("a path named twice: %v", err)
	}
	if _, err := commit(contract.Move("pkg", "moved", contract.BaseAny(), nil), file("pkg/b.txt", contract.BaseAbsent())); !overlap(err) {
		t.Errorf("a put below a move's source: %v", err)
	}

	// A recursive delete with seenSeq leaves what was written after it, and the directories above.
	seen := must(commit(file("d/a.txt", contract.BaseAbsent()), file("d/b.txt", contract.BaseAbsent()), file("d/sub/c.txt", contract.BaseAbsent()))).Seq
	dir, _ := s.Entry(ns, "d")
	later := must(commitAs(other, file("d/new.txt", contract.BaseAbsent()), file("d/a.txt", contract.BaseAny()), file("d/deep/x/z.txt", contract.BaseAbsent()))).Seq
	res := must(commit(contract.DeleteSeen("d", contract.BaseVersion(dir.Version), seen)))
	r := res.Results[0]
	if r.Affected != 3 || r.Entry == nil || r.Entry.Path != "d" || r.Kept == nil || r.Kept.Count != 3 ||
		!slices.Equal(r.Kept.Paths, []string{"d/a.txt", "d/deep/x/z.txt", "d/new.txt"}) {
		t.Fatalf("result %+v kept %+v", r, r.Kept)
	}
	for _, p := range []string{"d", "d/a.txt", "d/new.txt", "d/deep", "d/deep/x", "d/deep/x/z.txt"} {
		if !exists(p) {
			t.Errorf("%s is gone", p)
		}
	}
	for _, p := range []string{"d/b.txt", "d/sub", "d/sub/c.txt"} {
		if exists(p) {
			t.Errorf("%s is still there", p)
		}
	}
	if e, _ := s.Entry(ns, "d/a.txt"); e.Version != later {
		t.Errorf("d/a.txt version %d, want the other writer's %d", e.Version, later)
	}
	page, err := s.Changes(ctx, ns, res.Seq-1, contract.ChangesOptions{})
	if err != nil || len(page.Changes) != 1 || len(page.Changes[0].Items) != 3 {
		t.Fatalf("feed of the delete: %+v %v", page.Changes, err)
	}

	// Once the writer has seen everything the same delete takes the rest; so does one without seenSeq.
	all := must(commit(contract.DeleteSeen("d", contract.BaseVersion(dir.Version), res.Seq)))
	if all.Results[0].Entry != nil || all.Results[0].Kept != nil || all.Results[0].Affected != 6 || exists("d") {
		t.Fatalf("result %+v", all.Results[0])
	}
	must(commit(file("e/a.txt", contract.BaseAbsent())))
	must(commitAs(other, file("e/new.txt", contract.BaseAbsent())))
	if plain := must(commit(contract.Delete("e", contract.BaseAny(), true))); plain.Results[0].Affected != 3 || plain.Results[0].Kept != nil || exists("e") {
		t.Fatalf("a recursive delete without seenSeq: %+v", plain.Results[0])
	}
}
