package joining

import (
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
)

// `lunafold status` ends a sentence with the command that takes a machine off. Copied with its full stop it works too.
func TestRemoveAsStatusSaysIt(t *testing.T) {
	c, _, _, _ := here(t, contract.KindComputer, contract.KindServer)
	l := c.Disk.List()
	before := l
	before.Machines = l.Machines[:1]
	news := yes.News(before, l, l.Machines[0].ID)
	if len(news) != 1 {
		t.Fatalf("the news are %q", news)
	}
	line := statustext.WaitLine(contract.WaitingYes{Kind: contract.WaitsNews, Text: news[0]})
	_, name, _ := strings.Cut(line, "Type: lunafold remove ")
	name, _, _ = strings.Cut(name, " Seen it?")
	name = strings.ReplaceAll(name, `"`, "") // as a shell reads it
	if err := c.Remove(t.Context(), name, Removal{}); err != nil || !strings.HasSuffix(name, ".") {
		t.Errorf("status says %q, and remove %q answers: %v", line, name, err)
	}
}
