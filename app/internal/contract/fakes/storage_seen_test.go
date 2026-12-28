package fakes

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// While Lunafold's own sessions are off, a computer writes a session that nobody holds with the version it goes on
// from (state.md §13.4).
func TestStorageSeen(t *testing.T) {
	const mac, pc, server = "dev_01m2h6rpe8nq3q1hhw4qwhkr9d", "dev_01m2h6rpe8nq3q1hhw4qwhkr9e", "dev_01m2h6rpe8nq3q1hhw4qwhkr9f"
	const sid = "0f8c2b9e-3a4d-4c5e-9f60-718293a4b5c6"
	path := "sessions/" + sid + "/transcript.jsonl"
	s := NewStorage(mac, "Mac", func() time.Time { return t0 })
	n, auto := 0, true
	commit := func(by *Storage, seen int64, epochs map[string]int64) error {
		n++
		_, err := by.Commit(context.Background(), "agt_claude", contract.CommitRequest{IdempotencyKey: fmt.Sprintf("key-%016d", n),
			Changes: []contract.Change{contract.PutFile(path, contract.BaseAny(), nil, "00000000", t0.UnixMilli()+int64(n), false)},
			Seen:    map[string]int64{sid: seen}, Epochs: epochs, Options: &contract.CommitOptions{AutoParents: &auto}})
		return err
	}
	stored := func() int64 { e, _ := s.Entry("agt_claude", path); return e.Version }
	code := func(what string, err error, want contract.ErrorCode) {
		t.Helper()
		if want == "" && err != nil || want != "" && !contract.IsCode(err, want) {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
	}

	s.SetSessionLease(sid, 1, "", mac, mac)
	code("with sessions of our own on", commit(s.As(pc, "PC"), 0, nil), contract.CodeStaleEpoch)

	s.SetSessionsOff(server)
	code("the first copy", commit(s.As(pc, "PC"), 0, nil), "")
	code("none was stored", commit(s, 0, nil), contract.CodeConflict)
	code("the stored version", commit(s, stored(), nil), "")
	code("a right epoch with an old version", commit(s, stored()-1, map[string]int64{sid: 1}), contract.CodeConflict)
	code("a server", commit(s.As(server, "Server"), stored(), nil), contract.CodeStaleEpoch)

	s.SetSessionLease(sid, 2, pc, mac, mac)
	code("a reply runs on the PC", commit(s, stored(), nil), contract.CodeStaleEpoch)
	code("the PC", commit(s.As(pc, "PC"), stored(), map[string]int64{sid: 2}), "")
}
