package statustext

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestAtHome(t *testing.T) {
	name := func(p string) string { return "~/" + p }
	for _, c := range []struct {
		h    contract.HomeFiles
		want string
	}{
		{contract.HomeFiles{Why: contract.HomePrivate, Count: 1, Files: []string{"a.pem"}}, "~/a.pem stays on My Mac, since its name says that it can hold a key or a password."},
		{contract.HomeFiles{Why: contract.HomeValues, Count: 2, Files: []string{".env", ".env.x"}}, "~/.env and ~/.env.x stay on My Mac, since git tracks them, or they are no plain text files."},
		{contract.HomeFiles{Why: contract.HomeLink, Count: 1, Files: []string{"l"}}, "What is behind ~/l stays on My Mac, since the link leads out of the folder."},
		{contract.HomeFiles{Why: contract.HomeElsewhere, Count: 2000, Files: []string{"a", "b", "c"}},
			"~/a, ~/b, ~/c and 1,997 more stay on My Mac, since Windows keeps them at another place, such as another disk or OneDrive."},
		{contract.HomeFiles{Why: contract.HomeLeft, Count: 1, Files: []string{"old/data/"}},
			"~/old/data/ stays on My Mac, since git ignored it in a folder that another machine renamed or deleted."},
		{contract.HomeFiles{Why: contract.HomeIgnored, Count: 1, Files: []string{"data/"}}, "Ignored files stay on My Mac: ~/data/."},
		{contract.HomeFiles{Why: "later", Count: 1, Files: []string{"x"}}, "~/x stays on My Mac."},
	} {
		if got := AtHome(c.h, "My Mac", name); got != c.want {
			t.Errorf("%s\nwant %s", got, c.want)
		}
	}
}
