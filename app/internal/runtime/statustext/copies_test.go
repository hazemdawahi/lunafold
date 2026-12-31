package statustext

import (
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestCopies(t *testing.T) {
	of := func(name string) contract.FlushConflict {
		return contract.FlushConflict{Path: "paper/" + name + ".txt", Copy: "paper/" + name + " (conflict from Desk 2026-12-31 074450).txt"}
	}
	const notes = "paper/notes.txt has two versions. The second one is beside it: notes (conflict from Desk 2026-12-31 074450).txt."
	for _, c := range []struct {
		copies *contract.ConflictCopies
		lines  []string
		short  string
	}{
		{nil, nil, ""},
		{&contract.ConflictCopies{Count: 1, Files: []contract.FlushConflict{of("notes")}}, []string{notes + " Compare them, keep one, and delete or rename the other."},
			notes + " Compare them, keep one, and delete or rename the other."},
		{&contract.ConflictCopies{Count: 5, Files: []contract.FlushConflict{of("notes"), of("a\x1b[2J"), of("b")}}, []string{notes,
			`paper/a\x1b[2J.txt has two versions. The second one is beside it: a\x1b[2J (conflict from Desk 2026-12-31 074450).txt.`,
			"paper/b.txt has two versions. The second one is beside it: b (conflict from Desk 2026-12-31 074450).txt.",
			"2 more files have two versions.", "Compare each two, keep one, and delete or rename the other."},
			"5 files have two versions. Which ones: lunafold status"},
	} {
		if got := Copies(c.copies, Safe); !slices.Equal(got, c.lines) {
			t.Errorf("%q", got)
		}
		if got := CopiesShort(c.copies, Safe); got != c.short {
			t.Errorf("%q", got)
		}
	}
}
