package sync

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Whether another device had the session since its lease was lost decides what becomes of its folder (state.md §8.2,
// D-450). Until that is known, also after a restart of the program, the folder stays as it is.
func TestSyncALossWaitsUntilItIsKnownWhoHadTheSession(t *testing.T) {
	for _, tc := range []struct{ kept, restart bool }{{true, false}, {true, true}, {false, false}, {false, true}} {
		t.Run(fmt.Sprintf("kept %v, restarted %v", tc.kept, tc.restart), func(t *testing.T) {
			c, a, b := syncedPair(t, map[string]string{"proj/a.txt": "v0", "proj/b.txt": "v0", "proj/gone.txt": "v0", "proj/dir/c.txt": "v0"})
			l := contract.LostLease{SessionID: "s1", Epoch: 4, SpaceID: testNS, Cwd: "proj", LastAck: time.Now().Add(-time.Second)}
			a.s.OnLeaseLost(l)
			a.write("proj/a.txt", "agent")
			a.remove("proj/gone.txt")
			a.mv("proj/dir", "proj/moved")
			l.Until = tick()
			a.s.OnLeaseLost(l)
			b.write("proj/b.txt", "elsewhere")
			b.flush()
			n := len(a.st.committedPaths())
			a.flush()
			a.rescan()
			if tc.restart {
				a.restart()
				a.flush()
			}
			if got := a.st.committedPaths(); len(got) != n {
				t.Fatalf("committed %v before it was known who had the session", got[n:])
			}
			a.mustRead("proj/b.txt", "v0")
			a.s.SettleLoss("s1", 3, true) // an earlier lease of the session
			if open := a.s.OpenLosses(); len(open) != 1 || open[0].SessionID != "s1" || open[0].Epoch != 4 || open[0].SpaceID != testNS || open[0].Cwd != "proj" {
				t.Fatalf("open losses %+v", open)
			}

			a.s.SettleLoss("s1", 4, tc.kept)
			if open := a.s.OpenLosses(); len(open) != 0 {
				t.Fatalf("open losses %+v after the answer", open)
			}
			a.flush()
			a.mustRead("proj/b.txt", "elsewhere")
			remote := strings.Join(c.remotePaths("proj/"), ",")
			if tc.kept {
				if got := c.remoteContent("proj/a.txt"); got != "agent" || c.remoteContent("proj/moved/c.txt") != "v0" || remote != "proj/a.txt,proj/b.txt,proj/moved,proj/moved/c.txt" {
					t.Fatalf("remote proj/a.txt %q, all %s", got, remote)
				}
				if w := a.report().Warnings; len(w) != 0 {
					t.Fatalf("warnings %+v of a session that stayed", w)
				}
				return
			}
			a.mustRead("proj/a.txt", "v0")
			a.mustRead("proj/gone.txt", "v0")
			a.mustRead("proj/dir/c.txt", "v0")
			if _, content := c.conflictCopy("proj/a.txt", "Alpha"); content != "agent" {
				t.Fatalf("the conflict copy holds %q", content)
			}
			if got := strings.Split(a.lostPaths(), ","); !slices.Contains(got, "proj/a.txt") || !slices.Contains(got, "proj/gone.txt") || !slices.Contains(got, "proj/dir") {
				t.Fatalf("the warning names %v", got)
			}
		})
	}
}

// A session that stayed here needs no end of its agent: what that still writes is ordinary at once, and the report of
// its end, which comes later, takes nothing back.
func TestSyncAKeptSessionDoesNotWaitForItsAgent(t *testing.T) {
	c, a, _ := syncedPair(t, map[string]string{"proj/a.txt": "v0", "proj/gone.txt": "v0"})
	l := contract.LostLease{SessionID: "s1", Epoch: 4, SpaceID: testNS, Cwd: "proj", LastAck: time.Now().Add(-time.Second)}
	a.s.OnLeaseLost(l)
	a.write("proj/a.txt", "agent")
	a.s.SettleLoss("s1", 4, true)
	a.flush()
	if got := c.remoteContent("proj/a.txt"); got != "agent" {
		t.Fatalf("remote proj/a.txt %q", got)
	}
	a.write("proj/late.txt", "agent, while it stopped")
	a.remove("proj/gone.txt")
	l.Until = tick()
	a.s.OnLeaseLost(l)
	a.flush()
	if open, got := a.s.OpenLosses(), strings.Join(c.remotePaths("proj/"), ","); len(open) != 0 || got != "proj/a.txt,proj/late.txt" {
		t.Fatalf("open losses %+v, remote %s", open, got)
	}
	if w := a.report().Warnings; len(w) != 0 {
		t.Fatalf("warnings %+v", w)
	}
}

// A loss that an older program kept names no session, so nobody can be asked: it counts as one of a session that another
// device had, as that program took it.
func TestSyncALossOfAnOlderProgramIsNotKept(t *testing.T) {
	c, a, _ := syncedPair(t, map[string]string{"proj/a.txt": "v0"})
	lastAck := tick()
	a.onEngine(func(_ context.Context, e *engine) error {
		e.meta.Losses, e.metaDirty = []loss{{Root: "proj", LastAck: lastAck.UnixNano()}}, true
		return nil
	})
	a.stop()
	a.write("proj/a.txt", "agent")
	a.start()
	if open := a.s.OpenLosses(); len(open) != 0 {
		t.Fatalf("open losses %+v", open)
	}
	a.flush()
	if _, content := c.conflictCopy("proj/a.txt", "Alpha"); content != "agent" || c.remoteContent("proj/a.txt") != "v0" {
		t.Fatalf("the conflict copy holds %q, the remote file %q", content, c.remoteContent("proj/a.txt"))
	}
}
