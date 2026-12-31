package hubtest

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// refused: the hub says this, and its details hold what `want` holds.
func refused(t *testing.T, err error, code contract.ErrorCode, want map[string]any) *contract.Error {
	t.Helper()
	var e *contract.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
	raw, _ := json.Marshal(e.Details)
	var details map[string]any
	_ = json.Unmarshal(raw, &details)
	for k, v := range want {
		if details[k] != v {
			t.Fatalf("%s: details %s, want %s = %v", code, raw, k, v)
		}
	}
	return e
}

// What one machine signed goes through the real hub and checks out on every other one, and the hub refuses the rest.
func TestSignedChangesAtTheHub(t *testing.T) {
	w := Open(t)
	version := func(v int64) *contract.Base { return contract.BaseVersion(v) }

	t.Run("what one signs the others read", func(t *testing.T) {
		dir := w.Mac.Signed(contract.Mkdir("work", &contract.Base{Absent: true}, 1), 0)
		link := w.Mac.Signed(contract.PutSymlink("work/link", &contract.Base{Absent: true}, "café.txt", 5), 0)
		r, err := w.Mac.Commit(dir, link)
		w.must(err)
		file, v := w.GPU.Put("work/café.txt", "hello\n", nil, 0)
		entries, gone := w.Air.Index("work")
		if len(entries) != 3 || len(gone) != 0 {
			t.Fatalf("%d entries and %d deletes", len(entries), len(gone))
		}
		for _, e := range entries {
			by, err := w.Air.Checks(e)
			if want := map[bool]string{true: w.GPU.ID, false: w.Mac.ID}[e.Path == "work/café.txt"]; err != nil || by.ID != want {
				t.Errorf("%s: %s, %v", e.Path, by.ID, err)
			}
		}
		if got := w.Air.Feed(r.Seq); len(got) != 1 || *got[0].Entry.Signed != *file.Signed {
			t.Fatalf("the feed says %+v", got)
		}

		del := w.Air.Signed(contract.Delete("work/café.txt", version(v), false), file.Signed.Stamp)
		_, err = w.Air.Commit(del)
		w.must(err)
		_, gone = w.GPU.Index("work")
		if len(gone) != 1 || gone[0].Signed != *del.Signed {
			t.Fatalf("the deletes are %+v", gone)
		}
		if by, err := w.GPU.ChecksGone(gone[0].Path, gone[0].Signed); err != nil || by.ID != w.Air.ID {
			t.Fatalf("%s, %v", by.ID, err)
		}
		if item := w.GPU.Feed(v)[0]; item.Op != contract.OpDelete || *item.Signed != *del.Signed {
			t.Fatalf("the feed says %+v", item)
		}
		again := w.Mac.SignedAs(contract.Change{Op: OpSign, Path: "work/café.txt", Base: &contract.Base{Absent: true}},
			contract.Entry{Path: "work/café.txt", Kind: contract.EntryKind(contract.ChangeGone)}, del.Signed.Stamp)
		_, err = w.Mac.Commit(again)
		w.must(err)
		if _, gone = w.Air.Index("work"); len(gone) != 1 || gone[0].Signed != *again.Signed {
			t.Fatalf("signed again: %+v", gone)
		}
	})

	t.Run("no signature", func(t *testing.T) {
		_, err := w.Mac.Commit(Change{Change: w.Mac.File("u.txt", "u", nil)})
		refused(t, err, contract.CodeInvalidRequest, map[string]any{"field": "changes", "reason": "unsigned"})
	})
	t.Run("more than one path", func(t *testing.T) {
		c := contract.Delete("work", &contract.Base{Any: true}, true)
		_, err := w.Mac.Commit(w.Mac.Signed(c, 0))
		refused(t, err, contract.CodeInvalidRequest, map[string]any{"field": "changes", "reason": "unsigned"})
		_, err = w.Mac.Commit(Change{Change: contract.Move("work", "work2", &contract.Base{Any: true}, nil)})
		refused(t, err, contract.CodeInvalidRequest, map[string]any{"field": "changes", "reason": "unsigned"})
	})
	t.Run("the name of another machine", func(t *testing.T) {
		_, err := w.GPU.Commit(w.Mac.Signed(w.Mac.File("w.txt", "w", nil), 0))
		refused(t, err, contract.CodeForbidden, map[string]any{"reason": "writer"})
	})
	t.Run("what only a computer does", func(t *testing.T) {
		c := w.GPU.File(".env", "A=1", nil)
		c.NeverSyncOverride = true
		_, err := w.GPU.Commit(w.GPU.Signed(c, 0))
		refused(t, err, contract.CodeForbidden, map[string]any{"reason": "rights"})
		f, v := w.Mac.Put("x.txt", "x", nil, 0)
		_, err = w.GPU.Commit(w.GPU.SignedAs(contract.Change{Op: OpSign, Path: "x.txt", Base: version(v)}, EntryOf(f.Change), f.Signed.Stamp))
		refused(t, err, contract.CodeForbidden, map[string]any{"reason": "rights"})
	})
	t.Run("a format of tomorrow", func(t *testing.T) {
		c := w.Mac.Signed(w.Mac.File("f.txt", "f", nil), 0)
		c.Signed.Format = 2
		_, err := w.Mac.Commit(c)
		refused(t, err, contract.CodeNotSupported, map[string]any{"capability": "signed"})
	})
	t.Run("a stamp that is not above the one before it", func(t *testing.T) {
		c := w.Mac.Signed(w.Mac.File("s.txt", "s", nil), 0)
		c.Signed.Before = c.Signed.Stamp
		_, err := w.Mac.Commit(c)
		refused(t, err, contract.CodeInvalidRequest, map[string]any{"field": "signed", "reason": "stamp"})
	})
	t.Run("a writer that has not seen what is there", func(t *testing.T) {
		one, v := w.Mac.Put("k.txt", "one", nil, 0)
		next := w.Air.File("k.txt", "two", version(v))
		_, err := w.Air.Commit(w.Air.Signed(next, one.Signed.Stamp-1))
		refused(t, err, contract.CodeConflict, nil)
		_, err = w.Air.Commit(w.Air.Signed(next, one.Signed.Stamp))
		w.must(err)
		entries, _ := w.Mac.Index("k.txt")
		del := w.Mac.Signed(contract.Delete("k.txt", version(entries[0].Version), false), entries[0].Signed.Stamp)
		_, err = w.Mac.Commit(del)
		w.must(err)
		_, err = w.Air.Commit(w.Air.Signed(w.Air.File("k.txt", "three", nil), one.Signed.Stamp))
		raw, _ := json.Marshal(refused(t, err, contract.CodeConflict, nil).Details)
		var details struct {
			Conflicts []struct {
				Current *Entry `json:"current"`
				Gone    *Gone  `json:"gone"`
			} `json:"conflicts"`
		}
		w.must(json.Unmarshal(raw, &details))
		if c := details.Conflicts; len(c) != 1 || c[0].Current != nil || c[0].Gone == nil || c[0].Gone.Signed != *del.Signed {
			t.Fatalf("the conflict says %s", raw)
		}
	})
	t.Run("the hub's own restore", func(t *testing.T) {
		err := w.Mac.Do(http.MethodPost, w.Mac.ns("restore"), map[string]any{"idempotencyKey": "hubtest-restore-000001", "path": "k.txt", "seq": 1}, nil)
		refused(t, err, contract.CodeForbidden, map[string]any{"reason": "unsigned"})
	})

	// The server loses the files: it waits as one that never had the yes (whole-folder.md §2), and what it wrote locks no path.
	t.Run("a server without the files", func(t *testing.T) {
		_, v := w.GPU.Put("g.txt", "of the server", nil, 0)
		w.Relist(func(l *contract.MachineList) {
			l.Machines[slices.IndexFunc(l.Machines, func(m contract.Machine) bool { return m.ID == w.GPU.ID })].Files = ""
		})
		_, err := w.GPU.Commit(w.GPU.Signed(contract.Delete("g.txt", version(v), false), 0))
		refused(t, err, contract.CodeForbidden, map[string]any{"reason": "waits_for_yes"})
		refused(t, w.GPU.Do(http.MethodGet, w.GPU.ns("index?prefix="), nil, nil), contract.CodeForbidden, map[string]any{"reason": "waits_for_yes"})
		entries, _ := w.Mac.Index("g.txt")
		if _, err := w.Mac.Checks(entries[0]); !errors.Is(err, signing.ErrMayNot) {
			t.Fatalf("got %v", err)
		}
		if _, v2 := w.Mac.Put("g.txt", "of the computer", version(v), 0); v2 <= v {
			t.Fatalf("version %d after %d", v2, v)
		}
	})
}
