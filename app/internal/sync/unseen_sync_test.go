package sync

import (
	"context"
	"sync"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A branch that was kept and a file that came back are said until the person saw it, also after the program began again.
func TestNewsOutliveARestartUntilTheyWereSeen(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	a.gitRepo(objectID("x"))
	a.write("note.txt", "v0")
	a.flush()
	b.apply()
	c.mu.Lock()
	c.gitAuth = "dev_alpha"
	c.mu.Unlock()
	y, w := objectID("alpha work"), objectID("beta work")
	a.writeObject(y)
	a.write(".git/refs/heads/main", y+"\n")
	a.flush()
	b.writeObject(w)
	b.write(".git/refs/heads/main", w+"\n")
	b.flush()
	b.flush()
	var once sync.Once
	b.st.mu.Lock()
	b.st.onCommit = func(contract.CommitRequest) error { // changed elsewhere before the delete of b comes to the hub
		once.Do(func() { c.commitAs("dev_gamma", "Gamma", c.fileChange("note.txt", "of Gamma", contract.BaseAny())) })
		return nil
	}
	b.st.mu.Unlock()
	b.remove("note.txt")
	b.flush()
	b.apply()
	b.mustRead("note.txt", "of Gamma")
	says := func(when string, want int) {
		t.Helper()
		for _, code := range []contract.WarningCode{contract.WarnConflictBranch, contract.WarnDeleteKept} {
			if got := b.warnings(code); len(got) != want {
				t.Errorf("%s: %d of %s, want %d: %+v", when, len(got), code, want, got)
			}
		}
	}
	says("at once", 1)
	for range 2 {
		b.restart()
		says("after a restart", 1)
	}
	b.s.Seen()
	b.onEngine(func(context.Context, *engine) error { return nil }) // Seen waits for nobody
	says("seen, and the program goes on", 1)
	b.restart()
	says("seen, after a restart", 0)
}
