package statustext

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestNotHere(t *testing.T) {
	const on = "on My PC"
	for _, c := range []struct {
		names      []string
		rule, link string
		want       string
	}{
		{[]string{"src/aux.c"}, "windows_reserved", "", "src/aux.c is not on My PC, since Windows cannot hold this name. Rename it on a machine that has it."},
		{[]string{"a", "b"}, "windows_char", "", "a and b are not on My PC, since Windows cannot hold these names. Rename them on a machine that has them."},
		{[]string{"a", "b", "c"}, "windows_char", "", "a, b and c are not on My PC, since Windows cannot hold these names. Rename them on a machine that has them."},
		{[]string{"a", "b", "c", "d", "e"}, "disk_refused", "", "a, b, c and 2 more are not on My PC, since the disk cannot hold these names. Rename them on a machine that has them."},
		{[]string{"docs/new.md"}, "", "docs", "docs/new.md is not on My PC, since docs is a link and no folder. Put a folder there."},
		{[]string{"docs/new.md"}, "", "", "docs/new.md is not on My PC, since a link stands in its place or in that of a folder above it. Put a folder there."},
		{[]string{".vscode/tasks.json"}, contract.RuleReview, "", "The newest .vscode/tasks.json is not on My PC, since it waits for your OK on that computer. Run lunafold review there."},
	} {
		if got := NotHere(c.names, on, c.rule, c.link); got != c.want {
			t.Errorf("%q, %q: %q, want %q", c.names, c.rule, got, c.want)
		}
	}
}
