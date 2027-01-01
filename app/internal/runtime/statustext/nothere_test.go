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
		{[]string{"src/Fix.txt"}, "name_collision", "", "src/Fix.txt is not on My PC, since the disk takes its name for that of another file. Rename one of the two."},
		{[]string{"shop/app.db"}, "half", "", "shop/app.db is not on My PC, since your hub has only a part of this database. Change something in it on the computer that used it last."},
		{[]string{"a.bin", "b.bin"}, "link", "", "a.bin and b.bin are not on My PC, since a link stands in their place or in that of a folder above them. Rename the link, then they come."},
		{[]string{"Talk.key"}, "computers_only", "", "Talk.key is not on My PC, since a file with such a name goes only to your computers. What a command needs of it belongs in .env, whose values go along encrypted."},
		{[]string{"shop/.npmrc"}, "only_git", "", "The newest shop/.npmrc is not on My PC, since git tracks it, and Lunafold leaves it to git there. Run git restore there to get it."},
		{[]string{"feature/.git"}, string(contract.WarnGitdirOutsideSpace), "", "feature/.git is not on My PC, since the repository that it belongs to is outside of your folder. Put that repository into your folder."},
	} {
		if got := NotHere(c.names, on, c.rule, c.link); got != c.want {
			t.Errorf("%q, %q: %q, want %q", c.names, c.rule, got, c.want)
		}
	}
}

func TestDeletedThere(t *testing.T) {
	for want, names := range map[string][]string{
		"": nil,
		"gpu-box deleted a.py. Your other machines still have it, and a command there runs without it.":                    {"a.py"},
		"gpu-box deleted a, b, c and 57 more. Your other machines still have them, and a command there runs without them.": append([]string{"a", "b", "c"}, make([]string, 57)...),
	} {
		if got := DeletedThere(names, "gpu-box"); got != want {
			t.Errorf("%d: %q, want %q", len(names), got, want)
		}
	}
}
