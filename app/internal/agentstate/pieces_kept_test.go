package agentstate

import (
	"maps"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What came of conversations stays within its room: the oldest pieces of the others go first, and what came for a conversation
// never pushes out its own beginning.
func TestThePiecesOfConversationsKeepWithinTheirRoom(t *testing.T) {
	s := &Sync{kept: map[string]*keptChunk{}}
	turn := int64(0)
	comes := func(sid, sha string, size int64, err error) {
		turn++
		s.kept[sha] = &keptChunk{sid: sid, size: size, turn: turn, err: err}
		s.keepWithin(sha, 10)
	}
	want := func(shas ...string) {
		t.Helper()
		if have := slices.Sorted(maps.Keys(s.kept)); !slices.Equal(have, shas) {
			t.Fatalf("kept are %v, want %v", have, shas)
		}
	}
	comes("one", "1a", 4, nil)
	comes("two", "2a", 4, nil)
	comes("one", "1b", 2, nil)
	want("1a", "1b", "2a")
	comes("three", "3a", 3, nil)
	want("1b", "2a", "3a")
	comes("three", "3b", 5, nil)
	want("1b", "3a", "3b")
	comes("three", "3c", 3, nil) // more than fits: the beginning stays
	want("3a", "3b")
	comes("three", "3d", 1, contract.NewError(contract.CodeUnavailable, "no line")) // the next one who needs it asks again
	want("3a", "3b")
	s.dropKept("three", []contract.Chunk{{SHA256: "3b"}})
	want("3b")
	s.keepWithin("3a", 10) // it came after nobody wanted it any more
	want("3b")
}
