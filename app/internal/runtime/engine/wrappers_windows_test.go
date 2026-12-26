package engine

import (
	"testing"
	"time"
)

// Windows gives the pid of a wrapper that was killed to another program: the terminal counts as closed then (D-867).
func TestAWrapperWhosePidAnotherProgramGotIsGone(t *testing.T) {
	h := newHarness(t)
	id := h.wrapper(4242, sidA) // with this process's pid
	w := h.e.Wrappers()
	there := func() bool {
		w.prune()
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.byID[id] != nil
	}
	if !there() {
		t.Fatal("a wrapper that runs counts as gone")
	}
	w.mu.Lock()
	w.byID[id].since = time.Now().Add(-24 * time.Hour) // before this process began
	w.mu.Unlock()
	if there() {
		t.Fatal("a pid that a later program has keeps the session open in a terminal")
	}
}
