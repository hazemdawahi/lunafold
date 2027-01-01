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
	const database = "app.db has two versions. The second one is beside it: app (conflict from Desk 2026-12-31 074450).db. Its -wal file belongs to it: rename or delete " +
		"the two together. Compare them, keep one, and delete or rename the other."
	const long = "d/aaa (conflict from Desk 2026-12-31 074450).txt is the second version of a file with a long name. Compare them, keep one, and delete or rename the other."
	const three = "n has 3 versions. The others are beside it: n 1 and n 2. Compare them, keep one, and delete or rename the others."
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
			"2 more files have two versions. Each second one has \"(conflict from\" in its name.", "Compare each two, keep one, and delete or rename the other."},
			"5 files have two versions. Which ones: lunafold status"},
		{&contract.ConflictCopies{Count: 1, Files: []contract.FlushConflict{{Path: "app.db", Copy: "app (conflict from Desk 2026-12-31 074450).db", With: "-wal"}}},
			[]string{database}, database},
		{&contract.ConflictCopies{Count: 1, Files: []contract.FlushConflict{{Path: "d/aaa.txt", Copy: "d/aaa (conflict from Desk 2026-12-31 074450).txt", Cut: true}}},
			[]string{long}, long},
		{&contract.ConflictCopies{Count: 1, Files: []contract.FlushConflict{{Path: "n", Copy: "n 1", Versions: 3}, {Path: "n", Copy: "n 2", Versions: 3}}},
			[]string{three}, three},
		{&contract.ConflictCopies{Count: 2, Files: []contract.FlushConflict{{Path: "n", Copy: "n 1", Versions: 1200}, {Path: "n", Copy: "n 2", Versions: 1200}, {Path: "n", Copy: "n 3", Versions: 1200}, of("notes")}},
			[]string{"n has 1,200 versions. The others are beside it: n 1, n 2, n 3 and 1,196 more.", notes, "Compare each two, keep one, and delete or rename the other."},
			"2 files have two versions. Which ones: lunafold status"},
	} {
		if got := Copies(c.copies, Safe); !slices.Equal(got, c.lines) {
			t.Errorf("%q", got)
		}
		if got := CopiesShort(c.copies, Safe); got != c.short {
			t.Errorf("%q", got)
		}
	}
}
