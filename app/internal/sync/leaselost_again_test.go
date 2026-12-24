package sync

import (
	"strings"
	"testing"
	"time"
)

// The runtime reports one loss twice when a self-fence is followed by lease.lost or a welcome
// without the lease: the second scan keeps the first one's conflict copies as they are instead of
// copying them again (state.md §8.2).
func TestSyncLeaseLostTwiceCopiesOnce(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"proj/a.txt": "v0"})
	c.base.SetSessionLease("6f1c2a9e-7d3b-4c2b-8f00-5a6b7c8d9e0f", 2, b.id, a.id, a.id)
	lastAck := time.Now().Add(-time.Second)
	b.write("proj/a.txt", "new holder")
	b.flush()
	a.write("proj/a.txt", "edited after the loss")
	a.write("proj/new.txt", "created after the loss")
	a.s.OnLeaseLost(testNS, "proj", lastAck, time.Time{})
	a.s.OnLeaseLost(testNS, "proj", lastAck, time.Now())
	a.flush()

	for _, p := range c.remotePaths("proj/") {
		if strings.Count(p, "(conflict from") > 1 {
			t.Fatalf("a conflict copy of a conflict copy: %s (remote %v)", p, c.remotePaths(""))
		}
	}
	if _, content := c.conflictCopy("proj/a.txt", "Alpha"); content != "edited after the loss" {
		t.Fatalf("copy %q", content)
	}
	if _, content := c.conflictCopy("proj/new.txt", "Alpha"); content != "created after the loss" {
		t.Fatalf("copy %q", content)
	}
	if got := c.remoteContent("proj/a.txt"); got != "new holder" {
		t.Fatalf("remote proj/a.txt %q", got)
	}
}
