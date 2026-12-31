package sync

import (
	"runtime"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// A computer was away for longer than the router keeps its log, and both sides worked on meanwhile. The
// router cannot say any more what changed since it left (410 feed_expired, state.md §6), so it compares
// the whole index with what it knew. Nothing newer is overwritten or deleted, both versions of a file
// that both changed are kept, and its own new work goes up.
func TestAwayPastTheHistory(t *testing.T) { awayPastTheHistory(t, false) }

// The same when the disk has another number at the return, as a restart can give it (D-710). The number is
// part of what a computer knows its folder by (the tree identity, state.md §9).
func TestAwayPastTheHistoryWithAnotherDiskNumber(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows this is the volume's own number, which no restart changes: another one is another disk")
	}
	awayPastTheHistory(t, true)
}

// awayPastTheHistory is the story of both tests. Alpha is the computer that was away, Beta the one that
// worked on. The files are named after what happens to them, and their text after who wrote it.
func awayPastTheHistory(t *testing.T, anotherDiskNumber bool) {
	c, a, b := syncedPair(t, map[string]string{
		"untouched.txt": "old", "alpha-edits.txt": "old", "beta-edits.txt": "old", "both-edit.txt": "old",
		"alpha-deletes.txt": "old", "beta-deletes.txt": "old", "both-delete.txt": "old",
		"alpha-edits-beta-deletes.txt": "old", "beta-edits-alpha-deletes.txt": "old",
		"alpha-drops/plain.txt": "old", "beta-drops/plain.txt": "old", "beta-drops/alpha-edits.txt": "old",
	})
	a.stop()
	for _, p := range []string{"alpha-edits.txt", "both-edit.txt", "alpha-edits-beta-deletes.txt",
		"beta-drops/alpha-edits.txt", "alpha-adds.txt", "both-add.txt"} {
		a.write(p, "alpha")
	}
	for _, p := range []string{"alpha-deletes.txt", "both-delete.txt", "beta-edits-alpha-deletes.txt", "alpha-drops"} {
		a.remove(p)
	}
	for _, p := range []string{"beta-edits.txt", "both-edit.txt", "beta-edits-alpha-deletes.txt",
		"alpha-drops/beta-adds.txt", "beta-adds.txt", "both-add.txt"} {
		b.write(p, "beta")
	}
	for _, p := range []string{"beta-deletes.txt", "both-delete.txt", "alpha-edits-beta-deletes.txt", "beta-drops"} {
		b.remove(p)
	}
	a.write("both-add-the-same.txt", "same")
	b.write("both-add-the-same.txt", "same")
	b.flush()
	if anotherDiskNumber {
		st, err := openStore(a.stateDir)
		if err != nil {
			t.Fatal(err)
		}
		_, _, meta, err := st.load(testNS)
		if err != nil || meta.Tree == nil {
			t.Fatalf("Alpha saved no tree identity: %v", err)
		}
		meta.Tree.Fsid = "not " + meta.Tree.Fsid
		if err := st.save(testNS, nil, nil, &meta); err != nil {
			t.Fatal(err)
		}
		if err := st.close(); err != nil {
			t.Fatal(err)
		}
	}

	// Alpha comes back as the runtime does it: it looks at its folder first, and what it finds waits for
	// the connection. The welcome names the head, and only then the connection counts as there.
	welcome, _ := a.router.Welcome()
	a.router = fakes.NewRouter()
	a.begin()
	eventually(t, 10*time.Second, "Alpha to wait for the router", func() bool { return a.s.Status()[0].PendingUploads > 0 })
	head, listed := c.base.Head(testNS), a.st.indexCalls()
	a.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "the change feed no longer reaches that seq").
		WithDetails(map[string]any{"oldestSeq": head}))
	a.s.OnHead(testNS, head)
	welcome.ServerTime = time.Now().UnixMilli()
	a.router.SetWelcome(welcome)
	a.router.SetState(contract.ConnReady)
	c.sendHeads(a, b)

	c.agree(map[string]string{
		"untouched.txt":                       "old",
		"alpha-edits.txt":                     "alpha",
		"beta-edits.txt":                      "beta",
		"both-edit.txt":                       "beta",
		"both-edit (conflict from Alpha).txt": "alpha",
		"alpha-edits-beta-deletes.txt":        "alpha",
		"beta-edits-alpha-deletes.txt":        "beta",
		"alpha-drops":                         "(folder)",
		"alpha-drops/beta-adds.txt":           "beta",
		"beta-drops":                          "(folder)",
		"beta-drops/alpha-edits.txt":          "alpha",
		"alpha-adds.txt":                      "alpha",
		"beta-adds.txt":                       "beta",
		"both-add.txt":                        "beta",
		"both-add (conflict from Alpha).txt":  "alpha",
		"both-add-the-same.txt":               "same",
	}, a, b)
	if a.st.indexCalls() == listed {
		t.Fatal("Alpha never read the whole index, so this test did not go past the history")
	}
}
