package sync

import (
	"context"
	"fmt"
	"slices"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// First copies (state.md §2.5) and the files of a living folder: those that change while a round sends them (§4.1), and
// the two flushes of a release (handoff.md §2.1 R4).

// A first copy sends each small file as it is right before its request, without another question. It goes on without a
// larger one that changed, which comes right after it. So nothing half is stored, and no file holds up the others.
func TestAFirstCopyTakesItsFilesAsTheyAre(t *testing.T) {
	r, h := newFullRig(t, 200*gb, func(d *device) { d.project("p1", gb, 1) })
	const files = 40 // more than one part of the contents
	for i := range files {
		r.d.write(fmt.Sprintf("big/%02d.bin", i), text(fmt.Sprint(i), gb))
	}
	r.d.write("big/.git/HEAD", "ref: refs/heads/main\n")
	small, large := fmt.Sprintf("big/%02d.bin", files-1), "big/large.bin"
	r.d.write(large, text("large", 3*gb))
	before := map[string]string{small: text(fmt.Sprint(files-1), gb), large: text("large", 3*gb)}
	var mu gosync.Mutex // several requests run at the same time
	changed, sent := false, map[string]int{}
	r.d.st.onPutBlobs = func(_ context.Context, blobs []contract.BlobSource) error {
		mu.Lock()
		defer mu.Unlock()
		for _, b := range blobs {
			sent[b.SHA256]++
		}
		if !changed {
			changed = true
			r.d.write(small, text("another one", gb))
			r.d.write(large, text("another large one", 3*gb))
		}
		return nil
	}
	var first []string
	r.d.st.onCommit = func(req contract.CommitRequest) error {
		if first == nil {
			first = requestPaths(req)
		}
		return nil
	}
	h.change(func() { h.asks = 0 })
	r.e.notify([]string{"big"}, false)
	r.until("the project", 100*time.Millisecond, 10*time.Second, func() bool { w, _ := r.d.whole("big"); return w })
	if !slices.Contains(first, small) || slices.Contains(first, large) {
		t.Fatalf("the first commit: %v", first)
	}
	for p, was := range before {
		if _, stored := r.c.base.Blob(contract.SHA256Hex([]byte(was))); stored {
			t.Errorf("%s went as it was before it changed", p)
		}
	}
	if want := files + 1 + 1 + 1; h.asks != want { // HEAD, the large one, and the large one again
		t.Errorf("%d contents were asked for, want %d", h.asks, want)
	}
	mu.Lock()
	defer mu.Unlock()
	for sha, n := range sent {
		if n > 1 {
			t.Errorf("the content %s went %d times", sha, n)
		}
	}
	r.until("the end", 100*time.Millisecond, 10*time.Second, r.allUp)
	r.d.quiet()
}

// A file that never stands still goes up once a minute (§4.1). When that is due, it goes before the next part of a first copy,
// which can take hours.
func TestABusyFileGoesBeforeTheNextPart(t *testing.T) {
	r, _ := newFullRig(t, 3*gb, func(d *device) { d.project("p1", gb, 1) })
	if err := r.e.call(r.ctx, func(context.Context) error {
		for _, tc := range []struct {
			due  time.Duration
			busy bool
			want bool
		}{{0, false, false}, {time.Second, true, false}, {0, true, true}} {
			clear(r.e.busy)
			if tc.busy {
				r.e.busy["p1/a.txt"] = true
			}
			if r.e.busyAt = r.clk.Now().Add(tc.due); r.e.beforeFirst() != tc.want {
				t.Errorf("due in %v, busy %v: something goes first %v, want %v", tc.due, tc.busy, !tc.want, tc.want)
			}
		}
		clear(r.e.busy)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// What waits for room is only here, and Unsent says so: who takes this computer's sync away asks it. For a release at rest
// it is no reason to call the folder incomplete, in both of its flushes, and none of them sends it.
func TestAReleaseAtRestIsCompleteWithoutWhatWaits(t *testing.T) {
	r, h := newFullRig(t, 3*gb, eight)
	r.d.write("p2/a.txt", "the last words")
	r.d.write("p6/late.txt", "in a project that waits")
	h.sent()
	rest := contract.WithFlushChanges(r.ctx)
	if _, err := r.d.s.Flush(rest, testNS, "p2/a.txt", "p6/late.txt"); err != nil {
		t.Fatal(err)
	}
	complete := func(when string, touched ...string) {
		t.Helper()
		if got := r.d.s.UnsentPaths(testNS); len(got) != 0 {
			t.Fatalf("%s: the folder counts as incomplete: %v", when, got)
		}
		if got := r.d.s.PendingPaths(testNS); !slices.Equal(got, touched) {
			t.Fatalf("%s: named are %v, want what the turn touched: %v", when, got, touched)
		}
		r.d.there(eightNames, "p1", "p2")
	}
	complete("the first flush", "p6/late.txt")
	r.d.write("p2/a.txt", "written while the agent stopped")
	r.d.write("p6/later.txt", "written while the agent stopped")
	r.e.notify([]string{"p2/a.txt", "p6/later.txt"}, false)
	if got := r.d.s.UnsentPaths(testNS); !slices.Equal(got, []string{"p2/a.txt"}) {
		t.Fatalf("between the flushes: %v", got)
	}
	if _, err := r.d.s.FlushRest(rest, testNS); err != nil {
		t.Fatal(err)
	}
	complete("the second flush", "p6/late.txt")
	if got := r.c.remoteContent("p2/a.txt"); got != "written while the agent stopped" {
		t.Fatalf("the second flush left %q", got)
	}

	files, whole := r.d.s.Unsent(testNS)
	if !whole {
		t.Fatal("the list of what is only here is not whole")
	}
	only := map[string]bool{}
	for _, f := range files {
		only[f.Path] = true
	}
	if !only["p6/later.txt"] || !only["p3/a.txt"] || only["p2/a.txt"] {
		t.Fatalf("only here are %v", files)
	}
}

// A session that moves takes its project along, and its second flush what changed in it since. A project that found no room
// is asked for in neither of them again, and its refusal is not that of another session.
func TestTheSecondFlushOfAMove(t *testing.T) {
	r, h := newFullRig(t, 3*gb, func(d *device) {
		d.project("p1", gb, 1)
		d.project("p2", gb, 2)
		d.project("p3", gb, 3)
		d.project("large", 9*gb, 4)
	})
	h.change(func() { h.budget = 6 * gb })
	moves := contract.WithFlushFolder(r.ctx, "p3/src")
	if _, err := r.d.s.Flush(moves, testNS); err != nil {
		t.Fatal(err)
	}
	r.d.there([]string{"p1", "p2", "p3", "large"}, "p1", "p2", "p3")
	if _, err := r.d.s.Flush(contract.WithFlushFolder(r.ctx, "large"), testNS); !contract.IsRouterFull(err) {
		t.Fatalf("the flush of what cannot fit: %v", err)
	}
	r.d.write("p3/a.txt", "written while the agent stopped")
	r.e.notify([]string{"p3/a.txt"}, false)
	if _, err := r.d.s.FlushRest(moves, testNS); err != nil {
		t.Fatalf("the second flush of the first session: %v", err)
	}
	if got := r.c.remoteContent("p3/a.txt"); got != "written while the agent stopped" {
		t.Fatalf("the second flush left %q", got)
	}
	r.d.there([]string{"large"})
	r.d.quiet()
}
