package agentstate_test

import (
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"
)

// Only a write makes the folder of the agent: the first conversation that comes to a computer on which no Claude ran yet. A
// look makes none in the place of one that is away for a while (state.md §13.1).
func TestALookMakesNoFolder(t *testing.T) {
	k := newTalk()
	a, b := k.computer(t, laptopID, "MacBook", "dev/app"), k.computer(t, otherID, "mini", "work/app")
	must(t, os.RemoveAll(b.cfg))
	k.passes(t, 2, b)
	k.begin(t, a, b)
	away := b.cfg + "-away"
	must(t, os.Rename(b.cfg, away))
	for range 3 {
		k.passes(t, 1, b)
		k.clock.Advance(2 * time.Minute)
	}
	if _, err := os.Lstat(b.cfg); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a look made the folder: %v", err)
	}
	must(t, os.Rename(away, b.cfg))
	k.says(t, a, "one")
	k.passes(t, 2, a, b)
	k.wantOne(t, []*device{a, b}, "begin", "one")
}
