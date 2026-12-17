package agentstate_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// TestSessionLargeWarnsAndFlushKeepsItsBudget: a lazy set above sessionLazyWarnBytes raises
// session_large {sessionId, bytes} (state.md §13.3); the handoff flush uploads changed lazy files
// only up to that budget and does not read a file that cannot fit (handoff.md R4, CR-9).
func TestSessionLargeWarnsAndFlushKeepsItsBudget(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "hello"), reply(t, "a1", "msg_1", lap.space, 2, text("hi")))
	dir := filepath.Join(lap.cfg, "projects", lap.a.ProjectDirName(lap.space), sid, "workflows")
	writeFile(t, filepath.Join(dir, "small.bin"), "small")
	f, err := os.Create(filepath.Join(dir, "big.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(contract.SessionLazyWarnBytes + 1); err != nil { // sparse: nothing is written
		t.Fatal(err)
	}
	f.Close()

	if _, err := lap.s.FlushSession(context.Background(), sid, 1); err != nil {
		t.Fatal(err)
	}
	var warned *contract.Warning
	for _, wn := range lap.s.Warnings() {
		if wn.Code == contract.WarnSessionLarge {
			warned = &wn
		}
	}
	if want := int64(contract.SessionLazyWarnBytes + 1 + len("small")); warned == nil ||
		warned.Details["sessionId"] != sid || warned.Details["bytes"] != want {
		t.Fatalf("warnings = %+v", lap.s.Warnings())
	}
	if _, ok := w.stored(t, "sessions/"+sid+"/dir/workflows/big.bin"); ok {
		t.Fatal("a lazy file above the flush budget was uploaded")
	}
	if got, ok := w.stored(t, "sessions/"+sid+"/dir/workflows/small.bin"); !ok || got != "small" {
		t.Fatalf("small lazy file = %q, %v", got, ok)
	}
}
