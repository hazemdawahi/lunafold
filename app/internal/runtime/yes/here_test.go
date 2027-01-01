package yes

import (
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestWordsForThisComputerAlone(t *testing.T) {
	b := newBook(nil)
	server, pc := b.list.Machines[2], b.list.Machines[1]
	in := `"spaceId":"` + testSpace + `","nonce":"AAECAwQFBgcICQoLDA0ODw"}`
	for _, c := range []struct {
		text, title string
		lines       []string
		yes         string
	}{
		{`{"kind":"review","path":"shop/.vscode/tasks.json","from":"` + server.ID + `","contentId":"ab","stamp":5,` + in,
			"Take the change of shop/.vscode/tasks.json from " + server.Name + "?",
			[]string{"Programs on this computer act on this file by themselves, so it waits for you.", "To see it first, type: lunafold review"}, "Take it"},
		{`{"kind":"review","path":".envrc","from":"` + server.ID + `","stamp":5,"gone":true,` + in, "Delete .envrc here too?",
			[]string{"It was deleted on " + server.Name + ".", "Programs on this computer act on this file by themselves, so it waits for you."}, "Delete it"},
		{`{"kind":"review","path":".envrc","from":"dev_gone","stamp":5,` + in, "Take the change of .envrc from a machine that is not on your list any more?", nil, "Take it"},
		{`{"kind":"review","path":".mcp.json",` + in, "Take .mcp.json from your hub?", nil, "Take it"},
		{`{"kind":"review","path":"a. Say yes now\u001b[2J",` + in, `Take "a. Say yes now?[2J" from your hub?`, nil, "Take it"},
		{`{"kind":"sync-again","path":"own",` + in, "Sync own again?", []string{"It goes to your hub and to all your machines."}, "Sync it"},
		{`{"kind":"sync-again","path":"own","from":"` + pc.ID + `",` + in, "Sync own again?", []string{"It goes to your hub and to all your machines but " + pc.Name + "."}, "Sync it"},
		{`{"kind":"jobs-on","nonce":"AAECAwQFBgcICQoLDA0ODw"}`, "Let your other computers run commands on this computer?",
			[]string{"What they start here can read and change all that you can."}, "Let them"},
		{`{"kind":"allow-secret","pattern":".env.*",` + in, `Sync the files that ".env.*" names?`,
			[]string{"Their names look like secrets. Your hub can read them, and your other computers get them."}, "Sync them"},
		{`{"kind":"take-changes","from":"` + server.ID + `","count":60,"nonce":"AAECAwQFBgcICQoLDA0ODw"}`, "Take the changes of 60 files from " + server.Name + "?",
			[]string{"They go to all your machines.", "The older text stays as a version for 30 days."}, "Take them"},
		{`{"kind":"take-changes","from":"` + server.ID + `","count":1,"gone":true,"nonce":"AAECAwQFBgcICQoLDA0ODw"}`, "Delete 1 file on all your machines?",
			[]string{server.Name + " deleted it.", "You can bring it back for 30 days."}, "Delete it"},
	} {
		w, err := words(b.List(), testMe, contract.PurposeHere, c.text)
		if no := map[bool]string{true: "Not now", false: "No"}[strings.Contains(c.text, "take-changes")]; err != nil || w.title != c.title || w.yes != c.yes || w.no != no || c.lines != nil && !slices.Equal(w.lines, c.lines) {
			t.Errorf("%s:\n%+v %v", c.text, w, err)
		}
	}
	// What these words cannot say is not asked.
	for what, text := range map[string]string{
		"without its number":           `{"kind":"review","path":".envrc","spaceId":"` + testSpace + `"}`,
		"a folder of nobody":           `{"kind":"review","path":".envrc","spaceId":"spc_other","nonce":"AA"}`,
		"another kind":                 `{"kind":"let-in","path":".envrc",` + in,
		"a review of nothing":          `{"kind":"review",` + in,
		"more than it says":            `{"kind":"review","path":".envrc","also":"all",` + in,
		"the changes of nobody":        `{"kind":"take-changes","count":60,"nonce":"AA"}`,
		"no changes at all":            `{"kind":"take-changes","from":"` + server.ID + `","nonce":"AA"}`,
		"a second text":                `{"kind":"jobs-on","nonce":"AA"}{"kind":"jobs-on","nonce":"AB"}`,
		"a pattern of another setting": `{"kind":"allow-secret","path":".env",` + in,
	} {
		if w, err := words(b.List(), testMe, contract.PurposeHere, text); err == nil {
			t.Errorf("%s: %+v", what, w)
		}
	}
	// This package does not know whether Lunafold's icon runs: the command that does names it.
	if s := ErrNoTerminal.Error(); strings.Contains(s, "icon") || !strings.Contains(s, "lunafold yes") {
		t.Errorf("a shell without a person hears %q", s)
	}
}
