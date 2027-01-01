package sync

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Many changes of a server, which the hub holds (state.md §9): after a no the server has the text of before again, and its own is kept. It
// does not ask for the same changes again. After the hub's own end of the wait they are asked for once more, and nothing is replaced.
func TestManyChangesThatThePersonDoesNotWant(t *testing.T) {
	for _, decision := range []contract.GuardState{contract.GuardRejected, contract.GuardExpired} {
		t.Run(string(decision), func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			names := bulk(a, "shop", 5)
			a.flush()
			box := c.device("Box", contract.DeviceMachine)
			box.apply()
			box.allThere(names, true)

			id, asked, holds := strings.ToLower(contract.NewID(contract.IDPrefixConfirmation, time.Now())), 0, true
			box.st.mu.Lock()
			box.st.onCommit = func(req contract.CommitRequest) error {
				for _, ch := range req.Changes {
					if holds && ch.Op == contract.OpPut && strings.HasPrefix(ch.Path, "shop/f") {
						asked++
						return guardErr(id, contract.GuardMassChange)
					}
				}
				return nil
			}
			box.st.mu.Unlock()
			for _, p := range names {
				box.write(p, "new "+p)
			}
			box.flush()
			box.write("shop/f000.txt", "newer still") // the job goes on while they wait
			if g := box.s.Guards(); len(g) != 1 || g[0].Reason != string(contract.GuardMassChange) {
				t.Fatalf("%+v", g)
			}
			was := asked
			box.s.OnGuardResolved(contract.GuardResolvedMsg{ConfirmationID: id, Namespace: testNS, Decision: string(decision)})
			box.rescan()
			box.apply()
			box.flush()
			if decision != contract.GuardRejected {
				box.mustRead(names[1], "new "+names[1])
				if asked == was || len(box.s.Guards()) != 1 {
					t.Errorf("not asked for again: %d, %+v", asked-was, box.s.Guards())
				}
				return
			}
			eventually(t, 10*time.Second, "the older text is back", func() bool {
				return !slices.ContainsFunc(names, func(p string) bool { text, _ := box.read(p); return text != "text "+p })
			})
			box.flush()
			if asked != was || len(box.s.Guards()) != 0 {
				t.Errorf("asked for again: %d, %+v", asked-was, box.s.Guards())
			}
			kept := map[string]string{}
			_ = filepath.WalkDir(filepath.Dir(box.stateDir), func(p string, d os.DirEntry, _ error) error {
				if raw, err := os.ReadFile(p); err == nil && strings.Contains(filepath.ToSlash(p), "/kept/files/") {
					kept[filepath.Base(p)] = string(raw)
				}
				return nil
			})
			if len(kept) != 5 || kept["f000.txt"] != "newer still" || kept["f001.txt"] != "new shop/f001.txt" {
				t.Errorf("kept: %q", kept)
			}
			a.apply()
			a.mustRead(names[1], "text "+names[1])
			// What the server writes from now on is a change like any other.
			holds = false
			box.write(names[1], "later")
			box.flush()
			a.apply()
			a.mustRead(names[1], "later")
		})
	}
}
