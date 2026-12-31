package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// refusesOnce is a hub that has no answer to the first question about one file.
type refusesOnce struct {
	*fakes.Storage
	path string
	left int
}

func (h *refusesOnce) EntryAt(ctx context.Context, ns, p string, seq int64) (contract.Entry, error) {
	if p == h.path && h.left > 0 {
		h.left--
		return contract.Entry{}, contract.NewError(contract.CodeForbidden, "not now")
	}
	return h.Storage.EntryAt(ctx, ns, p, seq)
}

// The hub names a computer for a file that a server signed, and does not answer when the program looks who signed it.
func TestAttackTheQuestionBeforeAServersFile(t *testing.T) {
	for _, left := range []int{0, 1} {
		r, w := signedPast(t)
		const tasks = "demo/.vscode/tasks.json"
		r.signs(w.M[1], "PC", r.file("demo/a.txt", "one"))
		ch := r.file(tasks, "{}")
		r.signs(w.M[2], "PC", ch)
		r.signs(w.M[1], "PC", r.gone("demo/a.txt"), r.gone(tasks))
		hub := &refusesOnce{Storage: r.hub, path: tasks, left: left}
		e, out, errOut := r.env("n\n", "restore", r.at("demo"))
		e.Interactive = true
		e.Environ = []string{"LUNAFOLD_TEST_HOOKS=1"}
		e.Components.Storage = func(node.StorageOptions) (contract.Storage, error) { return sayingPC{hub, w.M[1].ID}, nil }
		code := Run(context.Background(), e)
		all := out.String() + errOut.String()
		t.Logf("no answer %d times: code %d\n%s", left, code, all)
		if !strings.Contains(all, "can run programs on this computer") {
			t.Errorf("SILENT with %d refusals: nobody was asked about a server's file that can run programs", left)
		}
	}
}

// sayingPC has every deleted file made by the computer pc.
type sayingPC struct {
	*refusesOnce
	pc string
}

func (s sayingPC) Deleted(ctx context.Context, ns string, o contract.DeletedOptions) (contract.DeletedPage, error) {
	page, err := s.refusesOnce.Deleted(ctx, ns, o)
	for i := range page.Items {
		page.Items[i].LastEntry.DeviceID, page.Items[i].LastEntry.BytesFrom = s.pc, ""
	}
	return page, err
}
